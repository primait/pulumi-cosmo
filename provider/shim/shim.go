package shim

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/function"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/wundergraph/cosmo/connect-go/gen/proto/wg/cosmo/platform/v1/platformv1connect"
	"github.com/wundergraph/cosmo/terraform-provider-cosmo/internal/api"
	internalprovider "github.com/wundergraph/cosmo/terraform-provider-cosmo/internal/provider"
	"github.com/wundergraph/cosmo/terraform-provider-cosmo/internal/utils"
	"golang.org/x/net/http/httpguts"
)

const (
	additionalHeadersAttr = "additional_headers"
	defaultAPIURL         = "https://cosmo-cp.wundergraph.com"
)

func NewProvider(version string) func() provider.Provider {
	upstream := internalprovider.New(version)
	return func() provider.Provider {
		return &headersProvider{Provider: upstream()}
	}
}

type headersProvider struct {
	provider.Provider
}

var (
	_ provider.Provider              = (*headersProvider)(nil)
	_ provider.ProviderWithFunctions = (*headersProvider)(nil)
)

func (p *headersProvider) Schema(ctx context.Context, req provider.SchemaRequest, resp *provider.SchemaResponse) {
	p.Provider.Schema(ctx, req, resp)
	resp.Schema.Attributes[additionalHeadersAttr] = schema.MapAttribute{
		ElementType:         types.StringType,
		Optional:            true,
		Sensitive:           true,
		MarkdownDescription: "Additional HTTP headers sent with every Cosmo API request.",
	}
}

func (p *headersProvider) Functions(ctx context.Context) []func() function.Function {
	if f, ok := p.Provider.(provider.ProviderWithFunctions); ok {
		return f.Functions(ctx)
	}
	return nil
}

func (p *headersProvider) Configure(
	ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse,
) {
	var headers types.Map
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(additionalHeadersAttr), &headers)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if headers.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root(additionalHeadersAttr), "Unknown additional headers",
			"additional_headers must be known when the provider is configured.")
		return
	}
	extra := map[string]string{}
	resp.Diagnostics.Append(headers.ElementsAs(ctx, &extra, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := validateHeaders(extra); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root(additionalHeadersAttr), "Invalid additional headers", err.Error())
		return
	}

	var upstreamSchema provider.SchemaResponse
	p.Provider.Schema(ctx, provider.SchemaRequest{}, &upstreamSchema)
	config, err := stripAttribute(ctx, req.Config, upstreamSchema.Schema)
	if err != nil {
		resp.Diagnostics.AddError("Error configuring client", err.Error())
		return
	}
	req.Config = config
	p.Provider.Configure(ctx, req, resp)
	if resp.Diagnostics.HasError() || len(extra) == 0 {
		return
	}

	client, ok := resp.ResourceData.(*api.PlatformClient)
	if !ok {
		resp.Diagnostics.AddError("Error configuring client", "unexpected client type")
		return
	}
	var apiURL, apiKey types.String
	resp.Diagnostics.Append(config.GetAttribute(ctx, path.Root("api_url"), &apiURL)...)
	resp.Diagnostics.Append(config.GetAttribute(ctx, path.Root("api_key"), &apiKey)...)
	if resp.Diagnostics.HasError() {
		return
	}
	url := firstNonEmpty(apiURL.ValueString(), os.Getenv(utils.EnvCosmoApiUrl), defaultAPIURL)
	key := firstNonEmpty(apiKey.ValueString(), os.Getenv(utils.EnvCosmoApiKey))

	httpClient := &http.Client{Transport: &headersTransport{
		base:    &http.Transport{Proxy: http.ProxyFromEnvironment},
		apiKey:  key,
		headers: extra,
	}}
	client.Client = platformv1connect.NewPlatformServiceClient(httpClient, url)
	resp.DataSourceData = client
	resp.ResourceData = client
}

func stripAttribute(ctx context.Context, config tfsdk.Config, upstream schema.Schema) (tfsdk.Config, error) {
	var values map[string]tftypes.Value
	if err := config.Raw.As(&values); err != nil {
		return tfsdk.Config{}, fmt.Errorf("reading provider configuration: %w", err)
	}
	delete(values, additionalHeadersAttr)
	return tfsdk.Config{
		Raw:    tftypes.NewValue(upstream.Type().TerraformType(ctx), values),
		Schema: upstream,
	}, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func validateHeaders(headers map[string]string) error {
	for name, value := range headers {
		if !httpguts.ValidHeaderFieldName(name) {
			return fmt.Errorf("%q is not a valid header name", name)
		}
		if !httpguts.ValidHeaderFieldValue(value) {
			return fmt.Errorf("the value of header %q is not valid", name)
		}
		switch lower := strings.ToLower(name); lower {
		case "authorization", "host", "content-type", "content-length", "content-encoding", "accept-encoding":
			return fmt.Errorf("header %q is managed by the provider and cannot be set", name)
		default:
			if strings.HasPrefix(lower, "connect-") {
				return fmt.Errorf("header %q is managed by the provider and cannot be set", name)
			}
		}
	}
	return nil
}

type headersTransport struct {
	base    http.RoundTripper
	apiKey  string
	headers map[string]string
}

func (t *headersTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	for name, value := range t.headers {
		req.Header.Set(name, value)
	}
	req.Header.Set("Authorization", "Bearer "+t.apiKey)
	return t.base.RoundTrip(req)
}
