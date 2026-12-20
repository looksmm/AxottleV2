package flowtools

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/looksmm/AxottleV2/internal/flowconfig"
)

type frontDoor struct {
	Block      string `json:"block_id"`
	Address    string `json:"address"`
	Port       int    `json:"port"`
	TargetPort int    `json:"target_port"`
}
type palettePlan struct {
	Yandex    map[string]flowconfig.YandexOrigin `json:"yandex_cdn,omitempty"`
	WebPools  *webPoolPlan                       `json:"web_pools,omitempty"`
	Resources resourceKeys                       `json:"resources,omitempty"`
	Fronts    map[string][]frontDoor             `json:"fronts,omitempty"`
	HA        map[string][]haContribution        `json:"ha,omitempty"`
	ProxyAuth map[string]string                  `json:"proxy_auth,omitempty"`
	ViaEntry  bool                               `json:"via_entry,omitempty"`
}
type paletteCompiler struct {
	webWarps        map[string]dcBlock
	haIDs           map[string]string
	conditionalOnly map[string]bool
	flow            string
	plan            palettePlan
	park            parkInventory
	issues          []map[string]any
	exits           map[string][]terminalRoute
}
type terminalRoute struct {
	dest dcBlock
	edge dcEdge
	path string
}

func (a *paletteCompiler) fail(id, msg string) {
	root, _, _ := strings.Cut(id, "/pool/")
	a.issues = append(a.issues, map[string]any{"code": "flow.invalid_path", "severity": "error", "block_id": root, "message": msg, "params": map[string]any{"block_ids": []string{id}}})
}
func indexGraph(blocks []dcBlock, edges []dcEdge) (map[string]dcBlock, map[string][]dcEdge, map[string][]dcEdge) {
	nodes := map[string]dcBlock{}
	from, to := map[string][]dcEdge{}, map[string][]dcEdge{}
	for _, b := range blocks {
		nodes[b.ID] = b
	}
	for _, e := range edges {
		from[e.SourceBlockID] = append(from[e.SourceBlockID], e)
		to[e.TargetBlockID] = append(to[e.TargetBlockID], e)
	}
	return nodes, from, to
}

func conditional(e dcEdge) bool {
	return e.Condition["route_mode"] == "conditions" || len(sliceAny(e.Condition["conditions"])) != 0 || len(sliceStrings(e.Condition["geo_sets"])) != 0
}
func byPriority(i, j dcEdge) bool {
	if conditional(i) != conditional(j) {
		return conditional(i)
	}
	if i.Priority != j.Priority {
		return i.Priority > j.Priority
	}
	return i.ID < j.ID
}
func ruleEdge(e dcEdge, rule dcBlock, next dcEdge) (dcEdge, error) {
	bad := errors.New("Проверьте условия правила маршрутизации. Пустые и неизвестные условия недопустимы.")
	if conditional(e) || conditional(next) {
		return e, errors.New("Задайте условия в блоке правила или на связи, не в обоих местах.")
	}
	c := cloneMap(rule.Data)
	e.TargetBlockID = next.TargetBlockID
	if priority := intVal(c["priority"]); priority > 0 {
		e.Priority = priority
	}
	if len(sliceAny(c["conditions"])) == 0 {
		kind := stringVal(c["condition_type"])
		if kind == "all" {
			e.Condition = nil
			return e, nil
		}
		v := strings.FieldsFunc(stringVal(c["condition_values"]), func(r rune) bool { return r == '\n' || r == ',' || r == '\r' })
		c["conditions"] = []any{map[string]any{"type": kind, "values": v}}
		c = cloneMap(c)
	}
	c["route_mode"] = "conditions"
	e.Condition = c
	if !validConditions(c) {
		return e, bad
	}
	return e, nil
}
func validConditions(c map[string]any) bool {
	for _, raw := range sliceAny(c["conditions"]) {
		cond, _ := raw.(map[string]any)
		if !slices.Contains([]string{"domain", "ip", "port", "protocol", "geoip", "geosite", "geo_set"}, stringVal(cond["type"])) || len(sliceStrings(cond["values"])) == 0 {
			return false
		}
		if cond["type"] == "geo_set" && len(sliceStrings(c["geo_sets"])) == 0 {
			return false
		}
	}
	return applyEdgeConditions(map[string]any{}, c)
}

