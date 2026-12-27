package flowtools

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/geoassets"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func TestGeoDirectPlan(t *testing.T) {
	for _, mode := range []string{ConfiguratorModeInjectHosts, ConfiguratorModeInjectHostsRelays, ConfiguratorModeServerBalancer} {
		t.Run(mode, func(t *testing.T) {
			in := balancedPoolInput()
			in.Configurator.Mode = mode
			compile := func() map[string]any {
				doc, ok, err := buildDirectCompilePlan(in)
				if err != nil || !ok || doc["status"] != "compiled" {
					t.Fatal("compile", err)
				}
				return doc
			}
			legacy := compile()
			if legacy["geo_direct"] != nil || legacy["client_template"] != nil {
				t.Fatal("unexpected Direct settings")
			}
			in.GeoDirect = &geoassets.Policy{Tag: "202610071030", Domains: []string{"domain:example.org"}, IPs: []string{"192.0.2.0/24"}}
			doc := compile()
			if legacy["revision"] == doc["revision"] || !reflect.DeepEqual(legacy["profiles"], doc["profiles"]) || !reflect.DeepEqual(doc["client_template"], doc["balancer_template"]) {
				t.Fatal("revision, server profiles or client template mismatch")
			}
			b, _ := json.Marshal(doc)
			var plan compiledPlanDoc
			if json.Unmarshal(b, &plan) != nil || !plan.GeoDirect.Equal(in.GeoDirect) {
				t.Fatal("missing snapshot")
			}
			tpl := doc["client_template"].(map[string]any)["body"].(map[string]any)
			routing := tpl["routing"].(map[string]any)
			raw, _ := json.Marshal(routing["rules"])
			for _, forbidden := range []string{"AXO-CLIENT-RU-DOMAINS", "bittorrent", "push.apple.com", "geoip:private", "domain:sub.hidenet.xyz"} {
				if strings.Contains(string(raw), forbidden) {
					t.Fatal("extra Direct rule", forbidden)
				}
			}
			if strings.Count(string(raw), "AXO-GEO-DOMAINS") != 1 || strings.Count(string(raw), "AXO-GEO-IPS") != 1 || !strings.Contains(string(raw), "domain:example.org") || !strings.Contains(string(raw), "192.0.2.0/24") {
				t.Fatal("Direct rules missing")
			}
			if mode == ConfiguratorModeServerBalancer {
				if !reflect.DeepEqual(tpl, buildServerTemplate(plan.GeoDirect)) {
					t.Fatal("preview differs from Apply")
				}
			} else {
				old := legacy["balancer_template"].(map[string]any)["body"].(map[string]any)
				if !reflect.DeepEqual(old["routing"].(map[string]any)["balancers"], routing["balancers"]) || strings.Index(string(raw), "AXO-CLIENT-AI") > strings.Index(string(raw), "AXO-GEO-DOMAINS") {
					t.Fatal("balancer or priority changed")
				}
			}
			in.GeoDirect.Tag = "202612121847"
			if doc["revision"] == compile()["revision"] {
				t.Fatal("changing the release must invalidate plan")
			}
			in.GeoDirect = nil
			if legacy["revision"] != compile()["revision"] {
				t.Fatal("detach did not restore old template")
			}
		})
	}
}

