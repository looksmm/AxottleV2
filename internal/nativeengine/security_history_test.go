package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

const historyReview = `{
	"ssh":{"password_auth":"yes","permit_root_login":"no"},
	"ids":{"fail2ban_active":true,"crowdsec_active":false},
	"smtp_lockdown":{"port_25_listen":false},
	"amplification":{"dns_listening":false,"echo_udp":false,"chargen_udp":false},
	"firewall":{"ufw_status":"active"},"details":"private-marker"
}`

func TestSecurityLastReport(t *testing.T) {
	now := time.Now().UTC()
	task := func(status, result string, age time.Duration) securityTaskInfo {
		return securityTaskInfo{
			status:   sql.NullString{String: status, Valid: true},
			agent:    sql.NullString{String: "a", Valid: true},
			created:  sql.NullTime{Time: now.Add(-age - time.Minute), Valid: true},
			finished: sql.NullTime{Time: now.Add(-age), Valid: status == "succeeded" || status == "failed"},
			result:   []byte(result),
		}
	}
	old := task("succeeded", historyReview, 2*time.Hour)
	clean := task("succeeded", strings.Replace(historyReview, `"yes"`, `"no"`, 1), 0)
	fresh := task("succeeded", historyReview, 0)
	pending := task("pending", "", 0)
	failed := task("failed", historyReview, 0)
	invalid := task("succeeded", `{"ssh":false}`, time.Minute)
	foreign := old
	foreign.agent.String = "other"
	var none securityTaskInfo
	type history []securityTaskInfo
	for _, tc := range []struct {
		name, status string
		current      securityTaskInfo
		previous     history
		want         time.Time
	}{
		{"pending", "pending", pending, history{invalid, old}, old.finished.Time},
		{"timeout", "timeout", task("running", "", 5*time.Minute), history{old}, old.finished.Time},
		{"failed", "failed", failed, history{invalid, old}, old.finished.Time},
		{"invalid report", "invalid", invalid, history{old}, old.finished.Time},
		{"future", "invalid", task("succeeded", historyReview, -time.Hour), history{old}, old.finished.Time},
		{"stale", "stale", old, nil, old.finished.Time},
		{"offline", "offline", fresh, history{old}, fresh.finished.Time},
		{"offline after failure", "offline", failed, history{old}, old.finished.Time},
		{"ok", "ok", clean, history{old}, time.Time{}},
		{"review", "review", fresh, history{old}, time.Time{}},
		{"clean before disconnect", "offline", clean, history{old}, time.Time{}},
		{"clean before failure", "failed", failed, history{clean, invalid, old}, time.Time{}},
		{"foreign agent", "pending", pending, history{foreign}, time.Time{}},
		{"null report", "pending", pending, history{task("succeeded", "null", time.Minute)}, time.Time{}},
		{"malformed report", "pending", pending, history{task("succeeded", "[]", time.Minute)}, time.Time{}},
		{"unfinished report", "pending", pending, history{task("running", historyReview, time.Minute)}, time.Time{}},
		{"no success", "failed", failed, nil, time.Time{}},
		{"missing", "missing", none, nil, time.Time{}},
		{"unsupported", "unsupported", pending, history{old}, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := securityNode{agent: "a", checkID: "current", Online: tc.status != "offline", capable: tc.status != "unsupported", check: tc.current}
			n.evaluate(now, time.Hour)
			if n.needsHistory() {
				for _, candidate := range append(history{tc.current}, tc.previous...) {
					if report, valid := n.lastReport(candidate, now, time.Hour); valid {
						n.LastReport = report
						break
					}
				}
			}
			if n.Check != tc.status {
				t.Fatalf("check_status = %q, want %q", n.Check, tc.status)
			}
			raw, err := json.Marshal(n)
			if err != nil || strings.Contains(string(raw), "private-marker") {
				t.Fatal(err, string(raw))
			}
			var card map[string]json.RawMessage
			if err := json.Unmarshal(raw, &card); err != nil {
				t.Fatal(err)
			}
			if tc.want.IsZero() {
				if card["last_report"] != nil {
					t.Fatalf("unexpected history: %s", raw)
				}
				return
			}
			var report map[string]json.RawMessage
			var checked time.Time
			if json.Unmarshal(card["last_report"], &report) != nil || len(report) != 2 ||
				json.Unmarshal(report["checked_at"], &checked) != nil || !checked.Equal(tc.want) ||
				string(report["issues"]) != `["password"]` {
				t.Fatalf("wrong last_report: %s", raw)
			}
			if string(card["issues"]) != "[]" || n.SSHPassword != "" || n.SSHRoot != "" || n.UFW != "" || n.Fail2ban != nil || n.CrowdSec != nil {
				t.Fatalf("history changed current fields: %s", raw)
			}
		})
	}
}

