package provider

import (
	"context"
	"net/netip"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

type subnetResource struct{ base }

func newSubnetResource() resource.Resource { return &subnetResource{base{name: "subnet"}} }

type subnetModel struct {
	ID              types.String `tfsdk:"id"`
	Project         types.String `tfsdk:"project"`
	Network         types.String `tfsdk:"network"`
	Name            types.String `tfsdk:"name"`
	CIDR            types.String `tfsdk:"cidr"`
	GatewayIP       types.String `tfsdk:"gateway_ip"`
	EnableDHCP      types.Bool   `tfsdk:"enable_dhcp"`
	DNSNameservers  types.List   `tfsdk:"dns_nameservers"`
	AllocationPools types.Set    `tfsdk:"allocation_pools"`
	HostRoutes      types.Set    `tfsdk:"host_routes"`
	Description     types.String `tfsdk:"description"`
	CreatedAt       types.String `tfsdk:"created_at"`
}

type poolRangeModel struct {
	Start types.String `tfsdk:"start"`
	End   types.String `tfsdk:"end"`
}

type routeModel struct {
	Destination types.String `tfsdk:"destination"`
	NextHop     types.String `tfsdk:"next_hop"`
}

var routeType = types.ObjectType{AttrTypes: map[string]attr.Type{"destination": types.StringType, "next_hop": types.StringType}}

var poolRangeType = types.ObjectType{AttrTypes: map[string]attr.Type{"start": types.StringType, "end": types.StringType}}

func (r *subnetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	name := nameAttr("Name. Changing it replaces the subnet.")
	name.PlanModifiers = []planmodifier.String{stringplanmodifier.RequiresReplace()}
	description := textAttr(500)
	description.PlanModifiers = []planmodifier.String{stringplanmodifier.RequiresReplace()}
	cidr := parentAttr("Address range, such as `10.10.0.0/24`.")
	cidr.Validators = []validator.String{canonicalCIDR}
	resp.Schema = schema.Schema{
		MarkdownDescription: "An address range of a private network. A subnet cannot be changed, only replaced, and one that servers are on cannot be deleted.",
		Attributes: map[string]schema.Attribute{
			"id":          idAttr(),
			"project":     projectAttr(),
			"network":     parentAttr("Network ID. Referring to `manageit_subnet.<name>.network` from a server makes the server wait for the subnet."),
			"name":        name,
			"cidr":        cidr,
			"description": description,
			"gateway_ip": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Gateway address. Default: the first address. Changing it replaces the subnet.",
				Validators:          []validator.String{canonicalIP},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplaceIfConfigured(),
				},
			},
			"enable_dhcp": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Hand out addresses with DHCP. Default true. Changing it replaces the subnet.",
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.UseStateForUnknown(),
					boolplanmodifier.RequiresReplaceIfConfigured(),
				},
			},
			"dns_nameservers": schema.ListAttribute{
				Optional:            true,
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "DNS servers given to the servers. Changing them replaces the subnet.",
				Validators:          []validator.List{listvalidator.ValueStringsAre(canonicalIP)},
				PlanModifiers: []planmodifier.List{
					listplanmodifier.UseStateForUnknown(),
					listplanmodifier.RequiresReplaceIfConfigured(),
				},
			},
			"allocation_pools": schema.SetNestedAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Ranges addresses are assigned from. Changing them replaces the subnet.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"start": schema.StringAttribute{Required: true, MarkdownDescription: "First address.", Validators: []validator.String{canonicalIP}},
					"end":   schema.StringAttribute{Required: true, MarkdownDescription: "Last address.", Validators: []validator.String{canonicalIP}},
				}},
				PlanModifiers: []planmodifier.Set{
					setplanmodifier.UseStateForUnknown(),
					setplanmodifier.RequiresReplaceIfConfigured(),
				},
			},
			"host_routes": schema.SetNestedAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Routes given to the servers. Changing them replaces the subnet.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"destination": schema.StringAttribute{Required: true, MarkdownDescription: "Destination range.", Validators: []validator.String{canonicalCIDR}},
					"next_hop":    schema.StringAttribute{Required: true, MarkdownDescription: "Next hop address.", Validators: []validator.String{canonicalIP}},
				}},
				PlanModifiers: []planmodifier.Set{
					setplanmodifier.UseStateForUnknown(),
					setplanmodifier.RequiresReplaceIfConfigured(),
				},
			},
			"created_at": stableString("Creation time."),
		},
	}
}

