package nativeengine

import (
	"database/sql"
	"testing"
	"time"
)

func TestSecurityReport(t *testing.T) {
	now := time.Now()
	task := securityTaskInfo{created: sql.NullTime{Time: now.Add(-time.Minute), Valid: true}, finished: sql.NullTime{Time: now, Valid: true}, agent: sql.NullString{String: "a", Valid: true}, status: sql.NullString{String: "succeeded", Valid: true}, result: []byte(`{"ssh":{"password_auth":"no","permit_root_login":"prohibit-password"},"ids":{"fail2ban_active":true,"crowdsec_active":false},"smtp_lockdown":{"port_25_listen":false},"amplification":{"dns_listening":false,"echo_udp":false,"chargen_udp":false}}`)}
	n := securityNode{Online: true, agent: "a", capable: true, firewall: true, check: task}
	n.evaluate(now, time.Hour)
	if n.Check != "ok" || n.Egress != "no_reference" {
		t.Fatal(n)
	}
	for _, test := range []struct {
		want   string
		change func(*securityNode)
	}{
		{"missing", func(n *securityNode) { n.agent = "different" }},
		{"offline", func(n *securityNode) { n.Online = false }},
		{"invalid", func(n *securityNode) { n.check.finished.Time = now.Add(time.Hour) }},
		{"timeout", func(n *securityNode) {
			n.check.status.String = "running"
			n.check.created.Time = now.Add(-10 * time.Minute)
		}},
		{"failed", func(n *securityNode) { n.check.status.String = "failed" }},
		{"unsupported", func(n *securityNode) { n.capable = false }},
		{"stale", func(n *securityNode) {
			n.check.created.Time = now.Add(-3 * time.Hour)
			n.check.finished.Time = now.Add(-2 * time.Hour)
		}},
		{"review", func(n *securityNode) { n.check.result = []byte("{}") }},
		{"review", func(n *securityNode) {
			n.check.result = []byte(`{"ssh":{"password_auth":"yes","permit_root_login":"yes"}}`)
		}},
	} {
		v := n
		test.change(&v)
		v.evaluate(now, time.Hour)
		if v.Check != test.want {
			t.Fatal(v.Check, test.want)
		}
	}
}
