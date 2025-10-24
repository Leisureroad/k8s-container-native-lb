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

package controller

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
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	networkingv1alpha1 "asia-southeast1-docker.pkg.dev/flius-vpc-3/flius-k8s-repo/k8s-lb-operator/api/networking/v1alpha1"
	"asia-southeast1-docker.pkg.dev/flius-vpc-3/flius-k8s-repo/k8s-lb-operator/pkg/gcp"
)

// LoadBalancerReconciler reconciles a LoadBalancer object
type LoadBalancerReconciler struct {
	client.Client
	Log                  logr.Logger
	Scheme               *runtime.Scheme
	GCPClient            *gcp.Client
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
			controllerutil.AddFinalizer(lb, finalizerName)
			if err := r.Update(ctx, lb); err != nil {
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
			controllerutil.RemoveFinalizer(lb, finalizerName)
			if err := r.Update(ctx, lb); err != nil {
				return ctrl.Result{}, err
			}
		}
		// Stop reconciliation as the item is being deleted
		return ctrl.Result{}, nil
	}

	// All LoadBalancers must be managed by Cilium
	if lb.Annotations == nil || lb.Annotations["loadbalancer.io/cilium-managed"] != "true" {
		err := fmt.Errorf("LoadBalancer must be managed by Cilium (missing or incorrect cilium-managed annotation)")
		log.Error(err, "Invalid LoadBalancer configuration")
		r.updateStatus(ctx, lb, "Error", "", err.Error())
		return ctrl.Result{}, err
	}

	ciliumLBIP := lb.Annotations["loadbalancer.io/cilium-lb-ip"]
	log.Info("LoadBalancer is managed by Cilium", "ciliumIP", ciliumLBIP)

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

	// Ensure the service has an external/internal IP allocated by Cilium
	if len(service.Status.LoadBalancer.Ingress) == 0 {
		log.Info("Waiting for Cilium to allocate IP")
		r.updateStatus(ctx, lb, "Pending", "", "Waiting for Cilium to allocate IP")
		return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
	}

	// Update ciliumLBIP if it has changed
	for _, ingress := range service.Status.LoadBalancer.Ingress {
		if ingress.IP != "" && ingress.IP != ciliumLBIP {
			ciliumLBIP = ingress.IP
			lb.Annotations["loadbalancer.io/cilium-lb-ip"] = ciliumLBIP
			if err := r.Update(ctx, lb); err != nil {
				log.Error(err, "Failed to update LoadBalancer annotation with new Cilium IP")
				return ctrl.Result{RequeueAfter: 5 * time.Second}, err
			}
			// After updating, refetch the object to get the latest version
			if err := r.Get(ctx, req.NamespacedName, lb); err != nil {
				log.Error(err, "Failed to refetch LoadBalancer after annotation update")
				return ctrl.Result{RequeueAfter: 5 * time.Second}, err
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
	result, err := r.reconcileGCPResources(ctx, lb, service, nodes, ciliumLBIP)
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
	// Always use the Cilium-provided IP
	lbIP := ciliumLBIP
	if lbIP == "" && result != nil {
		lbIP = result.PublicIP
	}

	// Determine status message based on LB type
	statusMessage := "LoadBalancer is ready"
	if lb.Spec.LoadBalancerType == "Internal" {
		statusMessage = "Internal LoadBalancer is ready"
	}

	// updateStatus will handle the actual status update, including retry logic
	// Pass the result fields separately to avoid stale object issues
	r.updateStatusWithResult(ctx, lb, "Ready", lbIP, statusMessage, result)

	// No need to update service annotations as Cilium manages the IP allocation

	// Requeue after 60 seconds to ensure state consistency
	return ctrl.Result{RequeueAfter: 60 * time.Second}, nil
}

func (r *LoadBalancerReconciler) reconcileGCPResources(ctx context.Context, lb *networkingv1alpha1.LoadBalancer, service *corev1.Service, nodes []corev1.Node, ciliumLBIP string) (*gcp.LoadBalancerResult, error) {
	lbName := fmt.Sprintf("%s-%s", lb.Namespace, lb.Name)

	// Determine if this is an Internal Load Balancer
	isInternalLB := lb.Spec.LoadBalancerType == "Internal"

	lbTypeStr := "External"
	if isInternalLB {
		lbTypeStr = "Internal"
	}
	r.Log.Info("Modifying Cilium-managed LoadBalancer resources",
		"loadbalancer", fmt.Sprintf("%s/%s", lb.Namespace, lb.Name),
		"ciliumIP", ciliumLBIP,
		"type", lbTypeStr)

	// Create or update shared instance groups
	// Nodes are grouped by zone and share instance groups across services
	instanceGroups := []string{}
	if len(nodes) > 0 {
		// Convert nodes to NodeInfo with zone information and check for MIG membership
		nodeInfos := make([]gcp.NodeInfo, 0, len(nodes))
		allNodesInMIG := true  // Track if all nodes are MIG-managed
		for _, node := range nodes {
			// Parse zone and instance name from provider ID
			if node.Spec.ProviderID != "" {
				zone, instanceName, err := gcp.ParseProviderID(node.Spec.ProviderID)
				if err != nil {
					r.Log.Error(err, "Failed to parse provider ID for node", "node", node.Name, "providerID", node.Spec.ProviderID)
					// Skip this node if we can't determine its zone
					continue
				}

				// Check if this instance belongs to a managed instance group
				migName, err := r.GCPClient.GetInstanceManagedInstanceGroup(ctx, instanceName, zone)
				if err != nil {
					r.Log.Error(err, "Failed to check MIG membership for instance", "instance", instanceName, "zone", zone)
					// Continue without MIG info if check fails
				}

				if migName != "" {
					r.Log.Info("Instance belongs to managed instance group", "instance", instanceName, "mig", migName)
				} else {
					// At least one node is NOT in a MIG
					allNodesInMIG = false
				}

				nodeInfos = append(nodeInfos, gcp.NodeInfo{
					Name:                 node.Name,
					Zone:                 zone,
					ManagedInstanceGroup: migName,
				})
			} else {
				// If no provider ID, try to use the LoadBalancer's zone as fallback
				r.Log.Info("Node has no provider ID, using LoadBalancer zone", "node", node.Name, "zone", lb.Spec.Zone)
				// Without provider ID, we can't determine MIG membership
				allNodesInMIG = false
				nodeInfos = append(nodeInfos, gcp.NodeInfo{
					Name: node.Name,
					Zone: lb.Spec.Zone,
					// No MIG info available without provider ID
				})
			}
		}

		// NEW USE CASE: If ALL nodes are MIG-managed and Cilium is handling everything, skip operator intervention
		if allNodesInMIG && len(nodeInfos) > 0 {
			// Check if all nodes have MIG info
			allHaveMIGInfo := true
			for _, nodeInfo := range nodeInfos {
				if nodeInfo.ManagedInstanceGroup == "" {
					allHaveMIGInfo = false
					break
				}
			}
			
			if allHaveMIGInfo {
				r.Log.Info("All nodes are managed by instance groups and Cilium is managing the LoadBalancer",
					"loadbalancer", fmt.Sprintf("%s/%s", lb.Namespace, lb.Name),
					"nodeCount", len(nodeInfos),
					"action", "Skipping operator intervention to avoid conflicts")
				
				// Return a minimal result with just the Cilium-provided IP
				// The operator will not create or modify any GCP resources
				return &gcp.LoadBalancerResult{
					PublicIP:       ciliumLBIP,
					BackendService: "cilium-managed",
					ForwardingRule: "cilium-managed",
					InstanceGroups: []string{"cilium-managed"},
				}, nil
			}
		}

		// Get or create shared instance groups (will use MIGs where available)
		var err error
		instanceGroups, err = r.GCPClient.GetOrCreateSharedInstanceGroups(ctx, nodeInfos)
		if err != nil {
			return nil, fmt.Errorf("failed to ensure shared instance groups: %w", err)
		}

		// Register this service's usage of the instance groups
		serviceKey := fmt.Sprintf("%s/%s", lb.Namespace, lb.Name)
		r.GCPClient.RegisterServiceUsage(serviceKey, instanceGroups)
	}

	// Handle backend service - create our own backend service with managed instance groups
	var backendServiceName string

	// Determine load balancing scheme
	loadBalancingScheme := "EXTERNAL"
	if isInternalLB {
		loadBalancingScheme = "INTERNAL"
	}

	// Check if Cilium backend service exists
	r.Log.Info("Checking for Cilium-created backend service",
		"service", service.Name,
		"namespace", service.Namespace,
		"type", loadBalancingScheme)

	ciliumBS, findErr := r.GCPClient.FindCiliumBackendService(ctx, service.Name, service.Namespace, lb.Spec.Region)
	
	// Check if we should use Cilium's backend service when all nodes are MIG-managed
	shouldUseCiliumBackend := false
	if findErr == nil && ciliumBS != nil {
		// Check if all instance groups are MIGs (not unmanaged groups)
		allAreMIGs := true
		for _, ig := range instanceGroups {
			// Unmanaged instance groups typically start with "k8s-ig-"
			if strings.HasPrefix(ig, "k8s-ig-") {
				allAreMIGs = false
				break
			}
		}
		
		if allAreMIGs && len(instanceGroups) > 0 {
			// All nodes are in MIGs and Cilium has a backend service
			// We should NOT create our own backend service as it will conflict
			r.Log.Info("All nodes are MIG-managed and Cilium has backend service, using Cilium's setup",
				"ciliumBackendService", ciliumBS.Name,
				"managedInstanceGroups", instanceGroups)
			shouldUseCiliumBackend = true
			backendServiceName = ciliumBS.Name
		} else {
			// Some nodes are not in MIGs, we need to create our own backend service
			r.Log.Info("Found Cilium backend service, but will create our own",
				"ciliumBackendService", ciliumBS.Name,
				"reason", "Not all nodes are MIG-managed")
		}
	}
	
	if !shouldUseCiliumBackend {
		// Create our own backend service name
		backendServiceName = fmt.Sprintf("%s-backend", lbName)
		
		// Create or update our own backend service with managed instance groups
		r.Log.Info("Creating/updating backend service with managed instance groups",
			"backendService", backendServiceName,
			"instanceGroups", instanceGroups)

		// Create health check for our backend service
		healthCheckName := fmt.Sprintf("%s-health-check", lbName)
	
	// Get first port for health check
	var healthCheckPort int32 = 80
	if len(lb.Spec.Ports) > 0 {
		healthCheckPort = lb.Spec.Ports[0].NodePort
		if healthCheckPort == 0 {
			// If NodePort is not set, use the service port
			healthCheckPort = lb.Spec.Ports[0].Port
		}
	}
	
	// Create health check - regional for regional backend service
	_, hcErr := r.GCPClient.CreateOrUpdateHealthCheck(ctx, gcp.HealthCheckConfig{
		Name:     healthCheckName,
		Port:     healthCheckPort,
		Region:   lb.Spec.Region,
		Interval: 10,
		Timeout:  5,
	})
	if hcErr != nil {
		r.Log.Error(hcErr, "Failed to create health check, continuing anyway")
		// Continue without health check - not critical
	}

	// Create backend service configuration
	protocol := "TCP"
	if len(lb.Spec.Ports) > 0 && lb.Spec.Ports[0].Protocol == "UDP" {
		protocol = "UDP"
	}

	backendServiceConfig := gcp.BackendServiceConfig{
		Name:                backendServiceName,
		Protocol:            protocol,
		HealthCheck:         healthCheckName,
		Region:              lb.Spec.Region,
		Zone:                lb.Spec.Zone,
		LoadBalancingScheme: loadBalancingScheme,
		InstanceGroups:      instanceGroups,
	}

	// Create or update our backend service
	_, bsErr := r.GCPClient.CreateOrUpdateBackendService(ctx, backendServiceConfig)
	if bsErr != nil {
		// If creation fails, try to update existing backend service with instance groups
		r.Log.Info("Failed to create backend service, trying to update with instance groups",
			"error", bsErr)
		
		// Try to add instance groups to existing backend service
		if len(instanceGroups) > 0 {
			updateErr := r.GCPClient.UpdateBackendServiceBackends(ctx, backendServiceName, lb.Spec.Region, instanceGroups, lb.Spec.Zone)
			if updateErr != nil {
				r.Log.Error(updateErr, "Failed to update backend service with instance groups")
				// Don't fail completely - continue with what we have
			}
		}
	}
		
	r.Log.Info("Backend service configured with managed instance groups",
		"backendService", backendServiceName,
		"instanceGroups", instanceGroups)
	}

	// Get network from nodes first, as we'll need it for forwarding rule
	network := lb.Spec.Network
	if network == "" {
		// Auto-detect network from the first node
		if len(nodes) > 0 {
			// Parse provider ID to get actual instance name
			var instanceName string
			var zone string
			if nodes[0].Spec.ProviderID != "" {
				var parseErr error
				zone, instanceName, parseErr = gcp.ParseProviderID(nodes[0].Spec.ProviderID)
				if parseErr != nil {
					r.Log.Error(parseErr, "Failed to parse provider ID for node", "node", nodes[0].Name, "providerID", nodes[0].Spec.ProviderID)
					// Fall back to using node name and spec zone
					instanceName = nodes[0].Name
					zone = lb.Spec.Zone
				}
			} else {
				// No provider ID, use node name and spec zone
				instanceName = nodes[0].Name
				zone = lb.Spec.Zone
			}

			detectedNetwork, err := r.GCPClient.GetNodeNetwork(ctx, instanceName, zone)
			if err != nil {
				// Log the error but continue with trying to use spec or fallback
				r.Log.Error(err, "Failed to auto-detect network from node, will try spec or default",
					"node", nodes[0].Name, "instance", instanceName, "zone", zone)
				// If auto-detection fails and no network is specified, return error
				return nil, fmt.Errorf("failed to auto-detect network from node %s and no network specified in spec: %w", nodes[0].Name, err)
			}
			network = detectedNetwork
			r.Log.Info("Auto-detected network from node", "node", nodes[0].Name, "instance", instanceName, "network", network)
		} else {
			// No nodes available to detect network from
			return nil, fmt.Errorf("no nodes available to auto-detect network and no network specified in spec")
		}
	}

	// Create or find forwarding rule
	var forwardingRule *gcp.ForwardingRule
	var forwardingRuleName string

	// First check if Cilium created a forwarding rule
	r.Log.Info("Checking for Cilium-created forwarding rule",
		"service", service.Name,
		"namespace", service.Namespace)

	ciliumFR, frErr := r.GCPClient.FindCiliumForwardingRule(ctx, service.Name, service.Namespace, lb.Spec.Region)
	if frErr == nil && ciliumFR != nil {
		r.Log.Info("Found Cilium forwarding rule, will create our own",
			"ciliumForwardingRule", ciliumFR.Name,
			"ciliumBackendService", ciliumFR.BackendService)
		
		// Use Cilium's IP but create our own forwarding rule pointing to our backend service
		forwardingRuleName = fmt.Sprintf("%s-forwarding-rule", lbName)
		
		// Extract ports for forwarding rule
		var ports []string
		for _, port := range lb.Spec.Ports {
			ports = append(ports, fmt.Sprintf("%d", port.Port))
		}
		
		// Create forwarding rule configuration
		frConfig := gcp.ForwardingRuleConfig{
			Name:                forwardingRuleName,
			BackendService:      backendServiceName, // Use our backend service
			Ports:               ports,
			Region:              lb.Spec.Region,
			LoadBalancingScheme: loadBalancingScheme,
		}
		
		// For Internal Load Balancer, add network and subnetwork
		if isInternalLB {
			frConfig.Network = network
			// Add subnet for internal load balancer (required for custom subnet mode)
			if lb.Spec.Subnetwork != "" {
				frConfig.Subnetwork = lb.Spec.Subnetwork
			}
		}
		
		// Create our forwarding rule
		newFR, createErr := r.GCPClient.CreateOrUpdateForwardingRule(ctx, frConfig)
		if createErr != nil {
			r.Log.Error(createErr, "Failed to create forwarding rule, using Cilium IP for status",
				"forwardingRule", forwardingRuleName)
			// If we can't create forwarding rule, at least report the IP
			forwardingRule = &gcp.ForwardingRule{
				Name:      forwardingRuleName,
				IPAddress: ciliumLBIP,
			}
		} else {
			forwardingRule = newFR
			r.Log.Info("Created forwarding rule pointing to our backend service",
				"forwardingRule", forwardingRuleName,
				"backendService", backendServiceName)
		}
	} else {
		r.Log.Info("No Cilium forwarding rule found, creating our own",
			"service", service.Name,
			"namespace", service.Namespace)
		
		// Create our own forwarding rule
		forwardingRuleName = fmt.Sprintf("%s-forwarding-rule", lbName)
		
		// Extract ports for forwarding rule
		var ports []string
		for _, port := range lb.Spec.Ports {
			ports = append(ports, fmt.Sprintf("%d", port.Port))
		}
		
		// Create forwarding rule configuration
		frConfig := gcp.ForwardingRuleConfig{
			Name:                forwardingRuleName,
			BackendService:      backendServiceName,
			Ports:               ports,
			Region:              lb.Spec.Region,
			LoadBalancingScheme: loadBalancingScheme,
		}
		
		// For Internal Load Balancer, add network and subnetwork
		if isInternalLB {
			frConfig.Network = network
			// Add subnet for internal load balancer (required for custom subnet mode)
			if lb.Spec.Subnetwork != "" {
				frConfig.Subnetwork = lb.Spec.Subnetwork
			}
		}
		
		// Create forwarding rule
		newFR, createErr := r.GCPClient.CreateOrUpdateForwardingRule(ctx, frConfig)
		if createErr != nil {
			r.Log.Error(createErr, "Failed to create forwarding rule")
			// Use Cilium IP if available
			forwardingRule = &gcp.ForwardingRule{
				Name:      forwardingRuleName,
				IPAddress: ciliumLBIP,
			}
		} else {
			forwardingRule = newFR
			forwardingRuleName = newFR.Name
			r.Log.Info("Created forwarding rule",
				"forwardingRule", forwardingRuleName,
				"backendService", backendServiceName)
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

	// Return result with Cilium-provided IP
	publicIP := ciliumLBIP
	if publicIP == "" && forwardingRule != nil {
		publicIP = forwardingRule.IPAddress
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
	
	// Unregister this service's usage of instance groups
	serviceKey := fmt.Sprintf("%s/%s", lb.Namespace, lb.Name)
	r.GCPClient.UnregisterServiceUsage(serviceKey)
	
	// Note: We don't delete the managed instance groups as they are managed by GKE
	// We only delete the resources we created (backend service, forwarding rule, health check, firewall rules)
	
	return r.GCPClient.DeleteLoadBalancer(ctx, lbName)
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

func (r *LoadBalancerReconciler) updateStatusWithResult(ctx context.Context, lb *networkingv1alpha1.LoadBalancer, state, publicIP, message string, result *gcp.LoadBalancerResult) {
	// Retry logic for status update to handle conflicts
	maxRetries := 3
	for i := 0; i < maxRetries; i++ {
		// Get the latest version of the resource
		latestLB := &networkingv1alpha1.LoadBalancer{}
		if err := r.Get(ctx, client.ObjectKeyFromObject(lb), latestLB); err != nil {
			if errors.IsNotFound(err) {
				// Object was deleted, don't try to update status
				r.Log.Info("LoadBalancer not found during status update, likely deleted")
				return
			}
			r.Log.Error(err, "Failed to get latest LoadBalancer for status update")
			return
		}

		// Don't update status if object is being deleted
		if !latestLB.ObjectMeta.DeletionTimestamp.IsZero() {
			r.Log.Info("LoadBalancer is being deleted, skipping status update")
			return
		}

		// Update status fields
		latestLB.Status.State = state
		latestLB.Status.PublicIP = publicIP
		latestLB.Status.LastUpdated = metav1.Now()

		// Update fields from result if provided
		if result != nil {
			latestLB.Status.BackendService = result.BackendService
			latestLB.Status.ForwardingRule = result.ForwardingRule
			latestLB.Status.InstanceGroups = result.InstanceGroups
		}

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
		for j, c := range latestLB.Status.Conditions {
			if c.Type == condition.Type {
				latestLB.Status.Conditions[j] = condition
				found = true
				break
			}
		}
		if !found {
			latestLB.Status.Conditions = append(latestLB.Status.Conditions, condition)
		}

		// Attempt to update status
		err := r.Status().Update(ctx, latestLB)
		if err == nil {
			// Success - update the original object's status to reflect the change
			lb.Status = latestLB.Status
			return
		}

		if errors.IsConflict(err) && i < maxRetries-1 {
			// Conflict error and we have retries left, try again
			r.Log.Info("Status update conflict, retrying", "attempt", i+1)
			time.Sleep(time.Millisecond * 100 * time.Duration(i+1))
			continue
		}

		// Other error or no more retries
		r.Log.Error(err, "Failed to update LoadBalancer status", "attempt", i+1)
		return
	}
}

func (r *LoadBalancerReconciler) updateStatus(ctx context.Context, lb *networkingv1alpha1.LoadBalancer, state, publicIP, message string) {
	r.updateStatusWithResult(ctx, lb, state, publicIP, message, nil)
}

// SetupWithManager sets up the controller with the Manager.
func (r *LoadBalancerReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&networkingv1alpha1.LoadBalancer{}).
		Owns(&corev1.Service{}).
		Complete(r)
}
