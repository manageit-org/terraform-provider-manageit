package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

type floatingIPResource struct{ base }

func newFloatingIPResource() resource.Resource { return &floatingIPResource{base{name: "floating_ip"}} }

type floatingIPModel struct {
	ID                 types.String `tfsdk:"id"`
	Project            types.String `tfsdk:"project"`
	Description        types.String `tfsdk:"description"`
	DeletionProtection types.Bool   `tfsdk:"deletion_protection"`
	Address            types.String `tfsdk:"address"`
	CreatedAt          types.String `tfsdk:"created_at"`
}

func (r *floatingIPResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := textAttr(500)
	description.MarkdownDescription = "Description. It cannot be changed: that would mean releasing the address."
	resp.Schema = schema.Schema{
		MarkdownDescription: "A reserved public IPv4 address, billed while allocated. Deleting the server it is on releases it, so detach it with `manageit_floating_ip_association` rather than deleting that server in the dashboard.",
		Attributes: map[string]schema.Attribute{
			"id":                  idAttr(),
			"project":             projectAttr(),
			"description":         description,
			"deletion_protection": protectionAttr("address"),
			"address":             stableString("The IPv4 address."),
			"created_at":          stableString("Creation time."),
		},
	}
}

func (r *floatingIPResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() {
		return
	}
	var state floatingIPModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if req.Plan.Raw.IsNull() {
		protect(state.DeletionProtection, "address", &resp.Diagnostics)
		return
	}
	var plan floatingIPModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !plan.Project.Equal(state.Project) {
		if !protect(state.DeletionProtection, "address", &resp.Diagnostics) {
			resp.Diagnostics.AddWarning("The public address will change",
				fmt.Sprintf("%s is released and another address is allocated.", state.Address.ValueString()))
		}
		return
	}
	if !plan.Description.Equal(state.Description) {
		resp.Diagnostics.AddAttributeError(path.Root("description"), "The description cannot be changed",
			"Changing it would release "+state.Address.ValueString()+" and allocate another address. Keep the old description.")
	}
}

func (m *floatingIPModel) apply(ip *manageit.FloatingIP) {
	m.ID = types.StringValue(ip.ID)
	m.Description = optString(ip.Description, m.Description)
	m.Address = types.StringValue(ip.Address)
	m.CreatedAt = timeValue(ip.CreatedAt)
}

func (r *floatingIPResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan floatingIPModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	ip, err := r.d.client.FloatingIPs.Create(ctx, project, manageit.FloatingIPCreateRequest{Description: plan.Description.ValueString()})
	if err != nil {
		addError(&resp.Diagnostics, "Allocating the public IP failed", err)
		return
	}
	plan.Project = types.StringValue(project)
	plan.apply(ip)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *floatingIPResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state floatingIPModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ip, err := r.d.client.FloatingIPs.Get(ctx, state.Project.ValueString(), state.ID.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "public IP", err, resp)
		return
	}
	state.apply(ip)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update only records deletion_protection.
func (r *floatingIPResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan floatingIPModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *floatingIPResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state floatingIPModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || protect(state.DeletionProtection, "address", &resp.Diagnostics) {
		return
	}
	err := r.d.deleteRetrying(ctx, state.Project.ValueString(), func() error {
		return r.d.client.FloatingIPs.Delete(ctx, state.Project.ValueString(), state.ID.ValueString())
	})
	if err != nil {
		addError(&resp.Diagnostics, "Releasing the public IP failed", err)
	}
}

func (r *floatingIPResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "id")
}

// Association.

const associationTimeout = 5 * time.Minute

type floatingIPAssociationResource struct{ base }

func newFloatingIPAssociationResource() resource.Resource {
	return &floatingIPAssociationResource{base{name: "floating_ip_association"}}
}

type associationModel struct {
	ID         types.String `tfsdk:"id"`
	Project    types.String `tfsdk:"project"`
	FloatingIP types.String `tfsdk:"floating_ip"`
	Server     types.String `tfsdk:"server"`
	Network    types.String `tfsdk:"network"`
}

func (r *floatingIPAssociationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Puts a reserved public IP on a server's private network interface. The network's subnet must be attached to a router with `external_gateway = true`. " +
			"An address that is in use is never moved, and no address is ever released.",
		Attributes: map[string]schema.Attribute{
			"id":          idAttr(),
			"project":     projectAttr(),
			"floating_ip": parentAttr("Public IP ID."),
			"server":      parentAttr("Server ID."),
			"network":     parentAttr("ID of the server's private network to use."),
		},
	}
}

func holds(server *manageit.Server, floatingIP string) (manageit.FloatingIP, bool) {
	for _, ip := range server.FloatingIPs {
		if ip.ID == floatingIP {
			return ip, true
		}
	}
	return manageit.FloatingIP{}, false
}

func usedBy(ip *manageit.FloatingIP) string {
	switch {
	case ip.Server != nil:
		return " by server " + ip.Server.ID
	case ip.LoadBalancer != nil:
		return " by load balancer " + ip.LoadBalancer.ID
	}
	return ""
}

func addressOn(server *manageit.Server, network string) string {
	for _, n := range server.Networks {
		if n.ID == network {
			return n.IPAddress
		}
	}
	return ""
}

