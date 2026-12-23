package flowtools

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// ---------- UFW status inspection & auto-open ----------

type ufwRuleRow struct {
	To     string `json:"to"`
	From   string `json:"from"`
	Action string `json:"action"`
}

func isPortOpenInUFW(ctx context.Context, db *sql.DB, nodeID string, port int, sourceIPs []string) bool {
	if db == nil || nodeID == "" || port <= 0 {
		return false
	}
	qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var raw string
	err := db.QueryRowContext(qctx, `
		SELECT result_json::text
		FROM agent_tasks
		WHERE node_id=$1 AND kind='ufw.status' AND status='succeeded' AND result_json IS NOT NULL
		ORDER BY created_at DESC LIMIT 1`, nodeID,
	).Scan(&raw)
	if err != nil || raw == "" {
		return false
	}
	var status struct {
		Enabled *bool        `json:"enabled"`
		Active  *bool        `json:"active"`
		Rules   []ufwRuleRow `json:"rules"`
	}
	if json.Unmarshal([]byte(raw), &status) != nil {
		return false
	}
	if (status.Enabled != nil && !*status.Enabled) || (status.Active != nil && !*status.Active) {
		return true
	}
	return ufwRulesAllowPort(status.Rules, port, sourceIPs)
}

func ufwRulesAllowPort(rules []ufwRuleRow, port int, sourceIPs []string) bool {
	wantPort := fmt.Sprintf("%d/tcp", port)
	var sources []netip.Addr
	for _, s := range sourceIPs {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if ip, err := netip.ParseAddr(s); err == nil {
			sources = append(sources, ip.Unmap())
		}
	}
	allowAnyV4 := false
	allowAnyV6 := false
	allowedIPs := map[netip.Addr]bool{}
	for _, r := range rules {
		if !strings.EqualFold(strings.TrimSpace(r.Action), "ALLOW IN") {
			continue
		}
		toRaw := strings.TrimSpace(r.To)
		fromRaw := strings.TrimSpace(r.From)
		isV6 := strings.HasSuffix(toRaw, "(v6)") || strings.HasSuffix(fromRaw, "(v6)")
		toClean := strings.TrimSpace(strings.TrimSuffix(toRaw, "(v6)"))
		fromClean := strings.TrimSpace(strings.TrimSuffix(fromRaw, "(v6)"))
		fields := strings.Fields(toClean)
		if len(fields) == 0 {
			continue
		}
		portField := fields[len(fields)-1]
		if portField != wantPort && portField != fmt.Sprintf("%d", port) {
			continue
		}
		if strings.EqualFold(fromClean, "Anywhere") {
			if isV6 {
				allowAnyV6 = true
			} else {
				allowAnyV4 = true
			}
			continue
		}
		if ip := ufwHost(fromClean); ip.IsValid() {
			allowedIPs[ip.Unmap()] = true
		}
	}
	if len(sources) == 0 {
		return allowAnyV4 || allowAnyV6 || len(allowedIPs) > 0
	}
	for _, src := range sources {
		if allowedIPs[src] {
			return true
		}
		if src.Is4() && allowAnyV4 {
			return true
		}
		if src.Is6() && allowAnyV6 {
			return true
		}
	}
	return false
}

