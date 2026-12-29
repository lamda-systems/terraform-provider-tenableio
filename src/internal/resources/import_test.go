package resources

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/lamda-systems/terraform-provider-tenableio/internal/client"
)

const (
	importScheduleUUID = "b0eeabbe-a612-429a-a60e-0f68eafb8c36f60557ee0e264228"
	importScanUUID     = "c1d84965-c4c6-47ea-99c6-2111b803bcae"
	importObjectUUID   = "9bd87b50-7349-4a52-8a41-573b9a4b9bb6"
)

// runImport drives ImportState the way the framework does, against a server
// that answers only the given paths.
func runImport(t *testing.T, r resource.ResourceWithImportState, bodies map[string]string, id string) *resource.ImportStateResponse {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, ok := bodies[req.URL.Path]
		if !ok {
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)

	ctx := context.Background()
	r.(resource.ResourceWithConfigure).Configure(ctx, resource.ConfigureRequest{
		ProviderData: client.New("access", "secret", server.URL, "", "", "test"),
	}, &resource.ConfigureResponse{})

	var schema resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schema)
	resp := &resource.ImportStateResponse{State: tfsdk.State{
		Schema: schema.Schema,
		Raw:    tftypes.NewValue(schema.Schema.Type().TerraformType(ctx), nil),
	}}
	r.ImportState(ctx, resource.ImportStateRequest{ID: id}, resp)
	return resp
}

func importErrors(resp *resource.ImportStateResponse) string {
	var all []string
	for _, d := range resp.Diagnostics.Errors() {
		all = append(all, d.Summary()+": "+d.Detail())
	}
	return strings.Join(all, "\n")
}

func TestScanImport(t *testing.T) {
	t.Parallel()

	// The shape Tenable.io documents: scanner_name is a scanner's name, and the
	// template is only in the list.
	const details = `{"info":{"object_id":32,"name":"Nightly","scanner_name":"Local Scanner","tag_targets":null}}`
	const list = `{"scans":[
		{"id":31,"name":"Other","uuid":null,"schedule_uuid":"00000000-0000-0000-0000-000000000000"},
		{"id":32,"name":"Nightly","uuid":"` + importScanUUID + `","schedule_uuid":"` + importScheduleUUID + `",
		 "template_uuid":"other-template","wizard_uuid":"tenable-template"}]}`

	tests := []struct {
		name, id, details, list string
		wantTemplate            string
		wantTags                int
	}{
		{name: "numeric id", id: "32", details: details, list: list, wantTemplate: "tenable-template"},
		{name: "schedule_uuid", id: importScheduleUUID, details: details, list: list, wantTemplate: "tenable-template"},
		{name: "schedule_uuid in upper case", id: strings.ToUpper(importScheduleUUID), details: details, list: list, wantTemplate: "tenable-template"},
		{name: "uuid", id: importScanUUID, details: details, list: list, wantTemplate: "tenable-template"},
		{name: "numeric id missing from the list", id: "32", details: details, list: `{"scans":[]}`},
		{
			name: "tag targets", id: "32", list: list, wantTemplate: "tenable-template", wantTags: 2,
			details: `{"info":{"object_id":32,"name":"Nightly","tag_targets":["a","b"]}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			resp := runImport(t, &ScanResource{}, map[string]string{"/scans": tt.list, "/scans/32": tt.details}, tt.id)
			if resp.Diagnostics.HasError() {
				t.Fatalf("import failed: %s", importErrors(resp))
			}
			var state ScanResourceModel
			if diags := resp.State.Get(context.Background(), &state); diags.HasError() {
				t.Fatalf("reading state: %v", diags)
			}
			if state.ID.ValueInt64() != 32 || state.Name.ValueString() != "Nightly" {
				t.Errorf("imported id %s, name %s", state.ID, state.Name)
			}
			if got := state.TemplateUUID.ValueString(); got != tt.wantTemplate {
				t.Errorf("template_uuid = %q, want %q", got, tt.wantTemplate)
			}
			if got := len(state.TagTargets.Elements()); got != tt.wantTags || state.TagTargets.IsNull() != (tt.wantTags == 0) {
				t.Errorf("tag_targets = %s, want %d entries", state.TagTargets, tt.wantTags)
			}
		})
	}

	t.Run("unknown uuid", func(t *testing.T) {
		t.Parallel()
		resp := runImport(t, &ScanResource{}, map[string]string{"/scans": list}, importObjectUUID)
		if got := importErrors(resp); !strings.Contains(got, "schedule_uuid") || !strings.Contains(got, "tenableio_scans") {
			t.Errorf("error does not say what to pass: %q", got)
		}
	})
}

func TestImportByIDOrUUID(t *testing.T) {
	t.Parallel()

	resources := []struct {
		name, path, body string
		new              func() resource.ResourceWithImportState
	}{
		{"exclusion", "/exclusions/", `{"id":77,"name":"Window","members":"10.0.0.1","schedule":{"enabled":false}}`,
			func() resource.ResourceWithImportState { return &ExclusionResource{} }},
		{"agent_group", "/scanners/null/agent-groups/", `{"id":77,"name":"Linux"}`,
			func() resource.ResourceWithImportState { return &AgentGroupResource{} }},
	}
	for _, r := range resources {
		for _, id := range []string{"77", importObjectUUID} {
			t.Run(r.name+"/"+id, func(t *testing.T) {
				t.Parallel()
				resp := runImport(t, r.new(), map[string]string{r.path + id: r.body}, id)
				if resp.Diagnostics.HasError() {
					t.Fatalf("import failed: %s", importErrors(resp))
				}
				var raw map[string]tftypes.Value
				if err := resp.State.Raw.As(&raw); err != nil {
					t.Fatal(err)
				}
				if want := tftypes.NewValue(tftypes.Number, 77); !raw["id"].Equal(want) {
					t.Errorf("id = %s, want the numeric id 77", raw["id"])
				}
			})
		}
	}
}

func TestImportRejectsUnusableIDs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		r    resource.ResourceWithImportState
		id   string
		want []string
	}{
		{"scan by name", &ScanResource{}, "Nightly", []string{"numeric id or its uuid", "tenableio_scans"}},
		{"exclusion by name", &ExclusionResource{}, "Window", []string{"numeric id or its uuid", "tenableio_exclusions"}},
		{"agent group path", &AgentGroupResource{}, "../1", []string{"numeric id or its uuid", "tenableio_agent_groups"}},
		{"folder by uuid", &FolderResource{}, importObjectUUID, []string{"numeric id", "does not accept", "tenableio_folders"}},
		{"policy by uuid", &PolicyResource{}, importObjectUUID, []string{"numeric id", "does not accept", "tenableio_scan_templates_custom"}},
		{"template by uuid", &ScanTemplateCustomResource{}, "template-" + importScheduleUUID, []string{"numeric id", "does not accept", "tenableio_scan_templates_custom"}},
		{"folder by name", &FolderResource{}, "qa", []string{"numeric id", "tenableio_folders"}},
		{"zero", &FolderResource{}, "0", []string{"numeric id"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := importErrors(runImport(t, tt.r, nil, tt.id))
			for _, want := range tt.want {
				if !strings.Contains(got, want) {
					t.Errorf("error %q does not mention %q", got, want)
				}
			}
			if strings.Contains(got, "ParseInt") || strings.Contains(got, "Atoi") {
				t.Errorf("error leaks the Go parser: %q", got)
			}
		})
	}
}
