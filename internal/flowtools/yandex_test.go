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
		if flowconfig.ValidCDNAnswer(r, "x", "nonce") != tt.ok {
			t.Fatal(tt)
		}
	}
}

func TestCDNCascadeFamilies(t *testing.T) {
	for _, mode := range []string{"ipv4", "mixed", "ipv6", "pool"} {
		t.Run(mode, func(t *testing.T) {
			f := yandexFixture()
			n := f.Nodes["node-ru5"]
			data := f.Blocks[1].Data
			switch mode {
			case "ipv4":
				n.IPv6 = ""
				f.Nodes[n.ID] = n
				data["cdn_family"] = "ipv4"
			case "mixed":
				data["cdn_family"] = "ipv4"
				data["cdn_routes"] = map[string]any{flowconfig.CDNRouteKey("pool-ai/pool/ai-t1", "node-ne1"): "ipv6"}
			case "ipv6":
				data["cdn_family"] = "ipv6"
				// A pool with no saved IPv6 preference still allows explicit IPv6.
				delete(f.Pools["grp-eu"].Blocks[1].Data, "advanced")
			}
			before, _ := json.Marshal(f.Pools)
			p := readPalette(t, f, "compiled")
			e, tr := &p.Profiles[0], &p.Profiles[1]
			bindings, err := transitBindings(e, f.Nodes)
			if err != nil {
				t.Fatal(err)
			}
			active := map[string][]activeTransitInbound{}
			for _, id := range tr.NodeIDs {
				cfg, list, _, _, err := buildPerExitNodeConfig(id, f.Nodes[id], tr, nil, nil, testServiceID, false, extractEntryClientTransport(e))
				if err != nil {
					t.Fatal(err)
				}
				if id == "node-ne2" && mode != "pool" {
					addr := f.Nodes[id].IP
					if mode == "ipv6" {
						addr = f.Nodes[id].IPv6
					}
					in := cloneMap(sliceAny(cfg["inbounds"])[0])
					if in["listen"] != addr {
						t.Fatalf("listen %v expected %s", in["listen"], addr)
					}
					in["listen"] = f.Nodes[id].IPv6
					if mode == "ipv6" {
						in["listen"] = f.Nodes[id].IP
					}
					cfg["inbounds"] = []any{in}
					merged, _, _, _, err := buildPerExitNodeConfig(id, f.Nodes[id], tr, cfg, list, testServiceID, false, extractEntryClientTransport(e))
					if err != nil || cloneMap(sliceAny(merged["inbounds"])[0])["listen"] != "::" {
						t.Fatal("shared exit lost a family", err)
					}
				}
				for i := range list {
					list[i].ProfileUUID = id
					list[i].InboundUUID = list[i].Tag
				}
				active[id] = list
			}
			outs, _, _, _, err := rebindTransitOutbounds(e, tr, active, f.Nodes, &transitAccess{vless: testServiceID})
			if err != nil {
				t.Fatal(err)
			}
			v4, v6 := 0, 0
			for _, item := range entryTransitOutbounds(outs, bindings[n.ID]) {
				o := item.(map[string]any)
				tag := stringVal(o["tag"])
				targets := e.OutboundNodeIDs[tag]
				if len(targets) == 0 {
					continue
				}
				exit := f.Nodes[targets[0]]
				peer := o["settings"].(map[string]any)["vnext"].([]any)[0].(map[string]any)
				rs := o["streamSettings"].(map[string]any)["realitySettings"].(map[string]any)
				if rs["serverName"] != exit.Domain {
					t.Fatal("SNI changed")
				}
				if mode == "ipv4" || mode == "mixed" && e.OutboundBlockIDs[tag] != "pool-ai/pool/ai-t1" {
					if peer["address"] != exit.IP || o["sendThrough"] != nil {
						t.Fatal("IPv4 rebind", tag, peer["address"], o["sendThrough"])
					}
					v4++
				} else {
					if peer["address"] != exit.IPv6 || o["sendThrough"] != n.IPv6 {
						t.Fatal("IPv6 rebind", tag, peer["address"], o["sendThrough"])
					}
					v6++
				}
			}
			if v4+v6 != 3 || mode == "mixed" && v6 != 1 {
				t.Fatal("unexpected route counts", v4, v6)
			}
			after, _ := json.Marshal(f.Pools)
			if string(before) != string(after) {
				t.Fatal("shared pool was modified")
			}
			stale := f.Nodes["node-ne2"]
			stale.IP = "1.2.3.8"
			stale.IPv6 = "2a05:541:176:801c::8"
			f.Nodes[stale.ID] = stale
			if _, err := transitBindings(e, f.Nodes); err == nil {
				t.Fatal("stale plan accepted")
			}
		})
	}
}
func TestCDNRejectsUnavailableFamily(t *testing.T) {
	for _, family := range []string{"pool", "ipv4", "ipv6", "invalid"} {
		f := yandexFixture()
		f.Blocks[1].Data["cdn_family"] = family
		n := f.Nodes["node-ru5"]
		n.IPv6 = ""
		f.Nodes[n.ID] = n
		out := f.Nodes["node-ne2"]
		out.IP = "127.0.0.1"
		f.Nodes[out.ID] = out
		readPalette(t, f, "failed")
	}
}

func TestCDNIPv4EntryRequired(t *testing.T) {
	f := yandexFixture()
	f.Blocks[1].Data["cdn_family"] = "ipv4"
	n := f.Nodes["node-ru5"]
	n.IP = n.IPv6
	f.Nodes[n.ID] = n
	readPalette(t, f, "failed")
}

func TestCDNPoolWithDomain(t *testing.T) {
	f := yandexFixture()
	delete(f.Pools["grp-eu"].Blocks[1].Data, "advanced")
	p := readPalette(t, f, "compiled")
	e := &p.Profiles[0]
	if _, err := transitBindings(e, f.Nodes); err != nil {
		t.Fatal(err)
	}
	for tag, leg := range e.CDNRoutes {
		if e.OutboundBlockIDs[tag] == "pool-eu/pool/eu-t2" {
			if leg.Family != "pool" || leg.Source != "" || leg.Address != f.Nodes["node-ne2"].Domain {
				t.Fatal(leg)
			}
			return
		}
	}
	t.Fatal("missing pool member")
}
