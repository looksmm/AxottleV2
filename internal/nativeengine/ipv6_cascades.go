package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/flowstore"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2-sdk/tcprelay"
)

// IPv6SourceNode describes one upstream source node feeding a cascade bridge.
type IPv6SourceNode struct {
	NodeID        string   `json:"node_id"`
	Name          string   `json:"name"`
	HasIPv6       bool     `json:"has_ipv6"`
	IPv6Addresses []string `json:"ipv6_addresses"`
	IPv4Addresses []string `json:"ipv4_addresses"`
}

// IPv6Bridge describes a single entry/transit -> transit node link in a Flow.
type IPv6Bridge struct {
	CDN            *cdnBridge       `json:"cdn,omitempty"`
	Key            string           `json:"key"`
	EdgeID         string           `json:"edge_id"`
	ParentBlockID  string           `json:"parent_block_id"`
	BlockID        string           `json:"block_id"`
	GroupID        string           `json:"group_id,omitempty"`
	GroupName      string           `json:"group_name,omitempty"`
	NodeID         string           `json:"node_id"`
	NodeName       string           `json:"node_name"`
	CountryCode    string           `json:"country_code,omitempty"`
	Port           int              `json:"port"`
	Protocol       string           `json:"protocol,omitempty"`
	Transport      string           `json:"transport,omitempty"`
	Sources        []IPv6SourceNode `json:"sources"`
	IPv6Enabled    bool             `json:"ipv6_enabled"`
	CurrentAddress string           `json:"current_address,omitempty"`
	CurrentListen  string           `json:"current_listen,omitempty"`
	AvailableIPv6  []string         `json:"available_ipv6"`
	SelectedIPv6   string           `json:"selected_ipv6,omitempty"`
	CanEnable      bool             `json:"can_enable"`
	CanDisable     bool             `json:"can_disable"`
	Issue          string           `json:"issue,omitempty"`
}

type cdnBridge struct {
	Default     string `json:"default"`
	Override    string `json:"override,omitempty"`
	IPv4        string `json:"ipv4,omitempty"`
	IPv4Issue   string `json:"ipv4_issue,omitempty"`
	IPv6Issue   string `json:"ipv6_issue,omitempty"`
	PoolIPv6    bool   `json:"pool_ipv6"`
	PoolAddress string `json:"pool_address,omitempty"`
}

type nodeNetInfo struct {
	name        string
	countryCode string
	primaryIP   string
	v6          []string
	v4          []string
}

func isPublicGlobalV6(raw string) bool { return flowconfig.CascadeIPv6(raw) != "" }

func isPublicGlobalV4(raw string) bool {
	s := strings.TrimSpace(raw)
	addr, err := netip.ParseAddr(s)
	if err != nil || !addr.Is4() {
		return false
	}
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && !addr.IsLoopback() && !addr.IsLinkLocalUnicast()
}

func normalizeIPStr(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	if addr, err := netip.ParseAddr(s); err == nil {
		return addr.String()
	}
	return s
}

func sameIPv6(a, b string) bool {
	aa, err1 := netip.ParseAddr(strings.Trim(strings.TrimSpace(a), "[]"))
	bb, err2 := netip.ParseAddr(strings.Trim(strings.TrimSpace(b), "[]"))
	return err1 == nil && err2 == nil && aa.Is6() && bb.Is6() && aa == bb
}

func blockUsesIPv6(data map[string]any) bool { return flowconfig.UsesIPv6(data) }

func blockPort(data, parent map[string]any) int {
	readInt := func(m map[string]any, key string) int {
		if m == nil {
			return 0
		}
		switch v := m[key].(type) {
		case float64:
			return int(v)
		case int:
			return v
		case string:
			n, _ := strconv.Atoi(strings.TrimSpace(v))
			return n
		}
		return 0
	}
	if adv, ok := data["advanced"].(map[string]any); ok {
		if p := readInt(adv, "port"); p > 0 {
			return p
		}
	}
	if p := readInt(data, "port"); p > 0 {
		return p
	}
	if parent != nil {
		if adv, ok := parent["advanced"].(map[string]any); ok {
			if p := readInt(adv, "port"); p > 0 {
				return p
			}
		}
		if p := readInt(parent, "port"); p > 0 {
			return p
		}
	}
	return 0
}

