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
	
	// Instance group management fields
	mu                      sync.Mutex
	nodeToInstanceGroup     map[string]string   // node -> instance group name
	serviceToInstanceGroups map[string][]string // service key -> list of instance groups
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
		nodeToInstanceGroup:     make(map[string]string),
		serviceToInstanceGroups: make(map[string][]string),
	}
}

// RunGcloudCommand runs a gcloud command with the given arguments
func (c *Client) RunGcloudCommand(ctx context.Context, args ...string) (string, error) {
	// Add project flag if projectID is set
	if c.ProjectID != "" {
		args = append([]string{"--project", c.ProjectID}, args...)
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
func (c *Client) RunGcloudCommandWithRetry(ctx context.Context, maxRetries int, args ...string) (string, error) {
	var lastErr error
	
	for i := 0; i < maxRetries; i++ {
		output, err := c.RunGcloudCommand(ctx, args...)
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

// cleanJSONOutput removes warning messages and extracts valid JSON from gcloud output
func cleanJSONOutput(output string) string {
	output = strings.TrimSpace(output)

	// Handle empty output
	if output == "" || output == "[]" {
		return output
	}

	// Find the start of JSON array or object
	jsonArrayStart := strings.Index(output, "[")
	jsonObjectStart := strings.Index(output, "{")

	jsonStart := -1
	if jsonArrayStart >= 0 && (jsonObjectStart == -1 || jsonArrayStart < jsonObjectStart) {
		jsonStart = jsonArrayStart
	} else if jsonObjectStart >= 0 {
		jsonStart = jsonObjectStart
	}

	if jsonStart > 0 {
		output = output[jsonStart:]
	}

	// Trim any trailing non-JSON content
	if strings.HasPrefix(output, "[") {
		if jsonEnd := strings.LastIndex(output, "]"); jsonEnd > 0 {
			output = output[:jsonEnd+1]
		}
	} else if strings.HasPrefix(output, "{") {
		// For single object responses
		if jsonEnd := strings.LastIndex(output, "}"); jsonEnd > 0 {
			output = output[:jsonEnd+1]
		}
	}

	return output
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
func (c *Client) AddAliasIP(ctx context.Context, zone, instance, aliasRangeName, cidr string) error {
	args := []string{
		"compute", "instances", "add-access-config", instance,
		"--zone", zone,
		"--access-config-name", "external-nat",
		"--aliases", fmt.Sprintf("%s:%s", aliasRangeName, cidr),
	}
	
	_, err := c.RunGcloudCommand(ctx, args...)
	return err
}

// RemoveAliasIP removes an alias IP range from a GCE instance
func (c *Client) RemoveAliasIP(ctx context.Context, zone, instance, aliasRangeName string) error {
	args := []string{
		"compute", "instances", "remove-access-config", instance,
		"--zone", zone,
		"--access-config-name", "external-nat",
		"--aliases", aliasRangeName,
	}
	
	_, err := c.RunGcloudCommand(ctx, args...)
	return err
}

// GetInstanceAliasIPs retrieves all alias IP ranges for a GCE instance
func (c *Client) GetInstanceAliasIPs(ctx context.Context, zone, instance string) (map[string]string, error) {
	args := []string{
		"compute", "instances", "describe", instance,
		"--zone", zone,
		"--format=json",
	}
	
	_, err := c.RunGcloudCommand(ctx, args...)
	if err != nil {
		return nil, err
	}
	
	// Parse JSON output to extract alias IPs
	// This is a simplified version - you might want to use proper JSON parsing
	aliasIPs := make(map[string]string)
	// TODO: Implement proper JSON parsing to extract networkInterfaces[0].aliasIpRanges
	
	return aliasIPs, nil
}

// CreateOrUpdateHealthCheck is deprecated - we now rely on Cilium to manage health checks
// Keeping this method for backward compatibility but it should not be used
func (c *Client) CreateOrUpdateHealthCheck(ctx context.Context, config HealthCheckConfig) (*HealthCheck, error) {
	// Check if health check exists
	output, err := c.RunGcloudCommand(ctx,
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
	_, err = c.RunGcloudCommandWithRetry(ctx, 3, args...)
	if err != nil {
		return nil, err
	}

	// Get health check details
	output, err = c.RunGcloudCommand(ctx,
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
	_, err := c.RunGcloudCommand(ctx,
		"compute", "instance-groups", "unmanaged", "describe", config.Name,
		"--zone", config.Zone,
	)

	if err != nil && strings.Contains(err.Error(), "not found") {
		// Create instance group
		_, err = c.RunGcloudCommandWithRetry(ctx, 3,
			"compute", "instance-groups", "unmanaged", "create", config.Name,
			"--zone", config.Zone,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to create instance group: %w", err)
		}
	}

	// Add instances to group
	for _, instance := range config.Instances {
		_, err = c.RunGcloudCommand(ctx,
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

// CreateOrUpdateBackendService is deprecated - we now rely on Cilium to create backend services
// Keeping this method for backward compatibility but it should not be used
func (c *Client) CreateOrUpdateBackendService(ctx context.Context, config BackendServiceConfig) (*BackendService, error) {
	// Check if backend service exists
	existingOutput, err := c.RunGcloudCommand(ctx,
		"compute", "backend-services", "describe", config.Name,
		"--region", config.Region,
		"--format", "json",
	)

	backendServiceExists := err == nil

	if !backendServiceExists {
		// Create backend service
		_, err = c.RunGcloudCommandWithRetry(ctx, 3,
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
						c.RunGcloudCommand(ctx,
							"compute", "backend-services", "remove-backend", config.Name,
							"--instance-group", igName,
							"--instance-group-zone", config.Zone,
							"--region", config.Region,
						)
					}
				}
			}

			// Update backend service health check
			_, err = c.RunGcloudCommand(ctx,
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
					_, err = c.RunGcloudCommand(ctx,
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
				_, err = c.RunGcloudCommand(ctx,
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
			_, err = c.RunGcloudCommand(ctx,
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
	output, err := c.RunGcloudCommand(ctx,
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

// CreateOrUpdateForwardingRule is deprecated - we now rely on Cilium to create forwarding rules
// Keeping this method for backward compatibility but it should not be used
func (c *Client) CreateOrUpdateForwardingRule(ctx context.Context, config ForwardingRuleConfig) (*ForwardingRule, error) {
	// Check if forwarding rule exists
	_, err := c.RunGcloudCommand(ctx,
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

		_, err = c.RunGcloudCommandWithRetry(ctx, 3, args...)
		if err != nil {
			return nil, fmt.Errorf("failed to create forwarding rule: %w", err)
		}
	}

	// Get forwarding rule details (includes public IP)
	output, err := c.RunGcloudCommand(ctx,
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
	_, err := c.RunGcloudCommand(ctx,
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

		_, err = c.RunGcloudCommandWithRetry(ctx, 3, args...)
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

		_, err = c.RunGcloudCommand(ctx, args...)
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
	output, err := c.RunGcloudCommand(ctx,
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
	output, err := c.RunGcloudCommand(ctx,
		"compute", "backend-services", "list",
		"--regions", region,
		"--format", "json",
	)
	if err != nil {
		return nil, err
	}

	// Clean output to handle warnings or non-JSON prefixes
	output = cleanJSONOutput(output)
	if output == "" || output == "[]" {
		return []*BackendService{}, nil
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
	output, err := c.RunGcloudCommand(ctx,
		"compute", "forwarding-rules", "list",
		"--regions", region,
		"--format", "json",
	)
	if err != nil {
		return nil, err
	}

	// Clean output to handle warnings or non-JSON prefixes
	output = cleanJSONOutput(output)
	if output == "" || output == "[]" {
		return []*ForwardingRule{}, nil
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
			// Determine if this is a managed or unmanaged instance group
			// Managed instance groups don't follow the k8s-ig-* pattern
			isManagedIG := !strings.HasPrefix(ig, "k8s-ig-")

			// For managed instance groups, we need to determine the zone from the MIG itself
			if isManagedIG {
				// First try to get it as a zonal MIG
				migOutput, migErr := c.RunGcloudCommand(ctx,
					"compute", "instance-groups", "managed", "list",
					"--filter", fmt.Sprintf("name=%s", ig),
					"--format", "value(zone)",
				)
				if migErr == nil && migOutput != "" {
					// Extract zone from the output (it's a URL like: .../zones/us-central1-a)
					migZone := strings.TrimSpace(migOutput)
					if strings.Contains(migZone, "/") {
						parts := strings.Split(migZone, "/")
						migZone = parts[len(parts)-1]
					}
					zone = migZone
				} else {
					// If not found as zonal, it might be a regional MIG
					// For regional MIGs, we can't add them directly to backend services
					// Skip this MIG
					continue
				}
			}

			_, err = c.RunGcloudCommand(ctx,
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
	output, err := c.RunGcloudCommand(ctx,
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
	output, err := c.RunGcloudCommand(ctx,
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
	_, err := c.RunGcloudCommand(ctx,
		"compute", "instance-groups", "unmanaged", "add-instances", groupName,
		"--instances", instanceName,
		"--zone", zone,
	)
	return err
}

// DeleteLoadBalancer deletes only the resources we manage (firewall rules)
// Cilium manages the forwarding rule, backend service, and health checks
func (c *Client) DeleteLoadBalancer(ctx context.Context, name string) error {
	// Delete forwarding rule
	c.RunGcloudCommand(ctx,
		"compute", "forwarding-rules", "delete", fmt.Sprintf("%s-forwarding-rule", name),
		"--region", c.Region,
		"--quiet",
	)

	// Delete backend service
	c.RunGcloudCommand(ctx,
		"compute", "backend-services", "delete", fmt.Sprintf("%s-backend", name),
		"--region", c.Region,
		"--quiet",
	)

	// Delete health check
	c.RunGcloudCommand(ctx,
		"compute", "health-checks", "delete", fmt.Sprintf("%s-health-check", name),
		"--region", c.Region,
		"--quiet",
	)

	// Delete firewall rules - list all rules matching our pattern
	fwOutput, _ := c.RunGcloudCommand(ctx,
		"compute", "firewall-rules", "list",
		"--filter", fmt.Sprintf("name:%s-allow-*", name),
		"--format", "value(name)",
	)
	if fwOutput != "" {
		fwRules := strings.Split(strings.TrimSpace(fwOutput), "\n")
		for _, fwRule := range fwRules {
			if fwRule != "" {
				c.RunGcloudCommand(ctx,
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
	_, err := c.RunGcloudCommand(ctx,
		"compute", "instance-groups", "unmanaged", "delete", igName,
		"--zone", c.Zone,
		"--quiet",
	)
	
	// If failed and the error indicates it wasn't found in the configured zone,
	// list all instance groups and find the correct zone
	if err != nil && strings.Contains(err.Error(), "not found") {
		// List instance groups across all zones to find where it exists
		output, listErr := c.RunGcloudCommand(ctx,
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
			c.RunGcloudCommand(ctx,
				"compute", "instance-groups", "unmanaged", "delete", igName,
				"--zone", zone,
				"--quiet",
			)
		}
	}

	return nil
}

// GetInstanceManagedInstanceGroup checks if an instance belongs to a managed instance group
// Returns the managed instance group name if found, empty string otherwise
func (c *Client) GetInstanceManagedInstanceGroup(ctx context.Context, instanceName string, zone string) (string, error) {
	fmt.Printf("[DEBUG] Checking MIG membership for instance %s in zone %s\n", instanceName, zone)

	// First, check what instance groups exist for this instance
	// Use describe to get more detailed info
	output, err := c.RunGcloudCommand(ctx,
		"compute", "instances", "describe", instanceName,
		"--zone", zone,
		"--format", "json",
	)
	if err == nil && output != "" {
		output = cleanJSONOutput(output)
		var instance struct {
			Name      string `json:"name"`
			SelfLink  string `json:"selfLink"`
			Metadata  struct {
				Items []struct {
					Key   string `json:"key"`
					Value string `json:"value"`
				} `json:"items"`
			} `json:"metadata"`
		}

		if err := json.Unmarshal([]byte(output), &instance); err == nil {
			// Check metadata for created-by
			for _, item := range instance.Metadata.Items {
				if item.Key == "created-by" {
					fmt.Printf("[DEBUG] Instance created-by metadata: %s\n", item.Value)
					if strings.Contains(item.Value, "/instanceGroupManagers/") {
						parts := strings.Split(item.Value, "/")
						for i, part := range parts {
							if part == "instanceGroupManagers" && i+1 < len(parts) {
								migName := parts[i+1]
								fmt.Printf("[DEBUG] Instance belongs to MIG: %s (from metadata)\n", migName)
								return migName, nil
							}
						}
					}
				}
			}
		}
	}

	// Alternative method: List all instance groups and check membership
	// This is more reliable for instances that might not have metadata
	fmt.Printf("[DEBUG] Checking instance groups for instance %s\n", instanceName)

	// List all instance groups (both managed and unmanaged) in the zone
	output, err = c.RunGcloudCommand(ctx,
		"compute", "instance-groups", "list",
		"--zones", zone,
		"--format", "json",
	)
	if err == nil && output != "" {
		output = cleanJSONOutput(output)
		var groups []struct {
			Name string `json:"name"`
			Zone string `json:"zone"`
		}

		if err := json.Unmarshal([]byte(output), &groups); err == nil {
			fmt.Printf("[DEBUG] Found %d instance groups in zone %s\n", len(groups), zone)

			// Check each instance group
			for _, group := range groups {
				// Check if instance is in this group
				memberOutput, err := c.RunGcloudCommand(ctx,
					"compute", "instance-groups", "list-instances", group.Name,
					"--zone", zone,
					"--format", "value(instance)",
				)
				if err == nil {
					instances := strings.Split(strings.TrimSpace(memberOutput), "\n")
					for _, inst := range instances {
						if inst == "" {
							continue
						}
						// Extract instance name from URL if needed
						instName := inst
						if strings.Contains(inst, "/") {
							parts := strings.Split(inst, "/")
							instName = parts[len(parts)-1]
						}
						if instName == instanceName {
							fmt.Printf("[DEBUG] Found instance %s in instance group %s\n", instanceName, group.Name)

							// Now check if this is a managed instance group
							_, err := c.RunGcloudCommand(ctx,
								"compute", "instance-groups", "managed", "describe", group.Name,
								"--zone", zone,
								"--format", "value(name)",
							)
							if err == nil {
								fmt.Printf("[DEBUG] Confirmed %s is a managed instance group\n", group.Name)
								return group.Name, nil
							}

							// Try regional
							region := zone[:strings.LastIndex(zone, "-")]
							_, err = c.RunGcloudCommand(ctx,
								"compute", "instance-groups", "managed", "describe", group.Name,
								"--region", region,
								"--format", "value(name)",
							)
							if err == nil {
								fmt.Printf("[DEBUG] Confirmed %s is a regional managed instance group\n", group.Name)
								return group.Name, nil
							}
						}
					}
				}
			}
		}
	}

	// Fallback to listing MIGs if metadata approach doesn't work
	// List all managed instance groups in the zone
	output, err = c.RunGcloudCommand(ctx,
		"compute", "instance-groups", "managed", "list",
		"--zones", zone,
		"--format", "json",
	)
	if err != nil {
		return "", fmt.Errorf("failed to list managed instance groups: %w", err)
	}

	// Clean output to handle warnings or non-JSON prefixes
	output = cleanJSONOutput(output)
	if output == "" || output == "[]" {
		fmt.Printf("[DEBUG] No zonal managed instance groups found in zone %s\n", zone)
		// Also check regional MIGs
		region := zone[:strings.LastIndex(zone, "-")]
		fmt.Printf("[DEBUG] Checking regional MIGs in region %s\n", region)

		output, err = c.RunGcloudCommand(ctx,
			"compute", "instance-groups", "managed", "list",
			"--regions", region,
			"--format", "json",
		)
		if err != nil {
			fmt.Printf("[DEBUG] Failed to list regional MIGs: %v\n", err)
			return "", nil
		}

		output = cleanJSONOutput(output)
		if output == "" || output == "[]" {
			fmt.Printf("[DEBUG] No regional managed instance groups found\n")
			return "", nil
		}
	}

	// Parse the MIG list
	var migs []struct {
		Name     string `json:"name"`
		Zone     string `json:"zone"`
		SelfLink string `json:"selfLink"`
	}
	if err := json.Unmarshal([]byte(output), &migs); err != nil {
		// If still failing, it might be empty or no MIGs exist
		if strings.Contains(output, "Listed 0 items") {
			return "", nil
		}
		return "", fmt.Errorf("failed to parse managed instance groups: %w", err)
	}

	fmt.Printf("[DEBUG] Found %d MIGs, checking each one\n", len(migs))

	// Check each MIG to see if it contains our instance
	for _, mig := range migs {
		// List instances in this MIG
		instancesOutput, err := c.RunGcloudCommand(ctx,
			"compute", "instance-groups", "managed", "list-instances", mig.Name,
			"--zone", zone,
			"--format", "value(instance)",
		)
		if err != nil {
			// Skip this MIG if we can't list its instances
			continue
		}

		// Check if our instance is in this MIG
		instances := strings.Split(strings.TrimSpace(instancesOutput), "\n")
		for _, inst := range instances {
			if inst == "" {
				continue
			}
			// Extract instance name from URL if needed
			instName := inst
			if strings.Contains(inst, "/") {
				parts := strings.Split(inst, "/")
				instName = parts[len(parts)-1]
			}
			if instName == instanceName {
				fmt.Printf("[DEBUG] Found instance %s in MIG %s (via fallback method)\n", instanceName, mig.Name)
				return mig.Name, nil
			}
		}
	}

	fmt.Printf("[DEBUG] Instance %s not found in any MIG\n", instanceName)
	return "", nil
}

// GetNodeNetwork gets the VPC network that a node (instance) belongs to
func (c *Client) GetNodeNetwork(ctx context.Context, nodeName string, zone string) (string, error) {
	// Get instance details to find its network interface
	output, err := c.RunGcloudCommand(ctx,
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

	// Log input nodes for debugging
	fmt.Printf("[DEBUG] GetOrCreateSharedInstanceGroups called with %d nodes\n", len(nodes))
	for i, node := range nodes {
		fmt.Printf("[DEBUG] Node %d: Name=%s, Zone=%s, MIG=%s\n", i, node.Name, node.Zone, node.ManagedInstanceGroup)
	}

	// Separate nodes into managed and unmanaged groups
	managedIGs := make(map[string]bool)
	unmanagedNodesByZone := make(map[string][]string)

	for _, node := range nodes {
		if node.ManagedInstanceGroup != "" {
			// Node belongs to a managed instance group
			fmt.Printf("[DEBUG] Node %s belongs to MIG %s\n", node.Name, node.ManagedInstanceGroup)
			managedIGs[node.ManagedInstanceGroup] = true
			c.nodeToInstanceGroup[node.Name] = node.ManagedInstanceGroup
		} else {
			// Node needs to be added to an unmanaged instance group
			fmt.Printf("[DEBUG] Node %s has no MIG, will create unmanaged IG\n", node.Name)
			unmanagedNodesByZone[node.Zone] = append(unmanagedNodesByZone[node.Zone], node.Name)
		}
	}

	var instanceGroups []string

	// Add all managed instance groups to the result
	fmt.Printf("[DEBUG] Found %d managed instance groups\n", len(managedIGs))
	for migName := range managedIGs {
		fmt.Printf("[DEBUG] Adding MIG to result: %s\n", migName)
		instanceGroups = append(instanceGroups, migName)
	}

	// Create or update shared unmanaged instance groups for remaining nodes
	fmt.Printf("[DEBUG] Creating unmanaged instance groups for %d zones\n", len(unmanagedNodesByZone))
	for zone, nodeNames := range unmanagedNodesByZone {
		// Use a consistent naming pattern for shared instance groups
		igName := fmt.Sprintf("k8s-ig-%s", zone)
		fmt.Printf("[DEBUG] Creating/updating unmanaged IG %s with %d nodes\n", igName, len(nodeNames))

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

	fmt.Printf("[DEBUG] Final result: %d instance groups (MIGs + unmanaged)\n", len(instanceGroups))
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