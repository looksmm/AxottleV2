package flowtools

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestWebOriginRequiresUnambiguousProxiedRecords(t *testing.T) {
	n := nodeMeta{ID: "selected", IP: "192.0.2.3", IPv6: "2606:4700:4700::1111", Domain: "origin.example.org"}
	o := wsOrigin{Node: n.ID, Host: "cdn.example.org"}
	a := cfRecord{o.Host, "A", n.IP, true}
	v := cfRecord{o.Host, "AAAA", n.IPv6, true}
	c := cfRecord{o.Host, "CNAME", "Origin.Example.Org.", true}
	if !acceptsOrigin(o, n, []cfRecord{a, v}) || !acceptsOrigin(o, n, []cfRecord{c}) {
		t.Fatal("valid record rejected")
	}
	for _, list := range [][]cfRecord{nil, {a, c}, {c, c}, {{"wrong.example.org", "A", n.IP, true}}, {{o.Host, "A", n.IP, false}}, {a, {o.Host, "AAAA", "2606:4700:4700::1001", true}}, {{o.Host, "CNAME", "invalid.example.org", true}}, {{o.Host, "TXT", "test", true}}} {
		if acceptsOrigin(o, n, list) {
			t.Fatal("accepted", list)
		}
	}
	o.RequireCNAME = true
	if acceptsOrigin(o, n, []cfRecord{a}) || !acceptsOrigin(o, n, []cfRecord{c}) {
		t.Fatal("pool origin does not enforce CNAME")
	}
}

func TestWebDeliveryRouteValidation(t *testing.T) {
	f := splitWebFixture()
	for _, i := range []int{3, 4} {
		d := f.Blocks[i].Data
		d["ws_listener"] = "cloudflare"
		d["ws_zone"] = "edge.example.org"
		d["ws_port"] = 2087
	}
	p := readPalette(t, f, "compiled")
	d := p.WebDelivery
	if d == nil || d.Selection != "client" || d.Primary != 4 || d.Filtered != 1 || len(d.Origins) != 5 {
		t.Fatal(d)
	}
	zone := func(_ context.Context, project, host string) (cfReadZone, error) {
		if project != "current" || !strings.HasSuffix(host, ".edge.example.org") {
			t.Fatal("zone mismatch")
		}
		return cfReadZone{"zone", "secret"}, nil
	}
	mode := "strict"
	calls := 0
	get := func(_ context.Context, z cfReadZone, path string, out any) error {
		if path == "/settings/ssl" {
			calls++
			if mode == "denied" {
				return errors.New(z.token)
			}
			return json.Unmarshal([]byte(`{"id":"ssl","value":"`+mode+`"}`), out)
		}
		for _, o := range d.Origins {
			if strings.HasPrefix(path, "/dns_records?name="+o.Host+"&") {
				raw, _ := json.Marshal([]cfRecord{{o.Host, "CNAME", f.Nodes[o.Node].Domain, true}})
				return json.Unmarshal(raw, out)
			}
		}
		t.Fatal("wrong API request")
		return nil
	}
	for i, setting := range []string{"strict", "denied", "full", "unexpected", "strict"} {
		mode = setting
		obs := inspectOrigins(context.Background(), "current", d.Origins, f.Nodes, zone, get)
		if len(obs) != 5 || calls != i+1 {
			t.Fatal("SSL cache must last one review", calls)
		}
		for _, item := range obs {
			problems := item.problems(f.Nodes[item.Node])
			if item.DNS != "match" || (len(problems) == 0) != (mode == "strict") || strings.Contains(strings.Join(problems, " "), "secret") {
				t.Fatal(item, problems)
			}
		}
	}
	old := d.Origins[0]
	old.Node = d.Origins[1].Node
	obs := inspectOrigins(context.Background(), "current", []wsOrigin{old}, f.Nodes, zone, get)
	if obs[0].DNS != "mismatch" || obs[0].Actual != f.Nodes[d.Origins[0].Node].Name || len(obs[0].problems(f.Nodes[old.Node])) == 0 {
		t.Fatal(obs)
	}
}

func TestServerDeliverySeparatesPublicAndOriginHost(t *testing.T) {
	f := wsFixture()
	f.Blocks = append(f.Blocks, dcBlock{ID: "external", Type: "external_ingress", Data: map[string]any{"address": "origin.example.org", "port": 443, "cloudflare": true, "cloudflare_origin": "CDN.Example.org"}})
	f.Edges[0].TargetBlockID = "external"
	f.Edges = append(f.Edges, dcEdge{ID: "to-entry", SourceBlockID: "external", TargetBlockID: "entry-1"})
	d := readPalette(t, f, "compiled").WebDelivery
	if d == nil || d.Selection != "server" || len(d.Origins) != 1 || d.Origins[0].Host != "cdn.example.org" || d.Origins[0].Node != "node-ru5" {
		t.Fatal(d)
	}
	f.Blocks[3].Data["cloudflare_origin"] = "https://example.org/a"
	readPalette(t, f, "failed")
}

func TestWebRetirementRequiresExactOwnershipAndPreservesOtherListeners(t *testing.T) {
	f := wsFixture()
	b := wsInbound(t, f)
	p := priorWebEntry{Node: "node-ru5", Flow: f.Bundle.ID, Tag: stringVal(b["tag"]), Listener: b}
	if !p.generatedBy(f.Blocks) {
		t.Fatal(p.Tag)
	}
	p.Source = "other"
	if p.generatedBy(f.Blocks) {
		t.Fatal("another block claimed")
	}
	p.Source = ""
	other := map[string]any{"tag": "other"}
	live := map[string]any{"routing": map[string]any{"rules": []any{map[string]any{"inboundTag": []any{"other"}}}}, "inbounds": []any{other, b}}
	before := cloneMap(live)
	clean, ok := p.strip(live)
	if !ok || len(sliceAny(clean["inbounds"])) != 1 || !reflect.DeepEqual(before, cloneMap(live)) {
		t.Fatal("changed original or unrelated listener")
	}
	live["routing"] = map[string]any{"rules": []any{map[string]any{"type": "field", "inboundTag": []any{p.Tag, "other"}}}}
	if _, ok = p.strip(live); ok {
		t.Fatal("mixed rule deleted")
	}
	live["routing"] = map[string]any{"rules": []any{}}
	live["inbounds"] = []any{b}
	if _, ok = p.strip(live); ok {
		t.Fatal("last listener deleted")
	}
	modified := cloneMap(b)
	modified["port"] = 8888
	live["inbounds"] = []any{modified, other}
	if _, ok = p.strip(live); ok {
		t.Fatal("modified listener deleted")
	}
}
