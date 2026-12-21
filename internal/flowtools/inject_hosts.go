package flowtools

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/looksmm/AxottleV2/internal/geoassets"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

type injectExitTarget struct {
	NodeID           string
	NodeName         string
	Address          string
	Port             int
	SNI              string
	Path             string
	Fingerprint      string
	ProfileUUID      string
	InboundUUID      string
	InboundTag       string
	EntryOutboundTag string
	RelayVlessRoute  int
	IsWarp           bool
}

type injectRelayTarget struct {
	CDN          bool
	XHTTPTLS     bool
	NodeID       string
	NodeName     string
	Address      string
	Port         int
	SNI          string
	Path         string
	WSHost       string
	ProfileUUID  string
	InboundUUID  string
	VlessRouteID int
}

type injectTopology struct {
	AIRelays          []injectRelayTarget
	missingBindings   []string
	missingTransports []string
	PrimaryExits      []injectExitTarget
	AIExits           []injectExitTarget
	AIDomains         []string
	Relays            []injectRelayTarget
}

type remnaHostSummary struct {
	SNI          string          `json:"sni"`
	Host         string          `json:"host"`
	ALPN         json.RawMessage `json:"alpn,omitempty"`
	Extra        map[string]any  `json:"xhttpExtraParams"`
	Address      string          `json:"address"`
	Port         int             `json:"port"`
	TemplateUUID string          `json:"xrayJsonTemplateUuid"`
	IsDisabled   bool            `json:"isDisabled"`
	UUID         string          `json:"uuid"`
	ViewPosition *int            `json:"viewPosition"`
	Remark       string          `json:"remark"`
	IsHidden     bool            `json:"isHidden"`
	VlessRouteID *int            `json:"vlessRouteId"`
	Inbound      struct {
		ProfileUUID string `json:"configProfileUuid"`
		InboundUUID string `json:"configProfileInboundUuid"`
	} `json:"inbound"`
}

func (c *remnawaveClient) listHosts(ctx context.Context) ([]remnaHostSummary, error) {
	var hosts []remnaHostSummary
	if err := c.call(ctx, http.MethodGet, "/hosts", nil, &hosts); err != nil {
		return nil, err
	}
	return hosts, nil
}

// A Flow with injectHosts publishes one visible host regardless of how many
// entries it uses. Switching the first node must not change that host's identity.
func (c *remnawaveClient) publishInjectHost(ctx context.Context, previous map[string]string, p hostUpsertParams) (string, error) {
	if p.IsHidden || p.VlessRouteID <= 0 || p.XrayJSONTemplateUUID == "" || p.InboundUUID == "" {
		return "", fmt.Errorf("missing public Flow host identity")
	}
	hosts, err := c.listHosts(ctx)
	if err != nil {
		return "", err
	}
	owned := make(map[string]bool, len(previous))
	for _, id := range previous {
		owned[id] = true
	}
	var selected string
	var duplicates []string
	best := 0
	for _, h := range hosts {
		if h.UUID == "" || h.IsHidden || h.VlessRouteID == nil || *h.VlessRouteID != p.VlessRouteID {
			continue
		}
		// Different templates can share a route number. A recorded UUID is
		// also valid when moving this Flow from server-side balancing.
		if !owned[h.UUID] && (h.TemplateUUID != p.XrayJSONTemplateUUID || h.IsDisabled) {
			continue
		}
		score := 1
		if !h.IsDisabled {
			score += 2
		}
		if owned[h.UUID] {
			score++
		}
		if h.Inbound.InboundUUID == p.InboundUUID {
			score += 4
		}
		if score > best || (score == best && h.UUID < selected) {
			selected, best = h.UUID, score
		}
		if !h.IsDisabled && owned[h.UUID] {
			duplicates = append(duplicates, h.UUID)
		}
	}
	// The list above is authoritative even when the previous Apply lost
	// its receipt. Never fall back to matching a user-editable remark.
	id, err := c.writeHost(ctx, selected, p)
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", fmt.Errorf("Remnawave did not confirm the public host")
	}
	// Only retire previously recorded hosts, and only after the replacement
	// succeeded. Retain the old record to allow recovery without data loss.
	verified := false
	for _, old := range duplicates {
		if old == id {
			continue
		}
		if !verified {
			if err := c.verifyDelivery(ctx); err != nil {
				return "", err
			}
			verified = true
		}
		if err := c.patchHost(ctx, old, map[string]any{"isDisabled": true}); err != nil {
			return "", fmt.Errorf("disable duplicate Flow host: %w", err)
		}
	}
	return id, nil
}

