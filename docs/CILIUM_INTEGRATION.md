# Cilium CNI 集成说明

## 概述

本文档说明了 GCP LoadBalancer Operator 如何与 Cilium CNI 协同工作，避免创建负载均衡器时的资源争抢问题。该 Operator 现在支持两种类型的负载均衡器：
- **External Load Balancer (NLB)**：分配公网 IP 地址，可从互联网访问
- **Internal Load Balancer (ILB)**：分配私有 IP 地址，仅在 VPC 内部访问

## 工作流程

### 之前的逻辑（会产生冲突）
1. Service 创建时类型为 `NodePort` 或 `LoadBalancer`
2. Operator 立即尝试创建 GCP 负载均衡器资源
3. Cilium CNI 也尝试创建负载均衡器
4. 产生资源冲突和争抢

### 新的逻辑（协同工作）
1. Service 必须类型为 `LoadBalancer`（不再支持 `NodePort`）
2. Operator 等待 Cilium CNI 先创建负载均衡器并分配 EXTERNAL-IP
3. 一旦检测到 EXTERNAL-IP 生成，Operator 获取该 IP
4. Operator 创建/修改额外的 GCP 资源（防火墙规则、后端服务等）来增强 Cilium 创建的负载均衡器
5. LoadBalancer CRD 记录 Cilium 管理的状态和 IP 地址

## 特殊用例：MIG 管理的节点

### 完全由 MIG 和 Cilium 管理的场景
当所有节点都由 Managed Instance Groups (MIG) 创建且 Cilium 完全管理负载均衡时，Operator 会自动检测并跳过干预，避免资源冲突：

1. **检测条件**：
   - 所有 Pod 运行的节点都属于 MIG
   - Cilium 已经管理了负载均衡器
   
2. **Operator 行为**：
   - 不创建或修改任何 GCP 资源
   - 仅记录状态，返回 Cilium 提供的 IP
   - 在日志中标记为 "Skipping operator intervention"

3. **优势**：
   - 避免与 Cilium 的资源冲突
   - 减少不必要的 API 调用
   - 简化 MIG-based 部署的管理

## 关键修改

### 1. Service Watcher (`controllers/service_watcher.go`)
- 添加了 Cilium 相关的注解常量：
  - `loadbalancer.io/cilium-managed`: 标记该 LoadBalancer 由 Cilium 管理
  - `loadbalancer.io/cilium-lb-ip`: 记录 Cilium 分配的 IP（外部或内部）
  - `networking.gke.io/load-balancer-type`: GKE/Cilium 注解，指定负载均衡器类型
  - `networking.gke.io/internal-load-balancer-subnet`: GKE/Cilium 注解，指定 ILB 使用的子网
- 修改了 Service 类型检查，只接受 `LoadBalancer` 类型
- 添加了等待逻辑，等待 Cilium 分配 IP（外部或内部）
- 识别 GKE ILB 注解，支持创建内部负载均衡器
- 在创建 LoadBalancer CRD 时记录 Cilium 的信息

### 2. LoadBalancer Controller (`controllers/loadbalancer_controller.go`)
- 检查 LoadBalancer 是否由 Cilium 管理
- 对于 Cilium 管理的负载均衡器：
  - 不创建新的 forwarding rule
  - 使用 Cilium 提供的 IP 地址
  - 仅创建/修改补充资源（健康检查、后端服务、防火墙规则）
- **ILB 特殊处理**（新增）：
  - 对于 Cilium 管理的 Internal Load Balancer：
    - 自动查找 Cilium 创建的 backend service
    - 将 unmanaged instance group 添加到 Cilium 的 backend service 中
    - 确保 Pod 所在的 Node 被正确配置到负载均衡器中

### 3. GCP Client (`pkg/gcp/client.go`)（新增功能）
- `FindCiliumBackendService`: 自动查找 Cilium 创建的 backend service
- `UpdateBackendServiceBackends`: 更新现有 backend service 的 instance groups
- `GetBackendServiceByName`: 获取指定名称的 backend service
- `ListBackendServices`: 列出区域内所有 backend services

## 使用方法

### 1. 创建 Service

