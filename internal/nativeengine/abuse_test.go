package nativeengine

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestAbusePolicy(t *testing.T) {
	for _, s := range []string{`{}`, `{"enabled":null}`, `{"peak_mbps":false}`, `{"auto_disable_user_enabled":true}`, `{"peak_mbps":100}`, `{"detector_interval_sec":0}`, `{"evidence_retention_days":1}`} {
		var m map[string]json.RawMessage
		_ = json.Unmarshal([]byte(s), &m)
		if _, ok := recommendedAbuse.patch(m); ok {
			t.Fatal(s)
		}
	}
	if abuseAdmin(&Operator{Permissions: []string{"abuse.manage"}}) {
		t.Fatal("scoped write")
	}
	if !abuseAdmin(&Operator{GlobalProjects: true, Permissions: []string{"abuse.manage"}}) {
		t.Fatal("global write refused")
	}
	n := abuseNode{Online: true, Peak: 220, Mean: 150, Window: true}
	if len(n.hits(recommendedAbuse)) != 0 {
		t.Fatal("stale telemetry")
	}
	n.Rates = true
	if len(n.hits(recommendedAbuse)) != 2 {
		t.Fatal("rate thresholds")
	}
	n.Paused = true
	if len(n.hits(recommendedAbuse)) != 0 {
		t.Fatal("mute ignored")
	}
}

func TestAbuseCyclePostgres(t *testing.T) {
	url := os.Getenv("TEST_ENGINE_DATABASE_URL")
	if url == "" {
		t.Skip("requires disposable test database")
	}
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	schema := "test_abuse_" + randomHex(6)
	base := stdlib.OpenDB(*cfg)
	defer base.Close()
	if _, err = base.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	defer base.Exec("DROP SCHEMA " + schema + " CASCADE")
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range strings.Fields("agents nodes node_suppressions node_metrics agent_tasks system_settings abuse_policy abuse_incidents abuse_signals abuse_incident_events audit_log") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(`INSERT INTO nodes(id,project_id,name,ip,status,management_mode) VALUES('n','p','Node','192.0.2.1','active','axottle_managed');
 INSERT INTO agents(id,node_id,auth_token_hash,status,capabilities_json,last_heartbeat_at) VALUES('a','n','hash','online','{"can_read_conntrack_table":true}',now());
 INSERT INTO node_metrics(node_id,agent_id,net_rx_bps,net_tx_bps,ts)
 SELECT 'n','a',30000000,100,now()-make_interval(secs=>s) FROM generate_series(0,270,30) s;
 INSERT INTO abuse_policy(policy_json) VALUES('{"smtp_lockdown":{"enabled":true}}')`)
	ctx := context.Background()
	plane := NewAgentPlane(db, nil)
	cycle := func() {
		t.Helper()
		if err := plane.abuseCycle(ctx); err != nil {
			t.Fatal(err)
		}
	}
	count := func(want int, q string) {
		t.Helper()
		var n int
		if err := db.QueryRow("SELECT count(*) FROM " + q).Scan(&n); err != nil || n != want {
			t.Fatal(q, n, err)
		}
	}
	cycle()
	count(0, "agent_tasks")
	c, e := loadAbuse(ctx, db)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = saveAbuse(ctx, db, "test", c.Revision, map[string]json.RawMessage{"enabled": []byte("true"), "connections_enabled": []byte("true")}); e != nil {
		t.Fatal(e)
	}
	if _, e = saveAbuse(ctx, db, "test", c.Revision, map[string]json.RawMessage{"enabled": []byte("false")}); e != abuseConflict {
		t.Fatal(e)
	}
	count(1, "abuse_policy WHERE policy_json->'smtp_lockdown'->>'enabled'='true'")
	cycle()
	cycle()
	count(2, "abuse_incidents")
	count(2, "abuse_signals")
	count(1, "agent_tasks WHERE kind='conntrack.snapshot'")
	exec(`UPDATE agent_tasks SET status='succeeded',finished_at=now(),result_json='{"udp_dest_fanout":1000,"tcp_udp_count":51000,"smtp_count":75,"unique_ports":640}';
 UPDATE system_settings SET updated_at='epoch'`)
	cycle()
	count(6, "abuse_incidents")
	count(6, "abuse_incident_events")
	count(1, "agent_tasks")
	exec(`UPDATE abuse_incidents SET status='resolved',resolved_at=now()-interval '31 days';
 UPDATE system_settings SET updated_at='epoch';UPDATE node_metrics SET ts=now()-interval '1 hour';
 UPDATE agent_tasks SET result_json='{"partial":true,"udp_dest_fanout":2000}'`)
	cycle()
	count(0, "abuse_signals")
	count(0, "abuse_incidents WHERE status='open'")
	count(6, "abuse_incidents WHERE evidence_json='{}'")
	exec(`INSERT INTO node_suppressions(id,node_id,state,suppress_abuse) VALUES('sup','n','active',true);
 UPDATE system_settings SET updated_at='epoch';UPDATE agent_tasks SET result_json='{"udp_dest_fanout":9999}'`)
	cycle()
	count(0, "abuse_signals")
	count(1, "agent_tasks")
}
