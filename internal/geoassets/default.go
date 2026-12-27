package geoassets

import (
	"errors"
	"maps"
	"slices"
	"strings"
)

type resolver struct{ host, ip, secondary string }

func (d resolver) url() string { return "https://" + d.host + "/dns-query" }

var resolvers = map[string]resolver{
	"cloudflare": {"cloudflare-dns.com", "1.1.1.1", "1.0.0.1"},
	"google":     {"dns.google", "8.8.8.8", "8.8.4.4"},
	"yandex":     {"common.dot.dns.yandex.net", "77.88.8.8", "77.88.8.1"},
}

func (p Policy) validateDNS() error {
	for _, key := range []string{p.DirectDNS, p.ProxyDNS, p.FallbackDNS} {
		if _, ok := resolvers[key]; !ok {
			return errors.New("Выберите DNS из списка.")
		}
	}
	if p.ProxyDNS == p.FallbackDNS {
		return errors.New("Основной и резервный DNS для VPN должны отличаться.")
	}
	profile := clientProfile{Name: "Default", Strategy: p.Strategy}
	return profile.normalize()
}

func field(key string, value any, destination, tag string) object {
	return object{"type": "field", key: value, destination: tag}
}
func singleton(rule object, key, value string) bool {
	switch list := rule[key].(type) {
	case []any:
		return len(list) == 1 && list[0] == value
	case []string:
		return len(list) == 1 && list[0] == value
	}
	return false
}

// Only the exact built-in exceptions can be replaced during migration.
// Keep Flow-specific selectors, loopbacks and operator-defined rules.
func managedRule(r object) bool {
	if strings.HasPrefix(str(r, "ruleTag"), "AXO-GEO-") {
		return true
	}
	if len(r) != 3 || r["type"] != "field" {
		return false
	}
	if r["outboundTag"] == "direct" {
		return singleton(r, "protocol", "bittorrent") || singleton(r, "domain", "geosite:private") || singleton(r, "ip", "geoip:private") || singleton(r, "inboundTag", "local-dns")
	}
	return r["balancerTag"] == "axo-primary" && singleton(r, "inboundTag", "axo-dns")
}

func (p Policy) selectors(prefix, dest, tag string, domains, ips []string) []any {
	var out []any
	for _, f := range []struct {
		key  string
		list []string
	}{{"domain", domains}, {"ip", ips}} {
		if len(f.list) == 0 {
			continue
		}
		r := field(f.key, f.list, dest, tag)
		r["ruleTag"] = "AXO-GEO-" + prefix + "-" + strings.ToUpper(f.key)
		out = append(out, r)
	}
	return out
}

const (
	primaryDNS  = "axo-dns-primary"
	fallbackDNS = "axo-dns-fallback"
)

func (p Policy) dns(doc object, forced []string) bool {
	dns := doc["dns"].(object)
	hosts, _ := dns["hosts"].(object)
	if hosts == nil {
		hosts = object{}
	}
	local := p.LocalDomains()
	direct := slices.DeleteFunc(slices.Clone(p.Domains), func(s string) bool { return slices.Contains(local, s) })
	var servers []any
	add := func(key, tag string, domains []string, specific bool) {
		d := resolvers[key]
		hosts[d.host] = []any{d.ip, d.secondary}
		entry := object{"address": d.url(), "tag": tag, "timeoutMs": 3000}
		if len(domains) > 0 {
			entry["domains"] = domains
		}
		if specific {
			entry["skipFallback"] = true
		}
		servers = append(servers, entry)
	}
	// Explicit proxy and AI selectors take precedence over a broader Direct suffix.
	forced = compactDomains(forced)
	add(p.ProxyDNS, primaryDNS, forced, false)
	if len(local) > 0 {
		servers = append(servers, object{"address": "localhost", "tag": "local-dns", "domains": local, "skipFallback": true})
	}
	if len(direct) > 0 {
		add(p.DirectDNS, "axo-geo-direct-dns", compactDomains(direct), true)
	}
	add(p.FallbackDNS, fallbackDNS, forced, false)
	dns["hosts"], dns["tag"], dns["servers"], dns["disableFallbackIfMatch"] = hosts, "axo-dns", servers, true
	return len(local) > 0
}

