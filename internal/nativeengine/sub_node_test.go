package nativeengine

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

func TestSubNodeTasks(t *testing.T) {
	for _, kind := range []string{"remnanode.install", "relay.apply", "warp.install", "haproxy.apply", "decoy.install", "webserver.config"} {
		if nodeTaskConflict("subscription", kind) == "" || nodeTaskConflict("worker", kind) != "" {
			t.Errorf("unexpected role eligibility for %s", kind)
		}
	}
	for _, kind := range []string{"subscription.check", "subscription.install", "security.check", "security.recover", "availability.check", "metrics.collect_now", "ufw.management.inspect"} {
		if nodeTaskConflict("subscription", kind) != "" {
			t.Errorf("blocked %s", kind)
		}
	}
	if nodeTaskConflict("bot_runner", "subscription.install") == "" || nodeTaskConflict("bot_runner", "security.check") != "" {
		t.Fatal("bot host policy changed")
	}
}

func TestSubNodeAssignmentsPostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	ctx := t.Context()
	for _, table := range strings.Fields("node_groups node_group_members") {
		f.exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	f.exec(`UPDATE nodes SET node_type='subscription',runtime_mode='subscription_page' WHERE id='n';
 INSERT INTO nodes(id,project_id,name,ip,status) VALUES('worker','p','Worker','192.0.2.3','active');
 INSERT INTO node_groups(id,project_id,name,graph_json) VALUES ('pool','p','Test','{"blocks":[]}');
 INSERT INTO node_group_members(node_id,group_id) VALUES('worker','pool')`)
	op := &Operator{ProjectIDs: []string{"p"}}
	r := httptest.NewRequest("POST", "/api/v1/node-groups/pool/members", nil)
	w := httptest.NewRecorder()
	f.mutatePoolMember(w, r, op, "pool", "n", "add", true, false, 0, 100)
	if w.Code != 404 {
		t.Fatalf("add member: %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	f.saveReadinessRole(w, r, op, readinessChange{Project: "p", ID: "n", Role: "entry", Previous: "universal"})
	if w.Code != 409 {
		t.Fatalf("VPN role change: %d %s", w.Code, w.Body)
	}
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	ids := map[string]any{"assigned_node_ids": []any{"worker", "n"}}
	graph := map[string]any{"blocks": []any{map[string]any{"type": "transit_node", "data": ids}}}
	if err := syncPoolMembersFromGraph(ctx, tx, "pool", graph); !errors.Is(err, errBadPoolGraph) {
		t.Fatalf("pool graph: %v", err)
	}
	for _, block := range []flowconfig.GraphBlock{
		{Type: "entry_node", Data: ids},
		{Type: "transit_node", Data: ids},
		{Type: "tcp_relay", Data: map[string]any{"relay_id": "n"}},
	} {
		if err := replaceDraft(ctx, tx, "p", "flow", "graph", []flowconfig.GraphBlock{block}, nil); !errors.Is(err, errFlowSubscriptionNode) {
			t.Fatalf("draft %s: %v", block.Type, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	f.check("SELECT count(*)=1 AND bool_and(node_id='worker') FROM node_group_members")
}

func TestSubNodeQueuePostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	ctx := t.Context()
	f.exec(`UPDATE nodes SET node_type='subscription',runtime_mode='subscription_page' WHERE id='n';
 DELETE FROM agent_tasks WHERE id<>'queue'`)
	if err := enqueueAgentTask(ctx, f.db, "vpn", "n", "remnanode.install", "{}", "admin"); !errors.Is(err, errAgentUnavailable) {
		t.Fatalf("queued VPN task: %v", err)
	}
	agent := AgentIdentity{NodeID: "n", ID: "a", Role: "node"}
	if job, err := f.agents.leaseNextTask(ctx, agent, ""); err != nil || job != nil {
		t.Fatalf("leased legacy VPN task: %+v %v", job, err)
	}
	f.check("SELECT status='failed' AND error_message LIKE '%сервера подписок%' FROM agent_tasks WHERE id='queue'")
	if err := enqueueAgentTask(ctx, f.db, "host", "n", "security.check", "{}", "admin"); err != nil {
		t.Fatal(err)
	}
	if job, err := f.agents.leaseNextTask(ctx, agent, ""); err != nil || job == nil || job.ID != "host" {
		t.Fatalf("host task: %+v %v", job, err)
	}
}
