package flowtools

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func splitWebFixture() dcCompileInput {
	in := simplePalette()
	in.Pools = map[string]dcPool{}
	in.Blocks[1] = dcBlock{ID: "front", Type: "external_ingress", Data: map[string]any{"address": "front.example.org", "port": 443, "cloudflare": true}}
	in.Edges = []dcEdge{{SourceBlockID: "gw-1", TargetBlockID: "front"}}
	for _, name := range []string{"filtered", "main"} {
		id := name + "-ref"
		in.Blocks = append(in.Blocks, dcBlock{ID: id, Type: "transit_node", Data: map[string]any{"assignment_mode": "node_group", "node_group_id": name, "pool_transport": "ws_tls", "ws_port": 9444, "ws_prefix": "/pool"}})
		route := dcEdge{SourceBlockID: "front", TargetBlockID: id}
		p := dcPool{ID: name, Members: map[string]dcPoolMember{}, Blocks: []dcBlock{{ID: "start", Type: "gateway_root"}, {ID: "out", Type: "pool_output"}}}
		count := 4
		dst := "out"
		if name == "filtered" {
			count = 1
			route.Condition = map[string]any{"route_mode": "conditions", "conditions": []any{map[string]any{"type": "domain", "values": []any{"ai.example.org"}}}}
			p.Blocks = append(p.Blocks, dcBlock{ID: "warp", Type: "warp", Data: map[string]any{"with_psiphon": true}})
			p.Edges = append(p.Edges, dcEdge{SourceBlockID: "warp", TargetBlockID: "out"})
			dst = "warp"
		}
		for i := range count {
			node := fmt.Sprintf("%s%d", name, i)
			in.Nodes[node] = nodeMeta{ID: node, Name: node, Domain: node + ".example.org"}
			p.Blocks = append(p.Blocks, dcBlock{ID: node, Type: "transit_node", Data: map[string]any{"assigned_node_ids": []any{node}, "transport": "tcp", "security": "reality"}})
			p.Edges = append(p.Edges, dcEdge{SourceBlockID: "start", TargetBlockID: node}, dcEdge{SourceBlockID: node, TargetBlockID: dst})
		}
		in.Pools[name] = p
		in.Edges = append(in.Edges, route, dcEdge{SourceBlockID: id, TargetBlockID: "end"})
	}
	return in
}

func TestWebPoolCompilationAndSharedApply(t *testing.T) {
	in := splitWebFixture()
	before, _ := json.Marshal(in.Pools)
	p := readPalette(t, in, "compiled")
	if p.Palette.WebPools == nil || len(p.Profiles) != 1 || len(p.Profiles[0].NodeIDs) != 5 || p.Profiles[0].NodeIDs[0] != "main0" {
		t.Fatal("incorrect carrier", p.Palette.WebPools)
	}
	entry := p.Profiles[0]
	outs, rules, _, _, e := rebindTransitOutbounds(&entry, nil, nil, in.Nodes, &transitAccess{})
	if e != nil {
		t.Fatal(e)
	}
	var relays []injectRelayTarget
	paths := map[string]bool{}
	for _, node := range entry.NodeIDs {
		b, _, e := pickEntryInbound(&entry, node)
		if e != nil || !localWeb(b) || intVal(b["port"]) != 9444 {
			t.Fatal(node, b, e)
		}
		path := entryPath(b)
		if paths[path] || !strings.HasPrefix(path, "/pool/") {
			t.Fatal("path", path)
		}
		paths[path] = true
		tag := stringVal(b["tag"])
		rr := filterRulesForInbound(rules, tag)
		oo := webOutbounds(outs, rr)
		if node == "filtered0" {
			if len(oo) != 4 || len(rr) != 3 || !strings.HasSuffix(stringVal(cloneMap(rr[1])["outboundTag"]), "_psiphon") {
				t.Fatal(node, rr, oo)
			}
		} else if len(oo) != 1 || len(rr) != 1 || cloneMap(rr[0])["outboundTag"] != "DIRECT" {
			t.Fatal(node, rr, oo)
		}
		frag := map[string]any{"inbounds": []any{b}, "outbounds": oo, "routing": map[string]any{"rules": rr}}
		var live map[string]any
		for range 2 {
			var active string
			live, active, e = mergeSharedEntryConfig(live, frag, in.Nodes[node].Domain, tag, 9444, "61001")
			if e != nil || active != tag || len(sliceAny(live["inbounds"])) != 1 || !localWeb(cloneMap(sliceAny(live["inbounds"])[0])) {
				t.Fatal(active, e, live)
			}
		}
		public := cloneMap(b)
		public["listen"] = "0.0.0.0"
		if _, _, e = mergeSharedEntryConfig(map[string]any{"inbounds": []any{public}}, frag, in.Nodes[node].Domain, tag, 9444, "61001"); e == nil {
			t.Fatal("public port reused")
		}
		relays = append(relays, injectRelayTarget{NodeID: node, Path: path, Address: "front.example.org"})
	}
	topo, e := p.Palette.WebPools.split(relays)
	if e != nil || len(topo.Relays) != 4 || len(topo.AIRelays) != 1 || topo.AIRelays[0].NodeID != "filtered0" || !slices.Equal(topo.AIDomains, []string{"domain:ai.example.org"}) {
		t.Fatal(topo, e)
	}
	doc := buildInjectHostsTemplate("unit-test", ConfiguratorModeInjectHostsRelays, topo, bundleBalancerSettings{})
	raw, _ := json.Marshal(doc)
	for _, key := range []string{"domain:ai.example.org", "axo-primary", "axo-ai", "leastPing", "ai_r_"} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("missing %s", key)
		}
	}
	if _, e = p.Palette.WebPools.split(relays[:4]); e == nil {
		t.Fatal("incomplete publication")
	}
	after, _ := json.Marshal(in.Pools)
	if string(before) != string(after) {
		t.Fatal("mutated shared pool")
	}
	in.Pools["main"].Members["main1"] = dcPoolMember{Enabled: true, Drained: true}
	next := readPalette(t, in, "compiled")
	if len(next.Palette.WebPools.Main) != 3 || p.Revision == next.Revision {
		t.Fatal("drain ignored")
	}
	for _, node := range next.Profiles[0].NodeIDs {
		b, _, _ := pickEntryInbound(&next.Profiles[0], node)
		if !paths[entryPath(b)] {
			t.Fatal("path changed")
		}
	}
}

