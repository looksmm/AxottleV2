package flowtools

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/looksmm/AxottleV2-sdk/tcprelay"

	"github.com/looksmm/AxottleV2/internal/xraycfg"
)

// ---------- Pure helpers (covered by unit tests) ----------

func hasSharedTransitCollision(plan compiledPlanDoc, active map[string][]activeTransitInbound) bool {
	for _, p := range plan.Profiles {
		if p.Role != "transit" {
			continue
		}
		inbounds, _ := p.Body["inbounds"].([]any)
		for _, item := range inbounds {
			in, _ := item.(map[string]any)
			tag, _ := in["tag"].(string)
			listen, _ := in["listen"].(string)
			port := intVal(in["port"])
			if tag == "" || port <= 0 {
				continue
			}
			for _, nid := range p.InboundNodeIDs[tag] {
				for _, live := range active[nid] {
					if live.Port == port && listenersOverlap(listen, live.Listen) {
						return true
					}
				}
			}
		}
	}
	return false
}

func listenersOverlap(a, b string) bool {
	na := normalizeListen(a)
	nb := normalizeListen(b)
	if na == nb {
		return true
	}
	if na == "0.0.0.0" || nb == "0.0.0.0" {
		// 0.0.0.0 overlaps any IPv4 address.
		other := nb
		if nb == "0.0.0.0" {
			other = na
		}
		if ip, err := netip.ParseAddr(other); err == nil && ip.Is4() {
			return true
		}
	}
	return false
}

func normalizeListen(l string) string {
	l = strings.TrimSpace(l)
	if l == "" || l == "*" {
		return "0.0.0.0"
	}
	if ip, err := netip.ParseAddr(l); err == nil {
		return ip.Unmap().String()
	}
	return l
}

func deriveX25519PublicKey(privB64 string) (string, error) {
	raw, err := decodeB64Flexible(privB64)
	if err != nil {
		return "", err
	}
	key, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), nil
}

func decodeB64Flexible(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.StdEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("invalid base64 key")
}

func generateRealityCredentials() (privateKey, shortID string, err error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	var sid [8]byte
	if _, err := rand.Read(sid[:]); err != nil {
		return "", "", err
	}
	return base64.RawURLEncoding.EncodeToString(k.Bytes()), hex.EncodeToString(sid[:]), nil
}

// Transit destinations are selected by an explicit node binding. Both saved
// plans and live profiles can still contain the original single-user layout.
func transitPeer(out map[string]any) (map[string]any, error) {
	if out["protocol"] != "vless" {
		return nil, errors.New("неверный протокол транзитного выхода")
	}
	settings, _ := out["settings"].(map[string]any)
	return xraycfg.Single("vless", settings)
}

func transitEndpoint(out map[string]any) (map[string]any, int) {
	peer, err := transitPeer(out)
	if err != nil || stringVal(peer["address"]) == "" {
		return nil, 0
	}
	return peer, xraycfg.Port(peer["port"])
}

