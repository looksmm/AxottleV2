package flowprobe

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/netip"
	"os"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/xraytest"
)

func TestRouteIdentity(t *testing.T) {
	id := "12345678-4321-1234-abcd-0123456789ab"
	for n, want := range map[int]string{0: id, 1: "12345678-4321-0001-abcd-0123456789ab", 65535: "12345678-4321-ffff-abcd-0123456789ab", 65536: "", -1: ""} {
		if got := routeUser(id, n); got != want {
			t.Errorf("%d: %s", n, got)
		}
	}
	if routeUser("invalid", 12) != "" {
		t.Fatal("invalid id")
	}
}

func TestManagedEntryScope(t *testing.T) {
	const id = "12345678-4321-1234-abcd-0123456789ab"
	const user = "12345678-4321-5678-abcd-0123456789ab"
	f := flow{id: "abcd1234-flow", host: id, inbound: id, profile: id, address: "example.org", port: 443}
	h := host{UUID: id, Address: f.address, Port: f.port, VlessRouteID: 9, SecurityLayer: "DEFAULT", XrayJSONTemplateUUID: id}
	h.Inbound.ConfigProfileUUID, h.Inbound.ConfigProfileInboundUUID = id, id
	other := h
	other.UUID = "other"
	other.Remark = "axo_abcd1234_r_entry_exit"
	other.VlessRouteID = 255
	other.IsHidden = true
	direct := other
	direct.Remark = "axo_abcd1234_d_exit"
	direct.VlessRouteID = 0
	direct.Address = "exit.example.org"
	direct.Port = 2053
	f.exits = []entryBinding{{node: "exit", profile: id, address: direct.Address, tag: "in", port: 2053}}
	outside := other
	outside.Remark = "axo_deadbeef_r_entry_exit"
	extra := other
	extra.Remark = "axo_abcd1234_ai_r_entry_exit"
	private := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	c := catalog{user: user, hosts: []host{h, other, direct, outside, extra}, profiles: map[string]profile{}, allowed: map[string]bool{id: true}}
	c.get = func(ctx context.Context, path string, out any) error {
		var body string
		switch path {
		case "/config-profiles/" + id:
			body = `{"uuid":"` + id + `","inbounds":[{"uuid":"` + id + `","tag":"in"}],"config":{"inbounds":[{"tag":"in","protocol":"vless","settings":{"decryption":"none"},"streamSettings":{"security":"reality","network":"xhttp","realitySettings":{"privateKey":"` + private + `","serverNames":["example.org"],"shortIds":["76"]},"xhttpSettings":{"path":"/test","extra":{"downloadSettings":{"address":"dont-follow"}}}}}]}}`
		case "/subscription-templates/" + id:
			body = `{"uuid":"` + id + `","templateType":"XRAY_JSON","templateJson":{"remnawave":{"injectHosts":[{"selector":{"type":"remarkRegex","pattern":"^axo_abcd1234_r_"}},{"selector":{"type":"remarkRegex","pattern":"^axo_abcd1234_d_"}}]},"outbounds":[{"protocol":"freedom"}]}}`
		default:
			t.Fatalf("unexpected lookup %s", path)
		}
		return json.Unmarshal([]byte(body), out)
	}
	p := c.selectRoutes(context.Background(), f)
	for _, tc := range []struct {
		id, kind, reply, want string
		e                     error
	}{
		{"", "", "", "template_missing", nil},
		{"bad", "", "", "template_id", nil},
		{id, "", "", "template_timeout", context.DeadlineExceeded},
		{id, "", "", "template_lookup", context.Canceled},
		{id, "XRAY_JSON", user, "template_mismatch", nil},
		{id, "MIHOMO", id, "template_format", nil},
	} {
		t.Run(tc.want, func(t *testing.T) {
			probe := c
			probe.hosts = []host{h}
			probe.hosts[0].XrayJSONTemplateUUID = tc.id
			probe.get = func(ctx context.Context, path string, out any) error {
				if tc.e != nil {
					return tc.e
				}
				return json.Unmarshal([]byte(`{"uuid":"`+tc.reply+`","templateType":"`+tc.kind+`","templateJson":{}}`), out)
			}
			routes := probe.selectRoutes(t.Context(), f).routes
			if len(routes) != 2 || routes[1].problem != tc.want {
				t.Fatal(routes)
			}
		})
	}
	if len(p.routes) != 3 || p.direct != 1 || p.routes[1].problem != "" || p.routes[2].problem != "" || p.routes[2].node != "exit" || p.routes[2].address != direct.Address {
		t.Fatal("wrong direct routes")
	}
	for _, change := range []func(*host){
		func(h *host) { h.Port = 12053 }, func(h *host) { h.Address = "other.example.org" }, func(h *host) { h.VlessRouteID = 255 }, func(h *host) { h.Inbound.ConfigProfileUUID = user },
	} {
		change(&c.hosts[2])
		if got := c.selectRoutes(t.Context(), f); len(got.routes) != 3 || got.routes[2].problem != "entry_changed" || got.routes[2].outbound != nil {
			t.Fatal("unbound direct route")
		}
		c.hosts[2] = direct
	}
	if p.routes[2].name != "d_exit" {
		t.Fatal("wrong routes")
	}
	checkProbeWire(t, p.routes[1])
	b, err := xrayConfig(p.routes[1], "203.0.113.1", 1080, "random")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"privateKey", private, user, "dont-follow", "freedom"} {
		if strings.Contains(string(b), bad) {
			t.Fatalf("unwanted value %s", bad)
		}
	}
	if !strings.Contains(string(b), routeUser(user, 255)) || !strings.Contains(string(b), "127.0.0.1") {
		t.Fatal("incorrect route")
	}
	// Secondary entry must match a deployed profile, address, port and active tag.
	alt := other
	alt.Address = "second.example.org"
	alt.Inbound.ConfigProfileUUID = user
	if got := c.relay(t.Context(), f, h, alt, "reserve"); got.problem != "entry_changed" {
		t.Fatal("unowned profile")
	}
	f.entries = []entryBinding{{node: "second", profile: user, tag: "in", address: alt.Address, port: alt.Port}}
	prof := c.profiles[id]
	prof.UUID = user
	c.profiles[user] = prof
	if got := c.relay(t.Context(), f, h, alt, "reserve"); got.problem != "" || got.node != "second" || got.address != alt.Address {
		t.Fatal("valid secondary relay rejected", got.problem)
	}
	f.entries[0].tag = "different"
	if got := c.relay(t.Context(), f, h, alt, "reserve"); got.problem != "entry_changed" {
		t.Fatal("unowned inbound")
	}
	c.allowed[id] = false
	if got, e := c.missingInbounds(t.Context(), f); e != nil || len(got) != 1 || got[0] != id || c.allowed[id] {
		t.Fatal("proposal must be unique and read-only", got, e)
	}
	f.exits[0].tag = "different"
	if _, e := c.missingInbounds(t.Context(), f); e == nil {
		t.Fatal("unowned direct target")
	}
	f.exits[0].tag = "in"
	if got := c.selectRoutes(context.Background(), f); len(got.routes) != 1 || got.routes[0].problem != "no_access" {
		t.Fatal("missing account access")
	}
	f.port = 8443
	if got := c.selectRoutes(context.Background(), f); got.routes[0].problem != "entry_changed" {
		t.Fatal("stale binding")
	}
}

