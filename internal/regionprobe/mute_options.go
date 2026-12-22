package regionprobe

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Point identities come from the provider. A city or a shortened display
// label is not an identifier. Treat string and integer forms of 12 alike.
func pointID(raw json.RawMessage) string {
	var id string
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '"' {
		if json.Unmarshal(raw, &id) != nil || !safeID.MatchString(id) {
			return ""
		}
		return id
	}
	n, err := strconv.ParseUint(string(raw), 10, 64)
	if err != nil {
		return ""
	}
	return strconv.FormatUint(n, 10)
}

func regionName(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > 72 || strings.ContainsRune(s, utf8.RuneError) ||
		strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) != -1 {
		return ""
	}
	return s
}

// Partial samples can still describe an outage. Only let Watch subtract
// individual points when every row can be reconciled with the summary.
func (v Result) Identifiable() bool {
	switch v.Status {
	case "ok", "partial", "closed", "unreachable":
	default:
		return false
	}
	if v.Total < 1 || len(v.Sites) != v.Total || (v.Status == "ok" && v.OK != v.Total) ||
		(v.Status == "partial" && (v.OK <= 0 || v.OK >= v.Total)) ||
		((v.Status == "closed" || v.Status == "unreachable") && v.OK != 0) {
		return false
	}
	ids, names := map[string]bool{}, map[string]bool{}
	passed := 0
	for _, s := range v.Sites {
		name := strings.ToLower(regionName(s.Name))
		if name == "" || !safeID.MatchString(s.ID) || ids[s.ID] || names[name] || s.Region != regionName(s.Region) {
			return false
		}
		ids[s.ID], names[name] = true, true
		if s.OK {
			passed++
		}
	}
	return passed == v.OK
}

type MuteOption struct {
	Source, SiteID, Region, Label string
	Port                          int
}

func (r Reading) muteOptions(kind string, port, interval int, now int64) []MuteOption {
	out := []MuteOption{{Source: kind, Port: port}}
	if !r.Complete || r.Fresh != r.At || r.Fresh > now+10 || r.Fresh < now-int64(interval)*60-120 || !r.Identifiable() {
		return out
	}
	regions := map[string]bool{}
	for _, s := range r.Sites {
		if s.Region != "" && !regions[s.Region] {
			out = append(out, MuteOption{Source: kind, Port: port, Region: s.Region, Label: s.Region})
			regions[s.Region] = true
		}
		out = append(out, MuteOption{Source: kind, Port: port, SiteID: s.ID, Label: s.Name})
	}
	return out
}

// MuteOptions reads only the selected node's configured endpoints and latest
// measurements. It never schedules a check or requests provider credentials.
func MuteOptions(ctx context.Context, tx *sql.Tx, project, node string) ([]MuteOption, error) {
	rows, err := tx.QueryContext(ctx, `SELECT p.type,t->>'port',(p.metadata_json#>>'{policy,interval}')::int,
  coalesce(p.metadata_json->'readings'->(n.id||':'||(t->>'port')),'{}'),floor(extract(epoch from statement_timestamp()))::bigint
 FROM external_probe_providers p
 CROSS JOIN LATERAL jsonb_array_elements(p.metadata_json#>'{policy,targets}') t
 JOIN nodes n ON n.id=t->>'node_id' AND n.ip=t->>'address'
 WHERE n.id=$1 AND n.project_id=$2 AND p.metadata_json->>'project'=$2
 AND (n.status='active' AND n.management_mode IN ('axottle_managed','agentless') OR n.status='imported' AND n.remnawave_node_id IS NOT NULL)
 AND ((p.type='iwtsy' AND p.id=$3) OR (p.type='latencylab' AND p.id=$4))
 AND p.status='enabled' AND p.metadata_json->'policy' @> '{"enabled":true,"consent":true,"telegram":true}'
 ORDER BY p.type,t->>'port'`, node, project, record{Kind: IW, Project: project}.id(), record{Kind: Lab, Project: project}.id())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MuteOption
	for rows.Next() {
		var kind string
		var port, interval int
		var raw []byte
		var now int64
		if e := rows.Scan(&kind, &port, &interval, &raw, &now); e != nil {
			return nil, e
		}
		if port <= 0 || port > 65535 || interval < 5 || interval > 1440 {
			continue
		}
		var r Reading
		if json.Unmarshal(raw, &r) != nil {
			continue
		}
		out = append(out, r.muteOptions(kind, port, interval, now)...)
	}
	return out, rows.Err()
}
