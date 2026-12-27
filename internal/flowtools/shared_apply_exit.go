package flowtools

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2-sdk/tcprelay"
)

func loadAllActiveTransitInbounds(ctx context.Context, db *sql.DB, project string) (map[string][]activeTransitInbound, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT c.node_id, c.body_fragment_json::text
		FROM node_config_contributions c
		JOIN connection_bundles b ON b.id = c.bundle_id
		WHERE c.status='active' AND c.profile_role='transit' AND b.project_id=$1
		ORDER BY c.updated_at DESC, c.id`,
		project,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]activeTransitInbound)
	seen := map[string]bool{}
	for rows.Next() {
		var nodeID, raw string
		if err := rows.Scan(&nodeID, &raw); err != nil {
			return nil, err
		}
		var frag struct {
			Routing struct {
				Rules []map[string]any `json:"rules"`
			} `json:"routing"`
			Inbounds []struct {
				Tag, Listen string
				Port        int
				Settings    struct {
					Flow *string `json:"flow"`
				} `json:"settings"`
				Stream struct {
					Network string `json:"network"`
					Reality struct {
						PrivateKey string   `json:"privateKey"`
						ShortIDs   []string `json:"shortIds"`
						Names      []string `json:"serverNames"`
					} `json:"realitySettings"`
				} `json:"streamSettings"`
			} `json:"inbounds"`
		}
		if err := json.Unmarshal([]byte(raw), &frag); err != nil {
			return nil, err
		}
		for _, in := range frag.Inbounds {
			// A transit contribution stores the full merged node profile. Mirror
			// buildPerExitNodeConfig: preserved entry listeners belong to other
			// roles and must not shadow exits or trigger service-user lookups.
			if !isExitManagedInboundTag(in.Tag) {
				continue
			}
			sid := ""
			if len(in.Stream.Reality.ShortIDs) > 0 {
				sid = in.Stream.Reality.ShortIDs[0]
			}
			port := externalPortOfExitInbound(map[string]any{"listen": in.Listen, "port": in.Port, "tag": in.Tag})
			warp := inboundUsesWarp(in.Tag, frag.Routing.Rules)
			key := fmt.Sprintf("%s|%d|%s|%s|%v", nodeID, port, sid, in.Tag, warp)
			if seen[key] {
				continue
			}
			seen[key] = true
			item := activeTransitInbound{
				NodeID:          nodeID,
				Tag:             in.Tag,
				ClientTransport: strings.Contains(in.Tag, "-client-"),
				Listen:          in.Listen,
				Port:            port,
				IsWarp:          warp,
				PrivateKey:      in.Stream.Reality.PrivateKey,
				ShortID:         sid,
			}
			if len(in.Stream.Reality.Names) > 0 {
				item.ServerName = in.Stream.Reality.Names[0]
			}
			item.Network = normalizeCompileNetwork(in.Stream.Network)
			item.ClientFlow = transitVlessFlow(item.Network, in.Settings.Flow)
			if item.PrivateKey != "" && !strings.HasPrefix(item.PrivateKey, "<") {
				if pub, err := deriveX25519PublicKey(item.PrivateKey); err == nil {
					item.PublicKey = pub
				}
			}
			out[nodeID] = append(out[nodeID], item)
		}
	}
	return out, rows.Err()
}

func ensureExitNodeProfiles(ctx context.Context, rw *remnawaveClient, transitProfile *compiledProfile, nodes map[string]nodeMeta, existingActive map[string][]activeTransitInbound, transitClientUUID string, extraSquadUUIDs []string, directClientAccess bool, clientTransport clientTransportSpec) (map[string][]activeTransitInbound, []pushedExitRow, error) {
	liveByNode := map[string][]activeTransitInbound{}
	var rows []pushedExitRow
	var transitExitInboundUUIDs []string
	var clientExitInboundUUIDs []string

	for _, nodeID := range transitProfile.NodeIDs {
		nm, ok := nodes[nodeID]
		if !ok || nm.RemnawaveNodeID == "" {
			return nil, nil, fmt.Errorf("транзитная нода %s не привязана к Remnawave", nodeID)
		}
		profileName := "axottle-exit-" + sanitizeProfileSuffix(nm.Name, nodeID)
		guard := rw.bindings[nodeID]
		existingCfg := pendingExitConfig(guard, nm)
		if guard.live.UUID != "" {
			profileName = guard.live.Name
		}
		exitCfg, activeList, inTags, outTags, err := buildPerExitNodeConfig(nodeID, nm, transitProfile, existingCfg, existingActive[nodeID], transitClientUUID, directClientAccess, clientTransport)
		if err != nil {
			return nil, nil, fmt.Errorf("build exit config for %s: %w", nm.Name, err)
		}
		if err := validateNoPlaceholders(exitCfg); err != nil {
			return nil, nil, fmt.Errorf("конфиг выхода %s содержит плейсхолдер: %w", nm.Name, err)
		}

		profResp, err := rw.saveBoundProfile(ctx, guard, profileName, exitCfg)
		if err != nil {
			return nil, nil, fmt.Errorf("remnawave save exit profile %s: %w", profileName, err)
		}
		for i := range activeList {
			activeList[i].ProfileUUID = profResp.UUID
			inUUID := findInboundUUID(profResp.Inbounds, activeList[i].Tag)
			activeList[i].InboundUUID = inUUID
			if inUUID == "" {
				continue
			}
			if activeList[i].ClientTransport {
				if !slices.Contains(clientExitInboundUUIDs, inUUID) {
					clientExitInboundUUIDs = append(clientExitInboundUUIDs, inUUID)
				}
			} else {
				if !slices.Contains(transitExitInboundUUIDs, inUUID) {
					transitExitInboundUUIDs = append(transitExitInboundUUIDs, inUUID)
				}
			}
		}

		liveByNode[nodeID] = activeList
		fragBytes, _ := json.Marshal(exitCfg)
		rows = append(rows, pushedExitRow{
			NodeID:       nodeID,
			RemnaNodeID:  nm.RemnawaveNodeID,
			ProfileUUID:  profResp.UUID,
			ProfileName:  profileName,
			FragmentJSON: fragBytes,
			InboundTags:  inTags,
			OutboundTags: outTags,
		})
	}
	// Client access is separate from the service squad, which is bound
	// after matching the entry outbounds to their actual exit roles.
	userAttachIDs := clientExitInboundUUIDs
	if len(userAttachIDs) == 0 {
		userAttachIDs = transitExitInboundUUIDs
	}
	for _, sq := range extraSquadUUIDs {
		if sq != "" && len(userAttachIDs) > 0 {
			if err := rw.addInboundsToSquad(ctx, sq, userAttachIDs); err != nil {
				return nil, nil, fmt.Errorf("remnawave attach exit inbounds to squad %s: %w", sq, err)
			}
		}
	}
	return liveByNode, rows, nil
}

func externalPortOfExitInbound(in map[string]any) int {
	p := intVal(in["port"])
	l := normalizeListen(stringVal(in["listen"]))
	// Recognize internal chained loopback port (10000 + externalPort) on multi-role exit nodes.
	if ip, err := netip.ParseAddr(l); err == nil && ip.IsLoopback() && p > 10000 && p < 30000 {
		tag := stringVal(in["tag"])
		for _, part := range strings.Split(tag, "-") {
			var parsed int
			if _, sErr := fmt.Sscanf(part, "%d", &parsed); sErr == nil && parsed > 0 && parsed < 10000 && p >= 10000+parsed && p < 10000+parsed+10 {
				return parsed
			}
		}
		return p - 10000
	}
	return p
}

// Classify whether an inbound tag routes to a WARP outbound in a rule list.
func inboundUsesWarp(tag string, rules []map[string]any) bool {
	for _, r := range rules {
		if slices.Contains(sliceStrings(r["inboundTag"]), tag) {
			if strings.HasPrefix(stringVal(r["outboundTag"]), "warp-") {
				return true
			}
		}
	}
	return false
}

// The first local hop follows the public listener at index zero.
func exitChainPort(external, hop int) int {
	return 10000 + external + hop - 1
}

// Keep the listener's HTTP/2 limits local to this node even when its client
// transport (path, mode, etc.) is refreshed from the entry profile.
func updateExitTransport(ss map[string]any, spec clientTransportSpec) {
	if spec.SettingsKey == "" || len(spec.SettingsValue) == 0 {
		return
	}
	next := cloneMap(spec.SettingsValue)
	if spec.SettingsKey == "xhttpSettings" || spec.SettingsKey == "splithttpSettings" {
		advanced := func(x map[string]any) map[string]any {
			if extra, ok := x["extra"].(map[string]any); ok {
				return extra
			}
			return x
		}
		old, _ := ss[spec.SettingsKey].(map[string]any)
		if h2 := advanced(old)["h2Params"]; h2 != nil {
			advanced(next)["h2Params"] = h2
		}
	}
	ss[spec.SettingsKey] = next
}

// buildPerExitNodeConfig constructs a clean standalone Xray config for one exit
// node (axottle-exit-<NAME>), merging with any existing live config on that
// exit profile, preserving existing REALITY credentials, ensuring every port has
// a real external listener (dual-stack "::" when directClientAccess is enabled),
// and keeping only routing rules and outbounds actually used by this node's inbounds.
func buildPerExitNodeConfig(nodeID string, nm nodeMeta, transitProfile *compiledProfile, existingCfg map[string]any, liveList []activeTransitInbound, transitClientUUID string, directClientAccess bool, clientTransport clientTransportSpec) (cfg map[string]any, activeOut []activeTransitInbound, inboundTags []string, outboundTags []string, err error) {
	// Start from existing inbounds/rules/outbounds if this profile already exists.
	// Partition out any co-located entry-* inbounds & rules so applying a transit
	// Flow (e.g. Auto pool) onto a multi-role node (like PO-1 also serving a direct
	// Poland Flow) NEVER corrupts or strips the entry-* Flow's inbounds, balancers,
	// DNS, or burstObservatory!
	var allExistingInbounds []map[string]any
	var finalInbounds []map[string]any
	var preservedEntryInbounds []map[string]any
	preservedEntryTagSet := map[string]bool{}
	existingByPortShort := map[string]map[string]any{}
	existingByPortWarp := map[string]map[string]any{}

	var existingRules []map[string]any
	var preservedEntryRules []map[string]any
	var preservedBalancers []any
	var preservedDNS map[string]any
	var preservedBurstObs map[string]any
	var existingOutbounds []map[string]any
	if existingCfg != nil {
		for _, item := range sliceAny(existingCfg["inbounds"]) {
			if m := cloneMap(item); m != nil {
				allExistingInbounds = append(allExistingInbounds, m)
				t := stringVal(m["tag"])
				if t != "" && !isExitManagedInboundTag(t) {
					preservedEntryInbounds = append(preservedEntryInbounds, m)
					preservedEntryTagSet[t] = true
				} else {
					finalInbounds = append(finalInbounds, m)
				}
			}
		}
		if r, ok := existingCfg["routing"].(map[string]any); ok {
			for _, item := range sliceAny(r["rules"]) {
				rm := cloneMap(item)
				if rm == nil {
					continue
				}
				inTags := sliceStrings(rm["inboundTag"])
				isEntryRule := isSafetyBlockRule(rm) || stringVal(rm["vlessRoute"]) != "" || stringVal(rm["balancerTag"]) != ""
				if !isEntryRule {
					for _, t := range inTags {
						if preservedEntryTagSet[t] {
							isEntryRule = true
							break
						}
					}
				}
				if isEntryRule {
					preservedEntryRules = append(preservedEntryRules, rm)
				} else {
					existingRules = append(existingRules, rm)
				}
			}
			for _, b := range sliceAny(r["balancers"]) {
				if bm := cloneMap(b); bm != nil {
					preservedBalancers = append(preservedBalancers, bm)
				}
			}
		}
		if d, ok := existingCfg["dns"].(map[string]any); ok && len(d) > 0 {
			preservedDNS = cloneMap(d)
		}
		if bo, ok := existingCfg["burstObservatory"].(map[string]any); ok && len(bo) > 0 {
			preservedBurstObs = cloneMap(bo)
		}
		for _, item := range sliceAny(existingCfg["outbounds"]) {
			if om := cloneMap(item); om != nil {
				existingOutbounds = append(existingOutbounds, om)
			}
		}
	}
	origExtPortByTag := resolveExternalPortByChain(allExistingInbounds)

	for _, ex := range finalInbounds {
		if strings.Contains(stringVal(ex["tag"]), "-client-") {
			continue
		}
		port := externalPortOfExitInbound(ex)
		sids := inboundShortIDs(ex)
		if len(sids) > 0 {
			existingByPortShort[fmt.Sprintf("%d|%s", port, sids[0])] = ex
		}
		if strings.Contains(stringVal(ex["tag"]), "-policy-") {
			continue
		}
		roleKey := fmt.Sprintf("%d|%v", port, inboundUsesWarp(stringVal(ex["tag"]), existingRules))
		existingByPortWarp[roleKey] = ex
	}

	// Parse compiled transit rules & outbounds for this plan.
	var planRules []map[string]any
	if r, ok := transitProfile.Body["routing"].(map[string]any); ok {
		for _, item := range sliceAny(r["rules"]) {
			if rm := cloneMap(item); rm != nil {
				planRules = append(planRules, rm)
			}
		}
	}
	planOutByTag := map[string]map[string]any{}
	for _, item := range sliceAny(transitProfile.Body["outbounds"]) {
		if om := cloneMap(item); om != nil {
			planOutByTag[stringVal(om["tag"])] = om
		}
	}

	// Collect inbounds for this node from the compiled transit profile.
	// Assign each new exit inbound a globally unique, readable tag
	// (exit-<NODE>-<PORT>-<role>) so Remnawave never rejects it with HTTP 409 A113
	// when a legacy axottle-cu-*-transit profile still exists in Remnawave.
	addedTagMap := map[string]string{} // old plan tag -> new exit tag
	selected := map[string]bool{}      // shared exits can also serve unrelated Flows
	usedExitTags := map[string]bool{}
	replacePolicy := map[string]bool{}
	for _, ex := range finalInbounds {
		if t := stringVal(ex["tag"]); t != "" {
			usedExitTags[t] = true
		}
	}
	nodeSlug := sanitizeProfileSuffix(nm.Name, nodeID)
	cdnDials := map[int][]string{}
	for _, item := range sliceAny(transitProfile.Body["inbounds"]) {
		m := cloneMap(item)
		if m == nil {
			continue
		}
		oldTag := stringVal(m["tag"])
		if !slices.Contains(transitProfile.InboundNodeIDs[oldTag], nodeID) {
			continue
		}
		port := intVal(m["port"])
		if port <= 0 {
			port = 2053
			m["port"] = 2053
		}
		if dest := transitProfile.CDNListeners[oldTag]; dest != "" {
			cdnDials[port] = append(cdnDials[port], dest)
		}
		wantWarp := inboundUsesWarp(oldTag, planRules)
		policy := policySuffix(oldTag, planRules)
		reuse := func(prior map[string]any) error {
			if err := checkSharedTransport(m, prior); err != nil {
				return fmt.Errorf("%s · TCP/%d. %w", nm.Name, port, err)
			}
			// Upgrade the exact former managed sniffing defaults only.
			sn, _ := prior["sniffing"].(map[string]any)
			if sn["enabled"] == true && slices.Equal(sliceStrings(sn["destOverride"]), []string{"http", "tls"}) {
				sn["destOverride"] = []any{"http", "tls", "quic"}
			}
			selected[stringVal(prior["tag"])] = true
			return nil
		}
		if policy != "" {
			for _, prior := range finalInbounds {
				t := stringVal(prior["tag"])
				if matchesPolicy(t, policy) && externalPortOfExitInbound(prior) == port {
					if err := reuse(prior); err != nil {
						return nil, nil, nil, nil, err
					}
					replacePolicy[t] = true
					addedTagMap[oldTag] = t
					break
				}
			}
			if addedTagMap[oldTag] != "" {
				continue
			}
		}
		sids := inboundShortIDs(m)
		if policy == "" && len(sids) > 0 {
			if prior, ok := existingByPortShort[fmt.Sprintf("%d|%s", port, sids[0])]; ok && matchesPolicy(stringVal(prior["tag"]), "") && inboundUsesWarp(stringVal(prior["tag"]), existingRules) == wantWarp {
				if err := reuse(prior); err != nil {
					return nil, nil, nil, nil, err
				}
				continue
			}
		}
		if prior, ok := existingByPortWarp[fmt.Sprintf("%d|%v", port, wantWarp)]; ok && policy == "" {
			if err := reuse(prior); err != nil {
				return nil, nil, nil, nil, err
			}
			continue
		}

		roleSlug := "direct"
		if wantWarp {
			roleSlug = "warp"
		}
		newTag := fmt.Sprintf("exit-%s-%d-%s", nodeSlug, port, roleSlug)
		if policy != "" {
			newTag = fmt.Sprintf("exit-%s-%d%s", nodeSlug, port, policy)
		}
		for idx := 2; usedExitTags[newTag]; idx++ {
			newTag = fmt.Sprintf("exit-%s-%d-%s-%d", nodeSlug, port, roleSlug, idx)
		}
		usedExitTags[newTag] = true
		m["tag"] = newTag

		// Preserve existing live credentials (from legacy axottle-cu-*-transit) if matching.
		wantSID := ""
		if len(sids) > 0 {
			wantSID = sids[0]
		}
		// A second role on the same host must not inherit the first
		// listener's REALITY identity. Xray accepts the first matching hop.
		var candidates []activeTransitInbound
		for _, live := range liveList {
			if matchesPolicy(live.Tag, policy) && live.Port == port && live.IsWarp == wantWarp && live.isTransit() {
				candidates = append(candidates, live)
			}
		}
		matchedLive := matchLiveTransitInbound(candidates, port, nm.Domain, wantSID)
		ensureTransitInboundCredentials(m, matchedLive, transitClientUUID, nm.Domain)

		finalInbounds = append(finalInbounds, m)
		addedTagMap[oldTag] = newTag
		selected[newTag] = true
		if len(inboundShortIDs(m)) > 0 {
			existingByPortShort[fmt.Sprintf("%d|%s", port, inboundShortIDs(m)[0])] = m
		}
		if policy == "" {
			existingByPortWarp[fmt.Sprintf("%d|%v", port, wantWarp)] = m
		}
	}

	if len(finalInbounds) == 0 {
		return nil, nil, nil, nil, fmt.Errorf("нет транзитных inbound для ноды %s", nm.Name)
	}

	// Ensure every inbound has valid non-placeholder credentials and valid clients.
	for _, in := range finalInbounds {
		if strings.Contains(stringVal(in["tag"]), "-client-") {
			ensureEntryInboundCredentials(in, nil)
		} else {
			ensureTransitInboundCredentials(in, nil, transitClientUUID, nm.Domain)
		}
	}

	// Collect routing rules & outbounds needed by all finalInbounds first so we know
	// which transit inbounds route to WARP vs DIRECT. Keep existing *_dispatch rules
	// separately so applying another Flow that reuses an existing WARP inbound NEVER
	// wipes out the previous Flow's *_dispatch rules, while still re-emitting them in
	// strict priority order (UDP block -> Psiphon -> catch-all Cloudflare WARP).
	var finalRules []map[string]any
	var existingDispatchRules []map[string]any
	neededWarpPrefixes := map[string]bool{}
	for _, r := range existingRules {
		if tags := sliceStrings(r["inboundTag"]); len(tags) == 1 && replacePolicy[tags[0]] {
			continue
		}
		isDispatch := false
		for _, it := range sliceStrings(r["inboundTag"]) {
			if strings.HasSuffix(it, "_dispatch") {
				isDispatch = true
				break
			}
		}
		if isDispatch {
			existingDispatchRules = append(existingDispatchRules, r)
			continue
		}
		finalRules = append(finalRules, r)
		if ot := stringVal(r["outboundTag"]); strings.HasPrefix(ot, "warp-") {
			neededWarpPrefixes[warpPrefix(ot)] = true
		}
	}
	for _, r := range planRules {
		var rewrittenTags []any
		matched := false
		for _, it := range sliceStrings(r["inboundTag"]) {
			if newTag, ok := addedTagMap[it]; ok {
				rewrittenTags = append(rewrittenTags, newTag)
				matched = true
			}
		}
		if matched {
			rc := cloneMap(r)
			rc["inboundTag"] = rewrittenTags
			finalRules = append(finalRules, rc)
			if ot := stringVal(rc["outboundTag"]); strings.HasPrefix(ot, "warp-") {
				neededWarpPrefixes[warpPrefix(ot)] = true
			}
		}
	}

	if err := separateExitCredentials(finalInbounds, finalRules, selected); err != nil {
		return nil, nil, nil, nil, err
	}

	// When directClientAccess (inject_hosts) is enabled and the Flow's entry block
	// uses a non-raw transport (e.g. xhttp, grpc, ws), add a matching client-facing
	// REALITY inbound per (port, role) chained behind the outer ::<port> listener
	// so direct EU client outbounds use the EXACT protocol chosen by the user
	// instead of raw TCP+Vision!
	wantClientNet := strings.ToLower(strings.TrimSpace(clientTransport.Network))
	if wantClientNet == "tcp" {
		wantClientNet = "raw"
	}
	if directClientAccess && wantClientNet != "" && wantClientNet != "raw" {
		clientExisting := map[string]map[string]any{}
		for _, in := range finalInbounds {
			t := stringVal(in["tag"])
			if strings.Contains(t, "-client-") {
				clientExisting[t] = in
			}
		}
		// Snapshot transit inbounds to mirror for client transport.
		baseTransit := append([]map[string]any(nil), finalInbounds...)
		for _, base := range baseTransit {
			baseTag := stringVal(base["tag"])
			if strings.Contains(baseTag, "-client-") || !matchesPolicy(baseTag, "") {
				continue
			}
			extPort := externalPortOfExitInbound(base)
			isWarp := inboundUsesWarp(baseTag, finalRules) || strings.Contains(baseTag, "-warp")
			roleSlug := "direct"
			if isWarp {
				roleSlug = "warp"
			}
			cTag := fmt.Sprintf("exit-%s-%d-client-%s-%s", nodeSlug, extPort, wantClientNet, roleSlug)
			if !selected[baseTag] {
				continue
			}
			selected[cTag] = true
			if existing, ok := clientExisting[cTag]; ok {
				// Update transport settings in place while preserving live privateKey & shortIds.
				if ss, ok := existing["streamSettings"].(map[string]any); ok {
					ss["network"] = wantClientNet
					updateExitTransport(ss, clientTransport)
				}
				continue
			}
			genPriv, genSID, gErr := generateRealityCredentials()
			if gErr != nil {
				return nil, nil, nil, nil, fmt.Errorf("generate client reality credentials on %s: %w", nm.Name, gErr)
			}
			sni := nm.Domain
			if baseSS, ok := base["streamSettings"].(map[string]any); ok {
				if baseRS, ok := baseSS["realitySettings"].(map[string]any); ok {
					if names := sliceStrings(baseRS["serverNames"]); len(names) > 0 {
						sni = names[0]
					}
				}
			}
			ss := map[string]any{
				"network":  wantClientNet,
				"security": "reality",
				"realitySettings": map[string]any{
					"show":        false,
					"target":      sni + ":443",
					"serverNames": []any{sni},
					"privateKey":  genPriv,
					"shortIds":    []any{genSID},
				},
			}
			updateExitTransport(ss, clientTransport)
			cIn := map[string]any{
				"tag":      cTag,
				"listen":   "127.0.0.1",
				"port":     10000 + extPort,
				"protocol": "vless",
				"settings": map[string]any{
					"clients":    []any{},
					"decryption": "none",
				},
				"sniffing": map[string]any{
					"enabled":      true,
					"routeOnly":    false,
					"destOverride": []any{"http", "tls", "quic"},
				},
				"streamSettings": ss,
			}
			finalInbounds = append(finalInbounds, cIn)
			clientExisting[cTag] = cIn

			// Mirror the transit inbound's outbound routing rule (DIRECT or warp-*) onto cTag.
			outTag := "DIRECT"
			for _, r := range finalRules {
				if slices.Contains(sliceStrings(r["inboundTag"]), baseTag) {
					if ot := stringVal(r["outboundTag"]); ot != "" {
						outTag = ot
						break
					}
				}
			}
			newRule := map[string]any{
				"type":        "field",
				"inboundTag":  []any{cTag},
				"outboundTag": outTag,
			}
			if isWarp {
				newRule["network"] = "tcp,udp"
			}
			if !containsRuleJSON(finalRules, newRule) {
				finalRules = append(finalRules, newRule)
			}
		}
	}

	// Ensure every exit port accepts BOTH IPv4 and IPv6 seamlessly when
	// directClientAccess (inject_hosts) is enabled, and never leaves a port
	// orphaned on loopback ::1 alone in any mode.
	byPort := map[int][]map[string]any{}
	for _, in := range finalInbounds {
		p := externalPortOfExitInbound(in)
		byPort[p] = append(byPort[p], in)
	}
	for extPort, group := range byPort {
		if len(group) == 1 {
			in := group[0]
			l := normalizeListen(stringVal(in["listen"]))
			ip, parseErr := netip.ParseAddr(l)
			if directClientAccess || (parseErr == nil && ip.IsLoopback()) {
				in["listen"] = "::"
				in["port"] = extPort
				clearV6Only(in)
				if _, tgtLoop := parseLoopbackAddrPort(realityTargetOf(in)); tgtLoop && nm.Domain != "" && realityTargetOf(in) != localSiteTarget {
					setRealityTarget(in, nm.Domain+":443")
				}
			}
		} else if len(group) > 1 {
			hasClientInbound := false
			for _, in := range group {
				if strings.Contains(stringVal(in["tag"]), "-client-") {
					hasClientInbound = true
					break
				}
			}
			if directClientAccess || hasClientInbound || slices.ContainsFunc(group, func(m map[string]any) bool { return !matchesPolicy(stringVal(m["tag"]), "") }) {
				// Deterministic chain order:
				// 0: transit direct (:: extPort) -> 1: transit warp (127.0.0.1:10000+port) ->
				// 2: client-transport direct -> 3: client-transport warp -> nm.Domain:443 self-steal!
				rank := func(m map[string]any) int {
					t := stringVal(m["tag"])
					if !matchesPolicy(t, "") {
						return 4
					}
					isClient := strings.Contains(t, "-client-")
					isWarp := inboundUsesWarp(t, finalRules) || strings.Contains(t, "-warp")
					r := 0
					if isClient {
						r += 2
					}
					if isWarp {
						r += 1
					}
					return r
				}
				slices.SortStableFunc(group, func(a, b map[string]any) int {
					ra, rb := rank(a), rank(b)
					if ra != rb {
						return ra - rb
					}
					return strings.Compare(stringVal(a["tag"]), stringVal(b["tag"]))
				})
				for i, in := range group {
					clearV6Only(in)
					if i == 0 {
						in["listen"] = "::"
						in["port"] = extPort
					} else {
						in["listen"] = "127.0.0.1"
						in["port"] = exitChainPort(extPort, i)
					}
					if i+1 < len(group) {
						nextPort := exitChainPort(extPort, i+1)
						setRealityTarget(in, fmt.Sprintf("127.0.0.1:%d", nextPort))
					} else if nm.Domain != "" {
						setRealityTarget(in, nm.Domain+":443")
					}
				}
			} else {
				// Ensure at least one inbound on this port has a non-loopback public listener.
				hasPublic := false
				for _, in := range group {
					l := normalizeListen(stringVal(in["listen"]))
					if ip, pErr := netip.ParseAddr(l); pErr != nil || !ip.IsLoopback() {
						hasPublic = true
						break
					}
				}
				if !hasPublic && nm.IP != "" {
					group[0]["listen"] = nm.IP
					clearV6Only(group[0])
					innerListen := normalizeListen(stringVal(group[1]["listen"]))
					innerPort := intVal(group[1]["port"])
					if innerPort <= 0 {
						innerPort = extPort
					}
					setRealityTarget(group[0], net.JoinHostPort(innerListen, fmt.Sprintf("%d", innerPort)))
				}
			}
		}
		// Preserve the existing family on a shared exit. Only the outer
		// managed listener of the selected port can require dual stack.
		for _, dest := range cdnDials[extPort] {
			for _, in := range group {
				if intVal(in["port"]) != extPort || isLoopbackListen(stringVal(in["listen"])) {
					continue
				}
				l := normalizeListen(stringVal(in["listen"]))
				if l == dest || (l == "0.0.0.0" && tcprelay.Public(dest)) {
					continue
				}
				in["listen"] = "::"
				clearV6Only(in)
			}
		}
	}

	// Re-attach any co-located entry-* inbounds that were chained behind an exit port
	// (e.g. PO-1 ::2053 -> exit-direct -> exit-client-xhttp -> entry-poland -> po1:443)
	// so re-applying an Auto/transit Flow never orphans or detaches entry-* Flows!
	if len(preservedEntryInbounds) > 0 {
		for _, entryIn := range preservedEntryInbounds {
			eTag := stringVal(entryIn["tag"])
			extP := origExtPortByTag[eTag]
			if extP > 0 && len(byPort[extP]) > 0 {
				chainEntryInboundOntoPort(&finalInbounds, entryIn, extP, nm.Domain)
			} else {
				finalInbounds = append(finalInbounds, entryIn)
			}
		}
	}

	// Build minimal clean outbounds first so dispatch rule self-healing can inspect
	// all available warp-*_psiphon / warp-*_udp_block / warp-*_cf outbounds.
	outByTag := map[string]map[string]any{}
	var finalOutbounds []map[string]any
	addOut := func(om map[string]any) {
		if om == nil {
			return
		}
		t := stringVal(om["tag"])
		if t == "" || outByTag[t] != nil {
			return
		}
		outByTag[t] = om
		finalOutbounds = append(finalOutbounds, om)
	}
	for _, r := range finalRules {
		tag := stringVal(r["outboundTag"])
		if strings.HasPrefix(tag, "graph-") && planOutByTag[tag] != nil {
			addOut(planOutByTag[tag])
		}
	}
	// A mode/port change replaces the entire set of managed WARP
	// outbounds for this prefix. Other flows on this exit keep theirs.
	replacingWarp := func(pref string) bool {
		return strings.HasPrefix(pref, "warp-") && neededWarpPrefixes[pref] && planOutByTag[pref] != nil
	}
	for _, om := range existingOutbounds {
		if !replacingWarp(warpPrefix(stringVal(om["tag"]))) {
			addOut(om)
		}
	}
	if outByTag["DIRECT"] == nil {
		if d := planOutByTag["DIRECT"]; d != nil {
			addOut(d)
		} else {
			addOut(map[string]any{
				"tag":      "DIRECT",
				"protocol": "freedom",
				"settings": map[string]any{"domainStrategy": "ForceIPv4"},
			})
		}
	}
	for tag, om := range planOutByTag {
		if strings.HasPrefix(tag, "warp-") && neededWarpPrefixes[warpPrefix(tag)] {
			addOut(om)
		}
	}

	// Include WARP dispatch rules for EVERY referenced warp prefix in STRICT priority order:
	// 1) domain-scoped UDP block (disables QUIC so Google/Gemini uses TCP -> Psiphon),
	// 2) domain-scoped TCP -> Psiphon (expanded with full Gemini/AI domain set),
	// 3) catch-all _dispatch -> Cloudflare WARP (_cf) LAST!
	// Merge from planRules first, then preserve existingDispatchRules for prefixes reused
	// from another Flow, and finally self-heal any missing prefix directly from outByTag.
	var dispatchRules []map[string]any
	coveredDispatchPrefix := map[string]bool{}
	collectDispatch := func(source []map[string]any, onlyUncovered bool) {
		for _, r := range source {
			for _, it := range sliceStrings(r["inboundTag"]) {
				if !strings.HasSuffix(it, "_dispatch") {
					continue
				}
				pref := strings.TrimSuffix(it, "_dispatch")
				if !neededWarpPrefixes[pref] {
					continue
				}
				if onlyUncovered && (coveredDispatchPrefix[pref] || replacingWarp(pref)) {
					break
				}
				rc := cloneMap(r)
				if doms := sliceStrings(rc["domain"]); len(doms) > 0 {
					rc["domain"] = serverGoogleGeminiDomains(doms)
				}
				if !containsRuleJSON(dispatchRules, rc) {
					dispatchRules = append(dispatchRules, rc)
				}
				break
			}
		}
		for _, r := range dispatchRules {
			for _, it := range sliceStrings(r["inboundTag"]) {
				if strings.HasSuffix(it, "_dispatch") {
					coveredDispatchPrefix[strings.TrimSuffix(it, "_dispatch")] = true
				}
			}
		}
	}
	collectDispatch(planRules, false)
	collectDispatch(existingDispatchRules, true)

	// Self-heal any needed warp prefix that still has zero _dispatch rules (e.g. if an
	// earlier apply stripped them when a second Flow reused this exit node's WARP inbound).
	neededList := make([]string, 0, len(neededWarpPrefixes))
	for pref := range neededWarpPrefixes {
		neededList = append(neededList, pref)
	}
	slices.Sort(neededList)
	for _, pref := range neededList {
		if coveredDispatchPrefix[pref] {
			continue
		}
		dispTag := pref + "_dispatch"
		if outByTag[pref+"_psiphon"] != nil {
			expanded := serverGoogleGeminiDomains(nil)
			if outByTag[pref+"_udp_block"] != nil {
				dispatchRules = append(dispatchRules, map[string]any{
					"type":        "field",
					"inboundTag":  []any{dispTag},
					"domain":      expanded,
					"network":     "udp",
					"outboundTag": pref + "_udp_block",
				})
			}
			dispatchRules = append(dispatchRules, map[string]any{
				"type":        "field",
				"inboundTag":  []any{dispTag},
				"domain":      expanded,
				"network":     "tcp",
				"outboundTag": pref + "_psiphon",
			})
		}
		if outByTag[pref+"_cf"] != nil {
			dispatchRules = append(dispatchRules, map[string]any{
				"type":        "field",
				"inboundTag":  []any{dispTag},
				"outboundTag": pref + "_cf",
			})
		}
	}
	dispatchRank := func(r map[string]any) int {
		hasFilter := len(sliceStrings(r["domain"])) > 0 || len(sliceStrings(r["ip"])) > 0
		if !hasFilter {
			return 2 // Catch-all (_cf) MUST be last among _dispatch rules!
		}
		if stringVal(r["network"]) == "udp" {
			return 0 // UDP block before TCP psiphon
		}
		return 1
	}
	slices.SortStableFunc(dispatchRules, func(a, b map[string]any) int {
		return dispatchRank(a) - dispatchRank(b)
	})
	if len(dispatchRules) > 0 {
		finalRules = append(dispatchRules, finalRules...)
	}

	// Convert slices and extract live activeTransitInbound list (exit-* only;
	// preserved co-located entry-* inbounds stay in cfg["inbounds"] untouched).
	inAny := make([]any, 0, len(finalInbounds))
	for _, in := range finalInbounds {
		inAny = append(inAny, in)
		tag := stringVal(in["tag"])
		if preservedEntryTagSet[tag] {
			continue
		}
		if nm.localSite || selected[tag] {
			nm.resolveSiteTarget(in, externalPortOfExitInbound(in))
		}
		if selected[tag] {
			flowconfig.ConfigureXHTTPPing(in, clientTransport.DisableXHTTPPing)
		}
		inboundTags = append(inboundTags, tag)
		ss, _ := in["streamSettings"].(map[string]any)
		rs, _ := ss["realitySettings"].(map[string]any)
		priv := stringVal(rs["privateKey"])
		pub, pErr := deriveX25519PublicKey(priv)
		if pErr != nil {
			return nil, nil, nil, nil, fmt.Errorf("invalid reality key on %s: %w", tag, pErr)
		}
		sids := inboundShortIDs(in)
		sid := ""
		if len(sids) > 0 {
			sid = sids[0]
		}
		names := sliceStrings(rs["serverNames"])
		sni := nm.Domain
		if len(names) > 0 {
			sni = names[0]
		}
		inNet := normalizeCompileNetwork(stringVal(ss["network"]))
		st, _ := in["settings"].(map[string]any)
		cflow := inboundVlessFlow(inNet, st)
		isClient := strings.Contains(tag, "-client-")
		activeOut = append(activeOut, activeTransitInbound{
			NodeID:          nodeID,
			Tag:             tag,
			Listen:          stringVal(in["listen"]),
			Port:            externalPortOfExitInbound(in),
			Network:         inNet,
			ClientTransport: isClient,
			ServerName:      sni,
			ShortID:         sid,
			PrivateKey:      priv,
			PublicKey:       pub,
			ClientFlow:      cflow,
			IsWarp:          inboundUsesWarp(tag, finalRules),
		})
	}
	outAny := make([]any, 0, len(finalOutbounds))
	for _, om := range finalOutbounds {
		outAny = append(outAny, om)
		outboundTags = append(outboundTags, stringVal(om["tag"]))
	}
	// Order rules cleanly: warp *_dispatch rules first, then any preserved
	// co-located entry-* rules (including safety blocks), then exit-* rules.
	allFinalRules := make([]map[string]any, 0, len(dispatchRules)+len(preservedEntryRules)+len(finalRules))
	if len(dispatchRules) > 0 {
		allFinalRules = append(allFinalRules, dispatchRules...)
	}
	if len(preservedEntryRules) > 0 {
		allFinalRules = append(allFinalRules, preservedEntryRules...)
	}
	// finalRules already had dispatchRules prepended above if len(dispatchRules) > 0;
	// append only the non-dispatch exit rules here to avoid duplicates.
	exitOnlyStart := len(dispatchRules)
	allFinalRules = append(allFinalRules, finalRules[exitOnlyStart:]...)
	rulesAny := make([]any, 0, len(allFinalRules))
	for _, rm := range allFinalRules {
		rulesAny = append(rulesAny, rm)
	}

	routingObj := map[string]any{
		"domainStrategy": "IPIfNonMatch",
		"rules":          rulesAny,
	}
	if len(preservedBalancers) > 0 {
		routingObj["balancers"] = preservedBalancers
	}
	cfg = map[string]any{
		"log":       map[string]any{"loglevel": "info"},
		"inbounds":  inAny,
		"outbounds": outAny,
		"routing":   routingObj,
	}
	if len(preservedDNS) > 0 {
		cfg["dns"] = preservedDNS
	}
	if len(preservedBurstObs) > 0 {
		cfg["burstObservatory"] = preservedBurstObs
	}
	return cfg, activeOut, inboundTags, outboundTags, nil
}

func inboundShortIDs(in map[string]any) []string {
	ss, _ := in["streamSettings"].(map[string]any)
	rs, _ := ss["realitySettings"].(map[string]any)
	var out []string
	for _, s := range sliceStrings(rs["shortIds"]) {
		if s != "" && !strings.HasPrefix(s, "<") {
			out = append(out, s)
		}
	}
	return out
}

// Match Remnawave's VLESS defaults. Vision is not valid on XHTTP.
func transitVlessFlow(network string, override *string) string {
	if normalizeCompileNetwork(network) != "raw" || (override != nil && *override != "xtls-rprx-vision") {
		return ""
	}
	return "xtls-rprx-vision"
}
func inboundVlessFlow(network string, settings map[string]any) string {
	if v, ok := settings["flow"].(string); ok {
		return transitVlessFlow(network, &v)
	}
	return transitVlessFlow(network, nil)
}

// Repair old merged profiles where a new WARP hop copied the public
// DIRECT credentials. Only the selected, shadowed transit listener may
// change. Existing client transports and the ordinary path keep their keys.
func separateExitCredentials(inbounds, rules []map[string]any, selected map[string]bool) error {
	type credential struct {
		port     int
		key, sid string
	}
	direct := map[credential]bool{}
	for _, in := range inbounds {
		tag := stringVal(in["tag"])
		if !isTransitTag(tag) || inboundUsesWarp(tag, rules) {
			continue
		}
		ss, _ := in["streamSettings"].(map[string]any)
		rs, _ := ss["realitySettings"].(map[string]any)
		for _, sid := range inboundShortIDs(in) {
			direct[credential{externalPortOfExitInbound(in), stringVal(rs["privateKey"]), sid}] = true
		}
	}
	for _, in := range inbounds {
		tag := stringVal(in["tag"])
		if !selected[tag] || !isTransitTag(tag) || !inboundUsesWarp(tag, rules) {
			continue
		}
		ss, _ := in["streamSettings"].(map[string]any)
		rs, _ := ss["realitySettings"].(map[string]any)
		for _, sid := range inboundShortIDs(in) {
			if !direct[credential{externalPortOfExitInbound(in), stringVal(rs["privateKey"]), sid}] {
				continue
			}
			priv, newSID, err := generateRealityCredentials()
			if err != nil {
				return err
			}
			rs["privateKey"] = priv
			rs["shortIds"] = []any{newSID}
			break
		}
	}
	return nil
}

func ensureTransitInboundCredentials(in map[string]any, live *activeTransitInbound, clientUUID, domain string) {
	settings, _ := in["settings"].(map[string]any)
	if settings == nil {
		settings = map[string]any{"decryption": "none"}
		in["settings"] = settings
	}
	if settings["decryption"] == nil {
		settings["decryption"] = "none"
	}
	// The service UUID is read from Remnawave for each Apply. Never use an
	// embedded client from a different Flow, even when reusing its REALITY keys.
	ss, _ := in["streamSettings"].(map[string]any)
	flow := inboundVlessFlow(stringVal(ss["network"]), settings)
	client := map[string]any{"id": clientUUID, "email": "axottle-transit@axottle"}
	if flow != "" {
		client["flow"] = flow
	}
	settings["clients"] = []any{client}

	if ss == nil {
		return
	}
	rs, _ := ss["realitySettings"].(map[string]any)
	if rs == nil {
		return
	}
	priv := stringVal(rs["privateKey"])
	if (priv == "" || strings.HasPrefix(priv, "<")) && live != nil && live.PrivateKey != "" && !strings.HasPrefix(live.PrivateKey, "<") {
		priv = live.PrivateKey
	}
	sids := inboundShortIDs(in)
	if len(sids) == 0 && live != nil && live.ShortID != "" && !strings.HasPrefix(live.ShortID, "<") {
		sids = []string{live.ShortID}
	}
	if priv == "" || strings.HasPrefix(priv, "<") || len(sids) == 0 {
		genPriv, genSID, err := generateRealityCredentials()
		if err == nil {
			if priv == "" || strings.HasPrefix(priv, "<") {
				priv = genPriv
			}
			if len(sids) == 0 {
				sids = []string{genSID}
			}
		}
	}
	rs["privateKey"] = priv
	if pw := stringVal(rs["password"]); strings.HasPrefix(pw, "<") {
		delete(rs, "password")
	}
	sidsAny := make([]any, len(sids))
	for i, s := range sids {
		sidsAny[i] = s
	}
	rs["shortIds"] = sidsAny
	if len(sliceStrings(rs["serverNames"])) == 0 && domain != "" {
		rs["serverNames"] = []any{domain}
	}
}

func clearV6Only(in map[string]any) {
	ss, _ := in["streamSettings"].(map[string]any)
	if ss == nil {
		return
	}
	if so, ok := ss["sockopt"].(map[string]any); ok {
		delete(so, "V6Only")
		if len(so) == 0 {
			delete(ss, "sockopt")
		}
	}
}

func warpPrefix(tag string) string {
	for _, suf := range []string{"_dispatch", "_cf", "_psiphon", "_udp_block"} {
		if strings.HasSuffix(tag, suf) {
			return strings.TrimSuffix(tag, suf)
		}
	}
	return tag
}

func hasGoogleOrGeminiDomain(domains []string) bool {
	for _, d := range domains {
		low := strings.ToLower(d)
		if strings.Contains(low, "gemini") || strings.Contains(low, "google") {
			return true
		}
	}
	return false
}

// Server dispatch keeps the existing Google routing for WARP/Psiphon.
// Client selectors are deliberately narrower, see clientAIDomains.
func serverGoogleGeminiDomains(existing []string) []any {
	extra := []string{
		"geosite:google-gemini",
		"domain:google.com",
		"domain:gstatic.com",
		"domain:googleapis.com",
		"domain:googleusercontent.com",
		"domain:ggpht.com",
		"domain:ai.google.dev",
		"domain:deepmind.google",
		"domain:labs.google",
		"domain:gemini.google.com",
		"domain:aistudio.google.com",
		"domain:notebooklm.google.com",
		"domain:gemini.gstatic.com",
		"domain:generativelanguage.googleapis.com",
		"full:geminiweb-pa.clients.google.com",
		"full:geminiweb-pa.clients6.google.com",
		"full:appsgenaiserver-pa.clients.google.com",
		"full:appsgenaiserver-pa.clients6.google.com",
		"full:appsgenaiserver-pa.googleapis.com",
		"full:alkalimakersuite-pa.clients6.google.com",
		"full:proactivebackend-pa.googleapis.com",
		"full:waa-pa.clients6.google.com",
		"domain:elevenlabs.io",
	}
	seen := map[string]bool{}
	out := make([]any, 0, len(existing)+len(extra))
	for _, d := range existing {
		if d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	for _, d := range extra {
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

func containsRuleJSON(list []map[string]any, target map[string]any) bool {
	tb, err := json.Marshal(target)
	if err != nil {
		return false
	}
	for _, item := range list {
		if ib, err := json.Marshal(item); err == nil && bytes.Equal(ib, tb) {
			return true
		}
	}
	return false
}
