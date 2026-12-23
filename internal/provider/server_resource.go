package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

const (
	serverCreateTimeout = 20 * time.Minute
	serverUpdateTimeout = 30 * time.Minute
	serverDeleteTimeout = 10 * time.Minute
	// How long to wait for addresses to show on a running server.
	addressGrace = 3 * time.Minute
	// Polls in a row that must show the new networks: the platform re-reads
	// them a few times after a change and can briefly report the old ones.
	networkSettlePolls = 3

	imageKey = "image"
)

type serverResource struct{ base }

func newServerResource() resource.Resource { return &serverResource{base{name: "server"}} }

type serverModel struct {
	ID                 types.String   `tfsdk:"id"`
	Project            types.String   `tfsdk:"project"`
	Name               types.String   `tfsdk:"name"`
	Region             types.Int64    `tfsdk:"region"`
	Image              types.Int64    `tfsdk:"image"`
	Plan               types.Int64    `tfsdk:"plan"`
	VolumeType         types.String   `tfsdk:"volume_type"`
	Cycle              types.String   `tfsdk:"cycle"`
	Keypair            types.String   `tfsdk:"keypair"`
	Firewalls          types.Set      `tfsdk:"firewalls"`
	Networks           types.Set      `tfsdk:"networks"`
	PrimaryIPv4        types.Bool     `tfsdk:"primary_ipv4"`
	PrimaryIPv6        types.Bool     `tfsdk:"primary_ipv6"`
	PlacementGroup     types.String   `tfsdk:"placement_group"`
	StartupScript      types.String   `tfsdk:"startup_script"`
	StartupScriptWO    types.String   `tfsdk:"startup_script_wo"`
	DeletionProtection types.Bool     `tfsdk:"deletion_protection"`
	PublicIPv4         types.String   `tfsdk:"public_ipv4"`
	PublicIPv6         types.String   `tfsdk:"public_ipv6"`
	PrivateIPs         types.Map      `tfsdk:"private_ips"`
	Username           types.String   `tfsdk:"username"`
	SystemUUID         types.String   `tfsdk:"system_uuid"`
	CreatedAt          types.String   `tfsdk:"created_at"`
	Timeouts           timeouts.Value `tfsdk:"timeouts"`
}

// bootImage is what the server's image is, kept beside the state.
type bootImage struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Family  string `json:"family"`
	Version string `json:"version"`
}

// script checks what the platform requires of a startup script.
type script struct{}

func (script) Description(context.Context) string {
	return "must start with a shebang line such as #!/bin/bash and be at most 30 KB"
}

func (v script) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v script) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	// The message must not repeat the script, which may hold secrets.
	if !strings.HasPrefix(strings.TrimSpace(value), "#!") || len(value) > 30*1024 {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid startup script", "The script "+v.Description(ctx)+".")
	}
}

func computedBool(description string) schema.BoolAttribute {
	return schema.BoolAttribute{
		Optional:            true,
		Computed:            true,
		MarkdownDescription: description,
		PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
	}
}

