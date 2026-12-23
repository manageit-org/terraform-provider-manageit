package network_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/manageit-org/terraform-provider-manageit/internal/acctest"
	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

const (
	netConfig = `
resource "manageit_network" "a" {
  name = "private"
}
`
	subnetConfig = netConfig + `
resource "manageit_subnet" "a" {
  network = manageit_network.a.id
  name    = "nodes"
  cidr    = "10.10.0.0/24"
}
`
	routerConfig = subnetConfig + `
resource "manageit_router" "a" {
  name             = "edge"
  external_gateway = true
}
`
	firewallConfig = `
resource "manageit_firewall" "a" {
  name = "web"
}
`
)

func TestProject(t *testing.T) {
	acctest.Lifecycle{
		Address:    "manageit_project.a",
		Config:     `resource "manageit_project" "a" { name = "team" }`,
		Updated:    `resource "manageit_project" "a" { name = "team-2" }`,
		Update:     plancheck.ResourceActionUpdate,
		Import:     []string{"id"},
		Create:     "/projects",
		Collection: "",
	}.Check(t)
}

func TestSSHKey(t *testing.T) {
	acctest.Lifecycle{
		Address:    "manageit_ssh_key.a",
		Config:     "resource \"manageit_ssh_key\" \"a\" {\n name = \"laptop\"\n public_key = \"ssh-ed25519 AAAA one\\n\"\n}",
		Updated:    "resource \"manageit_ssh_key\" \"a\" {\n name = \"laptop\"\n public_key = \"ssh-ed25519 AAAA two\\n\"\n}",
		Update:     plancheck.ResourceActionReplace,
		Import:     []string{"project", "id"},
		Create:     "/keypairs",
		Collection: "keypairs",
		// The configured key ends in a newline, which the API does not keep.
		ImportIgnore: []string{"public_key"},
	}.Check(t)
}

func TestNetwork(t *testing.T) {
	acctest.Lifecycle{
		Address:    "manageit_network.a",
		Config:     netConfig,
		Updated:    `resource "manageit_network" "a" { name = "renamed" }`,
		Update:     plancheck.ResourceActionUpdate,
		Import:     []string{"project", "id"},
		Create:     "/networks",
		Collection: "networks",
		Drift:      func(o fakeapi.Object) { o["name"] = "dashboard" },
	}.Check(t)
}

func TestSubnet(t *testing.T) {
	acctest.Lifecycle{
		Address: "manageit_subnet.a",
		Base:    netConfig,
		Config: `
resource "manageit_subnet" "a" {
  network = manageit_network.a.id
  name    = "nodes"
  cidr    = "10.10.0.0/24"
}`,
		Updated: `
resource "manageit_subnet" "a" {
  network     = manageit_network.a.id
  name        = "nodes"
  cidr        = "10.10.0.0/24"
  host_routes = [
    { destination = "10.20.0.0/24", next_hop = "10.10.0.9" },
    { destination = "10.30.0.0/24", next_hop = "10.10.0.9" },
  ]
}`,
		Update:     plancheck.ResourceActionReplace,
		Import:     []string{"project", "network", "id"},
		Create:     "/subnets",
		Collection: "subnets",
	}.Check(t)
}

func TestRouter(t *testing.T) {
	acctest.Lifecycle{
		Address: "manageit_router.a",
		Config:  `resource "manageit_router" "a" { name = "edge" }`,
		Updated: `
resource "manageit_router" "a" {
  name             = "edge"
  external_gateway = true
  admin_state_up   = false
}`,
		Update:     plancheck.ResourceActionUpdate,
		Import:     []string{"project", "id"},
		Create:     "/routers",
		Collection: "routers",
		Drift:      func(o fakeapi.Object) { o["name"] = "dashboard" },
	}.Check(t)
}

func TestRouterSubnet(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, routerConfig, `
resource "manageit_router_subnet" "a" {
  router = manageit_router.a.id
  subnet = manageit_subnet.a.id
}`)
	address := "manageit_router_subnet.a"
	id := acctest.ImportID(address, "project", "router", "subnet")

	acctest.Run(t,
		resource.TestStep{Config: acctest.Config(f, routerConfig)},
		resource.TestStep{
			PreConfig:   func() { f.Fail("POST", "/subnets", 422, "The request was refused.") },
			Config:      config,
			ExpectError: acctest.Error("The request was refused"),
		},
		resource.TestStep{Config: config},
		resource.TestStep{Config: config, ResourceName: address, ImportState: true, ImportStateIdFunc: id, ImportStateVerify: true},
		resource.TestStep{
			PreConfig:        func() { f.Edit("subnets", func(o fakeapi.Object) { delete(o, "_router") }) },
			Config:           config,
			ConfigPlanChecks: acctest.Plans(address, plancheck.ResourceActionCreate),
		},
	)
}

