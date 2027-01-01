package flowtools

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strings"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

// A shared listener keeps its existing transport, credentials and tag. Apply
// the two timeout fields to the selected live listener, not other Flows.
func mergeEntryWithPing(existing, fragment map[string]any, domain, tag string, port int, route string, disabled bool) (map[string]any, string, error) {
	merged, active, err := mergeSharedEntryConfig(existing, fragment, domain, tag, port, route)
	if err == nil {
		for _, item := range sliceAny(merged["inbounds"]) {
			inbound, _ := item.(map[string]any)
			if stringVal(inbound["tag"]) == active {
				flowconfig.ConfigureXHTTPPing(inbound, disabled)
				break
			}
		}
	}
	return merged, active, err
}

// mergeSharedEntryConfig builds or updates a RU-5-style combined entry profile
// on a physical entry node. Multiple Flows sharing the same port (e.g. 443)
// share ONE single clean 0.0.0.0:<port> inbound and are separated natively via
// Remnawave/Xray vlessRoute (zero loopback chaining, zero key rotation), with
// RU-5-style burstObservatory covering 100% of VLESS exit outbounds.
func mergeSharedEntryConfig(existingRaw map[string]any, fragment map[string]any, nodeDomain, newEntryTag string, newPort int, vlessRoute string) (map[string]any, string, error) {
	var requested map[string]any
	if ins := sliceAny(fragment["inbounds"]); len(ins) == 1 {
		requested = cloneMap(ins[0])
		if isHysteria(requested) {
			return mergeHysteria(existingRaw, fragment, requested, newEntryTag, newPort, vlessRoute)
		}
	}
	var merged map[string]any
	if existingRaw != nil {
		merged = cloneMap(existingRaw)
	}
	if merged == nil {
		merged = map[string]any{}
	}
	if merged["log"] == nil {
		merged["log"] = map[string]any{"loglevel": "warning", "dnsLog": false}
	}
	if merged["dns"] == nil {
		merged["dns"] = map[string]any{
			"servers":       []any{"1.1.1.1", "9.9.9.9"},
			"queryStrategy": "UseIP",
		}
	}

	newOutTags := map[string]bool{}
	newOutbounds, _ := fragment["outbounds"].([]any)
	for _, item := range newOutbounds {
		if m, ok := item.(map[string]any); ok {
			if t, _ := m["tag"].(string); t != "" {
				newOutTags[t] = true
			}
		}
	}
	fragRouting, _ := fragment["routing"].(map[string]any)
	fragBalancers, _ := fragRouting["balancers"].([]any)
	newBalTags := map[string]bool{}
	for _, item := range fragBalancers {
		if m, ok := item.(map[string]any); ok {
			if t, _ := m["tag"].(string); t != "" {
				newBalTags[t] = true
			}
		}
	}

	// 1. Inbounds:
	//    - Always preserve existing exit-*/transit-* inbounds untouched so a node
	//      playing BOTH exit (e.g. Auto pool) and entry (e.g. standalone country Flow)
	//      never loses its transit listeners or keys.
	//    - If newPort is already owned by an exit-*/transit-* inbound (e.g. ::2053),
	//      reuse an already-chained entry-* inbound on newPort or chain the new entry-*
	//      inbound cleanly behind the tail of newPort's REALITY chain (127.0.0.1:10000+port+k).
	//    - Otherwise (standard entry-only port like RU-5:443), reuse ONE clean 0.0.0.0:<newPort>
	//      entry inbound (preserving live privateKey/shortIds) and strip legacy loopback duplicates.
	oldInbounds, _ := merged["inbounds"].([]any)
	var oldInboundMaps []map[string]any
	for _, item := range oldInbounds {
		if m := cloneMap(item); m != nil {
			oldInboundMaps = append(oldInboundMaps, m)
		}
	}
	extPortByTag := resolveExternalPortByChain(oldInboundMaps)

	hasExitInbounds := false
	hasExitOnNewPort := false
	for _, m := range oldInboundMaps {
		t := stringVal(m["tag"])
		if isExitManagedInboundTag(t) {
			hasExitInbounds = true
			if extPortByTag[t] == newPort || intVal(m["port"]) == newPort {
				hasExitOnNewPort = true
			}
		}
	}

	if ss, ws := wsStream(requested); hasExitOnNewPort && !ws && ss["security"] == "tls" {
		return nil, "", errors.New("Для " + transportLabel(requested) + " нужен свободный порт. На выбранном порту уже работает транзитный вход.")
	}
	if hasExitOnNewPort && cdnInbound(requested) {
		return nil, "", errors.New("Порт CDN занят транзитным входом.")
	}
	var finalInbounds []map[string]any
	var sharedInbound map[string]any
	removedLoopbackTags := map[string]bool{}
	for _, m := range oldInboundMaps {
		t := stringVal(m["tag"])
		if udpInbound(m) {
			finalInbounds = append(finalInbounds, m)
			continue
		}
		if isExitManagedInboundTag(t) {
			finalInbounds = append(finalInbounds, m)
			continue
		}
		if hasExitOnNewPort {
			// On a port owned by an exit-* chain, reuse an existing entry-* inbound
			// chained on newPort (by chain external port or exact tag) without altering its port/listen.
			if sharedInbound == nil && (extPortByTag[t] == newPort || t == newEntryTag) {
				sharedInbound = m
			}
			finalInbounds = append(finalInbounds, m)
			continue
		}
		if intVal(m["port"]) == newPort {
			if isXHTTPTLS(requested) || isXHTTPTLS(m) {
				if sharedInbound != nil || normalizeListen(stringVal(m["listen"])) != "0.0.0.0" {
					return nil, "", fmt.Errorf("На TCP/%d уже настроен отдельный вход. Выберите другой порт.", newPort)
				}
			}
			if cdnInbound(requested) || cdnInbound(m) {
				if !cdnInbound(requested) || !cdnInbound(m) || sharedInbound != nil || !sameCDNSettings(requested, m) {
					return nil, "", errors.New("Локальный порт CDN занят или настройки XHTTP изменились.")
				}
				sharedInbound = m
				finalInbounds = append(finalInbounds, m)
				continue
			}
			if localWeb(requested) || localWeb(m) {
				if !localWeb(requested) || !localWeb(m) || sharedInbound != nil {
					return nil, "", errors.New("Локальный порт WebSocket занят другим входом.")
				}
				sharedInbound = m
				finalInbounds = append(finalInbounds, m)
				continue
			}
			l := normalizeListen(stringVal(m["listen"]))
			ip, parseErr := netip.ParseAddr(l)
			isLoop := parseErr == nil && ip.IsLoopback()
			if sharedInbound == nil && !isLoop {
				sharedInbound = m
				// Restore clean 0.0.0.0 wildcard and non-loopback target if previously chained.
				m["listen"] = "0.0.0.0"
				if _, tgtLoop := parseLoopbackAddrPort(realityTargetOf(m)); tgtLoop && nodeDomain != "" && realityTargetOf(m) != localSiteTarget {
					if newPort == 443 {
						setRealityTarget(m, nodeDomain+":8443")
					} else {
						setRealityTarget(m, nodeDomain+":443")
					}
				}
				finalInbounds = append(finalInbounds, m)
			} else {
				removedLoopbackTags[t] = true
			}
			continue
		}
		finalInbounds = append(finalInbounds, m)
	}

	activeTag := newEntryTag
	if sharedInbound != nil {
		if !compatibleTCP(requested, sharedInbound) {
			return nil, "", fmt.Errorf("На TCP/%d уже работает %s. В блоке выбран %s. Для общего входа выберите %s или укажите свободный порт.", newPort, transportLabel(sharedInbound), transportLabel(requested), transportLabel(sharedInbound))
		}
		if err := checkSharedTransport(requested, sharedInbound); err != nil {
			return nil, "", err
		}
		if err := checkSharedWS(requested, sharedInbound); err != nil {
			return nil, "", err
		}
		if err := checkSharedXHTTPTLS(requested, sharedInbound, nodeDomain); err != nil {
			return nil, "", err
		}
		// guardBinding verifies profile ownership. Only replace the exact prior
		// generated TLS policy or its current equivalent, on the merged copy.
		ss, ws := wsStream(requested)
		if !ws && ss["security"] == "tls" && ss["tlsSettings"] != nil {
			sharedInbound["streamSettings"].(map[string]any)["tlsSettings"] = cloneMap(requested["streamSettings"].(map[string]any)["tlsSettings"])
		}
		activeTag = stringVal(sharedInbound["tag"])
	} else {
		for _, item := range sliceAny(fragment["inbounds"]) {
			if m := cloneMap(item); m != nil {
				if hasExitOnNewPort {
					if _, ws := wsStream(m); ws {
						return nil, "", errors.New("Для WebSocket нужен свободный порт. На выбранном порту уже работает транзитный вход.")
					}
					chainEntryInboundOntoPort(&finalInbounds, m, newPort, nodeDomain)
				} else {
					if !localWeb(m) && !cdnInbound(m) {
						m["listen"] = "0.0.0.0"
					}
					if newPort == 443 && nodeDomain != "" {
						fixSelfLoopTarget(m, nodeDomain)
					}
					finalInbounds = append(finalInbounds, m)
				}
				activeTag = stringVal(m["tag"])
				break
			}
		}
	}
	inAny := make([]any, 0, len(finalInbounds))
	for _, m := range finalInbounds {
		inAny = append(inAny, m)
	}
	merged["inbounds"] = inAny

	// 2. Outbounds: keep existing (preserving warp-* when this node also hosts exit-*
	//    inbounds, replacing our own entry outbounds), and guarantee DIRECT + BLOCK exist.
	oldOutbounds, _ := merged["outbounds"].([]any)
	seenOut := map[string]bool{}
	var finalOutbounds []any
	addOut := func(m map[string]any) {
		if m == nil {
			return
		}
		t := stringVal(m["tag"])
		if t == "" || seenOut[t] {
			return
		}
		if !hasExitInbounds && strings.HasPrefix(t, "warp-") {
			return
		}
		seenOut[t] = true
		finalOutbounds = append(finalOutbounds, m)
	}
	for _, item := range oldOutbounds {
		m := cloneMap(item)
		if m == nil {
			continue
		}
		t := stringVal(m["tag"])
		if newOutTags[t] && t != "DIRECT" && t != "BLOCK" && t != "AXOTTLE_FAIL_CLOSED" {
			continue
		}
		addOut(m)
	}
	for _, item := range newOutbounds {
		addOut(cloneMap(item))
	}
	if !seenOut["DIRECT"] {
		addOut(map[string]any{"tag": "DIRECT", "protocol": "freedom"})
	}
	if !seenOut["BLOCK"] {
		addOut(map[string]any{"tag": "BLOCK", "protocol": "blackhole"})
	}
	merged["outbounds"] = finalOutbounds

	// 3. Routing rules:
	//    - If exit-* WARP _dispatch rules exist on this node, preserve them first.
	//    - Standard RU-5 safety blocks (private, bittorrent, SMTP) near top.
	//    - Existing exit-* rules and other Flows' rules preserved intact.
	//    - Each Flow's entry rules matched by inboundTag=[activeTag] + vlessRoute=<routeID>.
	//    - One optional legacy fallback rule at bottom (no vlessRoute) for the primary
	//      Flow owning activeTag so un-refreshed / direct clients keep working seamlessly.
	routing, _ := merged["routing"].(map[string]any)
	if routing == nil {
		routing = map[string]any{"domainStrategy": "IPIfNonMatch"}
		merged["routing"] = routing
	}
	if stringVal(routing["domainStrategy"]) == "" {
		routing["domainStrategy"] = "IPIfNonMatch"
	}

	ownRouteSet := map[string]bool{}
	if vlessRoute != "" {
		ownRouteSet[vlessRoute] = true
	}
	for _, r := range sliceAny(fragRouting["rules"]) {
		if rm, ok := r.(map[string]any); ok {
			if vr := stringVal(rm["vlessRoute"]); vr != "" {
				ownRouteSet[vr] = true
			}
		}
	}

	oldRules, _ := routing["rules"].([]any)
	var keptWarpDispatchRules []map[string]any
	var keptOtherRules []map[string]any
	var legacyFallback map[string]any
	for _, r := range oldRules {
		rm := cloneMap(r)
		if rm == nil {
			return nil, "", errors.New("В профиле входа найдено неизвестное правило маршрутизации.")
		}
		inTags := sliceStrings(rm["inboundTag"])
		// Managed entry rules never have ruleTag. In particular a manually
		// named block may share the same listener, route and target.
		named := rm["ruleTag"] != nil
		if !named && len(inTags) > 0 && strings.HasPrefix(inTags[0], "warp-") {
			if hasExitInbounds {
				keptWarpDispatchRules = append(keptWarpDispatchRules, rm)
			}
			continue
		}
		if isSafetyBlockRule(rm) {
			continue
		}
		// Never touch or drop exit-*/transit-* inbound routing rules.
		isExitRule := false
		for _, t := range inTags {
			if isExitManagedInboundTag(t) {
				isExitRule = true
				break
			}
		}
		if isExitRule {
			keptOtherRules = append(keptOtherRules, rm)
			continue
		}
		// A distinct explicit route can share the same listener, balancer
		// and exit as this Flow. A shared tag does not transfer ownership.
		scoped := rm["vlessRoute"] != nil && rm["vlessRoute"] != ""
		ownedListener := len(inTags) == 1 && (inTags[0] == newEntryTag || inTags[0] == activeTag || removedLoopbackTags[inTags[0]])
		if scoped {
			route := stringVal(rm["vlessRoute"])
			if route == "" {
				return nil, "", errors.New("Не удалось определить владельца правила vlessRoute. Проверьте профиль входа.")
			}
			if ownedListener && ownRouteSet[route] && entryRuleShape(rm, true) {
				continue
			}
		} else if ownedListener && inTags[0] == newEntryTag && entryRuleShape(rm, vlessRoute == "") {
			// A routed Flow emits only an unconditional legacy fallback
			// without vlessRoute. Keep custom filters and multi-entry rules.
			continue
		}
		// Rewrite any removed loopback tag to activeTag.
		for i, t := range inTags {
			if removedLoopbackTags[t] {
				inTags[i] = activeTag
			}
		}
		if len(inTags) > 0 {
			anyTags := make([]any, len(inTags))
			for i, t := range inTags {
				anyTags[i] = t
			}
			rm["inboundTag"] = anyTags
		}
		if !named && !scoped && len(inTags) == 1 && inTags[0] == activeTag && entryCatchAll(rm) {
			legacyFallback = rm
			continue
		}
		keptOtherRules = append(keptOtherRules, rm)
	}

	var newFlowRules []map[string]any
	var ownDefaultBalancer string
	var ownDefaultOutbound string
	for _, r := range sliceAny(fragRouting["rules"]) {
		rm := cloneMap(r)
		if rm == nil {
			continue
		}
		rm["inboundTag"] = []any{activeTag}
		if doms := sliceStrings(rm["domain"]); len(doms) > 0 && hasGoogleOrGeminiDomain(doms) {
			rm["domain"] = serverGoogleGeminiDomains(doms)
		}
		if stringVal(rm["vlessRoute"]) == "" && vlessRoute != "" {
			rm["vlessRoute"] = vlessRoute
		}
		newFlowRules = append(newFlowRules, rm)
		if stringVal(rm["vlessRoute"]) == vlessRoute && entryCatchAll(rm) {
			if bt := stringVal(rm["balancerTag"]); bt != "" {
				ownDefaultBalancer = bt
			} else if ot := stringVal(rm["outboundTag"]); ot != "" {
				ownDefaultOutbound = ot
			}
		}
	}
	if activeTag == newEntryTag {
		if ownDefaultBalancer != "" {
			legacyFallback = map[string]any{
				"type":        "field",
				"inboundTag":  []any{activeTag},
				"network":     "tcp,udp",
				"balancerTag": ownDefaultBalancer,
			}
		} else if ownDefaultOutbound != "" {
			legacyFallback = map[string]any{
				"type":        "field",
				"inboundTag":  []any{activeTag},
				"network":     "tcp,udp",
				"outboundTag": ownDefaultOutbound,
			}
		}
	}

	finalRules := make([]any, 0, len(keptWarpDispatchRules)+4+len(keptOtherRules)+len(newFlowRules)+1)
	for _, r := range keptWarpDispatchRules {
		finalRules = append(finalRules, r)
	}
	for _, sr := range ru5SafetyBlockRules() {
		finalRules = append(finalRules, sr)
	}
	for _, r := range keptOtherRules {
		finalRules = append(finalRules, r)
	}
	for _, r := range newFlowRules {
		finalRules = append(finalRules, r)
	}
	if legacyFallback != nil {
		finalRules = append(finalRules, legacyFallback)
	}
	routing["rules"] = finalRules

	// 4. Balancers: replace ours cleanly, keep other Flows' balancers intact.
	oldBalancers, _ := routing["balancers"].([]any)
	var finalBalancers []any
	for _, b := range oldBalancers {
		bm := cloneMap(b)
		if bm == nil {
			continue
		}
		if newBalTags[stringVal(bm["tag"])] {
			continue
		}
		finalBalancers = append(finalBalancers, bm)
	}
	for _, b := range fragBalancers {
		if bm := cloneMap(b); bm != nil {
			finalBalancers = append(finalBalancers, bm)
		}
	}
	if len(finalBalancers) > 0 {
		routing["balancers"] = finalBalancers
	}

	// 5. RU-5-style burstObservatory: ALWAYS monitor 100% of VLESS exit outbounds
	//    so no leastPing / leastLoad balancer can ever be blind, and honor the
	//    Flow's configured pingConfig (sampling, interval, timeout, httpMethod,
	//    destination, connectivity) instead of hardcoding values.
	selSet := map[string]bool{}
	var allVlessTags []any
	for _, item := range finalOutbounds {
		if m, ok := item.(map[string]any); ok {
			if stringVal(m["protocol"]) == "vless" {
				t := stringVal(m["tag"])
				if t != "" && !selSet[t] {
					selSet[t] = true
					allVlessTags = append(allVlessTags, t)
				}
			}
		}
	}
	if len(allVlessTags) > 0 {
		var existingPing map[string]any
		if exObs, ok := merged["burstObservatory"].(map[string]any); ok {
			if pc, ok := exObs["pingConfig"].(map[string]any); ok {
				existingPing = cloneMap(pc)
			}
		}
		var fragPing map[string]any
		if fObs, ok := fragment["burstObservatory"].(map[string]any); ok {
			if pc, ok := fObs["pingConfig"].(map[string]any); ok {
				fragPing = cloneMap(pc)
			}
		}
		explicitFrag, _ := fragment["_explicitPingConfig"].(bool)
		pingCfg := map[string]any{
			"destination": "https://connectivitycheck.gstatic.com/generate_204",
			"interval":    "30s",
			"timeout":     "5s",
			"sampling":    3,
			"httpMethod":  "GET",
		}
		if explicitFrag && len(fragPing) > 0 {
			for k, v := range fragPing {
				pingCfg[k] = v
			}
		} else if len(existingPing) > 0 {
			// Preserve an existing custom pingConfig on shared entry nodes when another Flow
			// with default {} balancer_settings_json is applied.
			for k, v := range existingPing {
				pingCfg[k] = v
			}
		} else if len(fragPing) > 0 {
			for k, v := range fragPing {
				pingCfg[k] = v
			}
		}
		merged["burstObservatory"] = map[string]any{
			"pingConfig":      pingCfg,
			"subjectSelector": allVlessTags,
		}
	}

	return merged, activeTag, nil
}

