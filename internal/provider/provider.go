// Package provider implements the ManageIT Cloud provider.
package provider

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	manageit "github.com/manageit-org/manageit-cloud-go"
)

// Options adjust the provider. Tests use them to poll quickly.
type Options struct {
	// PollInterval is how often waits poll at first.
	PollInterval time.Duration
	// ProjectPollInterval is how often deleting a project that is not yet empty
	// is retried.
	ProjectPollInterval time.Duration
}

type manageitProvider struct {
	version string
	options Options
}

// New returns the provider.
func New(version string) func() provider.Provider {
	return NewWithOptions(version, Options{})
}

// NewWithOptions returns the provider with adjusted timing.
func NewWithOptions(version string, options Options) func() provider.Provider {
	return func() provider.Provider {
		if options.PollInterval <= 0 {
			options.PollInterval = manageit.DefaultPollInterval
		}
		if options.ProjectPollInterval <= 0 {
			options.ProjectPollInterval = 10 * time.Second
		}
		return &manageitProvider{version: version, options: options}
	}
}

// providerData is what every resource and data source works with.
type providerData struct {
	client         *manageit.Client
	api            rawAPI
	defaultProject string
	poll           time.Duration
	// emptyPoll is how often a project that still has things in it is retried.
	emptyPoll time.Duration

	// A load balancer takes one change at a time.
	mu            sync.Mutex
	loadBalancers map[string]chan struct{}

	// The platform attaches the disks of a server one by one, and a call that
	// waits too long for its turn there can get lost.
	attaching chan struct{}
}

// maxAttaching is how many disks are attached at once.
const maxAttaching = 3

type providerModel struct {
	Token   types.String `tfsdk:"token"`
	BaseURL types.String `tfsdk:"base_url"`
	Project types.String `tfsdk:"project"`
}

func (p *manageitProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "manageit"
	resp.Version = p.version
}

func (p *manageitProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage ManageIT Cloud resources.",
		Attributes: map[string]schema.Attribute{
			"token": schema.StringAttribute{
				Optional:            true,
				Sensitive:           true,
				MarkdownDescription: "API token, created at https://console.manageit.dev/profile/tokens. Or set `MANAGEIT_TOKEN`.",
			},
			"base_url": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "API address ending in `/api/v1`. Or set `MANAGEIT_BASE_URL`. Default `" + manageit.DefaultBaseURL + "`.",
			},
			"project": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "ID of the project resources are created in when they name none. Or set `MANAGEIT_PROJECT`.",
			},
		},
	}
}

func (p *manageitProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var model providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}

	setting := func(value types.String, env, attribute string) string {
		if value.IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root(attribute), "Unknown provider setting",
				"The provider cannot be configured with a value that is only known after apply. Set it directly or use "+env+".")
			return ""
		}
		if !value.IsNull() && value.ValueString() != "" {
			return value.ValueString()
		}
		return os.Getenv(env)
	}

	token := strings.TrimSpace(setting(model.Token, "MANAGEIT_TOKEN", "token"))
	baseURL := setting(model.BaseURL, "MANAGEIT_BASE_URL", "base_url")
	project := setting(model.Project, "MANAGEIT_PROJECT", "project")
	if resp.Diagnostics.HasError() {
		return
	}
	if token == "" {
		resp.Diagnostics.AddAttributeError(path.Root("token"), "Missing API token",
			"Set the provider's token or the MANAGEIT_TOKEN environment variable. Create a token at https://console.manageit.dev/profile/tokens.")
		return
	}
	if baseURL == "" {
		baseURL = manageit.DefaultBaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	userAgent := "terraform-provider-manageit/" + p.version

	client, err := newClient(token, baseURL, userAgent, p.options.PollInterval, requestTimeout)
	if err != nil {
		resp.Diagnostics.AddError("Invalid provider configuration", err.Error())
		return
	}

	data := &providerData{
		client:         client,
		api:            newRawAPI(baseURL, token, userAgent),
		defaultProject: project,
		poll:           p.options.PollInterval,
		emptyPoll:      p.options.ProjectPollInterval,
		loadBalancers:  map[string]chan struct{}{},
		attaching:      make(chan struct{}, maxAttaching),
	}
	resp.ResourceData = data
	resp.DataSourceData = data
}

func (p *manageitProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newProjectResource,
		newSSHKeyResource,
		newNetworkResource,
		newSubnetResource,
		newRouterResource,
		newRouterSubnetResource,
		newFirewallResource,
		newFirewallRuleResource,
		newPlacementGroupResource,
		newServerResource,
		newVolumeResource,
		newVolumeAttachmentResource,
		newFloatingIPResource,
		newFloatingIPAssociationResource,
		newLoadBalancerResource,
		newListenerResource,
		newPoolResource,
		newMemberResource,
		newHealthMonitorResource,
		newBucketResource,
	}
}

func (p *manageitProvider) DataSources(context.Context) []func() datasource.DataSource {
	return dataSources()
}
