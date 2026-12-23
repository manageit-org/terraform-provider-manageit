resource "manageit_router_subnet" "example" {
  router = manageit_router.example.id
  subnet = manageit_subnet.example.id
}
