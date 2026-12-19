package nativeengine

import (
	"net/netip"
	"strings"
	"testing"
)

func TestCDNInstallation(t *testing.T) {
	q := setupRequest{Mode: "create_new", Primary: true, CDN: "Edge.example.org", Domain: "Origin.example.org", Name: "CDN-1", Conn: "abc123456", UFW: true, APIFrom: []netip.Addr{netip.MustParseAddr("1.2.3.4")}, Cert: "auto_issue", DNS: "manual", NodePort: 2222, setupSSH: setupSSH{IP: "2.3.4.5", Port: 22}}
	if !q.normalize() || !q.valid() {
		t.Fatal("rejected CDN role")
	}
	if q.CDNSite != "huelab" {
		t.Fatal(q.CDNSite)
	}
	q.CDNSite = "textbench"
	if !q.validCDN() {
		t.Fatal("valid selection rejected")
	}
	if strings.Contains(installCDN, "CDN origin is ready") || !strings.Contains(installCDN, "location ^~ $endpoint/") {
		t.Fatal("invalid origin template")
	}
	q.Inbounds = []string{"primary"}
	j := setupJob{q: q, node: "abc"}
	var steps []string
	for _, step := range j.steps() {
		steps = append(steps, step.kind)
	}
	if strings.Join(steps, " ") != "agent.dependencies cdn.prepare agent.ssh_install agent.await_heartbeat ufw.bootstrap cert.auto_issue cdn.publish cdn.site remnanode.install remnawave.create_node remnawave.verify_online" || !strings.Contains(j.domainConfig(), "edge.example.org") {
		t.Fatal(steps)
	}
	for _, change := range []func(*setupRequest){func(q *setupRequest) { q.CDNSite = "unavailable" }, func(q *setupRequest) { q.CDN = q.Domain }, func(q *setupRequest) { q.CDN = "http://bad.example" }, func(q *setupRequest) { q.Primary = false }, func(q *setupRequest) { q.Cert = "none" }, func(q *setupRequest) { q.Inkdown = true }, func(q *setupRequest) { q.Standby = true }, func(q *setupRequest) { q.UFW = false }, func(q *setupRequest) { q.APIFrom = nil }, func(q *setupRequest) { q.NodePort = 9003 }, func(q *setupRequest) { q.Port = 443 }, func(q *setupRequest) { q.Mode = "relay" }} {
		bad := q
		change(&bad)
		if bad.validCDN() {
			t.Fatal("invalid settings accepted")
		}
	}
}

func TestCDNExpiry(t *testing.T) {
	for _, tc := range []struct {
		end string
		ok  bool
	}{{"2099-01-02T03:04:05Z", true}, {"expired", false}, {"2001-01-01T00:00:00Z", false}, {"2099-01-02T03:04:05Z\nother", false}} {
		report := make(setupTail, 128)
		report.Write([]byte(strings.Repeat("x", 130) + "AXO_EXPIRY=" + tc.end + "\nAXO_CDN_OK\n"))
		if _, err := cdnExpiry(report); (err == nil) != tc.ok {
			t.Fatal(tc.end, err)
		}
	}
}
