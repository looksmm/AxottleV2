package flowtools

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/looksmm/AxottleV2-sdk/tcprelay"
)

// ---------- PostgreSQL loaders & commit ----------

func loadCompiledPlan(ctx context.Context, db *sql.DB, project, flow, planID, revision string) (compiledPlanDoc, error) {
	var raw string
	err := db.QueryRowContext(ctx,
		`SELECT summary_json::text FROM flow_compile_plans WHERE id=$1 AND bundle_id=$2`,
		planID, flow,
	).Scan(&raw)
	if err != nil {
		return compiledPlanDoc{}, err
	}
	var doc compiledPlanDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return compiledPlanDoc{}, err
	}
	if doc.ID != planID || doc.BundleID != flow || doc.Project != project || (revision != "" && doc.Revision != revision) {
		return compiledPlanDoc{}, errors.New("plan mismatch")
	}
	var p realityPlan
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return compiledPlanDoc{}, err
	}
	if len(p.directLoopbacks()) > 0 {
		doc.localPlan = &p
	}
	return doc, nil
}

func loadBundleMeta(ctx context.Context, db *sql.DB, project, flow string) (bundleMeta, error) {
	var b bundleMeta
	var balRaw string
	err := db.QueryRowContext(ctx, `
		SELECT id, name, coalesce(display_name,''), coalesce(server_description,''),
		       coalesce(internal_squad_id,''), coalesce(draft_version_id,''), coalesce(active_version_id,''),
		       coalesce(balancer_settings_json::text, '{}')
		FROM connection_bundles WHERE id=$1 AND project_id=$2`,
		flow, project,
	).Scan(&b.ID, &b.Name, &b.DisplayName, &b.ServerDescription, &b.InternalSquadID, &b.DraftVersionID, &b.ActiveVersionID, &balRaw)
	if err == nil && balRaw != "" && balRaw != "{}" {
		_ = json.Unmarshal([]byte(balRaw), &b.BalancerSettings)
	}
	return b, err
}

func loadDraftGraph(ctx context.Context, db *sql.DB, draftVersionID string) (string, error) {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT graph_snapshot_json::text FROM connection_bundle_versions WHERE id=$1`, draftVersionID).Scan(&raw)
	return raw, err
}

func draftGraphPorts(raw string) map[string]int {
	var g struct {
		Blocks []struct {
			ID   string `json:"id"`
			Data struct {
				Advanced struct {
					Port any `json:"port"`
				} `json:"advanced"`
			} `json:"data"`
		} `json:"blocks"`
	}
	ports := map[string]int{}
	if json.Unmarshal([]byte(raw), &g) == nil {
		for _, b := range g.Blocks {
			port := intVal(b.Data.Advanced.Port)
			if text, ok := b.Data.Advanced.Port.(string); ok {
				port, _ = strconv.Atoi(strings.TrimSpace(text))
			}
			if port > 0 && port <= 65535 {
				ports[b.ID] = port
			}
		}
	}
	return ports
}

func loadProjectNodes(ctx context.Context, db *sql.DB, project string) (map[string]nodeMeta, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT n.id, coalesce(n.name,''), coalesce(n.ip,''), coalesce(n.domain,''), coalesce(n.remnawave_node_id,''),
		       coalesce((n.domain_config_json->'yandex_cdn')::text,'{}'),
		       coalesce((
		         SELECT string_agg(i.ip, ',' ORDER BY i.is_primary DESC, i.last_seen_at DESC, i.ip) FROM node_ips i
		         WHERE i.node_id = n.id AND i.family = 'v6' AND i.present = true AND coalesce(i.standby, false) = false
		           AND (i.ip LIKE '2%' OR i.ip LIKE '3%')
		       ), '')
		FROM nodes n WHERE n.project_id=$1 AND n.status <> 'removed' AND n.node_type <> 'subscription'`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]nodeMeta{}
	for rows.Next() {
		var n nodeMeta
		var ips, cdn string
		if err := rows.Scan(&n.ID, &n.Name, &n.IP, &n.Domain, &n.RemnawaveNodeID, &cdn, &ips); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(cdn), &n.CDN); err != nil {
			return nil, err
		}
		for raw := range strings.SplitSeq(ips, ",") {
			if addr := cascadeIPv6(raw); addr != "" {
				if n.IPv6 == "" {
					n.IPv6 = addr
				} else {
					n.otherIPv6 = append(n.otherIPv6, addr)
				}
			}
		}
		out[n.ID] = n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := loadManagedSites(ctx, db, project, out); err != nil {
		return nil, err
	}
	return out, loadSiteMoves(ctx, db, project, out)
}

