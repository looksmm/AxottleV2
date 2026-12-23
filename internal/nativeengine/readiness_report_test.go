package nativeengine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
)

type readinessRow struct {
	Node       struct{ ID string }
	Settings   readinessData
	Bad, Total int64
	History    *bool
	Region     struct {
		State    string
		Codes    map[string]string
		Mismatch bool
	}
}

func readinessFixture(t *testing.T) agentModeFixture {
	t.Helper()
	f := newAgentModeFixture(t)
	for _, table := range []string{"node_ips", "node_config_contributions", "connection_bundles", "external_probe_providers", "projects"} {
		f.exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	f.exec(tcprelaystore.Schema)
	f.exec(`UPDATE admins SET permissions='["nodes.view","security.manage","nodes.edit","nodes.operate"]';
 INSERT INTO projects(id,name) VALUES ('p','Active');
 CREATE TABLE axottle_path_history(project_id text NOT NULL,node_id text NOT NULL,source text NOT NULL,ts bigint NOT NULL,reading jsonb NOT NULL,PRIMARY KEY(project_id,node_id,ts,source));
 INSERT INTO nodes(id,project_id,name,ip,status,management_mode) VALUES
 ('peer','p','Peer','192.0.2.3','active','axottle_managed'),
 ('bridge','p','Bridge','192.0.2.4','active','axottle_managed'),
 ('static','p','Static','192.0.2.5','active','agentless'),
 ('old','p','Retired','192.0.2.6','removed','axottle_managed'),
 ('bot','p','Bot','192.0.2.7','active','axottle_managed');
 UPDATE nodes SET node_type='bot_runner' WHERE id='bot';
 UPDATE nodes SET node_type='relay' WHERE id='bridge';
 UPDATE nodes SET country_code='NL' WHERE id='n';
 INSERT INTO agents(id,node_id,auth_token_hash,status,last_heartbeat_at)
 VALUES ('a2','peer','fake','online',now());
 INSERT INTO system_settings(key,value_json) VALUES ('node.role.v1.n','{"role":"entry"}');`)
	if err := f.ensureRegionTable(t.Context()); err != nil {
		t.Fatal(err)
	}
	return f
}

func readReadinessPanel(t *testing.T, f agentModeFixture, check, edit, iw bool) map[string]readinessRow {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/security/readiness", nil)
	req.Header.Set(nativeSessionHeader, "mode-session")
	req.Header.Set("X-Axottle-Project", "p")
	w := httptest.NewRecorder()
	start := time.Now().Unix()
	if !f.Handle(w, req) || w.Code != http.StatusOK {
		t.Fatalf("readiness returned %d: %s", w.Code, w.Body.String())
	}
	var report struct {
		Project string
		Now     int64
		Edit    *bool
		Check   *bool `json:"can_check"`
		IW      *bool `json:"iw_available"`
		Nodes   []readinessRow
	}
	if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Project != "p" || report.Now < start || report.Now > time.Now().Unix() || report.Check == nil || *report.Check != check ||
		report.Edit == nil || *report.Edit != edit || report.IW == nil || *report.IW != iw || len(report.Nodes) != 3 {
		t.Fatalf("unexpected readiness metadata or inventory: %s", w.Body.String())
	}
	out := map[string]readinessRow{}
	for _, n := range report.Nodes {
		if n.History == nil {
			t.Fatalf("missing history status for %q", n.Node.ID)
		}
		out[n.Node.ID] = n
	}
	for _, id := range []string{"n", "peer", "bridge"} {
		if _, ok := out[id]; !ok {
			t.Fatalf("node %q missing from inventory", id)
		}
	}
	return out
}

func TestReadinessReportRollingDay(t *testing.T) {
	f := readinessFixture(t)
	// All failures are beyond the detail endpoint's 400 newest rows.
	f.exec(`INSERT INTO axottle_path_history
 SELECT 'p','n','peer',stamp,jsonb_build_object('at',stamp,'ok',CASE WHEN i>400 THEN 0 ELSE 1 END,'total',1)
 FROM (SELECT i,extract(epoch FROM now())::bigint-i*172 AS stamp FROM generate_series(1,500)i) stamps;
 WITH samples(pid,node,src,age,rev) AS (VALUES
 ('p','n','peer',90000,''),('p','n','peer',-3600,''),('q','n','peer',15,''),
 ('p','n','n',15,''),('p','n','xray',15,''),('p','n','other',15,''),
 ('p','n','old',15,''),('p','n','bot',15,''),('p','n','static',15,''),('p','static','peer',16,''),
 ('p','bridge','peer',20,'legacy'),('p','bridge','peer',30,'relay:1')),
 readings AS (SELECT *,extract(epoch FROM now())::bigint-age AS ts FROM samples)
 INSERT INTO axottle_path_history SELECT pid,node,src,ts,jsonb_build_object('at',ts,'ok',2,'total',3,'revision',rev) FROM readings;
 INSERT INTO node_egress_region_checks(project_id,node_id,agent_id,state,finished_at,rows_json) VALUES
 ('p','n','a','done',now(),'[{"mode":"direct","cloudflare":"DE"}]'),
 ('p','peer','old-agent','done',now(),'[{"mode":"direct","cloudflare":"DE"}]'),
 ('p','bridge','old-agent','done',now(),'[{"mode":"direct","cloudflare":"DE"}]');`)
	rows := readReadinessPanel(t, f, true, true, true)
	if n := rows["n"]; !*n.History || n.Total != 500 || n.Bad != 100 || n.Settings.Role != "entry" || n.Region.State != "done" ||
		n.Region.Codes["Cloudflare"] != "DE" || !n.Region.Mismatch {
		t.Fatalf("node: %+v", n)
	}
	if n := rows["peer"]; !*n.History || n.Total != 0 || n.Bad != 0 || n.Settings.Role != "universal" || n.Region.State != "idle" || n.Region.Codes != nil {
		t.Fatalf("peer: %+v", n)
	}
	if n := rows["bridge"]; !*n.History || n.Total != 3 || n.Bad != 1 || n.Region.State != "no_agent" || n.Region.Codes != nil {
		t.Fatalf("bridge: %+v", n)
	}
	f.exec(`UPDATE admins SET permissions='["nodes.view","security.manage","nodes.operate"]';
 UPDATE node_egress_region_checks SET rows_json='{}' WHERE node_id='n';`)
	if n := readReadinessPanel(t, f, true, false, true)["n"]; n.Region.State != "unavailable" || n.Region.Codes != nil {
		t.Fatalf("invalid region report: %+v", n)
	}
	f.exec(`UPDATE admins SET permissions='["nodes.view","security.view"]';
 UPDATE node_egress_region_checks SET project_id='q' WHERE node_id='n';
 UPDATE node_egress_region_checks SET agent_id='a2',state='pending',started_at=now()-interval '2 minutes',finished_at=NULL WHERE node_id='peer';
 ALTER TABLE external_probe_providers RENAME TO providers_unavailable;`)
	rows = readReadinessPanel(t, f, false, false, false)
	if rows["n"].Region.State != "idle" || rows["peer"].Region.State != "timeout" {
		t.Fatalf("wrong region scope: %+v", rows)
	}
}

func TestReadinessReportInvalidSamples(t *testing.T) {
	f := readinessFixture(t)
	f.exec(`WITH samples AS (SELECT extract(epoch FROM now())::bigint-5 AS ts)
 INSERT INTO axottle_path_history SELECT 'p',dst,src,ts,jsonb_build_object('at',ts,'ok',1,'total',2)
 FROM samples CROSS JOIN (VALUES ('n','peer'),('peer','n')) AS pair(dst,src);`)
	stamp := time.Now().Unix() - 60
	for _, tc := range []struct {
		name          string
		at, ok, total any
	}{
		{"different timestamp", stamp + 1, 1, 2},
		{"string timestamp", strconv.FormatInt(stamp, 10), 1, 2},
		{"missing timestamp", nil, 1, 2},
		{"missing counter", stamp, nil, 2},
		{"quoted counter", stamp, 1, "2"},
		{"negative count", stamp, -1, 2},
		{"too many successes", stamp, 3, 2},
		{"fractional count", stamp, 1, 2.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reading := map[string]any{"total": tc.total}
			if tc.at != nil {
				reading["at"] = tc.at
			}
			if tc.ok != nil {
				reading["ok"] = tc.ok
			}
			raw, err := json.Marshal(reading)
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.db.Exec(`INSERT INTO axottle_path_history VALUES ('p','n','peer',$1,$2)
 ON CONFLICT(project_id,node_id,ts,source) DO UPDATE SET reading=excluded.reading`, stamp, raw)
			if err != nil {
				t.Fatal(err)
			}
			rows := readReadinessPanel(t, f, true, true, true)
			if n := rows["n"]; *n.History || n.Bad != 0 || n.Total != 0 {
				t.Errorf("invalid history was accepted: %+v", n)
			}
			if n := rows["peer"]; !*n.History || n.Bad != 1 || n.Total != 2 {
				t.Errorf("peer history lost: %+v", n)
			}
		})
	}
}

