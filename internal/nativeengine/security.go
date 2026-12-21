package nativeengine

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-sdk/networkstatus"
)

func canSeeSecurity(op *Operator) bool {
	return op.Can("nodes.view") && (op.Can("security.view") || op.Can("security.manage"))
}
func canCheckSecurity(op *Operator) bool {
	return canSeeSecurity(op) && op.Can("security.manage") && op.Can("nodes.operate")
}
func securityKind(kind string) bool {
	for _, prefix := range []string{"security.", "security_services.", "egress_guard.", "ufw.", "fail2ban.", "crowdsec.", "scanner_guard."} {
		if strings.HasPrefix(kind, prefix) {
			return true
		}
	}
	return false
}
func securityTask(v map[string]any) bool { return securityKind(strField(v, "kind")) }
func redactSecurity(op *Operator, v map[string]any) {
	if !canSeeSecurity(op) {
		for _, k := range []string{"last_security_check_status", "last_security_check_error", "last_security_services_report", "last_security_services_overall", "security_profile_id"} {
			delete(v, k)
		}
	}
}
func (a *APIPlane) securityProject(w http.ResponseWriter, r *http.Request, mutate bool) (*Operator, string, bool) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return nil, "", false
	}
	if !canSeeSecurity(op) || mutate && !canCheckSecurity(op) {
		writeJSON(w, 403, map[string]string{"error": "security permission required"})
		return nil, "", false
	}
	pid, ok := a.requireProject(w, r, op)
	return op, pid, ok
}

// Only the latest attempt determines the status. Decide which nodes need
// history after inspect has decoded the current reports.
const securityInventory = `SELECT n.id,n.name,coalesce(a.id,''),` + nodeOnline + `,
 coalesce(a.capabilities_json->>'can_security_check'='true',false),
 coalesce(a.capabilities_json->>'can_apply_firewall'='true',false),
 coalesce(n.node_type<>'bot_runner' AND a.capabilities_json->'can_recover_security_service'='true'::jsonb,false),
 a.enrolled_at,policy.value_json,
 coalesce(c.id,''),coalesce(c.payload_json->>'reason',''),c.updated_at,
 c.status,c.created_at,c.finished_at,c.result_json,c.agent_id,
 g.status,g.created_at,g.finished_at,g.result_json,g.agent_id,g.payload_json
 FROM nodes n LEFT JOIN agents a ON a.node_id=n.id AND a.role='node'
 LEFT JOIN system_settings policy ON policy.key='security.recover.v1.'||n.id
 LEFT JOIN LATERAL (SELECT id,payload_json,updated_at,status,created_at,finished_at,result_json,agent_id FROM agent_tasks
 WHERE node_id=n.id AND status<>'canceled' AND kind='security.check' AND created_at>=a.enrolled_at
 ORDER BY created_at DESC,id DESC LIMIT 1)c ON true
 LEFT JOIN LATERAL (
 -- Take one row per kind from (node_id,kind,created_at) before deciding
 -- which is newer. A global scan by creation date can walk the entire
 -- queue on every node without an Egress Guard baseline.
 SELECT attempt.* FROM (VALUES ('egress_guard.status'),('egress_guard.apply')) AS k(kind)
 CROSS JOIN LATERAL (
   SELECT id,status,created_at,finished_at,result_json,agent_id,payload_json
   FROM agent_tasks WHERE node_id=n.id AND status<>'canceled' AND kind=k.kind
   ORDER BY created_at DESC,id DESC LIMIT 1
 ) attempt ORDER BY attempt.created_at DESC,attempt.id DESC LIMIT 1
 )g ON true
 WHERE n.project_id=$1 AND n.status='active' AND n.management_mode='axottle_managed' AND ($2='' OR n.id=$2) ORDER BY n.name,n.id`

// Anchor each search to the attempt seen in the inventory. Enrollment can
// reuse an agent ID. A stale or offline node may have a successful current
// attempt, whose result we already have. Rank by completion, not creation.
const securityHistory = `SELECT c.id,h.id,h.status,h.created_at,h.finished_at,
 CASE WHEN h.id<>c.id THEN h.result_json END,h.agent_id
 FROM agent_tasks c
 JOIN nodes n ON n.id=c.node_id AND n.project_id=$1 AND n.status='active' AND n.management_mode='axottle_managed'
 JOIN agents a ON a.node_id=n.id AND a.role='node' AND c.created_at>=a.enrolled_at
 CROSS JOIN LATERAL (
   SELECT id,status,created_at,finished_at,result_json,agent_id FROM agent_tasks
   WHERE node_id=n.id AND agent_id=a.id AND kind='security.check' AND status='succeeded'
   AND created_at>=a.enrolled_at AND (created_at,id)<=(c.created_at,c.id)
   AND finished_at BETWEEN created_at AND $3
   ORDER BY finished_at DESC,created_at DESC,id DESC LIMIT $4 OFFSET $5
 ) h
 WHERE c.id=ANY($2::text[])
 ORDER BY c.id,h.finished_at DESC,h.created_at DESC,h.id DESC`

