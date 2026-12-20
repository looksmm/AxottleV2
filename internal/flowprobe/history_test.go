package flowprobe

import (
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2/internal/healthpolicy"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// Shadow the inventory in a single disposable session. No live servers.
func TestProbeContextPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_ENGINE_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable postgres")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range strings.Fields("connection_bundles flow_generated_resources remnawave_connections health_service_users node_config_contributions core_flow_apply_operations nodes synthetic_probes health_unit_status") {
		exec("create temporary table " + table + " as select * from public." + table + " with no data")
	}
	exec(`CREATE UNIQUE INDEX ON health_unit_status(connection_unit_id);
    INSERT INTO connection_bundles(id,project_id,active_version_id,status,work_state)VALUES('flow','p','v','applied','applied');
    INSERT INTO flow_generated_resources(bundle_id,version_id,resource_type,resource_id,ownership,metadata_json)VALUES('flow','v','remnawave_host','host','managed_by_flow_builder','{"role":"standard","node_id":"n","inbound_uuid":"i","profile_uuid":"p","connection_id":"c","address":"example.org","port":443}');
    INSERT INTO remnawave_connections(id,project_id,api_url,api_token_encrypted)VALUES('c','p','https://example.org','private');
    INSERT INTO health_service_users(connection_id,probe_enabled,provision_status,squad_uuid,squad_name,user_username,subscription_uuid)VALUES('c',true,'ok','s','s','test','private');
    INSERT INTO node_config_contributions(bundle_id,version_id,status,profile_role,node_id,applied_at)VALUES('flow','v','active','entry','n',now()-interval '1 day');`)
	ctx := t.Context()
	start := time.Now().Add(-time.Minute)
	load := func() flow {
		t.Helper()
		flows, e := inventory(ctx, db, "p")
		if e != nil || len(flows) != 1 {
			t.Fatal(e, len(flows))
		}
		return flows[0]
	}
	for i, rs := range [][]result{
		{{Name: "entry", Kind: "websocket", Status: "failed", SiteHTTP: 200, Timing: &healthpolicy.TunnelTiming{Family: "ipv6", Phase: "connect", Connect: 1000}, Code: "ws_response_timeout"}, {Name: "r_test", Kind: "websocket", Status: "ok", Latency: 20}},
		{{Name: "entry", Kind: "websocket", Status: "ok", Latency: 15}, {Name: "template", Kind: "template", Status: "unknown", Code: "template_timeout"}},
		{{Name: "entry", Kind: "websocket", Status: "ok", Latency: 15}, {Name: "r_test", Kind: "websocket", Status: "ok", Latency: 25}},
	} {
		f := load()
		if i > 0 && f.previous != 2 {
			t.Fatal(f.previous)
		}
		state, counts := summarize(rs)
		if err := record(ctx, db, "p", f, start.Add(time.Duration(i)*time.Second), rs, 0, state, counts, time.Minute*15); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := db.QueryRow(`select count(*) from synthetic_probes where details_json->>'site_http'='200' AND details_json#>>'{timing,entry_family}'='ipv6' AND details_json#>>'{timing,connect_ms}'='1000' AND error_code='ws_response_timeout' AND details_json::text NOT LIKE '%private%'`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	exec("update health_unit_status set components_json=components_json||'{\"active_revision\":\"old\"}'")
	if load().previous != 0 {
		t.Fatal("old revision reused")
	}
}