func TestProbeDoesNotReportUnknownAsHealthy(t *testing.T) {
	for _, tc := range []struct {
		statuses []string
		want     string
	}{{nil, "unknown"}, {[]string{"ok", "unknown"}, "unknown"}, {[]string{"ok", "failed"}, "degraded"}, {[]string{"failed"}, "critical"}, {[]string{"ok", "ok"}, "healthy"}} {
		var r []result
		for _, s := range tc.statuses {
			r = append(r, result{Status: s})
		}
		if got, _ := summarize(r); got != tc.want {
			t.Error(tc.statuses, got)
		}
	}
	for _, raw := range []string{"::1", "10.0.0.1", "100.64.0.1", "127.0.0.1", "::ffff:192.168.0.1", "fe80::1", "169.254.169.254"} {
		if publicIP(netip.MustParseAddr(raw)) {
			t.Fatal(raw)
		}
	}
}

func TestHysteriaHealth(t *testing.T) {
	const id = "12345678-4321-1234-abcd-0123456789ab"
	const user = "12345678-4321-5678-abcd-0123456789ab"
	h := host{UUID: id, Address: "example.org", Port: 443, SecurityLayer: "DEFAULT"}
	h.Inbound.ConfigProfileUUID, h.Inbound.ConfigProfileInboundUUID = id, id
	var p profile
	if err := json.Unmarshal([]byte(`{"uuid":"`+id+`","inbounds":[{"uuid":"`+id+`","tag":"hy"}],"config":{"inbounds":[{"tag":"hy","protocol":"hysteria","port":443,"settings":{"version":2},"streamSettings":{"security":"tls","network":"hysteria","hysteriaSettings":{"version":2,"auth":"ignored"},"tlsSettings":{"serverName":"example.org","alpn":["h3"],"allowInsecure":true},"sockopt":{"dialerProxy":"ignored"}}}]}}`), &p); err != nil {
		t.Fatal(err)
	}
	c := catalog{user: user, profiles: map[string]profile{id: p}, allowed: map[string]bool{id: true}}
	r := c.dial(t.Context(), h, "entry")
	if r.problem != "" || r.outbound["protocol"] != "hysteria" {
		t.Fatal(r.problem)
	}
	if r.outbound["streamSettings"].(map[string]any)["tlsSettings"].(map[string]any)["fingerprint"] != "chrome" {
		t.Fatal("lost the client TLS default emitted by Remnawave")
	}
	checkProbeWire(t, r)
	b, e := xrayConfig(r, "192.0.2.1", 1080, "random")
	if e != nil || !strings.Contains(string(b), user) || !strings.Contains(string(b), `"address":"192.0.2.1"`) || strings.Contains(string(b), "ignored") || strings.Contains(string(b), "allowInsecure") {
		t.Fatal("wrong Hysteria probe")
	}
	if c.relay(t.Context(), flow{}, h, h, "hidden").problem != "" {
		t.Fatal("hidden relay skipped")
	}
	h.VlessRouteID = 60001
	if c.dial(t.Context(), h, "entry").problem == "" {
		t.Fatal("VLESS route leaked")
	}
}

