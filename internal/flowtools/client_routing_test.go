package flowtools

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/looksmm/AxottleV2/internal/geoassets"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
)

func TestClientsProject(t *testing.T) {
	type obj = map[string]any
	var mu sync.Mutex
	var reads, writes int
	var drop, fail bool
	rules := obj{"version": "1", "rules": []any{obj{"name": "fallback", "responseType": "XRAY_BASE64", "conditions": []any{}, "enabled": true, "description": "unrelated-private-field"}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/api/subscription-settings" || r.Header.Get("Authorization") != "Bearer mock" {
			t.Error("wrong endpoint or credential")
			w.WriteHeader(401)
			return
		}
		switch r.Method {
		case "GET":
			reads++
			if fail {
				fail = false
				w.WriteHeader(502)
				return
			}
		case "PATCH":
			var patch obj
			if json.NewDecoder(r.Body).Decode(&patch) != nil || len(patch) != 2 || patch["uuid"] != "settings" {
				t.Error("wrong patch")
				w.WriteHeader(422)
				return
			}
			rules = patch["responseRules"].(obj)
			writes++
			if drop {
				drop = false
				fail = true
				w.WriteHeader(503)
				return
			}
		default:
			t.Error("unsupported request")
		}
		json.NewEncoder(w).Encode(obj{"response": obj{"uuid": "settings", "responseRules": rules}})
	}))
	defer server.Close()
	db := engineFixture(t, "connection_bundles flow_generated_resources remnawave_connections secrets")
	fixtureSQL(t, db, `INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted) VALUES ('remote','project','Demo',$1,'mock')`, server.URL)
	api := nativeengine.NewAPIPlane(db, nil)
	var err error
	api.Secrets, err = secretstore.New(db, "test-geoassets-routing-master-local-only")
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path string, body obj, want int) obj {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := fixtureRequest(method, "geo-assets/direct"+path, string(raw))
		w := httptest.NewRecorder()
		if !api.Handle(w, req) || w.Code != want {
			t.Fatalf("%s %v got %d: %.200s", path, body["action"], w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "unrelated-private-field") {
			t.Fatal("exposed remote settings")
		}
		var out obj
		if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil {
			t.Fatal(e)
		}
		return out
	}
	call("GET", "", nil, 200)
	fixtureSQL(t, db, `INSERT INTO core_geo_direct(project_id,version,release,policy,flows,edited_by) VALUES ('project',1,'{"tag":"202610071030","site":{"sha256":"site"},"ip":{"sha256":"ip"}}','{"tag":"202610071030","domains":["domain:test.example"],"ips":["192.0.2.0/24"]}','[]','operator')`)
	options := obj{"connection": "remote", "origin": "https://panel.test", "clients": []string{"happ", "incy", "xray"}, "auto": true, "detect": true}
	version, link, revision := 1, "", ""
	post := func(action string, code int) obj {
		t.Helper()
		return call("POST", "/clients", obj{"action": action, "options": options, "version": version, "link": link, "revision": revision}, code)
	}
	public := func(file string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		geoassets.Public(w, httptest.NewRequest("GET", "https://panel.test/routing/"+link+"/"+file, nil), db)
		if w.Code != status {
			t.Fatalf("public %s: %d", file, w.Code)
		}
		if strings.Contains(w.Body.String(), "remote") || strings.Contains(w.Body.String(), "mock") {
			t.Fatal("published private fields")
		}
		return w.Body.String()
	}
	limited := func(on bool) {
		rights := `["global.admin"]`
		if on {
			rights = `["geo_assets.view","geo_assets.manage","remnawave.manage"]`
		}
		fixtureSQL(t, db, "UPDATE admins SET permissions=$1 WHERE id='operator'", rights)
	}
	limited(true)
	post("preview", 403)
	limited(false)
	post("apply", 409)
	revision = post("preview", 200)["revision"].(string)
	mu.Lock()
	if writes != 0 {
		t.Error("preview wrote settings")
	}
	rules["settings"] = obj{"other": true}
	mu.Unlock()
	post("apply", 409)
	revision = post("preview", 200)["revision"].(string)
	active := post("apply", 200)["active"].(obj)
	link = active["link"].(string)
	if !strings.Contains(public("", 200), "incy://autorouting/onadd/") || !strings.Contains(public("profile.json", 200), "domain:test.example") || !strings.Contains(public("xray.json", 200), "AXO-GEO-") {
		t.Fatal("missing artifacts")
	}
	public("rules.yaml", 404)
	public("settings.json", 404)
	post("apply", 409)
	limited(true)
	save := obj{"version": 1, "policy": obj{"tag": "202610071030", "domains": []string{"next.example"}}, "flows": []string{}, "site_hash": "site", "ip_hash": "ip"}
	call("PUT", "", save, 403)
	if call("GET", "", nil, 200)["clients"] != nil {
		t.Fatal("shared management token")
	}
	limited(false)
	result := call("PUT", "", save, 200)
	version++
	if result["clients"].(obj)["version"] != float64(version) || !strings.Contains(public("profile.json", 200), "domain:next.example") {
		t.Fatal("profile not synchronized")
	}
	mu.Lock()
	list := rules["rules"].([]any)
	if len(list) != 4 || writes != 2 {
		t.Error("missing new rules or unexpected writes")
	}
	list[0].(obj)["description"] = "external"
	mu.Unlock()
	post("rollback", 409)
	mu.Lock()
	delete(rules["rules"].([]any)[0].(obj), "description")
	mu.Unlock()
	post("rollback", 200)
	public("", 404)
	mu.Lock()
	if len(rules["rules"].([]any)) != 1 || writes != 3 {
		t.Error("rollback didn't preserve unrelated rules")
	}
	drop = true
	mu.Unlock()
	link = ""
	revision = post("preview", 200)["revision"].(string)
	post("apply", 409)
	pending := post("status", 200)["active"].(obj)
	if pending["pending"] != true {
		t.Fatal("lost partial publication")
	}
	link = pending["link"].(string)
	post("rollback", 200)
	public("", 404)
	mu.Lock()
	count := reads + writes
	mu.Unlock()
	options["detect"] = false
	options["clients"] = []string{"clash", "mihomo", "singbox"}
	revision = post("preview", 200)["revision"].(string)
	link = post("apply", 200)["active"].(obj)["link"].(string)
	if !strings.Contains(public("rules.yaml", 200), "DOMAIN-SUFFIX,next.example") || !strings.Contains(public("rules.json", 200), "domain_suffix") {
		t.Fatal("missing native lists")
	}
	public("profile.json", 404)
	post("rollback", 200)
	mu.Lock()
	if reads+writes != count {
		t.Error("manual mode contacted Remnawave")
	}
	mu.Unlock()

	// Keep the draft independent from a successful remote write. Both apps
	// use one profile, so a change must update both in a single PATCH.
	link, revision = "", ""
	save["delivery"] = obj{"connection": "remote", "clients": []string{"happ", "incy"}, "auto": true, "detect": true}
	save["version"], save["save_only"], save["all_flows"] = version, true, true
	call("PUT", "", save, 200)
	version++
	saved := call("GET", "", nil, 200)
	prefs := saved["delivery"].(obj)
	if prefs["connection"] != "remote" || prefs["inline"] != true || len(prefs["clients"].([]any)) != 2 || saved["all_flows"] != true {
		t.Fatal("delivery preferences were not restored")
	}
	if policy, err := geoassets.Load(t.Context(), db, "project", "new-flow"); err != nil || policy == nil {
		t.Fatal("future Flow did not inherit Direct", err)
	}
	mu.Lock()
	if reads+writes != count {
		t.Error("draft contacted Remnawave")
	}
	initial := writes
	mu.Unlock()
	limited(true)
	if call("GET", "", nil, 200)["delivery"] != nil {
		t.Fatal("shared delivery preferences")
	}
	post("publish", 403)
	limited(false)
	link = post("publish", 200)["active"].(obj)["link"].(string)
	match := func(n int) string {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		list := rules["rules"].([]any)
		if len(list) != 3 || list[2].(obj)["description"] != "unrelated-private-field" || writes != initial+n {
			t.Fatal("unexpected rule changes", writes, initial, len(list))
		}
		headers := map[string]string{}
		for _, raw := range list[:2] {
			rule := raw.(obj)
			h := rule["responseModifications"].(obj)["headers"].([]any)[0].(obj)
			if h["key"] != "routing" || rule["responseType"] != "XRAY_JSON" {
				t.Fatal("missing routing header")
			}
			key := strings.Fields(rule["name"].(string))[2]
			headers[key] = h["value"].(string)
		}
		if headers["incy"] == "" || headers["happ"] != "happ://routing/onadd/"+headers["incy"] {
			t.Fatal("profiles diverged")
		}
		return headers["incy"]
	}
	prev := match(1)
	save["version"], save["save_only"] = version, false
	save["policy"].(obj)["domains"] = []string{"changed.example"}
	delete(save, "delivery")
	call("PUT", "", save, 200)
	version++
	if match(2) == prev {
		t.Fatal("stale routing")
	}
	// Re-saving identical routes increments the project version but should
	// neither report stale delivery nor send another remote write.
	save["version"] = version
	unchanged := call("PUT", "", save, 200)["clients"].(obj)
	version++
	if unchanged["current"] != true || unchanged["version"] == float64(version) || post("status", 200)["active"].(obj)["current"] != true {
		t.Fatal("false warning for identical delivery")
	}
	match(2)
	fixtureSQL(t, db, `INSERT INTO connection_bundles(id,project_id,name,status,work_state) VALUES('bound','project','One','applied','applied')`)
	save["version"], save["keep_flows"] = version, true
	delete(save, "flows")
	delete(save, "all_flows")
	for _, p := range []obj{{"name": " \n", "domain_strategy": "AsIs"}, {"name": "Demo", "domain_strategy": "invalid"}, {"name": strings.Repeat("X", 65), "domain_strategy": "AsIs"}} {
		save["profile"] = p
		call("PUT", "", save, 400)
	}
	save["profile"] = obj{"name": " Demo Net ", "domain_strategy": "IPIfNonMatch"}
	limited(true)
	call("PUT", "", save, 403)
	limited(false)
	call("PUT", "", save, 200)
	version++
	raw, e := base64.StdEncoding.DecodeString(match(3))
	var updated obj
	if e != nil || json.Unmarshal(raw, &updated) != nil || updated["Name"] != "Demo Net" || updated["DomainStrategy"] != "IPIfNonMatch" || string(raw) != public("profile.json", 200) {
		t.Fatal("profile was not updated consistently")
	}
	view := call("GET", "", nil, 200)
	if view["profile"].(obj)["name"] != "Demo Net" || view["clients"].(obj)["current"] != true || view["all_flows"] != true {
		t.Fatal("profile or assignment lost")
	}
	var intact bool
	if e = db.QueryRow(`select status='applied' and work_state='applied' from connection_bundles where id='bound'`).Scan(&intact); e != nil || !intact {
		t.Fatal("metadata invalidated the Flow", e)
	}
	// Simulate failure after a profile update. The saved selection survives
	// and a no-op save must retry the unsynchronized header.
	mu.Lock()
	fail = true
	mu.Unlock()
	save["version"] = version
	save["profile"] = obj{"name": "Demo Net", "domain_strategy": "IPOnDemand"}
	failed := call("PUT", "", save, 200)
	version++
	if failed["clients"].(obj)["current"] != false || failed["routing"].(obj)["failed"] != true {
		t.Fatal("lost failed sync")
	}
	match(3)
	save["version"] = version
	if call("PUT", "", save, 200)["clients"].(obj)["current"] != true {
		t.Fatal("retry failed")
	}
	version++
	match(4)

	// Retire both routing headers while preserving client detection and
	// the unrelated fallback. Inline mode does not fetch or expose a release.
	portable := obj{"version": version, "all_flows": true, "policy": obj{"tag": geoassets.InlineTag, "default": true, "direct_dns": "yandex", "proxy_dns": "cloudflare", "fallback_dns": "google", "domains": []string{geoassets.RussianZones, "domain:test.example"}, "ips": []string{"192.168.0.0/16"}}}
	result = call("PUT", "", portable, 200)
	version++
	if result["happ"] != nil || result["clients"].(obj)["current"] != true || result["routing"].(obj)["failed"] == true {
		t.Fatal("failed inline transition")
	}
	post("daily", 409)
	public("geosite.dat", 404)
	public("geoip.dat", 404)
	public("profile.json", 404)
	public("xray.json", 404) // Only Happ and INCY were selected.
	policy, err := geoassets.Load(t.Context(), db, "project", "new-flow")
	if err != nil || policy == nil || !policy.Inline() || !strings.Contains(public("", 200), "встроены") || strings.Contains(public("", 200), ".dat") {
		t.Fatal("legacy assets")
	}
	portable["version"] = version
	call("PUT", "", portable, 200)
	version++
	save["version"] = version
	save["policy"].(obj)["default"] = true
	delete(save, "keep_flows")
	save["all_flows"] = true
	call("PUT", "", save, 409)
	mu.Lock()
	list = rules["rules"].([]any)
	if len(list) != 3 || writes != initial+5 || list[2].(obj)["description"] != "unrelated-private-field" {
		t.Error("unexpected writes or rule order", writes)
	}
	for _, item := range list[:2] {
		v := item.(obj)
		if v["responseModifications"] != nil || v["responseType"] != "XRAY_JSON" {
			t.Error("unexpected routing header", v)
		}
	}
	mu.Unlock()
	post("rollback", 200)
	public("", 404)

}
