package sitehealth

import (
	"crypto/sha256"
	"fmt"
	"time"
)

// Binding identifies a published page, including its DNS address and index.
// A healthy result cannot be reused after a deployment or address change.
func (t Target) Binding(deployment, version string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(deployment+"\x00"+version+"\x00"+t.Host+"\x00"+t.IP+"\x00"+t.Digest)))
}

// The snapshot contains bounded outcomes only. Never store a raw listener
// report, TLS error, certificate or page in the diagnostic projection.
type Signals struct {
	Binding   string `json:"binding"`
	Agent     string `json:"agent"`
	Listeners Sample `json:"listeners"`
	Local     Sample `json:"local"`
	Public    Sample `json:"public"`
}

type Sample struct {
	Status  string    `json:"status"`
	At      time.Time `json:"at,omitzero"`
	Expires time.Time `json:"expires,omitzero"`
}

func (s Sample) Current(now time.Time, running bool) Sample {
	switch s.Status {
	case "ok", "failed", "binding", "drift", "listener", "tcp", "certificate", "tls", "http", "index", "unverified":
	default:
		return Sample{Status: "unknown"}
	}
	if s.At.IsZero() || s.At.After(now) || !s.Expires.After(s.At) {
		return Sample{Status: "unknown"}
	}
	if !running || !now.Before(s.Expires) {
		s.Status = "stale"
	}
	return s
}
