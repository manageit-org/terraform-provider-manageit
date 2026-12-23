package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

func optionalName() schema.StringAttribute {
	return schema.StringAttribute{
		Optional:            true,
		Computed:            true,
		MarkdownDescription: "Name. Once set it can be changed but not removed.",
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, 255), trimmedValidator{}},
	}
}

func defaultTrue(description string) schema.BoolAttribute {
	return schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true), MarkdownDescription: description}
}

func requiredReplaceString(description string, values ...string) schema.StringAttribute {
	a := parentAttr(description)
	if len(values) > 0 {
		a.Validators = []validator.String{stringvalidator.OneOf(values...)}
	}
	return a
}

func requiredReplaceInt(description string) schema.Int64Attribute {
	return schema.Int64Attribute{
		Required:            true,
		MarkdownDescription: description + " Changing it replaces the resource.",
		Validators:          []validator.Int64{int64validator.Between(1, 65535)},
		PlanModifiers:       []planmodifier.Int64{int64planmodifier.RequiresReplace()},
	}
}

func requiredInt(description string, min, max int64) schema.Int64Attribute {
	return schema.Int64Attribute{Required: true, MarkdownDescription: description, Validators: []validator.Int64{int64validator.Between(min, max)}}
}

func computedInt(description string, validators ...validator.Int64) schema.Int64Attribute {
	return schema.Int64Attribute{
		Optional:            true,
		Computed:            true,
		MarkdownDescription: description,
		Validators:          validators,
		PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
	}
}

func knownString(v types.String) types.String {
	if v.IsUnknown() {
		return types.StringNull()
	}
	return v
}

// duplicate adds the likely cause of a conflict that does not pass.
func duplicate(err error, hint string) error {
	if manageit.IsConflict(err) {
		return fmt.Errorf("%w. %s", err, hint)
	}
	return err
}

// Listener.

type listenerResource struct{ base }

func newListenerResource() resource.Resource {
	return &listenerResource{base{name: "load_balancer_listener"}}
}

type listenerModel struct {
	ID              types.String `tfsdk:"id"`
	Project         types.String `tfsdk:"project"`
	LoadBalancer    types.String `tfsdk:"load_balancer"`
	Name            types.String `tfsdk:"name"`
	Description     types.String `tfsdk:"description"`
	Protocol        types.String `tfsdk:"protocol"`
	ProtocolPort    types.Int64  `tfsdk:"protocol_port"`
	DefaultPool     types.String `tfsdk:"default_pool"`
	ConnectionLimit types.Int64  `tfsdk:"connection_limit"`
	AdminStateUp    types.Bool   `tfsdk:"admin_state_up"`
}

func (r *listenerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A port a load balancer accepts connections on.",
		Attributes: map[string]schema.Attribute{
			"id":            idAttr(),
			"project":       projectAttr(),
			"load_balancer": parentAttr("Load balancer ID."),
			"name":          optionalName(),
			"description":   textAttr(500),
			"protocol":      requiredReplaceString("`HTTP`, `HTTPS`, `TCP`, `UDP`, `TERMINATED_HTTPS` or `SCTP`.", "HTTP", "HTTPS", "TCP", "UDP", "TERMINATED_HTTPS", "SCTP"),
			"protocol_port": requiredReplaceInt("Port."),
			"default_pool": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Pool that receives the connections. Changing it replaces the listener.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"connection_limit": computedInt("Highest number of connections; -1 or unset for no limit.", int64validator.AtLeast(-1)),
			"admin_state_up":   defaultTrue("Whether the listener accepts connections."),
		},
	}
}

func (m *listenerModel) apply(l *manageit.Listener) {
	m.ID = types.StringValue(l.ID)
	m.Name = optString(l.Name, m.Name)
	m.Description = optString(l.Description, m.Description)
	m.Protocol = types.StringValue(l.Protocol)
	m.ProtocolPort = types.Int64Value(int64(l.ProtocolPort))
	m.AdminStateUp = types.BoolValue(l.AdminStateUp)
	switch {
	case l.ConnectionLimit != nil:
		m.ConnectionLimit = types.Int64Value(int64(*l.ConnectionLimit))
	case m.ConnectionLimit.IsUnknown() || m.ConnectionLimit.ValueInt64() != -1:
		m.ConnectionLimit = types.Int64Null()
	}
}

