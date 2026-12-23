data "manageit_plan" "example" {
  region = data.manageit_region.example.id
  name   = "g2-4gb"
}
