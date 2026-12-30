package resources

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/lamda-systems/terraform-provider-tenableio/internal/client"
)

func newScanModel() *ScanResourceModel {
	m := &ScanResourceModel{
		Name:         types.StringValue("Nightly"),
		Description:  types.StringValue(""),
		Enabled:      types.BoolValue(true),
		TemplateUUID: types.StringValue("network-template"),
	}
	m.nullCollections()
	return m
}

func withBlocks(t *testing.T, m *ScanResourceModel, set map[settingBlock]map[string]attr.Value) *ScanResourceModel {
	t.Helper()
	for block, value := range blocksWith(t, set) {
		*m.settingBlocks()[block] = *value
	}
	return m
}

func int64Set(ids ...int64) types.Set {
	values := make([]attr.Value, len(ids))
	for i, id := range ids {
		values[i] = types.Int64Value(id)
	}
	return types.SetValueMust(types.Int64Type, values)
}

func messages(diags diag.Diagnostics) string {
	var all []string
	for _, d := range diags {
		all = append(all, d.Severity().String()+": "+d.Summary()+": "+d.Detail())
	}
	return strings.Join(all, "\n")
}

// scanServer answers GETs from bodies and records what is written.
type scanServer struct {
	*httptest.Server
	mu     sync.Mutex
	writes []map[string]any
}