// ConfigureXray is shared by the Flow compiler and the in-place updater.
// Callers supply a generated template or a checked, private copy of one.
func (p Policy) ConfigureXray(doc object, inject bool) {
	dest, via, block := "outboundTag", "proxy", "block"
	routing := doc["routing"].(object)
	if inject {
		dest, via, block = "balancerTag", "axo-primary", "axo-block"
		routing["domainMatcher"] = "hybrid"
	}
	old := routing["rules"].([]any)
	var service, custom, ai []any
	// Partitioning sets the precedence of routing rules. Both direct and
	// proxy resolvers need the full lists, including enabled GeoSite groups.
	dnsPolicy := p
	var groups Policy
	if p.Layered {
		p, groups = p.partition()
	}
	managedDNS := false
	forced := slices.Clone(dnsPolicy.ProxyDomains)
	for _, raw := range old[:len(old)-1] {
		r := raw.(object)
		switch {
		case managedRule(r):
			if r["ruleTag"] == "AXO-GEO-DNS-OUT" {
				managedDNS = true
			}
		case inject && legacyIPv6Block(r):
			// Only the exact untagged block belongs to the old generator.
			continue
		case r["ruleTag"] == "AXO-CLIENT-AI":
			if domains, ok := domainList(r["domain"]); ok {
				domains = ClientAISelectors(domains)
				r = maps.Clone(r)
				r["domain"] = domains
				forced = append(forced, dnsExceptions(domains, dnsPolicy.Domains)...)
			}
			ai = append(ai, r)
		case r["inboundTag"] != nil:
			service = append(service, r)
		case r["outboundTag"] == "axo-dns-out" && r["port"] == "53" && r["network"] == "tcp,udp" && len(r) == 4:
		default:
			custom = append(custom, r)
		}
	}
	addService := func(tag string, src []string, key, value string) {
		r := field("inboundTag", src, key, value)
		r["ruleTag"] = "AXO-GEO-" + tag
		service = append(service, r)
	}
	outs := slices.DeleteFunc(doc["outbounds"].([]any), func(v any) bool {
		tag := v.(object)["tag"]
		return tag == "axo-geo-fallback" || p.RoutesOff && managedDNS && !inject && tag == "axo-dns-out"
	})
	last := field("network", "tcp,udp", dest, via)
	override := p.Default && !p.RoutesOff
	if override {
		if dnsPolicy.dns(doc, forced) {
			service = append(service, field("inboundTag", []any{"local-dns"}, "outboundTag", "direct"))
		}
		addService("DNS-DIRECT", []string{"axo-geo-direct-dns"}, "outboundTag", "direct")
		if !inject && !slices.ContainsFunc(outs, func(v any) bool { return v.(object)["tag"] == "axo-dns-out" }) {
			outs = append(outs, object{"tag": "axo-dns-out", "protocol": "dns"})
		}
		last["ruleTag"] = "AXO-GEO-DEFAULT"
		routing["domainStrategy"] = p.Strategy
	} else {
		// Restore native DNS on a fresh compile or when removing a project
		// override. Do not overwrite an operator's unrelated DNS settings.
		local := p.LocalDomains()
		if managedDNS || inject && doc["dns"].(object)["servers"] == nil {
			restoreFlowDNS(doc, inject, local)
		} else if inject {
			retagFlowDNS(doc["dns"].(object))
		}
		if inject && len(local) > 0 {
			service = append(service, field("inboundTag", []any{"local-dns"}, "outboundTag", "direct"))
		}
	}
	if inject || override {
		addService("DNS-PROXY", []string{primaryDNS, fallbackDNS}, dest, via)
	}
	if inject && (!override || p.Strategy == "IPIfNonMatch") {
		// Remnawave prepends hosts. AsIs retains literal IP/GeoIP matches
		// and sends every unmatched name through the final balancer rule.
		routing["domainStrategy"] = "AsIs"
	} else if override && p.Strategy == "IPIfNonMatch" {
		// A non-injected template retains its second pass and owned loopback.
		last["ip"] = []string{"0.0.0.0/0", "::/0"}
		addService("UNRESOLVED", []string{"axo-geo-unresolved"}, dest, via)
		outs = append([]any{object{"tag": "axo-geo-fallback", "protocol": "loopback", "settings": object{"inboundTag": "axo-geo-unresolved"}}}, outs...)
	}
	doc["outbounds"] = outs
	rules := service
	// TUN clients can send DNS to the LAN gateway or an IPv6 resolver.
	// Intercept port 53 after internal DNS traffic, before any IP rules.
	if inject || override {
		dnsOut := object{"type": "field", "network": "tcp,udp", "port": "53", "outboundTag": "axo-dns-out"}
		if override {
			dnsOut["ruleTag"] = "AXO-GEO-DNS-OUT"
		}
		rules = append(rules, dnsOut)
	}
	rules = append(rules, p.selectors("BLOCK", "outboundTag", block, p.BlockDomains, p.BlockIPs)...)
	rules = append(rules, custom...)
	rules = append(rules, ai...)
	rules = append(rules, p.selectors("PROXY", dest, via, p.ProxyDomains, p.ProxyIPs)...)
	if p.RoutesOff {
		// File-only routes can still include private networks.
		rules = append(rules, groups.groupRules(dest, via, block)...)
		rules = append(rules, (Policy{}).directRules(inject)...)
	} else {
		rules = append(rules, p.directRules(inject)...)
	}
	if !p.RoutesOff {
		rules = append(rules, groups.groupRules(dest, via, block)...)
	}
	routing["rules"] = append(rules, last)
}