func (r *listenerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan listenerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, loadBalancerTimeout)
	defer cancel()
	plan.Project = types.StringValue(project)
	lb := plan.LoadBalancer.ValueString()

	var listener *manageit.Listener
	err := r.d.changeLB(ctx, project, lb, func() error {
		var err error
		listener, err = r.d.client.Listeners.Create(ctx, project, lb, manageit.ListenerCreateRequest{
			Name:            plan.Name.ValueString(),
			Description:     plan.Description.ValueString(),
			Protocol:        plan.Protocol.ValueString(),
			ProtocolPort:    int(plan.ProtocolPort.ValueInt64()),
			ConnectionLimit: intPtr(plan.ConnectionLimit),
			DefaultPool:     plan.DefaultPool.ValueString(),
			AdminStateUp:    boolPtr(plan.AdminStateUp),
		})
		return err
	}, func() {
		plan.apply(listener)
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	})
	if err != nil {
		addError(&resp.Diagnostics, "Creating the listener failed", duplicate(err, "Another listener may already use this protocol and port."))
	}
}

func (r *listenerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state listenerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	listener, err := r.d.client.Listeners.Get(ctx, state.Project.ValueString(), state.LoadBalancer.ValueString(), state.ID.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "listener", err, resp)
		return
	}
	state.apply(listener)
	state.DefaultPool = strOrNull(listener.DefaultPoolID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *listenerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan listenerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, loadBalancerTimeout)
	defer cancel()
	project, lb, id := plan.Project.ValueString(), plan.LoadBalancer.ValueString(), plan.ID.ValueString()
	body := manageit.ListenerUpdateRequest{
		Description:     manageit.Ptr(plan.Description.ValueString()),
		ConnectionLimit: intPtr(plan.ConnectionLimit),
		AdminStateUp:    boolPtr(plan.AdminStateUp),
	}
	if !plan.Name.IsNull() && !plan.Name.IsUnknown() {
		body.Name = manageit.Ptr(plan.Name.ValueString())
	}
	err := r.d.changeLB(ctx, project, lb, func() error {
		_, err := r.d.client.Listeners.Update(ctx, project, lb, id, body)
		return err
	}, nil)
	if err != nil {
		addError(&resp.Diagnostics, "Updating the listener failed", err)
		return
	}
	if plan.ConnectionLimit.IsUnknown() {
		plan.ConnectionLimit = types.Int64Null()
	}
	plan.Name = knownString(plan.Name)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *listenerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state listenerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, lb := state.Project.ValueString(), state.LoadBalancer.ValueString()
	err := r.d.deleteFromLB(ctx, project, lb, func() error {
		return r.d.client.Listeners.Delete(ctx, project, lb, state.ID.ValueString())
	})
	if err != nil {
		addError(&resp.Diagnostics, "Deleting the listener failed", err)
	}
}

func (r *listenerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "load_balancer", "id")
}

// Pool.

type poolResource struct{ base }

func newPoolResource() resource.Resource { return &poolResource{base{name: "load_balancer_pool"}} }

type poolModel struct {
	ID           types.String `tfsdk:"id"`
	Project      types.String `tfsdk:"project"`
	LoadBalancer types.String `tfsdk:"load_balancer"`
	Name         types.String `tfsdk:"name"`
	Description  types.String `tfsdk:"description"`
	Protocol     types.String `tfsdk:"protocol"`
	Algorithm    types.String `tfsdk:"algorithm"`
	AdminStateUp types.Bool   `tfsdk:"admin_state_up"`
}

