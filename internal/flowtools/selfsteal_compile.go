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
	var present, existing bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('decoy_site_deployments') IS NOT NULL, to_regclass('node_existing_selfsteal') IS NOT NULL`).Scan(&present, &existing); err != nil || !present {
		return nil, err
	}
	query := `SELECT n.id FROM nodes n WHERE n.status<>'removed' AND n.project_id=$1 AND (
 EXISTS(SELECT 1 FROM decoy_site_deployments d WHERE d.node_id=n.id AND d.enabled AND lower(d.domain)=lower(n.domain)
 AND d.deploy_status IN ('installed','deployed','verified','verification_limited') AND (d.last_deployed_at IS NOT NULL OR coalesce(d.metadata_json->>'active_version','')<>''))`
	if existing {
		query += ` OR EXISTS(SELECT 1 FROM node_existing_selfsteal e WHERE e.node_id=n.id AND e.valid AND e.checked_revision=e.revision AND e.revision<>'')`
	}
	rows, err := db.QueryContext(ctx, query+")", project)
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

// A direct TLS listener terminates ordinary browser requests itself. Even
// a distinct XHTTP path does not forward the rest of the site to Nginx.
func takesSiteHTTPS(in map[string]any, port int) bool {
	ss, _ := in["streamSettings"].(map[string]any)
	return port == 443 && !udpInbound(in) && !localWeb(in) && !cdnInbound(in) && transportName(ss, "security") == "tls"
}

func siteConflict(n nodeMeta, in map[string]any) string {
	return fmt.Sprintf("%s · %s займёт TCP/443 и закроет HTTPS-сайт %s. Выберите для входа другой свободный TCP-порт.", n.Name, transportLabel(in), n.Domain)
}

func entrySiteChecks(in dcCompileInput, nodes []string, block string, inbound map[string]any, checks map[string]bool) []map[string]any {
	var issues []map[string]any
	if in.Sites == nil {
		return nil
	}
	target := realityTargetOf(inbound)
	for _, id := range nodes {
		n := in.Nodes[id]
		if takesSiteHTTPS(inbound, intVal(inbound["port"])) {
			checks[id] = in.Sites[id]
			if checks[id] {
				parent, _, _ := strings.Cut(block, "/pool/")
				issues = append(issues, map[string]any{
					"code": "flow.site_https_conflict", "severity": "error", "field": "advanced.port", "block_id": parent,
					"message": siteConflict(n, inbound),
					"params":  map[string]any{"node_id": id, "node_name": n.Name, "block_ids": []string{block}},
				})
			}
			continue
		}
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

// Remember a confirmed move even if the historical task is later pruned.
// Old installs recorded the successful move in the agent journal only.
func loadSiteMoves(ctx context.Context, db *sql.DB, project string, nodes map[string]nodeMeta) error {
	var ready bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('decoy_site_deployments') IS NOT NULL AND to_regclass('node_domains') IS NOT NULL AND to_regclass('agent_tasks') IS NOT NULL`).Scan(&ready); err != nil || !ready {
		return err
	}
	rows, e := db.QueryContext(ctx, `SELECT n.id,prior.domain FROM nodes n JOIN decoy_site_deployments d ON d.node_id=n.id AND d.enabled AND d.domain=n.domain
 CROSS JOIN LATERAL (SELECT coalesce(d.metadata_json->>'previous_domain',
 (SELECT t.payload_json->>'From' FROM agent_tasks t WHERE t.node_id=n.id AND t.kind='webserver.config' AND t.status='succeeded'
 AND t.payload_json->>'action'='site_rebind' AND t.payload_json->>'Deployment'=d.id AND t.payload_json->>'Domain'=n.domain
 ORDER BY t.created_at DESC LIMIT 1)) AS domain) prior
 WHERE n.project_id=$1 AND n.status='active' AND prior.domain<>'' AND prior.domain<>n.domain
 AND NOT EXISTS(SELECT FROM node_domains a WHERE a.node_id=n.id AND lower(a.domain)=lower(prior.domain))`, project)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var id, old string
		if e = rows.Scan(&id, &old); e != nil {
			return e
		}
		if n, ok := nodes[id]; ok {
			n.formerSite = old
			nodes[id] = n
		}
	}
	return rows.Err()
}

// Match only the single-name target of the moved site. Leave independent
// targets, multiple names, custom ports and the stored graph unchanged.
func followsSiteMove(names []string, target string, n nodeMeta) bool {
	return n.formerSite != "" && n.Domain != "" && len(names) == 1 && strings.EqualFold(names[0], n.formerSite) && strings.EqualFold(target, n.formerSite+":443")
}

func currentTransitSite(data map[string]any, n nodeMeta) (map[string]any, bool) {
	rs, _ := data["reality"].(map[string]any)
	if !followsSiteMove(sliceStrings(rs["serverNames"]), stringVal(rs["dest"]), n) {
		return data, false
	}
	next := cloneMap(data)
	rs = next["reality"].(map[string]any)
	rs["serverNames"] = []any{n.Domain}
	rs["dest"] = n.Domain + ":443"
	return next, true
}

// A verified but unfinished first binding may still contain the former
// hostname. Do not edit the guard snapshot or any committed/shared listener.
func pendingExitConfig(g *profileGuard, n nodeMeta) map[string]any {
	cfg := g.live.Config
	if !g.pending || cfg == nil || n.formerSite == "" {
		return cfg
	}
	cfg = cloneMap(cfg)
	for _, raw := range sliceAny(cfg["inbounds"]) {
		in, _ := raw.(map[string]any)
		ss, _ := in["streamSettings"].(map[string]any)
		rs, _ := ss["realitySettings"].(map[string]any)
		if isExitManagedInboundTag(stringVal(in["tag"])) && followsSiteMove(sliceStrings(rs["serverNames"]), realityTargetOf(in), n) {
			rs["serverNames"] = []any{n.Domain}
			setRealityTarget(in, n.Domain+":443")
		}
	}
	return cfg
}