// A one-member group has no load to distribute. Keep the listener usable
// across transient RTT spikes even before the first measurement.
func poolStrategy(strategy map[string]any, members int) map[string]any {
	kind := stringVal(strategy["type"])
	if kind == "leastPing" || (members == 1 && kind == "leastLoad") {
		return map[string]any{"type": "leastPing"}
	}
	return cloneMap(strategy)
}

func applyBundleBalancerStrategy(balancers []any, cfg bundleBalancerSettings) []any {
	out := make([]any, 0, len(balancers))
	for _, b := range balancers {
		bm := cloneMap(b)
		if bm == nil {
			continue
		}
		sels := sliceStrings(bm["selector"])
		strategy, _ := bm["strategy"].(map[string]any)
		if stringVal(cfg.Strategy["type"]) != "" {
			strategy = cfg.Strategy
		}
		bm["strategy"] = poolStrategy(strategy, len(sels))
		if len(sels) == 1 && (stringVal(bm["fallbackTag"]) == "" || stringVal(bm["fallbackTag"]) == "AXOTTLE_FAIL_CLOSED") {
			bm["fallbackTag"] = sels[0]
		}
		out = append(out, bm)
	}
	return out
}

func resolveBundlePingConfig(entryProfile *compiledProfile, cfg bundleBalancerSettings) (map[string]any, bool) {
	out := map[string]any{}
	if entryProfile != nil {
		if obs, ok := entryProfile.Body["burstObservatory"].(map[string]any); ok {
			if pc, ok := obs["pingConfig"].(map[string]any); ok {
				for k, v := range pc {
					if s, isStr := v.(string); isStr && strings.TrimSpace(s) == "" {
						continue
					}
					out[k] = v
				}
			}
		}
	}
	explicit := false
	if len(cfg.PingConfig) > 0 {
		for k, v := range cfg.PingConfig {
			if s, isStr := v.(string); isStr && strings.TrimSpace(s) == "" {
				continue
			}
			out[k] = v
			explicit = true
		}
	}
	return out, explicit
}