func isPortOpenAnywhereInUFW(ctx context.Context, db *sql.DB, nodeID string, port int) bool {
	if db == nil || nodeID == "" || port <= 0 {
		return false
	}
	qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var raw string
	err := db.QueryRowContext(qctx, `
		SELECT result_json::text
		FROM agent_tasks
		WHERE node_id=$1 AND kind='ufw.status' AND status='succeeded' AND result_json IS NOT NULL
		ORDER BY created_at DESC LIMIT 1`, nodeID,
	).Scan(&raw)
	if err != nil || raw == "" {
		return false
	}
	var status struct {
		Enabled *bool        `json:"enabled"`
		Active  *bool        `json:"active"`
		Rules   []ufwRuleRow `json:"rules"`
	}
	if json.Unmarshal([]byte(raw), &status) != nil {
		return false
	}
	if (status.Enabled != nil && !*status.Enabled) || (status.Active != nil && !*status.Active) {
		return true
	}
	wantPort := fmt.Sprintf("%d/tcp", port)
	for _, r := range status.Rules {
		if !strings.EqualFold(strings.TrimSpace(r.Action), "ALLOW IN") {
			continue
		}
		toRaw := strings.TrimSpace(r.To)
		fromRaw := strings.TrimSpace(r.From)
		if strings.HasSuffix(toRaw, "(v6)") || strings.HasSuffix(fromRaw, "(v6)") {
			continue
		}
		fields := strings.Fields(toRaw)
		if len(fields) == 0 {
			continue
		}
		portField := fields[len(fields)-1]
		if (portField == wantPort || portField == fmt.Sprintf("%d", port)) && strings.EqualFold(fromRaw, "Anywhere") {
			return true
		}
	}
	return false
}

func (s *LocalReality) ensureSharedTransitUFW(r *http.Request, read Reader, entryProfile *compiledProfile, entryOutbounds []any, bindings map[string]map[string]string, nodes map[string]nodeMeta, openAnywhere bool) error {
	if s == nil || s.Database == nil || entryProfile == nil {
		return nil
	}
	ctx := r.Context()
	type targetPair struct {
		nodeID string
		port   int
	}
	need := map[targetPair][]string{}
	for _, item := range entryOutbounds {
		o, ok := item.(map[string]any)
		if !ok {
			continue
		}
		tag, _ := o["tag"].(string)
		nids := entryProfile.OutboundNodeIDs[tag]
		if len(nids) == 0 {
			continue
		}
		settings, _ := o["settings"].(map[string]any)
		vnextList, _ := settings["vnext"].([]any)
		if len(vnextList) == 0 {
			continue
		}
		vnext, _ := vnextList[0].(map[string]any)
		port := intVal(vnext["port"])
		if port <= 0 {
			continue
		}
		for _, tid := range nids {
			key := targetPair{nodeID: tid, port: port}
			srcs := []string{}
			for _, id := range entryProfile.NodeIDs {
				ip := firstNonEmpty(bindings[id][tag], stringVal(o["sendThrough"]), nodes[id].IP)
				if ip != "" {
					srcs = append(srcs, ip)
				}
			}
			for _, ip := range srcs {
				if !slices.Contains(need[key], ip) {
					need[key] = append(need[key], ip)
				}
			}
		}
	}

	for pair, srcs := range need {
		nm := nodes[pair.nodeID]
		if openAnywhere {
			if isPortOpenAnywhereInUFW(ctx, s.Database, pair.nodeID, pair.port) {
				continue
			}
			if s.PostTask == nil {
				continue
			}
			g := cascadeGrant{Node: pair.nodeID, Name: nm.Name, Port: pair.port}
			payload := map[string]any{
				"action":             "allow_port",
				"direction":          "in",
				"protocol":           "tcp",
				"port":               pair.port,
				"source":             "any",
				"destination":        "any",
				"protected_ports":    []int{22},
				"confirmed":          true,
				"enhanced_confirmed": false,
			}
			if err := s.ufwTask(r, read, g, "apply_rule", payload, nil); err != nil {
				log.Printf("shared-transit ufw auto-open-any warning on %s (%d/tcp): %v", nm.Name, pair.port, err)
			}
			continue
		}
		if s.PostTask == nil || len(srcs) == 0 {
			continue
		}
		// Open port on transit node for each source IP via agent ufw.apply_rule.
		for _, src := range srcs {
			if isPortOpenInUFW(ctx, s.Database, pair.nodeID, pair.port, []string{src}) {
				continue
			}
			ip, err := netip.ParseAddr(strings.TrimSpace(src))
			if err != nil || !ip.IsGlobalUnicast() || ip.IsPrivate() {
				continue
			}
			g := cascadeGrant{
				Node: pair.nodeID,
				Name: nm.Name,
				Port: pair.port,
			}
			payload := map[string]any{
				"action":             "allow_port",
				"direction":          "in",
				"protocol":           "tcp",
				"port":               pair.port,
				"source":             ip.String(),
				"protected_ports":    []int{22},
				"confirmed":          true,
				"enhanced_confirmed": false,
			}
			if err := s.ufwTask(r, read, g, "apply_rule", payload, nil); err != nil {
				log.Printf("shared-transit ufw auto-open warning on %s (%s -> %d/tcp): %v", nm.Name, ip, pair.port, err)
			}
		}
	}
	return nil
}

