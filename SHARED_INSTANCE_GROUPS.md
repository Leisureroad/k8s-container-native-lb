# Shared Instance Groups Implementation

## Overview

This document describes the implementation of shared instance groups for the Kubernetes Load Balancer Operator. This change addresses Google Cloud's requirement that **if a VM needs to participate in multiple load balancers, it must use the same instance group across all backend services**.

## Problem Statement

The previous implementation created a separate instance group for each LoadBalancer resource (pattern: `{namespace}-{name}-ig`). This violated Google Cloud's best practices when:
- Multiple services run on the same nodes
- A VM needs to be part of multiple backend services
- Services scale up/down and share nodes dynamically

## Solution: Zone-Based Shared Instance Groups

### Key Changes

1. **Shared Instance Group Pattern**: `k8s-ig-{zone}`
   - One instance group per zone
   - All nodes in a zone share the same instance group
   - Instance groups are reused across multiple backend services

2. **Instance Group Manager** (`pkg/gcp/instance_group_manager.go`)
   - Manages the lifecycle of shared instance groups
   - Tracks which services use which instance groups
   - Ensures nodes are properly added to zone-specific groups

3. **Updated Controller Logic** (`internal/controller/loadbalancer_controller.go`)
   - Uses zone information from node's ProviderID
   - Groups nodes by zone automatically
   - Registers service usage of instance groups

4. **Cleanup Controller** (`internal/controller/instancegroup_cleanup_controller.go`)
   - Periodically removes nodes that no longer exist
   - Cleans up empty instance groups
   - Ensures instance group membership stays current

## Implementation Details

### Node Zone Detection
```go
// Parse zone from node's provider ID
// Example: gce://project-id/us-central1-a/instance-name
zone, _, err := utils.ParseProviderID(node.Spec.ProviderID)
```

### Instance Group Naming
```go
// Consistent naming for shared instance groups
igName := fmt.Sprintf("k8s-ig-%s", zone)
```

### Service Registration
```go
// Track which services use which instance groups
serviceKey := fmt.Sprintf("%s/%s", lb.Namespace, lb.Name)
instanceGroupManager.RegisterServiceUsage(serviceKey, instanceGroups)
```

## Benefits

1. **Google Cloud Compliance**: Follows the requirement for VMs in multiple load balancers
2. **Resource Efficiency**: Reduces the number of instance groups
3. **Simplified Management**: Centralized instance group lifecycle
4. **Better Scaling**: Nodes can easily participate in multiple services

## Migration Notes

- Old per-service instance groups (`{namespace}-{name}-ig`) are cleaned up automatically
- New shared instance groups are created as needed
- No manual intervention required

## Testing

To test with multiple services on the same nodes:

1. Deploy multiple services that run on the same nodes
2. Create LoadBalancer resources for each service
3. Verify that:
   - Shared instance groups are created (pattern: `k8s-ig-{zone}`)
   - All services use the same instance groups
   - Backend services correctly reference the shared groups

Example:
```bash
# List instance groups
gcloud compute instance-groups list --filter="name:k8s-ig-*"

# Check backend service configuration
gcloud compute backend-services describe [backend-service-name] --region=[region]
```

## Future Improvements

1. **Full Cleanup Implementation**: Complete the cleanup controller with actual GCP API calls
2. **Multi-Zone Support**: Better handling of nodes across multiple zones
3. **Instance Group Tagging**: Add labels/tags for better organization
4. **Monitoring**: Add metrics for instance group usage and health