type flowIPv6State struct {
	flowID       string
	flowName     string
	projID       string
	graphID      string
	draftID      string
	graphUpdated time.Time
	layout       json.RawMessage
	graphBlocks  []flowconfig.GraphBlock
	graphEdges   []flowconfig.GraphEdge
	blocks       []flowBlockRow
	edges        []flowEdgeRow
	groups       map[string]*poolGraphRow
	nodes        map[string]*nodeNetInfo
	bridges      []IPv6Bridge
}

type flowBlockRow struct {
	id   string
	typ  string
	data map[string]any
}

type flowEdgeRow struct {
	id  string
	src string
	dst string
}

type poolGraphRow struct {
	id         string
	name       string
	graph      map[string]any
	enabledIDs map[string]bool
	updated    time.Time
}

func (a *APIPlane) loadNodeNetInfoMap(ctx context.Context, project string, ids []string) (map[string]*nodeNetInfo, error) {
	out := map[string]*nodeNetInfo{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := a.db.QueryContext(ctx, `SELECT n.id,coalesce(n.name,''),coalesce(n.ip,''),coalesce(nullif(n.country_code,''),n.location_json->>'country_code',''),coalesce(i.ip::text,''),coalesce(i.family,'')
 FROM nodes n LEFT JOIN node_ips i ON i.node_id=n.id AND i.present AND NOT coalesce(i.standby,false)
 WHERE n.project_id=$1 AND n.id=ANY($2::text[])
 ORDER BY n.id,i.is_primary DESC,i.last_seen_at DESC,i.ip`, project, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name, primary, cc, ip, fam string
		if err = rows.Scan(&id, &name, &primary, &cc, &ip, &fam); err != nil {
			return nil, err
		}
		info := out[id]
		if info == nil {
			cc = strings.ToUpper(strings.TrimSpace(cc))
			if len(cc) != 2 {
				cc = inferCountryFromName(name)
			}
			if name == "" {
				name = id
			}
			info = &nodeNetInfo{name: name, primaryIP: primary, countryCode: cc}
			out[id] = info
		}
		ip, _, _ = strings.Cut(ip, "/")
		ip = normalizeIPStr(ip)
		if fam == "v6" && isPublicGlobalV6(ip) && !slices.Contains(info.v6, ip) {
			info.v6 = append(info.v6, ip)
		}
		if fam == "v4" && isPublicGlobalV4(ip) && !slices.Contains(info.v4, ip) {
			info.v4 = append(info.v4, ip)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, info := range out {
		if len(info.v4) == 0 && isPublicGlobalV4(info.primaryIP) {
			info.v4 = []string{normalizeIPStr(info.primaryIP)}
		}
	}
	return out, nil
}

func (a *APIPlane) loadFlowIPv6State(ctx context.Context, flowID, edgeFilter string) (*flowIPv6State, error) {
	doc, projID, err := a.loadFlowDoc(ctx, flowID)
	if err != nil {
		return nil, err
	}
	draftVer := strField(doc, "draft_version_id")
	st := &flowIPv6State{flowID: flowID, flowName: strField(doc, "name"), projID: projID, draftID: draftVer, groups: map[string]*poolGraphRow{}}
	err = a.db.QueryRowContext(ctx, `SELECT id,updated_at,coalesce(layout_json,'{}') FROM flow_graphs WHERE bundle_id=$1 AND version_id=$2 ORDER BY updated_at DESC LIMIT 1`, flowID, draftVer).Scan(&st.graphID, &st.graphUpdated, &st.layout)
	if err != nil {
		return nil, err
	}
	st.graphBlocks, st.graphEdges, err = flowstore.ReadGraph(ctx, a.db, flowID, st.graphID)
	if err != nil {
		return nil, err
	}
	byID := map[string]flowBlockRow{}
	for _, b := range st.graphBlocks {
		row := flowBlockRow{id: b.ID, typ: b.Type, data: b.Data}
		byID[b.ID] = row
		st.blocks = append(st.blocks, row)
		gid := strField(b.Data, "node_group_id")
		if gid == "" || st.groups[gid] != nil {
			continue
		}
		pg := &poolGraphRow{id: gid, enabledIDs: map[string]bool{}}
		var raw, members []byte
		if err = a.db.QueryRowContext(ctx, `SELECT g.name,g.updated_at,coalesce(g.graph_json,'{}'),coalesce((SELECT jsonb_object_agg(m.node_id,true) FROM node_group_members m WHERE m.group_id=g.id AND m.enabled AND NOT m.drained),'{}')
 FROM node_groups g WHERE g.id=$1 AND g.project_id=$2`, gid, projID).Scan(&pg.name, &pg.updated, &raw, &members); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &pg.graph); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(members, &pg.enabledIDs); err != nil {
			return nil, err
		}
		st.groups[gid] = pg
	}
	for _, e := range st.graphEdges {
		st.edges = append(st.edges, flowEdgeRow{id: e.ID, src: e.SourceBlockID, dst: e.TargetBlockID})
	}
	// Collect all referenced node IDs for network lookup.
	allNodeIDs := map[string]bool{}
	collectBlockNodes := func(b flowBlockRow) []struct {
		nodeID  string
		blockID string
		data    map[string]any
		group   *poolGraphRow
	} {
		gid := strField(b.data, "node_group_id")
		if gid != "" {
			pg := st.groups[gid]
			if pg == nil {
				return nil
			}
			var list []struct {
				nodeID  string
				blockID string
				data    map[string]any
				group   *poolGraphRow
			}
			blocksRaw, _ := pg.graph["blocks"].([]any)
			for _, raw := range blocksRaw {
				bm, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				bt := strField(bm, "type")
				if bt != "transit_node" && bt != "entry_node" {
					continue
				}
				bd, _ := bm["data"].(map[string]any)
				bid := strField(bm, "id")
				for _, nid := range extractBlockNodeIDs(bd) {
					if len(pg.enabledIDs) > 0 && !pg.enabledIDs[nid] {
						continue
					}
					allNodeIDs[nid] = true
					list = append(list, struct {
						nodeID  string
						blockID string
						data    map[string]any
						group   *poolGraphRow
					}{nodeID: nid, blockID: bid, data: bd, group: pg})
				}
			}
			return list
		}
		var list []struct {
			nodeID  string
			blockID string
			data    map[string]any
			group   *poolGraphRow
		}
		for _, nid := range extractBlockNodeIDs(b.data) {
			allNodeIDs[nid] = true
			list = append(list, struct {
				nodeID  string
				blockID string
				data    map[string]any
				group   *poolGraphRow
			}{nodeID: nid, blockID: b.id, data: b.data})
		}
		return list
	}

	type rawLink struct {
		edge    flowEdgeRow
		from    flowBlockRow
		to      flowBlockRow
		sources []struct {
			nodeID  string
			blockID string
			data    map[string]any
			group   *poolGraphRow
		}
		targets []struct {
			nodeID  string
			blockID string
			data    map[string]any
			group   *poolGraphRow
		}
	}
	var links []rawLink
	for _, e := range st.edges {
		if edgeFilter != "" && e.id != edgeFilter {
			continue
		}
		from, ok1 := byID[e.src]
		to, ok2 := byID[e.dst]
		if !ok1 || !ok2 {
			continue
		}
		if (from.typ != "entry_node" && from.typ != "transit_node") || to.typ != "transit_node" {
			continue
		}
		links = append(links, rawLink{
			edge:    e,
			from:    from,
			to:      to,
			sources: collectBlockNodes(from),
			targets: collectBlockNodes(to),
		})
	}

	nodeIDSlice := make([]string, 0, len(allNodeIDs))
	for id := range allNodeIDs {
		nodeIDSlice = append(nodeIDSlice, id)
	}
	st.nodes, err = a.loadNodeNetInfoMap(ctx, projID, nodeIDSlice)
	if err != nil {
		return nil, err
	}

	seenKeys := map[string]bool{}
	for _, lk := range links {
		srcList := make([]IPv6SourceNode, 0, len(lk.sources))
		srcSeen := map[string]bool{}
		allSourcesHaveV6 := len(lk.sources) > 0
		var missingSrcNames []string
		for _, s := range lk.sources {
			if srcSeen[s.nodeID] {
				continue
			}
			srcSeen[s.nodeID] = true
			ni := st.nodes[s.nodeID]
			if ni == nil {
				ni = &nodeNetInfo{name: s.nodeID}
			}
			hasV6 := len(ni.v6) > 0
			if !hasV6 {
				allSourcesHaveV6 = false
				missingSrcNames = append(missingSrcNames, ni.name)
			}
			srcList = append(srcList, IPv6SourceNode{
				NodeID:        s.nodeID,
				Name:          ni.name,
				HasIPv6:       hasV6,
				IPv6Addresses: slices.Clone(ni.v6),
				IPv4Addresses: slices.Clone(ni.v4),
			})
		}

		for _, t := range lk.targets {
			key := lk.to.id
			if t.group != nil {
				key = lk.to.id + "/pool/" + t.blockID
			}
			cdn := lk.from.typ == "entry_node" && lk.from.data["cdn_provider"] == "yandex"
			if cdn {
				key = flowconfig.CDNRouteKey(key, t.nodeID)
			}
			if seenKeys[key] {
				continue
			}
			seenKeys[key] = true

			ni := st.nodes[t.nodeID]
			if ni == nil {
				ni = &nodeNetInfo{name: t.nodeID}
			}
			adv, _ := t.data["advanced"].(map[string]any)
			curAddr := strField(t.data, "address")
			curListen := strField(adv, "listen")
			v6Enabled := blockUsesIPv6(t.data)

			selectedV6 := ""
			for _, cand := range []string{curAddr, curListen} {
				for _, avail := range ni.v6 {
					if sameIPv6(cand, avail) {
						selectedV6 = avail
						break
					}
				}
				if selectedV6 != "" {
					break
				}
			}
			if selectedV6 == "" && len(ni.v6) > 0 {
				selectedV6 = ni.v6[0]
			}

			issue := ""
			if len(lk.sources) == 0 {
				issue = "У входного блока не назначена активная нода."
			} else if !allSourcesHaveV6 {
				issue = "У входной ноды нет публичного IPv6 (" + strings.Join(missingSrcNames, ", ") + ")."
			} else if len(ni.v6) == 0 {
				issue = "У выходной ноды " + ni.name + " нет публичного IPv6 в сетевом инвентаре."
			}

			proto := strField(t.data, "protocol")
			if proto == "" {
				proto = strField(lk.to.data, "protocol")
			}
			transport := strField(t.data, "transport")
			if transport == "" {
				transport = strField(lk.to.data, "transport")
			}
			groupID, groupName := "", ""
			if t.group != nil {
				groupID = t.group.id
				groupName = t.group.name
			}

			canEnable := issue == "" && len(ni.v6) > 0 && allSourcesHaveV6
			canDisable := v6Enabled || t.data["axottle_transit_v1"] != nil

			var route *cdnBridge
			if cdn {
				selection, e := flowconfig.ReadCDNCascade(lk.from.data)
				if e != nil {
					return nil, e
				}
				route = &cdnBridge{Default: selection.Family, Override: strField(selection.Routes, key), IPv6Issue: issue, PoolIPv6: v6Enabled, PoolAddress: curAddr}
				if tcprelay.Public(ni.primaryIP) {
					route.IPv4 = ni.primaryIP
				} else {
					route.IPv4Issue = "У выхода нет публичного IPv4."
				}
				if len(srcList) != 1 || st.nodes[srcList[0].NodeID] == nil || !tcprelay.Public(st.nodes[srcList[0].NodeID].primaryIP) {
					route.IPv4Issue = "Для входа выберите одну ноду с публичным IPv4."
				}
				if v6Enabled && flowconfig.CascadeIPv6(curAddr) != "" && !sameIPv6(curAddr, selectedV6) {
					route.IPv6Issue = "Выбранный в пуле IPv6 отсутствует на выходной ноде."
				}
				switch selection.FamilyFor(key) {
				case "ipv4":
					v6Enabled = false
					curAddr = route.IPv4
					issue = route.IPv4Issue
				case "ipv6":
					v6Enabled = true
				case "pool":
					if !v6Enabled {
						issue = ""
					}
				}
				if v6Enabled {
					curAddr = selectedV6
					issue = route.IPv6Issue
				}
				canEnable, canDisable = false, false
			}
			st.bridges = append(st.bridges, IPv6Bridge{
				CDN:            route,
				Key:            key,
				EdgeID:         lk.edge.id,
				ParentBlockID:  lk.to.id,
				BlockID:        t.blockID,
				GroupID:        groupID,
				GroupName:      groupName,
				NodeID:         t.nodeID,
				NodeName:       ni.name,
				CountryCode:    ni.countryCode,
				Port:           blockPort(t.data, lk.to.data),
				Protocol:       proto,
				Transport:      transport,
				Sources:        srcList,
				IPv6Enabled:    v6Enabled,
				CurrentAddress: curAddr,
				CurrentListen:  curListen,
				AvailableIPv6:  slices.Clone(ni.v6),
				SelectedIPv6:   selectedV6,
				CanEnable:      canEnable,
				CanDisable:     canDisable,
				Issue:          issue,
			})
		}
	}

	return st, nil
}

func summarizeIPv6Bridges(bridges []IPv6Bridge) map[string]any {
	v6Count, v4Count, readyCount := 0, 0, 0
	for _, b := range bridges {
		if b.IPv6Enabled {
			v6Count++
		} else {
			v4Count++
		}
		if b.CanEnable {
			readyCount++
		}
	}
	return map[string]any{
		"total":          len(bridges),
		"ipv6_enabled":   v6Count,
		"ipv4_only":      v4Count,
		"ready_for_ipv6": readyCount,
	}
}

func applyIPv6ToBlockData(data map[string]any, chosenV6 string, sources []IPv6SourceNode, port int) (map[string]any, bool) {
	if data == nil {
		data = map[string]any{}
	}
	// Deep-copy via JSON roundtrip to avoid mutating shared maps unexpectedly.
	raw, _ := json.Marshal(data)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)

	adv, _ := out["advanced"].(map[string]any)
	if adv == nil {
		adv = map[string]any{}
	}
	so, _ := out["sockopt"].(map[string]any)
	if so == nil {
		so = map[string]any{}
	}

	// Preserve original IPv4 settings once so restore is lossless.
	if _, hasBackup := out["axottle_transit_v1"]; !hasBackup {
		backup := map[string]any{
			"address": out["address"],
			"listen":  adv["listen"],
			"v6only":  so["v6only"],
			"port":    adv["port"],
		}
		out["axottle_transit_v1"] = backup
	}
	backup, _ := out["axottle_transit_v1"].(map[string]any)

	// If sendThrough / send_through was pinned to an IPv4 on a single source with IPv6, switch it cleanly.
	if len(sources) == 1 && len(sources[0].IPv6Addresses) > 0 {
		for _, k := range []string{"sendThrough", "send_through"} {
			if cur := strings.TrimSpace(strField(adv, k)); cur != "" && isPublicGlobalV4(cur) {
				if backup != nil {
					bindings, _ := backup["bindings"].(map[string]any)
					if bindings == nil {
						bindings = map[string]any{}
					}
					bindings[k] = map[string]any{"previous": cur, "selected": sources[0].IPv6Addresses[0]}
					backup["bindings"] = bindings
				}
				adv[k] = sources[0].IPv6Addresses[0]
			}
		}
	}

	// Clean up any legacy [::1]:<port> shared-site loopback hack in reality.dest so REALITY targets the real domain.
	if reality, ok := out["reality"].(map[string]any); ok {
		dest := strings.TrimSpace(strField(reality, "dest"))
		if dest == fmt.Sprintf("[::1]:%d", port) || strings.HasPrefix(dest, "[::1]:") {
			if names, ok := reality["serverNames"].([]any); ok && len(names) > 0 {
				if sni, ok := names[0].(string); ok && strings.TrimSpace(sni) != "" {
					reality["dest"] = strings.TrimSpace(sni) + ":443"
				}
			}
		}
	}

	out["address"] = chosenV6
	adv["listen"] = chosenV6
	out["advanced"] = adv
	so["v6only"] = true
	out["sockopt"] = so

	after, _ := json.Marshal(out)
	return out, string(after) != string(raw)
}

func disableIPv6OnBlockData(data map[string]any, nodeInfo *nodeNetInfo, sources []IPv6SourceNode, port int) (map[string]any, bool) {
	if data == nil {
		return data, false
	}
	raw, _ := json.Marshal(data)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)

	adv, _ := out["advanced"].(map[string]any)
	if adv == nil {
		adv = map[string]any{}
	}
	so, _ := out["sockopt"].(map[string]any)
	if so == nil {
		so = map[string]any{}
	}

	if prior, ok := out["axottle_transit_v1"].(map[string]any); ok {
		if v, exists := prior["address"]; !exists || v == nil {
			delete(out, "address")
		} else {
			out["address"] = v
		}
		if v, exists := prior["listen"]; !exists || v == nil {
			delete(adv, "listen")
		} else {
			adv["listen"] = v
		}
		if v, exists := prior["v6only"]; !exists || v == nil {
			delete(so, "v6only")
		} else {
			so["v6only"] = v
		}
		if bindings, ok := prior["bindings"].(map[string]any); ok {
			for _, k := range []string{"sendThrough", "send_through"} {
				if bm, ok := bindings[k].(map[string]any); ok {
					if strField(adv, k) == strField(bm, "selected") {
						if prev := strField(bm, "previous"); prev != "" {
							adv[k] = prev
						} else {
							delete(adv, k)
						}
					}
				}
			}
		}
		delete(out, "axottle_transit_v1")
	}

	// If still pointing to an IPv6 address (manual IPv6 config without backup), move cleanly back to node's IPv4.
	if blockUsesIPv6(out) {
		v4 := ""
		if nodeInfo != nil && len(nodeInfo.v4) > 0 {
			v4 = nodeInfo.v4[0]
		}
		if v4 != "" {
			out["address"] = v4
			adv["listen"] = v4
		} else {
			if strings.Contains(strField(out, "address"), ":") {
				delete(out, "address")
			}
			if strings.Contains(strField(adv, "listen"), ":") {
				delete(adv, "listen")
			}
		}
		delete(so, "v6only")
	}

	// Clear any IPv6 sendThrough back to IPv4 if present.
	for _, k := range []string{"sendThrough", "send_through"} {
		if cur := normalizeIPStr(strField(adv, k)); strings.Contains(cur, ":") {
			if len(sources) == 1 && len(sources[0].IPv4Addresses) > 0 {
				adv[k] = sources[0].IPv4Addresses[0]
			} else {
				delete(adv, k)
			}
		}
	}

	// Also clear any stale [::1] loopback target.
	if reality, ok := out["reality"].(map[string]any); ok {
		dest := strings.TrimSpace(strField(reality, "dest"))
		if dest == fmt.Sprintf("[::1]:%d", port) || strings.HasPrefix(dest, "[::1]:") {
			if names, ok := reality["serverNames"].([]any); ok && len(names) > 0 {
				if sni, ok := names[0].(string); ok && strings.TrimSpace(sni) != "" {
					reality["dest"] = strings.TrimSpace(sni) + ":443"
				}
			}
		}
	}

	out["advanced"] = adv
	if len(so) == 0 {
		delete(out, "sockopt")
	} else {
		out["sockopt"] = so
	}

	after, _ := json.Marshal(out)
	return out, string(after) != string(raw)
}

