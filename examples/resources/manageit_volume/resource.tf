resource "manageit_volume" "example" {
  name                = "data"
  size                = 50 # GB; can grow, never shrink
  volume_type         = "ssd"
  deletion_protection = true
}
