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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// AliasIPConfigSpec defines the desired state of AliasIPConfig
type AliasIPConfigSpec struct {
	// IPAliasRangeName is the name of the pre-defined secondary IP range in the VPC subnetwork.
	// This name will be used when assigning the node's pod CIDR to the GCE instance.
	// +kubebuilder:validation:Required
	IPAliasRangeName string `json:"ipAliasRangeName"`
}

// AliasIPConfigStatus defines the observed state of AliasIPConfig
type AliasIPConfigStatus struct {
	// NodeStatus maps node names to their status, including assigned CIDR and ProviderID.
	// +optional
	NodeStatus map[string]NodeStatus `json:"nodeStatus,omitempty"`
}

// NodeStatus holds the status information for a single node.
type NodeStatus struct {
	// AssignedCIDR is the CIDR range assigned to the node.
	AssignedCIDR string `json:"assignedCIDR,omitempty"`
	// ProviderID is the cloud provider's unique identifier for the node.
	ProviderID string `json:"providerID,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
//+kubebuilder:metadata:annotations="api-approved.kubernetes.io=unapproved for internal use"

// AliasIPConfig is the Schema for the aliasipconfigs API
type AliasIPConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   AliasIPConfigSpec   `json:"spec,omitempty"`
	Status AliasIPConfigStatus `json:"status,omitempty"`
}

//+kubebuilder:object:root=true

// AliasIPConfigList contains a list of AliasIPConfig
type AliasIPConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AliasIPConfig `json:"items"`
}

func init() {
	SchemeBuilder.Register(&AliasIPConfig{}, &AliasIPConfigList{})
}
