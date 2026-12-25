package geoassets

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestLayeredDirectDNS(t *testing.T) {
	p := Policy{
		Default: true, Layered: true, Tag: "202612230136", Strategy: "IPIfNonMatch",
		DirectDNS: "yandex", ProxyDNS: "cloudflare", FallbackDNS: "google",
		Domains: []string{"domain:localhost", RussianZones, "domain:example.org", "geosite:category-ru"},
		IPs:     []string{"geoip:ru"}, ProxyDomains: []string{"domain:proxy.example.org"},
		BlockDomains: []string{"geosite:ads"},
	}
	doc := object{
		"outbounds": []any{object{"tag": "direct", "protocol": "freedom"}, object{"tag": "block", "protocol": "blackhole"}},
		"dns":       object{}, "routing": object{"rules": []any{field("network", "tcp,udp", "outboundTag", "proxy")}},
	}
	for _, step := range []struct {
		domains, want []string
	}{
		{p.Domains, []string{RussianZones, "domain:example.org", "geosite:category-ru"}},
		{[]string{"geosite:category-ru"}, []string{"geosite:category-ru"}},
		{[]string{"domain:example.org"}, []string{"domain:example.org"}},
	} {
		p.Domains = step.domains
		p.ConfigureXray(doc, false)
		before := digest(doc)
		p.ConfigureXray(doc, false)
		if digest(doc) != before {
			t.Fatal("second synchronization changed the document")
		}
		var direct int
		for _, raw := range doc["dns"].(object)["servers"].([]any) {
			s := raw.(object)
			domains, _ := s["domains"].([]string)
			if s["tag"] == "axo-geo-direct-dns" {
				direct++
				if !slices.Equal(domains, step.want) || s["skipFallback"] != true {
					t.Fatalf("wrong direct DNS selectors: %v", s)
				}
			} else if slices.Contains(domains, "geosite:category-ru") {
				t.Fatal("direct group assigned to another resolver")
			}
		}
		if direct != 1 {
			t.Fatal("expected a single direct resolver")
		}
	}
}

func TestLayeredProxyDNS(t *testing.T) {
	p := Policy{
		Default: true, Layered: true, Strategy: "IPIfNonMatch",
		DirectDNS: "yandex", ProxyDNS: "cloudflare", FallbackDNS: "google",
		Domains: []string{"geosite:category-ru"}, BlockDomains: []string{"geosite:ads"},
	}
	for _, inject := range []bool{false, true} {
		doc := object{
			"outbounds": []any{}, "dns": object{},
			"routing": object{"rules": []any{
				object{"ruleTag": "AXO-CLIENT-AI", "domain": []any{"domain:ai.example.org"}},
				field("network", "tcp,udp", "outboundTag", "proxy"),
			}},
		}
		for _, domains := range [][]string{{"geosite:google"}, {"domain:test.org", "geosite:google"}, {}} {
			p.ProxyDomains = domains
			p.ConfigureXray(doc, inject)
			before := digest(doc)
			p.ConfigureXray(doc, inject)
			if digest(doc) != before {
				t.Fatal("proxy DNS changed on repeated sync")
			}
			want := append(slices.Clone(domains), "domain:ai.example.org")
			var addresses []string
			for _, raw := range doc["dns"].(object)["servers"].([]any) {
				server := raw.(object)
				got, _ := server["domains"].([]string)
				if server["tag"] == "axo-dns" {
					addresses = append(addresses, server["address"].(string))
					if !slices.Equal(got, want) {
						t.Fatalf("wrong proxy selectors %v, want %v", got, want)
					}
				} else if slices.Contains(got, "geosite:google") {
					t.Fatal("proxy group assigned to a non-proxy resolver")
				}
			}
			if !slices.Equal(addresses, []string{resolvers[p.ProxyDNS].url(), resolvers[p.FallbackDNS].url()}) {
				t.Fatalf("wrong resolvers: %v", addresses)
			}
		}
	}
}