// Stop at the database boundary to check the batch without PostgreSQL.
type securityHistoryProbe struct {
	securityReader
	ids []string
}

func (p *securityHistoryProbe) QueryContext(_ context.Context, _ string, args ...any) (*sql.Rows, error) {
	p.ids = slices.Clone(args[1].([]string))
	return nil, sql.ErrNoRows
}

func TestSecurityLastReportBatch(t *testing.T) {
	probe := &securityHistoryProbe{}
	nodes := []*securityNode{
		{agent: "a", checkID: "fresh", Check: "ok"},
		{agent: "b", checkID: "issues", Check: "review"},
		{agent: "c", Check: "offline"},
		{agent: "d", checkID: "waiting", Check: "pending"},
		{agent: "e", checkID: "error", Check: "failed"},
	}
	if err := readSecurityHistory(t.Context(), probe, "p", nodes[:3], time.Now(), time.Hour); err != nil {
		t.Fatalf("unexpected history query for %v", probe.ids)
	}
	err := readSecurityHistory(t.Context(), probe, "p", nodes, time.Now(), time.Hour)
	if err != sql.ErrNoRows || !slices.Equal(probe.ids, []string{"waiting", "error"}) {
		t.Fatalf("history batch = %v, err = %v", probe.ids, err)
	}
}

