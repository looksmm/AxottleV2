package flowprobe

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2-sdk/healthpolicy"
)

type entryBinding struct {
	node, profile, address, tag string
	port                        int
}

type flow struct {
	previous                                                    int
	entries, exits                                              []entryBinding
	id, version, node, host, profile, inbound, address          string
	port                                                        int
	connection, base, stored, squad, squadName, username, short string
}

const scope = ` FROM connection_bundles b
 JOIN flow_generated_resources r ON r.bundle_id=b.id AND r.version_id=b.active_version_id
 AND r.resource_type='remnawave_host' AND r.ownership='managed_by_flow_builder' AND r.metadata_json->>'role'='standard'
 JOIN remnawave_connections c ON c.project_id=b.project_id AND c.id=r.metadata_json->>'connection_id'
 JOIN health_service_users u ON u.connection_id=c.id AND u.probe_enabled AND u.provision_status='ok'
 JOIN node_config_contributions n ON n.bundle_id=b.id AND n.version_id=b.active_version_id AND n.status='active'
 AND n.profile_role='entry' AND n.node_id=r.metadata_json->>'node_id'
 WHERE b.project_id=$1 AND b.status NOT IN ('applying','archived') AND b.work_state NOT IN ('applying','archived')
 AND NOT EXISTS (SELECT FROM core_flow_apply_operations o WHERE o.project_id=b.project_id AND o.flow_id=b.id AND o.status='reconciliation_required')`

