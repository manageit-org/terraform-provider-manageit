package compute_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/manageit-org/terraform-provider-manageit/internal/acctest"
	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

const base = `
resource "manageit_firewall" "a" {
  name = "web"
}

resource "manageit_firewall" "b" {
  name = "admin"
}

resource "manageit_network" "a" {
  name = "private"
}

resource "manageit_subnet" "a" {
  network = manageit_network.a.id
  name    = "nodes"
  cidr    = "10.10.0.0/24"
}

resource "manageit_ssh_key" "a" {
  name       = "laptop"
  public_key = "ssh-ed25519 AAAA one"
}
`

const address = "manageit_server.a"

// server declares a server; extra lines override nothing, so callers leave out
// what they set.
func server(name string, image, plan int, extra string) string {
	return fmt.Sprintf(`
resource "manageit_server" "a" {
  name         = %q
  region       = 1
  image        = %d
  plan         = %d
  primary_ipv4 = true
%s
}
`, name, image, plan, extra)
}

const oneFirewall = "  firewalls = [manageit_firewall.a.id]"

func simple(f *fakeapi.Fake) string {
	return acctest.Config(f, base, server("web", 10, 1, oneFirewall))
}

func TestServerLifecycle(t *testing.T) {
	acctest.Lifecycle{
		Address:    address,
		Base:       base,
		Config:     server("web", 10, 1, oneFirewall),
		Updated:    server("web-1", 10, 1, oneFirewall),
		Update:     plancheck.ResourceActionUpdate,
		Import:     []string{"project", "id"},
		Create:     "/servers",
		Collection: "servers",
		Drift:      func(o fakeapi.Object) { o["name"] = "dashboard" },
	}.Check(t)
}

func TestServerStateHasAddressesAndNoPassword(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, base, server("web", 10, 1, oneFirewall+`
  networks         = [manageit_subnet.a.network]
  primary_ipv6     = true
  keypair          = manageit_ssh_key.a.id
  volume_type      = "nvme"
  startup_script   = "#!/bin/sh\necho hello\n"`))
	acctest.Run(t,
		resource.TestStep{Config: config, Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttrSet(address, "public_ipv4"),
			resource.TestCheckResourceAttrSet(address, "public_ipv6"),
			resource.TestCheckResourceAttr(address, "private_ips.%", "1"),
			resource.TestCheckResourceAttr(address, "username", "root"),
			resource.TestCheckResourceAttrSet(address, "system_uuid"),
			resource.TestCheckNoResourceAttr(address, "password"),
			resource.TestCheckNoResourceAttr(address, "status"),
		)},
		resource.TestStep{Config: config, PlanOnly: true},
	)
}

// A server whose creation failed stays in the state, tainted.
func TestServerFailedProvisioningIsTainted(t *testing.T) {
	f := fakeapi.New(t)
	config := simple(f)
	acctest.Run(t,
		resource.TestStep{Config: acctest.Config(f, base)},
		resource.TestStep{
			PreConfig:   func() { f.Lock(); f.ServerFault = "No valid host was found."; f.Unlock() },
			Config:      config,
			ExpectError: acctest.Error("No valid host was found"),
		},
		resource.TestStep{Config: config, ConfigPlanChecks: acctest.Plans(address, plancheck.ResourceActionDestroyBeforeCreate)},
	)
	if n := len(f.All("servers")); n != 0 {
		t.Fatalf("%d servers left", n)
	}
}

func TestServerWithoutPublicIPIsTainted(t *testing.T) {
	f := fakeapi.New(t)
	// Protection must not stop the replacement of a failed server.
	config := acctest.Config(f, base, server("web", 10, 1, oneFirewall+"\n  deletion_protection = true"))
	acctest.Run(t,
		resource.TestStep{Config: acctest.Config(f, base)},
		resource.TestStep{
			PreConfig:   func() { f.Lock(); f.NoPublicIP = true; f.Unlock() },
			Config:      config,
			ExpectError: acctest.Error("The server has no public IP"),
		},
		resource.TestStep{Config: config, ConfigPlanChecks: acctest.Plans(address, plancheck.ResourceActionDestroyBeforeCreate)},
		resource.TestStep{Config: acctest.Config(f, base, server("web", 10, 1, oneFirewall+"\n  deletion_protection = false"))},
	)
}

