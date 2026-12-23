package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

const volumeTimeout = 15 * time.Minute

type volumeResource struct{ base }

func newVolumeResource() resource.Resource { return &volumeResource{base{name: "volume"}} }

type volumeModel struct {
	ID                 types.String   `tfsdk:"id"`
	Project            types.String   `tfsdk:"project"`
	Name               types.String   `tfsdk:"name"`
	Description        types.String   `tfsdk:"description"`
	Size               types.Int64    `tfsdk:"size"`
	VolumeType         types.String   `tfsdk:"volume_type"`
	DeletionProtection types.Bool     `tfsdk:"deletion_protection"`
	Serial             types.String   `tfsdk:"serial"`
	DevicePath         types.String   `tfsdk:"device_path"`
	CreatedAt          types.String   `tfsdk:"created_at"`
	Timeouts           timeouts.Value `tfsdk:"timeouts"`
}

func protectionAttr(what string) schema.BoolAttribute {
	return schema.BoolAttribute{
		Optional:            true,
		MarkdownDescription: "Refuse to destroy or replace the " + what + " while true. To remove it, apply `false` first.",
	}
}

func (r *volumeResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A data disk. It can grow in place, never shrink. Grow the filesystem inside the server yourself.",
		Attributes: map[string]schema.Attribute{
			"id":          idAttr(),
			"project":     projectAttr(),
			"name":        nameAttr("Name."),
			"description": textAttr(500),
			"size": schema.Int64Attribute{
				Required:            true,
				MarkdownDescription: "Size in GB. It can only be increased.",
				Validators:          []validator.Int64{int64validator.Between(1, 1024)},
			},
			"volume_type": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Storage tier, `ssd` (default) or `nvme`. Changing it replaces the disk and **destroys its data**.",
				Validators:          []validator.String{stringvalidator.UTF8LengthAtLeast(1)},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					replaceIfSet{},
				},
			},
			"deletion_protection": protectionAttr("disk"),
			"serial":              stableString("Disk serial the server sees."),
			"device_path":         stableString("Path of the disk inside the server once attached."),
			"created_at":          stableString("Creation time."),
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Update: true}),
		},
	}
}

// protect refuses to destroy something that has deletion protection.
func protect(protection types.Bool, what string, diags *diag.Diagnostics) bool {
	if !protection.ValueBool() {
		return false
	}
	diags.AddError("Deletion protection is on",
		"This "+what+" has deletion_protection = true. Apply deletion_protection = false first.")
	return true
}

func (r *volumeResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() {
		return
	}
	var state volumeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if req.Plan.Raw.IsNull() {
		protect(state.DeletionProtection, "disk", &resp.Diagnostics)
		return
	}
	var plan volumeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	replacing := !plan.Project.Equal(state.Project) || (!state.VolumeType.IsNull() && !plan.VolumeType.Equal(state.VolumeType))
	if replacing {
		if !protect(state.DeletionProtection, "disk", &resp.Diagnostics) {
			resp.Diagnostics.AddWarning("The disk will be replaced and its data destroyed",
				fmt.Sprintf("Disk %q is deleted and an empty one is created.", state.Name.ValueString()))
		}
		return
	}
	if !plan.Size.IsUnknown() && plan.Size.ValueInt64() < state.Size.ValueInt64() {
		resp.Diagnostics.AddAttributeError(path.Root("size"), "A disk cannot shrink",
			fmt.Sprintf("The disk is %d GB and cannot become %d GB. To get a smaller one, create another disk and copy the data.",
				state.Size.ValueInt64(), plan.Size.ValueInt64()))
	}
}

// apply stores what the API says. The storage tier of a disk never changes, so
// a known one is kept.
func (m *volumeModel) apply(v *manageit.Volume) {
	m.ID = types.StringValue(v.ID)
	m.Name = types.StringValue(v.Name)
	m.Description = optString(v.Description, m.Description)
	m.Size = types.Int64Value(int64(v.Size))
	if m.VolumeType.IsNull() || m.VolumeType.IsUnknown() {
		m.VolumeType = strOrNull(v.VolumeType)
	}
	m.Serial = strOrNull(v.Serial)
	m.DevicePath = types.StringNull()
	if v.Serial != "" {
		m.DevicePath = types.StringValue("/dev/disk/by-id/virtio-" + v.Serial)
	}
	m.CreatedAt = timeValue(v.CreatedAt)
}

