package provider

import (
	"context"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

// How long to wait for what is being destroyed with the project to be gone.
const projectDeleteTimeout = 20 * time.Minute

type projectResource struct{ base }

func newProjectResource() resource.Resource { return &projectResource{base{name: "project"}} }

type projectModel struct {
	ID          types.String   `tfsdk:"id"`
	Name        types.String   `tfsdk:"name"`
	Description types.String   `tfsdk:"description"`
	CreatedAt   types.String   `tfsdk:"created_at"`
	Timeouts    timeouts.Value `tfsdk:"timeouts"`
}

func (r *projectResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A project, which groups resources. It can be deleted only once it is empty.",
		Attributes: map[string]schema.Attribute{
			"id":          idAttr(),
			"name":        nameAttr("Name."),
			"description": textAttr(1000),
			"created_at":  stableString("Creation time."),
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Delete: true}),
		},
	}
}

func (m *projectModel) apply(p *manageit.Project) {
	m.ID = types.StringValue(p.ID)
	m.Name = types.StringValue(p.Name)
	m.Description = optString(p.Description, m.Description)
	m.CreatedAt = timeValue(p.CreatedAt)
}

func (r *projectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, err := r.d.client.Projects.Create(ctx, manageit.ProjectCreateRequest{
		Name:        plan.Name.ValueString(),
		Description: plan.Description.ValueString(),
	})
	if err != nil {
		addError(&resp.Diagnostics, "Creating the project failed", err)
		return
	}
	plan.apply(project)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Read never removes a project from state: with another account's token or
// another installation's address, a project that exists would look deleted.
func (r *projectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, err := r.d.client.Projects.Get(ctx, state.ID.ValueString())
	if manageit.IsNotFound(err) {
		resp.Diagnostics.AddError("Project not found",
			"The project "+state.ID.ValueString()+" cannot be found. Check the token and base_url. "+
				"If the project was deleted, remove it and its resources from the state with \"terraform state rm\".")
		return
	}
	if err != nil {
		addError(&resp.Diagnostics, "Reading the project failed", err)
		return
	}
	state.apply(project)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *projectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, err := r.d.client.Projects.Update(ctx, plan.ID.ValueString(), manageit.ProjectUpdateRequest{
		Name:        manageit.Ptr(plan.Name.ValueString()),
		Description: manageit.Ptr(plan.Description.ValueString()),
	})
	if err != nil {
		addError(&resp.Diagnostics, "Updating the project failed", err)
		return
	}
	created := plan.CreatedAt
	plan.apply(project)
	plan.CreatedAt = created
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, projectDeleteTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Servers and disks destroyed just before are still being torn down, so the
	// delete is repeated while the project is not empty.
	var refused error
	for {
		err := r.d.client.Projects.Delete(ctx, state.ID.ValueString())
		// Not found counts as deleted only after the project has answered an
		// earlier attempt: else the token or the address may be another one.
		if err == nil || (manageit.IsNotFound(err) && refused != nil) {
			return
		}
		if manageit.IsConflict(err) {
			refused = err
		} else if refused == nil || ctx.Err() == nil {
			detail := explain(err)
			if manageit.IsNotFound(err) {
				detail += "\n\nCheck the token and base_url. If the project was deleted, remove it from the state with \"terraform state rm\"."
			}
			resp.Diagnostics.AddError("Deleting the project failed", detail)
			return
		}
		select {
		case <-ctx.Done():
			resp.Diagnostics.AddError("The project is not empty", explain(refused)+
				"\n\nDelete what remains, or raise timeouts { delete } if it is still being removed, and destroy again.")
			return
		case <-time.After(r.d.emptyPoll):
		}
	}
}

func (r *projectResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "id")
}
