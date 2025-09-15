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
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Client represents a GCP client for managing load balancer resources
type Client struct {
	ProjectID string
	Region    string
	Zone      string
	Utils     *Utils
	
	// Instance group management fields
	mu                      sync.Mutex
	nodeToInstanceGroup     map[string]string   // node -> instance group name
	serviceToInstanceGroups map[string][]string // service key -> list of instance groups
}

// Utils provides common GCP utility functions
type Utils struct {
	ProjectID string
}

// LoadBalancerResult contains the result of load balancer creation/update
type LoadBalancerResult struct {
	PublicIP       string
	BackendService string
	ForwardingRule string
	InstanceGroups []string
}

// NewClient creates a new GCP client
func NewClient(projectID, region, zone string) *Client {
	return &Client{
		ProjectID:               projectID,
		Region:                  region,
		Zone:                    zone,
		Utils:                   NewUtils(projectID),
		nodeToInstanceGroup:     make(map[string]string),
		serviceToInstanceGroups: make(map[string][]string),
	}
}

// NewUtils creates a new GCP utils instance
func NewUtils(projectID string) *Utils {
	return &Utils{
		ProjectID: projectID,
	}
}

// RunGcloudCommand runs a gcloud command with the given arguments
func (u *Utils) RunGcloudCommand(ctx context.Context, args ...string) (string, error) {
	// Add project flag if projectID is set
	if u.ProjectID != "" {
		args = append([]string{"--project", u.ProjectID}, args...)
	}
	
	// Create command with context
	cmd := exec.CommandContext(ctx, "gcloud", args...)
	
	// Execute command
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("gcloud command failed: %w, output: %s", err, string(output))
	}
	
	return strings.TrimSpace(string(output)), nil
}

// RunGcloudCommandWithRetry executes a gcloud command with retry logic
func (u *Utils) RunGcloudCommandWithRetry(ctx context.Context, maxRetries int, args ...string) (string, error) {
	var lastErr error
	
	for i := 0; i < maxRetries; i++ {
		output, err := u.RunGcloudCommand(ctx, args...)
		if err == nil {
			return output, nil
		}
		
		lastErr = err
		if i < maxRetries-1 {
			// Wait before retry with exponential backoff
			waitTime := time.Duration(1<<uint(i)) * time.Second
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(waitTime):
				// Continue to next retry
			}
		}
	}
	
	return "", fmt.Errorf("command failed after %d retries: %w", maxRetries, lastErr)
}

// ParseProviderID extracts zone and instance name from a provider ID
// Example: gce://my-project/us-central1-a/my-instance -> us-central1-a, my-instance
func ParseProviderID(providerID string) (zone, instance string, err error) {
	if providerID == "" {
		return "", "", fmt.Errorf("provider ID is empty")
	}
	
	// Expected format: gce://project/zone/instance
	parts := strings.Split(providerID, "/")
	if len(parts) < 5 {
		return "", "", fmt.Errorf("invalid provider ID format: %s", providerID)
	}
	
	zone = parts[3]
	instance = parts[4]
	
	if zone == "" || instance == "" {
		return "", "", fmt.Errorf("could not extract zone or instance from provider ID: %s", providerID)
	}
	
	return zone, instance, nil
}

// GetProjectID retrieves the GCP project ID
// It first checks the GCP_PROJECT_ID environment variable,
// then attempts to get it from the GCE metadata server
func GetProjectID() (string, error) {
	// Check environment variable first
	if projectID := os.Getenv("GCP_PROJECT_ID"); projectID != "" {
		return projectID, nil
	}
	
	// Fall back to metadata server
	return getProjectIDFromMetadata()
}

// getProjectIDFromMetadata retrieves the project ID from GCE metadata server
func getProjectIDFromMetadata() (string, error) {
	client := &http.Client{
		Timeout: 5 * time.Second,
	}
	
	req, err := http.NewRequest("GET", "http://metadata.google.internal/computeMetadata/v1/project/project-id", nil)
	if err != nil {
		return "", fmt.Errorf("failed to create metadata request: %w", err)
	}
	
	req.Header.Add("Metadata-Flavor", "Google")
	
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("failed to get project ID from metadata: %w", err)
	}
	defer resp.Body.Close()
	
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("metadata server returned status %d", resp.StatusCode)
	}
	
	projectID, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("failed to read metadata response: %w", err)
	}
	
	return strings.TrimSpace(string(projectID)), nil
}

