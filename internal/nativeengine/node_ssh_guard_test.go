package nativeengine

import (
	"net/netip"
	"strings"
	"testing"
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
