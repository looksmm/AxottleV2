package sitehealth

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPublishedPage(t *testing.T) {
	const page = "<!doctype html><title>Inkdown</title>"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(page)))
	for _, tt := range []struct {
		name                  string
		status                int
		body, digest, failure string
	}{
		{"valid", 200, page, digest, ""},
		{"Sweden", 400, "", digest, "HTTP 400"},
		{"wrong template", 200, "<title>Oops</title>", digest, "отличается"},
		{"unavailable", 503, "internal error", digest, "HTTP 503"},
		{"redirect", 302, "", digest, "HTTP 302"},
		{"legacy", 200, page, "", ""},
		{"legacy empty", 200, "", "", "прочитать"},
		{"legacy json", 200, "{}", "", "другого типа"},
		{"too large", 200, strings.Repeat("x", maxPage+1), digest, "прочитать"},
		{"untrusted", 200, page, digest, "сертификата"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requests.Add(1) != 1 || r.Method != "GET" || r.URL.RequestURI() != "/" || r.Host != "example.com" || r.TLS.ServerName != "example.com" {
					t.Error("unexpected request")
				}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				if tt.name == "legacy json" {
					w.Header().Set("Content-Type", "application/json")
				}
				if tt.status == 302 {
					w.Header().Set("Location", "/other")
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()
			roots := x509.NewCertPool()
			if tt.name != "untrusted" {
				roots.AddCert(srv.Certificate())
			}
			target := Target{Host: "example.com", IP: "8.8.8.8", Digest: tt.digest}
			lookup := func(_ context.Context, network, host string) ([]netip.Addr, error) {
				if host != "example.com." || network != "ip" {
					t.Error(host, network)
				}
				return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr(target.IP)}, nil
			}
			connect := func(ctx context.Context, network, addr string) (net.Conn, error) {
				if addr != "8.8.8.8:443" {
					t.Errorf("wrong target %s", addr)
				}
				return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
			}
			err := check(t.Context(), target, lookup, connect, roots)
			if (err == nil) != (tt.failure == "") || err != nil && !strings.Contains(err.Error(), tt.failure) {
				t.Fatal(err)
			}
		})
	}
}

func TestRejectInvalidSiteBeforeDial(t *testing.T) {
	for _, target := range []Target{
		{Host: "example.com", IP: "127.0.0.1"}, {Host: "example.com", IP: "::1"},
		{Host: "example.com/other", IP: "8.8.8.8"}, {Host: "example.com", IP: "8.8.8.8", Digest: "invalid"},
		{Host: "example.com", IP: "8.8.8.8"},
	} {
		err := check(t.Context(), target, func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
		}, nil, nil)
		if err == nil {
			t.Fatal("accepted invalid or moved site")
		}
	}
}
