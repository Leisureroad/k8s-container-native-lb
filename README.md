# Kubernetes LoadBalancer Operator for Cilium on GCP

A Kubernetes operator that integrates Cilium-managed LoadBalancer services with Google Cloud Platform (GCP) infrastructure, supporting both Managed Instance Groups (MIGs) and unmanaged instances.

## Overview

This operator bridges Cilium's LoadBalancer IP allocation (LB-IPAM) with GCP's load balancing infrastructure. It automatically detects your infrastructure type and adapts:

- **MIG-Managed Nodes**: Operator detects MIGs and lets Cilium handle all GCP resources (backend services, forwarding rules)
- **Unmanaged Nodes**: Operator creates and manages GCP resources (instance groups, backend services, forwarding rules)
- **Mixed Environments**: Automatically handles nodes transitioning between managed and unmanaged states

## Architecture

### High-Level Flow

```
┌─────────────────┐
│  User creates   │
│  Service with   │
│  annotations    │
└────────┬────────┘
         │
         v
┌─────────────────────────────────────────────────────────┐
│           ServiceWatcher (watches Services)             │
│  • Detects loadbalancer.io/expose="true"              │
│  • Waits for Cilium to allocate IP (LB-IPAM)          │
│  • Creates LoadBalancer CR                             │
└────────┬────────────────────────────────────────────────┘
         │
         v
┌─────────────────────────────────────────────────────────┐
│      LoadBalancerReconciler (reconciles LB CRs)        │
│                                                         │
│  Decision Tree:                                        │
│  1. Check node infrastructure type                     │
│     ├─ All nodes in MIGs? → Skip GCP resource creation│
│     │   • Return cilium-managed status                │
│     │   • Cilium handles everything                   │
│     └─ Unmanaged nodes? → Create GCP resources        │
│         • Create unmanaged instance groups             │
│         • Create backend service                       │
│         • Create forwarding rule                       │
│         • Create firewall rules                        │
└─────────────────────────────────────────────────────────┘
```

### Component Architecture

```mermaid
graph TB
    subgraph "Kubernetes Cluster"
        SVC[Service<br/>type: LoadBalancer]
        LBCR[LoadBalancer CR]
        PODS[Pods]
        NODES[Nodes]
    end

    subgraph "Operator Controllers"
        SW[ServiceWatcher]
        LBR[LoadBalancer<br/>Reconciler]
        IGC[InstanceGroup<br/>Cleanup]
    end

    subgraph "Cilium"
        LBIPAM[LB-IPAM]
        CILBS[Backend Service<br/>Manager]
        CILFR[Forwarding Rule<br/>Manager]
    end

    subgraph "GCP - MIG Scenario"
        MIG[Managed Instance<br/>Groups]
        CILGCP[Cilium-Created<br/>GCP Resources]
    end

    subgraph "GCP - Unmanaged Scenario"
        UIG[Unmanaged Instance<br/>Groups k8s-ig-*]
        BS[Backend Service]
        FR[Forwarding Rule]
        FW[Firewall Rules]
    end

    SVC -->|1. Watches| SW
    SW -->|2. Waits for IP| LBIPAM
    LBIPAM -->|3. Allocates IP| SVC
    SW -->|4. Creates| LBCR
    LBCR -->|5. Reconciles| LBR

    LBR -->|MIG Detection| NODES
    LBR -.->|All MIGs?| CILBS
    CILBS -.->|Creates| CILGCP
    CILGCP -.->|Uses| MIG

    LBR -->|Unmanaged?| UIG
    UIG -->|Adds nodes| NODES
    LBR -->|Creates| BS
    LBR -->|Creates| FR
    LBR -->|Creates| FW

    IGC -->|Cleans up unused| UIG
```

## Key Controllers

### 1. ServiceWatcher
**Purpose**: Watches Kubernetes Services and creates LoadBalancer CRs

**Flow**:
1. Watches for Services with `loadbalancer.io/expose="true"`
2. Detects if Internal or External LB based on `networking.gke.io/load-balancer-type`
3. Waits for Cilium LB-IPAM to allocate an IP address
4. Creates/updates `LoadBalancer` custom resource
5. Handles service deletion by cleaning up LoadBalancer CRs

**Key Logic**:
- For Internal LBs: Requires `networking.gke.io/internal-load-balancer-subnet` annotation
- Sets `loadbalancer.io/cilium-managed="true"` on LoadBalancer CR
- Stores Cilium-allocated IP in `loadbalancer.io/cilium-lb-ip` annotation

### 2. LoadBalancerReconciler
**Purpose**: Reconciles LoadBalancer CRs and manages GCP infrastructure

**Decision Logic**:

