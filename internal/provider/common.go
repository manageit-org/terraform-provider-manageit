package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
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

// base is embedded in every resource.
type base struct {
	name string
	d    *providerData
}

func (b *base) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + b.name
}

func (b *base) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("got %T", req.ProviderData))
		return
	}
	b.d = data
}

// project returns the project a new resource goes into.
func (b *base) project(value types.String, diags *diag.Diagnostics) string {
	if !value.IsNull() && !value.IsUnknown() && value.ValueString() != "" {
		return value.ValueString()
	}
	if b.d.defaultProject == "" {
		diags.AddAttributeError(path.Root("project"), "Missing project",
			"Set \"project\" on the resource, the provider's \"project\", or the MANAGEIT_PROJECT environment variable.")
	}
	return b.d.defaultProject
}

// importParts splits an import ID such as "project_id/id" and stores the
// parts in the named attributes.
func importParts(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse, attributes ...string) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != len(attributes) || slices.Contains(parts, "") {
		names := make([]string, len(attributes))
		for i, attribute := range attributes {
			if attribute == "id" {
				names[i] = "id"
			} else {
				names[i] = attribute + "_id"
			}
		}
		resp.Diagnostics.AddError("Invalid import ID", "Expected "+strings.Join(names, "/")+".")
		return
	}
	for _, part := range parts {
		if !validID(part) {
			resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("%q is not an ID: IDs hold only letters, digits, \"-\" and \"_\".", part))
			return
		}
	}
	for i, attribute := range attributes {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(attribute), parts[i])...)
	}
}

// Schema pieces.

