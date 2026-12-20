package flowtools

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/geoassets"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func TestSwitchRouting(t *testing.T) {
	db := engineFixture(t, "connection_bundles flow_generated_resources remnawave_connections")
	api := nativeengine.NewAPIPlane(db, nil)
	call := func(method, path, data string, want int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		if !api.Handle(w, fixtureRequest(method, "geo-assets/direct"+path, data)) || w.Code != want {
			t.Fatalf("%s %d %s", method, w.Code, w.Body.String())
		}
		var v map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	call("GET", "", "", 200)
	fixtureSQL(t, db, `INSERT INTO core_geo_direct(project_id,version,release,policy,flows,edited_by) VALUES ('project',1,'{"tag":"202610071030","site":{"sha256":"site","codes":["private"]},"ip":{"sha256":"ip","codes":["ru"]}}','{"tag":"202610071030","domains":["geosite:private","domain:example.org"]}','["*"]','operator')`)
	if !strings.Contains(fmt.Sprint(call("GET", "", "", 200)["settings"]), "geosite:private") {
		t.Fatal("migration lost group")
	}
	for i, m := range []int{1, 0, 2, 3, 1} {
		body := fmt.Sprintf(`{"version":%d,"all_flows":true,"site_hash":"site","ip_hash":"ip","profile":{"name":"HideNet","domain_strategy":"IPIfNonMatch"},"settings":{"tag":"202610071030","routes_enabled":%t,"geo_enabled":%t,"groups":[{"selector":"geoip:ru","action":"direct"}],"routes":{"domains":["domain:example.org"],"torrent":true,"direct_dns":"yandex","proxy_dns":"cloudflare","fallback_dns":"google"}}}`, i+1, m&1 != 0, m&2 != 0)
		call("POST", "/preview", body, 200)
		if call("GET", "", "", 200)["version"] != float64(i+1) {
			t.Fatal("preview mutated data")
		}
		if i == 0 {
			fixtureSQL(t, db, `UPDATE admins SET permissions='["geo_assets.view","geo_assets.manage"]'`)
			call("PUT", "", body, 403)
			fixtureSQL(t, db, `UPDATE admins SET permissions='["global.admin"]'`)
		}
		call("PUT", "", body, 200)
		call("PUT", "", body, 409)
		result := call("GET", "", "", 200)
		if result["catalog"] == nil || !strings.Contains(fmt.Sprint(result["settings"]), "geoip:ru") || !strings.Contains(fmt.Sprint(result["settings"]), "domain:example.org") {
			t.Fatal("disabled data lost")
		}
		policy, err := geoassets.Load(t.Context(), db, "project", "new-flow")
		if err != nil || policy == nil || policy.Inline() != (m&2 == 0) || policy.Torrent != (m&1 != 0) {
			t.Fatal("load", m, policy, err)
		}
		if foreign, err := geoassets.Load(t.Context(), db, "other", "new-flow"); err != nil || foreign != nil {
			t.Fatal("project leak")
		}
	}
	call("PUT", "", `{"version":6,"all_flows":true,"policy":{"tag":"inline","default":true}}`, 409)
}
func TestSplitRoutingTemplates(t *testing.T) {
	for _, mode := range []string{ConfiguratorModeInjectHosts, ConfiguratorModeInjectHostsRelays, ConfiguratorModeServerBalancer} {
		t.Run(mode, func(t *testing.T) {
			in := balancedPoolInput()
			in.Configurator.Mode = mode
			compile := func(p geoassets.Policy) map[string]any {
				in.GeoDirect = &p
				doc, ok, err := buildDirectCompilePlan(in)
				if err != nil || !ok || doc["status"] != "compiled" {
					t.Fatal(err, doc["issues"])
				}
				body := doc["balancer_template"].(map[string]any)["body"]
				raw, e := json.Marshal(body)
				if e != nil {
					t.Fatal(e)
				}
				var v map[string]any
				if json.Unmarshal(raw, &v) != nil {
					t.Fatal("decode")
				}
				return v
			}
			routes := geoassets.Recommended()
			routes.Default, routes.Tag, routes.Strategy = true, "inline", "IPIfNonMatch"
			routes.DirectDNS, routes.ProxyDNS, routes.FallbackDNS = "yandex", "cloudflare", "google"
			routes.Domains = append(routes.Domains, geoassets.RussianZones)
			off := geoassets.Policy{Default: true, Tag: "inline", RoutesOff: true}
			geo := off
			geo.Tag = "202612121847"
			geo.Layered = true
			geo.IPs = []string{"geoip:ru"}
			both := routes
			both.Layered = true
			both.Tag = geo.Tag
			both.IPs = append(both.IPs, "geoip:ru")
			tpl := compile(routes)
			for i, p := range []geoassets.Policy{both, geo, off, geo, routes, off} {
				p.ConfigureXray(tpl, mode != ConfiguratorModeServerBalancer)
				a, _ := json.Marshal(tpl)
				b, _ := json.Marshal(compile(p))
				if string(a) != string(b) {
					for k := range tpl {
						x, _ := json.Marshal(tpl[k])
						y, _ := json.Marshal(compile(p)[k])
						if string(x) != string(y) {
							t.Logf("%s %.850s vs %.850s", k, x, y)
						}
					}
					t.Fatalf("step %d: template update diverged from compiler", i)
				}
				if json.Unmarshal(a, &tpl) != nil {
					t.Fatal("readback")
				}
			}
		})
	}
}
