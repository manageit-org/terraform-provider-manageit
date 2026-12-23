package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

// A data source is a set of fields. Filters narrow the list; a singular source
// needs exactly one match.

type kind int

const (
	kindString kind = iota
	kindInt
	kindFloat
	kindBool
)

type field struct {
	name        string
	kind        kind
	description string
}

type record map[string]any

type catalog struct {
	name        string
	plural      string
	description string
	fields      []field
	// filters are the fields a caller may set.
	filters []string
	// required are inputs that are not fields of a result.
	required []field
	list     func(context.Context, *providerData, map[string]attr.Value) ([]record, error)
}

var catalogs = []catalog{
	{
		name: "region", plural: "regions", description: "Regions servers can be created in.",
		fields:  []field{{"id", kindInt, "Region ID."}, {"name", kindString, "Name."}, {"ipv6_available", kindBool, "Whether servers can have public IPv6."}},
		filters: []string{"id", "name"},
		list: func(ctx context.Context, d *providerData, _ map[string]attr.Value) ([]record, error) {
			items, err := d.client.Regions.List(ctx)
			out := make([]record, len(items))
			for i, r := range items {
				out[i] = record{"id": r.ID, "name": r.Name, "ipv6_available": r.IPv6Available}
			}
			return out, err
		},
	},
	{
		name: "plan", plural: "plans", description: "Server plans of a region.",
		fields: []field{{"id", kindInt, "Plan ID."}, {"name", kindString, "Name."}, {"vcpu", kindFloat, "Virtual CPUs."}, {"ram", kindInt, "Memory in MB."},
			{"disk", kindInt, "Boot disk in GB."}, {"monthly_price", kindFloat, "Monthly price."}, {"hourly_price", kindFloat, "Hourly price."}},
		filters:  []string{"name", "vcpu", "ram", "disk"},
		required: []field{{"region", kindInt, "Region ID."}},
		list: func(ctx context.Context, d *providerData, in map[string]attr.Value) ([]record, error) {
			items, err := d.client.Plans.List(ctx, int(in["region"].(types.Int64).ValueInt64()))
			out := make([]record, 0, len(items))
			for _, p := range items {
				if p.Active {
					out = append(out, record{"id": p.ID, "name": p.Name, "vcpu": p.VCPU, "ram": p.RAM, "disk": p.Disk, "monthly_price": p.MonthlyPrice, "hourly_price": p.HourlyPrice})
				}
			}
			return out, err
		},
	},
	{
		name: "image", plural: "images", description: "Operating system images.",
		fields: []field{{"id", kindInt, "Image ID."}, {"name", kindString, "Name."}, {"os_family", kindString, "Such as `ubuntu` or `debian`."},
			{"version", kindString, "Such as `24.04`."}, {"min_ram", kindInt, "Least memory in MB."}, {"min_disk", kindInt, "Least disk in GB."}},
		filters: []string{"name", "os_family", "version"},
		list: func(ctx context.Context, d *providerData, _ map[string]attr.Value) ([]record, error) {
			items, err := d.client.Images.List(ctx)
			out := make([]record, len(items))
			for i, m := range items {
				out[i] = record{"id": m.ID, "name": m.Name, "os_family": m.OSFamily, "version": m.Version, "min_ram": m.MinRAM, "min_disk": m.MinDisk}
			}
			return out, err
		},
	},
	{
		name: "load_balancer_plan", plural: "load_balancer_plans", description: "Load balancer plans.",
		fields: []field{{"id", kindInt, "Plan ID."}, {"name", kindString, "Name."}, {"description", kindString, "Description."},
			{"monthly_price", kindFloat, "Monthly price."}, {"hourly_price", kindFloat, "Hourly price."}},
		filters: []string{"name"},
		list: func(ctx context.Context, d *providerData, _ map[string]attr.Value) ([]record, error) {
			items, err := d.client.LoadBalancerFlavors.List(ctx)
			out := make([]record, len(items))
			for i, f := range items {
				out[i] = record{"id": f.ID, "name": f.Name, "description": f.Description, "monthly_price": f.MonthlyPrice, "hourly_price": f.HourlyPrice}
			}
			return out, err
		},
	},
}

