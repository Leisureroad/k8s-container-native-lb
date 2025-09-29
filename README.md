# Kubernetes Container-Native Load Balancer Operator

A Kubernetes operator that enhances Cilium-managed LoadBalancer services in GCP by adding container-native load balancing capabilities through shared instance groups and custom firewall rules.

## Overview

This operator works alongside Cilium CNI to provide enhanced load balancing features for Kubernetes services running on Google Cloud Platform. While Cilium handles the core load balancer provisioning (health checks, backend services, forwarding rules), this operator adds:

- **Shared Instance Group Management**: Automatically manages zone-based instance groups shared across services
- **Container-Native Load Balancing**: Integrates with GCP's container-native load balancing for direct pod targeting
- **Firewall Rule Management**: Creates and manages custom firewall rules for services
- **Alias IP Configuration**: Manages pod CIDR alias IPs on GCE instances for container-native networking

## Architecture

```mermaid
graph TB
    subgraph "Kubernetes"
        S[Service with Annotations]
        LB[LoadBalancer CRD]
        N[Nodes]
    end

    subgraph "Controllers"
        SW[ServiceWatcher]
        LBC[LoadBalancer Controller]
        AIC[AliasIPConfig Controller]
    end

    subgraph "GCP Resources"
        subgraph "Cilium Managed"
            HC[Health Checks]
            BS[Backend Services]
            FR[Forwarding Rules]
        end

        subgraph "Operator Managed"
            IG[Shared Instance Groups<br/>k8s-ig-zone]
            FW[Firewall Rules]
            AI[Alias IPs]
        end
    end

    S -->|Creates| SW
    SW -->|Creates| LB
    LB -->|Reconciles| LBC
    LBC -->|Discovers| BS
    LBC -->|Updates with| IG
    LBC -->|Creates| FW
    N -->|Configures| AIC
    AIC -->|Manages| AI
```

## Key Features

### 🔄 Cilium Integration
- Works exclusively with Cilium-managed LoadBalancer services
- Discovers and enhances existing Cilium backend services
- Waits for Cilium to allocate IPs before proceeding

### 📦 Shared Instance Groups
- Creates zone-based shared instance groups (`k8s-ig-<zone>`)
- Multiple services share the same instance groups for efficiency
- Automatic node membership management
- Tracks service usage for safe cleanup

### 🛡️ Firewall Management
- Creates custom firewall rules per service
- Supports source IP ranges and target tags
- Handles both internal and external load balancers

### 🌐 Container-Native Networking
- Manages alias IP ranges for pod CIDRs
- Enables direct pod-to-pod communication
- Integrates with Cilium's IPAM

## Prerequisites

- Kubernetes cluster (v1.19+) running on GCP
- **Cilium CNI** installed and managing LoadBalancer services
- Go 1.21+ (for development)
- `gcloud` CLI configured with appropriate permissions
- GCP service account with the following roles:
  - `roles/compute.instanceAdmin`
  - `roles/compute.networkAdmin`
  - `roles/compute.securityAdmin`

## Installation

### Using Helm (Recommended)

```bash
helm repo add k8s-container-native-lb https://your-helm-repo
helm install container-native-lb k8s-container-native-lb/operator \
  --namespace kube-system \
  --set gcp.project="your-project-id" \
  --set gcp.region="us-central1" \
  --set gcp.zone="us-central1-a"
```

### Using Manifests

```bash
# Clone the repository
git clone https://gitlab.com/google-cloud-ce/googlers/liufan/k8s-container-native-lb.git
cd k8s-container-native-lb

# Install CRDs
kubectl apply -f config/crd/bases/

# Deploy the operator
export GCP_PROJECT_ID="your-project-id"
export GCP_REGION="us-central1"
export GCP_ZONE="us-central1-a"
envsubst < config/manager/manager.yaml | kubectl apply -f -
```

## Usage

### Step 1: Enable Cilium LoadBalancer Management

Ensure Cilium is configured to manage LoadBalancer services:

```yaml
# cilium-config.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: cilium-config
  namespace: kube-system
data:
  enable-l7-proxy: "true"
  enable-ipv4: "true"
  ipam: "kubernetes"
  k8s-require-ipv4-pod-cidr: "true"
  loadbalancer-mode: "dsr"  # or "snat"
```

### Step 2: Create a LoadBalancer Service

Annotate your service to enable container-native load balancing:

```yaml
apiVersion: v1
kind: Service
metadata:
  name: my-app
  namespace: default
  annotations:
    # Required: Enable load balancer creation
    loadbalancer.io/expose: "true"

    # Optional: Specify region and zone
    loadbalancer.io/region: "us-central1"
    loadbalancer.io/zone: "us-central1-a"

    # Optional: Firewall configuration
    loadbalancer.io/source-ranges: "10.0.0.0/8,172.16.0.0/12"
    loadbalancer.io/tags: "web-server,api"

    # For Internal Load Balancer
    networking.gke.io/load-balancer-type: "Internal"
    networking.gke.io/internal-load-balancer-subnet: "my-subnet"
spec:
  type: LoadBalancer
  selector:
    app: my-app
  ports:
  - port: 80
    targetPort: 8080
    protocol: TCP
```

