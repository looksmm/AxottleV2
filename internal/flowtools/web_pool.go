package flowtools

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/looksmm/AxottleV2/internal/flowconfig"
)

// The two groups are disjoint. They describe the subscriptions of one Flow,
// never an edit to the underlying transit pools.
type webPoolPlan struct {
	Origins  map[string]string `json:"origins,omitempty"`
	Main     []string          `json:"main"`
	Filtered []string          `json:"filtered,omitempty"`
	Domains  []string          `json:"domains,omitempty"`
}

func (p webPoolPlan) split(relays []injectRelayTarget) (injectTopology, error) {
	t := injectTopology{AIDomains: p.Domains}
	byID := map[string]injectRelayTarget{}
	for _, r := range relays {
		byID[r.NodeID] = r
	}
	for _, id := range p.Main {
		if r, ok := byID[id]; ok {
			t.Relays = append(t.Relays, r)
			delete(byID, id)
		}
	}
	for _, id := range p.Filtered {
		if r, ok := byID[id]; ok {
			t.AIRelays = append(t.AIRelays, r)
			delete(byID, id)
		}
	}
	if len(p.Main) == 0 || len(t.Relays) != len(p.Main) || len(t.AIRelays) != len(p.Filtered) || len(relays) != len(p.Main)+len(p.Filtered) || (len(p.Domains) > 0) != (len(p.Filtered) > 0) {
		return injectTopology{}, errors.New("Состав входов WebSocket изменился. Пересоберите план.")
	}
	return t, nil
}

func webDomains(e dcEdge) []string {
	c := e.Condition
	if e.EdgeType != "" && e.EdgeType != "flow" || c["route_mode"] != "conditions" || !validConditions(c) || len(sliceAny(c["geo_sets"])) != 0 {
		return nil
	}
	for k := range c {
		switch k {
		case "priority", "conditions", "route_mode", "geo_sets":
		default:
			return nil
		}
	}
	for _, v := range sliceAny(c["conditions"]) {
		m, _ := v.(map[string]any)
		if m["type"] != "domain" && m["type"] != "geosite" {
			return nil
		}
	}
	r := map[string]any{}
	applyEdgeConditions(r, c)
	domains, _ := r["domain"].([]string)
	return domains
}

var webPrefix = regexp.MustCompile("^/[a-zA-Z0-9_-]+(/[a-zA-Z0-9_-]+)*$")

