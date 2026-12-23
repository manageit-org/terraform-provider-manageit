package loadbalancer_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/manageit-org/terraform-provider-manageit/internal/acctest"
	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

const (
	lb = `
resource "manageit_load_balancer" "a" {
  name = "api"
}
`
	pool = lb + `
resource "manageit_load_balancer_pool" "a" {
  load_balancer = manageit_load_balancer.a.id
  protocol      = "TCP"
  algorithm     = "ROUND_ROBIN"
}
`
)

func TestLoadBalancer(t *testing.T) {
	acctest.Lifecycle{
		Address: "manageit_load_balancer.a",
		Config:  lb,
		Updated: `
resource "manageit_load_balancer" "a" {
  name           = "api-1"
  admin_state_up = false
}`,
		Update:     plancheck.ResourceActionUpdate,
		Import:     []string{"project", "id"},
		Create:     "/load-balancers",
		Collection: "load-balancers",
		Drift:      func(o fakeapi.Object) { o["name"] = "dashboard" },
	}.Check(t)
}

func TestLoadBalancerAddresses(t *testing.T) {
	f := fakeapi.New(t)
	config := func(extra string) string {
		return acctest.Config(f, `
resource "manageit_load_balancer" "a" {
  name = "api"
  `+extra+`
}`)
	}
	at := "manageit_load_balancer.a"
	public := "public_ipv4 = true\n subnet = \"sub1\"\n flavor = 1"
	acctest.Run(t,
		resource.TestStep{Config: config(public), Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(at, "public_ip_address", "203.0.113.77"),
			resource.TestCheckResourceAttr(at, "vip_address", "10.10.0.100"),
		)},
		resource.TestStep{Config: config(public), PlanOnly: true},
		// The subnet is read back on import.
		resource.TestStep{
			Config: config(public), ResourceName: at, ImportState: true,
			ImportStateKind: resource.ImportBlockWithID, ImportStateIdFunc: acctest.ImportID(at, "project", "id"),
		},
		resource.TestStep{Config: config("subnet = \"sub2\""), ConfigPlanChecks: acctest.Plans(at, plancheck.ResourceActionDestroyBeforeCreate)},
	)
}

func TestListener(t *testing.T) {
	listener := func(extra string) string {
		return fmt.Sprintf(`
resource "manageit_load_balancer_listener" "a" {
  load_balancer = manageit_load_balancer.a.id
  protocol      = "TCP"
  protocol_port = 6443
  default_pool  = manageit_load_balancer_pool.a.id
  %s
}`, extra)
	}
	acctest.Lifecycle{
		Address:    "manageit_load_balancer_listener.a",
		Base:       pool,
		Config:     listener(""),
		Updated:    listener("name = \"api\"\n connection_limit = 100"),
		Update:     plancheck.ResourceActionUpdate,
		Import:     []string{"project", "load_balancer", "id"},
		Create:     "/listeners",
		Collection: "listeners",
		Drift:      func(o fakeapi.Object) { o["name"] = "dashboard" },
	}.Check(t)
}

func TestListenerWithoutLimit(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, lb, `
resource "manageit_load_balancer_listener" "a" {
  load_balancer    = manageit_load_balancer.a.id
  protocol         = "HTTP"
  protocol_port    = 80
  connection_limit = -1
}`)
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{Config: config, PlanOnly: true},
	)
}

func TestPool(t *testing.T) {
	updated := `
resource "manageit_load_balancer_pool" "a" {
  load_balancer = manageit_load_balancer.a.id
  protocol      = "TCP"
  algorithm     = "LEAST_CONNECTIONS"
}`
	acctest.Lifecycle{
		Address: "manageit_load_balancer_pool.a",
		Base:    lb,
		Config: `
resource "manageit_load_balancer_pool" "a" {
  load_balancer = manageit_load_balancer.a.id
  protocol      = "TCP"
  algorithm     = "ROUND_ROBIN"
}`,
		Updated:    updated,
		Update:     plancheck.ResourceActionUpdate,
		Import:     []string{"project", "load_balancer", "id"},
		Create:     "/pools",
		Collection: "pools",
		Drift:      func(o fakeapi.Object) { o["lb_algorithm"] = "SOURCE_IP" },
	}.Check(t)
}

