package flowprobe

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2/internal/xraycfg"
)

type wsCheck struct {
	endpoint flowconfig.WebSocket
	port     int
}

func wsRoute(id, iid, name string, h host, s stream) route {
	bad := route{name: name, problem: "ws_identity"}
	if s.Security != "tls" || h.KeepSniBlank || h.OverrideSniFromAddress {
		return bad
	}
	ws := s.WSSettings
	// A CDN terminates the public authority. Only the reviewed public name is dialed.
	if i := strings.LastIndex(ws.Path, "/"); i >= 0 && len(ws.Path[i+1:]) == 8 && strings.HasPrefix(ws.Host, "ws-"+ws.Path[i+1:]+".") && flowconfig.WebDomain(ws.Host) && h.Host == h.Address && h.SNI == h.Address && h.Path == ws.Path {
		ws.Host = h.Host
	}
	if h.Path != "" && h.Path != first(ws.Path, "/") || h.Host != "" && ws.Host != "" && !strings.EqualFold(h.Host, ws.Host) {
		return bad
	}
	ws.Host = first(h.Host, ws.Host)
	verified, e := ws.Resolve(h.Address, h.SNI)
	if e != nil {
		return bad
	}
	// Reconstruct from validated scalar values only. Never copy inbound TLS
	// credentials, custom headers, dialers, socket options or DNS into a probe.
	tls := map[string]any{"serverName": verified.Host, "alpn": []string{"http/1.1"}, "minVersion": "1.2", "fingerprint": first(h.Fingerprint, "chrome")}
	return route{inbound: iid, name: name, address: h.Address, ws: &wsCheck{verified, h.Port}, outbound: map[string]any{
		"protocol":       "vless",
		"settings":       xraycfg.VLESS("", h.Port, id, ""),
		"streamSettings": map[string]any{"network": "ws", "security": "tls", "tlsSettings": tls, "wsSettings": verified},
	}}
}

func hasHeaderToken(header, token string) bool {
	for _, part := range strings.Split(header, ",") {
		if strings.EqualFold(strings.TrimSpace(part), token) {
			return true
		}
	}
	return false
}

// Only diagnose a failed synthetic tunnel. A successful upgrade or website
// cannot by itself turn a failed client request into a successful measurement.
func (w wsCheck) diagnose(ctx context.Context, ip string, sites *siteChecks) (string, int) {
	addr := net.JoinHostPort(ip, strconv.Itoa(w.port))
	config := &tls.Config{ServerName: w.endpoint.Host, NextProtos: []string{"http/1.1"}, MinVersion: tls.VersionTLS12}
	dial := &net.Dialer{Timeout: 3 * time.Second}
	tr := &http.Transport{TLSClientConfig: config, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial.DialContext(ctx, "tcp", addr) }, MaxResponseHeaderBytes: 32768}
	defer tr.CloseIdleConnections()
	return w.inspect(ctx, addr, sites, tr)
}

func (w wsCheck) inspect(ctx context.Context, addr string, sites *siteChecks, tr http.RoundTripper) (string, int) {
	// One HEAD per validated authority and pinned endpoint, only on
	// failure. Do not follow redirects or send credentials to the site.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	root := url.URL{Scheme: "https", Host: net.JoinHostPort(w.endpoint.Host, strconv.Itoa(w.port)), Path: "/"}
	key := siteKey{w.endpoint.Host, addr}
	getSite, _ := sites.LoadOrStore(key, sync.OnceValue(func() int { return inspectSite(ctx, tr, root, w.endpoint.Host) }))
	ch := make(chan int, 1)
	go func() { ch <- getSite.(func() int)() }()
	code := w.upgrade(ctx, tr)
	return code, <-ch
}

type siteKey struct{ host, addr string }
type siteChecks struct{ sync.Map } // siteKey -> func() int

func inspectSite(ctx context.Context, tr http.RoundTripper, root url.URL, host string) int {
	req, e := http.NewRequestWithContext(ctx, http.MethodHead, root.String(), nil)
	if e != nil {
		return -1
	}
	req.Host = host
	resp, e := tr.RoundTrip(req)
	if e != nil {
		return -1
	}
	resp.Body.Close()
	return resp.StatusCode
}

type wsAttempt struct{ phase atomic.Int32 }

func (a *wsAttempt) trace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		TLSHandshakeStart: func() { a.phase.Store(1) },
		GotConn:           func(httptrace.GotConnInfo) { a.phase.Store(2) },
	}
}

func (a *wsAttempt) reason(err error) string {
	var cert *tls.CertificateVerificationError
	if errors.As(err, &cert) {
		return "ws_certificate"
	}
	var netErr net.Error
	timedOut := errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout()
	switch a.phase.Load() {
	case 0:
		if timedOut {
			return "ws_tcp_timeout"
		}
		return "ws_tcp"
	case 1:
		if timedOut {
			return "ws_tls_timeout"
		}
		return "ws_handshake"
	default:
		if timedOut {
			return "ws_response_timeout"
		}
		return "ws_response"
	}
}

func (w wsCheck) upgrade(ctx context.Context, tr http.RoundTripper) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var nonce [16]byte
	rand.Read(nonce[:])
	key := base64.StdEncoding.EncodeToString(nonce[:])
	u := url.URL{Scheme: "https", Host: net.JoinHostPort(w.endpoint.Host, strconv.Itoa(w.port)), Path: w.endpoint.Path}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "ws_identity"
	}
	req.Host = w.endpoint.Host
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Key", key)
	req.Header.Set("Sec-WebSocket-Version", "13")
	var attempt wsAttempt
	resp, err := tr.RoundTrip(req.WithContext(httptrace.WithClientTrace(ctx, attempt.trace())))
	if err != nil {
		return attempt.reason(err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusForbidden:
		return "ws_forbidden"
	case 404, 429, 502, 503, 504, 522, 524, 525, 526:
		return "ws_http_" + strconv.Itoa(resp.StatusCode)
	}
	// SHA-1 is the RFC 6455 handshake constant, not an authentication scheme.
	digest := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if resp.StatusCode != 101 || !hasHeaderToken(resp.Header.Get("Connection"), "upgrade") || !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") || resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(digest[:]) {
		return "ws_upgrade"
	}
	return "ws_tunnel"
}