// lookups are singular sources for things the account owns.
var lookups = []catalog{
	{
		name: "project", description: "A project, by ID or name.",
		fields:  []field{{"id", kindString, "ID."}, {"name", kindString, "Name."}, {"description", kindString, "Description."}},
		filters: []string{"id", "name"},
		list: func(ctx context.Context, d *providerData, _ map[string]attr.Value) ([]record, error) {
			items, err := d.client.Projects.List(ctx)
			out := make([]record, len(items))
			for i, p := range items {
				out[i] = record{"id": p.ID, "name": p.Name, "description": p.Description}
			}
			return out, err
		},
	},
	{
		name: "ssh_key", description: "An SSH key, by ID or name.",
		fields:  []field{{"id", kindString, "ID."}, {"name", kindString, "Name."}, {"fingerprint", kindString, "Fingerprint."}, {"public_key", kindString, "Public key."}},
		filters: []string{"id", "name"},
		list: inProject(func(ctx context.Context, d *providerData, project string, _ map[string]attr.Value) ([]record, error) {
			items, err := d.client.Keypairs.List(ctx, project)
			out := make([]record, len(items))
			for i, k := range items {
				out[i] = record{"id": k.ID, "name": k.Name, "fingerprint": k.Fingerprint, "public_key": k.PublicKey}
			}
			return out, err
		}),
	},
	{
		name: "network", description: "A private network, by ID or name.",
		fields:  []field{{"id", kindString, "ID."}, {"name", kindString, "Name."}, {"description", kindString, "Description."}, {"mtu", kindInt, "MTU."}},
		filters: []string{"id", "name"},
		list: inProject(func(ctx context.Context, d *providerData, project string, _ map[string]attr.Value) ([]record, error) {
			items, err := d.client.Networks.List(ctx, project)
			out := make([]record, len(items))
			for i, n := range items {
				out[i] = record{"id": n.ID, "name": n.Name, "description": n.Description}
				if n.MTU != nil {
					out[i]["mtu"] = *n.MTU
				}
			}
			return out, err
		}),
	},
	{
		name: "server", description: "A server, by ID, name or system UUID.",
		fields: []field{{"id", kindString, "ID."}, {"name", kindString, "Name."}, {"status", kindString, "Status."}, {"region", kindInt, "Region ID."},
			{"image", kindInt, "Image ID."}, {"plan", kindInt, "Plan ID."}, {"public_ipv4", kindString, "Public IPv4 address."}, {"public_ipv6", kindString, "Public IPv6 address."},
			{"system_uuid", kindString, "UUID the system inside sees."}},
		filters: []string{"id", "name", "system_uuid"},
		list: inProject(func(ctx context.Context, d *providerData, project string, in map[string]attr.Value) ([]record, error) {
			// Narrow by what the API can filter, to fetch less.
			var filter manageit.ServerListOptions
			if v, ok := in["name"].(types.String); ok {
				filter.Name = v.ValueString()
			}
			if v, ok := in["system_uuid"].(types.String); ok {
				filter.SystemUUID = v.ValueString()
			}
			var items []manageit.Server
			var err error
			if filter == (manageit.ServerListOptions{}) {
				items, err = d.client.Servers.List(ctx, project)
			} else {
				items, err = d.client.Servers.ListBy(ctx, project, filter)
			}
			out := make([]record, len(items))
			for i := range items {
				s := &items[i]
				out[i] = record{"id": s.ID, "name": s.Name, "status": string(s.Status), "system_uuid": s.SystemUUID,
					"public_ipv4": publicIPv4(s), "public_ipv6": publicIPv6(s)}
				if s.Region != nil {
					out[i]["region"] = s.Region.ID
				}
				if s.Image != nil {
					out[i]["image"] = s.Image.ID
				}
				if s.Plan != nil {
					out[i]["plan"] = s.Plan.ID
				}
			}
			return out, err
		}),
	},
}

func inProject(list func(context.Context, *providerData, string, map[string]attr.Value) ([]record, error)) func(context.Context, *providerData, map[string]attr.Value) ([]record, error) {
	return func(ctx context.Context, d *providerData, in map[string]attr.Value) ([]record, error) {
		project := d.defaultProject
		if v, ok := in["project"].(types.String); ok && v.ValueString() != "" {
			project = v.ValueString()
		}
		if project == "" {
			return nil, errors.New(`set "project" here, the provider's "project", or MANAGEIT_PROJECT`)
		}
		return list(ctx, d, project, in)
	}
}

func dataSources() []func() datasource.DataSource {
	var out []func() datasource.DataSource
	for _, c := range catalogs {
		out = append(out,
			func() datasource.DataSource { return &catalogDataSource{c: c, many: true} },
			func() datasource.DataSource { return &catalogDataSource{c: c} })
	}
	for _, c := range lookups {
		c.required = []field{{"project", kindString, "Project ID. Defaults to the provider's `project`."}}
		if c.name == "project" {
			c.required = nil
		}
		out = append(out, func() datasource.DataSource { return &catalogDataSource{c: c} })
	}
	return out
}

type catalogDataSource struct {
	c    catalog
	many bool
	d    *providerData
}

func (s *catalogDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	name := s.c.name
	if s.many {
		name = s.c.plural
	}
	resp.TypeName = req.ProviderTypeName + "_" + name
}

func (s *catalogDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("got %T", req.ProviderData))
		return
	}
	s.d = data
}

