resource "manageit_placement_group" "example" {
  name   = "control-plane"
  policy = "spread" # "strict_spread" suits groups of up to about 3 servers
}
