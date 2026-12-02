package shim

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/wundergraph/cosmo/connect-go/gen/proto/wg/cosmo/platform/v1"
	"github.com/wundergraph/cosmo/terraform-provider-cosmo/internal/api"
)

func configureProvider(t *testing.T, url string, headers map[string]tftypes.Value) *provider.ConfigureResponse {
	t.Helper()
	ctx := context.Background()
	p := NewProvider("test")()
	var schemaResp provider.SchemaResponse
	p.Schema(ctx, provider.SchemaRequest{}, &schemaResp)

	headersValue := tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, nil)
	if headers != nil {
		headersValue = tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, headers)
	}
	raw := tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), map[string]tftypes.Value{
		"api_url":             tftypes.NewValue(tftypes.String, url),
		"api_key":             tftypes.NewValue(tftypes.String, "test-key"),
		additionalHeadersAttr: headersValue,
	})
	resp := &provider.ConfigureResponse{}
	p.Configure(ctx, provider.ConfigureRequest{Config: tfsdk.Config{Raw: raw, Schema: schemaResp.Schema}}, resp)
	return resp
}

func TestConfigureAdditionalHeaders(t *testing.T) {
	var got http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)

	resp := configureProvider(t, server.URL, map[string]tftypes.Value{
		"X-Test-One": tftypes.NewValue(tftypes.String, "one"),
		"X-Test-Two": tftypes.NewValue(tftypes.String, "two"),
	})
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	client := resp.ResourceData.(*api.PlatformClient)
	_, _ = client.Client.GetNamespaces(context.Background(), connect.NewRequest(&platformv1.GetNamespacesRequest{}))

	for name, want := range map[string]string{
		"X-Test-One":    "one",
		"X-Test-Two":    "two",
		"Authorization": "Bearer test-key",
	} {
		if v := got.Get(name); v != want {
			t.Errorf("header %s = %q, want %q", name, v, want)
		}
	}
	if resp.DataSourceData != resp.ResourceData {
		t.Error("data sources and resources must share the client")
	}
}

func TestConfigureWithoutAdditionalHeaders(t *testing.T) {
	var got http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)

	resp := configureProvider(t, server.URL, nil)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	client := resp.ResourceData.(*api.PlatformClient)
	_, _ = client.Client.GetNamespaces(context.Background(), connect.NewRequest(&platformv1.GetNamespacesRequest{}))
	if v := got.Get("Authorization"); v != "Bearer test-key" {
		t.Errorf("Authorization = %q", v)
	}
}

func TestConfigureRejectsReservedHeaders(t *testing.T) {
	for _, name := range []string{"Authorization", "host", "Content-Type", "Connect-Protocol-Version", "bad name"} {
		resp := configureProvider(t, "http://localhost", map[string]tftypes.Value{
			name: tftypes.NewValue(tftypes.String, "x"),
		})
		if !resp.Diagnostics.HasError() {
			t.Errorf("header %q was accepted", name)
		}
		for _, d := range resp.Diagnostics {
			if strings.Contains(d.Detail(), "test-key") {
				t.Error("diagnostic leaked the API key")
			}
		}
	}
}
