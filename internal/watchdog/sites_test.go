package watchdog

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2/internal/sitehealth"
)

func TestSiteHTTPSIncident(t *testing.T) {
	now := time.Now().UTC()
	n := online(now)
	s := State{Sites: map[string]siteSample{}}
	observe := func(at time.Time, failure string) (Snapshot, []notice) {
		s.Sites[n.ID] = siteSample{Binding: "v1", At: at, Expires: at.Add(time.Minute), Failure: failure}
		checks, probes := n.plan(now)
		return s.observe(now, n, checks, probes)
	}
	const failure = "Сайт HTTPS · se.example.org · HTTP 400"
	for range 3 {
		snap, events := observe(now.Add(-time.Second), failure)
		if snap.Health == "healthy" || len(snap.Incidents)+len(events) != 0 {
			t.Fatal("counted one sample twice", snap, events)
		}
	}
	snap, events := observe(now, failure)
	if snap.Health != "degraded" || snap.Services != "healthy" || len(snap.Incidents) != 1 || snap.Incidents[0].Key != siteKey || len(events) != 1 {
		t.Fatal(snap, events)
	}
	events[0].p.Delivered = true
	snap, events = observe(now.Add(-time.Hour), "")
	if snap.Health != "degraded" || len(events) != 0 {
		t.Fatal("stale recovery", snap, events)
	}
	n.Muted = true
	snap, events = observe(now, failure)
	if len(events) != 0 || len(snap.Incidents) != 1 {
		t.Fatal("node mute", snap, events)
	}
	n.Muted = false
	n.Mutes = []string{siteKey}
	snap, events = observe(now, failure)
	if len(events)+len(snap.Incidents) != 0 {
		t.Fatal("incident mute", snap, events)
	}
	n.Mutes = nil
	n.Paused = true
	snap, events = observe(now, failure)
	if len(events)+len(snap.Incidents) != 0 || len(s.Nodes) != 0 {
		t.Fatal("paused", snap, events)
	}
}

