package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"strings"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

// Unwired blocks are valid drafts. Identity, references and data shape must
// round trip even before a draft is ready for topology and deployment checks.
func normalizeGraph(blocks []flowconfig.GraphBlock, edges []flowconfig.GraphEdge) error {
	if len(blocks) == 0 {
		return errors.New("Пустая схема. Обновите редактор.")
	}
	ids := make(map[string]bool, len(blocks))
	for i := range blocks {
		b := &blocks[i]
		b.ID = strings.TrimSpace(b.ID)
		if b.ID == "" || ids[b.ID] || strings.TrimSpace(b.Type) == "" {
			return errors.New("Не указан тип блока или неверный идентификатор блока.")
		}
		ids[b.ID] = true
		b.BundleID, b.GraphID = "", ""
		if b.Data == nil {
			b.Data = map[string]any{}
		}
		if b.Status == "" {
			b.Status = "ok"
		}
		if b.Type == flowconfig.RelayBlock {
			if err := flowconfig.ValidateRelayDraft(b.Data); err != nil {
				return err
			}
		}
	}
	links := make(map[string]bool, len(edges))
	for i := range edges {
		e := &edges[i]
		e.BundleID, e.GraphID = "", ""
		e.ID = strings.TrimSpace(e.ID)
		if e.ID == "" {
			e.ID = randomHex(16)
		}
		if links[e.ID] || !ids[e.SourceBlockID] || !ids[e.TargetBlockID] || e.TargetBlockID == e.SourceBlockID {
			return errors.New("Проверьте идентификаторы и концы связей.")
		}
		links[e.ID] = true
		if e.EdgeType == "" {
			e.EdgeType = "flow"
		}
		if e.Condition == nil {
			e.Condition = map[string]any{}
		}
		if err := e.NormalizePriority(); err != nil {
			return err
		}
	}
	return nil
}

var errFlowPointMissing = errors.New("Внутренняя точка недоступна. Обновите холст.")
var errFlowSubscriptionNode = errors.New("Сервер подписок нельзя назначить нодой VPN. Выберите другую ноду.")

// Graph saves and version restores use the same checks, locks and SQL.
func replaceDraft(ctx context.Context, tx *sql.Tx, project, flow, graph string, blocks []flowconfig.GraphBlock, edges []flowconfig.GraphEdge) error {
	var nodes []string
	for _, b := range blocks {
		nodes = append(nodes, extractBlockNodeIDs(b.Data)...)
		if id := strField(b.Data, "relay_id"); id != "" {
			nodes = append(nodes, id)
		}
		if err := lockFlowPoint(ctx, tx, project, b.Data); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errFlowPointMissing
			}
			return err
		}
	}
	// A stale editor or restored version may still refer to a delivery node.
	// Validate the full selection once, before replacing any existing blocks.
	if len(nodes) > 0 {
		var hasDelivery bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM nodes WHERE project_id=$1
 AND id=ANY($2::text[]) AND node_type='subscription')`, project, nodes).Scan(&hasDelivery); err != nil {
			return err
		}
		if hasDelivery {
			return errFlowSubscriptionNode
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM flow_edges WHERE graph_id=$1", graph); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM flow_blocks WHERE graph_id=$1", graph); err != nil {
		return err
	}
	for _, b := range blocks {
		data, err := json.Marshal(b.Data)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO flow_blocks(id,bundle_id,graph_id,type,position_x,position_y,data_json,status,created_at,updated_at)
 VALUES($1,$2,$3,$4,$5,$6,$7::jsonb,$8,now(),now())`, b.ID, flow, graph, b.Type, b.PositionX, b.PositionY, string(data), b.Status); err != nil {
			return fmt.Errorf("save block: %w", err)
		}
	}
	for _, e := range edges {
		cond, err := json.Marshal(e.Condition)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO flow_edges(id,bundle_id,graph_id,source_block_id,target_block_id,edge_type,priority,condition_json,created_at,updated_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8::jsonb,now(),now())`, e.ID, flow, graph, e.SourceBlockID, e.TargetBlockID, e.EdgeType, e.Priority, string(cond)); err != nil {
			return fmt.Errorf("save edge: %w", err)
		}
	}
	return nil
}

// Do not re-marshal the whole editor document through the compiler structs.
// In particular an older snapshot without status, coordinates or optional
// extension fields must survive discard-draft as well as a version rollback.
func restoredDraftSnapshot(raw string, blocks []flowconfig.GraphBlock, edges []flowconfig.GraphEdge) (string, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return "", err
	}
	for _, key := range []string{"blocks", "edges"} {
		var items []map[string]json.RawMessage
		if doc[key] == nil && key == "edges" && len(edges) == 0 {
			continue
		}
		if err := json.Unmarshal(doc[key], &items); err != nil {
			return "", err
		}
		if (key == "blocks" && len(items) != len(blocks)) || (key == "edges" && len(items) != len(edges)) {
			return "", errors.New("restored graph size mismatch")
		}
		for i, row := range items {
			if row == nil {
				return "", errors.New("invalid restored graph item")
			}
			delete(row, "bundle_id")
			delete(row, "graph_id")
			if key == "blocks" {
				row["id"], _ = json.Marshal(blocks[i].ID)
				continue
			}
			edge := edges[i]
			row["id"], _ = json.Marshal(edge.ID)
			if row["priority"] != nil || edge.Priority != 100 {
				row["priority"], _ = json.Marshal(edge.Priority)
			}
			if row["condition"] != nil {
				condition, err := json.Marshal(edge.Condition)
				if err != nil {
					return "", err
				}
				row["condition"] = condition
			}
		}
		encoded, err := json.Marshal(items)
		if err != nil {
			return "", err
		}
		doc[key] = encoded
	}
	encoded, err := json.Marshal(doc)
	return string(encoded), err
}
