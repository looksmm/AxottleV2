package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-sdk/healthpolicy"
)

// Only expose the node label, counters and security mode. Contributions can
// include server keys, and are never forwarded to the browser.
type flowEvidence struct {
	members                    []flowCell
	certExpected, certs        int
	certAt                     sql.NullTime
	days                       sql.NullInt64
	measured                   map[string]bool
	measuredAt                 sql.NullTime
	peak                       float64
	peakID, peakName, resource string
}

// Keep the member, configuration and certificate in the Flow. Only managed
// observations may contribute to current load and service checks.
const flowAgentJoins = ` LEFT JOIN agents a ON a.node_id=n.id AND n.management_mode IS DISTINCT FROM 'agentless'
 LEFT JOIN node_current_status s ON s.node_id=n.id AND n.management_mode IS DISTINCT FROM 'agentless' `

func (a *APIPlane) flowEvidence(ctx context.Context, pid, filter string) (map[string]*flowEvidence, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT b.id,n.name,c.profile_role,c.body_fragment_json,c.inbound_tags_json,
 coalesce(st.value_json#>>'{signal,status}'='incident',false),n.id,
 n.cert_days_left,n.cert_checked_at,`+validCPU+`,`+validMemory+`,`+validDisk+`,m.ts,
 (`+nodeMetricFresh+`) AND m.ts>=coalesce(c.applied_at,'-infinity') AS recent
 FROM connection_bundles b JOIN node_config_contributions c ON c.bundle_id=b.id AND c.status='active'
 AND c.version_id=b.active_version_id JOIN nodes n ON n.id=c.node_id AND n.project_id=b.project_id AND n.status<>'removed'
 LEFT JOIN system_settings st ON st.key='availability.v1.'||n.id AND st.value_json->>'project'=b.project_id
 AND st.updated_at>now()-interval '3 minutes' AND st.value_json->>'ip'=coalesce(n.ip::text,'')
 AND st.value_json->>'host'=lower(trim(trailing '.' from coalesce(n.domain,'')))
 AND n.management_mode='axottle_managed' AND n.status='active'
 AND NOT EXISTS(SELECT FROM node_suppressions su WHERE su.node_id=n.id AND su.state='active' AND su.revoked_at IS NULL AND (su.expires_at IS NULL OR su.expires_at>now()) AND su.suppress_health)
 LEFT JOIN agents a ON a.node_id=n.id AND n.management_mode IS DISTINCT FROM 'agentless'
 `+nodeLatestMetric+`
 WHERE b.project_id=$1 AND ($2='' OR b.id=$2) ORDER BY b.id,c.profile_role,n.name`, pid, filter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := map[string]*flowEvidence{}
	for rows.Next() {
		var id, name, role, nid string
		var incident bool
		var raw, tags []byte
		var days sql.NullInt64
		var at, measuredAt sql.NullTime
		var cpu, mem, disk sql.NullFloat64
		var recent sql.NullBool
		if err := rows.Scan(&id, &name, &role, &raw, &tags, &incident, &nid, &days, &at, &cpu, &mem, &disk, &measuredAt, &recent); err != nil {
			return nil, err
		}
		if all[id] == nil {
			all[id] = &flowEvidence{}
		}
		e := all[id]
		m := flowCell{"name": name, "role": role}
		if incident {
			m["availability_node"] = nid
		}
		if measuredAt.Valid && measuredAt.Time.After(e.measuredAt.Time) {
			e.measuredAt = measuredAt
		}
		if recent.Bool {
			// One measured member can appear in more than one role. Keep the
			// identity, resource and value of the peak from the same observation.
			for i, v := range []sql.NullFloat64{cpu, mem, disk} {
				if !v.Valid {
					continue
				}
				k := [3]string{"cpu", "memory", "disk"}[i]
				m[k] = v.Float64
				if e.measured == nil {
					e.measured = map[string]bool{}
				}
				e.measured[nid] = true
				if e.peakID == "" || v.Float64 > e.peak || v.Float64 == e.peak && nid < e.peakID {
					e.peak, e.resource, e.peakID, e.peakName = v.Float64, k, nid, name
				}
			}
		}
		if realityOnly(raw, tags, role) {
			m["security"] = "reality"
		} else {
			e.certExpected++
			if at.Valid && at.Time.After(e.certAt.Time) {
				e.certAt = at
			}
			if at.Valid && days.Valid && time.Since(at.Time) <= 24*time.Hour && time.Until(at.Time) <= time.Minute {
				e.certs++
				if !e.days.Valid || days.Int64 < e.days.Int64 {
					e.days = days
				}
				m["cert_days_left"] = days.Int64
			}
		}
		e.members = append(e.members, m)
	}
	return all, rows.Err()
}

func realityOnly(raw, tags []byte, role string) bool {
	var owned []string
	in := contributionInbounds(raw, tags, role)
	if len(in) == 0 || json.Unmarshal(tags, &owned) != nil || len(in) != len(owned) {
		return false
	}
	for _, i := range in {
		if !strings.EqualFold(i.StreamSettings.Security, "reality") {
			return false
		}
	}
	return true
}

func (e flowEvidence) certificateCell(applied int) flowCell {
	expected := e.certExpected + max(0, applied-len(e.members))
	if applied > 0 && expected == 0 {
		return cell("not_applicable", "certificate_reality", sql.NullTime{}, 0, 0)
	}
	c := cell("unknown", "certificate_metadata_partial", e.certAt, e.certs, expected)
	if e.days.Valid {
		c["days_left"] = e.days.Int64
	}
	switch {
	case e.days.Valid && e.days.Int64 <= 0:
		c["status"], c["code"] = "critical", "certificate_expired"
	case e.days.Valid && e.days.Int64 <= 14:
		c["status"], c["code"] = "warning", "certificate_expiring"
	case e.days.Valid && e.certs == expected:
		c["status"], c["code"] = "ok", "certificate_ok"
	case e.certs == 0 && e.certAt.Valid:
		c["code"] = "certificate_metadata_stale"
	}
	return c
}

type entryCheck struct {
	Timing   *healthpolicy.TunnelTiming `json:"timing,omitempty"`
	Kind     string                     `json:"check_kind,omitempty"`
	Name     string                     `json:"name"`
	Status   string                     `json:"status"`
	Code     string                     `json:"code,omitempty"`
	Latency  int                        `json:"latency_ms,omitempty"`
	SiteHTTP int                        `json:"site_http,omitempty"`
}

func tunnelEvidence(raw []byte, active string, at, since sql.NullTime, pending bool) flowCell {
	var snapshot struct {
		Source   string
		Expected int          `json:"expected_paths"`
		Known    *bool        `json:"paths_known"`
		Version  string       `json:"active_revision"`
		Checks   []entryCheck `json:"entry_checks"`
		Excluded int          `json:"direct_excluded"`
		Direct   int          `json:"direct_paths"`
	}
	if json.Unmarshal(raw, &snapshot) != nil || snapshot.Source != "axottle_xray" || active == "" || snapshot.Version != active || pending || !at.Valid || at.Time.Before(since.Time) || time.Until(at.Time) > time.Minute || len(snapshot.Checks) == 0 {
		return nil
	}
	if time.Since(at.Time) > tunnelTTL(raw) {
		return cell("unknown", "tunnel_stale", at, 0, len(snapshot.Checks))
	}
	success, failed := 0, 0
	for _, c := range snapshot.Checks {
		if c.Status == "ok" && c.Latency > 0 {
			success++
		}
		if c.Status == "failed" {
			failed++
		}
	}
	state, code := "ok", "tunnel_ok"
	switch {
	case failed > 0 && success == 0:
		state, code = "critical", "tunnel_failed"
	case failed > 0:
		state, code = "warning", "tunnel_partial"
	case success < len(snapshot.Checks):
		state, code = "unknown", "tunnel_incomplete"
	}
	c := cell(state, code, at, success+failed, len(snapshot.Checks))
	c["direct_paths"] = snapshot.Direct
	c["expires_at"] = at.Time.Add(tunnelTTL(raw))
	c["checked_paths"] = success + failed
	if snapshot.Known != nil {
		c["paths_known"] = *snapshot.Known
	}
	if snapshot.Expected > 0 {
		c["expected_paths"] = snapshot.Expected
		c["expected_evidence"] = snapshot.Expected
	} else if snapshot.Known != nil && !*snapshot.Known {
		delete(c, "expected_evidence")
	}
	if code == "tunnel_incomplete" {
		c["freshness"] = "partial"
	}
	c["checks"], c["successful"], c["failed"], c["direct_excluded"] = snapshot.Checks, success, failed, snapshot.Excluded
	return c
}

func tunnelTTL(raw []byte) time.Duration {
	var meta struct {
		Source string
		TTL    int `json:"ttl_seconds"`
	}
	if json.Unmarshal(raw, &meta) == nil && meta.Source == "axottle_xray" {
		switch meta.TTL {
		case 1200, 2100, 3900:
			return time.Duration(meta.TTL) * time.Second
		}
	}
	return 15 * time.Minute
}