// Lower a public WebSocket fan-out to existing, separately certified entry
// listeners. Keep all identifiers in the saved graph and in pool diagnostics.
func (a *paletteCompiler) webPools(in *dcCompileInput) bool {
	var front, root, end dcBlock
	var pools []dcBlock
	var activated bool
	for _, b := range in.Blocks {
		if v := b.Data["pool_transport"]; v != nil && v != "" && v != "inherit" {
			activated = true
			if b.Type != "transit_node" || v != "ws_tls" {
				a.fail(b.ID, "Проверьте транспорт внутренней точки.")
				return true
			}
		}
		switch b.Type {
		case "gateway_root":
			root = b
		case "external_ingress":
			front = b
		case "internet":
			end = b
		case "transit_node":
			pools = append(pools, b)
		}
	}
	if !activated {
		return false
	}
	fail := func(id, msg string) bool { a.fail(id, msg); return true }
	if in.Configurator.Mode != ConfiguratorModeInjectHosts && in.Configurator.Mode != ConfiguratorModeInjectHostsRelays {
		return fail(root.ID, "Для выбора пула на клиенте включите режим выдачи с injectHosts.")
	}
	_, from, to := indexGraph(in.Blocks, in.Edges)
	if root.ID == "" || front.ID == "" || end.ID == "" || len(pools) < 1 || len(pools) > 2 || len(in.Blocks) != 3+len(pools) || len(in.Edges) != 1+2*len(pools) || len(from[root.ID]) != 1 || from[root.ID][0].TargetBlockID != front.ID || !flowconfig.PlainFrontEdge(from[root.ID][0]) {
		return fail(root.ID, "Соедините точку выдачи с одним внешним входом, затем с одним или двумя пулами WebSocket и интернетом.")
	}
	addr := strings.ToLower(strings.TrimSpace(stringVal(front.Data["address"])))
	port := intVal(front.Data["port"])
	cf, ok := front.Data["cloudflare"].(bool)
	if (!ok && front.Data["cloudflare"] != nil) || !flowconfig.WebDomain(addr) || !wholeNumber(front.Data["port"]) || !flowconfig.Endpoint(addr, port) || cf && !cloudflareHTTPS(port) {
		return fail(front.ID, "Проверьте публичный домен и порт HTTPS внешнего входа.")
	}
	plan := &webPoolPlan{Origins: map[string]string{}}
	a.webWarps = map[string]dcBlock{}
	seen := map[string]bool{}
	paths := map[string]bool{}
	var blocks = []dcBlock{root, front, end}
	var edges = []dcEdge{from[root.ID][0]}
	for _, b := range pools {
		if b.Data["assignment_mode"] != "node_group" || b.Data["pool_transport"] != "ws_tls" || len(to[b.ID]) != 1 || to[b.ID][0].SourceBlockID != front.ID || len(from[b.ID]) != 1 || from[b.ID][0].TargetBlockID != end.ID || !flowconfig.PlainFrontEdge(from[b.ID][0]) {
			return fail(b.ID, "Соедините внешний вход с пулом WebSocket, а пул напрямую с интернетом.")
		}
		group := &plan.Main
		route := to[b.ID][0]
		if !flowconfig.PlainFrontEdge(route) {
			domains := webDomains(route)
			if len(domains) == 0 {
				return fail(b.ID, "Для второго пула укажите домены на связи от внешнего входа. Условия IP, портов и протоколов здесь недоступны.")
			}
			plan.Domains = domains
			group = &plan.Filtered
		}
		if len(*group) != 0 {
			return fail(b.ID, "Оставьте один маршрут по умолчанию и один маршрут по доменам.")
		}
		listen := intVal(b.Data["ws_port"])
		prefix := stringVal(b.Data["ws_prefix"])
		zone := strings.ToLower(strings.TrimSpace(stringVal(b.Data["ws_zone"])))
		if mode := b.Data["ws_listener"]; mode == "cloudflare" {
			if !cf || listen != 2087 || !flowconfig.WebDomain(zone) || !flowconfig.WebDomain("ws-00000000."+zone) {
				return fail(b.ID, "Проверьте зону Cloudflare и порт 2087. Включите проверку Cloudflare на внешнем входе.")
			}
		} else if mode != nil && mode != "local" || zone != "" {
			return fail(b.ID, "Проверьте способ подключения к WebSocket.")
		}
		if !wholeNumber(b.Data["ws_port"]) || listen < 1024 || listen > 65535 || !webPrefix.MatchString(prefix) || len(prefix) > 200 {
			return fail(b.ID, "Задайте локальный порт 1024–65535 и префикс пути без завершающего слеша.")
		}
		p := in.Pools[stringVal(b.Data["node_group_id"])]
		nodes, out, inc := indexGraph(p.Blocks, p.Edges)
		members := slices.Clone(p.Blocks)
		slices.SortFunc(members, func(i, j dcBlock) int { return strings.Compare(i.ID, j.ID) })
		for _, m := range members {
			key := b.ID + "/pool/" + m.ID
			switch m.Type {
			case "gateway_root", "pool_output", "internet":
				continue
			case "warp":
				if len(inc[m.ID]) == 0 || len(out[m.ID]) != 1 || !flowconfig.PlainFrontEdge(out[m.ID][0]) || !webTerminal(nodes[out[m.ID][0].TargetBlockID]) {
					return fail(key, "Соедините WARP с выходом пула.")
				}
				continue
			case "transit_node":
			default:
				return fail(key, "Для WebSocket поддерживаются выходы напрямую или через WARP.")
			}
			if len(inc[m.ID]) != 1 || nodes[inc[m.ID][0].SourceBlockID].Type != "gateway_root" || !flowconfig.PlainFrontEdge(inc[m.ID][0]) || len(out[m.ID]) != 1 || !flowconfig.PlainFrontEdge(out[m.ID][0]) {
				return fail(key, "Проверьте связи участника пула. Условия доменов задаются в самом Flow.")
			}
			dest := nodes[out[m.ID][0].TargetBlockID]
			if dest.Type != "warp" && !webTerminal(dest) {
				return fail(key, "Выберите прямой выход или WARP.")
			}
			for _, id := range sliceStrings(m.Data["assigned_node_ids"]) {
				if mem, ok := p.Members[id]; ok && (!mem.Enabled || mem.Drained) {
					continue
				}
				if _, ok := in.Nodes[id]; !ok {
					return fail(key, "Нода пула недоступна в этом проекте.")
				}
				if seen[id] {
					return fail(key, "Одна нода может принимать только один путь WebSocket в этом Flow.")
				}
				seen[id] = true
				path := prefix + "/" + dcShortHash(in.Bundle.ID, b.ID, id)
				if paths[path] {
					return fail(key, "Путь WebSocket уже занят. Измените префикс.")
				}
				paths[path] = true
				if zone != "" {
					plan.Origins[id] = "ws-" + strings.TrimPrefix(path, prefix+"/") + "." + zone
				}
				eid := key + "/" + id
				if dest.Type == "warp" {
					warp := dest
					warp.ID = b.ID + "/pool/" + dest.ID
					a.webWarps[eid] = warp
				}
				*group = append(*group, id)
				blocks = append(blocks, dcBlock{ID: eid, Type: "entry_node", Data: map[string]any{
					"protocol": "vless", "transport": "ws", "security": "tls", "assigned_node_ids": []any{id},
					"advanced": map[string]any{"port": listen}, "transport_settings": map[string]any{"path": path},
				}})
				edges = append(edges, dcEdge{ID: eid + "-in", SourceBlockID: front.ID, TargetBlockID: eid}, dcEdge{ID: eid + "-out", SourceBlockID: eid, TargetBlockID: end.ID})
				a.plan.Fronts[id] = []frontDoor{{front.ID, addr, port, listen}}
			}
		}
		if len(*group) == 0 {
			return fail(b.ID, "В пуле нет активных выходов WebSocket.")
		}
	}
	if len(plan.Main) == 0 {
		return fail(front.ID, "Нужен маршрут по умолчанию без условий.")
	}
	a.plan.WebPools = plan
	a.plan.ViaEntry = true
	// The carrier for clients without JSON support must use the default group.
	slices.SortStableFunc(blocks[3:], func(l, r dcBlock) int {
		i := slices.Contains(plan.Filtered, sliceStrings(l.Data["assigned_node_ids"])[0])
		j := slices.Contains(plan.Filtered, sliceStrings(r.Data["assigned_node_ids"])[0])
		if i == j {
			return 0
		}
		if i {
			return 1
		}
		return -1
	})
	in.Blocks, in.Edges = blocks, edges
	return true
}

