package nativeengine

import (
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
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	pid, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	ctx := r.Context()
	filter := healthFlowFilter(r)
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
	if err := a.db.QueryRowContext(ctx, "SELECT count(*) "+openIncidentScope, pid, filter).Scan(&incidents); err != nil {
		storageFailure(w)
		return
	}
	rows, err := a.db.QueryContext(ctx, `
 WITH members AS (
 SELECT c.bundle_id,c.node_id,c.profile_role,c.applied_at,c.version_id=b.active_version_id AND n.status<>'removed' AS matches,
 n.cert_days_left,n.cert_checked_at,coalesce(a.last_metrics_at,s.updated_at) AS updated_at,s.cpu_percent,s.mem_percent,s.disk_percent,
 coalesce(a.last_metrics_at,s.updated_at) BETWEEN now()-interval '15 minutes' AND now()+interval '1 minute' AND coalesce(a.last_metrics_at,s.updated_at)>=coalesce(c.applied_at,'-infinity') AS recent,
 n.cert_checked_at BETWEEN now()-interval '24 hours' AND now()+interval '1 minute' AND n.cert_days_left IS NOT NULL AS cert_recent
 FROM connection_bundles b JOIN node_config_contributions c ON c.bundle_id=b.id AND c.status='active'
 JOIN nodes n ON n.id=c.node_id AND n.project_id=b.project_id
 LEFT JOIN agents a ON a.node_id=n.id LEFT JOIN node_current_status s ON s.node_id=n.id
 WHERE b.project_id=$1 AND ($2='' OR b.id=$2)
 ), stats AS (
 SELECT bundle_id,count(distinct node_id) AS applied,count(distinct node_id) FILTER(WHERE matches) AS matched,max(applied_at) AS since,
 count(distinct node_id) FILTER(WHERE recent) AS measured,max(updated_at) AS measured_at,
 max(cpu_percent) FILTER(WHERE recent) AS cpu,max(mem_percent) FILTER(WHERE recent) AS mem,max(disk_percent) FILTER(WHERE recent) AS disk,
 count(distinct node_id) FILTER(WHERE cert_recent) AS certs,max(cert_checked_at) AS cert_at,min(cert_days_left) FILTER(WHERE cert_recent) AS days
 FROM members GROUP BY bundle_id
 ), topology AS (
 SELECT bundle_id,count(*) AS stages,count(*) FILTER(WHERE n=1) AS singles FROM
 (SELECT bundle_id,profile_role,count(distinct node_id) AS n FROM members WHERE matches GROUP BY bundle_id,profile_role) grouped GROUP BY bundle_id
 )
 SELECT cb.id,cb.name,cb.status,cb.work_state,coalesce(cb.active_version_id,''),coalesce(cb.draft_version_id,''),`+observedUnitSQL+`,
 coalesce(s.applied,0),coalesce(s.matched,0),s.since,coalesce(s.measured,0),s.measured_at,s.cpu,s.mem,s.disk,coalesce(s.certs,0),s.cert_at,s.days,
 coalesce(t.stages,0),coalesce(t.singles,0),p.samples,p.latency,p.last_at,
 EXISTS(SELECT FROM core_flow_apply_operations o WHERE o.project_id=cb.project_id AND o.flow_id=cb.id AND o.status='reconciliation_required')
 FROM connection_bundles cb LEFT JOIN health_unit_status hus ON hus.connection_unit_id=cb.id
 LEFT JOIN stats s ON s.bundle_id=cb.id LEFT JOIN topology t ON t.bundle_id=cb.id
 CROSS JOIN LATERAL (SELECT count(*) AS samples,percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms) AS latency,max(checked_at) AS last_at
 FROM synthetic_probes WHERE connection_unit_id=cb.id AND checked_at>=greatest(s.since,now()-interval '24 hours') AND checked_at<=now()
 AND probe_level='level_4_route_synthetic_probe' AND probe_type IN ('connection_path','vless_attestation') AND status='ok' AND latency_ms>0) p
 WHERE cb.project_id=$1 AND ($2='' OR cb.id=$2) ORDER BY cb.name,cb.id`, pid, filter)
	if err != nil {
		storageFailure(w)
		return
	}
	defer rows.Close()
	units, flows := []map[string]any{}, []map[string]any{}
	total, healthy := 0, 0
	for rows.Next() {
		var id, name, status, work, active, draft, overall string
		var applied, matched, measured, certs, stages, singles, samples int
		var since, measuredAt, certAt, last sql.NullTime
		var cpu, mem, disk, latency sql.NullFloat64
		var days sql.NullInt64
		var pending bool
		if err := rows.Scan(&id, &name, &status, &work, &active, &draft, &overall, &applied, &matched, &since, &measured, &measuredAt, &cpu, &mem, &disk, &certs, &certAt, &days, &stages, &singles, &samples, &latency, &last, &pending); err != nil {
			storageFailure(w)
			return
		}

		state := "unknown"
		switch overall {
		case "healthy", "ok":
			state = "ok"
			healthy++
		case "critical", "down":
			state = "critical"
		case "degraded", "warning":
			state = "warning"
		}
		capacity := cell("unknown", "capacity_unavailable", measuredAt, measured, applied)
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
			if measured < applied && level == "ok" {
				capacity["code"] = "capacity_partial"
			}
		} else if measuredAt.Valid {
			capacity["code"] = "capacity_stale"
		}
		cert := cell("unknown", "certificate_metadata_partial", certAt, certs, applied)
		switch {
		case days.Valid && days.Int64 <= 0:
			cert["status"], cert["code"] = "critical", "certificate_expired"
		case days.Valid && days.Int64 <= 14:
			cert["status"], cert["code"] = "warning", "certificate_expiring"
		case days.Valid && certs == applied:
			cert["status"], cert["code"] = "ok", "certificate_ok"
		case certs == 0 && certAt.Valid:
			cert["code"] = "certificate_metadata_stale"
		}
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
		case draft != "" && draft != active && status != "applied":
			deploy = cell("warning", "deployment_change_waiting", since, matched, applied)
		case state == "ok":
			deploy = cell("ok", "deployment_verified", since, matched, applied)
		default:
			deploy = cell("unknown", "deployment_post_checks_unavailable", sql.NullTime{}, 0, applied)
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
		if last.Valid && time.Since(last.Time) > 15*time.Minute {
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
		if c := regionsByFlow[id]; c != nil {
			regions = c
		}
		item := map[string]any{"flow_id": id, "flow_name": name, "connection_unit_id": id, "unit_id": id, "name": name,
			"overall_status": overall, "status": state, "applied_nodes": applied, "routes_healthy": state == "ok",
			"capacity": capacity, "certificates": cert, "deployment": deploy, "config": config, "resilience": resilience,
			"latency": delay, "pool_eligibility": pools, "regional_reachability": regions, "samples": []any{}}
		units = append(units, item)
		if active != "" && status != "archived" && work != "archived" {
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
		"summary": map[string]any{"units_total": len(units), "units_healthy": healthy, "open_incidents": incidents}})
}