```
START
  │
  ├─ Check: All nodes in MIGs?
  │   ├─ YES → Return early with "cilium-managed" status
  │   │        (Cilium handles all GCP resources)
  │   │
  │   └─ NO → Continue to manage GCP resources
  │       │
  │       ├─ Create/update unmanaged instance groups (k8s-ig-<zone>)
  │       ├─ Check if Cilium backend service exists
  │       │   ├─ YES & all MIGs → Use Cilium's backend service
  │       │   └─ NO or mixed → Create operator-managed backend service
  │       │
  │       ├─ Create forwarding rule (use Cilium IP if available)
  │       ├─ Create firewall rules for node ports
  │       └─ Update LoadBalancer CR status
```

**MIG Detection**:
- Queries GCP API: `GetInstanceManagedInstanceGroup()` for each node
- If ALL nodes return a MIG name → Full Cilium mode
- If SOME/NO nodes in MIGs → Operator-managed mode

### 3. InstanceGroupCleanupReconciler
**Purpose**: Periodic cleanup of unused instance groups

**Flow**:
1. Runs on a schedule (periodic reconciliation)
2. Lists all `k8s-ig-*` instance groups
3. Checks which services are using each group
4. Deletes groups with no active service usage

## Installation

### Prerequisites

- Kubernetes cluster v1.28+ on GCP
- **Cilium CNI** v1.15+ with LB-IPAM enabled
- Nodes running on GCE instances (MIG or unmanaged)
- GCP service account with permissions:
  - `compute.instances.*`
  - `compute.instanceGroups.*`
  - `compute.backendServices.*`
  - `compute.forwardingRules.*`
  - `compute.firewalls.*`
  - `compute.healthChecks.*`

### Setup GCP Project

```bash
export PROJECT_ID="your-project-id"
export REGION="asia-southeast1"
export ZONE="asia-southeast1-a"

gcloud config set project $PROJECT_ID

# Enable required APIs
gcloud services enable \
  compute.googleapis.com \
  cloudresourcemanager.googleapis.com \
  servicenetworking.googleapis.com \
  cloudbuild.googleapis.com \
  artifactregistry.googleapis.com

# Grant permissions to default compute service account
export PROJECT_NUMBER=$(gcloud projects describe $PROJECT_ID --format="value(projectNumber)")
export GCE_SA="${PROJECT_NUMBER}-compute@developer.gserviceaccount.com"

gcloud projects add-iam-policy-binding $PROJECT_ID \
  --member="serviceAccount:$GCE_SA" \
  --role="roles/compute.instanceAdmin.v1"

gcloud projects add-iam-policy-binding $PROJECT_ID \
  --member="serviceAccount:$GCE_SA" \
  --role="roles/compute.networkAdmin"
```

### Deploy Infrastructure

```bash
# Create VPC, subnet, and Kubernetes cluster
gcloud builds submit \
  --config=cloudbuild-provisioning.yaml \
  --region=$REGION \
  --project=$PROJECT_ID

# Build and deploy the operator
gcloud builds submit \
  --config=cloudbuild-deploy-operator.yaml \
  --region=$REGION \
  --project=$PROJECT_ID
```

### Configure Cilium LB-IPAM

Create an IP pool for Cilium to allocate LoadBalancer IPs:

```yaml
apiVersion: cilium.io/v2alpha1
kind: CiliumLoadBalancerIPPool
metadata:
  name: internal-pool
spec:
  blocks:
  - cidr: 10.168.0.100/28  # Adjust to your VPC range
```

For L2 announcements (if needed):

```yaml
apiVersion: cilium.io/v2alpha1
kind: CiliumL2AnnouncementPolicy
metadata:
  name: l2-policy
spec:
  serviceSelector:
    matchLabels: {}
  nodeSelector:
    matchLabels: {}
  interfaces:
  - ^ens.*
  - ^eth.*
  loadBalancerIPs: true
```

## Usage

### Creating a LoadBalancer Service

#### Internal LoadBalancer Example

```yaml
apiVersion: v1
kind: Service
metadata:
  name: my-internal-service
  annotations:
    # Required: Enable the operator
    loadbalancer.io/expose: "true"
    loadbalancer.io/cilium-managed: "true"

    # Required for Internal LB
    networking.gke.io/load-balancer-type: "Internal"
    networking.gke.io/internal-load-balancer-subnet: "k8s-subnet"

    # Optional: Specify region/zone
    loadbalancer.io/region: "asia-southeast1"
    loadbalancer.io/zone: "asia-southeast1-a"
spec:
  type: LoadBalancer
  loadBalancerClass: io.cilium/l2-announcer  # Bypass GCE cloud provider
  selector:
    app: nginx
  ports:
  - port: 8080
    targetPort: 80
    protocol: TCP
```

