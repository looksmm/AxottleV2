package geoassets

import (
	"errors"
	"slices"
	"strings"
)

type resolver struct{ host, ip string }

func (d resolver) url() string { return "https://" + d.host + "/dns-query" }

var resolvers = map[string]resolver{
	"cloudflare": {"cloudflare-dns.com", "1.1.1.1"},
	"google":     {"dns.google", "8.8.8.8"},
	"yandex":     {"common.dot.dns.yandex.net", "77.88.8.8"},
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
	list, ok := rule[key].([]any)
	return ok && len(list) == 1 && list[0] == value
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
		hosts[d.host] = []any{d.ip}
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
	add(p.ProxyDNS, "axo-dns", forced, false)
	if len(local) > 0 {
		servers = append(servers, object{"address": "localhost", "tag": "local-dns", "domains": local, "skipFallback": true})
	}
	if len(direct) > 0 {
		add(p.DirectDNS, "axo-geo-direct-dns", direct, true)
	}
	add(p.FallbackDNS, "axo-dns", forced, false)
	dns["hosts"], dns["tag"], dns["servers"], dns["disableFallbackIfMatch"] = hosts, "axo-dns", servers, true
	return len(local) > 0
}

// ConfigureXray is shared by the Flow compiler and the in-place updater.
// Callers supply a generated template or a checked, private copy of one.
func (p Policy) ConfigureXray(doc object, inject bool) {
	dest, via, block := "outboundTag", "proxy", "block"
	if inject {
		dest, via, block = "balancerTag", "axo-primary", "axo-block"
	}
	routing := doc["routing"].(object)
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
		case r["ruleTag"] == "AXO-CLIENT-AI":
			ai = append(ai, r)
			switch values := r["domain"].(type) {
			case []string:
				forced = append(forced, values...)
			case []any:
				for _, d := range values {
					if name, ok := d.(string); ok {
						forced = append(forced, name)
					}
				}
			}
		case r["inboundTag"] != nil:
			service = append(service, r)
		case r["outboundTag"] == "axo-dns-out" && r["port"] == "53" && r["network"] == "tcp,udp" && len(r) == 4:
		default:
			custom = append(custom, r)
		}
	}
	if p.RoutesOff {
		// Leave the Flow service rules, custom selectors, AI and final route
		// intact. Only undo the DNS override if it belonged to this editor.
		if managedDNS {
			restoreFlowDNS(doc, inject)
		}
		outs := slices.DeleteFunc(doc["outbounds"].([]any), func(v any) bool {
			tag := v.(object)["tag"]
			return tag == "axo-geo-fallback" || managedDNS && !inject && tag == "axo-dns-out"
		})
		doc["outbounds"] = outs
		if inject {
			service = append(service, field("inboundTag", []any{"axo-dns"}, dest, via))
		}
		rules := append(service, custom...)
		rules = append(rules, ai...)
		if inject {
			rules = append(rules, object{"type": "field", "network": "tcp,udp", "port": "53", "outboundTag": "axo-dns-out"})
		}
		rules = append(rules, groups.groupRules(dest, via, block)...)
		routing["rules"] = append(rules, field("network", "tcp,udp", dest, via))
		return
	}
	if dnsPolicy.dns(doc, forced) {
		service = append(service, field("inboundTag", []any{"local-dns"}, "outboundTag", "direct"))
	}
	addService := func(tag string, src []string, key, value string) {
		r := field("inboundTag", src, key, value)
		r["ruleTag"] = "AXO-GEO-" + tag
		service = append(service, r)
	}
	addService("DNS-DIRECT", []string{"axo-geo-direct-dns"}, "outboundTag", "direct")
	addService("DNS-PROXY", []string{"axo-dns"}, dest, via)
	outs := slices.DeleteFunc(doc["outbounds"].([]any), func(v any) bool { return v.(object)["tag"] == "axo-geo-fallback" })
	if !inject && !slices.ContainsFunc(outs, func(v any) bool { return v.(object)["tag"] == "axo-dns-out" }) {
		outs = append(outs, object{"tag": "axo-dns-out", "protocol": "dns"})
	}
	last := field("network", "tcp,udp", dest, via)
	if p.Strategy == "IPIfNonMatch" {
		// A catch-all network rule would suppress Xray's second pass. Use the
		// balancer for resolved addresses and loop unresolved traffic back to
		// the VPN instead of letting the first freedom outbound handle it.
		last["ip"] = []string{"0.0.0.0/0", "::/0"}
		addService("UNRESOLVED", []string{"axo-geo-unresolved"}, dest, via)
		outs = append([]any{object{"tag": "axo-geo-fallback", "protocol": "loopback", "settings": object{"inboundTag": "axo-geo-unresolved"}}}, outs...)
	}
	last["ruleTag"] = "AXO-GEO-DEFAULT"
	doc["outbounds"] = outs
	rules := append(service, object{"type": "field", "ruleTag": "AXO-GEO-DNS-OUT", "network": "tcp,udp", "port": "53", "outboundTag": "axo-dns-out"})
	rules = append(rules, p.selectors("BLOCK", "outboundTag", block, p.BlockDomains, p.BlockIPs)...)
	rules = append(rules, custom...)
	rules = append(rules, ai...)
	rules = append(rules, p.selectors("PROXY", dest, via, p.ProxyDomains, p.ProxyIPs)...)
	rules = append(rules, p.Rules()...)
	rules = append(rules, groups.groupRules(dest, via, block)...)
	routing["rules"] = append(rules, last)
	routing["domainStrategy"] = p.Strategy
}

// Keep a separate group layer so that an explicit Direct exception wins
// over a geographic block, and explicit Proxy wins over geographic Direct.
func (p Policy) groupRules(dest, via, block string) []any {
	rules := p.selectors("FILE-BLOCK", "outboundTag", block, p.BlockDomains, p.BlockIPs)
	rules = append(rules, p.selectors("FILE-PROXY", dest, via, p.ProxyDomains, p.ProxyIPs)...)
	return append(rules, p.selectors("FILE-DIRECT", "outboundTag", "direct", p.Domains, p.IPs)...)
}

// These are the native Flow resolver defaults. A later update of a managed
// template must have the same behavior as compiling it from scratch.
func restoreFlowDNS(doc object, inject bool) {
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
	hosts["cloudflare-dns.com"] = []any{"1.1.1.1", "1.0.0.1"}
	hosts["dns.google"] = []any{"8.8.8.8", "8.8.4.4"}
	dns["hosts"] = hosts
	dns["servers"] = []any{
		object{"tag": "axo-dns", "address": resolvers["cloudflare"].url(), "timeoutMs": 3500},
		object{"tag": "axo-dns", "address": resolvers["google"].url(), "timeoutMs": 3500},
	}
	rt["domainStrategy"] = "AsIs"
}
