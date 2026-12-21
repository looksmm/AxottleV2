package nativeengine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

const pollFixtureToken = "fixture-test-poll-credential"

func pollFixture(t *testing.T) agentModeFixture {
	t.Helper()
	f := newAgentModeFixture(t)
	f.exec(`UPDATE nodes SET last_seen_at=NULL WHERE id='n';
 UPDATE agent_tasks SET status='succeeded' WHERE node_id='n';
 INSERT INTO agent_tasks(id,node_id,kind,status,lease_expires_at) VALUES
 ('busy','n','metrics.collect_now','leased',now()+interval '10 minutes'),
 ('install','n','remnanode.install','leased',now()-interval '1 minute')`)
	f.agents.authCache[sha256.Sum256([]byte(pollFixtureToken))] = AgentIdentity{
		ID: "a", NodeID: "n", Role: "node", credentialHash: "hash", VerifiedAt: time.Now(),
	}
	return f
}

func pollAgent(ctx context.Context, p *AgentPlane, wait string) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(ctx, "GET", "/agent/v1/tasks/poll?poll_id=AGENT_REQUEST_NONCE_12345&wait="+wait, nil)
	r.Header.Set("Authorization", "Bearer "+pollFixtureToken)
	w := httptest.NewRecorder()
	p.Handle(w, r)
	return w
}

func TestAgentPollQueuePostgres(t *testing.T) {
	f := pollFixture(t)
	// EXCLUSIVE permits ordinary readers but blocks SELECT FOR UPDATE. An
	// idle agent must observe no work without entering the lease transaction.
	tx, err := f.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("LOCK TABLE agent_tasks IN EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	w := pollAgent(ctx, f.agents, "0")
	if w.Code != 204 || w.Body.Len() != 0 || w.Header().Get("X-Axottle-Engine") != "native-go" || ctx.Err() != nil {
		t.Fatalf("idle poll returned %d, err=%v", w.Code, ctx.Err())
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	f.check(`SELECT n.last_seen_at>now()-interval '30 seconds' AND a.last_heartbeat_at<now()-interval '30 minutes'
 FROM nodes n JOIN agents a ON a.node_id=n.id WHERE n.id='n'`)
	f.exec(`UPDATE agent_tasks SET status='leased',lease_expires_at='epoch' WHERE id='expired'`)
	// An expired ordinary lease is eligible, but two clients must never
	// receive it. Neither the live lease nor the expired install is eligible.
	result := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { result <- pollAgent(t.Context(), f.agents, "0") }()
	}
	one, two := <-result, <-result
	if one.Code == 204 {
		one, two = two, one
	}
	var task leasedTaskEnvelope
	if one.Code != 200 || two.Code != 204 || json.Unmarshal(one.Body.Bytes(), &task) != nil || task.ID != "expired" {
		t.Fatalf("competing polls: %d / %d, task=%s", one.Code, two.Code, task.ID)
	}
	f.check(`SELECT agent_id='a' AND status='leased' AND lease_expires_at>now() FROM agent_tasks WHERE id='expired'`)
}

func TestAgentPollWakePostgres(t *testing.T) {
	f := pollFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- pollAgent(ctx, f.agents, "4") }()
	subscribed := func() bool {
		f.agents.waitMu.Lock()
		defer f.agents.waitMu.Unlock()
		return len(f.agents.waiters["n"]) > 0
	}
	for !subscribed() {
		select {
		case w := <-done:
			t.Fatalf("poll stopped before subscription: %d", w.Code)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
	f.exec(`INSERT INTO agent_tasks(id,node_id,kind) VALUES('wake','n','metrics.collect_now')`)
	f.agents.NotifyTarget("n")
	select {
	case w := <-done:
		var task leasedTaskEnvelope
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &task) != nil || task.ID != "wake" || subscribed() {
			t.Fatalf("wake returned %d, task=%s, waiter=%v", w.Code, task.ID, subscribed())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
