package nativeengine

import (
	"context"
	"sync"
	"testing"
)

func securityRecoveryFixture(t *testing.T) agentModeFixture {
	t.Helper()
	f := newAgentModeFixture(t)
	f.exec(`CREATE TABLE projects(id text PRIMARY KEY); INSERT INTO projects(id) VALUES('p'),('q');
 UPDATE agents SET enrolled_at=now()-interval '2 days',status='online',last_heartbeat_at=now(),capabilities_json='{"can_security_check":true}';
 DELETE FROM agent_tasks;
 INSERT INTO system_settings(key,value_json) VALUES('security.monitor.v1.p','{"minutes":60,"revision":"test"}');
 INSERT INTO agent_tasks(id,node_id,agent_id,kind,created_by,payload_json,created_at,updated_at)
 VALUES('old','n','a','security.check','axottle-security','{"reason":"panel_security"}',now()-interval '6 minutes',now()-interval '6 minutes')`)
	return f
}

func runConcurrentSecurityCycles(t *testing.T, f agentModeFixture) {
	t.Helper()
	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for range 4 {
		wg.Go(func() {
			p := NewAgentPlane(f.db, nil)
			if err := p.securityCycle(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func TestSecurityRecoveryPostgres(t *testing.T) {
	f := securityRecoveryFixture(t)
	runConcurrentSecurityCycles(t, f)
	f.check("SELECT status='failed' AND finished_at IS NOT NULL AND error_message<>'' FROM agent_tasks WHERE id='old'")
	f.check(`SELECT count(*)=1 FROM agent_tasks WHERE status='pending' AND kind='security.check' AND payload_json->>'reason'='panel_security_retry'`)
	f.check("SELECT count(*)=2 FROM agent_tasks")
	f.agentPost("tasks/old/result", `{"status":"succeeded"}`, 410)
	f.exec("UPDATE agent_tasks SET created_at=now()-interval '6 minutes',updated_at=now()-interval '6 minutes' WHERE status='pending'")
	runConcurrentSecurityCycles(t, f)
	f.check("SELECT count(*)=2 AND bool_and(status='failed') FROM agent_tasks")
	f.check("SELECT count(*)=1 FROM audit_log WHERE action='security.check.retried'")
	f.exec("UPDATE agent_tasks SET created_at=created_at-interval '61 minutes',finished_at=finished_at-interval '61 minutes',updated_at=updated_at-interval '61 minutes'")
	runConcurrentSecurityCycles(t, f)
	f.check("SELECT count(*)=1 FROM agent_tasks WHERE status='pending' AND payload_json->>'reason'='panel_security'")
}

func TestSecurityRecoveryAfterEnrollmentPostgres(t *testing.T) {
	f := securityRecoveryFixture(t)
	f.exec("UPDATE agents SET enrolled_at=now()-interval '2 minutes'")
	runConcurrentSecurityCycles(t, f)
	f.check("SELECT status='failed' AND finished_at IS NOT NULL FROM agent_tasks WHERE id='old'")
	f.check(`SELECT count(*)=1 FROM agent_tasks WHERE status='pending' AND payload_json->>'reason'='panel_security'`)
	f.check("SELECT count(*)=0 FROM audit_log WHERE action='security.check.retried'")
	expectRetry(t, f, "")
}

func expectRetry(t *testing.T, f agentModeFixture, want string) {
	t.Helper()
	nodes, err := readSecurity(t.Context(), f.db, "p", "n", 60)
	if err != nil || len(nodes) != 1 || nodes[0].RetryStatus != want {
		t.Fatalf("want retry status %q, got %+v, %v", want, nodes, err)
	}
}

func TestSecurityRecoveryLimitsPostgres(t *testing.T) {
	for _, tc := range []struct{ name, change string }{
		{"manual only", `UPDATE system_settings SET value_json='{"minutes":0,"revision":"test"}'`},
		{"not a panel check", `UPDATE agent_tasks SET payload_json='{}'`},
		{"disabled capability", `UPDATE agents SET capabilities_json='{}'`},
		{"disconnected", `UPDATE agents SET status='offline'`},
		{"intentional stub", `UPDATE nodes SET management_mode='agentless'`},
		{"other project", `UPDATE nodes SET project_id='q'`},
		{"live lease", `UPDATE agent_tasks SET status='leased',lease_expires_at=now()+interval '1 minute'`},
		{"active work", `UPDATE agent_tasks SET status='running',updated_at=now()`},
		{"apply", `UPDATE agent_tasks SET kind='egress_guard.apply';UPDATE agents SET capabilities_json='{"can_apply_firewall":true}'`},
		{"fresh failure", `UPDATE agent_tasks SET status='failed',finished_at=now(),updated_at=now()`},
		{"healthy", `UPDATE agent_tasks SET status='succeeded',finished_at=now(),updated_at=now()`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := securityRecoveryFixture(t)
			f.exec(tc.change)
			runConcurrentSecurityCycles(t, f)
			f.check("SELECT count(*)=1 AND bool_and(error_message='') FROM agent_tasks")
			f.check("SELECT count(*)=0 FROM audit_log")
		})
	}
}

func TestSecurityRecoveryFailureAndCooldownPostgres(t *testing.T) {
	f := securityRecoveryFixture(t)
	f.exec("UPDATE agent_tasks SET status='failed',finished_at=now()-interval '2 minutes',updated_at=now()-interval '2 minutes'")
	runConcurrentSecurityCycles(t, f)
	expectRetry(t, f, "queued")
	f.exec("UPDATE agent_tasks SET status='failed',finished_at=now(),updated_at=now() WHERE id<>'old'")
	runConcurrentSecurityCycles(t, f)
	expectRetry(t, f, "exhausted")
	f.check("SELECT count(*)=2 FROM agent_tasks")
	f.exec("UPDATE agent_tasks SET created_at=now()-interval '2 minutes' WHERE id<>'old'")
	res, err := securityChange(t.Context(), f.db, f.agents, securityRequest{Project: "p", Node: "n", Revision: "test"}, securityTestActor)
	if err != nil || res.Queued != 1 {
		t.Fatal(res, err)
	}
	expectRetry(t, f, "")
	f.check("SELECT count(*)=1 FROM agent_tasks WHERE created_by='alice' AND status='pending'")
}

func TestSecurityRecoveryRollbackPostgres(t *testing.T) {
	f := securityRecoveryFixture(t)
	f.exec("ALTER TABLE audit_log ADD CONSTRAINT reject_audit CHECK(false)")
	if err := f.agents.securityCycle(t.Context()); err == nil {
		t.Fatal("missing audit error")
	}
	f.check("SELECT count(*)=1 AND bool_and(status='pending') FROM agent_tasks")
}

func TestSecurityRecoveryEgressReadOnlyPostgres(t *testing.T) {
	f := securityRecoveryFixture(t)
	f.exec(`UPDATE agents SET capabilities_json='{"can_apply_firewall":true}';
 UPDATE agent_tasks SET kind='egress_guard.status',payload_json='{"node_id":"n","version":1,"hash":"aa83864a11581a443b6fcfd1cbe64e511f960454fc16d9a93c344f954c173c6f","rules":[{"id":"smtp","enabled":true,"ports":[25,465,587,2525],"protocol":"tcp","action":"reject"}]}'`)
	runConcurrentSecurityCycles(t, f)
	f.check("SELECT count(*)=1 AND bool_and(status='failed') FROM agent_tasks")
	f.exec("UPDATE agent_tasks SET created_at=now()-interval '61 minutes'")
	runConcurrentSecurityCycles(t, f)
	f.check("SELECT count(*)=2 AND bool_and(kind='egress_guard.status') FROM agent_tasks")
	f.check("SELECT count(*)=1 FROM agent_tasks WHERE status='pending'")

	// A manual status query carries the operator's ID. It must not block
	// every later query if the agent drops it.
	f.exec("UPDATE agent_tasks SET created_at=now()-interval '6 minutes',created_by='alice' WHERE status='pending'")
	runConcurrentSecurityCycles(t, f)
	f.check("SELECT status='failed' FROM agent_tasks WHERE created_by='alice'")
	f.check("SELECT count(*)=2 FROM agent_tasks")

	// Same policy and same timeout, but an apply must remain untouched.
	f.exec("UPDATE agent_tasks SET kind='egress_guard.apply',status='pending',finished_at=NULL WHERE created_by='alice'")
	runConcurrentSecurityCycles(t, f)
	f.check("SELECT status='pending' AND finished_at IS NULL FROM agent_tasks WHERE kind='egress_guard.apply'")
	f.check("SELECT count(*)=2 FROM agent_tasks")
}

func TestSecurityRecoveryPresentsLastReportPostgres(t *testing.T) {
	f := securityRecoveryFixture(t)
	f.exec(`INSERT INTO agent_tasks(id,node_id,agent_id,kind,status,created_at,finished_at,result_json)
 VALUES('report','n','a','security.check','succeeded',now()-interval '12 minutes',now()-interval '11 minutes','` + historyReview + `')`)
	runConcurrentSecurityCycles(t, f)
	nodes, err := readSecurity(t.Context(), f.db, "p", "n", 60)
	if err != nil || len(nodes) != 1 || nodes[0].LastReport == nil || nodes[0].RetryStatus != "queued" || len(nodes[0].LastReport.Issues) != 1 || nodes[0].LastReport.Issues[0] != "password" {
		t.Fatal(nodes, err)
	}
	f.exec(`UPDATE agent_tasks SET status='succeeded',finished_at=now(),
 result_json=jsonb_set('` + historyReview + `'::jsonb,'{ssh,password_auth}','"no"') WHERE status='pending'`)
	nodes, err = readSecurity(t.Context(), f.db, "p", "n", 60)
	if err != nil || len(nodes) != 1 || nodes[0].LastReport != nil || nodes[0].RetryStatus != "" || nodes[0].Check != "ok" {
		t.Fatal(nodes, err)
	}
}

func TestSecurityAgentTools(t *testing.T) {
	n := securityNode{}
	n.check.result = []byte(`{"ids":{"fail2ban_present":true,"crowdsec_present":false,"fail2ban_active":false,"crowdsec_active":false}}`)
	n.inspect()
	if n.Fail2banPresent == nil || !*n.Fail2banPresent || n.CrowdSecPresent == nil || *n.CrowdSecPresent || n.Fail2ban == nil || *n.Fail2ban {
		t.Fatal(n)
	}
	n.check.result = []byte(historyReview)
	n.inspect()
	if n.Fail2banPresent != nil || n.CrowdSecPresent != nil {
		t.Fatal("old report inferred service installation")
	}
	n.check.result = []byte("null")
	n.inspect()
	if n.Check != "invalid" {
		t.Fatal(n.Check)
	}
}
