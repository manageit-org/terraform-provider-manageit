package provider

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	manageit "github.com/manageit-org/manageit-cloud-go"

	"github.com/manageit-org/terraform-provider-manageit/internal/fakeapi"
)

// create runs the resource's Create as Terraform would.
func create(ctx context.Context, t *testing.T, r resource.Resource, values map[string]any) *resource.CreateResponse {
	t.Helper()
	var described resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &described)
	s := described.Schema
	null := tftypes.NewValue(s.Type().TerraformType(ctx), nil)
	plan := tfsdk.Plan{Schema: s, Raw: null}
	for name, value := range values {
		if d := plan.SetAttribute(ctx, path.Root(name), value); d.HasError() {
			t.Fatal(d)
		}
	}
	resp := &resource.CreateResponse{State: tfsdk.State{Schema: s, Raw: null}}
	// The framework's private state, whose type is internal to it.
	private := reflect.ValueOf(&resp.Private).Elem()
	private.Set(reflect.New(private.Type().Elem()))
	r.Create(ctx, resource.CreateRequest{Plan: plan, Config: tfsdk.Config{Schema: s, Raw: plan.Raw}}, resp)
	return resp
}

func savedID(t *testing.T, resp *resource.CreateResponse) string {
	t.Helper()
	if resp.State.Raw.IsNull() {
		t.Fatalf("nothing was saved: %v", resp.Diagnostics)
	}
	var id types.String
	if d := resp.State.GetAttribute(context.Background(), path.Root("id"), &id); d.HasError() {
		t.Fatal(d)
	}
	return id.ValueString()
}

var webServer = map[string]any{"project": "prj1", "name": "web", "region": 1, "image": 10, "plan": 1, "firewalls": []string{"fw1"}, "primary_ipv4": true}

// interrupt cancels the context while the fake holds the matching request.
func interrupt(f *fakeapi.Fake, suffix string, cancel context.CancelFunc) {
	f.Lock()
	defer f.Unlock()
	f.Hook = func(method, path string) {
		if method == "POST" && strings.HasSuffix(path, suffix) {
			cancel()
			time.Sleep(100 * time.Millisecond)
		}
	}
}

// Ctrl-C while something is being ordered must not lose track of it.
func TestInterruptedOrderIsSaved(t *testing.T) {
	for name, c := range map[string]struct {
		resource   resource.Resource
		collection string
		values     map[string]any
	}{
		"server":    {newServerResource(), "servers", webServer},
		"public IP": {newFloatingIPResource(), "floating-ips", map[string]any{"project": "prj1"}},
		"disk":      {newVolumeResource(), "volumes", map[string]any{"project": "prj1", "name": "data", "size": 10}},
	} {
		t.Run(name, func(t *testing.T) {
			d, f := fakeData(t)
			c.resource.(resource.ResourceWithConfigure).Configure(context.Background(), resource.ConfigureRequest{ProviderData: d}, &resource.ConfigureResponse{})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			interrupt(f, "/"+c.collection, cancel)
			resp := create(ctx, t, c.resource, c.values)
			made := f.All(c.collection)
			if len(made) != 1 || savedID(t, resp) != made[0]["id"] {
				t.Fatalf("made %v, diagnostics %v", made, resp.Diagnostics)
			}
		})
	}
}

// A lost answer is asked for again with the same key, and orders nothing twice.
func TestDroppedAnswerOrdersOnce(t *testing.T) {
	d, f := fakeData(t)
	r := newFloatingIPResource()
	r.(resource.ResourceWithConfigure).Configure(context.Background(), resource.ConfigureRequest{ProviderData: d}, &resource.ConfigureResponse{})
	f.Drop("POST", "/floating-ips")
	resp := create(context.Background(), t, r, map[string]any{"project": "prj1"})
	made := f.All("floating-ips")
	if len(made) != 1 || f.Count("POST", "/floating-ips") != 2 || savedID(t, resp) != made[0]["id"] {
		t.Fatalf("made %v in %d requests, diagnostics %v", made, f.Count("POST", "/floating-ips"), resp.Diagnostics)
	}
}

// After Ctrl-C nothing more is ordered: not what was told to wait, and not the
// servers queued behind the one in flight.
func TestNothingOrderedAfterInterrupt(t *testing.T) {
	body := manageit.ServerCreateRequest{Name: "web", Region: 1, Image: 10, Plan: 1, SecurityGroups: []string{"fw1"}, PrimaryIPv4: true}

	t.Run("after a rate limit", func(t *testing.T) {
		d, f := fakeData(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f.Fail("POST", "/servers", 429, "Too many requests.")
		f.Lock()
		f.Hook = func(string, string) { time.AfterFunc(50*time.Millisecond, cancel) }
		f.Unlock()
		if _, err := d.client.Servers.Create(ctx, "prj1", body); err == nil {
			t.Fatal("no error")
		}
		if n := f.Count("POST", "/servers"); n != 1 || len(f.All("servers")) != 0 {
			t.Fatalf("%d requests", n)
		}
	})

	t.Run("queued", func(t *testing.T) {
		d, f := fakeData(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		interrupt(f, "/servers", cancel)
		var group sync.WaitGroup
		for range 3 {
			group.Go(func() { _, _ = d.client.Servers.Create(ctx, "prj1", body) })
		}
		group.Wait()
		if n := f.Count("POST", "/servers"); n != 1 || len(f.All("servers")) != 1 {
			t.Fatalf("%d requests", n)
		}
	})
}

// An attempt that outlives Ctrl-C still ends.
func TestOrderTimesOut(t *testing.T) {
	_, f := fakeData(t)
	client, err := newClient(fakeapi.Token, f.URL, "test", time.Millisecond, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	f.Lock()
	f.Hook = func(string, string) { time.Sleep(2 * time.Second) }
	f.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err = client.FloatingIPs.Create(ctx, "prj1", manageit.FloatingIPCreateRequest{})
	if err == nil || time.Since(started) > time.Second {
		t.Fatalf("after %s: %v", time.Since(started), err)
	}
}
