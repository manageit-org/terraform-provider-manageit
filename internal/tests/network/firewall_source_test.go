package network_test

import (
	"errors"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/manageit-org/terraform-provider-manageit/internal/acctest"
	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

func TestFirewallRuleSourceFirewall(t *testing.T) {
	f := fakeapi.New(t)
	rule := func(source string) string {
		return acctest.Config(f, firewallConfig, `
resource "manageit_firewall" "b" {
  name = "other"
}

resource "manageit_firewall_rule" "a" {
  firewall  = manageit_firewall.a.id
  direction = "ingress"
`+source+`
}`)
	}
	const at = "manageit_firewall_rule.a"
	// The one rule there is has the source firewall of this name, or none.
	from := func(name string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			rules := f.All("rules")
			if len(rules) != 1 {
				return errors.New("there is not one rule")
			}
			got, _ := rules[0]["remote_group"].(fakeapi.Object)
			want := ""
			for _, group := range f.All("security-groups") {
				if group["name"] == name {
					want, _ = group["id"].(string)
				}
			}
			if id, _ := got["id"].(string); id != want {
				return errors.New("the rule's source firewall is " + id + ", not " + want)
			}
			return nil
		}
	}
	acctest.Run(t,
		resource.TestStep{Config: rule("remote_group = manageit_firewall.a.id"), Check: from("web")},
		resource.TestStep{
			Config:           rule("remote_group = manageit_firewall.b.id"),
			ConfigPlanChecks: acctest.Plans(at, plancheck.ResourceActionDestroyBeforeCreate),
			Check:            from("other"),
		},
		resource.TestStep{
			Config:           rule(""),
			ConfigPlanChecks: acctest.Plans(at, plancheck.ResourceActionDestroyBeforeCreate),
			Check:            from(""),
		},
	)
}

func TestFirewallRuleSourceNotReported(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, firewallConfig, `
resource "manageit_firewall_rule" "a" {
  firewall     = manageit_firewall.a.id
  direction    = "ingress"
  remote_group = manageit_firewall.a.id
}`)
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{
			PreConfig: func() { f.Edit("rules", func(o fakeapi.Object) { delete(o, "remote_group") }) },
			Config:    config,
			PlanOnly:  true,
		},
	)
}

