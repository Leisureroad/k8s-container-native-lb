variable "project_id" {
  description = "The project ID to host the cluster in"
  type        = string
}

variable "region" {
  description = "The region to host the cluster in"
  type        = string
}

variable "zone" {
  description = "The zone to host the cluster in"
  type        = string
}

variable "vpc_cidr_range" {
  description = "The IP CIDR range for the VPC"
  type        = string
}

variable "pod_cidr_range" {
  description = "The IP CIDR range for the pod network"
  type        = string
}

variable "service_cidr_range" {
  description = "The IP CIDR range for the service network"
  type        = string
}