func TestGeoProjectSave(t *testing.T) {
	db := engineFixture(t, "connection_bundles")
	fixtureSQL(t, db, `INSERT INTO projects(id,name) VALUES ('other','Other');
 INSERT INTO connection_bundles(id,project_id,name,status,work_state) VALUES ('f','project','One','applied','applied'),('g','project','Two','applied','applied'),('x','other','Other','applied','applied')`)
	api := nativeengine.NewAPIPlane(db, nil)
	call := func(method, path, body string, want int) {
		t.Helper()
		req := fixtureRequest(method, "geo-assets/direct"+path, body)
		w := httptest.NewRecorder()
		if !api.Handle(w, req) || w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
	}
	call("GET", "", "", 200)
	fixtureSQL(t, db, `INSERT INTO core_geo_direct(project_id,version,release,policy,flows,edited_by) VALUES ('project',1,'{"tag":"202610071030","site":{"sha256":"site","codes":["private"]},"ip":{"sha256":"ip","codes":["ru"]}}','{"tag":"202610071030"}','[]','operator')`)
	const body = `{"version":1,"policy":{"tag":"202610071030","domains":["geosite:private","Example.org"],"ips":["geoip:ru"]},"site_hash":"site","ip_hash":"ip","flows":["f"]}`
	call("PUT", "", strings.Replace(body, `["f"]`, `["x"]`, 1), 400)
	call("PUT", "", strings.Replace(body, `"site"`, `"changed"`, 1), 409)
	call("PUT", "", strings.Replace(body, "geoip:ru", "geoip:unknown", 1), 400)
	call("POST", "/preview", body, 200)
	load := func(project, flow string) *geoassets.Policy {
		t.Helper()
		p, err := geoassets.Load(t.Context(), db, project, flow)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if load("project", "f") != nil {
		t.Fatal("preview committed")
	}
	fixtureSQL(t, db, `UPDATE admins SET permissions='["geo_assets.view","geo_assets.manage"]' WHERE id='operator'`)
	call("PUT", "", body, 403)
	fixtureSQL(t, db, `UPDATE admins SET permissions='["global.admin"]' WHERE id='operator'`)
	call("PUT", "", body, 200)
	call("PUT", "", body, 409)
	if got := load("project", "f"); got == nil || got.Torrent || got.Domains[1] != "domain:example.org" || load("other", "f") != nil || load("project", "g") != nil {
		t.Fatal("bindings", got)
	}
	var dirty string
	if err := db.QueryRow(`SELECT id FROM connection_bundles WHERE status='ready_to_apply' AND work_state='dirty'`).Scan(&dirty); err != nil || dirty != "f" {
		t.Fatal("dirty", dirty, err)
	}
	call("PUT", "", strings.NewReplacer(`"version":1`, `"version":2`, `["f"]`, `[]`).Replace(body), 200)
	if load("project", "f") != nil {
		t.Fatal("detach failed")
	}
}

func TestGeoClientRoutesNoImplicitRegions(t *testing.T) {
	recommended := geoassets.Recommended()
	recommended.Tag = "202612121847"
	cases := []struct {
		name           string
		policy         *geoassets.Policy
		local, torrent bool
	}{
		{"unassigned", nil, true, true},
		{"recommended", &recommended, true, true},
		{"local only", &geoassets.Policy{Tag: recommended.Tag, Domains: recommended.Domains, IPs: recommended.IPs}, true, false},
		{"empty", &geoassets.Policy{Tag: recommended.Tag}, false, false},
		{"custom", &geoassets.Policy{Tag: recommended.Tag, Domains: []string{"domain:example.org"}, IPs: []string{"192.0.2.0/24"}}, false, false},
	}
	for _, mode := range []string{ConfiguratorModeInjectHosts, ConfiguratorModeInjectHostsRelays, ConfiguratorModeServerBalancer} {
		for _, c := range cases {
			t.Run(mode+"/"+c.name, func(t *testing.T) {
				in := balancedPoolInput()
				in.Configurator.Mode = mode
				in.GeoDirect = c.policy
				doc, ok, err := buildDirectCompilePlan(in)
				if err != nil || !ok || doc["status"] != "compiled" {
					t.Fatal("compile", err)
				}
				tpl := doc["balancer_template"].(map[string]any)["body"].(map[string]any)
				raw, err := json.Marshal(tpl)
				if err != nil {
					t.Fatal(err)
				}
				for _, bad := range []string{"AXO-CLIENT-RU", "geosite:category-ru", "geosite:ru-available-only-inside", "geoip:ru", "domain:ru", "domain:su", "domain:xn--p1ai", "hidenet.xyz", "domain:vk.com", "yandex-dns", "dns.yandex.net", "77.88.8.8"} {
					if strings.Contains(string(raw), bad) {
						t.Fatalf("unexpected regional override %s", bad)
					}
				}
				routing := tpl["routing"].(map[string]any)
				rules := routing["rules"].([]any)
				last := rules[len(rules)-1].(map[string]any)
				for _, push := range []string{"push.apple.com", "push-apple.com.akadns.net", "mtalk"} {
					if strings.Contains(string(raw), push) {
						t.Fatalf("unexpected push override %s", push)
					}
				}
				torrents := 0
				for _, item := range rules {
					rule := item.(map[string]any)
					if reflect.DeepEqual(rule["protocol"], []any{"bittorrent"}) {
						if rule["outboundTag"] != "direct" {
							t.Fatal("wrong BitTorrent outbound")
						}
						torrents++
					}
				}
				if strings.Contains(string(raw), "192.168.0.0/16") != c.local || strings.Contains(string(raw), "geoip:") || strings.Contains(string(raw), "geosite:") || torrents > 1 || (torrents == 1) != c.torrent {
					t.Fatal("local or BitTorrent routes changed")
				}
				if mode == ConfiguratorModeServerBalancer {
					if last["outboundTag"] != "proxy" || last["network"] != "tcp,udp" {
						t.Fatal("missing proxy fallback")
					}
					return
				}
				if strings.Count(string(raw), "local-dns") != map[bool]int{true: 2, false: 0}[c.local] {
					t.Fatal("local DNS server and route must be paired")
				}
				first := 0
				for first < len(rules) && rules[first].(map[string]any)["inboundTag"] != nil {
					first++
				}
				if first == len(rules) || rules[first].(map[string]any)["outboundTag"] != "axo-dns-out" || last["balancerTag"] != "axo-primary" {
					t.Fatal("DNS must follow service rules and precede the default pool")
				}
			})
		}
	}
}

func TestClientTemplateWithoutAssets(t *testing.T) {
	for _, mode := range []string{ConfiguratorModeInjectHosts, ConfiguratorModeInjectHostsRelays, ConfiguratorModeServerBalancer} {
		t.Run(mode, func(t *testing.T) {
			in := balancedPoolInput()
			in.Configurator.Mode = mode
			p := geoassets.Recommended()
			p.Default, p.Tag, p.Strategy = true, geoassets.InlineTag, "IPIfNonMatch"
			p.ProxyDNS, p.FallbackDNS, p.DirectDNS = "cloudflare", "google", "yandex"
			p.Domains = append(p.Domains, geoassets.RussianZones, "domain:sub.example.org")
			in.GeoDirect = &p
			plan, ok, err := buildDirectCompilePlan(in)
			if !ok || err != nil || plan["status"] != "compiled" {
				t.Fatal(err, plan["issues"])
			}
			body := plan["balancer_template"].(map[string]any)["body"]
			b, _ := json.Marshal(body)
			if geoassets.CheckClientSelectors(body) != nil || strings.Count(string(b), "ru|su|xn--p1ai") != 2 || strings.Count(string(b), "domain:sub.example.org") != 2 || !strings.Contains(string(b), "bittorrent") {
				t.Fatal("routes or DNS changed")
			}
		})
	}
}