func attribute(f field, required, optional, computed bool) schema.Attribute {
	switch f.kind {
	case kindInt:
		return schema.Int64Attribute{Required: required, Optional: optional, Computed: computed, MarkdownDescription: f.description}
	case kindFloat:
		return schema.Float64Attribute{Required: required, Optional: optional, Computed: computed, MarkdownDescription: f.description}
	case kindBool:
		return schema.BoolAttribute{Required: required, Optional: optional, Computed: computed, MarkdownDescription: f.description}
	default:
		return schema.StringAttribute{Required: required, Optional: optional, Computed: computed, MarkdownDescription: f.description}
	}
}

func (s *catalogDataSource) isFilter(name string) bool {
	for _, f := range s.c.filters {
		if f == name {
			return true
		}
	}
	return false
}

func (s *catalogDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attributes := map[string]schema.Attribute{}
	nested := map[string]schema.Attribute{}
	for _, f := range s.c.fields {
		if !s.many {
			attributes[f.name] = attribute(f, false, s.isFilter(f.name), true)
			continue
		}
		nested[f.name] = attribute(f, false, false, true)
		if s.isFilter(f.name) && f.name != "id" {
			filter := f
			filter.description = "Only results with this " + f.name + "."
			attributes[f.name] = attribute(filter, false, true, false)
		}
	}
	for _, f := range s.c.required {
		optional := f.kind == kindString
		attributes[f.name] = attribute(f, !optional, optional, false)
	}
	description := s.c.description
	if s.many {
		attributes[s.c.plural] = schema.ListNestedAttribute{Computed: true, MarkdownDescription: "The matches.", NestedObject: schema.NestedAttributeObject{Attributes: nested}}
	} else {
		description += " Exactly one must match."
	}
	resp.Schema = schema.Schema{MarkdownDescription: description, Attributes: attributes}
}

var attrTypes = map[kind]attr.Type{kindString: types.StringType, kindInt: types.Int64Type, kindFloat: types.Float64Type, kindBool: types.BoolType}

func toValue(k kind, v any) attr.Value {
	switch x := v.(type) {
	case string:
		return types.StringValue(x)
	case int:
		return types.Int64Value(int64(x))
	case float64:
		return types.Float64Value(x)
	case bool:
		return types.BoolValue(x)
	}
	switch k {
	case kindInt:
		return types.Int64Null()
	case kindFloat:
		return types.Float64Null()
	case kindBool:
		return types.BoolNull()
	}
	return types.StringNull()
}

// sameValue compares a result with a filter. A UUID may be given in either case.
func sameValue(name string, got, want attr.Value) bool {
	if name == "system_uuid" {
		g, _ := got.(types.String)
		w, _ := want.(types.String)
		return strings.EqualFold(g.ValueString(), w.ValueString())
	}
	return got.Equal(want)
}

func (s *catalogDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config types.Object
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := config.Attributes()
	records, err := s.c.list(ctx, s.d, in)
	if err != nil {
		addError(&resp.Diagnostics, "Reading "+strings.ReplaceAll(s.c.name, "_", " ")+" failed", err)
		return
	}

	kinds := map[string]kind{}
	for _, f := range s.c.fields {
		kinds[f.name] = f.kind
	}
	var matches []record
	for _, r := range records {
		match := true
		for _, name := range s.c.filters {
			want, ok := in[name]
			if ok && !want.IsNull() && !want.IsUnknown() && !sameValue(name, toValue(kinds[name], r[name]), want) {
				match = false
			}
		}
		if match {
			matches = append(matches, r)
		}
	}

	out := map[string]attr.Value{}
	for name, value := range in {
		out[name] = value
	}
	if s.many {
		s.setList(out, matches, &resp.Diagnostics)
	} else {
		if len(matches) != 1 {
			resp.Diagnostics.AddError("Not exactly one match",
				fmt.Sprintf("%d %s match. Narrow the filters so that exactly one does.", len(matches), strings.ReplaceAll(s.c.name, "_", " ")+"s"))
			return
		}
		for _, f := range s.c.fields {
			if given, ok := in[f.name]; ok && !given.IsNull() {
				continue
			}
			out[f.name] = toValue(f.kind, matches[0][f.name])
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	object, d := types.ObjectValue(config.AttributeTypes(ctx), out)
	resp.Diagnostics.Append(d...)
	resp.Diagnostics.Append(resp.State.Set(ctx, object)...)
}

func (s *catalogDataSource) setList(out map[string]attr.Value, matches []record, diags *diag.Diagnostics) {
	itemTypes := map[string]attr.Type{}
	for _, f := range s.c.fields {
		itemTypes[f.name] = attrTypes[f.kind]
	}
	items := make([]attr.Value, len(matches))
	for i, m := range matches {
		values := map[string]attr.Value{}
		for _, f := range s.c.fields {
			values[f.name] = toValue(f.kind, m[f.name])
		}
		item, d := types.ObjectValue(itemTypes, values)
		diags.Append(d...)
		items[i] = item
	}
	list, d := types.ListValue(types.ObjectType{AttrTypes: itemTypes}, items)
	diags.Append(d...)
	out[s.c.plural] = list
}
