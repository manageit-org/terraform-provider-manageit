package provider

import (
	"context"
	"errors"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

const loadBalancerTimeout = 20 * time.Minute

// lockLB waits for this provider's other changes to the load balancer, then for
// the platform to finish the last one: it takes one change at a time.
func (d *providerData) lockLB(ctx context.Context, project, id string) (func(), error) {
	d.mu.Lock()
	lock := d.loadBalancers[id]
	if lock == nil {
		lock = make(chan struct{}, 1)
		d.loadBalancers[id] = lock
	}
	d.mu.Unlock()

	select {
	case lock <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	unlock := func() { <-lock }
	if _, err := d.client.WaitForLoadBalancerActive(ctx, project, id); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// changeLB runs one change and waits for the load balancer to apply it. done
// runs as soon as the change is accepted, to record it before the wait.
func (d *providerData) changeLB(ctx context.Context, project, id string, change func() error, done func()) error {
	unlock, err := d.lockLB(ctx, project, id)
	if err != nil {
		return err
	}
	defer unlock()
	// A create that keeps conflicting duplicates something: give up sooner.
	retry := d.client.RetryOnConflict
	if done != nil {
		retry = d.retryBusy
	}
	if err := retry(ctx, change); err != nil {
		return err
	}
	if done != nil {
		done()
	}
	_, err = d.client.WaitForLoadBalancerActive(ctx, project, id)
	return err
}

// deleteFromLB removes a part of a load balancer. A load balancer in error can
// still have parts removed.
func (d *providerData) deleteFromLB(ctx context.Context, project, id string, remove func() error) error {
	ctx, cancel := context.WithTimeout(ctx, loadBalancerTimeout)
	defer cancel()
	err := d.changeLB(ctx, project, id, remove, nil)
	var stateErr *manageit.StateError
	if errors.As(err, &stateErr) {
		err = d.client.RetryOnConflict(ctx, remove)
	}
	return d.deleted(ctx, project, err)
}

type loadBalancerResource struct{ base }

func newLoadBalancerResource() resource.Resource {
	return &loadBalancerResource{base{name: "load_balancer"}}
}

type loadBalancerModel struct {
	ID              types.String   `tfsdk:"id"`
	Project         types.String   `tfsdk:"project"`
	Name            types.String   `tfsdk:"name"`
	Description     types.String   `tfsdk:"description"`
	Subnet          types.String   `tfsdk:"subnet"`
	VIPAddress      types.String   `tfsdk:"vip_address"`
	Networks        types.Set      `tfsdk:"networks"`
	Flavor          types.Int64    `tfsdk:"flavor"`
	Cycle           types.String   `tfsdk:"cycle"`
	PublicIPv4      types.Bool     `tfsdk:"public_ipv4"`
	AdminStateUp    types.Bool     `tfsdk:"admin_state_up"`
	PublicIPAddress types.String   `tfsdk:"public_ip_address"`
	CreatedAt       types.String   `tfsdk:"created_at"`
	Timeouts        timeouts.Value `tfsdk:"timeouts"`
}

func (r *loadBalancerResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	kept := func(description string) schema.StringAttribute {
		a := computedString(description)
		a.PlanModifiers = append(a.PlanModifiers, replaceIfSet{})
		return a
	}
	vip := kept("The load balancer's address on its subnet. Chosen by the platform when unset.")
	vip.Validators = []validator.String{canonicalIP}
	publicIPv4 := computedBool("Give the load balancer a public IPv4 address. Its firewall rules do not restrict who can reach it. Changing it replaces the load balancer.")
	publicIPv4.PlanModifiers = append(publicIPv4.PlanModifiers, replaceIfSet{})
	resp.Schema = schema.Schema{
		MarkdownDescription: "A load balancer. Add `manageit_load_balancer_listener`, `_pool`, `_member` and `_health_monitor` to it. New load balancers cannot be ordered yet: the API refuses them for now.",
		Attributes: map[string]schema.Attribute{
			"id":          idAttr(),
			"project":     projectAttr(),
			"name":        nameAttr("Name."),
			"description": textAttr(500),
			"subnet": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Subnet the load balancer's address is taken from. Changing it replaces the load balancer.",
				PlanModifiers:       []planmodifier.String{replaceIfSet{}},
			},
			"vip_address": vip,
			"networks": schema.SetAttribute{
				Optional:            true,
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Further private networks the load balancer has an address on. Changing them replaces it.",
				PlanModifiers:       []planmodifier.Set{setplanmodifier.UseStateForUnknown(), replaceIfSet{}},
			},
			"flavor": schema.Int64Attribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Load balancer plan ID. Changing it replaces the load balancer.",
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown(), replaceIfSet{}},
			},
			"cycle":       kept("Billing cycle, `hourly` (default) or `monthly`. Changing it replaces the load balancer."),
			"public_ipv4": publicIPv4,
			"admin_state_up": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
				MarkdownDescription: "Whether the load balancer passes traffic.",
			},
			"public_ip_address": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Public address, when `public_ipv4` is set.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_at": stableString("Creation time."),
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true}),
		},
	}
}

