package flowtools

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

const maxFlowHosts = 64

var hostReads = make(chan struct{}, 4)

type hostInspection struct {
	Project string           `json:"project_id"`
	Flow    string           `json:"flow_id"`
	Version string           `json:"version_id"`
	Number  int              `json:"version_number"`
	Checked time.Time        `json:"checked_at"`
	Status  string           `json:"status"`
	Hosts   []hostComparison `json:"hosts"`
}

type hostComparison struct {
	UUID   string      `json:"uuid"`
	Node   string      `json:"node_id"`
	Role   string      `json:"role"`
	Status string      `json:"status"`
	Fields []hostField `json:"fields"`
}

type hostField struct {
	Name     string  `json:"name"`
	Status   string  `json:"status"`
	Expected *string `json:"expected,omitempty"`
	Actual   *string `json:"actual,omitempty"`
}

type appliedHost struct {
	UUID, Connection, Node, Address, Port, Profile, Inbound string
	SNI, Host                                               sql.NullString
}

// Go through both native access checks, including project membership. The
// active version and resource bindings are checked again after the network
// call, without holding database locks or an open transaction across it.
func (s *LocalReality) hostBindings(r *http.Request, read Reader, project, flow string) (hostInspection, []appliedHost, int) {
	report := hostInspection{Project: project, Flow: flow, Hosts: []hostComparison{}, Status: "unknown"}
	var unit struct {
		ID      string
		Project string `json:"project_id"`
		Version string `json:"active_version_id"`
	}
	if code := authorize(r, read, "remnawave.view"); code != 200 {
		return report, nil, code
	}
	if code := read(r, "/api/v1/connection-units/"+flow, &unit); code != 200 {
		return report, nil, code
	}
	if unit.Project != project || unit.ID != flow {
		return report, nil, 404
	}
	if !identifier.MatchString(unit.Version) {
		return report, nil, 409
	}
	report.Version = unit.Version
	// Only published Host UUIDs recorded at Apply identify the Flow. Never
	// infer ownership from a matching name, endpoint or hidden Host prefix.
	// Older versions may lack the client overrides on the profile. SQL NULL
	// remains unknown, whereas a committed empty string means no override.
	rows, err := s.Database.QueryContext(r.Context(), `
SELECT v.version_number,lower(h.resource_id),coalesce(h.metadata_json->>'connection_id',''),
 coalesce(n.id,''), coalesce(h.metadata_json->>'address',''), coalesce(h.metadata_json->>'port',''),
 coalesce(h.metadata_json->>'profile_uuid',''), coalesce(h.metadata_json->>'inbound_uuid',''),
 p.metadata_json->>'client_sni',p.metadata_json->>'client_host'
FROM connection_bundles b
JOIN connection_bundle_versions v ON v.bundle_id=b.id AND v.id=b.active_version_id AND v.version_type='applied'
LEFT JOIN flow_generated_resources h ON h.bundle_id=b.id AND h.version_id=v.id
 AND h.external_system='remnawave' AND h.resource_type='remnawave_host'
 AND h.ownership='managed_by_flow_builder' AND coalesce(h.metadata_json->>'role','standard')='standard'
LEFT JOIN nodes n ON n.project_id=b.project_id AND n.id=coalesce(h.metadata_json->>'node_id',h.metadata_json->>'local_ref')
LEFT JOIN flow_generated_resources p ON p.bundle_id=b.id AND p.version_id=v.id
 AND p.external_system='remnawave' AND p.resource_type='remnawave_config_profile'
 AND p.ownership='managed_by_flow_builder' AND p.metadata_json->>'role'='entry'
 AND p.metadata_json->>'connection_id'=h.metadata_json->>'connection_id'
 AND p.resource_id=h.metadata_json->>'profile_uuid'
 AND p.metadata_json->>'inbound_uuid'=h.metadata_json->>'inbound_uuid'
 AND p.metadata_json->>'node_id'=n.id
WHERE b.project_id=$1 AND b.id=$2 AND v.id=$3
 AND NOT EXISTS (SELECT FROM core_flow_apply_operations WHERE project_id=b.project_id AND flow_id=b.id AND status IN ('reconciliation_required','removing'))
ORDER BY lower(h.resource_id) LIMIT $4`, project, flow, unit.Version, maxFlowHosts+1)
	if err != nil {
		return report, nil, 503
	}
	defer rows.Close()
	var records []appliedHost
	for rows.Next() {
		var h appliedHost
		var id sql.NullString
		if err := rows.Scan(&report.Number, &id, &h.Connection, &h.Node, &h.Address, &h.Port, &h.Profile, &h.Inbound, &h.SNI, &h.Host); err != nil {
			return report, nil, 503
		}
		if !id.Valid {
			continue
		}
		h.UUID = id.String
		if len(records) >= maxFlowHosts {
			return report, nil, 413
		}
		if !remnaUUID.MatchString(h.UUID) || !identifier.MatchString(h.Connection) ||
			len(records) > 0 && (records[0].Connection != h.Connection || records[len(records)-1].UUID == h.UUID) {
			return report, nil, 409
		}
		if !identifier.MatchString(h.Node) {
			h.Node = ""
		}
		records = append(records, h)
	}
	if rows.Err() != nil {
		return report, nil, 503
	}
	if report.Number <= 0 {
		return report, nil, 409
	}
	return report, records, 200
}

