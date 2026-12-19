package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

// Shadow every application table in one disposable connection. Neither the
// operator command nor any watch worker is started by these fixtures.
func fixture(t *testing.T) (*sql.DB, func(string)) {
	t.Helper()
	dsn := os.Getenv("TEST_ENGINE_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable migrated PostgreSQL")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range strings.Fields("projects nodes agents agent_tasks audit_log node_group_members node_groups node_domains connection_bundles connection_bundle_versions flow_graphs flow_blocks node_config_contributions connection_bundle_nodes flow_generated_resources core_tcp_relays synthetic_probes") {
		exec("CREATE TEMP TABLE " + name + " AS SELECT * FROM public." + name + " WITH NO DATA")
	}
	exec(`INSERT INTO projects(id,name) VALUES ('p','stage'),('p2','other');
 INSERT INTO nodes(id,project_id,name,status,management_mode,domain) VALUES
 ('old','p','old','removed','axottle_managed',null),
 ('live','p','live','active','axottle_managed','public.example'),
 ('other','p2','other','removed','axottle_managed','public.example');
 INSERT INTO agent_tasks(id,node_id,kind,status,lease_expires_at,updated_at,payload_json) VALUES
 ('pending','old','egress_guard.apply','pending',null,now(),'{"private":"no"}'),
 ('expired','old','relay.inspect','running',now()-interval '1 day',now(),null),
 ('busy','old','relay.inspect','leased',now()+interval '1 day',now(),null),
 ('ambiguous','old','relay.inspect','running',null,now(),null),
 ('live-task','live','relay.inspect','pending',null,now(),null),
 ('foreign','other','relay.inspect','pending',null,now(),null);`)
	return db, exec
}

func TestReviewQueuePostgres(t *testing.T) {
	db, exec := fixture(t)
	ctx := t.Context()
	review := func() *report {
		r, err := inspect(ctx, db, "p", "", "")
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := review()
	if len(r.Queue) != 4 || r.Review == "" || r.Canceled != 0 {
		t.Fatal(r)
	}
	exec("UPDATE agent_tasks SET kind='changed' WHERE id='pending'")
	if _, err := inspect(ctx, db, "p", "", r.Review); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	r = review()
	exec("ALTER TABLE audit_log ADD CONSTRAINT reject CHECK(resource_id<>'pending')")
	if _, err := inspect(ctx, db, "p", "", r.Review); err == nil {
		t.Fatal("audit failure ignored")
	}
	if review().Review != r.Review {
		t.Fatal("partial closure after audit failure")
	}
	exec("ALTER TABLE audit_log DROP CONSTRAINT reject")
	done, err := inspect(ctx, db, "p", "", r.Review)
	if err != nil || done.Canceled != 2 {
		t.Fatal(done, err)
	}
	if again, err := inspect(ctx, db, "p", "", r.Review); err != nil || again.Canceled != 0 || again.Review != "" {
		t.Fatal(again, err)
	}
	var canceled, audits string
	if err = db.QueryRow(`SELECT (SELECT string_agg(id,',' ORDER BY id) FROM agent_tasks WHERE status='canceled' AND finished_at IS NOT NULL),
 (SELECT string_agg(resource_id,',' ORDER BY resource_id) FROM audit_log WHERE action='agent_task.cancel_removed' AND metadata_json->>'project_id'='p')`).Scan(&canceled, &audits); err != nil || canceled != "expired,pending" || canceled != audits {
		t.Fatal(canceled, audits, err)
	}
}

func TestReviewEvidencePostgres(t *testing.T) {
	db, exec := fixture(t)
	exec(`INSERT INTO connection_bundles(id,project_id,active_version_id,draft_version_id) VALUES('flow','p','v','draft'),('hidden','p2','other-version',null);
 INSERT INTO connection_bundle_versions(id,bundle_id,graph_snapshot_json) VALUES
 ('v','flow','{"address":"public.example"}'),('draft','flow','{"pool":"group"}'),('other-version','hidden','{"node":"live"}');
 INSERT INTO node_group_members(group_id,node_id) VALUES ('group','live');
 INSERT INTO node_groups(id,project_id) VALUES('group','p');
 INSERT INTO flow_generated_resources(bundle_id,version_id,resource_type,metadata_json) VALUES
 ('flow','v','remnawave_host','{"address":"public.example","private":"no"}');
 INSERT INTO agents(node_id,status)VALUES('live','offline');
 INSERT INTO core_tcp_relays(node_id,target_id,state)VALUES('live','old','verified');
 INSERT INTO synthetic_probes(id,connection_unit_id,node_id,probe_type,checked_at,status,error_code,details_json)
 SELECT i,'flow','live','connection_path',now()-i*interval '1 hour',CASE i WHEN 2 THEN 'failed' WHEN 3 THEN 'unknown' ELSE 'ok' END,
 CASE WHEN i=2 THEN 'ws_response_timeout' END,
 '{"source":"axottle_xray","path":"entry","node_source":"entry_fallback","site_http":200,"timing":{"entry_family":"ipv6","phase":"tls","connect_ms":0}}'
 FROM unnest(ARRAY[1,2,3,4,25,50]) i;
 INSERT INTO synthetic_probes(connection_unit_id,probe_type,checked_at,details_json)
 VALUES('hidden','connection_path',now(),'{"source":"axottle_xray","path":"private"}');`)
	r, err := inspect(t.Context(), db, "p", "live", "")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(r)
	for _, key := range []string{"private", "hidden", "public.example", "foreign"} {
		if strings.Contains(string(body), key) {
			t.Fatal(key)
		}
	}
	for _, key := range []string{"remnawave_host", "pool", "verified", "offline", "draft", "live-task", "entry_fallback", "ipv6", "ws_response_timeout"} {
		if !strings.Contains(string(body), key) {
			t.Fatal("missing", key)
		}
	}
	if len(r.Routes) != 2 {
		t.Fatal(len(r.Routes))
	}
	var group struct {
		Passed, Failed, Unmeasured int
		Recent                     []struct{ Status string }
	}
	if err = json.Unmarshal(r.Routes[0], &group); err != nil || group.Passed != 2 || group.Failed != 1 || group.Unmeasured != 1 || len(group.Recent) != 3 || group.Recent[0].Status != "ok" {
		t.Fatal(group, err)
	}
	if _, err = inspect(t.Context(), db, "p", "other", ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}