func rebindTransitOutbounds(entryProfile, transitProfile *compiledProfile, active map[string][]activeTransitInbound, nodes map[string]nodeMeta, access *transitAccess) (outbounds []any, rules []any, balancers []any, obsSelectors []string, err error) {
	rawOutbounds, _ := entryProfile.Body["outbounds"].([]any)
	// Bind by the compiler's block identity before using credentials. A shared
	// port and SNI do not distinguish a direct exit from its WARP peer.
	roles := make(map[[2]string]bool)
	policies := map[[2]string]string{}
	if transitProfile != nil {
		routing, _ := transitProfile.Body["routing"].(map[string]any)
		var routes []map[string]any
		for _, raw := range sliceAny(routing["rules"]) {
			if rule, ok := raw.(map[string]any); ok {
				routes = append(routes, rule)
			}
		}
		for inTag, block := range transitProfile.InboundBlockIDs {
			if block == "" {
				continue
			}
			for _, node := range transitProfile.InboundNodeIDs[inTag] {
				roles[[2]string{block, node}] = inboundUsesWarp(inTag, routes)
				policies[[2]string{block, node}] = policySuffix(inTag, routes)
			}
		}
	}
	for _, item := range rawOutbounds {
		o := cloneMap(item)
		if o == nil {
			continue
		}
		tag, _ := o["tag"].(string)
		if strings.HasPrefix(tag, "warp-") {
			// WARP runs on transit nodes, not on entry node.
			continue
		}
		nodeIDs := entryProfile.OutboundNodeIDs[tag]
		if len(nodeIDs) == 0 {
			outbounds = append(outbounds, o)
			continue
		}
		peer, wantPort := transitEndpoint(o)
		if len(nodeIDs) != 1 || wantPort == 0 {
			return nil, nil, nil, nil, fmt.Errorf("неверная конфигурация транзитного выхода %s", tag)
		}
		targetNodeID := nodeIDs[0]
		liveList := active[targetNodeID]
		if len(liveList) == 0 {
			return nil, nil, nil, nil, fmt.Errorf("на транзитной ноде %s нет активного inbound для переиспользования", targetNodeID)
		}
		stream, _ := o["streamSettings"].(map[string]any)
		rs, _ := stream["realitySettings"].(map[string]any)
		wantSNI, _ := rs["serverName"].(string)
		wantShortID, _ := rs["shortId"].(string)
		if wantShortID == "<auto>" {
			wantShortID = ""
		}
		if warp, known := roles[[2]string{entryProfile.OutboundBlockIDs[tag], targetNodeID}]; known {
			var matched []activeTransitInbound
			for _, candidate := range liveList {
				suffix := policies[[2]string{entryProfile.OutboundBlockIDs[tag], targetNodeID}]
				if !matchesPolicy(candidate.Tag, suffix) {
					continue
				}
				if candidate.isTransit() && candidate.Port == wantPort && candidate.IsWarp == warp {
					matched = append(matched, candidate)
				}
			}
			liveList = matched
		}
		chosen := matchLiveTransitInbound(liveList, wantPort, wantSNI, wantShortID)
		if chosen == nil {
			return nil, nil, nil, nil, fmt.Errorf("не найден активный транзитный inbound на ноде %s (порт %d, SNI %s)", targetNodeID, wantPort, wantSNI)
		}
		if access.vless == "" {
			return nil, nil, nil, nil, fmt.Errorf("не найден сервисный VLESS UUID для транзитного inbound %s", chosen.Tag)
		}
		if chosen.PublicKey == "" {
			pub, pErr := deriveX25519PublicKey(chosen.PrivateKey)
			if pErr != nil {
				return nil, nil, nil, nil, fmt.Errorf("некорректный REALITY ключ на %s: %w", chosen.Tag, pErr)
			}
			chosen.PublicKey = pub
		}

		nm := nodes[targetNodeID]
		// Keep a selected secondary address and use the domain only for TLS SNI.
		addr := cascadeIPv6(stringVal(peer["address"]))
		if l, ok := entryProfile.CDNRoutes[tag]; ok && l.Family == "ipv4" {
			if l.Address != nm.IP || !tcprelay.Public(nm.IP) || peer["address"] != nm.IP {
				return nil, nil, nil, nil, fmt.Errorf("Изменился IPv4 выхода %s. Пересоберите план.", nm.Name)
			}
			addr = nm.IP
			delete(o, "sendThrough")
		} else if addr != "" || cascadeIPv6(stringVal(o["sendThrough"])) != "" {
			if addr == "" {
				addr = cascadeIPv6(nm.IPv6)
			}
			if !nm.hasIPv6(addr) {
				return nil, nil, nil, nil, fmt.Errorf("выбранный IPv6 недоступен на ноде %s", nm.Name)
			}
		}
		if addr == "" {
			addr = nm.Domain
		}
		if addr == "" {
			addr = nm.IP
		}
		if addr == "" {
			addr, _ = peer["address"].(string)
		}
		peer["address"] = addr
		peer["port"] = chosen.Port
		peer["id"] = access.vless
		if access.selected == nil {
			access.selected = make(map[string]transitBinding)
		}
		if _, duplicate := access.selected[tag]; duplicate || tag == "" {
			return nil, nil, nil, nil, errors.New("неоднозначная метка транзитного выхода")
		}
		access.selected[tag] = transitBinding{node: targetNodeID, tag: chosen.Tag, profile: chosen.ProfileUUID, inbound: chosen.InboundUUID}
		o["settings"] = peer
		if chosen.ClientFlow != "" {
			peer["flow"] = chosen.ClientFlow
		} else {
			delete(peer, "flow")
		}
		if peer["encryption"] == nil {
			peer["encryption"] = "none"
		}
		if rs == nil {
			rs = map[string]any{}
			if stream == nil {
				stream = map[string]any{}
				o["streamSettings"] = stream
			}
			stream["realitySettings"] = rs
		}
		rs["publicKey"] = chosen.PublicKey
		rs["password"] = chosen.PublicKey
		if chosen.ShortID != "" {
			rs["shortId"] = chosen.ShortID
		} else if curSID, _ := rs["shortId"].(string); strings.HasPrefix(curSID, "<") {
			rs["shortId"] = ""
		}
		if chosen.ServerName != "" {
			rs["serverName"] = chosen.ServerName
		}
		outbounds = append(outbounds, o)
	}

	if routing, ok := entryProfile.Body["routing"].(map[string]any); ok {
		if rList, ok := routing["rules"].([]any); ok {
			for _, r := range rList {
				rm := cloneMap(r)
				if rm == nil {
					continue
				}
				rules = append(rules, rm)
			}
		}
		if bList, ok := routing["balancers"].([]any); ok {
			for _, b := range bList {
				if bm := cloneMap(b); bm != nil {
					balancers = append(balancers, bm)
				}
			}
		}
	}
	if obs, ok := entryProfile.Body["burstObservatory"].(map[string]any); ok {
		if sels, ok := obs["subjectSelector"].([]any); ok {
			for _, s := range sels {
				if str, ok := s.(string); ok && str != "" {
					obsSelectors = append(obsSelectors, str)
				}
			}
		}
	}
	_ = transitProfile
	return outbounds, rules, balancers, obsSelectors, nil
}

