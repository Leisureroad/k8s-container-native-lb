output "project_id" {
  value = var.project_id
}

output "region" {
  value = var.region
}

output "network_name" {
  value = google_compute_network.main.name
}

output "subnetwork_name" {
  value = google_compute_subnetwork.k8s_subnet.name
}

output "pod_range_name" {
  value = google_compute_subnetwork.k8s_subnet.secondary_ip_range[0].range_name
}
