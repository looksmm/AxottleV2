package flowprobe

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDirectXHTTPTLSProbe(t *testing.T) {
	const id = "12345678-4321-1234-abcd-0123456789ab"
	const user = "12345678-4321-5678-abcd-0123456789ab"
	const name = "se.example.org"
	h := host{UUID: id, Address: name, Port: 443, SecurityLayer: "DEFAULT", VlessRouteID: 61500, SNI: name, Path: "/sweden", Host: name}
	h.Inbound.ConfigProfileUUID, h.Inbound.ConfigProfileInboundUUID = id, id
	h.XHTTPExtra = json.RawMessage(`{"xmux":{"maxConnections":4,"maxConcurrency":0,"hKeepAlivePeriod":60},"downloadSettings":{"address":"ignored"}}`)
	var p profile
	if err := json.Unmarshal([]byte(`{"config":{"inbounds":[{"tag":"entry-se","protocol":"vless","port":443,"settings":{"decryption":"none"},"streamSettings":{"security":"tls","network":"xhttp","xhttpSettings":{"host":"se.example.org","path":"/sweden","mode":"auto","downloadSettings":{"address":"ignored"}},"tlsSettings":{"alpn":["h2"],"serverName":"se.example.org","certificates":[{"keyFile":"ignored"}]},"sockopt":{"dialerProxy":"ignored"}}}]}}`), &p); err != nil {
		t.Fatal(err)
	}
	p.UUID = id
	p.Inbounds = []ref{{UUID: id, Tag: "entry-se"}}
	c := catalog{user: user, profiles: map[string]profile{id: p}, allowed: map[string]bool{id: true}}
	r := c.dial(t.Context(), h, "entry")
	if r.problem != "" || !r.directVLESSTLS() {
		t.Fatal("missing XHTTP TLS", r.problem)
	}
	checkProbeWire(t, r)
	data, e := xrayConfig(r, "192.0.2.1", 1080, "random")
	if e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{"ignored", "allowInsecure", "realitySettings", "certificates", "downloadSettings", "maxConcurrency"} {
		if strings.Contains(string(data), s) {
			t.Fatalf("inherited %s", s)
		}
	}
	for _, s := range []string{`"path":"/sweden"`, `"mode":"auto"`, `"minVersion":"1.2"`, `"maxConnections":"4"`, `"hKeepAlivePeriod":60`, `"serverName":"se.example.org"`, `"alpn":["h2"]`, routeUser(user, h.VlessRouteID)} {
		if !strings.Contains(string(data), s) {
			t.Fatalf("missing %s", s)
		}
	}
	for _, change := range []func(*host){
		func(v *host) { v.AllowInsecure = true },
		func(v *host) { v.VerifyPeerCertByName = "other.example.org" },
		func(v *host) { v.Port++ }, func(v *host) { v.Host = "unrelated.example.org" }, func(v *host) { v.SNI = "unrelated.example.org" }, func(v *host) { v.Path = "/old" }, func(v *host) { v.KeepSniBlank = true },
	} {
		v := h
		change(&v)
		if c.dial(t.Context(), v, "entry").problem == "" {
			t.Fatal("accepted altered entry")
		}
	}
}

func TestProbeALPNMatchesMeasuredLeg(t *testing.T) {
	s := stream{Network: "xhttp", Security: "tls"}
	s.XHTTPSettings.Mode = "packet-up"
	s.TLSSettings.ALPN = []string{"h2", "http/1.1"}
	h := host{ALPN: json.RawMessage(`"http/1.1"`)}
	if hostTransport(h, s) {
		t.Fatal("Host only allows HTTP/1.1, probe uses h2")
	}
	h.ALPN = json.RawMessage(`["h2","http/1.1"]`)
	if !hostTransport(h, s) {
		t.Fatal("managed h2 entry rejected")
	}
	s.Network = "ws"
	s.TLSSettings.ALPN = []string{"h2"}
	if hostTransport(host{}, s) {
		t.Fatal("WebSocket cannot use this origin")
	}
	s.Network, s.Security, h.SecurityLayer = "xhttp", "none", "TLS"
	s.TLSSettings.ALPN = nil
	if !hostTransport(h, s) {
		t.Fatal("CDN must validate h2 at the edge")
	}
	h.ALPN = json.RawMessage(`"http/1.1"`)
	if hostTransport(h, s) {
		t.Fatal("CDN h2 probe would not exercise this Host")
	}
}
