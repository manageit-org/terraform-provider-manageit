package provider

import (
	"context"
	"fmt"
	"regexp"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

type bucketResource struct{ base }

func newBucketResource() resource.Resource { return &bucketResource{base{name: "bucket"}} }

type bucketModel struct {
	ID         types.String `tfsdk:"id"`
	Name       types.String `tfsdk:"name"`
	Visibility types.String `tfsdk:"visibility"`
	CreatedAt  types.String `tfsdk:"created_at"`
}

func (r *bucketResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An S3-compatible object storage bucket. Only an empty bucket can be deleted. The S3 endpoint and keys are shown in the dashboard. A bucket belongs to the account, not to a project.",
		Attributes: map[string]schema.Attribute{
			"id": idAttr(),
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Bucket name: 3 to 63 lower-case letters, digits, dots and hyphens. Changing it replaces the bucket.",
				Validators: []validator.String{stringvalidator.RegexMatches(
					regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`), "must be 3 to 63 lower-case letters, digits, dots and hyphens")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"visibility": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("private"),
				MarkdownDescription: "`private` (default) or `public`, which lets anyone read the objects.",
				Validators:          []validator.String{stringvalidator.OneOf("private", "public")},
			},
			"created_at": stableString("Creation time."),
		},
	}
}

func (m *bucketModel) apply(b *manageit.Bucket) {
	m.ID = types.StringValue(b.ID)
	m.Name = types.StringValue(b.Name)
	m.Visibility = types.StringValue(string(b.Visibility))
	m.CreatedAt = timeValue(b.CreatedAt)
}

// bucketMissing reports whether err says that the bucket no longer exists. A
// bucket has no project to check, so a 404 counts only while the account's
// buckets can be listed and it is not among them. That keeps the state when
// they cannot be listed, but not against a valid token for another API.
func (d *providerData) bucketMissing(ctx context.Context, id string, err error) (bool, error) {
	if !manageit.IsNotFound(err) {
		return false, err
	}
	buckets, listErr := d.client.Buckets.List(ctx)
	if listErr != nil {
		return false, fmt.Errorf("%w\n\nThe account's buckets cannot be listed either (%v). Check the token and base_url. "+
			"Nothing was removed from state", err, listErr)
	}
	if slices.ContainsFunc(buckets, func(b manageit.Bucket) bool { return b.ID == id }) {
		return false, err
	}
	return true, nil
}

func (r *bucketResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan bucketModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var bucket *manageit.Bucket
	err := r.d.retryStorageBusy(ctx, func() (err error) {
		bucket, err = r.d.client.Buckets.Create(ctx, manageit.BucketCreateRequest{
			Name:       plan.Name.ValueString(),
			Visibility: manageit.BucketVisibility(plan.Visibility.ValueString()),
		})
		return err
	})
	if err != nil {
		addError(&resp.Diagnostics, "Creating the bucket failed", err)
		return
	}
	plan.apply(bucket)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *bucketResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state bucketModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	bucket, err := r.d.client.Buckets.Get(ctx, state.ID.ValueString())
	if err != nil {
		gone, err := r.d.bucketMissing(ctx, state.ID.ValueString(), err)
		if gone {
			resp.State.RemoveResource(ctx)
			return
		}
		addError(&resp.Diagnostics, "Reading the bucket failed", err)
		return
	}
	state.apply(bucket)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *bucketResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan bucketModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.d.retryStorageBusy(ctx, func() error {
		_, err := r.d.client.Buckets.Update(ctx, plan.ID.ValueString(),
			manageit.BucketUpdateRequest{Visibility: manageit.BucketVisibility(plan.Visibility.ValueString())})
		return err
	})
	if err != nil {
		addError(&resp.Diagnostics, "Updating the bucket failed", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete retries only while the account is busy: another conflict means the
// bucket still has objects.
func (r *bucketResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state bucketModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.d.retryStorageBusy(ctx, func() error { return r.d.client.Buckets.Delete(ctx, state.ID.ValueString()) })
	if err == nil {
		return
	}
	if gone, err := r.d.bucketMissing(ctx, state.ID.ValueString(), err); !gone {
		addError(&resp.Diagnostics, "Deleting the bucket failed", err)
	}
}

func (r *bucketResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importParts(ctx, req, resp, "id")
}
