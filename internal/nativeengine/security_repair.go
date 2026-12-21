package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"
)

// Each grant applies to one service in one enrollment. No grant is inferred
// from a schedule, the availability of a binary, or an earlier enrollment.
const (
	repairPrefix   = "security.recover.v1."
	repairKind     = "security.recover"
	repairCooldown = 24 * time.Hour
	repairLifetime = 90 * time.Second
)

type repairPolicy struct {
	Project     string    `json:"project"`
	Agent       string    `json:"agent"`
	Enrollment  int64     `json:"enrollment"`
	Owner       string    `json:"owner"`
	Revision    string    `json:"revision"`
	State       string    `json:"state"`
	Service     string    `json:"service,omitempty"`
	Reason      string    `json:"reason,omitempty"`
	Changed     time.Time `json:"changed_at"`
	LastAttempt time.Time `json:"last_attempt"`
	Task        string    `json:"task,omitempty"`
	Verify      string    `json:"verify,omitempty"`
}

type securityRepairView struct {
	Revision      string     `json:"revision"`
	State         string     `json:"state"`
	Service       string     `json:"service,omitempty"`
	Reason        string     `json:"reason,omitempty"`
	Changed       *time.Time `json:"changed_at,omitempty"`
	LastAttempt   *time.Time `json:"last_attempt_at,omitempty"`
	CooldownUntil *time.Time `json:"cooldown_until,omitempty"`
	Unit          string     `json:"unit_state,omitempty"`
	Supported     bool       `json:"supported"`
	Eligible      []string   `json:"eligible"`
}

func knownUnit(unit string) string {
	switch unit {
	case "", "healthy", "failed", "stopped", "disabled", "absent", "forbidden":
		return unit
	}
	return "unknown"
}

func (n *securityNode) unitState(service string, now time.Time) string {
	if !n.repairCapable || !n.capable || !n.Online || !n.enrollment.Valid ||
		(n.Check != "ok" && n.Check != "review") || n.Checked == nil || !n.checkUpdated.Valid ||
		now.Sub(n.checkUpdated.Time) > 2*time.Minute || now.Sub(*n.Checked) > 2*time.Minute ||
		now.Sub(n.check.created.Time) > 5*time.Minute {
		return ""
	}
	unit, active, present := n.FailUnit, n.Fail2ban, n.Fail2banPresent
	if service == "crowdsec" {
		unit, active, present = n.CrowdUnit, n.CrowdSec, n.CrowdSecPresent
	} else if service != "fail2ban" {
		return ""
	}
	if unit == "healthy" || unit == "failed" {
		if present == nil || !*present || active == nil || *active != (unit == "healthy") {
			return "unknown"
		}
	}
	return unit
}

// Nodes without a grant need no stored policy or recovery view in scheduler
// snapshots. The UI and writes derive the same initial revision on demand.
func (n *securityNode) readRepair(raw []byte, pid string) {
	if len(raw) == 0 {
		return
	}
	var saved repairPolicy
	if json.Unmarshal(raw, &saved) == nil && saved.Revision != "" && saved.Project == pid && saved.Agent == n.agent &&
		n.enrollment.Valid && saved.Enrollment == n.enrollment.Time.UnixMicro() &&
		(saved.Service == "" || saved.Service == "fail2ban" || saved.Service == "crowdsec") {
		n.repair = &saved
	}
}

func (n *securityNode) repairSettings() repairPolicy {
	if n.repair != nil {
		return *n.repair
	}
	return repairPolicy{Revision: "registration-" + strconv.FormatInt(n.enrollment.Time.UnixMicro(), 10), State: "off"}
}

func (n *securityNode) repairView(now time.Time) *securityRepairView {
	p := n.repairSettings()
	view := &securityRepairView{Revision: p.Revision, State: p.State, Service: p.Service, Reason: p.Reason,
		Supported: n.repairCapable, Eligible: []string{}}
	if n.repair != nil && !n.repair.Changed.IsZero() {
		view.Changed = &n.repair.Changed
	}
	// Authorization persists across checks. Never present an earlier successful
	// recovery as evidence that the unit is still running.
	if !p.LastAttempt.IsZero() {
		view.LastAttempt = &p.LastAttempt
		if until := p.LastAttempt.Add(repairCooldown); now.Before(until) {
			view.CooldownUntil = &until
		}
	}
	for _, service := range []string{"fail2ban", "crowdsec"} {
		state := n.unitState(service, now)
		if p.Service == service {
			view.Unit = state
		}
		if state == "healthy" {
			view.Eligible = append(view.Eligible, service)
		}
	}
	return view
}

