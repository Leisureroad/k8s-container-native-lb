output "cluster_summary" {
  value = <<-EOT
# Environment
* Project ID: ${var.project_id}
* Region: ${var.region}
* Zone: ${var.zone}

# Network
* Node CIDR: ${var.vpc_cidr_range}
* Pod CIDR: ${var.pod_cidr_range}
* Service CIDR: ${var.service_cidr_range}

# K8s cluster
* Master: ${google_compute_instance.master.name} | ${google_compute_instance.master.network_interface[0].network_ip}
* Worker instance group: ${google_compute_instance_group_manager.workers.name} | ${google_compute_instance_group_manager.workers.target_size}

To see the nodes with their provider ID and assigned pod range, run the following command:
`gcloud compute ssh kub-m --project=${var.project_id} --zone=${var.zone} --tunnel-through-iap --command="sudo KUBECONFIG=/etc/kubernetes/admin.conf kubectl get nodes -o custom-columns=NAME:.metadata.name,PROVIDER-ID:.spec.providerID,POD-CIDR:.spec.podCIDR"`
EOT
}