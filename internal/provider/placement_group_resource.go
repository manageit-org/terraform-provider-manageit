package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

type placementGroupResource struct{ base }

func newPlacementGroupResource() resource.Resource {
	return &placementGroupResource{base{name: "placement_group"}}
}

type placementGroupModel struct {
	ID        types.String `tfsdk:"id"`
	Project   types.String `tfsdk:"project"`
	Name      types.String `tfsdk:"name"`
	Policy    types.String `tfsdk:"policy"`
	CreatedAt types.String `tfsdk:"created_at"`
}

func (r *placementGroupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A placement group, which spreads its servers over different physical hosts. A server joins when it is created and stays.",
		Attributes: map[string]schema.Attribute{
			"id":      idAttr(),
			"project": projectAttr(),
			"name":    nameAttr("Name, unique in the project."),
			"policy": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("spread"),
				MarkdownDescription: "`spread` (default): different hosts when possible. `strict_spread`: guaranteed different hosts, so creating a server fails when no other host is free; suited to groups of up to about 3. Changing it replaces the group.",
				Validators:          []validator.String{stringvalidator.OneOf("spread", "strict_spread")},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"created_at": stableString("Creation time."),
		},
	}
}

func (m *placementGroupModel) apply(g *manageit.PlacementGroup) {
	m.ID = types.StringValue(g.ID)
	m.Name = types.StringValue(g.Name)
	m.Policy = types.StringValue(string(g.Policy))
	m.CreatedAt = timeValue(g.CreatedAt)
}

func (r *placementGroupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan placementGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	group, err := r.d.client.PlacementGroups.Create(ctx, project, manageit.PlacementGroupCreateRequest{
		Name:   plan.Name.ValueString(),
		Policy: manageit.PlacementPolicy(plan.Policy.ValueString()),
	})
	if err != nil {
		addError(&resp.Diagnostics, "Creating the placement group failed", err)
		return
	}
	plan.Project = types.StringValue(project)
	plan.apply(group)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *placementGroupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state placementGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	group, err := r.d.client.PlacementGroups.Get(ctx, state.Project.ValueString(), state.ID.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "placement group", err, resp)
		return
	}
	state.apply(group)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *placementGroupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan placementGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	_, err := r.d.client.PlacementGroups.Update(ctx, plan.Project.ValueString(), plan.ID.ValueString(),
		manageit.PlacementGroupUpdateRequest{Name: plan.Name.ValueString()})
	if err != nil {
		addError(&resp.Diagnostics, "Renaming the placement group failed", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *placementGroupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state placementGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.d.deleteRetrying(ctx, state.Project.ValueString(), func() error {
		return r.d.client.PlacementGroups.Delete(ctx, state.Project.ValueString(), state.ID.ValueString())
	})
	if err != nil {
		addError(&resp.Diagnostics, "Deleting the placement group failed", err)
	}
}

func (r *placementGroupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "id")
}
