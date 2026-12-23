data "manageit_plans" "two_cpu" {
  region = data.manageit_region.example.id
  vcpu   = 2
}
