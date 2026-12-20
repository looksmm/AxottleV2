package flowtools

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/looksmm/AxottleV2/internal/flowconfig"
)

func cascadeIPv6(raw string) string { return flowconfig.CascadeIPv6(raw) }

func (n nodeMeta) hasIPv6(ip string) bool {
	return ip != "" && (ip == cascadeIPv6(n.IPv6) || slices.Contains(n.otherIPv6, ip))
}

// The current selection and the local listen address serve different roles.
// axottle_transit_v1 is a rollback snapshot, never the active selection.
func transitDialIPv6(data map[string]any, node nodeMeta) (string, error) {
	adv, _ := data["advanced"].(map[string]any)
	if !flowconfig.UsesIPv6(data) {
		return "", nil
	}
	selected := cascadeIPv6(stringVal(data["address"]))
	// A listener copied from a different exit is not an explicit dial target.
	listen := cascadeIPv6(stringVal(adv["listen"]))
	if selected == "" && node.hasIPv6(listen) {
		selected = listen
	}
	if selected == "" {
		selected = cascadeIPv6(node.IPv6)
	}
	if !node.hasIPv6(selected) {
		return "", fmt.Errorf("На выходной ноде %s нет выбранного публичного IPv6. Обновите адреса ноды и проверьте каскад.", node.Name)
	}
	return selected, nil
}

// A pool may be shared by several entry nodes. Keep an explicit local
// secondary address, but never copy another node's source binding.
func transitSourceIPv6(n nodeMeta, pin string) (string, error) {
	if ip := cascadeIPv6(pin); n.hasIPv6(ip) {
		return ip, nil
	}
	if ip := cascadeIPv6(n.IPv6); ip != "" {
		return ip, nil
	}
	return "", fmt.Errorf("У входной ноды %s нет публичного IPv6 для каскада. Проверьте сеть и обновите адреса ноды.", n.Name)
}

// Resolve all local bindings before the first remote write, also for saved
// plans where only sendThrough indicated IPv6.
func transitBindings(entry *compiledProfile, nodes map[string]nodeMeta) (map[string]map[string]string, error) {
	bindings := make(map[string]map[string]string, len(entry.NodeIDs))
	for _, id := range entry.NodeIDs {
		bindings[id] = map[string]string{}
	}
	for _, raw := range sliceAny(entry.Body["outbounds"]) {
		out, _ := raw.(map[string]any)
		tag := stringVal(out["tag"])
		targets := entry.OutboundNodeIDs[tag]
		if len(targets) == 0 || strings.HasPrefix(tag, "warp-") {
			continue
		}
		settings, _ := out["settings"].(map[string]any)
		peers := sliceAny(settings["vnext"])
		if len(peers) != 1 {
			continue
		}
		peer, _ := peers[0].(map[string]any)
		if entry.CDNRoutes != nil {
			leg, ok := entry.CDNRoutes[tag]
			if !ok || len(entry.NodeIDs) != 1 || !leg.valid(nodes[entry.NodeIDs[0]], nodes[targets[0]], stringVal(peer["address"]), stringVal(out["sendThrough"])) {
				return nil, fmt.Errorf("Изменился адрес каскада CDN для %s. Пересоберите план.", nodes[targets[0]].Name)
			}
		}
		dest := cascadeIPv6(stringVal(peer["address"]))
		pin := stringVal(out["sendThrough"])
		if dest == "" && cascadeIPv6(pin) == "" {
			continue
		}
		target := nodes[targets[0]]
		if dest == "" {
			dest = cascadeIPv6(target.IPv6)
		}
		if !target.hasIPv6(dest) {
			return nil, fmt.Errorf("На выходной ноде %s недоступен выбранный IPv6. Пересоберите план.", target.Name)
		}
		for _, id := range entry.NodeIDs {
			src, err := transitSourceIPv6(nodes[id], pin)
			if err != nil {
				return nil, err
			}
			bindings[id][tag] = src
		}
	}
	return bindings, nil
}

func entryTransitOutbounds(outbounds []any, bindings map[string]string) []any {
	result := slices.Clone(outbounds)
	for i, raw := range result {
		o, _ := raw.(map[string]any)
		if ip := bindings[stringVal(o["tag"])]; ip != "" {
			bound := maps.Clone(o)
			bound["sendThrough"] = ip
			result[i] = bound
		}
	}
	return result
}
