package flowtools

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

// Use the same domain as the entry builder. An enabled binding to a previous
// domain, a queued task or a removed node cannot confirm the current backend.
func projectSites(ctx context.Context, db *sql.DB, project string) (map[string]bool, error) {
	var present, existing bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('decoy_site_deployments') IS NOT NULL, to_regclass('node_existing_selfsteal') IS NOT NULL`).Scan(&present, &existing); err != nil || !present {
		return nil, err
	}
	query := `SELECT n.id FROM nodes n WHERE n.status<>'removed' AND n.project_id=$1 AND (
 EXISTS(SELECT 1 FROM decoy_site_deployments d WHERE d.node_id=n.id AND d.enabled AND (lower(d.domain)=lower(n.domain) OR coalesce(trim(n.domain),'')='')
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

// A primary domain always wins. With an empty primary, accept a single
// confirmed deployment only. Never choose by row order across different sites.
func loadManagedSites(ctx context.Context, db *sql.DB, project string, nodes map[string]nodeMeta) error {
	var present bool
	if err := db.QueryRowContext(ctx, "SELECT to_regclass('decoy_site_deployments') IS NOT NULL").Scan(&present); err != nil || !present {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT n.id,min(lower(d.domain)),CASE WHEN count(*)=1 THEN coalesce(max(d.metadata_json->>'active_version'),'') ELSE '' END
 FROM nodes n JOIN decoy_site_deployments d ON d.node_id=n.id
 WHERE n.project_id=$1 AND n.status<>'removed' AND d.enabled
 AND (coalesce(trim(n.domain),'')='' OR lower(n.domain)=lower(d.domain))
 AND d.deploy_status IN ('installed','deployed','verified','verification_limited')
 AND (d.last_deployed_at IS NOT NULL OR coalesce(d.metadata_json->>'active_version','')<>'')
 GROUP BY n.id HAVING count(DISTINCT lower(d.domain))=1`, project)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, domain, version string
		if err := rows.Scan(&id, &domain, &version); err != nil {
			return err
		}
		n, ok := nodes[id]
		if !ok || !flowconfig.WebDomain(domain) {
			continue
		}
		if strings.TrimSpace(n.Domain) == "" {
			n.Domain = domain
		}
		n.siteVersion = version
		nodes[id] = n
	}
	return rows.Err()
}

func (n nodeMeta) ownsSiteTarget(in map[string]any) bool {
	target := realityTargetOf(in)
	return n.Domain != "" && (strings.EqualFold(target, n.Domain+":443") || strings.EqualFold(target, n.Domain+":8443"))
}

// The registered Nginx template and its direct TLS check both expect a TLS
// ClientHello as the first bytes. Only check terminal site hops. Another
// REALITY listener or an independently operated target has its own contract.
func (n nodeMeta) siteHeader(in map[string]any) error {
	if n.siteVersion == "" || (realityTargetOf(in) != localSiteTarget && !n.ownsSiteTarget(in)) {
		return nil
	}
	ss, _ := in["streamSettings"].(map[string]any)
	if !strings.EqualFold(stringVal(ss["security"]), "reality") {
		return nil
	}
	settings, _ := ss["realitySettings"].(map[string]any)
	if !withoutProxyHeader(settings) {
		return fmt.Errorf("%s · управляемый Nginx ожидает TLS без заголовка PROXY. Сверьте xver в REALITY и настройки сайта.", n.Name)
	}
	return nil
}

func withoutProxyHeader(settings map[string]any) bool {
	for key, value := range settings {
		if !strings.EqualFold(key, "xver") {
			continue
		}
		switch value {
		case 0, float64(0), json.Number("0"):
			continue
		}
		return false
	}
	return true
}

func (g *profileGuard) checkSiteHeaders(config map[string]any) error {
	n := g.meta
	if g.starter != nil && n.siteVersion == "" {
		n.siteVersion = g.starter.Version
	}
	if n.siteVersion == "" {
		return nil
	}
	for _, raw := range sliceAny(config["inbounds"]) {
		in, _ := raw.(map[string]any)
		if !g.willEnable(stringVal(in["tag"])) {
			continue
		}
		if err := n.siteHeader(in); err != nil {
			return err
		}
	}
	return nil
}

// Only rewrite the terminal site hop. Intermediate loopback destinations
// are other REALITY listeners, not aliases for the public site.
func (n nodeMeta) resolveSiteTarget(in map[string]any, port int) {
	if !n.ownsSiteTarget(in) {
		return
	}
	switch {
	case n.localSite:
		setRealityTarget(in, localSiteTarget)
	case port == 443:
		fixSelfLoopTarget(in, n.Domain)
	default:
		setRealityTarget(in, n.Domain+":443")
	}
}

// Both explicit compilation and Apply check Nginx. A successful deployment
// by itself does not imply a local socket.
func (s *LocalReality) checkLocalSite(r *http.Request, read Reader, n nodeMeta) (bool, error) {
	st, err := s.siteOperation(r, read, n, n.siteVersion, flowSiteState{}, "flow_check")
	if err != nil {
		return false, fmt.Errorf("%s · не удалось проверить локальный HTTPS сайта: %w", n.Name, err)
	}
	// Legacy staged sites still terminate REALITY on their public 443.
	// Their extra 8443 can be retired independently of the Flow.
	return st.Mode == "local" || st.Mode == "staged" && !st.LegacyPublic, nil
}

// Use the same terminal hops for the explicit preview and the final pre-write check.
func (s *LocalReality) confirmLocalSites(r *http.Request, read Reader, nodes map[string]nodeMeta, guards map[string]*profileGuard, profiles ...*compiledProfile) error {
	return s.visitLocalSites(r, read, nodes, guards, nil, profiles...)
}

func (s *LocalReality) visitLocalSites(r *http.Request, read Reader, nodes map[string]nodeMeta, guards map[string]*profileGuard, preview map[string]any, profiles ...*compiledProfile) error {
	checked := map[string]bool{}
	for _, p := range profiles {
		if p == nil {
			continue
		}
		for _, raw := range sliceAny(p.Body["inbounds"]) {
			in, _ := raw.(map[string]any)
			tag := stringVal(in["tag"])
			for _, id := range p.InboundNodeIDs[tag] {
				n := nodes[id]
				if err := n.siteHeader(in); err != nil {
					if preview == nil {
						return err
					}
					bindingIssue(preview, n, p.InboundBlockIDs[tag], "flow.profile_conflict", "error", err.Error())
					continue
				}
				pinned := realityTargetOf(in) == localSiteTarget
				if n.siteVersion == "" || (!pinned && !n.ownsSiteTarget(in)) {
					continue
				}
				if g := guards[id]; g != nil && g.starter != nil && g.starter.movesSite(in) {
					continue
				}
				local := n.localSite
				var err error
				if !checked[id] {
					local, err = s.checkLocalSite(r, read, n)
					checked[id] = true
				}
				if err == nil && pinned && !local {
					err = fmt.Errorf("%s · в плане указан 127.0.0.1:8443, но агент не подтвердил локальный режим сайта.", n.Name)
				}
				if err != nil {
					if preview != nil {
						bindingIssue(preview, n, p.InboundBlockIDs[tag], "flow.profile_conflict", "error", err.Error())
						continue
					}
					return err
				}
				n.localSite = local
				nodes[id] = n
			}
		}
	}
	return nil
}

func domainsMatch(expected map[string]string, nodes map[string]nodeMeta) bool {
	for id, domain := range expected {
		n, ok := nodes[id]
		if !ok || !strings.EqualFold(n.Domain, domain) {
			return false
		}
	}
	return true
}