func TestRoutingSettings(t *testing.T) {
	rel := &Release{Tag: "202612121847", Site: File{SHA256: "site", Codes: []string{"category-ru", "ads"}}, IP: File{SHA256: "ip", Codes: []string{"ru"}}}
	prev := state{Policy: Policy{Tag: InlineTag, Default: true}, Catalog: rel}
	build := func(routes, geo bool) change {
		return change{AllFlows: true, SiteHash: "site", IPHash: "ip", Settings: &routingSettings{
			Tag: rel.Tag, GeoEnabled: geo, RoutesEnabled: routes,
			Routes: Policy{DirectDNS: "yandex", ProxyDNS: "cloudflare", FallbackDNS: "google", Torrent: true, Domains: []string{RussianZones, "example.com"}, ProxyDomains: []string{"private.example.com"}},
			Groups: []geoGroup{{"geosite:category-ru", "direct"}, {"geoip:ru", "proxy"}, {"geosite:ads", "block"}},
		}}
	}
	doc := object{"outbounds": []any{object{"tag": "direct", "protocol": "freedom"}, object{"tag": "block", "protocol": "blackhole"}}, "dns": object{"queryStrategy": "UseIP", "servers": []any{"1.1.1.1", "1.0.0.1"}}, "routing": object{"domainStrategy": "IPIfNonMatch", "rules": []any{object{"type": "field", "ruleTag": "AXO-CLIENT-AI", "domain": []any{"domain:ai.example"}, "outboundTag": "proxy"}, field("network", "tcp,udp", "outboundTag", "proxy")}}}
	orig := digest(doc)
	for _, mode := range []int{1, 3, 2, 0, 2, 3, 1, 0} {
		r, g := mode&1 != 0, mode&2 != 0
		in := build(r, g)
		cat, e := in.derive(prev, defaultProfile())
		if e != nil {
			t.Fatal(e)
		}
		if !g {
			cat = &Release{Tag: InlineTag}
		}
		p := in.Policy
		if e = p.Normalize(cat); e != nil {
			t.Fatal(e)
		}
		if len(in.Settings.Routes.Domains) != 2 || len(in.Settings.Groups) != 3 || !in.Settings.Routes.Torrent {
			t.Fatal("lost disabled settings")
		}
		p.ConfigureXray(doc, false)
		before := digest(doc)
		p.ConfigureXray(doc, false)
		raw, _ := json.Marshal(doc)
		s := string(raw)
		if before != digest(doc) || !strings.Contains(s, "AXO-CLIENT-AI") || (mode == 0 && orig != before) {
			t.Fatalf("mode %d not reversible %s", mode, s)
		}
		for key, want := range map[string]bool{"geosite:ads": g, "geoip:ru": g, "AXO-GEO-FILE-DIRECT": g, "AXO-GEO-DNS-DIRECT": r, "bittorrent": r, "domain:example.com": r, "common.dot.dns.yandex.net": r} {
			if strings.Contains(s, key) != want {
				t.Fatalf("%d: %s %s", mode, key, s)
			}
		}
		if r && g && strings.Index(s, "AXO-GEO-DOMAINS") > strings.Index(s, "AXO-GEO-FILE-BLOCK") {
			t.Fatal("group preempted explicit route")
		}
		if (p.header(cat, defaultProfile()) != "") != g {
			t.Fatal("header mismatch")
		}
	}
	for _, bad := range []func(*change){
		func(c *change) { c.SiteHash = "new" },
		func(c *change) { c.Settings.Groups[0].Selector = "geosite:not-in-release" },
		func(c *change) { c.Settings.Groups[1].Action = "unknown" },
		func(c *change) { c.Settings.Groups[1] = c.Settings.Groups[0] },
		func(c *change) { c.Settings.Groups = nil },
		func(c *change) { c.Settings.Routes.Domains = []string{"geosite:ads"} },
	} {
		c := build(true, true)
		bad(&c)
		if _, err := c.derive(prev, defaultProfile()); err == nil {
			t.Fatal("accepted invalid routing")
		}
	}
	clear, e := compileProviders(t.Context(), state{Policy: Policy{Tag: InlineTag, Default: true, RoutesOff: true}, Release: &Release{Tag: InlineTag}})
	if e != nil || !strings.Contains(string(clear.Sing), "[]") || !strings.Contains(string(clear.Clash), "[]") {
		t.Fatal("empty Direct", e)
	}
}
func TestGeoLatestComplete(t *testing.T) {
	var valid manifest
	if e := json.Unmarshal([]byte(`{"tag_name":"202612180054","published_at":"2026-12-18T00:54:10Z","assets":[{"name":"geoip.dat","size":10,"browser_download_url":"https://github.com/runetfreedom/russia-v2ray-rules-dat/releases/download/202612180054/geoip.dat","digest":"sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},{"name":"geosite.dat","size":11,"browser_download_url":"https://github.com/runetfreedom/russia-v2ray-rules-dat/releases/download/202612180054/geosite.dat","digest":"sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}]}`), &valid); e != nil {
		t.Fatal(e)
	}
	empty := manifest{Tag: "202612180957", Published: valid.Published}
	inputs := []manifest{empty, valid}
	if best, e := selectRelease(inputs, ""); e != nil || best.Tag != valid.Tag {
		t.Fatal("skipped complete release", e)
	}
	if _, e := selectRelease(inputs, empty.Tag); e == nil {
		t.Fatal("pin silently advanced")
	}
	inputs[1].Assets[0].Digest = ""
	if _, e := selectRelease(inputs, ""); e == nil {
		t.Fatal("unverified release")
	}
}
