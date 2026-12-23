resource "manageit_volume_attachment" "example" {
  volume = manageit_volume.example.id
  server = manageit_server.example.id
}
