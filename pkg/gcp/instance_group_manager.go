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

package gcp

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// InstanceGroupManager manages shared instance groups across multiple services
type InstanceGroupManager struct {
	client *Client
	mu     sync.Mutex
	
	// Track which nodes are in which instance groups
	nodeToInstanceGroup map[string]string // node -> instance group name
	
	// Track which services are using which instance groups
	serviceToInstanceGroups map[string][]string // service key -> list of instance groups
}

// NewInstanceGroupManager creates a new instance group manager
func NewInstanceGroupManager(client *Client) *InstanceGroupManager {
	return &InstanceGroupManager{
		client:                  client,
		nodeToInstanceGroup:     make(map[string]string),
		serviceToInstanceGroups: make(map[string][]string),
	}
}

// GetOrCreateSharedInstanceGroups ensures shared instance groups exist for the given nodes
// and returns the list of instance group names
func (m *InstanceGroupManager) GetOrCreateSharedInstanceGroups(ctx context.Context, nodes []NodeInfo) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Group nodes by zone
	nodesByZone := make(map[string][]string)
	for _, node := range nodes {
		nodesByZone[node.Zone] = append(nodesByZone[node.Zone], node.Name)
	}

	var instanceGroups []string
	
	// Create or update shared instance group for each zone
	for zone, nodeNames := range nodesByZone {
		// Use a consistent naming pattern for shared instance groups
		igName := fmt.Sprintf("k8s-ig-%s", zone)
		
		// Get existing instance group or create new one
		ig, err := m.ensureSharedInstanceGroup(ctx, igName, zone, nodeNames)
		if err != nil {
			return nil, fmt.Errorf("failed to ensure shared instance group for zone %s: %w", zone, err)
		}
		
		instanceGroups = append(instanceGroups, ig.Name)
		
		// Update tracking
		for _, nodeName := range nodeNames {
			m.nodeToInstanceGroup[nodeName] = igName
		}
	}

	return instanceGroups, nil
}

// ensureSharedInstanceGroup creates or updates a shared instance group
func (m *InstanceGroupManager) ensureSharedInstanceGroup(ctx context.Context, igName string, zone string, nodeNames []string) (*InstanceGroup, error) {
	// Check if instance group exists
	existingIG, err := m.client.GetInstanceGroup(ctx, igName, zone)
	if err != nil && !strings.Contains(err.Error(), "not found") {
		return nil, fmt.Errorf("failed to check instance group: %w", err)
	}

	if existingIG != nil {
		// Instance group exists, ensure all nodes are added
		// Get current members
		currentMembers, err := m.client.GetInstanceGroupMembers(ctx, igName, zone)
		if err != nil {
			return nil, fmt.Errorf("failed to get instance group members: %w", err)
		}

		// Create a set of current members for quick lookup
		currentMemberSet := make(map[string]bool)
		for _, member := range currentMembers {
			currentMemberSet[member] = true
		}

		// Add any missing nodes
		for _, nodeName := range nodeNames {
			if !currentMemberSet[nodeName] {
				err := m.client.AddInstanceToGroup(ctx, igName, zone, nodeName)
				if err != nil && !strings.Contains(err.Error(), "already a member") {
					return nil, fmt.Errorf("failed to add instance %s to group: %w", nodeName, err)
				}
			}
		}

		return existingIG, nil
	}

	// Create new shared instance group
	ig, err := m.client.CreateOrUpdateInstanceGroup(ctx, InstanceGroupConfig{
		Name:      igName,
		Zone:      zone,
		Instances: nodeNames,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create shared instance group: %w", err)
	}

	return ig, nil
}

// RegisterServiceUsage registers that a service is using certain instance groups
func (m *InstanceGroupManager) RegisterServiceUsage(serviceKey string, instanceGroups []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	
	m.serviceToInstanceGroups[serviceKey] = instanceGroups
}

// UnregisterServiceUsage removes a service's usage registration
func (m *InstanceGroupManager) UnregisterServiceUsage(serviceKey string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	
	delete(m.serviceToInstanceGroups, serviceKey)
}

// GetServiceInstanceGroups returns the instance groups used by a service
func (m *InstanceGroupManager) GetServiceInstanceGroups(serviceKey string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	
	return m.serviceToInstanceGroups[serviceKey]
}

// CleanupUnusedInstanceGroups removes nodes from instance groups that are no longer needed
// This should be called periodically to clean up instance groups
func (m *InstanceGroupManager) CleanupUnusedInstanceGroups(ctx context.Context, activeNodes map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	// TODO: Implement cleanup logic
	// This would:
	// 1. List all shared instance groups (k8s-ig-*)
	// 2. Get members of each group
	// 3. Remove members that are not in activeNodes
	// 4. Delete empty instance groups

	return nil
}

// NodeInfo contains information about a node
type NodeInfo struct {
	Name string
	Zone string
}