### Step 3: Monitor LoadBalancer Creation

```bash
# Watch for LoadBalancer resource creation
kubectl get loadbalancers -w

# Check status
kubectl describe loadbalancer lb-my-app

# View the allocated IP
kubectl get service my-app -o jsonpath='{.status.loadBalancer.ingress[0].ip}'
```

## Configuration

### Operator Configuration

The operator can be configured via command-line flags or environment variables:

| Flag | Environment Variable | Description | Default |
|------|---------------------|-------------|---------|
| `--gcp-project` | `GCP_PROJECT_ID` | GCP Project ID | Auto-detected |
| `--gcp-region` | `GCP_REGION` | Default GCP region | `us-central1` |
| `--gcp-zone` | `GCP_ZONE` | Default GCP zone | `us-central1-a` |
| `--metrics-bind-address` | - | Metrics endpoint | `:8080` |
| `--health-probe-bind-address` | - | Health probe endpoint | `:8081` |
| `--leader-elect` | - | Enable leader election | `true` |

### Service Annotations

| Annotation | Description | Required | Default |
|------------|-------------|----------|---------|
| `loadbalancer.io/expose` | Enable load balancer creation | Yes | `false` |
| `loadbalancer.io/region` | GCP region for resources | No | Operator default |
| `loadbalancer.io/zone` | GCP zone for resources | No | Operator default |
| `loadbalancer.io/source-ranges` | Comma-separated allowed CIDRs | No | `0.0.0.0/0` |
| `loadbalancer.io/tags` | Comma-separated firewall target tags | No | None |
| `networking.gke.io/load-balancer-type` | Set to "Internal" for ILB | No | External |
| `networking.gke.io/internal-load-balancer-subnet` | Subnet for Internal LB | No | Auto |

## Advanced Features

### Alias IP Configuration

The operator automatically manages alias IPs for container-native networking:

```yaml
apiVersion: networking.io/v1alpha1
kind: AliasIPConfig
metadata:
  name: node-config
  namespace: kube-system
spec:
  nodeName: "gke-cluster-1-pool-1-abcd1234"
  aliasIPRanges:
  - rangeName: "pods"
    ipCIDRRange: "10.100.0.0/24"
```

### Shared Instance Groups

Instance groups are automatically created and shared:
- Named using pattern: `k8s-ig-<zone>`
- Nodes are automatically added based on pod placement
- Multiple services share the same instance groups
- Cleanup handled by periodic reconciliation

## Monitoring & Troubleshooting

### Metrics

The operator exposes Prometheus metrics on `:8080/metrics`:

```bash
# Key metrics
container_native_lb_loadbalancer_total
container_native_lb_instance_group_nodes
container_native_lb_reconcile_duration_seconds
container_native_lb_gcp_api_calls_total
```

### Logs

```bash
# View operator logs
kubectl logs -n kube-system deployment/container-native-lb-operator -f

# Filter by controller
kubectl logs -n kube-system deployment/container-native-lb-operator -f | grep LoadBalancer

# Check events
kubectl get events --field-selector reason=LoadBalancerCreated
```

### Common Issues

1. **LoadBalancer stuck in Pending**
   ```bash
   # Check if Cilium has allocated an IP
   kubectl get service <service-name> -o yaml | grep -A5 status

   # Check operator logs for errors
   kubectl logs -n kube-system deployment/container-native-lb-operator | grep ERROR
   ```

2. **Instance groups not updating**
   ```bash
   # List instance groups
   gcloud compute instance-groups list --filter="name:k8s-ig-*"

   # Check members
   gcloud compute instance-groups list-instances k8s-ig-<zone> --zone=<zone>
   ```

3. **Firewall rules not created**
   ```bash
   # List firewall rules
   gcloud compute firewall-rules list --filter="name:<namespace>-lb-*"
   ```

## Architecture Documentation

For detailed architecture and design decisions, see:
- [Architecture Diagram](docs/architecture-diagram.md)
- [Cilium Integration Guide](docs/CILIUM_INTEGRATION.md)
- [Shared Instance Groups Design](docs/SHARED_INSTANCE_GROUPS.md)

## Development

### Building from Source

```bash
# Clone repository
git clone https://gitlab.com/google-cloud-ce/googlers/liufan/k8s-container-native-lb.git
cd k8s-container-native-lb

# Build binary
make build

# Run tests
make test

# Build container image
make docker-build IMG=gcr.io/my-project/container-native-lb:dev

# Deploy to cluster
make deploy IMG=gcr.io/my-project/container-native-lb:dev
```

### Running Locally

```bash
# Set up kubeconfig
export KUBECONFIG=~/.kube/config

# Set GCP credentials
export GOOGLE_APPLICATION_CREDENTIALS=/path/to/service-account.json
export GCP_PROJECT_ID="your-project"

# Run operator locally
make run
```

## Contributing

1. Fork the repository
2. Create your feature branch (`git checkout -b feature/amazing-feature`)
3. Make your changes and add tests
4. Run tests (`make test`)
5. Commit your changes (`git commit -am 'Add amazing feature'`)
6. Push to the branch (`git push origin feature/amazing-feature`)
7. Create a Merge Request

## License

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