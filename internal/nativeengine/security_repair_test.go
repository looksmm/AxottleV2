package nativeengine

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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

func TestSecurityRepairViewPostgres(t *testing.T) {
	f := repairFixture(t)
	initial := currentRepair(f, "off")
	if initial.LastAttempt != nil || initial.CooldownUntil != nil || initial.Unit != "" {
		t.Fatal("unexpected recovery history", initial)
	}
	repairAPI(f, "fail2ban", initial.Revision, 200)
	if currentRepair(f, "armed").Unit != "healthy" {
		t.Fatal("missing service reading")
	}
	f.exec("UPDATE agent_tasks SET updated_at=now()-interval '3 minutes',finished_at=now()-interval '3 minutes',created_at=now()-interval '4 minutes'")
	if view := currentRepair(f, "armed"); view.Unit != "" || len(view.Eligible) != 0 {
		t.Fatal("stale reading presented as current", view)
	}
	serviceReport(f, "failure", "failed")
	runConcurrentSecurityCycles(t, f)
	view := currentRepair(f, "queued")
	if view.Unit != "failed" || view.LastAttempt == nil || view.CooldownUntil == nil ||
		view.CooldownUntil.Sub(*view.LastAttempt) != 24*time.Hour {
		t.Fatal("missing attempt or cooldown", view)
	}
	repairAPI(f, "", view.Revision, 200)
	off := currentRepair(f, "off")
	if off.Unit != "" || off.CooldownUntil == nil || !off.CooldownUntil.Equal(*view.CooldownUntil) {
		t.Fatal("revocation must not reset cooldown", off)
	}
	n := &securityNode{repair: &repairPolicy{LastAttempt: *view.LastAttempt}}
	if expired := n.repairView(*view.CooldownUntil); expired.LastAttempt == nil || expired.CooldownUntil != nil {
		t.Fatal("incorrect cooldown boundary", expired)
	}
}

func TestSecurityRepairConcurrentReadPostgres(t *testing.T) {
	f := pendingRepair(t)
	f.exec("UPDATE agent_tasks SET status='succeeded', finished_at=now() WHERE kind='security.recover'")
	runConcurrentSecurityCycles(t, f)
	currentRepair(f, "verifying")
	// The check ran for over a minute. A manual read is normally eligible
	// immediately, even though its result has just arrived.
	f.exec(`UPDATE agent_tasks SET status='succeeded',finished_at=now(),updated_at=now(),
 result_json=(SELECT result_json FROM agent_tasks WHERE id='baseline')
 WHERE payload_json->>'reason'='panel_security_verify';
 UPDATE agent_tasks SET created_at=created_at-interval '70 seconds' WHERE kind='security.check'`)
	for _, id := range []string{"n", ""} {
		_, err := securityChange(t.Context(), f.db, f.agents, securityRequest{Project: "p", Node: id, Revision: "test"}, securityTestActor)
		if err != nil {
			t.Fatal(err)
		}
		f.check("SELECT count(*)=0 FROM agent_tasks WHERE kind='security.check' AND status='pending'")
	}
	runConcurrentSecurityCycles(t, f)
	currentRepair(f, "recovered")
	_, err := securityChange(t.Context(), f.db, f.agents, securityRequest{Project: "p", Node: "n", Revision: "test"}, securityTestActor)
	if err != nil {
		t.Fatal(err)
	}
	f.check("SELECT count(*)=1 FROM agent_tasks WHERE kind='security.check' AND status='pending'")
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
		{"reenrolled", "UPDATE agents SET enrolled_at=now(),last_heartbeat_at=now()"},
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
			_, err := securityChange(t.Context(), f.db, f.agents, securityRequest{Project: "p", Revision: "test", Minutes: &zero}, securityTestActor)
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
	// A service report cannot revive a previous registration's heartbeat.
	repairAPI(f, "fail2ban", currentRepair(f, "off").Revision, 409)
	f.exec("UPDATE agents SET last_heartbeat_at=enrolled_at")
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
