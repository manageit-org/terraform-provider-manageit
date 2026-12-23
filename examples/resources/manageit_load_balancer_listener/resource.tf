resource "manageit_load_balancer_listener" "example" {
  load_balancer = manageit_load_balancer.example.id
  protocol      = "HTTP"
  protocol_port = 80
  default_pool  = manageit_load_balancer_pool.example.id
}
