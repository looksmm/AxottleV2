package watchdog

import (
	"github.com/looksmm/AxottleV2-sdk/tcprelay"
	"strings"
	"testing"
	"time"
)

func TestWatchRelayWithoutRemnanode(t *testing.T) {
	now := time.Now()
	n := node{AgentID: "ag", Online: true, Collect: true, Heartbeat: now, Services: map[string]service{"axottle-agent.service": {"active", now}}, Inbounds: []inbound{{"8443", "1.2.3.4", "tcp_relay", &tcprelay.Config{ListenIP: "1.2.3.4", TargetIP: "5.6.7.8", ServerName: "bridge.example.org", Port: 8443, Limit: 256}}}}
	checks, probes := n.plan(now)
	for _, c := range checks {
		if c.Failed || strings.Contains(c.Title, "docker") {
			t.Fatal(c)
		}
	}
	if len(probes) != 1 || probes[0].Kind != "relay.inspect" {
		t.Fatal(probes)
	}
	done := job{ID: "first", Status: "succeeded", Created: now, Finished: now, Result: []byte(`{"verified":true}`)}
	if result := probes[0].evaluate(now, job{}, done); len(result) != 1 || result[0].Failed {
		t.Fatal(result)
	}
	probes[0].RelayBackend = tcprelay.Nginx
	if !probes[0].evaluate(now, job{}, done)[0].Failed {
		t.Fatal("old result accepted after switch")
	}
	done.Result = []byte(`{"verified":true,"backend":"nginx"}`)
	if probes[0].evaluate(now, job{}, done)[0].Failed {
		t.Fatal("nginx probe rejected")
	}
	done.Result = []byte(`{}`)
	if result := probes[0].evaluate(now, job{}, done); len(result) != 1 || !result[0].Failed {
		t.Fatal(result)
	}
	n.Inbounds[0].Network = "xhttp"
	checks, _ = n.plan(now)
	for _, c := range checks {
		if c.Failed && strings.Contains(c.Title, "remnanode") {
			return
		}
	}
	t.Fatal("missing Remnanode hidden for a non-relay")
}

func TestRelaySiteAlertsIndependent(t *testing.T) {
	now := time.Now()
	p := probe{Kind: "relay.inspect", RelayBackend: tcprelay.Nginx, RelaySite: true}
	done := job{ID: "first", Status: "succeeded", Created: now, Finished: now}
	for _, tc := range []struct {
		result                   string
		bridgeFailed, siteFailed bool
	}{
		{`{"backend":"nginx","verified":true,"site_ok":false}`, false, true},
		{`{"backend":"nginx","verified":false,"site_ok":true}`, true, false},
		{`{"backend":"nginx","verified":true,"site_ok":true}`, false, false},
	} {
		done.Result = []byte(tc.result)
		checks := p.evaluate(now, job{}, done)
		if len(checks) != 2 || checks[0].Failed != tc.bridgeFailed || checks[1].Failed != tc.siteFailed {
			t.Fatal(checks)
		}
	}
}

func TestRelaySiteStateConfirmation(t *testing.T) {
	now := time.Now()
	n := node{ID: "r", AgentID: "ag", Online: true, Collect: true, Heartbeat: now, Inbounds: []inbound{{Network: "tcp_relay"}}}
	p := probe{Kind: "relay.inspect", RelaySite: true}
	var s State
	tick := func(sample string, failed bool) (Snapshot, []notice) {
		checks := []check{{Key: "agent_offline"}, {Key: "queue"}, {Key: "inventory"}, {Key: "services"}, {Key: "telemetry"}, {Key: "probe.relay.inspect"}}
		if p.RelaySite {
			checks = append(checks, check{"probe.relay.site", "site", sample, failed})
		}
		return s.observe(now, n, checks, []probe{p})
	}
	if got, _ := tick("ok", false); got.Health != "healthy" {
		t.Fatal(got)
	}
	if _, alerts := tick("one", true); len(alerts) != 0 {
		t.Fatal(alerts)
	}
	if got, alerts := tick("two", true); got.Health != "degraded" || len(alerts) != 1 || len(got.Incidents) != 1 {
		t.Fatal(got, alerts)
	}
	p.RelaySite = false
	if got, alerts := tick("removed", false); got.Health != "healthy" || len(alerts) != 0 {
		t.Fatal(got, alerts)
	}
}