func (c *remnawaveClient) deleteHost(ctx context.Context, uuid string) error {
	if uuid == "" {
		return nil
	}
	return c.call(ctx, http.MethodDelete, "/hosts/"+url.PathEscape(uuid), nil, nil)
}

func (c *remnawaveClient) upsertTemplate(ctx context.Context, name string, doc map[string]any) (string, error) {
	var listResp struct {
		Templates []struct {
			UUID string `json:"uuid"`
			Name string `json:"name"`
			Type string `json:"templateType"`
		} `json:"templates"`
	}
	if err := c.call(ctx, http.MethodGet, "/subscription-templates", nil, &listResp); err != nil {
		return "", err
	}
	tplUUID := ""
	for _, t := range listResp.Templates {
		if t.Type == "XRAY_JSON" && t.Name == name && t.UUID != "" {
			tplUUID = t.UUID
			break
		}
	}
	if tplUUID == "" {
		var created struct {
			UUID string `json:"uuid"`
		}
		if err := c.call(ctx, http.MethodPost, "/subscription-templates", map[string]any{
			"name":         name,
			"templateType": "XRAY_JSON",
		}, &created); err != nil {
			return "", err
		}
		tplUUID = created.UUID
	}
	if tplUUID == "" {
		return "", fmt.Errorf("Remnawave не вернул UUID шаблона %s", name)
	}
	if err := c.call(ctx, http.MethodPatch, "/subscription-templates", map[string]any{
		"uuid":         tplUUID,
		"templateJson": doc,
	}, nil); err != nil {
		return "", err
	}
	return tplUUID, nil
}

// extractInjectTopology analyzes the compiled entry profile, live exit inbounds,
// and pushed entry relays to determine which direct EU exits belong to the default
// primary pool, which belong to domain-specific (AI/WARP) pools, and which RU
// relays form the reserve pool.
func extractInjectTopology(
	entryProfile *compiledProfile,
	entryOutbounds []any,
	entryRules []any,
	entryBalancers []any,
	liveExits map[string][]activeTransitInbound,
	nodes map[string]nodeMeta,
	relays []injectRelayTarget,
	clientTransport clientTransportSpec,
	exitRouteByTag map[string]int,
	bindings map[string]transitBinding,
) injectTopology {
	topo := injectTopology{Relays: relays}
	if entryProfile == nil {
		return topo
	}

	// Map entry outbound tag -> resolved exit target.
	outToTarget := map[string]injectExitTarget{}
	for _, item := range entryOutbounds {
		o, _ := item.(map[string]any)
		if o == nil || stringVal(o["protocol"]) != "vless" {
			continue
		}
		tag := stringVal(o["tag"])
		nids := entryProfile.OutboundNodeIDs[tag]
		if len(nids) == 0 {
			continue
		}
		nid := nids[0]
		nm := nodes[nid]
		liveList := liveExits[nid]
		wantPort := 0
		if st, ok := o["settings"].(map[string]any); ok {
			if vn := sliceAny(st["vnext"]); len(vn) > 0 {
				if v0, ok := vn[0].(map[string]any); ok {
					wantPort = intVal(v0["port"])
				}
			}
		}
		// Use the exact binding selected for the relay by the compiled block.
		// Re-matching by SNI or short ID can silently change the exit role.
		binding, ok := bindings[tag]
		var chosen *activeTransitInbound
		if ok && binding.node == nid {
			for i := range liveList {
				c := &liveList[i]
				if c.isTransit() && c.Tag == binding.tag && c.ProfileUUID == binding.profile && c.InboundUUID == binding.inbound {
					chosen = c
					break
				}
			}
		}
		if chosen == nil || chosen.InboundUUID == "" || chosen.ProfileUUID == "" || chosen.Port != wantPort {
			topo.missingBindings = append(topo.missingBindings, tag)
			continue
		}
		// If the Flow's entry block uses a non-raw transport (e.g. xhttp, grpc),
		// prefer the matching client-facing exit inbound (same port & direct/warp role)
		// so direct EU outbounds in the client JSON use the exact protocol chosen by the user!
		clientChoice := chosen
		wantNet := strings.ToLower(strings.TrimSpace(clientTransport.Network))
		if wantNet == "tcp" {
			wantNet = "raw"
		}
		if wantNet != "" && wantNet != "raw" {
			for i := range liveList {
				cand := &liveList[i]
				if cand.ClientTransport && cand.Port == chosen.Port && cand.IsWarp == chosen.IsWarp && cand.Network == wantNet && cand.InboundUUID != "" && cand.ProfileUUID != "" {
					clientChoice = cand
					break
				}
			}
		}
		if wantNet != "" && wantNet != "raw" && clientChoice.Network != wantNet {
			topo.missingTransports = append(topo.missingTransports, tag)
		}
		addr := nm.Domain
		if addr == "" {
			addr = nm.IP
		}
		sni := clientChoice.ServerName
		if sni == "" {
			sni = addr
		}
		fp := clientTransport.Fingerprint
		if fp == "" {
			fp = "chrome"
		}
		outToTarget[tag] = injectExitTarget{
			NodeID:           nid,
			NodeName:         nm.Name,
			Address:          addr,
			Port:             clientChoice.Port,
			SNI:              sni,
			Path:             clientTransport.Path,
			Fingerprint:      fp,
			ProfileUUID:      clientChoice.ProfileUUID,
			InboundUUID:      clientChoice.InboundUUID,
			InboundTag:       clientChoice.Tag,
			EntryOutboundTag: tag,
			RelayVlessRoute:  exitRouteByTag[tag],
			IsWarp:           clientChoice.IsWarp,
		}
	}

	return classifyInjectTargets(topo, outToTarget, entryRules, entryBalancers)
}

