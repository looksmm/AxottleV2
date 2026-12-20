package nativeengine

import (
	"context"
	"database/sql"
	"net/http"
	"time"
)

// Analytics cells have independent evidence clocks. A service heartbeat is
// not a TLS check, a deployment receipt, or a measurement of tunnel latency.
type flowCell map[string]any

func cell(status, code string, at sql.NullTime, have, want int) flowCell {
	freshness := "fresh"
	switch {
	case status == "not_applicable":
		freshness = "not_applicable"
	case have == 0 && at.Valid:
		freshness = "stale"
	case have == 0:
		freshness = "unknown"
	case have < want:
		freshness = "partial"
	}
	c := flowCell{"status": status, "code": code, "freshness": freshness, "available_evidence": have, "expected_evidence": want, "affected_nodes": []any{}}
	if at.Valid {
		c["observed_at"] = at.Time
	}
	return c
}

func (a *APIPlane) handleHealthUnitAnalytics(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireAny(w, r, "health.view", "health.manage")
	if !ok {
		return
	}
	pid, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	a.writeFlowAnalytics(w, r.Context(), pid, healthFlowFilter(r))
}

func (a *APIPlane) writeFlowAnalytics(w http.ResponseWriter, ctx context.Context, pid, filter string) {
	evidence, err := a.flowEvidence(ctx, pid, filter)
	if err != nil {
		storageFailure(w)
		return
	}
	var regional bool
	if err := a.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM external_probe_providers WHERE status='enabled' AND id NOT LIKE 'probe-v1-%')").Scan(&regional); err != nil {
		storageFailure(w)
		return
	}
	poolsByFlow, err := a.poolCoverage(ctx, pid, filter)
	if err != nil {
		storageFailure(w)
		return
	}
	regionsByFlow, err := a.regionalCoverage(ctx, pid, filter)
	if err != nil {
		storageFailure(w)
		return
	}
	var incidents, metrics int
	if err := a.db.QueryRowContext(ctx, "SELECT count(*) "+a.incidentScope(ctx), pid, filter).Scan(&incidents); err != nil {
		storageFailure(w)
		return
	}
	rows, err := a.db.QueryContext(ctx, `
 WITH members AS (
 SELECT c.bundle_id,c.node_id,c.profile_role,c.applied_at,n.management_mode<>'agentless' AS expects_metrics,c.version_id=b.active_version_id AND n.status<>'removed' AS matches,
 coalesce(a.last_metrics_at,s.updated_at) AS updated_at,s.cpu_percent,s.mem_percent,s.disk_percent,
 coalesce(a.last_metrics_at,s.updated_at) BETWEEN now()-interval '15 minutes' AND now()+interval '1 minute' AND coalesce(a.last_metrics_at,s.updated_at)>=coalesce(c.applied_at,'-infinity') AND (s.cpu_percent IS NOT NULL OR s.mem_percent IS NOT NULL OR s.disk_percent IS NOT NULL) AS recent
 FROM connection_bundles b JOIN node_config_contributions c ON c.bundle_id=b.id AND c.status='active'
 JOIN nodes n ON n.id=c.node_id AND n.project_id=b.project_id
 `+flowAgentJoins+`
 WHERE b.project_id=$1 AND ($2='' OR b.id=$2)
 ), stats AS (
 SELECT bundle_id,count(distinct node_id) AS applied,count(distinct node_id) FILTER(WHERE matches) AS matched,max(applied_at) AS since,
 count(distinct node_id) FILTER(WHERE expects_metrics) AS expected, count(distinct node_id) FILTER(WHERE recent) AS measured,max(updated_at) AS measured_at,
 max(cpu_percent) FILTER(WHERE recent) AS cpu,max(mem_percent) FILTER(WHERE recent) AS mem,max(disk_percent) FILTER(WHERE recent) AS disk
 FROM members GROUP BY bundle_id
 ), topology AS (
 SELECT bundle_id,count(*) AS stages,count(*) FILTER(WHERE n=1) AS singles FROM
 (SELECT bundle_id,profile_role,count(distinct node_id) AS n FROM members WHERE matches GROUP BY bundle_id,profile_role) grouped GROUP BY bundle_id
 )
 SELECT cb.id,cb.name,cb.status,cb.work_state,coalesce(cb.active_version_id,''),coalesce(cb.draft_version_id,''),`+observedUnitSQL+`,
 coalesce(s.applied,0),coalesce(s.matched,0),s.since,coalesce(s.expected,0),coalesce(s.measured,0),s.measured_at,s.cpu,s.mem,s.disk,v.version_number,v.applied_at,v.status,hus.components_json,hus.last_checked_at,
 coalesce(t.stages,0),coalesce(t.singles,0),p.samples,p.latency,p.last_at,
 EXISTS(SELECT FROM core_flow_apply_operations o WHERE o.project_id=cb.project_id AND o.flow_id=cb.id AND o.status='reconciliation_required')
 FROM connection_bundles cb LEFT JOIN health_unit_status hus ON hus.connection_unit_id=cb.id
 LEFT JOIN connection_bundle_versions v ON v.bundle_id=cb.id AND v.id=cb.active_version_id
 LEFT JOIN stats s ON s.bundle_id=cb.id LEFT JOIN topology t ON t.bundle_id=cb.id
 CROSS JOIN LATERAL (SELECT count(*) AS samples,percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms) AS latency,max(checked_at) AS last_at
 FROM synthetic_probes WHERE connection_unit_id=cb.id AND checked_at>=greatest(v.applied_at,s.since,now()-interval '24 hours') AND checked_at<=now()
 AND (nullif(details_json->>'active_revision','') IS NULL OR details_json->>'active_revision'=cb.active_version_id)
 AND probe_level='level_4_route_synthetic_probe' AND probe_type IN ('connection_path','vless_attestation') AND status='ok' AND latency_ms>0) p
 WHERE cb.project_id=$1 AND ($2='' OR cb.id=$2) ORDER BY cb.name,cb.id`, pid, filter)
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	units, flows := []map[string]any{}, []map[string]any{}
	total, healthy, catalogHealthy := 0, 0, 0
	for rows.Next() {
		var id, name, status, work, active, draft, overall string
		var applied, matched, expected, measured, stages, singles, samples int
		var since, measuredAt, appliedAt, checkedAt, last sql.NullTime
		var cpu, mem, disk, latency sql.NullFloat64
		var version sql.NullInt64
		var versionStatus sql.NullString
		var components []byte
		var pending bool
		if err := rows.Scan(&id, &name, &status, &work, &active, &draft, &overall, &applied, &matched, &since, &expected, &measured, &measuredAt, &cpu, &mem, &disk, &version, &appliedAt, &versionStatus, &components, &checkedAt, &stages, &singles, &samples, &latency, &last, &pending); err != nil {
			storageFailure(w)
			return
		}

		state := "unknown"
		switch overall {
		case "healthy", "ok":
			state = "ok"
			catalogHealthy++
		case "critical", "down":
			state = "critical"
		case "degraded", "warning":
			state = "warning"
		}
		capacity := cell("unknown", "capacity_unavailable", measuredAt, measured, expected)
		if measured > 0 {
			load, resource := cpu.Float64, "cpu"
			if mem.Float64 > load {
				load, resource = mem.Float64, "memory"
			}
			if disk.Float64 > load {
				load, resource = disk.Float64, "disk"
			}
			level := "ok"
			if load >= 90 {
				level = "critical"
			} else if load >= 75 {
				level = "warning"
			}
			capacity["status"], capacity["code"] = level, "capacity_"+level
			capacity["max_utilization_percent"], capacity["max_utilization_resource"] = load, resource
			if measured < expected && level == "ok" {
				capacity["code"] = "capacity_partial"
			}
		} else if measuredAt.Valid {
			capacity["code"] = "capacity_stale"
		}
		e := evidence[id]
		if e == nil {
			e = &flowEvidence{}
		}
		cert := e.certificateCell(applied)
		tunnel := tunnelEvidence(components, active, checkedAt, since, pending)
		deploy := cell("unknown", "deployment_post_checks_unavailable", since, 0, 0)
		switch {
		case pending || work == "drift_detected":
			deploy = cell("critical", "deployment_drift_detected", since, 0, 0)
		case status == "apply_failed" || work == "apply_failed":
			deploy = cell("critical", "deployment_apply_failed", since, 0, 0)
		case work == "applying" || status == "applying":
			deploy = cell("warning", "deployment_apply_in_progress", since, 0, 0)
		case active == "" || applied == 0:
			deploy = cell("unknown", "deployment_result_unavailable", since, 0, 0)
		case matched != applied:
			deploy = cell("warning", "deployment_partial", since, matched, applied)
		case appliedAt.Valid && versionStatus.String == "applied":
			deploy = cell("ok", "deployment_applied", appliedAt, matched, applied)
		case state == "ok":
			deploy = cell("ok", "deployment_verified", since, matched, applied)
		default:
			deploy = cell("unknown", "deployment_post_checks_unavailable", sql.NullTime{}, 0, applied)
		}
		deploy["draft_pending"] = draft != "" && draft != active && (status != "applied" || work == "dirty")
		if version.Valid {
			deploy["version"] = version.Int64
		}
		config := cell("unknown", "config_no_applied_nodes", since, 0, 0)
		if applied > 0 {
			config = cell("ok", "config_ok", since, matched, applied)
			if pending || work == "drift_detected" || matched != applied {
				config["status"], config["code"] = "warning", "config_drift"
			}
		}
		resilience := cell("unknown", "topology_unknown", since, 0, 0)
		if stages > 0 {
			resilience = cell("ok", "topology_redundant", since, stages, stages)
			if singles > 0 {
				resilience["status"], resilience["code"] = "warning", "topology_single_point"
			}
			resilience["stage_count"], resilience["single_point_stages"] = stages, singles
		}
		delay := cell("unknown", "latency_unavailable", last, 0, 0)
		if last.Valid && time.Since(last.Time) > tunnelTTL(components) {
			delay = cell("unknown", "latency_stale", last, 0, samples)
		} else if latency.Valid && !pending {
			level := "ok"
			if latency.Float64 > 1500 {
				level = "critical"
			} else if latency.Float64 > 500 {
				level = "warning"
			}
			delay = cell(level, "latency_"+level, last, samples, samples)
			delay["p95_latency_ms"], delay["latency_sample_count"] = latency.Float64, samples
		}
		pools := cell("unknown", "pool_snapshot_unavailable", sql.NullTime{}, 0, 0)
		pools["pools"] = []any{}
		regions := cell("unknown", "regional_unchecked", sql.NullTime{}, 0, 0)
		regions["regions"] = []any{}
		if !pending && stages > 0 {
			pools = cell("not_applicable", "pool_not_required", sql.NullTime{}, 0, 0)
			pools["pools"] = []any{}
		}
		if c := poolsByFlow[id]; c != nil && !pending {
			pools = c
		}
		if !regional {
			regions = cell("not_applicable", "regional_not_configured", sql.NullTime{}, 0, 0)
		}
		if c := regionsByFlow[id]; c != nil {
			regions = c
		}
		item := map[string]any{"flow_id": id, "active_version_id": active, "flow_name": name, "connection_unit_id": id, "unit_id": id, "name": name,
			"overall_status": overall, "status": state, "applied_nodes": applied, "routes_healthy": state == "ok",
			"members": e.members, "capacity": capacity, "certificates": cert, "deployment": deploy, "config": config, "resilience": resilience,
			"latency": delay, "pool_eligibility": pools, "regional_reachability": regions, "samples": []any{}}
		if tunnel != nil {
			item["tunnel"] = tunnel
			// Previous successes are not evidence for a failed or incomplete run.
			if tunnel["status"] != "ok" {
				item["latency"] = tunnel
			}
		}
		units = append(units, item)
		if active != "" && status != "archived" && work != "archived" {
			// totals covers exactly the returned live flows. The catalog also
			// includes archived rows and drafts with retained observations.
			if state == "ok" {
				healthy++
			}
			total += applied
			metrics += measured
			flows = append(flows, item)
		}
	}
	if rows.Err() != nil {
		storageFailure(w)
		return
	}
	now := time.Now().UTC()
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, 200, map[string]any{"generated_at": now, "checked_at": now, "flows": flows, "units": units, "items": units, "routes": []any{}, "samples": []any{},
		"totals":  map[string]any{"flows": len(flows), "applied_nodes": total, "fresh_metric_nodes": metrics, "healthy": healthy},
		"summary": map[string]any{"units_total": len(units), "units_healthy": catalogHealthy, "open_incidents": incidents}})
}
