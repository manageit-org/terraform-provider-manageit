data "manageit_regions" "all" {}

data "manageit_plan" "small" {
  region = data.manageit_regions.all.regions[0].id
  vcpu   = 1
  ram    = 2048
}

data "manageit_image" "ubuntu" {
  os_family = "ubuntu"
  version   = "24.04"
}

resource "manageit_server" "example" {
  name         = "web-1"
  region       = data.manageit_regions.all.regions[0].id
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

  # Changing the image reinstalls the server. Remove this to let a plan do so.
  lifecycle {
    ignore_changes = [image]
  }
}
