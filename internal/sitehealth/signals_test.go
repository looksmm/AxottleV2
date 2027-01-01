package sitehealth

import (
	"testing"
	"time"
)

func TestExpiryAndBinding(t *testing.T) {
	now := time.Now()
	s := Sample{Status: "ok", At: now, Expires: now.Add(time.Minute)}
	if s.Current(now, true).Status != "ok" || s.Current(now, false).Status != "stale" || s.Current(s.Expires, true).Status != "stale" || s.Current(now.Add(-time.Second), true).Status != "unknown" {
		t.Fatal(s)
	}
	s.Status = "unexpected agent output"
	if s.Current(now, true).Status != "unknown" {
		t.Fatal("untrusted status")
	}
	v := Target{Host: "node.example.org", IP: "192.0.2.1", Digest: "a"}
	b := v.Binding("d", "v1")
	if b == v.Binding("d", "v2") || b == v.Binding("e", "v1") {
		t.Fatal("binding survived deployment")
	}
	v.IP = "192.0.2.2"
	if b == v.Binding("d", "v1") {
		t.Fatal("binding survived address change")
	}
}
