variable "project" {
  description = "ID of the project to work in."
  type        = string
}

variable "cluster_name" {
  type    = string
  default = "k8s"
}

variable "admin_cidr" {
  description = "Address range allowed to reach SSH on the bastion, such as 203.0.113.7/32."
  type        = string
}

variable "public_key_file" {
  type    = string
  default = "~/.ssh/id_ed25519.pub"
}

variable "region" {
  description = "Name of the region, such as the dashboard shows it."
  type        = string
}

variable "control_plane_count" {
  description = "Control-plane nodes, which also run etcd. Use an odd number."
  type        = number
  default     = 3

  validation {
    condition     = var.control_plane_count % 2 == 1
    error_message = "etcd needs an odd number of members."
  }
}

variable "worker_count" {
  type    = number
  default = 2
}

variable "control_plane_policy" {
  description = "spread, strict_spread to require different hosts (suits up to about 3 nodes), or none for no placement group."
  type        = string
  default     = "spread"
}

variable "control_plane_size" {
  description = "vCPUs and MB of memory; must match a plan."
  type        = object({ vcpu = number, ram = number })
  default     = { vcpu = 2, ram = 4096 }
}

variable "worker_size" {
  type    = object({ vcpu = number, ram = number })
  default = { vcpu = 2, ram = 4096 }
}

variable "bastion_size" {
  type    = object({ vcpu = number, ram = number })
  default = { vcpu = 1, ram = 2048 }
}

variable "node_cidr" {
  description = "Node network. It must not overlap the pod and service ranges (10.233.64.0/18 and 10.233.0.0/18 by default)."
  type        = string
  default     = "10.10.0.0/24"
}

variable "dns_nameservers" {
  description = "DNS servers of the nodes, which have only the private network."
  type        = list(string)
  default     = ["1.1.1.1", "8.8.8.8"]
}

variable "public_api" {
  description = "Give the API load balancer a public address. Anyone can then reach port 6443: admin_cidr does not restrict a load balancer."
  type        = bool
  default     = false
}

variable "kube_image_repo" {
  description = "Registry to take the Kubernetes images from instead of registry.k8s.io, which refuses servers in Iran."
  type        = string
  default     = null
}

variable "external_cloud_provider" {
  description = "Prepare the cluster for the ManageIT cloud controller and storage driver. Nodes accept few pods until the controller is installed."
  type        = bool
  default     = false
}
