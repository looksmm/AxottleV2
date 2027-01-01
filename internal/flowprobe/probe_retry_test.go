package flowprobe

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

func TestProbeHTTPSRetriesOnTheSameRoute(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		err                  error
		response             int
		retry                bool
		wantStatus, wantCode string
		calls                int
	}{
		{"TLS recovers", errors.New("TLS handshake failed"), 204, true, "ok", "", 2},
		{"timeout recovers", context.DeadlineExceeded, 204, true, "ok", "", 2},
		{"persistent timeout", context.DeadlineExceeded, 0, false, "failed", "timeout", 2},
		{"persistent HTTPS", errors.New("connection reset"), 0, false, "failed", "https", 2},
		{"wrong target", nil, 200, false, "failed", "unexpected_response", 1},
		{"healthy", nil, 204, false, "ok", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count := 0
			c := http.Client{Transport: testCDNRT(func(r *http.Request) (*http.Response, error) {
				count++
				if r.URL.String() != target || r.Method != http.MethodGet {
					t.Fatal("destination changed")
				}
				if tc.err != nil && (count == 1 || !tc.retry) {
					return nil, tc.err
				}
				return &http.Response{StatusCode: tc.response, Body: http.NoBody}, nil
			})}
			got := probeHTTPS(t.Context(), &c, nil, true)
			if count != tc.calls || got.Attempts != count || got.Status != tc.wantStatus || got.Code != tc.wantCode || got.Timing == nil || got.Timing.Family != "ipv6" {
				t.Fatal(count, got)
			}
			if got.Status == "ok" && (got.Latency < 1 || got.Timing.Phase != "complete") {
				t.Fatal(got)
			}
		})
	}
}
func TestProbeHTTPSStopsOnCancellationOrExit(t *testing.T) {
	for _, exit := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		calls := 0
		c := http.Client{Transport: testCDNRT(func(*http.Request) (*http.Response, error) {
			calls++
			if exit {
				close(done)
			} else {
				cancel()
			}
			return nil, context.DeadlineExceeded
		})}
		got := probeHTTPS(ctx, &c, done, false)
		cancel()
		if calls != 1 || got.Status != "unknown" || exit && got.Code != "xray_exit" {
			t.Fatal(calls, got)
		}
	}
}
