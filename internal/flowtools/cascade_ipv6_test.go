package flowtools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestCascadeIPv6SharedPoolBindsEachEntry(t *testing.T) {
	in := balancedPoolInput()
	in.Nodes["second"] = nodeMeta{ID: "second", Name: "Entry 2", Domain: "entry2.example", IPv6: "2001:db8:6::1"}
	in.Blocks[1].Data["assigned_node_ids"] = []any{"node-ru5", "second"}
	// Explicit destination without a source pin, after enabling IPv6 in the editor.
	for _, block := range in.Pools["grp-eu"].Blocks {
		adv := block.Data["advanced"].(map[string]any)
		delete(adv, "sendThrough")
		block.Data["address"] = adv["listen"]
		block.Data["sockopt"] = map[string]any{"v6only": true}
		block.Data["axottle_transit_v1"] = map[string]any{"listen": "192.0.2.1", "port": 9443}
	}
	// The other pool still pins the original entry and uses a loopback listener.
	doc, ok, err := buildDirectCompilePlan(in)
	if err != nil || !ok || doc["status"] != "compiled" {
		t.Fatal(err, doc["issues"])
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var plan compiledPlanDoc
	if err = json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	e, tr := &plan.Profiles[0], &plan.Profiles[1]
	bindings, err := transitBindings(e, in.Nodes)
	if err != nil || len(bindings) != 2 {
		t.Fatal(bindings, err)
	}
	active := map[string][]activeTransitInbound{}
	for _, id := range tr.NodeIDs {
		_, list, _, _, err := buildPerExitNodeConfig(id, in.Nodes[id], tr, nil, nil, testServiceID, true, extractEntryClientTransport(e))
		if err != nil {
			t.Fatal(err)
		}
		for i := range list {
			list[i].ProfileUUID = id
			list[i].InboundUUID = list[i].Tag
		}
		active[id] = list
	}
	outs, _, _, _, err := rebindTransitOutbounds(e, tr, active, in.Nodes, &transitAccess{vless: testServiceID})
	if err != nil {
		t.Fatal(err)
	}
	original, _ := json.Marshal(outs)
	for _, id := range []string{"second", "node-ru5", "second"} {
		count := 0
		for _, item := range entryTransitOutbounds(outs, bindings[id]) {
			o := item.(map[string]any)
			targets := e.OutboundNodeIDs[stringVal(o["tag"])]
			if len(targets) == 0 {
				if o["sendThrough"] != nil {
					t.Fatal("unrelated outbound changed")
				}
				continue
			}
			exit := in.Nodes[targets[0]]
			peer := o["settings"].(map[string]any)["vnext"].([]any)[0].(map[string]any)
			if peer["address"] != exit.IPv6 || intVal(peer["port"]) != 2053 || o["sendThrough"] != in.Nodes[id].IPv6 {
				t.Fatalf("entry %s got %v -> %v port %v", id, o["sendThrough"], peer["address"], peer["port"])
			}
			rs := o["streamSettings"].(map[string]any)["realitySettings"].(map[string]any)
			if rs["serverName"] != exit.Domain {
				t.Fatalf("SNI changed: %v", rs["serverName"])
			}
			count++
		}
		if count != 3 {
			t.Fatal(count)
		}
	}
	if after, _ := json.Marshal(outs); string(after) != string(original) {
		t.Fatal("shared fragment was mutated")
	}
	in.Nodes["second"] = nodeMeta{ID: "second", Name: "Entry 2"}
	if _, err := transitBindings(e, in.Nodes); err == nil || !strings.Contains(err.Error(), "Entry 2") {
		t.Fatal("missing source on apply", err)
	}
	doc, _, err = buildDirectCompilePlan(in)
	if err != nil || doc["status"] != "failed" {
		t.Fatal("missing source on compile", err)
	}
}

func TestCascadeIPv6Selection(t *testing.T) {
	node := nodeMeta{Name: "Exit", IPv6: "2001:db8::1", otherIPv6: []string{"2001:db8::2"}}
	for _, tc := range []struct {
		name string
		data map[string]any
		want string
		fail bool
	}{
		{"secondary", map[string]any{"address": "[2001:0db8::2]"}, "2001:db8::2", false},
		{"stale", map[string]any{"address": "2001:db8::3"}, "", true},
		{"v4", map[string]any{"address": "192.0.2.2", "advanced": map[string]any{"listen": "::1"}, "axottle_transit_v1": map[string]any{"v6only": true}}, "", false},
		{"loopback with IPv6", map[string]any{"sockopt": map[string]any{"v6only": true}, "advanced": map[string]any{"listen": "::1"}}, "2001:db8::1", false},
		{"copied listener", map[string]any{"advanced": map[string]any{"listen": "2001:db8:9::2"}}, "2001:db8::1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := transitDialIPv6(tc.data, node)
			if got != tc.want || (err != nil) != tc.fail {
				t.Fatal(got, err)
			}
		})
	}
	if ip, err := transitSourceIPv6(node, "2001:db8::2"); err != nil || ip != "2001:db8::2" {
		t.Fatal(ip, err)
	}
	for _, raw := range []string{"::1", "fc00::1", "fe80::1", "::ffff:192.0.2.1", "2001:db8::1%eth0", "::"} {
		if cascadeIPv6(raw) != "" {
			t.Fatal(raw)
		}
	}
}

func TestCascadeIPv6Inventory(t *testing.T) {
	db := engineFixture(t, "nodes node_ips")
	fixtureSQL(t, db, `INSERT INTO nodes(id,project_id,name,ip) VALUES ('n','p','Entry','192.0.2.1')`)
	fixtureSQL(t, db, `INSERT INTO node_ips(node_id,ip,family,is_primary,present,standby) VALUES
 ('n','2001:db8::1','v6',true,true,false),
 ('n','2001:db8::2','v6',false,true,false),
 ('n','2001:db8::3','v6',false,false,false),
 ('n','2001:db8::4','v6',false,true,true),
 ('n','fe80::1','v6',false,true,false)`)
	nodes, err := loadProjectNodes(context.Background(), db, "p")
	n := nodes["n"]
	if err != nil || n.IPv6 != "2001:db8::1" || len(n.otherIPv6) != 1 || !n.hasIPv6("2001:db8::2") {
		t.Fatal(n, err)
	}
}