// AddAliasIP adds an alias IP range to a GCE instance
func (u *Utils) AddAliasIP(ctx context.Context, zone, instance, aliasRangeName, cidr string) error {
	args := []string{
		"compute", "instances", "add-access-config", instance,
		"--zone", zone,
		"--access-config-name", "external-nat",
		"--aliases", fmt.Sprintf("%s:%s", aliasRangeName, cidr),
	}
	
	_, err := u.RunGcloudCommand(ctx, args...)
	return err
}

// RemoveAliasIP removes an alias IP range from a GCE instance
func (u *Utils) RemoveAliasIP(ctx context.Context, zone, instance, aliasRangeName string) error {
	args := []string{
		"compute", "instances", "remove-access-config", instance,
		"--zone", zone,
		"--access-config-name", "external-nat",
		"--aliases", aliasRangeName,
	}
	
	_, err := u.RunGcloudCommand(ctx, args...)
	return err
}

// GetInstanceAliasIPs retrieves all alias IP ranges for a GCE instance
func (u *Utils) GetInstanceAliasIPs(ctx context.Context, zone, instance string) (map[string]string, error) {
	args := []string{
		"compute", "instances", "describe", instance,
		"--zone", zone,
		"--format=json",
	}
	
	_, err := u.RunGcloudCommand(ctx, args...)
	if err != nil {
		return nil, err
	}
	
	// Parse JSON output to extract alias IPs
	// This is a simplified version - you might want to use proper JSON parsing
	aliasIPs := make(map[string]string)
	// TODO: Implement proper JSON parsing to extract networkInterfaces[0].aliasIpRanges
	
	return aliasIPs, nil
}

// CreateOrUpdateHealthCheck creates or updates a health check
func (c *Client) CreateOrUpdateHealthCheck(ctx context.Context, config HealthCheckConfig) (*HealthCheck, error) {
	// Check if health check exists
	output, err := c.Utils.RunGcloudCommand(ctx,
		"compute", "health-checks", "describe", config.Name,
		"--region", config.Region,
		"--format", "json",
	)

	exists := err == nil

	// Prepare command arguments
	args := []string{
		"compute", "health-checks",
	}

	if !exists {
		args = append(args, "create", "tcp")
	} else {
		args = append(args, "update", "tcp")
	}

	args = append(args,
		config.Name,
		"--port", fmt.Sprintf("%d", config.Port),
		"--region", config.Region,
		"--check-interval", fmt.Sprintf("%ds", config.Interval),
		"--timeout", fmt.Sprintf("%ds", config.Timeout),
	)

	// Execute create or update command
	_, err = c.Utils.RunGcloudCommandWithRetry(ctx, 3, args...)
	if err != nil {
		return nil, err
	}

	// Get health check details
	output, err = c.Utils.RunGcloudCommand(ctx,
		"compute", "health-checks", "describe", config.Name,
		"--region", config.Region,
		"--format", "json",
	)
	if err != nil {
		return nil, err
	}

	var healthCheck HealthCheck
	if err := json.Unmarshal([]byte(output), &healthCheck); err != nil {
		return nil, fmt.Errorf("failed to parse health check response: %w", err)
	}

	return &healthCheck, nil
}

// CreateOrUpdateInstanceGroup creates or updates an unmanaged instance group
func (c *Client) CreateOrUpdateInstanceGroup(ctx context.Context, config InstanceGroupConfig) (*InstanceGroup, error) {
	// Check if instance group exists
	_, err := c.Utils.RunGcloudCommand(ctx,
		"compute", "instance-groups", "unmanaged", "describe", config.Name,
		"--zone", config.Zone,
	)

	if err != nil && strings.Contains(err.Error(), "not found") {
		// Create instance group
		_, err = c.Utils.RunGcloudCommandWithRetry(ctx, 3,
			"compute", "instance-groups", "unmanaged", "create", config.Name,
			"--zone", config.Zone,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to create instance group: %w", err)
		}
	}

	// Add instances to group
	for _, instance := range config.Instances {
		_, err = c.Utils.RunGcloudCommand(ctx,
			"compute", "instance-groups", "unmanaged", "add-instances", config.Name,
			"--instances", instance,
			"--zone", config.Zone,
		)
		// Ignore error if instance is already a member
		if err != nil && !strings.Contains(err.Error(), "already a member") {
			return nil, fmt.Errorf("failed to add instance %s to group: %w", instance, err)
		}
	}

	return &InstanceGroup{
		Name:      config.Name,
		Zone:      config.Zone,
		SelfLink:  fmt.Sprintf("projects/%s/zones/%s/instanceGroups/%s", c.ProjectID, config.Zone, config.Name),
		Instances: config.Instances,
	}, nil
}

