package flowtools

import (
	"context"
	"database/sql"
	"strings"
)

// Both client updates and removal need proof that the active Flow owns a
// Host. A template name or a shared profile alone is insufficient.
type flowHostBinding struct{ Profile, Inbound string }
type flowResourceIndex struct {
	public       map[string]flowHostBinding
	entry, other map[string]bool
	slugs, nodes map[string]string
}

func indexFlowResources(ctx context.Context, tx *sql.Tx, project, flow, activeID, connection string) (flowResourceIndex, error) {
	idx := flowResourceIndex{public: map[string]flowHostBinding{}, entry: map[string]bool{}, other: map[string]bool{}, slugs: map[string]string{}, nodes: map[string]string{}}
	var conflict bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM connection_bundles
 WHERE id<>$1 AND lower(left(id,8))=lower(left($1,8)))`, flow).Scan(&conflict); err != nil {
		return idx, err
	}
	if conflict {
		return idx, errUnsafeRemoval
	}
	rows, err := tx.QueryContext(ctx, `SELECT bundle_id,resource_id,resource_type,ownership,version_id=$2,
 coalesce(metadata_json->>'connection_id',''),coalesce(metadata_json->>'role',''),
 coalesce(metadata_json->>'profile_uuid',''),coalesce(metadata_json->>'inbound_uuid',''),
 coalesce(metadata_json->>'name',''),coalesce(metadata_json->>'node_id',''),
 coalesce((SELECT name FROM nodes n WHERE n.id=r.metadata_json->>'node_id' AND n.project_id=$3),''),
 coalesce((SELECT remnawave_node_id FROM nodes n WHERE n.id=r.metadata_json->>'node_id' AND n.project_id=$3 AND n.status <> 'removed'),'')
 FROM flow_generated_resources r WHERE external_system='remnawave' AND
 (bundle_id=$1 OR resource_type IN ('remnawave_host','remnawave_transit_host'))`, flow, activeID, project)
	if err != nil {
		return idx, err
	}
	defer rows.Close()
	for rows.Next() {
		var f, id, kind, owner, conn, role, profile, inbound, name, node, nodeName, remote string
		var active bool
		if e := rows.Scan(&f, &id, &kind, &owner, &active, &conn, &role, &profile, &inbound, &name, &node, &nodeName, &remote); e != nil {
			return idx, e
		}
		if f != flow {
			idx.other[id] = true
			continue
		}
		if owner != "managed_by_flow_builder" || !remnaUUID.MatchString(id) || conn != "" && conn != connection {
			if active {
				return idx, errUnsafeRemoval
			}
			continue
		}
		switch kind {
		case "remnawave_host":
			if active && role == "standard" && conn == connection && remnaUUID.MatchString(profile) && remnaUUID.MatchString(inbound) {
				idx.public[id] = flowHostBinding{profile, inbound}
			}
		case "remnawave_config_profile":
			if active {
				idx.nodes[id] = remote
				if nodeName != "" {
					idx.slugs[id] = strings.ToLower(sanitizeProfileSuffix(nodeName, node))
				}
			}
			if role == "entry" && isAxottleEntryProfileName(name) && conn == connection {
				idx.entry[id] = active || idx.entry[id]
			}
		}
	}
	if err = rows.Err(); err != nil {
		return idx, err
	}
	if len(idx.public) == 0 {
		return idx, errUnsafeRemoval
	}
	return idx, nil
}

// Match the exact name that Apply constructs for this profile and exit.
// A common prefix alone could also select manually created hosts.
func (idx flowResourceIndex) generatedHost(h remnaHostSummary, selectors map[string]bool) bool {
	id := h.Inbound.ProfileUUID
	slug := idx.slugs[id]
	if slug == "" || !remnaUUID.MatchString(h.Inbound.InboundUUID) || h.TemplateUUID != "" {
		return false
	}
	for selector := range selectors {
		if !strings.HasPrefix(h.Remark, selector) {
			continue
		}
		name := strings.TrimPrefix(h.Remark, selector)
		if strings.HasSuffix(selector, "d_") {
			return !idx.entry[id] && name == slug
		}
		if !idx.entry[id] {
			return false
		}
		if name == slug {
			return true
		}
		for out, exit := range idx.slugs {
			if !idx.entry[out] && name == slug+"_"+exit {
				return true
			}
		}
	}
	return false
}
