package nativeengine

import (
	"strings"
	"testing"
)

func TestInstallLeaseExpiry(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range []string{"node_install_recipes", "node_install_steps"} {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(`INSERT INTO agent_tasks(id,node_id,agent_id,kind,status,lease_expires_at,updated_at)
 SELECT id,'n','a',case when id='check' then 'warp.status' else 'remnanode.install' end,
 case when id='oldlease' then 'leased' else 'running' end,
 case when id='current' then now() else now()-interval '2 hours' end,
 case when id='progress' then now() else now()-interval '1 hour' end
 FROM unnest(array['old','current','progress','oldlease','check'])id`)
	a := NewAPIPlane(db, nil)
	a.expireInstalls(t.Context())
	a.expireInstalls(t.Context())
	var got string
	if err := db.QueryRow(`select string_agg(id,',' order by id) from agent_tasks where finished_at is not null and status='failed' and error_message<>''`).Scan(&got); err != nil || got != "old,oldlease" {
		t.Fatal("wrong expired tasks", got, err)
	}
}

func TestManagedProfileSnapshot(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("node_current_status remnawave_connections remnawave_nodes_snapshot") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec(`INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted)VALUES('c','p','test','https://example.org','test');
 UPDATE nodes SET remnawave_node_id='one',connection_id='c',config_profile_uuid='old' WHERE id='n';
 INSERT INTO nodes(id,project_id,name,ip,status,management_mode,remnawave_node_id,connection_id,config_profile_uuid)
 VALUES('other','p','other','192.0.2.2','imported','unmanaged','two','c','manual')`)
	a := NewAPIPlane(db, nil)
	const id = "32101234-ffff-1111-2222-123456789abc"
	for _, value := range []string{id, "", "bad"} {
		var rows []any
		for _, node := range []string{"one", "two"} {
			rows = append(rows, map[string]any{"uuid": node, "configProfile": map[string]any{"activeConfigProfileUuid": value}})
		}
		if _, err := a.saveRemnawaveNodes(t.Context(), "p", "c", rows); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := db.QueryRow(`select string_agg(config_profile_uuid,',' order by id) from nodes where id in ('n','other')`).Scan(&got); err != nil || got != id+",manual" {
			t.Fatal(got, err)
		}
	}
}
