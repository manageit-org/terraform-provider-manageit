package provider

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	manageit "github.com/manageit-org/manageit-cloud-go"

	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

// The framework checks every schema when asked for it.
func TestSchemas(t *testing.T) {
	server, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range resp.Diagnostics {
		t.Errorf("%s: %s", d.Summary, d.Detail)
	}
	if got := len(resp.ResourceSchemas); got != 20 {
		t.Errorf("%d resources", got)
	}
	if got := len(resp.DataSourceSchemas); got != 12 {
		t.Errorf("%d data sources", got)
	}
}

func fakeData(t *testing.T) (*providerData, *fakeapi.Fake) {
	t.Helper()
	f := fakeapi.New(t)
	client, err := newClient(fakeapi.Token, f.URL, "test", time.Millisecond, requestTimeout)
	if err != nil {
		t.Fatal(err)
	}
	return &providerData{client: client, poll: time.Millisecond}, f
}

// A resource counts as gone only while its project can be read.
func TestMissing(t *testing.T) {
	d, f := fakeData(t)
	ctx := context.Background()
	_, notFound := d.client.Networks.Get(ctx, "prj1", "nope")

	if gone, err := d.missing(ctx, "prj1", notFound); !gone || err != nil {
		t.Fatalf("gone=%t err=%v", gone, err)
	}
	for _, status := range []int{403, 404, 401, 500} {
		for range 10 {
			f.Fail("GET", "/projects/prj1", status, "Refused.")
		}
		gone, err := d.missing(ctx, "prj1", notFound)
		if gone || err == nil || !strings.Contains(err.Error(), "Nothing was removed from state") {
			t.Fatalf("status %d: gone=%t err=%v", status, gone, err)
		}
		f.ClearFailures()
	}
	if gone, err := d.missing(ctx, "other", notFound); gone || err == nil {
		t.Fatal("an unknown project emptied the state")
	}
	other := errors.New("boom")
	if gone, err := d.missing(ctx, "prj1", other); gone || !errors.Is(err, other) {
		t.Fatal("another error counted as gone")
	}
}

// A bucket counts as gone only while the account's buckets can be listed
// without it.
func TestBucketMissing(t *testing.T) {
	d, f := fakeData(t)
	ctx := context.Background()
	_, notFound := d.client.Buckets.Get(ctx, "nope")

	if gone, err := d.bucketMissing(ctx, "nope", notFound); !gone || err != nil {
		t.Fatalf("gone=%t err=%v", gone, err)
	}
	for _, status := range []int{403, 404, 401, 500} {
		for range 10 {
			f.Fail("GET", "/object-storage/buckets", status, "Refused.")
		}
		gone, err := d.bucketMissing(ctx, "nope", notFound)
		if gone || err == nil || !strings.Contains(err.Error(), "Nothing was removed from state") {
			t.Fatalf("status %d: gone=%t err=%v", status, gone, err)
		}
		f.ClearFailures()
	}
	bucket, err := d.client.Buckets.Create(ctx, manageit.BucketCreateRequest{Name: "backups"})
	if err != nil {
		t.Fatal(err)
	}
	if gone, err := d.bucketMissing(ctx, bucket.ID, notFound); gone || !errors.Is(err, notFound) {
		t.Fatalf("a listed bucket counted as gone: gone=%t err=%v", gone, err)
	}
	other := errors.New("boom")
	if gone, err := d.bucketMissing(ctx, "nope", other); gone || !errors.Is(err, other) {
		t.Fatal("another error counted as gone")
	}
}

func TestSamePrefix(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"203.0.113.7", "203.0.113.7/32", true},
		{"2001:db8::1", "2001:db8::1/128", true},
		{"10.0.0.0/24", "10.0.0.0/24", true},
		{"10.0.0.0/24", "10.0.0.0/16", false},
		{"nonsense", "nonsense", false},
	} {
		if got := samePrefix(c.a, c.b); got != c.want {
			t.Errorf("samePrefix(%q, %q) = %t", c.a, c.b, got)
		}
	}
}

func TestPortWith(t *testing.T) {
	server := &manageit.Server{Ports: []manageit.Port{
		{ID: "a", FixedIPs: []manageit.FixedIP{{IPAddress: "10.0.0.2"}}},
		{ID: "b", FixedIPs: []manageit.FixedIP{{IPAddress: "10.1.0.2"}}},
		{ID: "c", FixedIPs: []manageit.FixedIP{{IPAddress: "10.1.0.2"}}},
	}}
	if port, ok := portWith(server, "10.0.0.2"); !ok || port != "a" {
		t.Errorf("got %q, %t", port, ok)
	}
	// Two networks may use the same range: nothing is guessed.
	for _, address := range []string{"10.1.0.2", "10.2.0.2", ""} {
		if _, ok := portWith(server, address); ok {
			t.Errorf("%q matched", address)
		}
	}
}

func TestPublicAddresses(t *testing.T) {
	server := &manageit.Server{
		PrimaryIPv4: true, PrimaryIPv6: true,
		Networks:    []manageit.Network{{ID: "n", IPAddress: "10.0.0.2"}},
		FloatingIPs: []manageit.FloatingIP{{Address: "198.51.100.1", FixedIPAddress: "10.0.0.2"}, {Address: "198.51.100.2", FixedIPAddress: "172.16.0.9"}},
		Addresses:   []manageit.ServerAddress{{Address: "fd00::2", Version: 6}, {Address: "2001:db8::2", Version: 6}},
	}
	if got := publicIPv4(server); got != "198.51.100.2" {
		t.Errorf("ipv4 %q", got)
	}
	if got := publicIPv6(server); got != "2001:db8::2" {
		t.Errorf("ipv6 %q", got)
	}
	server.PrimaryIPv4, server.PrimaryIPv6 = false, false
	if publicIPv4(server) != "" || publicIPv6(server) != "" {
		t.Error("a private server has public addresses")
	}
}

func TestExplain(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{&manageit.APIError{StatusCode: 402, Message: "no balance"}, "needs credit"},
		{&manageit.APIError{StatusCode: 409, Message: "not empty", Remaining: map[string]int{"servers": 2}}, "servers: 2"},
		{&manageit.APIError{StatusCode: 409, Message: "x", OutcomeUnknown: true}, "may have happened"},
		{&manageit.StateError{Resource: "server", Fault: "no host"}, "The platform reports: no host"},
		{&manageit.RequestError{IdempotencyKey: "k", Err: errors.New("timeout")}, "got no answer"},
	} {
		if got := explain(c.err); !strings.Contains(got, c.want) {
			t.Errorf("explain(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

func TestAttachToPortErrors(t *testing.T) {
	_, f := fakeData(t)
	api := newRawAPI(f.URL, fakeapi.Token, "test")
	ctx := context.Background()
	if err := api.attachFloatingIPToPort(ctx, "prj1", "../x", "ip", "port"); err == nil {
		t.Error("a path was accepted as an ID")
	}
	err := api.attachFloatingIPToPort(ctx, "prj1", "nope", "ip", "port")
	if !manageit.IsNotFound(err) {
		t.Errorf("got %v", err)
	}
}