func ru5SafetyBlockRules() []map[string]any {
	return []map[string]any{
		{"type": "field", "ip": []any{"geoip:private"}, "outboundTag": "BLOCK"},
		{"type": "field", "domain": []any{"geosite:private"}, "outboundTag": "BLOCK"},
		{"type": "field", "protocol": []any{"bittorrent"}, "outboundTag": "BLOCK"},
		{"type": "field", "port": "25,465,587,2525", "network": "tcp", "outboundTag": "BLOCK"},
	}
}

func isSafetyBlockRule(r map[string]any) bool {
	if stringVal(r["outboundTag"]) != "BLOCK" {
		return false
	}
	// Regenerate only a complete standard rule. Matching a single private
	// network, SMTP port list or protocol does not prove ownership.
	return slices.ContainsFunc(ru5SafetyBlockRules(), func(standard map[string]any) bool {
		return reflect.DeepEqual(r, standard)
	})
}

func entryCatchAll(r map[string]any) bool {
	return entryRuleShape(r, false)
}

// Only replace shapes emitted by applyEdgeConditions and the managed
// fallback. Unknown fields (e.g. user, source or ruleTag) are operator-owned.
func entryRuleShape(r map[string]any, conditions bool) bool {
	if (!conditions || r["network"] != nil) && r["network"] != "tcp,udp" || (r["type"] != nil && r["type"] != "field") {
		return false
	}
	for k := range r {
		switch k {
		case "type", "inboundTag", "network", "vlessRoute", "outboundTag", "balancerTag":
		case "domain", "ip", "protocol", "port":
			if !conditions {
				return false
			}
		default:
			return false
		}
	}
	return (stringVal(r["outboundTag"]) != "") != (stringVal(r["balancerTag"]) != "")
}