// The preview and Apply must group the same routes. Only Apply needs live
// Remnawave UUIDs to attach the generated hidden hosts.
func classifyInjectTargets(topo injectTopology, outToTarget map[string]injectExitTarget, entryRules, entryBalancers []any) injectTopology {
	// Map balancer tag -> outbound tag selectors.
	balSelectors := map[string][]string{}
	for _, b := range entryBalancers {
		bm, _ := b.(map[string]any)
		if bm == nil {
			continue
		}
		tag := stringVal(bm["tag"])
		if tag != "" {
			balSelectors[tag] = sliceStrings(bm["selector"])
		}
	}

	resolveOutTags := func(rule map[string]any) []string {
		if ot := stringVal(rule["outboundTag"]); ot != "" {
			return []string{ot}
		}
		if bt := stringVal(rule["balancerTag"]); bt != "" {
			sels := balSelectors[bt]
			var matched []string
			for otag := range outToTarget {
				for _, prefix := range sels {
					if prefix != "" && strings.HasPrefix(otag, prefix) {
						matched = append(matched, otag)
						break
					}
				}
			}
			slices.Sort(matched)
			return matched
		}
		return nil
	}

	seenPrimary := map[string]bool{}
	seenAI := map[string]bool{}
	seenAIDomain := map[string]bool{}

	for _, r := range entryRules {
		rm, _ := r.(map[string]any)
		if rm == nil {
			continue
		}
		inTags := sliceStrings(rm["inboundTag"])
		if len(inTags) > 0 && strings.HasPrefix(inTags[0], "warp-") {
			continue
		}
		domains := sliceStrings(rm["domain"])
		ips := sliceStrings(rm["ip"])
		outTags := resolveOutTags(rm)
		if len(outTags) == 0 {
			continue
		}
		if len(domains) > 0 && len(ips) == 0 {
			// Domain-specific route (e.g. Google/Gemini/AI pool).
			for _, d := range domains {
				if d != "" && !seenAIDomain[d] {
					seenAIDomain[d] = true
					topo.AIDomains = append(topo.AIDomains, d)
				}
			}
			for _, otag := range outTags {
				if t, ok := outToTarget[otag]; ok {
					key := t.NodeID + "|" + t.InboundUUID
					if !seenAI[key] {
						seenAI[key] = true
						topo.AIExits = append(topo.AIExits, t)
					}
				}
			}
			continue
		}
		if len(domains) == 0 && len(ips) == 0 {
			// Default catch-all route.
			for _, otag := range outTags {
				if t, ok := outToTarget[otag]; ok {
					key := t.NodeID + "|" + t.InboundUUID
					if !seenPrimary[key] {
						seenPrimary[key] = true
						topo.PrimaryExits = append(topo.PrimaryExits, t)
					}
				}
			}
		}
	}

	// Fallback: if no explicit catch-all matched, include all non-warp exit targets.
	if len(topo.PrimaryExits) == 0 {
		for _, t := range outToTarget {
			if t.IsWarp {
				continue
			}
			key := t.NodeID + "|" + t.InboundUUID
			if !seenPrimary[key] {
				seenPrimary[key] = true
				topo.PrimaryExits = append(topo.PrimaryExits, t)
			}
		}
	}
	slices.SortFunc(topo.PrimaryExits, func(a, b injectExitTarget) int {
		return strings.Compare(a.NodeName+a.InboundTag, b.NodeName+b.InboundTag)
	})
	slices.SortFunc(topo.AIExits, func(a, b injectExitTarget) int {
		return strings.Compare(a.NodeName+a.InboundTag, b.NodeName+b.InboundTag)
	})
	return topo
}