func (s *LocalReality) loadRemnawaveConnection(ctx context.Context, db *sql.DB, project string) (connID, apiURL, token string, err error) {
	err = db.QueryRowContext(ctx, `SELECT id, api_url, api_token_encrypted FROM remnawave_connections WHERE project_id=$1 LIMIT 1`, project).Scan(&connID, &apiURL, &token)
	if err == nil {
		token, err = s.Secrets.RemnawaveToken(ctx, connID, token)
	}
	return strings.TrimSpace(connID), apiURL, strings.TrimSpace(token), err
}

func loadPreviousFlowEntryKeys(ctx context.Context, db *sql.DB, flow string) map[string]*[2]string {
	out := map[string]*[2]string{}
	rows, err := db.QueryContext(ctx, `
		SELECT node_id, body_fragment_json::text
		FROM node_config_contributions
		WHERE bundle_id=$1 AND profile_role='entry'
		ORDER BY updated_at DESC`, flow)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var nid, raw string
		if rows.Scan(&nid, &raw) != nil || out[nid] != nil {
			continue
		}
		var frag struct {
			Inbounds []struct {
				Stream struct {
					Reality struct {
						PrivateKey string   `json:"privateKey"`
						ShortIDs   []string `json:"shortIds"`
					} `json:"realitySettings"`
				} `json:"streamSettings"`
			} `json:"inbounds"`
		}
		if json.Unmarshal([]byte(raw), &frag) == nil && len(frag.Inbounds) > 0 {
			rs := frag.Inbounds[0].Stream.Reality
			if rs.PrivateKey != "" {
				sid := ""
				if len(rs.ShortIDs) > 0 {
					sid = rs.ShortIDs[0]
				}
				out[nid] = &[2]string{rs.PrivateKey, sid}
			}
		}
	}
	return out
}

func loadPreviousFlowHosts(ctx context.Context, db *sql.DB, flow, connection string) (map[string]string, error) {
	out := map[string]string{}
	rows, err := db.QueryContext(ctx, `
		SELECT resource_id, coalesce(metadata_json->>'node_id', metadata_json->>'local_ref', '')
		FROM flow_generated_resources
		WHERE bundle_id=$1 AND resource_type='remnawave_host' AND ownership='managed_by_flow_builder'
		AND metadata_json->>'connection_id'=$2 AND coalesce(metadata_json->>'role','standard')='standard'
		ORDER BY created_at DESC,id`, flow, connection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var hid, nid string
		if err := rows.Scan(&hid, &nid); err != nil {
			return nil, err
		}
		// A carrier can migrate to another node. Keep only its newest binding.
		if hid != "" && nid != "" && !seen[hid] {
			seen[hid] = true
			if out[nid] == "" {
				out[nid] = hid
			}
		}
	}
	return out, rows.Err()
}

func validRelayEntry(in map[string]any, b tcprelay.Binding, n nodeMeta) bool {
	stream, _ := in["streamSettings"].(map[string]any)
	return b.Valid() && b.TargetIP == n.IP && strings.EqualFold(b.ServerName, n.Domain) &&
		in["protocol"] == "vless" && intVal(in["port"]) == b.BridgePort() && stream["network"] == "xhttp" && stream["security"] == "reality"
}
func (p *pushedEntry) setRelay(b tcprelay.Binding) {
	p.RelayID = b.ID
	p.HostAddress = b.Address()
	p.HostPort = b.Port
	p.SNI = b.ServerName
}

