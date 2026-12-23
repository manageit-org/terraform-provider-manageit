package provider

import (
	"context"
	"net/netip"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// The platform answers with addresses in one spelling, so another one in the
// configuration would look like a change on every plan, and here a change
// replaces the resource.
type canonical struct{ cidr bool }

func (c canonical) Description(context.Context) string {
	if c.cidr {
		return "must be a network address with a prefix length, in canonical spelling, such as 10.10.0.0/24"
	}
	return "must be an IP address in canonical spelling"
}

func (c canonical) MarkdownDescription(ctx context.Context) string { return c.Description(ctx) }

func (c canonical) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	var want string
	if c.cidr {
		if prefix, err := netip.ParsePrefix(value); err == nil {
			want = prefix.Masked().String()
		}
	} else if address, err := netip.ParseAddr(value); err == nil && address.Zone() == "" {
		want = address.String()
	}
	switch want {
	case value:
	case "":
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid address", "The value "+c.Description(ctx)+".")
	default:
		resp.Diagnostics.AddAttributeError(req.Path, "Address not in canonical spelling", "Write it as "+want+".")
	}
}

// spelled returns an address or range the platform answered with in the
// canonical spelling, which is the one the configuration is held to.
func spelled(value string) string {
	if prefix, err := netip.ParsePrefix(value); err == nil {
		return prefix.Masked().String()
	}
	if address, err := netip.ParseAddr(value); err == nil {
		return address.String()
	}
	return value
}

var (
	canonicalIP   = canonical{}
	canonicalCIDR = canonical{cidr: true}
)