func realityTargetOf(in map[string]any) string {
	ss, _ := in["streamSettings"].(map[string]any)
	rs, _ := ss["realitySettings"].(map[string]any)
	if t, _ := rs["target"].(string); t != "" {
		return t
	}
	d, _ := rs["dest"].(string)
	return d
}

func setRealityTarget(in map[string]any, target string) {
	ss, _ := in["streamSettings"].(map[string]any)
	if ss == nil {
		ss = map[string]any{}
		in["streamSettings"] = ss
	}
	rs, _ := ss["realitySettings"].(map[string]any)
	if rs == nil {
		rs = map[string]any{}
		ss["realitySettings"] = rs
	}
	rs["target"] = target
	delete(rs, "dest")
}

func fixSelfLoopTarget(in map[string]any, domain string) {
	tgt := realityTargetOf(in)
	if domain != "" && strings.EqualFold(tgt, domain+":443") {
		setRealityTarget(in, domain+":8443")
	}
}

func ensureEntryInboundCredentials(in map[string]any, prev *[2]string) {
	if isHysteria(in) {
		return
	}
	if settings, ok := in["settings"].(map[string]any); ok {
		settings["clients"] = []any{}
		if settings["decryption"] == nil {
			settings["decryption"] = "none"
		}
	}
	ss, _ := in["streamSettings"].(map[string]any)
	if ss == nil {
		return
	}
	rs, _ := ss["realitySettings"].(map[string]any)
	if rs == nil {
		return
	}
	priv, _ := rs["privateKey"].(string)
	rawShortIDs := sliceStrings(rs["shortIds"])
	var shortIDs []string
	for _, sid := range rawShortIDs {
		if sid != "" && !strings.HasPrefix(sid, "<") {
			shortIDs = append(shortIDs, sid)
		}
	}
	if prev != nil && prev[0] != "" && (priv == "" || strings.HasPrefix(priv, "<")) {
		priv = prev[0]
	}
	if prev != nil && prev[1] != "" && len(shortIDs) == 0 {
		shortIDs = []string{prev[1]}
	}
	if priv == "" || strings.HasPrefix(priv, "<") || len(shortIDs) == 0 {
		genPriv, genSID, err := generateRealityCredentials()
		if err == nil {
			if priv == "" || strings.HasPrefix(priv, "<") {
				priv = genPriv
			}
			if len(shortIDs) == 0 {
				shortIDs = []string{genSID}
			}
		}
	}
	rs["privateKey"] = priv
	if pw, _ := rs["password"].(string); strings.HasPrefix(pw, "<") {
		delete(rs, "password")
	}
	sidsAny := make([]any, len(shortIDs))
	for i, s := range shortIDs {
		sidsAny[i] = s
	}
	rs["shortIds"] = sidsAny
}

