package flowprobe

import (
	"context"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

func TestWebSocketManagedProbe(t *testing.T) {
	const id = "12345678-4321-1234-abcd-0123456789ab"
	const user = "12345678-4321-5678-abcd-0123456789ab"
	h := host{UUID: id, Address: "web.example.org", Port: 443, SecurityLayer: "DEFAULT", VlessRouteID: 61500, SNI: "web.example.org", Path: "/events", Host: "web.example.org"}
	h.Inbound.ConfigProfileUUID, h.Inbound.ConfigProfileInboundUUID = id, id
	h.Fingerprint = "chrome"
	var p profile
	if err := json.Unmarshal([]byte(`{"uuid":"`+id+`","inbounds":[{"uuid":"`+id+`","tag":"ws"}],"config":{"inbounds":[{"tag":"ws","protocol":"vless","port":8443,"settings":{"decryption":"none"},"streamSettings":{"security":"tls","network":"ws","wsSettings":{"host":"web.example.org","path":"/events","headers":{"Authorization":"ignored"}},"tlsSettings":{"serverName":"origin.example.org","allowInsecure":true},"sockopt":{"dialerProxy":"ignored"}}}]}}`), &p); err != nil {
		t.Fatal(err)
	}
	c := catalog{user: user, profiles: map[string]profile{id: p}, allowed: map[string]bool{id: true}}
	r := c.dial(t.Context(), h, "entry")
	if r.problem != "" || r.ws == nil {
		t.Fatal(r.problem)
	}
	checkProbeWire(t, r)
	b, e := xrayConfig(r, "192.0.2.1", 1080, "random")
	if e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{"ignored", "allowInsecure", "origin.example.org", "realitySettings", "xhttpSettings"} {
		if strings.Contains(string(b), s) {
			t.Fatal("unreviewed setting copied", s)
		}
	}
	for _, s := range []string{routeUser(user, h.VlessRouteID), "192.0.2.1", "/events", "web.example.org", "http/1.1", `"fingerprint":"chrome"`} {
		if !strings.Contains(string(b), s) {
			t.Fatal("missing", s)
		}
	}
	for _, change := range []func(*host){func(h *host) { h.SNI = "other.example.org" }, func(h *host) { h.Host = "other.example.org" }, func(h *host) { h.Path = "/bad" }, func(h *host) { h.OverrideSniFromAddress = true }} {
		bad := h
		change(&bad)
		if v := c.dial(t.Context(), bad, "entry"); v.problem == "" || v.outbound != nil {
			t.Fatal("accepted inconsistent host")
		}
	}
}

func TestWebSocketDiagnostic(t *testing.T) {
	for _, test := range []struct {
		status   int
		accept   bool
		expected string
	}{{200, false, "ws_upgrade"}, {302, false, "ws_upgrade"}, {403, false, "ws_forbidden"}, {404, false, "ws_http_404"}, {502, false, "ws_http_502"}, {504, false, "ws_http_504"}, {526, false, "ws_http_526"}, {101, false, "ws_upgrade"}, {101, true, "ws_tunnel"}} {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/events" || r.Header.Get("Upgrade") != "websocket" || r.Header.Get("Authorization") != "" {
				t.Error("wrong request")
			}
			if test.status != 101 {
				w.WriteHeader(test.status)
				return
			}
			h := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
			key := base64.StdEncoding.EncodeToString(h[:])
			if !test.accept {
				key = "invalid"
			}
			conn, _, e := w.(http.Hijacker).Hijack()
			if e != nil {
				t.Error(e)
				return
			}
			defer conn.Close()
			fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: %s\r\n\r\n", key)
		}))
		w := wsCheck{endpoint: flowconfig.WebSocket{Host: "127.0.0.1", Path: "/events"}, port: srv.Listener.Addr().(*net.TCPAddr).Port}
		got := w.upgrade(context.Background(), srv.Client().Transport)
		srv.Close()
		if got != test.expected {
			t.Errorf("%+v => %s", test, got)
		}
	}
}

func TestWebPoolPublicAuthority(t *testing.T) {
	h := host{Address: "front.example.org", Host: "front.example.org", SNI: "front.example.org", Path: "/pool/abcdef01", Port: 443}
	s := stream{Security: "tls", Network: "ws", WSSettings: flowconfig.WebSocket{Host: "ws-abcdef01.edge.example.org", Path: h.Path}}
	r := wsRoute("user", "in", "example", h, s)
	if r.problem != "" || r.ws.endpoint.Host != h.Host {
		t.Fatal(r.problem)
	}
	s.WSSettings.Host = "ws-00000000.edge.example.org"
	if wsRoute("user", "in", "example", h, s).problem == "" {
		t.Fatal("wrong origin")
	}
}

