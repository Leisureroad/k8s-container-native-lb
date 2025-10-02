data "google_compute_instance_group" "workers_group" {
  self_link = google_compute_instance_group_manager.workers.instance_group
}

data "google_compute_instance" "workers" {
  for_each = toset(data.google_compute_instance_group.workers_group.instances)
  self_link = each.value
}

output "cluster_summary" {
  value = <<-EOT
### IP Ranges
- **Node CIDR:** `${var.vpc_cidr_range}`
- **POD CIDR:** `${var.pod_cidr_range}`
- **Service CIDR:** `${var.service_cidr_range}`

### K8s Cluster

| Role   | Name       | IP Address  | Provider ID                                  |
|------------|------------|-------------|----------------------------------------------|
| Master | ${google_compute_instance.master.name} | ${google_compute_instance.master.network_interface[0].network_ip} | gce://${var.project_id}/${var.zone}/${google_compute_instance.master.name} |
${join("\n", [for worker in values(data.google_compute_instance.workers) : format("| Worker | %s | %s | gce://${var.project_id}/${var.zone}/%s |", worker.name, worker.network_interface[0].network_ip, worker.name)])}
EOT
}