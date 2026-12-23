data "manageit_load_balancer_plan" "example" {
  name = data.manageit_load_balancer_plans.all.load_balancer_plans[0].name
}