// apply stores what the API says, apart from the subnet, which only Read fills.
func (m *loadBalancerModel) apply(lb *manageit.LoadBalancer) {
	m.ID = types.StringValue(lb.ID)
	m.Name = types.StringValue(lb.Name)
	m.Description = optString(lb.Description, m.Description)
	m.AdminStateUp = types.BoolValue(lb.AdminStateUp)
	m.VIPAddress = strOrNull(spelled(lb.VIPAddress))
	if m.Flavor.IsNull() || m.Flavor.IsUnknown() {
		m.Flavor = types.Int64Null()
		if lb.Flavor != nil {
			m.Flavor = types.Int64Value(int64(lb.Flavor.ID))
		}
	}
	if m.Cycle.IsNull() || m.Cycle.IsUnknown() {
		m.Cycle = strOrNull(string(lb.BillingCycle))
	}
	if m.PublicIPv4.IsNull() || m.PublicIPv4.IsUnknown() {
		m.PublicIPv4 = types.BoolValue(len(lb.FloatingIPs) > 0)
	}
	if m.Networks.IsNull() || m.Networks.IsUnknown() {
		ids := make([]string, len(lb.Networks))
		for i, n := range lb.Networks {
			ids[i] = n.ID
		}
		m.Networks = stringSet(ids)
	}
	m.PublicIPAddress = types.StringNull()
	if len(lb.FloatingIPs) > 0 {
		m.PublicIPAddress = strOrNull(lb.FloatingIPs[0].Address)
	}
	m.CreatedAt = timeValue(lb.CreatedAt)
}

func (r *loadBalancerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan loadBalancerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	timeout, d := plan.Timeouts.Create(ctx, loadBalancerTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	body := manageit.LoadBalancerCreateRequest{
		Name:         plan.Name.ValueString(),
		Description:  plan.Description.ValueString(),
		Subnet:       plan.Subnet.ValueString(),
		VIPAddress:   plan.VIPAddress.ValueString(),
		AdminStateUp: boolPtr(plan.AdminStateUp),
		Flavor:       int(plan.Flavor.ValueInt64()),
		Cycle:        manageit.BillingCycle(plan.Cycle.ValueString()),
		IPv4:         plan.PublicIPv4.ValueBool(),
	}
	if !plan.Networks.IsUnknown() {
		body.Networks = setStrings(ctx, plan.Networks, &resp.Diagnostics)
	}
	lb, err := r.d.client.LoadBalancers.Create(ctx, project, body)
	if err != nil {
		addError(&resp.Diagnostics, "Creating the load balancer failed", err)
		return
	}
	plan.Project = types.StringValue(project)
	if plan.PublicIPv4.IsUnknown() {
		plan.PublicIPv4 = types.BoolValue(false)
	}
	plan.apply(lb)
	// Saved before waiting, so that a failed one is replaced, not forgotten.
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)

	lb, err = r.d.client.WaitForLoadBalancerActive(ctx, project, lb.ID)
	if err != nil {
		addError(&resp.Diagnostics, "The load balancer did not become active", err)
		return
	}
	plan.apply(lb)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if body.IPv4 && len(lb.FloatingIPs) == 0 {
		resp.Diagnostics.AddError("The load balancer has no public IP",
			"No public IPv4 address could be given to it, most likely because the project's limit of public addresses is reached. "+
				"Free an address and apply again, which replaces the load balancer.")
	}
}

func (r *loadBalancerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state loadBalancerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lb, err := r.d.client.LoadBalancers.Get(ctx, state.Project.ValueString(), state.ID.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "load balancer", err, resp)
		return
	}
	// Filled in for an import, where the API says which it is.
	if state.Subnet.IsNull() && lb.VIPSubnet != nil {
		state.Subnet = types.StringValue(lb.VIPSubnet.ID)
	}
	state.apply(lb)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *loadBalancerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state loadBalancerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, loadBalancerTimeout)
	defer cancel()
	project, id := plan.Project.ValueString(), plan.ID.ValueString()

	if changed(plan.Name, state.Name) || changed(plan.Description, state.Description) || changed(plan.AdminStateUp, state.AdminStateUp) {
		err := r.d.changeLB(ctx, project, id, func() error {
			_, err := r.d.client.LoadBalancers.Update(ctx, project, id, manageit.LoadBalancerUpdateRequest{
				Name:         manageit.Ptr(plan.Name.ValueString()),
				Description:  manageit.Ptr(plan.Description.ValueString()),
				AdminStateUp: boolPtr(plan.AdminStateUp),
			})
			return err
		}, nil)
		if err != nil {
			addError(&resp.Diagnostics, "Updating the load balancer failed", err)
			return
		}
	}
	lb, err := r.d.client.LoadBalancers.Get(ctx, project, id)
	if err != nil {
		addError(&resp.Diagnostics, "Reading the load balancer failed", err)
		return
	}
	address := plan.PublicIPAddress
	plan.apply(lb)
	if !address.IsUnknown() {
		plan.PublicIPAddress = address
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *loadBalancerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state loadBalancerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, loadBalancerTimeout)
	defer cancel()
	project, id := state.Project.ValueString(), state.ID.ValueString()
	// A load balancer refuses while it is changing, for as long as that takes,
	// so the delete is repeated until the timeout and not a number of times.
	var err error
	for {
		err = r.d.client.RetryOnConflict(ctx, func() error {
			return r.d.client.LoadBalancers.Delete(ctx, project, id)
		})
		if !manageit.IsConflict(err) || manageit.IsOutcomeUnknown(err) || ctx.Err() != nil {
			break
		}
	}
	if err := r.d.deleted(ctx, project, err); err != nil {
		addError(&resp.Diagnostics, "Deleting the load balancer failed", err)
	}
}

func (r *loadBalancerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "id")
}
