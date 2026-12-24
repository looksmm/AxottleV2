package flowprobe

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestManagedTLSTransports(t *testing.T) {
	const id = "12345678-4321-1234-abcd-0123456789ab"
	h := host{UUID: id, Address: "entry.example.org", SNI: "entry.example.org", Port: 9443, SecurityLayer: "DEFAULT", VlessRouteID: 8, Fingerprint: "chrome", XrayJSONTemplateUUID: id}
	h.Inbound.ConfigProfileUUID, h.Inbound.ConfigProfileInboundUUID = id, id
	// An older host can still carry HTTP fields until its next Apply.
	h.Path, h.XHTTPExtra = "/", json.RawMessage(`{"xPaddingBytes":"100-1000"}`)
	for _, tc := range []struct {
		network  string
		flow     *string
		wantFlow string
	}{
		{"tcp", nil, "xtls-rprx-vision"},
		{"raw", new(""), ""},
		{"raw", new("xtls-rprx-vision"), "xtls-rprx-vision"},
		{"grpc", nil, ""},
	} {
		t.Run(tc.network, func(t *testing.T) {
			p := profile{UUID: id, Inbounds: []ref{{UUID: id, Tag: "in"}}}
			if err := json.Unmarshal([]byte(`{"inbounds":[{"tag":"in","protocol":"vless","port":9443,"settings":{"decryption":"none"},"streamSettings":{"security":"tls","tlsSettings":{"alpn":["h2"],"serverName":"entry.example.org","minVersion":"1.3","certificates":[{"keyFile":"ignored"}]},"grpcSettings":{"serviceName":"Test","authority":"rpc.example.org","multiMode":true,"other":"ignored"},"sockopt":{"dialerProxy":"ignored"}}}]}`), &p.Config); err != nil {
				t.Fatal(err)
			}
			in := &p.Config.Inbounds[0]
			in.StreamSettings.Network, in.Settings.Flow = tc.network, tc.flow
			c := catalog{user: id, allowed: map[string]bool{id: true}, profiles: map[string]profile{id: p}}
			r := c.dial(t.Context(), h, "entry")
			if r.problem != "" || r.address != h.Address || r.inbound != id {
				t.Fatalf("managed TLS entry skipped: %s", r.problem)
			}
			raw, err := xrayConfig(r, "192.0.2.1", 1080, "test")
			if err != nil {
				t.Fatal(err)
			}
			for _, bad := range []string{"ignored", "allowInsecure", "certificates", "realitySettings", "xhttp", "xPaddingBytes", `"path"`} {
				if strings.Contains(string(raw), bad) {
					t.Fatalf("unexpected %s", bad)
				}
			}
			for _, want := range []string{routeUser(id, 8), `"port":9443`, `"security":"tls"`, `"serverName":"entry.example.org"`, `"alpn":["h2"]`, `"fingerprint":"chrome"`, `"minVersion":"1.3"`} {
				if !strings.Contains(string(raw), want) {
					t.Fatalf("missing %s", want)
				}
			}
			ss := r.outbound["streamSettings"].(map[string]any)
			user := r.outbound["settings"].(map[string]any)["vnext"].([]any)[0].(map[string]any)["users"].([]any)[0].(map[string]any)
			if flow, _ := user["flow"].(string); flow != tc.wantFlow {
				t.Fatalf("flow=%q", flow)
			}
			if tc.network == "grpc" {
				g := ss["grpcSettings"].(map[string]any)
				if ss["network"] != "grpc" || g["serviceName"] != "Test" || g["authority"] != "rpc.example.org" || g["multiMode"] != true {
					t.Fatal("wrong gRPC settings")
				}
			} else if ss["network"] != "raw" || ss["grpcSettings"] != nil {
				t.Fatal("wrong TCP settings")
			}
			f := flow{id: "abcd1234-flow", host: id, profile: id, inbound: id, address: h.Address, port: h.Port, node: "entry-node"}
			hidden := h
			hidden.IsHidden, hidden.Remark, hidden.UUID = true, "axo_abcd1234_r_entry", "hidden"
			c.hosts = []host{h, hidden}
			c.get = func(_ context.Context, path string, out any) error {
				if path != "/subscription-templates/"+id {
					t.Fatal(path)
				}
				return json.Unmarshal([]byte(`{"uuid":"`+id+`","templateType":"XRAY_JSON","templateJson":{"remnawave":{"injectHosts":[{"selector":{"type":"remarkRegex","pattern":"^axo_abcd1234_r_"}}]}}}`), out)
			}
			if routes := c.selectRoutes(t.Context(), f).routes; len(routes) != 1 || routes[0].name != "r_entry" || routes[0].node != f.node {
				t.Fatal("same TLS entry checked twice")
			}
			c.hosts[1].VlessRouteID++
			if routes := c.selectRoutes(t.Context(), f).routes; len(routes) != 2 || routes[1].problem != "" {
				t.Fatal("separate cascade route dropped")
			}
			for _, change := range []func(*host){
				func(v *host) { v.AllowInsecure = true },
				func(v *host) { v.VerifyPeerCertByName = "other.example.org" },
				func(v *host) { v.Port++ },
				func(v *host) { v.SNI = "other.example.org" },
				func(v *host) { v.Address = "other.example.org" },
			} {
				v := h
				change(&v)
				if got := c.dial(t.Context(), v, "entry"); got.problem != "entry_changed" || got.outbound != nil {
					t.Fatal("accepted changed host")
				}
			}
			original := in.StreamSettings
			for _, change := range []func(*stream){
				func(s *stream) { s.TLSSettings.MinVersion = "1.1" },
				func(s *stream) { s.TLSSettings.ALPN = []string{"http/1.1"} },
				func(s *stream) { s.TLSSettings.ServerName = "other.example.org" },
				func(s *stream) { s.Network = "unknown" },
			} {
				change(&in.StreamSettings)
				if got := c.dial(t.Context(), h, "entry"); got.problem == "" || got.outbound != nil {
					t.Fatal("accepted changed listener")
				}
				in.StreamSettings = original
			}
			in.Settings.Flow = new("unknown")
			if got := c.dial(t.Context(), h, "entry"); got.problem != "unsupported" || got.outbound != nil {
				t.Fatal("accepted unknown flow")
			}
		})
	}
}
