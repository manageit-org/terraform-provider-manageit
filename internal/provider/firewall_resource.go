package provider

import (
	"context"
	"net/netip"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

type firewallResource struct{ base }

func newFirewallResource() resource.Resource { return &firewallResource{base{name: "firewall"}} }

type firewallModel struct {
	ID          types.String `tfsdk:"id"`
	Project     types.String `tfsdk:"project"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

func (r *firewallResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	name := nameAttr("Name, at least 3 characters. Keep it unique within the project.")
	name.Validators = append(name.Validators, stringvalidator.UTF8LengthAtLeast(3))
	resp.Schema = schema.Schema{
		MarkdownDescription: "A firewall (security group). A new one allows all outbound and no inbound traffic; add rules with `manageit_firewall_rule`.",
		Attributes: map[string]schema.Attribute{
			"id":          idAttr(),
			"project":     projectAttr(),
			"name":        name,
			"description": textAttr(500),
			"created_at":  stableString("Creation time."),
		},
	}
}

func (m *firewallModel) apply(g *manageit.SecurityGroup) {
	m.ID = types.StringValue(g.ID)
	m.Name = types.StringValue(g.Name)
	m.Description = optString(g.Description, m.Description)
	m.CreatedAt = timeValue(g.CreatedAt)
}

func (r *firewallResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan firewallModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	group, err := r.d.client.SecurityGroups.Create(ctx, project, manageit.SecurityGroupCreateRequest{
		Name:        plan.Name.ValueString(),
		Description: plan.Description.ValueString(),
	})
	if err != nil {
		addError(&resp.Diagnostics, "Creating the firewall failed", err)
		return
	}
	plan.Project = types.StringValue(project)
	plan.apply(group)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *firewallResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state firewallModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	group, err := r.d.client.SecurityGroups.Get(ctx, state.Project.ValueString(), state.ID.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "firewall", err, resp)
		return
	}
	state.apply(group)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *firewallResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state firewallModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var body manageit.SecurityGroupUpdateRequest
	if changed(plan.Name, state.Name) {
		body.Name = manageit.Ptr(plan.Name.ValueString())
	}
	if changed(plan.Description, state.Description) {
		body.Description = manageit.Ptr(plan.Description.ValueString())
	}
	if body != (manageit.SecurityGroupUpdateRequest{}) {
		if _, err := r.d.client.SecurityGroups.Update(ctx, plan.Project.ValueString(), plan.ID.ValueString(), body); err != nil {
			addError(&resp.Diagnostics, "Updating the firewall failed", err)
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *firewallResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state firewallModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.d.deleteRetrying(ctx, state.Project.ValueString(), func() error {
		return r.d.client.SecurityGroups.Delete(ctx, state.Project.ValueString(), state.ID.ValueString())
	})
	if err != nil {
		addError(&resp.Diagnostics, "Deleting the firewall failed", err)
	}
}

func (r *firewallResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "id")
}

// Rules.

type firewallRuleResource struct{ base }

func newFirewallRuleResource() resource.Resource {
	return &firewallRuleResource{base{name: "firewall_rule"}}
}

type firewallRuleModel struct {
	ID             types.String `tfsdk:"id"`
	Project        types.String `tfsdk:"project"`
	Firewall       types.String `tfsdk:"firewall"`
	Direction      types.String `tfsdk:"direction"`
	EtherType      types.String `tfsdk:"ethertype"`
	Protocol       types.String `tfsdk:"protocol"`
	PortRangeMin   types.Int64  `tfsdk:"port_range_min"`
	PortRangeMax   types.Int64  `tfsdk:"port_range_max"`
	RemoteIPPrefix types.String `tfsdk:"remote_ip_prefix"`
	RemoteGroup    types.String `tfsdk:"remote_group"`
	Description    types.String `tfsdk:"description"`
}

func ruleString(description string, validators ...validator.String) schema.StringAttribute {
	return schema.StringAttribute{
		Optional:            true,
		MarkdownDescription: description,
		Validators:          validators,
	}
}

func portAttr(description string) schema.Int64Attribute {
	return schema.Int64Attribute{
		Optional:            true,
		MarkdownDescription: description,
		Validators:          []validator.Int64{int64validator.Between(1, 65535)},
	}
}

func (r *firewallRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := textAttr(500)
	description.PlanModifiers = []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "One rule of a firewall. Rules cannot be changed, only replaced. Every new firewall already has the rules that allow all outbound traffic.",
		Attributes: map[string]schema.Attribute{
			"id":       idAttr(),
			"project":  projectAttr(),
			"firewall": parentAttr("Firewall ID."),
			"direction": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "`ingress` or `egress`.",
				Validators:          []validator.String{stringvalidator.OneOf("ingress", "egress")},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"ethertype": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("IPv4"),
				MarkdownDescription: "`IPv4` (default) or `IPv6`.",
				Validators:          []validator.String{stringvalidator.OneOf("IPv4", "IPv6")},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"protocol":         ruleString("`tcp`, `udp`, `icmp`, `icmpv6` or `any`. Unset means any.", stringvalidator.OneOf("tcp", "udp", "icmp", "icmpv6", "any")),
			"port_range_min":   portAttr("First port."),
			"port_range_max":   portAttr("Last port."),
			"remote_ip_prefix": ruleString("Address range the rule applies to, such as `203.0.113.0/24`."),
			"remote_group":     ruleString("ID of a firewall of this project: the rule applies to the servers that have it. Excludes `remote_ip_prefix`."),
			"description":      description,
		},
	}
}

// The platform stores some rules in another spelling: "any" as no protocol,
// ICMP over IPv6 as "ipv6-icmp" and every port as no port range.
func sameProtocol(a, b, etherType string) bool {
	normal := func(p string) string {
		switch {
		case p == "any":
			return ""
		case etherType == "IPv6" && (p == "icmp" || p == "ipv6-icmp"):
			return "icmpv6"
		}
		return p
	}
	return normal(a) == normal(b)
}

func allPorts(m firewallRuleModel) bool {
	return m.PortRangeMin.IsNull() && m.PortRangeMax.IsNull() ||
		m.PortRangeMin.ValueInt64() == 1 && m.PortRangeMax.ValueInt64() == 65535
}

// ModifyPlan replaces the rule when what it allows changes, not when only the
// spelling does, as after an import. A rule is never updated, so every attribute
// of it needs a modifier or a case here.
func (r *firewallRuleResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state firewallRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.Protocol.IsUnknown() || !sameProtocol(plan.Protocol.ValueString(), state.Protocol.ValueString(), plan.EtherType.ValueString()) {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("protocol"))
	}
	samePorts := plan.PortRangeMin.Equal(state.PortRangeMin) && plan.PortRangeMax.Equal(state.PortRangeMax)
	if !samePorts && (!allPorts(plan) || !allPorts(state)) {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("port_range_min"), path.Root("port_range_max"))
	}
	if !plan.RemoteIPPrefix.Equal(state.RemoteIPPrefix) && !samePrefix(plan.RemoteIPPrefix.ValueString(), state.RemoteIPPrefix.ValueString()) {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("remote_ip_prefix"))
	}
	if !plan.RemoteGroup.Equal(state.RemoteGroup) {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("remote_group"))
	}
}

func (r *firewallRuleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m firewallRuleModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if !m.RemoteIPPrefix.IsNull() && !m.RemoteGroup.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("remote_group"), "Conflicting source", "Set remote_ip_prefix or remote_group, not both.")
	}
	if !m.PortRangeMin.IsUnknown() && !m.PortRangeMax.IsUnknown() && m.PortRangeMin.IsNull() != m.PortRangeMax.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("port_range_min"), "Incomplete port range", "Set both port_range_min and port_range_max, or neither.")
	}
}

// samePrefix compares address ranges as the platform stores them, where a bare
// address is a range of one.
func samePrefix(a, b string) bool {
	parse := func(s string) (netip.Prefix, bool) {
		if !strings.Contains(s, "/") {
			addr, err := netip.ParseAddr(s)
			if err != nil {
				return netip.Prefix{}, false
			}
			return netip.PrefixFrom(addr, addr.BitLen()), true
		}
		p, err := netip.ParsePrefix(s)
		return p.Masked(), err == nil
	}
	pa, okA := parse(a)
	pb, okB := parse(b)
	return okA && okB && pa == pb
}

func (m *firewallRuleModel) apply(rule *manageit.SecurityGroupRule) {
	m.ID = types.StringValue(rule.ID)
	m.Direction = types.StringValue(rule.Direction)
	m.EtherType = types.StringValue(rule.EtherType)

	// A spelling that means the same is kept.
	if m.Protocol.IsNull() || m.Protocol.IsUnknown() || !sameProtocol(m.Protocol.ValueString(), rule.Protocol, rule.EtherType) {
		m.Protocol = strOrNull(rule.Protocol)
		if rule.Protocol == "ipv6-icmp" {
			m.Protocol = types.StringValue("icmpv6")
		}
	}

	// A range of every port comes back empty.
	if rule.PortRangeMin != nil || rule.PortRangeMax != nil || m.PortRangeMin.IsNull() || !allPorts(*m) {
		m.PortRangeMin, m.PortRangeMax = types.Int64Null(), types.Int64Null()
		if rule.PortRangeMin != nil {
			m.PortRangeMin = types.Int64Value(int64(*rule.PortRangeMin))
		}
		if rule.PortRangeMax != nil {
			m.PortRangeMax = types.Int64Value(int64(*rule.PortRangeMax))
		}
	}

	if m.RemoteIPPrefix.IsNull() || m.RemoteIPPrefix.IsUnknown() || !samePrefix(m.RemoteIPPrefix.ValueString(), rule.RemoteIPPrefix) {
		m.RemoteIPPrefix = strOrNull(rule.RemoteIPPrefix)
	}
	// A rule cannot change, so a source firewall the answer leaves out is still
	// the one it was made with.
	if rule.RemoteGroup != nil {
		m.RemoteGroup = types.StringValue(rule.RemoteGroup.ID)
	} else if m.RemoteGroup.IsUnknown() {
		m.RemoteGroup = types.StringNull()
	}
	m.Description = optString(rule.Description, m.Description)
}

func (r *firewallRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan firewallRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	var rule *manageit.SecurityGroupRule
	err := r.d.retryBusy(ctx, func() error {
		var err error
		rule, err = r.d.client.SecurityGroups.CreateRule(ctx, project, plan.Firewall.ValueString(), manageit.SecurityGroupRuleCreateRequest{
			Direction:      plan.Direction.ValueString(),
			EtherType:      plan.EtherType.ValueString(),
			Protocol:       plan.Protocol.ValueString(),
			PortRangeMin:   intPtr(plan.PortRangeMin),
			PortRangeMax:   intPtr(plan.PortRangeMax),
			RemoteIPPrefix: plan.RemoteIPPrefix.ValueString(),
			RemoteGroup:    plan.RemoteGroup.ValueString(),
			Description:    plan.Description.ValueString(),
		})
		return err
	})
	if err != nil {
		detail := explain(err)
		if manageit.IsConflict(err) {
			detail += "\n\nThe firewall may already have this rule; a new firewall already allows all outbound traffic."
		}
		resp.Diagnostics.AddError("Creating the firewall rule failed", detail)
		return
	}
	plan.Project = types.StringValue(project)
	plan.apply(rule)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *firewallRuleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state firewallRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	rule, err := r.d.client.SecurityGroups.GetRule(ctx, state.Project.ValueString(), state.Firewall.ValueString(), state.ID.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "firewall rule", err, resp)
		return
	}
	state.apply(rule)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *firewallRuleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan firewallRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *firewallRuleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state firewallRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.d.deleteRetrying(ctx, state.Project.ValueString(), func() error {
		return r.d.client.SecurityGroups.DeleteRule(ctx, state.Project.ValueString(), state.Firewall.ValueString(), state.ID.ValueString())
	})
	if err != nil {
		addError(&resp.Diagnostics, "Deleting the firewall rule failed", err)
	}
}

func (r *firewallRuleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "firewall", "id")
}
