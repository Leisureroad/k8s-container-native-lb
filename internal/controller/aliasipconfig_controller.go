/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"

	networkv1alpha1 "asia-southeast1-docker.pkg.dev/flius-vpc-3/flius-k8s-repo/k8s-lb-operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// AliasIPConfigReconciler reconciles a AliasIPConfig object
type AliasIPConfigReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

//+kubebuilder:rbac:groups=network.k8s.io,resources=aliasipconfigs,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=network.k8s.io,resources=aliasipconfigs/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=network.k8s.io,resources=aliasipconfigs/finalizers,verbs=update
//+kubebuilder:rbac:groups="",resources=nodes,verbs=get;list;watch;update;patch

func (r *AliasIPConfigReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	// 1. Fetch the AliasIPConfig configuration
	var configList networkv1alpha1.AliasIPConfigList
	if err := r.List(ctx, &configList, &client.ListOptions{}); err != nil {
		logger.Error(err, "Failed to list AliasIPConfig resources")
		return ctrl.Result{}, err
	}
	if len(configList.Items) == 0 {
		logger.Info("No AliasIPConfig resource found. Cannot proceed.")
		return ctrl.Result{Requeue: true}, nil
	}
	config := configList.Items[0]

	// 2. Fetch the Node object
	var node corev1.Node
	if err := r.Get(ctx, req.NamespacedName, &node); err != nil {
		if errors.IsNotFound(err) {
			// Node is deleted, handle cleanup
			return r.handleNodeDeletion(ctx, req.NamespacedName.Name, &config)
		}
		logger.Error(err, "Failed to get Node")
		return ctrl.Result{}, err
	}

	// 3. Check if node has a valid ProviderID
	if node.Spec.ProviderID == "" {
		logger.Info("Node has no ProviderID, skipping alias IP assignment", "node", node.Name)
		return ctrl.Result{}, nil
	}

	// 4. Check if node has a PodCIDR assigned
	if node.Spec.PodCIDR == "" {
		logger.Info("Node has no PodCIDR assigned, skipping alias IP assignment", "node", node.Name)
		return ctrl.Result{}, nil
	}

	// 5. Parse provider ID to get instance name and zone
	zone, instanceName, err := parseProviderID(node.Spec.ProviderID)
	if err != nil {
		logger.Error(err, "Failed to parse ProviderID", "ProviderID", node.Spec.ProviderID)
		return ctrl.Result{}, err
	}

	// 6. Get the project ID
	projectID, err := GetProjectID()
	if err != nil {
		logger.Error(err, "Failed to get project ID")
		return ctrl.Result{}, err
	}

	// 7. Check if GCE instance has the correct alias IP configuration
	allAliasIPs, err := getAllInstanceAliasIPs(projectID, zone, instanceName)
	if err != nil {
		logger.Error(err, "Failed to check existing alias IPs", "instance", instanceName)
		return ctrl.Result{}, err
	}

	hasCorrectAliasIP := false
	for _, aliasIP := range allAliasIPs {
		if aliasIP.RangeName == config.Spec.IPAliasRangeName && aliasIP.CIDR == node.Spec.PodCIDR {
			hasCorrectAliasIP = true
			break
		}
	}

	if hasCorrectAliasIP {
		logger.Info("GCE instance already has the correct alias IP configuration", "node", node.Name)
		// Update status if it's not already there
		if config.Status.NodeStatus == nil {
			config.Status.NodeStatus = make(map[string]networkv1alpha1.NodeStatus)
		}
		if _, ok := config.Status.NodeStatus[node.Name]; !ok || config.Status.NodeStatus[node.Name].AssignedCIDR != node.Spec.PodCIDR {
			config.Status.NodeStatus[node.Name] = networkv1alpha1.NodeStatus{
				AssignedCIDR: node.Spec.PodCIDR,
				ProviderID:   node.Spec.ProviderID,
			}
			if err := r.Status().Update(ctx, &config); err != nil {
				logger.Error(err, "Failed to update AliasIPConfig status")
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}

	// 8. Update alias IP configuration
	logger.Info("Updating Alias IP configuration for node", "node", node.Name, "cidr", node.Spec.PodCIDR)
	if err := runGcloudCommand(projectID, zone, instanceName, config.Spec.IPAliasRangeName, node.Spec.PodCIDR); err != nil {
		logger.Error(err, "Failed to execute gcloud command")
		return ctrl.Result{}, err
	}

	// 9. Update the config status
	if config.Status.NodeStatus == nil {
		config.Status.NodeStatus = make(map[string]networkv1alpha1.NodeStatus)
	}
	config.Status.NodeStatus[node.Name] = networkv1alpha1.NodeStatus{
		AssignedCIDR: node.Spec.PodCIDR,
		ProviderID:   node.Spec.ProviderID,
	}
	if err := r.Status().Update(ctx, &config); err != nil {
		logger.Error(err, "Failed to update AliasIPConfig status")
		return ctrl.Result{}, err
	}

	logger.Info("Successfully assigned alias IP to node", "node", node.Name, "cidr", node.Spec.PodCIDR)
	return ctrl.Result{}, nil
}

func (r *AliasIPConfigReconciler) handleNodeDeletion(ctx context.Context, nodeName string, config *networkv1alpha1.AliasIPConfig) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	logger.Info("Node deleted, cleaning up alias IP", "node", nodeName)

	if config.Status.NodeStatus == nil {
		return ctrl.Result{}, nil
	}

	nodeStatus, ok := config.Status.NodeStatus[nodeName]
	if !ok || nodeStatus.ProviderID == "" {
		logger.Info("No provider ID found for deleted node in status, skipping cleanup", "node", nodeName)
		return ctrl.Result{}, nil
	}

	zone, instanceName, err := parseProviderID(nodeStatus.ProviderID)
	if err != nil {
		logger.Error(err, "Failed to parse ProviderID from status", "ProviderID", nodeStatus.ProviderID)
		return ctrl.Result{}, err
	}

	projectID, err := GetProjectID()
	if err != nil {
		logger.Error(err, "Failed to get project ID")
		return ctrl.Result{}, err
	}

	logger.Info("Removing alias IP from GCE instance", "instance", instanceName)
	// To remove the alias IP, we update the instance with an empty alias for the given range.
	if err := runGcloudCommand(projectID, zone, instanceName, config.Spec.IPAliasRangeName, ""); err != nil {
		logger.Error(err, "Failed to remove alias IP")
		return ctrl.Result{}, err
	}

	delete(config.Status.NodeStatus, nodeName)
	if err := r.Status().Update(ctx, config); err != nil {
		logger.Error(err, "Failed to update AliasIPConfig status after node deletion")
		return ctrl.Result{}, err
	}

	logger.Info("Successfully cleaned up alias IP for deleted node", "node", nodeName)
	return ctrl.Result{}, nil
}

type aliasIPInfo struct {
	RangeName string
	CIDR      string
}

func getAllInstanceAliasIPs(project, zone, instance string) ([]aliasIPInfo, error) {
	cmd := exec.Command("gcloud", "compute", "instances", "describe", instance,
		"--zone="+zone,
		"--project="+project,
		"--format=json",
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("failed to describe instance: %s, output: %s", err, string(output))
	}

	var instanceData map[string]interface{}
	if err := json.Unmarshal(output, &instanceData); err != nil {
		return nil, fmt.Errorf("failed to parse instance data: %w", err)
	}

	var aliasIPs []aliasIPInfo
	if networkInterfaces, ok := instanceData["networkInterfaces"].([]interface{}); ok && len(networkInterfaces) > 0 {
		if ni, ok := networkInterfaces[0].(map[string]interface{}); ok {
			if aliasIpRanges, ok := ni["aliasIpRanges"].([]interface{}); ok {
				for _, aliasRange := range aliasIpRanges {
					if ar, ok := aliasRange.(map[string]interface{}); ok {
						info := aliasIPInfo{}
						if rangeName, ok := ar["subnetworkRangeName"].(string); ok {
							info.RangeName = rangeName
						}
						if ipCidr, ok := ar["ipCidrRange"].(string); ok {
							info.CIDR = ipCidr
						}
						if info.RangeName != "" && info.CIDR != "" {
							aliasIPs = append(aliasIPs, info)
						}
					}
				}
			}
		}
	}

	return aliasIPs, nil
}

func runGcloudCommand(project, zone, instance, ipAliasRangeName, cidr string) error {
	args := []string{"compute", "instances", "network-interfaces", "update", instance,
		"--zone=" + zone,
		"--project=" + project}
	if cidr != "" {
		args = append(args, "--aliases", fmt.Sprintf("%s:%s", ipAliasRangeName, cidr))
	} else {
		args = append(args, "--aliases", "")
	}

	cmd := exec.Command("gcloud", args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("gcloud command failed: %s, output: %s", err, string(output))
	}
	return nil
}

func parseProviderID(providerID string) (zone, instance string, err error) {
	if !strings.HasPrefix(providerID, "gce://") {
		return "", "", fmt.Errorf("providerID is not for GCE: %s", providerID)
	}
	parts := strings.Split(strings.TrimPrefix(providerID, "gce://"), "/")
	if len(parts) != 3 {
		return "", "", fmt.Errorf("unexpected format for providerID: %s", providerID)
	}
	zone = parts[1]
	instance = parts[2]
	return zone, instance, nil
}

// getProjectID retrieves the GCP project ID from metadata service or gcloud config
func GetProjectID() (string, error) {
	// First try to get from GCE metadata service
	cmd := exec.Command("curl", "-s", "-H", "Metadata-Flavor: Google",
		"http://metadata.google.internal/computeMetadata/v1/project/project-id")
	output, err := cmd.Output()
	if err == nil && len(output) > 0 {
		return strings.TrimSpace(string(output)), nil
	}

	// Fallback to gcloud config
	cmd = exec.Command("gcloud", "config", "get-value", "project")
	output, err = cmd.Output()
	if err != nil {
		return "", fmt.Errorf("failed to get project ID: %w", err)
	}
	return strings.TrimSpace(string(output)), nil
}

func (r *AliasIPConfigReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Reconcile all nodes on startup and when nodes are created or deleted
	predicate := predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			return true
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			// Reconcile on any node update to check if alias IP needs to be updated
			return true
		},
		DeleteFunc: func(e event.DeleteEvent) bool {
			return true
		},
		GenericFunc: func(e event.GenericEvent) bool {
			return false
		},
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&corev1.Node{}).
		WithEventFilter(predicate).
		Watches(
			&networkv1alpha1.AliasIPConfig{},
			handler.EnqueueRequestsFromMapFunc(r.findNodesToReconcile),
		).
		Named("aliasipconfig").
		Complete(r)
}

func (r *AliasIPConfigReconciler) findNodesToReconcile(ctx context.Context, a client.Object) []reconcile.Request {
	logger := log.FromContext(ctx)
	var nodeList corev1.NodeList
	if err := r.List(ctx, &nodeList); err != nil {
		logger.Error(err, "Failed to list nodes for reconciliation")
		return nil
	}

	requests := make([]reconcile.Request, len(nodeList.Items))
	for i, node := range nodeList.Items {
		requests[i] = reconcile.Request{
			NamespacedName: types.NamespacedName{
				Name: node.Name,
			},
		}
	}
	return requests
}