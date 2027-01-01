package flowtools

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"fmt"
	"github.com/looksmm/AxottleV2-sdk/tcprelay"
	"github.com/looksmm/AxottleV2/internal/geoassets"
)

func transportPlan(t *testing.T, in dcCompileInput) compiledPlanDoc {
	t.Helper()
	doc, _, err := buildDirectCompilePlan(in)
	if err != nil || doc["status"] != "compiled" {
		t.Fatalf("compile: %v %v", err, doc["issues"])
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var p compiledPlanDoc
	if err = json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTransportEntryPerNode(t *testing.T) {
	in := balancedPoolInput()
	in.Nodes["second"] = nodeMeta{ID: "second", Name: "R2", IP: "1.2.3.8", IPv6: "2001:db8:6::1", Domain: "second.example.org"}
	data := in.Blocks[1].Data
	data["assigned_node_ids"] = []any{"node-ru5", "second"}
	data["reality"].(map[string]any)["serverNames"] = []any{"", "ru1.rubube.pro", " "}
	p := transportPlan(t, in)
	profile := &p.Profiles[0]
	if !domainsMatch(p.NodeDomains, in.Nodes) || p.NodeDomains["second"] != "second.example.org" || p.NodeDomains["node-ne1"] == "" {
		t.Fatal("missing node snapshot", p.NodeDomains)
	}
	var last string
	for _, id := range []string{"node-ru5", "second"} {
		m, b, err := pickEntryInbound(profile, id)
		want := in.Nodes[id].Domain
		tag := stringVal(m["tag"])
		if err != nil || b != "entry-1" || tag == last || entrySNI(m, "") != want || realityTargetOf(m) != want+":8443" {
			t.Fatal("wrong listener", err, b, id, tag, entrySNI(m, ""), realityTargetOf(m))
		}
		rules := filterRulesForInbound(sliceAny(profile.Body["routing"].(map[string]any)["rules"]), tag)
		if len(rules) < 2 {
			t.Fatal("missing pool route", tag, len(rules))
		}
		for _, raw := range rules {
			if !slices.Equal(sliceStrings(raw.(map[string]any)["inboundTag"]), []string{tag}) {
				t.Fatal("foreign rule")
			}
		}
		last = tag
	}
	n := in.Nodes["second"]
	n.Domain = ""
	in.Nodes["second"] = n
	if domainsMatch(p.NodeDomains, in.Nodes) {
		t.Fatal("stale plan matched")
	}
	if d, _, _ := buildDirectCompilePlan(in); d["status"] != "failed" {
		t.Fatal("used the first domain for an unbound node")
	}
	data["manual_reality"] = true
	data["reality"] = map[string]any{"dest": "custom.example.org:10443", "serverNames": []any{"", " one.example.org ", "two.example.org", " "}}
	p = transportPlan(t, in)
	second, _, _ := pickEntryInbound(&p.Profiles[0], "second")
	rs := second["streamSettings"].(map[string]any)["realitySettings"].(map[string]any)
	if !slices.Equal(sliceStrings(rs["serverNames"]), []string{"one.example.org", "two.example.org"}) || realityTargetOf(second) != "custom.example.org:10443" {
		t.Fatal("lost explicit SNI")
	}
}

func TestTransportDomainFallbackDB(t *testing.T) {
	db := engineFixture(t, "nodes decoy_site_deployments")
	fixtureSQL(t, db, `INSERT INTO nodes(id,project_id,name,ip,domain,status) VALUES('n','project','Entry','1.2.3.4','','online');
 INSERT INTO decoy_site_deployments(id,template_id,node_id,domain,deploy_status,metadata_json) VALUES('a','inkdown','n','SITE.EXAMPLE.ORG','deployed','{"active_version":"v1"}')`)
	check := func(current, want, version string) {
		t.Helper()
		nodes := map[string]nodeMeta{"n": {ID: "n", Domain: current}}
		if err := loadManagedSites(t.Context(), db, "project", nodes); err != nil || nodes["n"].Domain != want || nodes["n"].siteVersion != version {
			t.Fatal(nodes, err)
		}
	}
	check("", "site.example.org", "v1")
	fixtureSQL(t, db, `INSERT INTO decoy_site_deployments(id,template_id,node_id,domain,deploy_status,metadata_json) VALUES('b','inkdown','n','other.example.org','deployed','{"active_version":"v2"}')`)
	check("", "", "")
	fixtureSQL(t, db, `UPDATE nodes SET domain='other.example.org' WHERE id='n'`)
	check("other.example.org", "other.example.org", "v2")
	fixtureSQL(t, db, `UPDATE decoy_site_deployments SET enabled=false WHERE id='b'`)
	check("other.example.org", "other.example.org", "")
}

func TestTransportCascadeTLSAndFlow(t *testing.T) {
	for _, network := range []string{"tcp", "grpc"} {
		for _, security := range []string{"tls", "reality"} {
			in := balancedPoolInput()
			data := in.Blocks[1].Data
			data["transport"], data["security"], data["advanced"] = network, security, map[string]any{"port": 9443}
			data["transport_settings"] = map[string]any{"authority": "rpc.example.org", "serviceName": "Test", "multiMode": false}
			for _, choice := range []string{"", "none"} {
				data["flow"] = choice
				p := transportPlan(t, in)
				m, _, err := pickEntryInbound(&p.Profiles[0], "node-ru5")
				if err != nil {
					t.Fatal(err)
				}
				ss := m["streamSettings"].(map[string]any)
				st := m["settings"].(map[string]any)
				client := sliceAny(st["clients"])[0].(map[string]any)
				want := ""
				if network == "tcp" && choice == "" {
					want = "xtls-rprx-vision"
				}
				if stringVal(client["flow"]) != want || inboundVlessFlow(stringVal(ss["network"]), st) != want {
					t.Fatal("wrong flow", network, choice, security)
				}
				if security == "tls" {
					opts := ss["tlsSettings"].(map[string]any)
					if len(sliceAny(opts["certificates"])) == 0 || opts["serverName"] != in.Nodes["node-ru5"].Domain || ss["realitySettings"] != nil {
						t.Fatal("incomplete TLS", opts)
					}
				}
				if network == "grpc" {
					opts := ss["grpcSettings"].(map[string]any)
					if opts["serviceName"] != "Test" || opts["authority"] != "rpc.example.org" || opts["multiMode"] != false {
						t.Fatal(opts)
					}
				}
			}
		}
	}
}

func TestTransportTransitValidation(t *testing.T) {
	for _, bad := range []struct {
		key   string
		value any
	}{
		{"protocol", "hysteria2"}, {"security", "tls"}, {"transport", "ws"}, {"transport", "nonsense"}, {"protocol", "unknown"},
	} {
		in := balancedPoolInput()
		in.Pools["grp-ai"].Blocks[0].Data[bad.key] = bad.value
		if doc, _, _ := buildDirectCompilePlan(in); doc["status"] != "failed" {
			t.Fatal("silent protocol change", bad)
		}
	}
	in := balancedPoolInput()
	d := in.Pools["grp-ai"].Blocks[0].Data
	d["reality"] = map[string]any{"serverNames": []any{"www.microsoft.com"}, "dest": "www.microsoft.com:443"}
	d["transport"] = "xhttp"
	d["flow"] = "xtls-rprx-vision"
	if doc, _, _ := buildDirectCompilePlan(in); doc["status"] != "failed" || !strings.Contains(fmt.Sprint(doc["issues"]), "Vision") {
		t.Fatal("incompatible Vision must be reported before Apply")
	}
	d["flow"] = ""
	d["transport_settings"] = map[string]any{"extra": map[string]any{"xmux": map[string]any{"maxConnections": float64(4)}, "xPaddingBytes": "100-1000"}}
	p := transportPlan(t, in)
	var listener, client bool
	for _, raw := range sliceAny(p.Profiles[1].Body["inbounds"]) {
		m := raw.(map[string]any)
		if !strings.HasPrefix(p.Profiles[1].InboundBlockIDs[stringVal(m["tag"])], "pool-ai/") {
			continue
		}
		sn := m["sniffing"].(map[string]any)
		opts := m["streamSettings"].(map[string]any)["xhttpSettings"].(map[string]any)
		listener = realityTargetOf(m) == in.Nodes["node-ne1"].Domain+":443" && slices.Contains(sliceStrings(sn["destOverride"]), "quic") && opts["xPaddingBytes"] == "100-1000" && opts["xmux"] == nil
	}
	for _, raw := range sliceAny(p.Profiles[0].Body["outbounds"]) {
		ss, _ := raw.(map[string]any)["streamSettings"].(map[string]any)
		if opts, ok := ss["xhttpSettings"].(map[string]any); ok && opts["xmux"] != nil && opts["xPaddingBytes"] == "100-1000" {
			client = true
		}
	}
	if !client || !listener {
		t.Fatal("XHTTP pair", client, listener)
	}
}

func TestTransportWarpReapplyAndLocalExit(t *testing.T) {
	in := balancedPoolInput()
	const id = "node-ne1"
	n := in.Nodes[id]
	n.localSite = true
	w := in.Pools["grp-ai"].Blocks[1].Data
	var cfg map[string]any
	var live []activeTransitInbound
	for _, tc := range []struct {
		mode       string
		old        bool
		protocol   string
		dispatcher bool
	}{
		{"native_wireguard", true, "loopback", true}, {"psiphon", false, "socks", false}, {"native_wireguard", false, "freedom", false}, {"hybrid", false, "loopback", true},
	} {
		w["backend"], w["with_psiphon"], w["psiphon_port"] = tc.mode, tc.old, 1081
		p := transportPlan(t, in)
		var err error
		cfg, live, _, _, err = buildPerExitNodeConfig(id, n, &p.Profiles[1], cfg, live, testServiceID, false, clientTransportSpec{})
		if err != nil {
			t.Fatal(err)
		}
		cfg = cloneMap(cfg)
		raw, _ := json.Marshal(cfg)
		if strings.Contains(string(raw), "_dispatch") != tc.dispatcher || strings.Contains(string(raw), `"port":1081`) != (tc.protocol != "freedom") {
			t.Fatal("stale WARP dispatch", tc)
		}
		var found, terminal bool
		for _, out := range sliceAny(cfg["outbounds"]) {
			m := out.(map[string]any)
			tag := stringVal(m["tag"])
			if strings.HasPrefix(tag, "warp-") && tag == warpPrefix(tag) {
				found = m["protocol"] == tc.protocol
			}
		}
		for _, raw := range sliceAny(cfg["inbounds"]) {
			target := realityTargetOf(raw.(map[string]any))
			if target == localSiteTarget {
				terminal = true
			} else if _, ok := parseLoopbackAddrPort(target); !ok {
				t.Fatal("exit targets public site", target)
			}
		}
		if !terminal || !found {
			t.Fatal("exit", tc, terminal, found)
		}
	}
	for _, bad := range []any{0, 65536, 1.25, "1080"} {
		w["psiphon_port"] = bad
		if d, _, _ := buildDirectCompilePlan(in); d["status"] != "failed" {
			t.Fatal("accepted invalid port", bad)
		}
	}
}

func TestTransportReapplySite(t *testing.T) {
	n := nodeMeta{Domain: "site.example.org", localSite: true}
	for _, port := range []int{443, 9443} {
		m, _ := buildEntryInbound("entry-n", map[string]any{"transport": "tcp", "advanced": map[string]any{"port": port}}, n, "")
		n.resolveSiteTarget(m, port)
		fragment := map[string]any{"inbounds": []any{m}}
		cfg, _, err := mergeSharedEntryConfig(fragment, fragment, n.Domain, "entry-n", port, "1")
		if err != nil || realityTargetOf(sliceAny(cfg["inbounds"])[0].(map[string]any)) != localSiteTarget {
			t.Fatal(port, err)
		}
		for _, target := range []string{"other.example.org:443", "127.0.0.1:14443"} {
			setRealityTarget(m, target)
			n.resolveSiteTarget(m, port)
			if realityTargetOf(m) != target {
				t.Fatal("foreign or intermediate target replaced", target)
			}
		}
	}
}

func TestTransportRelayTargetPort(t *testing.T) {
	in := balancedPoolInput()
	const id = "node-ru5"
	n := in.Nodes[id]
	b := tcprelay.Binding{ID: "relay", Target: id, Config: tcprelay.Config{ListenIP: "1.1.1.1", Port: 8443, Limit: 256, TargetIP: n.IP, TargetPort: 9443, ServerName: n.Domain}}
	in.Relays = map[string]tcprelay.Binding{id: b}
	in.Configurator.Relays = `{"node-ru5":"relay"}`
	if doc, _, _ := buildDirectCompilePlan(in); doc["status"] != "failed" {
		t.Fatal("mismatched bridge accepted")
	}
	in.Blocks[1].Data["advanced"] = map[string]any{"port": 9443}
	p := transportPlan(t, in)
	if p.Relays[id].BridgePort() != 9443 || p.Relays[id].Port != 8443 {
		t.Fatal("lost listener or bridge port")
	}
}

func TestTransportClientDefaults(t *testing.T) {
	topo := injectTopology{Relays: []injectRelayTarget{{}}}
	cfg := bundleBalancerSettings{Strategy: map[string]any{"type": "leastLoad"}}
	for _, geo := range []*geoassets.Policy{nil, {}} {
		doc := buildInjectTemplate("flow", ConfiguratorModeInjectHostsRelays, topo, cfg, geo)
		pc := doc["burstObservatory"].(map[string]any)["pingConfig"].(map[string]any)
		if pc["interval"] != "15s" || pc["sampling"] != 2 || pc["timeout"] != "3s" || pc["httpMethod"] != "GET" || pc["destination"] != "https://www.gstatic.com/generate_204" {
			t.Fatal(pc)
		}
		var proxy []string
		for _, v := range sliceAny(doc["dns"].(map[string]any)["servers"]) {
			s := v.(map[string]any)
			if s["tag"] == "local-dns" {
				continue
			}
			if intVal(s["timeoutMs"]) != 3500 {
				t.Fatal("unrouted resolver", s)
			}
			proxy = append(proxy, stringVal(s["tag"]))
		}
		if !slices.Equal(proxy, []string{"axo-dns-primary", "axo-dns-fallback"}) {
			t.Fatal("missing proxy resolvers")
		}
	}
	cfg.PingConfig = map[string]any{"interval": "2m", "sampling": 4}
	doc := buildInjectTemplate("flow", ConfiguratorModeInjectHostsRelays, topo, cfg, nil)
	pc := doc["burstObservatory"].(map[string]any)["pingConfig"].(map[string]any)
	if pc["interval"] != "2m" || pc["sampling"] != 4 {
		t.Fatal("overrode explicit settings", pc)
	}
}

func TestTransportSharedSettings(t *testing.T) {
	for _, net := range []string{"tcp", "grpc"} {
		data := map[string]any{"transport": net}
		a, _ := buildEntryInbound("entry-n", data, nodeMeta{Domain: "example.org"}, "")
		if err := checkSharedTransport(a, cloneMap(a)); err != nil {
			t.Fatal(err)
		}
		data["flow"] = "none"
		data["transport_settings"] = map[string]any{"serviceName": "other"}
		b, _ := buildEntryInbound("entry-n", data, nodeMeta{Domain: "example.org"}, "")
		if checkSharedTransport(b, a) == nil {
			t.Fatal("incompatible port reused", net)
		}
	}
}
