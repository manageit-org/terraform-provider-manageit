resource "manageit_load_balancer" "example" {
  name        = "web"
  subnet      = manageit_subnet.example.id
  public_ipv4 = true

  depends_on = [manageit_router_subnet.example]
}
