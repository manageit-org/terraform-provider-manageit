resource "manageit_subnet" "example" {
  network = manageit_network.example.id
  name    = "nodes"
  cidr    = "10.10.0.0/24"

  # A subnet in use cannot be deleted, so make the new one before the old one
  # goes when it has to be replaced.
  lifecycle {
    create_before_destroy = true
  }
}