func TestSiteWatchPostgres(t *testing.T) {
	url := os.Getenv("TEST_NOTIFICATION_WATCH_URL")
	if url == "" {
		t.Skip("requires disposable Watch database")
	}
	cfg, err := pgx.ParseConfig(url)
	if err != nil || !strings.HasPrefix(cfg.Database, "axottle_watch_test_") {
		t.Fatal("expected disposable Watch database")
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA axottle_watch")
	defer exec("DROP SCHEMA axottle_watch CASCADE")
	for _, name := range []string{"install", "policy"} {
		exec(watchFixtureSQL(t, name, "sites"))
	}
	exec(`INSERT INTO projects(id,name) VALUES ('sites','Sites'),('excluded','Excluded');
 INSERT INTO nodes(id,project_id,name,ip,domain,management_mode,status) VALUES
 ('sweden','sites','Sweden','8.8.8.8','se.example.org','axottle_managed','active'),
 ('foreign-site','excluded','Foreign','8.8.4.4','other.example.org','axottle_managed','active');
 INSERT INTO agents(id,node_id,auth_token_hash,status,last_heartbeat_at) VALUES('se-agent','sweden','fixture','online',now());
 INSERT INTO node_services(id,node_id,agent_id,name,state,ts) VALUES
 (101,'sweden','se-agent','nginx.service','active',now()),
 (102,'sweden','se-agent','axottle-agent.service','active',now());
 INSERT INTO decoy_site_templates(id,slug,name) VALUES('fixture-page','fixture-page','Fixture');
 INSERT INTO decoy_site_deployments(id,template_id,node_id,domain,web_server,enabled,deploy_status,metadata_json) VALUES
 ('se-page','fixture-page','sweden','SE.EXAMPLE.ORG','nginx',true,'deployed',jsonb_build_object('active_version','v1','native_index_sha256',repeat('a',64))),
 ('old-page','fixture-page','sweden','old.example.org','nginx',true,'deployed','{"active_version":"v1"}'),
 ('other-page','fixture-page','foreign-site','other.example.org','nginx',true,'deployed','{"active_version":"v1"}');
 INSERT INTO system_settings(key,value_json) VALUES('health.settings','{"notification_channels":["panel","telegram"],"https_enabled":true}')`)
	var calls atomic.Int32
	var recover, move atomic.Bool
	m := Monitor{DB: db, StateFile: filepath.Join(t.TempDir(), "state"), Chat: "-100001", Token: "100:test"}
	m.checkSite = func(ctx context.Context, target sitehealth.Target) error {
		calls.Add(1)
		if target.Host != "se.example.org" || target.IP != "8.8.8.8" || target.Digest != strings.Repeat("a", 64) {
			t.Error("out of scope", target)
		}
		if move.Load() {
			// A single-connection database must still accept a new deployment
			// while a previous version is being probed.
			if _, err := db.ExecContext(ctx, `UPDATE decoy_site_deployments SET metadata_json=metadata_json||'{"active_version":"v2"}' WHERE id='se-page'`); err != nil {
				t.Error(err)
			}
		}
		if !recover.Load() {
			return errors.New("HTTP 400")
		}
		return nil
	}
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	var messages []string
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		messages = append(messages, r.FormValue("text"))
		w := httptest.NewRecorder()
		sendReceipt(w, r)
		return w.Result(), nil
	})
	tick := func(dry bool) Summary {
		t.Helper()
		sum, err := m.Tick(ctx, dry)
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	dueAgain := func() {
		t.Helper()
		state, err := readState(m.StateFile)
		if err != nil {
			t.Fatal(err)
		}
		v := state.Sites["sweden"]
		v.At = v.At.Add(-3 * time.Minute)
		state.Sites["sweden"] = v
		if err = state.save(m.StateFile); err != nil {
			t.Fatal(err)
		}
	}
	if !tick(true).MissingSites {
		t.Fatal("missing upgrade not reported")
	}
	for range 2 {
		exec(watchFixtureSQL(t, "sites", "sites"))
	}
	// Legacy receipts can only identify an index for this publication.
	exec(`INSERT INTO agent_tasks(id,node_id,agent_id,kind,status,finished_at,result_json)
 VALUES('receipt','sweden','se-agent','decoy.verify','succeeded',now(),
 jsonb_build_object('local_index_sha256',repeat('b',64),'drift_detected',false,'deployment_id','se-page','active_version','v1'));
 UPDATE decoy_site_deployments SET last_deployed_at=now()-interval '1 minute',
 metadata_json='{"active_version":"v1","last_task_id":"receipt"}' WHERE id='se-page'`)
	digest := func(want string) {
		t.Helper()
		sites, err := siteInventory(ctx, db)
		if err != nil || len(sites) != 1 || sites[0].target.Digest != want {
			t.Fatal("wrong deployment receipt", sites, err)
		}
	}
	digest(strings.Repeat("b", 64))
	exec(`UPDATE agent_tasks SET finished_at=now()-interval '1 hour' WHERE id='receipt'`)
	digest("")
	exec(`UPDATE decoy_site_deployments SET metadata_json=jsonb_build_object('active_version','v1','native_index_sha256',repeat('a',64)) WHERE id='se-page'`)
	if sum := tick(true); sum.Sites != 1 || calls.Load() != 0 {
		t.Fatal("dry run", sum)
	}
	for range 2 {
		if sum := tick(false); sum.Incidents != 0 || calls.Load() != 1 || len(messages) != 0 {
			t.Fatal("replayed sample", sum, messages)
		}
	}
	dueAgain()
	if sum := tick(false); sum.Incidents != 1 || len(messages) != 1 || !strings.Contains(messages[0], "HTTP 400") {
		t.Fatal(sum, messages)
	}
	var degraded bool
	if err = db.QueryRowContext(ctx, `SELECT health='degraded' AND incidents->0->>'key'='site_https' FROM axottle_watch.snapshot WHERE node_id='sweden'`).Scan(&degraded); err != nil || !degraded {
		t.Fatal("missing dashboard incident", err)
	}
	if sum := tick(false); sum.Incidents != 1 || len(messages) != 1 {
		t.Fatal("duplicate alert", sum, messages)
	}
	dueAgain()
	recover.Store(true)
	if sum := tick(false); sum.Incidents != 0 || sum.HealthySites != 1 || len(messages) != 2 || !strings.Contains(messages[1], "✅") {
		t.Fatal("missing recovery", sum, messages)
	}
	dueAgain()
	recover.Store(false)
	move.Store(true)
	if sum := tick(false); sum.Incidents != 0 || sum.HealthySites != 0 || len(messages) != 2 {
		t.Fatal("wrong deployment", sum, messages)
	}
	move.Store(false)
	if sum := tick(false); sum.Incidents != 0 || calls.Load() != 5 {
		t.Fatal("old sample counted against new deployment", sum)
	}
	exec(`INSERT INTO node_suppressions(id,node_id,suppress_health) VALUES('paused','sweden',true)`)
	if sum := tick(false); sum.Sites != 0 || calls.Load() != 5 || len(messages) != 2 {
		t.Fatal("paused", sum)
	}
	exec(`UPDATE node_suppressions SET state='revoked' WHERE id='paused';
 UPDATE system_settings SET value_json='{"https_enabled":false}' WHERE key='health.settings'`)
	if sum := tick(false); sum.Sites != 0 || calls.Load() != 5 {
		t.Fatal("disabled", sum)
	}
}
