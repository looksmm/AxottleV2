package flowtools

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Capture the old identity before the per-node contribution is replaced.
// A successful publication is required before any of these can be retired.
type priorWebEntry struct {
	Node, Profile, Inbound, Tag, Flow, Source string
	Listener                                  map[string]any
}

func previousWebEntries(ctx context.Context, db *sql.DB, project, conn, flow string, next []pushedEntry) ([]priorWebEntry, error) {
	rows, err := db.QueryContext(ctx, `SELECT c.node_id,r.resource_id,coalesce(r.metadata_json->>'inbound_uuid',h.metadata_json->>'inbound_uuid',''),
  coalesce(r.metadata_json->>'inbound_block',''),c.body_fragment_json->'inbounds'->0, v.graph_snapshot_json->'blocks'
 FROM connection_bundles b JOIN node_config_contributions c ON c.bundle_id=b.id AND c.version_id=b.active_version_id
 JOIN connection_bundle_versions v ON v.bundle_id=b.id AND v.id=c.version_id
 JOIN flow_generated_resources r ON r.bundle_id=b.id AND r.version_id=c.version_id AND r.resource_type='remnawave_config_profile'
 AND r.ownership='managed_by_flow_builder' AND r.metadata_json->>'node_id'=c.node_id AND r.metadata_json->>'role'='entry' AND r.metadata_json->>'connection_id'=$2
 LEFT JOIN flow_generated_resources h ON h.bundle_id=b.id AND h.version_id=c.version_id AND h.resource_type='remnawave_host'
 AND h.ownership='managed_by_flow_builder' AND h.metadata_json->>'node_id'=c.node_id AND h.metadata_json->>'profile_uuid'=r.resource_id AND h.metadata_json->>'connection_id'=$2
 WHERE b.project_id=$1 AND b.id=$3 AND c.status='active' AND c.profile_role='entry'
 AND c.body_fragment_json#>>'{inbounds,0,streamSettings,network}'='ws'`, project, conn, flow)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var old []priorWebEntry
	for rows.Next() {
		var raw, graph []byte
		prior := priorWebEntry{Flow: flow}
		if err := rows.Scan(&prior.Node, &prior.Profile, &prior.Inbound, &prior.Source, &raw, &graph); err != nil {
			return nil, err
		}
		var blocks []dcBlock
		if json.Unmarshal(raw, &prior.Listener) != nil || json.Unmarshal(graph, &blocks) != nil {
			return nil, errUnsafeRemoval
		}
		prior.Tag = stringVal(prior.Listener["tag"])
		if slices.ContainsFunc(next, func(n pushedEntry) bool {
			return n.InboundUUID == prior.Inbound || n.ProfileUUID == prior.Profile && n.InboundTag == prior.Tag
		}) {
			continue
		}
		if !remnaUUID.MatchString(prior.Profile) || !remnaUUID.MatchString(prior.Inbound) || !prior.generatedBy(blocks) {
			return nil, errUnsafeRemoval
		}
		old = append(old, prior)
	}
	return old, rows.Err()
}

func (p priorWebEntry) generatedBy(blocks []dcBlock) bool {
	for _, b := range blocks {
		id := b.ID
		switch {
		case b.Type == "entry_node" && b.Data["transport"] == "ws" && slices.Contains(sliceStrings(b.Data["assigned_node_ids"]), p.Node):
			if p.Source != "" && p.Source != id {
				continue
			}
		case b.Type == "transit_node" && b.Data["pool_transport"] == "ws_tls":
			member, ok := strings.CutPrefix(p.Source, id+"/pool/")
			if !ok {
				continue
			}
			key, node, ok := strings.Cut(member, "/")
			if !ok || key == "" || node != p.Node {
				continue
			}
			id = p.Source
		default:
			continue
		}
		base := "entry-" + dcPrefix12(id) + "-" + dcShortHash(p.Flow, id) + "-ws"
		if p.Tag == base {
			return true
		}
		if suffix, ok := strings.CutPrefix(p.Tag, base+"-"); ok {
			v, err := strconv.Atoi(suffix)
			if err == nil && v >= 2 && v <= 999 && strconv.Itoa(v) == suffix {
				return true
			}
		}
	}
	return false
}

// Only the exact saved listener and rules specific to that tag may go.
// Outbounds, balancers, attributes of other listeners and shared rules survive.
func (p priorWebEntry) strip(live map[string]any) (map[string]any, bool) {
	if _, ok := wsStream(p.Listener); !ok || p.Tag == "" || p.Listener["tag"] != p.Tag {
		return nil, false
	}
	cfg := cloneMap(live)
	var kept []any
	found := false
	for _, item := range sliceAny(cfg["inbounds"]) {
		b := cloneMap(item)
		if b["tag"] != p.Tag {
			kept = append(kept, item)
			continue
		}
		if found || !reflect.DeepEqual(b, p.Listener) {
			return nil, false
		}
		found = true
	}
	if !found || len(kept) == 0 {
		return nil, false
	}
	cfg["inbounds"] = kept
	routing, _ := cfg["routing"].(map[string]any)
	if routing == nil {
		return nil, false
	}
	existing, ok := routing["rules"].([]any)
	if !ok {
		return nil, false
	}
	rules := []any{}
	for _, raw := range existing {
		r := cloneMap(raw)
		tags := sliceStrings(r["inboundTag"])
		if !slices.Contains(tags, p.Tag) {
			rules = append(rules, raw)
			continue
		}
		if len(tags) != 1 || len(sliceAny(r["inboundTag"])) != 1 || r["type"] != "field" {
			return nil, false
		}
		v := stringVal(r["vlessRoute"])
		if v != strconv.Itoa(flowVlessRouteID(p.Flow)) {
			return nil, false
		}
	}
	routing["rules"] = rules
	body, err := json.Marshal(cfg)
	if err != nil || strings.Contains(string(body), strconv.Quote(p.Tag)) {
		return nil, false
	}
	return cfg, true
}

