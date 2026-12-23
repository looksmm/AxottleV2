package nativeengine

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"slices"
	"time"
)

const securityPrefix = "security.monitor.v1."

type securitySchedule struct {
	Minutes  int    `json:"minutes"`
	Revision string `json:"revision"`
}

func (s securitySchedule) valid() bool {
	return slices.Contains([]int{0, 15, 30, 60, 180, 360}, s.Minutes)
}
func readSchedule(ctx context.Context, db abuseQuerier, pid string) (securitySchedule, error) {
	var s securitySchedule
	var raw []byte
	err := db.QueryRowContext(ctx, `SELECT coalesce(s.value_json,'{"minutes":0,"revision":"initial"}'::jsonb)
 FROM projects p LEFT JOIN system_settings s ON s.key=$2 WHERE p.id=$1`, pid, securityPrefix+pid).Scan(&raw)
	if err != nil {
		return s, err
	}
	if json.Unmarshal(raw, &s) != nil || !s.valid() || s.Revision == "" {
		return s, errors.New("invalid security schedule")
	}
	return s, nil
}

type securityRequest struct {
	Project  string `json:"project"`
	Node     string `json:"node_id"`
	Revision string `json:"revision"`
	Minutes  *int   `json:"minutes"`
}

func securityWrite(r *http.Request, req any) bool {
	return strictJSONBody(r, req, 4096)
}

func strictJSONBody(r *http.Request, req any, limit int64) bool {
	var raw json.RawMessage
	if decodeJSONLimit(r, &raw, limit) != nil {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(req) == nil && d.Decode(&struct{}{}) == io.EOF
}
func (a *APIPlane) securityPanel(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	pid, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	ctx := r.Context()
	view := canSeeSecurity(op)
	abuse := op.Can("abuse.view") || op.Can("abuse.manage")
	manage := canCheckSecurity(op)
	if r.Method == "GET" && r.URL.Path == "/api/v1/security/overview" && (view || abuse) {
		w.Header().Set("Cache-Control", "no-store")
		reply := map[string]any{"project": pid, "now": time.Now().UTC()}
		if view {
			cfg, err := readSchedule(ctx, a.db, pid)
			if err != nil {
				storageFailure(w)
				return
			}
			nodes, err := readSecurity(ctx, a.db, pid, "", cfg.Minutes)
			if err != nil {
				storageFailure(w)
				return
			}
			// A slow inventory query can outlive a session or a project grant.
			// Apply the latest permissions before exposing the results and actions.
			current, _, allowed := a.authenticateOperator(r, nil)
			if !allowed || current.ID != op.ID || !current.allowsResource(r, pid) {
				writeJSON(w, 403, map[string]string{"error": "project access denied"})
				return
			}
			op = current
			view, manage = canSeeSecurity(op), canCheckSecurity(op)
			abuse = op.Can("abuse.view") || op.Can("abuse.manage")
			if !view && !abuse {
				writeJSON(w, 403, map[string]string{"error": "security permission required"})
				return
			}
			if view {
				reply["schedule"], reply["nodes"] = cfg, nodes
				reply["can_authorize_recovery"] = op.IsBootstrapSuperuser && manage
			}
		}
		reply["can_view"], reply["can_check"], reply["abuse"] = view, manage, abuse
		if abuse {
			reply["can_manage_incidents"] = op.Can("abuse.manage")
		}
		writeJSON(w, 200, reply)
		return
	}
	if !manage {
		writeJSON(w, 403, map[string]string{"error": "security permission required"})
		return
	}
	if r.Method == "PATCH" && r.URL.Path == "/api/v1/security/recovery" {
		a.changeRepair(w, r, pid, op)
		return
	}
	schedule := r.Method == "PATCH" && r.URL.Path == "/api/v1/security/schedule"
	if !schedule && !(r.Method == "POST" && r.URL.Path == "/api/v1/security/check") {
		writeJSON(w, 405, map[string]string{"error": "unsupported security operation"})
		return
	}
	var req securityRequest
	if !securityWrite(r, &req) || req.Project != pid || req.Revision == "" || (req.Node != "" && !agentIDPattern.MatchString(req.Node)) || schedule != (req.Minutes != nil) || (schedule && (req.Node != "" || !(securitySchedule{Minutes: *req.Minutes}).valid())) {
		writeJSON(w, 400, map[string]string{"error": "invalid security request"})
		return
	}
	v, err := securityChange(ctx, a.db, a.agents, req, func(tx *sql.Tx) (string, bool) {
		locked, _, ok := a.authenticateOperator(r, tx)
		if !ok || locked.ID != op.ID || !canCheckSecurity(locked) || !locked.allowsResource(r, pid) {
			return "", false
		}
		return locked.Username, true
	})
	switch {
	case errors.Is(err, errSecurityPermission):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "security permission required"})
	case errors.Is(err, errSecurityRevision):
		writeJSON(w, 409, map[string]string{"error": "security schedule changed"})
	case errors.Is(err, sql.ErrNoRows):
		writeJSON(w, 404, map[string]string{"error": "project or node not found"})
	case err != nil:
		storageFailure(w)
	default:
		writeJSON(w, 200, v)
	}
}

var errSecurityPermission = errors.New("security permission required")
var errSecurityRevision = errors.New("security schedule changed")

type securityResult struct {
	Schedule securitySchedule `json:"schedule"`
	Queued   int              `json:"queued"`
}

