package nativeengine

import (
	"database/sql"
	"io"
	"net/http/httptest"
	"testing"
)

func securityTestActor(*sql.Tx) (string, bool) { return "alice", true }

func TestSecurityManualAccessPostgres(t *testing.T) {
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "check", `{"project":"p","revision":"test","node_id":"n"}`},
		{"PATCH", "schedule", `{"project":"p","revision":"test","minutes":0}`},
	} {
		for name, revoke := range map[string]string{
			"operator":   `UPDATE admins SET permissions='["nodes.view","security.view"]'`,
			"membership": `DELETE FROM admin_projects WHERE admin_id='operator'`,
			"session":    `DELETE FROM sessions WHERE id='s'`,
		} {
			t.Run(tc.path+"/"+name, func(t *testing.T) {
				f := securityRecoveryFixture(t)
				f.exec(`UPDATE admins SET permissions='["security.manage","nodes.view","nodes.operate"]'; DELETE FROM agent_tasks`)
				var uploaded bool
				body := modeTestUpload(func(buf []byte) (int, error) {
					uploaded = true
					f.exec(revoke)
					return copy(buf, tc.body), io.EOF
				})
				r := httptest.NewRequest(tc.method, "/api/v1/security/"+tc.path, body)
				r.Header.Set(nativeSessionHeader, "mode-session")
				r.Header.Set("X-Axottle-Project", "p")
				w := httptest.NewRecorder()
				if !f.Handle(w, r) || !uploaded || w.Code != 403 {
					t.Fatalf("uploaded=%v code=%d %s", uploaded, w.Code, w.Body.String())
				}
				f.check("SELECT count(*)=0 FROM agent_tasks")
				f.check("SELECT count(*)=0 FROM audit_log WHERE action IN ('security.schedule.updated','security.check.requested')")
				f.check("SELECT value_json->>'revision'='test' FROM system_settings WHERE key='security.monitor.v1.p'")
			})
		}
	}
}

func TestSecurityManualRecoverySourcePostgres(t *testing.T) {
	for _, retry := range []bool{false, true} {
		f := repairFixture(t)
		repairAPI(f, "fail2ban", currentRepair(f, "off").Revision, 200)
		f.exec("UPDATE agent_tasks SET created_at=now()-interval '2 minutes'")
		result, err := securityChange(t.Context(), f.db, f.agents, securityRequest{Project: "p", Node: "n", Revision: "test"}, func(*sql.Tx) (string, bool) { return "axottle-security", true })
		if err != nil || result.Queued != 1 {
			t.Fatal(result, err)
		}
		f.check("SELECT count(*)=1 FROM agent_tasks WHERE status='pending' AND payload_json->>'reason'='panel_security_manual'")
		if retry {
			f.exec("UPDATE agent_tasks SET status='failed',finished_at=now()-interval '2 minutes',updated_at=now()-interval '2 minutes' WHERE status='pending'")
			runConcurrentSecurityCycles(t, f)
			expectRetry(t, f, "queued")
			f.check("SELECT count(*)=1 FROM agent_tasks WHERE status='pending' AND payload_json->>'reason'='panel_security_manual_retry'")
		}
		f.exec(`UPDATE agent_tasks SET status='succeeded', updated_at=now(), finished_at=now(),
 result_json='{"ids":{"fail2ban_unit":"failed","fail2ban_active":false,"fail2ban_present":true,"crowdsec_active":false}}' WHERE status='pending'`)
		runConcurrentSecurityCycles(t, f)
		if currentRepair(f, "armed").Unit != "failed" {
			t.Fatal("missing failed reading")
		}
		f.check("SELECT count(*)=0 FROM agent_tasks WHERE kind='security.recover'")
	}
}
