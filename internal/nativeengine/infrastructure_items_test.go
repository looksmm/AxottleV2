package nativeengine

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

func infrastructureItemsFixture(t *testing.T) agentModeFixture {
	t.Helper()
	f := abuseEventsFixture(t)
	for _, table := range []string{"remnawave_connections", "service_identities", "abuse_qos_overrides"} {
		f.exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	return f
}

func TestInfrastructureItemsPostgres(t *testing.T) {
	f := infrastructureItemsFixture(t)
	get := func(path string) map[string]any {
		t.Helper()
		return abuseEventsRequest(f, "p", path, "", 200)
	}
	for _, name := range []string{"service-identities", "qos-overrides"} {
		empty := get(name + "?view=items")
		if len(empty) != 3 || empty["project"] != "p" || empty["total"] != float64(0) || !reflect.DeepEqual(empty["items"], []any{}) {
			t.Fatalf("%s empty list: %v", name, empty)
		}
	}
	f.exec(`INSERT INTO remnawave_connections(id,name,api_url,api_token_encrypted,project_id)
 VALUES ('p1','Selected','https://p.invalid','','p'),('q1','Other','https://q.invalid','','q');
 INSERT INTO service_identities(id,connection_id,user_uuid,username,identity_class,service_role,created_at)
 SELECT 'id'||i,'p1','u'||i,'user'||i,'service','entry',now()-i*interval '1 minute' FROM generate_series(1,101)i
 UNION ALL SELECT 'outside','q1','other','other','service','entry',now()`)
	accounts := get("service-identities?view=items")
	page := accounts["items"].([]any)
	if len(accounts) != 3 || accounts["project"] != "p" || accounts["total"] != float64(101) || len(page) != 100 {
		t.Fatalf("service identities: project=%v total=%v page=%d", accounts["project"], accounts["total"], len(page))
	}
	for i, row := range page {
		if row.(map[string]any)["id"] != fmt.Sprintf("id%d", i+1) {
			t.Fatalf("unexpected identity at %d: %v", i, row)
		}
	}
	legacy := get("service-identities")
	for _, key := range []string{"items", "identities", "service_identities"} {
		if !reflect.DeepEqual(legacy[key], page) {
			t.Fatalf("legacy %s changed", key)
		}
	}

	f.exec(`INSERT INTO abuse_qos_overrides(id,user_uuid,user_username,node_id,rate_kbps,expires_at,revoked_at,state,reason)
 VALUES ('a','hidden','alice','n',2048,'2100-01-02T03:04:05Z',NULL,'active','operator note'),
 ('b','visible','','n',512,NULL,NULL,'active',''),
 ('expired','old','','n',1,now()-interval '1 minute',NULL,'active',''),
 ('revoked','rev','','n',1,NULL,now(),'active',''),
 ('inactive','off','','n',1,NULL,NULL,'revoked',''),
 ('foreign','other','','other',1,NULL,NULL,'active',''),
 ('orphan','none','',NULL,1,NULL,NULL,'active','')`)
	qos := get("qos-overrides?view=items")
	rules := qos["items"].([]any)
	if len(qos) != 3 || qos["project"] != "p" || qos["total"] != float64(2) || len(rules) != 2 {
		t.Fatal("wrong QoS scope", qos)
	}
	first, second := rules[0].(map[string]any), rules[1].(map[string]any)
	for _, rule := range []map[string]any{first, second} {
		if _, ok := rule["expires_at"]; !ok || len(rule) != 8 || rule["node_id"] != "n" || rule["node_name"] != "Node" || rule["state"] != "active" {
			t.Fatal("wrong compact QoS fields", rule)
		}
	}
	expiry, err := time.Parse(time.RFC3339, first["expires_at"].(string))
	if err != nil || expiry.UTC().Format(time.RFC3339) != "2100-01-02T03:04:05Z" ||
		first["id"] != "a" || first["rate_kbps"] != float64(2048) || first["user_username"] != "alice" || first["user_uuid"] != "" ||
		second["id"] != "b" || second["rate_kbps"] != float64(512) || second["user_username"] != "" || second["user_uuid"] != "visible" || second["expires_at"] != nil {
		t.Fatal("wrong QoS values", rules)
	}
	legacy = get("qos-overrides")
	raw := legacy["overrides"].([]any)
	if len(raw) != 2 || !reflect.DeepEqual(raw, legacy["items"]) || raw[0].(map[string]any)["reason"] != "operator note" || raw[0].(map[string]any)["user_uuid"] != "hidden" {
		t.Fatal("legacy QoS changed", legacy)
	}

	f.exec(`INSERT INTO nodes(id,project_id,name,ip,status,management_mode) VALUES ('wl','p','WL','192.0.2.3','active','agentless');
 INSERT INTO system_settings(key,value_json) VALUES ('antiabuse.runtime',
 '{"revision":"r1","at":"2026-03-19T17:05:51Z","nodes":[
 {"id":"n","project":"p","snapshot":"ok","peak_mbps":18},
 {"id":"n","project":"q","snapshot":"foreign","peak_mbps":99},
 {"id":"other","project":"q"},{"id":"wl","project":"p"}]}')`)
	runtime := get("runtime?view=items")
	nodes := runtime["nodes"].([]any)
	if runtime["project"] != "p" || runtime["revision"] != "r1" || runtime["at"] != "2026-03-19T17:05:51Z" || len(nodes) != 1 ||
		nodes[0].(map[string]any)["id"] != "n" || nodes[0].(map[string]any)["peak_mbps"] != float64(18) {
		t.Fatal("wrong runtime scope", runtime)
	}
	f.exec(`UPDATE admins SET permissions='["settings.view"]'`)
	if !reflect.DeepEqual(get("runtime")["nodes"], nodes) {
		t.Fatal("legacy runtime changed")
	}
	for _, name := range []string{"service-identities", "qos-overrides", "runtime"} {
		abuseEventsRequest(f, "p", name+"?view=items", "", 403)
	}
}

func TestInfrastructureItemsWaitPostgres(t *testing.T) {
	for _, tc := range []struct{ name, table, change string }{
		{"service-identities", "service_identities", "DELETE FROM admin_projects"},
		{"qos-overrides", "abuse_qos_overrides", "DELETE FROM sessions"},
		{"runtime", "system_settings", `UPDATE admins SET permissions='["settings.view"]'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := infrastructureItemsFixture(t)
			w := afterAbuseWait(f, "LOCK TABLE "+tc.table+" IN ACCESS EXCLUSIVE MODE", tc.change, tc.name+"?view=items", "")
			if w.Code != 403 {
				t.Fatalf("after access revocation: %d %s", w.Code, w.Body)
			}
		})
	}
}
