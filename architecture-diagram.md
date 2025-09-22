# Kubernetes Container-Native Load Balancer Architecture

## System Architecture Diagram

```mermaid
graph TB
    subgraph "User/Client Layer"
        USER[External Users]
        ADMIN[K8s Admin]
    end

    subgraph "Kubernetes Control Plane"
        API[K8s API Server]
        ETCD[etcd]

        subgraph "Custom Resources"
            SVC[Service<br/>type: LoadBalancer]
            LBCRD[LoadBalancer CRD]
            AIPCRD[AliasIPConfig CRD]
        end
    end

    subgraph "Controller Manager Pod"
        MAIN[main.go<br/>Entry Point]

        subgraph "Controllers"
            SWC[ServiceWatcher<br/>Controller]
            LBC[LoadBalancer<br/>Controller]
            AIC[AliasIPConfig<br/>Controller]
            IGC[InstanceGroup<br/>Cleanup Controller]
        end

        subgraph "Core Components"
            GCPC[GCP Client<br/>gcloud wrapper]
            LE[Leader Election]
            METRICS[Metrics Server]
            WEBHOOK[Webhook Server]
        end
    end

    subgraph "Kubernetes Data Plane"
        subgraph "Node 1 (zone-a)"
            NODE1[Node]
            POD1[Pods]
            ALIAS1[Alias IPs]
        end

        subgraph "Node 2 (zone-b)"
            NODE2[Node]
            POD2[Pods]
            ALIAS2[Alias IPs]
        end
    end

    subgraph "GCP Infrastructure"
        subgraph "Load Balancer Components"
            FWR[Forwarding Rules<br/>External/Internal IP]
            BS[Backend Services]
            HC[Health Checks<br/>TCP]
            FW[Firewall Rules]
        end

        subgraph "Instance Groups"
            IG1[k8s-ig-zone-a]
            IG2[k8s-ig-zone-b]
        end

        subgraph "Cilium Managed (Optional)"
            CBS[Cilium Backend<br/>Services]
            CFR[Cilium Forwarding<br/>Rules]
        end
    end

    subgraph "External Services"
        GCEAPI[GCE API]
        METADATA[GCE Metadata<br/>Service]
    end

    %% User interactions
    ADMIN -->|annotate service| API
    USER -->|HTTP/TCP Traffic| FWR

    %% K8s API interactions
    API --> SVC
    API --> LBCRD
    API --> AIPCRD
    API --> ETCD

    %% Service Watcher flow
    SVC -->|watch events| SWC
    SWC -->|check annotations:<br/>- loadbalancer.io/expose<br/>- loadbalancer.io/region<br/>- loadbalancer.io/ports| SVC
    SWC -->|create/update| LBCRD

    %% LoadBalancer Controller flow
    LBCRD -->|reconcile| LBC
    LBC -->|1. create| HC
    LBC -->|2. manage| IG1
    LBC -->|2. manage| IG2
    LBC -->|3. create/update| BS
    LBC -->|4. create| FWR
    LBC -->|5. create| FW

    %% Cilium integration
    LBC -.->|discover if<br/>cilium-managed=true| CBS
    LBC -.->|use existing| CFR
    CBS -.->|update with<br/>instance groups| BS

    %% AliasIP Controller flow
    NODE1 -->|watch| AIC
    NODE2 -->|watch| AIC
    AIC -->|configure| ALIAS1
    AIC -->|configure| ALIAS2

    %% Instance Group management
    NODE1 -->|member of| IG1
    NODE2 -->|member of| IG2
    IGC -->|cleanup inactive| IG1
    IGC -->|cleanup inactive| IG2

    %% GCP API interactions
    GCPC -->|gcloud commands| GCEAPI
    LBC -->|via| GCPC
    AIC -->|via| GCPC
    IGC -->|via| GCPC
    METADATA -->|project/zone info| MAIN

    %% Traffic flow
    FWR -->|route to| BS
    BS -->|distribute to| IG1
    BS -->|distribute to| IG2
    IG1 -->|forward to| POD1
    IG2 -->|forward to| POD2
    HC -->|health check| IG1
    HC -->|health check| IG2
    FW -->|allow traffic| BS

    %% Leader election
    LE -->|ensures single| SWC
    LE -->|ensures single| LBC
    LE -->|ensures single| AIC

    %% Styling
    classDef controller fill:#ff9,stroke:#333,stroke-width:2px
    classDef resource fill:#9ff,stroke:#333,stroke-width:2px
    classDef gcp fill:#9f9,stroke:#333,stroke-width:2px
    classDef user fill:#f99,stroke:#333,stroke-width:2px
    classDef data fill:#f9f,stroke:#333,stroke-width:2px

    class SWC,LBC,AIC,IGC controller
    class SVC,LBCRD,AIPCRD resource
    class FWR,BS,HC,FW,IG1,IG2 gcp
    class USER,ADMIN user
    class NODE1,NODE2,POD1,POD2 data
```

