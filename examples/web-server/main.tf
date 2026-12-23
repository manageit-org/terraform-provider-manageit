# A web server with a private network, a firewall and a public address.
#
#   export MANAGEIT_TOKEN=...
#   terraform apply -var project=PROJECT_ID -var region=REGION_NAME \
#     -var admin_cidr=203.0.113.7/32

terraform {
  required_providers {
    manageit = {
      source = "manageit-org/manageit"
    }
  }
}

provider "manageit" {
  project = var.project
}

variable "project" {
  type = string
}

variable "admin_cidr" {
  description = "Address range allowed to reach SSH."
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

# Selected by name: a place in the list of regions could come to mean another
# one, and a server in another region is another server.
data "manageit_region" "selected" {
  name = var.region
}

locals {
  region = data.manageit_region.selected.id
}

data "manageit_plan" "web" {
  region = local.region
  vcpu   = 1
  ram    = 2048
}

data "manageit_image" "ubuntu" {
  os_family = "ubuntu"
  version   = "24.04"
}

resource "manageit_ssh_key" "admin" {
  name       = "web-admin"
  public_key = file(var.public_key_file)
}

resource "manageit_network" "web" {
  name = "web"
}

resource "manageit_subnet" "web" {
  network = manageit_network.web.id
  name    = "web"
  cidr    = "10.10.0.0/24"

  dns_nameservers = ["1.1.1.1", "8.8.8.8"]
}

# The router's gateway connects the network to the internet, so that a public
# address can be put on the server.
resource "manageit_router" "web" {
  name             = "web"
  external_gateway = true
}

resource "manageit_router_subnet" "web" {
  router = manageit_router.web.id
  subnet = manageit_subnet.web.id
}

resource "manageit_firewall" "web" {
  name = "web-server"
}

resource "manageit_firewall_rule" "http" {
  for_each = toset(["80", "443"])

  firewall         = manageit_firewall.web.id
  direction        = "ingress"
  protocol         = "tcp"
  port_range_min   = each.value
  port_range_max   = each.value
  remote_ip_prefix = "0.0.0.0/0"
}

resource "manageit_firewall_rule" "ssh" {
  firewall         = manageit_firewall.web.id
  direction        = "ingress"
  protocol         = "tcp"
  port_range_min   = 22
  port_range_max   = 22
  remote_ip_prefix = var.admin_cidr
}

resource "manageit_server" "web" {
  name      = "web-1"
  region    = local.region
  plan      = data.manageit_plan.web.id
  image     = data.manageit_image.ubuntu.id
  keypair   = manageit_ssh_key.admin.id
  firewalls = [manageit_firewall.web.id]

  # Referring to the subnet's network makes the server wait for the subnet.
  networks = [manageit_subnet.web.network]

  startup_script = <<-EOT
    #!/bin/sh
    apt-get update && apt-get install -y nginx
  EOT

  depends_on = [manageit_router_subnet.web]

  # Changing the image or the region would destroy the server's disk. Use
  # -replace when that is what you want.
  lifecycle {
    ignore_changes = [image, region]
  }
}

# A reserved address: it stays when the server is replaced.
resource "manageit_floating_ip" "web" {
  description = "web"
}

resource "manageit_floating_ip_association" "web" {
  floating_ip = manageit_floating_ip.web.id
  server      = manageit_server.web.id
  network     = manageit_network.web.id

  depends_on = [manageit_router_subnet.web]
}

output "address" {
  value      = manageit_floating_ip.web.address
  depends_on = [manageit_floating_ip_association.web]
}
