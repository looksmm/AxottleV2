package nativeengine

import (
	"testing"

	"github.com/looksmm/AxottleV2-sdk/availability"
)

func TestReadinessTarget(t *testing.T) {
	const primary = "1.1.1.1"
	const assigned = "2606:4700:4700::1111"
	relay := func(port int) *availability.RelayCheck {
		return &availability.RelayCheck{Port: port, SNI: "bridge.example", Generation: 1}
	}
	for _, tc := range []struct {
		name, ip, host, ipv6 string
		relay                *availability.RelayCheck
		paused, front, extra bool
	}{
		{"website", primary, "node.example", assigned, nil, false, true, true},
		{"paused", primary, "node.example", assigned, nil, true, false, false},
		{"private", "10.0.0.20", "node.example", assigned, nil, false, false, true},
		{"no domain", primary, "", assigned, nil, false, false, false},
		{"primary v6", assigned, "node.example", "", nil, false, true, false},
		{"v4 marked v6", primary, "node.example", "2.2.2.2", nil, false, true, false},
		{"unassigned", primary, "node.example", "2001:db8::8", nil, false, true, false},
		{"relay 443", primary, "", assigned, relay(443), false, true, false},
		{"relay 1024", primary, "", assigned, relay(1024), false, true, false},
		{"relay 22", primary, "node.example", assigned, relay(22), false, false, false},
		{"relay v6", assigned, "node.example", assigned, relay(443), false, false, false},
		{"unverified", primary, "node.example", assigned, &availability.RelayCheck{}, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := availability.Node{Target: availability.Target{IP: tc.ip, Host: tc.host}, Relay: tc.relay, Paused: tc.paused}
			d := readinessData{IPv6: tc.ipv6}
			n4, front := readinessTarget(n, d, false)
			n6, extra := readinessTarget(n, d, true)
			if (front == "") != tc.front || (extra == "") != tc.extra {
				t.Fatalf("front %q, IPv6 %q", front, extra)
			}
			if n.IP != tc.ip || n4.IP != tc.ip || n4.Relay != tc.relay || (tc.extra && n6.IP != tc.ipv6) {
				t.Fatal("address or relay changed")
			}
		})
	}
}