func (a *APIPlane) changeRepair(w http.ResponseWriter, r *http.Request, pid string, op *Operator) {
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	if !op.IsBootstrapSuperuser {
		fail(403, "owner required")
		return
	}
	var q struct {
		Project   string  `json:"project"`
		Node      string  `json:"node_id"`
		Service   *string `json:"service"`
		Revision  string  `json:"revision"`
		Confirmed bool    `json:"confirmed"`
	}
	if !securityWrite(r, &q) || q.Project != pid || !agentIDPattern.MatchString(q.Node) || q.Revision == "" || !q.Confirmed ||
		q.Service == nil || (*q.Service != "" && *q.Service != "crowdsec" && *q.Service != "fail2ban") {
		fail(400, "invalid recovery request")
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", securityPrefix+pid); err != nil {
		storageFailure(w)
		return
	}
	var locked string
	err = tx.QueryRowContext(ctx, `SELECT id FROM nodes WHERE id=$1 AND project_id=$2 AND status='active'
 AND management_mode='axottle_managed' FOR UPDATE`, q.Node, pid).Scan(&locked)
	if errors.Is(err, sql.ErrNoRows) {
		fail(404, "managed node not found")
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	owner, _, ok := a.authenticateOperator(r, tx)
	if !ok || owner.ID != op.ID || !owner.IsBootstrapSuperuser || !canCheckSecurity(owner) || !owner.allowsResource(r, pid) {
		fail(403, "owner required")
		return
	}
	cfg, err := readSchedule(ctx, tx, pid)
	if err != nil {
		storageFailure(w)
		return
	}
	nodes, err := securitySnapshot(ctx, tx, pid, q.Node, cfg.Minutes, false)
	if err != nil || len(nodes) != 1 {
		storageFailure(w)
		return
	}
	n := nodes[0]
	p := n.repairSettings()
	if p.Revision != q.Revision {
		fail(409, "recovery revision changed")
		return
	}
	if *q.Service != "" && (cfg.Minutes == 0 || p.Service != "" || n.unitState(*q.Service, time.Now()) != "healthy") {
		fail(409, "healthy service and active schedule required")
		return
	}
	if p.State == "verifying" {
		fail(409, "verification in progress")
		return
	}
	if p.State == "queued" {
		res, err := tx.ExecContext(ctx, `UPDATE agent_tasks SET status='canceled',finished_at=clock_timestamp(),updated_at=clock_timestamp(),
   error_message='Владелец отключил восстановление службы.' WHERE id=$1 AND node_id=$2 AND kind=$3 AND status='pending'`,
			p.Task, n.ID, repairKind)
		if err == nil && !oneSetupRow(res) {
			fail(409, "recovery already dispatched")
			return
		}
		if err != nil {
			storageFailure(w)
			return
		}
	}
	state := "off"
	if *q.Service != "" {
		state = "armed"
	}
	p = repairPolicy{Project: pid, Owner: owner.ID, Agent: n.agent, Enrollment: n.enrollment.Time.UnixMicro(),
		Service: *q.Service, LastAttempt: p.LastAttempt}
	if err = saveRepair(ctx, tx, n.ID, &p, state, ""); err != nil {
		storageFailure(w)
		return
	}
	if err = tx.Commit(); err != nil {
		storageFailure(w)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "revision": p.Revision})
}

func saveRepair(ctx context.Context, tx *sql.Tx, node string, p *repairPolicy, state, reason string) error {
	p.State, p.Reason, p.Changed, p.Revision = state, reason, time.Now().UTC(), randomHex(12)
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO system_settings(key,value_json) VALUES ($1,$2::jsonb)
 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=clock_timestamp()`, repairPrefix+node, raw)
	if err != nil {
		return err
	}
	actor, id := "system", "axottle-security"
	if state == "armed" || state == "off" {
		actor, id = "admin", p.Owner
	}
	meta, _ := json.Marshal(map[string]string{"project_id": p.Project, "service": p.Service, "reason": reason, "task_id": p.Task, "verification_id": p.Verify})
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,status,metadata_json)
 VALUES($1,$2,$3,'node',$4,'ok',$5::jsonb)`, actor, id, "security.recovery."+state, node, meta)
	if err != nil || (state != "blocked" && state != "recovered") {
		return err
	}
	severity, message := "info", "Работа службы "+p.Service+" подтверждена повторной проверкой."
	if state == "blocked" {
		severity, message = "warning", "Автовосстановление "+p.Service+" приостановлено. Проверьте службу и разрешение в разделе «Безопасность»."
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO node_events(node_id,agent_id,kind,severity,message,created_at,details_json)
 VALUES ($1,$2,'security.recovery',$3,$4,clock_timestamp(),$5::jsonb)`, node, p.Agent, severity, message, meta)
	return err
}
