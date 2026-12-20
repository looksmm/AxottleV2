package nativeengine

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

func repairFixture(t *testing.T) agentModeFixture {
	t.Helper()
	f := securityRecoveryFixture(t)
	f.exec(`CREATE TABLE node_events (LIKE public.node_events INCLUDING ALL);
 UPDATE admins SET is_bootstrap_superuser=true,status='active',permissions='["nodes.view","nodes.operate","security.manage"]';
 UPDATE agents SET capabilities_json='{"can_security_check":true,"can_recover_security_service":true}';
 DELETE FROM agent_tasks;`)
	serviceReport(f, "baseline", "healthy")
	return f
}

func serviceReport(f agentModeFixture, id, state string) {
	f.exec(fmt.Sprintf(`INSERT INTO agent_tasks(id,node_id,agent_id,kind,created_by,payload_json,status,finished_at,result_json)
 VALUES('%s','n','a','security.check','axottle-security','{"reason":"panel_security"}','succeeded',now(),
 '{"ids":{"fail2ban_unit":"%s","fail2ban_active":%t,"fail2ban_present":true,"crowdsec_active":false}}')`, id, state, state == "healthy"))
}

func repairAPI(f agentModeFixture, service, rev string, want int) string {
	f.Helper()
	body := fmt.Sprintf(`{"project":"p","node_id":"n","revision":"%s","service":"%s","confirmed":true}`, rev, service)
	r := httptest.NewRequest("PATCH", "/api/v1/security/recovery", strings.NewReader(body))
	r.Header.Set(nativeSessionHeader, "mode-session")
	r.Header.Set("X-Axottle-Project", "p")
	w := httptest.NewRecorder()
	if !f.Handle(w, r) || w.Code != want {
		f.Fatalf("got %d %s, expected %d", w.Code, w.Body.String(), want)
	}
	return w.Body.String()
}

func currentRepair(f agentModeFixture, expected string) securityRepairView {
	f.Helper()
	rows, err := readSecurity(f.Context(), f.db, "p", "n", 60)
	if err != nil || len(rows) != 1 {
		f.Fatal(err)
	}
	r := *rows[0].Recovery
	if r.State != expected {
		f.Fatalf("want %s, got %+v, status %s, agent=%s, capability=%v", expected, r, rows[0].Check, rows[0].agent, rows[0].repairCapable)
	}
	return r
}

func pendingRepair(t *testing.T) agentModeFixture {
	t.Helper()
	f := repairFixture(t)
	repairAPI(f, "fail2ban", currentRepair(f, "off").Revision, 200)
	currentRepair(f, "armed")
	serviceReport(f, "failed", "failed")
	runConcurrentSecurityCycles(t, f)
	currentRepair(f, "queued")
	f.check("SELECT count(*)=1 FROM agent_tasks WHERE kind='security.recover' AND status='pending'")
	return f
}

func TestSecurityRepairAuthorizedPostgres(t *testing.T) {
	f := pendingRepair(t)
	lease, err := f.agents.leaseNextTask(t.Context(), AgentIdentity{NodeID: "n", ID: "a", Role: "node"}, "")
	if err != nil || lease == nil {
		t.Fatal("missing lease", err)
	}
	f.check(`SELECT count(*)=1 FROM agent_tasks WHERE kind='security.recover' AND status='leased'
 AND payload_json->>'service'='fail2ban' AND payload_json->>'axottle_expected_agent_id'='a' AND payload_json->>'confirmed'='true'`)
	f.exec("UPDATE agent_tasks SET status='succeeded', finished_at=now() WHERE kind='security.recover'")
	runConcurrentSecurityCycles(t, f)
	currentRepair(f, "verifying")
	f.check(`SELECT count(*)=1 FROM agent_tasks WHERE kind='security.check' AND status='pending' AND payload_json->>'reason'='panel_security_verify'`)
	f.exec("UPDATE agent_tasks SET status='succeeded',finished_at=now(),updated_at=now(),result_json=(SELECT result_json FROM agent_tasks WHERE id='baseline') WHERE status='pending'")
	runConcurrentSecurityCycles(t, f)
	currentRepair(f, "recovered")
	f.check("SELECT count(*)=1 FROM node_events WHERE kind='security.recovery'")
	serviceReport(f, "repeat", "failed")
	runConcurrentSecurityCycles(t, f)
	if currentRepair(f, "blocked").Reason != "cooldown" {
		t.Fatal("missing cooldown")
	}
	f.check("SELECT count(*)=1 FROM agent_tasks WHERE kind='security.recover'")
	f.check("SELECT count(*)=5 FROM audit_log WHERE action LIKE 'security.recovery.%'")
}