// CreateOrUpdateBackendService creates or updates a backend service
func (c *Client) CreateOrUpdateBackendService(ctx context.Context, config BackendServiceConfig) (*BackendService, error) {
	// Check if backend service exists
	existingOutput, err := c.Utils.RunGcloudCommand(ctx,
		"compute", "backend-services", "describe", config.Name,
		"--region", config.Region,
		"--format", "json",
	)

	backendServiceExists := err == nil

	if !backendServiceExists {
		// Create backend service
		_, err = c.Utils.RunGcloudCommandWithRetry(ctx, 3,
			"compute", "backend-services", "create", config.Name,
			"--protocol", config.Protocol,
			"--health-checks", config.HealthCheck,
			"--region", config.Region,
			"--load-balancing-scheme", config.LoadBalancingScheme,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to create backend service: %w", err)
		}
	} else {
		// Parse existing backend service to get current backends
		var existingBS BackendService
		if err := json.Unmarshal([]byte(existingOutput), &existingBS); err == nil {
			// Remove backends that are no longer needed
			existingBackendsMap := make(map[string]bool)
			for _, backend := range existingBS.Backends {
				// Extract instance group name from backend.Group URL
				parts := strings.Split(backend.Group, "/")
				if len(parts) > 0 {
					igName := parts[len(parts)-1]
					existingBackendsMap[igName] = true

					// If this backend is not in the new config, remove it
					found := false
					for _, newIG := range config.InstanceGroups {
						if newIG == igName {
							found = true
							break
						}
					}
					if !found {
						c.Utils.RunGcloudCommand(ctx,
							"compute", "backend-services", "remove-backend", config.Name,
							"--instance-group", igName,
							"--instance-group-zone", config.Zone,
							"--region", config.Region,
						)
					}
				}
			}

			// Update backend service health check
			_, err = c.Utils.RunGcloudCommand(ctx,
				"compute", "backend-services", "update", config.Name,
				"--health-checks", config.HealthCheck,
				"--region", config.Region,
			)
			if err != nil {
				return nil, fmt.Errorf("failed to update backend service: %w", err)
			}

			// Add only new instance groups that don't exist yet
			for _, ig := range config.InstanceGroups {
				if !existingBackendsMap[ig] {
					_, err = c.Utils.RunGcloudCommand(ctx,
						"compute", "backend-services", "add-backend", config.Name,
						"--instance-group", ig,
						"--instance-group-zone", config.Zone,
						"--region", config.Region,
					)
					if err != nil && !strings.Contains(err.Error(), "already exists") && !strings.Contains(err.Error(), "Duplicate instance groups") {
						return nil, fmt.Errorf("failed to add instance group %s as backend: %w", ig, err)
					}
				}
			}
		} else {
			// If we can't parse existing backend service, fall back to adding all
			// but ignore duplicate errors
			for _, ig := range config.InstanceGroups {
				_, err = c.Utils.RunGcloudCommand(ctx,
					"compute", "backend-services", "add-backend", config.Name,
					"--instance-group", ig,
					"--instance-group-zone", config.Zone,
					"--region", config.Region,
				)
				if err != nil && !strings.Contains(err.Error(), "already exists") && !strings.Contains(err.Error(), "Duplicate instance groups") {
					return nil, fmt.Errorf("failed to add instance group %s as backend: %w", ig, err)
				}
			}
		}
	}

	// If backend service was just created, add all instance groups
	if !backendServiceExists {
		for _, ig := range config.InstanceGroups {
			_, err = c.Utils.RunGcloudCommand(ctx,
				"compute", "backend-services", "add-backend", config.Name,
				"--instance-group", ig,
				"--instance-group-zone", config.Zone,
				"--region", config.Region,
			)
			if err != nil && !strings.Contains(err.Error(), "already exists") {
				return nil, fmt.Errorf("failed to add instance group %s as backend: %w", ig, err)
			}
		}
	}

	// Get backend service details
	output, err := c.Utils.RunGcloudCommand(ctx,
		"compute", "backend-services", "describe", config.Name,
		"--region", config.Region,
		"--format", "json",
	)
	if err != nil {
		return nil, err
	}

	var backendService BackendService
	if err := json.Unmarshal([]byte(output), &backendService); err != nil {
		return nil, fmt.Errorf("failed to parse backend service response: %w", err)
	}

	return &backendService, nil
}

