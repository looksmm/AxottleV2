package flowconfig

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
)

// ReadGraph is shared by the canvas, compiler, version store and cascade editor.
// A damaged row must not become an empty object on the next save.
func ReadGraph(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, flow, graph string) ([]GraphBlock, []GraphEdge, error) {
	blocks := []GraphBlock{}
	edges := []GraphEdge{}
	rows, err := q.QueryContext(ctx, `SELECT id,type,position_x,position_y,coalesce(status,'ok'),coalesce(data_json,'{}'::jsonb) FROM flow_blocks WHERE graph_id=$1 AND bundle_id=$2 ORDER BY id`, graph, flow)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		b := GraphBlock{BundleID: flow, GraphID: graph}
		var raw []byte
		if err = rows.Scan(&b.ID, &b.Type, &b.PositionX, &b.PositionY, &b.Status, &raw); err != nil {
			return nil, nil, err
		}
		if err = json.Unmarshal(raw, &b.Data); err != nil || b.Data == nil {
			return nil, nil, errors.New("invalid flow block data")
		}
		blocks = append(blocks, b)
	}
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	rows, err = q.QueryContext(ctx, `SELECT id,source_block_id,target_block_id,coalesce(edge_type,'flow'),coalesce(priority,100),coalesce(condition_json,'{}'::jsonb) FROM flow_edges WHERE graph_id=$1 AND bundle_id=$2 ORDER BY id`, graph, flow)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		e := GraphEdge{BundleID: flow, GraphID: graph}
		var raw []byte
		if err = rows.Scan(&e.ID, &e.SourceBlockID, &e.TargetBlockID, &e.EdgeType, &e.Priority, &raw); err != nil {
			return nil, nil, err
		}
		if err = json.Unmarshal(raw, &e.Condition); err != nil || e.Condition == nil {
			return nil, nil, errors.New("invalid flow edge data")
		}
		if err = e.NormalizePriority(); err != nil {
			return nil, nil, err
		}
		edges = append(edges, e)
	}
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	return blocks, edges, nil
}

// Older editors stored priority only in the condition, others in the edge.
func (e *GraphEdge) NormalizePriority() error {
	if val, has := e.Condition["priority"]; has {
		n, ok := val.(float64)
		if !ok || n < 0 || n > math.MaxInt32 || math.Trunc(n) != n {
			return errors.New("Некорректный приоритет связи.")
		}
		if n > 0 {
			e.Priority = int(n)
		} else {
			delete(e.Condition, "priority")
		}
	}
	if e.Priority < 0 || int64(e.Priority) > math.MaxInt32 {
		return errors.New("Некорректный приоритет связи.")
	}
	if e.Priority == 0 {
		e.Priority = 100
	}
	return nil
}
