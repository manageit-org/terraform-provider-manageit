package compute_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/manageit-org/terraform-provider-manageit/internal/acctest"
	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

// A project the API no longer finds, without having answered an earlier delete,
// may as well be another token or address.
func TestProjectDeleteNotFound(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, `resource "manageit_project" "a" { name = "lab" }`)
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{
			PreConfig:   func() { f.Fail("DELETE", "/projects/", 404, "Resource not found.") },
			Config:      acctest.Config(f),
			ExpectError: acctest.Error("Deleting the project failed"),
		},
		resource.TestStep{Config: acctest.Config(f)},
	)
}

// After the project has answered, not found means it is gone.
func TestProjectDeletedWhileRefused(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, `resource "manageit_project" "a" { name = "lab" }`)
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{
			PreConfig: func() {
				f.Fail("DELETE", "/projects/", 409, "The project is not empty.")
				f.Fail("DELETE", "/projects/", 404, "Resource not found.")
			},
			Config: acctest.Config(f),
		},
		resource.TestStep{Config: acctest.Config(f), PlanOnly: true},
	)
}
