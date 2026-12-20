package nativeengine

import (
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

// Read the latest attempt, including failures. Never fall back to a green
// snapshot when a more recent check failed or a node was re-enrolled.
const securityInventory = `SELECT n.id,n.name,coalesce(a.id,''),coalesce(a.online,false),
 coalesce(a.capabilities_json->>'can_security_check'='true',false),
 coalesce(a.capabilities_json->>'can_apply_firewall'='true',false),
 c.status,c.created_at,c.finished_at,c.result_json,c.agent_id,
 g.status,g.created_at,g.finished_at,g.result_json,g.agent_id,g.payload_json
 FROM nodes n LEFT JOIN LATERAL (
 SELECT id,capabilities_json,status='online' AND last_heartbeat_at BETWEEN now()-interval '120 seconds' AND now()+interval '30 seconds' online
 FROM agents WHERE node_id=n.id AND role='node' ORDER BY last_heartbeat_at DESC NULLS LAST,id LIMIT 1
 ) a ON true
 LEFT JOIN LATERAL (SELECT status,created_at,finished_at,result_json,agent_id FROM agent_tasks WHERE node_id=n.id AND status<>'canceled' AND kind='security.check'
 ORDER BY created_at DESC,id DESC LIMIT 1)c ON true
 LEFT JOIN LATERAL (SELECT status,created_at,finished_at,result_json,agent_id,payload_json FROM agent_tasks WHERE node_id=n.id AND status<>'canceled' AND kind IN ('egress_guard.status','egress_guard.apply')
 ORDER BY created_at DESC,id DESC LIMIT 1)g ON true
 WHERE n.project_id=$1 AND n.status='active' AND n.management_mode='axottle_managed' AND ($2='' OR n.id=$2) ORDER BY n.name,n.id`

type securityTaskInfo struct {
	status            sql.NullString
	created, finished sql.NullTime
	result            []byte
	agent             sql.NullString
}
type securityNode struct {
	ID                string                    `json:"node_id"`
	Name              string                    `json:"node_name"`
	Online            bool                      `json:"online"`
	Check             string                    `json:"check_status"`
	Checked           *time.Time                `json:"checked_at,omitempty"`
	Issues            []string                  `json:"issues"`
	SSHPassword       string                    `json:"password_auth,omitempty"`
	SSHRoot           string                    `json:"permit_root_login,omitempty"`
	UFW               string                    `json:"ufw,omitempty"`
	Fail2ban          *bool                     `json:"fail2ban,omitempty"`
	CrowdSec          *bool                     `json:"crowdsec,omitempty"`
	Egress            string                    `json:"egress"`
	EgressAt          *time.Time                `json:"egress_at,omitempty"`
	Rules             []networkstatus.GuardRule `json:"rules,omitempty"`
	Observed          []networkstatus.GuardRule `json:"observed,omitempty"`
	agent             string
	capable, firewall bool
	check, guard      securityTaskInfo
	payload           []byte
}

func (v securityTaskInfo) state(agent string, now time.Time, ttl time.Duration) string {
	switch {
	case !v.created.Valid || v.agent.String != agent:
		return "missing"
	case v.created.Time.After(now.Add(time.Minute)):
		return "invalid"
	case v.status.String == "pending" || v.status.String == "leased" || v.status.String == "running":
		if now.Sub(v.created.Time) > 5*time.Minute {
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
		Fail  *bool `json:"fail2ban_active"`
		Crowd *bool `json:"crowdsec_active"`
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
	if json.Unmarshal(n.check.result, &r) != nil {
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
	if n.Fail2ban == nil || n.CrowdSec == nil {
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
		if n.Egress != "received" {
			return
		}
		var report networkstatus.GuardReport
		switch {
		case json.Unmarshal(n.guard.result, &report) != nil || report.DesiredHash != ref.Hash:
			n.Egress = "invalid"
		case report.Status == "unsupported":
			n.Egress = "unsupported"
		case report.CheckedAt.IsZero() || report.CheckedAt.Before(n.guard.created.Time.Add(-time.Minute)) || report.CheckedAt.After(n.guard.finished.Time.Add(time.Minute)) || now.Sub(report.CheckedAt) > ttl:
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

func readSecurity(ctx context.Context, db securityReader, pid, node string, minutes int) ([]securityNode, error) {
	rows, err := db.QueryContext(ctx, securityInventory, pid, node)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []securityNode{}
	now := time.Now()
	if minutes == 0 {
		minutes = 30
	}
	ttl := time.Duration(minutes+5) * time.Minute
	for rows.Next() {
		var n securityNode
		c, g := &n.check, &n.guard
		if e := rows.Scan(&n.ID, &n.Name, &n.agent, &n.Online, &n.capable, &n.firewall, &c.status, &c.created, &c.finished, &c.result, &c.agent, &g.status, &g.created, &g.finished, &g.result, &g.agent, &n.payload); e != nil {
			return nil, e
		}
		n.evaluate(now, ttl)
		list = append(list, n)
	}
	return list, rows.Err()
}
