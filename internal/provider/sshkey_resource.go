package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

type sshKeyResource struct{ base }

func newSSHKeyResource() resource.Resource { return &sshKeyResource{base{name: "ssh_key"}} }

type sshKeyModel struct {
	ID          types.String `tfsdk:"id"`
	Project     types.String `tfsdk:"project"`
	Name        types.String `tfsdk:"name"`
	PublicKey   types.String `tfsdk:"public_key"`
	Fingerprint types.String `tfsdk:"fingerprint"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

// sameKey ignores the whitespace around a public key, which the API removes:
// file() ends a key with a newline.
type sameKey struct{}

func (sameKey) Description(context.Context) string {
	return "Changing the key replaces the resource."
}

func (m sameKey) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func (sameKey) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || req.PlanValue.IsNull() {
		return
	}
	if !req.PlanValue.IsUnknown() && strings.TrimSpace(req.PlanValue.ValueString()) == strings.TrimSpace(req.StateValue.ValueString()) {
		return
	}
	resp.RequiresReplace = true
}

func (r *sshKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	name := nameAttr("Name. Changing it replaces the key.")
	name.PlanModifiers = []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "An SSH public key. Servers receive it when they are created; changing it does not change existing servers.",
		Attributes: map[string]schema.Attribute{
			"id":      idAttr(),
			"project": projectAttr(),
			"name":    name,
			"public_key": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Public key in OpenSSH format. Changing it replaces the key.",
				Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, 16384)},
				PlanModifiers:       []planmodifier.String{sameKey{}},
			},
			"fingerprint": stableString("Fingerprint."),
			"created_at":  stableString("Creation time."),
		},
	}
}

func (m *sshKeyModel) apply(k *manageit.Keypair) {
	m.ID = types.StringValue(k.ID)
	m.Name = types.StringValue(k.Name)
	if m.PublicKey.IsNull() || m.PublicKey.IsUnknown() || strings.TrimSpace(m.PublicKey.ValueString()) != strings.TrimSpace(k.PublicKey) {
		m.PublicKey = types.StringValue(k.PublicKey)
	}
	m.Fingerprint = strOrNull(k.Fingerprint)
	m.CreatedAt = timeValue(k.CreatedAt)
}

func (r *sshKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan sshKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	key, err := r.d.client.Keypairs.Create(ctx, project, manageit.KeypairCreateRequest{
		Name:      plan.Name.ValueString(),
		PublicKey: strings.TrimSpace(plan.PublicKey.ValueString()),
	})
	if err != nil {
		addError(&resp.Diagnostics, "Creating the SSH key failed", err)
		return
	}
	plan.Project = types.StringValue(project)
	plan.apply(key)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *sshKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state sshKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	key, err := r.d.client.Keypairs.Get(ctx, state.Project.ValueString(), state.ID.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "SSH key", err, resp)
		return
	}
	state.apply(key)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update only records a key that differs in surrounding whitespace.
func (r *sshKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan sshKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *sshKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state sshKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.d.client.Keypairs.Delete(ctx, state.Project.ValueString(), state.ID.ValueString())
	if err := r.d.deleted(ctx, state.Project.ValueString(), err); err != nil {
		addError(&resp.Diagnostics, "Deleting the SSH key failed", err)
	}
}

func (r *sshKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "id")
}