#### External Load Balancer（默认）
```yaml
apiVersion: v1
kind: Service
metadata:
  name: my-service
  namespace: default
  annotations:
    loadbalancer.io/expose: "true"         # 必需：启用 LoadBalancer 创建
    loadbalancer.io/region: "us-central1"   # 可选：GCP 区域
    loadbalancer.io/zone: "us-central1-a"   # 可选：GCP 区域
spec:
  type: LoadBalancer  # 必须是 LoadBalancer 类型
  selector:
    app: my-app
  ports:
    - port: 80
      targetPort: 8080
      protocol: TCP
```

#### Internal Load Balancer
```yaml
apiVersion: v1
kind: Service
metadata:
  name: my-internal-service
  namespace: default
  annotations:
    loadbalancer.io/expose: "true"                        # 必需：启用 LoadBalancer 创建
    loadbalancer.io/region: "asia-southeast1"             # 可选：GCP 区域
    loadbalancer.io/zone: "asia-southeast1-a"             # 可选：GCP 区域
    
    # ILB 特定注解
    networking.gke.io/load-balancer-type: "Internal"      # 指定为内部负载均衡器
    networking.gke.io/internal-load-balancer-subnet: "asia-southeast1-sub-1"  # ILB 子网
    
    # 可选：限制源 IP 范围为私有网络
    loadbalancer.io/source-ranges: "10.0.0.0/8,172.16.0.0/12"
spec:
  type: LoadBalancer  # 必须是 LoadBalancer 类型
  selector:
    app: my-app
  ports:
    - port: 80
      targetPort: 8080
      protocol: TCP
```

### 2. 工作流程
1. Cilium CNI 检测到 `type: LoadBalancer` 的 Service
2. Cilium 创建负载均衡器并分配 IP：
   - External LB：分配公网 IP
   - Internal LB：从指定子网分配私有 IP
3. Service 的 `status.loadBalancer.ingress[0].ip` 被填充
4. Operator 检测到外部 IP 已分配
5. Operator 创建 LoadBalancer CRD 并标记为 Cilium 管理
6. Operator 创建/更新补充的 GCP 资源

### 3. 查看状态
```bash
# 查看 Service 的 IP（由 Cilium 分配，可能是外部或内部 IP）
kubectl get svc my-service -o jsonpath='{.status.loadBalancer.ingress[0].ip}'

# 查看 LoadBalancer CRD
kubectl get loadbalancer lb-my-service -o yaml

# 检查注解
kubectl get loadbalancer lb-my-service -o jsonpath='{.metadata.annotations}'
```

## 测试步骤

### 前置条件
1. Kubernetes 集群已安装 Cilium CNI
2. GCP LoadBalancer Operator 已部署
3. 配置了正确的 GCP 权限

### 测试场景

#### 场景 1：新建 LoadBalancer Service
```bash
# 1. 创建测试应用
kubectl create deployment test-app --image=nginx:latest

# 2. 创建 LoadBalancer Service
cat <<EOF | kubectl apply -f -
apiVersion: v1
kind: Service
metadata:
  name: test-lb-service
  annotations:
    loadbalancer.io/expose: "true"
    loadbalancer.io/region: "us-central1"
spec:
  type: LoadBalancer
  selector:
    app: test-app
  ports:
    - port: 80
      targetPort: 80
EOF

# 3. 等待 Cilium 分配 IP（可能需要几分钟）
kubectl get svc test-lb-service -w

# 4. 验证 LoadBalancer CRD 创建
kubectl get loadbalancer

# 5. 检查 Cilium 管理标记
kubectl get loadbalancer lb-test-lb-service -o jsonpath='{.metadata.annotations.loadbalancer\.io/cilium-managed}'
```

#### 场景 2：验证不会创建冲突的资源
```bash
# 检查 GCP 资源
gcloud compute forwarding-rules list --filter="name:lb-test-lb-service*"

# 应该只看到 Cilium 创建的 forwarding rule，
# 不应该有 Operator 创建的重复 rule
```

#### 场景 3：删除 Service
```bash
# 1. 删除 Service
kubectl delete svc test-lb-service

# 2. 验证 LoadBalancer CRD 也被删除
kubectl get loadbalancer

# 3. 清理测试资源
kubectl delete deployment test-app
```

