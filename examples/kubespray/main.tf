# Machines for a Kubernetes cluster installed with Kubespray. See README.md.

terraform {
  required_providers {
    manageit = {
      source = "manageit-org/manageit"
    }
    local = {
      source = "hashicorp/local"
    }
  }
}

provider "manageit" {
  project = var.project
}

# Selected by name: a place in the list of regions could come to mean another
# one, and a server in another region is another server.
data "manageit_region" "selected" {
  name = var.region
}

locals {
  region = data.manageit_region.selected.id

  control_planes = { for i in range(var.control_plane_count) : "${var.cluster_name}-cp-${i + 1}" => i }
  workers        = { for i in range(var.worker_count) : "${var.cluster_name}-worker-${i + 1}" => i }

  load_balanced = var.control_plane_count > 1
  network_id    = manageit_network.nodes.id
}

data "manageit_image" "ubuntu" {
  os_family = "ubuntu"
  version   = "24.04"
}

data "manageit_plan" "control_plane" {
  region = local.region
  vcpu   = var.control_plane_size.vcpu
  ram    = var.control_plane_size.ram
}

data "manageit_plan" "worker" {
  region = local.region
  vcpu   = var.worker_size.vcpu
  ram    = var.worker_size.ram
}

data "manageit_plan" "bastion" {
  region = local.region
  vcpu   = var.bastion_size.vcpu
  ram    = var.bastion_size.ram
}

resource "manageit_ssh_key" "admin" {
  name       = "${var.cluster_name}-admin"
  public_key = file(var.public_key_file)
}

# Network. The router's external gateway gives the private nodes outbound
# internet access; nothing outside can open a connection to them.

resource "manageit_network" "nodes" {
  name = var.cluster_name
}

resource "manageit_subnet" "nodes" {
  network = manageit_network.nodes.id
  name    = "${var.cluster_name}-nodes"
  cidr    = var.node_cidr

  dns_nameservers = var.dns_nameservers
}

resource "manageit_router" "nodes" {
  name             = var.cluster_name
  external_gateway = true
}

resource "manageit_router_subnet" "nodes" {
  router = manageit_router.nodes.id
  subnet = manageit_subnet.nodes.id
}

# Firewalls.

resource "manageit_firewall" "bastion" {
  name = "${var.cluster_name}-bastion"
}

resource "manageit_firewall_rule" "bastion_ssh" {
  firewall         = manageit_firewall.bastion.id
  direction        = "ingress"
  protocol         = "tcp"
  port_range_min   = 22
  port_range_max   = 22
  remote_ip_prefix = var.admin_cidr
}

resource "manageit_firewall" "nodes" {
  name = "${var.cluster_name}-nodes"
}

# Everything between the nodes.
resource "manageit_firewall_rule" "nodes_internal" {
  firewall     = manageit_firewall.nodes.id
  direction    = "ingress"
  remote_group = manageit_firewall.nodes.id
}

# SSH from the bastion.
resource "manageit_firewall_rule" "nodes_ssh" {
  firewall       = manageit_firewall.nodes.id
  direction      = "ingress"
  protocol       = "tcp"
  port_range_min = 22
  port_range_max = 22
  remote_group   = manageit_firewall.bastion.id
}

# The API server from the admin range and from the load balancer, whose
# connections and health checks come from the node subnet and are not covered
# by the "between the nodes" rule.
resource "manageit_firewall_rule" "api" {
  for_each = toset([var.admin_cidr, var.node_cidr])

  firewall         = manageit_firewall.nodes.id
  direction        = "ingress"
  protocol         = "tcp"
  port_range_min   = 6443
  port_range_max   = 6443
  remote_ip_prefix = each.value
}

# Service ports, for the load balancers the cloud controller creates. Their
# connections come from the node subnet too, not from the client.
resource "manageit_firewall_rule" "node_ports" {
  for_each = var.external_cloud_provider ? toset(["tcp", "udp"]) : toset([])

  firewall         = manageit_firewall.nodes.id
  direction        = "ingress"
  protocol         = each.value
  port_range_min   = 30000
  port_range_max   = 32767
  remote_ip_prefix = var.node_cidr
}

# Servers.

resource "manageit_placement_group" "control_plane" {
  count = var.control_plane_policy == "none" ? 0 : 1

  name   = "${var.cluster_name}-control-plane"
  policy = var.control_plane_policy
}

# The bastion has one interface, on the node network, with a public address
# put on it.
resource "manageit_server" "bastion" {
  name      = "${var.cluster_name}-bastion"
  region    = local.region
  plan      = data.manageit_plan.bastion.id
  image     = data.manageit_image.ubuntu.id
  keypair   = manageit_ssh_key.admin.id
  firewalls = [manageit_firewall.bastion.id]
  networks  = [manageit_subnet.nodes.network]

  depends_on = [manageit_router_subnet.nodes]

  lifecycle {
    ignore_changes = [image, region]
  }
}

