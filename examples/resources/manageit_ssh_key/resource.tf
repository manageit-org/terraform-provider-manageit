resource "manageit_ssh_key" "example" {
  name       = "laptop"
  public_key = file("~/.ssh/id_ed25519.pub")
}
