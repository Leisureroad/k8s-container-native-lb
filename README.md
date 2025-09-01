# GCP LoadBalancer Operator

A Kubernetes Operator that automatically creates GCP Network Load Balancers for services annotated with specific labels.

## 功能特性

- 🚀 自动为标记的 Service 创建 GCP 网络负载均衡器
- 🔄 自动管理非托管实例组和节点成员
- 🛡️ 配置防火墙规则和健康检查
- 📊 支持多端口和多协议配置
- ♻️ 资源生命周期管理（创建、更新、删除）

## 架构概览

```
Kubernetes Service (with annotation) 
    ↓
LoadBalancer Controller
    ↓
GCP Resources:
  - Network Load Balancer
  - Unmanaged Instance Groups  
  - Health Checks
  - Firewall Rules
```

## 快速开始

### 前置条件

- Kubernetes 集群 (v1.19+)
- Go 1.19+
- kubectl
- gcloud CLI
- GCP 项目和服务账号

### 安装步骤

1. **克隆仓库**
```bash
git clone https://github.com/yourusername/gcp-loadbalancer-operator.git
cd gcp-loadbalancer-operator
```

2. **配置 GCP 凭据**
```bash
# 创建服务账号
gcloud iam service-accounts create gcp-lb-operator \
  --display-name="GCP LoadBalancer Operator"

# 授予权限
export GCP_PROJECT_ID="your-project-id"
gcloud projects add-iam-policy-binding ${GCP_PROJECT_ID} \
  --member="serviceAccount:gcp-lb-operator@${GCP_PROJECT_ID}.iam.gserviceaccount.com" \
  --role="roles/compute.networkAdmin"

# 创建密钥
gcloud iam service-accounts keys create key.json \
  --iam-account=gcp-lb-operator@${GCP_PROJECT_ID}.iam.gserviceaccount.com
```

3. **安装 CRD**
```bash
make install
```

4. **部署 Operator**
```bash
# 创建命名空间
kubectl create namespace gcp-lb-system

# 创建 Secret
kubectl create secret generic gcp-credentials \
  --from-file=key.json=./key.json \
  -n gcp-lb-system

# 部署
make deploy IMG=gcr.io/${GCP_PROJECT_ID}/gcp-loadbalancer-operator:latest
```

## 使用示例

### 通过 Service 注解创建负载均衡器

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

### 直接创建 LoadBalancer 资源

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

## 配置说明

### Service 注解

| 注解 | 说明 | 默认值 |
|------|------|--------|
| `loadbalancer.io/expose` | 是否创建负载均衡器 | false |
| `loadbalancer.io/region` | GCP 区域 | us-central1 |
| `loadbalancer.io/zone` | GCP 可用区 | us-central1-a |
| `loadbalancer.io/source-ranges` | 允许的源 IP 范围 | 0.0.0.0/0 |
| `loadbalancer.io/tags` | 防火墙规则标签 | - |

## 开发

### 本地运行

```bash
# 设置环境变量
export GOOGLE_APPLICATION_CREDENTIALS=/path/to/key.json
export GCP_PROJECT_ID="your-project-id"

# 运行控制器
make run
```

### 运行测试

```bash
make test
```

### 构建镜像

```bash
make docker-build IMG=gcr.io/${GCP_PROJECT_ID}/gcp-loadbalancer-operator:latest
make docker-push IMG=gcr.io/${GCP_PROJECT_ID}/gcp-loadbalancer-operator:latest
```

## 故障排除

### 查看日志

```bash
kubectl logs -n gcp-lb-system deployment/gcp-loadbalancer-controller-manager -f
```

### 查看 LoadBalancer 状态

```bash
kubectl get loadbalancers -A
kubectl describe loadbalancer <name>
```

### 验证 GCP 资源

```bash
gcloud compute forwarding-rules list --region=us-central1
gcloud compute backend-services list --region=us-central1
gcloud compute instance-groups unmanaged list --zones=us-central1-a
```

## 项目结构

```
.
├── api/                    # API 定义
│   └── v1alpha1/          # CRD 类型定义
├── config/                 # Kubernetes 配置
│   ├── crd/               # CRD 清单
│   ├── manager/           # Controller Manager 配置
│   ├── rbac/              # RBAC 权限配置
│   └── samples/           # 示例配置
├── controllers/            # 控制器实现
├── pkg/                    # 库代码
│   └── gcp/               # GCP 客户端
├── Dockerfile             # 容器镜像定义
├── Makefile               # 构建脚本
└── main.go                # 程序入口
```

## 贡献

欢迎提交 Issue 和 Pull Request！

## 许可证

Apache License 2.0