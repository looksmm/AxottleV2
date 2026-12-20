package nativeengine

import (
	"context"
	"database/sql"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/looksmm/AxottleV2-sdk/availability"
	"github.com/looksmm/AxottleV2-sdk/healthpolicy"
	"github.com/looksmm/AxottleV2/internal/regionprobe"
)

type readinessChange struct {
	Project  string       `json:"project"`
	ID       string       `json:"node_id"`
	Action   string       `json:"action"`
	Role     string       `json:"role"`
	Previous string       `json:"previous"`
	Sources  []netip.Addr `json:"sources"`
	Confirm  string       `json:"confirm"`
}
type readinessData struct {
	Role    string `json:"role"`
	Country string `json:"country"`
	IPv6    string `json:"ipv6"`
	API     int    `json:"api_port"`
	SSH     int    `json:"ssh_port"`
	InUse   bool   `json:"used"`
}

func readNodeSettings(ctx context.Context, db *sql.DB, pid, id string) (d readinessData, e error) {
	e = db.QueryRowContext(ctx, `SELECT coalesce(s.value_json->>'role','universal'),coalesce(n.country_code,''),
 coalesce((SELECT i.ip FROM node_ips i WHERE i.node_id=n.id AND i.family='v6' AND i.present AND NOT coalesce(i.standby,false)
 AND (i.ip LIKE '2%' OR i.ip LIKE '3%') ORDER BY i.is_primary DESC,i.last_seen_at DESC LIMIT 1),''),
 coalesce(n.node_port,0),coalesce(n.ssh_port,0),
 EXISTS(SELECT FROM node_config_contributions c JOIN connection_bundles b ON c.bundle_id=b.id AND b.active_version_id=c.version_id WHERE b.project_id=n.project_id AND c.node_id=n.id AND c.status='active')
 FROM nodes n LEFT JOIN system_settings s ON s.key='node.role.v1.'||n.id
 WHERE n.id=$1 AND n.project_id=$2 AND n.status='active' AND n.management_mode='axottle_managed'`, id, pid).Scan(&d.Role, &d.Country, &d.IPv6, &d.API, &d.SSH, &d.InUse)
	return
}
func regionSummary(job RegionCheckJob, country string) map[string]any {
	result := map[string]any{"state": job.State, "at": job.FinishedAt}
	if job.State != "done" {
		return result
	}
	for _, r := range job.Rows {
		if r.Mode == "direct" {
			codes := map[string]string{"Cloudflare": r.Cloudflare, "Google": resolveGoogleCode(r.Google), "YouTube": r.YouTube}
			result["codes"] = codes
			for _, c := range codes {
				if c != "" && country != "" && c != country {
					result["mismatch"] = true
				}
			}
		}
	}
	return result
}

// Use the same target validation for the UI and for each fresh POST.
// The assigned IPv6 address is checked on a copy of the inventory node.
func readinessTarget(n availability.Node, d readinessData, ipv6 bool) (availability.Node, string) {
	if ipv6 {
		if n.Relay != nil {
			return n, "TCP-ретранслятор принимает соединения только по IPv4"
		}
		if ip, err := netip.ParseAddr(d.IPv6); err != nil || !ip.Is6() || ip.Is4In6() {
			return n, "Нет подходящего адреса IPv6"
		}
		n.Target.IP = d.IPv6
	}
	if n.Paused || !n.Valid() {
		return n, "Проверка приостановлена или не задан публичный адрес"
	}
	return n, ""
}

