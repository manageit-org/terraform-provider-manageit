package provider

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	manageit "github.com/manageit-org/manageit-cloud-go"

	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

var born = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func address(id, fixed, description string, after time.Duration) manageit.FloatingIP {
	return manageit.FloatingIP{ID: id, FixedIPAddress: fixed, Description: description, CreatedAt: born.Add(after)}
}

func withAddresses(ips ...manageit.FloatingIP) *manageit.Server {
	return &manageit.Server{PrimaryIPv4: true, CreatedAt: born, Networks: []manageit.Network{{ID: "net1", IPAddress: "10.10.0.5"}}, FloatingIPs: ips}
}

// What can be taken for a server's own address, both when it is recorded and
// when it is guessed.
func TestMainAddresses(t *testing.T) {
	for name, c := range map[string]struct {
		server *manageit.Server
		want   int
	}{
		"made for it":          {withAddresses(address("a", "192.0.2.1", "", time.Minute)), 1},
		"same second":          {withAddresses(address("a", "192.0.2.1", "", 0)), 0},
		"older":                {withAddresses(address("a", "192.0.2.1", "", -time.Hour)), 0},
		"much later":           {withAddresses(address("a", "192.0.2.1", "", 31*time.Minute)), 0},
		"described":            {withAddresses(address("a", "192.0.2.1", "web", time.Minute)), 0},
		"on a private network": {withAddresses(address("a", "10.10.0.5", "", time.Minute)), 0},
		"on no port":           {withAddresses(address("a", "", "", time.Minute)), 0},
		"server age unknown":   {&manageit.Server{PrimaryIPv4: true, FloatingIPs: []manageit.FloatingIP{address("a", "192.0.2.1", "", time.Minute)}}, 0},
		"network unsure": {&manageit.Server{PrimaryIPv4: true, CreatedAt: born, Networks: []manageit.Network{{ID: "net1"}},
			FloatingIPs: []manageit.FloatingIP{address("a", "192.0.2.1", "", time.Minute)}}, 0},
		"no public IP": {&manageit.Server{CreatedAt: born, FloatingIPs: []manageit.FloatingIP{address("a", "192.0.2.1", "", time.Minute)}}, 0},
	} {
		if got := len(mainAddresses(c.server)); got != c.want {
			t.Errorf("%s: %d addresses, want %d", name, got, c.want)
		}
	}
}

// Only the address a server was created with is released with it.
func TestAddressesToDetach(t *testing.T) {
	main := address("own", "192.0.2.1", "", time.Minute)
	recorded, pending := &ownAddress{ID: "own"}, &ownAddress{Pending: true}

	for name, c := range map[string]struct {
		server *manageit.Server
		own    *ownAddress
		keep   []string
	}{
		"its own":                 {withAddresses(main), recorded, nil},
		"recorded as having none": {withAddresses(main), &ownAddress{}, []string{"own"}},
		"another beside its own":  {withAddresses(main, address("other", "10.10.0.5", "", time.Hour)), recorded, []string{"other"}},
		"own moved to a network":  {withAddresses(address("own", "10.10.0.5", "", time.Minute)), recorded, []string{"own"}},
		"own replaced":            {withAddresses(address("new", "192.0.2.1", "", time.Minute)), recorded, []string{"new"}},
		"pending, its own":        {withAddresses(main), pending, nil},
		"pending, older":          {withAddresses(address("a", "192.0.2.1", "", -time.Hour)), pending, []string{"a"}},
		"pending, two candidates": {withAddresses(main, address("b", "192.0.2.2", "", time.Minute)), pending, []string{"own", "b"}},
		// Without a record, as after an import, nothing is guessed.
		"no record": {withAddresses(main), nil, []string{"own"}},
	} {
		var got []string
		for _, ip := range addressesToDetach(c.server, c.own) {
			got = append(got, ip.ID)
		}
		if !slices.Equal(got, c.keep) {
			t.Errorf("%s: detaches %v, want %v", name, got, c.keep)
		}
	}
}

// Ctrl-C while the server is built must not leave its address behind when the
// tainted server is destroyed.
func TestInterruptedBuildLeavesNothing(t *testing.T) {
	d, f := fakeData(t)
	r := newServerResource()
	r.(resource.ResourceWithConfigure).Configure(context.Background(), resource.ConfigureRequest{ProviderData: d}, &resource.ConfigureResponse{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.Lock()
	f.Hook = func(method, path string) {
		if method == "GET" && strings.Contains(path, "/servers/") {
			cancel()
		}
	}
	f.Unlock()
	created := create(ctx, t, r, webServer)
	if savedID(t, created) == "" || !created.Diagnostics.HasError() {
		t.Fatalf("not interrupted: %v", created.Diagnostics)
	}

	deleted := &resource.DeleteResponse{State: created.State}
	r.Delete(context.Background(), resource.DeleteRequest{State: created.State, Private: created.Private}, deleted)
	if deleted.Diagnostics.HasError() {
		t.Fatal(deleted.Diagnostics)
	}
	if servers, ips := f.All("servers"), f.All("floating-ips"); len(servers) != 0 || len(ips) != 0 {
		t.Fatalf("left %v and %v", servers, ips)
	}
}

// A failure names what was already taken off the server, which stays.
func TestDetachAddressesReportsWhatIsDone(t *testing.T) {
	ctx := context.Background()
	d, f := fakeData(t)
	server, err := d.client.Servers.Create(ctx, "prj1", manageit.ServerCreateRequest{Name: "web", Region: 1, Image: 10, Plan: 1, SecurityGroups: []string{"fw1"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "second"} {
		f.Add("floating-ips", fakeapi.Object{"id": id, "_server": server.ID, "floating_ip_address": "192.0.2." + id})
	}
	f.Fail("POST", "second/disassociate", 500, "No.")
	detached, err := d.detachAddresses(ctx, "prj1", server.ID, nil)
	if err == nil || len(detached) != 1 || detached[0].ID != "first" {
		t.Fatalf("detached %v, err %v", detached, err)
	}
}