#### External LoadBalancer Example

```yaml
apiVersion: v1
kind: Service
metadata:
  name: my-external-service
  annotations:
    loadbalancer.io/expose: "true"
    loadbalancer.io/cilium-managed: "true"
    loadbalancer.io/region: "asia-southeast1"
    loadbalancer.io/zone: "asia-southeast1-a"
spec:
  type: LoadBalancer
  loadBalancerClass: io.cilium/l2-announcer
  selector:
    app: nginx
  ports:
  - port: 80
    targetPort: 80
    protocol: TCP
```

### Monitoring LoadBalancer Status

```bash
# Check service external IP (allocated by Cilium)
kubectl get svc my-internal-service
NAME                  TYPE           CLUSTER-IP      EXTERNAL-IP   PORT(S)
my-internal-service   LoadBalancer   172.16.1.101    10.168.0.96   8080:30455/TCP

# Check LoadBalancer CR
kubectl get loadbalancer
NAME                   STATE   PUBLIC-IP     BACKEND-SERVICE                    AGE
lb-my-internal-service Ready   10.168.0.96   cilium-managed                     5m

# View detailed status
kubectl get loadbalancer lb-my-internal-service -o yaml
```

## Configuration

### Service Annotations

| Annotation | Description | Required | Example |
|------------|-------------|----------|---------|
| `loadbalancer.io/expose` | Enable operator management | **Yes** | `"true"` |
| `loadbalancer.io/cilium-managed` | Mark as Cilium-managed | **Yes** | `"true"` |
| `loadbalancer.io/region` | GCP region | No | `"asia-southeast1"` |
| `loadbalancer.io/zone` | GCP zone (for metadata) | No | `"asia-southeast1-a"` |
| `networking.gke.io/load-balancer-type` | LB type | No | `"Internal"` or empty |
| `networking.gke.io/internal-load-balancer-subnet` | Subnet for ILB | For Internal | `"k8s-subnet"` |

### Operator Environment Variables

Configure via the operator deployment:

| Variable | Description | Default |
|----------|-------------|---------|
| `GCP_PROJECT_ID` | GCP Project ID | Auto-detected from metadata |
| `GCP_REGION` | Default region | `us-central1` |
| `GCP_ZONE` | Default zone | `us-central1-a` |

## How It Works

### Scenario 1: All Nodes in MIGs (Production)

```
1. User creates Service with loadbalancer.io/expose="true"
2. ServiceWatcher waits for Cilium to allocate IP
3. ServiceWatcher creates LoadBalancer CR
4. LoadBalancerReconciler detects all nodes are in MIGs
5. Reconciler returns early with "cilium-managed" status
6. Cilium creates:
   - Backend service pointing to MIG
   - Health checks
   - Forwarding rule with Cilium-allocated IP
7. LoadBalancer CR status shows: cilium-managed
```

**GCP Resources Created**: All managed by Cilium
- Backend Service: `<cilium-generated-name>`
- Forwarding Rule: `<cilium-generated-name>`
- Health Checks: Cilium-managed

### Scenario 2: Unmanaged Nodes (Development/Testing)

```
1. User creates Service with loadbalancer.io/expose="true"
2. ServiceWatcher waits for Cilium to allocate IP
3. ServiceWatcher creates LoadBalancer CR
4. LoadBalancerReconciler detects unmanaged nodes
5. Reconciler creates:
   - Unmanaged instance groups (k8s-ig-<zone>)
   - Backend service (<namespace>-<service>-backend)
   - Forwarding rule (uses Cilium IP)
   - Firewall rules
6. LoadBalancer CR status shows: Ready with GCP resource names
```

**GCP Resources Created**: Operator-managed
- Instance Groups: `k8s-ig-asia-southeast1-a`, etc.
- Backend Service: `default-my-service-backend`
- Forwarding Rule: `default-my-service-forwarding-rule`
- Firewall Rules: `default-my-service-allow-<port>`

## Troubleshooting

### Service Stuck in Pending

**Symptom**: `kubectl get svc` shows `<pending>` for EXTERNAL-IP

**Diagnosis**:
```bash
# 1. Check if Cilium LB-IPAM is configured
kubectl get ciliumloadbalancerippools

# 2. Check Cilium logs
kubectl logs -n kube-system -l k8s-app=cilium | grep -i "loadbalancer\|ipam"

# 3. Check operator logs
kubectl logs -n k8s-lb-operator-system -l control-plane=controller-manager | grep -i "my-service"
```

**Solution**: Create CiliumLoadBalancerIPPool (see Installation section)

### "Instance Not Found" Errors from GCE Cloud Provider

