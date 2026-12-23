# For a server without primary_ipv4, on a private network whose subnet is on a
# router with an external gateway.
resource "manageit_floating_ip_association" "example" {
  floating_ip = manageit_floating_ip.example.id
  server      = manageit_server.private.id
  network     = manageit_network.example.id

  depends_on = [manageit_router_subnet.example]
}
