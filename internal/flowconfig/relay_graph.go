package flowconfig

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	"github.com/looksmm/AxottleV2/internal/tcprelay"
)

type GraphBlock struct {
	ID        string         `json:"id"`
	BundleID  string         `json:"bundle_id,omitempty"`
	GraphID   string         `json:"graph_id,omitempty"`
	Type      string         `json:"type"`
	PositionX float64        `json:"position_x"`
	PositionY float64        `json:"position_y"`
	Status    string         `json:"status"`
	Data      map[string]any `json:"data"`
}

type GraphEdge struct {
	ID            string         `json:"id"`
	BundleID      string         `json:"bundle_id,omitempty"`
	GraphID       string         `json:"graph_id,omitempty"`
	SourceBlockID string         `json:"source_block_id"`
	TargetBlockID string         `json:"target_block_id"`
	EdgeType      string         `json:"edge_type"`
	Priority      int            `json:"priority"`
	Condition     map[string]any `json:"condition"`
}

const RelayBlock = "tcp_relay"

// A path selects a registered listener. Addresses, ports, credentials and
// server names are never supplied by a canvas block.
type RelayPath struct {
	Block   string           `json:"block_id"`
	Gateway string           `json:"gateway_block_id"`
	Entry   string           `json:"entry_block_id"`
	Target  string           `json:"target_id"`
	Relay   string           `json:"relay_id"`
	Backend tcprelay.Backend `json:"backend"`
}

type RelayPaths []RelayPath

