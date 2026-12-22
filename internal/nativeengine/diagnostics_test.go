package nativeengine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2-sdk/selfsteal"
)

func TestPageIdentity(t *testing.T) {
	for _, slug := range []string{"inkdown", "jsonsmith", "huelab", "textbench"} {
		index := selfsteal.Files(slug)["index.html"]
		want := siteIdentity([]byte(index))
		compressed := strings.ReplaceAll(index, ">\n<", ">   <!-- whitespace -->  <")
		if want == "" || pageResult(want, []byte(compressed), nil).Status != "ok" {
			t.Fatal(slug)
		}
		for _, bad := range []string{"CDN origin is ready", strings.Replace(index, "<title>", "<title>old ", 1), strings.Replace(index, "<script>", "<template>", 1)} {
			if pageResult(want, []byte(bad), nil).Status != "mismatch" {
				t.Fatal(slug, "incorrect page accepted")
			}
		}
	}
	if pageResult("x", nil, fmt.Errorf("missing: %w", flowconfig.ErrCDNCNAME)).Status != "pending" {
		t.Fatal("CNAME")
	}
}
func TestCDNSiteReasonsAndTaskProjection(t *testing.T) {
	for code, err := range map[string]error{"site.template": errors.New("шаблон /private/a"), "site.verify": errors.New("https /private/a"), "site.timeout": context.DeadlineExceeded, "site.agent": errors.New("/private/a")} {
		e := siteWaitFailure("tk_1", err)
		raw, _ := json.Marshal(e)
		if e.Code != code || e.Action == "" || e.Task != "tk_1" || strings.Contains(e.Message+string(raw), "/private") {
			t.Fatal(e)
		}
	}
	item := taskSummary(map[string]any{"kind": "decoy.install", "id": "tk_1", "status": "failed", "error_message": "параметры CDN или файлы шаблона не подтверждены /private", "result": "private", "payload": "private"})
	raw, _ := json.Marshal(item)
	if item["code"] != "site.template" || strings.Contains(string(raw), "private") {
		t.Fatal(item)
	}
}
func TestIncompleteEvidence(t *testing.T) {
	raw := []byte(`{"source":"axottle_xray","active_revision":"v","paths_known":false,"expected_paths":5,"entry_checks":[{"name":"entry","status":"ok","latency_ms":123},{"name":"template","status":"unknown","code":"template_timeout"}]}`)
	c := tunnelEvidence(raw, "v", sql.NullTime{Valid: true, Time: time.Now()}, sql.NullTime{}, false)
	if c["code"] != "tunnel_incomplete" || c["expected_paths"] != 5 || c["checked_paths"] != 1 || c["failed"] != 0 || c["freshness"] != "partial" {
		t.Fatal(c)
	}
}
func TestRolloutAdmissionPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	api := NewAPIPlane(db, NewAgentPlane(db, nil))
	exec(`UPDATE agents SET agent_version='looksmm-123456789abc' WHERE id='a'`)
	for _, test := range []struct{ q, want string }{
		{"", ""},
		{"UPDATE agents SET last_heartbeat_at=now()-interval '4 minutes'", "stale"},
		{"UPDATE agents SET status='offline'", "offline"},
		{"UPDATE agents SET status='online',agent_version='old',last_heartbeat_at=now()", "unsupported"},
		{"UPDATE agents SET agent_version='looksmm-123456789abd'", "already_current"},
	} {
		if test.q != "" {
			exec(test.q)
		}
		for _, ids := range [][]string{nil, {"n", "wrong"}} {
			m, e := api.rolloutCandidates(t.Context(), "p", ids, "looksmm-123456789abd")
			if e != nil || len(m) != 1 || m["n"].Reason != test.want {
				t.Fatal(test.want, m, e)
			}
		}
		m, e := api.rolloutCandidates(t.Context(), "other", nil, "looksmm-123456789abd")
		if e != nil || len(m) > 0 {
			t.Fatal("cross-project candidate", m, e)
		}
	}
}

type rolloutFixture struct{ orders int }

func (*rolloutFixture) RolloutStatus(project, node, agent, prefix string) (string, bool, bool) {
	return "", true, true
}

func (*rolloutFixture) Release() (string, string)                               { return "looksmm-123456789abc", "flow-000" }
func (*rolloutFixture) CheckRollout(project, node, agent, prefix string) string { return "" }
func (f *rolloutFixture) RegisterRollout(project, node, agent, prefix string) (string, error) {
	f.orders++
	return "order", nil
}

func TestTaskAndRolloutScopePostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("admins admin_projects admin_totp sessions agent_update_rollouts agent_update_rollout_nodes") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(fmt.Sprintf(`INSERT INTO admins(id,username,permissions)VALUES('admin','admin','["nodes.view","nodes.operate"]');
    INSERT INTO sessions(id,admin_id,token_hash,expires_at)VALUES('s','admin','%x',now()+interval '1 hour');
    INSERT INTO admin_projects(admin_id,project_id)VALUES('admin','p');
    UPDATE agents SET agent_version='looksmm-aaaaaaaaaaaa';
    INSERT INTO agent_tasks(id,node_id,agent_id,kind,status,created_by,created_at,error_message,payload_json,result_json)
    SELECT 'tk_'||i,'n','a','decoy.install','failed','admin',now()-make_interval(secs=>i),'HTTPS timeout secret','{"secret":true}','{"secret":true}' FROM generate_series(1,52)i;`, sha256.Sum256([]byte("setup-test"))))
	api := NewAPIPlane(db, NewAgentPlane(db, nil))
	scheduler := &rolloutFixture{}
	api.RolloutPolicy = scheduler
	fetch := func(project, method, path, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
		r.Header.Set(nativeSessionHeader, "setup-test")
		r.Header.Set("X-Axottle-Project", project)
		w := httptest.NewRecorder()
		if !api.Handle(w, r) || w.Code != want {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	list := fetch("p", "GET", "nodes/n/agent/tasks?view=summary&status=failed", "", 200)
	if strings.Contains(list, "secret") || strings.Contains(list, "tk_52") || strings.Count(list, "tk_") != 50 {
		t.Fatal("summary projection or page size")
	}
	exact := fetch("p", "GET", "nodes/n/agent/tasks/tk_52?view=summary", "", 200)
	if strings.Contains(exact, "secret") || !strings.Contains(exact, "Истекло") || !strings.Contains(exact, "tk_52") {
		t.Fatal(exact)
	}
	fetch("other", "GET", "nodes/n/agent/tasks/tk_52?view=summary", "", 403)
	preview := fetch("p", "GET", "agent/update-rollouts?candidates=1", "", 200)
	if !strings.Contains(preview, `"eligible":true`) || !strings.Contains(preview, `"staged":true`) || !strings.Contains(preview, `"auto_update":true`) || strings.Contains(preview, "prefix") {
		t.Fatal(preview)
	}
	exec(`UPDATE agents SET last_heartbeat_at=now()-interval '10 minutes'`)
	err := fetch("p", "POST", "agent/update-rollouts", `{"node_ids":["n"]}`, 409)
	if scheduler.orders != 0 || !strings.Contains(err, "Node") || !strings.Contains(err, "rollout.ineligible") {
		t.Fatal(scheduler.orders, err)
	}
	exec(`UPDATE agents SET last_heartbeat_at=now()`)
	fetch("p", "POST", "agent/update-rollouts", `{"node_ids":["n"], "target_version":"looksmm-123456789abc"}`, 201)
	if scheduler.orders != 1 {
		t.Fatal("expected one manual order")
	}
	for _, c := range []struct {
		project, key string
		delivered    bool
	}{{"other", "order", false}, {"p", "unselected", false}, {"p", "order", true}} {
		attempt, e := api.PollRollout(t.Context(), c.project, c.key, "checking")
		if e != nil || (attempt != "") != c.delivered {
			t.Fatal(c, attempt, e)
		}
	}
	exec(`UPDATE agents SET agent_version='looksmm-123456789abc'`)
	attempt, e := api.PollRollout(t.Context(), "p", "order", "updated")
	if e != nil || attempt != "" {
		t.Fatal("completed order issued twice", attempt, e)
	}
}

func TestRecentProbesWithLegacyRowsPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	exec(`CREATE TABLE synthetic_probes (LIKE public.synthetic_probes INCLUDING ALL);
 INSERT INTO synthetic_probes(id, connection_unit_id,probe_level, probe_type,status,checked_at,details_json)
 VALUES (1,'f','route','xray','unknown',now()-interval '1 hour','{}'),
 (2,'f','route','xray','failed',now(),'{"source":"axottle_xray","site_http":200,"check_kind":"ws","timing":{"phase":"tls","entry_family":"ipv6","connect_ms":0,"private":"secret"},"private":"should not appear"}')`)
	api := NewAPIPlane(db, NewAgentPlane(db, nil))
	list, err := api.loadRecentProbes(t.Context(), "f", 40)
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	raw, err := json.Marshal(list)
	if err != nil || !strings.Contains(string(raw), `"details":null`) || strings.Contains(string(raw), "private") || !strings.Contains(string(raw), `"site_http":200`) || !strings.Contains(string(raw), `"connect_ms":0`) || !strings.Contains(string(raw), `"entry_family":"ipv6"`) {
		t.Fatal(string(raw), err)
	}
}
