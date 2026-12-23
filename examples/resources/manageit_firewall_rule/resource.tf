resource "manageit_firewall_rule" "example" {
  firewall         = manageit_firewall.example.id
  direction        = "ingress"
  protocol         = "tcp"
  port_range_min   = 443
  port_range_max   = 443
  remote_ip_prefix = "0.0.0.0/0"
}

# All traffic between the servers that have this firewall.
resource "manageit_firewall_rule" "members" {
  firewall     = manageit_firewall.example.id
  direction    = "ingress"
  remote_group = manageit_firewall.example.id
}
