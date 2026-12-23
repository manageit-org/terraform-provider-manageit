resource "manageit_load_balancer_health_monitor" "example" {
  load_balancer  = manageit_load_balancer.example.id
  pool           = manageit_load_balancer_pool.example.id
  type           = "HTTP"
  url_path       = "/healthz"
  expected_codes = "200"
  delay          = 5
  timeout        = 3
  max_retries    = 3
}
