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

// Nor must anything else whose change replaces the server.
func TestServerUnknownImmutableAttributes(t *testing.T) {
	f := fakeapi.New(t)
	config := func(attribute, value string) string {
		set := map[string]string{"region": "1", "volume_type": `"ssd"`, "cycle": `"hourly"`, "primary_ipv4": "true", "primary_ipv6": "false"}
		if attribute != "" {
			set[attribute] = "terraform_data.value.output"
		} else {
			value = "0"
		}
		body := ""
		for name, v := range set {
			body += fmt.Sprintf("  %s = %s\n", name, v)
		}
		return acctest.Config(f, base, fmt.Sprintf(`
resource "terraform_data" "value" {
  input = %s
}

resource "manageit_server" "a" {
  name  = "web"
  image = 10
  plan  = 1
%s
%s
}`, value, oneFirewall, body))
	}
	steps := []resource.TestStep{{Config: config("", "")}}
	for _, c := range [][2]string{{"region", "2"}, {"volume_type", `"nvme"`}, {"cycle", `"monthly"`}, {"primary_ipv4", "false"}, {"primary_ipv6", "true"}} {
		steps = append(steps, resource.TestStep{Config: config(c[0], c[1]), ExpectError: acctest.Error("The " + c[0] + " is not known yet")})
	}
	acctest.Run(t, steps...)
}
