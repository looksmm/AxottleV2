package nativeengine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2-engine/runtime/subpool"
	"github.com/looksmm/AxottleV2-sdk/version"
	"github.com/looksmm/AxottleV2/internal/franchise"
	"github.com/looksmm/AxottleV2/internal/remnapage"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

const gatewayInstall = "subscription.gateway.install"
const gatewayCheck = "subscription.gateway.check"

func gatewayTask(kind string) bool { return kind == gatewayInstall || kind == gatewayCheck }

func (p poolView) gatewayTarget(n poolNode, registered string) subpool.GatewayTarget {
	return subpool.GatewayTarget{Project: p.Project, Connection: p.Connection, Node: n.ID, IP: n.IP, PrimaryDomain: n.Domain, Ready: n.Ready, ValidPrimary: subpage.ValidServerDomain(n.Domain), DefaultIP: p.Gateway, GatewayIP: registered}
}

// Progress is observational. A check must not change the pool revision.
func (p *poolView) gatewayProgress(ctx context.Context, tx *sql.Tx) error {
	var nodes []string
	for _, d := range p.Domains {
		if d.GatewayAction == subpool.GatewayInstall {
			nodes = append(nodes, d.Node)
		}
	}
	for _, n := range p.Nodes {
		if n.GatewayMaintenance == "update" || n.GatewayMaintenance == "rebind" {
			nodes = append(nodes, n.ID)
		}
	}
	if len(nodes) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT ON (t.node_id) t.node_id,
    CASE WHEN (t.status='pending' AND t.created_at>=now()-interval '35 seconds')
     OR (t.status='leased' AND t.lease_expires_at>now()) THEN 'running'
     WHEN t.status='succeeded' AND t.result_json->>'Gateway'='ready' THEN 'ready'
     ELSE 'failed' END
  FROM agent_tasks t JOIN agents a ON a.id=t.agent_id AND a.node_id=t.node_id
  WHERE t.node_id=ANY($1::text[]) AND t.created_by='axottle-delivery'
    AND t.kind IN ('subscription.gateway.install','subscription.gateway.check')
    AND t.payload_json->>'enrollment'=extract(epoch from a.enrolled_at)::text
  ORDER BY t.node_id,t.created_at DESC`, nodes)
	if err != nil {
		return err
	}
	defer rows.Close()
	phases := map[string]subpool.GatewayAction{}
	for rows.Next() {
		var id string
		var phase subpool.GatewayAction
		if err = rows.Scan(&id, &phase); err != nil {
			return err
		}
		phases[id] = phase
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for i, d := range p.Domains {
		if phase := phases[d.Node]; d.GatewayAction == subpool.GatewayInstall && phase != "" && phase != "ready" {
			p.Domains[i].GatewayAction = phase
		}
	}
	for i, n := range p.Nodes {
		if phase := phases[n.ID]; n.GatewayMaintenance == "update" || n.GatewayMaintenance == "rebind" {
			if phase == "running" || phase == "failed" || phase == "ready" && n.PartnerGateway {
				p.Nodes[i].GatewayMaintenance = string(phase)
			}
		}
	}
	return nil
}

// Store the reservation fingerprint, never the gateway key or the DNS proof.
type gatewayJob struct {
	Maintenance  bool   `json:"maintenance,omitempty"`
	Binding      string `json:"binding"`
	Enrollment   string `json:"enrollment"`
	Setup        bool   `json:"setup_node,omitempty"`
	Domain       string `json:"domain"`
	Draft        string `json:"draft"`
	ManagedDraft bool   `json:"managed_draft,omitempty"`
	Transfer     bool   `json:"transfer,omitempty"`
	Revision     int64  `json:"revision"`
	Assignment   string `json:"assignment"`
	Attempt      int    `json:"attempt"`
}

func gatewayOrigin() string {
	u := strings.TrimSuffix(os.Getenv("AXOTTLE_PUBLIC_URL"), "/")
	if !strings.HasPrefix(u, "https://") || !subpage.ValidServerDomain(strings.TrimPrefix(u, "https://")) {
		return ""
	}
	return u
}
func gatewayAssignment(e subpool.Entry) string {
	return remnapage.Hash([]string{e.Project, e.Connection, e.Node, e.IP, e.Domain, e.TXT, gatewayOrigin()})
}

func (job gatewayJob) enqueue(ctx context.Context, tx *sql.Tx, c *subpage.Server, t roleTarget, kind, session string) error {
	id := "tk_" + randomHex(12)
	job.Binding = roleBinding(c, id, kind, t.registration, session)
	job.Enrollment = t.enrollment
	job.Setup = c.SetupNode != ""
	raw, err := json.Marshal(job)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_tasks(id,node_id,agent_id,kind,payload_json,created_by)
 VALUES($1,$2,$3,$4,$5::jsonb,'axottle-delivery')`, id, c.TargetNodeID, c.TargetAgentID, kind, string(raw))
	return err
}
func gatewayScope(c *subpage.Server, t roleTarget) subpool.ManagedGateway {
	return subpool.ManagedGateway{Project: c.Project, Connection: c.Connection, Node: c.TargetNodeID, Agent: c.TargetAgentID, IP: c.Target, Enrollment: t.enrollment}
}

