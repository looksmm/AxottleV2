package nativeengine

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestNotificationMutesValidation(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, scope := range []notificationScope{
		{Source: "core"}, {Source: "xray"}, {Source: "peer:a"}, {Source: "iwtsy", Port: 443},
		{Source: "latencylab", Port: 8443, SiteID: "isp"}, {Source: "iwtsy", Port: 443, Region: "Север"},
	} {
		for _, seconds := range []int{0, 3600, 86400, 604800} {
			view := notificationView{Ready: true, Now: now, Options: []notificationOption{{scope, "label"}}}
			q := notificationChange{notificationScope: scope, Action: "create", Reason: "planned", Seconds: &seconds}
			if !q.valid() {
				t.Fatal(q)
			}
			r, msg := view.change(q, "operator")
			if msg != "" || r.Created != now || r.Label != "label" || r.Author != "operator" || r.ID == "" || len(view.Rules) != 1 || r.notificationScope != scope {
				t.Fatal(r, msg)
			}
			if (r.Expires == nil) != (seconds == 0) || seconds != 0 && r.Expires.Sub(now) != time.Duration(seconds)*time.Second {
				t.Fatal(r.Expires)
			}
			if _, msg = view.change(q, "operator"); msg == "" || len(view.Rules) != 1 {
				t.Fatal("duplicate rule")
			}
			view.Ready = false
			if _, msg = view.change(notificationChange{ID: r.ID, Action: "revoke"}, "admin"); msg != "" || len(view.Rules) > 0 {
				t.Fatal("could not revoke rule without Watch")
			}
		}
	}
	seconds := 3600
	for _, s := range []notificationScope{{}, {Source: "agent"}, {Source: "peer:"}, {Source: "core", Port: 443}, {Source: "xray", Region: "a"},
		{Source: "iwtsy"}, {Source: "iwtsy", Port: 65536}, {Source: "iwtsy", Port: 443, Region: "r", SiteID: "a"}, {Source: "latencylab", Port: 22, SiteID: "?"},
	} {
		if (notificationChange{notificationScope: s, Action: "create", Reason: "planned", Seconds: &seconds}).valid() {
			t.Fatal(s)
		}
	}
}

const createMute = `{"project":"p","node_id":"n","action":"create","source":"core","reason":"  тест паузы  ","seconds":3600}`