func (r *poolResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A set of backends of a load balancer.",
		Attributes: map[string]schema.Attribute{
			"id":            idAttr(),
			"project":       projectAttr(),
			"load_balancer": parentAttr("Load balancer ID."),
			"name":          optionalName(),
			"description":   textAttr(500),
			"protocol":      requiredReplaceString("`HTTP`, `HTTPS`, `TCP`, `UDP`, `PROXY`, `PROXYV2` or `SCTP`.", "HTTP", "HTTPS", "TCP", "UDP", "PROXY", "PROXYV2", "SCTP"),
			"algorithm": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "`ROUND_ROBIN`, `LEAST_CONNECTIONS`, `SOURCE_IP` or `SOURCE_IP_PORT`.",
				Validators:          []validator.String{stringvalidator.OneOf("ROUND_ROBIN", "LEAST_CONNECTIONS", "SOURCE_IP", "SOURCE_IP_PORT")},
			},
			"admin_state_up": defaultTrue("Whether the pool passes traffic."),
		},
	}
}

func (m *poolModel) apply(p *manageit.Pool) {
	m.ID = types.StringValue(p.ID)
	m.Name = optString(p.Name, m.Name)
	m.Description = optString(p.Description, m.Description)
	m.Protocol = types.StringValue(p.Protocol)
	m.Algorithm = types.StringValue(p.Algorithm)
	m.AdminStateUp = types.BoolValue(p.AdminStateUp)
}

func (r *poolResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan poolModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, loadBalancerTimeout)
	defer cancel()
	plan.Project = types.StringValue(project)
	lb := plan.LoadBalancer.ValueString()

	var pool *manageit.Pool
	err := r.d.changeLB(ctx, project, lb, func() error {
		var err error
		pool, err = r.d.client.Pools.Create(ctx, project, lb, manageit.PoolCreateRequest{
			Name:         plan.Name.ValueString(),
			Description:  plan.Description.ValueString(),
			Protocol:     plan.Protocol.ValueString(),
			Algorithm:    plan.Algorithm.ValueString(),
			AdminStateUp: boolPtr(plan.AdminStateUp),
		})
		return err
	}, func() {
		plan.apply(pool)
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	})
	if err != nil {
		addError(&resp.Diagnostics, "Creating the pool failed", err)
	}
}

func (r *poolResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state poolModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pool, err := r.d.client.Pools.Get(ctx, state.Project.ValueString(), state.LoadBalancer.ValueString(), state.ID.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "pool", err, resp)
		return
	}
	state.apply(pool)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *poolResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan poolModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, loadBalancerTimeout)
	defer cancel()
	project, lb, id := plan.Project.ValueString(), plan.LoadBalancer.ValueString(), plan.ID.ValueString()
	body := manageit.PoolUpdateRequest{
		Description:  manageit.Ptr(plan.Description.ValueString()),
		Algorithm:    manageit.Ptr(plan.Algorithm.ValueString()),
		AdminStateUp: boolPtr(plan.AdminStateUp),
	}
	if !plan.Name.IsNull() && !plan.Name.IsUnknown() {
		body.Name = manageit.Ptr(plan.Name.ValueString())
	}
	err := r.d.changeLB(ctx, project, lb, func() error {
		_, err := r.d.client.Pools.Update(ctx, project, lb, id, body)
		return err
	}, nil)
	if err != nil {
		addError(&resp.Diagnostics, "Updating the pool failed", err)
		return
	}
	plan.Name = knownString(plan.Name)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *poolResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state poolModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, lb := state.Project.ValueString(), state.LoadBalancer.ValueString()
	err := r.d.deleteFromLB(ctx, project, lb, func() error {
		return r.d.client.Pools.Delete(ctx, project, lb, state.ID.ValueString())
	})
	if err != nil {
		addError(&resp.Diagnostics, "Deleting the pool failed", err)
	}
}

func (r *poolResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "load_balancer", "id")
}

// Member.

type memberResource struct{ base }

func newMemberResource() resource.Resource {
	return &memberResource{base{name: "load_balancer_member"}}
}

type memberModel struct {
	ID           types.String `tfsdk:"id"`
	Project      types.String `tfsdk:"project"`
	LoadBalancer types.String `tfsdk:"load_balancer"`
	Pool         types.String `tfsdk:"pool"`
	Name         types.String `tfsdk:"name"`
	Address      types.String `tfsdk:"address"`
	ProtocolPort types.Int64  `tfsdk:"protocol_port"`
	Subnet       types.String `tfsdk:"subnet"`
	Weight       types.Int64  `tfsdk:"weight"`
	Backup       types.Bool   `tfsdk:"backup"`
	AdminStateUp types.Bool   `tfsdk:"admin_state_up"`
}

