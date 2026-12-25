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
	call := func(method, kind, data string, want int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		geoassets.Serve(w, fixtureRequest(method, "geo-assets/direct", data), db, "project", "operator", kind, func(s string) bool { return s != deny }, router)
		if w.Code != want || strings.Contains(w.Body.String(), `"failed":true`) {
			t.Fatalf("%d: %.300s", w.Code, w.Body.String())
		}
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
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
	data, _ := json.Marshal(doc)
	if writes != 1 || strings.Contains(string(data), "bittorrent") || strings.Count(string(data), "AXO-GEO-DOMAINS") != 1 {
		t.Fatal("non-idempotent migration", writes)
	}

	// A second active Flow has a different template. The mock rejects even
	// reading that template. Neither its binding nor the policy may change.
	delete(doc["dns"].(map[string]any), "servers")
	mu.Unlock()
	fixtureSQL(t, db, `UPDATE connection_bundles SET active_version_id='v2', id='ef123456-flow' WHERE id='new';
 INSERT INTO flow_generated_resources(id,bundle_id,version_id,resource_type,resource_id,metadata_json) VALUES('outside','ef123456-flow','v2','remnawave_host','foreign','{"connection_id":"connection"}')`)
	const preview = `{"action":"preview","version":3,"flows":["cd123456-flow"]}`
	deny = "connection_units.edit"
	call("POST", "templates", preview, 403)
	deny = ""
	call("POST", "templates", strings.Replace(preview, "cd123456-flow", "missing-flow", 1), 409)
	call("POST", "templates", strings.Replace(preview, `"cd123456-flow"`, `"cd123456-flow","cd123456-flow"`, 1), 400)
	call("POST", "templates", strings.Replace(preview, `"cd123456-flow"`, "", 1), 400)
	call("POST", "templates", strings.Replace(preview, `"version":3`, `"version":2`, 1), 409)
	inspect := func() string {
		t.Helper()
		v := call("POST", "templates", preview, 200)
		items := v["templates"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["flow"] != "cd123456-flow" {
			t.Fatal(v)
		}
		return `{"action":"sync","version":3,"flows":["cd123456-flow"],"revision":"` + v["revision"].(string) + `"}`
	}
	intent := inspect()
	mu.Lock()
	doc["operator"] = "parallel edit"
	mu.Unlock()
	call("POST", "templates", intent, 409)
	intent = inspect()
	call("POST", "templates", intent, 200)
	call("POST", "templates", intent, 409)
	call("POST", "templates", inspect(), 200)
	mu.Lock()
	defer mu.Unlock()
	if writes != 2 || doc["operator"] != "parallel edit" || doc["dns"].(map[string]any)["servers"] == nil {
		t.Fatal("unexpected template update", writes)
	}
	var version int
	if err := db.QueryRow("SELECT version FROM core_geo_direct WHERE project_id='project'").Scan(&version); err != nil || version != 3 {
		t.Fatal("sync changed policy", version, err)
	}
}