func (p poolView) maintenanceTarget(req poolRequest) bool {
	n := p.node(req.Node)
	return n.ID != "" && n.Domain == req.Domain && (n.GatewayMaintenance == "update" || n.GatewayMaintenance == "rebind")
}

func maintenanceAssignment(c *subpage.Server) string {
	return remnapage.Hash([]string{c.Project, c.Connection, c.TargetNodeID, c.Domain, c.Target, gatewayOrigin(), version.Current()})
}

func (a *APIPlane) startGateway(ctx context.Context, r *http.Request, op *Operator, p poolView, req poolRequest) error {
	d := p.domain(req.Domain)
	maintenance := req.Action == "gateway_update"
	if maintenance {
		if !p.maintenanceTarget(req) || gatewayOrigin() == "" {
			return subpage.ErrChanged
		}
		d = poolDomain{Node: req.Node, IP: p.node(req.Node).IP, Domain: req.Domain}
	} else if d.GatewayAction != subpool.GatewayInstall || d.Node != req.Node || (!d.Transferring && d.Kind != "draft" && d.Kind != "free") || !d.Move || gatewayOrigin() == "" {
		return subpage.ErrChanged
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = lockDelivery(ctx, tx, p.key()); err != nil {
		return err
	}
	var id string
	if err = tx.QueryRowContext(ctx, "SELECT id FROM nodes WHERE project_id=$1 AND id=$2 AND connection_id=$3 FOR UPDATE", p.Project, req.Node, p.Connection).Scan(&id); err != nil {
		return subpage.ErrChanged
	}
	owner, _, ok := a.authenticateOperator(r.WithContext(ctx), tx)
	if !ok || owner.ID != op.ID || !canSetupDelivery(owner) || !owner.allowsResource(r, p.Project) {
		return subpage.ErrChanged
	}
	token, _ := extractOperatorToken(r)
	var session string
	if err = tx.QueryRowContext(ctx, "SELECT id FROM sessions WHERE token_hash=$1 AND admin_id=$2 AND expires_at>clock_timestamp() FOR SHARE", fmt.Sprintf("%x", sha256.Sum256([]byte(token))), owner.ID).Scan(&session); err != nil {
		return subpage.ErrChanged
	}
	file, err := subpage.LoadServer(p.Project, p.Connection)
	if err != nil {
		return err
	}
	current, err := a.readPool(ctx, tx, p.Project, p.Connection, file)
	if err != nil {
		return err
	}
	if current.Revision != req.Revision || maintenance && !current.maintenanceTarget(req) || !maintenance && current.domain(d.Domain).GatewayAction != subpool.GatewayInstall {
		return subpage.ErrChanged
	}
	c, err := setupDeliveryServer(ctx, tx, p.Project, p.Connection, d.Node)
	if err != nil {
		return subpage.ErrChanged
	}
	c, err = effectiveServer(ctx, tx, c)
	if err != nil || c == nil || c.CheckOnly || c.TargetNodeID != d.Node || c.Target != d.IP || c.Domain != p.node(d.Node).Domain {
		return subpage.ErrChanged
	}
	t, err := lockRoleTarget(ctx, tx, c)
	if err != nil || t.State != "ready" {
		return subpage.ErrChanged
	}
	if _, err = tx.ExecContext(ctx, cancelExpiredRoles+" AND node_id=$1", d.Node); err != nil {
		return err
	}
	if busy, err := roleJobsBusy(ctx, tx, d.Node, d.Node); err != nil {
		return err
	} else if busy {
		return subpage.ErrChanged
	}
	job := gatewayJob{Domain: d.Domain, Draft: d.draftID, ManagedDraft: d.managedDraft, Revision: d.draftRevision, Transfer: d.Transferring}
	if maintenance {
		job.Maintenance = true
		job.Assignment = maintenanceAssignment(c)
	} else {
		e, err := job.reservation(ctx, tx, p.Project, p.Connection)
		if err != nil || p.gatewayTarget(p.node(d.Node), "").Plan(e, e) != subpool.GatewayInstall {
			return subpage.ErrChanged
		}
		job.Assignment = gatewayAssignment(e)
	}
	g, err := subpool.ReconcileGateway(ctx, tx, a.Secrets, gatewayScope(c, t))
	if err != nil {
		return err
	}
	if g.Active && !maintenance {
		return subpage.ErrChanged
	}
	// Reject legacy conflicts before committing even a pending registration.
	if _, err = franchise.ManagedPartnerGateways(ctx, tx, p.Project, p.Connection, a.Secrets); err != nil {
		return subpage.ErrChanged
	}
	if err = job.enqueue(ctx, tx, c, t, gatewayInstall, session); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	a.agents.NotifyTarget(d.Node)
	return nil
}

// A secondary name can be prepared before the operator selects it in a
// franchise. In that case the reservation must still be free at each step.
func (job gatewayJob) reservation(ctx context.Context, tx *sql.Tx, project, connection string) (subpool.Entry, error) {
	entry, err := subpool.Read(ctx, tx, job.Domain, true)
	if err != nil || entry.Domain != "" && (entry.Project != project || entry.Connection != connection) {
		return subpool.Entry{}, subpage.ErrChanged
	}
	if job.Transfer {
		plans, err := franchise.LiveTransfers(ctx, tx, project, connection)
		v := plans[job.Domain]
		if err != nil || v.Target.Node == "" || v.Lock(ctx, tx) != nil {
			return subpool.Entry{}, subpage.ErrChanged
		}
		return v.Target, nil
	}
	if job.Draft != "" {
		return entry, lockPoolDraft(ctx, tx, project, connection, entry.Domain, job.Draft, job.Revision, job.ManagedDraft)
	}
	protected, err := subpool.Protected(ctx, tx, []string{entry.Domain})
	if err != nil || job.Revision != 0 || protected[entry.Domain] {
		return subpool.Entry{}, subpage.ErrChanged
	}
	return entry, nil
}

// A move, a new DNS proof, a different enrollment or a changed main site
// invalidates both an unclaimed installation and an in-flight health check.
func resolveGatewayJob(ctx context.Context, tx *sql.Tx, vault *secretstore.Service, c *subpage.Server, t roleTarget, id, kind string) (gatewayJob, subpool.ManagedGateway, error) {
	var job gatewayJob
	var raw []byte
	var supported bool
	var none subpool.ManagedGateway
	err := tx.QueryRowContext(ctx, `SELECT j.payload_json, a.capabilities_json @> '{"subscription_gateway":true,"subscription_gateway_update":true}'
 FROM agent_tasks j JOIN nodes n ON n.id=j.node_id JOIN agents a ON a.id=j.agent_id AND a.node_id=n.id
 WHERE j.id=$1 AND j.kind=$2 AND j.created_by='axottle-delivery' AND j.node_id=$3 AND j.agent_id=$4
 AND n.node_type='subscription' AND n.runtime_mode='subscription_page' AND n.domain=$5 AND n.connection_id=$6
 AND j.payload_json->>'enrollment'=extract(epoch from a.enrolled_at)::text`, id, kind, c.TargetNodeID, c.TargetAgentID, c.Domain, c.Connection).Scan(&raw, &supported)
	if err != nil || !supported || gatewayOrigin() == "" || json.Unmarshal(raw, &job) != nil || job.Attempt < 0 || job.Attempt > 120 || !subpage.ValidServerDomain(job.Domain) || vault == nil {
		return job, none, subpage.ErrChanged
	}
	if job.Maintenance {
		if job.Domain != c.Domain || job.Assignment != maintenanceAssignment(c) {
			return job, none, subpage.ErrChanged
		}
	} else {
		e, err := job.reservation(ctx, tx, c.Project, c.Connection)
		if err != nil || gatewayAssignment(e) != job.Assignment || e.IP != c.Target || e.Node != c.TargetNodeID || e.Project != c.Project || e.Connection != c.Connection || e.Initial || e.TXT == "" || e.Domain != job.Domain || e.Domain == c.Domain {
			return job, none, subpage.ErrChanged
		}
	}
	if _, err = franchise.ManagedPartnerGateways(ctx, tx, c.Project, c.Connection, vault); err != nil {
		return job, none, subpage.ErrChanged
	}
	rows, err := subpool.ManagedGateways(ctx, vault.WithTx(tx))
	if err != nil {
		return job, none, err
	}
	scope := gatewayScope(c, t)
	for _, g := range rows {
		if g.Project == scope.Project && g.Connection == scope.Connection && g.Agent == scope.Agent && g.Enrollment == scope.Enrollment && g.Node == scope.Node && g.IP == scope.IP && (job.Maintenance || !g.Active) {
			return job, g, nil
		}
	}
	return job, none, subpage.ErrChanged
}

func gatewayPayload(ctx context.Context, tx *sql.Tx, vault *secretstore.Service, c *subpage.Server, t roleTarget, id, kind string) (json.RawMessage, error) {
	_, g, err := resolveGatewayJob(ctx, tx, vault, c, t, id, kind)
	if errors.Is(err, subpage.ErrChanged) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// A gateway reads the page configuration locally. Never send a panel API token.
	data, err := c.DeliveryPayload(false, "")
	var out map[string]string
	if err != nil || json.Unmarshal(data, &out) != nil {
		return nil, nil
	}
	out["CoreURL"] = gatewayOrigin()
	if version.CurrentRelease() == "axottle@"+version.Current() {
		out["Release"] = version.Current()
	}
	if kind == gatewayInstall {
		out["Key"] = g.Key
		if g.PreviousSHA256 != "" {
			out["PreviousSHA256"] = g.PreviousSHA256
		}
	} else {
		out["KeySHA256"] = fmt.Sprintf("%x", sha256.Sum256([]byte(g.Key)))
	}
	return json.Marshal(out)
}

type gatewayObservation struct{ Domain, Origin, Target, Prefix, Gateway, Problem string }

func gatewayResult(ctx context.Context, tx *sql.Tx, vault *secretstore.Service, ident AgentIdentity, id, kind, status string, raw []byte) (string, string, bool, error) {
	fail := func() (string, string, bool, error) { return "failed", "{}", true, nil }
	c, err := roleTaskServer(ctx, tx, id, ident.NodeID)
	var dst gatewayObservation
	if err != nil || c == nil || c.TargetAgentID != ident.ID || c.TargetNodeID != ident.NodeID || status != "succeeded" || len(raw) > 4096 || json.Unmarshal(raw, &dst) != nil || dst.Domain != c.Domain || dst.Target != c.Target || dst.Prefix != c.Prefix || dst.Origin != c.Origin {
		return fail()
	}
	t, err := lockRoleTarget(ctx, tx, c)
	if err != nil || t.State != "ready" || t.registration != ident.credentialHash {
		return fail()
	}
	job, g, err := resolveGatewayJob(ctx, tx, vault, c, t, id, kind)
	if err != nil {
		return fail()
	}
	if dst.Problem != "" {
		switch dst.Problem {
		case "busy", "activation", "target_mismatch", "prerequisites", "conflict":
			if dst.Gateway == "failed" {
				return "failed", `{"Gateway":"failed","Problem":"` + dst.Problem + `"}`, true, nil
			}
		}
		return fail()
	}
	switch dst.Gateway {
	case "ready":
		if err = subpool.ActivateGateway(ctx, tx, vault, g); err != nil {
			return "", "", false, err
		}
	case "running":
		if job.Attempt >= 120 {
			return fail()
		}
		job.Attempt++
		if err = job.enqueue(ctx, tx, c, t, gatewayCheck, ""); err != nil {
			return "", "", false, err
		}
	default:
		return fail()
	}
	return "succeeded", `{"Gateway":"` + dst.Gateway + `"}`, true, nil
}