func TestWebPoolFailClosed(t *testing.T) {
	for _, mutate := range []func(dcCompileInput){
		func(f dcCompileInput) { f.Blocks[3].Data["pool_transport"] = "inherit" },
		func(f dcCompileInput) { f.Blocks[3].Data["ws_prefix"] = "/../bad" },
		func(f dcCompileInput) { f.Blocks[3].Data["ws_port"] = 22 },
		func(f dcCompileInput) { f.Edges[1].Condition = nil },
		func(f dcCompileInput) {
			f.Edges[1].Condition["conditions"] = []any{map[string]any{"type": "ip", "values": []any{"192.0.2.1"}}}
		},
		func(f dcCompileInput) { f.Pools["filtered"].Members["filtered0"] = dcPoolMember{} },
		func(f dcCompileInput) { f.Pools["filtered"].Blocks[3].Data["assigned_node_ids"] = []any{"main0"} },
		func(f dcCompileInput) { f.Pools["main"].Edges[1].TargetBlockID = "missing" },
	} {
		f := splitWebFixture()
		mutate(f)
		readPalette(t, f, "failed")
	}
}

func TestWebPoolOrigins(t *testing.T) {
	f := splitWebFixture()
	for _, i := range []int{3, 4} {
		d := f.Blocks[i].Data
		d["ws_listener"] = "cloudflare"
		d["ws_zone"] = "edge.example.org"
		d["ws_port"] = 2087
	}
	p := readPalette(t, f, "compiled")
	for _, id := range p.Profiles[0].NodeIDs {
		b, _, e := pickEntryInbound(&p.Profiles[0], id)
		ss, ws := wsStream(b)
		opts := wsSettings(ss)
		if e != nil || !ws || localWeb(b) || intVal(b["port"]) != 2087 || opts.Host != "ws-"+strings.TrimPrefix(opts.Path, "/pool/")+".edge.example.org" || opts.Host != p.Palette.WebPools.Origins[id] || p.Palette.Fronts[id][0].Address != "front.example.org" {
			t.Fatal(id, opts, e)
		}
	}
	f.Blocks[3].Data["ws_zone"] = "example.org/path"
	readPalette(t, f, "failed")
	f.Blocks[3].Data["ws_zone"] = "example.org"
	f.Blocks[1].Data["cloudflare"] = false
	readPalette(t, f, "failed")
}
func TestWebPoolACL(t *testing.T) {
	acl := webFirewall{Enabled: true, Incoming: "deny", Rules: []udpRule{{To: "2087/tcp", From: "173.245.48.0/20", Action: "ALLOW IN"}, {To: "443/tcp", From: "Anywhere", Action: "ALLOW IN"}}}
	if !acl.scoped(2087) || acl.scoped(443) || acl.scoped(8080) {
		t.Fatal(acl)
	}
	for _, to := range []string{"2087/tcp", "2087/tcp (v6)", "2000:2100/tcp", "2087,2088/tcp", "Anywhere", "192.0.2.1 2087/tcp"} {
		changed := acl
		changed.Rules = append(changed.Rules, udpRule{To: to, From: "Anywhere", Action: "ALLOW IN"})
		if changed.scoped(2087) {
			t.Fatal(to)
		}
	}
	acl.Enabled = false
	if acl.scoped(2087) {
		t.Fatal("disabled UFW")
	}
}