func TestWebSocketAttemptStages(t *testing.T) {
	var a wsAttempt
	trace := a.trace()
	for _, tc := range []struct {
		issue, timeout string
		advance        func()
	}{
		{"ws_tcp", "ws_tcp_timeout", func() {}},
		{"ws_handshake", "ws_tls_timeout", trace.TLSHandshakeStart},
		{"ws_response", "ws_response_timeout", func() { trace.GotConn(httptrace.GotConnInfo{}) }},
	} {
		tc.advance()
		if got := a.reason(errors.New("failed")); got != tc.issue {
			t.Fatal(got)
		}
		if got := a.reason(fmt.Errorf("wrapped: %w", context.DeadlineExceeded)); got != tc.timeout {
			t.Fatal(got)
		}
	}
	if got := a.reason(&tls.CertificateVerificationError{Err: errors.New("mismatch")}); got != "ws_certificate" {
		t.Fatal(got)
	}
}

func TestWebSocketSiteOncePerAddressWithoutRedirect(t *testing.T) {
	var roots, upgrades atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected credentials")
		}
		switch r.URL.Path {
		case "/":
			roots.Add(1)
			if r.Method != "HEAD" || r.Header.Get("Upgrade") != "" {
				t.Error("wrong site request")
			}
			w.Header().Set("Location", "/do-not-follow")
			w.WriteHeader(302)
		case "/events":
			upgrades.Add(1)
			w.WriteHeader(504)
		default:
			t.Error("followed redirect")
		}
	}))
	defer srv.Close()
	w := wsCheck{endpoint: flowconfig.WebSocket{Host: "127.0.0.1", Path: "/events"}, port: srv.Listener.Addr().(*net.TCPAddr).Port}
	var sites siteChecks
	done := make(chan bool, 3)
	for i := 0; i < 3; i++ {
		go func() {
			code, site := w.inspect(t.Context(), srv.Listener.Addr().String(), &sites, srv.Client().Transport)
			done <- code == "ws_http_504" && site == 302
		}()
	}
	for range 3 {
		if !<-done {
			t.Error("site masked failure")
		}
	}
	if roots.Load() != 1 || upgrades.Load() != 3 {
		t.Fatal(roots.Load(), upgrades.Load())
	}
	code, site := w.diagnose(t.Context(), "127.0.0.1", &siteChecks{})
	if code != "ws_certificate" || site != -1 {
		t.Fatalf("%s %d", code, site)
	}
}

func TestWebSocketCarrierCountedOnce(t *testing.T) {
	const id = "12345678-4321-1234-abcd-0123456789ab"
	const user = "12345678-4321-5678-abcd-0123456789ab"
	h := host{UUID: id, Address: "web.example.org", Port: 443, SecurityLayer: "DEFAULT", VlessRouteID: 61500, SNI: "web.example.org", Path: "/events", Host: "web.example.org", XrayJSONTemplateUUID: id}
	h.Inbound.ConfigProfileUUID, h.Inbound.ConfigProfileInboundUUID = id, id
	other := h
	other.UUID = user
	other.IsHidden = true
	other.Remark = "axo_abcd1234_r_alpha"
	var p profile
	if err := json.Unmarshal([]byte(`{"uuid":"`+id+`","inbounds":[{"uuid":"`+id+`","tag":"ws"}],"config":{"inbounds":[{"tag":"ws","protocol":"vless","port":8443,"settings":{"decryption":"none"},"streamSettings":{"security":"tls","network":"ws","wsSettings":{"host":"web.example.org","path":"/events"}}}]}}`), &p); err != nil {
		t.Fatal(err)
	}
	c := catalog{user: user, profiles: map[string]profile{id: p}, allowed: map[string]bool{id: true}, get: func(ctx context.Context, path string, out any) error {
		if path != "/subscription-templates/"+id {
			t.Fatal("unexpected template")
		}
		return json.Unmarshal([]byte(`{"uuid":"`+id+`","templateType":"XRAY_JSON","templateJson":{"remnawave":{"injectHosts":[{"selector":{"type":"remarkRegex","pattern":"^axo_abcd1234_r_"}}]}}}`), out)
	}}
	f := flow{id: "abcd1234", host: id, inbound: id, profile: id, node: "alpha", address: h.Address, port: h.Port}
	c.hosts = []host{h, other}
	rows := c.selectRoutes(t.Context(), f).routes
	if len(rows) != 1 || rows[0].name != "r_alpha" || rows[0].node != "alpha" || rows[0].ws == nil {
		t.Fatal("carrier duplicated or lost")
	}
	for _, change := range []func(*host){func(x *host) { x.VlessRouteID++ }, func(x *host) { x.Path = "/wrong" }, func(x *host) { x.IsDisabled = true }} {
		c.hosts[1] = other
		change(&c.hosts[1])
		if len(c.selectRoutes(t.Context(), f).routes) != 2 {
			t.Fatal("lost distinct route or concealed an error")
		}
	}
}