// Keep a separate group layer so that an explicit Direct exception wins
// over a geographic block, and explicit Proxy wins over geographic Direct.
func (p Policy) groupRules(dest, via, block string) []any {
	rules := p.selectors("FILE-BLOCK", "outboundTag", block, p.BlockDomains, p.BlockIPs)
	rules = append(rules, p.selectors("FILE-PROXY", dest, via, p.ProxyDomains, p.ProxyIPs)...)
	return append(rules, p.selectors("FILE-DIRECT", "outboundTag", "direct", p.Domains, p.IPs)...)
}

// Existing native templates have two DoH servers tagged axo-dns.
// cloneTemplate shares the array elements with the source document.
func retagFlowDNS(dns object) {
	servers, _ := dns["servers"].([]any)
	for i, raw := range servers {
		s, _ := raw.(object)
		if s["tag"] != "axo-dns" {
			continue
		}
		var tag string
		switch s["address"] {
		case resolvers["cloudflare"].url():
			tag = primaryDNS
		case resolvers["google"].url():
			tag = fallbackDNS
		default:
			continue
		}
		copy := maps.Clone(s)
		copy["tag"] = tag
		servers[i] = copy
	}
}

// These are the native Flow resolver defaults. A later update of a managed
// template must have the same behavior as compiling it from scratch.
func restoreFlowDNS(doc object, inject bool, local []string) {
	rt := doc["routing"].(object)
	dns := doc["dns"].(object)
	delete(dns, "disableFallbackIfMatch")
	hosts, _ := dns["hosts"].(object)
	for _, r := range resolvers {
		delete(hosts, r.host)
	}
	if !inject {
		delete(dns, "tag")
		if len(hosts) == 0 {
			delete(dns, "hosts")
		}
		dns["servers"] = []any{"1.1.1.1", "1.0.0.1"}
		rt["domainStrategy"] = "IPIfNonMatch"
		return
	}
	if hosts == nil {
		hosts = object{}
	}
	for _, d := range []resolver{resolvers["cloudflare"], resolvers["google"]} {
		hosts[d.host] = []any{d.ip, d.secondary}
	}
	dns["tag"] = "axo-dns"
	dns["hosts"] = hosts
	servers := []any{object{"tag": primaryDNS, "address": resolvers["cloudflare"].url(), "timeoutMs": 3500}}
	if len(local) > 0 {
		servers = append(servers, object{"tag": "local-dns", "address": "localhost", "domains": local, "skipFallback": true})
	}
	dns["servers"] = append(servers, object{"tag": fallbackDNS, "address": resolvers["google"].url(), "timeoutMs": 3500})
	rt["domainStrategy"] = "AsIs"
}
