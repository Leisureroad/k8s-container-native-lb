#!/bin/bash
# Install packages
sudo apt-get update
sudo apt-get install -y ca-certificates curl
sudo install -m 0755 -d /etc/apt/keyrings
curl -fsSL https://download.docker.com/linux/debian/gpg | gpg --dearmor | sudo tee /etc/apt/keyrings/docker.gpg >/dev/null
sudo chmod a+r /etc/apt/keyrings/docker.gpg
echo "deb [arch=amd64 signed-by=/etc/apt/keyrings/docker.gpg] https://download.docker.com/linux/debian bullseye stable" | sudo tee /etc/apt/sources.list.d/docker.list > /dev/null
sudo apt-get update
sudo apt-get install -y containerd.io
sudo mkdir -p /etc/containerd
sudo containerd config default | sudo tee /etc/containerd/config.toml
sudo sed -i 's/SystemdCgroup = false/SystemdCgroup = true/' /etc/containerd/config.toml
sudo systemctl restart containerd
sudo apt-get update
sudo apt-get install -y apt-transport-https ca-certificates curl
sudo mkdir -p /etc/apt/keyrings
curl -fsSL https://pkgs.k8s.io/core:/stable:/v1.28/deb/Release.key | gpg --dearmor | sudo tee /etc/apt/keyrings/kubernetes-apt-keyring.gpg >/dev/null
echo "deb [signed-by=/etc/apt/keyrings/kubernetes-apt-keyring.gpg] https://pkgs.k8s.io/core:/stable:/v1.28/deb/ /" | sudo tee /etc/apt/sources.list.d/kubernetes.list
sudo apt-get update
sudo apt-get install -y kubelet kubeadm kubectl
sudo apt-mark hold kubelet kubeadm kubectl
sudo modprobe br_netfilter
sudo sysctl -w net.ipv4.ip_forward=1
sudo sysctl -w net.bridge.bridge-nf-call-iptables=1

# Configure crictl
cat <<EOF > /etc/crictl.yaml
runtime-endpoint: unix:///var/run/containerd/containerd.sock
EOF

# Disable ip_aliases in google-guest-agent
sudo sed -i 's/ip_aliases = true/ip_aliases = false/' /etc/default/instance_configs.cfg
sudo systemctl restart google-guest-agent

# Create kubeadm config
cat <<EOF > /tmp/kubeadm-config.yaml
apiVersion: kubeadm.k8s.io/v1beta3
kind: InitConfiguration
nodeRegistration:
  name: $(hostname)
  kubeletExtraArgs:
    cloud-provider: gce
    provider-id: gce://$(curl -s -H "Metadata-Flavor: Google" http://metadata.google.internal/computeMetadata/v1/project/project-id)/$(curl -s -H "Metadata-Flavor: Google" http://metadata.google.internal/computeMetadata/v1/instance/zone | cut -d/ -f4)/$(hostname)
---
apiVersion: kubeadm.k8s.io/v1beta3
kind: ClusterConfiguration
networking:
  podSubnet: POD_CIDR_PLACEHOLDER
  serviceSubnet: SERVICE_CIDR_PLACEHOLDER
apiServer:
  extraArgs:
    cloud-provider: gce
controllerManager:
  extraArgs:
    cloud-provider: gce
    allocate-node-cidrs: "true"
    cluster-cidr: POD_CIDR_PLACEHOLDER
    configure-cloud-routes: "false"
EOF

POD_CIDR_RANGE=$(curl -s -H "Metadata-Flavor: Google" http://metadata.google.internal/computeMetadata/v1/instance/attributes/pod_cidr_range)
SERVICE_CIDR_RANGE=$(curl -s -H "Metadata-Flavor: Google" http://metadata.google.internal/computeMetadata/v1/instance/attributes/service_cidr_range)

sudo sed -i "s|POD_CIDR_PLACEHOLDER|${POD_CIDR_RANGE}|g" /tmp/kubeadm-config.yaml
sudo sed -i "s|SERVICE_CIDR_PLACEHOLDER|${SERVICE_CIDR_RANGE}|g" /tmp/kubeadm-config.yaml

# Initialize master
sudo kubeadm init --config /tmp/kubeadm-config.yaml --skip-phases=addon/kube-proxy

# Install Cilium
CILIUM_CLI_VERSION=$(curl -s https://raw.githubusercontent.com/cilium/cilium-cli/main/stable.txt)
CLI_ARCH=amd64
if [ "$(uname -m)" = "aarch64" ]; then CLI_ARCH=arm64; fi
curl -L --fail --remote-name-all https://github.com/cilium/cilium-cli/releases/download/${CILIUM_CLI_VERSION}/cilium-linux-${CLI_ARCH}.tar.gz{,.sha256sum}
sha256sum --check cilium-linux-${CLI_ARCH}.tar.gz.sha256sum
sudo tar xzvfC cilium-linux-${CLI_ARCH}.tar.gz /usr/local/bin
rm cilium-linux-${CLI_ARCH}.tar.gz{,.sha256sum}
sudo KUBECONFIG=/etc/kubernetes/admin.conf cilium install --version 1.17.5 --namespace kube-system --set ipam.mode=kubernetes --set kubeProxyReplacement=true --set routingMode=native --set ipv4NativeRoutingCIDR=${POD_CIDR_RANGE} --set enable-ipv4=true --set enable-ipv4-masquerade=false --set enable-ip-masq-agent=false --set kubeProxyReplacementHealthzBindAddr=0.0.0.0:10256