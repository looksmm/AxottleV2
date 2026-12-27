package geoassets

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestClientDomainCoverage(t *testing.T) {
	in := []string{
		"full:child.example.org", "domain:deep.child.example.org", "full:EXAMPLE.org",
		"domain:example.org", "domain:EXAMPLE.ORG", "domain:notexample.org",
		"full:a.test", "full:b.a.test", "domain:c.a.test", "full:A.TEST",
		"geosite:example", "geosite:example", "regexp:A", "regexp:a", "plain",
	}
	want := []string{"domain:example.org", "domain:notexample.org", "full:a.test", "full:b.a.test", "domain:c.a.test", "geosite:example", "regexp:A", "regexp:a", "plain"}
	if got := compactDomains(in); !slices.Equal(got, want) || !slices.Equal(compactDomains(got), want) {
		t.Fatal(got)
	}
}

func TestProxyDNSOnlyForConflictingAI(t *testing.T) {
	p := testDefault()
	p.Layered = true
	p.Domains = []string{RussianZones, "geosite:category-ru", "domain:corp.test", "full:bot.example", "domain:sub.suite.test", "full:x.corp.test"}
	p.ProxyDomains = []string{"domain:proxy.test", "full:api.proxy.test", "geosite:google"}
	ai := object{"type": "field", "ruleTag": "AXO-CLIENT-AI", "domain": []any{
		"domain:gemini.google.com", "domain:ai.ru", "domain:su.example", "full:xn--p1ai", "full:other.su",
		"full:x.corp.test", "domain:example", "domain:suite.test", "domain:noncorp.test", "domain:proxy.test",
	}, "balancerTag": "axo-ai"}
	doc := object{"dns": object{"hosts": object{"private.example": "192.168.10.1"}}, "outbounds": []any{}, "routing": object{"rules": []any{ai, field("network", "tcp,udp", "balancerTag", "axo-primary")}}}
	p.ConfigureXray(doc, true)
	dns := doc["dns"].(object)
	hosts := dns["hosts"].(object)
	for name, ips := range map[string][]any{"cloudflare-dns.com": {"1.1.1.1", "1.0.0.1"}, "dns.google": {"8.8.8.8", "8.8.4.4"}, "common.dot.dns.yandex.net": {"77.88.8.8", "77.88.8.1"}} {
		if !slices.Equal(hosts[name].([]any), ips) {
			t.Fatal(hosts)
		}
	}
	if hosts["private.example"] != "192.168.10.1" {
		t.Fatal("custom host erased")
	}
	var tags []string
	for _, raw := range dns["servers"].([]any) {
		server := raw.(object)
		if server["tag"] == "axo-geo-direct-dns" {
			if !slices.Equal(server["domains"].([]string), p.Domains[:5]) {
				t.Fatal(server)
			}
			continue
		}
		tags = append(tags, server["tag"].(string))
		want := []string{"domain:proxy.test", "geosite:google", "domain:ai.ru", "full:xn--p1ai", "full:other.su", "full:x.corp.test", "full:bot.example", "domain:sub.suite.test"}
		if !slices.Equal(server["domains"].([]string), want) {
			t.Fatalf("forced DNS: %v", server)
		}
	}
	if !slices.Equal(tags, []string{"axo-dns-primary", "axo-dns-fallback"}) {
		t.Fatal(tags)
	}
	for _, v := range doc["routing"].(object)["rules"].([]any) {
		r := v.(object)
		if r["ruleTag"] == "AXO-GEO-DNS-PROXY" && r["balancerTag"] == "axo-primary" && slices.Equal(r["inboundTag"].([]string), tags) {
			return
		}
	}
	t.Fatal("proxy DNS traffic not bound to the primary balancer")
}

