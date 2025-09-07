/*
Copyright 2024.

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

package controllers

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	networkingv1alpha1 "github.com/yinghli/gcp-loadbalancer-operator/api/v1alpha1"
	"github.com/yinghli/gcp-loadbalancer-operator/pkg/gcp"
)

// LoadBalancerReconciler reconciles a LoadBalancer object
type LoadBalancerReconciler struct {
	client.Client
	Log       logr.Logger
	Scheme    *runtime.Scheme
	GCPClient *gcp.Client
}

//+kubebuilder:rbac:groups=networking.io,resources=loadbalancers,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=networking.io,resources=loadbalancers/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=networking.io,resources=loadbalancers/finalizers,verbs=update
//+kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;update;patch
//+kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
//+kubebuilder:rbac:groups="",resources=nodes,verbs=get;list;watch
//+kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *LoadBalancerReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := r.Log.WithValues("loadbalancer", req.NamespacedName)

	// Fetch the LoadBalancer instance
	lb := &networkingv1alpha1.LoadBalancer{}
	err := r.Get(ctx, req.NamespacedName, lb)
	if err != nil {
		if errors.IsNotFound(err) {
			log.Info("LoadBalancer resource not found. Ignoring since object must be deleted")
			return ctrl.Result{}, nil
		}
		log.Error(err, "Failed to get LoadBalancer")
		return ctrl.Result{}, err
	}

	// Add finalizer for cleanup
	finalizerName := "loadbalancer.networking.io/finalizer"
	if lb.ObjectMeta.DeletionTimestamp.IsZero() {
		// The object is not being deleted, so if it does not have our finalizer,
		// then lets add the finalizer and update the object.
		if !controllerutil.ContainsFinalizer(lb, finalizerName) {
			// Add finalizer with retry on conflict
			if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
				// Get the latest version
				latestLB := &networkingv1alpha1.LoadBalancer{}
				if err := r.Get(ctx, client.ObjectKey{Name: lb.Name, Namespace: lb.Namespace}, latestLB); err != nil {
					return err
				}
				// Add finalizer if not present
				if !controllerutil.ContainsFinalizer(latestLB, finalizerName) {
					controllerutil.AddFinalizer(latestLB, finalizerName)
					return r.Update(ctx, latestLB)
				}
				return nil
			}); err != nil {
				return ctrl.Result{}, err
			}
		}
	} else {
		// The object is being deleted
		if controllerutil.ContainsFinalizer(lb, finalizerName) {
			// our finalizer is present, so lets handle any external dependency
			if err := r.deleteExternalResources(ctx, lb); err != nil {
				// if fail to delete the external dependency here, return with error
				// so that it can be retried
				return ctrl.Result{}, err
			}

			// remove our finalizer from the list and update it.
			if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
				// Get the latest version
				latestLB := &networkingv1alpha1.LoadBalancer{}
				if err := r.Get(ctx, client.ObjectKey{Name: lb.Name, Namespace: lb.Namespace}, latestLB); err != nil {
					return err
				}
				// Remove finalizer
				controllerutil.RemoveFinalizer(latestLB, finalizerName)
				return r.Update(ctx, latestLB)
			}); err != nil {
				return ctrl.Result{}, err
			}
		}
		// Stop reconciliation as the item is being deleted
		return ctrl.Result{}, nil
	}

	// Check if this LoadBalancer is managed by Cilium
	isCiliumManaged := false
	ciliumLBIP := ""
	if lb.Annotations != nil {
		if managed, ok := lb.Annotations["loadbalancer.io/cilium-managed"]; ok && managed == "true" {
			isCiliumManaged = true
			ciliumLBIP = lb.Annotations["loadbalancer.io/cilium-lb-ip"]
			log.Info("LoadBalancer is managed by Cilium", "ciliumIP", ciliumLBIP)
		}
	}

	// Get the service
	service := &corev1.Service{}
	err = r.Get(ctx, client.ObjectKey{
		Name:      lb.Spec.ServiceName,
		Namespace: lb.Spec.ServiceNamespace,
	}, service)
	if err != nil {
		log.Error(err, "Failed to get Service")
		r.updateStatus(ctx, lb, "Error", "", fmt.Sprintf("Service not found: %v", err))
		return ctrl.Result{RequeueAfter: 30 * time.Second}, err
	}

	// For Cilium-managed services, ensure the service has an external IP
	if isCiliumManaged {
		if len(service.Status.LoadBalancer.Ingress) == 0 {
			log.Info("Waiting for Cilium to allocate external IP")
			r.updateStatus(ctx, lb, "Pending", "", "Waiting for Cilium to allocate external IP")
			return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
		}

		// Update ciliumLBIP if it has changed
		for _, ingress := range service.Status.LoadBalancer.Ingress {
			if ingress.IP != "" && ingress.IP != ciliumLBIP {
				ciliumLBIP = ingress.IP
				// Update annotation with retry on conflict
				if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
					// Get the latest version
					latestLB := &networkingv1alpha1.LoadBalancer{}
					if err := r.Get(ctx, client.ObjectKey{Name: lb.Name, Namespace: lb.Namespace}, latestLB); err != nil {
						return err
					}
					// Update annotation
					if latestLB.Annotations == nil {
						latestLB.Annotations = make(map[string]string)
					}
					latestLB.Annotations["loadbalancer.io/cilium-lb-ip"] = ciliumLBIP
					return r.Update(ctx, latestLB)
				}); err != nil {
					log.Error(err, "Failed to update LoadBalancer annotation with new Cilium IP")
				}
			}
		}
	}

	// Get pods for the service
	pods, err := r.getPodsForService(ctx, service)
	if err != nil {
		log.Error(err, "Failed to get pods for service")
		r.updateStatus(ctx, lb, "Error", "", fmt.Sprintf("Failed to get pods: %v", err))
		return ctrl.Result{RequeueAfter: 30 * time.Second}, err
	}

	// Get nodes where pods are running
	nodes, err := r.getNodesForPods(ctx, pods)
	if err != nil {
		log.Error(err, "Failed to get nodes for pods")
		r.updateStatus(ctx, lb, "Error", "", fmt.Sprintf("Failed to get nodes: %v", err))
		return ctrl.Result{RequeueAfter: 30 * time.Second}, err
	}

	// Reconcile GCP resources
	result, err := r.reconcileGCPResources(ctx, lb, service, nodes, isCiliumManaged, ciliumLBIP)
	if err != nil {
		log.Error(err, "Failed to reconcile GCP resources")
		r.updateStatus(ctx, lb, "Error", "", fmt.Sprintf("GCP reconciliation failed: %v", err))
		return ctrl.Result{RequeueAfter: 30 * time.Second}, err
	}

	// Check if result is nil (e.g., during deletion)
	if result == nil {
		log.Info("GCP reconciliation returned nil result, likely during deletion")
		return ctrl.Result{}, nil
	}

	// Update status with success
	// For Cilium-managed LBs, use the Cilium-provided IP
	lbIP := result.PublicIP
	if isCiliumManaged && ciliumLBIP != "" {
		lbIP = ciliumLBIP
	}

	// Determine status message based on LB type
	statusMessage := "LoadBalancer is ready"
	if lb.Spec.LoadBalancerType == "Internal" {
		statusMessage = "Internal LoadBalancer is ready"
	}

	r.updateStatus(ctx, lb, "Ready", lbIP, statusMessage)
	
	// Update status fields with retry on conflict
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		// Get the latest version of the LoadBalancer
		latestLB := &networkingv1alpha1.LoadBalancer{}
		if err := r.Get(ctx, client.ObjectKey{Name: lb.Name, Namespace: lb.Namespace}, latestLB); err != nil {
			return err
		}
		
		// Update the additional status fields
		latestLB.Status.BackendService = result.BackendService
		latestLB.Status.ForwardingRule = result.ForwardingRule
		latestLB.Status.InstanceGroups = result.InstanceGroups
		
		return r.Status().Update(ctx, latestLB)
	}); err != nil {
		log.Error(err, "Failed to update LoadBalancer status")
		return ctrl.Result{}, err
	}

	// Update service with public IP annotation (only for non-Cilium managed services)
	if !isCiliumManaged {
		if service.Annotations == nil {
			service.Annotations = make(map[string]string)
		}
		service.Annotations["loadbalancer.io/public-ip"] = result.PublicIP
		if err := r.Update(ctx, service); err != nil {
			log.Error(err, "Failed to update service annotations")
			// Don't return error as this is not critical
		}
	}

	// Requeue after 60 seconds to ensure state consistency
	return ctrl.Result{RequeueAfter: 60 * time.Second}, nil
}

func (r *LoadBalancerReconciler) reconcileGCPResources(ctx context.Context, lb *networkingv1alpha1.LoadBalancer, service *corev1.Service, nodes []corev1.Node, isCiliumManaged bool, ciliumLBIP string) (*gcp.LoadBalancerResult, error) {
	lbName := fmt.Sprintf("%s-%s", lb.Namespace, lb.Name)

	// Determine if this is an Internal Load Balancer
	isInternalLB := lb.Spec.LoadBalancerType == "Internal"

	// For Cilium-managed LBs, we modify existing resources rather than create new ones
	if isCiliumManaged {
		lbTypeStr := "External"
		if isInternalLB {
			lbTypeStr = "Internal"
		}
		r.Log.Info("Modifying Cilium-managed LoadBalancer resources",
			"loadbalancer", lbName,
			"ciliumIP", ciliumLBIP,
			"type", lbTypeStr)

		// In this mode, we assume Cilium has already created the basic LB infrastructure
		// We only need to ensure additional configurations are applied (firewall rules, tags, etc.)
	}

	// Set default health check values if not specified
	healthCheck := lb.Spec.HealthCheck
	if healthCheck.IntervalSeconds == 0 {
		healthCheck.IntervalSeconds = 10
	}
	if healthCheck.TimeoutSeconds == 0 {
		healthCheck.TimeoutSeconds = 5
	}

	// Create health check only for non-Cilium managed resources
	var hc *gcp.HealthCheck
	var err error
	if !isCiliumManaged {
		// Create or update health check
		hc, err = r.GCPClient.CreateOrUpdateHealthCheck(ctx, gcp.HealthCheckConfig{
			Name:     fmt.Sprintf("%s-health-check", lbName),
			Port:     healthCheck.Port,
			Region:   lb.Spec.Region,
			Interval: healthCheck.IntervalSeconds,
			Timeout:  healthCheck.TimeoutSeconds,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to create health check: %w", err)
		}
	}

	// Create or update unmanaged instance group
	// All nodes for this service should be in the same instance group
	instanceGroups := []string{}
	if len(nodes) > 0 {
		// Collect all node names for the instance group
		nodeNames := make([]string, 0, len(nodes))
		for _, node := range nodes {
			nodeNames = append(nodeNames, node.Name)
		}

		// Create a single instance group for all nodes
		igName := fmt.Sprintf("%s-ig", lbName)
		ig, err := r.GCPClient.CreateOrUpdateInstanceGroup(ctx, gcp.InstanceGroupConfig{
			Name:      igName,
			Zone:      lb.Spec.Zone,
			Instances: nodeNames,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to create instance group: %w", err)
		}
		instanceGroups = append(instanceGroups, ig.Name)
	}

	// Handle backend service differently for Cilium-managed LBs
	var backendService *gcp.BackendService
	var backendServiceName string

	// Determine load balancing scheme
	loadBalancingScheme := "EXTERNAL"
	if isInternalLB {
		loadBalancingScheme = "INTERNAL"
	}

	// Check if we should use Cilium's backend service
	useCiliumBackend := false
	if isCiliumManaged {
		// For Cilium-managed LoadBalancers, try to find and use Cilium's backend service
		r.Log.Info("Finding Cilium-created backend service",
			"service", service.Name,
			"namespace", service.Namespace,
			"type", loadBalancingScheme,
			"lbDeletionTimestamp", lb.DeletionTimestamp,
			"serviceDeletionTimestamp", service.DeletionTimestamp,
			"serviceType", service.Spec.Type)

		ciliumBS, findErr := r.GCPClient.FindCiliumBackendService(ctx, service.Name, service.Namespace, lb.Spec.Region)
		if findErr != nil {
			if isInternalLB {
				// Check if the LoadBalancer or Service is being deleted
				if lb.DeletionTimestamp != nil || service.DeletionTimestamp != nil {
					// During deletion, the backend service might already be gone
					r.Log.Info("Cilium backend service not found during deletion, skipping",
						"service", service.Name,
						"namespace", service.Namespace)
					return nil, nil
				}
				
				// Also check if the service no longer has LoadBalancer type (being deleted/modified)
				if service.Spec.Type != corev1.ServiceTypeLoadBalancer {
					r.Log.Info("Service is no longer LoadBalancer type, skipping",
						"service", service.Name,
						"namespace", service.Namespace,
						"type", service.Spec.Type)
					return nil, nil
				}
				
				// For ILB, this is a critical error - we must use Cilium's backend service
				return nil, fmt.Errorf("failed to find Cilium backend service for ILB: %w", findErr)
			}
			// For External LB, we can create our own backend service
			r.Log.Info("Cilium backend service not found for External LB, will create our own",
				"service", service.Name,
				"namespace", service.Namespace)
			useCiliumBackend = false
		} else {
			r.Log.Info("Found Cilium backend service", "backendService", ciliumBS.Name)

			// Update the Cilium backend service with our instance groups
			if len(instanceGroups) > 0 {
				r.Log.Info("Adding instance groups to Cilium backend service",
					"backendService", ciliumBS.Name,
					"instanceGroups", instanceGroups)

				updateErr := r.GCPClient.UpdateBackendServiceBackends(ctx, ciliumBS.Name, lb.Spec.Region, instanceGroups, lb.Spec.Zone)
				if updateErr != nil {
					// Check if this is a "not found" error
					if strings.Contains(updateErr.Error(), "was not found") {
						if lb.DeletionTimestamp != nil || service.DeletionTimestamp != nil {
							r.Log.Info("Cilium backend service was deleted during update (deletion in progress), skipping",
								"backendService", ciliumBS.Name,
								"service", service.Name,
								"namespace", service.Namespace)
							return nil, nil
						}
						// Even if not marked for deletion, the backend service might have been deleted by Cilium
						r.Log.Info("Cilium backend service was deleted during update, will retry",
							"backendService", ciliumBS.Name,
							"service", service.Name,
							"namespace", service.Namespace,
							"error", updateErr)
						// Return error to retry later
						return nil, fmt.Errorf("Cilium backend service no longer exists: %w", updateErr)
					}
					return nil, fmt.Errorf("failed to update Cilium backend service with instance groups: %w", updateErr)
				}
			}

			backendService = ciliumBS
			backendServiceName = ciliumBS.Name
			useCiliumBackend = true
		}
	}

	// Create our own backend service only if not using Cilium's
	if !useCiliumBackend {
		// For non-Cilium managed LBs, create our own backend service
		// Health check is required for non-Cilium managed resources
		if hc == nil {
			return nil, fmt.Errorf("health check is required for non-Cilium managed backend service")
		}
		var bsErr error
		backendService, bsErr = r.GCPClient.CreateOrUpdateBackendService(ctx, gcp.BackendServiceConfig{
			Name:                fmt.Sprintf("%s-backend", lbName),
			Region:              lb.Spec.Region,
			HealthCheck:         hc.SelfLink,
			InstanceGroups:      instanceGroups,
			Protocol:            "TCP",
			Zone:                lb.Spec.Zone,
			LoadBalancingScheme: loadBalancingScheme,
		})
		if bsErr != nil {
			return nil, fmt.Errorf("failed to create backend service: %w", bsErr)
		}
		backendServiceName = backendService.Name
	}

	// Create or update forwarding rule
	var forwardingRule *gcp.ForwardingRule
	var forwardingRuleName string

	if !isCiliumManaged {
		// Only create forwarding rule for non-Cilium managed LBs
		ports := []string{}
		for _, port := range lb.Spec.Ports {
			ports = append(ports, fmt.Sprintf("%d", port.Port))
		}

		// Configure forwarding rule based on load balancer type
		frConfig := gcp.ForwardingRuleConfig{
			Name:                fmt.Sprintf("%s-forwarding-rule", lbName),
			Region:              lb.Spec.Region,
			BackendService:      backendService.SelfLink,
			Ports:               ports,
			LoadBalancingScheme: loadBalancingScheme,
			Network:             lb.Spec.Network,
		}

		// For Internal LB, add subnetwork configuration
		if isInternalLB && lb.Spec.Subnetwork != "" {
			frConfig.Subnetwork = lb.Spec.Subnetwork
		}

		var frErr error
		forwardingRule, frErr = r.GCPClient.CreateOrUpdateForwardingRule(ctx, frConfig)
		if frErr != nil {
			return nil, fmt.Errorf("failed to create forwarding rule: %w", frErr)
		}
		forwardingRuleName = forwardingRule.Name
	} else {
		// For Cilium-managed LBs, find the existing forwarding rule created by Cilium
		r.Log.Info("Finding Cilium-created forwarding rule",
			"service", service.Name,
			"namespace", service.Namespace)

		ciliumFR, frErr := r.GCPClient.FindCiliumForwardingRule(ctx, service.Name, service.Namespace, lb.Spec.Region)
		if frErr != nil {
			r.Log.Info("Cilium forwarding rule not found, using IP for status only",
				"service", service.Name,
				"namespace", service.Namespace,
				"error", frErr)
			// If we can't find the forwarding rule, create a dummy object for status reporting
			forwardingRule = &gcp.ForwardingRule{
				Name:      fmt.Sprintf("%s-cilium-forwarding-rule", lbName),
				IPAddress: ciliumLBIP,
			}
			forwardingRuleName = forwardingRule.Name
		} else {
			r.Log.Info("Found Cilium forwarding rule",
				"forwardingRule", ciliumFR.Name,
				"backendService", ciliumFR.BackendService)

			// Use the found Cilium forwarding rule
			forwardingRule = ciliumFR
			forwardingRuleName = ciliumFR.Name

			// Important: The Cilium forwarding rule should already be pointing to the Cilium backend service
			// We've already updated that backend service with our instance groups above
			// So no additional action is needed here
		}
	}

	// Create firewall rules (not needed for ILB as traffic is already within VPC)
	// For ILB, we might want to skip firewall rules or handle them differently
	sourceRanges := lb.Spec.FirewallRules.SourceRanges
	if len(sourceRanges) == 0 {
		if isInternalLB {
			// For ILB, default to allowing traffic from within the VPC
			sourceRanges = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}
		} else {
			sourceRanges = []string{"0.0.0.0/0"}
		}
	}

	// Get network from nodes instead of using default or spec
	network := lb.Spec.Network
	if network == "" {
		// Auto-detect network from the first node
		if len(nodes) > 0 {
			detectedNetwork, err := r.GCPClient.GetNodeNetwork(ctx, nodes[0].Name, lb.Spec.Zone)
			if err != nil {
				// Log the error but continue with trying to use spec or fallback
				r.Log.Error(err, "Failed to auto-detect network from node, will try spec or default",
					"node", nodes[0].Name, "zone", lb.Spec.Zone)
				// If auto-detection fails and no network is specified, return error
				return nil, fmt.Errorf("failed to auto-detect network from node %s and no network specified in spec: %w", nodes[0].Name, err)
			}
			network = detectedNetwork
			r.Log.Info("Auto-detected network from node", "node", nodes[0].Name, "network", network)
		} else {
			// No nodes available to detect network from
			return nil, fmt.Errorf("no nodes available to auto-detect network and no network specified in spec")
		}
	}

	for _, port := range lb.Spec.Ports {
		_, fwErr := r.GCPClient.CreateOrUpdateFirewallRule(ctx, gcp.FirewallRuleConfig{
			Name:         fmt.Sprintf("%s-allow-%d", lbName, port.Port),
			Network:      network,
			SourceRanges: sourceRanges,
			Tags:         lb.Spec.FirewallRules.Tags,
			Ports:        []string{fmt.Sprintf("%d", port.NodePort)},
			Protocol:     port.Protocol,
		})
		if fwErr != nil {
			return nil, fmt.Errorf("failed to create firewall rule for port %d: %w", port.Port, fwErr)
		}
	}

	// Return result with appropriate IP based on management type
	publicIP := forwardingRule.IPAddress
	if isCiliumManaged && ciliumLBIP != "" {
		publicIP = ciliumLBIP
	}

	return &gcp.LoadBalancerResult{
		PublicIP:       publicIP,
		BackendService: backendServiceName,
		ForwardingRule: forwardingRuleName,
		InstanceGroups: instanceGroups,
	}, nil
}

func (r *LoadBalancerReconciler) deleteExternalResources(ctx context.Context, lb *networkingv1alpha1.LoadBalancer) error {
	lbName := fmt.Sprintf("%s-%s", lb.Namespace, lb.Name)
	return r.GCPClient.DeleteLoadBalancer(ctx, lbName, lb.Spec.Zone)
}

func (r *LoadBalancerReconciler) getPodsForService(ctx context.Context, service *corev1.Service) ([]corev1.Pod, error) {
	podList := &corev1.PodList{}
	listOpts := []client.ListOption{
		client.InNamespace(service.Namespace),
		client.MatchingLabels(service.Spec.Selector),
	}
	if err := r.List(ctx, podList, listOpts...); err != nil {
		return nil, err
	}

	// Filter only running pods
	var runningPods []corev1.Pod
	for _, pod := range podList.Items {
		if pod.Status.Phase == corev1.PodRunning {
			runningPods = append(runningPods, pod)
		}
	}
	return runningPods, nil
}

func (r *LoadBalancerReconciler) getNodesForPods(ctx context.Context, pods []corev1.Pod) ([]corev1.Node, error) {
	nodeMap := make(map[string]bool)
	var nodes []corev1.Node

	for _, pod := range pods {
		if pod.Spec.NodeName != "" && !nodeMap[pod.Spec.NodeName] {
			node := &corev1.Node{}
			err := r.Get(ctx, types.NamespacedName{Name: pod.Spec.NodeName}, node)
			if err != nil {
				return nil, fmt.Errorf("failed to get node %s: %w", pod.Spec.NodeName, err)
			}
			nodes = append(nodes, *node)
			nodeMap[pod.Spec.NodeName] = true
		}
	}
	return nodes, nil
}

func (r *LoadBalancerReconciler) updateStatus(ctx context.Context, lb *networkingv1alpha1.LoadBalancer, state, publicIP, message string) {
	// Skip status update if object is being deleted
	if lb.DeletionTimestamp != nil {
		r.Log.V(1).Info("Skipping status update for LoadBalancer being deleted", "name", lb.Name)
		return
	}

	lb.Status.State = state
	lb.Status.PublicIP = publicIP
	lb.Status.LastUpdated = metav1.Now()

	// Update conditions
	condition := metav1.Condition{
		Type:               "Ready",
		Status:             metav1.ConditionFalse,
		LastTransitionTime: metav1.Now(),
		Reason:             state,
		Message:            message,
	}

	if state == "Ready" {
		condition.Status = metav1.ConditionTrue
	}

	// Find and update existing condition or append new one
	found := false
	for i, c := range lb.Status.Conditions {
		if c.Type == condition.Type {
			lb.Status.Conditions[i] = condition
			found = true
			break
		}
	}
	if !found {
		lb.Status.Conditions = append(lb.Status.Conditions, condition)
	}

	// Attempt to update status with retry on conflict
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		// Get the latest version of the LoadBalancer
		latestLB := &networkingv1alpha1.LoadBalancer{}
		if err := r.Get(ctx, client.ObjectKey{Name: lb.Name, Namespace: lb.Namespace}, latestLB); err != nil {
			// If the object no longer exists, skip the update
			if errors.IsNotFound(err) {
				return nil
			}
			return err
		}

		// Check if it's being deleted
		if latestLB.DeletionTimestamp != nil {
			return nil
		}

		// Update the status on the latest version
		latestLB.Status = lb.Status
		return r.Status().Update(ctx, latestLB)
	}); err != nil {
		r.Log.Error(err, "Failed to update LoadBalancer status after retries")
	}
}

// SetupWithManager sets up the controller with the Manager.
func (r *LoadBalancerReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&networkingv1alpha1.LoadBalancer{}).
		Owns(&corev1.Service{}).
		Complete(r)
}