// CreateOrUpdateForwardingRule creates or updates a forwarding rule
func (c *Client) CreateOrUpdateForwardingRule(ctx context.Context, config ForwardingRuleConfig) (*ForwardingRule, error) {
	// Check if forwarding rule exists
	_, err := c.Utils.RunGcloudCommand(ctx,
		"compute", "forwarding-rules", "describe", config.Name,
		"--region", config.Region,
	)

	if err != nil && strings.Contains(err.Error(), "not found") {
		// Create forwarding rule
		args := []string{
			"compute", "forwarding-rules", "create", config.Name,
			"--backend-service", config.BackendService,
			"--ports", strings.Join(config.Ports, ","),
			"--region", config.Region,
			"--load-balancing-scheme", config.LoadBalancingScheme,
		}

		// For External Load Balancer, add network tier
		if config.LoadBalancingScheme == "EXTERNAL" {
			args = append(args, "--network-tier", "PREMIUM")
		}

		// For Internal Load Balancer, add network and subnetwork if specified
		if config.LoadBalancingScheme == "INTERNAL" {
			if config.Network != "" {
				args = append(args, "--network", config.Network)
			}
			if config.Subnetwork != "" {
				args = append(args, "--subnet", config.Subnetwork)
			}
		}

		_, err = c.Utils.RunGcloudCommandWithRetry(ctx, 3, args...)
		if err != nil {
			return nil, fmt.Errorf("failed to create forwarding rule: %w", err)
		}
	}

	// Get forwarding rule details (includes public IP)
	output, err := c.Utils.RunGcloudCommand(ctx,
		"compute", "forwarding-rules", "describe", config.Name,
		"--region", config.Region,
		"--format", "json",
	)
	if err != nil {
		return nil, err
	}

	var forwardingRule ForwardingRule
	if err := json.Unmarshal([]byte(output), &forwardingRule); err != nil {
		return nil, fmt.Errorf("failed to parse forwarding rule response: %w", err)
	}

	return &forwardingRule, nil
}

// CreateOrUpdateFirewallRule creates or updates a firewall rule
func (c *Client) CreateOrUpdateFirewallRule(ctx context.Context, config FirewallRuleConfig) (*FirewallRule, error) {
	// Check if firewall rule exists
	_, err := c.Utils.RunGcloudCommand(ctx,
		"compute", "firewall-rules", "describe", config.Name,
	)

	sourceRanges := config.SourceRanges
	if len(sourceRanges) == 0 {
		sourceRanges = []string{"0.0.0.0/0"}
	}

	if err != nil && strings.Contains(err.Error(), "not found") {
		// Create firewall rule
		args := []string{
			"compute", "firewall-rules", "create", config.Name,
			"--allow", fmt.Sprintf("%s:%s", strings.ToLower(config.Protocol), strings.Join(config.Ports, ",")),
			"--source-ranges", strings.Join(sourceRanges, ","),
			"--direction", "INGRESS",
			"--priority", "1000",
		}

		// Add network parameter if specified
		if config.Network != "" {
			args = append(args, "--network", config.Network)
		}

		if len(config.Tags) > 0 {
			args = append(args, "--target-tags", strings.Join(config.Tags, ","))
		}

		_, err = c.Utils.RunGcloudCommandWithRetry(ctx, 3, args...)
		if err != nil {
			return nil, fmt.Errorf("failed to create firewall rule: %w", err)
		}
	} else if err == nil {
		// Update firewall rule
		args := []string{
			"compute", "firewall-rules", "update", config.Name,
			"--allow", fmt.Sprintf("%s:%s", strings.ToLower(config.Protocol), strings.Join(config.Ports, ",")),
			"--source-ranges", strings.Join(sourceRanges, ","),
		}

		if len(config.Tags) > 0 {
			args = append(args, "--target-tags", strings.Join(config.Tags, ","))
		}

		_, err = c.Utils.RunGcloudCommand(ctx, args...)
		if err != nil {
			return nil, fmt.Errorf("failed to update firewall rule: %w", err)
		}
	}

	return &FirewallRule{
		Name: config.Name,
	}, nil
}

