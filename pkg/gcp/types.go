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

// HealthCheckConfig defines the configuration for a health check
type HealthCheckConfig struct {
	Name     string
	Port     int32
	Region   string
	Interval int32
	Timeout  int32
}

// HealthCheck represents a GCP health check
type HealthCheck struct {
	Name               string          `json:"name"`
	SelfLink           string          `json:"selfLink"`
	Description        string          `json:"description,omitempty"`
	CheckIntervalSec   int32           `json:"checkIntervalSec,omitempty"`
	TimeoutSec         int32           `json:"timeoutSec,omitempty"`
	HealthyThreshold   int32           `json:"healthyThreshold,omitempty"`
	UnhealthyThreshold int32           `json:"unhealthyThreshold,omitempty"`
	Type               string          `json:"type,omitempty"`
	TcpHealthCheck     *TcpHealthCheck `json:"tcpHealthCheck,omitempty"`
}

// TcpHealthCheck represents TCP health check configuration
type TcpHealthCheck struct {
	Port              int32  `json:"port,omitempty"`
	PortName          string `json:"portName,omitempty"`
	PortSpecification string `json:"portSpecification,omitempty"`
	ProxyHeader       string `json:"proxyHeader,omitempty"`
	Request           string `json:"request,omitempty"`
	Response          string `json:"response,omitempty"`
}

// InstanceGroupConfig defines the configuration for an instance group
type InstanceGroupConfig struct {
	Name      string
	Zone      string
	Instances []string
}

// InstanceGroup represents a GCP instance group
type InstanceGroup struct {
	Name        string   `json:"name"`
	Zone        string   `json:"zone"`
	SelfLink    string   `json:"selfLink"`
	Instances   []string `json:"instances,omitempty"`
	Description string   `json:"description,omitempty"`
	Size        int32    `json:"size,omitempty"`
}

// BackendServiceConfig defines the configuration for a backend service
type BackendServiceConfig struct {
	Name                string
	Region              string
	HealthCheck         string
	InstanceGroups      []string
	Protocol            string
	Zone                string
	LoadBalancingScheme string // EXTERNAL or INTERNAL
}

// BackendService represents a GCP backend service
type BackendService struct {
	Name                string              `json:"name"`
	SelfLink            string              `json:"selfLink"`
	Description         string              `json:"description,omitempty"`
	Protocol            string              `json:"protocol,omitempty"`
	HealthChecks        []string            `json:"healthChecks,omitempty"`
	Backends            []Backend           `json:"backends,omitempty"`
	TimeoutSec          int32               `json:"timeoutSec,omitempty"`
	Port                int32               `json:"port,omitempty"`
	PortName            string              `json:"portName,omitempty"`
	EnableCDN           bool                `json:"enableCDN,omitempty"`
	SessionAffinity     string              `json:"sessionAffinity,omitempty"`
	LoadBalancingScheme string              `json:"loadBalancingScheme,omitempty"`
	ConnectionDraining  *ConnectionDraining `json:"connectionDraining,omitempty"`
}

// Backend represents a backend in a backend service
type Backend struct {
	Group                     string  `json:"group,omitempty"`
	BalancingMode             string  `json:"balancingMode,omitempty"`
	MaxUtilization            float64 `json:"maxUtilization,omitempty"`
	MaxRate                   int32   `json:"maxRate,omitempty"`
	MaxRatePerInstance        float64 `json:"maxRatePerInstance,omitempty"`
	MaxConnections            int32   `json:"maxConnections,omitempty"`
	MaxConnectionsPerInstance int32   `json:"maxConnectionsPerInstance,omitempty"`
	CapacityScaler            float64 `json:"capacityScaler,omitempty"`
	Description               string  `json:"description,omitempty"`
}

// ConnectionDraining represents connection draining configuration
type ConnectionDraining struct {
	DrainingTimeoutSec int32 `json:"drainingTimeoutSec,omitempty"`
}

// ForwardingRuleConfig defines the configuration for a forwarding rule
type ForwardingRuleConfig struct {
	Name                string
	Region              string
	BackendService      string
	Ports               []string
	LoadBalancingScheme string // EXTERNAL or INTERNAL
	Network             string // Required for INTERNAL
	Subnetwork          string // Optional for INTERNAL
}

// ForwardingRule represents a GCP forwarding rule
type ForwardingRule struct {
	Name                string   `json:"name"`
	SelfLink            string   `json:"selfLink"`
	Description         string   `json:"description,omitempty"`
	Region              string   `json:"region,omitempty"`
	IPAddress           string   `json:"IPAddress,omitempty"`
	IPProtocol          string   `json:"IPProtocol,omitempty"`
	PortRange           string   `json:"portRange,omitempty"`
	Ports               []string `json:"ports,omitempty"`
	Target              string   `json:"target,omitempty"`
	BackendService      string   `json:"backendService,omitempty"`
	LoadBalancingScheme string   `json:"loadBalancingScheme,omitempty"`
	NetworkTier         string   `json:"networkTier,omitempty"`
	Network             string   `json:"network,omitempty"`
	Subnetwork          string   `json:"subnetwork,omitempty"`
	AllPorts            bool     `json:"allPorts,omitempty"`
}

// FirewallRuleConfig defines the configuration for a firewall rule
type FirewallRuleConfig struct {
	Name         string
	Network      string
	SourceRanges []string
	Tags         []string
	Ports        []string
	Protocol     string
}

// FirewallRule represents a GCP firewall rule
type FirewallRule struct {
	Name                  string             `json:"name"`
	SelfLink              string             `json:"selfLink,omitempty"`
	Description           string             `json:"description,omitempty"`
	Network               string             `json:"network,omitempty"`
	Priority              int32              `json:"priority,omitempty"`
	SourceRanges          []string           `json:"sourceRanges,omitempty"`
	DestinationRanges     []string           `json:"destinationRanges,omitempty"`
	SourceTags            []string           `json:"sourceTags,omitempty"`
	TargetTags            []string           `json:"targetTags,omitempty"`
	SourceServiceAccounts []string           `json:"sourceServiceAccounts,omitempty"`
	TargetServiceAccounts []string           `json:"targetServiceAccounts,omitempty"`
	Allowed               []FirewallAllowed  `json:"allowed,omitempty"`
	Denied                []FirewallDenied   `json:"denied,omitempty"`
	Direction             string             `json:"direction,omitempty"`
	Disabled              bool               `json:"disabled,omitempty"`
	LogConfig             *FirewallLogConfig `json:"logConfig,omitempty"`
}

// FirewallAllowed represents allowed traffic configuration
type FirewallAllowed struct {
	IPProtocol string   `json:"IPProtocol,omitempty"`
	Ports      []string `json:"ports,omitempty"`
}

// FirewallDenied represents denied traffic configuration
type FirewallDenied struct {
	IPProtocol string   `json:"IPProtocol,omitempty"`
	Ports      []string `json:"ports,omitempty"`
}

// FirewallLogConfig represents firewall logging configuration
type FirewallLogConfig struct {
	Enable   bool   `json:"enable,omitempty"`
	Metadata string `json:"metadata,omitempty"`
}

// NodeInfo contains information about a node
type NodeInfo struct {
	Name string
	Zone string
	ManagedInstanceGroup string // Name of the managed instance group if the node belongs to one
}
