package compute_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/manageit-org/terraform-provider-manageit/internal/acctest"
	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

func volume(name string, size int, extra string) string {
	return fmt.Sprintf("resource \"manageit_volume\" \"a\" {\n  name = %q\n  size = %d\n%s\n}\n", name, size, extra)
}

func TestVolumeLifecycle(t *testing.T) {
	acctest.Lifecycle{
		Address:    "manageit_volume.a",
		Config:     volume("data", 10, ""),
		Updated:    volume("data-1", 20, ""),
		Update:     plancheck.ResourceActionUpdate,
		Import:     []string{"project", "id"},
		Create:     "/volumes",
		Collection: "volumes",
		Drift:      func(o fakeapi.Object) { o["name"] = "dashboard" },
	}.Check(t)
}

func TestVolumeNeverShrinksOrLosesData(t *testing.T) {
	f := fakeapi.New(t)
	protected := "  deletion_protection = true"
	acctest.Run(t,
		resource.TestStep{Config: acctest.Config(f, volume("data", 20, protected))},
		resource.TestStep{
			Config:      acctest.Config(f, volume("data", 10, protected)),
			ExpectError: acctest.Error("A disk cannot shrink"),
		},
		resource.TestStep{
			Config:      acctest.Config(f, volume("data", 20, protected+"\n  volume_type = \"nvme\"")),
			ExpectError: acctest.Error("Deletion protection is on"),
		},
		resource.TestStep{Config: acctest.Config(f), ExpectError: acctest.Error("Deletion protection is on")},
		// Protection is turned off first, then the disk may go.
		resource.TestStep{Config: acctest.Config(f, volume("data", 20, ""))},
		resource.TestStep{
			Config:           acctest.Config(f, volume("data", 20, "  volume_type = \"nvme\"")),
			ConfigPlanChecks: acctest.Plans("manageit_volume.a", plancheck.ResourceActionDestroyBeforeCreate),
		},
	)
}

func TestVolumeAttachment(t *testing.T) {
	f := fakeapi.New(t)
	setup := acctest.Config(f, base, server("web", 10, 1, oneFirewall), volume("data", 10, ""))
	config := setup + `
resource "manageit_volume_attachment" "a" {
  volume = manageit_volume.a.id
  server = manageit_server.a.id
}
`
	at := "manageit_volume_attachment.a"
	acctest.Run(t,
		resource.TestStep{Config: setup},
		resource.TestStep{
			PreConfig:   func() { f.Fail("POST", "/attach", 422, "The request was refused.") },
			Config:      config,
			ExpectError: acctest.Error("The request was refused"),
		},
		resource.TestStep{Config: config},
		resource.TestStep{Config: config, ResourceName: at, ImportState: true, ImportStateIdFunc: acctest.ImportID(at, "project", "volume"), ImportStateVerify: true},
		resource.TestStep{Config: config, ResourceName: at, ImportState: true, ImportStateKind: resource.ImportBlockWithID, ImportStateIdFunc: acctest.ImportID(at, "project", "volume")},
		resource.TestStep{
			PreConfig: func() {
				f.Edit("volumes", func(o fakeapi.Object) {
					delete(o, "_server")
					o["server"], o["status"] = nil, "available"
				})
			},
			Config:           config,
			ConfigPlanChecks: acctest.Plans(at, plancheck.ResourceActionCreate),
		},
		resource.TestStep{Config: setup},
	)
}

// The disk was taken but the answer was lost: the attachment must end up in the
// state, or every later apply would conflict with it.
func TestVolumeAttachmentWithALostAnswer(t *testing.T) {
	f := fakeapi.New(t)
	setup := acctest.Config(f, base, server("web", 10, 1, oneFirewall), volume("data", 10, ""))
	config := setup + `
resource "manageit_volume_attachment" "a" {
  volume = manageit_volume.a.id
  server = manageit_server.a.id
}
`
	acctest.Run(t,
		resource.TestStep{Config: setup},
		resource.TestStep{
			PreConfig: func() { f.Drop("POST", "/attach") },
			Config:    config,
			Check:     resource.TestCheckResourceAttrPair("manageit_volume_attachment.a", "server", "manageit_server.a", "id"),
		},
		resource.TestStep{Config: config, PlanOnly: true},
		resource.TestStep{Config: setup},
	)
}

// Terraform works on ten resources at once, but the platform attaches the disks
// of a server one by one.
func TestVolumeAttachmentsTakeTurns(t *testing.T) {
	f := fakeapi.New(t)
	most := 0
	f.Hook = func(string, string) {
		volumes, n := f.All("volumes"), 0
		f.Lock()
		defer f.Unlock()
		for _, v := range volumes {
			if v["status"] == "attaching" {
				n++
			}
		}
		most = max(most, n)
	}
	acctest.Run(t, resource.TestStep{Config: acctest.Config(f, base, server("web", 10, 1, oneFirewall)) + `
resource "manageit_volume" "many" {
  count = 9
  name  = "data-${count.index}"
  size  = 1
}

resource "manageit_volume_attachment" "many" {
  count  = 9
  volume = manageit_volume.many[count.index].id
  server = manageit_server.a.id
}
`})
	if most == 0 || most > 3 {
		t.Errorf("%d disks were attaching at once, want 1 to 3", most)
	}
}

