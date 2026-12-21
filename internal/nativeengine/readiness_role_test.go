package nativeengine

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-sdk/networkstatus"
)

func TestReadinessRoleWaitPostgres(t *testing.T) {
	const change = `{"project":"p","node_id":"n","role":"exit","previous":"entry","action":"role"}`
	const lock = "SELECT id FROM nodes WHERE id='n' FOR UPDATE"
	for _, tc := range []struct {
		name, mutation string
		status         int
	}{
		{"revoked", `UPDATE admins SET permissions='["nodes.view","security.manage","nodes.operate"]'`, 403},
		{"removed", "DELETE FROM admin_projects", 403},
		{"moved", "UPDATE nodes SET project_id='q' WHERE id='n'", 409},
		{"agentless", "UPDATE nodes SET management_mode='agentless' WHERE id='n'", 409},
		{"newer", `UPDATE system_settings SET value_json='{"role":"transit"}' WHERE key='node.role.v1.n'`, 409},
		{"deleted", "DELETE FROM system_settings WHERE key='node.role.v1.n'", 409},
		{"audit unavailable", "ALTER TABLE audit_log ADD CONSTRAINT unavailable CHECK (action<>'node.role')", 503},
		{"renamed", "UPDATE admins SET username='updated'; UPDATE nodes SET name='Amsterdam' WHERE id='n'", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := readinessFixture(t)
			w := afterPanelWait(f, lock, tc.mutation, "security/readiness", change)
			if w.Code != tc.status {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
			if tc.status == 200 {
				f.check("SELECT value_json->>'role'='exit' FROM system_settings WHERE key='node.role.v1.n'")
				f.check("SELECT count(*)=1 AND bool_and(actor_id='updated' AND resource_id='n' AND resource_name='Amsterdam' AND summary='exit' AND metadata_json->>'previous'='entry') FROM audit_log WHERE action='node.role'")
			} else {
				f.check("SELECT NOT EXISTS(SELECT FROM system_settings WHERE key='node.role.v1.n' AND value_json->>'role'='exit')")
				f.check("SELECT NOT EXISTS(SELECT FROM audit_log WHERE action='node.role')")
			}
		})
	}
}

func TestReadinessAfterWaitPostgres(t *testing.T) {
	f := readinessFixture(t)
	const lock = "LOCK TABLE axottle_path_history IN ACCESS EXCLUSIVE MODE"
	w := afterPanelWait(f, lock, `UPDATE admins SET permissions='["nodes.view","security.view"]'`, "security/readiness", "")
	var r struct {
		Check *bool `json:"can_check"`
		Edit  *bool
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil || r.Check == nil || *r.Check || r.Edit == nil || *r.Edit {
		t.Fatal(w.Code, w.Body.String())
	}
	w = afterPanelWait(f, lock, "DELETE FROM sessions", "security/readiness", "")
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}

func TestSecurityEgressMeasurement(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	payload := []byte(`{"node_id":"n","version":1,"hash":"aa83864a11581a443b6fcfd1cbe64e511f960454fc16d9a93c344f954c173c6f","rules":[{"id":"smtp","enabled":true,"ports":[25,465,587,2525],"protocol":"tcp","action":"reject"}]}`)
	ref, ok := networkstatus.GuardReference("n", payload)
	if !ok {
		t.Fatal("reference")
	}
	n := securityNode{ID: "n", Online: true, agent: "a", firewall: true, payload: payload, guard: securityTaskInfo{
		status: sql.NullString{String: "succeeded", Valid: true}, agent: sql.NullString{String: "a", Valid: true},
		created: sql.NullTime{Time: now.Add(-3 * time.Minute), Valid: true}, finished: sql.NullTime{Time: now, Valid: true}}}
	sample := now.Add(-2 * time.Minute)
	report := networkstatus.GuardReport{Backend: "nft", Status: "applied", DesiredHash: ref.Hash, AppliedHash: ref.Hash, AppliedRules: ref.Rules, CheckedAt: sample}
	check := func(at time.Time, state string, measured bool) {
		t.Helper()
		var err error
		n.guard.result, err = json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		n.evaluate(at, 10*time.Minute)
		if n.Egress != state || (n.EgressMeasuredAt != nil) != measured || (measured && !n.EgressMeasuredAt.Equal(sample)) || n.EgressAt == nil || !n.EgressAt.Equal(now) {
			t.Fatal(n.Egress, n.EgressMeasuredAt, n.EgressAt)
		}
	}
	check(now, "applied", true)
	check(now.Add(9*time.Minute), "stale", true)
	check(now.Add(11*time.Minute), "stale", true)
	report.Status = "drift"
	check(now, "drift", true)
	report.CheckedAt = now.Add(2 * time.Minute)
	check(now, "stale", false)
	report.CheckedAt = sample
	report.DesiredHash = "other"
	check(now, "invalid", false)
}

func TestSecurityOverviewAfterWaitPostgres(t *testing.T) {
	f := readinessFixture(t)
	const lock = "LOCK TABLE agent_tasks IN ACCESS EXCLUSIVE MODE"
	w := afterPanelWait(f, lock, `UPDATE admins SET permissions='["abuse.view"]'`, "security/overview", "")
	var r map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil || r["can_view"] != false || r["abuse"] != true || r["can_check"] != false || r["nodes"] != nil || r["schedule"] != nil || r["can_authorize_recovery"] != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	f.exec(`UPDATE admins SET permissions='["nodes.view","security.manage","nodes.edit","nodes.operate"]'`)
	w = afterPanelWait(f, lock, "DELETE FROM admin_projects", "security/overview", "")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}
