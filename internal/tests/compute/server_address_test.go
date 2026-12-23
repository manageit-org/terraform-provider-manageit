package compute_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/manageit-org/terraform-provider-manageit/internal/acctest"
	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

func attachOutside(f *fakeapi.Fake, description, fixed string) {
	server, ips := f.All("servers")[0], f.All("floating-ips")
	f.Lock()
	defer f.Unlock()
	for _, ip := range ips {
		if ip["description"] == description {
			ip["_server"], ip["status"], ip["fixed_ip_address"] = server["id"], "ACTIVE", fixed
			ip["server"] = fakeapi.Object{"id": server["id"], "name": server["name"]}
		}
	}
}

func addresses(f *fakeapi.Fake, built int, reserved ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		var kept, own []string
		for _, ip := range f.All("floating-ips") {
			description, _ := ip["description"].(string)
			switch {
			case description == "":
				own = append(own, fmt.Sprint(ip["id"]))
			case ip["server"] != nil:
				return errors.New(description + " is still on a server")
			default:
				kept = append(kept, description)
			}
		}
		if len(own) != built || strings.Join(kept, " ") != strings.Join(reserved, " ") {
			return fmt.Errorf("built addresses %v (want %d), reserved %v (want %v)", own, built, kept, reserved)
		}
		return nil
	}
}

const reserved = `
resource "manageit_floating_ip" "a" {
  description = "reserved"
}
`

func TestReplacedServerKeepsReservedAddress(t *testing.T) {
	f := fakeapi.New(t)
	config := func(region int) string {
		return acctest.Config(f, base, reserved, strings.Replace(server("web", 10, 1, oneFirewall), "region       = 1", fmt.Sprintf("region = %d", region), 1))
	}
	acctest.Run(t,
		resource.TestStep{Config: config(1)},
		resource.TestStep{
			PreConfig:        func() { attachOutside(f, "reserved", "10.99.0.77") },
			Config:           config(2),
			ConfigPlanChecks: acctest.Plans(address, plancheck.ResourceActionDestroyBeforeCreate),
			// The old server's own address is released, the new one has one.
			Check: addresses(f, 1, "reserved"),
		},
		// And it is released when nothing else is on the server.
		resource.TestStep{Config: acctest.Config(f, base, reserved), Check: addresses(f, 0, "reserved")},
	)
}

func TestDestroyedServerKeepsReservedMainAddress(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, base, reserved, server("web", 10, 1, oneFirewall))
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{
			PreConfig: func() {
				f.Lock()
				defer f.Unlock()
				for _, ip := range f.Items("floating-ips") {
					if ip["description"] == nil {
						delete(ip, "_server")
						ip["fixed_ip_address"] = nil
					}
				}
			},
			Config: config,
		},
		resource.TestStep{
			PreConfig: func() { attachOutside(f, "reserved", "10.0.0.5") },
			Config:    acctest.Config(f, base, reserved),
			// The detached one stays too: it was taken off the server.
			Check: addresses(f, 1, "reserved"),
		},
	)
}

func TestServerKeptWhileAddressCannotBeDetached(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, base, reserved, server("web", 10, 1, oneFirewall))
	without := acctest.Config(f, base, reserved)
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{
			PreConfig: func() {
				attachOutside(f, "reserved", "10.99.0.77")
				f.Fail("POST", "/disassociate", 500, "No.")
			},
			Config:      without,
			ExpectError: acctest.Error("The server was not deleted"),
		},
		resource.TestStep{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
		resource.TestStep{Config: without, Check: func(s *terraform.State) error {
			if len(f.All("servers")) != 0 {
				return errors.New("the server was not deleted on the second try")
			}
			return addresses(f, 0, "reserved")(s)
		}},
	)
}
