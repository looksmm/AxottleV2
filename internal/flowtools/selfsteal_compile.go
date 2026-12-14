package flowtools

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// Use the same domain as the entry builder. An enabled binding to a previous
// domain, a queued task or a removed node cannot confirm the current backend.
func projectSites(ctx context.Context, db *sql.DB, project string) (map[string]bool, error) {
	var present bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('decoy_site_deployments') IS NOT NULL AND to_regclass('node_existing_selfsteal') IS NOT NULL`).Scan(&present); err != nil || !present {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT n.id FROM nodes n WHERE n.status<>'removed' AND n.project_id=$1 AND (
 EXISTS(SELECT 1 FROM decoy_site_deployments d WHERE d.node_id=n.id AND d.enabled AND lower(d.domain)=lower(n.domain)
 AND d.deploy_status IN ('installed','deployed','verified','verification_limited') AND (d.last_deployed_at IS NOT NULL OR coalesce(d.metadata_json->>'active_version','')<>''))
 OR EXISTS(SELECT 1 FROM node_existing_selfsteal e WHERE e.node_id=n.id AND e.valid AND e.checked_revision=e.revision AND e.revision<>''))`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ready := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ready[id] = true
	}
	return ready, rows.Err()
}

func entrySiteChecks(in dcCompileInput, nodes []string, block string, inbound map[string]any, checks map[string]bool) []map[string]any {
	var issues []map[string]any
	if in.Sites == nil {
		return nil
	}
	target := realityTargetOf(inbound)
	for _, id := range nodes {
		n := in.Nodes[id]
		if n.Domain == "" || (!strings.EqualFold(target, n.Domain+":443") && !strings.EqualFold(target, n.Domain+":8443")) {
			continue
		}
		checks[id] = in.Sites[id]
		if checks[id] {
			continue
		}
		issues = append(issues, map[string]any{
			"code": "flow.selfsteal_missing", "severity": "warning", "field": "reality.dest", "block_id": block,
			"message": fmt.Sprintf("Для %s выбран собственный домен %s. Установка SelfSteal или привязка существующего сайта не подтверждена.", n.Name, n.Domain),
			"params":  map[string]any{"node_id": id, "node_name": n.Name, "target": n.Domain + ":8443", "block_ids": []string{block}},
		})
	}
	return issues
}
