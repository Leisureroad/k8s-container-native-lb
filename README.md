# Unified Kubernetes Operator for Cilium on GCP

A comprehensive Kubernetes operator that integrates Cilium with Google Cloud Platform (GCP) infrastructure, providing automated management of LoadBalancer services and pod networking through alias IP configuration. Supports both Managed Instance Groups (MIGs) and unmanaged instances.

## Overview

This unified operator provides two key capabilities for Cilium on GCP:

### 1. LoadBalancer Integration
Bridges Cilium's LoadBalancer IP allocation (LB-IPAM) with GCP's load balancing infrastructure. Automatically detects your infrastructure type and adapts:

- **MIG-Managed Nodes**: Operator detects MIGs and lets Cilium handle all GCP resources (backend services, forwarding rules)
- **Unmanaged Nodes**: Operator creates and manages GCP resources (instance groups, backend services, forwarding rules)

### 2. Pod Networking with Alias IPs
Automatically configures GCE instance alias IPs for pod networking:

- **Automatic CIDR Assignment**: Watches Kubernetes nodes and assigns pod CIDRs as GCE alias IPs
- **Secondary IP Range Management**: Maps node pod CIDRs to pre-defined VPC secondary IP ranges
- **Lifecycle Management**: Handles node additions, updates, and cleanup
- **Native GCP Integration**: Enables VPC-native routing for pod traffic without overlay networks

## Architecture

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

The operator consists of four controllers working together:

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

### 4. AliasIPConfigReconciler
**Purpose**: Manages GCE instance alias IPs for pod networking

**Flow**:
1. Watches for Kubernetes Node events (create, update, delete)
2. Reads AliasIPConfig CR to get the secondary IP range name
3. For each node with a PodCIDR:
   - Parses the node's ProviderID to get GCE instance details
   - Checks current alias IP configuration on the GCE instance
   - Updates the instance to assign the pod CIDR as an alias IP
   - Maps the CIDR to the configured secondary IP range name
4. On node deletion, removes the node entry from status
5. Validates and corrects alias IP configuration to ensure consistency

**Key Logic**:
- Only processes nodes with valid ProviderID and PodCIDR assignments
- Ensures exactly one alias IP per node for the managed range
- Removes incorrect alias IPs and adds missing ones
- Updates AliasIPConfig status with node-to-CIDR mappings

## Installation

# Create a new project and set up environment 
```
export PROJECT_ID=
gcloud projects create $PROJECT_ID
gcloud config set project $PROJECT_ID
gcloud auth login
```

# You need to enable billing account here

# Enable services
```
gcloud services enable cloudresourcemanager.googleapis.com secretmanager.googleapis.com servicenetworking.googleapis.com cloudbuild.googleapis.com compute.googleapis.com
```

# Set up other environment variables
```
export PROJECT_NUMBER=$(gcloud projects describe $PROJECT_ID --format="value(projectNumber)")
export GCE_DEFAULT_SA="${PROJECT_NUMBER}-compute@developer.gserviceaccount.com"

export REGION=asia-southeast1
export REPOSITORY=k8s-operator-repo

gcloud projects add-iam-policy-binding $(gcloud config get-value project) \
    --member="serviceAccount:$GCE_DEFAULT_SA" \
    --role="roles/owner"
```
# Gitlab deploy token
Genereate your own deploy token
Go to GitLabs Settings -> Repository -> Deploy tokens -> Add token, replace username and token in following command.
```
echo -n $deploy_token | gcloud secrets create gitlab-deploy-token \
    --project=$PROJECT_ID \
    --data-file=-
```

# Create Image Repo in Artifacts Registry
```
gcloud artifacts repositories create $REPOSITORY \
    --repository-format=docker \
    --location=$REGION \
    --description="image repo" \
    --project=$PROJECT_ID
```

# Cluster provisioning and build
```
gcloud builds submit --config=cloudbuild-provisioning.yaml --region=$REGION --project=$PROJECT_ID
```

# Deploy operator
```
gcloud builds submit --config=cloudbuild-deploy-operator.yaml --worker-pool=projects/$PROJECT_ID/locations/$REGION/workerPools/k8s-worker-pool --region=$REGION --project=$PROJECT_ID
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

    # Required for Internal LB
    networking.gke.io/load-balancer-type: "Internal"
    networking.gke.io/internal-load-balancer-subnet: "k8s-subnet"

    # Optional: Specify region/zone
    loadbalancer.io/region: "asia-southeast1"
    loadbalancer.io/zone: "asia-southeast1-a"
spec:
  type: LoadBalancer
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
    loadbalancer.io/region: "asia-southeast1"
    loadbalancer.io/zone: "asia-southeast1-a"
spec:
  type: LoadBalancer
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

Contributions welcome! Please:

1. Fork the repository
2. Create a feature branch
3. Make changes with tests
4. Run `make test`
5. Submit a merge request

## License

Copyright 2025.

Licensed under the Apache License, Version 2.0.
See [LICENSE](LICENSE) for details.

## Related Projects

- [Cilium](https://cilium.io/) - eBPF-based networking and load balancing
- [cloud-provider-gcp](https://github.com/kubernetes/cloud-provider-gcp) - Official GCP cloud provider