func idAttr() schema.StringAttribute {
	return schema.StringAttribute{
		Computed:            true,
		MarkdownDescription: "ID.",
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

func stableString(description string) schema.StringAttribute {
	return schema.StringAttribute{
		Computed:            true,
		MarkdownDescription: description,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

// projectAttr keeps the project a resource was created in: a changed provider
// default does not move, and so does not destroy, anything.
func projectAttr() schema.StringAttribute {
	return schema.StringAttribute{
		Optional:            true,
		Computed:            true,
		MarkdownDescription: "Project ID. Defaults to the provider's `project`. Changing it replaces the resource.",
		PlanModifiers: []planmodifier.String{
			stringplanmodifier.UseStateForUnknown(),
			stringplanmodifier.RequiresReplaceIfConfigured(),
		},
	}
}

// parentAttr is a required reference that cannot change.
func parentAttr(description string) schema.StringAttribute {
	return schema.StringAttribute{
		Required:            true,
		MarkdownDescription: description + " Changing it replaces the resource.",
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
}

// The API trims the ends of every string, which would then look like drift.
type trimmedValidator struct{}

func (trimmedValidator) Description(context.Context) string {
	return "must not start or end with whitespace"
}

func (v trimmedValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v trimmedValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if value := req.ConfigValue.ValueString(); strings.TrimSpace(value) != value {
		resp.Diagnostics.AddAttributeError(req.Path, "Surrounding whitespace", "The value "+v.Description(ctx)+" (the API removes it). Use trimspace().")
	}
}

func nameAttr(description string) schema.StringAttribute {
	return schema.StringAttribute{
		Required:            true,
		MarkdownDescription: description,
		Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, 255), trimmedValidator{}},
	}
}

func textAttr(max int) schema.StringAttribute {
	return schema.StringAttribute{
		Optional:            true,
		MarkdownDescription: "Description.",
		Validators:          []validator.String{stringvalidator.UTF8LengthAtMost(max), trimmedValidator{}},
	}
}

// Value conversion.

// optString maps an API string, where empty means unset, onto a value that was
// prior in state or plan.
func optString(api string, prior types.String) types.String {
	if api == "" {
		if !prior.IsNull() && !prior.IsUnknown() && prior.ValueString() == "" {
			return prior
		}
		return types.StringNull()
	}
	return types.StringValue(api)
}

func strOrNull(api string) types.String {
	if api == "" {
		return types.StringNull()
	}
	return types.StringValue(api)
}

func intPtr(v types.Int64) *int {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	i := int(v.ValueInt64())
	return &i
}

func boolPtr(v types.Bool) *bool {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	b := v.ValueBool()
	return &b
}

func timeValue(t time.Time) types.String {
	if t.IsZero() {
		return types.StringNull()
	}
	return types.StringValue(t.UTC().Format(time.RFC3339))
}

// changed reports whether a planned value differs from the state.
func changed(plan, state attr.Value) bool { return !plan.Equal(state) }

func stringSet(values []string) types.Set {
	sort.Strings(values)
	elements := make([]attr.Value, len(values))
	for i, v := range values {
		elements[i] = types.StringValue(v)
	}
	return types.SetValueMust(types.StringType, elements)
}

func setStrings(ctx context.Context, set types.Set, diags *diag.Diagnostics) []string {
	out := []string{}
	if set.IsNull() || set.IsUnknown() {
		return out
	}
	diags.Append(set.ElementsAs(ctx, &out, false)...)
	sort.Strings(out)
	return out
}

func difference(a, b []string) []string {
	var out []string
	for _, v := range a {
		if !slices.Contains(b, v) {
			out = append(out, v)
		}
	}
	return out
}

// Errors.

// addError reports err with advice where the cause is known.
func addError(diags *diag.Diagnostics, summary string, err error) {
	diags.AddError(summary, explain(err))
}

func explain(err error) string {
	message := err.Error()
	var apiErr *manageit.APIError
	var requestErr *manageit.RequestError
	var stateErr *manageit.StateError
	switch {
	case manageit.IsInsufficientCredit(err):
		message = "The account needs credit. Top up at https://console.manageit.dev and apply again.\n\n" + message
	case errors.As(err, &stateErr):
		if stateErr.Fault != "" {
			message = "The platform reports: " + stateErr.Fault + "\n\n" + message
		}
	case errors.As(err, &apiErr) && apiErr.OutcomeUnknown:
		message += "\n\nThe create may have happened. Check the dashboard before applying again, and import the resource if it exists."
	case errors.As(err, &apiErr) && len(apiErr.Remaining) > 0:
		parts := make([]string, 0, len(apiErr.Remaining))
		for kind, count := range apiErr.Remaining {
			parts = append(parts, fmt.Sprintf("%s: %d", kind, count))
		}
		sort.Strings(parts)
		message += "\n\nStill in the project: " + strings.Join(parts, ", ") + "."
	case errors.As(err, &requestErr) && requestErr.IdempotencyKey != "":
		message += "\n\nThe request got no answer, so the resource may exist. Check the dashboard before applying again, and import it if it does."
	}
	return message
}

// Waiting.

// wait calls done every poll interval until it reports true or fails.
func (d *providerData) wait(ctx context.Context, done func() (bool, error)) error {
	for {
		ok, err := done()
		if err != nil || ok {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting: %w", ctx.Err())
		case <-time.After(d.poll):
		}
	}
}

// retryBusy repeats fn while it fails with a conflict, a few times only: many
// conflicts are permanent.
func (d *providerData) retryBusy(ctx context.Context, fn func() error) error {
	return d.retryWhile(ctx, 6, manageit.IsConflict, fn)
}

// retryStorageBusy repeats fn while another change to the storage account runs.
// The account takes one change at a time and Terraform sends ten at once. Other
// conflicts, such as a bucket that still has objects, are permanent.
func (d *providerData) retryStorageBusy(ctx context.Context, fn func() error) error {
	return d.retryWhile(ctx, 30, func(err error) bool {
		var apiErr *manageit.APIError
		return errors.As(err, &apiErr) && apiErr.Code == "storage_account_busy"
	}, fn)
}

func (d *providerData) retryWhile(ctx context.Context, attempts int, busy func(error) bool, fn func() error) error {
	for attempt := 1; ; attempt++ {
		err := fn()
		if !busy(err) || manageit.IsOutcomeUnknown(err) || attempt >= attempts {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), err)
		case <-time.After(d.poll):
		}
	}
}

// Missing resources.

// missing reports whether err says that something in the project no longer
// exists. A 404 counts only while the project itself can be read, so that a
// wrong token, address or project ID can never empty the state.
func (d *providerData) missing(ctx context.Context, project string, err error) (bool, error) {
	if !manageit.IsNotFound(err) {
		return false, err
	}
	if _, projectErr := d.client.Projects.Get(ctx, project); projectErr != nil {
		return false, fmt.Errorf("%w\n\nThe project %s cannot be read either (%v). Check the token, base_url and project. "+
			"Nothing was removed from state. If the project really was deleted, run \"terraform state rm\" for its resources", err, project, projectErr)
	}
	return true, nil
}

// readFailed handles a failed Read: a resource that is gone leaves the state.
func (d *providerData) readFailed(ctx context.Context, project, what string, err error, resp *resource.ReadResponse) {
	gone, err := d.missing(ctx, project, err)
	if gone {
		resp.State.RemoveResource(ctx)
		return
	}
	addError(&resp.Diagnostics, "Reading the "+what+" failed", err)
}

// deleted turns "gone already" into success.
func (d *providerData) deleted(ctx context.Context, project string, err error) error {
	if err == nil {
		return nil
	}
	gone, err := d.missing(ctx, project, err)
	if gone {
		return nil
	}
	return err
}

// deleteRetrying deletes something that may be busy for a while, such as a
// network whose server was just deleted.
func (d *providerData) deleteRetrying(ctx context.Context, project string, fn func() error) error {
	return d.deleted(ctx, project, d.client.RetryOnConflict(ctx, fn))
}
