package nativeengine

import (
	"database/sql"
	"encoding/base64"
	"testing"
	"time"
)

func TestFlowCertificateScope(t *testing.T) {
	raw := []byte(`{"inbounds":[{"tag":"a","streamSettings":{"security":"reality"}},{"tag":"b","streamSettings":{"security":"tls"}}]}`)
	for _, fragment := range [][]byte{raw, []byte(`"` + base64.StdEncoding.EncodeToString(raw) + `"`)} {
		if !realityOnly(fragment, []byte(`["a"]`), "transit") {
			t.Fatal("other Flow's TLS certificate")
		}
		for _, tags := range []string{`["a","b"]`, `["c"]`, `[]`, `["a","c"]`} {
			if realityOnly(fragment, []byte(tags), "transit") {
				t.Error("could mask a certificate failure", tags)
			}
		}
	}
	e := flowEvidence{members: []flowCell{{}, {}}}
	if c := e.certificateCell(2); c["code"] != "certificate_reality" {
		t.Fatal(c)
	}
	e.certExpected, e.certs = 1, 1
	e.days = sql.NullInt64{Int64: 4, Valid: true}
	if c := e.certificateCell(2); c["code"] != "certificate_expiring" || c["expected_evidence"] != 1 {
		t.Fatal(c)
	}
}

func TestTunnelRevisionAndFreshness(t *testing.T) {
	raw := []byte(`{"source":"axottle_xray","active_revision":"v","entry_checks":[{"name":"entry","status":"ok","latency_ms":111},{"name":"r_a_b","status":"failed","code":"https"}],"direct_excluded":1}`)
	now := sql.NullTime{Time: time.Now(), Valid: true}
	old := sql.NullTime{Time: now.Time.Add(-16 * time.Minute), Valid: true}
	c := tunnelEvidence(raw, "v", now, old, false)
	if c["status"] != "warning" || c["failed"] != 1 || c["successful"] != 1 || c["direct_excluded"] != 1 {
		t.Fatal(c)
	}
	if tunnelEvidence(raw, "v2", now, old, false) != nil || tunnelEvidence(raw, "v", old, now, false) != nil || tunnelEvidence(raw, "v", now, old, true) != nil {
		t.Fatal("stale result used")
	}
	if c = tunnelEvidence(raw, "v", old, old, false); c["code"] != "tunnel_stale" || c["checks"] != nil {
		t.Fatal(c)
	}
}

func TestTunnelSiteEvidenceDoesNotOverrideFailedRequest(t *testing.T) {
	now := sql.NullTime{Time: time.Now(), Valid: true}
	raw := []byte(`{"source":"axottle_xray","active_revision":"v","entry_checks":[{"name":"r_node","status":"failed","code":"ws_http_504","site_http":200}]}`)
	c := tunnelEvidence(raw, "v", now, now, false)
	if c["status"] != "critical" || c["successful"] != 0 || c["checks"].([]entryCheck)[0].SiteHTTP != 200 {
		t.Fatal(c)
	}
}