func computedString(description string) schema.StringAttribute {
	return schema.StringAttribute{
		Optional:            true,
		Computed:            true,
		MarkdownDescription: description,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

func (r *serverResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A server. The root password is not kept in the state: use an SSH key, or read the password in the dashboard or from the API.",
		Attributes: map[string]schema.Attribute{
			"id":      idAttr(),
			"project": projectAttr(),
			"name":    nameAttr("Name. Changed in place."),
			"region":  schema.Int64Attribute{Required: true, MarkdownDescription: "Region ID. Changing it **replaces** the server."},
			"image": schema.Int64Attribute{Required: true, MarkdownDescription: "Image ID. Changing it to another operating system **replaces** the server and destroys its boot disk. " +
				"A new catalog ID for the same system and version is only recorded."},
			"plan":        schema.Int64Attribute{Required: true, MarkdownDescription: "Plan ID. Upgraded in place, which restarts the server. vCPU, RAM and disk can only stay or grow."},
			"volume_type": computedString("Boot disk storage tier, `ssd` (default) or `nvme`. Changing it **replaces** the server."),
			"cycle":       computedString("Billing cycle, `hourly` (default) or `monthly`. Changing it **replaces** the server."),
			"keypair":     computedString("SSH key ID, installed when the server is created. A later change is recorded but does not touch the server; use `-replace` to apply it."),
			"firewalls": schema.SetAttribute{
				Required:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Firewall IDs, at least one. Changed in place.",
				Validators:          []validator.Set{setvalidator.SizeAtLeast(1)},
			},
			"networks": schema.SetAttribute{
				Optional:            true,
				Computed:            true,
				ElementType:         types.StringType,
				Default:             setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
				MarkdownDescription: "Private network IDs. Changed in place; the system inside may need to configure a new interface.",
			},
			"primary_ipv4":    computedBool("Give the server a public IPv4 address. Changing it **replaces** the server."),
			"primary_ipv6":    computedBool("Give the server a public IPv6 address. Changing it **replaces** the server."),
			"placement_group": computedString("Placement group ID. Changing it **replaces** the server."),
			"startup_script": schema.StringAttribute{
				Optional:            true,
				Sensitive:           true,
				MarkdownDescription: "Script run at first boot. Stored in the state (marked sensitive); use `startup_script_wo` to keep it out. A later change does not run it.",
				Validators:          []validator.String{script{}, stringvalidator.ConflictsWith(path.MatchRoot("startup_script_wo"))},
			},
			"startup_script_wo": schema.StringAttribute{
				Optional:            true,
				Sensitive:           true,
				WriteOnly:           true,
				MarkdownDescription: "Like `startup_script`, but never stored in the state. Needs Terraform or OpenTofu 1.11 or later.",
				Validators:          []validator.String{script{}},
			},
			"deletion_protection": protectionAttr("server"),
			"public_ipv4":         stableString("Public IPv4 address, when `primary_ipv4` is set."),
			"public_ipv6":         stableString("Public IPv6 address."),
			"private_ips": schema.MapAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Address on each private network, by network ID.",
				PlanModifiers:       []planmodifier.Map{mapplanmodifier.UseStateForUnknown()},
			},
			"username":    stableString("User the root password belongs to."),
			"system_uuid": stableString("UUID the system inside sees (`/sys/class/dmi/id/product_uuid`)."),
			"created_at":  stableString("Creation time."),
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Update: true, Delete: true}),
		},
	}
}

func (r *serverResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m serverModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if m.Networks.IsUnknown() || m.PrimaryIPv4.IsUnknown() || m.PrimaryIPv6.IsUnknown() {
		return
	}
	if !m.PrimaryIPv4.ValueBool() && !m.PrimaryIPv6.ValueBool() && len(m.Networks.Elements()) == 0 {
		resp.Diagnostics.AddAttributeError(path.Root("networks"), "The server has no network",
			"Set primary_ipv4, primary_ipv6 or at least one private network.")
	}
}

// Planning.

// immutable lists the attributes whose change replaces the server. A value the
// state does not have, as after an import, is only recorded.
func immutable(plan, state serverModel) []string {
	var replaced []string
	check := func(name string, plan, state attr.Value) {
		if !state.IsNull() && !plan.Equal(state) {
			replaced = append(replaced, name)
		}
	}
	check("project", plan.Project, state.Project)
	check("region", plan.Region, state.Region)
	check("volume_type", plan.VolumeType, state.VolumeType)
	check("cycle", plan.Cycle, state.Cycle)
	check("primary_ipv4", plan.PrimaryIPv4, state.PrimaryIPv4)
	check("primary_ipv6", plan.PrimaryIPv6, state.PrimaryIPv6)
	check("placement_group", plan.PlacementGroup, state.PlacementGroup)
	return replaced
}

// unknownImmutable refuses values not known while planning where a change
// replaces the server: the plan would destroy the disk for what may turn out to
// be the same value. A new project or placement group is unknown when it is
// really new, so those plan the replacement, with its warning.
func unknownImmutable(plan, state serverModel, diags *diag.Diagnostics) {
	check := func(name string, plan, state attr.Value) {
		if !state.IsNull() && plan.IsUnknown() {
			diags.AddAttributeError(path.Root(name), "The "+name+" is not known yet",
				"Changing the "+name+" of a server destroys its disk, so it must be known when planning. "+
					"Apply what it depends on first, for example with -target, give the value directly, or ignore changes of "+name+".")
		}
	}
	check("region", plan.Region, state.Region)
	check("volume_type", plan.VolumeType, state.VolumeType)
	check("cycle", plan.Cycle, state.Cycle)
	check("primary_ipv4", plan.PrimaryIPv4, state.PrimaryIPv4)
	check("primary_ipv6", plan.PrimaryIPv6, state.PrimaryIPv6)
}

