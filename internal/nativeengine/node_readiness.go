package nativeengine

import (
	"context"
	"database/sql"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/availabilitystore"
	"github.com/looksmm/AxottleV2-engine/runtime/healthstore"
	"github.com/looksmm/AxottleV2-sdk/availability"
	"github.com/looksmm/AxottleV2/internal/regionprobe"
)

type readinessChange struct {
	Seconds  int          `json:"seconds"`
	GuardID  string       `json:"guard_id"`
	SSHPort  int          `json:"ssh_port"`
	Backup   bool         `json:"backup_confirmed"`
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

const readinessSettingsSQL = `SELECT n.id,CASE WHEN n.node_type='subscription' THEN 'subscription' ELSE coalesce(s.value_json->>'role','universal') END,coalesce(n.country_code,''),
 coalesce((SELECT i.ip FROM node_ips i WHERE i.node_id=n.id AND i.family='v6' AND i.present AND NOT coalesce(i.standby,false)
 AND (i.ip LIKE '2%' OR i.ip LIKE '3%') ORDER BY i.is_primary DESC,i.last_seen_at DESC LIMIT 1),''),
 coalesce(n.node_port,0),coalesce(n.ssh_port,0),
 EXISTS(SELECT FROM node_config_contributions c JOIN connection_bundles b ON c.bundle_id=b.id AND b.active_version_id=c.version_id WHERE b.project_id=n.project_id AND c.node_id=n.id AND c.status='active')
 FROM nodes n LEFT JOIN system_settings s ON s.key='node.role.v1.'||n.id
 WHERE n.project_id=$1 AND n.id=ANY($2::text[]) AND n.status='active' AND n.management_mode='axottle_managed'`

func readNodeSettings(ctx context.Context, db *sql.DB, pid string, ids []string) (map[string]readinessData, error) {
	rows, err := db.QueryContext(ctx, readinessSettingsSQL, pid, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make(map[string]readinessData, len(ids))
	for rows.Next() {
		var id string
		var d readinessData
		if err := rows.Scan(&id, &d.Role, &d.Country, &d.IPv6, &d.API, &d.SSH, &d.InUse); err != nil {
			return nil, err
		}
		list[id] = d
	}
	return list, rows.Err()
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
	w.Header().Set("Cache-Control", "no-store")
	if !op.allowsResource(r, pid) || !canSeeSecurity(op) || r.Method != "GET" && !canCheckSecurity(op) {
		fail(403, "Недостаточно прав")
		return
	}
	ctx := r.Context()
	var q readinessChange
	if r.Method != "GET" {
		if r.Method != "POST" || decodeJSONLimit(r, &q, 2048) != nil || q.Project != pid || q.ID == "" {
			fail(400, "Проверьте параметры")
			return
		}
		switch q.Action {
		case "ssh_plan", "ssh_apply", "ssh_status", "ssh_confirm",
			"ssh_lock_plan", "ssh_lock_apply", "ssh_lock_status", "ssh_lock_cancel":
			a.guardedSSH(w, r, op, q)
			return
		}
	}
	nodes, e := availabilitystore.Inventory(ctx, a.db, pid)
	if e != nil {
		storageFailure(w)
		return
	}
	if r.Method == "GET" {
		pol, _, err := healthstore.Load(ctx, a.db)
		if err != nil {
			storageFailure(w)
			return
		}
		now := time.Now().UTC()
		iw, iwErr := regionprobe.CurrentIW(ctx, a.db, pid)
		out := make([]map[string]any, 0, len(nodes))
		names := make(map[string]string, len(nodes))
		ids := make([]string, 0, len(nodes))
		for _, n := range nodes {
			names[n.ID] = n.Name
			ids = append(ids, n.ID)
		}
		settings, err := readNodeSettings(ctx, a.db, pid, ids)
		if err != nil {
			storageFailure(w)
			return
		}
		history, historyErr := readinessHistory(ctx, a.db, pid, ids, now)
		regions, regionErr := a.readinessRegions(ctx, pid, ids, now)
		for _, n := range nodes {
			d, exists := settings[n.ID]
			if !exists {
				continue
			}
			n.State.RefreshReadings(now, pol, names)
			stats := history[n.ID]
			job := regions[n.ID]
			switch {
			case n.Agent == "":
				job = RegionCheckJob{State: "no_agent"}
			case regionErr != nil:
				job = RegionCheckJob{State: "unavailable"}
			case job.AgentID != n.Agent:
				job = RegionCheckJob{State: "idle"}
			}
			_, frontReason := readinessTarget(n, d, false)
			_, ipv6Reason := readinessTarget(n, d, true)
			info := map[string]any{
				"node": n, "settings": d, "bad": stats.bad, "total": stats.total, "history": historyErr == nil && !stats.invalid,
				"region":          regionSummary(job, d.Country),
				"front_available": frontReason == "", "ipv6_available": ipv6Reason == "",
			}
			if reading, ok := iw[n.ID]; ok && iwErr == nil {
				info["iw"] = reading
			}
			out = append(out, info)
		}
		current, _, ok := a.authenticateOperator(r, nil)
		if !ok || current.ID != op.ID || !current.allowsResource(r, pid) || !canSeeSecurity(current) {
			fail(403, "Недостаточно прав")
			return
		}
		writeJSON(w, 200, map[string]any{"nodes": out, "project": pid, "now": now.Unix(), "iw_available": iwErr == nil, "can_check": canCheckSecurity(current), "edit": canCheckSecurity(current) && current.Can("nodes.edit")})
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
	settings, e := readNodeSettings(ctx, a.db, pid, []string{n.ID})
	if e != nil {
		storageFailure(w)
		return
	}
	d, exists := settings[n.ID]
	if !exists {
		fail(404, "Нет управляемой ноды")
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
		a.saveReadinessRole(w, r, op, q)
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

// Lock the node before reading its role again. A concurrent transfer,
// mode change or removal must not carry a pending edit to a different owner.
func (a *APIPlane) saveReadinessRole(w http.ResponseWriter, r *http.Request, op *Operator, q readinessChange) {
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	var name string
	err = tx.QueryRowContext(ctx, `SELECT name FROM nodes WHERE id=$1 AND project_id=$2 AND status='active'
 AND management_mode='axottle_managed' AND node_type NOT IN ('bot_runner','subscription') FOR UPDATE`, q.ID, q.Project).Scan(&name)
	if err == sql.ErrNoRows {
		writeJSON(w, 409, map[string]string{"error": "Нода изменилась. Обновите список"})
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	// Only the implicit default can be created. A deleted role must
	// not be recreated by an edit based on a non-default draft.
	var result sql.Result
	key := "node.role.v1." + q.ID
	if q.Previous == "universal" {
		result, err = tx.ExecContext(ctx, `INSERT INTO system_settings(key,value_json,updated_at)
 VALUES($1,jsonb_build_object('role',$2::text),statement_timestamp())
 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=excluded.updated_at
 WHERE coalesce(system_settings.value_json->>'role','universal')='universal'`, key, q.Role)
	} else {
		result, err = tx.ExecContext(ctx, `UPDATE system_settings SET value_json=jsonb_build_object('role',$2::text),updated_at=statement_timestamp()
 WHERE key=$1 AND value_json->>'role'=$3`, key, q.Role, q.Previous)
	}
	if err != nil {
		storageFailure(w)
		return
	}
	if !oneSetupRow(result) {
		writeJSON(w, 409, map[string]string{"error": "Роль изменилась. Обновите список"})
		return
	}
	current, _, ok := a.authenticateOperator(r, tx)
	if !ok || current.ID != op.ID || !current.allowsResource(r, q.Project) || !canCheckSecurity(current) || !current.Can("nodes.edit") {
		writeJSON(w, 403, map[string]string{"error": "Недостаточно прав"})
		return
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_log
 (actor_type,actor_id,action,resource_type,resource_id,resource_name,summary,status,metadata_json,created_at)
 VALUES('admin',$1,'node.role','node',$2,$3,$4,'ok',jsonb_build_object('previous',$5::text,'project_id',$6::text),statement_timestamp())`,
		current.Username, q.ID, name, q.Role, q.Previous, q.Project)
	if err != nil || tx.Commit() != nil {
		storageFailure(w)
		return
	}
	writeJSON(w, 200, map[string]string{"role": q.Role})
}