func inventory(ctx context.Context, db *sql.DB, project string) ([]flow, error) {
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT b.id,b.active_version_id,n.node_id,r.resource_id,r.metadata_json->>'profile_uuid',r.metadata_json->>'inbound_uuid',
 r.metadata_json->>'address',r.metadata_json->>'port',c.id,c.api_url,c.api_token_encrypted,u.squad_uuid,u.squad_name,u.user_username,u.subscription_uuid,
 coalesce((SELECT CASE WHEN h.components_json->>'expected_paths' ~ '^[1-9][0-9]?$' THEN (h.components_json->>'expected_paths')::int
 WHEN jsonb_typeof(h.components_json->'entry_checks')='array' AND h.overall_status='healthy' THEN jsonb_array_length(h.components_json->'entry_checks') END
 FROM health_unit_status h WHERE h.connection_unit_id=b.id AND h.components_json->>'source'='axottle_xray'
 AND h.components_json->>'active_revision'=b.active_version_id),0)`+scope+` ORDER BY b.id,r.resource_id`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var flows []flow
	for rows.Next() {
		var f flow
		if err := rows.Scan(&f.id, &f.version, &f.node, &f.host, &f.profile, &f.inbound, &f.address, &f.port, &f.connection, &f.base, &f.stored, &f.squad, &f.squadName, &f.username, &f.short, &f.previous); err != nil {
			return nil, err
		}
		flows = append(flows, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(flows) == 0 {
		return flows, nil
	}
	// Only the first relay has a public host in injectHosts mode. Additional
	// entries must belong to this same applied revision and connection.
	entries, err := db.QueryContext(ctx, `SELECT b.id,b.active_version_id,n.connection_id,n.id,r.resource_id,
 CASE WHEN coalesce(r.metadata_json->>'client_address','')<>'' AND r.metadata_json->>'client_port' ~ '^[0-9]{1,5}$' THEN r.metadata_json->>'client_address' ELSE coalesce(nullif(n.domain,''),n.ip::text,'') END,
 c.inbound_tags_json->>0,CASE WHEN coalesce(r.metadata_json->>'client_address','')<>'' AND r.metadata_json->>'client_port' ~ '^[0-9]{1,5}$' THEN r.metadata_json->>'client_port' ELSE c.body_fragment_json#>>'{inbounds,0,port}' END,false
 FROM connection_bundles b JOIN node_config_contributions c ON c.bundle_id=b.id AND c.version_id=b.active_version_id
 JOIN nodes n ON n.id=c.node_id AND n.project_id=b.project_id
 JOIN flow_generated_resources r ON r.bundle_id=b.id AND r.version_id=b.active_version_id
 AND r.resource_type='remnawave_config_profile' AND r.ownership='managed_by_flow_builder'
 AND r.metadata_json->>'role'='entry' AND r.metadata_json->>'node_id'=n.id AND r.metadata_json->>'connection_id'=n.connection_id
 WHERE b.project_id=$1 AND c.status='active' AND c.profile_role='entry' AND n.status='active'
 AND (coalesce(r.metadata_json->>'tcp_relay_id','')='' OR
      (coalesce(r.metadata_json->>'client_address','')<>'' AND r.metadata_json->>'client_port' ~ '^[0-9]{1,5}$'))
 AND c.inbound_tags_json->>0<>'' AND c.body_fragment_json#>>'{inbounds,0,port}' ~ '^[0-9]{1,5}$'
 UNION ALL
 SELECT DISTINCT b.id,b.active_version_id,n.connection_id,n.id,r.resource_id,
 coalesce(nullif(n.domain,''),n.ip::text,''),client->>'tag',listener->>'port',true
 FROM connection_bundles b JOIN node_config_contributions c ON c.bundle_id=b.id AND c.version_id=b.active_version_id
 JOIN nodes n ON n.id=c.node_id AND n.project_id=b.project_id
 JOIN flow_generated_resources r ON r.bundle_id=b.id AND r.version_id=b.active_version_id
 AND r.resource_type='remnawave_config_profile' AND r.ownership='managed_by_flow_builder'
 AND r.metadata_json->>'role'='transit' AND r.metadata_json->>'node_id'=n.id
 AND coalesce(r.metadata_json->>'connection_id',n.connection_id)=n.connection_id
 CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(c.body_fragment_json->'inbounds')='array'
 THEN c.body_fragment_json->'inbounds' ELSE '[]' END) client
 CROSS JOIN LATERAL jsonb_array_elements(c.body_fragment_json->'inbounds') listener
 WHERE b.project_id=$1 AND c.status='active' AND c.profile_role='transit' AND n.status='active'
 AND c.inbound_tags_json ? (client->>'tag') AND c.inbound_tags_json ? (listener->>'tag')
 AND client->>'tag' ~ '^exit-.+-[0-9]{1,5}-client-xhttp-.+$'
 AND listener->>'port' ~ '^[0-9]{1,5}$'
 AND listener->>'tag' LIKE 'exit-%' AND position('-client-' in listener->>'tag')=0
 AND (client->>'tag') LIKE ('%-'||(listener->>'port')||'-client-xhttp-%')`, project)
	if err != nil {
		return nil, err
	}
	defer entries.Close()
	for entries.Next() {
		var f flow
		var b entryBinding
		var direct bool
		if err := entries.Scan(&f.id, &f.version, &f.connection, &b.node, &b.profile, &b.address, &b.tag, &b.port, &direct); err != nil {
			return nil, err
		}
		for i := range flows {
			current := &flows[i]
			if current.id == f.id && current.version == f.version && current.connection == f.connection {
				if direct {
					current.exits = append(current.exits, b)
				} else if b.node != current.node {
					current.entries = append(current.entries, b)
				}
			}
		}
	}
	return flows, entries.Err()
}

type catalogResult struct {
	c       *catalog
	problem string
}
type catalogCache map[string]catalogResult

func (cache catalogCache) resolve(ctx context.Context, f flow, tokenFor func(context.Context, string, string) (string, error), open func(context.Context, flow, string) (*catalog, string)) (catalogResult, error) {
	if ctx.Err() != nil {
		return catalogResult{}, ctx.Err()
	}
	if v, ok := cache[f.connection]; ok {
		return v, nil
	}
	var v catalogResult
	token, err := tokenFor(ctx, f.connection, f.stored)
	if err != nil || strings.TrimSpace(token) == "" {
		v.problem = "connection_token"
	} else {
		v.c, v.problem = open(ctx, f, token)
	}
	if ctx.Err() != nil {
		return catalogResult{}, ctx.Err()
	}
	cache[f.connection] = v
	return v, nil
}

func Run(ctx context.Context, db *sql.DB, vault *secretstore.Service, project, binary string, dry bool) error {
	return run(ctx, db, vault, project, binary, dry, 15*time.Minute, &healthpolicy.Runtime{})
}
func run(ctx context.Context, db *sql.DB, vault *secretstore.Service, project, binary string, dry bool, ttl time.Duration, stats *healthpolicy.Runtime) error {
	if !filepath.IsAbs(binary) || project == "" {
		return errors.New("invalid probe configuration")
	}
	flows, err := inventory(ctx, db, project)
	if err != nil {
		return errors.New("cannot read probe scope")
	}
	fmt.Printf("flows=%d dry_run=%t\n", len(flows), dry)
	catalogs := catalogCache{}
	var incomplete bool
	for index, f := range flows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		started := time.Now()
		resolved, err := catalogs.resolve(ctx, f, vault.RemnawaveToken, openCatalog)
		if err != nil {
			return err
		}
		c := resolved.c
		var p plan
		if c == nil {
			p.routes = []route{{name: "connection", problem: resolved.problem}}
		} else {
			p = c.selectRoutes(ctx, f)
		}
		results := make([]result, len(p.routes))
		var wg sync.WaitGroup
		var sites siteChecks
		sem := make(chan struct{}, 3)
		for i, r := range p.routes {
			sem <- struct{}{}
			wg.Go(func() {
				defer func() { <-sem }()
				results[i] = check(ctx, binary, r, &sites)
				results[i].node = r.node
				switch {
				case r.name == "template" || r.name == "connection":
					results[i].Kind = r.name
				case r.ws != nil:
					results[i].Kind = "websocket"
				case r.cdnPath != "":
					results[i].Kind = "cdn"
				default:
					results[i].Kind = "tunnel"
				}
			})
		}
		wg.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if dry {
			for i, r := range results {
				fmt.Printf("flow=%d path=%d status=%s code=%s elapsed_ms=%d\n", index+1, i+1, r.Status, r.Code, r.Latency)
			}
		}
		overall, counts := summarize(results)
		stats.Count += counts["total"]
		stats.OK += counts["healthy"]
		stats.Failed += counts["critical"]
		stats.Pending += counts["unknown"]
		fmt.Printf("flow=%d checked=%d ok=%d failed=%d unknown=%d direct_paths=%d\n", index+1, len(results), counts["healthy"], counts["critical"], counts["unknown"], p.direct)
		incomplete = incomplete || counts["unknown"] > 0
		if !dry {
			if err := record(ctx, db, project, f, started, results, p.direct, overall, counts, ttl); err != nil {
				return errors.New("cannot store probe results")
			}
		}
	}
	if !dry {
		_, err = db.ExecContext(ctx, `DELETE FROM synthetic_probes p USING connection_bundles b WHERE p.connection_unit_id=b.id AND b.project_id=$1 AND p.probe_type='connection_path' AND p.details_json->>'source'='axottle_xray' AND p.checked_at<now()-interval '7 days'`, project)
		if err != nil {
			return errors.New("cannot expire probe history")
		}
	}
	if incomplete {
		return errors.New("one or more tunnel checks could not run")
	}
	return nil
}

func summarize(results []result) (string, map[string]int) {
	counts := map[string]int{"total": len(results), "critical": 0, "healthy": 0, "unknown": 0}
	for _, r := range results {
		switch r.Status {
		case "ok":
			counts["healthy"]++
		case "failed":
			counts["critical"]++
		default:
			counts["unknown"]++
		}
	}
	switch {
	case counts["critical"] > 0 && counts["healthy"] == 0:
		return "critical", counts
	case counts["critical"] > 0:
		return "degraded", counts
	case counts["unknown"] > 0 || len(results) == 0:
		return "unknown", counts
	default:
		return "healthy", counts
	}
}

func coverage(results []result, previous int) (expected int, known bool) {
	for _, r := range results {
		if r.Kind == "connection" || r.Kind == "template" || r.Code == "route_missing" || r.Code == "too_many" || r.Name == "entry" && r.Status == "unknown" {
			return previous, false
		}
	}
	return len(results), true
}
func historyDetail(f flow, res result, expected int, known bool, checked int) []byte {
	source := "entry_fallback"
	if res.node != "" {
		source = "route_binding"
	}
	d := map[string]any{"source": "axottle_xray", "active_revision": f.version, "path": res.Name, "check_kind": res.Kind, "node_source": source, "paths_known": known, "checked_paths": checked}
	if expected > 0 {
		d["expected_paths"] = expected
	}
	if res.Timing != nil {
		d["timing"] = res.Timing
	}
	if res.Attempts > 0 {
		d["attempts"] = res.Attempts
	}
	if res.SiteHTTP != 0 {
		d["site_http"] = res.SiteHTTP
	}
	detail, _ := json.Marshal(d)
	return detail
}

func record(ctx context.Context, db *sql.DB, project string, f flow, started time.Time, results []result, direct int, overall string, counts map[string]int, ttl time.Duration) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Discard a run that raced an apply, account change or a new observation.
	var valid bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1`+scope+` AND b.id=$2 AND b.active_version_id=$3 AND r.resource_id=$4 AND u.subscription_uuid=$5
 AND n.node_id=$6 AND NOT EXISTS(SELECT FROM node_config_contributions nc WHERE nc.bundle_id=b.id AND nc.status='active' AND nc.applied_at>$7)
 FOR SHARE OF b,u)`, project, f.id, f.version, f.host, f.short, f.node, started).Scan(&valid)
	if err != nil || !valid {
		return err
	}
	expected, known := coverage(results, f.previous)
	for _, res := range results {
		detail := historyDetail(f, res, expected, known, counts["healthy"]+counts["critical"])
		_, err = tx.ExecContext(ctx, `INSERT INTO synthetic_probes(connection_unit_id,node_id,probe_level,probe_type,target,status,latency_ms,error_code,details_json,checked_at)
 VALUES($1,$2,'level_4_route_synthetic_probe','connection_path',$3,$4,nullif($5::int,0),$6,$7,$8)`, f.id, first(res.node, f.node), target, res.Status, res.Latency, res.Code, detail, started)
		if err != nil {
			return err
		}
	}
	payload, _ := json.Marshal(map[string]any{"source": "axottle_xray", "active_revision": f.version, "ttl_seconds": int(ttl.Seconds()), "routes": counts, "expected_paths": expected, "paths_known": known, "entry_checks": results, "direct_paths": direct, "direct_excluded": 0})
	cause, message := "", ""
	if counts["critical"] > 0 {
		cause, message = "tunnel_https", "Проверка HTTPS через Xray не прошла."
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO health_unit_status AS h(connection_unit_id,overall_status,last_checked_at,components_json,last_failure_cause,last_failure_message,failure_streak,updated_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,now())
 ON CONFLICT(connection_unit_id) DO UPDATE SET overall_status=excluded.overall_status,last_checked_at=excluded.last_checked_at,
 components_json=excluded.components_json,last_failure_cause=excluded.last_failure_cause,last_failure_message=excluded.last_failure_message,
 failure_streak=CASE WHEN excluded.failure_streak=0 THEN 0 ELSE h.failure_streak+1 END,updated_at=now()
 WHERE h.last_checked_at IS NULL OR h.last_checked_at < excluded.last_checked_at AND
 (h.components_json->>'source'='axottle_xray' OR h.last_checked_at < now()-interval '15 minutes')`, f.id, overall, started, payload, cause, message, min(1, counts["critical"]))
	if err != nil {
		return err
	}
	return tx.Commit()
}