// Lower pool rules using the same condition format that entry edges use.
// Preserve the original graph for drafts, history and navigation.
func (a *paletteCompiler) pool(parent dcBlock, p dcPool, entries []dcEdge) ([]dcEdge, []dcBlock, bool) {
	nodes, from, to := indexGraph(p.Blocks, p.Edges)
	path := parent.ID + "/pool/"
	var branches []dcEdge
	var extra []dcBlock
	special := false
	for _, b := range p.Blocks {
		if b.Type == "route_rule" || isExitBlock(b.Type) {
			special = true
			break
		}
	}
	if !special {
		return nil, nil, false
	}
	a.plan.ViaEntry = true
	if len(entries) == 0 {
		a.fail(parent.ID, "Соедините входную ноду с пулом.")
	}
	rootExits := false
	// Do not add a rule-only transit destination to the pool's catch-all balancer.
	allowed := map[string]bool{}
	specific := map[string]bool{}
	for _, b := range p.Blocks {
		if b.Type == "transit_node" {
			for _, e := range to[b.ID] {
				if nodes[e.SourceBlockID].Type == "route_rule" {
					specific[b.ID] = true
				} else {
					allowed[b.ID] = true
				}
			}
		}
	}
	for _, b := range p.Blocks {
		switch b.Type {
		case "route_rule":
			if len(to[b.ID]) == 0 || len(from[b.ID]) != 1 {
				a.fail(path+b.ID, "У правила должны быть источник и один выход.")
			}
			for _, e := range to[b.ID] {
				k := nodes[e.SourceBlockID].Type
				if k != "transit_node" && k != "gateway_root" {
					a.fail(path+b.ID, "Соедините правило с началом пула или транзитной нодой.")
				}
			}
		case "external_proxy", "external_transit_node", "blackhole":
			a.checkExit(b, path, to[b.ID], from[b.ID], nodes)
		}
	}
	for _, b := range p.Blocks {
		if b.Type != "transit_node" && b.Type != "gateway_root" {
			continue
		}
		var routes []terminalRoute
		custom := false
		for _, e := range from[b.ID] {
			d := nodes[e.TargetBlockID]
			if d.Type == "route_rule" {
				if d.Data["enabled"] == false || len(from[d.ID]) != 1 {
					continue
				}
				var err error
				e, err = ruleEdge(e, d, from[d.ID][0])
				if err != nil {
					a.fail(path+d.ID, err.Error())
					continue
				}
				d = nodes[e.TargetBlockID]
				custom = true
			}
			if isExitBlock(d.Type) {
				custom = true
			}
			if b.Type == "gateway_root" {
				if d.Type == "transit_node" && !conditional(e) {
					continue
				}
				if !isExitBlock(d.Type) && d.Type != "internet" && d.Type != "transit_node" {
					a.fail(path+d.ID, "Выберите назначение правила пула.")
					continue
				}
				// A root rule selects one member before traffic enters the pool.
				dst := d
				if d.Type == "transit_node" {
					dst.Data = cloneMap(d.Data)
					var selected []any
					for _, id := range sliceStrings(d.Data["assigned_node_ids"]) {
						if m, ok := p.Members[id]; !ok || m.Enabled && !m.Drained {
							selected = append(selected, id)
						}
					}
					dst.Data["assigned_node_ids"] = selected
				}
				dst.ID = path + d.ID
				if !slices.ContainsFunc(extra, func(v dcBlock) bool { return v.ID == dst.ID }) {
					extra = append(extra, dst)
				}
				for _, entry := range entries {
					e := e
					if conditional(entry) && conditional(e) {
						a.fail(parent.ID, "Укажите условие на входе или внутри пула.")
						continue
					}
					if !conditional(e) {
						e.Condition = entry.Condition
						e.Priority = entry.Priority
					}
					e.SourceBlockID = entry.SourceBlockID
					e.TargetBlockID = dst.ID
					e.ID = entry.ID + "/" + e.ID
					branches = append(branches, e)
				}
				rootExits = true
			} else {
				routes = append(routes, terminalRoute{d, e, path})
			}
		}
		if custom && b.Type == "transit_node" {
			a.addRoutes(path+b.ID, routes)
		}
	}
	for id := range specific {
		if !allowed[id] {
			a.conditionalOnly[path+id] = true
		}
	}
	return branches, extra, rootExits
}
func (a *paletteCompiler) checkExit(b dcBlock, path string, in, out []dcEdge, nodes map[string]dcBlock) {
	if len(in) == 0 {
		a.fail(path+b.ID, "Подключите блок к источнику трафика.")
	}
	for _, e := range in {
		src := nodes[e.SourceBlockID].Type
		if src != "entry_node" && src != "transit_node" && (path == "" || (src != "gateway_root" && src != "route_rule")) {
			a.fail(path+b.ID, "Недопустимый источник трафика.")
		}
		if conditional(e) && !validConditions(e.Condition) {
			a.fail(path+b.ID, "Проверьте условия маршрута.")
		}
	}
	for _, e := range out {
		if b.Type == "blackhole" || nodes[e.TargetBlockID].Type != "internet" && nodes[e.TargetBlockID].Type != "pool_output" {
			a.fail(path+b.ID, "На этом блоке маршрут должен завершаться.")
		}
	}
	if _, err := a.outbound(b, path); err != nil {
		a.fail(path+b.ID, err.Error())
	}
}
func (a *paletteCompiler) addRoutes(key string, routes []terminalRoute) {
	defaults := 0
	for _, r := range routes {
		if !isExitBlock(r.dest.Type) && r.dest.Type != "internet" && r.dest.Type != "pool_output" {
			a.fail(key, "Соедините правило с выходом, блокировкой или продолжением пула.")
		}
		if !conditional(r.edge) {
			defaults++
		} else if !validConditions(r.edge.Condition) {
			a.fail(key, "Не удалось прочитать условие маршрута.")
		}
	}
	if defaults > 1 {
		a.fail(key, "Укажите условия для всех выходов, кроме одного основного.")
	}
	sort.SliceStable(routes, func(i, j int) bool { return byPriority(routes[i].edge, routes[j].edge) })
	a.exits[key] = routes
}
func (a *paletteCompiler) prepare(in *dcCompileInput) {
	a.flow = in.Bundle.ID
	a.conditionalOnly = map[string]bool{}
	a.park = in.Park
	a.exits = map[string][]terminalRoute{}
	a.plan = palettePlan{ProxyAuth: map[string]string{}, Fronts: map[string][]frontDoor{}, HA: map[string][]haContribution{}, Resources: in.ResourceVersions}
	in.Blocks = slices.Clone(in.Blocks)
	in.Edges = slices.Clone(in.Edges)
	if a.webPools(in) {
		return
	}
	a.fronts(in)
	nodes, from, to := indexGraph(in.Blocks, in.Edges)
	for _, b := range in.Blocks {
		if b.Type == "entry_node" && b.Data["cdn_provider"] == "yandex" {
			a.plan.ViaEntry = true
		}
		if isExitBlock(b.Type) {
			a.plan.ViaEntry = true
			a.checkExit(b, "", to[b.ID], from[b.ID], nodes)
		}
		if b.Type != "transit_node" {
			continue
		}
		if b.Data["assignment_mode"] == "node_group" {
			p := in.Pools[stringVal(b.Data["node_group_id"])]
			edges, extra, branch := a.pool(b, p, to[b.ID])
			if branch {
				in.Blocks = append(in.Blocks, extra...)
				in.Edges = append(in.Edges, edges...)
				if !slices.ContainsFunc(p.Blocks, func(n dcBlock) bool { return n.Type == "transit_node" && !a.conditionalOnly[b.ID+"/pool/"+n.ID] }) {
					in.Edges = slices.DeleteFunc(in.Edges, func(e dcEdge) bool { return e.TargetBlockID == b.ID })
					for i, v := range in.Blocks {
						if v.ID == b.ID {
							in.Blocks[i].Type = "pool_output"
						}
					}
				}
			}
		}
		custom := false
		var routes []terminalRoute
		for _, e := range from[b.ID] {
			d := nodes[e.TargetBlockID]
			if isExitBlock(d.Type) {
				custom = true
			}
			routes = append(routes, terminalRoute{d, e, ""})
		}
		if custom {
			if b.Data["assignment_mode"] == "node_group" {
				a.fail(b.ID, "Настройте выход внутри пула, после его транзитной ноды.")
				continue
			}
			a.addRoutes(b.ID, routes)
		}
	}
	if a.plan.ViaEntry {
		for _, b := range in.Blocks {
			if b.Type != "entry_node" {
				continue
			}
			defaults := 0
			for _, e := range in.Edges {
				if e.SourceBlockID == b.ID && !conditional(e) {
					defaults++
				}
			}
			if defaults > 1 {
				a.fail(b.ID, "Оставьте один основной маршрут и укажите условия для остальных.")
			}
		}
	}
}
func (a *paletteCompiler) emit(b dcBlock, path string, outs *[]map[string]any, ids map[string]string) string {
	out, e := a.outbound(b, path)
	if e != nil {
		return "BLOCK"
	}
	tag := stringVal(out["tag"])
	if ids[tag] == "" {
		*outs = append(*outs, out)
		ids[tag] = path + b.ID
	}
	return tag
}
func (a *paletteCompiler) transit(key, inbound string, outs *[]map[string]any, ids map[string]string, rules *[]map[string]any) bool {
	routes, ok := a.exits[key]
	if !ok {
		return false
	}
	for _, r := range routes {
		tag := "DIRECT"
		if isExitBlock(r.dest.Type) {
			tag = a.emit(r.dest, r.path, outs, ids)
		}
		m := map[string]any{"type": "field", "outboundTag": tag, "inboundTag": []string{inbound}}
		if !applyEdgeConditions(m, r.edge.Condition) {
			m["network"] = "tcp,udp"
		}
		*rules = append(*rules, m)
	}
	return true
}
func (p palettePlan) enabled() bool {
	return p.ViaEntry || len(p.Fronts) > 0 || len(p.HA) > 0 || len(p.Resources) > 0
}
func (p palettePlan) checkVersions(v resourceKeys) error {
	if !maps.Equal(p.Resources, v) {
		return fmt.Errorf("ресурсы палитры изменились, пересоберите план")
	}
	return nil
}

// A shared exit may host independent routing policies on one public port.
// Bind only to this Flow's dedicated inbound and reuse its keys on reapply.
func policySuffix(inbound string, rules []map[string]any) string {
	for _, r := range rules {
		if slices.Contains(sliceStrings(r["inboundTag"]), inbound) && strings.HasPrefix(stringVal(r["outboundTag"]), "graph-") {
			return "-policy-" + dcShortHash("exit", inbound) + dcShortHash(inbound, "exit")
		}
	}
	return ""
}
func matchesPolicy(tag, suffix string) bool {
	if suffix == "" {
		return !strings.Contains(tag, "-policy-")
	}
	return strings.HasSuffix(tag, suffix)
}