func TestIndependentCatalogs(t *testing.T) {
	cache := catalogCache{}
	reads, opens := 0, 0
	read := func(ctx context.Context, id, secret string) (string, error) {
		reads++
		if id == "one" {
			return "", context.DeadlineExceeded
		}
		return "ok", nil
	}
	open := func(ctx context.Context, f flow, token string) (*catalog, string) { opens++; return &catalog{}, "" }
	for _, id := range []string{"one", "two", "one", "two"} {
		resolved, err := cache.resolve(t.Context(), flow{connection: id}, read, open)
		if err != nil || id == "one" && (resolved.problem != "connection_token" || resolved.c != nil) || id == "two" && resolved.c == nil {
			t.Fatal(id, err)
		}
	}
	empty, err := cache.resolve(t.Context(), flow{connection: "blank"}, func(context.Context, string, string) (string, error) { return " ", nil }, open)
	if err != nil || empty.problem != "connection_token" || empty.c != nil {
		t.Fatal("empty token")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := cache.resolve(ctx, flow{connection: "two"}, read, open); err != context.Canceled || opens != 1 || reads != 2 {
		t.Fatal(err, opens, reads)
	}
}
func TestProbeHistoryContext(t *testing.T) {
	res := result{Name: "r_exit", Kind: "websocket", Status: "failed", SiteHTTP: 200, Attempts: 2, Code: "ws_response_timeout"}
	values := []result{res, {Name: "template", Kind: "template", Status: "unknown", Code: "template_timeout"}}
	expected, known := coverage(values, 5)
	_, counts := summarize(values)
	if expected != 5 || known || counts["critical"] != 1 || counts["healthy"] != 0 {
		t.Fatal(expected, known, counts)
	}
	raw := historyDetail(flow{version: "v1", short: "private", address: "secret"}, res, expected, known, 1)
	var d map[string]any
	if json.Unmarshal(raw, &d) != nil || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "secret") || d["attempts"] != float64(2) || d["site_http"] != float64(200) || d["node_source"] != "entry_fallback" || d["check_kind"] != "websocket" {
		t.Fatal(string(raw))
	}
}