func TestNotificationMutesPostgres(t *testing.T) {
	// Use only the integration runner's isolated Watch database. The shared
	// agent-mode fixture otherwise selects a different test database.
	url := os.Getenv("TEST_WATCH_FIXTURE_URL")
	if url == "" {
		t.Skip("requires disposable Watch database")
	}
	cfg, err := pgx.ParseConfig(url)
	if err != nil || !strings.HasPrefix(cfg.Database, "axottle_watch_test_") {
		t.Fatal("expected disposable Watch database")
	}
	t.Setenv("TEST_ENGINE_DATABASE_URL", url)
	f := newAgentModeFixture(t)
	const manage = `UPDATE admins SET permissions='["nodes.view","health.view","health.manage"]'`
	f.exec(manage)
	f.exec(`CREATE TABLE external_probe_providers (LIKE public.external_probe_providers INCLUDING ALL);
 CREATE TABLE core_tcp_relays(node_id text,port int,server_name text,updated_at timestamptz,listen_ip text,state text);
 INSERT INTO system_settings(key,value_json) VALUES('health.settings','{"https_enabled":true,"peer_checks_enabled":true}');
 UPDATE nodes SET ip='1.1.1.1',domain='edge.example' WHERE id='n';
 INSERT INTO nodes(id,project_id,name,ip,status,management_mode) VALUES
 ('peer','p','Peer','10.0.0.1','active','axottle_managed'),
 ('pause','p','Paused','10.0.0.2','active','axottle_managed');
 INSERT INTO agents(id,node_id,auth_token_hash,status,capabilities_json,last_heartbeat_at)
 VALUES ('peer-a','peer','peer-hash','online','{"can_check_availability":true}',now()),
 ('pause-a','pause','pause-hash','online','{"can_check_availability":true}',now());
 INSERT INTO node_suppressions(id,node_id,suppress_health) VALUES ('s','pause',true);
 WITH sample AS (SELECT jsonb_build_object('code','tcp','at',floor(extract(epoch from now())),'total',1,'ok',0,'alarm',true) AS r)
 INSERT INTO system_settings(key,value_json) SELECT 'availability.v1.n',jsonb_build_object(
 'project','p','agent','a','ip','1.1.1.1','host','edge.example','sources',jsonb_build_object(
 'xray',r,'core',r,'peer',r,'pause',r,'other',r,'missing',r,'n',r)) FROM sample;`)
	f.exec(fmt.Sprintf(`INSERT INTO external_probe_providers(id,type,name,metadata_json)
 SELECT 'probe-v1-iwtsy-%x','iwtsy','IWTSY',jsonb_build_object(
 'project','p','policy','{"enabled":true,"consent":true,"telegram":true,"interval":60,
 "targets":[{"node_id":"n","address":"1.1.1.1","port":443}]}'::jsonb,
 'readings',jsonb_build_object('n:443',jsonb_build_object('status','partial','total',2,'ok',1,'complete',true,
 'fresh',ts,'at',ts,'sites','[{"id":"a","region":"Север","name":"Север A","ok":false},{"id":"b","region":"Север","name":"Север B","ok":true}]'::jsonb)))
 FROM (SELECT floor(extract(epoch from now())) AS ts) a`, sha256.Sum256([]byte("p"))))
	request := func(method, path string, body io.Reader, want int) notificationView {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/health/notification-mutes"+path, body)
		r.Header.Set(nativeSessionHeader, "mode-session")
		r.Header.Set("X-Axottle-Project", "p")
		w := httptest.NewRecorder()
		if !f.Handle(w, r) || w.Code != want {
			t.Fatalf("%s %s: got %d want %d %s", method, path, w.Code, want, w.Body.String())
		}
		var view notificationView
		if want == 200 {
			if json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Project != "p" || view.Node != "n" || view.Rules == nil || view.Options == nil || view.Now.IsZero() {
				t.Fatal("invalid reply", w.Body.String())
			}
			if !view.Manage && (strings.Contains(w.Body.String(), "alice") || strings.Contains(w.Body.String(), "тест паузы")) {
				t.Fatal("private details exposed")
			}
		}
		return view
	}
	get := func() notificationView { t.Helper(); return request("GET", "?node_id=n", nil, 200) }
	post := func(body string, want int) notificationView {
		t.Helper()
		return request("POST", "", strings.NewReader(body), want)
	}
	request("DELETE", "?node_id=n", nil, 405)
	request("GET", "", nil, 400)
	request("GET", "?node_id=n&node_id=other", nil, 400)
	request("GET", "?node_id=other", nil, 404)
	request("GET", "?node_id=n&project_id=q", nil, 403)
	request("POST", "?node_id=other", strings.NewReader(createMute), 400)
	for _, change := range [][2]string{{`"p"`, `"q"`}, {`3600`, `null`}, {`3600`, `600`}, {`3600`, `3600,"author":"bob"`}, {`тест паузы`, ` `}, {`тест паузы`, strings.Repeat("я", 301)}} {
		post(strings.Replace(createMute, change[0], change[1], 1), 400)
	}
	if v := get(); v.Ready || !v.Manage || len(v.Options) != 7 || v.Options[2].Source != "peer:peer" || v.Options[2].Label != "Peer" {
		t.Fatal(v)
	}
	post(createMute, 409)
	f.exec("CREATE SCHEMA axottle_watch")
	defer f.exec("DROP SCHEMA axottle_watch CASCADE")
	f.exec(`CREATE TABLE axottle_watch.scope(singleton boolean,project_id text);
 INSERT INTO axottle_watch.scope VALUES(true,'q');
 CREATE TABLE axottle_watch.runtime(singleton boolean,value_json jsonb,updated_at timestamptz);
 INSERT INTO axottle_watch.runtime VALUES(true,'{"notification_filters":true}',now())`)
	post(createMute, 409)
	f.exec("UPDATE axottle_watch.scope SET project_id='p';UPDATE axottle_watch.runtime SET updated_at=now()-interval '121 seconds'")
	post(createMute, 409)
	f.exec("UPDATE axottle_watch.runtime SET updated_at=now(),value_json='{}'")
	post(createMute, 409)
	f.exec(`UPDATE axottle_watch.runtime SET value_json='{"notification_filters":true}'`)
	peer := strings.Replace(createMute, `"core"`, `"peer:peer"`, 1)
	f.exec("UPDATE agents SET last_heartbeat_at=now()-interval '3 minutes' WHERE id='peer-a'")
	post(peer, 409)
	f.exec("UPDATE agents SET last_heartbeat_at=now(),capabilities_json='{}' WHERE id='peer-a'")
	post(peer, 409)
	f.exec(`UPDATE agents SET capabilities_json='{"can_check_availability":true}' WHERE id='peer-a'`)
	for _, tc := range []struct {
		during, reset string
		want          int
	}{
		{`UPDATE admins SET permissions='["nodes.view","health.view"]'`, manage, 403},
		{`DELETE FROM admin_projects`, `INSERT INTO admin_projects(admin_id,project_id) VALUES('operator','p')`, 403},
		{`UPDATE nodes SET project_id='q' WHERE id='n'`, `UPDATE nodes SET project_id='p' WHERE id='n'`, 404},
	} {
		body := modeTestUpload(func(buf []byte) (int, error) { f.exec(tc.during); return copy(buf, createMute), io.EOF })
		request("POST", "", body, tc.want)
		f.exec(tc.reset)
	}
	f.exec("ALTER TABLE audit_log ADD CONSTRAINT reject_audit CHECK (false)")
	post(createMute, 503)
	f.exec("ALTER TABLE audit_log DROP CONSTRAINT reject_audit")
	f.check(`SELECT NOT EXISTS(SELECT FROM system_settings WHERE key='notification_mutes.v1.n') AND NOT EXISTS(SELECT FROM audit_log)`)
	r := post(createMute, 200).Rules[0]
	post(createMute, 409)
	if r.Reason != "тест паузы" || r.Author != "alice" {
		t.Fatal(r)
	}
	f.check(`SELECT count(*)=1 AND bool_and(action='health.notification_mute.create' AND metadata_json @> '{"project_id":"p","source":"core"}' AND actor_id='alice') FROM audit_log`)
	f.check(`SELECT value_json->'rules'->0->>'source'='core' AND NOT value_json?'options' FROM system_settings WHERE key='notification_mutes.v1.n'`)
	f.exec(`UPDATE admins SET permissions='["nodes.view","health.view"]'`)
	if v := get(); v.Manage || len(v.Rules) != 1 || v.Rules[0].Author != "" || v.Rules[0].Reason != "" {
		t.Fatal(v)
	}
	revoke := `{"project":"p","node_id":"n","action":"revoke","id":"` + r.ID + `"}`
	post(revoke, 403)
	f.exec(manage)
	request("POST", "", modeTestUpload(func(buf []byte) (int, error) {
		f.exec(`UPDATE admins SET permissions='["nodes.view","health.manage"]'`)
		return copy(buf, revoke), io.EOF
	}), 403)
	request("GET", "?node_id=n", nil, 403)
	f.exec(manage)
	f.exec(`UPDATE nodes SET management_mode='agentless' WHERE id='n'`)
	if v := get(); len(v.Options) != 4 {
		t.Fatal(v)
	}
	post(createMute, 409)
	f.exec("ALTER TABLE axottle_watch.runtime DROP COLUMN value_json")
	if v := post(revoke, 200); v.Ready || len(v.Rules) != 0 {
		t.Fatal(v)
	}
	post(revoke, 409)
	f.check(`SELECT count(*)=1 FROM audit_log WHERE action='health.notification_mute.revoke'`)
	f.exec(`ALTER TABLE axottle_watch.runtime ADD COLUMN value_json jsonb DEFAULT '{"notification_filters":true}'`)
	site := `{"project":"p","node_id":"n","action":"create","source":"iwtsy","port":443,"site_id":"a","seconds":0,"reason":"test"}`
	post(strings.Replace(site, "443", "8443", 1), 409)
	post(strings.Replace(site, `"a"`, `"c"`, 1), 409)
	if got := post(site, 200).Rules[0]; got.SiteID != "a" || got.Label != "Север A" || got.Expires != nil {
		t.Fatal(got)
	}
	f.exec(`UPDATE system_settings SET value_json=jsonb_set(value_json,'{rules,0,expires_at}',to_jsonb(now())) WHERE key='notification_mutes.v1.n'`)
	if len(get().Rules) != 0 {
		t.Fatal("expired rule")
	}
	post(strings.Replace(site, `"site_id":"a"`, `"region":"Север"`, 1), 200)
	f.exec(`UPDATE nodes SET management_mode='axottle_managed' WHERE id='n';
 UPDATE system_settings SET value_json=jsonb_set(value_json,'{agent}','"retired"') WHERE key='availability.v1.n';
 UPDATE system_settings SET value_json=jsonb_set(value_json,'{project}','"other"') WHERE key='notification_mutes.v1.n'`)
	if v := get(); len(v.Options) != 4 || len(v.Rules) > 0 {
		t.Fatal("foreign rule or stale registration", v)
	}
}
