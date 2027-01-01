package nativeengine

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/looksmm/AxottleV2/internal/sitehealth"
)

func TestSiteRouteChecksPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, name := range strings.Fields("connection_bundles health_unit_status synthetic_probes node_config_contributions core_flow_apply_operations") {
		exec("CREATE TABLE " + name + " (LIKE public." + name + " INCLUDING ALL)")
	}
	exec(`INSERT INTO connection_bundles(id,name,active_version_id,status,project_id)
 VALUES('b','B','v1','applied','p'),('foreign','Other','v1','applied','other');
 INSERT INTO health_unit_status(connection_unit_id,last_checked_at,components_json)
 SELECT id,now(),'{"source":"axottle_xray","active_revision":"v1","paths_known":true}'::jsonb FROM connection_bundles;
 INSERT INTO synthetic_probes(id,connection_unit_id,node_id,probe_level,probe_type,status,details_json,checked_at)
 SELECT i,h.connection_unit_id,'n','level_4_route_synthetic_probe','connection_path',s,
 jsonb_build_object('source','axottle_xray','active_revision',revision,'node_source',origin),
 h.last_checked_at-make_interval(secs=>diff)
 FROM (VALUES (1,'b','ok','v1','route_binding',0),(2,'b','failed','v1','entry_fallback',0),
 (3,'b','failed','v0','route_binding',0),(4,'foreign','failed','v1','route_binding',0),
 (5,'b','failed','v1','route_binding',60)) q(i,f,s,revision,origin,diff)
 JOIN health_unit_status h ON h.connection_unit_id=q.f`)
	a := NewAPIPlane(db, NewAgentPlane(db, nil))
	check := func(want string, count int) {
		t.Helper()
		v, err := a.siteRouteChecks(t.Context(), "p", "n")
		if err != nil || v.Status != want || v.Total != count {
			t.Fatal(v, err)
		}
	}
	check("ok", 1)
	exec(`UPDATE synthetic_probes SET details_json=details_json||'{"attempts":2}'::jsonb WHERE id=1`)
	v, err := a.siteRouteChecks(t.Context(), "p", "n")
	if err != nil || v.Retried != 1 || v.OK != 1 || !v.Expires.After(v.At) {
		t.Fatal(v, err)
	}
	exec(`UPDATE health_unit_status SET components_json=components_json||'{"paths_known":false}'::jsonb WHERE connection_unit_id='b'`)
	check("unknown", 1)
	exec(`UPDATE synthetic_probes SET status='failed' WHERE id=1`)
	check("failed", 1)
	exec(`UPDATE health_unit_status SET last_checked_at=now()-interval '1 hour';
 UPDATE synthetic_probes SET checked_at=(SELECT last_checked_at FROM health_unit_status WHERE connection_unit_id='b') WHERE id=1`)
	check("stale", 1)
	exec(`UPDATE connection_bundles SET active_version_id='v2' WHERE id='b'`)
	check("unknown", 0)
}

func TestSiteSnapshotPostgres(t *testing.T) {
	url := os.Getenv("TEST_WATCH_FIXTURE_URL")
	if url == "" {
		t.Skip("requires disposable Watch database")
	}
	cfg, err := pgx.ParseConfig(url)
	if err != nil || !strings.HasPrefix(cfg.Database, "axottle_watch_test_") {
		t.Fatal("expected disposable Watch database")
	}
	t.Setenv("TEST_ENGINE_DATABASE_URL", url)
	db, exec := abuseTestDB(t)
	a := NewAPIPlane(db, NewAgentPlane(db, nil))
	v := siteReadiness{Node: "n", Domain: "edge.example", Online: true, agent: "a", project: "p"}
	check := func(listener, local, public string, header bool) {
		t.Helper()
		result := a.siteChecks(t.Context(), v)
		if result.Listeners.Status != listener || result.Local.Status != local || result.Public.Status != public || result.ProxyHeader != header {
			t.Fatal(result)
		}
	}
	check("unknown", "unknown", "unknown", false)
	exec("CREATE SCHEMA axottle_watch")
	defer exec("DROP SCHEMA axottle_watch CASCADE")
	exec(`CREATE TABLE axottle_watch.scope(project_id text);
 INSERT INTO axottle_watch.scope VALUES('p');
 CREATE TABLE axottle_watch.snapshot(node_id text, checked_at timestamptz);
 INSERT INTO axottle_watch.snapshot VALUES('n',now());
 CREATE TABLE axottle_watch.sites(node_id text,deployment_id text,version text,domain text,ip text,digest text);
 INSERT INTO axottle_watch.sites VALUES('n','d','v1','edge.example','192.0.2.1','')`)
	check("unknown", "unknown", "unknown", false)
	exec("ALTER TABLE axottle_watch.snapshot ADD COLUMN site_checks jsonb")
	now := time.Now().UTC()
	sample := sitehealth.Sample{Status: "ok", At: now.Add(-time.Second), Expires: now.Add(time.Minute)}
	signals := sitehealth.Signals{Agent: v.agent, Listeners: sample, Public: sample, Local: sample,
		Binding: sitehealth.Target{Host: v.Domain, IP: "192.0.2.1"}.Binding("d", "v1")}
	signals.Local.Status = "index"
	b, err := json.Marshal(signals)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE axottle_watch.snapshot SET site_checks=$1::jsonb`, b); err != nil {
		t.Fatal(err)
	}
	check("ok", "unknown", "ok", false)
	exec(`ALTER TABLE axottle_watch.sites ADD COLUMN selfsteal boolean DEFAULT false,
 ADD COLUMN origin_agent text, ADD COLUMN proxy_header boolean DEFAULT false`)
	check("ok", "not_used", "ok", false)
	exec(`UPDATE axottle_watch.sites SET selfsteal=true`)
	check("ok", "unsupported", "ok", false)
	exec(`UPDATE axottle_watch.sites SET origin_agent='a',proxy_header=true`)
	check("ok", "index", "ok", true)
	v.Online = false
	check("stale", "stale", "ok", true)
	v.Online, v.agent = true, "different"
	check("unknown", "unknown", "ok", false)
	v.agent, v.project = "a", "other"
	check("unknown", "unknown", "unknown", false)
	v.project = "p"
	exec(`UPDATE axottle_watch.snapshot SET checked_at=now()-interval '121 seconds'`)
	check("stale", "stale", "stale", true)
	exec(`UPDATE axottle_watch.sites SET version='v2'`)
	check("unknown", "unknown", "unknown", false)
}