func securityChange(ctx context.Context, db *sql.DB, p *AgentPlane, req securityRequest, authorize func(*sql.Tx) (string, bool)) (securityResult, error) {
	var result securityResult
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	// Serialize periodic ticks, manual requests and schedule changes per project.
	_, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", securityPrefix+req.Project)
	if err != nil {
		return result, err
	}
	// Only internal ticks omit the operator. Refresh the session and grants
	// after any wait, holding the resulting share locks through commit.
	automatic := authorize == nil
	actor := "axottle-security"
	if !automatic {
		var ok bool
		actor, ok = authorize(tx)
		if !ok {
			return result, errSecurityPermission
		}
	}
	cfg, err := readSchedule(ctx, tx, req.Project)
	if err != nil {
		return result, err
	}
	if !automatic && cfg.Revision != req.Revision {
		return result, errSecurityRevision
	}
	result.Schedule = cfg
	finishOnly := automatic && cfg.Minutes == 0
	var wake []string
	action := "security.check.requested"
	if req.Minutes != nil {
		result.Schedule = securitySchedule{*req.Minutes, randomHex(12)}
		if automatic || !result.Schedule.valid() {
			return result, errors.New("invalid interval")
		}
		raw, _ := json.Marshal(result.Schedule)
		if _, err = tx.ExecContext(ctx, `INSERT INTO system_settings(key,value_json) VALUES($1,$2::jsonb)
  ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=now()`, securityPrefix+req.Project, raw); err != nil {
			return result, err
		}
		if result.Schedule.Minutes == 0 {
			// Serialize with the lease transaction. If a job was already taken,
			// keep watching its outcome, including an independent read.
			_, err = tx.ExecContext(ctx, `UPDATE agent_tasks t SET status='canceled',finished_at=clock_timestamp(),
   updated_at=clock_timestamp(),error_message='Проверки по расписанию отключены.'
   FROM nodes n WHERE n.id=t.node_id AND n.project_id=$1 AND t.kind='security.recover' AND t.status='pending'`, req.Project)
			if err != nil {
				return result, err
			}
		}
		action = "security.schedule.updated"
	} else {
		nodes, err := securitySnapshot(ctx, tx, req.Project, req.Node, cfg.Minutes, false)
		if err != nil {
			return result, err
		}
		if len(nodes) == 0 && req.Node != "" {
			return result, sql.ErrNoRows
		}
		gap := time.Minute
		if automatic {
			gap = time.Duration(cfg.Minutes) * time.Minute
		}
		for _, n := range nodes {
			inProgress := n.repair != nil && (n.repair.State == "queued" || n.repair.State == "verifying")
			if finishOnly && !inProgress {
				continue
			}
			if automatic && n.repair != nil && n.repair.Service != "" && n.repair.State != "blocked" {
				handled, queued, err := advanceRepair(ctx, tx, n)
				if err != nil {
					return result, err
				}
				if queued {
					result.Queued++
					wake = append(wake, n.ID)
				}
				if handled {
					continue
				}
			}
			if finishOnly || !n.Online {
				continue
			}
			before := result.Queued
			queue := func(kind string, payload []byte) error {
				queued, err := queueSecurityRead(ctx, tx, req.Project, actor, n, kind, payload, gap, automatic)
				if queued {
					result.Queued++
				}
				return err
			}
			// A second security.check would replace the verification report
			// in the latest-attempt snapshot before the monitor can consume it.
			// Egress Guard has an independent history and can still be checked.
			if n.capable && !inProgress {
				payload := []byte(`{"reason":"panel_security"}`)
				if !automatic {
					payload = []byte(`{"reason":"panel_security_manual"}`)
				}
				if err = queue("security.check", payload); err != nil {
					return result, err
				}
			}
			if n.firewall && len(n.Rules) > 0 {
				if err = queue("egress_guard.status", n.payload); err != nil {
					return result, err
				}
			}
			if result.Queued > before {
				wake = append(wake, n.ID)
			}
		}
	}
	if !automatic {
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,status,metadata_json)
   VALUES('admin',$1,$2,'project',$3,'ok',jsonb_build_object('project_id',$3::text,'node_id',$4::text,'minutes',$5::int,'queued',$6::int,'previous_minutes',$7::int))`, actor, action, req.Project, req.Node, result.Schedule.Minutes, result.Queued, cfg.Minutes)
		if err != nil {
			return result, err
		}
	}
	if err = tx.Commit(); err != nil {
		return result, err
	}
	if p != nil {
		for _, node := range wake {
			p.NotifyTarget(node)
		}
	}
	return result, nil
}

func (p *AgentPlane) runSecurityMonitor(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		if err := p.securityCycle(c); err != nil && ctx.Err() == nil {
			log.Print("native-agent: security checks deferred")
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (p *AgentPlane) securityCycle(ctx context.Context) error {
	rows, err := p.db.QueryContext(ctx, `SELECT p.id FROM projects p JOIN system_settings s ON s.key=$1||p.id WHERE s.value_json->>'minutes' IN ('15','30','60','180','360')
 OR EXISTS(SELECT FROM system_settings g JOIN nodes n ON g.key=$2||n.id
 JOIN agents a ON a.node_id=n.id AND a.id=g.value_json->>'agent'
 WHERE n.project_id=p.id AND n.management_mode='axottle_managed' AND n.status='active'
 AND g.value_json->>'project'=p.id AND g.value_json->>'state' IN ('queued','verifying')
 AND g.value_json->>'enrollment'=((extract(epoch from a.enrolled_at)*1000000)::bigint)::text)
 ORDER BY p.id`, securityPrefix, repairPrefix)
	if err != nil {
		return err
	}
	var projects []string
	for rows.Next() {
		var pid string
		if err = rows.Scan(&pid); err != nil {
			rows.Close()
			return err
		}
		projects = append(projects, pid)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	var failed error
	for _, pid := range projects {
		if _, err = securityChange(ctx, p.db, p, securityRequest{Project: pid}, nil); err != nil {
			failed = err
		}
	}
	return failed
}
