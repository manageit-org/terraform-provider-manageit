resource "manageit_floating_ip" "example" {
  description         = "web"
  deletion_protection = true
}