type securityTaskInfo struct {
	status            sql.NullString
	created, finished sql.NullTime
	result            []byte
	agent             sql.NullString
}
type securityLastReport struct {
	Checked time.Time `json:"checked_at"`
	Issues  []string  `json:"issues"`
}
type securityNode struct {
	Recovery             *securityRepairView `json:"recovery"`
	repair               *repairPolicy
	enrollment           sql.NullTime
	repairCapable        bool
	FailUnit             string `json:"fail2ban_unit,omitempty"`
	CrowdUnit            string `json:"crowdsec_unit,omitempty"`
	RetryStatus          string `json:"retry_status,omitempty"`
	checkReason, checkID string
	checkUpdated         sql.NullTime
	ID                   string                    `json:"node_id"`
	Name                 string                    `json:"node_name"`
	Online               bool                      `json:"online"`
	Check                string                    `json:"check_status"`
	Checked              *time.Time                `json:"checked_at,omitempty"`
	Issues               []string                  `json:"issues"`
	LastReport           *securityLastReport       `json:"last_report,omitempty"`
	SSHPassword          string                    `json:"password_auth,omitempty"`
	SSHRoot              string                    `json:"permit_root_login,omitempty"`
	UFW                  string                    `json:"ufw,omitempty"`
	Fail2ban             *bool                     `json:"fail2ban,omitempty"`
	Fail2banPresent      *bool                     `json:"fail2ban_present,omitempty"`
	CrowdSecPresent      *bool                     `json:"crowdsec_present,omitempty"`
	CrowdSec             *bool                     `json:"crowdsec,omitempty"`
	Egress               string                    `json:"egress"`
	EgressAt             *time.Time                `json:"egress_at,omitempty"`
	EgressMeasuredAt     *time.Time                `json:"egress_measured_at,omitempty"`
	Rules                []networkstatus.GuardRule `json:"rules,omitempty"`
	Observed             []networkstatus.GuardRule `json:"observed,omitempty"`
	agent                string
	capable, firewall    bool
	check, guard         securityTaskInfo
	payload              []byte
}

func (n *securityNode) needsHistory() bool {
	if n.agent == "" || n.checkID == "" {
		return false
	}
	switch n.Check {
	case "pending", "failed", "timeout", "invalid", "stale", "offline":
		return true
	}
	return false
}

// A clean report ends the search too. Only invalid candidates can be skipped.
func (n *securityNode) lastReport(task securityTaskInfo, now time.Time, ttl time.Duration) (*securityLastReport, bool) {
	if task.status.String != "succeeded" {
		return nil, false
	}
	if state := task.state(n.agent, now, ttl); state != "received" && state != "stale" {
		return nil, false
	}
	report := securityNode{check: task}
	report.inspect()
	if report.Check == "review" {
		return &securityLastReport{Checked: task.finished.Time, Issues: report.Issues}, true
	}
	return nil, report.Check == "ok"
}

func (v securityTaskInfo) state(agent string, now time.Time, ttl time.Duration) string {
	switch {
	case !v.created.Valid || v.agent.String != agent:
		return "missing"
	case v.created.Time.After(now.Add(time.Minute)):
		return "invalid"
	case v.status.String == "pending" || v.status.String == "leased" || v.status.String == "running":
		if now.Sub(v.created.Time) > securityTimeout {
			return "timeout"
		}
		return "pending"
	case !v.finished.Valid || v.finished.Time.After(now.Add(time.Minute)) || v.finished.Time.Before(v.created.Time):
		return "invalid"
	case now.Sub(v.finished.Time) > ttl:
		return "stale"
	case v.status.String != "succeeded":
		return "failed"
	}
	return "received"
}

