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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EDIT THIS FILE!  THIS IS SCAFFOLDING FOR YOU TO OWN!
// NOTE: json tags are required.  Any new fields you add must have json tags for the fields to be serialized.

// LoadBalancerSpec defines the desired state of LoadBalancer
type LoadBalancerSpec struct {
	// ServiceName is the name of the service to expose
	ServiceName string `json:"serviceName"`

	// ServiceNamespace is the namespace of the service
	ServiceNamespace string `json:"serviceNamespace"`

	// Region is the GCP region for the load balancer
	Region string `json:"region"`

	// Zone is the GCP zone for unmanaged instance groups
	Zone string `json:"zone"`

	// Network is the GCP network name to use (defaults to "default" if not specified)
	// +optional
	Network string `json:"network,omitempty"`

	// Subnetwork is the GCP subnetwork name for Internal Load Balancer
	// +optional
	Subnetwork string `json:"subnetwork,omitempty"`

	// LoadBalancerType specifies whether this is an Internal or External load balancer
	// Valid values are "Internal" or "External" (default is "External")
	// +optional
	LoadBalancerType string `json:"loadBalancerType,omitempty"`

	// Ports defines the ports to expose
	Ports []PortMapping `json:"ports"`

	// HealthCheck configuration
	// +optional
	HealthCheck HealthCheckConfig `json:"healthCheck,omitempty"`

	// FirewallRules for the load balancer
	// +optional
	FirewallRules FirewallConfig `json:"firewallRules,omitempty"`
}

// PortMapping defines port mapping configuration
type PortMapping struct {
	// Protocol (TCP/UDP)
	Protocol string `json:"protocol"`

	// Port is the external port
	Port int32 `json:"port"`

	// TargetPort is the backend port
	TargetPort int32 `json:"targetPort"`

	// NodePort is the node port to use
	// +optional
	NodePort int32 `json:"nodePort,omitempty"`
}

// HealthCheckConfig defines health check settings
type HealthCheckConfig struct {
	// Port for health check
	Port int32 `json:"port"`

	// Path for HTTP health check
	// +optional
	Path string `json:"path,omitempty"`

	// IntervalSeconds between health checks
	// +optional
	IntervalSeconds int32 `json:"intervalSeconds,omitempty"`

	// TimeoutSeconds for health check
	// +optional
	TimeoutSeconds int32 `json:"timeoutSeconds,omitempty"`

	// HealthyThreshold to mark backend as healthy
	// +optional
	HealthyThreshold int32 `json:"healthyThreshold,omitempty"`

	// UnhealthyThreshold to mark backend as unhealthy
	// +optional
	UnhealthyThreshold int32 `json:"unhealthyThreshold,omitempty"`
}

// FirewallConfig defines firewall rules
type FirewallConfig struct {
	// SourceRanges allowed to access the load balancer
	// +optional
	SourceRanges []string `json:"sourceRanges,omitempty"`

	// Tags to apply to the firewall rules
	// +optional
	Tags []string `json:"tags,omitempty"`
}

// LoadBalancerStatus defines the observed state of LoadBalancer
type LoadBalancerStatus struct {
	// PublicIP is the assigned public IP address
	// +optional
	PublicIP string `json:"publicIP,omitempty"`

	// State of the load balancer
	// +optional
	State string `json:"state,omitempty"`

	// InstanceGroups managed by this load balancer
	// +optional
	InstanceGroups []string `json:"instanceGroups,omitempty"`

	// BackendService name in GCP
	// +optional
	BackendService string `json:"backendService,omitempty"`

	// ForwardingRule name in GCP
	// +optional
	ForwardingRule string `json:"forwardingRule,omitempty"`

	// LastUpdated timestamp
	// +optional
	LastUpdated metav1.Time `json:"lastUpdated,omitempty"`

	// Conditions represent the latest available observations
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status
//+kubebuilder:printcolumn:name="Service",type="string",JSONPath=".spec.serviceName"
//+kubebuilder:printcolumn:name="Public IP",type="string",JSONPath=".status.publicIP"
//+kubebuilder:printcolumn:name="State",type="string",JSONPath=".status.state"
//+kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// LoadBalancer is the Schema for the loadbalancers API
type LoadBalancer struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   LoadBalancerSpec   `json:"spec,omitempty"`
	Status LoadBalancerStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// LoadBalancerList contains a list of LoadBalancer
type LoadBalancerList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []LoadBalancer `json:"items"`
}

func init() {
	SchemeBuilder.Register(&LoadBalancer{}, &LoadBalancerList{})
}
