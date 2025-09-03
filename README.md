# Unified GCP Kubernetes Operator

A unified Kubernetes operator that combines two essential functionalities for GCP-based Kubernetes clusters:

1. **Alias IP Management**: Automatically assigns GCE alias IP ranges to nodes based on Cilium-assigned pod CIDRs
2. **Load Balancer Management**: Creates and manages GCP Network Load Balancers for Kubernetes services

## Features

### Alias IP Management
- 🔧 Automatically assigns alias IP ranges to GCE instances based on Kubernetes node pod CIDRs
- 🔄 Synchronizes with Cilium CNI pod CIDR allocations
- 🛡️ Prevents duplicate IP assignments by checking actual GCE state
- 📊 Supports multiple alias IP ranges per node

### Load Balancer Management
- 🚀 Automatically creates GCP Network Load Balancers for annotated services
- 🔄 Manages unmanaged instance groups and node membership
- 🛡️ Configures firewall rules and health checks
- 📊 Supports both external and internal load balancers
- ♻️ Full resource lifecycle management (create, update, delete)

## Architecture

```
┌─────────────────────────────────────────────────────────┐
│                   Unified Operator                       │
├─────────────────────────┬───────────────────────────────┤
│  AliasIPConfig Controller│   LoadBalancer Controller     │
│                         │                               │
│  Watches: Nodes         │   Watches: Services          │
│  Creates: Alias IPs     │   Creates: LoadBalancers    │
│  on GCE instances       │   Creates: Instance Groups  │
│                         │   Creates: Firewall Rules   │
└─────────────────────────┴───────────────────────────────┘
                                  │
                                  ▼
                         GCP Infrastructure
```

## Prerequisites

- Kubernetes cluster (v1.19+)
- Go 1.24+
- kubectl
- gcloud CLI configured
- GCP project with appropriate permissions
- Cilium CNI (for alias IP functionality)

## Installation

### Build and Deploy

```bash
# Clone the repository
git clone <repository-url>
cd k8s-lb-operator

# Build and push image
make docker-build docker-push IMG=<registry>/unified-operator:latest

# Install CRDs
make install

# Deploy the operator
make deploy IMG=<registry>/unified-operator:latest
```

## Usage

### Alias IP Configuration

1. Create an AliasIPConfig resource:

```yaml
apiVersion: network.k8s.io/v1alpha1
kind: AliasIPConfig
metadata:
  name: cluster-wide-config
spec:
  ipAliasRangeName: "your-subnet-secondary-range-name"
```

The operator will:
- Watch all nodes in the cluster
- Detect Cilium-assigned pod CIDRs from `node.Spec.PodCIDR`
- Assign the CIDR as an alias IP range on the corresponding GCE instance
- Handle multiple alias IPs and prevent conflicts

### Load Balancer Configuration

#### Option 1: Service Annotation

Annotate your service to automatically create a load balancer:

```yaml
apiVersion: v1
kind: Service
metadata:
  name: my-service
  annotations:
    loadbalancer.io/expose: "true"
    loadbalancer.io/region: "us-central1"
    loadbalancer.io/zone: "us-central1-a"
spec:
  type: NodePort
  selector:
    app: my-app
  ports:
  - port: 80
    targetPort: 8080
    nodePort: 30080
```

#### Option 2: LoadBalancer CRD

Create a LoadBalancer resource directly:

```yaml
apiVersion: networking.io/v1alpha1
kind: LoadBalancer
metadata:
  name: my-loadbalancer
spec:
  serviceName: my-service
  serviceNamespace: default
  region: us-central1
  zone: us-central1-a
  loadBalancerType: External  # or Internal
  ports:
  - protocol: TCP
    port: 80
    targetPort: 8080
    nodePort: 30080
  healthCheck:
    port: 8080
    intervalSeconds: 10
    timeoutSeconds: 5
  firewallRules:
    sourceRanges:
    - 0.0.0.0/0
```

## Configuration

### Operator Flags

- `--gcp-project`: GCP Project ID (can also use GCP_PROJECT_ID env var)
- `--gcp-region`: Default GCP region (default: us-central1)
- `--gcp-zone`: Default GCP zone (default: us-central1-a)
- `--metrics-bind-address`: Metrics endpoint address
- `--health-probe-bind-address`: Health probe address
- `--leader-elect`: Enable leader election

### Service Annotations

| Annotation | Description | Default |
|------------|-------------|---------|
| `loadbalancer.io/expose` | Create load balancer | false |
| `loadbalancer.io/region` | GCP region | us-central1 |
| `loadbalancer.io/zone` | GCP zone | us-central1-a |
| `loadbalancer.io/source-ranges` | Allowed source IPs | 0.0.0.0/0 |

## Development

### Running Locally

```bash
# Set GCP credentials
export GOOGLE_APPLICATION_CREDENTIALS=/path/to/key.json
export GCP_PROJECT_ID="your-project-id"

# Run the operator
make run
```

### Running Tests

```bash
make test
```

## Troubleshooting

### Check Operator Logs

```bash
kubectl logs -n k8s-lb-operator-system deployment/k8s-lb-operator-controller-manager -f
```

### Check Alias IP Assignments

```bash
# View AliasIPConfig status
kubectl get aliasipconfig -A
kubectl describe aliasipconfig cluster-wide-config

# Check GCE instance alias IPs
gcloud compute instances describe <instance-name> \
  --zone=<zone> \
  --format="value(networkInterfaces[0].aliasIpRanges[].ipCidrRange)"
```

### Check Load Balancers

```bash
# View LoadBalancer resources
kubectl get loadbalancers -A
kubectl describe loadbalancer <name>

# Check GCP resources
gcloud compute forwarding-rules list --region=<region>
gcloud compute backend-services list --region=<region>
gcloud compute instance-groups list --zones=<zone>
```

## Contributing

1. Fork the repository
2. Create your feature branch (`git checkout -b feature/amazing-feature`)
3. Commit your changes (`git commit -m 'Add some amazing feature'`)
4. Push to the branch (`git push origin feature/amazing-feature`)
5. Open a Pull Request

## License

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