// GetBackendServiceByName gets a backend service by its name
func (c *Client) GetBackendServiceByName(ctx context.Context, name string, region string) (*BackendService, error) {
	output, err := c.Utils.RunGcloudCommand(ctx,
		"compute", "backend-services", "describe", name,
		"--region", region,
		"--format", "json",
	)
	if err != nil {
		return nil, err
	}

	var backendService BackendService
	if err := json.Unmarshal([]byte(output), &backendService); err != nil {
		return nil, fmt.Errorf("failed to parse backend service response: %w", err)
	}

	return &backendService, nil
}

// ListBackendServices lists all backend services in a region
func (c *Client) ListBackendServices(ctx context.Context, region string) ([]*BackendService, error) {
	output, err := c.Utils.RunGcloudCommand(ctx,
		"compute", "backend-services", "list",
		"--regions", region,
		"--format", "json",
	)
	if err != nil {
		return nil, err
	}

	// Handle empty output or non-JSON responses
	output = strings.TrimSpace(output)
	if output == "" || output == "[]" {
		return []*BackendService{}, nil
	}
	
	// Check if the output starts with a warning or error message
	if !strings.HasPrefix(output, "[") && !strings.HasPrefix(output, "{") {
		// If output contains warning messages, try to extract JSON part
		lines := strings.Split(output, "\n")
		for i, line := range lines {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "[") || strings.HasPrefix(line, "{") {
				// Found the start of JSON, use the rest
				output = strings.Join(lines[i:], "\n")
				break
			}
		}
		
		// If still no JSON found, return empty list
		if !strings.HasPrefix(output, "[") && !strings.HasPrefix(output, "{") {
			// During deletion, it's normal to have no backend services
			return []*BackendService{}, nil
		}
	}

	var backendServices []*BackendService
	if err := json.Unmarshal([]byte(output), &backendServices); err != nil {
		return nil, fmt.Errorf("failed to parse backend services response: %w", err)
	}

	return backendServices, nil
}

// FindCiliumBackendService finds the backend service created by Cilium for a given service
func (c *Client) FindCiliumBackendService(ctx context.Context, serviceName string, namespace string, region string) (*BackendService, error) {
	// List all backend services in the region
	backendServices, err := c.ListBackendServices(ctx, region)
	if err != nil {
		return nil, err
	}
	
	// If no backend services exist, return not found error
	if len(backendServices) == 0 {
		return nil, fmt.Errorf("no backend services found in region %s", region)
	}

	// Cilium creates backend services with hash-based names (e.g., "ae715a8851d6840229ec78cca2974394")
	// These backend services typically don't have any backends initially
	// We need to identify them by looking for Internal Load Balancers without our naming pattern

	for _, bs := range backendServices {
		lowerName := strings.ToLower(bs.Name)

		// Check if the name contains namespace and service name (older Cilium patterns)
		if strings.Contains(lowerName, strings.ToLower(namespace)) &&
			strings.Contains(lowerName, strings.ToLower(serviceName)) {
			return bs, nil
		}

		// For ILB, look for backend services that:
		// 1. Have INTERNAL load balancing scheme
		// 2. Don't match our operator's naming pattern
		// 3. May have empty backends (Cilium initially creates them without backends)
		if bs.LoadBalancingScheme == "INTERNAL" {
			// Exclude our own backend services (pattern: namespace-lb-servicename-backend)
			ourBackendPattern := fmt.Sprintf("%s-lb-%s", namespace, serviceName)
			if !strings.Contains(lowerName, ourBackendPattern) {
				// This is likely a Cilium backend service
				// Additional validation: check if it has no backends (typical for Cilium)
				if len(bs.Backends) == 0 {
					// High confidence this is a Cilium backend service
					return bs, nil
				}
				// Even with backends, it could still be Cilium's if it doesn't match our pattern
				return bs, nil
			}
		}
	}

	return nil, fmt.Errorf("no Cilium backend service found for %s/%s", namespace, serviceName)
}