**Symptom**: Events show `Error syncing load balancer: failed to ensure load balancer: instance not found`

**Root Cause**: kube-controller-manager with `--cloud-provider=gce` is conflicting

**Solution**: Use `loadBalancerClass` to bypass GCE provider:
```yaml
spec:
  type: LoadBalancer
  loadBalancerClass: io.cilium/l2-announcer  # Add this line
```

### MIG Detection Not Working

**Symptom**: Operator creating instance groups when nodes are in MIGs

**Diagnosis**:
```bash
# Check node provider IDs
kubectl get nodes -o custom-columns=NAME:.metadata.name,PROVIDER-ID:.spec.providerID

# Check if instances are in MIGs
gcloud compute instances list --format="table(name,zone)" | grep kub-n
```

**Solution**: Ensure nodes have correct GCE provider IDs and instances exist in GCP

### Operator Logs

```bash
# View all operator logs
kubectl logs -n k8s-lb-operator-system -l control-plane=controller-manager -f

# Filter by controller
kubectl logs -n k8s-lb-operator-system -l control-plane=controller-manager | grep "controllers.LoadBalancer"

# Check for errors
kubectl logs -n k8s-lb-operator-system -l control-plane=controller-manager | grep ERROR
```

## Development

### Local Development

```bash
# Clone repository
git clone https://gitlab.com/google-cloud-ce/googlers/liufan/k8s-container-native-lb.git
cd k8s-container-native-lb

# Install dependencies
go mod download

# Run tests
make test

# Run locally (requires kubeconfig and GCP credentials)
export KUBECONFIG=~/.kube/config
export GOOGLE_APPLICATION_CREDENTIALS=/path/to/service-account.json
make run
```

### Building and Deploying

```bash
# Build Docker image
make docker-build IMG=<registry>/k8s-lb-operator:v0.1.11

# Push image
docker push <registry>/k8s-lb-operator:v0.1.11

# Deploy to cluster
make deploy IMG=<registry>/k8s-lb-operator:v0.1.11
```

## API Reference

### LoadBalancer CRD

```yaml
apiVersion: networking.io/v1alpha1
kind: LoadBalancer
metadata:
  name: lb-my-service
  namespace: default
  annotations:
    loadbalancer.io/cilium-managed: "true"
    loadbalancer.io/cilium-lb-ip: "10.168.0.96"
spec:
  serviceName: my-service
  serviceNamespace: default
  loadBalancerType: Internal  # or External
  region: asia-southeast1
  zone: asia-southeast1-a
  network: k8s-vpc
  subnetwork: k8s-subnet
  ports:
  - port: 8080
    nodePort: 30455
    protocol: TCP
  firewallRules:
    sourceRanges:
    - 10.0.0.0/8
    tags:
    - allow-health-check
status:
  state: Ready
  publicIP: 10.168.0.96
  backendService: cilium-managed  # or actual backend service name
  forwardingRule: cilium-managed   # or actual forwarding rule name
  instanceGroups:
  - cilium-managed  # or k8s-ig-asia-southeast1-a
  lastUpdated: "2025-10-24T05:00:00Z"
  conditions:
  - type: Ready
    status: "True"
    lastTransitionTime: "2025-10-24T05:00:00Z"
    reason: Ready
    message: "Internal LoadBalancer is ready"
```

## Architecture Decisions

### Why Cilium Integration?

1. **IP Management**: Cilium LB-IPAM handles IP allocation and L2 announcements
2. **Flexibility**: Works with both MIG and unmanaged infrastructures
3. **Efficiency**: Avoids duplicate GCP resource creation in MIG scenarios
4. **Simplicity**: Single operator handles multiple deployment patterns

### Why Detect MIGs?

1. **Production Optimization**: In MIG environments, Cilium+GCP integration is optimal
2. **Development Flexibility**: For dev/test with unmanaged nodes, operator fills the gap
3. **Gradual Migration**: Supports transitioning from unmanaged to MIG deployments

### Shared Instance Groups

- **Why**: Reduces GCP resource proliferation (one group per zone vs per service)
- **How**: Reference counting tracks which services use each group
- **Cleanup**: Periodic reconciliation removes unused groups

## Contributing

Contributions welcome! Please:

1. Fork the repository
2. Create a feature branch
3. Make changes with tests
4. Run `make test`
5. Submit a merge request

## License

Copyright 2024.

Licensed under the Apache License, Version 2.0.
See [LICENSE](LICENSE) for details.

## Related Projects

- [Cilium](https://cilium.io/) - eBPF-based networking and load balancing
- [cloud-provider-gcp](https://github.com/kubernetes/cloud-provider-gcp) - Official GCP cloud provider
