package flowprobe

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/looksmm/axottle/internal/flowconfig"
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
	raw, _ := json.Marshal(r.outbound)
	if r.problem != "" || r.address != y.Address || !strings.Contains(string(raw), routeUser(user, 61111)) || !strings.Contains(string(raw), `"security":"tls"`) {
		t.Fatalf("invalid CDN probe %s %s", r.problem, raw)
	}
	x["downloadSettings"] = map[string]any{"address": "localhost"}
	h.XHTTPExtra, _ = json.Marshal(x)
	if r = c.dial(t.Context(), h, "test"); r.problem != "cdn_identity" || r.outbound != nil {
		t.Fatal("unexpected override accepted")
	}
}