func injectHostPrefix(flowID string) string {
	return "axo_" + strings.ToLower(shortIDPrefix(flowID)) + "_"
}

func injectTagPrefix(flowID, suffix string) string {
	return "AXO_" + strings.ToUpper(shortIDPrefix(flowID)) + "_" + strings.ToUpper(suffix) + "_"
}

func buildInjectHostsTemplate(flowID string, mode string, topo injectTopology, balCfg bundleBalancerSettings) map[string]any {
	return buildInjectTemplate(flowID, mode, topo, balCfg, nil)
}

func buildInjectTemplate(flowID string, mode string, topo injectTopology, balCfg bundleBalancerSettings, geo *geoassets.Policy) map[string]any {
	prefix := injectHostPrefix(flowID)
	hasDirect := mode == ConfiguratorModeInjectHosts && len(topo.PrimaryExits) > 0
	hasRelays := len(topo.Relays) > 0
	hasAI := (mode == ConfiguratorModeInjectHosts || mode == ConfiguratorModeInjectHostsRelays) && len(topo.AIDomains) > 0 && (len(topo.AIExits) > 0 || hasRelays)
	hasAIDirect := mode == ConfiguratorModeInjectHosts && hasAI && len(topo.AIExits) > 0
	hasAIRelays := hasAI && hasRelays

	strategy := map[string]any{"type": "leastPing"}
	if len(balCfg.Strategy) > 0 && stringVal(balCfg.Strategy["type"]) != "" {
		strategy = cloneMap(balCfg.Strategy)
	}
	tagD := injectTagPrefix(flowID, "D")
	tagR := injectTagPrefix(flowID, "R")
	tagAID := injectTagPrefix(flowID, "AI_D")
	tagAIR := injectTagPrefix(flowID, "AI_R")

	var injectList []any
	var obsSelectors []any
	if hasDirect {
		injectList = append(injectList, map[string]any{
			"selectFrom": "HIDDEN",
			"selector":   map[string]any{"type": "remarkRegex", "pattern": "^" + prefix + "d_"},
			"tagPrefix":  tagD,
		})
		obsSelectors = append(obsSelectors, tagD)
	}
	if hasRelays {
		injectList = append(injectList, map[string]any{
			"selectFrom": "HIDDEN",
			"selector":   map[string]any{"type": "remarkRegex", "pattern": "^" + prefix + "r_"},
			"tagPrefix":  tagR,
		})
		obsSelectors = append(obsSelectors, tagR)
	}
	if hasAIDirect {
		injectList = append(injectList, map[string]any{
			"selectFrom": "HIDDEN",
			"selector":   map[string]any{"type": "remarkRegex", "pattern": "^" + prefix + "ai_d_"},
			"tagPrefix":  tagAID,
		})
		obsSelectors = append(obsSelectors, tagAID)
	}
	if hasAIRelays {
		injectList = append(injectList, map[string]any{
			"selectFrom": "HIDDEN",
			"selector":   map[string]any{"type": "remarkRegex", "pattern": "^" + prefix + "ai_r_"},
			"tagPrefix":  tagAIR,
		})
		obsSelectors = append(obsSelectors, tagAIR)
	}

	outbounds := []any{
		map[string]any{
			"tag":            "direct",
			"protocol":       "freedom",
			"streamSettings": map[string]any{"sockopt": map[string]any{"domainStrategy": "UseIPv4"}},
		},
		map[string]any{
			"tag":      "axo-block",
			"protocol": "blackhole",
		},
		map[string]any{
			"tag":      "axo-dns-out",
			"protocol": "dns",
		},
	}

	var balancers []any
	var rules []any

	// Remnawave names the first injected outbound exactly tagPrefix and
	// appends -2, -3, ... to the others. Never leave a terminal balancer
	// without a fallback: Xray would otherwise take the first global outbound
	// during startup or after failed probes, crossing route boundaries.
	addGroup := func(tag, reserve, directPrefix, relayPrefix, loop, inbound string, direct, relay bool, exits int) {
		add := func(name, prefix, fallback string, count int) {
			balancers = append(balancers, map[string]any{
				"tag": name, "selector": []any{prefix},
				"strategy": poolStrategy(strategy, count), "fallbackTag": fallback,
			})
		}
		cascades := max(1, exits) * len(topo.Relays)
		if relayPrefix == tagAIR && len(topo.AIRelays) > 0 {
			cascades = len(topo.AIRelays)
		}
		switch {
		case direct && relay:
			outbounds = append(outbounds, map[string]any{
				"tag": loop, "protocol": "loopback", "settings": map[string]any{"inboundTag": inbound},
			})
			add(tag, directPrefix, loop, exits)
			add(reserve, relayPrefix, relayPrefix, cascades)
			rules = append(rules, map[string]any{"type": "field", "inboundTag": []any{inbound}, "balancerTag": reserve})
		case direct:
			add(tag, directPrefix, directPrefix, exits)
		case relay:
			add(tag, relayPrefix, relayPrefix, cascades)
		}
	}
	addGroup("axo-primary", "axo-reserve", tagD, tagR, "axo-to-reserve", "axo-reserve-in", hasDirect, hasRelays, len(topo.PrimaryExits))
	addGroup("axo-ai", "axo-ai-reserve", tagAID, tagAIR, "axo-ai-to-reserve", "axo-ai-reserve-in", hasAIDirect, hasAIRelays, len(topo.AIExits))

	// Pair each local resolver with its route. No domestic DNS override
	// should survive after a project removes a Direct rule.
	if geo == nil {
		defaults := geoassets.Recommended()
		geo = &defaults
	}
	localDNS := geo.LocalDomains()
	if len(localDNS) > 0 {
		rules = append(rules, map[string]any{"type": "field", "inboundTag": []any{"local-dns"}, "outboundTag": "direct"})
	}
	rules = append(rules,
		map[string]any{"type": "field", "inboundTag": []any{"axo-dns"}, "balancerTag": "axo-primary"},
		map[string]any{"type": "field", "ip": []any{"::/0"}, "outboundTag": "axo-block"},
	)
	if hasAI && len(topo.AIDomains) > 0 {
		rules = append(rules, map[string]any{
			"type":        "field",
			"ruleTag":     "AXO-CLIENT-AI",
			"domain":      clientAIDomains(topo.AIDomains),
			"balancerTag": "axo-ai",
		})
	}
	// Keep the Flow's AI and fallback selectors ahead of project-wide Direct rules.
	rules = append(rules, geo.Rules()...)
	rules = append(rules,
		map[string]any{"type": "field", "network": "tcp,udp", "port": "53", "outboundTag": "axo-dns-out"},
		map[string]any{"type": "field", "network": "tcp,udp", "balancerTag": "axo-primary"},
	)

	servers := []any{map[string]any{"tag": "cloudflare-dns", "address": "https://cloudflare-dns.com/dns-query", "timeoutMs": 1000}}
	if len(localDNS) > 0 {
		servers = append(servers, map[string]any{"tag": "local-dns", "address": "localhost", "domains": localDNS, "skipFallback": true})
	}
	servers = append(servers, map[string]any{"tag": "google-dns", "address": "https://dns.google/dns-query", "timeoutMs": 1000})
	doc := map[string]any{
		"log": map[string]any{"loglevel": "warning"},
		"dns": map[string]any{
			"tag":           "axo-dns",
			"queryStrategy": "UseIPv4",
			"hosts": map[string]any{
				"cloudflare-dns.com": []any{"1.1.1.1", "1.0.0.1"},
				"dns.google":         []any{"8.8.8.8", "8.8.4.4"},
			},
			"servers": servers,
		},
		"inbounds": []any{
			map[string]any{
				"tag":      "socks",
				"listen":   "127.0.0.1",
				"port":     10808,
				"protocol": "socks",
				"settings": map[string]any{"udp": true},
				"sniffing": map[string]any{"enabled": true, "routeOnly": false, "destOverride": []any{"http", "tls", "quic"}},
			},
			map[string]any{
				"tag":      "http",
				"listen":   "127.0.0.1",
				"port":     10809,
				"protocol": "http",
				"sniffing": map[string]any{"enabled": true, "routeOnly": false, "destOverride": []any{"http", "tls", "quic"}},
			},
		},
		"outbounds": outbounds,
		"routing": map[string]any{
			"domainStrategy": "AsIs",
			"balancers":      balancers,
			"rules":          rules,
		},
		"remnawave": map[string]any{
			"injectHosts": injectList,
		},
	}

	// Propagate Flow's balancer pingConfig (sampling, interval, timeout, httpMethod,
	// destination) into burstObservatory when explicitly configured or when leastLoad
	// is selected; strip direct `connectivity` probes on clients so throttled direct
	// probes from RF never stall client burstObservatory.
	if len(balCfg.PingConfig) > 0 || stringVal(strategy["type"]) == "leastLoad" {
		pc := map[string]any{
			"destination": "https://connectivitycheck.gstatic.com/generate_204",
			"interval":    "30s",
			"timeout":     "5s",
			"sampling":    3,
			"httpMethod":  "GET",
		}
		for k, v := range balCfg.PingConfig {
			if k == "connectivity" {
				continue
			}
			if s, isStr := v.(string); isStr && strings.TrimSpace(s) == "" {
				continue
			}
			pc[k] = v
		}
		doc["burstObservatory"] = map[string]any{
			"pingConfig":      pc,
			"subjectSelector": obsSelectors,
		}
	} else {
		doc["observatory"] = map[string]any{
			"probeURL":          "https://connectivitycheck.gstatic.com/generate_204",
			"probeInterval":     "10s",
			"enableConcurrency": true,
			"subjectSelector":   obsSelectors,
		}
	}
	if geo.Default {
		geo.ConfigureXray(doc, true)
	}
	return doc
}

