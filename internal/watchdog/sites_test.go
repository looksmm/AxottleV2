package watchdog

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	db := openWatchFixture(t)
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
	if err := db.QueryRowContext(ctx, `SELECT health='degraded' AND incidents->0->>'key'='site_https' FROM axottle_watch.snapshot WHERE node_id='sweden'`).Scan(&degraded); err != nil || !degraded {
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
	// The internal origin follows listener scheduling even with the public
	// monitor disabled. A stale revision must not opt in an unrelated site.
	exec(`INSERT INTO connection_bundles(id,project_id,name,status,active_version_id)
 VALUES('site-path','sites','Path','applied','revision');
 INSERT INTO connection_bundle_versions(id,bundle_id,version_number,version_type) VALUES
 ('revision','site-path',1,'applied'),('old-revision','site-path',2,'applied');
 INSERT INTO node_config_contributions(id,node_id,bundle_id,version_id,profile_role,body_fragment_json) VALUES
 ('fragment','sweden','site-path','old-revision','entry',
 '{"inbounds":[{"port":443,"streamSettings":{"network":"raw","security":"reality","realitySettings":{
 "target":"127.0.0.1:8443","serverNames":["se.example.org"],"privateKey":"never-export"}}}]}');
 INSERT INTO node_services(id,node_id,agent_id,name,state,ts) VALUES (103,'sweden','se-agent','remnanode.service','active',now())`)
	checkOrigin := func(local bool, agent string) {
		t.Helper()
		sites, err := siteInventory(ctx, db)
		if err != nil || len(sites) != 1 || sites[0].local != local || sites[0].agent != agent {
			t.Fatal(sites, err)
		}
	}
	checkOrigin(false, "")
	exec(`UPDATE node_config_contributions SET version_id='revision' WHERE id='fragment'`)
	checkOrigin(true, "")
	exec(`UPDATE agents SET capabilities_json='{"can_check_selfsteal":true}' WHERE id='se-agent'`)
	checkOrigin(true, "se-agent")
	checkHeader := func(want bool) {
		t.Helper()
		var got bool
		if err := db.QueryRowContext(ctx, `SELECT proxy_header FROM axottle_watch.sites WHERE node_id='sweden'`).Scan(&got); err != nil || got != want {
			t.Fatal("proxy_header", got, err)
		}
	}
	checkHeader(false)
	exec(`UPDATE node_config_contributions SET body_fragment_json=jsonb_set(body_fragment_json,
 '{inbounds,0,streamSettings,realitySettings,xver}','2') WHERE id='fragment'`)
	checkHeader(true)
	exec(`UPDATE node_config_contributions SET body_fragment_json=jsonb_set(body_fragment_json,
 '{inbounds,0,streamSettings,realitySettings,xver}','0') WHERE id='fragment'`)
	checkHeader(false)
	schedule, err := readState(m.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	schedule.ServiceAt = time.Time{}
	if err = schedule.save(m.StateFile); err != nil {
		t.Fatal(err)
	}
	if sum := tick(true); sum.Enqueued != 0 || sum.Origins != 1 || sum.PendingOrigins != 1 || sum.HealthyOrigins != 0 {
		t.Fatal("expected a pending origin in dry run", sum)
	}
	if sum := tick(false); sum.Enqueued != 1 || sum.PendingOrigins != 1 || calls.Load() != 5 {
		t.Fatal("origin schedule", sum)
	}
	var sent string
	if err = db.QueryRowContext(ctx, `SELECT payload_json::text FROM agent_tasks WHERE kind='listener.inspect' AND node_id='sweden'`).Scan(&sent); err != nil ||
		!strings.Contains(sent, "se.example.org") || !strings.Contains(sent, "se-agent") || !strings.Contains(sent, "se-page") || strings.Contains(sent, "never-export") {
		t.Fatal("origin payload", sent, err)
	}
	exec(`UPDATE agent_tasks SET agent_id='se-agent',status='succeeded',finished_at=now(),
 result_json='{"read_only":true,"selfsteal":"index","targets":[{"port":443,"protocol":"tcp","supported":true,
 "sockets":[{"local_addr":"0.0.0.0:443","owners":[{"process":"xray","exe":"/private/path"}]}]}]}'
 WHERE kind='listener.inspect' AND node_id='sweden'`)
	if sum := tick(false); sum.Enqueued != 0 || sum.Incidents != 0 || sum.PendingOrigins != 0 || sum.HealthyOrigins != 0 || len(messages) != 2 {
		t.Fatal("unexpected cascade", sum)
	}
	var data string
	if err = db.QueryRowContext(ctx, `SELECT site_checks::text FROM axottle_watch.snapshot WHERE node_id='sweden'`).Scan(&data); err != nil ||
		!strings.Contains(data, `"ok"`) || !strings.Contains(data, `"index"`) || strings.Contains(data, "private") {
		t.Fatal(data, err)
	}
	exec(`UPDATE agent_tasks SET result_json = result_json || '{"selfsteal":"ok"}'
 WHERE kind='listener.inspect' AND node_id='sweden'`)
	if sum := tick(true); sum.Listeners != 1 || sum.HealthyOrigins != 1 || sum.PendingOrigins != 0 {
		t.Fatal("fresh origin missing", sum)
	}
	exec(`UPDATE agent_tasks SET created_at=now()-interval '1 day' WHERE node_id='sweden' AND kind='listener.inspect'`)
	if sum := tick(true); sum.HealthyOrigins != 0 || sum.PendingOrigins != 0 || sum.Listeners != 0 {
		t.Fatal("expired result counted as fresh or awaiting first check", sum)
	}
	exec(`ALTER TABLE axottle_watch.snapshot DROP COLUMN site_checks`)
	tick(false) // rolling back the SQL must not prevent service monitoring
}