func validateNoPlaceholders(v any) error {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if err := validateNoPlaceholders(val); err != nil {
				return fmt.Errorf("%s.%w", k, err)
			}
		}
	case []any:
		for i, val := range x {
			if err := validateNoPlaceholders(val); err != nil {
				return fmt.Errorf("[%d].%w", i, err)
			}
		}
	case string:
		s := strings.TrimSpace(x)
		if (strings.HasPrefix(s, "<secret:") || s == "<auto>") && strings.HasSuffix(s, ">") {
			return fmt.Errorf("placeholder %q", s)
		}
	}
	return nil
}

func pickEntryInbound(entryProfile *compiledProfile, nodeID string) (map[string]any, string, error) {
	rawInbounds, _ := entryProfile.Body["inbounds"].([]any)
	for _, item := range rawInbounds {
		m := cloneMap(item)
		if m == nil {
			continue
		}
		tag, _ := m["tag"].(string)
		if slices.Contains(entryProfile.InboundNodeIDs[tag], nodeID) {
			return m, entryProfile.InboundBlockIDs[tag], nil
		}
	}
	return nil, "", fmt.Errorf("не найден entry inbound для ноды %s", nodeID)
}

func filterRulesForInbound(rules []any, inboundTag string) []any {
	var out []any
	for _, r := range rules {
		rm := cloneMap(r)
		if rm == nil {
			continue
		}
		tags := sliceStrings(rm["inboundTag"])
		if len(tags) > 0 && slices.Contains(tags, inboundTag) {
			rm["inboundTag"] = []any{inboundTag}
			out = append(out, rm)
		}
	}
	return out
}