func (r *serverResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || r.d == nil {
		return
	}
	var state serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if req.Plan.Raw.IsNull() {
		protect(state.DeletionProtection, "server", &resp.Diagnostics)
		return
	}
	var plan serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	unknownImmutable(plan, state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	raw, d := req.Private.GetKey(ctx, imageKey)
	resp.Diagnostics.Append(d...)
	var actual bootImage
	_ = json.Unmarshal(raw, &actual)

	replaced := immutable(plan, state)
	if !state.Image.IsNull() && !plan.Image.Equal(state.Image) && r.replacesImage(ctx, plan.Image, actual, &resp.Diagnostics) {
		replaced = append(replaced, "image")
	}

	if len(replaced) > 0 {
		if protect(state.DeletionProtection, "server", &resp.Diagnostics) {
			return
		}
		for _, name := range replaced {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root(name))
		}
		resp.Diagnostics.AddWarning("The server will be replaced and its boot disk destroyed",
			fmt.Sprintf("Server %q is deleted and a new one is created, because of: %s. Its public address changes. Attached volumes keep their data.",
				state.Name.ValueString(), strings.Join(replaced, ", ")))
		return
	}

	if state.PlacementGroup.IsNull() && !plan.PlacementGroup.IsNull() && !plan.PlacementGroup.IsUnknown() {
		resp.Diagnostics.AddAttributeWarning(path.Root("placement_group"), "The server does not move into the group",
			"A server joins a placement group only when it is created. The value is recorded and this server is left where it is; use -replace to create it in the group.")
	}

	firstBootOnly := (!plan.Keypair.IsUnknown() && !plan.Keypair.Equal(state.Keypair)) || !plan.StartupScript.Equal(state.StartupScript)
	if firstBootOnly {
		resp.Diagnostics.AddWarning("Applies to new servers only",
			"The SSH key and startup script are used when a server is created. The change is recorded and this server is left as it is; use -replace to create it again.")
	}

	if !plan.Plan.IsUnknown() && !plan.Plan.Equal(state.Plan) {
		r.checkUpgrade(ctx, state, plan, &resp.Diagnostics)
	}
	if !plan.Networks.Equal(state.Networks) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("private_ips"), types.MapUnknown(types.StringType))...)
	}
}

// replacesImage reports whether moving to the planned image reinstalls the
// server: not when it is the image the server already runs, nor when it is the
// catalog's new entry for the same system. An image not known yet is an error:
// the plan would destroy the disk for what may turn out to be the same image.
func (r *serverResource) replacesImage(ctx context.Context, planned types.Int64, actual bootImage, diags *diag.Diagnostics) bool {
	if planned.IsUnknown() {
		diags.AddAttributeError(path.Root("image"), "The image is not known yet",
			"Changing the image of a server destroys its disk, so the image must be known when planning. "+
				"Apply what it depends on first, for example with -target, give the image ID directly, or ignore changes of image.")
		return false
	}
	id := int(planned.ValueInt64())
	if actual.ID == id {
		return false
	}
	images, err := r.d.client.Images.List(ctx)
	if err != nil {
		addError(diags, "Reading the images failed", err)
		return false
	}
	for _, image := range images {
		if image.ID == id && actual.Family != "" && image.OSFamily == actual.Family && image.Version == actual.Version && image.Name == actual.Name {
			diags.AddAttributeWarning(path.Root("image"), "Same operating system under a new ID",
				fmt.Sprintf("Image %d is the same system as the server's (%s %s), so the server is not replaced. Use -replace to reinstall it.", id, actual.Family, actual.Version))
			return false
		}
	}
	return true
}