func buildServerBalancerTemplate() map[string]any { return buildServerTemplate(nil) }
func buildServerTemplate(geo *geoassets.Policy) map[string]any {
	if geo == nil {
		defaults := geoassets.Recommended()
		geo = &defaults
	}
	rules := geo.Rules()
	rules = append(rules, map[string]any{"type": "field", "network": "tcp,udp", "outboundTag": "proxy"})
	doc := map[string]any{
		"log": map[string]any{"loglevel": "warning"},
		"dns": map[string]any{
			"queryStrategy": "UseIP",
			"servers":       []any{"1.1.1.1", "1.0.0.1"},
		},
		"inbounds": []any{
			map[string]any{
				"tag":      "socks",
				"listen":   "127.0.0.1",
				"port":     10808,
				"protocol": "socks",
				"settings": map[string]any{"auth": "noauth", "udp": true},
				"sniffing": map[string]any{"enabled": true, "routeOnly": false, "destOverride": []any{"http", "tls", "quic"}},
			},
			map[string]any{
				"tag":      "http",
				"listen":   "127.0.0.1",
				"port":     10809,
				"protocol": "http",
				"settings": map[string]any{"allowTransparent": false},
				"sniffing": map[string]any{"enabled": true, "routeOnly": false, "destOverride": []any{"http", "tls", "quic"}},
			},
		},
		"outbounds": []any{
			map[string]any{"tag": "direct", "protocol": "freedom"},
			map[string]any{"tag": "block", "protocol": "blackhole"},
		},
		"routing": map[string]any{
			"domainMatcher":  "hybrid",
			"domainStrategy": "IPIfNonMatch",
			"rules":          rules,
		},
	}
	if geo.Default {
		geo.ConfigureXray(doc, false)
	}
	return doc
}