## Detailed Component Flow

```mermaid
sequenceDiagram
    participant Admin as K8s Admin
    participant SVC as Service
    participant SW as ServiceWatcher
    participant LB as LoadBalancer CRD
    participant LBC as LB Controller
    participant GCP as GCP API
    participant Cilium as Cilium Resources

    Admin->>SVC: Create/Update Service<br/>with annotations
    Note over SVC: Annotations:<br/>loadbalancer.io/expose=true<br/>loadbalancer.io/ports=80:8080

    SVC->>SW: Service Event
    SW->>SW: Validate annotations
    alt Service needs LB
        SW->>LB: Create LoadBalancer CR
        Note over LB: Owner: Service
    end

    LB->>LBC: Reconcile Event

    alt Cilium Managed
        LBC->>Cilium: Discover existing resources
        Cilium-->>LBC: Backend Service, Forwarding Rule
        LBC->>GCP: Update Backend with Instance Groups
    else Self Managed
        LBC->>GCP: Create Health Check
        LBC->>GCP: Create/Update Instance Groups
        LBC->>GCP: Create Backend Service
        LBC->>GCP: Create Forwarding Rule
        LBC->>GCP: Create Firewall Rules
    end

    LBC->>LB: Update Status
    LB-->>SVC: Update Service Status
    SVC-->>Admin: LoadBalancer IP Ready
```

## Resource Naming Convention

```mermaid
graph LR
    subgraph "Resource Naming Patterns"
        HC_NAME[Health Check<br/>namespace-lb-servicename-health-check]
        BS_NAME[Backend Service<br/>namespace-lb-servicename-backend]
        FR_NAME[Forwarding Rule<br/>namespace-lb-servicename-forwarding-rule]
        FW_NAME[Firewall Rule<br/>namespace-lb-servicename-allow-port]
        IG_NAME[Instance Group<br/>k8s-ig-zone<br/>*shared across services]
    end
```

## Annotation-Driven Configuration

```mermaid
graph TD
    subgraph "Service Annotations"
        A1[loadbalancer.io/expose=true<br/>Enable load balancing]
        A2[loadbalancer.io/region=us-central1<br/>GCP region]
        A3[loadbalancer.io/zone=us-central1-a<br/>GCP zone]
        A4[loadbalancer.io/ports=80:8080,443:8443<br/>Port mappings]
        A5[loadbalancer.io/source-ranges=0.0.0.0/0<br/>Allowed IPs]
        A6[loadbalancer.io/tags=web,api<br/>Instance tags]
        A7[loadbalancer.io/cilium-managed=true<br/>Use Cilium resources]
        A8[networking.gke.io/load-balancer-type=Internal<br/>Internal LB]
    end
```

## Controller Responsibilities

| Controller | Watches | Creates/Manages | Purpose |
|------------|---------|-----------------|---------|
| ServiceWatcher | Services | LoadBalancer CRDs | Bridge Services to LB resources |
| LoadBalancer | LoadBalancer CRDs | GCP LB components | Manage GCP infrastructure |
| AliasIPConfig | Nodes | Alias IP configs | Container-native networking |
| InstanceGroup Cleanup | Timer-based | Instance Groups | Remove inactive nodes |

## Key Features

1. **Container-Native**: Direct pod targeting via alias IPs
2. **Cilium Integration**: Works with existing Cilium LBs
3. **Multi-Zone**: Automatic zone-based instance groups
4. **Shared Resources**: Efficient instance group sharing
5. **Leader Election**: Single active controller instance
6. **Auto-Discovery**: GCP project/zone from metadata
7. **Health Monitoring**: TCP health checks for backends
8. **Security**: Firewall rules with source ranges