func TestFloatingIPLifecycle(t *testing.T) {
	config := `resource "manageit_floating_ip" "a" { description = "web" }`
	acctest.Lifecycle{
		Address:    "manageit_floating_ip.a",
		Config:     config,
		Updated:    "resource \"manageit_floating_ip\" \"a\" {\n description = \"web\"\n deletion_protection = false\n}",
		Update:     plancheck.ResourceActionUpdate,
		Import:     []string{"project", "id"},
		Create:     "/floating-ips",
		Collection: "floating-ips",
	}.Check(t)
}

func TestFloatingIPKeepsItsAddress(t *testing.T) {
	f := fakeapi.New(t)
	acctest.Run(t,
		resource.TestStep{Config: acctest.Config(f, `resource "manageit_floating_ip" "a" { description = "web" }`)},
		resource.TestStep{
			Config:      acctest.Config(f, `resource "manageit_floating_ip" "a" { description = "api" }`),
			ExpectError: acctest.Error("The description cannot be changed"),
		},
	)
}

const routed = base + `
resource "manageit_router" "a" {
  name             = "edge"
  external_gateway = true
}

resource "manageit_router_subnet" "a" {
  router = manageit_router.a.id
  subnet = manageit_subnet.a.id
}

resource "manageit_server" "a" {
  name      = "web"
  region    = 1
  image     = 10
  plan      = 1
  firewalls = [manageit_firewall.a.id]
  networks  = [manageit_subnet.a.network]
}

resource "manageit_floating_ip" "a" {}
`

const association = `
resource "manageit_floating_ip_association" "a" {
  floating_ip = manageit_floating_ip.a.id
  server      = manageit_server.a.id
  network     = manageit_network.a.id
  depends_on  = [manageit_router_subnet.a]
}
`

func TestFloatingIPAssociation(t *testing.T) {
	f := fakeapi.New(t)
	setup := acctest.Config(f, routed)
	config := setup + association
	at := "manageit_floating_ip_association.a"
	id := acctest.ImportID(at, "project", "floating_ip", "server")
	acctest.Run(t,
		resource.TestStep{Config: setup},
		resource.TestStep{
			PreConfig:   func() { f.Fail("POST", "/floating-ips", 422, "The request was refused.") },
			Config:      config,
			ExpectError: acctest.Error("The request was refused"),
		},
		resource.TestStep{
			PreConfig: func() {
				f.Fail("POST", "/floating-ips", 429, "Too many requests.")
				f.Fail("POST", "/floating-ips", 409, "The server is busy.")
			},
			Config: config,
		},
		resource.TestStep{Config: config, PlanOnly: true},
		resource.TestStep{Config: config, ResourceName: at, ImportState: true, ImportStateIdFunc: id, ImportStateVerify: true},
		resource.TestStep{Config: config, ResourceName: at, ImportState: true, ImportStateKind: resource.ImportBlockWithID, ImportStateIdFunc: id},
		resource.TestStep{
			PreConfig: func() {
				f.Edit("floating-ips", func(o fakeapi.Object) {
					delete(o, "_server")
					o["server"], o["status"], o["fixed_ip_address"] = nil, "DOWN", nil
				})
			},
			Config:           config,
			ConfigPlanChecks: acctest.Plans(at, plancheck.ResourceActionCreate),
		},
		// Moved elsewhere in the dashboard: it is neither taken back nor cut off.
		resource.TestStep{
			PreConfig: func() {
				f.Edit("floating-ips", func(o fakeapi.Object) {
					o["_server"], o["server"] = "other", fakeapi.Object{"id": "other", "name": "other"}
				})
			},
			Config:      config,
			ExpectError: acctest.Error("The address"),
		},
		resource.TestStep{Config: setup},
	)
	if f.Count("POST", "/disassociate") != 0 {
		t.Fatal("an address on another server was detached")
	}
	if f.Count("POST", "/associate") != 0 {
		t.Fatal("the moving endpoint was used")
	}
}

// A server with a public address of its own takes no second one this way.
func TestFloatingIPAssociationNeedsPrivateNetwork(t *testing.T) {
	f := fakeapi.New(t)
	setup := acctest.Config(f, base, server("web", 10, 1, oneFirewall), `resource "manageit_floating_ip" "a" {}`)
	acctest.Run(t,
		resource.TestStep{Config: setup},
		resource.TestStep{
			Config: setup + `
resource "manageit_floating_ip_association" "a" {
  floating_ip = manageit_floating_ip.a.id
  server      = manageit_server.a.id
  network     = manageit_network.a.id
}`,
			ExpectError: acctest.Error("the server is not on network"),
		},
	)
}