func TestFirewall(t *testing.T) {
	acctest.Lifecycle{
		Address:    "manageit_firewall.a",
		Config:     firewallConfig,
		Updated:    "resource \"manageit_firewall\" \"a\" {\n name = \"web\"\n description = \"Web servers\"\n}",
		Update:     plancheck.ResourceActionUpdate,
		Import:     []string{"project", "id"},
		Create:     "/security-groups",
		Collection: "security-groups",
		Drift:      func(o fakeapi.Object) { o["name"] = "dashboard" },
	}.Check(t)
}

func TestFirewallRule(t *testing.T) {
	rule := func(body string) string {
		return "resource \"manageit_firewall_rule\" \"a\" {\n firewall = manageit_firewall.a.id\n direction = \"ingress\"\n" + body + "\n}"
	}
	// A bare address is stored as a range of one, and "any" as no protocol;
	// neither is a change.
	acctest.Lifecycle{
		Address:    "manageit_firewall_rule.a",
		Base:       firewallConfig,
		Config:     rule("protocol = \"tcp\"\n port_range_min = 22\n port_range_max = 22\n remote_ip_prefix = \"203.0.113.7/32\""),
		Updated:    rule("protocol = \"any\"\n remote_group = manageit_firewall.a.id"),
		Update:     plancheck.ResourceActionReplace,
		Import:     []string{"project", "firewall", "id"},
		Create:     "/rules",
		Collection: "rules",
	}.Check(t)
}

func TestFirewallRuleBareAddress(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, firewallConfig, `
resource "manageit_firewall_rule" "a" {
  firewall         = manageit_firewall.a.id
  direction        = "ingress"
  protocol         = "any"
  remote_ip_prefix = "203.0.113.7"
}`)
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{Config: config, PlanOnly: true},
	)
}

// Rules the platform stores in another spelling plan no change, also after an
// import.
func TestFirewallRuleSpellings(t *testing.T) {
	for name, c := range map[string]struct {
		body   string
		stored fakeapi.Object
	}{
		"icmp over ipv6": {
			"ethertype = \"IPv6\"\n protocol = \"icmpv6\"",
			fakeapi.Object{"ethertype": "IPv6", "protocol": "ipv6-icmp"},
		},
		"every port": {
			"protocol = \"tcp\"\n port_range_min = 1\n port_range_max = 65535",
			fakeapi.Object{"ethertype": "IPv4", "protocol": "tcp"},
		},
		"any protocol, bare address": {
			"protocol = \"any\"\n remote_ip_prefix = \"203.0.113.7\"",
			fakeapi.Object{"ethertype": "IPv4", "remote_ip_prefix": "203.0.113.7/32"},
		},
	} {
		rule := "resource \"manageit_firewall_rule\" \"a\" {\n firewall = manageit_firewall.a.id\n direction = \"ingress\"\n " + c.body + "\n}"
		at := "manageit_firewall_rule.a"

		t.Run("create "+name, func(t *testing.T) {
			created := fakeapi.New(t)
			config := acctest.Config(created, firewallConfig, rule)
			acctest.Run(t,
				resource.TestStep{Config: config},
				resource.TestStep{Config: config, PlanOnly: true},
			)
		})

		// One made in the dashboard is imported; applying records the spelling
		// without replacing it.
		t.Run("import "+name, func(t *testing.T) {
			f := fakeapi.New(t)
			config := acctest.Config(f, firewallConfig, rule)
			var id string
			acctest.Run(t,
				resource.TestStep{Config: acctest.Config(f, firewallConfig)},
				resource.TestStep{
					PreConfig: func() {
						group, _ := f.All("security-groups")[0]["id"].(string)
						c.stored["_group"], c.stored["direction"] = group, "ingress"
						id = "prj1/" + group + "/" + f.Add("rules", c.stored)
					},
					Config: config, ResourceName: at, ImportState: true, ImportStatePersist: true,
					ImportStateIdFunc: func(*terraform.State) (string, error) { return id, nil },
				},
				resource.TestStep{Config: config},
				resource.TestStep{Config: config, PlanOnly: true},
			)
			if n := f.Count("POST", "/rules"); n != 0 {
				t.Errorf("%d rules created", n)
			}
		})
	}
}

func TestPlacementGroup(t *testing.T) {
	acctest.Lifecycle{
		Address:    "manageit_placement_group.a",
		Config:     `resource "manageit_placement_group" "a" { name = "control" }`,
		Updated:    `resource "manageit_placement_group" "a" { name = "control-plane" }`,
		Update:     plancheck.ResourceActionUpdate,
		Import:     []string{"project", "id"},
		Create:     "/placement-groups",
		Collection: "placement-groups",
		Drift:      func(o fakeapi.Object) { o["name"] = "dashboard" },
	}.Check(t)
}

