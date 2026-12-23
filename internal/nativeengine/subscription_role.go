package nativeengine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

func subscriptionTask(kind string) bool {
	return kind == "subscription.check" || kind == "subscription.install" || gatewayTask(kind)
}

// The queue carries a one-use binding, never the credential or a user-supplied
// deployment recipe. Another Core with the same inventory can serve the poll.
func roleBinding(cfg *subpage.Server, id, kind, registration, session string) string {
	raw, _ := json.Marshal([]any{cfg, cfg.BindingRevision, id, kind, registration, session})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

type roleTarget struct {
	subpage.AgentStatus
	registration, base, enrollment string
}

func lockRoleTarget(ctx context.Context, tx *sql.Tx, cfg *subpage.Server) (roleTarget, error) {
	var tgt roleTarget
	var online, supported, matched bool
	err := tx.QueryRowContext(ctx, `SELECT n.name,a.auth_token_hash,c.api_url,extract(epoch from a.enrolled_at)::text,
 a.status='online' AND coalesce(a.last_heartbeat_at>clock_timestamp()-interval '3 minutes',false),
 a.capabilities_json @> '{"subscription_delivery":true}',
 n.ip=$4 AND n.management_mode='axottle_managed' AND n.status='active' AND n.node_type<>'bot_runner'
 AND (coalesce(n.connection_id,'')='' OR n.connection_id=c.id) AND a.role='node'
 AND a.id=(SELECT id FROM agents WHERE node_id=n.id AND role='node' ORDER BY enrolled_at DESC,id DESC LIMIT 1)
 FROM nodes n JOIN agents a ON a.node_id=n.id JOIN remnawave_connections c ON c.project_id=n.project_id
 WHERE n.id=$1 AND n.project_id=$2 AND a.id=$3 AND c.id=$5 FOR SHARE OF n,a,c`,
		cfg.TargetNodeID, cfg.Project, cfg.TargetAgentID, cfg.Target, cfg.Connection).Scan(&tgt.Name, &tgt.registration, &tgt.base, &tgt.enrollment, &online, &supported, &matched)
	tgt.base = subscriptionPanelURL(*cfg, tgt.base)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		tgt.State = "mismatch"
	case err != nil:
		return tgt, err
	case !matched || tgt.Name == "" || tgt.registration == "":
		tgt.State = "mismatch"
	case cfg.BoundPanelURL != "" && (cfg.TargetEnrollment != tgt.enrollment || cfg.BoundPanelURL != tgt.base):
		tgt.State = "mismatch"
	case !online:
		tgt.State = "offline"
	case !supported:
		tgt.State = "unsupported"
	default:
		tgt.State = "ready"
	}
	if cfg.BoundPanelURL != "" && tgt.State == "ready" {
		var unique bool
		if err := tx.QueryRowContext(ctx, `SELECT count(*)=1 FROM nodes WHERE project_id=$1 AND ip=$2 AND status<>'removed'`, cfg.Project, cfg.Target).Scan(&unique); err != nil {
			return tgt, err
		}
		if !unique {
			tgt.State = "mismatch"
		}
	}
	return tgt, nil
}

const expiredRoleTask = `((status='pending' AND created_at<clock_timestamp()-interval '35 seconds')
 OR (status='leased' AND lease_expires_at<=clock_timestamp()))`

const cancelExpiredRoles = `UPDATE agent_tasks SET status='canceled',finished_at=now(),updated_at=now(),lease_expires_at=NULL
 WHERE created_by='axottle-delivery' AND kind IN ('subscription.install','subscription.check','subscription.gateway.install','subscription.gateway.check')
 AND status IN ('pending','leased') AND ` + expiredRoleTask