func TestSecurityRepairPermissionsPostgres(t *testing.T) {
	f := repairFixture(t)
	f.exec(`UPDATE admins SET is_bootstrap_superuser=false,permissions='["nodes.view","nodes.operate","security.manage"]'`)
	repairAPI(f, "fail2ban", "initial", 403)
	f.panel("POST", "/n/agent/tasks", `{"kind":"security.recover","payload":{}}`, 403)
	f.exec("UPDATE admins SET is_bootstrap_superuser=true")
	repairAPI(f, "sshd", "initial", 400)
	repairAPI(f, "crowdsec", currentRepair(f, "off").Revision, 409)
	f.exec(`UPDATE agents SET capabilities_json='{"can_security_check":true}'`)
	repairAPI(f, "fail2ban", currentRepair(f, "off").Revision, 409)
	f.exec(`UPDATE agents SET capabilities_json='{"can_security_check":true,"can_recover_security_service":true}'`)
	repairAPI(f, "fail2ban", currentRepair(f, "off").Revision, 200)
	repairAPI(f, "", "initial", 409)
	f.exec("UPDATE nodes SET management_mode='agentless'")
	repairAPI(f, "fail2ban", "initial", 404)
	runConcurrentSecurityCycles(t, f)
	f.check("SELECT count(*)=0 FROM agent_tasks WHERE kind='security.recover'")
}

func TestSecurityRepairLeaseBoundaryPostgres(t *testing.T) {
	for _, tc := range []struct{ name, change string }{
		{"rights removed", "UPDATE admins SET permissions='[]'"},
		{"diagnostics disabled", `UPDATE agents SET capabilities_json='{"can_recover_security_service":true}'`},
		{"owner revoked", "UPDATE admins SET is_bootstrap_superuser=false"},
		{"reenrolled", "UPDATE agents SET enrolled_at=now()"},
		{"moved", "UPDATE nodes SET project_id='q'"},
		{"bot", "UPDATE nodes SET node_type='bot_runner'"},
		{"expired", "UPDATE agent_tasks SET created_at=now()-interval '3 minutes' WHERE kind='security.recover'"},
		{"paused", `UPDATE system_settings SET value_json='{"minutes":0}' WHERE key='security.monitor.v1.p'`},
		{"different service", `UPDATE agent_tasks SET payload_json=jsonb_set(payload_json,'{service}','"crowdsec"') WHERE kind='security.recover'`},
		{"capability revoked", `UPDATE agents SET capabilities_json='{}'`},
		{"expired lease", `UPDATE agent_tasks SET status='leased',lease_expires_at=now()-interval '1 minute' WHERE kind='security.recover'`},
		{"disabled", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := pendingRepair(t)
			if tc.change == "" {
				repairAPI(f, "", currentRepair(f, "queued").Revision, 200)
				currentRepair(f, "off")
			} else {
				f.exec(tc.change)
			}
			lease, err := f.agents.leaseNextTask(t.Context(), AgentIdentity{NodeID: "n", ID: "a", Role: "node"}, "")
			if err != nil || lease != nil {
				t.Fatal(lease, err)
			}
			if tc.name == "bot" {
				f.check("SELECT count(*)=1 FROM agent_tasks WHERE kind='security.recover' AND status='failed' AND error_message LIKE '%Только боты%'")
			} else {
				f.check("SELECT count(*)=1 FROM agent_tasks WHERE kind='security.recover' AND status='canceled'")
			}
		})
	}
}

func TestSecurityRepairNoChangePostgres(t *testing.T) {
	for _, state := range []string{"unknown", "forbidden", "stopped", "disabled", "absent", "healthy", ""} {
		t.Run(state, func(t *testing.T) {
			f := repairFixture(t)
			repairAPI(f, "fail2ban", currentRepair(f, "off").Revision, 200)
			serviceReport(f, "latest", state)
			runConcurrentSecurityCycles(t, f)
			switch state {
			case "absent", "disabled", "stopped", "forbidden":
				if currentRepair(f, "blocked").Reason != state {
					t.Fatal("wrong reason")
				}
			default:
				currentRepair(f, "armed")
			}
			f.check("SELECT count(*)=0 FROM agent_tasks WHERE kind='security.recover'")
		})
	}
}

