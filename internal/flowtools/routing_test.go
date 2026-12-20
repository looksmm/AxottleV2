package flowtools

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/looksmm/AxottleV2/internal/nativeengine"
	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
)

func TestRoutingSubscription(t *testing.T) {
	type obj = map[string]any
	var mu sync.Mutex
	var writes, reads int
	var drop, unavailable bool
	const target = `{"name":"Mixed","enabled":true,"operator":"AND","responseType":"XRAY_JSON","conditions":[],"responseModifications":{"headers":[{"key":"Routing","value":"old-routing"},{"key":"x-other","value":"private-data"}]}}`
	var original obj
	if err := json.Unmarshal([]byte(target), &original); err != nil {
		t.Fatal(err)
	}
	cfg := obj{"version": "1", "settings": obj{"other": true}, "rules": []any{original, obj{"name": "Default", "conditions": []any{}, "enabled": true, "responseType": "XRAY_BASE64"}}}
	originalJSON, _ := json.Marshal(original)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer mock-token" || r.URL.Path != "/api/subscription-settings" {
			t.Error("wrong endpoint or authorization")
			w.WriteHeader(403)
			return
		}
		switch r.Method {
		case "PATCH":
			var patch obj
			if json.NewDecoder(r.Body).Decode(&patch) != nil || len(patch) != 2 || patch["uuid"] != "settings-id" || patch["responseRules"] == nil {
				t.Error("unexpected patch")
				w.WriteHeader(422)
				return
			}
			cfg = patch["responseRules"].(obj)
			writes++
			if drop {
				drop = false
				unavailable = true
				w.WriteHeader(502)
				return
			}
		case "GET":
			reads++
			if unavailable {
				unavailable = false
				w.WriteHeader(503)
				return
			}
		default:
			t.Error("wrong method")
		}
		json.NewEncoder(w).Encode(obj{"response": obj{"uuid": "settings-id", "responseRules": cfg, "customResponseHeaders": obj{"x-private": "private-data"}}})
	}))
	defer mock.Close()
	db := engineFixture(t, "connection_bundles remnawave_connections secrets")
	fixtureSQL(t, db, `INSERT INTO projects(id,name) VALUES ('other','Other')`)
	fixtureSQL(t, db, `INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted) VALUES ('local','project','Lab',$1,'mock-token'), ('other','other','Outside',$1,'mock-token')`, mock.URL+"/api")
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
			t.Fatalf("%s %s %v: got %d %s", method, path, body["action"], w.Code, w.Body.String())
		}
		for _, secret := range []string{"private-data", "old-routing", "mock-token", "Outside"} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatal("sensitive field returned", secret)
			}
		}
		var v obj
		if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
			t.Fatal(e)
		}
		return v
	}
	call("GET", "", nil, 200)
	fixtureSQL(t, db, `INSERT INTO core_geo_direct(project_id,version,release,policy,flows,edited_by) VALUES ('project',1,'{"tag":"202610071030","site":{"sha256":"site","codes":["private"]},"ip":{"sha256":"ip","codes":["ru"]}}','{"tag":"202610071030"}','[]','operator')`)
	rights := func(limited bool) {
		perms := `["global.admin"]`
		if limited {
			perms = `["geo_assets.view","geo_assets.manage","remnawave.manage"]`
		}
		fixtureSQL(t, db, "UPDATE admins SET permissions=$1 WHERE id='operator'", perms)
	}
	version := 1
	post := func(action string, params obj, code int) obj {
		t.Helper()
		if params == nil {
			params = obj{}
		}
		params["action"] = action
		params["version"] = version
		if params["connection"] == nil {
			params["connection"] = "local"
		}
		return call("POST", "/routing", params, code)
	}
	save := func(domain string, code int) obj {
		t.Helper()
		v := call("PUT", "", obj{"version": version, "flows": []string{}, "site_hash": "site", "ip_hash": "ip", "policy": obj{"tag": "202610071030", "domains": []string{domain}, "ips": []string{}}}, code)
		if code == 200 {
			version++
		}
		return v
	}
	check := func(expected int, fn func([]any)) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if writes != expected {
			t.Fatalf("expected %d writes, got %d", expected, writes)
		}
		if fn != nil {
			fn(cfg["rules"].([]any))
		}
	}
	rights(true)
	post("inspect", nil, 403)
	rights(false)
	post("inspect", obj{"connection": "other"}, 409)
	check(0, func(_ []any) {
		if reads != 0 {
			t.Fatal("unauthorized lookup")
		}
	})
	inspect := func() obj {
		t.Helper()
		v := post("inspect", nil, 200)
		return obj{"revision": v["revision"], "link": v["routing"].(obj)["link"]}
	}
	in := inspect()
	post("apply", obj{"revision": "stale", "rule": "Mixed", "shared": true}, 409)
	in["rule"] = "Mixed"
	in["auto"] = true
	post("apply", in, 409)
	check(0, nil)
	in["shared"] = true
	bound := post("apply", in, 200)["routing"].(obj)
	if bound["current"] != true || bound["auto"] != true || bound["created"] != false {
		t.Fatal(bound)
	}
	post("apply", in, 409)
	var encrypted []byte
	if err = db.QueryRow("SELECT value_encrypted FROM secrets WHERE kind='geo-happ-rule'").Scan(&encrypted); err != nil || len(encrypted) == 0 || bytes.Contains(encrypted, []byte("private-data")) {
		t.Fatal("missing encrypted backup", err)
	}
	rights(true)
	save("one.example", 403)
	rights(false)
	v := save("one.example", 200)
	if v["routing"].(obj)["current"] != true {
		t.Fatal(v["routing"])
	}
	save("one.example", 200)
	check(2, func(rules []any) {
		headers := rules[0].(obj)["responseModifications"].(obj)["headers"].([]any)
		if len(headers) != 2 || headers[0].(obj)["value"] != v["happ"] || headers[1].(obj)["value"] != "private-data" {
			t.Fatal("incorrect header merge")
		}
		rules[1].(obj)["name"] = "Other client updated"
	})
	post("rollback", inspect(), 200)
	check(3, func(rules []any) {
		raw, _ := json.Marshal(rules[0])
		if !bytes.Equal(raw, originalJSON) || rules[1].(obj)["name"] != "Other client updated" || cfg["settings"].(obj)["other"] != true {
			t.Fatal("rollback corrupted rules")
		}
		drop = true
	})
	in = inspect()
	in["create"] = true
	in["auto"] = true
	post("apply", in, 409)
	if call("GET", "", nil, 200)["routing"].(obj)["pending"] != true {
		t.Fatal("lost unconfirmed write")
	}
	post("apply", in, 409)
	recovered := post("inspect", nil, 200)["routing"].(obj)
	if recovered["pending"] != false || recovered["created"] != true || recovered["current"] != true {
		t.Fatal("recovery failed", recovered)
	}
	check(4, func(rules []any) {
		if len(rules) != 3 || rules[0].(obj)["name"] != "Axottle · Happ Direct" {
			t.Fatal("missing new rule")
		}
	})
	post("pause", inspect(), 200)
	save("two.example", 200)
	check(4, nil)
	post("rollback", inspect(), 200)
	check(5, func(rules []any) {
		if len(rules) != 2 || rules[0].(obj)["name"] != "Mixed" {
			t.Fatal("wrong rule deleted")
		}
	})
	in = inspect()
	in["rule"] = "Mixed"
	in["shared"] = true
	in["auto"] = true
	post("apply", in, 200)
	check(6, func(rules []any) { rules[0].(obj)["description"] = "external change" })
	v = save("third.example", 200)
	if v["routing"].(obj)["failed"] != true || v["routing"].(obj)["current"] != false {
		t.Fatal("missing sync warning", v["routing"])
	}
	in = inspect()
	post("rollback", in, 409)
	post("forget", in, 200)
	save("last.example", 200)
	check(6, nil)
}