// ---------- Per-Exit-Node Remnawave Configurator ----------

type pushedExitRow struct {
	NodeID       string
	RemnaNodeID  string
	ProfileUUID  string
	ProfileName  string
	FragmentJSON json.RawMessage
	InboundTags  []string
	OutboundTags []string
}

func pickEntryInboundTag(entryProfile *compiledProfile, nodeID string) (string, bool) {
	if entryProfile == nil {
		return "", false
	}
	rawInbounds, _ := entryProfile.Body["inbounds"].([]any)
	for _, item := range rawInbounds {
		if m, ok := item.(map[string]any); ok {
			tag, _ := m["tag"].(string)
			if slices.Contains(entryProfile.InboundNodeIDs[tag], nodeID) {
				return tag, true
			}
		}
	}
	return "", false
}

func (c *remnawaveClient) listAllProfileInboundTags(ctx context.Context, excludeProfileUUID string) (map[string]bool, error) {
	var res struct {
		ConfigProfiles []struct {
			UUID     string            `json:"uuid"`
			Name     string            `json:"name"`
			Inbounds []remnaInboundRef `json:"inbounds"`
		} `json:"configProfiles"`
	}
	if err := c.call(ctx, http.MethodGet, "/config-profiles", nil, &res); err != nil {
		return nil, err
	}
	tags := map[string]bool{}
	for _, p := range res.ConfigProfiles {
		if excludeProfileUUID != "" && p.UUID == excludeProfileUUID {
			continue
		}
		for _, in := range p.Inbounds {
			if in.Tag != "" {
				tags[in.Tag] = true
			}
		}
	}
	return tags, nil
}

func profileContainsInboundTag(cfg map[string]any, tag string) bool {
	if cfg == nil || tag == "" {
		return false
	}
	for _, item := range sliceAny(cfg["inbounds"]) {
		if m, ok := item.(map[string]any); ok && stringVal(m["tag"]) == tag {
			return true
		}
	}
	return false
}

func uniqueInboundTag(base string, used map[string]bool) string {
	if !used[base] {
		return base
	}
	for i := 2; i < 1000; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if !used[cand] {
			return cand
		}
	}
	return base + "-x"
}

func isAxottleExitProfileName(name string) bool {
	return strings.HasPrefix(name, "axottle-exit-") ||
		(strings.HasPrefix(name, "axottle-cu-") && strings.HasSuffix(name, "-transit"))
}

func isAxottleManagedProfileName(name string) bool {
	return isAxottleEntryProfileName(name) || isAxottleExitProfileName(name)
}

func isExitManagedInboundTag(tag string) bool {
	return strings.HasPrefix(tag, "exit-") || strings.HasPrefix(tag, "transit-")
}

func isLoopbackListen(listen string) bool {
	l := normalizeListen(listen)
	ip, err := netip.ParseAddr(l)
	return err == nil && ip.IsLoopback()
}

