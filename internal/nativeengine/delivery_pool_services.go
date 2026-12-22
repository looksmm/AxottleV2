package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/looksmm/AxottleV2/internal/subpage"
)

type poolServices struct {
	Agent       string     `json:"agent"`
	Subpage     string     `json:"subpage"`
	Caddy       string     `json:"caddy"`
	Gateway     string     `json:"gateway"`
	HeartbeatAt *time.Time `json:"heartbeat_at,omitempty"`
	CheckedAt   *time.Time `json:"checked_at,omitempty"`
}

func (n *poolNode) serviceStatus(gateway string) *poolServices {
	s := &poolServices{Agent: "unknown", Subpage: "unknown", Caddy: "unknown", Gateway: "unknown"}
	if n.heartbeat != nil {
		at := n.heartbeat.UTC()
		s.HeartbeatAt, s.Agent = &at, "offline"
		if n.Online {
			s.Agent = "online"
		}
	}
	// DNS placement alone says nothing about the gateway process.
	if !n.PartnerGateway && gateway != "" && subpage.ValidServerIP(n.IP) && gateway != n.IP {
		s.Gateway = "separate"
	}
	return s
}

func (n *poolNode) observeServices(cfg *subpage.Server, setup bool, at time.Time, raw []byte) {
	var state subpage.TargetState
	if json.Unmarshal(raw, &state) != nil || state.Domain != n.Domain || state.Target != n.IP ||
		state.Installation != "" || state.Problem != "" || (!setup && !n.Configured) {
		return
	}
	if n.Configured && (cfg == nil || state.Origin != cfg.Origin || state.Prefix != cfg.Prefix) {
		return
	}
	at = at.UTC()
	n.Services.CheckedAt = &at
	if state.Installed && state.Synced && state.Pages > 0 {
		n.Services.Subpage = "running"
	}
	if state.Installed && state.HTTPS && state.Days > 0 {
		n.Services.Caddy = "running"
	}
}

// Use the latest role operation, including failed checks and installations,
// so that a newer inconclusive result never reveals an older success. The
// indexed creation window includes the 100-second runRoleTask timeout.
func (p *poolView) readServices(ctx context.Context, tx *sql.Tx, cfg *subpage.Server) error {
	nodes := make(map[string]*poolNode)
	var ids []string
	for i := range p.Nodes {
		n := &p.Nodes[i]
		n.Services = n.serviceStatus(p.Gateway)
		if n.Ready && subpage.ValidServerDomain(n.Domain) {
			nodes[n.ID] = n
			ids = append(ids, n.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `WITH latest AS (
 SELECT DISTINCT ON (node_id) node_id,agent_id,payload_json,kind,status,created_at,finished_at,result_json
 FROM agent_tasks WHERE node_id=ANY($1::text[]) AND created_at>now()-interval '5 minutes'
 AND created_by='axottle-delivery' AND kind IN ('subscription.check','subscription.install')
 ORDER BY node_id,created_at DESC,id DESC
)
 SELECT t.node_id,t.payload_json @> '{"setup_node":true}',t.finished_at,t.result_json
 FROM latest t JOIN agents a ON a.id=t.agent_id AND a.node_id=t.node_id AND a.role='node'
 WHERE t.kind='subscription.check' AND t.status='succeeded' AND t.created_at>=a.enrolled_at
 AND t.payload_json->>'enrollment'=extract(epoch from a.enrolled_at)::text
 AND t.finished_at BETWEEN t.created_at AND now() AND t.finished_at>now()-interval '3 minutes'`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var setup bool
		var at time.Time
		var raw []byte
		if err = rows.Scan(&id, &setup, &at, &raw); err != nil {
			return err
		}
		nodes[id].observeServices(cfg, setup, at, raw)
	}
	return rows.Err()
}