// handleGetFlowIPv6Cascades serves GET /api/v1/connection-units/{id}/ipv6-cascades.
func (a *APIPlane) handleGetFlowIPv6Cascades(w http.ResponseWriter, r *http.Request, flowID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.view") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	edgeFilter := strings.TrimSpace(r.URL.Query().Get("edge"))
	st, err := a.loadFlowIPv6State(r.Context(), flowID, edgeFilter)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "flow not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to inspect IPv6 cascades"})
		return
	}
	if st.projID == "" || !op.allowsResource(r, st.projID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{
		"flow_id":   st.flowID,
		"flow_name": st.flowName,
		"summary":   summarizeIPv6Bridges(st.bridges),
		"bridges":   st.bridges,
	})
}

// handleUpdateFlowIPv6Cascades serves PUT /api/v1/connection-units/{id}/ipv6-cascades.
func (a *APIPlane) handleUpdateFlowIPv6Cascades(w http.ResponseWriter, r *http.Request, flowID string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.edit") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "permission required"})
		return
	}
	var req struct {
		Mode    string            `json:"mode"` // enable | disable
		EdgeID  string            `json:"edge_id"`
		Keys    []string          `json:"keys"`
		Choices map[string]string `json:"choices"`
	}
	if err := decodeJSONLimit(r, &req, 64<<10); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "некорректный запрос"})
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "enable" && mode != "disable" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "mode должен быть enable или disable"})
		return
	}

	ctx := r.Context()
	st, err := a.loadFlowIPv6State(ctx, flowID, strings.TrimSpace(req.EdgeID))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "flow not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load flow cascades"})
		return
	}
	if st.projID == "" || !op.allowsResource(r, st.projID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project access denied"})
		return
	}

	selectedKeys := map[string]bool{}
	for _, k := range req.Keys {
		if strings.TrimSpace(k) != "" {
			selectedKeys[strings.TrimSpace(k)] = true
		}
	}

	// A CDN entry stores address preferences on the entry in the Flow draft.
	// Never let the legacy bulk endpoint rewrite shared pools for a CDN Flow.
	for _, b := range st.blocks {
		if b.typ == "entry_node" && b.data["cdn_provider"] == "yandex" {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "Настройте IPv4 или IPv6 в черновике CDN-входа. Общий пул не изменён."})
			return
		}
	}
	// Track mutations per flow_block and per node_group.
	flowBlockUpdates := map[string]map[string]any{}
	dirtyGroups := map[string]bool{}
	var errs []string
	updatedCount := 0
	skippedCount := 0

	for _, br := range st.bridges {
		if len(selectedKeys) > 0 && !selectedKeys[br.Key] {
			continue
		}
		// Locate current block map (in pool graph or flow block).
		var targetData map[string]any
		var poolBlockMap map[string]any
		if br.GroupID != "" {
			pg := st.groups[br.GroupID]
			if pg == nil {
				continue
			}
			blocksRaw, _ := pg.graph["blocks"].([]any)
			for _, raw := range blocksRaw {
				bm, ok := raw.(map[string]any)
				if ok && strField(bm, "id") == br.BlockID {
					poolBlockMap = bm
					targetData, _ = bm["data"].(map[string]any)
					break
				}
			}
		} else {
			for _, fb := range st.blocks {
				if fb.id == br.BlockID {
					targetData = fb.data
					break
				}
			}
		}
		if targetData == nil {
			continue
		}

		var nextData map[string]any
		var changed bool
		if mode == "enable" {
			if !br.CanEnable {
				if len(selectedKeys) > 0 && br.Issue != "" {
					errs = append(errs, br.NodeName+": "+br.Issue)
				}
				skippedCount++
				continue
			}
			chosen := strings.TrimSpace(req.Choices[br.Key])
			if chosen != "" {
				if !slices.Contains(br.AvailableIPv6, normalizeIPStr(chosen)) {
					errs = append(errs, br.NodeName+": выбранный IPv6 отсутствует на ноде")
					continue
				}
				chosen = normalizeIPStr(chosen)
			} else {
				chosen = br.SelectedIPv6
				if chosen == "" && len(br.AvailableIPv6) > 0 {
					chosen = br.AvailableIPv6[0]
				}
			}
			if chosen == "" {
				errs = append(errs, br.NodeName+": нет доступного IPv6")
				continue
			}
			nextData, changed = applyIPv6ToBlockData(targetData, chosen, br.Sources, br.Port)
		} else {
			if !br.CanDisable {
				skippedCount++
				continue
			}
			nextData, changed = disableIPv6OnBlockData(targetData, st.nodes[br.NodeID], br.Sources, br.Port)
		}

		if !changed {
			skippedCount++
			continue
		}
		updatedCount++
		if poolBlockMap != nil {
			poolBlockMap["data"] = nextData
			dirtyGroups[br.GroupID] = true
		} else {
			flowBlockUpdates[br.BlockID] = nextData
		}
	}

	if updatedCount == 0 && len(errs) > 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":  strings.Join(errs, " "),
			"errors": errs,
		})
		return
	}

	if updatedCount > 0 {
		tx, err := a.db.BeginTx(ctx, nil)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to begin transaction"})
			return
		}
		defer tx.Rollback()

		if err = saveIPv6Draft(ctx, tx, st, flowBlockUpdates, dirtyGroups); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeJSON(w, 409, map[string]string{"error": "Схема или пул изменились. Обновите редактор."})
			} else {
				storageFailure(w)
			}
			return
		}
		if err := tx.Commit(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to commit IPv6 changes"})
			return
		}
		a.recordAudit(ctx, op, "connection_unit.ipv6_cascades", "connection_unit", flowID, st.flowName,
			fmt.Sprintf("IPv6 каскадов (%s): обновлено %d", mode, updatedCount), true)
	}

	refreshed, err := a.loadFlowIPv6State(ctx, flowID, strings.TrimSpace(req.EdgeID))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to reload IPv6 cascades"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, map[string]any{
		"flow_id":   refreshed.flowID,
		"flow_name": refreshed.flowName,
		"updated":   updatedCount,
		"skipped":   skippedCount,
		"errors":    errs,
		"summary":   summarizeIPv6Bridges(refreshed.bridges),
		"bridges":   refreshed.bridges,
	})
}