// A successful task acknowledges systemd start, not installation completion.
// Hold off a second start until a later observation permits a retry or the
// 15-minute service timeout plus the agent response budget has passed.
func roleJobsBusy(ctx context.Context, tx *sql.Tx, node, previous string) (bool, error) {
	var busy bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM agent_tasks t WHERE t.node_id IN ($1,$2)
 AND kind IN ('subscription.install','subscription.check','subscription.gateway.install','subscription.gateway.check') AND created_by='axottle-delivery'
 AND ((status IN ('pending','leased') AND NOT `+expiredRoleTask+`)
 OR (kind='subscription.install' AND leased_at>clock_timestamp()-interval '16 minutes'
 AND (status<>'succeeded' OR result_json->>'Installation'='running')
 AND NOT EXISTS (SELECT FROM agent_tasks c WHERE c.node_id=t.node_id AND c.agent_id=t.agent_id
 AND c.created_by='axottle-delivery' AND c.kind='subscription.check' AND c.status='succeeded'
 AND c.created_at>t.finished_at AND c.result_json->>'Installation' IN ('staged','failed')
 AND coalesce(c.result_json->>'Problem','')=''))))`, node, previous).Scan(&busy)
	return busy, err
}

func (a *APIPlane) queueRoleTask(ctx context.Context, r *http.Request, owner string, cfg *subpage.Server, id, kind string) (subpage.AgentStatus, error) {
	var status subpage.AgentStatus
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return status, err
	}
	defer tx.Rollback()
	// Serialize enqueue across instances, without holding the node during a poll.
	if _, err = tx.ExecContext(ctx, "SELECT id FROM nodes WHERE id=$1 AND project_id=$2 FOR UPDATE", cfg.TargetNodeID, cfg.Project); err != nil {
		return status, err
	}
	tgt, err := lockRoleTarget(ctx, tx, cfg)
	if err != nil || tgt.State != "ready" {
		return tgt.AgentStatus, err
	}
	if cfg.BindingRevision != "" {
		binding, err := readBinding(ctx, tx, cfg)
		if err != nil || binding.Version != cfg.BindingRevision {
			return status, subpage.ErrChanged
		}
	}
	if cfg.TargetEnrollment != "" && cfg.TargetEnrollment != tgt.enrollment {
		return status, subpage.ErrChanged
	}
	var session string
	if kind == "subscription.install" {
		op, _, ok := a.authenticateOperator(r.WithContext(ctx), tx)
		if !ok || op.ID != owner || !op.IsBootstrapSuperuser || !op.allowsResource(r, cfg.Project) {
			return status, subpage.ErrChanged
		}
		token, _ := extractOperatorToken(r)
		if err := tx.QueryRowContext(ctx, "SELECT id FROM sessions WHERE token_hash=$1 AND admin_id=$2 AND expires_at>clock_timestamp()", fmt.Sprintf("%x", sha256.Sum256([]byte(token))), owner).Scan(&session); err != nil {
			return status, subpage.ErrChanged
		}
		if busy, err := roleJobsBusy(ctx, tx, cfg.TargetNodeID, cfg.TargetNodeID); err != nil {
			return status, err
		} else if busy {
			tgt.State = "busy"
			return tgt.AgentStatus, nil
		}
		if _, err := roleWire(ctx, tx, a.Secrets, cfg, true, tgt.base); err != nil {
			return status, subpage.ErrInventory
		}
	}
	if _, err = tx.ExecContext(ctx, cancelExpiredRoles+" AND node_id=$1", cfg.TargetNodeID); err != nil {
		return status, err
	}
	binding := roleBinding(cfg, id, kind, tgt.registration, session)
	result, err := tx.ExecContext(ctx, `INSERT INTO agent_tasks(id,node_id,agent_id,kind,payload_json,created_by)
 SELECT $1,$2,$3,$4,jsonb_build_object('binding',$5::text,'enrollment',$6::text) ||
 CASE WHEN $7 THEN '{"setup_node":true}'::jsonb ELSE '{}'::jsonb END,'axottle-delivery'
 WHERE NOT EXISTS (SELECT FROM agent_tasks WHERE node_id=$2 AND kind IN ('subscription.install','subscription.check','subscription.gateway.install','subscription.gateway.check') AND status IN ('pending','leased','running'))`, id, cfg.TargetNodeID, cfg.TargetAgentID, kind, binding, tgt.enrollment, cfg.SetupNode != "")
	if err != nil {
		return status, err
	}
	if !oneSetupRow(result) {
		tgt.State = "busy"
	}
	return tgt.AgentStatus, tx.Commit()
}

func (a *APIPlane) runRoleTask(ctx context.Context, r *http.Request, owner string, cfg *subpage.Server, op string) (subpage.AgentStatus, subpage.TargetState, error) {
	var state subpage.TargetState
	if a.agents == nil || (op != "install" && op != "check") {
		return subpage.AgentStatus{State: "unavailable"}, state, subpage.ErrRemote
	}
	ctx, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()
	id := "tk_" + randomHex(12)
	done, unsubscribe := a.agents.SubscribeTaskDone(id)
	defer unsubscribe()
	agent, err := a.queueRoleTask(ctx, r, owner, cfg, id, "subscription."+op)
	if err != nil {
		agent.State = "unavailable"
		return agent, state, err
	}
	if agent.State != "ready" {
		return agent, state, nil
	}
	a.agents.NotifyTarget(cfg.TargetNodeID)
	// A wakeup is local to one Core. Also observe completions on other replicas.
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
		case <-done:
			done = nil
		case <-tick.C:
		}
		var status string
		var raw []byte
		var expired bool
		err = a.db.QueryRowContext(ctx, `SELECT status,result_json,`+expiredRoleTask+` FROM agent_tasks WHERE id=$1`, id).Scan(&status, &raw, &expired)
		if err != nil || expired {
			cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer stop()
			// Never replay an install or cancel a live lease. The next check
			// reconciles systemd even if this Core has since restarted.
			_, _ = a.db.ExecContext(cleanup, `UPDATE agent_tasks SET status='canceled',finished_at=now(),updated_at=now(),lease_expires_at=NULL WHERE id=$1 AND (status='pending' OR `+expiredRoleTask+`)`, id)
			break
		}
		if status == "pending" || status == "leased" {
			continue
		}
		if status != "succeeded" || json.Unmarshal(raw, &state) != nil {
			break
		}
		switch state.Problem {
		case "busy":
			agent.State = "busy"
		case "prerequisites":
			agent.State = "prerequisite"
		case "conflict", "target_mismatch":
			agent.State = "mismatch"
		}
		return agent, state, nil
	}
	agent.State = "unavailable"
	return agent, state, subpage.ErrRemote
}

func rolePayload(ctx context.Context, tx *sql.Tx, ident AgentIdentity, id, kind string, vault *secretstore.Service) (json.RawMessage, error) {
	cfg, err := roleTaskServer(ctx, tx, id, ident.NodeID)
	if err != nil || cfg == nil || ident.Role != "node" || cfg.TargetNodeID != ident.NodeID || cfg.TargetAgentID != ident.ID || ident.credentialHash == "" {
		return nil, nil
	}
	var binding string
	err = tx.QueryRowContext(ctx, `SELECT payload_json->>'binding' FROM agent_tasks WHERE id=$1 AND agent_id=$2 AND node_id=$3
 AND created_by='axottle-delivery' AND status='pending' AND remnawave_connection_id IS NULL
 AND created_at>clock_timestamp()-interval '35 seconds' AND payload_json ? 'binding'`, id, ident.ID, ident.NodeID).Scan(&binding)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	tgt, err := lockRoleTarget(ctx, tx, cfg)
	if err != nil || tgt.State != "ready" || tgt.registration != ident.credentialHash {
		return nil, err
	}
	install := kind == "subscription.install" || kind == gatewayInstall
	allowed := !install && roleBinding(cfg, id, kind, tgt.registration, "") == binding
	if install {
		// Lock only live owner sessions. A logged-out or demoted owner can no
		// longer authorize installation, even when a different Core gets the poll.
		rows, err := tx.QueryContext(ctx, `SELECT s.id FROM sessions s JOIN admins a ON a.id=s.admin_id
   WHERE a.is_bootstrap_superuser AND a.status='active' AND s.expires_at>clock_timestamp() FOR SHARE`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var session string
			if err := rows.Scan(&session); err != nil {
				return nil, err
			}
			if roleBinding(cfg, id, kind, tgt.registration, session) == binding {
				allowed = true
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	if !allowed {
		return nil, nil
	}
	if gatewayTask(kind) {
		return gatewayPayload(ctx, tx, vault, cfg, tgt, id, kind)
	}
	wire, err := roleWire(ctx, tx, vault, cfg, install, tgt.base)
	if err != nil {
		return nil, nil
	}
	return wire, nil
}

// Rebuild the public observation from an allowlist. Agent stderr, arbitrary
// fields and echoed credentials must never reach task history or hooks.
func roleResult(ctx context.Context, tx *sql.Tx, ident AgentIdentity, id, kind, status string, raw []byte, vault *secretstore.Service) (string, string, bool, error) {
	var valid bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM agent_tasks t JOIN agents a ON a.id=t.agent_id AND a.node_id=t.node_id
 WHERE t.id=$1 AND t.agent_id=$2 AND t.node_id=$3 AND a.auth_token_hash=$4 AND a.role='node'
 AND t.payload_json->>'enrollment'=extract(epoch from a.enrolled_at)::text AND t.status='leased' AND t.lease_expires_at>clock_timestamp() AND t.created_by='axottle-delivery' FOR UPDATE OF t FOR SHARE OF a)`, id, ident.ID, ident.NodeID, ident.credentialHash).Scan(&valid)
	if err != nil || !valid {
		return "", "", false, err
	}
	if gatewayTask(kind) {
		return gatewayResult(ctx, tx, vault, ident, id, kind, status, raw)
	}
	var dst subpage.TargetState
	cfg, err := roleTaskServer(ctx, tx, id, ident.NodeID)
	if status != "succeeded" || len(raw) > 4096 || json.Unmarshal(raw, &dst) != nil || err != nil || cfg == nil || cfg.TargetAgentID != ident.ID || cfg.TargetNodeID != ident.NodeID ||
		dst.Domain != cfg.Domain || dst.Origin != cfg.Origin || dst.Target != cfg.Target || dst.Prefix != cfg.Prefix || dst.Pages < 0 || dst.Days < -100000 || dst.Days > 100000 {
		return "failed", "{}", true, nil
	}
	if cfg.BoundPanelURL != "" {
		var base string
		err = tx.QueryRowContext(ctx, `SELECT api_url FROM remnawave_connections WHERE project_id=$1 AND id=$2 FOR SHARE`, cfg.Project, cfg.Connection).Scan(&base)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", "", false, err
		}
		if cfg.BoundPanelURL != subscriptionPanelURL(*cfg, base) {
			return "failed", "{}", true, nil
		}
	}
	switch dst.Installation {
	case "", "staged", "running", "failed", "update":
	default:
		return "failed", "{}", true, nil
	}
	switch dst.Problem {
	case "page_stopped", "page_unhealthy":
		if !dst.Installed || dst.Installation != "" || dst.HTTPS || dst.Synced {
			return "failed", "{}", true, nil
		}
	case "", "busy", "conflict", "target_mismatch", "prerequisites":
	default:
		return "failed", "{}", true, nil
	}
	dst.Current = ""
	dst.Checked = 0
	dst.Healthy = false
	dst.OriginReady = false
	result, _ := json.Marshal(dst)
	return status, string(result), true, nil
}
