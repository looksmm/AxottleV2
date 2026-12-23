package flowtools

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-sdk/availability"
)

func TestCDNTransitSeparatesActiveAndPlannedExits(t *testing.T) {
	in := yandexFixture()
	in.Blocks[1].Data["cdn_family"] = "ipv4"
	plan := readPalette(t, in, "compiled")
	n := in.Nodes["node-ru5"]
	doc := map[string]any{"status": "compiled"}
	checkCDNTransit(t.Context(), "project", "entry-1", n, &plan.Profiles[0], doc, func(_ context.Context, _, _ string, targets []availability.TransitExit) ([]availability.TransitResult, error) {
		var results []availability.TransitResult
		for _, target := range targets {
			results = append(results, availability.TransitResult{IP: target.Address, Name: target.ID, Active: target.ID == "node-ne1", Code: "tcp"})
		}
		return results, nil
	})
	// The AI pool uses only node-ne1. That group must still block even
	// though the default pool includes a brand new exit on node-ne2.
	var seen []string
	for _, issue := range doc["issues"].([]map[string]any) {
		msg := stringVal(issue["message"])
		if strings.Contains(msg, "node-ne2") != (issue["code"] == "flow.cdn_transit_pending") {
			t.Fatal("pending exit reported as a route failure", issue)
		}
		seen = append(seen, stringVal(issue["block_id"])+"/"+stringVal(issue["severity"]))
	}
	slices.Sort(seen)
	if doc["status"] != "failed" || !slices.Equal(seen, []string{"pool-ai/error", "pool-eu/info", "pool-eu/warning"}) {
		t.Fatal(doc)
	}
}

func TestCDNTransitPreservesDirectXHTTP(t *testing.T) {
	// A site on 443, an existing standalone XHTTP entry on 9443 and
	// a new pool transit on 2053 share the same exit node.
	in := yandexFixture()
	in.Blocks[1].Data["cdn_family"] = "ipv4"
	in.Blocks = slices.Delete(in.Blocks, 2, 3)
	in.Edges = []dcEdge{in.Edges[0], in.Edges[1], in.Edges[4]}
	delete(in.Pools, "grp-ai")
	pool := in.Pools["grp-eu"]
	pool.Blocks = pool.Blocks[1:2]
	pool.Blocks[0].Data["advanced"] = map[string]any{"port": 2053}
	pool.Blocks[0].Data["transport"] = "tcp"
	in.Pools["grp-eu"] = pool
	exit := in.Nodes["node-ne2"]
	in.Sites = map[string]bool{exit.ID: true}
	in.Blocks = append(in.Blocks, dcBlock{ID: "unused", Type: "external_proxy", Data: map[string]any{"proxy_park_item_id": "dormant"}})
	plan := readPalette(t, in, "compiled")
	if len(plan.Profiles) != 2 || !slices.Equal(plan.Profiles[1].NodeIDs, []string{exit.ID}) {
		t.Fatal("expected a single exit")
	}
	direct := swedenFixture()
	direct.Blocks[1].Data["advanced"] = map[string]any{"port": 9443}
	direct.Blocks[1].Data["assigned_node_ids"] = []any{exit.ID}
	direct.Nodes[exit.ID] = exit
	direct.Sites = in.Sites
	live := readPalette(t, direct, "compiled").Profiles[0].Body
	before := cloneMap(sliceAny(live["inbounds"])[0])
	cfg, _, _, _, err := buildPerExitNodeConfig(exit.ID, exit, &plan.Profiles[1], live, nil, "84a4655c-516e-4d08-a671-555b77ef3bf4", false, clientTransportSpec{})
	if err != nil {
		t.Fatal(err)
	}
	ports := map[int]map[string]any{}
	for _, raw := range sliceAny(cfg["inbounds"]) {
		v := cloneMap(raw)
		ports[intVal(v["port"])] = v
	}
	if len(sliceAny(cfg["inbounds"])) != 2 || !reflect.DeepEqual(before, ports[9443]) || ports[2053]["protocol"] != "vless" || ports[443] != nil {
		t.Fatal("transit must preserve XHTTP and leave 443 to Nginx")
	}
}

func TestCDNTransitPlan(t *testing.T) {
	f := yandexFixture()
	f.Blocks[1].Data["cdn_family"] = "ipv4"
	p := readPalette(t, f, "compiled")
	n := f.Nodes["node-ru5"]
	e := &p.Profiles[0]
	for _, test := range []struct{ mode, expected string }{{"all", "error"}, {"missing", "info"}, {"partial", "warning"}, {"unknown", "warning"}, {"ok", ""}} {
		t.Run(test.mode, func(t *testing.T) {
			doc := map[string]any{"status": "compiled"}
			calls := 0
			checkCDNTransit(t.Context(), "p", "entry", n, e, doc, func(_ context.Context, project, node string, targets []availability.TransitExit) ([]availability.TransitResult, error) {
				calls++
				if node != n.ID || project != "p" || len(targets) < 2 {
					t.Fatal(targets)
				}
				if test.mode == "unknown" {
					return nil, errors.New("offline")
				}
				var res []availability.TransitResult
				for _, target := range targets {
					if target.Address != f.Nodes[target.ID].IP {
						t.Fatal(target)
					}
					code := "tcp"
					if test.mode == "ok" || test.mode == "partial" && target.ID == "node-ne1" {
						code = "ok"
					}
					res = append(res, availability.TransitResult{IP: target.Address, Name: target.ID, Active: test.mode != "missing", Code: code})
				}
				return res, nil
			})
			issues, _ := doc["issues"].([]map[string]any)
			if calls != 1 || (len(issues) > 0) != (test.expected != "") || (doc["status"] == "failed") != (test.expected == "error") {
				t.Fatalf("calls=%d %v", calls, doc)
			}
			for _, x := range issues {
				wantCode := "flow.cdn_transit"
				if test.mode == "missing" {
					wantCode = "flow.cdn_transit_pending"
					if msg := stringVal(x["message"]); !strings.Contains(msg, "после применения") || strings.Contains(msg, "недоступен") {
						t.Fatal(msg)
					}
				}
				if x["severity"] != test.expected || x["block_id"] == "" || x["code"] != wantCode {
					t.Fatal(x)
				}
			}
		})
	}
}