// sameSystem reports whether the image with the ID, from the catalog or else as
// last seen on the server, has the family, version and name of the one the
// server runs. The catalog then only gave the system a new ID.
func (r *serverResource) sameSystem(ctx context.Context, id int, recorded bootImage, running *manageit.Image) bool {
	same := func(family, version, name string) bool {
		return family != "" && family == running.OSFamily && version == running.Version && name == running.Name
	}
	if recorded.ID == id && same(recorded.Family, recorded.Version, recorded.Name) {
		return true
	}
	images, err := r.d.client.Images.List(ctx)
	if err != nil {
		return false
	}
	for _, image := range images {
		if image.ID == id {
			return same(image.OSFamily, image.Version, image.Name)
		}
	}
	return false
}

// checkUpgrade refuses at plan time what the platform would refuse at apply.
func (r *serverResource) checkUpgrade(ctx context.Context, state, plan serverModel, diags *diag.Diagnostics) {
	server, err := r.d.client.Servers.Get(ctx, state.Project.ValueString(), state.ID.ValueString())
	if err != nil {
		addError(diags, "Reading the server failed", err)
		return
	}
	if server.Plan == nil || server.Region == nil {
		return
	}
	target := int(plan.Plan.ValueInt64())
	if server.Plan.ID == target {
		return
	}
	plans, err := r.d.client.Plans.List(ctx, server.Region.ID)
	if err != nil {
		addError(diags, "Reading the plans failed", err)
		return
	}
	for _, p := range plans {
		if p.ID != target {
			continue
		}
		c := server.Plan
		if p.VCPU < c.VCPU || p.RAM < c.RAM || p.Disk < c.Disk || (p.VCPU == c.VCPU && p.RAM == c.RAM && p.Disk == c.Disk) {
			diags.AddAttributeError(path.Root("plan"), "Only upgrades are possible",
				fmt.Sprintf("The server is on plan %d (%s). Plan %d is not an upgrade: vCPU, RAM and disk may not shrink and one must grow. "+
					"To move to a smaller plan, destroy this server and create another.", c.ID, c.Name, p.ID))
			return
		}
		diags.AddWarning("The server restarts", "Changing the plan stops the server, moves it and starts it again.")
		return
	}
	diags.AddAttributeError(path.Root("plan"), "Unknown plan", fmt.Sprintf("Plan %d is not offered in the server's region.", target))
}

// Reading the API.

func privateIPs(server *manageit.Server, prior types.Map) types.Map {
	values := map[string]attr.Value{}
	for _, n := range server.Networks {
		if n.IPAddress != "" {
			values[n.ID] = types.StringValue(n.IPAddress)
		} else if old, ok := prior.Elements()[n.ID]; ok && !old.IsUnknown() {
			values[n.ID] = old
		}
	}
	return types.MapValueMust(types.StringType, values)
}

// publicIPv4 is the address on the server's main interface. A reserved address
// put on a private network is not it.
func publicIPv4(server *manageit.Server) string {
	if !server.PrimaryIPv4 {
		return ""
	}
	private := map[string]bool{}
	for _, n := range server.Networks {
		private[n.IPAddress] = true
	}
	for _, ip := range server.FloatingIPs {
		if ip.FixedIPAddress == "" || !private[ip.FixedIPAddress] {
			return ip.Address
		}
	}
	return ""
}

func publicIPv6(server *manageit.Server) string {
	if !server.PrimaryIPv6 {
		return ""
	}
	private := map[string]bool{}
	for _, n := range server.Networks {
		private[n.IPAddress] = true
	}
	for _, a := range server.Addresses {
		addr, err := netip.ParseAddr(a.Address)
		if err == nil && a.Version == 6 && !private[a.Address] && addr.IsGlobalUnicast() && !addr.IsPrivate() {
			return a.Address
		}
	}
	return ""
}

func firewallIDs(server *manageit.Server) []string {
	ids := make([]string, len(server.SecurityGroups))
	for i, g := range server.SecurityGroups {
		ids[i] = g.ID
	}
	return ids
}

func networkIDs(server *manageit.Server) []string {
	ids := make([]string, len(server.Networks))
	for i, n := range server.Networks {
		ids[i] = n.ID
	}
	return ids
}

