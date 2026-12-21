package nativeengine

import "testing"

func verifyingRepair(t *testing.T) agentModeFixture {
	t.Helper()
	f := pendingRepair(t)
	f.exec("UPDATE agent_tasks SET status='succeeded', finished_at=now() WHERE kind='security.recover'")
	runConcurrentSecurityCycles(t, f)
	currentRepair(f, "verifying")
	return f
}

const completeRepairCheck = `UPDATE agent_tasks SET status='succeeded', finished_at=now(),updated_at=now(),
 result_json=(SELECT result_json FROM agent_tasks WHERE id='baseline')
 WHERE payload_json->>'reason'='panel_security_verify'`

const overlappingRead = `INSERT INTO agent_tasks(id,node_id,agent_id,kind,created_by,payload_json)
 VALUES('other','n','a','security.check','alice','{}')`

func assertRepairResult(f agentModeFixture, want string) {
	f.Helper()
	runConcurrentSecurityCycles(f.T, f)
	currentRepair(f, want)
	f.check("SELECT count(*)=1 FROM agent_tasks WHERE kind='security.recover'")
	f.check("SELECT count(*)=1 FROM node_events WHERE kind='security.recovery'")
	f.check("SELECT count(*)=1 FROM audit_log WHERE action IN ('security.recovery.blocked','security.recovery.recovered')")
	f.check("SELECT count(*)=0 FROM agent_tasks WHERE kind NOT IN ('security.recover','security.check')")
}

func TestSecurityRepairOverlapPostgres(t *testing.T) {
	t.Run("independent read while waiting", func(t *testing.T) {
		f := verifyingRepair(t)
		f.exec(overlappingRead)
		runConcurrentSecurityCycles(t, f)
		currentRepair(f, "verifying")
		f.exec(completeRepairCheck)
		assertRepairResult(f, "recovered")
		f.check("SELECT status='pending' FROM agent_tasks WHERE id='other'")
	})
	t.Run("offline while waiting", func(t *testing.T) {
		f := verifyingRepair(t)
		f.exec("UPDATE agents SET status='offline',last_heartbeat_at=now()-interval '10 minutes'")
		runConcurrentSecurityCycles(t, f)
		currentRepair(f, "verifying")
		f.exec("UPDATE agents SET status='online',last_heartbeat_at=now()")
		f.exec(completeRepairCheck)
		assertRepairResult(f, "recovered")
	})
	for _, test := range []struct{ name, state, want string }{
		{"newer healthy", "healthy", "recovered"},
		{"newer failure", "failed", "blocked"},
		{"newer stopped", "stopped", "blocked"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := verifyingRepair(t)
			f.exec(completeRepairCheck)
			serviceReport(f, "new", test.state)
			f.exec(overlappingRead)
			assertRepairResult(f, test.want)
		})
	}
}

func TestSecurityRepairMissingVerificationPostgres(t *testing.T) {
	for _, test := range []struct{ name, change string }{
		{"lost", `DELETE FROM agent_tasks WHERE status='pending'`},
		{"canceled", `UPDATE agent_tasks SET status='canceled',finished_at=now() WHERE status='pending'`},
		{"issuer changed", completeRepairCheck + `; UPDATE agent_tasks SET created_by='alice' WHERE payload_json->>'reason'='panel_security_verify'`},
		{"reason changed", completeRepairCheck + `; UPDATE agent_tasks SET payload_json='{}' WHERE payload_json->>'reason'='panel_security_verify'`},
		{"acknowledgement canceled", completeRepairCheck + `; UPDATE agent_tasks SET status='canceled' WHERE kind='security.recover'`},
		{"different agent", completeRepairCheck + `; UPDATE agent_tasks SET agent_id=NULL WHERE payload_json->>'reason'='panel_security_verify'`},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := verifyingRepair(t)
			f.exec(test.change)
			assertRepairResult(f, "blocked")
			if currentRepair(f, "blocked").Reason != "unconfirmed" {
				t.Fatal("unconfirmed expected")
			}
		})
	}
}

func TestSecurityRepairVerificationDeadlinePostgres(t *testing.T) {
	for _, test := range []struct{ name, lease, want string }{
		{"pending", "NULL", "failed"},
		{"expired lease", "now()-interval '2 minutes'", "failed"},
		{"live lease", "now()+interval '1 minute'", "leased"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := verifyingRepair(t)
			f.exec(`UPDATE system_settings SET value_json=jsonb_set(value_json,'{minutes}','0') WHERE key='security.monitor.v1.p';
 UPDATE system_settings SET value_json=jsonb_set(value_json,'{changed_at}',to_jsonb(now()-interval '6 minutes')) WHERE key='security.recover.v1.n';
 UPDATE agent_tasks SET created_at=now()-interval '6 minutes',updated_at=now()-interval '6 minutes'
 WHERE payload_json->>'reason'='panel_security_verify'`)
			if test.lease != "NULL" {
				f.exec("UPDATE agent_tasks SET status='leased',lease_expires_at=" + test.lease + " WHERE status='pending'")
			}
			assertRepairResult(f, "blocked")
			f.check("SELECT status='" + test.want + "' FROM agent_tasks WHERE payload_json->>'reason'='panel_security_verify'")
			if test.want == "failed" {
				f.check("SELECT finished_at IS NOT NULL AND lease_expires_at IS NULL FROM agent_tasks WHERE payload_json->>'reason'='panel_security_verify'")
			}
		})
	}
}

