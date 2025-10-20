terraform {
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = ">= 4.51.0"
    }
    random = {
      source = "hashicorp/random"
      version = ">= 3.1.0"
    }
  }
}

provider "google" {
  project = var.project_id
  region  = var.region
  zone    = var.zone
}

data "google_project" "project" {}



resource "google_project_iam_member" "compute_engine_default_sa_owner" {
  project = var.project_id
  role    = "roles/owner"
  member  = "serviceAccount:${data.google_project.project.number}-compute@developer.gserviceaccount.com"
}

resource "google_compute_network" "main" {
  name                    = "k8s-vpc"
  auto_create_subnetworks = false
  mtu                     = 1500
}

resource "google_compute_subnetwork" "k8s_subnet" {
  name          = "k8s-subnet"
  ip_cidr_range = var.vpc_cidr_range
  network       = google_compute_network.main.id
  region        = var.region

  secondary_ip_range {
    range_name    = "pod-range"
    ip_cidr_range = var.pod_cidr_range
  }

  secondary_ip_range {
    range_name    = "service-range"
    ip_cidr_range = var.service_cidr_range
  }
}

resource "google_compute_firewall" "allow_iap" {
  name    = "k8s-allow-iap"
  network = google_compute_network.main.name

  allow {
    protocol = "tcp"
    ports    = ["22"]
  }

  source_ranges = ["35.235.240.0/20"]
}

resource "google_compute_firewall" "allow_internal" {
  name    = "k8s-allow-internal"
  network = google_compute_network.main.name

  allow {
    protocol = "all"
  }

  source_ranges = [var.vpc_cidr_range, var.pod_cidr_range, var.service_cidr_range]
}

resource "google_compute_firewall" "allow_access_api_server" {
  name    = "k8s-allow-api-server"
  network = google_compute_network.main.name

  allow {
    protocol = "tcp"
    ports    = ["6443"]
  }

  source_ranges = ["10.0.0.0/1"]
}

resource "google_compute_router" "router" {
  name    = "k8s-router"
  network = google_compute_network.main.id
  region  = var.region
}

resource "google_compute_router_nat" "nat" {
  name                               = "k8s-nat"
  router                             = google_compute_router.router.name
  region                             = var.region
  source_subnetwork_ip_ranges_to_nat = "ALL_SUBNETWORKS_ALL_IP_RANGES"
  nat_ip_allocate_option             = "AUTO_ONLY"
  log_config {
    enable = true
    filter = "ERRORS_ONLY"
  }
}