// Ignore settings left by a previous transport in a saved profile.
func entrySettingsKeys(network string) []string {
	switch network {
	case "xhttp", "splithttp":
		return []string{"xhttpSettings", "splithttpSettings"}
	case "grpc", "ws", "httpupgrade":
		return []string{network + "Settings"}
	}
	return nil
}

func entryPath(in map[string]any) string {
	ss, _ := in["streamSettings"].(map[string]any)
	network := transportName(ss, "network")
	switch network {
	case "ws", "httpupgrade", "xhttp", "splithttp":
		for _, key := range entrySettingsKeys(network) {
			opts, _ := ss[key].(map[string]any)
			if path := stringVal(opts["path"]); path != "" {
				return path
			}
		}
		return "/"
	default:
		return ""
	}
}

func shortIDPrefix(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func cloneMap(v any) map[string]any {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out map[string]any
	if json.Unmarshal(b, &out) != nil {
		return nil
	}
	return out
}

func intVal(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return 0
}

func stringVal(v any) string {
	s, _ := v.(string)
	return s
}

func sliceAny(v any) []any {
	s, _ := v.([]any)
	return s
}

func sliceStrings(v any) []string {
	if typed, ok := v.([]string); ok {
		return append([]string(nil), typed...)
	}
	raw, _ := v.([]any)
	out := make([]string, 0, len(raw))
	for _, x := range raw {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