func TestSecurityRepairVerificationConcurrentStatusPostgres(t *testing.T) {
	for _, tc := range []struct{ name, initial, last, want string }{
		{"completed after inventory", "", completeRepairCheck, "recovered"},
		{"canceled after inventory", completeRepairCheck, `UPDATE agent_tasks SET status='canceled' WHERE payload_json->>'reason'='panel_security_verify'`, "blocked"},
		{"success followed by service failure", completeRepairCheck, `INSERT INTO agent_tasks(id,node_id,agent_id,kind,created_by,payload_json,status,finished_at,result_json)
 SELECT 'other','n','a','security.check','alice','{}','succeeded',now(),result_json FROM agent_tasks WHERE id='failed'`, "blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := verifyingRepair(t)
			if tc.initial != "" {
				f.exec(tc.initial)
			}
			ctx := t.Context()
			tx, err := f.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			nodes, err := securitySnapshot(ctx, tx, "p", "n", 60, false)
			if err != nil || len(nodes) != 1 {
				t.Fatal("inventory", err)
			}
			f.exec(tc.last)
			_, queued, err := advanceRepair(ctx, tx, nodes[0])
			if err != nil || queued {
				t.Fatal("unexpected action", queued, err)
			}
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
			currentRepair(f, tc.want)
			assertRepairResult(f, tc.want)
		})
	}
}

func TestSecurityRepairVerificationBusyPostgres(t *testing.T) {
	f := pendingRepair(t)
	f.exec("UPDATE agent_tasks SET status='succeeded', finished_at=now() WHERE kind='security.recover'")
	f.exec(overlappingRead)
	runConcurrentSecurityCycles(t, f)
	currentRepair(f, "queued")
	f.exec("UPDATE system_settings SET value_json=jsonb_set(value_json,'{changed_at}',to_jsonb(now()-interval '6 minutes')) WHERE key='security.recover.v1.n'")
	f.exec("UPDATE agent_tasks SET status='succeeded',finished_at=now(),result_json=(SELECT result_json FROM agent_tasks WHERE id='baseline') WHERE id='other'")
	assertRepairResult(f, "blocked")
	f.check("SELECT count(*)=0 FROM agent_tasks WHERE payload_json->>'reason'='panel_security_verify'")
}

func TestSecurityRepairVerificationRollbackPostgres(t *testing.T) {
	f := verifyingRepair(t)
	var id string
	if err := f.db.QueryRow("SELECT id FROM agent_tasks WHERE payload_json->>'reason'='panel_security_verify'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE agent_tasks SET created_at=now()-interval '6 minutes',updated_at=now()-interval '6 minutes'
 WHERE payload_json->>'reason'='panel_security_verify';
 ALTER TABLE audit_log ADD CONSTRAINT reject_block CHECK(action<>'security.recovery.blocked')`)
	if err := f.agents.securityCycle(t.Context()); err == nil {
		t.Fatal("missing audit failure")
	}
	currentRepair(f, "verifying")
	f.check("SELECT status='pending' AND finished_at IS NULL FROM agent_tasks WHERE id=$1", id)
	f.check("SELECT count(*)=0 FROM node_events")
	f.exec("ALTER TABLE audit_log DROP CONSTRAINT reject_block")
	assertRepairResult(f, "blocked")
	f.agentPost("tasks/"+id+"/result", `{"status":"succeeded","result":{"ids":{"fail2ban_active":true,"fail2ban_present":true,"fail2ban_unit":"healthy"}}}`, 410)
	assertRepairResult(f, "blocked")
}

func TestSecurityRepairVerificationServicePostgres(t *testing.T) {
	for _, tc := range []struct{ name, change, want string }{
		{"other service failed", `{"fail2ban_active":false,"fail2ban_unit":"failed","crowdsec_active":true,"crowdsec_unit":"healthy","crowdsec_present":true}`, "recovered"},
		{"selected service inactive", `{"fail2ban_active":true,"crowdsec_active":false}`, "blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := repairFixture(t)
			f.exec(`UPDATE agent_tasks SET result_json='{"ids":{"fail2ban_active":false,"crowdsec_active":true,"crowdsec_present":true,"crowdsec_unit":"healthy"}}' WHERE id='baseline'`)
			repairAPI(f, "crowdsec", currentRepair(f, "off").Revision, 200)
			serviceReport(f, "failed", "failed")
			f.exec(`UPDATE agent_tasks SET result_json='{"ids":{"fail2ban_active":false,"crowdsec_active":false,"crowdsec_present":true,"crowdsec_unit":"failed"}}' WHERE id='failed'`)
			runConcurrentSecurityCycles(t, f)
			currentRepair(f, "queued")
			f.exec("UPDATE agent_tasks SET status='succeeded', finished_at=now() WHERE kind='security.recover'")
			runConcurrentSecurityCycles(t, f)
			currentRepair(f, "verifying")
			f.exec(completeRepairCheck)
			f.exec(overlappingRead)
			if _, err := f.db.Exec(`UPDATE agent_tasks SET status='succeeded',finished_at=now(),
 result_json=jsonb_build_object('ids',$1::jsonb) WHERE id='other'`, tc.change); err != nil {
				t.Fatal(err)
			}
			assertRepairResult(f, tc.want)
		})
	}
}