func (m *subnetModel) apply(ctx context.Context, s *manageit.Subnet, diags *diag.Diagnostics) {
	m.ID = types.StringValue(s.ID)
	m.Name = types.StringValue(s.Name)
	m.CIDR = types.StringValue(spelled(s.CIDR))
	m.GatewayIP = strOrNull(spelled(s.GatewayIP))
	m.EnableDHCP = types.BoolValue(s.EnableDHCP)
	m.Description = optString(s.Description, m.Description)
	m.CreatedAt = timeValue(s.CreatedAt)

	servers := make([]string, len(s.DNSNameservers))
	for i, server := range s.DNSNameservers {
		servers[i] = spelled(server)
	}
	list, d := types.ListValueFrom(ctx, types.StringType, servers)
	diags.Append(d...)
	m.DNSNameservers = list

	pools := make([]poolRangeModel, len(s.AllocationPools))
	for i, p := range s.AllocationPools {
		pools[i] = poolRangeModel{Start: types.StringValue(spelled(p.Start)), End: types.StringValue(spelled(p.End))}
	}
	set, d := types.SetValueFrom(ctx, poolRangeType, pools)
	diags.Append(d...)
	m.AllocationPools = set

	routes := make([]routeModel, len(s.HostRoutes))
	for i, route := range s.HostRoutes {
		routes[i] = routeModel{Destination: types.StringValue(spelled(route.Destination)), NextHop: types.StringValue(spelled(route.NextHop))}
	}
	set, d = types.SetValueFrom(ctx, routeType, routes)
	diags.Append(d...)
	m.HostRoutes = set
}

func (r *subnetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan subnetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	version := 4
	if prefix, err := netip.ParsePrefix(plan.CIDR.ValueString()); err == nil && prefix.Addr().Is6() {
		version = 6
	}
	body := manageit.SubnetCreateRequest{
		Name:        plan.Name.ValueString(),
		CIDR:        plan.CIDR.ValueString(),
		IPVersion:   version,
		GatewayIP:   plan.GatewayIP.ValueString(),
		EnableDHCP:  boolPtr(plan.EnableDHCP),
		Description: plan.Description.ValueString(),
	}
	if !plan.HostRoutes.IsNull() && !plan.HostRoutes.IsUnknown() {
		var routes []routeModel
		resp.Diagnostics.Append(plan.HostRoutes.ElementsAs(ctx, &routes, false)...)
		for _, route := range routes {
			body.HostRoutes = append(body.HostRoutes, manageit.Route{Destination: route.Destination.ValueString(), NextHop: route.NextHop.ValueString()})
		}
	}
	if !plan.DNSNameservers.IsNull() && !plan.DNSNameservers.IsUnknown() {
		resp.Diagnostics.Append(plan.DNSNameservers.ElementsAs(ctx, &body.DNSNameservers, false)...)
	}
	if !plan.AllocationPools.IsNull() && !plan.AllocationPools.IsUnknown() {
		var pools []poolRangeModel
		resp.Diagnostics.Append(plan.AllocationPools.ElementsAs(ctx, &pools, false)...)
		for _, p := range pools {
			body.AllocationPools = append(body.AllocationPools, manageit.AllocationPool{Start: p.Start.ValueString(), End: p.End.ValueString()})
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	subnet, err := r.d.client.Subnets.Create(ctx, project, plan.Network.ValueString(), body)
	if err != nil {
		addError(&resp.Diagnostics, "Creating the subnet failed", err)
		return
	}
	plan.Project = types.StringValue(project)
	plan.apply(ctx, subnet, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *subnetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state subnetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	subnet, err := r.d.client.Subnets.Get(ctx, state.Project.ValueString(), state.Network.ValueString(), state.ID.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "subnet", err, resp)
		return
	}
	state.apply(ctx, subnet, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *subnetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan subnetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *subnetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state subnetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.d.deleteRetrying(ctx, state.Project.ValueString(), func() error {
		return r.d.client.Subnets.Delete(ctx, state.Project.ValueString(), state.Network.ValueString(), state.ID.ValueString())
	})
	if err != nil {
		addError(&resp.Diagnostics, "Deleting the subnet failed", err)
	}
}

func (r *subnetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "network", "id")
}