func (a *APIPlane) readinessPanel(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	pid, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	if !canSeeSecurity(op) || r.Method != "GET" && !canCheckSecurity(op) {
		fail(403, "Недостаточно прав")
		return
	}
	ctx := r.Context()
	nodes, e := availability.Inventory(ctx, a.db, pid)
	if e != nil {
		storageFailure(w)
		return
	}
	if r.Method == "GET" {
		pol, _, err := healthpolicy.Load(ctx, a.db)
		if err != nil {
			storageFailure(w)
			return
		}
		iw, err := regionprobe.CurrentIW(ctx, a.db, pid)
		out := []map[string]any{}
		names := map[string]string{}
		for _, n := range nodes {
			names[n.ID] = n.Name
		}
		for _, n := range nodes {
			d, e := readNodeSettings(ctx, a.db, pid, n.ID)
			if e != nil {
				storageFailure(w)
				return
			}
			n.State.RefreshReadings(time.Now(), pol, names)
			events, historyErr := availability.History(ctx, a.db, pid, n.ID)
			total, bad := 0, 0
			for _, v := range events {
				if names[v.Source] == "" || v.At < time.Now().Add(-24*time.Hour).Unix() || v.Total <= 0 {
					continue
				}
				total += v.Total
				bad += v.Total - v.OK
			}
			_, frontReason := readinessTarget(n, d, false)
			_, ipv6Reason := readinessTarget(n, d, true)
			info := map[string]any{
				"node": n, "settings": d, "bad": bad, "total": total, "history": historyErr == nil,
				"region":          regionSummary(a.loadNodeRegionCheck(ctx, n.ID, pid), d.Country),
				"front_available": frontReason == "", "ipv6_available": ipv6Reason == "",
			}
			if reading, ok := iw[n.ID]; ok && err == nil {
				info["iw"] = reading
			}
			out = append(out, info)
		}
		writeJSON(w, 200, map[string]any{"nodes": out, "project": pid, "edit": canCheckSecurity(op) && op.Can("nodes.edit")})
		return
	}
	var q readinessChange
	if r.Method != "POST" || decodeJSONLimit(r, &q, 2048) != nil || q.Project != pid || q.ID == "" {
		fail(400, "Проверьте параметры")
		return
	}
	var n availability.Node
	for _, v := range nodes {
		if v.ID == q.ID {
			n = v
			break
		}
	}
	if n.ID == "" {
		fail(404, "Нет управляемой ноды")
		return
	}
	d, e := readNodeSettings(ctx, a.db, pid, n.ID)
	if e != nil {
		storageFailure(w)
		return
	}
	switch q.Action {
	case "role":
		if !op.Can("nodes.edit") || !slices.Contains([]string{"entry", "transit", "exit", "universal", "standby"}, q.Role) {
			fail(403, "Роль недоступна")
			return
		}
		if d.Role != q.Previous {
			fail(409, "Роль изменилась. Обновите список")
			return
		}
		res, e := a.db.ExecContext(ctx, `INSERT INTO system_settings(key,value_json,updated_at)
  SELECT 'node.role.v1.'||id,jsonb_build_object('role',$3::text),now() FROM nodes
  WHERE id=$1 AND project_id=$2 AND status='active' AND management_mode='axottle_managed'
  ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=now() WHERE system_settings.value_json->>'role'=$4`, q.ID, pid, q.Role, q.Previous)
		if e != nil || !oneSetupRow(res) {
			fail(409, "Роль не сохранена")
			return
		}
		a.recordAudit(ctx, op, "node.role", "node", q.ID, n.Name, q.Role, true)
		writeJSON(w, 200, map[string]string{"role": q.Role})
	case "region":
		job, e := a.startNodeRegionCheck(ctx, n.ID, pid)
		if e != nil {
			fail(409, "Проверка региона недоступна")
			return
		}
		writeJSON(w, 200, regionSummary(job, d.Country))
	case "front", "ipv6":
		target, reason := readinessTarget(n, d, q.Action == "ipv6")
		if reason != "" {
			fail(409, reason)
			return
		}
		if q.Action == "ipv6" {
			writeJSON(w, 200, availability.CheckAssigned(ctx, target.Target))
		} else {
			writeJSON(w, 200, target.CheckFront(ctx, nil))
		}
	case "inspect", "api", "ssh", "cleanup":
		if !n.Live || n.Agent == "" || d.API <= 0 || d.SSH <= 0 {
			fail(409, "Проверьте агента и порты в карточке")
			return
		}
		kind := "ufw.management.inspect"
		payload := map[string]any{"axottle_expected_agent_id": n.Agent, "node_port": d.API, "ssh_port": d.SSH}
		if q.Action != "inspect" {
			if !op.Can("nodes.edit") || q.Confirm != n.Name {
				fail(403, "Нужно подтвердить ноду")
				return
			}
			kind = "ufw.management.apply"
			payload["deadline"] = time.Now().Add(60 * time.Second).Unix()
			if q.Action == "cleanup" {
				if !d.InUse || d.API == 1234 || d.SSH == 1234 {
					fail(409, "Не подтверждён переход на Flow")
					return
				}
				payload["cleanup_starter"] = true
			} else {
				if len(q.Sources) == 0 || len(q.Sources) > 16 {
					fail(400, "Проверьте адреса")
					return
				}
				payload[q.Action+"_sources"] = q.Sources
			}
		}
		task, res, msg, e := a.runAgentTaskSync(ctx, n.ID, kind, payload, op.Username, 65*time.Second)
		if q.Action != "inspect" {
			a.recordAudit(ctx, op, "node.management."+q.Action, "node", q.ID, n.Name, task, e == nil)
		}
		if e != nil {
			if msg == "" || len(msg) > 380 {
				msg = "Проверьте задачу " + task
			}
			fail(409, msg)
			return
		}
		writeJSON(w, 200, res)
	default:
		fail(400, "Неизвестная операция")
	}
}