func webTerminal(b dcBlock) bool { return b.Type == "internet" || b.Type == "pool_output" }

func localWeb(in map[string]any) bool {
	_, ws := wsStream(in)
	return ws && in["listen"] == "127.0.0.1"
}

// Use the same WARP and Psiphon policy as transit, matching this listener
// directly. No loopback dispatcher is shared between unrelated entries.
func webWarpPolicy(flow, id, tag string, warp dcBlock) ([]map[string]any, []map[string]any, map[string]any) {
	base := "ws-egress-" + dcShortHash(flow, id)
	outs, rules, req := buildWarpArtifacts(base, warp.ID, id, warp.Data)
	if len(rules) > 0 {
		outs = outs[1:]
	} else {
		rules = []map[string]any{{"type": "field", "outboundTag": base}}
	}
	for _, r := range rules {
		r["inboundTag"] = []string{tag}
		if r["network"] == nil {
			r["network"] = "tcp,udp"
		}
	}
	return outs, rules, req
}

func webOutbounds(outs []any, rules []any) []any {
	keep := map[string]bool{}
	for _, raw := range rules {
		r, _ := raw.(map[string]any)
		keep[stringVal(r["outboundTag"])] = true
	}
	var result []any
	for _, raw := range outs {
		m, _ := raw.(map[string]any)
		t := stringVal(m["tag"])
		if !strings.HasPrefix(t, "ws-egress-") || keep[t] {
			result = append(result, raw)
		}
	}
	return result
}