func TestServerNeedsCredit(t *testing.T) {
	f := fakeapi.New(t)
	acctest.Run(t,
		resource.TestStep{Config: acctest.Config(f, base)},
		resource.TestStep{
			PreConfig:   func() { f.Fail("POST", "/servers", 402, "Insufficient balance.") },
			Config:      simple(f),
			ExpectError: acctest.Error("The account needs credit"),
		},
	)
}

func TestServerInPlaceChanges(t *testing.T) {
	f := fakeapi.New(t)
	f.StaleReads = 2
	both := `  firewalls = [manageit_firewall.b.id]
  networks  = [manageit_subnet.a.network]`
	acctest.Run(t,
		resource.TestStep{Config: simple(f)},
		resource.TestStep{
			Config:           acctest.Config(f, base, server("web", 10, 2, both)),
			ConfigPlanChecks: acctest.Plans(address, plancheck.ResourceActionUpdate),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(address, "plan", "2"),
				resource.TestCheckResourceAttr(address, "firewalls.#", "1"),
				resource.TestCheckResourceAttr(address, "private_ips.%", "1"),
			),
		},
		resource.TestStep{Config: acctest.Config(f, base, server("web", 10, 2, both)), PlanOnly: true},
		resource.TestStep{
			Config: acctest.Config(f, base, server("web", 10, 2, oneFirewall)),
			Check:  resource.TestCheckResourceAttr(address, "private_ips.%", "0"),
		},
		// Smaller plans are refused when planning.
		resource.TestStep{
			Config:      acctest.Config(f, base, server("web", 10, 1, oneFirewall)),
			PlanOnly:    true,
			ExpectError: acctest.Error("Only upgrades are possible"),
		},
	)
	if f.Count("POST", "/resize") != 1 {
		t.Fatal("expected one resize")
	}
}

// An update that fails halfway records what did change.
func TestServerPartialUpdate(t *testing.T) {
	f := fakeapi.New(t)
	changed := acctest.Config(f, base, server("renamed", 10, 1, "  firewalls = [manageit_firewall.b.id]"))
	acctest.Run(t,
		resource.TestStep{Config: simple(f)},
		resource.TestStep{
			PreConfig:   func() { f.Fail("POST", "/security-groups", 422, "The request was refused.") },
			Config:      changed,
			ExpectError: acctest.Error("The request was refused"),
		},
		resource.TestStep{Config: changed, Check: resource.TestCheckResourceAttr(address, "name", "renamed")},
		resource.TestStep{Config: changed, PlanOnly: true},
	)
}

func TestServerImageChanges(t *testing.T) {
	f := fakeapi.New(t)
	config := func(image int) string { return acctest.Config(f, base, server("web", image, 1, oneFirewall)) }
	acctest.Run(t,
		resource.TestStep{Config: config(10)},
		// The same system under a new catalog ID is only recorded.
		resource.TestStep{
			PreConfig:        func() { f.Lock(); f.SwapImage = true; f.Unlock() },
			Config:           config(13),
			ConfigPlanChecks: acctest.Plans(address, plancheck.ResourceActionUpdate),
		},
		resource.TestStep{Config: config(13), PlanOnly: true},
		// Rebuilt in the dashboard: nothing is destroyed, and recording the
		// new image leaves the server as it is.
		resource.TestStep{
			PreConfig: func() { f.Edit("servers", func(o fakeapi.Object) { o["_image"] = 12 }) },
			Config:    config(13),
			PlanOnly:  true,
		},
		resource.TestStep{Config: config(12), ConfigPlanChecks: acctest.Plans(address, plancheck.ResourceActionUpdate)},
		// Another system replaces the server.
		resource.TestStep{Config: config(11), ConfigPlanChecks: acctest.Plans(address, plancheck.ResourceActionDestroyBeforeCreate)},
	)
	if f.Count("POST", "/rebuild") != 0 {
		t.Fatal("rebuild was called")
	}
}

func TestServerKeyAndScriptNeverReplace(t *testing.T) {
	f := fakeapi.New(t)
	config := func(extra string) string {
		return acctest.Config(f, base, server("web", 10, 1, oneFirewall+"\n"+extra))
	}
	acctest.Run(t,
		resource.TestStep{Config: config("  keypair = manageit_ssh_key.a.id")},
		resource.TestStep{
			PreConfig: func() { f.Delete("keypairs") },
			Config:    config("  keypair = manageit_ssh_key.a.id"),
			// The key is created again; the server only records it.
			ConfigPlanChecks: acctest.Plans(address, plancheck.ResourceActionUpdate),
		},
		resource.TestStep{Config: config(""), PlanOnly: true},
		resource.TestStep{Config: config(`  startup_script = "#!/bin/sh\necho two"`), ConfigPlanChecks: acctest.Plans(address, plancheck.ResourceActionUpdate)},
	)
	if f.Count("POST", "/servers") != 1 {
		t.Fatal("the server was recreated")
	}
}