// ListForwardingRules lists all forwarding rules in a region
func (c *Client) ListForwardingRules(ctx context.Context, region string) ([]*ForwardingRule, error) {
	output, err := c.Utils.RunGcloudCommand(ctx,
		"compute", "forwarding-rules", "list",
		"--regions", region,
		"--format", "json",
	)
	if err != nil {
		return nil, err
	}

	// Handle empty output or non-JSON responses
	output = strings.TrimSpace(output)
	if output == "" || output == "[]" {
		return []*ForwardingRule{}, nil
	}
	
	// Check if the output starts with a warning or error message
	if !strings.HasPrefix(output, "[") && !strings.HasPrefix(output, "{") {
		// If output contains warning messages, try to extract JSON part
		lines := strings.Split(output, "\n")
		for i, line := range lines {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "[") || strings.HasPrefix(line, "{") {
				// Found the start of JSON, use the rest
				output = strings.Join(lines[i:], "\n")
				break
			}
		}
		
		// If still no JSON found, return empty list
		if !strings.HasPrefix(output, "[") && !strings.HasPrefix(output, "{") {
			// During deletion, it's normal to have no forwarding rules
			return []*ForwardingRule{}, nil
		}
	}

	var forwardingRules []*ForwardingRule
	if err := json.Unmarshal([]byte(output), &forwardingRules); err != nil {
		return nil, fmt.Errorf("failed to parse forwarding rules response: %w", err)
	}

	return forwardingRules, nil
}

// FindCiliumForwardingRule finds the forwarding rule created by Cilium for a given service
func (c *Client) FindCiliumForwardingRule(ctx context.Context, serviceName string, namespace string, region string) (*ForwardingRule, error) {
	// List all forwarding rules in the region
	forwardingRules, err := c.ListForwardingRules(ctx, region)
	if err != nil {
		return nil, err
	}

	// Similar to backend services, Cilium may create forwarding rules with hash-based names
	for _, fr := range forwardingRules {
		lowerName := strings.ToLower(fr.Name)

		// Check if the forwarding rule name contains the service name and namespace
		if strings.Contains(lowerName, strings.ToLower(namespace)) &&
			strings.Contains(lowerName, strings.ToLower(serviceName)) {
			return fr, nil
		}

		// For ILB, look for forwarding rules that don't match our pattern
		if fr.LoadBalancingScheme == "INTERNAL" {
			ourFRPattern := fmt.Sprintf("%s-lb-%s", namespace, serviceName)
			if !strings.Contains(lowerName, ourFRPattern) {
				// This is likely a Cilium forwarding rule
				return fr, nil
			}
		}
	}

	return nil, fmt.Errorf("no Cilium forwarding rule found for %s/%s", namespace, serviceName)
}

// UpdateBackendServiceBackends updates the backends of an existing backend service
func (c *Client) UpdateBackendServiceBackends(ctx context.Context, backendServiceName string, region string, instanceGroups []string, zone string) error {
	// First, get the current backend service to see existing backends
	existingBS, err := c.GetBackendServiceByName(ctx, backendServiceName, region)
	if err != nil {
		return fmt.Errorf("failed to get existing backend service: %w", err)
	}

	// Create a map of existing backends for easy lookup
	existingBackendsMap := make(map[string]bool)
	for _, backend := range existingBS.Backends {
		// Extract instance group name from backend.Group URL
		parts := strings.Split(backend.Group, "/")
		if len(parts) > 0 {
			igName := parts[len(parts)-1]
			existingBackendsMap[igName] = true
		}
	}

	// Add only new instance groups that don't exist yet
	for _, ig := range instanceGroups {
		if !existingBackendsMap[ig] {
			_, err = c.Utils.RunGcloudCommand(ctx,
				"compute", "backend-services", "add-backend", backendServiceName,
				"--instance-group", ig,
				"--instance-group-zone", zone,
				"--region", region,
			)
			if err != nil && !strings.Contains(err.Error(), "already exists") && !strings.Contains(err.Error(), "Duplicate instance groups") {
				return fmt.Errorf("failed to add instance group %s as backend: %w", ig, err)
			}
		}
	}

	return nil
}

