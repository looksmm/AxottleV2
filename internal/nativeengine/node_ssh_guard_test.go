package nativeengine

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSSHGuardValidation(t *testing.T) {
	q := readinessChange{ID: "n", Project: "p", Action: "ssh_plan", SSHPort: 2202, Confirm: "Edge"}
	if !validSSHRequest(q) {
		t.Fatal(q)
	}
	q.Action = "ssh_apply"
	q.Backup = true
	q.GuardID = strings.Repeat("a", 32)
	q.Sources = []netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("2001:db8::1")}
	if !validSSHRequest(q) {
		t.Fatal(q)
	}
	for _, change := range []func(*readinessChange){
		func(q *readinessChange) { q.Backup = false }, func(q *readinessChange) { q.GuardID = "../file" },
		func(q *readinessChange) { q.SSHPort = 0 }, func(q *readinessChange) { q.SSHPort = 65536 },
		func(q *readinessChange) { q.Confirm = "" }, func(q *readinessChange) { q.Action = "ssh_status" },
		func(q *readinessChange) { q.Sources = nil }, func(q *readinessChange) { q.Sources = append(q.Sources, q.Sources[0]) },
		func(q *readinessChange) { q.Sources = make([]netip.Addr, 17) },
	} {
		c := q
		change(&c)
		if validSSHRequest(c) {
			t.Fatal(c)
		}
	}
	for _, ip := range []string{"127.0.0.1", "0.0.0.0", "ff02::1", "fe80::a", "::1", "::ffff:192.0.2.1", "2001:db8::1%test", "224.0.0.1"} {
		c := q
		c.Sources = []netip.Addr{netip.MustParseAddr(ip)}
		if validSSHRequest(c) {
			t.Fatal(c)
		}
	}
}
func TestSSHGuardReceipt(t *testing.T) {
	id := strings.Repeat("b", 32)
	q := readinessChange{Action: "ssh_apply", GuardID: id, SSHPort: 2202}
	raw := map[string]any{"phase": "pending", "ssh_port": 2202, "id": id, "rollback_at": int64(1766160200)}
	if _, ok := sshReceipt(q, raw); !ok {
		t.Fatal(raw)
	}
	for key, value := range map[string]any{"phase": "confirmed", "ssh_port": 22, "id": strings.Repeat("a", 32), "rollback_at": 0, "error": "no"} {
		old := raw[key]
		raw[key] = value
		if _, ok := sshReceipt(q, raw); ok {
			t.Fatal(raw)
		}
		raw[key] = old
	}
	q.Action = "ssh_confirm"
	raw["phase"] = "confirmed"
	if _, ok := sshReceipt(q, raw); !ok {
		t.Fatal(raw)
	}
	raw["phase"] = "restored"
	if _, ok := sshReceipt(q, raw); !ok {
		t.Fatal(raw)
	}
}

func TestSSHLockValidation(t *testing.T) {
	id := strings.Repeat("b", 32)
	q := readinessChange{ID: "n", Project: "p", Action: "ssh_lock_plan", SSHPort: 2202, Confirm: "Node", Seconds: 300}
	for _, seconds := range []int{-1, 0, 60, 300, 900, 3600, 3601} {
		q.Seconds = seconds
		if validSSHRequest(q) != (seconds == 300 || seconds == 900 || seconds == 3600) {
			t.Fatalf("seconds %d", seconds)
		}
	}
	q.Seconds = 300
	q.GuardID = id
	if validSSHRequest(q) {
		t.Fatal("client-supplied plan id")
	}
	q.Action = "ssh_lock_apply"
	if validSSHRequest(q) {
		t.Fatal("no local approval")
	}
	q.Backup = true
	if !validSSHRequest(q) {
		t.Fatal("valid pause")
	}
	q.Sources = []netip.Addr{netip.MustParseAddr("192.0.2.1")}
	if validSSHRequest(q) {
		t.Fatal("mixed IP and pause")
	}
	q.Sources = nil
	raw := map[string]any{"phase": "locked", "ssh_port": 2202, "id": id, "rollback_at": time.Now().Unix() + 298}
	if _, ok := sshReceipt(q, raw); !ok {
		t.Fatal(raw)
	}
	for key, value := range map[string]any{"phase": "pending", "id": strings.Repeat("c", 32), "ssh_port": 22, "rollback_at": time.Now().Unix() + 900} {
		old := raw[key]
		raw[key] = value
		if _, ok := sshReceipt(q, raw); ok {
			t.Fatal(raw)
		}
		raw[key] = old
	}
	q.Action = "ssh_lock_cancel"
	q.Backup = false
	if validSSHRequest(q) {
		t.Fatal("conflicting duration")
	}
	q.Seconds = 0
	if !validSSHRequest(q) {
		t.Fatal("invalid cancel")
	}
	if _, ok := sshReceipt(q, raw); ok {
		t.Fatal("cancel must be confirmed")
	}
}

