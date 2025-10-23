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
    #alias_ip_range {
    #  ip_cidr_range         = cidrsubnet(var.pod_cidr_range, 8, 0)
    #  subnetwork_range_name = "pod-range"
    #}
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

#resource "null_resource" "join_workers" {
#  depends_on = [google_compute_instance_group_manager.workers]
#
#  triggers = {
#    instance_template = google_compute_instance_template.worker_template.id
#    target_size       = google_compute_instance_group_manager.workers.target_size
#  }
#
#  provisioner "local-exec" {
#    command = <<EOT
#    worker_list=$(gcloud compute instances list --filter='name~kub-n' --project=${var.project_id} --format='get(name)')
#    echo "worker_list: $worker_list"
#    until gcloud compute instances list --filter='name~kub-n' --project=${var.project_id} --format='get(name)' | xargs -I {} gcloud compute ssh {} --project=${var.project_id} --zone ${var.zone} #--tunnel-through-iap --command="test -f /usr/bin/kubeadm" &> /dev/null; do echo "Waiting for worker nodes to be ready..."; sleep 10; done
#    join_command_str=$(cat /tmp/join_command.sh)
#    api_server_endpoint=$(echo $join_command_str | awk '{print $3}')
#    token=$(echo $join_command_str | awk '{print $5}')
#    ca_cert_hash=$(echo $join_command_str | awk '{print $7}')
#
#    for instance in $(gcloud compute instances list --filter='name~kub-n' --project=${var.project_id} --format='get(name)'); do
#      if ! gcloud compute ssh kub-m --project=${var.project_id} --zone ${var.zone} --tunnel-through-iap --command="sudo KUBECONFIG=/etc/kubernetes/admin.conf kubectl get node $instance" &> /dev/null; then
#        echo "Node $instance is not in the cluster. Joining..."
#        gcloud compute ssh $instance --project=${var.project_id} --zone ${var.zone} --tunnel-through-iap --command="sudo kubeadm reset -f"
#        gcloud compute ssh $instance --project=${var.project_id} --zone ${var.zone} --tunnel-through-iap --command="cat <<EOF > /tmp/kubeadm-join-config.yaml
#apiVersion: kubeadm.k8s.io/v1beta3
#kind: JoinConfiguration
#discovery:
#  bootstrapToken:
#    apiServerEndpoint: $${api_server_endpoint}
#    token: $${token}
#    caCertHashes:
#    - $${ca_cert_hash}
#nodeRegistration:
#  name: $instance
#  kubeletExtraArgs:
#    cloud-provider: gce
#    provider-id: gce://${var.project_id}/${var.zone}/$instance
#EOF"
#        gcloud compute ssh $instance --project=${var.project_id} --zone ${var.zone} --tunnel-through-iap --command="sudo kubeadm join --config /tmp/kubeadm-join-config.yaml"
#      else
#        echo "Node $instance is already in the cluster. Skipping."
#      fi
#    done
#    EOT
#  }
#}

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
   
      export join_command_str=$(cat /tmp/join_command.sh)
      export api_server_endpoint=$(echo $join_command_str | awk '{print $3}')
      export token=$(echo $join_command_str | awk '{print $5}')
      export ca_cert_hash=$(echo $join_command_str | awk '{print $7}')
      export project_id=${var.project_id}
      export zone=${var.zone}
    
      envsubst < "${path.module}/worker-startup.sh" > tmp.sh && mv tmp.sh ${path.module}/worker-startup.sh
      echo "worker-startup.sh"
      cat ${path.module}/worker-startup.sh

      gcloud compute instance-templates create kub-n-template \
      --machine-type="e2-medium" \
      --image="debian-11-bullseye-v20250812" \
      --image-project="debian-cloud" \
      --boot-disk-size="100GB" \
      --boot-disk-auto-delete \
      --subnet="${google_compute_subnetwork.k8s_subnet.id}" \
      --scopes="cloud-platform" \
      --shielded-secure-boot \
      --tags="kub-n" \
      --metadata-from-file=startup-script="./worker-startup.sh" \
      --metadata=pod_cidr_range="${var.pod_cidr_range}",service_cidr_range="${var.service_cidr_range}" \
      --network-interface=subnet="${google_compute_subnetwork.k8s_subnet.name},no-address"
    EOT
  }
}

#resource "google_compute_instance_template" "worker_template" {
#  name_prefix  = "kub-n-"
#  machine_type = "e2-medium"
#  depends_on = [null_resource.get_join_command]
#
#  disk {
#    source_image = "debian-11-bullseye-v20250812"
#    auto_delete  = true
#    boot         = true
#    disk_size_gb = 100
#  }
#
#  network_interface {
#    subnetwork = google_compute_subnetwork.k8s_subnet.id
#  }
#
#  service_account {
#    email  = "${data.google_project.project.number}-compute@developer.gserviceaccount.com"
#    scopes = ["cloud-platform"]
#  }
#
#  shielded_instance_config {
#    enable_secure_boot = true
#  }
#
#  tags = ["kub-n"]
#
#  metadata = {
#    startup-script = file("${path.module}/worker-startup.sh")
#    pod_cidr_range = var.pod_cidr_range
#    service_cidr_range = var.service_cidr_range
#  }
#}

resource "google_compute_instance_group_manager" "workers" {
  name               = "kub-n-group"
  base_instance_name = "kub-n"
  zone               = var.zone
  target_size        = 3

  version {
    #instance_template = google_compute_instance_template.worker_template.id
    instance_template="projects/${var.project_id}/global/instanceTemplates/kub-n-template"
  }

  named_port {
    name = "http"
    port = 80
  }

  depends_on = [null_resource.get_join_command]
}

resource "google_project_service" "servicenetworking" {
  project = var.project_id
  service = "servicenetworking.googleapis.com"
}

resource "google_project_service" "cloudbuild" {
  project = var.project_id
  service = "cloudbuild.googleapis.com"
}

resource "google_compute_global_address" "peering_range" {
  # This depends on the VPC data source
  project = var.project_id

  # Creates the name "reserved-range-YOUR_VPC_NAME"
  name          = "reserved-range-${google_compute_network.main.name}"
  purpose       = "VPC_PEERING"
  address_type  = "INTERNAL"
  prefix_length = 24
  network       = google_compute_network.main.name
}

resource "google_service_networking_connection" "vpc_peering" {
  # This must wait for the API to be enabled
  depends_on = [google_project_service.servicenetworking]

  network                 = google_compute_network.main.id
  service                 = "servicenetworking.googleapis.com"
  reserved_peering_ranges = [google_compute_global_address.peering_range.name]
}

variable "worker_pool_name" {
  description = "The name for your Cloud Build worker pool"
  type        = string
}

resource "google_cloudbuild_worker_pool" "pool" {
  # This must wait for the VPC peering to be active
  # and the cloudbuild API to be enabled.
  depends_on = [
    google_service_networking_connection.vpc_peering,
    google_project_service.cloudbuild
  ]

  name     = var.worker_pool_name
  location = var.region
  project  = var.project_id

  network_config {
    # This links the pool to your VPC network
    peered_network = google_compute_network.main.id
  }
}