// Apply bulk edits to the exact draft that was inspected. Keep the version
// snapshot identical to the graph so discard and rollback use the same data.
func saveIPv6Draft(ctx context.Context, tx *sql.Tx, st *flowIPv6State, changes map[string]map[string]any, groups map[string]bool) error {
	var locked string
	if err := tx.QueryRowContext(ctx, `SELECT g.id FROM connection_bundles b JOIN flow_graphs g ON g.bundle_id=b.id AND g.version_id=b.draft_version_id
 WHERE b.id=$1 AND b.project_id=$2 AND g.id=$3 AND g.version_id=$4 AND g.updated_at=$5 AND g.version_id IS DISTINCT FROM b.active_version_id FOR UPDATE OF b,g`, st.flowID, st.projID, st.graphID, st.draftID, st.graphUpdated).Scan(&locked); err != nil {
		return err
	}
	gids := make([]string, 0, len(groups))
	for id := range groups {
		gids = append(gids, id)
	}
	slices.Sort(gids)
	for _, id := range gids {
		pg := st.groups[id]
		raw, err := json.Marshal(pg.graph)
		if err != nil {
			return err
		}
		if err = tx.QueryRowContext(ctx, `UPDATE node_groups SET graph_json=$1,updated_at=greatest(clock_timestamp(),updated_at+interval '1 microsecond') WHERE id=$2 AND project_id=$3 AND updated_at=$4 RETURNING id`, raw, id, st.projID, pg.updated).Scan(&locked); err != nil {
			return err
		}
	}
	if len(changes) > 0 {
		for i, b := range st.graphBlocks {
			if data, ok := changes[b.ID]; ok {
				st.graphBlocks[i].Data = data
			}
		}
		if err := normalizeGraph(st.graphBlocks, st.graphEdges); err != nil {
			return err
		}
		if err := replaceDraft(ctx, tx, st.projID, st.flowID, st.graphID, st.graphBlocks, st.graphEdges); err != nil {
			return err
		}
		snap, err := json.Marshal(map[string]any{"layout": st.layout, "blocks": st.graphBlocks, "edges": st.graphEdges, "relay_graph_version": 1})
		if err != nil {
			return err
		}
		if err = tx.QueryRowContext(ctx, `UPDATE connection_bundle_versions SET graph_snapshot_json=$1 WHERE id=$2 AND bundle_id=$3 RETURNING id`, snap, st.draftID, st.flowID).Scan(&locked); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE flow_graphs SET updated_at=greatest(clock_timestamp(),updated_at+interval '1 microsecond') WHERE id=$1`, st.graphID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE connection_bundles SET status=CASE WHEN status='applied' THEN 'ready_to_apply' ELSE status END,work_state='dirty',updated_at=clock_timestamp() WHERE id=$1`, st.flowID)
	return err
}
