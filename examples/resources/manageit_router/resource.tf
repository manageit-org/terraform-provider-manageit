resource "manageit_router" "example" {
  name             = "edge"
  external_gateway = true # outbound internet access for attached subnets
}