func (r *memberResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	address := parentAttr("IP address of the backend.")
	address.Validators = []validator.String{canonicalIP}
	resp.Schema = schema.Schema{
		MarkdownDescription: "One backend of a pool.",
		Attributes: map[string]schema.Attribute{
			"id":            idAttr(),
			"project":       projectAttr(),
			"load_balancer": parentAttr("Load balancer ID."),
			"pool":          parentAttr("Pool ID."),
			"name":          optionalName(),
			"address":       address,
			"protocol_port": requiredReplaceInt("Port of the backend."),
			"subnet": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Subnet the address is on. Changing it replaces the member.",
				PlanModifiers:       []planmodifier.String{replaceIfSet{}},
			},
			"weight": computedInt("Share of the connections, 0 to 256.", int64validator.Between(0, 256)),
			"backup": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
				MarkdownDescription: "Use only when no other member is healthy.",
			},
			"admin_state_up": defaultTrue("Whether the member receives connections."),
		},
	}
}

func (m *memberModel) apply(v *manageit.Member) {
	m.ID = types.StringValue(v.ID)
	m.Name = optString(v.Name, m.Name)
	m.Address = types.StringValue(spelled(v.Address))
	m.ProtocolPort = types.Int64Value(int64(v.ProtocolPort))
	m.Weight = types.Int64Value(int64(v.Weight))
	m.Backup = types.BoolValue(v.Backup)
	m.AdminStateUp = types.BoolValue(v.AdminStateUp)
}

func (r *memberResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan memberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, loadBalancerTimeout)
	defer cancel()
	plan.Project = types.StringValue(project)
	lb := plan.LoadBalancer.ValueString()

	var member *manageit.Member
	err := r.d.changeLB(ctx, project, lb, func() error {
		var err error
		member, err = r.d.client.Members.Create(ctx, project, lb, plan.Pool.ValueString(), manageit.MemberCreateRequest{
			Name:         plan.Name.ValueString(),
			Address:      plan.Address.ValueString(),
			ProtocolPort: int(plan.ProtocolPort.ValueInt64()),
			Weight:       intPtr(plan.Weight),
			Subnet:       plan.Subnet.ValueString(),
			Backup:       plan.Backup.ValueBool(),
			AdminStateUp: boolPtr(plan.AdminStateUp),
		})
		return err
	}, func() {
		plan.apply(member)
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	})
	if err != nil {
		addError(&resp.Diagnostics, "Adding the member failed", duplicate(err, "The address and port may already be a member of the pool."))
	}
}

func (r *memberResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state memberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	member, err := r.d.client.Members.Get(ctx, state.Project.ValueString(), state.LoadBalancer.ValueString(), state.Pool.ValueString(), state.ID.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "member", err, resp)
		return
	}
	// Filled in for an import, where the API says which it is.
	if state.Subnet.IsNull() && member.Subnet != nil {
		state.Subnet = types.StringValue(member.Subnet.ID)
	}
	state.apply(member)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *memberResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state memberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, loadBalancerTimeout)
	defer cancel()
	project, lb, pool, id := plan.Project.ValueString(), plan.LoadBalancer.ValueString(), plan.Pool.ValueString(), plan.ID.ValueString()
	body := manageit.MemberUpdateRequest{
		Weight:       intPtr(plan.Weight),
		Backup:       boolPtr(plan.Backup),
		AdminStateUp: boolPtr(plan.AdminStateUp),
	}
	if changed(plan.Name, state.Name) && !plan.Name.IsUnknown() {
		body.Name = manageit.Ptr(plan.Name.ValueString())
	}
	// An imported member's subnet is only recorded.
	if changed(plan.Name, state.Name) || changed(plan.Weight, state.Weight) || changed(plan.Backup, state.Backup) || changed(plan.AdminStateUp, state.AdminStateUp) {
		err := r.d.changeLB(ctx, project, lb, func() error {
			_, err := r.d.client.Members.Update(ctx, project, lb, pool, id, body)
			return err
		}, nil)
		if err != nil {
			addError(&resp.Diagnostics, "Updating the member failed", err)
			return
		}
	}
	plan.Name = knownString(plan.Name)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *memberResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state memberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, lb := state.Project.ValueString(), state.LoadBalancer.ValueString()
	err := r.d.deleteFromLB(ctx, project, lb, func() error {
		return r.d.client.Members.Delete(ctx, project, lb, state.Pool.ValueString(), state.ID.ValueString())
	})
	if err != nil {
		addError(&resp.Diagnostics, "Removing the member failed", err)
	}
}

