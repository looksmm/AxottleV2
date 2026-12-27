package flowtools

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/flowstore"
	"github.com/looksmm/AxottleV2/internal/geoassets"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

const clientFlow = "abcdef12"

func TestClientDeliveryDocument(t *testing.T) {
	topo := injectTopology{Relays: []injectRelayTarget{{}}, AIDomains: []string{"domain:google.com"}}
	policy := geoassets.Recommended()
	custom := map[string]any{"ruleTag": "manual", "type": "field", "outboundTag": "direct", "domain": []any{"full:office.example"}}
	for _, strategy := range []string{"leastPing", "leastLoad", "random"} {
		t.Run(strategy, func(t *testing.T) {
			cfg := bundleBalancerSettings{Strategy: map[string]any{"type": strategy}, PingConfig: map[string]any{"destination": "https://probe.example/ok"}}
			fresh := cloneMap(buildInjectTemplate(clientFlow, ConfiguratorModeInjectHosts, topo, cfg, &policy))
			live := cloneMap(buildInjectTemplate(clientFlow, ConfiguratorModeInjectHosts, topo, cfg, &policy, custom))
			live["remarks"] = "unchanged"
			rt := live["routing"].(map[string]any)
			for _, v := range sliceAny(rt["rules"]) {
				rule := v.(map[string]any)
				switch rule["ruleTag"] {
				case "AXO-CLIENT-AI":
					rule["domain"] = []any{"domain:google.com"}
				case "AXO-GEO-IPV6-BLOCK":
					delete(rule, "ruleTag")
				}
			}
			delete(live, "observatory")
			live["burstObservatory"] = map[string]any{"old": true}
			before := cloneMap(live)
			got, err := clientDocument(clientFlow, live, fresh, &policy)
			if err != nil {
				t.Fatal(err)
			}
			expected := cloneMap(buildInjectTemplate(clientFlow, ConfiguratorModeInjectHosts, topo, cfg, &policy, custom))
			expected["remarks"] = "unchanged"
			if !reflect.DeepEqual(live, before) || !reflect.DeepEqual(got, expected) {
				t.Fatal("client migration modified input or lost custom content")
			}
			again, err := clientDocument(clientFlow, got, fresh, &policy)
			if err != nil || !reflect.DeepEqual(again, got) {
				t.Fatal("migration is not idempotent", err)
			}
			rt["balancers"] = nil
			if _, err := clientDocument(clientFlow, live, fresh, &policy); err == nil {
				t.Fatal("accepted changed balancers")
			}
		})
	}
}

