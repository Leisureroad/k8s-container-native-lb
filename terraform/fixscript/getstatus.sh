PROJECT_ID="round-catfish-451605-c4"
REGION="asia-southeast1"
ZONE="asia-southeast1-a"
TERRAFORM_DIR="./terraform"

# 连接到 master 节点检查集群状态
gcloud compute ssh kub-m --zone=${ZONE} --tunnel-through-iap --command="sudo KUBECONFIG=/etc/kubernetes/admin.conf kubectl get nodes"

# 检查 Cilium 状态
gcloud compute ssh kub-m --zone=${ZONE} --tunnel-through-iap --command="sudo KUBECONFIG=/etc/kubernetes/admin.conf cilium status"