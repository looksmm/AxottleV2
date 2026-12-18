package flowprobe

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/axottle/internal/flowconfig"
)

func TestWebSocketManagedProbe(t *testing.T) {
	const id = "12345678-4321-1234-abcd-0123456789ab"
	const user = "12345678-4321-5678-abcd-0123456789ab"
	h := host{UUID: id, Address: "web.example.org", Port: 443, SecurityLayer: "DEFAULT", VlessRouteID: 61500, SNI: "web.example.org", Path: "/events", Host: "web.example.org"}
	h.Inbound.ConfigProfileUUID, h.Inbound.ConfigProfileInboundUUID = id, id
	var p profile
	if err := json.Unmarshal([]byte(`{"uuid":"`+id+`","inbounds":[{"uuid":"`+id+`","tag":"ws"}],"config":{"inbounds":[{"tag":"ws","protocol":"vless","port":8443,"settings":{"decryption":"none"},"streamSettings":{"security":"tls","network":"ws","wsSettings":{"host":"web.example.org","path":"/events","headers":{"Authorization":"ignored"}},"tlsSettings":{"serverName":"origin.example.org","allowInsecure":true},"sockopt":{"dialerProxy":"ignored"}}}]}}`), &p); err != nil {
		t.Fatal(err)
	}
	c := catalog{user: user, profiles: map[string]profile{id: p}, allowed: map[string]bool{id: true}}
	r := c.dial(t.Context(), h, "entry")
	if r.problem != "" || r.ws == nil {
		t.Fatal(r.problem)
	}
	b, e := xrayConfig(r, "192.0.2.1", 1080, "random")
	if e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{"ignored", "allowInsecure", "origin.example.org", "realitySettings", "xhttpSettings"} {
		if strings.Contains(string(b), s) {
			t.Fatal("unreviewed setting copied", s)
		}
	}
	for _, s := range []string{routeUser(user, h.VlessRouteID), "192.0.2.1", "/events", "web.example.org", "http/1.1"} {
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
	}{{200, false, "ws_upgrade"}, {302, false, "ws_upgrade"}, {403, false, "ws_forbidden"}, {101, false, "ws_upgrade"}, {101, true, "ws_tunnel"}} {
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