func newScanServer(t *testing.T, bodies map[string]string) (*scanServer, *ScanResource) {
	t.Helper()
	s := &scanServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost || req.Method == http.MethodPut {
			data, _ := io.ReadAll(req.Body)
			var body struct {
				Settings map[string]any `json:"settings"`
			}
			_ = json.Unmarshal(data, &body)
			s.mu.Lock()
			s.writes = append(s.writes, body.Settings)
			s.mu.Unlock()
			if req.Method == http.MethodPost {
				_, _ = fmt.Fprintf(w, `{"scan":{"id":32,"name":%q}}`, body.Settings["name"])
			}
			return
		}
		body, ok := bodies[req.URL.Path]
		if !ok {
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	return s, &ScanResource{client: client.New("access", "secret", s.URL, "", "", "test")}
}

func scanSchema() resource.SchemaResponse {
	var schema resource.SchemaResponse
	(&ScanResource{}).Schema(context.Background(), resource.SchemaRequest{}, &schema)
	return schema
}

func scanState(t *testing.T, m *ScanResourceModel) tfsdk.State {
	t.Helper()
	ctx, schema := context.Background(), scanSchema().Schema
	state := tfsdk.State{Schema: schema, Raw: tftypes.NewValue(schema.Type().TerraformType(ctx), nil)}
	if m != nil {
		if diags := state.Set(ctx, m); diags.HasError() {
			t.Fatalf("building state: %v", diags)
		}
	}
	return state
}

func scanPlan(t *testing.T, m *ScanResourceModel) tfsdk.Plan {
	t.Helper()
	return tfsdk.Plan(scanState(t, m))
}

func form(inputs string) string {
	return `{"settings":{"any":{"groups":[{"inputs":[` + inputs + `]}]}}}`
}

const (
	scanInfo      = `{"info":{"object_id":32,"name":"Nightly","scanner_id":"scanner-uuid"}}`
	scanList      = `{"scans":[{"id":32,"name":"Nightly","wizard_uuid":"network-template"}]}`
	scanTemplates = `{"templates":[{"uuid":"network-template","title":"Network","is_agent":null},
		{"uuid":"agent-template","title":"Agent","is_agent":true}]}`
)

func TestScanValidateConfig(t *testing.T) {
	t.Parallel()

	trigger := func(kind string, interval types.Int64, filename types.String) types.Set {
		return types.SetValueMust(scanTriggerType, []attr.Value{types.ObjectValueMust(scanTriggerType.AttrTypes, map[string]attr.Value{
			"type": types.StringValue(kind), "periodic_hourly_interval": interval, "filename": filename,
		})})
	}
	acl := func(kind string, permissions int64, name types.String) types.Set {
		return types.SetValueMust(scanACLType, []attr.Value{types.ObjectValueMust(scanACLType.AttrTypes, map[string]attr.Value{
			"type": types.StringValue(kind), "permissions": types.Int64Value(permissions), "name": name, "id": types.Int64Null(),
		})})
	}
	ping := map[settingBlock]map[string]attr.Value{blockDiscovery: {"udp_ping": types.BoolValue(true)}}

	tests := []struct {
		name string
		set  func(*ScanResourceModel)
		want string // "" when the configuration is valid
	}{
		{"nothing optional", func(*ScanResourceModel) {}, ""},
		{"settings", func(m *ScanResourceModel) { withBlocks(t, m, ping) }, ""},
		{"settings and a policy", func(m *ScanResourceModel) {
			withBlocks(t, m, ping)
			m.PolicyID = types.Int64Value(4)
		}, "Settings Conflict With policy_id"},
		{"settings and a policy not known yet", func(m *ScanResourceModel) {
			withBlocks(t, m, ping)
			m.PolicyID = types.Int64Unknown()
		}, ""},
		{"a mode and an individual setting", func(m *ScanResourceModel) {
			withBlocks(t, m, map[settingBlock]map[string]attr.Value{blockDiscovery: {
				"mode": types.StringValue("Port scan (all ports)"), "udp_ping": types.BoolValue(true)}})
		}, "Setting Overridden by Mode"},
		{"a scanner and auto-routing", func(m *ScanResourceModel) {
			m.ScannerID, m.TargetNetworkUUID = types.Int64Value(1), types.StringValue("n")
		}, "Conflicting Scanner Selection"},
		{"a periodic trigger", func(m *ScanResourceModel) {
			m.AgentScanLaunchType = types.StringValue("triggered")
			m.Triggers = trigger("periodic", types.Int64Value(24), types.StringNull())
		}, ""},
		{"a trigger on a scheduled scan", func(m *ScanResourceModel) {
			m.Triggers = trigger("periodic", types.Int64Value(24), types.StringNull())
		}, "Triggers Need a Triggered Scan"},
		{"too short an interval", func(m *ScanResourceModel) {
			m.AgentScanLaunchType = types.StringValue("triggered")
			m.Triggers = trigger("periodic", types.Int64Value(6), types.StringNull())
		}, "Invalid Periodic Trigger"},
		{"a file trigger without a file", func(m *ScanResourceModel) {
			m.AgentScanLaunchType = types.StringValue("triggered")
			m.Triggers = trigger("file-exists", types.Int64Null(), types.StringNull())
		}, "Invalid File Trigger"},
		{"a group", func(m *ScanResourceModel) { m.ACLs = acl("group", 16, types.StringValue("Analysts")) }, ""},
		{"a group without a name", func(m *ScanResourceModel) { m.ACLs = acl("group", 16, types.StringNull()) }, "Permission Without a Name"},
		{"a named default", func(m *ScanResourceModel) { m.ACLs = acl("default", 0, types.StringValue("x")) }, "Invalid Default Permission"},
		{"an unknown level", func(m *ScanResourceModel) { m.ACLs = acl("default", 24, types.StringNull()) }, "Invalid Scan Permission"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newScanModel()
			tt.set(m)
			var resp resource.ValidateConfigResponse
			(&ScanResource{}).ValidateConfig(context.Background(), resource.ValidateConfigRequest{
				Config: tfsdk.Config(scanState(t, m)),
			}, &resp)
			got := messages(resp.Diagnostics)
			if tt.want == "" && got != "" || !strings.Contains(got, tt.want) {
				t.Errorf("diagnostics = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestScanModifyPlan(t *testing.T) {
	t.Parallel()

	run := func(t *testing.T, prior, plan *ScanResourceModel) *resource.ModifyPlanResponse {
		t.Helper()
		_, r := newScanServer(t, map[string]string{"/editor/scan/templates": scanTemplates})
		req := resource.ModifyPlanRequest{State: scanState(t, prior), Plan: scanPlan(t, plan)}
		resp := &resource.ModifyPlanResponse{Plan: req.Plan}
		r.ModifyPlan(context.Background(), req, resp)
		return resp
	}
	ping := map[settingBlock]map[string]attr.Value{blockDiscovery: {"udp_ping": types.BoolValue(true)}}

	t.Run("a removed setting is named, and never replaces the scan", func(t *testing.T) {
		t.Parallel()
		prior := withBlocks(t, newScanModel(), ping)
		prior.IncludeAggregate = types.BoolValue(false)
		prior.TargetGroups = int64Set(2) // cleared by the update, so not worth a warning
		resp := run(t, prior, newScanModel())
		got := messages(resp.Diagnostics)
		if resp.Diagnostics.HasError() || !strings.Contains(got, "discovery.udp_ping, include_aggregate.") {
			t.Errorf("diagnostics = %q", got)
		}
		if strings.Contains(got, "target_groups") {
			t.Errorf("warned about a setting the update clears: %q", got)
		}
		if len(resp.RequiresReplace) != 0 {
			t.Errorf("replaces the scan because of %v", resp.RequiresReplace)
		}
	})
	t.Run("a policy not known yet still conflicts", func(t *testing.T) {
		t.Parallel()
		plan := withBlocks(t, newScanModel(), ping)
		plan.PolicyID = types.Int64Unknown()
		if got := messages(run(t, nil, plan).Diagnostics); !strings.Contains(got, "Settings Conflict With policy_id") {
			t.Errorf("diagnostics = %q", got)
		}
	})
	t.Run("moving settings into a policy does not warn", func(t *testing.T) {
		t.Parallel()
		plan := newScanModel()
		plan.PolicyID = types.Int64Value(4)
		if got := messages(run(t, withBlocks(t, newScanModel(), ping), plan).Diagnostics); got != "" {
			t.Errorf("diagnostics = %q, want none", got)
		}
	})
	t.Run("settings of the other kind of template", func(t *testing.T) {
		t.Parallel()
		plan := withBlocks(t, newScanModel(), ping)
		plan.TemplateUUID = types.StringValue("agent-template")
		plan.TargetGroups = int64Set(2)
		got := messages(run(t, nil, plan).Diagnostics)
		if !strings.Contains(got, "discovery.udp_ping is documented only for network") ||
			!strings.Contains(got, "target_groups is documented only for network") {
			t.Errorf("diagnostics = %q", got)
		}
	})
	t.Run("auto-routing drops the scanner carried over from state", func(t *testing.T) {
		t.Parallel()
		prior, plan := newScanModel(), newScanModel()
		prior.ScannerID, plan.ScannerID = types.Int64Value(5), types.Int64Value(5)
		plan.TargetNetworkUUID = types.StringValue("n")
		resp := run(t, prior, plan)
		var got ScanResourceModel
		resp.Plan.Get(context.Background(), &got)
		if !got.ScannerID.IsNull() {
			t.Errorf("scanner_id = %s, want null", got.ScannerID)
		}
	})
}

func TestScanCreateSendsAndVerifiesSettings(t *testing.T) {
	t.Parallel()

	plan := func() *ScanResourceModel {
		m := withBlocks(t, newScanModel(), map[settingBlock]map[string]attr.Value{
			blockDiscovery: {"udp_ping": types.BoolValue(true), "icmp_ping_retries": types.Int64Value(3)},
		})
		m.ID, m.FolderID, m.ScannerID = types.Int64Unknown(), types.Int64Unknown(), types.Int64Unknown()
		m.UUID, m.Status, m.Launch = types.StringUnknown(), types.StringUnknown(), types.StringUnknown()
		m.CreationDate, m.LastModifiedDate = types.Int64Unknown(), types.Int64Unknown()
		m.LaunchNow = types.BoolValue(true)
		m.ACLs = types.SetValueMust(scanACLType, []attr.Value{types.ObjectValueMust(scanACLType.AttrTypes, map[string]attr.Value{
			"type": types.StringValue("user"), "permissions": types.Int64Value(128),
			"name": types.StringValue("me"), "id": types.Int64Value(2),
		})})
		return m
	}

	tests := []struct {
		name, form  string
		wantErr     bool
		wantMention string
	}{
		{"as configured", form(`{"id":"udp_ping","default":"yes"},{"id":"icmp_ping_retries","default":"3"}`), false, ""},
		{"yes as a boolean, a number as a number", form(`{"id":"udp_ping","default":true},{"id":"icmp_ping_retries","default":3}`), false, ""},
		{"stored differently", form(`{"id":"udp_ping","default":"no"},{"id":"icmp_ping_retries","default":"3"}`), true, "discovery.udp_ping"},
		{"not comparable", form(`{"id":"udp_ping","default":"On"},{"id":"icmp_ping_retries","default":""}`), false, "discovery.icmp_ping_retries, discovery.udp_ping"},
		{"not readable", "", false, "Scan Settings Not Verified"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bodies := map[string]string{}
			if tt.form != "" {
				bodies["/editor/scan/32"] = tt.form
			}
			server, r := newScanServer(t, bodies)
			resp := &resource.CreateResponse{State: scanState(t, nil)}
			r.Create(context.Background(), resource.CreateRequest{Plan: scanPlan(t, plan())}, resp)

			got := messages(resp.Diagnostics)
			if resp.Diagnostics.HasError() != tt.wantErr || !strings.Contains(got, tt.wantMention) || tt.wantMention == "" && got != "" {
				t.Errorf("diagnostics = %q", got)
			}
			if resp.State.Raw.IsNull() || !resp.State.Raw.IsFullyKnown() {
				t.Error("the created scan was not recorded with known values")
			}
			sent := server.writes[0]
			if sent["udp_ping"] != "yes" || sent["icmp_ping_retries"] != "3" || sent["launch_now"] != true {
				t.Errorf("sent %v", sent)
			}
			want := []any{map[string]any{"type": "user", "permissions": 128.0, "name": "me", "display_name": "me", "id": 2.0, "owner": 1.0}}
			if !reflect.DeepEqual(sent["acls"], want) {
				t.Errorf("acls = %v, want %v", sent["acls"], want)
			}
		})
	}
}

func TestScanUpdateRequest(t *testing.T) {
	t.Parallel()

	prior, plan := newScanModel(), newScanModel()
	prior.TargetGroups, prior.SMS = int64Set(2, 8), types.StringValue("555")
	prior.ID, plan.ID = types.Int64Value(32), types.Int64Value(32)
	// Carried over from state by the plan, because an update without them moves
	// the scan.
	plan.ScannerID, plan.FolderID = types.Int64Value(5), types.Int64Value(9)
	plan.LaunchNow = types.BoolValue(true)

	server, r := newScanServer(t, map[string]string{"/scans/32": scanInfo})
	resp := &resource.UpdateResponse{State: scanState(t, prior)}
	r.Update(context.Background(), resource.UpdateRequest{State: scanState(t, prior), Plan: scanPlan(t, plan)}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(messages(resp.Diagnostics))
	}

	sent := server.writes[0]
	if sent["scanner_id"] != 5.0 || sent["folder_id"] != 9.0 {
		t.Errorf("scanner_id = %v, folder_id = %v", sent["scanner_id"], sent["folder_id"])
	}
	if groups, ok := sent["target_groups"].([]any); !ok || len(groups) != 0 {
		t.Errorf("target_groups = %v, want an explicit []", sent["target_groups"])
	}
	if sent["sms"] != "" {
		t.Errorf("sms = %v, want an explicit empty string", sent["sms"])
	}
	for _, key := range []string{"launch_now", "asset_lists", "acls"} {
		if _, ok := sent[key]; ok {
			t.Errorf("%s was sent", key)
		}
	}
}

func TestScanRead(t *testing.T) {
	t.Parallel()

	state := func() *ScanResourceModel {
		m := withBlocks(t, newScanModel(), map[settingBlock]map[string]attr.Value{
			blockDiscovery: {"udp_ping": types.BoolValue(true)},
		})
		m.ID, m.ScannerID = types.Int64Value(32), types.Int64Value(5)
		m.Description, m.ScanTimeWindow = types.StringValue("old"), types.Int64Value(180)
		m.TargetGroups = int64Set(2)
		return m
	}
	read := func(t *testing.T, m *ScanResourceModel, bodies map[string]string) (ScanResourceModel, string) {
		t.Helper()
		_, r := newScanServer(t, bodies)
		resp := &resource.ReadResponse{State: scanState(t, m)}
		r.Read(context.Background(), resource.ReadRequest{State: scanState(t, m)}, resp)
		if resp.Diagnostics.HasError() {
			t.Fatal(messages(resp.Diagnostics))
		}
		var got ScanResourceModel
		resp.State.Get(context.Background(), &got)
		return got, messages(resp.Diagnostics)
	}

	t.Run("detects drift", func(t *testing.T) {
		t.Parallel()
		got, _ := read(t, state(), map[string]string{"/scans/32": scanInfo, "/editor/scan/32": form(
			`{"id":"udp_ping","default":"no"},{"id":"arp_ping","default":"no"},{"id":"description","default":"new"},
			 {"id":"scan_time_window","default":60},{"id":"target_groups","default":[2,8]}`)})
		discovery := got.Discovery.Attributes()
		if !discovery["udp_ping"].Equal(types.BoolValue(false)) || !discovery["arp_ping"].IsNull() {
			t.Errorf("discovery = %v", got.Discovery)
		}
		if got.Description.ValueString() != "new" || got.ScanTimeWindow.ValueInt64() != 60 || !got.TargetGroups.Equal(int64Set(2, 8)) {
			t.Errorf("description %s, window %s, target groups %s", got.Description, got.ScanTimeWindow, got.TargetGroups)
		}
		// A uuid does not replace the numeric id.
		if got.ScannerID.ValueInt64() != 5 {
			t.Errorf("scanner_id = %s, want the state value", got.ScannerID)
		}
	})
	t.Run("keeps state when nothing is comparable", func(t *testing.T) {
		t.Parallel()
		got, warnings := read(t, state(), map[string]string{"/scans/32": scanInfo, "/editor/scan/32": form(
			`{"id":"udp_ping","default":""},{"id":"description","default":null},{"id":"scan_time_window","default":"3 hours"},
			 {"id":"target_groups","default":[{"id":2}]}`)})
		if !got.Discovery.Equal(state().Discovery) || got.Description.ValueString() != "old" ||
			got.ScanTimeWindow.ValueInt64() != 180 || !got.TargetGroups.Equal(int64Set(2)) || warnings != "" {
			t.Errorf("state changed: %+v, warnings %q", got, warnings)
		}
	})
	t.Run("an unreadable configuration warns only when it matters", func(t *testing.T) {
		t.Parallel()
		if _, warnings := read(t, state(), map[string]string{"/scans/32": scanInfo}); !strings.Contains(warnings, "Scan Settings Not Refreshed") {
			t.Errorf("warnings = %q", warnings)
		}
		plain := newScanModel()
		plain.ID = types.Int64Value(32)
		if _, warnings := read(t, plain, map[string]string{"/scans/32": scanInfo}); warnings != "" {
			t.Errorf("warnings = %q, want none", warnings)
		}
	})
}

func TestScanImportConfiguration(t *testing.T) {
	t.Parallel()

	defaults := form(`{"id":"udp_ping","default":"no"},{"id":"arp_ping","default":"yes"},
		{"id":"assessment_mode","default":"Scan for known web vulnerabilities"},{"id":"thorough_tests","default":"no"}`)
	base := map[string]string{
		"/scans": scanList, "/scans/32": scanInfo, "/editor/scan/templates/network-template": defaults,
		"/scanners": `{"scanners":[{"id":100002,"uuid":"SCANNER-UUID"}]}`,
		"/editor/scan/32": form(`{"id":"udp_ping","default":"yes"},{"id":"arp_ping","default":"yes"},{"id":"tcp_ping","default":"no"},
			{"id":"description","default":"nightly sweep"},{"id":"agent_group_id","default":["a"]}`),
	}
	run := func(t *testing.T, change map[string]string) (ScanResourceModel, string) {
		t.Helper()
		bodies := map[string]string{}
		for k, v := range base {
			bodies[k] = v
		}
		for k, v := range change {
			bodies[k] = v
			if v == "" {
				delete(bodies, k)
			}
		}
		resp := runImport(t, &ScanResource{}, bodies, "32")
		if resp.Diagnostics.HasError() {
			t.Fatal(importErrors(resp))
		}
		var state ScanResourceModel
		if diags := resp.State.Get(context.Background(), &state); diags.HasError() {
			t.Fatal(messages(diags))
		}
		return state, messages(resp.Diagnostics)
	}

	t.Run("adopts what differs from the template", func(t *testing.T) {
		t.Parallel()
		got, warnings := run(t, nil)
		discovery := got.Discovery.Attributes()
		// arp_ping is at its default; tcp_ping has no known default.
		if !discovery["udp_ping"].Equal(types.BoolValue(true)) || !discovery["arp_ping"].IsNull() || !discovery["tcp_ping"].IsNull() {
			t.Errorf("discovery = %v", got.Discovery)
		}
		if !got.Assessment.IsNull() {
			t.Errorf("assessment = %v, want null", got.Assessment)
		}
		if got.ScannerID.ValueInt64() != 100002 || got.Description.ValueString() != "nightly sweep" || len(got.AgentGroupID.Elements()) != 1 {
			t.Errorf("scanner %s, description %s, agent groups %s", got.ScannerID, got.Description, got.AgentGroupID)
		}
		if warnings != "" {
			t.Errorf("warnings = %q", warnings)
		}
	})
	t.Run("leaves the settings of a policy alone", func(t *testing.T) {
		t.Parallel()
		got, _ := run(t, map[string]string{"/scans/32": `{"info":{"object_id":32,"name":"Nightly","policy_id":4}}`})
		if !got.Discovery.IsNull() {
			t.Errorf("discovery = %v, want null", got.Discovery)
		}
	})
	t.Run("auto-routed", func(t *testing.T) {
		t.Parallel()
		routed := map[string]string{"/scans/32": `{"info":{"object_id":32,"name":"Nightly","scanner_id":"AUTO-ROUTED"}}`}
		if _, warnings := run(t, routed); !strings.Contains(warnings, "Scan Is Auto-Routed") {
			t.Errorf("warnings = %q", warnings)
		}
		routed["/editor/scan/32"] = form(`{"id":"target_network_uuid","default":"net"}`)
		if got, _ := run(t, routed); got.TargetNetworkUUID.ValueString() != "net" || !got.ScannerID.IsNull() {
			t.Errorf("network %s, scanner %s", got.TargetNetworkUUID, got.ScannerID)
		}
	})
	t.Run("still imports what it can", func(t *testing.T) {
		t.Parallel()
		_, warnings := run(t, map[string]string{"/editor/scan/32": "", "/scanners": ""})
		if !strings.Contains(warnings, "Scan Settings Not Imported") || !strings.Contains(warnings, "Scanner Not Imported") {
			t.Errorf("warnings = %q", warnings)
		}
	})
}

// What an import adopts has to be a configuration validation accepts.
func TestAdoptSettingsSkipsWhatAModeDecides(t *testing.T) {
	t.Parallel()

	config := scanConfig{&client.EditorSettings{Values: map[string]string{
		"discovery_mode": "Port scan (all ports)", "udp_ping": "yes",
		"assessment_mode": "Custom", "thorough_tests": "yes",
		"override_accuracy": "no", "report_paranoia": "Paranoid (more false alarms)",
	}}}
	defaults := scanConfig{&client.EditorSettings{Values: map[string]string{
		"discovery_mode": "Port scan (common ports)", "udp_ping": "no",
		"assessment_mode": "Custom", "thorough_tests": "no",
		"override_accuracy": "no", "report_paranoia": "Normal",
	}}}
	m := newScanModel()
	if diags := adoptSettings(m.settingBlocks(), config, defaults); diags.HasError() {
		t.Fatal(messages(diags))
	}
	var got []string
	for _, c := range configuredSettings(m.settingBlocks()) {
		got = append(got, c.setting.label())
	}
	if want := []string{"discovery.mode", "assessment.thorough_tests"}; !reflect.DeepEqual(got, want) {
		t.Errorf("adopted %v, want %v", got, want)
	}
	var diags diag.Diagnostics
	validateModes(&diags, m.settingBlocks())
	validateDependencies(&diags, m.settingBlocks())
	if diags.HasError() {
		t.Errorf("adopted settings do not validate: %s", messages(diags))
	}
}
