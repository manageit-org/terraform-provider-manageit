package provider

import (
	"context"
	"slices"
	"testing"
	"time"

	manageit "github.com/manageit-org/manageit-cloud-go"

	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

// Only the address a server was created with is released with it.
func TestAddressesToDetach(t *testing.T) {
	born := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	ip := func(id, fixed, description string, after time.Duration) manageit.FloatingIP {
		return manageit.FloatingIP{ID: id, FixedIPAddress: fixed, Description: description, CreatedAt: born.Add(after)}
	}
	server := func(ips ...manageit.FloatingIP) *manageit.Server {
		return &manageit.Server{PrimaryIPv4: true, CreatedAt: born, Networks: []manageit.Network{{ID: "net1", IPAddress: "10.10.0.5"}}, FloatingIPs: ips}
	}
	main := ip("own", "192.0.2.1", "", time.Minute)
	recorded := &ownAddress{ID: "own"}

	for name, c := range map[string]struct {
		server *manageit.Server
		own    *ownAddress
		keep   []string
	}{
		"its own":                    {server(main), recorded, nil},
		"recorded as having none":    {server(main), &ownAddress{}, []string{"own"}},
		"another beside its own":     {server(main, ip("other", "10.10.0.5", "", time.Hour)), recorded, []string{"other"}},
		"own moved to a network":     {server(ip("own", "10.10.0.5", "", time.Minute)), recorded, []string{"own"}},
		"unrecorded, its own":        {server(main), nil, nil},
		"unrecorded, two candidates": {server(main, ip("b", "192.0.2.2", "", time.Minute)), nil, []string{"own", "b"}},
		"unrecorded, same second":    {server(ip("a", "192.0.2.1", "", 0)), nil, []string{"a"}},
		"unrecorded, older":          {server(ip("a", "192.0.2.1", "", -time.Hour)), nil, []string{"a"}},
		"unrecorded, much later":     {server(ip("a", "192.0.2.1", "", 31*time.Minute)), nil, []string{"a"}},
		"unrecorded, described":      {server(ip("a", "192.0.2.1", "web", time.Minute)), nil, []string{"a"}},
		"unrecorded, private":        {server(ip("a", "10.10.0.5", "", time.Minute)), nil, []string{"a"}},
		"unrecorded, on no port":     {server(ip("a", "", "", time.Minute)), nil, []string{"a"}},
		"unrecorded, network unsure": {&manageit.Server{PrimaryIPv4: true, CreatedAt: born, Networks: []manageit.Network{{ID: "net1"}}, FloatingIPs: []manageit.FloatingIP{main}}, nil, []string{"own"}},
		"unrecorded, no public IP":   {&manageit.Server{CreatedAt: born, FloatingIPs: []manageit.FloatingIP{main}}, nil, []string{"own"}},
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