func (a activeTransitInbound) isTransit() bool {
	return !a.ClientTransport && (a.Tag == "" || isTransitTag(a.Tag))
}

func isTransitTag(tag string) bool {
	return isExitManagedInboundTag(tag) && !strings.Contains(tag, "-client-")
}

func matchLiveTransitInbound(list []activeTransitInbound, port int, sni, shortID string) *activeTransitInbound {
	// 1. Exact port + shortId match (preserves DIRECT vs WARP role binding!).
	if shortID != "" {
		for i := range list {
			if list[i].isTransit() && list[i].Port == port && list[i].ShortID == shortID {
				return &list[i]
			}
		}
	}
	// 2. Port + SNI match.
	if sni != "" {
		for i := range list {
			if list[i].isTransit() && list[i].Port == port && strings.EqualFold(list[i].ServerName, sni) {
				return &list[i]
			}
		}
	}
	// 3. Port match.
	for i := range list {
		if list[i].isTransit() && list[i].Port == port {
			return &list[i]
		}
	}
	for i := range list {
		if list[i].isTransit() {
			return &list[i]
		}
	}
	return nil
}

func flowVlessRouteID(flowID string) int {
	h := sha256.Sum256([]byte("axottle-vless-route:" + flowID))
	n := (int(h[0])<<8 | int(h[1])) % 4000
	return 61000 + n
}

func buildExitRouteMap(flowID string, outbounds []any) map[string]int {
	tags := make([]string, 0, len(outbounds))
	for _, item := range outbounds {
		om, _ := item.(map[string]any)
		if om == nil || stringVal(om["protocol"]) != "vless" {
			continue
		}
		if t := stringVal(om["tag"]); t != "" && !strings.HasPrefix(t, "graph-") {
			tags = append(tags, t)
		}
	}
	slices.Sort(tags)
	used := map[int]bool{}
	out := make(map[string]int, len(tags))
	for _, t := range tags {
		h := sha256.Sum256([]byte("axottle-exit-vless-route:" + flowID + ":" + t))
		cand := 50000 + ((int(h[0])<<8 | int(h[1])) % 9999)
		for used[cand] {
			cand++
			if cand >= 59999 {
				cand = 50000
			}
		}
		used[cand] = true
		out[t] = cand
	}
	return out
}

func appendPerExitVlessRouteRules(rules []any, inboundTag string, outbounds []any, exitRoutes map[string]int) []any {
	if len(exitRoutes) == 0 {
		return rules
	}
	tags := make([]string, 0, len(exitRoutes))
	for _, item := range outbounds {
		om, _ := item.(map[string]any)
		if om == nil || stringVal(om["protocol"]) != "vless" {
			continue
		}
		t := stringVal(om["tag"])
		if exitRoutes[t] > 0 {
			tags = append(tags, t)
		}
	}
	slices.Sort(tags)
	out := make([]any, 0, len(rules)+len(tags))
	for _, t := range tags {
		out = append(out, map[string]any{
			"type":        "field",
			"inboundTag":  []any{inboundTag},
			"vlessRoute":  fmt.Sprintf("%d", exitRoutes[t]),
			"network":     "tcp,udp",
			"outboundTag": t,
		})
	}
	out = append(out, rules...)
	return out
}
