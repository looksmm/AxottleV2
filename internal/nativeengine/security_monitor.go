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

func securityWrite(r *http.Request, req *securityRequest) bool {
	var raw json.RawMessage
	if decodeJSONLimit(r, &raw, 4096) != nil {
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
		reply := map[string]any{"project": pid, "can_check": manage, "can_view": view, "abuse": abuse, "now": time.Now().UTC()}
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
			reply["schedule"], reply["nodes"] = cfg, nodes
		}
		writeJSON(w, 200, reply)
		return
	}
	if !manage {
		writeJSON(w, 403, map[string]string{"error": "security permission required"})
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
	v, err := securityChange(ctx, a.db, a.agents, req, op.Username, false)
	switch {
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

var errSecurityRevision = errors.New("security schedule changed")

type securityResult struct {
	Schedule securitySchedule `json:"schedule"`
	Queued   int              `json:"queued"`
}

func securityChange(ctx context.Context, db *sql.DB, p *AgentPlane, req securityRequest, actor string, automatic bool) (securityResult, error) {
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
	cfg, err := readSchedule(ctx, tx, req.Project)
	if err != nil {
		return result, err
	}
	if !automatic && cfg.Revision != req.Revision {
		return result, errSecurityRevision
	}
	result.Schedule = cfg
	if automatic && cfg.Minutes == 0 {
		return result, nil
	}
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
		action = "security.schedule.updated"
	} else {
		nodes, err := readSecurity(ctx, tx, req.Project, req.Node, cfg.Minutes)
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
			if !n.Online {
				continue
			}
			before := result.Queued
			queue := func(kind string, previous securityTaskInfo, payload []byte) error {
				if previous.agent.String == n.agent && time.Since(previous.created.Time) < gap {
					return nil
				}
				id := "tk_" + randomHex(12)
				if err := validateTaskSize(id, kind, payload); err != nil {
					return err
				}
				// Only the two read tasks below. A busy agent keeps its in-flight request.
				rs, e := tx.ExecContext(ctx, `INSERT INTO agent_tasks(id,node_id,agent_id,kind,payload_json,created_by)
     SELECT $1,n.id,$3,$4,$5::jsonb,$6 FROM nodes n WHERE n.id=$2 AND n.project_id=$7 AND n.status='active' AND n.management_mode='axottle_managed'
     AND NOT EXISTS(SELECT FROM agent_tasks WHERE node_id=n.id AND kind=$4 AND
      (status='pending' OR status='leased' OR (status='running' AND coalesce(lease_expires_at,updated_at+interval '5 minutes')>now())))
     FOR SHARE OF n`,
					id, n.ID, n.agent, kind, payload, actor, req.Project)
				if e != nil {
					return e
				}
				count, e := rs.RowsAffected()
				result.Queued += int(count)
				return e
			}
			if n.capable {
				if err = queue("security.check", n.check, []byte(`{"reason":"panel_security"}`)); err != nil {
					return result, err
				}
			}
			if n.firewall && len(n.Rules) > 0 {
				if err = queue("egress_guard.status", n.guard, n.payload); err != nil {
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
	rows, err := p.db.QueryContext(ctx, `SELECT p.id FROM projects p JOIN system_settings s ON s.key=$1||p.id WHERE s.value_json->>'minutes' IN ('15','30','60','180','360') ORDER BY p.id`, securityPrefix)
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
		if _, err = securityChange(ctx, p.db, p, securityRequest{Project: pid}, "axottle-security", true); err != nil {
			failed = err
		}
	}
	return failed
}