// refresh stores what can change on a server.
func (m *serverModel) refresh(server *manageit.Server) {
	m.Name = types.StringValue(server.Name)
	if server.Plan != nil {
		m.Plan = types.Int64Value(int64(server.Plan.ID))
	}
	m.Firewalls = stringSet(firewallIDs(server))
	m.Networks = stringSet(networkIDs(server))
}

// computed stores what only the platform decides.
func (m *serverModel) computed(server *manageit.Server) {
	m.PublicIPv4 = strOrNull(publicIPv4(server))
	m.PublicIPv6 = strOrNull(publicIPv6(server))
	m.PrivateIPs = privateIPs(server, m.PrivateIPs)
	m.Username = strOrNull(server.Username)
	m.SystemUUID = strOrNull(server.SystemUUID)
	m.CreatedAt = timeValue(server.CreatedAt)
}

// fixed fills the attributes that never change on a server, where the state
// does not have them yet. A value once known is kept: the platform reporting
// something else must not plan the server's destruction.
func (m *serverModel) fixed(server *manageit.Server) {
	unset := func(v attr.Value) bool { return v.IsNull() || v.IsUnknown() }
	if unset(m.Region) {
		m.Region = types.Int64Null()
		if server.Region != nil {
			m.Region = types.Int64Value(int64(server.Region.ID))
		}
	}
	if unset(m.Image) {
		m.Image = types.Int64Null()
		if server.Image != nil {
			m.Image = types.Int64Value(int64(server.Image.ID))
		}
	}
	if unset(m.VolumeType) {
		m.VolumeType = strOrNull(server.VolumeType)
	}
	if unset(m.Cycle) {
		m.Cycle = strOrNull(string(server.BillingCycle))
	}
	if unset(m.Keypair) {
		m.Keypair = types.StringNull()
		if server.Keypair != nil {
			m.Keypair = types.StringValue(server.Keypair.ID)
		}
	}
	if unset(m.PrimaryIPv4) {
		m.PrimaryIPv4 = types.BoolValue(server.PrimaryIPv4)
	}
	if unset(m.PrimaryIPv6) {
		m.PrimaryIPv6 = types.BoolValue(server.PrimaryIPv6)
	}
	if unset(m.PlacementGroup) {
		m.PlacementGroup = types.StringNull()
		if server.PlacementGroup != nil {
			m.PlacementGroup = types.StringValue(server.PlacementGroup.ID)
		}
	}
}

type privateState interface {
	SetKey(context.Context, string, []byte) diag.Diagnostics
}

func keepImage(ctx context.Context, private privateState, server *manageit.Server, diags *diag.Diagnostics) {
	if server.Image == nil {
		return
	}
	raw, err := json.Marshal(bootImage{ID: server.Image.ID, Name: server.Image.Name, Family: server.Image.OSFamily, Version: server.Image.Version})
	if err == nil {
		diags.Append(private.SetKey(ctx, imageKey, raw)...)
	}
}

// Operations.