func assigned(b GraphBlock) []string {
	var ids []string
	switch v := b.Data["assigned_node_ids"].(type) {
	case []string:
		return v
	case []any:
		for _, item := range v {
			if id, ok := item.(string); ok {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func HasRelay(blocks []GraphBlock) bool {
	for _, b := range blocks {
		if b.Type == RelayBlock {
			return true
		}
	}
	return false
}

// RelayTopology follows actual edges, including the inbound edge from the
// gateway. A detached block may never silently downgrade an inlet to direct.
func RelayTopology(blocks []GraphBlock, edges []GraphEdge) (RelayPaths, string, string) {
	if !HasRelay(blocks) {
		return nil, "", ""
	}
	byID := map[string]GraphBlock{}
	incoming, outgoing := map[string][]GraphEdge{}, map[string][]GraphEdge{}
	assignments := map[string]int{}
	roots := 0
	first := ""
	for _, b := range blocks {
		if b.Type == RelayBlock {
			first = b.ID
			break
		}
	}
	for _, b := range blocks {
		if b.ID == "" || byID[b.ID].ID != "" {
			return nil, first, "Проверьте идентификаторы блоков."
		}
		if b.Type == "gateway_root" {
			roots++
		}
		byID[b.ID] = b
		if b.Type == "entry_node" {
			for _, id := range assigned(b) {
				assignments[id]++
			}
		}
	}
	if roots != 1 {
		return nil, first, "Для ретранслятора нужна одна точка выдачи."
	}
	for _, e := range edges {
		incoming[e.TargetBlockID] = append(incoming[e.TargetBlockID], e)
		outgoing[e.SourceBlockID] = append(outgoing[e.SourceBlockID], e)
	}
	seen := map[string]bool{}
	var paths RelayPaths
	for _, b := range blocks {
		if b.Type != RelayBlock {
			continue
		}
		if err := ValidateRelayDraft(b.Data); err != nil {
			return nil, b.ID, err.Error()
		}
		if b.Data["relay_id"] == nil || b.Data["relay_id"] == "" {
			return nil, b.ID, "Откройте свойства ретранслятора и выберите сервер и порт."
		}
		in, out := incoming[b.ID], outgoing[b.ID]
		if len(in) != 1 || len(out) != 1 || byID[in[0].SourceBlockID].Type != "gateway_root" || byID[out[0].TargetBlockID].Type != "entry_node" {
			return nil, b.ID, "Соедините шлюз с ретранслятором, а ретранслятор с одним входом."
		}
		for _, e := range []GraphEdge{in[0], out[0]} {
			if !PlainFrontEdge(e) {
				return nil, b.ID, "На связях TCP-ретранслятора нельзя задавать условия маршрутизации."
			}
		}
		entry := byID[out[0].TargetBlockID]
		r, _ := b.Data["relay_id"].(string)
		target, _ := b.Data["target_id"].(string)
		backend, _ := b.Data["backend"].(string)
		p := RelayPath{Block: b.ID, Gateway: in[0].SourceBlockID, Entry: entry.ID, Target: target, Relay: r, Backend: tcprelay.Backend(backend)}
		if !relayID.MatchString(r) || !relayID.MatchString(target) || r == target || backend == "" || !p.Backend.Valid() {
			return nil, b.ID, "Выберите зарегистрированный ретранслятор и его службу."
		}
		if !slices.Contains(assigned(entry), target) || assignments[target] != 1 {
			return nil, b.ID, "Связанный вход должен содержать выбранный мост ровно один раз в этом Flow."
		}
		if seen[target] || len(paths) >= 32 {
			return nil, b.ID, "Для каждого моста доступен один ретранслятор, всего до 32 на Flow."
		}
		for _, e := range incoming[entry.ID] {
			if byID[e.SourceBlockID].Type != RelayBlock {
				return nil, b.ID, "Уберите параллельную прямую связь со входом ретранслятора."
			}
		}
		seen[target] = true
		paths = append(paths, p)
	}
	for _, p := range paths {
		entry := byID[p.Entry]
		ids := assigned(entry)
		if raw, ok := entry.Data["assigned_node_ids"].([]any); ok && len(raw) != len(ids) {
			return nil, p.Block, "Проверьте список нод входа."
		}
		for _, id := range ids {
			if !seen[id] {
				return nil, p.Block, "У части нод входа нет ретранслятора. Выделите прямой вход отдельным блоком."
			}
		}
	}
	return paths, "", ""
}

func (paths RelayPaths) Match(options []tcprelay.Binding) (map[string]tcprelay.Binding, string) {
	if len(paths) == 0 {
		return nil, ""
	}
	byID := map[string]tcprelay.Binding{}
	for _, o := range options {
		if _, exists := byID[o.ID]; exists {
			return nil, paths[0].Block
		}
		byID[o.ID] = o
	}
	result := map[string]tcprelay.Binding{}
	for _, p := range paths {
		o, ok := byID[p.Relay]
		if !ok || result[p.Target].ID != "" || o.Target != p.Target || o.Backend != p.Backend || !o.Valid() {
			return nil, p.Block
		}
		result[p.Target] = o
	}
	return result, ""
}

// A legacy selection can only back the very same projected path.
func (paths RelayPaths) Consistent(legacy Relays) bool {
	if legacy == "" {
		return true
	}
	old, err := legacy.Decode()
	if err != nil || len(old) != len(paths) {
		return false
	}
	for _, p := range paths {
		if old[p.Target] != p.Relay {
			return false
		}
	}
	return true
}

func (paths RelayPaths) Resolve(ctx context.Context, db tcprelay.Rows, project string, legacy Relays) (map[string]tcprelay.Binding, error) {
	if len(paths) == 0 {
		return legacy.Resolve(ctx, db, project)
	}
	if !paths.Consistent(legacy) {
		return nil, tcprelay.ErrBinding
	}
	available, err := tcprelay.Available(ctx, db, project)
	if err != nil {
		return nil, err
	}
	matched, bad := paths.Match(available)
	if bad != "" {
		return nil, tcprelay.ErrBinding
	}
	return matched, nil
}

// Present old per-Flow settings as stable graph nodes on read. Nothing is
// written to the draft or to the published version by this conversion.
func ProjectRelays(flow string, blocks []GraphBlock, edges []GraphEdge, legacy Relays, options []tcprelay.Binding) ([]GraphBlock, []GraphEdge, error) {
	if legacy == "" || HasRelay(blocks) {
		return blocks, edges, nil
	}
	pairs, err := legacy.Decode()
	if err != nil {
		return nil, nil, err
	}
	blocks = slices.Clone(blocks)
	edges = slices.Clone(edges)
	var targets []string
	for k := range pairs {
		targets = append(targets, k)
	}
	sort.Strings(targets)
	var root GraphBlock
	for _, b := range blocks {
		if b.Type == "gateway_root" {
			root = b
			break
		}
	}
	// Make space for a column of relays while preserving user-placed inlets and exits.
	for i, b := range blocks {
		if b.Type != "entry_node" {
			continue
		}
		for _, id := range assigned(b) {
			if pairs[id] != "" {
				root.PositionX = min(root.PositionX, blocks[i].PositionX-530)
			}
		}
	}
	for i := range blocks {
		if blocks[i].ID == root.ID {
			blocks[i].PositionX = root.PositionX
		}
	}
	rows := map[string]float64{}
	for _, target := range targets {
		id := pairs[target]
		tag := func(kind string) string {
			return fmt.Sprintf("%x", sha256.Sum256([]byte(flow+"/"+target+"/"+kind)))[:32]
		}
		data := map[string]any{"relay_id": id, "target_id": target}
		for _, o := range options {
			if o.ID == id && o.Target == target {
				data["backend"] = string(o.Backend)
				break
			}
		}
		var entry GraphBlock
		for _, b := range blocks {
			if b.Type == "entry_node" && slices.Contains(assigned(b), target) {
				entry = b
				break
			}
		}
		rid := tag("block")
		blocks = append(blocks, GraphBlock{ID: rid, BundleID: flow, GraphID: root.GraphID, Type: RelayBlock, Status: "ok", Data: data, PositionX: root.PositionX + 245, PositionY: entry.PositionY - rows[entry.ID]})
		rows[entry.ID] += 115
		if root.ID != "" {
			link := GraphEdge{ID: tag("in"), BundleID: flow, GraphID: root.GraphID, SourceBlockID: root.ID, TargetBlockID: rid, EdgeType: "flow", Condition: map[string]any{}}
			replaced := false
			for j, e := range edges {
				if entry.ID != "" && e.SourceBlockID == root.ID && e.TargetBlockID == entry.ID {
					edges[j].TargetBlockID = rid
					replaced = true
					break
				}
			}
			if !replaced {
				edges = append(edges, link)
			}
		}
		if entry.ID != "" {
			edges = append(edges, GraphEdge{ID: tag("out"), BundleID: flow, GraphID: root.GraphID, SourceBlockID: rid, TargetBlockID: entry.ID, EdgeType: "flow", Condition: map[string]any{}})
		}
	}
	return blocks, edges, nil
}

func DraftLegacy(ctx context.Context, tx *sql.Tx, flow string) (Relays, error) {
	var legacy Relays
	err := tx.QueryRowContext(ctx, `SELECT coalesce((SELECT tcp_relays FROM axottle_flow_configurator WHERE bundle_id=$1),'')`, flow).Scan(&legacy)
	return legacy, err
}

// Restoring a historical version must also restore its own legacy binding,
// never the settings of the draft being replaced.
func RestoreRelays(ctx context.Context, tx *sql.Tx, flow, plan string, blocks []GraphBlock) error {
	var old Relays
	if !HasRelay(blocks) && plan != "" {
		var raw []byte
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(p.summary_json#>'{configurator,tcp_relays}','{}'::jsonb)
   FROM flow_compile_plans p WHERE p.bundle_id=$1 AND p.id=$2`, flow, plan).Scan(&raw); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &old); err != nil {
			return err
		}
	}
	if old != "" {
		_, err := tx.ExecContext(ctx, `INSERT INTO axottle_flow_configurator(bundle_id,mode,tcp_relays) VALUES($1,'inject_hosts',$2) ON CONFLICT(bundle_id) DO UPDATE SET tcp_relays=excluded.tcp_relays,updated_at=now()`, flow, string(old))
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE axottle_flow_configurator SET tcp_relays='',updated_at=now() WHERE bundle_id=$1 AND tcp_relays<>''`, flow)
	return err
}

// A new block can be placed before its listener is chosen. Once bound, the
// target is part of the reference: a reconfigured relay must not silently
// redirect a published Flow. Credentials and network parameters live on nodes.
func ValidateRelayDraft(data map[string]any) error {
	for key, value := range data {
		s, ok := value.(string)
		if !ok || key != "relay_id" && key != "target_id" && key != "backend" && key != "name" || key == "name" && len([]rune(s)) > 120 {
			return fmt.Errorf("Недопустимый параметр ретранслятора.")
		}
	}
	id, _ := data["relay_id"].(string)
	target, _ := data["target_id"].(string)
	backend, _ := data["backend"].(string)
	if backend != "" && !tcprelay.Backend(backend).Valid() {
		return fmt.Errorf("Неизвестная служба ретранслятора.")
	}
	if id == "" && target == "" && backend != "" {
		return nil
	}
	if !relayID.MatchString(id) || !relayID.MatchString(target) || id == target {
		return fmt.Errorf("Проверьте привязку ретранслятора к мосту.")
	}
	return nil
}
// PlainFrontEdge accepts only unconditional transport links. Routing rules
// require a protocol-aware block beyond the listener.
func PlainFrontEdge(e GraphEdge) bool {
	if e.EdgeType != "" && e.EdgeType != "flow" {
		return false
	}
	for k, v := range e.Condition {
		switch k {
		case "route_mode":
			if v != "" && v != "all" {
				return false
			}
		case "priority":
		case "conditions":
			if val, ok := v.([]any); !ok || len(val) > 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}