type pushedEntry struct {
	CDN           bool
	XHTTPTLS      bool
	EntryBlock    string
	SNI, RelayID  string
	NodeID        string
	NodeName      string
	RemnaNodeID   string
	ProfileUUID   string
	ProfileName   string
	InboundUUID   string
	InboundTag    string
	HostUUID      string
	HostRemark    string
	HostAddress   string
	ClientHost    string
	HostPort      int
	Network       string
	TransportPath string
	WSHost        string
	FragmentJSON  []byte
	InboundTags   []string
	OutboundTags  []string
}

func recordApplyIntent(ctx context.Context, db *sql.DB, project, flow, plan, revision, draft, graph string) (string, string, error) {
	err := db.QueryRowContext(ctx, `INSERT INTO core_flow_apply_operations(project_id,flow_id,plan_id,revision,status,draft_id,source_graph)
		VALUES($1,$2,$3,$4,'reconciliation_required',$5,$6::jsonb) ON CONFLICT(project_id,flow_id) WHERE status='reconciliation_required'
		DO UPDATE SET plan_id=EXCLUDED.plan_id,updated_at=now()
		WHERE core_flow_apply_operations.revision=EXCLUDED.revision
		AND (core_flow_apply_operations.plan_id=EXCLUDED.plan_id OR
		     (core_flow_apply_operations.draft_id=EXCLUDED.draft_id AND core_flow_apply_operations.source_graph=EXCLUDED.source_graph))
		RETURNING draft_id,source_graph::text`, project, flow, plan, revision, draft, graph).Scan(&draft, &graph)
	return draft, graph, err
}

type commitParams struct {
	HANodes      []string
	Project      string
	Flow         string
	PlanID       string
	Revision     string
	DraftID      string
	DraftGraph   string
	Actor        string
	RequestID    string
	ConnectionID string
	PushedNodes  []pushedEntry
	PushedExits  []pushedExitRow
	TransitCount int
}

