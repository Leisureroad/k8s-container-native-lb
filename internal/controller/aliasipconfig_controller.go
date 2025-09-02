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
	"math"
	"net"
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

const (
	NodeAliasIPAssignedAnnotation = "network.k8s.io/alias-ip-assigned"
)

// AliasIPConfigReconciler reconciles a AliasIPConfig object
type AliasIPConfigReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

//+kubebuilder:rbac:groups=network.network.k8s.io,resources=aliasipconfigs,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=network.network.k8s.io,resources=aliasipconfigs/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=network.network.k8s.io,resources=aliasipconfigs/finalizers,verbs=update
//+kubebuilder:rbac:groups="",resources=nodes,verbs=get;list;watch;update;patch

func (r *AliasIPConfigReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	// 1. Fetch the Node object
	var node corev1.Node
	if err := r.Get(ctx, req.NamespacedName, &node); err != nil {
		if errors.IsNotFound(err) {
			logger.Info("Node not found. Ignoring since object must be deleted.")
			return ctrl.Result{}, nil
		}
		logger.Error(err, "Failed to get Node")
		return ctrl.Result{}, err
	}

	// 2. Check if the node has already been processed
	if _, ok := node.Annotations[NodeAliasIPAssignedAnnotation]; ok {
		logger.Info("Node already has an alias IP assigned, skipping.", "node", node.Name)
		return ctrl.Result{}, nil
	}

	// 3. Fetch the AliasIPConfig configuration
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

	// 4. Check if node has a valid ProviderID
	if node.Spec.ProviderID == "" {
		logger.Info("Node has no ProviderID, skipping alias IP assignment", "node", node.Name)
		return ctrl.Result{}, nil
	}

	// 5. Calculate the next available CIDR
	nextCIDR, err := r.calculateNextCIDR(config)
	if err != nil {
		logger.Error(err, "Failed to calculate next available CIDR")
		return ctrl.Result{}, err
	}
	if nextCIDR == "" {
		logger.Error(err, "No available IP ranges left in the main CIDR")
		return ctrl.Result{}, nil
	}

	// 6. Parse provider ID to get instance name and zone
	zone, instanceName, err := parseProviderID(node.Spec.ProviderID)
	if err != nil {
		logger.Error(err, "Failed to parse ProviderID", "ProviderID", node.Spec.ProviderID)
		return ctrl.Result{}, err
	}

	// 7. Check if GCE instance already has alias IPs for this range
	existingAliasIPs, err := getInstanceAliasIPs(config.Spec.ProjectID, zone, instanceName, config.Spec.IPAliasRangeName)
	if err != nil {
		logger.Error(err, "Failed to check existing alias IPs", "instance", instanceName)
		return ctrl.Result{}, err
	}

	if len(existingAliasIPs) > 0 {
		logger.Info("GCE instance already has alias IPs for this range, skipping allocation", 
			"node", node.Name, 
			"instance", instanceName, 
			"existingAliasIPs", existingAliasIPs,
			"rangeName", config.Spec.IPAliasRangeName)
		
		// Update the config status with the existing assignment
		if config.Status.AssignedCIDRs == nil {
			config.Status.AssignedCIDRs = make(map[string]string)
		}
		config.Status.AssignedCIDRs[node.Name] = existingAliasIPs[0] // Use the first alias IP
		if err := r.Status().Update(ctx, &config); err != nil {
			logger.Error(err, "Failed to update AliasIPConfig status")
			return ctrl.Result{}, err
		}

		// Annotate the node as processed
		patch := client.MergeFrom(node.DeepCopy())
		if node.Annotations == nil {
			node.Annotations = make(map[string]string)
		}
		node.Annotations[NodeAliasIPAssignedAnnotation] = "true"
		if err := r.Patch(ctx, &node, patch); err != nil {
			logger.Error(err, "Failed to patch Node with annotation")
			return ctrl.Result{}, err
		}

		return ctrl.Result{}, nil
	}

	// 8. Execute gcloud command to add alias IP
	logger.Info("Assigning Alias IP to node", "node", node.Name, "cidr", nextCIDR, "gcpInstance", instanceName, "zone", zone)
	if err := runGcloudCommand(config.Spec.ProjectID, zone, instanceName, config.Spec.IPAliasRangeName, nextCIDR); err != nil {
		logger.Error(err, "Failed to execute gcloud command")
		return ctrl.Result{}, err
	}

	// 9. Update the config status with the new assignment
	if config.Status.AssignedCIDRs == nil {
		config.Status.AssignedCIDRs = make(map[string]string)
	}
	config.Status.AssignedCIDRs[node.Name] = nextCIDR
	if err := r.Status().Update(ctx, &config); err != nil {
		logger.Error(err, "Failed to update AliasIPConfig status")
		return ctrl.Result{}, err
	}

	// 10. Annotate the node as processed
	patch := client.MergeFrom(node.DeepCopy())
	if node.Annotations == nil {
		node.Annotations = make(map[string]string)
	}
	node.Annotations[NodeAliasIPAssignedAnnotation] = "true"
	if err := r.Patch(ctx, &node, patch); err != nil {
		logger.Error(err, "Failed to patch Node with annotation")
		return ctrl.Result{}, err
	}

	logger.Info("Successfully assigned alias IP to node", "node", node.Name, "cidr", nextCIDR)
	return ctrl.Result{}, nil
}

