resource "google_compute_instance" "master" {
  name         = "kub-m"
  machine_type = "e2-medium"
  zone         = var.zone
  allow_stopping_for_update = true

  boot_disk {
    initialize_params {
      image = "debian-11-bullseye-v20250812"
      size  = 100
    }
  }

  shielded_instance_config {
    enable_secure_boot = true
  }

  tags = ["kub-m"]

  network_interface {
    subnetwork = google_compute_subnetwork.k8s_subnet.id
    network_ip = cidrhost(var.vpc_cidr_range, 10)
    alias_ip_range {
      ip_cidr_range         = cidrsubnet(var.pod_cidr_range, 8, 0)
      subnetwork_range_name = "pod-range"
    }
  }

  service_account {
    email  = "${data.google_project.project.number}-compute@developer.gserviceaccount.com"
    scopes = ["cloud-platform"]
  }

  metadata = {
    startup-script = file("${path.module}/master-startup.sh")
    pod_cidr_range = var.pod_cidr_range
    service_cidr_range = var.service_cidr_range
  }
}

resource "null_resource" "get_join_command" {
  depends_on = [google_compute_instance.master]

  triggers = {
    master_id = google_compute_instance.master.id
  }

  provisioner "local-exec" {
    command = <<EOT
      until gcloud compute ssh kub-m --project=${var.project_id} --zone ${var.zone} --tunnel-through-iap --command="sudo test -f /etc/kubernetes/admin.conf"
      do
        echo "Waiting for master node to be ready..."
        sleep 10
      done
      gcloud compute ssh kub-m --project=${var.project_id} --zone ${var.zone} --tunnel-through-iap --command="sudo kubeadm token create --print-join-command" > /tmp/join_command.sh
    EOT
  }
}

resource "google_compute_instance_template" "worker_template" {
  name_prefix  = "kub-n-"
  machine_type = "e2-medium"

  disk {
    source_image = "debian-11-bullseye-v20250812"
    auto_delete  = true
    boot         = true
    disk_size_gb = 100
  }

  network_interface {
    subnetwork = google_compute_subnetwork.k8s_subnet.id
  }

  service_account {
    email  = "${data.google_project.project.number}-compute@developer.gserviceaccount.com"
    scopes = ["cloud-platform"]
  }

  shielded_instance_config {
    enable_secure_boot = true
  }

  tags = ["kub-n"]

  metadata = {
    startup-script = file("${path.module}/worker-startup.sh")
    pod_cidr_range = var.pod_cidr_range
    service_cidr_range = var.service_cidr_range
  }
}

resource "google_compute_instance_group_manager" "workers" {
  name               = "kub-n-group"
  base_instance_name = "kub-n"
  zone               = var.zone
  target_size        = 2

  version {
    instance_template = google_compute_instance_template.worker_template.id
  }

  named_port {
    name = "http"
    port = 80
  }

  depends_on = [null_resource.get_join_command]
}

resource "null_resource" "join_workers" {
  depends_on = [google_compute_instance_group_manager.workers]

  triggers = {
    instance_template = google_compute_instance_template.worker_template.id
  }

  provisioner "local-exec" {
    command = <<EOT
    gcloud compute instances list --filter='name~kub-n' --project=${var.project_id} --format='get(name)' | xargs -I {} gcloud compute ssh kub-m --project=${var.project_id} --zone ${var.zone} --tunnel-through-iap --command="sudo KUBECONFIG=/etc/kubernetes/admin.conf kubectl delete node {}" || true
    until gcloud compute instances list --filter='name~kub-n' --project=${var.project_id} --format='get(name)' | xargs -I {} gcloud compute ssh {} --project=${var.project_id} --zone ${var.zone} --tunnel-through-iap --command="command -v kubeadm" &> /dev/null; do echo "Waiting for kubeadm on worker nodes..."; sleep 10; done && gcloud compute ssh kub-m --project=${var.project_id} --zone ${var.zone} --tunnel-through-iap --command="sudo kubeadm token create --print-join-command" > /tmp/join_command.sh && gcloud compute instances list --filter='name~kub-n' --project=${var.project_id} --format='get(name)' | xargs -I {} gcloud compute ssh {} --project=${var.project_id} --zone ${var.zone} --tunnel-through-iap --command="sudo kubeadm reset -f && sudo $(cat /tmp/join_command.sh)"
    EOT
  }
}