// resolveExternalPortByChain maps every inbound tag in a profile to its
// externally reachable TCP port by walking REALITY loopback target chains
// (e.g. ::2053 -> 127.0.0.1:12053 -> 127.0.0.1:12054 all map to 2053).
func resolveExternalPortByChain(inbounds []map[string]any) map[string]int {
	out := make(map[string]int, len(inbounds))
	loopByPort := map[int]map[string]any{}
	var outer []map[string]any
	for _, in := range inbounds {
		if in == nil {
			continue
		}
		tag := stringVal(in["tag"])
		p := intVal(in["port"])
		if isLoopbackListen(stringVal(in["listen"])) {
			if p > 0 {
				loopByPort[p] = in
			}
		} else {
			if tag != "" && p > 0 {
				out[tag] = p
			}
			outer = append(outer, in)
		}
	}
	for _, root := range outer {
		extPort := intVal(root["port"])
		if extPort <= 0 {
			continue
		}
		cur := root
		visited := map[string]bool{stringVal(root["tag"]): true}
		for steps := 0; steps < 32; steps++ {
			ap, isLoop := parseLoopbackAddrPort(realityTargetOf(cur))
			if !isLoop {
				break
			}
			next, ok := loopByPort[int(ap.Port())]
			if !ok {
				break
			}
			nt := stringVal(next["tag"])
			if visited[nt] {
				break
			}
			visited[nt] = true
			if nt != "" {
				out[nt] = extPort
			}
			cur = next
		}
	}
	for _, in := range inbounds {
		tag := stringVal(in["tag"])
		if tag != "" && out[tag] == 0 {
			out[tag] = externalPortOfExitInbound(in)
		}
	}
	return out
}

// chainEntryInboundOntoPort appends a new entry-* inbound to the tail of an
// existing external port's REALITY chain (e.g. PO-1 ::2053 -> 127.0.0.1:12053 ->
// 127.0.0.1:12054 -> po1.surverssss.pro:443) without modifying any exit-* keys
// or colliding with nginx on :443.
func chainEntryInboundOntoPort(finalInbounds *[]map[string]any, entryIn map[string]any, extPort int, nodeDomain string) {
	inbounds := *finalInbounds
	usedLoopPorts := map[int]bool{}
	loopByPort := map[int]map[string]any{}
	var root map[string]any
	for _, in := range inbounds {
		p := intVal(in["port"])
		if isLoopbackListen(stringVal(in["listen"])) {
			if p > 0 {
				usedLoopPorts[p] = true
				loopByPort[p] = in
			}
		} else if p == extPort && root == nil {
			root = in
		}
	}
	if root == nil {
		entryIn["listen"] = "0.0.0.0"
		entryIn["port"] = extPort
		*finalInbounds = append(*finalInbounds, entryIn)
		return
	}
	// Walk from root to the tail of extPort's REALITY chain.
	tail := root
	visited := map[string]bool{stringVal(root["tag"]): true}
	for steps := 0; steps < 32; steps++ {
		ap, isLoop := parseLoopbackAddrPort(realityTargetOf(tail))
		if !isLoop {
			break
		}
		next, ok := loopByPort[int(ap.Port())]
		if !ok {
			break
		}
		nt := stringVal(next["tag"])
		if visited[nt] {
			break
		}
		visited[nt] = true
		tail = next
	}
	chainPort := 10000 + extPort
	for usedLoopPorts[chainPort] {
		chainPort++
	}
	fallbackTarget := realityTargetOf(tail)
	if fallbackTarget == "" {
		if nodeDomain != "" {
			fallbackTarget = nodeDomain + ":443"
		} else {
			fallbackTarget = realityTargetOf(entryIn)
		}
	}
	setRealityTarget(tail, fmt.Sprintf("127.0.0.1:%d", chainPort))
	entryIn["listen"] = "127.0.0.1"
	entryIn["port"] = chainPort
	clearV6Only(entryIn)
	if fallbackTarget != "" {
		setRealityTarget(entryIn, fallbackTarget)
	}
	*finalInbounds = append(*finalInbounds, entryIn)
}

func pickExistingXrayExternalPort(cfg map[string]any) int {
	if cfg == nil {
		return 0
	}
	firstAny := 0
	for _, item := range sliceAny(cfg["inbounds"]) {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		p := intVal(m["port"])
		if p <= 0 || udpInbound(m) || isLoopbackListen(stringVal(m["listen"])) {
			continue
		}
		if isExitManagedInboundTag(stringVal(m["tag"])) {
			return p
		}
		if firstAny == 0 {
			firstAny = p
		}
	}
	return firstAny
}