func (r *memberResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "load_balancer", "pool", "id")
}

// Health monitor.

type healthMonitorResource struct{ base }

func newHealthMonitorResource() resource.Resource {
	return &healthMonitorResource{base{name: "load_balancer_health_monitor"}}
}

type healthMonitorModel struct {
	ID             types.String `tfsdk:"id"`
	Project        types.String `tfsdk:"project"`
	LoadBalancer   types.String `tfsdk:"load_balancer"`
	Pool           types.String `tfsdk:"pool"`
	Name           types.String `tfsdk:"name"`
	Type           types.String `tfsdk:"type"`
	Delay          types.Int64  `tfsdk:"delay"`
	Timeout        types.Int64  `tfsdk:"timeout"`
	MaxRetries     types.Int64  `tfsdk:"max_retries"`
	MaxRetriesDown types.Int64  `tfsdk:"max_retries_down"`
	HTTPMethod     types.String `tfsdk:"http_method"`
	URLPath        types.String `tfsdk:"url_path"`
	ExpectedCodes  types.String `tfsdk:"expected_codes"`
	AdminStateUp   types.Bool   `tfsdk:"admin_state_up"`
}

func (r *healthMonitorResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The health check of a pool, of which there is at most one.",
		Attributes: map[string]schema.Attribute{
			"id":               idAttr(),
			"project":          projectAttr(),
			"load_balancer":    parentAttr("Load balancer ID."),
			"pool":             parentAttr("Pool ID."),
			"name":             optionalName(),
			"type":             requiredReplaceString("`HTTP`, `HTTPS`, `PING`, `SCTP`, `TCP`, `TLS-HELLO` or `UDP-CONNECT`.", "HTTP", "HTTPS", "PING", "SCTP", "TCP", "TLS-HELLO", "UDP-CONNECT"),
			"delay":            requiredInt("Seconds between checks.", 1, 86400),
			"timeout":          requiredInt("Seconds to wait for an answer.", 1, 86400),
			"max_retries":      requiredInt("Successes before a member is healthy.", 1, 10),
			"max_retries_down": computedInt("Failures before a member is unhealthy.", int64validator.Between(1, 10)),
			"http_method":      computedString("HTTP and HTTPS checks only."),
			"url_path":         computedString("HTTP and HTTPS checks only."),
			"expected_codes":   computedString("HTTP and HTTPS checks only, such as `200` or `200-299`."),
			"admin_state_up":   defaultTrue("Whether the check runs."),
		},
	}
}

func (m *healthMonitorModel) apply(h *manageit.HealthMonitor) {
	m.ID = types.StringValue(h.ID)
	m.Name = optString(h.Name, m.Name)
	m.Type = types.StringValue(h.Type)
	m.Delay = types.Int64Value(int64(h.Delay))
	m.Timeout = types.Int64Value(int64(h.Timeout))
	m.MaxRetries = types.Int64Value(int64(h.MaxRetries))
	m.MaxRetriesDown = types.Int64Null()
	if h.MaxRetriesDown > 0 {
		m.MaxRetriesDown = types.Int64Value(int64(h.MaxRetriesDown))
	}
	m.HTTPMethod = strOrNull(h.HTTPMethod)
	m.URLPath = strOrNull(h.URLPath)
	m.ExpectedCodes = strOrNull(h.ExpectedCodes)
	m.AdminStateUp = types.BoolValue(h.AdminStateUp)
}

