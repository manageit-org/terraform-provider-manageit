package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
)

// replaceIfSet replaces the resource when the planned value differs from the
// one in state. A value the state does not have, as after importing something
// the API cannot report, is recorded without replacing. On computed attributes
// it goes after UseStateForUnknown.
type replaceIfSet struct{}

func (replaceIfSet) Description(context.Context) string {
	return "Changing it replaces the resource."
}

func (m replaceIfSet) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func differs(plan, state attr.Value) bool {
	return !state.IsNull() && !plan.Equal(state)
}

func (replaceIfSet) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if !req.State.Raw.IsNull() && req.StateValue.IsNull() && !req.ConfigValue.IsNull() {
		resp.Diagnostics.AddAttributeWarning(req.Path, "Recorded only",
			"The resource exists without this value in the state, so it is recorded and nothing changes. Use -replace to create the resource with it.")
	}
	resp.RequiresReplace = differs(req.PlanValue, req.StateValue)
}

func (replaceIfSet) PlanModifyInt64(_ context.Context, req planmodifier.Int64Request, resp *planmodifier.Int64Response) {
	resp.RequiresReplace = differs(req.PlanValue, req.StateValue)
}

func (replaceIfSet) PlanModifyBool(_ context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	resp.RequiresReplace = differs(req.PlanValue, req.StateValue)
}

func (replaceIfSet) PlanModifySet(_ context.Context, req planmodifier.SetRequest, resp *planmodifier.SetResponse) {
	resp.RequiresReplace = differs(req.PlanValue, req.StateValue)
}