// Benchmark the history aggregation alone on a disposable migrated database.
// A truncated 400-event page would lose every failure in this fixture.
func BenchmarkReadinessHistory(b *testing.B) {
	db, exec := abuseTestDB(b)
	exec(`CREATE TABLE axottle_path_history(project_id text NOT NULL,node_id text NOT NULL,source text NOT NULL,ts bigint NOT NULL,reading jsonb NOT NULL,PRIMARY KEY(project_id,node_id,ts,source));
 CREATE INDEX axottle_path_age ON axottle_path_history(ts);
 INSERT INTO nodes(id,project_id,name,ip,status,management_mode)
 SELECT 'n'||i,'p','Entry'||i,'192.0.2.'||(i+1),'active','axottle_managed' FROM generate_series(1,99)i;
 INSERT INTO axottle_path_history
 SELECT 'p',n.id,CASE WHEN n.id='n' THEN 'n1' ELSE 'n' END,stamp,
 jsonb_build_object('at',stamp,'ok',CASE WHEN i>400 THEN 0 ELSE 1 END,'total',1)
 FROM nodes n CROSS JOIN (SELECT i,extract(epoch FROM now())::bigint-i*100 AS stamp FROM generate_series(1,500)i) stamps;
 ANALYZE axottle_path_history; ANALYZE nodes;`)
	ids := []string{"n"}
	for i := 1; i < 100; i++ {
		ids = append(ids, "n"+strconv.Itoa(i))
	}
	now := time.Now()
	b.ReportAllocs()
	for b.Loop() {
		results, err := readinessHistory(b.Context(), db, "p", ids, now)
		if err != nil || len(results) != 100 || results["n"].bad != 100 || results["n"].total != 500 {
			b.Fatal(err, len(results), results["n"])
		}
	}
}
