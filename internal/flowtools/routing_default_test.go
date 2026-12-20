package flowtools

import (
	"context"
	"encoding/json"
	"github.com/looksmm/AxottleV2/internal/geoassets"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestDefaultClientDelivery(t *testing.T) {
	p := geoassets.Policy{Default: true, Tag: "202612121847", Strategy: "IPIfNonMatch", DirectDNS: "yandex", ProxyDNS: "cloudflare", FallbackDNS: "google", Domains: []string{"geosite:private", "geosite:category-ru"}, IPs: []string{"geoip:ru"}, ProxyDomains: []string{"domain:proxy.ru"}, BlockDomains: []string{"domain:block.ru"}}
	testTemplateDelivery(t, &p)
}

func TestDefaultProjectSync(t *testing.T) {
	db := engineFixture(t, "connection_bundles flow_generated_resources core_flow_apply_operations")
	fixtureSQL(t, db, `INSERT INTO connection_bundles(id,project_id,name,status,work_state,active_version_id,draft_version_id) VALUES('cd123456-flow','project','One','draft','dirty','live','draft'),('new','project','Two','draft','dirty',null,null);
 INSERT INTO flow_generated_resources(id,bundle_id,version_id,resource_type,resource_id,metadata_json) VALUES('resource','cd123456-flow','live','remnawave_host','host','{"connection_id":"connection"}')`)
	var mu sync.Mutex
	writes := 0
	doc := buildInjectTemplate("cd123456-flow", ConfiguratorModeInjectHosts, injectTopology{PrimaryExits: []injectExitTarget{{}}}, bundleBalancerSettings{}, nil)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var result any
		switch r.Method + " " + r.URL.Path {
		case "GET /api/hosts":
			result = []any{map[string]any{"uuid": "host", "xrayJsonTemplateUuid": "template"}, map[string]any{"uuid": "foreign", "xrayJsonTemplateUuid": "other"}}
		case "GET /api/subscription-templates/template":
			result = map[string]any{"uuid": "template", "templateType": "XRAY_JSON", "name": "AXO-CD123456-inject", "templateJson": doc}
		case "PATCH /api/subscription-templates":
			var patch map[string]any
			if json.NewDecoder(r.Body).Decode(&patch) != nil || patch["uuid"] != "template" {
				t.Error("template patch")
				w.WriteHeader(400)
				return
			}
			doc = patch["templateJson"].(map[string]any)
			writes++
		default:
			t.Error(r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"response": result})
	}))
	defer mock.Close()
	router := &geoassets.Routing{Resolve: func(ctx context.Context, pr, c string) (string, string, string, error) {
		if pr != "project" || c != "connection" {
			t.Fatal("project boundary")
		}
		return c, mock.URL, "fixture", nil
	}}
	deny := ""
	call := func(method, kind, data string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		geoassets.Serve(w, fixtureRequest(method, "geo-assets/direct", data), db, "project", "operator", kind, func(s string) bool { return s != deny }, router)
		if w.Code != want || strings.Contains(w.Body.String(), `"failed":true`) {
			t.Fatalf("%d: %.300s", w.Code, w.Body.String())
		}
	}
	call("GET", "direct", "", 200)
	fixtureSQL(t, db, `INSERT INTO core_geo_direct(project_id,version,release,policy,flows,edited_by) VALUES ('project',1,'{"tag":"202612121847","site":{"sha256":"site","codes":["private"]},"ip":{"sha256":"ip","codes":["ru"]}}','{"tag":"202612121847"}','[]','operator')`)
	const body = `{"version":1,"policy":{"default":true,"tag":"202612121847","domains":["geosite:private","domain:ru"],"ips":["geoip:ru"],"direct_dns":"yandex","proxy_dns":"cloudflare","fallback_dns":"google"},"profile":{"name":"Sample","domain_strategy":"IPIfNonMatch"},"site_hash":"site","ip_hash":"ip","all_flows":true}`
	for _, perm := range []string{"connection_units.edit", "remnawave.manage", "subscription_page.deploy"} {
		deny = perm
		call("PUT", "direct", body, 403)
	}
	deny = ""
	lock, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lock.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('project',84))`); err != nil {
		t.Fatal(err)
	}
	call("PUT", "direct", body, 409)
	lock.Rollback()
	call("POST", "preview", body, 200)
	mu.Lock()
	if writes != 0 {
		t.Error("preview wrote template")
	}
	mu.Unlock()
	call("PUT", "direct", body, 200)
	call("PUT", "direct", body, 409)
	call("PUT", "direct", strings.Replace(body, `"version":1`, `"version":2`, 1), 200)
	q, err := geoassets.Load(t.Context(), db, "project", "future")
	if err != nil || q == nil || !q.Default || q.Strategy != "IPIfNonMatch" {
		t.Fatal("future Flow missing policy", err)
	}
	var kept bool
	if err = db.QueryRow(`SELECT status='draft' AND work_state='dirty' AND draft_version_id='draft' AND active_version_id='live' FROM connection_bundles WHERE id='cd123456-flow'`).Scan(&kept); err != nil || !kept {
		t.Fatal("changed draft", err)
	}
	mu.Lock()
	defer mu.Unlock()
	data, _ := json.Marshal(doc)
	if writes != 1 || strings.Contains(string(data), "bittorrent") || strings.Count(string(data), "AXO-GEO-DOMAINS") != 1 {
		t.Fatal("non-idempotent migration", writes)
	}
}
