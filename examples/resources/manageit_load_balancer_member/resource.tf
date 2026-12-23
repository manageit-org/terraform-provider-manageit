resource "manageit_load_balancer_member" "example" {
  load_balancer = manageit_load_balancer.example.id
  pool          = manageit_load_balancer_pool.example.id
  address       = manageit_server.private.private_ips[manageit_network.example.id]
  protocol_port = 80
  subnet        = manageit_subnet.example.id
}