func commitSharedTransitApply(ctx context.Context, db *sql.DB, p commitParams) (string, int, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()

	var maxVer int
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(version_number),0) FROM connection_bundle_versions WHERE bundle_id=$1`, p.Flow).Scan(&maxVer); err != nil {
		return "", 0, err
	}
	nextVer := maxVer + 1
	var rnd [16]byte
	_, _ = rand.Read(rnd[:])
	versionID := hex.EncodeToString(rnd[:])

	normJSON, _ := json.Marshal(map[string]any{
		"applied_via":             "flow-studio",
		"compile_plan_id":         p.PlanID,
		"compile_revision":        p.Revision,
		"source_draft_version_id": p.DraftID,
		"shared_transit_apply":    true,
	})
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO connection_bundle_versions
			(id, bundle_id, version_number, version_type, status, graph_snapshot_json, normalized_model_json, compile_plan_id, applied_at, created_by, message)
		VALUES ($1,$2,$3,'applied','applied',$4::jsonb,$5::jsonb,$6,now(),$7,'applied via remnawave configurator')`,
		versionID, p.Flow, nextVer, p.DraftGraph, string(normJSON), p.PlanID, p.Actor,
	); err != nil {
		return "", 0, err
	}

	var savedID string
	if err := tx.QueryRowContext(ctx, `UPDATE connection_bundles b SET
	    status=CASE WHEN b.draft_version_id=$4 AND d.graph_snapshot_json=$5::jsonb THEN 'applied' ELSE 'ready_to_apply' END,
	    work_state=CASE WHEN b.draft_version_id=$4 AND d.graph_snapshot_json=$5::jsonb THEN 'applied' ELSE 'dirty' END,
	    active_version_id=$1, updated_at=now()
	    FROM connection_bundle_versions d WHERE b.id=$2 AND b.project_id=$3 AND d.id=b.draft_version_id AND d.bundle_id=b.id RETURNING b.id`,
		versionID, p.Flow, p.Project, p.DraftID, p.DraftGraph).Scan(&savedID); err != nil {
		return "", 0, err
	}

	// Mark any previous contributions of this Flow superseded first; upserts below
	// reactivate/update every current (node_id, bundle_id, profile_role) without
	// violating uq_node_config_contribution.
	if _, err := tx.ExecContext(ctx, `UPDATE node_config_contributions SET status='superseded', updated_at=now() WHERE bundle_id=$1 AND status='active'`, p.Flow); err != nil {
		return "", 0, err
	}

	for _, r := range p.PushedNodes {
		var cid [16]byte
		_, _ = rand.Read(cid[:])
		contribID := hex.EncodeToString(cid[:])
		h := sha256.Sum256(r.FragmentJSON)
		inTagsJSON, _ := json.Marshal(r.InboundTags)
		outTagsJSON, _ := json.Marshal(r.OutboundTags)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO node_config_contributions
				(id, node_id, bundle_id, version_id, profile_role, body_fragment_json, inbound_tags_json, outbound_tags_json, content_hash, status, applied_at)
			VALUES ($1,$2,$3,$4,'entry',$5::jsonb,$6::jsonb,$7::jsonb,$8,'active',now())
			ON CONFLICT (node_id, bundle_id, profile_role) DO UPDATE SET
				version_id = EXCLUDED.version_id,
				body_fragment_json = EXCLUDED.body_fragment_json,
				inbound_tags_json = EXCLUDED.inbound_tags_json,
				outbound_tags_json = EXCLUDED.outbound_tags_json,
				content_hash = EXCLUDED.content_hash,
				status = 'active',
				applied_at = now(),
				updated_at = now()`,
			contribID, r.NodeID, p.Flow, versionID, string(r.FragmentJSON), string(inTagsJSON), string(outTagsJSON), hex.EncodeToString(h[:8]),
		); err != nil {
			return "", 0, err
		}

		// Record generated Remnawave resources with full pointjson metadata
		// (connection_id, local_ref, inbound_tag, profile_uuid, ownership) so the
		// Xray JSON editor in Flow Settings discovers every published point immediately.
		for _, res := range []struct {
			typ  string
			id   string
			meta map[string]any
		}{
			{"remnawave_config_profile", r.ProfileUUID, map[string]any{"name": r.ProfileName, "node_id": r.NodeID, "role": "entry", "connection_id": p.ConnectionID, "inbound_block": r.EntryBlock, "inbound_tag": r.InboundTag, "inbound_uuid": r.InboundUUID, "tcp_relay_id": r.RelayID, "ha_nodes": append([]string{}, p.HANodes...), "client_address": r.HostAddress, "client_port": r.HostPort, "client_sni": r.SNI, "client_host": r.ClientHost}},
			{"remnawave_host", r.HostUUID, map[string]any{"name": r.HostRemark, "address": r.HostAddress, "port": r.HostPort, "role": "standard", "node_id": r.NodeID, "local_ref": r.NodeID, "inbound_tag": r.InboundTag, "inbound_uuid": r.InboundUUID, "profile_uuid": r.ProfileUUID, "connection_id": p.ConnectionID}},
			{"remnawave_node", r.RemnaNodeID, map[string]any{"node_id": r.NodeID, "role": "entry", "configured": true, "connection_id": p.ConnectionID}},
		} {
			if res.id == "" {
				continue
			}
			var rid [16]byte
			_, _ = rand.Read(rid[:])
			mBytes, _ := json.Marshal(res.meta)
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO flow_generated_resources (id, bundle_id, version_id, resource_type, resource_id, ownership, last_synced_at, metadata_json)
				VALUES ($1,$2,$3,$4,$5,'managed_by_flow_builder',now(),$6::jsonb)`,
				hex.EncodeToString(rid[:]), p.Flow, versionID, res.typ, res.id, string(mBytes),
			); err != nil {
				return "", 0, fmt.Errorf("record %s: %w", res.typ, err)
			}
		}
	}

	for _, ex := range p.PushedExits {
		var cid [16]byte
		_, _ = rand.Read(cid[:])
		contribID := hex.EncodeToString(cid[:])
		h := sha256.Sum256(ex.FragmentJSON)
		inTagsJSON, _ := json.Marshal(ex.InboundTags)
		outTagsJSON, _ := json.Marshal(ex.OutboundTags)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO node_config_contributions
				(id, node_id, bundle_id, version_id, profile_role, body_fragment_json, inbound_tags_json, outbound_tags_json, content_hash, status, applied_at)
			VALUES ($1,$2,$3,$4,'transit',$5::jsonb,$6::jsonb,$7::jsonb,$8,'active',now())
			ON CONFLICT (node_id, bundle_id, profile_role) DO UPDATE SET
				version_id = EXCLUDED.version_id,
				body_fragment_json = EXCLUDED.body_fragment_json,
				inbound_tags_json = EXCLUDED.inbound_tags_json,
				outbound_tags_json = EXCLUDED.outbound_tags_json,
				content_hash = EXCLUDED.content_hash,
				status = 'active',
				applied_at = now(),
				updated_at = now()`,
			contribID, ex.NodeID, p.Flow, versionID, string(ex.FragmentJSON), string(inTagsJSON), string(outTagsJSON), hex.EncodeToString(h[:8]),
		); err != nil {
			return "", 0, err
		}
		for _, res := range []struct {
			typ  string
			id   string
			meta map[string]any
		}{
			{"remnawave_config_profile", ex.ProfileUUID, map[string]any{"name": ex.ProfileName, "node_id": ex.NodeID, "role": "transit"}},
			{"remnawave_node", ex.RemnaNodeID, map[string]any{"node_id": ex.NodeID, "role": "transit", "configured": true}},
		} {
			if res.id == "" {
				continue
			}
			var rid [16]byte
			_, _ = rand.Read(rid[:])
			mBytes, _ := json.Marshal(res.meta)
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO flow_generated_resources (id, bundle_id, version_id, resource_type, resource_id, last_synced_at, metadata_json)
				VALUES ($1,$2,$3,$4,$5,now(),$6::jsonb)`,
				hex.EncodeToString(rid[:]), p.Flow, versionID, res.typ, res.id, string(mBytes),
			); err != nil {
				return "", 0, fmt.Errorf("record %s: %w", res.typ, err)
			}
		}
	}

	reqID := p.RequestID
	if reqID == "" {
		reqID = "axo-shared-" + versionID[:12]
	}
	auditMeta, _ := json.Marshal(map[string]any{
		"correlation_id":   reqID,
		"operation_kind":   "apply",
		"bundle_id":        p.Flow,
		"project_id":       p.Project,
		"apply_version_id": versionID,
		"compile_plan_id":  p.PlanID,
		"status":           "applied",
		"errors":           []string{},
		"post_checks":      map[string]any{"status": "healthy", "checks": []any{}},
	})
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO audit_log (actor_type, actor_id, action, resource_type, resource_id, metadata_json, category, summary, status, method, path, request_id)
		VALUES ('user',$1,'connection_unit.apply_post_checks','connection_unit',$2,$3::jsonb,'flow','Flow применён в режиме общих транзитных нод','ok','POST',$4,$5)`,
		p.Actor, p.Flow, string(auditMeta), "/api/v1/connection-units/"+p.Flow+"/apply", reqID,
	)

	var journalID string
	if err := tx.QueryRowContext(ctx, `UPDATE core_flow_apply_operations SET status='applied',version_id=$4,version_number=$5,updated_at=now() WHERE project_id=$1 AND flow_id=$2 AND plan_id=$3 AND status='reconciliation_required' RETURNING plan_id`, p.Project, p.Flow, p.PlanID, versionID, nextVer).Scan(&journalID); err != nil {
		return "", 0, err
	}
	if err := tx.Commit(); err != nil {
		return "", 0, err
	}
	return versionID, nextVer, nil
}

// ---------- Remnawave API client ----------
