package nativeengine

import "testing"

// Run with TEST_ENGINE_DATABASE_URL on a disposable, migrated cluster.
// Hold the inventory constant across measurements. A pending attempt
// exercises the previous-report path while 99 agents have a latest result.
func BenchmarkSecuritySnapshot(b *testing.B) {
	db, exec := abuseTestDB(b)
	exec(`UPDATE agents SET enrolled_at=now()-interval '3 days',capabilities_json='{"can_security_check":true}';
 INSERT INTO nodes(id,project_id,name,ip,status,management_mode)
 SELECT 'n'||i,'p','node'||i, '192.0.2.'||(i+1),'active','axottle_managed' FROM generate_series(1,99)i;
 INSERT INTO agents(id,node_id,auth_token_hash,status,capabilities_json,last_heartbeat_at,enrolled_at)
 SELECT n.id,n.id,'fixture','online','{"can_security_check":true}',now(),now()-interval '3 days'
 FROM nodes n WHERE n.project_id='p' AND n.id<>'n';
 INSERT INTO agent_tasks(id,node_id,agent_id,kind,payload_json,status,created_at,finished_at,result_json)
 SELECT 'r'||a.id||'_'||i,a.node_id,a.id,
 CASE WHEN i%5=1 THEN 'egress_guard.status' WHEN i%5=0 THEN 'security.check' ELSE 'metrics.collect_now' END,
 '{}','succeeded',now()-i*interval '15 minutes',now()-i*interval '15 minutes'+interval '3 seconds',
 '{"ssh":{"password_auth":"yes","permit_root_login":"no"},"ids":{"fail2ban_active":true,"crowdsec_active":false}}'
 FROM agents a CROSS JOIN generate_series(1,200)i;
 INSERT INTO agent_tasks(id,node_id,agent_id,kind,created_at) VALUES ('current','n','a','security.check',now()-interval '6 minutes');
 ANALYZE agents; ANALYZE nodes; ANALYZE agent_tasks;`)
	for _, mode := range []string{"overview", "scheduler"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				rows, err := securitySnapshot(b.Context(), db, "p", "", 60, mode == "overview")
				if err != nil || len(rows) != 100 {
					b.Fatal(len(rows), err)
				}
			}
		})
	}
}