func TestSSHLockPostgres(t *testing.T) {
	f := newAgentModeFixture(t)
	f.exec(`UPDATE admins SET permissions='["nodes.view","nodes.edit","nodes.operate","security.manage"]';
	UPDATE nodes SET node_port=2222 WHERE id='n';
	UPDATE agents SET last_heartbeat_at=clock_timestamp(),status='online', capabilities_json='{"can_guard_ssh":true}'`)
	send := func(q readinessChange, want int, phase string) sshGuardResult {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		b, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequestWithContext(ctx, "POST", "/api/v1/security/readiness", bytes.NewReader(b))
		r.Header.Set(nativeSessionHeader, "mode-session")
		r.Header.Set("X-Axottle-Project", "p")
		w := httptest.NewRecorder()
		finished := make(chan bool, 1)
		go func() { finished <- f.Handle(w, r) }()
		if phase != "" {
			var task string
			for ctx.Err() == nil {
				err = f.db.QueryRowContext(ctx, `UPDATE agent_tasks SET status='succeeded',result_json=jsonb_build_object(
				'id',payload_json#>>'{ssh_guard,id}', 'ssh_port',2220,'phase',$1::text,
				'rollback_at',CASE WHEN $1::text='locked' THEN floor(extract(epoch from now()))::bigint+298 ELSE 0 END)
				WHERE status='pending' AND node_id='n' AND agent_id='a' AND payload_json->>'node_port'='2222'
				AND payload_json#>>'{ssh_guard,step}'=$2 AND coalesce(payload_json#>>'{ssh_guard,seconds}','0')=$3
				AND NOT payload_json?'ssh_sources' RETURNING id`, phase, strings.TrimPrefix(q.Action, "ssh_"), strconv.Itoa(q.Seconds)).Scan(&task)
				if err == nil {
					f.agents.notifyTaskDone(task)
					break
				}
				if err != sql.ErrNoRows {
					t.Fatal(err)
				}
				select {
				case <-finished:
					t.Fatalf("no %s task, %d %s", q.Action, w.Code, w.Body.String())
				case <-time.After(10 * time.Millisecond):
				}
			}
		}
		if !<-finished || w.Code != want {
			t.Fatalf("%s: %d want %d %s", q.Action, w.Code, want, w.Body.String())
		}
		var out struct {
			Guard sshGuardResult `json:"guard"`
		}
		if want == 200 && (json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Guard.Phase != phase) {
			t.Fatal(w.Body.String())
		}
		return out.Guard
	}
	q := readinessChange{ID: "n", Project: "p", SSHPort: 2220, Confirm: "Node", Action: "ssh_lock_plan", Seconds: 300}
	send(q, 409, "")
	f.exec(`UPDATE agents SET capabilities_json='{"can_pause_ssh":true}'`)
	send(q, 409, "")
	f.exec(`UPDATE agents SET capabilities_json='{"can_pause_new_ssh":true}'`)
	plan := send(q, 200, "ready")
	q.Action = "ssh_lock_apply"
	q.GuardID = plan.ID
	q.Backup = true
	q.Seconds = 900
	send(q, 409, "")
	q.Seconds = 300
	send(q, 200, "locked")
	send(q, 409, "")
	q.Action = "ssh_lock_status"
	q.Backup = false
	q.Seconds = 0
	send(q, 200, "locked")
	q.Action = "ssh_lock_cancel"
	send(q, 200, "restored")
	f.check(`SELECT count(*)=4 FROM agent_tasks WHERE node_id='n' AND payload_json?'ssh_guard'`)
	f.check(`SELECT count(*)=1 FROM audit_log WHERE action='node.management.ssh_lock_apply.queued' AND metadata_json->>'seconds'='300'`)
}
