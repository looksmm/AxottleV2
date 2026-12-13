package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"
)

// A separate versioned section is deliberate. Existing installations have
// legacy switches for blocking, running shell actions and user throttling.
// Never interpret any of those switches as consent to start a collector.
type abusePolicy struct {
	Enabled     bool `json:"enabled"`
	Telegram    bool `json:"telegram_alerts_enabled"`
	Interval    int  `json:"detector_interval_sec"`
	Days        int  `json:"evidence_retention_days"`
	Peak        int  `json:"peak_mbps"`
	Sustained   int  `json:"sustained_mbps"`
	Connections bool `json:"connections_enabled"`
	Total       int  `json:"connection_count"`
	Ports       int  `json:"unique_ports"`
	UDP         int  `json:"udp_dest_fanout"`
	Mail        int  `json:"smtp_count"`
}

var recommendedAbuse = abusePolicy{
	Enabled: true, Telegram: true, Interval: 60, Days: 30,
	Peak: 200, Sustained: 100, Connections: true, Total: 50000, Ports: 500, UDP: 1000, Mail: 50,
}

func (p abusePolicy) valid() bool {
	return slices.Contains([]int{60, 120, 300}, p.Interval) && slices.Contains([]int{7, 14, 30, 60, 90}, p.Days) &&
		p.Peak > p.Sustained && p.Sustained >= 1 && p.Peak <= 100000 &&
		p.Total >= 100 && p.Total <= 10000000 && p.Ports >= 10 && p.Ports <= 65535 &&
		p.UDP >= 10 && p.UDP <= 1000000 && p.Mail >= 1 && p.Mail <= 100000
}
func (p abusePolicy) patch(fields map[string]json.RawMessage) (abusePolicy, bool) {
	if len(fields) == 0 {
		return p, false
	}
	encoded, _ := json.Marshal(p)
	var current map[string]json.RawMessage
	_ = json.Unmarshal(encoded, &current)
	for k, v := range fields {
		if current[k] == nil || string(v) == "null" {
			return p, false
		}
		current[k] = v
	}
	raw, _ := json.Marshal(current)
	valid := json.Unmarshal(raw, &p) == nil && p.valid()
	return p, valid
}

type abuseConfig struct {
	Policy   abusePolicy `json:"monitor"`
	Revision string      `json:"revision"`
}
type abuseQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func loadAbuse(ctx context.Context, db abuseQuerier) (abuseConfig, error) {
	var raw []byte
	var at time.Time
	p := recommendedAbuse
	p.Enabled = false
	p.Telegram = false
	p.Connections = false
	err := db.QueryRowContext(ctx, `SELECT policy_json->'monitor_v1',updated_at FROM abuse_policy WHERE id=1`).Scan(&raw, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return abuseConfig{p, "none"}, nil
	}
	if err != nil {
		return abuseConfig{}, err
	}
	if len(raw) > 0 {
		var saved abusePolicy
		if json.Unmarshal(raw, &saved) != nil || !saved.valid() {
			return abuseConfig{}, errors.New("invalid monitor policy")
		}
		p = saved
	}
	return abuseConfig{p, at.UTC().Format(time.RFC3339Nano)}, nil
}
func abuseAdmin(op *Operator) bool {
	return (op.GlobalProjects || op.IsBootstrapSuperuser) && (op.Can("settings.manage") || op.Can("abuse.manage"))
}
func (a *APIPlane) abuseReader(w http.ResponseWriter, r *http.Request, settings bool) (*Operator, bool) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return nil, false
	}
	if !op.Can("abuse.view") && !op.Can("abuse.manage") && !(settings && (op.Can("settings.view") || op.Can("settings.manage"))) {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return nil, false
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Axottle-Engine", "native-go")
	return op, true
}
func abuseReply(w http.ResponseWriter, op *Operator, c abuseConfig) {
	writeJSON(w, 200, map[string]any{"monitor": c.Policy, "recommended": recommendedAbuse, "revision": c.Revision, "can_manage": abuseAdmin(op), "can_review": op.Can("abuse.view") || op.Can("abuse.manage"), "mode": "report_only",
		"telegram_alerts_enabled": c.Policy.Telegram, "detector_interval_sec": c.Policy.Interval, "evidence_retention_days": c.Policy.Days,
		"signal_collector":     map[string]any{"enabled": c.Policy.Enabled, "privacy_mode": true},
		"bandwidth_thresholds": map[string]int64{"spike_bps": int64(c.Policy.Peak) * 1e6, "sustained_bps": int64(c.Policy.Sustained) * 1e6, "window_sec": 300},
		"conntrack_thresholds": map[string]int{"count": c.Policy.Total}})
}
func (a *APIPlane) handleGetAbusePolicy(w http.ResponseWriter, r *http.Request) {
	op, ok := a.abuseReader(w, r, true)
	if !ok {
		return
	}
	c, e := loadAbuse(r.Context(), a.db)
	if e != nil {
		storageFailure(w)
		return
	}
	abuseReply(w, op, c)
}