// reconcileConfiguratorClientDelivery creates/updates the hidden Remnawave
// injectHosts targets and XRAY_JSON subscription template according to the
// Flow's selected configurator mode, cleans up any stale axo_<flow8>_* hidden
// hosts, and returns the template UUID to bind onto the public visible Host.
func reconcileConfiguratorClientDelivery(
	ctx context.Context,
	rw *remnawaveClient,
	db *sql.DB,
	flowID string,
	mode string,
	bundle bundleMeta,
	existingHosts []remnaHostSummary,
	topo injectTopology,
	clientTransport clientTransportSpec,
) (templateUUID string, hiddenCount int, err error) {
	// A partial set of injected hosts invalidates the client's selectors.
	// Reject it before changing hosts, templates or pinned overrides.
	if mode == ConfiguratorModeInjectHosts || mode == ConfiguratorModeInjectHostsRelays {
		if bundle.GeoDirect == nil || bundle.GeoDirect.Inline() {
			if e := geoassets.CheckClientSelectors(clientAIDomains(topo.AIDomains)); e != nil {
				return "", 0, e
			}
		}
		if len(topo.missingBindings) > 0 {
			return "", 0, fmt.Errorf("не найдены входы для выходов %s", strings.Join(topo.missingBindings, ", "))
		}
		if mode == ConfiguratorModeInjectHosts && len(topo.missingTransports) > 0 {
			return "", 0, fmt.Errorf("нет клиентского входа %s для выходов %s", clientTransport.Network, strings.Join(topo.missingTransports, ", "))
		}
		if len(topo.Relays) == 0 && (mode == ConfiguratorModeInjectHostsRelays || len(topo.PrimaryExits) == 0) {
			return "", 0, fmt.Errorf("в клиентском профиле нет основного маршрута")
		}
	}
	prefix := injectHostPrefix(flowID)
	existingByRemark := map[string]remnaHostSummary{}
	for _, h := range existingHosts {
		if h.IsHidden && strings.HasPrefix(h.Remark, prefix) {
			if _, found := existingByRemark[h.Remark]; found {
				return "", 0, fmt.Errorf("несколько скрытых хостов с именем %s", h.Remark)
			}
			existingByRemark[h.Remark] = h
		}
	}

	desiredRemarks := map[string]bool{}
	upsertHidden := func(remark string, p hostUpsertParams) error {
		if desiredRemarks[remark] {
			return fmt.Errorf("совпали имена скрытых хостов %s", remark)
		}
		p.Remark = remark
		p.IsHidden = true
		p.Hysteria = clientTransport.Network == "hysteria"
		if clientTransport.Fingerprint != "" {
			p.Fingerprint = clientTransport.Fingerprint
		}
		p.IncludeSquadID = bundle.InternalSquadID
		existingID := existingByRemark[remark].UUID
		if _, err := rw.writeHost(ctx, existingID, p); err != nil {
			return err
		}
		desiredRemarks[remark] = true
		hiddenCount++
		return nil
	}

	if mode == ConfiguratorModeInjectHosts || mode == ConfiguratorModeInjectHostsRelays {
		if mode == ConfiguratorModeInjectHosts {
			for _, ex := range topo.PrimaryExits {
				rem := prefix + "d_" + strings.ToLower(sanitizeProfileSuffix(ex.NodeName, ex.NodeID))
				fp := ex.Fingerprint
				if fp == "" {
					fp = "chrome"
				}
				if err := upsertHidden(rem, hostUpsertParams{
					Address:     ex.Address,
					Port:        ex.Port,
					SNI:         ex.SNI,
					Path:        ex.Path,
					Fingerprint: fp,
					ProfileUUID: ex.ProfileUUID,
					InboundUUID: ex.InboundUUID,
				}); err != nil {
					return "", 0, fmt.Errorf("hidden direct host %s: %w", rem, err)
				}
			}
			if len(topo.AIDomains) > 0 {
				for _, ex := range topo.AIExits {
					rem := prefix + "ai_d_" + strings.ToLower(sanitizeProfileSuffix(ex.NodeName, ex.NodeID))
					fp := ex.Fingerprint
					if fp == "" {
						fp = "chrome"
					}
					if err := upsertHidden(rem, hostUpsertParams{
						Address:     ex.Address,
						Port:        ex.Port,
						SNI:         ex.SNI,
						Path:        ex.Path,
						Fingerprint: fp,
						ProfileUUID: ex.ProfileUUID,
						InboundUUID: ex.InboundUUID,
					}); err != nil {
						return "", 0, fmt.Errorf("hidden ai direct host %s: %w", rem, err)
					}
				}
			}
		}

		relayFP := strings.TrimSpace(clientTransport.Fingerprint)
		if relayFP == "" {
			relayFP = "firefox"
		}
		for _, r := range topo.Relays {
			rSlug := strings.ToLower(sanitizeProfileSuffix(r.NodeName, r.NodeID))
			// Emit explicit per-exit RU-cascade hidden hosts (e.g. axo_<flow>_r_ru-5_ge-4)
			// with each exit's dedicated vlessRouteId so client injectHosts sees & pings
			// every EU cascade explicitly (both in inject_hosts reserve AND in inject_hosts_relays).
			emittedPrimaryRelay := false
			for _, ex := range topo.PrimaryExits {
				if ex.RelayVlessRoute <= 0 {
					continue
				}
				exSlug := strings.ToLower(sanitizeProfileSuffix(ex.NodeName, ex.NodeID))
				rem := prefix + "r_" + rSlug + "_" + exSlug
				if err := upsertHidden(rem, hostUpsertParams{
					Address:      r.Address,
					Port:         r.Port,
					SNI:          r.SNI,
					Path:         r.Path,
					WSHost:       r.WSHost,
					CDN:          r.CDN,
					XHTTPTLS:     r.XHTTPTLS,
					Fingerprint:  relayFP,
					ProfileUUID:  r.ProfileUUID,
					InboundUUID:  r.InboundUUID,
					VlessRouteID: ex.RelayVlessRoute,
				}); err != nil {
					return "", 0, fmt.Errorf("hidden relay cascade host %s: %w", rem, err)
				}
				emittedPrimaryRelay = true
			}
			if !emittedPrimaryRelay {
				rem := prefix + "r_" + rSlug
				if err := upsertHidden(rem, hostUpsertParams{
					Address:      r.Address,
					Port:         r.Port,
					SNI:          r.SNI,
					Path:         r.Path,
					WSHost:       r.WSHost,
					CDN:          r.CDN,
					XHTTPTLS:     r.XHTTPTLS,
					Fingerprint:  relayFP,
					ProfileUUID:  r.ProfileUUID,
					InboundUUID:  r.InboundUUID,
					VlessRouteID: r.VlessRouteID,
				}); err != nil {
					return "", 0, fmt.Errorf("hidden relay host %s: %w", rem, err)
				}
			}
			if len(topo.AIDomains) > 0 && len(topo.AIRelays) == 0 {
				emittedAIRelay := false
				for _, ex := range topo.AIExits {
					if ex.RelayVlessRoute <= 0 {
						continue
					}
					exSlug := strings.ToLower(sanitizeProfileSuffix(ex.NodeName, ex.NodeID))
					aiRem := prefix + "ai_r_" + rSlug + "_" + exSlug
					if err := upsertHidden(aiRem, hostUpsertParams{
						Address:      r.Address,
						Port:         r.Port,
						SNI:          r.SNI,
						Path:         r.Path,
						WSHost:       r.WSHost,
						CDN:          r.CDN,
						XHTTPTLS:     r.XHTTPTLS,
						Fingerprint:  relayFP,
						ProfileUUID:  r.ProfileUUID,
						InboundUUID:  r.InboundUUID,
						VlessRouteID: ex.RelayVlessRoute,
					}); err != nil {
						return "", 0, fmt.Errorf("hidden ai relay cascade host %s: %w", aiRem, err)
					}
					emittedAIRelay = true
				}
				if !emittedAIRelay {
					aiRem := prefix + "ai_r_" + rSlug
					if err := upsertHidden(aiRem, hostUpsertParams{
						Address:      r.Address,
						Port:         r.Port,
						SNI:          r.SNI,
						Path:         r.Path,
						WSHost:       r.WSHost,
						CDN:          r.CDN,
						XHTTPTLS:     r.XHTTPTLS,
						Fingerprint:  relayFP,
						ProfileUUID:  r.ProfileUUID,
						InboundUUID:  r.InboundUUID,
						VlessRouteID: r.VlessRouteID,
					}); err != nil {
						return "", 0, fmt.Errorf("hidden ai relay host %s: %w", aiRem, err)
					}
				}
			}
		}

		for _, r := range topo.AIRelays {
			rem := prefix + "ai_r_" + strings.ToLower(sanitizeProfileSuffix(r.NodeName, r.NodeID))
			if err := upsertHidden(rem, hostUpsertParams{Address: r.Address, Port: r.Port, SNI: r.SNI, Path: r.Path, WSHost: r.WSHost, CDN: r.CDN, XHTTPTLS: r.XHTTPTLS, Fingerprint: relayFP, ProfileUUID: r.ProfileUUID, InboundUUID: r.InboundUUID, VlessRouteID: r.VlessRouteID}); err != nil {
				return "", 0, fmt.Errorf("hidden filtered host %s: %w", rem, err)
			}
		}
		tplName := clientTemplateName(flowID, mode)
		tplDoc := buildInjectTemplate(flowID, mode, topo, bundle.BalancerSettings, bundle.GeoDirect)
		templateUUID, err = rw.upsertTemplate(ctx, tplName, tplDoc)
		if err != nil {
			return "", 0, fmt.Errorf("upsert injectHosts template %s: %w", tplName, err)
		}
	} else {
		// Server-side RU-5 burstObservatory mode: clean single-outbound client template.
		tplName := clientTemplateName(flowID, mode)
		tplDoc := buildServerTemplate(bundle.GeoDirect)
		templateUUID, err = rw.upsertTemplate(ctx, tplName, tplDoc)
		if err != nil {
			return "", 0, fmt.Errorf("upsert server-balancer template %s: %w", tplName, err)
		}
	}

	// Clean up stale hidden hosts belonging to this Flow (e.g., when switching modes or removing a node).
	for remark, h := range existingByRemark {
		if !desiredRemarks[remark] && h.UUID != "" {
			if rw.delivery != nil {
				rw.delivery.retire = append(rw.delivery.retire, h.UUID)
				continue
			}
			if err := rw.deleteHost(ctx, h.UUID); err != nil {
				return "", 0, fmt.Errorf("не удалось удалить устаревший скрытый хост %s: %w", remark, err)
			}
		}
	}

	// Keep pointjson's pinned override table in sync so its background watcher never
	// reverts the Host's xrayJsonTemplateUuid back to a stale template.
	if db != nil && templateUUID != "" {
		_, _ = db.ExecContext(ctx, `UPDATE axottle_fork_xray_points SET pinned=$1, last_error='', checked_at=now() WHERE flow=$2`, templateUUID, flowID)
	}

	return templateUUID, hiddenCount, nil
}
