package flowprobe

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"os/exec"
	"strconv"
	"time"

	"github.com/looksmm/AxottleV2/internal/healthpolicy"
)

type result struct {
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
	settings := r.outbound["settings"].(map[string]any)
	if r.outbound["protocol"] == "hysteria" {
		settings["address"] = ip
	} else {
		settings["vnext"].([]any)[0].(map[string]any)["address"] = ip
	}
	return json.Marshal(map[string]any{
		"log": map[string]string{"loglevel": "none"},
		"inbounds": []any{map[string]any{"listen": "127.0.0.1", "port": port, "protocol": "socks", "settings": map[string]any{
			"auth": "password", "accounts": []any{map[string]string{"user": "probe", "pass": pass}},
		}}},
		"outbounds": []any{r.outbound},
	})
}

func check(ctx context.Context, binary string, r route, sites *siteChecks) (out result) {
	skip := func(reason string) result { return result{Name: r.name, Status: "unknown", Code: reason} }
	if r.problem != "" {
		return skip(r.problem)
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, 17*time.Second)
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
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	trace := &requestTrace{}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace.client()))
	trace.start = time.Now()
	resp, err := client.Do(req)
	end := time.Now()
	timing := trace.snapshot(ip.Is6(), end, err == nil)
	defer func() { out.Timing = timing }()
	elapsed := max(1, int(end.Sub(trace.start).Milliseconds()))
	if err != nil {
		select {
		case <-done:
			return skip("xray_exit")
		default:
		}
		code := "https"
		if e, ok := err.(net.Error); ok && e.Timeout() {
			code = "timeout"
		}
		if r.cdnPath != "" && parent.Err() == nil {
			return r.diagnoseCDN(parent, ip.String())
		}
		if r.ws != nil && parent.Err() == nil {
			reason, site := r.ws.diagnose(parent, ip.String(), sites)
			return result{Name: r.name, Status: "failed", Code: reason, SiteHTTP: site}
		}
		return result{Name: r.name, Status: "failed", Code: code}
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return result{Name: r.name, Status: "failed", Code: "unexpected_response"}
	}
	return result{Name: r.name, Status: "ok", Latency: elapsed}
}
