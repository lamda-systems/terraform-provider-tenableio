package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestTemplateUnmarshal(t *testing.T) {
	t.Parallel()

	yes := true

	tests := []struct {
		name string
		json string
		want Template
	}{
		{
			name: "documented network template reports null agent and was flags",
			json: `{"unsupported":false,"cloud_only":false,"desc":"A full system scan suitable for any host.",` +
				`"order":1,"subscription_only":false,"is_was":null,"title":"Basic Network Scan",` +
				`"is_agent":null,"uuid":"731a8e52-3ea6-a291-ec0a-d2ff0619c19d7bd788d6be818b65",` +
				`"manager_only":false,"name":"basic"}`,
			want: Template{
				UUID:        "731a8e52-3ea6-a291-ec0a-d2ff0619c19d7bd788d6be818b65",
				Name:        "basic",
				Title:       "Basic Network Scan",
				Description: "A full system scan suitable for any host.",
				Order:       new(1),
			},
		},
		{
			name: "agent template with a null order",
			json: `{"unsupported":false,"cloud_only":false,"desc":"Scan for malware on systems.",` +
				`"order":null,"subscription_only":true,"is_was":null,"title":"Malware Scan",` +
				`"is_agent":true,"uuid":"u","manager_only":false,"name":"agent_malware"}`,
			want: Template{
				UUID:             "u",
				Name:             "agent_malware",
				Title:            "Malware Scan",
				Description:      "Scan for malware on systems.",
				SubscriptionOnly: true,
				IsAgent:          &yes,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got Template
			if err := json.Unmarshal([]byte(tt.json), &got); err != nil {
				t.Fatalf("unmarshaling template: %s", err)
			}
			if got.UUID != tt.want.UUID || got.Name != tt.want.Name || got.Title != tt.want.Title ||
				got.Description != tt.want.Description || got.SubscriptionOnly != tt.want.SubscriptionOnly {
				t.Errorf("Unmarshal() = %+v, want %+v", got, tt.want)
			}
			if !equalIntPtr(got.Order, tt.want.Order) {
				t.Errorf("Order = %v, want %v", deref(got.Order), deref(tt.want.Order))
			}
			if !equalBoolPtr(got.IsAgent, tt.want.IsAgent) {
				t.Errorf("IsAgent = %v, want %v", got.IsAgent, tt.want.IsAgent)
			}
			if got.IsWAS != nil {
				t.Errorf("IsWAS = %v, want nil: a null must not become false", *got.IsWAS)
			}
		})
	}
}

func equalIntPtr(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func equalBoolPtr(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func deref(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

// The nesting of the documented example: a toggle's inputs hang off one of its
// options, and an input group holds inputs of its own.
const scanForm = `{"settings":{
	"basic":{"inputs":[
		{"id":"name","default":"Nightly"},
		{"id":"description","default":null},
		{"id":"include_aggregate","default":true,"options":[{"name":"Show in dashboard","value":"true"}]},
		{"id":"folder_id","default":9,"options":[{"name":"My Scans","id":9},{"name":"Trash","id":8}]},
		{"id":"asset_lists","default":[13,12]},
		{"type":"textarea","placeholder":"no id"}],
	 "groups":[{"name":"permissions","acls":[{"id":2,"default":"not an input"}]}]},
	"discovery":{"groups":[{"inputs":[
		{"id":"ping_the_remote_host","default":"yes","options":[
			{"name":"no"},
			{"name":"yes","sections":[{"inputs":[
				{"id":"tcp_ping","default":"yes","inputs":[{"id":"tcp_ping_dest_ports","default":"built-in"}]}]}]}]},
		{"id":"discovery_mode","default":"Custom","options":[
			{"name":"Port scan (all ports)","sections":[{"inputs":[{"id":"portscan_range","default":"all"}]}]},
			{"name":"Custom","sections":[{"inputs":[{"id":"portscan_range","default":"1-1024"}]}]}]},
		{"id":"scan_webapps","default":"no","options":[
			{"name":"yes","sections":[{"inputs":[{"id":"webcrawl_max_depth","default":"6"}]}]}]},
		{"id":"network_type","default":"Mixed","options":["Mixed","Private LAN"]}]}]}}}`

func TestEditorForm(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/editor/scan/7", "/editor/scan/templates/tpl":
			_, _ = w.Write([]byte(scanForm))
		default:
			http.Error(w, `{}`, http.StatusForbidden)
		}
	}))
	t.Cleanup(server.Close)
	c := New("access", "secret", server.URL, "", "", "test")

	config, err := c.GetScanConfig(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	// portscan_range is the selected option's; webcrawl_max_depth belongs to an
	// option that is not selected.
	want := map[string]string{
		"name": "Nightly", "include_aggregate": "true", "folder_id": "9", "ping_the_remote_host": "yes",
		"tcp_ping": "yes", "tcp_ping_dest_ports": "built-in", "discovery_mode": "Custom",
		"portscan_range": "1-1024", "scan_webapps": "no", "network_type": "Mixed",
	}
	if !reflect.DeepEqual(config.Values, want) {
		t.Errorf("values = %v\nwant %v", config.Values, want)
	}
	if got := config.Lists["asset_lists"]; !reflect.DeepEqual(got, []string{"13", "12"}) {
		t.Errorf("asset_lists = %v", got)
	}

	defaults, err := c.GetTemplateDefaults(context.Background(), TemplateTypeScan, "tpl")
	if err != nil {
		t.Fatal(err)
	}
	want["webcrawl_max_depth"] = "6"
	if !reflect.DeepEqual(defaults.Values, want) {
		t.Errorf("defaults = %v\nwant %v", defaults.Values, want)
	}

	if _, err := c.GetScanConfig(context.Background(), 8); !IsForbidden(err) || IsNotFound(err) {
		t.Errorf("error = %v, want a 403", err)
	}
}
