package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

// A catalog ID that was only recorded is not "changed outside Terraform".
func TestReadWarnsOnlyAboutAnotherSystem(t *testing.T) {
	ctx := context.Background()
	d, f := fakeData(t)
	f.SwapImage = true
	server, err := d.client.Servers.Create(ctx, "prj1", manageit.ServerCreateRequest{Name: "web", Region: 1, Image: 10, Plan: 1, SecurityGroups: []string{"fw1"}, PrimaryIPv4: true})
	if err != nil {
		t.Fatal(err)
	}
	r := newServerResource()
	r.(resource.ResourceWithConfigure).Configure(ctx, resource.ConfigureRequest{ProviderData: d}, &resource.ConfigureResponse{})
	var described resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &described)
	s := described.Schema

	// The server runs image 10; 13 is the same system, 11 another.
	for image, warnings := range map[int]int{10: 0, 13: 0, 11: 1} {
		state := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
		for name, value := range map[string]any{"id": server.ID, "project": "prj1", "image": image} {
			if d := state.SetAttribute(ctx, path.Root(name), value); d.HasError() {
				t.Fatal(d)
			}
		}
		resp := &resource.ReadResponse{State: state}
		r.Read(ctx, resource.ReadRequest{State: state}, resp)
		if got := resp.Diagnostics.WarningsCount(); got != warnings {
			t.Errorf("image %d: %d warnings: %v", image, got, resp.Diagnostics.Warnings())
		}
	}
}