func TestManagedRealityTransports(t *testing.T) {
	const id = "12345678-4321-1234-abcd-0123456789ab"
	h := host{Address: "entry.example.org", Port: 443, SecurityLayer: "DEFAULT", VlessRouteID: 8}
	h.Inbound.ConfigProfileUUID, h.Inbound.ConfigProfileInboundUUID = id, id
	c := catalog{user: id, allowed: map[string]bool{id: true}, profiles: map[string]profile{}}
	for _, tc := range []struct {
		net    string
		flow   *string
		want   string
		reject bool
	}{
		{"tcp", nil, "xtls-rprx-vision", false}, {"raw", new(""), "", false}, {"raw", new("xtls-rprx-vision"), "xtls-rprx-vision", false},
		{"grpc", nil, "", false}, {"raw", new("other"), "", true}, {"unknown", nil, "", true},
		{"xhttp", new("xtls-rprx-vision"), "", true},
	} {
		p := profile{UUID: id, Inbounds: []ref{{UUID: id, Tag: "in"}}}
		raw, _ := json.Marshal(map[string]any{"inbounds": []any{map[string]any{"tag": "in", "protocol": "vless", "settings": map[string]any{"decryption": "none", "flow": tc.flow},
			"streamSettings": map[string]any{"security": "reality", "network": tc.net,
				"realitySettings": map[string]any{"privateKey": base64.RawURLEncoding.EncodeToString(make([]byte, 32)), "serverNames": []string{h.Address}, "shortIds": []string{"76"}},
				"grpcSettings":    map[string]any{"authority": "test.example.org", "serviceName": "Test", "multiMode": true, "other": "not-copied"},
			}}}})
		if err := json.Unmarshal(raw, &p.Config); err != nil {
			t.Fatal(err)
		}
		c.profiles[id] = p
		r := c.dial(t.Context(), h, "entry")
		if tc.reject {
			if r.problem != "unsupported" || r.outbound != nil {
				t.Fatal("unexpected transport accepted", tc.net)
			}
			continue
		}
		if r.problem != "" {
			t.Fatal(tc.net, r.problem)
		}
		checkProbeWire(t, r)
		ss := r.outbound["streamSettings"].(map[string]any)
		u := r.outbound["settings"].(map[string]any)
		flow, _ := u["flow"].(string)
		if flow != tc.want || u["id"] != routeUser(id, 8) || ss["xhttpSettings"] != nil {
			t.Fatal("wrong probe settings", tc.net)
		}
		if tc.net == "grpc" {
			g := ss["grpcSettings"].(map[string]any)
			if len(g) != 3 || g["serviceName"] != "Test" || g["authority"] != "test.example.org" || g["multiMode"] != true {
				t.Fatal(g)
			}
		} else if ss["network"] != "raw" || ss["grpcSettings"] != nil {
			t.Fatal("not raw")
		}
	}
}

// These fixtures exercise the exact serialization passed to the scheduler's
// child. The external parser is only run against synthetic, local test data.
func checkProbeWire(t *testing.T, r route) {
	t.Helper()
	before, _ := json.Marshal(r.outbound)
	for _, addr := range []string{"192.0.2.1", "2001:db8::1"} {
		raw, err := xrayConfig(r, addr, 1080, "test-only")
		if err != nil {
			t.Fatal(err)
		}
		after, _ := json.Marshal(r.outbound)
		if !bytes.Equal(before, after) || bytes.Contains(raw, []byte(`"vnext"`)) || !bytes.Contains(raw, []byte(`"address":"`+addr+`"`)) {
			t.Fatal("invalid serialized route or changed probe plan")
		}
		if os.Getenv("XRAY_BIN") != "" {
			xraytest.Check(t, raw)
		}
	}
}
