package nativeengine

import (
	"context"
	"database/sql"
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

func abuseTestDB(t *testing.T) (*sql.DB, func(string)) {
	t.Helper()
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
	t.Cleanup(func() { base.Close() })
	if _, err = base.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := base.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
	})
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { db.Close() })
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
	return db, exec
}

func TestAbuseCyclePostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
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

// A poll response can be lost after the server has committed the lease.
// The next poll must still be able to collect a connection snapshot.
func TestAbuseQueuePostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	ctx := context.Background()
	p := NewAgentPlane(db, nil)
	ident := AgentIdentity{ID: "a", NodeID: "n", Role: "node"}
	config, err := loadAbuse(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = saveAbuse(ctx, db, "test", config.Revision, map[string]json.RawMessage{"enabled": []byte("true"), "connections_enabled": []byte("true")}); err != nil {
		t.Fatal(err)
	}
	cycle := func(want int) {
		t.Helper()
		exec("UPDATE system_settings SET updated_at='epoch' WHERE key='antiabuse.runtime'")
		if err := p.abuseCycle(ctx); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := db.QueryRow("SELECT count(*) FROM agent_tasks WHERE kind='conntrack.snapshot' AND created_by='axottle-abuse'").Scan(&n); err != nil || n != want {
			t.Fatalf("automatic snapshots: got %d, want %d, err=%v", n, want, err)
		}
	}
	lease := func(kind string, seconds int) string {
		t.Helper()
		task, err := p.leaseNextTask(ctx, ident, "")
		if err != nil || task == nil || task.Kind != kind {
			t.Fatalf("want %s, got %+v: %v", kind, task, err)
		}
		var got int
		if err := db.QueryRow("SELECT extract(epoch from lease_expires_at - leased_at)::int FROM agent_tasks WHERE id=$1", task.ID).Scan(&got); err != nil || got != seconds {
			t.Errorf("%s lease: got %ds, want %ds, err=%v", kind, got, seconds, err)
		}
		return task.ID
	}
	exec(`INSERT INTO agent_tasks(id,node_id,kind,created_by) VALUES ('w','n','warp.status','axottle-watch')`)
	lease("warp.status", 30)
	cycle(1)
	exec("UPDATE agent_tasks SET created_at=now()-interval '65 seconds' WHERE kind='conntrack.snapshot'")
	cycle(1) // pending, even after the interval
	snapshot := lease("conntrack.snapshot", 30)
	cycle(1) // leased
	exec("UPDATE agent_tasks SET lease_expires_at=now()-interval '1 second' WHERE kind='conntrack.snapshot'")
	cycle(1) // retry the expired lease, do not create a second job
	if got := lease("conntrack.snapshot", 30); got != snapshot {
		t.Fatalf("retried a different snapshot: %s", got)
	}
	exec(`UPDATE agent_tasks SET status='succeeded', updated_at=now(), finished_at=now()+interval '10 minutes',
 result_json='{"udp_dest_fanout":1,"tcp_udp_count":321,"smtp_count":0,"unique_ports":2}' WHERE kind='conntrack.snapshot';
 INSERT INTO agent_tasks(id,node_id,kind,created_by) VALUES ('l','n','listener.inspect','axottle-watch')`)
	cycle(2) // a pending Watch task cannot block the next interval
	cycle(2) // and a second pass cannot duplicate it
	var total int
	if err := db.QueryRow("SELECT (value_json#>>'{nodes,0,counts,tcp_udp_count}')::int FROM system_settings WHERE key='antiabuse.runtime'").Scan(&total); err != nil || total != 321 {
		t.Fatalf("fresh snapshot with skewed agent clock: %d %v", total, err)
	}
	// Still inside the creation window (165s) but beyond the receipt
	// window (150s). A fast node clock cannot keep this sample alive.
	exec(`UPDATE agent_tasks SET updated_at=now()-interval '155 seconds',created_at=now()-interval '160 seconds',finished_at=now() WHERE kind='conntrack.snapshot' AND status='succeeded'`)
	cycle(2)
	var state string
	if err := db.QueryRow("SELECT value_json#>>'{nodes,0,snapshot}' FROM system_settings WHERE key='antiabuse.runtime'").Scan(&state); err != nil || state != "waiting" {
		t.Fatalf("stale snapshot: %s %v", state, err)
	}
	lease("listener.inspect", 30)
	exec(`INSERT INTO agent_tasks(id,node_id,kind,created_by,created_at) VALUES ('s','n','service.restart','admin',now()-interval '1 minute')`)
	lease("service.restart", 300)
	exec(`INSERT INTO agent_tasks(id,node_id,kind,created_by,created_at) VALUES ('manual','n','conntrack.snapshot','admin',now()-interval '1 minute')`)
	lease("conntrack.snapshot", 300)
	exec("UPDATE agent_tasks SET status='running', created_at=now()-interval '75 seconds',lease_expires_at=now()+interval '10 seconds' WHERE status='pending'")
	cycle(2)
	exec("UPDATE agent_tasks SET status='succeeded',finished_at=now() WHERE status='running'")
	cycle(3) // manual probes and service operations don't own the monitor's slot
}