func (r *AliasIPConfigReconciler) calculateNextCIDR(config networkv1alpha1.AliasIPConfig) (string, error) {
	_, mainNet, err := net.ParseCIDR(config.Spec.MainCIDR)
	if err != nil {
		return "", fmt.Errorf("invalid MainCIDR: %w", err)
	}

	mainPrefixLen, _ := mainNet.Mask.Size()
	
	nodePrefixLen := 32 - int(math.Ceil(math.Log2(float64(config.Spec.PodsPerNode))))

	if nodePrefixLen < mainPrefixLen {
		return "", fmt.Errorf("PodsPerNode is too large for the MainCIDR")
	}

	numSubnets := 1 << (nodePrefixLen - mainPrefixLen)

	assignedSet := make(map[string]bool)
	if config.Status.AssignedCIDRs != nil {
		for _, cidr := range config.Status.AssignedCIDRs {
			assignedSet[cidr] = true
		}
	}

	currentIP := mainNet.IP
	for i := 0; i < numSubnets; i++ {
		subnet := &net.IPNet{
			IP:   currentIP,
			Mask: net.CIDRMask(nodePrefixLen, 32),
		}
		subnetCIDR := subnet.String()

		if !assignedSet[subnetCIDR] {
			return subnetCIDR, nil // Found an available one
		}

		ipAsInt := ipToUint32(currentIP)
		ipAsInt += 1 << (32 - nodePrefixLen)
		currentIP = uint32ToIP(ipAsInt)
	}

	return "", nil // No available CIDRs
}

func getInstanceAliasIPs(project, zone, instance, ipAliasRangeName string) ([]string, error) {
	cmd := exec.Command("gcloud", "compute", "instances", "describe", instance,
		"--zone="+zone,
		"--project="+project,
		"--format=json",
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("failed to describe instance: %s, output: %s", err, string(output))
	}

	// Parse JSON output to extract alias IPs for the specified range name
	var instanceData map[string]interface{}
	if err := json.Unmarshal(output, &instanceData); err != nil {
		return nil, fmt.Errorf("failed to parse instance data: %w", err)
	}

	var aliasIPs []string
	if networkInterfaces, ok := instanceData["networkInterfaces"].([]interface{}); ok && len(networkInterfaces) > 0 {
		if ni, ok := networkInterfaces[0].(map[string]interface{}); ok {
			if aliasIpRanges, ok := ni["aliasIpRanges"].([]interface{}); ok {
				for _, aliasRange := range aliasIpRanges {
					if ar, ok := aliasRange.(map[string]interface{}); ok {
						if rangeName, ok := ar["subnetworkRangeName"].(string); ok && rangeName == ipAliasRangeName {
							if ipCidr, ok := ar["ipCidrRange"].(string); ok {
								aliasIPs = append(aliasIPs, ipCidr)
							}
						}
					}
				}
			}
		}
	}

	return aliasIPs, nil
}

func runGcloudCommand(project, zone, instance, ipAliasRangeName, cidr string) error {
	// First, get existing alias IPs for other ranges (to preserve them)
	cmd := exec.Command("gcloud", "compute", "instances", "describe", instance,
		"--zone="+zone,
		"--project="+project,
		"--format=value(networkInterfaces[0].aliasIpRanges[].subnetworkRangeName,networkInterfaces[0].aliasIpRanges[].ipCidrRange)",
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("failed to get existing alias IPs: %s, output: %s", err, string(output))
	}

	// Parse existing alias IPs and build the new aliases string
	var aliasArgs []string
	if len(output) > 0 {
		lines := strings.Split(strings.TrimSpace(string(output)), "\n")
		for _, line := range lines {
			if line == "" {
				continue
			}
			parts := strings.Fields(line)
			if len(parts) == 2 && parts[0] != ipAliasRangeName {
				// Preserve existing alias IPs from other ranges
				aliasArgs = append(aliasArgs, fmt.Sprintf("%s:%s", parts[0], parts[1]))
			}
		}
	}
	
	// Add the new alias IP for this range
	aliasArgs = append(aliasArgs, fmt.Sprintf("%s:%s", ipAliasRangeName, cidr))
	
	// Update the instance with all alias IPs
	cmd = exec.Command("gcloud", "compute", "instances", "network-interfaces", "update", instance,
		"--zone="+zone,
		"--project="+project,
		"--aliases", strings.Join(aliasArgs, ";"),
	)
	output, err = cmd.CombinedOutput()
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

func ipToUint32(ip net.IP) uint32 {
	ip = ip.To4()
	if ip == nil {
		return 0
	}
	return uint32(ip[0])<<24 | uint32(ip[1])<<16 | uint32(ip[2])<<8 | uint32(ip[3])
}

func uint32ToIP(n uint32) net.IP {
	return net.IPv4(byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
}

func (r *AliasIPConfigReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Reconcile all nodes on startup and when nodes are created
	predicate := predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			return true
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			// Only reconcile if the node doesn't have the annotation yet
			if node, ok := e.ObjectNew.(*corev1.Node); ok {
				_, hasAnnotation := node.Annotations[NodeAliasIPAssignedAnnotation]
				return !hasAnnotation
			}
			return false
		},
		DeleteFunc: func(e event.DeleteEvent) bool {
			return false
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