func (s *LocalReality) inspectFlowHosts(w http.ResponseWriter, r *http.Request, read Reader, project, flow string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	if !sameSite(r) {
		w.WriteHeader(403)
		return
	}
	var input *struct{}
	if !readOnlyJSON(r, w, &input) || input == nil {
		w.WriteHeader(400)
		return
	}
	if s.Database == nil {
		w.WriteHeader(503)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	report, records, code := s.hostBindings(r, read, project, flow)
	if code != 200 {
		w.WriteHeader(code)
		return
	}
	if len(records) > 0 {
		select {
		case hostReads <- struct{}{}:
			defer func() { <-hostReads }()
		default:
			w.WriteHeader(429)
			return
		}
		conn := records[0].Connection
		var base, stored, revision string
		err := s.Database.QueryRowContext(ctx, `SELECT api_url,api_token_encrypted,xmin::text FROM remnawave_connections WHERE project_id=$1 AND id=$2`, project, conn).Scan(&base, &stored, &revision)
		if errors.Is(err, sql.ErrNoRows) {
			w.WriteHeader(409)
			return
		}
		if err != nil {
			w.WriteHeader(503)
			return
		}
		token, err := s.Secrets.RemnawaveToken(ctx, conn, stored)
		token = strings.TrimSpace(token)
		if err != nil || token == "" {
			w.WriteHeader(503)
			return
		}
		live, err := readCurrentHosts(ctx, base, token)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		fresh, updated, code := s.hostBindings(r, read, project, flow)
		if code != 200 {
			w.WriteHeader(code)
			return
		}
		var unchanged bool
		err = s.Database.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM remnawave_connections WHERE project_id=$1 AND id=$2 AND xmin::text=$3)`, project, conn, revision).Scan(&unchanged)
		if err != nil {
			w.WriteHeader(503)
			return
		}
		if !unchanged || fresh.Version != report.Version || fresh.Number != report.Number || !slices.Equal(updated, records) {
			w.WriteHeader(409)
			return
		}
		report.Status = "match"
		for _, expected := range records {
			item := compareHost(expected, live[expected.UUID], token)
			report.Hosts = append(report.Hosts, item)
			report.Status = combineHostStatus(report.Status, item.Status)
		}
	}
	report.Checked = time.Now().UTC()
	response(w, 200, report)
}

// Preserve absent values as unknown. Only an explicit null/empty override
// means that Remnawave removed the former SNI or transport Host.
type liveHost struct {
	UUID                 string
	Address              string
	Port                 int
	SNI, Host            json.RawMessage
	IsHidden, IsDisabled *bool
	Inbound              struct {
		Profile string `json:"configProfileUuid"`
		Inbound string `json:"configProfileInboundUuid"`
	}
}

func readCurrentHosts(ctx context.Context, base, token string) (map[string]liveHost, error) {
	base = strings.TrimSuffix(strings.TrimRight(base, "/"), "/api")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/hosts", nil)
	if err != nil || req.URL.User != nil || req.URL.RawQuery != "" || req.URL.Fragment != "" {
		return nil, errors.New("invalid Remnawave URL")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "Axottle/2.0")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-cache")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	invalid := errors.New("incomplete host list")
	if res.StatusCode != http.StatusOK {
		return nil, invalid
	}
	const maxBytes = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil || len(raw) > maxBytes || !json.Valid(raw) {
		return nil, invalid
	}
	raw = bytes.TrimSpace(raw)
	if raw[0] == '{' {
		var env struct{ Response json.RawMessage }
		if json.Unmarshal(raw, &env) != nil {
			return nil, invalid
		}
		raw = env.Response
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if start, err := dec.Token(); err != nil || start != json.Delim('[') {
		return nil, invalid
	}
	hosts := map[string]liveHost{}
	for dec.More() {
		var h liveHost
		if len(hosts) >= 8192 || dec.Decode(&h) != nil || !remnaUUID.MatchString(h.UUID) {
			return nil, invalid
		}
		h.UUID = strings.ToLower(h.UUID)
		if _, exists := hosts[h.UUID]; exists {
			return nil, invalid
		}
		hosts[h.UUID] = h
	}
	if end, err := dec.Token(); err != nil || end != json.Delim(']') {
		return nil, invalid
	}
	return hosts, nil
}

func combineHostStatus(prior, next string) string {
	switch {
	case prior == "different" || next == "different" || next == "missing":
		return "different"
	case prior == "unknown" || next == "unknown":
		return "unknown"
	default:
		return "match"
	}
}

func compareHost(expected appliedHost, actual liveHost, token string) hostComparison {
	item := hostComparison{UUID: expected.UUID, Node: expected.Node, Role: "standard", Status: "match"}
	add := func(name string, want, got *string) {
		status := "unknown"
		if want != nil && got != nil {
			status = "match"
			if *want != *got {
				status = "different"
			}
		}
		item.Status = combineHostStatus(item.Status, status)
		item.Fields = append(item.Fields, hostField{Name: name, Status: status, Expected: want, Actual: got})
	}
	id := func(value string) *string {
		if !remnaUUID.MatchString(value) {
			return nil
		}
		return new(strings.ToLower(value))
	}
	flag := func(value *bool) *string {
		if value == nil {
			return nil
		}
		return new(strconv.FormatBool(*value))
	}
	port := func(v string) *string {
		n, e := strconv.ParseUint(v, 10, 16)
		if e != nil || n == 0 || strconv.FormatUint(n, 10) != v {
			return nil
		}
		return &v
	}
	// The API is untrusted. Do not copy URLs, credentials, response text
	// or other arbitrary strings into the panel, even on a mismatch.
	name := func(value string, allowPort bool) *string {
		if len(value) > 259 || token != "" && strings.Contains(value, token) {
			return nil
		}
		host := value
		if allowPort {
			if h, p, err := net.SplitHostPort(host); err == nil && port(p) != nil {
				host = h
			}
		}
		a, e := netip.ParseAddr(host)
		if e == nil && a.Zone() == "" || len(host) <= 253 && localName.MatchString(strings.TrimSuffix(strings.ToLower(host), ".")) {
			return &value
		}
		return nil
	}
	override := func(value sql.NullString, allowPort bool) *string {
		if !value.Valid {
			return nil
		}
		if value.String == "" {
			return &value.String
		}
		return name(value.String, allowPort)
	}
	remoteOverride := func(raw json.RawMessage, allowPort bool) *string {
		var v string
		if json.Unmarshal(raw, &v) != nil {
			return nil
		}
		return override(sql.NullString{String: v, Valid: true}, allowPort)
	}
	add("address", name(expected.Address, false), name(actual.Address, false))
	add("port", port(expected.Port), port(strconv.Itoa(actual.Port)))
	add("sni", override(expected.SNI, false), remoteOverride(actual.SNI, false))
	add("host", override(expected.Host, true), remoteOverride(actual.Host, true))
	add("profile_uuid", id(expected.Profile), id(actual.Inbound.Profile))
	add("inbound_uuid", id(expected.Inbound), id(actual.Inbound.Inbound))
	add("hidden", new("false"), flag(actual.IsHidden))
	add("disabled", new("false"), flag(actual.IsDisabled))
	if actual.UUID == "" {
		item.Status = "missing"
	}
	return item
}
