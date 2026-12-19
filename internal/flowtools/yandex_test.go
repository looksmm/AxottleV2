package flowtools

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/axottle/internal/flowconfig"
)

func yandexFixture() dcCompileInput {
	f := balancedPoolInput()
	n := f.Nodes["node-ru5"]
	n.Domain = "origin.example.org"
	n.CDN = flowconfig.NewYandexOrigin(n.ID, n.Domain, "edge.example.org")
	f.Nodes[n.ID] = n
	f.Configurator.Mode = ConfiguratorModeInjectHosts
	f.Configurator.XHTTP = flowconfig.XHTTP{Managed: true, Mode: "auto", Connections: "2"}
	f.Blocks[1].Data = map[string]any{"assigned_node_ids": []any{n.ID}, "cdn_provider": "yandex", "protocol": "vless", "transport": "xhttp", "security": "none"}
	return f
}

func TestCDNPoolPreservesListener(t *testing.T) {
	f := yandexFixture()
	p := readPalette(t, f, "compiled")
	n := f.Nodes["node-ru5"]
	if len(p.Profiles) != 2 || !p.Palette.ViaEntry || p.Palette.Yandex[n.ID] != n.CDN {
		t.Fatal("missing CDN or transit")
	}
	var entry *compiledProfile
	for i := range p.Profiles {
		if p.Profiles[i].Role == "entry" {
			entry = &p.Profiles[i]
		}
	}
	if entry == nil {
		t.Fatal("missing entry")
	}
	in, _, err := pickEntryInbound(entry, n.ID)
	if err != nil || !n.acceptsCDN(in) || realityTargetOf(in) != "" {
		t.Fatal("bad listener", err, in)
	}
	if len(sliceAny(entry.Body["outbounds"])) < 3 || len(sliceAny(cloneMap(entry.Body["routing"])["rules"])) < 2 {
		t.Fatal("pools missing")
	}
	ensureEntryInboundCredentials(in, nil)
	frag := map[string]any{"inbounds": []any{in}}
	first := stringVal(in["tag"])
	live, active, err := mergeEntryWithPing(nil, frag, n.Domain, first, 9003, "61001", false)
	if err != nil || active != first {
		t.Fatal("first apply", err)
	}
	in["tag"] = "entry-second"
	live, active, err = mergeEntryWithPing(live, frag, n.Domain, "entry-second", 9003, "61002", true)
	if err != nil || active != first || len(sliceAny(live["inbounds"])) != 1 || !n.acceptsCDN(cloneMap(sliceAny(live["inbounds"])[0])) {
		t.Fatal("shared merge", err, active)
	}
	in["listen"] = "0.0.0.0"
	if _, _, e := mergeSharedEntryConfig(live, frag, n.Domain, "entry-second", 9003, "61003"); e == nil {
		t.Fatal("exposed local listener")
	}
}
func TestCDNEntryRejectsDrift(t *testing.T) {
	for k, v := range map[string]any{"security": "reality", "transport": "ws", "advanced": map[string]any{"port": 443}, "assigned_node_ids": []any{"node-ne1"}, "cdn_provider": "other", "transport_settings": map[string]any{"path": "/other"}} {
		f := yandexFixture()
		f.Blocks[1].Data[k] = v
		readPalette(t, f, "failed")
	}
	f := yandexFixture()
	n := f.Nodes["node-ru5"]
	n.Domain = "other.example.org"
	f.Nodes[n.ID] = n
	readPalette(t, f, "failed")
}
func TestCDNHostTLS(t *testing.T) {
	var req map[string]any
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if e := json.NewDecoder(r.Body).Decode(&req); e != nil {
			t.Error(e)
		}
		io.WriteString(w, `{"response":{"uuid":"id"}}`)
	}))
	defer mock.Close()
	rw := remnawaveClient{base: mock.URL, http: mock.Client(), transport: flowconfig.XHTTP{Managed: true, Connections: "10"}}
	y := yandexFixture().Nodes["node-ru5"].CDN
	for _, hidden := range []bool{false, true} {
		_, e := rw.writeHost(t.Context(), "id", hostUpsertParams{CDN: true, IsHidden: hidden, Address: y.Address, SNI: y.Address, Path: y.Path, Port: 443, VlessRouteID: 61111})
		x := cloneMap(req["xhttpExtraParams"])
		if e != nil || req["securityLayer"] != "TLS" || req["sni"] != y.Address || req["host"] != y.Address || req["alpn"] != "h2" || req["path"] != y.Path || x["uplinkHTTPMethod"] != "GET" || intVal(cloneMap(x["xmux"])["maxConnections"]) != 4 || intVal(req["vlessRouteId"]) != 61111 {
			t.Fatal(req, e)
		}
	}
}
func TestCDNOriginIdentity(t *testing.T) {
	ips := []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("10.0.0.1"), net.ParseIP("169.254.169.254"), net.ParseIP("1.2.3.4")}
	if yandexTarget("a.yccdn.ru.evil.org", ips) != "" || yandexTarget("notyccdn.ru", ips) != "" || yandexTarget("abc.topology.gslb.yccdn.ru.", ips) != "1.2.3.4" {
		t.Fatal("invalid DNS guard")
	}
	for _, tt := range []struct {
		body, cc string
		ok       bool
	}{{"x:nonce", "no-store", true}, {"x:old", "no-store", false}, {"x:nonce", "public", false}, {"x:nonce", "not-no-store", false}, {"x:nonce", "private, no-store", true}} {
		r := &http.Response{StatusCode: 200, ProtoMajor: 2, Header: http.Header{"Cache-Control": {tt.cc}}, Body: io.NopCloser(strings.NewReader(tt.body))}
		if cdnAnswer(r, "x", "nonce") != tt.ok {
			t.Fatal(tt)
		}
	}
}