func (r *serverResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	timeout, d := plan.Timeouts.Create(ctx, serverCreateTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	startup := plan.StartupScript.ValueString()
	if !config.StartupScriptWO.IsNull() {
		startup = config.StartupScriptWO.ValueString()
	}
	body := manageit.ServerCreateRequest{
		Name:           plan.Name.ValueString(),
		Cycle:          manageit.BillingCycle(plan.Cycle.ValueString()),
		Region:         int(plan.Region.ValueInt64()),
		Image:          int(plan.Image.ValueInt64()),
		Plan:           int(plan.Plan.ValueInt64()),
		VolumeType:     plan.VolumeType.ValueString(),
		PrimaryIPv4:    plan.PrimaryIPv4.ValueBool(),
		PrimaryIPv6:    plan.PrimaryIPv6.ValueBool(),
		Keypair:        plan.Keypair.ValueString(),
		SecurityGroups: setStrings(ctx, plan.Firewalls, &resp.Diagnostics),
		Networks:       setStrings(ctx, plan.Networks, &resp.Diagnostics),
		StartupScript:  manageit.NewSecret(startup),
		PlacementGroup: plan.PlacementGroup.ValueString(),
	}
	if resp.Diagnostics.HasError() {
		return
	}
	created, err := r.d.client.Servers.Create(ctx, project, body)
	if err != nil {
		addError(&resp.Diagnostics, "Creating the server failed", err)
		return
	}

	// Saved at once, so that whatever fails from here on leaves a tainted
	// server to replace rather than one nobody knows about. Protection is set
	// only on success, so that it cannot block that replacement.
	state := plan
	state.ID, state.Project = types.StringValue(created.ID), types.StringValue(project)
	state.DeletionProtection = types.BoolNull()
	state.StartupScriptWO = types.StringNull()
	state.PublicIPv4, state.PublicIPv6, state.Username = types.StringNull(), types.StringNull(), types.StringNull()
	state.SystemUUID, state.CreatedAt = types.StringNull(), timeValue(created.CreatedAt)
	state.PrivateIPs = types.MapValueMust(types.StringType, map[string]attr.Value{})
	if state.VolumeType.IsUnknown() {
		state.VolumeType = types.StringNull()
	}
	if state.Cycle.IsUnknown() {
		state.Cycle = types.StringNull()
	}
	if state.Keypair.IsUnknown() {
		state.Keypair = types.StringNull()
	}
	if state.PlacementGroup.IsUnknown() {
		state.PlacementGroup = types.StringNull()
	}
	if state.PrimaryIPv4.IsUnknown() {
		state.PrimaryIPv4 = types.BoolValue(false)
	}
	if state.PrimaryIPv6.IsUnknown() {
		state.PrimaryIPv6 = types.BoolValue(false)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	// Marks the server as made here, whatever becomes of the build.
	recordOwn(ctx, resp.Private, ownAddress{Pending: true}, &resp.Diagnostics)

	server, err := r.d.client.WaitForServerActive(ctx, project, created.ID)
	if err != nil {
		addError(&resp.Diagnostics, "The server was not created", err)
		return
	}
	switch {
	case body.PrimaryIPv4 && server.FaultKind == manageit.FaultPublicIPUnavailable:
		recordOwn(ctx, resp.Private, ownAddress{}, &resp.Diagnostics)
		resp.Diagnostics.AddError("The server has no public IP",
			"The server is running, but no public IPv4 address could be given to it, most likely because the project's limit of public addresses is reached. "+
				"Free an address and apply again, which replaces the server. "+server.FaultMessage)
		return
	case body.PrimaryIPv6 && !server.PrimaryIPv6:
		resp.Diagnostics.AddError("The server has no public IPv6", "IPv6 is not available. Set primary_ipv6 = false.")
		return
	}

	server, err = r.waitForAddresses(ctx, project, server, body)
	if err != nil {
		resp.Diagnostics.AddWarning("Addresses are not all known yet", err.Error()+". Refresh later to see them.")
	}
	// Left pending when it has not shown yet: the delete then works it out.
	if !body.PrimaryIPv4 {
		recordOwn(ctx, resp.Private, ownAddress{}, &resp.Diagnostics)
	} else if own := mainAddresses(server); len(own) == 1 {
		recordOwn(ctx, resp.Private, ownAddress{ID: own[0].ID}, &resp.Diagnostics)
	}
	state.fixed(server)
	state.computed(server)
	state.DeletionProtection = plan.DeletionProtection
	keepImage(ctx, resp.Private, server, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// waitForAddresses waits a little for the addresses of a running server, which
// the platform fills in shortly after it starts.
func (r *serverResource) waitForAddresses(ctx context.Context, project string, server *manageit.Server, want manageit.ServerCreateRequest) (*manageit.Server, error) {
	complete := func(s *manageit.Server) bool {
		private := 0
		for _, n := range s.Networks {
			if n.IPAddress != "" {
				private++
			}
		}
		return private >= len(want.Networks) &&
			(!want.PrimaryIPv4 || publicIPv4(s) != "") &&
			(!want.PrimaryIPv6 || publicIPv6(s) != "")
	}
	if complete(server) {
		return server, nil
	}
	ctx, cancel := context.WithTimeout(ctx, addressGrace)
	defer cancel()
	last := server
	err := r.d.wait(ctx, func() (bool, error) {
		s, err := r.d.client.Servers.Get(ctx, project, server.ID)
		if err != nil {
			return false, err
		}
		last = s
		return complete(s), nil
	})
	return last, err
}

func (r *serverResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	server, err := r.d.client.Servers.Get(ctx, state.Project.ValueString(), state.ID.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "server", err, resp)
		return
	}
	if server.Status == manageit.ServerDeleted || server.Status == manageit.ServerSoftDeleted {
		resp.State.RemoveResource(ctx)
		return
	}
	raw, d := req.Private.GetKey(ctx, imageKey)
	resp.Diagnostics.Append(d...)
	var recorded bootImage
	_ = json.Unmarshal(raw, &recorded)
	if server.Image != nil && !state.Image.IsNull() && state.Image.ValueInt64() != int64(server.Image.ID) &&
		!r.sameSystem(ctx, int(state.Image.ValueInt64()), recorded, server.Image) {
		resp.Diagnostics.AddWarning("The server runs another image",
			fmt.Sprintf("Server %q now runs image %d (%s), changed outside Terraform. Set image = %d to record it; the server is then left as it is.",
				server.Name, server.Image.ID, server.Image.Name, server.Image.ID))
	}
	state.fixed(server)
	state.refresh(server)
	state.computed(server)
	keepImage(ctx, resp.Private, server, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *serverResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Update(ctx, serverUpdateTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if err := r.change(ctx, plan, state, &resp.Diagnostics); err != nil {
		addError(&resp.Diagnostics, "Updating the server failed", err)
		// Keep what did change. The request's context may be over.
		fresh, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if server, err := r.d.client.Servers.Get(fresh, state.Project.ValueString(), state.ID.ValueString()); err == nil {
			state.refresh(server)
			state.computed(server)
			resp.Diagnostics.Append(resp.State.Set(fresh, &state)...)
		}
		return
	}

	server, err := r.d.client.Servers.Get(ctx, plan.Project.ValueString(), plan.ID.ValueString())
	if err != nil {
		addError(&resp.Diagnostics, "Reading the server failed", err)
		return
	}
	// A value the plan already states is kept, and reconciled by the next read.
	result := plan
	result.StartupScriptWO = types.StringNull()
	read := state
	read.PrivateIPs = state.PrivateIPs
	read.computed(server)
	if result.PrivateIPs.IsUnknown() {
		result.PrivateIPs = read.PrivateIPs
	}
	for _, field := range []struct {
		to   *types.String
		from types.String
	}{
		{&result.PublicIPv4, read.PublicIPv4}, {&result.PublicIPv6, read.PublicIPv6},
		{&result.Username, read.Username}, {&result.SystemUUID, read.SystemUUID}, {&result.CreatedAt, read.CreatedAt},
	} {
		if field.to.IsUnknown() {
			*field.to = field.from
		}
	}
	result.fixed(server)
	keepImage(ctx, resp.Private, server, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &result)...)
}

func (r *serverResource) change(ctx context.Context, plan, state serverModel, diags *diag.Diagnostics) error {
	project, id := state.Project.ValueString(), state.ID.ValueString()

	if changed(plan.Name, state.Name) {
		if _, err := r.d.client.Servers.Rename(ctx, project, id, plan.Name.ValueString()); err != nil {
			return fmt.Errorf("renaming: %w", err)
		}
	}

	wantFirewalls, haveFirewalls := setStrings(ctx, plan.Firewalls, diags), setStrings(ctx, state.Firewalls, diags)
	// New firewalls first, so that the server is never without one.
	for _, group := range difference(wantFirewalls, haveFirewalls) {
		err := r.d.retryBusy(ctx, func() error {
			_, err := r.d.client.Servers.AttachSecurityGroup(ctx, project, id, group)
			return err
		})
		if err != nil {
			return fmt.Errorf("adding firewall %s: %w", group, err)
		}
	}
	for _, group := range difference(haveFirewalls, wantFirewalls) {
		err := r.d.retryBusy(ctx, func() error {
			_, err := r.d.client.Servers.DetachSecurityGroup(ctx, project, id, group)
			return err
		})
		if err != nil {
			return fmt.Errorf("removing firewall %s: %w", group, err)
		}
	}

	wantNetworks, haveNetworks := setStrings(ctx, plan.Networks, diags), setStrings(ctx, state.Networks, diags)
	for _, network := range difference(haveNetworks, wantNetworks) {
		err := r.d.retryBusy(ctx, func() error {
			_, err := r.d.client.Servers.DetachNetwork(ctx, project, id, network)
			return err
		})
		if err != nil {
			return fmt.Errorf("detaching network %s: %w", network, err)
		}
	}
	for _, network := range difference(wantNetworks, haveNetworks) {
		err := r.d.retryBusy(ctx, func() error {
			_, err := r.d.client.Servers.AttachNetwork(ctx, project, id, network, "")
			return err
		})
		if err != nil {
			return fmt.Errorf("attaching network %s: %w", network, err)
		}
	}
	if !slices.Equal(wantNetworks, haveNetworks) {
		seen := 0
		err := r.d.wait(ctx, func() (bool, error) {
			server, err := r.d.client.Servers.Get(ctx, project, id)
			if err != nil {
				return false, err
			}
			got := networkIDs(server)
			slices.Sort(got)
			settled := slices.Equal(got, wantNetworks) && !slices.ContainsFunc(server.Networks, func(n manageit.Network) bool { return n.IPAddress == "" })
			if seen++; !settled {
				seen = 0
			}
			return seen >= networkSettlePolls, nil
		})
		if err != nil {
			return fmt.Errorf("waiting for the networks: %w", err)
		}
	}

	if changed(plan.Plan, state.Plan) {
		target := int(plan.Plan.ValueInt64())
		current, err := r.d.client.Servers.Get(ctx, project, id)
		if err != nil {
			return err
		}
		if current.Plan == nil || current.Plan.ID != target {
			err := r.d.client.RetryOnConflict(ctx, func() error {
				_, err := r.d.client.Servers.Resize(ctx, project, id, target)
				return err
			})
			if err != nil {
				return fmt.Errorf("changing the plan: %w", err)
			}
		}
		server, err := r.d.client.WaitForServerResized(ctx, project, id, target)
		if err != nil {
			return fmt.Errorf("changing the plan: %w", err)
		}
		if server.FaultKind == manageit.FaultResizeIncomplete {
			diags.AddWarning("The upgrade needs one more step from you", server.FaultMessage)
		}
	}
	return nil
}

func (r *serverResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || protect(state.DeletionProtection, "server", &resp.Diagnostics) {
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, serverDeleteTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	project, id := state.Project.ValueString(), state.ID.ValueString()
	raw, d := req.Private.GetKey(ctx, ownKey)
	resp.Diagnostics.Append(d...)
	var own *ownAddress
	if len(raw) > 0 && json.Unmarshal(raw, &own) != nil {
		own = nil
	}
	detached, err := r.d.detachAddresses(ctx, project, id, own, resp.Private, &resp.Diagnostics)
	if err != nil {
		if len(detached) > 0 {
			err = fmt.Errorf("%w\n\nAlready detached, still in the project and billed: %s", err, addressList(detached))
		}
		resp.Diagnostics.AddError("The server was not deleted",
			"Deleting it would release the public addresses on it that are not its own, and they could not be detached. Destroy again, or detach or release them in the dashboard first.\n\n"+explain(err))
		return
	}
	if len(detached) > 0 {
		message := fmt.Sprintf("Detached from server %q before deleting it: %s. They stay in the project and are still billed until you release them. A project that has addresses cannot be deleted.",
			state.Name.ValueString(), addressList(detached))
		if own == nil && state.PrimaryIPv4.ValueBool() {
			message += " Nothing records which address it was created with, so that one is kept too."
		}
		resp.Diagnostics.AddWarning("Public addresses were detached, not released", message)
	}
	err = r.d.client.RetryOnConflict(ctx, func() error {
		return r.d.client.Servers.Delete(ctx, project, id)
	})
	if err == nil {
		err = r.d.client.WaitForServerDeleted(ctx, project, id)
	}
	if err := r.d.deleted(ctx, project, err); err != nil {
		addError(&resp.Diagnostics, "Deleting the server failed", err)
	}
}

func (r *serverResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "id")
}
