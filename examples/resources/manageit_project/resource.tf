resource "manageit_project" "example" {
  name        = "team"
  description = "Shared by the team"

  # Destroying waits while what was in the project is still being torn down.
  timeouts {
    delete = "20m"
  }
}