func (r *volumeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan volumeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	timeout, d := plan.Timeouts.Create(ctx, volumeTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	volume, err := r.d.client.Volumes.Create(ctx, project, manageit.VolumeCreateRequest{
		Name:        plan.Name.ValueString(),
		Size:        int(plan.Size.ValueInt64()),
		Description: plan.Description.ValueString(),
		VolumeType:  plan.VolumeType.ValueString(),
	})
	if err != nil {
		addError(&resp.Diagnostics, "Creating the disk failed", err)
		return
	}
	plan.Project = types.StringValue(project)
	plan.apply(volume)
	// Saved before waiting, so that a failed disk is replaced, not forgotten.
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)

	volume, err = r.d.client.WaitForVolumeStatus(ctx, project, volume.ID, []manageit.VolumeStatus{manageit.VolumeAvailable})
	if err != nil {
		addError(&resp.Diagnostics, "The disk did not become available", err)
		return
	}
	plan.apply(volume)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *volumeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state volumeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	volume, err := r.d.client.Volumes.Get(ctx, state.Project.ValueString(), state.ID.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "disk", err, resp)
		return
	}
	state.apply(volume)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *volumeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state volumeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Update(ctx, volumeTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	project, id := plan.Project.ValueString(), plan.ID.ValueString()

	if changed(plan.Name, state.Name) || changed(plan.Description, state.Description) {
		_, err := r.d.client.Volumes.Update(ctx, project, id, manageit.VolumeUpdateRequest{
			Name:        manageit.Ptr(plan.Name.ValueString()),
			Description: manageit.Ptr(plan.Description.ValueString()),
		})
		if err != nil {
			addError(&resp.Diagnostics, "Updating the disk failed", err)
			return
		}
		state.Name, state.Description = plan.Name, plan.Description
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	}

	if plan.Size.ValueInt64() > state.Size.ValueInt64() {
		size := int(plan.Size.ValueInt64())
		err := r.d.retryBusy(ctx, func() error {
			_, err := r.d.client.Volumes.Extend(ctx, project, id, size)
			return err
		})
		if err == nil {
			_, err = r.d.client.WaitForVolumeExtended(ctx, project, id, size)
		}
		if err != nil {
			addError(&resp.Diagnostics, "Growing the disk failed", err)
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *volumeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state volumeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || protect(state.DeletionProtection, "disk", &resp.Diagnostics) {
		return
	}
	err := r.d.deleteRetrying(ctx, state.Project.ValueString(), func() error {
		return r.d.client.Volumes.Delete(ctx, state.Project.ValueString(), state.ID.ValueString())
	})
	if err != nil {
		addError(&resp.Diagnostics, "Deleting the disk failed", err)
	}
}

func (r *volumeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "id")
}

// Attachment.

type volumeAttachmentResource struct{ base }

func newVolumeAttachmentResource() resource.Resource {
	return &volumeAttachmentResource{base{name: "volume_attachment"}}
}

type volumeAttachmentModel struct {
	ID      types.String `tfsdk:"id"`
	Project types.String `tfsdk:"project"`
	Volume  types.String `tfsdk:"volume"`
	Server  types.String `tfsdk:"server"`
}

func (r *volumeAttachmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Attaches a disk to a server. Unmount it inside the server before destroying the attachment.",
		Attributes: map[string]schema.Attribute{
			"id":      idAttr(),
			"project": projectAttr(),
			"volume":  parentAttr("Disk ID."),
			"server":  parentAttr("Server ID."),
		},
	}
}

func (r *volumeAttachmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan volumeAttachmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := r.project(plan.Project, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	// The turn lasts until the disk is attached. Waiting for it does not count
	// towards the timeout.
	select {
	case r.d.attaching <- struct{}{}:
		defer func() { <-r.d.attaching }()
	case <-ctx.Done():
		addError(&resp.Diagnostics, "Attaching the disk failed", ctx.Err())
		return
	}
	ctx, cancel := context.WithTimeout(ctx, volumeTimeout)
	defer cancel()
	volume, server := plan.Volume.ValueString(), plan.Server.ValueString()

	err := r.d.retryBusy(ctx, func() error {
		_, err := r.d.client.Volumes.Attach(ctx, project, volume, server)
		if err == nil {
			return nil
		}
		// The answer can be lost after the disk was taken, and asking again is
		// then a conflict. What counts is where the disk is.
		if v, readErr := r.d.client.Volumes.Get(ctx, project, volume); readErr == nil && attachedTo(v, server) {
			return nil
		}
		return err
	})
	if err != nil {
		addError(&resp.Diagnostics, "Attaching the disk failed", err)
		return
	}
	plan.Project = types.StringValue(project)
	plan.ID = plan.Volume
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if _, err := r.d.client.WaitForVolumeAttached(ctx, project, volume, server); err != nil {
		addError(&resp.Diagnostics, "The disk was not attached", err)
	}
}

func attachedTo(v *manageit.Volume, server string) bool {
	return v.Server != nil && v.Server.ID == server && v.Status != manageit.VolumeAvailable
}

func (r *volumeAttachmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state volumeAttachmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	volume, err := r.d.client.Volumes.Get(ctx, state.Project.ValueString(), state.Volume.ValueString())
	if err != nil {
		r.d.readFailed(ctx, state.Project.ValueString(), "disk", err, resp)
		return
	}
	// An import names the disk only.
	if state.Server.IsNull() && volume.Server != nil {
		state.Server = types.StringValue(volume.Server.ID)
	}
	if !attachedTo(volume, state.Server.ValueString()) {
		resp.State.RemoveResource(ctx)
		return
	}
	state.ID = state.Volume
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *volumeAttachmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan volumeAttachmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *volumeAttachmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state volumeAttachmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, volumeTimeout)
	defer cancel()
	project, id := state.Project.ValueString(), state.Volume.ValueString()

	volume, err := r.d.client.Volumes.Get(ctx, project, id)
	if err != nil {
		if err := r.d.deleted(ctx, project, err); err != nil {
			addError(&resp.Diagnostics, "Reading the disk failed", err)
		}
		return
	}
	if !attachedTo(volume, state.Server.ValueString()) {
		return
	}
	err = r.d.client.RetryOnConflict(ctx, func() error {
		_, err := r.d.client.Volumes.Detach(ctx, project, id)
		return err
	})
	if err == nil {
		_, err = r.d.client.WaitForVolumeDetached(ctx, project, id)
	}
	if err := r.d.deleted(ctx, project, err); err != nil {
		addError(&resp.Diagnostics, "Detaching the disk failed", err)
	}
}

// ImportState takes "project_id/volume_id": a disk is on one server at most.
func (r *volumeAttachmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "project", "volume")
}
