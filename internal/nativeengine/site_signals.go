package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/looksmm/AxottleV2/internal/sitehealth"
)

type siteDiagnostics struct {
	WatchUntil  time.Time         `json:"watch_until,omitzero"`
	ProxyHeader bool              `json:"proxy_header,omitempty"`
	Listeners   sitehealth.Sample `json:"listeners"`
	Local       sitehealth.Sample `json:"local"`
	Public      sitehealth.Sample `json:"public"`
	Routes      siteRoutes        `json:"routes"`
}

type siteRoutes struct {
	Status  string    `json:"status"`
	OK      int       `json:"ok"`
	Failed  int       `json:"failed"`
	Total   int       `json:"total"`
	Retried int       `json:"retried"`
	At      time.Time `json:"at,omitzero"`
	Expires time.Time `json:"expires,omitzero"`
}

// Only report probes explicitly bound to this node in the current revision.
// In particular, a failed template fetch recorded on an arbitrary entry, an
// older Apply or another project's sample must not count as a tunnel test.
func (a *APIPlane) siteRouteChecks(ctx context.Context, project, node string) (siteRoutes, error) {
	v := siteRoutes{Status: "unknown"}
	var at, expires sql.NullTime
	var current, complete bool
	err := a.db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER(WHERE p.status='ok'),
 count(*) FILTER(WHERE p.status='failed'), count(*) FILTER(WHERE p.status='ok' AND p.details_json->>'attempts'='2'),
 min(p.checked_at), min(p.checked_at+make_interval(secs=>`+sampleTTLSQL+`)),
 coalesce(bool_and(p.checked_at<=now() AND p.checked_at>now()-make_interval(secs=>`+sampleTTLSQL+`)),false),
 coalesce(bool_and(coalesce(hus.components_json->>'paths_known','false')='true'),false)
 FROM synthetic_probes p
 JOIN connection_bundles cb ON cb.id=p.connection_unit_id AND cb.project_id=$1
 JOIN health_unit_status hus ON hus.connection_unit_id=cb.id AND hus.last_checked_at=p.checked_at
 WHERE p.node_id=$2 AND p.probe_type='connection_path' AND p.details_json->>'source'='axottle_xray'
 AND p.details_json->>'node_source'='route_binding' AND p.details_json->>'active_revision'=cb.active_version_id
 AND hus.components_json->>'source'='axottle_xray' AND hus.components_json->>'active_revision'=cb.active_version_id
 AND cb.status NOT IN ('applying','archived') AND cb.work_state NOT IN ('applying','archived')
 AND NOT EXISTS (SELECT FROM node_config_contributions c WHERE c.bundle_id=cb.id
 AND c.status='active' AND c.applied_at>p.checked_at)
 AND NOT EXISTS (SELECT FROM core_flow_apply_operations o WHERE o.project_id=$1
 AND o.flow_id=cb.id AND o.status='reconciliation_required')`, project, node).Scan(&v.Total, &v.OK, &v.Failed, &v.Retried, &at, &expires, &current, &complete)
	if err != nil || v.Total == 0 {
		return v, err
	}
	v.At = at.Time
	v.Expires = expires.Time
	switch {
	case !current:
		v.Status = "stale"
	case v.Failed > 0:
		v.Status = "failed"
	case v.Total == v.OK && complete:
		v.Status = "ok"
	}
	return v, nil
}

// Only bounded outcomes cross the API boundary. Watch and its optional
// snapshot column can be upgraded independently of the Core executable.
func (a *APIPlane) siteChecks(ctx context.Context, v siteReadiness) siteDiagnostics {
	unknown := sitehealth.Sample{Status: "unknown"}
	out := siteDiagnostics{Listeners: unknown, Local: unknown, Public: unknown}
	routes, err := a.siteRouteChecks(ctx, v.project, v.Node)
	if err != nil {
		routes = siteRoutes{Status: "unavailable"}
	}
	out.Routes = routes
	var installed bool
	if err = a.db.QueryRowContext(ctx, `SELECT to_regclass('axottle_watch.sites') IS NOT NULL AND to_regclass('axottle_watch.snapshot') IS NOT NULL`).Scan(&installed); err != nil || !installed {
		return out
	}
	var now, checked time.Time
	var raw []byte
	var origin sql.NullBool
	var capable, header bool
	var deployment, version string
	var site sitehealth.Target
	err = a.db.QueryRowContext(ctx, `SELECT now(),s.checked_at,to_jsonb(s)->'site_checks',
 t.deployment_id,t.version,t.domain,t.ip,t.digest,to_jsonb(t)->>'selfsteal'='true',
 coalesce(to_jsonb(t)->>'origin_agent','')=$3 AND $3<>'',coalesce(to_jsonb(t)->>'proxy_header','false')='true'
 FROM axottle_watch.snapshot s
 JOIN axottle_watch.sites t ON t.node_id=s.node_id
 JOIN axottle_watch.scope sc ON sc.project_id=$1
 WHERE s.node_id=$2 AND t.domain=$4`, v.project, v.Node, v.agent, v.Domain).Scan(&now, &checked, &raw,
		&deployment, &version, &site.Host, &site.IP, &site.Digest, &origin, &capable, &header)
	var signals sitehealth.Signals
	if err != nil || json.Unmarshal(raw, &signals) != nil || signals.Binding != site.Binding(deployment, version) {
		return out
	}
	fresh := !checked.After(now) && now.Sub(checked) < 2*time.Minute
	out.WatchUntil = checked.Add(2 * time.Minute)
	out.Public = signals.Public.Current(now, fresh)
	if signals.Agent != v.agent || v.agent == "" {
		return out
	}
	out.Listeners = signals.Listeners.Current(now, fresh && v.Online)
	if !origin.Valid {
		return out
	}
	out.ProxyHeader = origin.Bool && header
	switch {
	case !origin.Bool:
		out.Local.Status = "not_used"
	case !capable:
		out.Local.Status = "unsupported"
	default:
		out.Local = signals.Local.Current(now, fresh && v.Online)
	}
	return out
}
