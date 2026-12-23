package loadbalancer_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/manageit-org/terraform-provider-manageit/internal/acctest"
	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

func TestCanonicalLoadBalancerAddresses(t *testing.T) {
	f := fakeapi.New(t)
	refused := func(config, canonical string) resource.TestStep {
		return resource.TestStep{Config: acctest.Config(f, config), PlanOnly: true, ExpectError: acctest.Error("Write it as " + canonical)}
	}
	acctest.Run(t,
		refused(`
resource "manageit_load_balancer" "a" {
  name        = "a"
  vip_address = "2001:DB8::10"
}`, "2001:db8::10"),
		refused(`
resource "manageit_load_balancer_member" "a" {
  load_balancer = "lb1"
  pool          = "pool1"
  address       = "2001:db8:0:0::10"
  protocol_port = 80
}`, "2001:db8::10"),
	)
}

func TestLoadBalancerAnswerSpelling(t *testing.T) {
	f := fakeapi.New(t)
	config := acctest.Config(f, `
resource "manageit_load_balancer" "a" {
  name        = "a"
  vip_address = "2001:db8::10"
}

resource "manageit_load_balancer_pool" "a" {
  load_balancer = manageit_load_balancer.a.id
  protocol      = "TCP"
  algorithm     = "ROUND_ROBIN"
}

resource "manageit_load_balancer_member" "a" {
  load_balancer = manageit_load_balancer.a.id
  pool          = manageit_load_balancer_pool.a.id
  address       = "2001:db8::20"
  protocol_port = 80
}`)
	acctest.Run(t,
		resource.TestStep{Config: config},
		resource.TestStep{
			PreConfig: func() {
				f.Edit("load-balancers", func(o fakeapi.Object) { o["vip_address"] = "2001:DB8::10" })
				f.Edit("members", func(o fakeapi.Object) { o["address"] = "2001:DB8:0::20" })
			},
			Config:   config,
			PlanOnly: true,
		},
	)
}