#### 场景 4：创建 Internal Load Balancer
```bash
# 1. 创建测试应用
kubectl create deployment internal-app --image=nginx:latest

# 2. 创建 Internal LoadBalancer Service
cat <<EOF | kubectl apply -f -
apiVersion: v1
kind: Service
metadata:
  name: test-ilb-service
  annotations:
    loadbalancer.io/expose: "true"
    loadbalancer.io/region: "asia-southeast1"
    networking.gke.io/load-balancer-type: "Internal"
    networking.gke.io/internal-load-balancer-subnet: "asia-southeast1-sub-1"
spec:
  type: LoadBalancer
  selector:
    app: internal-app
  ports:
    - port: 80
      targetPort: 80
EOF

# 3. 等待 Cilium 分配内部 IP（可能需要几分钟）
kubectl get svc test-ilb-service -w

# 4. 验证分配的是私有 IP
kubectl get svc test-ilb-service -o jsonpath='{.status.loadBalancer.ingress[0].ip}'
# 应该显示类似 10.x.x.x 或 172.x.x.x 的私有 IP

# 5. 验证 LoadBalancer CRD 的类型
kubectl get loadbalancer lb-test-ilb-service -o jsonpath='{.spec.loadBalancerType}'
# 应该显示 "Internal"
```

## 注意事项

1. **Service 类型要求**：Service 必须是 `LoadBalancer` 类型，不再支持 `NodePort`
2. **等待时间**：Operator 会等待 Cilium 分配 IP，这可能需要几分钟
3. **资源清理**：删除 Service 时，相关的 LoadBalancer CRD 和 GCP 资源会被自动清理
4. **防火墙规则**：
   - External LB：创建允许外部访问的防火墙规则
   - Internal LB：默认只允许 VPC 内部流量
5. **ILB 子网要求**：Internal Load Balancer 需要指定有效的子网，且子网必须有可用 IP
6. **ILB Instance Group 配置**（新增）：
   - Operator 会自动创建 unmanaged instance group
   - Instance group 包含运行 Pod 的所有 Node
   - Instance group 会被添加到 Cilium 创建的 backend service 中
   - 确保流量能正确路由到 Pod 所在的 Node

7. **MIG 管理的节点处理**（新增）：
   - 自动检测所有节点是否属于 Managed Instance Groups
   - 如果所有节点都由 MIG 管理，Operator 跳过资源创建
   - 避免与 Cilium 的资源管理产生冲突

## 故障排查

### 问题 1：LoadBalancer CRD 未创建
检查：
- Service 是否有 `loadbalancer.io/expose: "true"` 注解
- Service 类型是否为 `LoadBalancer`
- Cilium 是否已分配 IP
- 对于 ILB，检查是否正确配置了 GKE ILB 注解

### 问题 2：IP 未分配
检查：
- Cilium CNI 是否正确安装和配置
- 查看 Cilium 日志：`kubectl logs -n kube-system -l k8s-app=cilium`
- 对于 ILB，验证指定的子网是否存在且有可用 IP

### 问题 3：资源冲突
如果仍然看到资源冲突：
- 确保使用的是修改后的 Operator 版本
- 检查 Operator 日志：`kubectl logs -n gcp-loadbalancer-system deployment/gcp-loadbalancer-controller-manager`

### 问题 4：ILB 流量无法到达 Pod
检查：
- Instance group 是否正确创建并包含 Pod 所在的 Node
- Backend service 是否包含正确的 instance group
- 使用以下命令验证 GCP 资源：
  ```bash
  # 查看 instance groups
  gcloud compute instance-groups unmanaged list --zones=<zone>
  
  # 查看 backend service 的后端
  gcloud compute backend-services describe <backend-service-name> --region=<region>
  
  # 查看 instance group 中的实例
  gcloud compute instance-groups unmanaged list-instances <instance-group-name> --zone=<zone>
  ```

## 回滚方案

如果需要回滚到原始逻辑：
1. 还原 `service_watcher.go` 和 `loadbalancer_controller.go` 的修改
2. 重新构建和部署 Operator
3. Service 可以再次使用 `NodePort` 类型