type securityReport struct {
	SSH struct {
		Password string `json:"password_auth"`
		Root     string `json:"permit_root_login"`
	} `json:"ssh"`
	Firewall struct {
		UFW string `json:"ufw_status"`
	} `json:"firewall"`
	IDS struct {
		FailUnit     string `json:"fail2ban_unit"`
		CrowdUnit    string `json:"crowdsec_unit"`
		FailPresent  *bool  `json:"fail2ban_present"`
		CrowdPresent *bool  `json:"crowdsec_present"`
		Fail         *bool  `json:"fail2ban_active"`
		Crowd        *bool  `json:"crowdsec_active"`
	} `json:"ids"`
	PortError string `json:"open_ports_error"`
	SMTP      struct {
		Listening *bool `json:"port_25_listen"`
	} `json:"smtp_lockdown"`
	UDP struct {
		Echo    *bool `json:"echo_udp"`
		Chargen *bool `json:"chargen_udp"`
		DNS     *bool `json:"dns_listening"`
	} `json:"amplification"`
}

func (n *securityNode) inspect() {
	var r securityReport
	if bytes.Equal(bytes.TrimSpace(n.check.result), []byte("null")) || json.Unmarshal(n.check.result, &r) != nil {
		n.Check = "invalid"
		return
	}
	n.Check = "ok"
	issue := func(s string) { n.Issues = append(n.Issues, s); n.Check = "review" }
	switch r.SSH.Password {
	case "yes":
		issue("password")
		fallthrough
	case "no":
		n.SSHPassword = r.SSH.Password
	default:
		issue("ssh_unknown")
	}
	switch r.SSH.Root {
	case "yes":
		issue("root")
		fallthrough
	case "no", "without-password", "prohibit-password", "forced-commands-only":
		n.SSHRoot = r.SSH.Root
	default:
		issue("root_unknown")
	}
	n.Fail2ban, n.CrowdSec = r.IDS.Fail, r.IDS.Crowd
	n.Fail2banPresent, n.CrowdSecPresent = r.IDS.FailPresent, r.IDS.CrowdPresent
	n.FailUnit, n.CrowdUnit = knownUnit(r.IDS.FailUnit), knownUnit(r.IDS.CrowdUnit)
	if n.Fail2ban == nil || n.CrowdSec == nil || n.FailUnit == "unknown" || n.CrowdUnit == "unknown" {
		issue("ids_unknown")
	} else if !*n.Fail2ban && !*n.CrowdSec {
		issue("ids_inactive")
	}
	// UFW and the nftables output chain are independent controls.
	if r.Firewall.UFW == "active" || r.Firewall.UFW == "inactive" {
		n.UFW = r.Firewall.UFW
	}
	if r.PortError != "" || r.SMTP.Listening == nil || r.UDP.Echo == nil || r.UDP.Chargen == nil || r.UDP.DNS == nil {
		issue("incomplete")
	}
	if r.SMTP.Listening != nil && *r.SMTP.Listening {
		issue("smtp")
	}
	if r.UDP.Echo != nil && *r.UDP.Echo || r.UDP.Chargen != nil && *r.UDP.Chargen {
		issue("udp")
	}
	if r.UDP.DNS != nil && *r.UDP.DNS {
		issue("dns")
	}
}
func (n *securityNode) evaluate(now time.Time, ttl time.Duration) {
	n.Issues = []string{}
	n.EgressMeasuredAt, n.EgressAt, n.Observed, n.Rules = nil, nil, nil, nil
	// The desired Egress Guard rules belong to the node. A check or apply
	// result belongs to one installation, even when enrollment reused the ID.
	if n.enrollment.Valid && n.guard.created.Valid && n.guard.created.Time.Before(n.enrollment.Time) {
		n.guard = securityTaskInfo{}
	}
	if n.check.finished.Valid && n.check.agent.String == n.agent {
		n.Checked = &n.check.finished.Time
	}
	if n.guard.finished.Valid && n.guard.agent.String == n.agent {
		n.EgressAt = &n.guard.finished.Time
	}
	ref, ok := networkstatus.GuardReference(n.ID, n.payload)
	if ok {
		n.Rules = ref.Rules
	}
	n.Check, n.Egress = "offline", "offline"
	if !n.Online {
		return
	}
	n.Check = n.check.state(n.agent, now, ttl)
	if !n.capable {
		n.Check = "unsupported"
	} else if n.Check == "received" {
		n.inspect()
	}
	switch {
	case !n.firewall:
		n.Egress = "unsupported"
	case !ok || len(ref.Rules) == 0:
		n.Egress = "no_reference"
	default:
		n.Egress = n.guard.state(n.agent, now, ttl)
		if n.Egress != "received" && !(n.Egress == "stale" && n.guard.status.String == "succeeded") {
			return
		}
		var report networkstatus.GuardReport
		if json.Unmarshal(n.guard.result, &report) != nil || report.DesiredHash != ref.Hash {
			n.Egress = "invalid"
			return
		}
		// Finishing a task is not a new measurement. Keep the agent's
		// timestamp only when it belongs to this task and reference.
		if !report.CheckedAt.IsZero() && !report.CheckedAt.Before(n.guard.created.Time.Add(-time.Minute)) &&
			!report.CheckedAt.After(n.guard.finished.Time.Add(time.Minute)) && !report.CheckedAt.After(now.Add(time.Minute)) {
			n.EgressMeasuredAt = &report.CheckedAt
		}
		switch {
		case report.Status == "unsupported":
			n.Egress = "unsupported"
		case n.Egress == "stale" || n.EgressMeasuredAt == nil || now.Sub(report.CheckedAt) > ttl:
			n.Egress = "stale"
		case report.Status == "drift":
			n.Egress = "drift"
			observed, err := json.Marshal(networkstatus.GuardPolicy{Node: n.ID, Version: ref.Version, Hash: report.AppliedHash, Rules: report.AppliedRules})
			if actual, valid := networkstatus.GuardReference(n.ID, observed); err == nil && valid {
				n.Observed = actual.Rules
			}
		case ref.Matches(report):
			n.Egress = "applied"
		default:
			n.Egress = "invalid"
		}
	}
}

