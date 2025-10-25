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
		if errors.IsNotFound(err) {
			// Service was deleted - trigger cleanup of LoadBalancer CR
			log.Info("Service was deleted, cleaning up LoadBalancer resources")

			// Delete the LoadBalancer CR which will trigger finalizer cleanup
			if err := r.Delete(ctx, lb); err != nil && !errors.IsNotFound(err) {
				log.Error(err, "Failed to delete LoadBalancer CR")
				return ctrl.Result{}, err
			}

			return ctrl.Result{}, nil
		}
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
	// Determine if this is an Internal Load Balancer
	isInternalLB := lb.Spec.LoadBalancerType == "Internal"

	lbTypeStr := "External"
	if isInternalLB {
		lbTypeStr = "Internal"
	}
	r.Log.Info("Reconciling LoadBalancer with Cilium",
		"loadbalancer", fmt.Sprintf("%s/%s", lb.Namespace, lb.Name),
		"ciliumIP", ciliumLBIP,
		"type", lbTypeStr)

	// NEW LOGIC: Check if k8s-ig-* unmanaged instance groups exist
	// If k8s-ig-* exists → Cilium manages everything (do nothing)
	// If k8s-ig-* does NOT exist → Operator creates instance groups and updates Cilium's backend service

	hasUnmanagedIGs, err := r.GCPClient.HasUnmanagedInstanceGroups(ctx)
	r.Log.Info("Checked for unmanaged instance groups (k8s-ig-*)",
		"loadbalancer", fmt.Sprintf("%s/%s", lb.Namespace, lb.Name),
		"hasUnmanagedIGs", hasUnmanagedIGs,
		"error", err)

	if err != nil {
		r.Log.Error(err, "Failed to check for unmanaged instance groups, will attempt to create them")
	}

	if hasUnmanagedIGs {
		r.Log.Info("Cilium manages everything (k8s-ig-* instance groups exist), operator skips all resource creation",
			"loadbalancer", fmt.Sprintf("%s/%s", lb.Namespace, lb.Name))

		// Cilium is managing everything - return minimal result
		return &gcp.LoadBalancerResult{
			PublicIP:       ciliumLBIP,
			BackendService: "cilium-managed",
			ForwardingRule: "cilium-managed",
			InstanceGroups: []string{"cilium-managed"},
		}, nil
	}

	// k8s-ig-* does NOT exist - operator needs to create instance groups and update Cilium's backend service
	r.Log.Info("No k8s-ig-* instance groups found, operator will create them and update Cilium's backend service",
		"loadbalancer", fmt.Sprintf("%s/%s", lb.Namespace, lb.Name))

	// Create unmanaged instance groups for nodes
	instanceGroups := []string{}
	if len(nodes) == 0 {
		r.Log.Info("No nodes available, cannot create instance groups")
		return nil, fmt.Errorf("no nodes available to create instance groups")
	}

	// Convert nodes to NodeInfo with zone information
	nodeInfos := make([]gcp.NodeInfo, 0, len(nodes))
	for _, node := range nodes {
		// Parse zone from provider ID
		if node.Spec.ProviderID != "" {
			zone, _, err := gcp.ParseProviderID(node.Spec.ProviderID)
			if err != nil {
				r.Log.Error(err, "Failed to parse provider ID for node", "node", node.Name, "providerID", node.Spec.ProviderID)
				// Skip this node if we can't determine its zone
				continue
			}

			nodeInfos = append(nodeInfos, gcp.NodeInfo{
				Name: node.Name,
				Zone: zone,
			})
		} else {
			// If no provider ID, try to use the LoadBalancer's zone as fallback
			r.Log.Info("Node has no provider ID, using LoadBalancer zone", "node", node.Name, "zone", lb.Spec.Zone)
			nodeInfos = append(nodeInfos, gcp.NodeInfo{
				Name: node.Name,
				Zone: lb.Spec.Zone,
			})
		}
	}

	// Create unmanaged instance groups
	r.Log.Info("Creating unmanaged instance groups for nodes",
		"loadbalancer", fmt.Sprintf("%s/%s", lb.Namespace, lb.Name),
		"nodeCount", len(nodeInfos))

	instanceGroups, err = r.GCPClient.GetOrCreateSharedInstanceGroups(ctx, nodeInfos)
	if err != nil {
		return nil, fmt.Errorf("failed to create instance groups: %w", err)
	}

	// Register this service's usage of the instance groups
	serviceKey := fmt.Sprintf("%s/%s", lb.Namespace, lb.Name)
	r.GCPClient.RegisterServiceUsage(serviceKey, instanceGroups)

	r.Log.Info("Created instance groups", "instanceGroups", instanceGroups)

	// Find Cilium's backend service
	ciliumBackendService, err := r.GCPClient.FindCiliumBackendService(ctx, service.Name, service.Namespace, lb.Spec.Region)
	if err != nil {
		// Cilium backend service doesn't exist yet (or was deleted)
		// This can happen if:
		// 1. Service was just created and Cilium hasn't created backend service yet
		// 2. Service is being deleted and Cilium already deleted backend service
		r.Log.Info("Cilium backend service not found, will retry",
			"service", fmt.Sprintf("%s/%s", service.Namespace, service.Name),
			"error", err.Error())

		// Return success with cilium-managed status - we'll retry on next reconcile
		return &gcp.LoadBalancerResult{
			PublicIP:       ciliumLBIP,
			BackendService: "cilium-creating",
			ForwardingRule: "cilium-creating",
			InstanceGroups: instanceGroups,
		}, nil
	}

	r.Log.Info("Found Cilium backend service",
		"backendService", ciliumBackendService.Name,
		"loadbalancer", fmt.Sprintf("%s/%s", lb.Namespace, lb.Name))

	// Update Cilium's backend service with operator-created instance groups
	err = r.GCPClient.UpdateBackendServiceBackends(ctx, ciliumBackendService.Name, lb.Spec.Region, instanceGroups, lb.Spec.Zone)
	if err != nil {
		r.Log.Error(err, "Failed to update Cilium backend service with instance groups")
		return nil, fmt.Errorf("failed to update backend service with instance groups: %w", err)
	}

	r.Log.Info("Successfully updated Cilium backend service with operator-created instance groups",
		"backendService", ciliumBackendService.Name,
		"instanceGroups", instanceGroups)

	// Return result
	return &gcp.LoadBalancerResult{
		PublicIP:       ciliumLBIP,
		BackendService: ciliumBackendService.Name,
		ForwardingRule: "cilium-managed",
		InstanceGroups: instanceGroups,
	}, nil
}

func (r *LoadBalancerReconciler) deleteExternalResources(ctx context.Context, lb *networkingv1alpha1.LoadBalancer) error {
	serviceKey := fmt.Sprintf("%s/%s", lb.Namespace, lb.Name)

	// Get the instance groups this service was using
	instanceGroups := r.GCPClient.GetServiceInstanceGroups(serviceKey)

	// Unregister this service's usage of instance groups
	r.GCPClient.UnregisterServiceUsage(serviceKey)

	// Delete instance groups that are no longer used by any service
	if len(instanceGroups) > 0 {
		if err := r.GCPClient.DeleteUnusedInstanceGroups(ctx, instanceGroups); err != nil {
			r.Log.Error(err, "Failed to delete unused instance groups", "instanceGroups", instanceGroups)
			// Don't return error - continue with cleanup
		}
	}

	// Note: We don't delete backend service or forwarding rule as they are managed by Cilium
	// We only delete the instance groups we created

	return nil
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