func TestNetworkDeleteWaitsWhileInUse(t *testing.T) {
	f := fakeapi.New(t)
	acctest.Run(t,
		resource.TestStep{Config: acctest.Config(f, netConfig)},
		resource.TestStep{
			PreConfig: func() {
				for range 3 {
					f.Fail("DELETE", "/networks/", 409, "The network is in use.")
				}
			},
			Config: acctest.Config(f),
		},
	)
	if len(f.All("networks")) != 0 {
		t.Fatal("the network was not deleted")
	}
}

// A wrong token, address or project must fail, never empty the state.
func TestUnreachableProjectKeepsState(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, subnetConfig)
	fail := func(status int) func() {
		return func() {
			f.Fail("GET", "/networks/", 404, "Resource not found.")
			f.Fail("GET", "/projects/prj1", status, "Refused.")
		}
	}

	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{PreConfig: fail(404), Config: config, PlanOnly: true, ExpectError: acctest.Error("Nothing was removed from state")},
		resource.TestStep{PreConfig: fail(403), Config: config, PlanOnly: true, ExpectError: acctest.Error("Nothing was removed from state")},
		// The state still has both.
		resource.TestStep{Config: config, PlanOnly: true},
	)
}

// Deleting a project waits for what is still being torn down.
func TestProjectDeleteWaitsForTeardown(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, `resource "manageit_project" "a" { name = "team" }`)
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{
			PreConfig: func() {
				for range 4 {
					f.Fail("DELETE", "/projects/", 409, "The project is not empty.")
				}
			},
			Config: acctest.Config(f),
		},
	)
}

func TestProjectDeleteGivesUp(t *testing.T) {
	f := fakeapi.New(t)
	project := "resource \"manageit_project\" \"a\" {\n name = \"team\"\n timeouts { delete = \"%s\" }\n}"
	acctest.Run(t,
		resource.TestStep{Config: acctest.Config(f, fmt.Sprintf(project, "200ms"))},
		resource.TestStep{
			PreConfig: func() {
				for range 500 {
					f.Fail("DELETE", "/projects/", 409, "The project is not empty.")
				}
			},
			Config:      acctest.Config(f),
			ExpectError: acctest.Error("The project is not empty"),
		},
		// Once it is empty the next destroy works.
		resource.TestStep{PreConfig: f.ClearFailures, Config: acctest.Config(f)},
	)
}

func TestImportRefusesBadID(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, netConfig)
	for _, c := range []struct{ id, want string }{
		{"abc", "Expected project_id/id"},
		{"prj1/../x", "Expected project_id/id"},
		{"prj1/a?b", "is not an ID"},
	} {
		t.Run(c.id, func(t *testing.T) {
			acctest.Run(t, resource.TestStep{
				Config: config, ResourceName: "manageit_network.a", ImportState: true,
				ImportStateId: c.id, ExpectError: acctest.Error(c.want),
			})
		})
	}
}

func TestDataSources(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, netConfig, `
data "manageit_regions" "all" {}
data "manageit_region" "tehran" { name = "Tehran" }
data "manageit_plans" "all" { region = data.manageit_region.tehran.id }
data "manageit_plan" "small" {
  region = data.manageit_region.tehran.id
  name   = "cloud-s"
}
data "manageit_image" "ubuntu" {
  os_family = "debian"
  version   = "12"
}
data "manageit_images" "ubuntu" { os_family = "ubuntu" }
data "manageit_load_balancer_plans" "all" {}
data "manageit_load_balancer_plan" "small" { name = "lb-s" }
data "manageit_project" "a" { id = "prj1" }
data "manageit_network" "a" {
  name       = manageit_network.a.name
  depends_on = [manageit_network.a]
}
`)
	acctest.Run(t,
		resource.TestStep{Config: config, Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr("data.manageit_regions.all", "regions.#", "2"),
			resource.TestCheckResourceAttr("data.manageit_region.tehran", "id", "1"),
			resource.TestCheckResourceAttr("data.manageit_plans.all", "plans.#", "3"),
			resource.TestCheckResourceAttr("data.manageit_plan.small", "id", "1"),
			resource.TestCheckResourceAttr("data.manageit_image.ubuntu", "id", "12"),
			resource.TestCheckResourceAttr("data.manageit_images.ubuntu", "images.#", "2"),
			resource.TestCheckResourceAttr("data.manageit_load_balancer_plan.small", "id", "1"),
			resource.TestCheckResourceAttr("data.manageit_project.a", "name", "default"),
			resource.TestCheckResourceAttrPair("data.manageit_network.a", "id", "manageit_network.a", "id"),
		)},
		resource.TestStep{
			Config:      acctest.Config(f, `data "manageit_image" "any" { os_family = "ubuntu" }`),
			ExpectError: acctest.Error("Not exactly one match"),
		},
	)
}
