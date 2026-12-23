package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

type networkResource struct{ base }

func newNetworkResource() resource.Resource { return &networkResource{base{name: "network"}} }

type networkModel struct {
	ID          types.String `tfsdk:"id"`
	Project     types.String `tfsdk:"project"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	MTU         types.Int64  `tfsdk:"mtu"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

func (r *networkResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A private network. Add an address range with `manageit_subnet`.",
		Attributes: map[string]schema.Attribute{
			"id":          idAttr(),
			"project":     projectAttr(),
			"name":        nameAttr("Name."),
			"description": textAttr(500),
			"mtu": schema.Int64Attribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "MTU. Changing it replaces the network.",
				Validators:          []validator.Int64{int64validator.Between(68, 9000)},
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
					int64planmodifier.RequiresReplaceIfConfigured(),
				},
			},
			"created_at": stableString("Creation time."),
		},
	}
}

func (m *networkModel) apply(n *manageit.Network) {
	m.ID = types.StringValue(n.ID)
	m.Name = types.StringValue(n.Name)
	m.Description = optString(n.Description, m.Description)
	if n.MTU != nil {
		m.MTU = types.Int64Value(int64(*n.MTU))
	} else if m.MTU.IsUnknown() {
		m.MTU = types.Int64Null()
	}
	m.CreatedAt = timeValue(n.CreatedAt)
}

func (r *networkResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan networkModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	network, err := r.d.client.Networks.Create(ctx, project, manageit.NetworkCreateRequest{
		Name:        plan.Name.ValueString(),
		Description: plan.Description.ValueString(),
		MTU:         intPtr(plan.MTU),
	})
	if err != nil {
		addError(&resp.Diagnostics, "Creating the network failed", err)
		return
	}
	plan.Project = types.StringValue(project)
	plan.apply(network)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *networkResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state networkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	network, err := r.d.client.Networks.Get(ctx, state.Project.ValueString(), state.ID.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "network", err, resp)
		return
	}
	state.apply(network)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *networkResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state networkModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if changed(plan.Name, state.Name) || changed(plan.Description, state.Description) {
		_, err := r.d.client.Networks.Update(ctx, plan.Project.ValueString(), plan.ID.ValueString(), manageit.NetworkUpdateRequest{
			Name:        manageit.Ptr(plan.Name.ValueString()),
			Description: manageit.Ptr(plan.Description.ValueString()),
		})
		if err != nil {
			addError(&resp.Diagnostics, "Updating the network failed", err)
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *networkResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state networkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.d.deleteRetrying(ctx, state.Project.ValueString(), func() error {
		return r.d.client.Networks.Delete(ctx, state.Project.ValueString(), state.ID.ValueString())
	})
	if err != nil {
		addError(&resp.Diagnostics, "Deleting the network failed", err)
	}
}

func (r *networkResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "id")
}