// portWith returns the one port of the server that has the address.
func portWith(server *manageit.Server, address string) (string, bool) {
	var found []string
	for _, port := range server.Ports {
		for _, fixed := range port.FixedIPs {
			if address != "" && fixed.IPAddress == address {
				found = append(found, port.ID)
				break
			}
		}
	}
	if len(found) != 1 {
		return "", false
	}
	return found[0], true
}

// locate reads the address and reports whether it is on the server. An API that
// does not yet say where an address is is asked through the server's list.
func (r *floatingIPAssociationResource) locate(ctx context.Context, m associationModel) (*manageit.FloatingIP, *manageit.Server, bool, error) {
	project := m.Project.ValueString()
	ip, err := r.d.client.FloatingIPs.Get(ctx, project, m.FloatingIP.ValueString())
	if err != nil {
		return nil, nil, false, err
	}
	server, err := r.d.client.Servers.Get(ctx, project, m.Server.ValueString())
	if err != nil {
		return nil, nil, false, err
	}
	_, here := holds(server, ip.ID)
	if ip.Server != nil {
		here = ip.Server.ID == server.ID
	}
	return ip, server, here, nil
}

func (r *floatingIPAssociationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan associationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, associationTimeout)
	defer cancel()
	ipID, serverID, network := plan.FloatingIP.ValueString(), plan.Server.ValueString(), plan.Network.ValueString()
	const summary = "Associating the public IP failed"

	ip, err := r.d.client.FloatingIPs.Get(ctx, project, ipID)
	if err != nil {
		addError(&resp.Diagnostics, summary, err)
		return
	}
	server, err := r.d.client.Servers.Get(ctx, project, serverID)
	if err != nil {
		addError(&resp.Diagnostics, summary, err)
		return
	}

	_, here := holds(server, ipID)
	if ip.Server != nil {
		here = ip.Server.ID == serverID
	}
	switch {
	case here && ip.FixedIPAddress != addressOn(server, network):
		resp.Diagnostics.AddError(summary, "The address is already on another interface of this server. Detach it first.")
		return
	case !here && (ip.FixedIPAddress != "" || ip.Server != nil || ip.LoadBalancer != nil):
		resp.Diagnostics.AddError(summary, "The address "+ip.Address+" is in use"+usedBy(ip)+". Detach it first; it is not moved automatically.")
		return
	}

	plan.Project, plan.ID = types.StringValue(project), plan.FloatingIP
	if !here {
		// The interface can take a moment to show after the server is created.
		var port string
		err := r.d.wait(ctx, func() (bool, error) {
			if server, err = r.d.client.Servers.Get(ctx, project, serverID); err != nil {
				return false, err
			}
			address := addressOn(server, network)
			if address == "" {
				for _, n := range server.Networks {
					if n.ID == network {
						return false, nil
					}
				}
				return false, fmt.Errorf("the server is not on network %s", network)
			}
			var ok bool
			port, ok = portWith(server, address)
			return ok, nil
		})
		if err != nil {
			addError(&resp.Diagnostics, summary, err)
			return
		}
		if err := r.attach(ctx, project, serverID, ipID, port); err != nil {
			addError(&resp.Diagnostics, summary, err)
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// attach retries what was refused without being done: a rate limit, or a server
// that is busy for a moment.
func (r *floatingIPAssociationResource) attach(ctx context.Context, project, server, floatingIP, port string) error {
	for attempt := 1; ; attempt++ {
		err := r.d.retryBusy(ctx, func() error {
			return r.d.api.attachFloatingIPToPort(ctx, project, server, floatingIP, port)
		})
		var apiErr *manageit.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests || attempt >= 10 {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), err)
		case <-time.After(max(apiErr.RetryAfter, r.d.poll)):
		}
	}
}

func (r *floatingIPAssociationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state associationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ip, server, here, err := r.locate(ctx, state)
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "association", err, resp)
		return
	}
	if !here {
		resp.State.RemoveResource(ctx)
		return
	}
	if state.Network.IsNull() {
		for _, n := range server.Networks {
			if n.IPAddress != "" && n.IPAddress == ip.FixedIPAddress {
				state.Network = types.StringValue(n.ID)
			}
		}
		if state.Network.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("network"), "Not on a private network",
				"The address is on the server's main interface, which this resource does not manage.")
			return
		}
	}
	state.ID = state.FloatingIP
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *floatingIPAssociationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan associationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete detaches the address only while it is still on this server: detaching
// takes the address alone, and would otherwise cut off whoever has it now.
func (r *floatingIPAssociationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state associationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := state.Project.ValueString()
	_, _, here, err := r.locate(ctx, state)
	if err == nil {
		if !here {
			return
		}
		err = r.d.client.RetryOnConflict(ctx, func() error {
			_, err := r.d.client.FloatingIPs.Disassociate(ctx, project, state.FloatingIP.ValueString())
			return err
		})
	}
	if err := r.d.deleted(ctx, project, err); err != nil {
		addError(&resp.Diagnostics, "Detaching the public IP failed", err)
	}
}

func (r *floatingIPAssociationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "floating_ip", "server")
}
