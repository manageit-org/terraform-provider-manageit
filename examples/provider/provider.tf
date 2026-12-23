terraform {
  required_providers {
    manageit = {
      source = "manageit-org/manageit"
    }
  }
}

# The token is read from MANAGEIT_TOKEN.
provider "manageit" {
  project = var.project
}

variable "project" {
  description = "ID of the project to work in."
  type        = string
}
