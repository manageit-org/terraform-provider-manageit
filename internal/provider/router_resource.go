package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/types"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

type routerResource struct{ base }

func newRouterResource() resource.Resource { return &routerResource{base{name: "router"}} }

type routerModel struct {
	ID                types.String `tfsdk:"id"`
	Project           types.String `tfsdk:"project"`
	Name              types.String `tfsdk:"name"`
	Description       types.String `tfsdk:"description"`
	ExternalGateway   types.Bool   `tfsdk:"external_gateway"`
	AdminStateUp      types.Bool   `tfsdk:"admin_state_up"`
	ExternalGatewayIP types.String `tfsdk:"external_gateway_ip"`
	CreatedAt         types.String `tfsdk:"created_at"`
}

func (r *routerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A router. It connects subnets to each other and, with `external_gateway`, gives their servers outbound internet access.",
		Attributes: map[string]schema.Attribute{
			"id":          idAttr(),
			"project":     projectAttr(),
			"name":        nameAttr("Name."),
			"description": textAttr(500),
			"external_gateway": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Connect the router to the internet. Billed while set.",
			},
			"admin_state_up": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
				MarkdownDescription: "Whether the router forwards traffic.",
			},
			"external_gateway_ip": schema.StringAttribute{Computed: true, MarkdownDescription: "The router's public address, if it has a gateway."},
			"created_at":          stableString("Creation time."),
		},
	}
}

// ModifyPlan keeps the gateway address unless the gateway changes.
func (r *routerResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state routerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if plan.ExternalGateway.Equal(state.ExternalGateway) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("external_gateway_ip"), state.ExternalGatewayIP)...)
	}
}

func (m *routerModel) apply(r *manageit.Router) {
	m.ID = types.StringValue(r.ID)
	m.Name = types.StringValue(r.Name)
	m.Description = optString(r.Description, m.Description)
	m.ExternalGateway = types.BoolValue(r.ExternalGateway)
	m.AdminStateUp = types.BoolValue(r.AdminStateUp)
	m.ExternalGatewayIP = strOrNull(r.ExternalGatewayIP)
	m.CreatedAt = timeValue(r.CreatedAt)
}

func (r *routerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan routerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	router, err := r.d.client.Routers.Create(ctx, project, manageit.RouterCreateRequest{
		Name:            plan.Name.ValueString(),
		Description:     plan.Description.ValueString(),
		AdminStateUp:    boolPtr(plan.AdminStateUp),
		ExternalGateway: plan.ExternalGateway.ValueBool(),
	})
	if err != nil {
		addError(&resp.Diagnostics, "Creating the router failed", err)
		return
	}
	plan.Project = types.StringValue(project)
	plan.apply(router)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *routerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state routerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	router, err := r.d.client.Routers.Get(ctx, state.Project.ValueString(), state.ID.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "router", err, resp)
		return
	}
	state.apply(router)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *routerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state routerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, id := plan.Project.ValueString(), plan.ID.ValueString()

	var body manageit.RouterUpdateRequest
	if changed(plan.Name, state.Name) {
		body.Name = manageit.Ptr(plan.Name.ValueString())
	}
	if changed(plan.Description, state.Description) {
		body.Description = manageit.Ptr(plan.Description.ValueString())
	}
	if changed(plan.ExternalGateway, state.ExternalGateway) {
		body.ExternalGateway = manageit.Ptr(plan.ExternalGateway.ValueBool())
	}
	if body != (manageit.RouterUpdateRequest{}) {
		if _, err := r.d.client.Routers.Update(ctx, project, id, body); err != nil {
			addError(&resp.Diagnostics, "Updating the router failed", err)
			return
		}
	}
	if changed(plan.AdminStateUp, state.AdminStateUp) {
		set := r.d.client.Routers.Deactivate
		if plan.AdminStateUp.ValueBool() {
			set = r.d.client.Routers.Activate
		}
		if _, err := set(ctx, project, id); err != nil {
			addError(&resp.Diagnostics, "Changing the router state failed", err)
			return
		}
	}
	router, err := r.d.client.Routers.Get(ctx, project, id)
	if err != nil {
		addError(&resp.Diagnostics, "Reading the router failed", err)
		return
	}
	plan.apply(router)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *routerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state routerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.d.deleteRetrying(ctx, state.Project.ValueString(), func() error {
		return r.d.client.Routers.Delete(ctx, state.Project.ValueString(), state.ID.ValueString())
	})
	if err != nil {
		addError(&resp.Diagnostics, "Deleting the router failed", err)
	}
}

func (r *routerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "id")
}

// Router subnet attachment.

type routerSubnetResource struct{ base }

func newRouterSubnetResource() resource.Resource {
	return &routerSubnetResource{base{name: "router_subnet"}}
}

type routerSubnetModel struct {
	ID      types.String `tfsdk:"id"`
	Project types.String `tfsdk:"project"`
	Router  types.String `tfsdk:"router"`
	Subnet  types.String `tfsdk:"subnet"`
}

func (r *routerSubnetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Attaches a subnet to a router.",
		Attributes: map[string]schema.Attribute{
			"id":      idAttr(),
			"project": projectAttr(),
			"router":  parentAttr("Router ID."),
			"subnet":  parentAttr("Subnet ID."),
		},
	}
}

func (r *routerSubnetResource) attached(ctx context.Context, m routerSubnetModel) (bool, error) {
	subnets, err := r.d.client.Routers.ListSubnets(ctx, m.Project.ValueString(), m.Router.ValueString())
	if err != nil {
		return false, err
	}
	for _, s := range subnets {
		if s.ID == m.Subnet.ValueString() {
			return true, nil
		}
	}
	return false, nil
}

func (r *routerSubnetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan routerSubnetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.Project = types.StringValue(project)
	err := r.d.retryBusy(ctx, func() error {
		_, err := r.d.client.Routers.AttachSubnet(ctx, project, plan.Router.ValueString(), plan.Subnet.ValueString())
		return err
	})
	if err != nil {
		addError(&resp.Diagnostics, "Attaching the subnet to the router failed", err)
		return
	}
	plan.ID = types.StringValue(plan.Router.ValueString() + "/" + plan.Subnet.ValueString())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *routerSubnetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state routerSubnetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	attached, err := r.attached(ctx, state)
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "router's subnets", err, resp)
		return
	}
	if !attached {
		resp.State.RemoveResource(ctx)
		return
	}
	state.ID = types.StringValue(state.Router.ValueString() + "/" + state.Subnet.ValueString())
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *routerSubnetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan routerSubnetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *routerSubnetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state routerSubnetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.d.deleteRetrying(ctx, state.Project.ValueString(), func() error {
		_, err := r.d.client.Routers.DetachSubnet(ctx, state.Project.ValueString(), state.Router.ValueString(), state.Subnet.ValueString())
		return err
	})
	if err != nil {
		addError(&resp.Diagnostics, "Detaching the subnet from the router failed", err)
	}
}

func (r *routerSubnetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "router", "subnet")
}
