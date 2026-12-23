package nativeengine

import (
	"encoding/json"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/availabilitystore"
	"github.com/looksmm/AxottleV2-sdk/availability"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

func TestCDNTransitProjectPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	y := flowconfig.NewYandexOrigin("n", "origin.example.com", "cdn.example.com")
	b, _ := json.Marshal(y)
	exec(`UPDATE nodes set domain='origin.example.com',ip='1.2.3.1',domain_config_json='{"yandex_cdn":` + string(b) + `}' WHERE id='n';
 UPDATE agents SET capabilities_json='{"can_check_cdn_transit":true}';
 INSERT INTO nodes(id,project_id,name,ip,domain,status,management_mode) VALUES ('e','p','Exit','1.2.3.4','exit.example.org','active','axottle_managed');
 CREATE TABLE connection_bundles(id text,project_id text,active_version_id text);
 CREATE TABLE node_config_contributions(node_id text,bundle_id text,version_id text,profile_role text,status text,body_fragment_json jsonb);
 CREATE TABLE node_ips(node_id text,ip text,present boolean,standby boolean);
 INSERT INTO connection_bundles VALUES('b','p','v');
 INSERT INTO node_config_contributions VALUES
 ('n','b','v','entry','active','{"outbounds":[{"protocol":"vless","settings":{"vnext":[{"address":"1.2.3.4","port":2053}]}}]}'),
 ('e','b','v','transit','active','{"inbounds":[{"port":2053,"protocol":"vless","listen":"::"}]}');`)
	a := APIPlane{db: db}
	ctx := t.Context()
	if x, _, ok := a.cdnReceipt(ctx, "n"); !ok || x != y {
		t.Fatal("missing receipt")
	}
	targets, err := availabilitystore.AppliedTransit(ctx, db, "p", "n")
	if err != nil || len(targets) != 1 || targets[0].ID != "e" {
		t.Fatal(err, targets)
	}
	w := availabilitystore.Worker{DB: db, Wake: func(source string) {
		if source != "n" {
			t.Fatal("source", source)
		}
		r, err := db.Exec(`UPDATE agent_tasks SET status='succeeded',result_json='{"samples":[{"code":"tcp"}]}' WHERE node_id='n' AND payload_json->>'cdn_transit'='true' AND payload_json#>>'{targets,0,ip}'='1.2.3.4'`)
		if err != nil {
			t.Fatal(err)
		}
		if count, _ := r.RowsAffected(); count != 1 {
			t.Fatal(count)
		}
	}}
	out, err := w.CheckTransit(ctx, "p", "n", targets)
	if err != nil || len(out) != 1 || !out[0].Active || out[0].Code != "tcp" {
		t.Fatal(err, out)
	}
	w.Wake = func(string) { t.Fatal("unexpected task") }
	if _, err = w.CheckTransit(ctx, "p", "n", []availability.TransitExit{{ID: "e", Address: "8.8.8.8"}}); err == nil {
		t.Fatal("arbitrary address")
	}
	exec("UPDATE nodes SET project_id='other' WHERE id='e'")
	if _, err = w.CheckTransit(ctx, "p", "n", targets); err == nil {
		t.Fatal("cross-project probe")
	}
	if x, e := availabilitystore.AppliedTransit(ctx, db, "p", "n"); e != nil || len(x) != 0 {
		t.Fatal(x, e)
	}
}