func TestServerWriteOnlyScript(t *testing.T) {
	f := fakeapi.New(t)
	config := func(script string) string {
		return acctest.Config(f, base, server("web", 10, 1, oneFirewall+"\n  startup_script_wo = \"#!/bin/sh\\n"+script+"\""))
	}
	acctest.Run(t,
		resource.TestStep{Config: config("token=one"), Check: resource.TestCheckNoResourceAttr(address, "startup_script_wo")},
		resource.TestStep{Config: config("token=two"), PlanOnly: true},
		resource.TestStep{Config: config("token=two"), Check: func(_ *terraformState) error {
			if got := f.All("servers")[0]["_startup"]; got != "#!/bin/sh\ntoken=one" {
				return fmt.Errorf("sent script %q", got)
			}
			return nil
		}},
	)
}

// What the platform reports differently later must not plan a replacement.
func TestServerDriftNeverReplaces(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, base, server("web", 10, 1, oneFirewall+"\n  primary_ipv6 = true"))
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{
			PreConfig: func() {
				f.Edit("servers", func(o fakeapi.Object) {
					o["primary_ipv6"], o["volume_type"], o["billing_cycle"] = false, nil, nil
				})
			},
			Config:   config,
			PlanOnly: true,
		},
	)
}

func TestServerPlacementAndReplacement(t *testing.T) {
	f := fakeapi.New(t)
	groups := base + `
resource "manageit_placement_group" "a" {
  name   = "control"
  policy = "strict_spread"
}
`
	config := func(extra string) string {
		return acctest.Config(f, groups, server("web", 10, 1, oneFirewall+"\n"+extra))
	}
	acctest.Run(t,
		resource.TestStep{Config: config("  placement_group = manageit_placement_group.a.id")},
		resource.TestStep{Config: config("  placement_group = manageit_placement_group.a.id"), PlanOnly: true},
		resource.TestStep{
			Config:           config("  placement_group = manageit_placement_group.a.id\n  cycle = \"monthly\""),
			ConfigPlanChecks: acctest.Plans(address, plancheck.ResourceActionDestroyBeforeCreate),
		},
	)
}

func TestServerDeletionProtection(t *testing.T) {
	f := fakeapi.New(t)
	config := func(image int, protected bool) string {
		return acctest.Config(f, base, server("web", image, 1, oneFirewall+fmt.Sprintf("\n  deletion_protection = %t", protected)))
	}
	acctest.Run(t,
		resource.TestStep{Config: config(10, true)},
		resource.TestStep{Config: acctest.Config(f, base), ExpectError: acctest.Error("Deletion protection is on")},
		resource.TestStep{Config: config(12, true), ExpectError: acctest.Error("Deletion protection is on")},
		resource.TestStep{Config: config(10, false)},
	)
}

func TestServerNeedsANetwork(t *testing.T) {
	f := fakeapi.New(t)
	acctest.Run(t, resource.TestStep{
		Config: acctest.Config(f, base, `
resource "manageit_server" "a" {
  name      = "web"
  region    = 1
  image     = 10
  plan      = 1
  firewalls = [manageit_firewall.a.id]
}`),
		ExpectError: acctest.Error("The server has no network"),
	})
}

func TestServerDataSource(t *testing.T) {
	f := fakeapi.New(t)
	config := simple(f)
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{Config: config + `
data "manageit_server" "by_name" {
  name = "web"
}
data "manageit_server" "by_uuid" {
  system_uuid = upper(manageit_server.a.system_uuid)
}
data "manageit_ssh_key" "a" {
  name = "laptop"
}
`, Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttrPair("data.manageit_server.by_name", "id", address, "id"),
			resource.TestCheckResourceAttrPair("data.manageit_server.by_uuid", "id", address, "id"),
			resource.TestCheckResourceAttrPair("data.manageit_server.by_name", "public_ipv4", address, "public_ipv4"),
			resource.TestCheckResourceAttrPair("data.manageit_ssh_key.a", "id", "manageit_ssh_key.a", "id"),
		)},
	)
}
