package availability

import (
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2/internal/healthpolicy"
)

func TestStrictScope(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "0.0.0.0", "10.1.1.1", "192.0.2.3", "100.64.0.1", "::1", "fc00::1", "169.254.169.254", "::ffff:127.0.0.1", "2001:db8::1"} {
		if (Target{ip, "one.example.org"}).Valid() {
			t.Fatal(ip)
		}
	}
	for _, host := range []string{"user@localhost", "a.b:80", "host", "a..b", "127.0.0.1", "a.\r\nb.com", "h.t/"} {
		if (Target{"1.1.1.1", host}).Valid() {
			t.Fatal(host)
		}
	}
	if _, err := (Request{Targets: []Target{{"1.1.1.1", "one.example.org"}}}).Execute(t.Context()); err == nil {
		t.Fatal("expired task")
	}
}

func TestRealTLS(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	for _, tc := range []struct{ name, code string }{{"example.com", "ok"}, {"wrong.invalid", "certificate"}} {
		c, e := net.Dial("tcp", server.Listener.Addr().String())
		if e != nil {
			t.Fatal(e)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		r := exchange(ctx, c, Target{Host: tc.name}, nil, Sample{}, roots)
		cancel()
		c.Close()
		if r.Code != tc.code || r.Sent == 0 || r.Read == 0 || !r.Hello {
			t.Fatalf("%+v", r)
		}
	}
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	c, e := net.Dial("tcp", l.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s, e := l.Accept()
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	r := exchange(ctx, c, Target{Host: "example.org"}, func(o Observation) <-chan string {
		if o.Client != s.RemoteAddr().String() {
			t.Error("wrong tuple")
		}
		ch := make(chan string, 1)
		ch <- "received"
		return ch
	}, Sample{}, nil)
	if r.Code != "tls_timeout" || r.Read != 0 || r.Evidence != "received" {
		t.Fatal(r)
	}
}

func TestIndependentSamples(t *testing.T) {
	p := healthpolicy.Default()
	p.Front = true
	p.Peers = true
	s := State{Sources: map[string]Reading{}}
	at := int64(10000)
	step := func(key string, advance int64, ok int) {
		at += advance
		s.add(key, Reading{At: at, OK: ok, Total: 1}, p)
		s.summarize(at, p, map[string]string{"peer": "Other"})
	}
	for i := 0; i < 8; i++ {
		step("core", 0, 0)
	}
	if s.Signal.Status != "pending" || s.Sources["core"].Failed != 1 {
		t.Fatal("poll counting same sample")
	}
	step("core", 120, 0)
	step("core", 120, 0)
	if s.Signal.Status != "incident" {
		t.Fatal(s)
	}
	for range 3 {
		step("peer", 1, 1)
	}
	if s.Signal.Status != "incident" {
		t.Fatal("peer cleared incident")
	}
	step("core", 120, 1)
	step("core", 120, 1)
	if s.Signal.Status != "incident" {
		t.Fatal("early recovery")
	}
	step("core", 120, 1)
	if s.Signal.Status != "ok" {
		t.Fatal(s)
	}
	step("xray", 1, 0)
	step("xray", 300, 0)
	step("xray", 300, 0)
	if s.Signal.Status != "incident" {
		t.Fatal("tunnel incident missed")
	}
	s.summarize(at+1000, p, nil)
	if s.Signal.Status != "unknown" {
		t.Fatal("expired readings reported as recovery")
	}
}

func TestRoundWithFourFlows(t *testing.T) {
	url := os.Getenv("TEST_PATH_DATABASE_URL")
	if url == "" {
		t.Skip("isolated PostgreSQL required")
	}
	db, e := sql.Open("pgx", url)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	exec := func(q string, args ...any) {
		if _, e := db.Exec(q, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec(schema)
	exec(`INSERT INTO projects(id,name) VALUES ('proj2','other');
 INSERT INTO nodes(id,project_id,name,ip,management_mode,status) VALUES('ru6','project','RU-6','192.0.2.1','axottle_managed','active'),('other','proj2','Hidden','192.0.2.2','axottle_managed','active');
 INSERT INTO connection_bundles(id,project_id,name,active_version_id)
 SELECT 'f'||i,'project','flow'||i,'rev'||i FROM generate_series(1,4) i;
 INSERT INTO system_settings(key,value_json) VALUES('health.tunnels.project','{}'),('health.settings','{"scheduler_enabled":true}')`)
	var last time.Time
	ctx := t.Context()
	w := Worker{DB: db}
	for i := 0; i < 6; i++ {
		at := time.Now().Add(time.Duration(i-7) * time.Second)
		v := "failed"
		if i >= 3 {
			v = "ok"
		}
		exec(`UPDATE system_settings SET value_json=jsonb_build_object('at_tunnel',$1::timestamptz) WHERE key='health.tunnels.project'`, at)
		exec(`INSERT INTO health_unit_status(connection_unit_id,last_checked_at) SELECT id,$1 FROM connection_bundles WHERE project_id='project' ON CONFLICT(connection_unit_id) DO UPDATE SET last_checked_at=excluded.last_checked_at`, at)
		exec(`INSERT INTO synthetic_probes(connection_unit_id,node_id,probe_level,probe_type,checked_at,status,details_json)
 SELECT id,'ru6','level_4_route_synthetic_probe','connection_path',$1,$2,jsonb_build_object('active_revision',active_version_id,'source','axottle_xray') FROM connection_bundles WHERE project_id='project'`, at, v)
		for range 2 {
			if e = w.tick(ctx, &last); e != nil {
				t.Fatalf("%+v", e)
			}
		}
		items, e := Inventory(ctx, db, "project")
		if e != nil || len(items) != 1 {
			t.Fatal(items, e)
		}
		sig := items[0].State.Signal
		if (sig.Status == "incident") != (i >= 2 && i < 5) {
			t.Fatal(i, sig)
		}
		if i == 2 && !strings.Contains(sig.Title, "Flow 4") {
			t.Fatal(sig)
		}
		var signal []byte
		var v2 Signal
		if e = db.QueryRow("SELECT signal FROM axottle_watch.availability WHERE id='ru6'").Scan(&signal); e != nil || json.Unmarshal(signal, &v2) != nil || v2 != sig {
			t.Fatal(e, string(signal))
		}
	}
	buckets, e := Daily(ctx, db, "project", "ru6", 30)
	if e != nil || len(buckets) == 0 {
		t.Fatal(buckets, e)
	}
	hist, e := History(ctx, db, "project", "ru6")
	if e != nil || len(hist) != 6 {
		t.Fatal(hist, e)
	}
	if hist, e = History(ctx, db, "proj2", "ru6"); e != nil || len(hist) != 0 {
		t.Fatal("cross project")
	}
	var count int
	if e = db.QueryRow("SELECT count(*) FROM axottle_watch.availability").Scan(&count); e != nil || count != 1 {
		t.Fatal(fmt.Sprint(count, e))
	}
}

func TestAgentScope(t *testing.T) {
	url := os.Getenv("TEST_PATH_DATABASE_URL")
	if url == "" {
		t.Skip("isolated PostgreSQL required")
	}
	db, e := sql.Open("pgx", url)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	_, e = db.Exec(`INSERT INTO nodes(id,project_id,name,ip,management_mode,status) VALUES('probe-agent','project','Observer','192.0.2.9','axottle_managed','active');
 INSERT INTO agents(id,node_id,auth_token_hash,status,last_heartbeat_at,capabilities_json) VALUES('agent-1','probe-agent','testing','online',now(),'{"can_check_availability":true}')`)
	if e != nil {
		t.Fatal(e)
	}
	ctx := t.Context()
	w := Worker{DB: db, Wake: func(id string) {
		res, e := db.Exec(`UPDATE agent_tasks SET result_json='{"evidence":"zero"}',finished_at=now(),status='succeeded' WHERE node_id=$1 AND payload_json->>'axottle_expected_agent_id'='agent-1' AND kind='availability.check'`, id)
		if e != nil {
			t.Fatal(e)
		}
		count, _ := res.RowsAffected()
		if count != 1 {
			t.Fatal(count)
		}
	}}
	items, e := Inventory(ctx, db, "project")
	if e != nil {
		t.Fatal(e)
	}
	var n Node
	for _, it := range items {
		if it.ID == "probe-agent" {
			n = it
		}
	}
	q := Request{Socket: &Observation{"1.1.1.1:21537", "1.1.1.2"}}
	res, ok := w.run(ctx, n, q)
	if !ok || res.Evidence != "zero" {
		t.Fatal(res)
	}
	n.State.Project = "another"
	if _, ok = w.run(ctx, n, q); ok {
		t.Fatal("cross project task")
	}
}
