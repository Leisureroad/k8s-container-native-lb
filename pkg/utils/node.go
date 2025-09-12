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

package utils

import (
	"fmt"
	"strings"
)

// ParseProviderID parses a GCE provider ID to extract zone and instance name
// Example: gce://project-id/us-central1-a/instance-name
func ParseProviderID(providerID string) (zone, instance string, err error) {
	if !strings.HasPrefix(providerID, "gce://") {
		return "", "", fmt.Errorf("providerID is not for GCE: %s", providerID)
	}
	parts := strings.Split(strings.TrimPrefix(providerID, "gce://"), "/")
	if len(parts) != 3 {
		return "", "", fmt.Errorf("unexpected format for providerID: %s", providerID)
	}
	zone = parts[1]
	instance = parts[2]
	return zone, instance, nil
}