package flowtools

import (
	"context"
	"database/sql"
	"strings"
)

// Only project operator-visible endpoint fields. Inbound stream settings
// also contain credentials and must never be copied into an apply receipt.
type entryEndpoint struct {
	NodeID        string `json:"node_id"`
	Name          string `json:"node_name"`
	Block         string `json:"block_id"`
	Transport     string `json:"transport"`
	ClientAddress string `json:"address"`
	ClientPort    int    `json:"port"`
	SNI           string `json:"sni"`
	Host          string `json:"host"`
	XrayPort      int    `json:"xray_port"`
	Target        string `json:"site_target"`
}

func entryEndpointFor(in map[string]any, n nodeMeta, block string) entryEndpoint {
	addr := firstNonEmpty(n.Domain, n.IP)
	port := intVal(in["port"])
	row := entryEndpoint{NodeID: n.ID, Name: n.Name, Block: block, Transport: transportLabel(in),
		ClientAddress: addr, ClientPort: port, SNI: entrySNI(in, addr), Host: entryTransportHost(in),
		XrayPort: port, Target: realityTargetOf(in)}
	if isXHTTPTLS(in) {
		row.Host = addr
	}
	return row
}

func plannedEntries(plan *compiledPlanDoc, nodes map[string]nodeMeta) []entryEndpoint {
	var out []entryEndpoint
	for i := range plan.Profiles {
		pr := &plan.Profiles[i]
		if pr.Role != "entry" {
			continue
		}
		for _, id := range pr.NodeIDs {
			in, block, err := pickEntryInbound(pr, id)
			if err != nil {
				continue
			}
			n := nodes[id]
			row := entryEndpointFor(in, n, block)
			// Match the site's approved transition on a first entry.
			if x, ok := plan.FirstEntries[id]; ok && !x.CDN && !x.Direct.present() {
				row.Target = localSiteTarget
			} else if row.XrayPort == 443 && strings.EqualFold(row.Target, n.Domain+":443") && n.Domain != "" {
				row.Target = n.Domain + ":8443"
			} else if row.XrayPort != 443 && strings.EqualFold(row.Target, n.Domain+":8443") && n.Domain != "" {
				row.Target = n.Domain + ":443"
			}
			if b, ok := plan.Relays[id]; ok {
				row.ClientAddress, row.ClientPort, row.SNI = b.Address(), b.Port, b.ServerName
			}
			if fronts := plan.Palette.Fronts[id]; len(fronts) > 0 {
				row.ClientAddress, row.ClientPort = fronts[0].Address, fronts[0].Port
			}
			if y, ok := plan.Palette.Yandex[id]; ok {
				row.ClientAddress, row.ClientPort, row.SNI, row.Host = y.Address, 443, y.Address, y.Address
			}
			if ss, ws := wsStream(in); ws {
				row.Host = wsSettings(ss).Host
				if plan.Palette.WebPools != nil {
					row.Host = row.ClientAddress
				}
				row.SNI = row.Host
			}
			out = append(out, row)
		}
	}
	return out
}

// Read the actual committed listener (including any loopback chain), not
// the saved graph, which can differ from a merged profile on the node.
func appliedEntries(ctx context.Context, db *sql.DB, project, flow string) ([]entryEndpoint, error) {
	rows, err := db.QueryContext(ctx, `
	SELECT c.node_id,n.name,coalesce(r.metadata_json->>'inbound_block',''),
	coalesce(r.metadata_json->>'client_address',''),coalesce(r.metadata_json->>'client_port','0'),
	coalesce(r.metadata_json->>'client_sni',''),coalesce(r.metadata_json->>'client_host',''),
	coalesce(c.body_fragment_json#>>'{inbounds,0,port}','0'),
	coalesce(c.body_fragment_json#>>'{inbounds,0,streamSettings,realitySettings,target}',
	c.body_fragment_json#>>'{inbounds,0,streamSettings,realitySettings,dest}',''),
	coalesce(c.body_fragment_json#>>'{inbounds,0,protocol}',''),
	coalesce(c.body_fragment_json#>>'{inbounds,0,streamSettings,network}',''),
	coalesce(c.body_fragment_json#>>'{inbounds,0,streamSettings,security}','')
	FROM connection_bundles b
	JOIN node_config_contributions c ON c.bundle_id=b.id AND c.version_id=b.active_version_id
	JOIN nodes n ON n.id=c.node_id AND n.project_id=b.project_id
	JOIN flow_generated_resources r ON r.bundle_id=b.id AND r.version_id=b.active_version_id
	AND r.resource_type='remnawave_config_profile' AND r.ownership='managed_by_flow_builder'
	AND r.metadata_json->>'node_id'=c.node_id AND r.metadata_json->>'role'='entry'
	WHERE b.id=$1 AND b.project_id=$2 AND c.profile_role='entry' AND c.status='active'
	ORDER BY c.node_id`, flow, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []entryEndpoint
	for rows.Next() {
		var row entryEndpoint
		var protocol, network, security string
		if err := rows.Scan(&row.NodeID, &row.Name, &row.Block, &row.ClientAddress, &row.ClientPort, &row.SNI, &row.Host, &row.XrayPort, &row.Target, &protocol, &network, &security); err != nil {
			return nil, err
		}
		row.Transport = transportLabel(map[string]any{"protocol": protocol, "streamSettings": map[string]any{"network": network, "security": security}})
		out = append(out, row)
	}
	return out, rows.Err()
}
