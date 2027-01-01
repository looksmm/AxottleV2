package flowprobe

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

func TestYandexRoute(t *testing.T) {
	const pid = "10000000-0000-4000-8000-000000000001"
	const user = "10000000-0000-4000-8000-000000000002"
	y := flowconfig.NewYandexOrigin("node", "origin.example.org", "edge.example.org")
	h := host{Address: y.Address, Host: y.Address, SNI: y.Address, SecurityLayer: "TLS", Path: y.Path, Port: 443, VlessRouteID: 61111}
	h.Inbound.ConfigProfileUUID = pid
	h.Inbound.ConfigProfileInboundUUID = "local"
	x := flowconfig.YandexClient(y.Path)
	h.XHTTPExtra, _ = json.Marshal(x)
	p := profile{UUID: pid, Inbounds: []ref{{UUID: "local", Tag: "entry-cdn"}}}
	if err := json.Unmarshal([]byte(`{"inbounds":[{"listen":"127.0.0.1","port":9003,"tag":"entry-cdn","protocol":"vless","settings":{"decryption":"none"},"streamSettings":{"network":"xhttp","security":"none","xhttpSettings":{"path":"`+y.Path+`","mode":"packet-up"}}}]}`), &p.Config); err != nil {
		t.Fatal(err)
	}
	c := catalog{user: user, allowed: map[string]bool{"local": true}, profiles: map[string]profile{pid: p}}
	r := c.dial(t.Context(), h, "test")
	checkProbeWire(t, r)
	raw, _ := json.Marshal(r.outbound)
	if r.problem != "" || r.address != y.Address || !strings.Contains(string(raw), routeUser(user, 61111)) || !strings.Contains(string(raw), `"security":"tls"`) {
		t.Fatalf("invalid CDN probe %s %s", r.problem, raw)
	}
	h.UUID = "public"
	h.XrayJSONTemplateUUID = pid
	hidden := h
	hidden.UUID, hidden.IsHidden, hidden.Remark = "hidden", true, "axo_12345678_r_exit"
	c.hosts = []host{h, hidden}
	c.get = func(ctx context.Context, path string, out any) error {
		return json.Unmarshal([]byte(`{"uuid":"`+pid+`","templateType":"XRAY_JSON","templateJson":{"remnawave":{"injectHosts":[{"selector":{"type":"remarkRegex","pattern":"^axo_12345678_r_"}}]}}}`), out)
	}
	f := flow{id: "12345678", node: "node", host: h.UUID, profile: pid, inbound: "local", address: h.Address, port: h.Port}
	if plan := c.selectRoutes(t.Context(), f); len(plan.routes) != 1 || plan.routes[0].name != "r_exit" || plan.routes[0].node != f.node || plan.routes[0].problem != "" {
		t.Fatal("duplicate or missing CDN route")
	}
	c.hosts[1].VlessRouteID++
	if plan := c.selectRoutes(t.Context(), f); len(plan.routes) != 2 {
		t.Fatal("different route IDs collapsed")
	}
	x["uplinkChunkSize"], x["scMaxEachPostBytes"] = 16384, 32768
	h.XHTTPExtra, _ = json.Marshal(x)
	r = c.dial(t.Context(), h, "old")
	raw, _ = json.Marshal(r.outbound)
	if r.problem != "" || !strings.Contains(string(raw), `"uplinkChunkSize":16384`) {
		t.Fatal("previous managed preset no longer monitored")
	}
	x["downloadSettings"] = map[string]any{"address": "localhost"}
	h.XHTTPExtra, _ = json.Marshal(x)
	if r = c.dial(t.Context(), h, "test"); r.problem != "cdn_identity" || r.outbound != nil {
		t.Fatal("unexpected override accepted")
	}
}

type testCDNRT func(*http.Request) (*http.Response, error)

func (f testCDNRT) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestCDNTunnelDiagnosis(t *testing.T) {
	y := flowconfig.NewYandexOrigin("node", "origin.example.org", "edge.example.org")
	r := route{name: "r_exit", cdnPath: y.Path, address: y.Address}
	for _, tc := range []struct {
		label, code string
		count       int
	}{
		{"stale", "cdn_origin", 1}, {"cached", "cdn_origin", 1}, {"redirect", "cdn_origin", 1}, {"h1", "cdn_origin", 1}, {"oversize", "cdn_large_request", 2}, {"healthy_http", "cdn_tunnel", 2},
	} {
		t.Run(tc.label, func(t *testing.T) {
			calls := 0
			prev := ""
			rt := testCDNRT(func(req *http.Request) (*http.Response, error) {
				nonce := req.URL.Query().Get("probe")
				if nonce == "" || nonce == prev || req.URL.Path != y.Path+"/health" || req.URL.Host != y.Address || req.URL.Scheme != "https" || req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" || len(req.Header.Get("X-Axottle-Check")) != calls*base64.RawURLEncoding.EncodedLen(flowconfig.YandexUploadBytes) {
					t.Fatal("invalid health request")
				}
				prev = nonce
				calls++
				resp := &http.Response{StatusCode: 200, ProtoMajor: 2, Header: http.Header{"Cache-Control": {"no-store"}}}
				switch tc.label {
				case "stale":
					nonce = "old"
				case "cached":
					resp.Header.Set("X-Cache", "HIT")
				case "redirect":
					resp.StatusCode = 302
				case "h1":
					resp.ProtoMajor = 1
				case "oversize":
					if calls == 2 {
						resp.StatusCode = 431
					}
				}
				resp.Body = io.NopCloser(strings.NewReader(y.Path + ":" + nonce))
				return resp, nil
			})
			got := r.inspectCDN(t.Context(), rt)
			if got.Status != "failed" || got.Code != tc.code || got.Name != r.name || calls != tc.count {
				t.Fatalf("got %+v after %d calls", got, calls)
			}
		})
	}
}