func TestMember(t *testing.T) {
	member := func(weight int) string {
		return fmt.Sprintf(`
resource "manageit_load_balancer_member" "a" {
  load_balancer = manageit_load_balancer.a.id
  pool          = manageit_load_balancer_pool.a.id
  address       = "10.10.0.11"
  protocol_port = 6443
  weight        = %d
}`, weight)
	}
	acctest.Lifecycle{
		Address:    "manageit_load_balancer_member.a",
		Base:       pool,
		Config:     member(1),
		Updated:    member(5),
		Update:     plancheck.ResourceActionUpdate,
		Import:     []string{"project", "load_balancer", "pool", "id"},
		Create:     "/members",
		Collection: "members",
		Drift:      func(o fakeapi.Object) { o["weight"] = 9 },
	}.Check(t)
}

func monitor(delay int) string {
	return fmt.Sprintf(`
resource "manageit_load_balancer_health_monitor" "a" {
  load_balancer = manageit_load_balancer.a.id
  pool          = manageit_load_balancer_pool.a.id
  type          = "HTTP"
  delay         = %d
  timeout       = 3
  max_retries   = 3
}`, delay)
}

func TestHealthMonitor(t *testing.T) {
	acctest.Lifecycle{
		Address:    "manageit_load_balancer_health_monitor.a",
		Base:       pool,
		Config:     monitor(5),
		Updated:    monitor(10),
		Update:     plancheck.ResourceActionUpdate,
		Import:     []string{"project", "load_balancer", "pool"},
		Create:     "/health-monitor",
		Collection: "monitors",
		Drift:      func(o fakeapi.Object) { o["delay"] = 30 },
	}.Check(t)
}

// Several parts change one load balancer, which takes one change at a time.
func TestWholeLoadBalancer(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, pool, monitor(5), `
resource "manageit_load_balancer_listener" "a" {
  load_balancer = manageit_load_balancer.a.id
  protocol      = "TCP"
  protocol_port = 6443
  default_pool  = manageit_load_balancer_pool.a.id
}

resource "manageit_load_balancer_member" "a" {
  count         = 3
  load_balancer = manageit_load_balancer.a.id
  pool          = manageit_load_balancer_pool.a.id
  address       = "10.10.0.${count.index + 11}"
  protocol_port = 6443
}`)
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{Config: config, PlanOnly: true},
		resource.TestStep{Config: acctest.Config(f)},
	)
	if n := len(f.All("load-balancers")); n != 0 {
		t.Fatalf("%d load balancers left", n)
	}
}

func TestLoadBalancerWithoutPublicAddressFails(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, `
resource "manageit_load_balancer" "a" {
  name        = "api"
  public_ipv4 = true
}`)
	acctest.Run(t,
		resource.TestStep{
			PreConfig:   func() { f.Lock(); f.NoLoadBalancerIP = true; f.Unlock() },
			Config:      config,
			ExpectError: acctest.Error("The load balancer has no public IP"),
		},
		resource.TestStep{Config: config, ConfigPlanChecks: acctest.Plans("manageit_load_balancer.a", plancheck.ResourceActionDestroyBeforeCreate)},
	)
}

// A name left out of the configuration stays, without a lasting difference.
func TestRemovedNamesConverge(t *testing.T) {
	f := fakeapi.New(t)
	config := func(name string) string {
		return acctest.Config(f, lb, `
resource "manageit_load_balancer_pool" "a" {
  load_balancer = manageit_load_balancer.a.id
  protocol      = "TCP"
  algorithm     = "ROUND_ROBIN"
  `+name+`
}

resource "manageit_load_balancer_listener" "a" {
  load_balancer = manageit_load_balancer.a.id
  protocol      = "TCP"
  protocol_port = 80
  `+name+`
}`)
	}
	acctest.Run(t,
		resource.TestStep{Config: config(`name = "api"`)},
		resource.TestStep{Config: config("")},
		resource.TestStep{Config: config(""), PlanOnly: true},
	)
}

func TestDuplicateListenerPort(t *testing.T) {
	f := fakeapi.New(t)
	listener := func(name string) string {
		return `
resource "manageit_load_balancer_listener" "` + name + `" {
  load_balancer = manageit_load_balancer.a.id
  protocol      = "TCP"
  protocol_port = 80
}`
	}
	acctest.Run(t,
		resource.TestStep{Config: acctest.Config(f, lb, listener("a"))},
		resource.TestStep{
			Config:      acctest.Config(f, lb, listener("a"), listener("b")),
			ExpectError: acctest.Error("already use this protocol and port"),
		},
	)
}
