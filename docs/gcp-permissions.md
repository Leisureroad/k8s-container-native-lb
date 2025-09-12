# GCP IAM Permissions Required

This document lists all the GCP IAM permissions required for the Unified GCP Kubernetes Operator to function properly.

## Required Permissions

The operator needs the following permissions to manage GCP resources:

### Compute Engine Permissions

#### Instance Groups
- `compute.instanceGroups.create` - Create new unmanaged instance groups
- `compute.instanceGroups.delete` - Delete instance groups
- `compute.instanceGroups.get` - Read instance group details
- `compute.instanceGroups.list` - List instance groups
- `compute.instanceGroups.update` - Update instance groups (add/remove instances)
- `compute.instanceGroups.use` - Use instance groups in backend services

#### Backend Services
- `compute.backendServices.create` - Create backend services
- `compute.backendServices.delete` - Delete backend services
- `compute.backendServices.get` - Read backend service details
- `compute.backendServices.list` - List backend services
- `compute.backendServices.update` - Update backend services
- `compute.backendServices.use` - Use backend services in forwarding rules

#### Forwarding Rules
- `compute.forwardingRules.create` - Create forwarding rules
- `compute.forwardingRules.delete` - Delete forwarding rules
- `compute.forwardingRules.get` - Read forwarding rule details
- `compute.forwardingRules.list` - List forwarding rules

#### Health Checks
- `compute.regionHealthChecks.create` - Create regional health checks
- `compute.regionHealthChecks.delete` - Delete health checks
- `compute.regionHealthChecks.get` - Read health check details
- `compute.regionHealthChecks.update` - Update health checks
- `compute.regionHealthChecks.use` - Use health checks in backend services

#### Firewall Rules
- `compute.firewalls.create` - Create firewall rules
- `compute.firewalls.delete` - Delete firewall rules
- `compute.firewalls.get` - Read firewall rule details
- `compute.firewalls.update` - Update firewall rules

#### Instances (for Alias IP functionality)
- `compute.instances.get` - Read instance details
- `compute.instances.list` - List instances
- `compute.instances.updateNetworkInterface` - Update network interfaces (for alias IPs)

#### Networks
- `compute.networks.get` - Read network details
- `compute.subnetworks.get` - Read subnetwork details
- `compute.subnetworks.use` - Use subnetworks

## Service Account Setup

### Option 1: Use Predefined Roles (Recommended for Testing)

Grant the following roles to your service account:

```bash
# Get your service account email
SERVICE_ACCOUNT="your-service-account@your-project.iam.gserviceaccount.com"
PROJECT_ID="your-project-id"

# Grant Compute Load Balancer Admin role
gcloud projects add-iam-policy-binding ${PROJECT_ID} \
    --member="serviceAccount:${SERVICE_ACCOUNT}" \
    --role="roles/compute.loadBalancerAdmin"

# Grant Compute Instance Admin role (for instance group management)
gcloud projects add-iam-policy-binding ${PROJECT_ID} \
    --member="serviceAccount:${SERVICE_ACCOUNT}" \
    --role="roles/compute.instanceAdmin.v1"

# Grant Compute Security Admin role (for firewall rules)
gcloud projects add-iam-policy-binding ${PROJECT_ID} \
    --member="serviceAccount:${SERVICE_ACCOUNT}" \
    --role="roles/compute.securityAdmin"
```

### Option 2: Create Custom Role (Recommended for Production)

Create a custom role with only the required permissions:

```bash
# Create custom role
gcloud iam roles create k8sLbOperator \
    --project=${PROJECT_ID} \
    --title="Kubernetes Load Balancer Operator" \
    --description="Custom role for Kubernetes Load Balancer Operator" \
    --permissions="\
compute.instanceGroups.create,\
compute.instanceGroups.delete,\
compute.instanceGroups.get,\
compute.instanceGroups.list,\
compute.instanceGroups.update,\
compute.instanceGroups.use,\
compute.backendServices.create,\
compute.backendServices.delete,\
compute.backendServices.get,\
compute.backendServices.list,\
compute.backendServices.update,\
compute.backendServices.use,\
compute.forwardingRules.create,\
compute.forwardingRules.delete,\
compute.forwardingRules.get,\
compute.forwardingRules.list,\
compute.regionHealthChecks.create,\
compute.regionHealthChecks.delete,\
compute.regionHealthChecks.get,\
compute.regionHealthChecks.update,\
compute.regionHealthChecks.use,\
compute.firewalls.create,\
compute.firewalls.delete,\
compute.firewalls.get,\
compute.firewalls.update,\
compute.instances.get,\
compute.instances.list,\
compute.instances.updateNetworkInterface,\
compute.networks.get,\
compute.subnetworks.get,\
compute.subnetworks.use"

# Grant custom role to service account
gcloud projects add-iam-policy-binding ${PROJECT_ID} \
    --member="serviceAccount:${SERVICE_ACCOUNT}" \
    --role="projects/${PROJECT_ID}/roles/k8sLbOperator"
```

## Workload Identity (Recommended for GKE)

If running on GKE with Workload Identity:

```bash
# Create Google Service Account
gcloud iam service-accounts create k8s-lb-operator \
    --project=${PROJECT_ID}

# Grant permissions (using custom role or predefined roles as shown above)

# Enable workload identity binding
kubectl annotate serviceaccount controller-manager \
    -n k8s-lb-operator-system \
    iam.gke.io/gcp-service-account=k8s-lb-operator@${PROJECT_ID}.iam.gserviceaccount.com

# Create IAM policy binding
gcloud iam service-accounts add-iam-policy-binding \
    k8s-lb-operator@${PROJECT_ID}.iam.gserviceaccount.com \
    --role roles/iam.workloadIdentityUser \
    --member "serviceAccount:${PROJECT_ID}.svc.id.goog[k8s-lb-operator-system/controller-manager]"
```

## Application Default Credentials

If running outside of GKE or without Workload Identity:

```bash
# Download service account key
gcloud iam service-accounts keys create key.json \
    --iam-account=k8s-lb-operator@${PROJECT_ID}.iam.gserviceaccount.com

# Set environment variable
export GOOGLE_APPLICATION_CREDENTIALS=/path/to/key.json
```

## Troubleshooting Permission Issues

To check current permissions:

```bash
# List current IAM policy bindings for a service account
gcloud projects get-iam-policy ${PROJECT_ID} \
    --flatten="bindings[].members" \
    --filter="bindings.members:serviceAccount:${SERVICE_ACCOUNT}" \
    --format="table(bindings.role)"

# Test specific permissions
gcloud projects test-iam-permissions ${PROJECT_ID} \
    --permissions=compute.instanceGroups.update,compute.instanceGroups.create
```

## Security Best Practices

1. **Use Workload Identity** when running on GKE
2. **Create custom roles** with minimal required permissions
3. **Rotate service account keys** regularly if using key files
4. **Enable audit logging** for tracking permission usage
5. **Use separate service accounts** for different environments (dev/staging/prod)