func (p priorWebEntry) unused(ctx context.Context, db *sql.DB, rw *remnawaveClient, remote string) bool {
	var referenced bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM node_config_contributions WHERE node_id=$1 AND status='active' AND inbound_tags_json ? $2)`, p.Node, p.Tag).Scan(&referenced); err != nil || referenced {
		return false
	}
	hosts, e := rw.listHosts(ctx)
	if e != nil || hosts == nil {
		return false
	}
	for _, h := range hosts {
		if h.Inbound.InboundUUID == p.Inbound || h.Inbound.InboundUUID == "" {
			return false
		}
	}
	var squads struct {
		InternalSquads []struct{ Inbounds []remnaInboundRef }
	}
	if rw.call(ctx, "GET", "/internal-squads", nil, &squads) != nil || squads.InternalSquads == nil {
		return false
	}
	for _, s := range squads.InternalSquads {
		if s.Inbounds == nil {
			return false
		}
		for _, in := range s.Inbounds {
			if in.UUID == "" || in.UUID == p.Inbound {
				return false
			}
		}
	}
	var nodes []remnaNode
	if rw.call(ctx, "GET", "/nodes", nil, &nodes) != nil {
		return false
	}
	found := false
	for _, n := range nodes {
		if n.UUID == "" {
			return false
		}
		if n.ConfigProfile.ActiveConfigProfileUUID != p.Profile {
			continue
		}
		if n.UUID != remote || found {
			return false
		}
		found = true
	}
	return found
}

func (p priorWebEntry) retire(ctx context.Context, db *sql.DB, rw *remnawaveClient, node nodeMeta) bool {
	if node.ID != p.Node || !remnaUUID.MatchString(node.RemnawaveNodeID) {
		return false
	}
	n, e := rw.boundNode(ctx, node)
	if e != nil || n.ConfigProfile.ActiveConfigProfileUUID != p.Profile || !p.unused(ctx, db, rw, n.UUID) {
		return false
	}
	old, e := rw.getConfigProfile(ctx, p.Profile)
	if e != nil || old.UUID != p.Profile || !isAxottleManagedProfileName(old.Name) || findInboundUUID(old.Inbounds, p.Tag) != p.Inbound {
		return false
	}
	cleaned, ok := p.strip(old.Config)
	if !ok {
		return false
	}
	// A published subscription may still reach an active listener via external DNS.
	// Never detach it on the basis of panel metadata alone.
	keep := inboundIDs(n)
	if len(keep) == 0 || slices.Contains(keep, p.Inbound) {
		return false
	}
	current, e := rw.boundNode(ctx, node)
	if e != nil || current.ConfigProfile.ActiveConfigProfileUUID != p.Profile || !slices.Equal(inboundIDs(current), keep) {
		return false
	}
	if !p.unused(ctx, db, rw, n.UUID) {
		return false
	}
	latest, e := rw.getConfigProfile(ctx, p.Profile)
	if e != nil || !reflect.DeepEqual(latest, old) {
		return false
	}
	if _, e = rw.patchConfigProfile(ctx, p.Profile, cleaned); e != nil {
		return false
	}
	after, e := rw.getConfigProfile(ctx, p.Profile)
	if e != nil || !reflect.DeepEqual(after.Config, cleaned) || findInboundUUID(after.Inbounds, p.Tag) != "" {
		return false
	}
	current, e = rw.boundNode(ctx, node)
	return e == nil && current.ConfigProfile.ActiveConfigProfileUUID == p.Profile && slices.Equal(inboundIDs(current), keep)
}

func retireWebEntries(ctx context.Context, db *sql.DB, rw *remnawaveClient, nodes map[string]nodeMeta, old []priorWebEntry, problem error) []string {
	if problem != nil {
		return []string{"Проверьте прежние входы WebSocket. Не удалось подтвердить их принадлежность Flow."}
	}
	if len(old) == 0 {
		return nil
	}
	limited, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	var notes []string
	for _, p := range old {
		n := nodes[p.Node]
		if p.retire(limited, db, rw, n) {
			notes = append(notes, fmt.Sprintf("%s · прежний вход WebSocket удалён.", n.Name))
		} else {
			notes = append(notes, fmt.Sprintf("%s · проверьте прежний вход WebSocket. Он ещё используется или не удалось подтвердить безопасное удаление.", n.Name))
		}
	}
	return notes
}
