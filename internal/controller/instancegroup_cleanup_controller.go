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
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"asia-southeast1-docker.pkg.dev/flius-vpc-3/flius-k8s-repo/k8s-lb-operator/pkg/gcp"
	"asia-southeast1-docker.pkg.dev/flius-vpc-3/flius-k8s-repo/k8s-lb-operator/pkg/utils"
)

// InstanceGroupCleanupReconciler reconciles instance group membership
type InstanceGroupCleanupReconciler struct {
	client.Client
	Log                  logr.Logger
	Scheme               *runtime.Scheme
	GCPClient            *gcp.Client
	InstanceGroupManager *gcp.InstanceGroupManager
	CleanupInterval      time.Duration
}

// Reconcile performs periodic cleanup of instance groups
func (r *InstanceGroupCleanupReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := r.Log.WithValues("cleanup", "instance-groups")

	// This is a periodic cleanup task
	log.Info("Starting instance group cleanup")

	// Get all nodes in the cluster
	nodeList := &corev1.NodeList{}
	if err := r.List(ctx, nodeList); err != nil {
		log.Error(err, "Failed to list nodes")
		return ctrl.Result{RequeueAfter: r.CleanupInterval}, err
	}

	// Build a map of active nodes by zone
	activeNodesByZone := make(map[string][]string)
	for _, node := range nodeList.Items {
		// Skip nodes that are being deleted or are not ready
		if node.DeletionTimestamp != nil {
			continue
		}

		// Parse zone from provider ID
		if node.Spec.ProviderID != "" {
			zone, _, err := utils.ParseProviderID(node.Spec.ProviderID)
			if err != nil {
				log.Error(err, "Failed to parse provider ID", "node", node.Name)
				continue
			}
			activeNodesByZone[zone] = append(activeNodesByZone[zone], node.Name)
		}
	}

	// List all shared instance groups (k8s-ig-*)
	zones := make(map[string]bool)
	for zone := range activeNodesByZone {
		zones[zone] = true
	}

	// Cleanup instance groups in each zone
	for zone := range zones {
		igName := fmt.Sprintf("k8s-ig-%s", zone)
		
		// Get current members of the instance group
		members, err := r.GCPClient.GetInstanceGroupMembers(ctx, igName, zone)
		if err != nil {
			if strings.Contains(err.Error(), "not found") {
				// Instance group doesn't exist, skip
				continue
			}
			log.Error(err, "Failed to get instance group members", "instanceGroup", igName, "zone", zone)
			continue
		}

		// Find members that should be removed (not in active nodes)
		activeNodesSet := make(map[string]bool)
		for _, node := range activeNodesByZone[zone] {
			activeNodesSet[node] = true
		}

		for _, member := range members {
			if !activeNodesSet[member] {
				log.Info("Removing inactive node from instance group", "node", member, "instanceGroup", igName, "zone", zone)
				
				// Remove the instance from the group
				err := r.removeInstanceFromGroup(ctx, igName, zone, member)
				if err != nil {
					log.Error(err, "Failed to remove instance from group", "instance", member, "instanceGroup", igName)
				}
			}
		}

		// If the instance group is empty and there are no active nodes in this zone, delete it
		if len(activeNodesByZone[zone]) == 0 && len(members) > 0 {
			log.Info("Deleting empty instance group", "instanceGroup", igName, "zone", zone)
			err := r.deleteInstanceGroup(ctx, igName, zone)
			if err != nil {
				log.Error(err, "Failed to delete empty instance group", "instanceGroup", igName)
			}
		}
	}

	log.Info("Instance group cleanup completed")
	
	// Requeue for next cleanup cycle
	return ctrl.Result{RequeueAfter: r.CleanupInterval}, nil
}

// removeInstanceFromGroup removes an instance from an instance group
func (r *InstanceGroupCleanupReconciler) removeInstanceFromGroup(ctx context.Context, groupName, zone, instanceName string) error {
	// Use the GCP client to remove the instance
	// Note: We need to add a RemoveInstanceFromGroup method to the GCP client
	// For now, we'll skip the actual removal
	r.Log.Info("Would remove instance from group", "instance", instanceName, "group", groupName, "zone", zone)
	return nil
}

// deleteInstanceGroup deletes an instance group
func (r *InstanceGroupCleanupReconciler) deleteInstanceGroup(ctx context.Context, groupName, zone string) error {
	// Use the GCP client to delete the instance group
	// Note: We need to add a DeleteInstanceGroup method to the GCP client
	// For now, we'll skip the actual deletion
	r.Log.Info("Would delete instance group", "group", groupName, "zone", zone)
	return nil
}

// SetupWithManager sets up the controller with the Manager
func (r *InstanceGroupCleanupReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// This controller doesn't watch any specific resource
	// It runs periodically based on a timer
	return ctrl.NewControllerManagedBy(mgr).
		Named("instancegroup-cleanup").
		Complete(r)
}