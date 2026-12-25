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
	"time"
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
				requests.Add(1)
				if r.Method != "GET" || r.URL.RequestURI() != "/" || r.Host != "example.com" || r.TLS.ServerName != "example.com" {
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
			err := check(t.Context(), target, lookup, connect, roots, 2)
			want := int32(1)
			if tt.status == 503 {
				want = 2
			}
			if tt.name == "untrusted" {
				want = 0
			}
			if n := requests.Load(); n != want {
				t.Fatalf("requests %d, want %d", n, want)
			}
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
		}, nil, nil, 2)
		if err == nil {
			t.Fatal("accepted invalid or moved site")
		}
	}
}

func TestSiteRetryPinnedAndBounded(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html></html>")
	}))
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	target := Target{Host: "example.com", IP: "8.8.8.8"}
	for _, mode := range []string{"recover", "timeout", "cancel", "switch", "single"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			resolves, calls := 0, 0
			resolve := func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
				resolves++
				if until, ok := ctx.Deadline(); !ok || time.Until(until) > 10*time.Second || time.Until(until) < 7*time.Second {
					t.Fatal("unexpected request budget")
				}
				if mode == "switch" && resolves > 1 {
					return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
				}
				return []netip.Addr{netip.MustParseAddr(target.IP)}, nil
			}
			dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
				calls++
				if addr != "8.8.8.8:443" {
					t.Errorf("untrusted dial: %s", addr)
				}
				if mode == "cancel" {
					cancel()
				}
				if calls == 1 || mode == "timeout" {
					return nil, context.DeadlineExceeded
				}
				return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
			}
			count := 2
			if mode == "single" {
				count = 1
			}
			err := check(ctx, target, resolve, dial, pool, count)
			want := 2
			if mode == "single" || mode == "switch" || mode == "cancel" {
				want = 1
			}
			if (mode == "recover") != (err == nil) || calls != want || mode == "switch" && resolves != 2 {
				t.Fatalf("calls=%d resolves=%d error=%v", calls, resolves, err)
			}
		})
	}
}