const abuseLock = 781624589708

var abuseConflict = errors.New("policy changed")
var abuseInvalid = errors.New("invalid monitor settings")

func saveAbuse(ctx context.Context, db *sql.DB, actor, revision string, fields map[string]json.RawMessage) (abuseConfig, error) {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return abuseConfig{}, e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", abuseLock); e != nil {
		return abuseConfig{}, e
	}
	c, e := loadAbuse(ctx, tx)
	if e != nil {
		return c, e
	}
	if c.Revision != revision {
		return c, abuseConflict
	}
	p, valid := c.Policy.patch(fields)
	if !valid {
		return c, abuseInvalid
	}
	saved, e := writeAbusePolicy(ctx, tx, actor, c, p)
	if e != nil {
		return c, e
	}
	return saved, tx.Commit()
}
func writeAbusePolicy(ctx context.Context, tx *sql.Tx, actor string, c abuseConfig, p abusePolicy) (abuseConfig, error) {
	var e error
	before, _ := json.Marshal(c.Policy)
	after, _ := json.Marshal(p)
	var at time.Time
	e = tx.QueryRowContext(ctx, `INSERT INTO abuse_policy(id,policy_json,updated_at,updated_by)
 VALUES (1,jsonb_build_object('monitor_v1',$1::jsonb),clock_timestamp(),$2)
 ON CONFLICT(id) DO UPDATE SET policy_json=abuse_policy.policy_json||excluded.policy_json,
 updated_at=excluded.updated_at,updated_by=excluded.updated_by RETURNING updated_at`, after, actor).Scan(&at)
	if e != nil {
		return c, e
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,resource_name,summary,status,metadata_json)
 VALUES('admin',$1,'abuse.policy.update','settings','abuse_policy','Anti-abuse','Обновлена политика наблюдения Anti-abuse','ok',jsonb_build_object('before',$2::jsonb,'after',$3::jsonb))`, actor, before, after)
	if e != nil {
		return c, e
	}
	return abuseConfig{p, at.UTC().Format(time.RFC3339Nano)}, nil
}
func (a *APIPlane) handleUpdateAbusePolicy(w http.ResponseWriter, r *http.Request) {
	op, ok := a.abuseReader(w, r, true)
	if !ok {
		return
	}
	if !abuseAdmin(op) {
		writeJSON(w, 403, map[string]string{"error": "global permission required"})
		return
	}
	var body struct {
		Revision string                     `json:"revision"`
		Monitor  map[string]json.RawMessage `json:"monitor"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	d.DisallowUnknownFields()
	if d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF || body.Revision == "" || body.Monitor == nil {
		writeJSON(w, 400, map[string]string{"error": "invalid policy"})
		return
	}
	c, e := saveAbuse(r.Context(), a.db, op.Username, body.Revision, body.Monitor)
	switch e {
	case nil:
		abuseReply(w, op, c)
	case abuseConflict:
		writeJSON(w, 409, map[string]string{"error": e.Error()})
	case abuseInvalid:
		writeJSON(w, 400, map[string]string{"error": e.Error()})
	default:
		storageFailure(w)
	}
}
