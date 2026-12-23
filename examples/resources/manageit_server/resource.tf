variable "region" {
  description = "Name of the region, such as the dashboard shows it."
  type        = string
}

data "manageit_region" "server" {
  name = var.region
}

data "manageit_plan" "small" {
  region = data.manageit_region.server.id
  vcpu   = 1
  ram    = 2048
}

data "manageit_image" "ubuntu" {
  os_family = "ubuntu"
  version   = "24.04"
}

resource "manageit_server" "example" {
  name         = "web-1"
  region       = data.manageit_region.server.id
  plan         = data.manageit_plan.small.id
  image        = data.manageit_image.ubuntu.id
  keypair      = manageit_ssh_key.example.id
  firewalls    = [manageit_firewall.example.id]
  primary_ipv4 = true

  startup_script = <<-EOT
    #!/bin/sh
    apt-get update && apt-get install -y nginx
  EOT

  deletion_protection = true

  # Changing the image or the region destroys the server's disk. Remove this to
  # let a plan do so.
  lifecycle {
    ignore_changes = [image, region]
  }
}
