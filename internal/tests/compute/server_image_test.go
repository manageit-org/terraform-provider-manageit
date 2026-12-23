package compute_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/manageit-org/terraform-provider-manageit/internal/acctest"
	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

func TestServerUnknownImage(t *testing.T) {
	f := fakeapi.New(t)
	config := func(image int) string {
		return acctest.Config(f, base, fmt.Sprintf(`
resource "terraform_data" "image" {
  input = %d
}

resource "manageit_server" "a" {
  name         = "web"
  region       = 1
  image        = terraform_data.image.output
  plan         = 1
  primary_ipv4 = true
%s
}`, image, oneFirewall))
	}
	acctest.Run(t,
		resource.TestStep{Config: config(10)},
		resource.TestStep{Config: config(11), ExpectError: acctest.Error("The image is not known yet")},
		resource.TestStep{Config: config(10), PlanOnly: true},
	)
}