func TestSecurityHistoryScopePostgres(t *testing.T) {
	f := securityRecoveryFixture(t)
	f.exec(`UPDATE agent_tasks SET created_at=now()-interval '1 minute';
 INSERT INTO agent_tasks(id,node_id,agent_id,kind,status,created_at,finished_at,result_json)
 VALUES('report','n','a','security.check','succeeded',now()-interval '20 minutes',now()-interval '19 minutes','` + historyReview + `');
 INSERT INTO agent_tasks(id,node_id,agent_id,kind,status,created_at,finished_at,result_json)
 SELECT 'bad'||i,'n','a','security.check','succeeded',now()-i*interval '1 minute',now()-i*interval '1 minute','{"ssh":false}' FROM generate_series(3,10)i`)
	get := func(path string) string {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/v1/security/"+path, nil)
		r.Header.Set(nativeSessionHeader, "mode-session")
		r.Header.Set("X-Axottle-Project", "p")
		w := httptest.NewRecorder()
		if !f.Handle(w, r) || w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	f.exec(`UPDATE admins SET permissions='["nodes.view","security.view"]'`)
	overview := get("overview")
	if !strings.Contains(overview, `"last_report"`) || !strings.Contains(overview, `"password"`) || strings.Contains(overview, "private-marker") {
		t.Fatalf("unexpected previous report: %s", overview)
	}
	for _, response := range []string{
		get("egress/status"),
		f.panel("GET", "/n/security-services/compliance", "", 200),
	} {
		if strings.Contains(response, "last_report") || strings.Contains(response, "private-marker") || strings.Contains(response, `"password"`) {
			t.Fatalf("unexpected history: %s", response)
		}
	}
	f.exec(`UPDATE admins SET permissions='["abuse.view"]'`)
	if got := get("overview"); strings.Contains(got, `"nodes"`) || strings.Contains(got, `"last_report"`) || strings.Contains(got, `"schedule"`) {
		t.Fatalf("abuse-only user received node details: %s", got)
	} else if !strings.Contains(got, `"can_manage_incidents":false`) {
		t.Fatal("read-only access was not explicit")
	}
	f.exec(`UPDATE admins SET permissions='["abuse.manage"]'`)
	if got := get("overview"); !strings.Contains(got, `"can_manage_incidents":true`) || strings.Contains(got, `"nodes"`) {
		t.Fatalf("unexpected incident management scope: %s", got)
	}
}

func TestSecurityLastReportPostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	read := func(status string) *securityNode {
		t.Helper()
		nodes, err := readSecurity(t.Context(), f.db, "p", "n", 30)
		if err != nil || len(nodes) != 1 || nodes[0].Check != status {
			t.Fatalf("want one %s node, got %+v, %v", status, nodes, err)
		}
		return nodes[0]
	}
	f.exec(`UPDATE agents SET status='online',last_heartbeat_at=now(),enrolled_at=now()-interval '3 hours',
		capabilities_json='{"can_security_check":true}' WHERE id='a';
		UPDATE agent_tasks SET status='canceled' WHERE id='expired';
		INSERT INTO agent_tasks(id,node_id,agent_id,kind,status,created_at,finished_at,result_json) VALUES
		('report','n','a','security.check','succeeded',now()-interval '2 hours',now()-interval '1 hour','` + historyReview + `'),
		('finished-first','n','a','security.check','succeeded',now()-interval '90 minutes',now()-interval '80 minutes','{}'),
		('foreign-node','other','a','security.check','succeeded',now()-interval '20 minutes',now()-interval '19 minutes','{}'),
		('foreign-agent','n','other','security.check','succeeded',now()-interval '15 minutes',now()-interval '14 minutes','{}'),
		('guard','n','a','egress_guard.status','succeeded',now()-interval '10 minutes',now()-interval '9 minutes','{}'),
		('invalid','n','a','security.check','succeeded',now()-interval '4 minutes',now()-interval '3 minutes','{"ssh":false}')`)
	for _, status := range []string{"invalid", "pending", "failed"} {
		switch status {
		case "pending":
			f.exec(`INSERT INTO agent_tasks(id,node_id,agent_id,kind,created_at)
				VALUES ('attempt','n','a','security.check',now()-interval '1 minute')`)
		case "failed":
			f.exec(`UPDATE agent_tasks SET status='failed',finished_at=now() WHERE id='attempt'`)
		}
		n := read(status)
		if n.LastReport == nil || !slices.Equal(n.LastReport.Issues, []string{"password"}) || len(n.Issues) != 0 {
			t.Fatalf("wrong %s report: %+v", status, n.LastReport)
		}
		f.check("SELECT finished_at=$1 FROM agent_tasks WHERE id='report'", n.LastReport.Checked)
	}
	f.exec(`INSERT INTO agent_tasks(id,node_id,agent_id,kind,status,finished_at,result_json)
		VALUES ('clean','n','a','security.check','succeeded',now(),'` + strings.Replace(historyReview, `"yes"`, `"no"`, 1) + `')`)
	if n := read("ok"); n.LastReport != nil || len(n.Issues) != 0 {
		t.Fatal("clean check retained old issues")
	}
	f.exec(`INSERT INTO agent_tasks(id,node_id,agent_id,kind) VALUES ('next','n','a','security.check')`)
	if read("pending").LastReport != nil {
		t.Fatal("pending check revived issues superseded by a clean report")
	}

	// Re-enrollment keeps the ID. Even a late completion belongs to the old enrollment.
	// The enrollment transaction writes its own heartbeat at the same time.
	f.exec(`UPDATE agents SET enrolled_at=now(),last_heartbeat_at=now() WHERE id='a';
		UPDATE agent_tasks SET status='succeeded',finished_at=now(),result_json='` + historyReview + `' WHERE id='next'`)
	if n := read("missing"); n.Checked != nil || n.LastReport != nil {
		t.Fatal("current check crossed enrollment boundary")
	}
	f.exec(`INSERT INTO agent_tasks(id,node_id,agent_id,kind) VALUES ('new','n','a','security.check')`)
	if read("pending").LastReport != nil {
		t.Fatal("history crossed enrollment boundary")
	}
}