type securityReader interface {
	abuseQuerier
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readSecurity(ctx context.Context, db securityReader, pid, node string, minutes int) ([]*securityNode, error) {
	return securitySnapshot(ctx, db, pid, node, minutes, true)
}

// The scheduler, compliance and Egress Guard need only current attempts.
// Only the overview needs a second query to reconstruct earlier findings.
func securitySnapshot(ctx context.Context, db securityReader, pid, node string, minutes int, history bool) ([]*securityNode, error) {
	rows, err := db.QueryContext(ctx, securityInventory, pid, node)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []*securityNode{}
	now := time.Now()
	if minutes == 0 {
		minutes = 30
	}
	ttl := time.Duration(minutes+5) * time.Minute
	var policy []byte
	for rows.Next() {
		n := new(securityNode)
		c, g := &n.check, &n.guard
		if e := rows.Scan(&n.ID, &n.Name, &n.agent, &n.Online, &n.capable, &n.firewall,
			&n.repairCapable, &n.enrollment, &policy,
			&n.checkID, &n.checkReason, &n.checkUpdated,
			&c.status, &c.created, &c.finished, &c.result, &c.agent,
			&g.status, &g.created, &g.finished, &g.result, &g.agent, &n.payload); e != nil {
			return nil, e
		}
		n.evaluate(now, ttl)
		n.readRepair(policy, pid)
		if history {
			n.Recovery = n.repairView(now)
			n.RetryStatus = n.retryStatus()
		}
		list = append(list, n)
	}
	if err := rows.Err(); err != nil || !history {
		return list, err
	}
	return list, readSecurityHistory(ctx, db, pid, list, now, ttl)
}

func readSecurityHistory(ctx context.Context, db securityReader, pid string, list []*securityNode, now time.Time, ttl time.Duration) error {
	pending := make(map[string]*securityNode)
	var ids []string
	for _, n := range list {
		if n.needsHistory() {
			pending[n.checkID] = n
			ids = append(ids, n.checkID)
		}
	}
	// Usually one candidate suffices. Grow the page only for nodes whose
	// entire page failed inspection, keeping every round batched.
	for offset, limit := 0, 1; len(ids) > 0; offset, limit = offset+limit, limit*2 {
		rows, err := db.QueryContext(ctx, securityHistory, pid, ids, now.Add(time.Minute), limit, offset)
		if err != nil {
			return err
		}
		ids = ids[:0]
		var current string
		var count int
		for rows.Next() {
			var checkID, taskID string
			var task securityTaskInfo
			if err := rows.Scan(&checkID, &taskID, &task.status, &task.created, &task.finished, &task.result, &task.agent); err != nil {
				rows.Close()
				return err
			}
			n := pending[checkID]
			if n == nil {
				continue
			}
			if checkID != current {
				current, count = checkID, 0
			}
			count++
			if taskID == checkID {
				task = n.check
			}
			if report, valid := n.lastReport(task, now, ttl); valid {
				n.LastReport = report
				delete(pending, checkID)
			} else if count == limit {
				ids = append(ids, checkID)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}