func portIsSelfStealTargetInConfig(cfg map[string]any, nm nodeMeta, port int) bool {
	if cfg == nil || port <= 0 {
		return false
	}
	portSuffix := fmt.Sprintf(":%d", port)
	hasListenerOnPort := false
	hasTargetOnPort := false
	for _, item := range sliceAny(cfg["inbounds"]) {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if intVal(m["port"]) == port && !isLoopbackListen(stringVal(m["listen"])) {
			hasListenerOnPort = true
		}
		tgt := strings.TrimSpace(realityTargetOf(m))
		if tgt == "" || !strings.HasSuffix(tgt, portSuffix) {
			continue
		}
		host, _, err := net.SplitHostPort(tgt)
		if err != nil {
			continue
		}
		host = strings.TrimSpace(host)
		if strings.EqualFold(host, "localhost") || host == "127.0.0.1" || host == "::1" ||
			(nm.Domain != "" && strings.EqualFold(host, nm.Domain)) ||
			(nm.IP != "" && host == nm.IP) {
			hasTargetOnPort = true
		}
	}
	return hasTargetOnPort && !hasListenerOnPort
}

type portInspectState struct {
	Free            bool
	OwnedByXray     bool
	OccupiedByOther bool
}

func (s *LocalReality) inspectNodePorts(r *http.Request, read Reader, nodeID string, ports []int) map[int]portInspectState {
	return s.inspectPorts(r, read, nodeID, ports, "tcp")
}
func (s *LocalReality) inspectPorts(r *http.Request, read Reader, nodeID string, ports []int, protocol string) map[int]portInspectState {
	out := map[int]portInspectState{}
	if s == nil || s.PostTask == nil || !identifier.MatchString(nodeID) || len(ports) == 0 {
		return out
	}
	seen := map[int]bool{}
	targets := make([]map[string]any, 0, len(ports))
	for _, p := range ports {
		if p > 0 && !seen[p] {
			seen[p] = true
			targets = append(targets, map[string]any{"port": p, "protocol": protocol})
		}
	}
	if len(targets) == 0 {
		return out
	}
	timeout := 6 * time.Second
	if protocol == "udp" {
		timeout = 25 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	req := r.WithContext(ctx)
	path := "/api/v1/nodes/" + nodeID + "/agent/tasks"
	var t firewallTask
	code := s.PostTask(req, path, map[string]any{"kind": "listener.inspect", "payload": map[string]any{"targets": targets}}, &t)
	if code < 200 || code >= 300 || !identifier.MatchString(t.ID) {
		return out
	}
	id := t.ID
	delay := 150 * time.Millisecond
	for {
		if t.Status == "succeeded" && len(t.Result) > 0 {
			var res struct {
				Targets []struct {
					Port      int    `json:"port"`
					Protocol  string `json:"protocol"`
					Supported bool   `json:"supported"`
					Free      *bool  `json:"free"`
					Owners    []struct {
						Process string `json:"process"`
						Exe     string `json:"exe"`
					} `json:"owners"`
				} `json:"targets"`
			}
			if json.Unmarshal(t.Result, &res) == nil {
				for _, item := range res.Targets {
					if !seen[item.Port] || item.Free == nil || (item.Protocol != "" && item.Protocol != protocol) ||
						(protocol == "udp" && (item.Protocol != "udp" || !item.Supported || t.Node != nodeID || t.Kind != "listener.inspect" || (*item.Free && len(item.Owners) != 0))) {
						continue
					}
					st := portInspectState{Free: *item.Free}
					if !*item.Free {
						for _, own := range item.Owners {
							pLow := strings.ToLower(own.Process)
							eLow := strings.ToLower(own.Exe)
							if strings.Contains(pLow, "xray") || strings.Contains(pLow, "rw-core") || strings.Contains(eLow, "xray") {
								st.OwnedByXray = true
							} else {
								st.OccupiedByOther = true
							}
						}
						if !st.OwnedByXray || st.OccupiedByOther {
							st.OwnedByXray = false
							st.OccupiedByOther = true
						}
					}
					out[item.Port] = st
				}
			}
			return out
		}
		switch t.Status {
		case "queued", "leased", "running", "pending", "sent", "dispatched", "in_progress", "assigned", "processing", "claimed":
		default:
			return out
		}
		select {
		case <-ctx.Done():
			return out
		case <-time.After(delay):
		}
		if delay < 600*time.Millisecond {
			delay *= 2
		}
		var latest firewallTask
		if c := read(req, path+"/"+id, &latest); c != http.StatusOK || latest.ID != id {
			return out
		}
		t = latest
	}
}

var alternateEntryPorts = [...]int{2053, 8443, 9443, 2083, 2087, 2096}

func intendedEntryPort(inbound map[string]any, draft int) int {
	if draft > 0 {
		return draft
	}
	if port := intVal(inbound["port"]); port > 0 {
		return port
	}
	return 443
}

// Older plans without advanced.port retain automatic allocation. When a
// specific listener is requested, an alternative requires a new reviewed plan.
func requestedPortConflict(want, available int, protocol string, n nodeMeta, block string) map[string]any {
	if want <= 0 || want == available {
		return nil
	}
	msg := fmt.Sprintf("%s · %s/%d занят. Выберите другой порт в свойствах входа и заново проверьте план.", n.Name, protocol, want)
	return map[string]any{"code": "flow.entry_port_conflict", "field": "advanced.port", "message": msg,
		"node_id": n.ID, "block_id": block, "port": want}
}

func resolveSafeEntryPort(desiredPort int, liveCfg map[string]any, nm nodeMeta, inspected map[int]portInspectState) (int, string) {
	occupiedByNonXray := portIsSelfStealTargetInConfig(liveCfg, nm, desiredPort)
	if st, ok := inspected[desiredPort]; ok {
		if st.OccupiedByOther {
			occupiedByNonXray = true
		} else if st.OwnedByXray || st.Free {
			occupiedByNonXray = false
		}
	}
	if !occupiedByNonXray {
		return desiredPort, ""
	}
	// Priority 1: reuse an existing external Xray port on this node (e.g. 2053 from axottle-exit-<NODE>).
	if existingXrayPort := pickExistingXrayExternalPort(liveCfg); existingXrayPort > 0 && existingXrayPort != desiredPort {
		if st, ok := inspected[existingXrayPort]; !ok || !st.OccupiedByOther {
			return existingXrayPort, "reused_existing_xray_port"
		}
	}
	// Priority 2: pick the first free (or Xray-owned) candidate port reported by listener.inspect.
	for _, cand := range alternateEntryPorts {
		if cand == desiredPort {
			continue
		}
		if st, ok := inspected[cand]; ok && (st.Free || st.OwnedByXray) {
			return cand, "avoided_occupied_port"
		}
	}
	return 0, "no_available_entry_port"
}

func (s *LocalReality) ensureEntryPortUFW(r *http.Request, read Reader, nodeID string, nm nodeMeta, port int) {
	if s == nil || s.Database == nil || s.PostTask == nil || port <= 0 {
		return
	}
	if isPortOpenAnywhereInUFW(r.Context(), s.Database, nodeID, port) {
		return
	}
	g := cascadeGrant{Node: nodeID, Name: nm.Name, Port: port}
	payload := map[string]any{
		"action":             "allow_port",
		"direction":          "in",
		"protocol":           "tcp",
		"port":               port,
		"source":             "any",
		"destination":        "any",
		"protected_ports":    []int{22},
		"confirmed":          true,
		"enhanced_confirmed": false,
	}
	if err := s.ufwTask(r, read, g, "apply_rule", payload, nil); err != nil {
		log.Printf("shared-transit entry ufw auto-open warning on %s (%d/tcp): %v", nm.Name, port, err)
	}
}

func isAxottleEntryProfileName(name string) bool {
	return strings.HasPrefix(name, "axottle-entry-") ||
		(strings.HasPrefix(name, "axottle-cu-") && strings.HasSuffix(name, "-entry"))
}

func sanitizeProfileSuffix(name, fallbackID string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return shortIDPrefix(fallbackID)
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' || r == '.' {
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return shortIDPrefix(fallbackID)
	}
	if len(out) > 32 {
		out = out[:32]
	}
	return out
}
