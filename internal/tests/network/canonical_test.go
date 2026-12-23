package network_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/manageit-org/terraform-provider-manageit/internal/acctest"
	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

func TestCanonicalSubnetAddresses(t *testing.T) {
	f := fakeapi.New(t)
	subnet := func(body string) string {
		return acctest.Config(f, `
resource "manageit_subnet" "a" {
  network = "net1"
  name    = "a"
`+body+`
}`)
	}
	refused := func(body, canonical string) resource.TestStep {
		return resource.TestStep{Config: subnet(body), PlanOnly: true, ExpectError: acctest.Error("Write it as " + canonical)}
	}
	const cidr = "cidr = \"10.10.0.0/24\"\n"
	acctest.Run(t,
		refused(`cidr = "2001:DB8:0:0::/64"`, "2001:db8::/64"),
		refused(`cidr = "10.10.0.7/24"`, "10.10.0.0/24"),
		refused(cidr+`gateway_ip = "2001:DB8::1"`, "2001:db8::1"),
		refused(cidr+`dns_nameservers = ["2001:db8:0::53"]`, "2001:db8::53"),
		refused(cidr+`allocation_pools = [{ start = "2001:0db8::2", end = "2001:db8::9" }]`, "2001:db8::2"),
		refused(cidr+`allocation_pools = [{ start = "2001:db8::2", end = "2001:DB8::9" }]`, "2001:db8::9"),
		refused(cidr+`host_routes = [{ destination = "10.20.0.1/16", next_hop = "10.10.0.1" }]`, "10.20.0.0/16"),
		refused(cidr+`host_routes = [{ destination = "10.20.0.0/16", next_hop = "2001:DB8::1" }]`, "2001:db8::1"),
	)
}

// An answer spelled another way, as after an import, is not a change.
func TestSubnetAnswerSpelling(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, `
resource "manageit_network" "a" {
  name = "a"
}

resource "manageit_subnet" "a" {
  network          = manageit_network.a.id
  name             = "a"
  cidr             = "2001:db8::/64"
  gateway_ip       = "2001:db8::1"
  dns_nameservers  = ["2001:db8::53"]
  allocation_pools = [{ start = "2001:db8::2", end = "2001:db8::9" }]
  host_routes      = [{ destination = "2001:db8:1::/64", next_hop = "2001:db8::2" }]
}`)
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{
			PreConfig: func() {
				f.Edit("subnets", func(o fakeapi.Object) {
					o["cidr"], o["gateway_ip"] = "2001:DB8:0::/64", "2001:DB8::1"
					o["dns_nameservers"] = []any{"2001:DB8::53"}
					o["allocation_pools"] = []any{fakeapi.Object{"start": "2001:0db8::2", "end": "2001:DB8::9"}}
					o["host_routes"] = []any{fakeapi.Object{"destination": "2001:DB8:1::/64", "nexthop": "2001:DB8::2"}}
				})
			},
			Config:   config,
			PlanOnly: true,
		},
	)
}
