package flowprobe

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"os/exec"
	"strconv"
	"time"

	"github.com/looksmm/AxottleV2-sdk/healthpolicy"

	"github.com/looksmm/AxottleV2/internal/xraycfg"
)

type result struct {
	Attempts int                        `json:"attempts,omitempty"`
	Timing   *healthpolicy.TunnelTiming `json:"timing,omitempty"`
	node     string
	Kind     string `json:"check_kind,omitempty"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	Code     string `json:"code,omitempty"`
	Latency  int    `json:"latency_ms,omitempty"`
	SiteHTTP int    `json:"site_http,omitempty"`
}

const target = "https://www.gstatic.com/generate_204"

func publicIP(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsGlobalUnicast() && !a.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(a)
}

// Use one ephemeral, authenticated loopback listener per check. The child
// receives no Core environment, no file and no alternate outbound.
func xrayConfig(r route, ip string, port int, pass string) ([]byte, error) {
	settings, _ := r.outbound["settings"].(map[string]any)
	if xraycfg.Port(settings["port"]) == 0 || (r.outbound["protocol"] != "vless" && r.outbound["protocol"] != "hysteria") {
		return nil, errors.New("invalid probe outbound")
	}
	if _, legacy := settings["vnext"]; legacy {
		return nil, errors.New("legacy probe outbound")
	}
	if _, err := xraycfg.Single(r.outbound["protocol"].(string), settings); err != nil {
		return nil, errors.New("invalid probe outbound")
	}
	// A route can be retried on another IP. Do not retain the last address
	// or mutate the validated plan during serialization.
	outbound := maps.Clone(r.outbound)
	settings = maps.Clone(settings)
	settings["address"] = ip
	outbound["settings"] = settings
	return json.Marshal(map[string]any{
		"log": map[string]string{"loglevel": "none"},
		"inbounds": []any{map[string]any{"listen": "127.0.0.1", "port": port, "protocol": "socks", "settings": map[string]any{
			"auth": "password", "accounts": []any{map[string]string{"user": "probe", "pass": pass}},
		}}},
		"outbounds": []any{outbound},
	})
}

func check(ctx context.Context, binary string, r route, sites *siteChecks) (out result) {
	skip := func(reason string) result { return result{Name: r.name, Status: "unknown", Code: reason} }
	if r.problem != "" {
		return skip(r.problem)
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, 21*time.Second)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", r.address)
	if err != nil || len(addresses) == 0 {
		return skip("dns")
	}
	ip := addresses[0].Unmap()
	if !publicIP(ip) {
		return skip("invalid_address")
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return skip("local")
	}
	port := l.Addr().(*net.TCPAddr).Port
	pass := rand.Text()
	body, err := xrayConfig(r, ip.String(), port, pass)
	l.Close()
	if err != nil {
		return skip("local")
	}
	cmd := exec.CommandContext(ctx, binary, "run", "-format", "json", "-config", "stdin:")
	cmd.Env = []string{"GOMAXPROCS=2"}
	cmd.Stdin = bytes.NewReader(body)
	if err = cmd.Start(); err != nil {
		return skip("xray_start")
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	defer func() { cancel(); <-done }()
	addr := "127.0.0.1:" + strconv.Itoa(port)
	deadline := time.Now().Add(3 * time.Second)
	for {
		c, e := net.DialTimeout("tcp4", addr, 100*time.Millisecond)
		if e == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			return skip("xray_start")
		}
		select {
		case <-done:
			return skip("xray_start")
		case <-time.After(25 * time.Millisecond):
		}
	}
	proxy := &url.URL{Scheme: "socks5h", Host: addr, User: url.UserPassword("probe", pass)}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 12 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	out = probeHTTPS(ctx, client, done, ip.Is6())
	out.Name = r.name
	if out.Status != "failed" || out.Code == "unexpected_response" || parent.Err() != nil {
		return out
	}
	// The more expensive site diagnostics are useful only after the
	// tunnel has failed both requests.
	if r.cdnPath != "" {
		diagnosis := r.diagnoseCDN(parent, ip.String())
		diagnosis.Timing = out.Timing
		diagnosis.Attempts = out.Attempts
		return diagnosis
	}
	if r.ws != nil {
		out.Code, out.SiteHTTP = r.ws.diagnose(parent, ip.String(), sites)
	}
	return out
}

// Retry on a fresh SOCKS connection through the same Xray process. Report
// the last request's timing, excluding the previous attempt and backoff.
func probeHTTPS(ctx context.Context, client *http.Client, done <-chan struct{}, ipv6 bool) result {
	var out result
	for attempt := 0; attempt < 2; attempt++ {
		budget := 12 * time.Second
		if attempt != 0 {
			budget = 4 * time.Second
			select {
			case <-ctx.Done():
				return result{Status: "unknown", Code: "timeout"}
			case <-done:
				return result{Status: "unknown", Code: "xray_exit"}
			case <-time.After(150 * time.Millisecond):
			}
		}
		if ctx.Err() != nil {
			return result{Status: "unknown", Code: "timeout"}
		}
		reqCtx, cancel := context.WithTimeout(ctx, budget)
		trace := &requestTrace{start: time.Now()}
		req, _ := http.NewRequestWithContext(httptrace.WithClientTrace(reqCtx, trace.client()), http.MethodGet, target, nil)
		resp, err := client.Do(req)
		end := time.Now()
		out = result{Status: "failed", Attempts: attempt + 1, Timing: trace.snapshot(ipv6, end, err == nil)}
		if err == nil {
			resp.Body.Close()
			cancel()
			if resp.StatusCode != http.StatusNoContent {
				out.Code = "unexpected_response"
			} else {
				out.Status = "ok"
				out.Latency = max(1, int(end.Sub(trace.start).Milliseconds()))
			}
			return out
		}
		cancel()
		select {
		case <-done:
			return result{Status: "unknown", Code: "xray_exit"}
		default:
		}
		out.Code = "https"
		if e, ok := err.(net.Error); ok && e.Timeout() {
			out.Code = "timeout"
		}
	}
	if ctx.Err() != nil {
		out.Status = "unknown"
	}
	return out
}