func TestClientDeliveryPostgres(t *testing.T) {
	db := engineFixture(t, "connection_bundles connection_bundle_versions connection_bundle_nodes flow_graphs flow_compile_plans health_unit_status node_config_contributions core_flow_apply_operations nodes remnawave_connections flow_generated_resources audit_log")
	const hidden = "44444444-2222-4333-ba44-555555555555"
	const tpl = "55555555-2222-4333-ba44-555555555555"
	const node = "66666666-2222-4333-ba44-555555555555"
	fixtureSQL(t, db, fmt.Sprintf(`INSERT INTO remnawave_connections(id,name,api_url,api_token_encrypted,project_id) VALUES('rw','Live','https://live.example/api/','fixture.not-for-ui','project');
 INSERT INTO nodes(id,project_id,name,ip,remnawave_node_id) VALUES ('n','project','Entry','192.0.2.1','%s');
 INSERT INTO connection_bundles(id,project_id,name,draft_version_id,active_version_id,ownership,balancer_settings_json) VALUES('abcdef12','project','Test','draft','v','managed_by_flow_builder','{}');
 INSERT INTO connection_bundle_versions(id,bundle_id,version_type,version_number,graph_snapshot_json) VALUES('v','abcdef12','applied',5,'{}'),('draft','abcdef12','draft',6,'{}');
 INSERT INTO flow_graphs(id,bundle_id,version_id) VALUES('g','abcdef12','draft');
 INSERT INTO flow_generated_resources(id,bundle_id,version_id,resource_type,resource_id,metadata_json) VALUES
 ('h','abcdef12','v','remnawave_host','%s','{"connection_id":"rw","node_id":"n","role":"standard","profile_uuid":"%s","inbound_uuid":"%s","port":443,"address":"entry.example"}'),
 ('p','abcdef12','v','remnawave_config_profile','%s','{"connection_id":"rw","name":"axottle-entry-entry","node_id":"n","role":"entry","inbound_uuid":"%s","client_sni":"sni.example","client_host":""}')`, node, inspectUUID, inspectProfile, inspectInbound, inspectProfile, inspectInbound))
	cfg, _, err := flowstore.Load(t.Context(), db, clientFlow)
	if err != nil {
		t.Fatal(err)
	}
	summary := buildBalancerTemplateSummary(clientFlow, ConfiguratorModeInjectHosts, injectTopology{Relays: []injectRelayTarget{{}}}, bundleBalancerSettings{}, nil)
	plan := map[string]any{"id": "plan", "project_id": "project", "compiler": "direct-go", "delivery_version": directDeliveryVersion, "bundle_id": clientFlow, "version_id": "draft", "revision": "rev", "configurator": cfg, "balancer_template": summary, "status": "compiled"}
	raw, _ := json.Marshal(plan)
	fixtureSQL(t, db, `INSERT INTO flow_compile_plans(id,bundle_id,version_id,summary_json)VALUES('plan','abcdef12','draft',$1::jsonb)`, string(raw))
	doc := cloneMap(summary["body"])
	delete(doc, "observatory")
	doc["burstObservatory"] = map[string]any{"legacy": true}
	var visible remnaHostSummary
	if err := json.Unmarshal([]byte(inspectSample), &visible); err != nil {
		t.Fatal(err)
	}
	visible.TemplateUUID = tpl
	child := visible
	child.TemplateUUID, child.UUID, child.Remark, child.IsHidden = "", hidden, "axo_abcdef12_r_entry", true
	child.Extra = map[string]any{"xmux": map[string]any{"hKeepAlivePeriod": float64(600), "hMaxReusableSecs": "1200-2400", "maxConnections": "2-6"}, "mode": "auto"}
	hosts := []remnaHostSummary{visible, child}
	var writes []string
	active := inspectInbound
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	http.DefaultTransport = deliveryFixture(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "live.example" || r.Header.Get("Authorization") != "Bearer fixture.not-for-ui" {
			t.Fatal("wrong connection")
		}
		template := map[string]any{"uuid": tpl, "templateType": "XRAY_JSON", "name": summary["name"], "templateJson": doc}
		var reply any
		var payload map[string]any
		if r.Method != "GET" {
			writes = append(writes, r.URL.Path)
			if r.Method != "PATCH" || json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload) != 2 {
				t.Fatal("unexpected write")
			}
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/hosts":
			reply = hosts
		case "GET /api/hosts/" + hidden:
			reply = hosts[1]
		case "GET /api/subscription-templates":
			reply = map[string]any{"templates": []any{template}}
		case "GET /api/subscription-templates/" + tpl:
			reply = template
		case "GET /api/nodes/" + node:
			reply = map[string]any{"uuid": node, "configProfile": map[string]any{"activeConfigProfileUuid": inspectProfile, "activeInbounds": []any{map[string]any{"uuid": active}}}}
		case "PATCH /api/hosts":
			if payload["uuid"] != hidden {
				t.Fatal("wrong host")
			}
			hosts[1].Extra = payload["xhttpExtraParams"].(map[string]any)
			reply = hosts[1]
		case "PATCH /api/subscription-templates":
			if payload["uuid"] != tpl {
				t.Fatal("wrong template")
			}
			doc = payload["templateJson"].(map[string]any)
		default:
			t.Fatalf("unapproved request %s %s", r.Method, r.URL.Path)
		}
		b, _ := json.Marshal(map[string]any{"response": reply})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b))), Header: http.Header{}}, nil
	})
	api := nativeengine.NewAPIPlane(db, nil)
	s := LocalReality{Database: db}
	call := func(action, hash string, want int) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(clientDeliveryInput{Action: action, Plan: "plan", Revision: "rev", Active: "v", Digest: hash})
		r := fixtureRequest("POST", "flow-tools/client-delivery/"+clientFlow, string(raw))
		r.Header.Set("X-Axottle-Action", "flow-tools")
		w := httptest.NewRecorder()
		s.ClientDelivery(w, r, func(r *http.Request, path string, out any) int { code, _ := api.TryReadJSON(r, path, out); return code })
		if w.Code != want || strings.Contains(w.Body.String(), "not-for-ui") {
			t.Fatalf("want %d got %d: %s", want, w.Code, w.Body)
		}
		var result map[string]any
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	call("apply", "", 400)
	fixtureSQL(t, db, `UPDATE admins SET permissions='["connection_units.view","remnawave.view"]'`)
	call("preview", "", 403)
	fixtureSQL(t, db, `UPDATE admins SET permissions='["global.admin"]'`)
	preview := call("preview", "", 200)
	if preview["hidden_hosts"] != float64(1) || preview["xmux_changes"] != float64(1) || preview["template_changed"] != true {
		t.Fatal(preview)
	}
	hash := preview["preview_hash"].(string)
	call("apply", strings.Repeat("0", 64), 409)
	active = inspectUUID
	call("apply", hash, 409)
	active = inspectInbound
	hosts[1].Port++
	call("apply", hash, 409)
	hosts[1].Port--
	hosts = append(hosts, visible)
	hosts[2].UUID = node
	call("apply", hash, 409)
	hosts = hosts[:2]
	fixtureSQL(t, db, `UPDATE connection_bundle_versions SET graph_snapshot_json='{"other":true}' WHERE id='draft'`)
	call("apply", hash, 409)
	fixtureSQL(t, db, `UPDATE connection_bundle_versions SET graph_snapshot_json='{}' WHERE id='draft'`)
	if len(writes) != 0 {
		t.Fatal("preview or conflict performed writes", writes)
	}
	call("apply", hash, 200)
	if !slices.Equal(writes, []string{"/api/hosts", "/api/subscription-templates"}) || !reflect.DeepEqual(doc, cloneMap(summary["body"])) {
		t.Fatal("unexpected delivery", writes)
	}
	mux := hosts[1].Extra["xmux"].(map[string]any)
	if hosts[1].Extra["mode"] != "auto" || mux["maxConnections"] != "2-6" || mux["hKeepAlivePeriod"] != float64(30) || mux["hMaxReusableSecs"] != "180-300" {
		t.Fatal("unexpected XMUX patch")
	}
	call("apply", hash, 409)
	review := call("preview", "", 200)
	if review["template_changed"] != false || review["xmux_changes"] != float64(0) {
		t.Fatal(review)
	}
	call("apply", review["preview_hash"].(string), 200)
	if len(writes) != 2 {
		t.Fatal("no-op wrote to Remnawave")
	}
}
