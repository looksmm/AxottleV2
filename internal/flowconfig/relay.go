package flowconfig

import (
	"context"
	"encoding/json"
	"regexp"

	"github.com/looksmm/axottle/internal/tcprelay"
)

// Canonical JSON keeps settings comparable when verifying cached plans.
// Pair selection is per Flow and must never migrate through shared presets.
type Relays string

var relayID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,100}$`)

func (v Relays) Decode() (map[string]string, error) {
	m := map[string]string{}
	if v == "" {
		return m, nil
	}
	if json.Unmarshal([]byte(v), &m) != nil || m == nil || len(m) > 32 {
		return nil, errInvalid
	}
	for bridge, relay := range m {
		if !relayID.MatchString(bridge) || !relayID.MatchString(relay) || bridge == relay {
			return nil, errInvalid
		}
	}
	return m, nil
}

func (v *Relays) UnmarshalJSON(b []byte) error {
	m, err := Relays(b).Decode()
	if err != nil {
		return err
	}
	*v = ""
	if len(m) > 0 {
		raw, _ := json.Marshal(m)
		*v = Relays(raw)
	}
	return nil
}
func (v Relays) MarshalJSON() ([]byte, error) {
	m, err := v.Decode()
	if err != nil {
		return nil, err
	}
	return json.Marshal(m)
}
func (v Relays) Resolve(ctx context.Context, db tcprelay.Rows, project string) (map[string]tcprelay.Binding, error) {
	m, err := v.Decode()
	if err != nil {
		return nil, err
	}
	return tcprelay.Resolve(ctx, db, project, m)
}

func relayOptions(ctx context.Context, db tcprelay.Rows, project, flow string) ([]tcprelay.Binding, error) {
	options, err := tcprelay.Available(ctx, db, project)
	if err != nil || len(options) == 0 {
		return options, err
	}
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT a.node_id
 FROM connection_bundles b JOIN LATERAL (SELECT id FROM flow_graphs g WHERE g.bundle_id=b.id
 AND g.version_id=b.draft_version_id ORDER BY g.updated_at DESC LIMIT 1) g ON true
 JOIN flow_blocks f ON f.graph_id=g.id AND f.type='entry_node'
 CROSS JOIN LATERAL jsonb_array_elements_text(f.data_json->'assigned_node_ids') a(node_id)
 WHERE b.project_id=$1 AND b.id=$2`, project, flow)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := map[string]bool{}
	for rows.Next() {
		var id string
		if e := rows.Scan(&id); e != nil {
			return nil, e
		}
		ids[id] = true
	}
	out := []tcprelay.Binding{}
	for _, b := range options {
		if ids[b.Target] {
			out = append(out, b)
		}
	}
	return out, rows.Err()
}