// GetInstanceGroup gets an instance group by name and zone
func (c *Client) GetInstanceGroup(ctx context.Context, name string, zone string) (*InstanceGroup, error) {
	output, err := c.Utils.RunGcloudCommand(ctx,
		"compute", "instance-groups", "unmanaged", "describe", name,
		"--zone", zone,
		"--format", "json",
	)
	if err != nil {
		return nil, err
	}

	var ig InstanceGroup
	if err := json.Unmarshal([]byte(output), &ig); err != nil {
		return nil, fmt.Errorf("failed to parse instance group: %w", err)
	}

	return &ig, nil
}

// GetInstanceGroupMembers lists all instances in an instance group
func (c *Client) GetInstanceGroupMembers(ctx context.Context, name string, zone string) ([]string, error) {
	output, err := c.Utils.RunGcloudCommand(ctx,
		"compute", "instance-groups", "unmanaged", "list-instances", name,
		"--zone", zone,
		"--format", "value(instance)",
	)
	if err != nil {
		return nil, err
	}

	if output == "" {
		return []string{}, nil
	}

	// Extract instance names from the output
	lines := strings.Split(strings.TrimSpace(output), "\n")
	var instances []string
	for _, line := range lines {
		if line != "" {
			// The output contains full instance URLs, extract just the name
			parts := strings.Split(line, "/")
			if len(parts) > 0 {
				instances = append(instances, parts[len(parts)-1])
			}
		}
	}

	return instances, nil
}

// AddInstanceToGroup adds an instance to an instance group
func (c *Client) AddInstanceToGroup(ctx context.Context, groupName string, zone string, instanceName string) error {
	_, err := c.Utils.RunGcloudCommand(ctx,
		"compute", "instance-groups", "unmanaged", "add-instances", groupName,
		"--instances", instanceName,
		"--zone", zone,
	)
	return err
}

// DeleteLoadBalancer deletes all GCP resources for a load balancer
func (c *Client) DeleteLoadBalancer(ctx context.Context, name string) error {
	// Delete forwarding rule
	c.Utils.RunGcloudCommand(ctx,
		"compute", "forwarding-rules", "delete", fmt.Sprintf("%s-forwarding-rule", name),
		"--region", c.Region,
		"--quiet",
	)

	// Delete backend service
	c.Utils.RunGcloudCommand(ctx,
		"compute", "backend-services", "delete", fmt.Sprintf("%s-backend", name),
		"--region", c.Region,
		"--quiet",
	)

	// Delete health check
	c.Utils.RunGcloudCommand(ctx,
		"compute", "health-checks", "delete", fmt.Sprintf("%s-health-check", name),
		"--region", c.Region,
		"--quiet",
	)

	// Delete firewall rules - list all rules matching our pattern
	fwOutput, _ := c.Utils.RunGcloudCommand(ctx,
		"compute", "firewall-rules", "list",
		"--filter", fmt.Sprintf("name:%s-allow-*", name),
		"--format", "value(name)",
	)
	if fwOutput != "" {
		fwRules := strings.Split(strings.TrimSpace(fwOutput), "\n")
		for _, fwRule := range fwRules {
			if fwRule != "" {
				c.Utils.RunGcloudCommand(ctx,
					"compute", "firewall-rules", "delete", fwRule,
					"--quiet",
				)
			}
		}
	}

	// Note: We don't delete shared instance groups (k8s-ig-*) here
	// as they may be used by other services. The old per-service instance groups
	// are no longer created, but we keep this code for backward compatibility
	// to clean up any legacy instance groups
	igName := fmt.Sprintf("%s-ig", name)
	// Try to delete from all zones since we might not know the exact zone
	// First try the configured zone
	_, err := c.Utils.RunGcloudCommand(ctx,
		"compute", "instance-groups", "unmanaged", "delete", igName,
		"--zone", c.Zone,
		"--quiet",
	)
	
	// If failed and the error indicates it wasn't found in the configured zone,
	// list all instance groups and find the correct zone
	if err != nil && strings.Contains(err.Error(), "not found") {
		// List instance groups across all zones to find where it exists
		output, listErr := c.Utils.RunGcloudCommand(ctx,
			"compute", "instance-groups", "unmanaged", "list",
			"--filter", fmt.Sprintf("name=%s", igName),
			"--format", "value(zone)",
		)
		if listErr == nil && output != "" {
			// Extract zone from the output (it's a URL like: .../zones/us-central1-a)
			zone := strings.TrimSpace(output)
			if strings.Contains(zone, "/") {
				parts := strings.Split(zone, "/")
				zone = parts[len(parts)-1]
			}
			// Try deleting from the found zone
			c.Utils.RunGcloudCommand(ctx,
				"compute", "instance-groups", "unmanaged", "delete", igName,
				"--zone", zone,
				"--quiet",
			)
		}
	}

	return nil
}