func TestSecurityRepairScheduledEvidencePostgres(t *testing.T) {
	for _, source := range []string{"manual", "previous_schedule", "scheduled_retry"} {
		t.Run(source, func(t *testing.T) {
			f := repairFixture(t)
			repairAPI(f, "fail2ban", currentRepair(f, "off").Revision, 200)
			serviceReport(f, "latest", "failed")
			switch source {
			case "manual":
				f.exec("UPDATE agent_tasks SET created_by='operator' WHERE id='latest'")
			case "previous_schedule":
				f.exec("UPDATE system_settings SET updated_at=clock_timestamp() WHERE key='security.monitor.v1.p'")
			case "scheduled_retry":
				f.exec(`UPDATE agent_tasks SET payload_json='{"reason":"panel_security_retry"}' WHERE id='latest'`)
			}
			runConcurrentSecurityCycles(t, f)
			if source == "scheduled_retry" {
				currentRepair(f, "queued")
				f.check("SELECT count(*)=1 FROM agent_tasks WHERE kind='security.recover'")
				return
			}
			currentRepair(f, "armed")
			f.check("SELECT count(*)=0 FROM agent_tasks WHERE kind='security.recover'")
		})
	}
}

func TestSecurityRepairSchedulePausePostgres(t *testing.T) {
	for _, dispatched := range []bool{false, true} {
		t.Run(fmt.Sprint(dispatched), func(t *testing.T) {
			f := pendingRepair(t)
			if dispatched {
				task, err := f.agents.leaseNextTask(t.Context(), AgentIdentity{NodeID: "n", ID: "a", Role: "node"}, "")
				if err != nil || task == nil {
					t.Fatal(task, err)
				}
				repairAPI(f, "", currentRepair(f, "queued").Revision, 409)
			}
			zero := 0
			_, err := securityChange(t.Context(), f.db, f.agents, securityRequest{Project: "p", Revision: "test", Minutes: &zero}, "alice", false)
			if err != nil {
				t.Fatal(err)
			}
			if dispatched {
				f.exec("UPDATE agent_tasks SET status='succeeded', finished_at=now() WHERE kind='security.recover'")
				runConcurrentSecurityCycles(t, f)
				repairAPI(f, "", currentRepair(f, "verifying").Revision, 409)
				f.exec("UPDATE agent_tasks SET status='succeeded',finished_at=now(),updated_at=now(),result_json=(SELECT result_json FROM agent_tasks WHERE id='baseline') WHERE status='pending'")
				runConcurrentSecurityCycles(t, f)
				currentRepair(f, "recovered")
			} else {
				f.check("SELECT count(*)=1 FROM agent_tasks WHERE kind='security.recover' AND status='canceled'")
				runConcurrentSecurityCycles(t, f)
				currentRepair(f, "blocked")
			}
			f.check("SELECT count(*)=0 FROM agent_tasks WHERE status='pending'")
			f.check("SELECT count(*)=1 FROM agent_tasks WHERE kind='security.recover'")
		})
	}
}

func TestSecurityRepairFailurePostgres(t *testing.T) {
	for _, fail := range []string{"deadline", "action", "verification"} {
		t.Run(fail, func(t *testing.T) {
			f := pendingRepair(t)
			switch fail {
			case "deadline":
				f.exec(`UPDATE system_settings SET value_json=jsonb_set(value_json,'{last_attempt}',to_jsonb(now()-interval '4 minutes')) WHERE key='security.recover.v1.n'`)
			case "action":
				f.exec("UPDATE agent_tasks SET status='failed',finished_at=now() WHERE kind='security.recover'")
			case "verification":
				f.exec("UPDATE agent_tasks SET status='succeeded',finished_at=now() WHERE kind='security.recover'")
			}
			runConcurrentSecurityCycles(t, f)
			currentRepair(f, "verifying")
			f.exec("UPDATE agent_tasks SET status='failed',finished_at=now(),updated_at=now() WHERE status='pending'")
			runConcurrentSecurityCycles(t, f)
			currentRepair(f, "blocked")
			f.check("SELECT count(*)=1 FROM node_events WHERE severity='warning'")
			f.check("SELECT count(*)=1 FROM agent_tasks WHERE kind='security.recover'")
		})
	}
}

func TestSecurityRepairBindingPostgres(t *testing.T) {
	f := repairFixture(t)
	initial := currentRepair(f, "off").Revision
	f.exec("UPDATE agents SET enrolled_at=now()")
	serviceReport(f, "new", "healthy")
	repairAPI(f, "fail2ban", initial, 409)
	repairAPI(f, "fail2ban", currentRepair(f, "off").Revision, 200)
	serviceReport(f, "failed", "failed")
	f.exec("ALTER TABLE audit_log ADD CONSTRAINT block_action CHECK (action<>'security.recovery.queued')")
	if err := f.agents.securityCycle(t.Context()); err == nil {
		t.Fatal("missing audit error")
	}
	currentRepair(f, "armed")
	f.check("SELECT count(*)=0 FROM agent_tasks WHERE kind='security.recover'")
}