resource "manageit_floating_ip" "bastion" {
  description = "${var.cluster_name} bastion"
}

resource "manageit_floating_ip_association" "bastion" {
  floating_ip = manageit_floating_ip.bastion.id
  server      = manageit_server.bastion.id
  network     = local.network_id

  depends_on = [manageit_router_subnet.nodes]
}

resource "manageit_server" "control_plane" {
  for_each = local.control_planes

  name            = each.key
  region          = local.region
  plan            = data.manageit_plan.control_plane.id
  image           = data.manageit_image.ubuntu.id
  keypair         = manageit_ssh_key.admin.id
  firewalls       = [manageit_firewall.nodes.id]
  networks        = [manageit_subnet.nodes.network]
  placement_group = one(manageit_placement_group.control_plane[*].id)

  depends_on = [manageit_router_subnet.nodes]

  lifecycle {
    ignore_changes = [image, region]
  }
}

resource "manageit_server" "worker" {
  for_each = local.workers

  name      = each.key
  region    = local.region
  plan      = data.manageit_plan.worker.id
  image     = data.manageit_image.ubuntu.id
  keypair   = manageit_ssh_key.admin.id
  firewalls = [manageit_firewall.nodes.id]
  networks  = [manageit_subnet.nodes.network]

  depends_on = [manageit_router_subnet.nodes]

  lifecycle {
    ignore_changes = [image, region]
  }
}

# Load balancer for the API server, with more than one control-plane node.

resource "manageit_load_balancer" "api" {
  count = local.load_balanced ? 1 : 0

  name        = "${var.cluster_name}-api"
  subnet      = manageit_subnet.nodes.id
  public_ipv4 = var.public_api

  depends_on = [manageit_router_subnet.nodes]
}

resource "manageit_load_balancer_pool" "api" {
  count = local.load_balanced ? 1 : 0

  load_balancer = manageit_load_balancer.api[0].id
  protocol      = "TCP"
  algorithm     = "ROUND_ROBIN"
}

resource "manageit_load_balancer_listener" "api" {
  count = local.load_balanced ? 1 : 0

  load_balancer = manageit_load_balancer.api[0].id
  protocol      = "TCP"
  protocol_port = 6443
  default_pool  = manageit_load_balancer_pool.api[0].id
}

resource "manageit_load_balancer_member" "api" {
  for_each = local.load_balanced ? local.control_planes : {}

  load_balancer = manageit_load_balancer.api[0].id
  pool          = manageit_load_balancer_pool.api[0].id
  address       = manageit_server.control_plane[each.key].private_ips[local.network_id]
  protocol_port = 6443
  subnet        = manageit_subnet.nodes.id
}

resource "manageit_load_balancer_health_monitor" "api" {
  count = local.load_balanced ? 1 : 0

  load_balancer = manageit_load_balancer.api[0].id
  pool          = manageit_load_balancer_pool.api[0].id
  type          = "TCP"
  delay         = 5
  timeout       = 3
  max_retries   = 3
}

# Kubespray inventory.

resource "local_file" "inventory" {
  filename        = "${path.module}/inventory/${var.cluster_name}/inventory.ini"
  file_permission = "0600"
  content = templatefile("${path.module}/templates/inventory.ini.tftpl", {
    bastion        = manageit_floating_ip.bastion.address
    control_planes = { for name, s in manageit_server.control_plane : name => s.private_ips[local.network_id] }
    workers        = { for name, s in manageit_server.worker : name => s.private_ips[local.network_id] }
  })
}

resource "local_file" "group_vars_all" {
  filename = "${path.module}/inventory/${var.cluster_name}/group_vars/all/zz-manageit.yml"
  content = templatefile("${path.module}/templates/all.yml.tftpl", {
    api_address             = local.load_balanced ? manageit_load_balancer.api[0].vip_address : null
    kube_image_repo         = var.kube_image_repo
    external_cloud_provider = var.external_cloud_provider
  })
}

resource "local_file" "group_vars_cluster" {
  filename = "${path.module}/inventory/${var.cluster_name}/group_vars/k8s_cluster/zz-manageit.yml"
  content = templatefile("${path.module}/templates/k8s-cluster.yml.tftpl", {
    mtu = coalesce(manageit_network.nodes.mtu, 1450) - 50
    certificate_addresses = compact(local.load_balanced ? [
      manageit_load_balancer.api[0].vip_address,
      manageit_load_balancer.api[0].public_ip_address,
    ] : [])
  })
}

output "bastion_address" {
  value      = manageit_floating_ip.bastion.address
  depends_on = [manageit_floating_ip_association.bastion]
}

output "api_address" {
  description = "Address of the API server inside the node network."
  value = local.load_balanced ? manageit_load_balancer.api[0].vip_address : values(
    manageit_server.control_plane
  )[0].private_ips[local.network_id]
}

output "public_api_address" {
  value = local.load_balanced ? manageit_load_balancer.api[0].public_ip_address : null
}
