package loadbalancer_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/manageit-org/terraform-provider-manageit/internal/acctest"
	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

// A load balancer that stays busy is deleted when it is done, however many
// times it refused.
func TestLoadBalancerDeleteOutlastsRefusals(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, `resource "manageit_load_balancer" "a" { name = "a" }`)
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{
			PreConfig: func() {
				for range 70 {
					f.Fail("DELETE", "/load-balancers/", 409, "The load balancer is busy.")
				}
			},
			Config: acctest.Config(f),
		},
	)
}
