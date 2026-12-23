resource "manageit_load_balancer_pool" "example" {
  load_balancer = manageit_load_balancer.example.id
  protocol      = "HTTP"
  algorithm     = "ROUND_ROBIN"
}