// GetNodeNetwork gets the VPC network that a node (instance) belongs to
func (c *Client) GetNodeNetwork(ctx context.Context, nodeName string, zone string) (string, error) {
	// Get instance details to find its network interface
	output, err := c.Utils.RunGcloudCommand(ctx,
		"compute", "instances", "describe", nodeName,
		"--zone", zone,
		"--format", "value(networkInterfaces[0].network)",
	)
	if err != nil {
		return "", fmt.Errorf("failed to get network for node %s: %w", nodeName, err)
	}

	// The output is a full network URL like:
	// https://www.googleapis.com/compute/v1/projects/PROJECT_ID/global/networks/NETWORK_NAME
	// We need to extract just the network name
	networkURL := strings.TrimSpace(output)
	if networkURL == "" {
		return "", fmt.Errorf("no network found for node %s", nodeName)
	}

	// Extract network name from URL
	parts := strings.Split(networkURL, "/")
	if len(parts) > 0 {
		networkName := parts[len(parts)-1]
		if networkName != "" {
			return networkName, nil
		}
	}

	return "", fmt.Errorf("failed to parse network name from URL: %s", networkURL)
}

// GetOrCreateSharedInstanceGroups ensures shared instance groups exist for the given nodes
// and returns the list of instance group names
func (c *Client) GetOrCreateSharedInstanceGroups(ctx context.Context, nodes []NodeInfo) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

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
		ig, err := c.ensureSharedInstanceGroup(ctx, igName, zone, nodeNames)
		if err != nil {
			return nil, fmt.Errorf("failed to ensure shared instance group for zone %s: %w", zone, err)
		}
		
		instanceGroups = append(instanceGroups, ig.Name)
		
		// Update tracking
		for _, nodeName := range nodeNames {
			c.nodeToInstanceGroup[nodeName] = igName
		}
	}

	return instanceGroups, nil
}

// ensureSharedInstanceGroup creates or updates a shared instance group
func (c *Client) ensureSharedInstanceGroup(ctx context.Context, igName string, zone string, nodeNames []string) (*InstanceGroup, error) {
	// Check if instance group exists
	existingIG, err := c.GetInstanceGroup(ctx, igName, zone)
	if err != nil && !strings.Contains(err.Error(), "not found") {
		return nil, fmt.Errorf("failed to check instance group: %w", err)
	}

	if existingIG != nil {
		// Instance group exists, ensure all nodes are added
		// Get current members
		currentMembers, err := c.GetInstanceGroupMembers(ctx, igName, zone)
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
				err := c.AddInstanceToGroup(ctx, igName, zone, nodeName)
				if err != nil && !strings.Contains(err.Error(), "already a member") {
					return nil, fmt.Errorf("failed to add instance %s to group: %w", nodeName, err)
				}
			}
		}

		return existingIG, nil
	}

	// Create new shared instance group
	ig, err := c.CreateOrUpdateInstanceGroup(ctx, InstanceGroupConfig{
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
func (c *Client) RegisterServiceUsage(serviceKey string, instanceGroups []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	
	c.serviceToInstanceGroups[serviceKey] = instanceGroups
}

// UnregisterServiceUsage removes a service's usage registration
func (c *Client) UnregisterServiceUsage(serviceKey string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	
	delete(c.serviceToInstanceGroups, serviceKey)
}

// GetServiceInstanceGroups returns the instance groups used by a service
func (c *Client) GetServiceInstanceGroups(serviceKey string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	
	return c.serviceToInstanceGroups[serviceKey]
}

// CleanupUnusedInstanceGroups removes nodes from instance groups that are no longer needed
// This should be called periodically to clean up instance groups
func (c *Client) CleanupUnusedInstanceGroups(ctx context.Context, activeNodes map[string]string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	// TODO: Implement cleanup logic
	// This would:
	// 1. List all shared instance groups (k8s-ig-*)
	// 2. Get members of each group
	// 3. Remove members that are not in activeNodes
	// 4. Delete empty instance groups

	return nil
}