func (r *healthMonitorResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan healthMonitorModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, loadBalancerTimeout)
	defer cancel()
	plan.Project = types.StringValue(project)
	lb, pool := plan.LoadBalancer.ValueString(), plan.Pool.ValueString()

	// Asked first: the platform answers a second monitor with a conflict, which
	// is otherwise taken for a busy load balancer.
	if _, err := r.d.client.HealthMonitors.Get(ctx, project, lb, pool); err == nil {
		resp.Diagnostics.AddError("Creating the health monitor failed", "The pool already has a health monitor. Import it instead.")
		return
	}

	var monitor *manageit.HealthMonitor
	err := r.d.changeLB(ctx, project, lb, func() error {
		var err error
		monitor, err = r.d.client.HealthMonitors.Create(ctx, project, lb, pool, manageit.HealthMonitorCreateRequest{
			Name:           plan.Name.ValueString(),
			Type:           plan.Type.ValueString(),
			Delay:          int(plan.Delay.ValueInt64()),
			Timeout:        int(plan.Timeout.ValueInt64()),
			MaxRetries:     int(plan.MaxRetries.ValueInt64()),
			MaxRetriesDown: int(plan.MaxRetriesDown.ValueInt64()),
			HTTPMethod:     plan.HTTPMethod.ValueString(),
			URLPath:        plan.URLPath.ValueString(),
			ExpectedCodes:  plan.ExpectedCodes.ValueString(),
			AdminStateUp:   boolPtr(plan.AdminStateUp),
		})
		return err
	}, func() {
		plan.apply(monitor)
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	})
	if err != nil {
		addError(&resp.Diagnostics, "Creating the health monitor failed", err)
	}
}

func (r *healthMonitorResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state healthMonitorModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	monitor, err := r.d.client.HealthMonitors.Get(ctx, state.Project.ValueString(), state.LoadBalancer.ValueString(), state.Pool.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "health monitor", err, resp)
		return
	}
	state.apply(monitor)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *healthMonitorResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan healthMonitorModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, loadBalancerTimeout)
	defer cancel()
	project, lb, pool := plan.Project.ValueString(), plan.LoadBalancer.ValueString(), plan.Pool.ValueString()
	text := func(v types.String) *string {
		if v.IsNull() || v.IsUnknown() {
			return nil
		}
		return manageit.Ptr(v.ValueString())
	}
	body := manageit.HealthMonitorUpdateRequest{
		Name:           text(plan.Name),
		Delay:          intPtr(plan.Delay),
		Timeout:        intPtr(plan.Timeout),
		MaxRetries:     intPtr(plan.MaxRetries),
		MaxRetriesDown: intPtr(plan.MaxRetriesDown),
		HTTPMethod:     text(plan.HTTPMethod),
		URLPath:        text(plan.URLPath),
		ExpectedCodes:  text(plan.ExpectedCodes),
		AdminStateUp:   boolPtr(plan.AdminStateUp),
	}
	err := r.d.changeLB(ctx, project, lb, func() error {
		_, err := r.d.client.HealthMonitors.Update(ctx, project, lb, pool, body)
		return err
	}, nil)
	if err != nil {
		addError(&resp.Diagnostics, "Updating the health monitor failed", err)
		return
	}
	plan.HTTPMethod, plan.URLPath, plan.ExpectedCodes = knownString(plan.HTTPMethod), knownString(plan.URLPath), knownString(plan.ExpectedCodes)
	if plan.MaxRetriesDown.IsUnknown() {
		plan.MaxRetriesDown = types.Int64Null()
	}
	plan.Name = knownString(plan.Name)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *healthMonitorResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state healthMonitorModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, lb := state.Project.ValueString(), state.LoadBalancer.ValueString()
	err := r.d.deleteFromLB(ctx, project, lb, func() error {
		return r.d.client.HealthMonitors.Delete(ctx, project, lb, state.Pool.ValueString())
	})
	if err != nil {
		addError(&resp.Diagnostics, "Deleting the health monitor failed", err)
	}
}

func (r *healthMonitorResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "load_balancer", "pool")
}