func TestLegacyInjectedTemplateSynchronization(t *testing.T) {
	p := testDefault()
	p.ProxyDomains = nil
	p.IPs = Recommended().IPs
	p.Domains = []string{RussianZones, "geosite:category-ru"}
	manual := object{"type": "field", "ip": []any{"::/0"}, "port": "25", "outboundTag": "axo-block", "ruleTag": "mail"}
	oldAI := object{"type": "field", "ruleTag": "AXO-CLIENT-AI", "domain": []any{"domain:google.com", "domain:gemini.google.com", "domain:gstatic.com", "full:a.gemini.google.com"}, "balancerTag": "axo-ai"}
	before := object{"outbounds": []any{object{"tag": "axo-geo-fallback", "protocol": "loopback"}, object{"tag": "direct", "protocol": "freedom"}, object{"tag": "axo-dns-out", "protocol": "dns"}}, "dns": object{}, "routing": object{"domainStrategy": "IPIfNonMatch", "rules": []any{
		object{"type": "field", "ruleTag": "AXO-GEO-UNRESOLVED", "inboundTag": []any{"axo-geo-unresolved"}, "balancerTag": "axo-primary"},
		field("ip", []any{"::/0"}, "outboundTag", "axo-block"), manual, oldAI,
		object{"type": "field", "ruleTag": "AXO-GEO-DEFAULT", "network": "tcp,udp", "ip": []any{"0.0.0.0/0", "::/0"}, "balancerTag": "axo-primary"},
	}}}
	untouched := digest(before)
	after := cloneTemplate(before)
	p.ConfigureXray(after, true)
	if digest(before) != untouched {
		t.Fatal("preview edited the source document")
	}
	body, _ := json.Marshal(after)
	s := string(body)
	for _, bad := range []string{"axo-geo-fallback", "axo-geo-unresolved", "domain:google.com", "domain:gstatic.com", "full:a.gemini.google.com", "0.0.0.0/0"} {
		if strings.Contains(s, bad) {
			t.Fatal("stale selector", bad)
		}
	}
	if strings.Count(s, "::/0") != 2 || strings.Count(s, "domain:gemini.google.com") != 1 || !strings.Contains(s, `"ruleTag":"mail"`) || !strings.Contains(s, `"domainStrategy":"AsIs"`) {
		t.Fatal(s)
	}
	var reloaded object
	if err := json.Unmarshal(body, &reloaded); err != nil {
		t.Fatal(err)
	}
	p.ConfigureXray(reloaded, true)
	if digest(reloaded) != digest(after) {
		t.Fatal("migration is not idempotent")
	}
}

func TestNonInjectedSecondPass(t *testing.T) {
	p := testDefault()
	rt := object{"rules": []any{field("network", "tcp,udp", "outboundTag", "proxy")}}
	doc := object{"dns": object{}, "outbounds": []any{object{"tag": "direct", "protocol": "freedom"}}, "routing": rt}
	p.ConfigureXray(doc, false)
	rules := rt["rules"].([]any)
	last := rules[len(rules)-1].(object)
	if rt["domainStrategy"] != "IPIfNonMatch" || doc["outbounds"].([]any)[0].(object)["tag"] != "axo-geo-fallback" || last["outboundTag"] != "proxy" || !slices.Equal(last["ip"].([]string), []string{"0.0.0.0/0", "::/0"}) {
		t.Fatal(doc)
	}
}

func TestNativeLegacyResolvers(t *testing.T) {
	original := object{
		"dns": object{"servers": []any{
			object{"tag": "axo-dns", "address": resolvers["cloudflare"].url(), "timeoutMs": 3500},
			object{"tag": "custom", "address": "localhost"},
			object{"tag": "axo-dns", "address": resolvers["google"].url(), "timeoutMs": 3500},
		}},
		"outbounds": []any{},
		"routing": object{"rules": []any{
			field("inboundTag", []any{"axo-dns"}, "balancerTag", "axo-primary"),
			field("ip", []string{"::/0"}, "outboundTag", "axo-block"),
			field("network", "tcp,udp", "balancerTag", "axo-primary"),
		}},
	}
	before := digest(original)
	scope := Policy{RoutesOff: true, Default: true}
	doc := cloneTemplate(original)
	scope.ConfigureXray(doc, true)
	servers := doc["dns"].(object)["servers"].([]any)
	for i, tag := range []string{"axo-dns-primary", "custom", "axo-dns-fallback"} {
		if servers[i].(object)["tag"] != tag {
			t.Fatal(servers)
		}
	}
	first := digest(doc)
	scope.ConfigureXray(doc, true)
	if first != digest(doc) || before != digest(original) {
		t.Fatal("non-idempotent retag or original mutated")
	}
}
