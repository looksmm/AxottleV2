package regionprobe

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/healthstore"
	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
)

type Service struct {
	DB    *sql.DB
	Vault *secretstore.Service
	http  client
}
type Node struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Address  string `json:"address"`
	Imported bool   `json:"imported"`
}
type Target struct {
	Node    string `json:"node_id"`
	Address string `json:"address"`
	Port    int    `json:"port"`
}

func (t Target) key() string { return t.Node + ":" + strconv.Itoa(t.Port) }

type Policy struct {
	Enabled  bool     `json:"enabled"`
	Consent  bool     `json:"consent"`
	Interval int      `json:"interval"`
	Daily    int      `json:"daily"`
	Telegram bool     `json:"telegram"`
	Targets  []Target `json:"targets"`
}
type Update struct {
	Project  string  `json:"project"`
	Kind     string  `json:"kind"`
	Revision string  `json:"revision"`
	Policy   *Policy `json:"policy"`
	Key      string  `json:"api_key"`
	Clear    bool    `json:"remove_key"`
}
type Reading struct {
	Result
	At       int64  `json:"at"`
	Next     int64  `json:"next"`
	Fresh    int64  `json:"fresh"`
	Failures int    `json:"failures"`
	Alert    bool   `json:"alert"`
	Last     string `json:"last"`
}
type State struct {
	Policy       Policy             `json:"policy"`
	Revision     string             `json:"revision"`
	Readings     map[string]Reading `json:"readings"`
	BlockedUntil int64              `json:"blocked_until"`
	Reason       string             `json:"reason,omitempty"`
	Account      *window            `json:"account,omitempty"`
	AccountAt    int64              `json:"account_at,omitempty"`
}
type record struct {
	State
	LeaseRevision string `json:"lease_revision,omitempty"`
	Project       string `json:"project"`
	Kind          string `json:"kind"`
	Hash          string `json:"key_hash,omitempty"`
	Lease         string `json:"lease,omitempty"`
	Until         int64  `json:"until,omitempty"`
}

func (p record) id() string     { return "probe-v1-" + p.Kind + "-" + hash(p.Project) }
func hash(v string) string      { return fmt.Sprintf("%x", sha256.Sum256([]byte(v))) }
func (p record) usage() string  { return "probe.usage." + p.Hash }
func (p record) secret() string { return p.id() + "-key" }
func (p record) save(ctx context.Context, tx *sql.Tx) error {
	status := "disabled"
	if p.Policy.Enabled {
		status = "enabled"
	}
	name := "IWTSY"
	if p.Kind == Lab {
		name = "LatencyLab"
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	var id any
	if p.Hash != "" {
		id = p.secret()
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO external_probe_providers(id,type,name,region,status,metadata_json,credential_secret_id)
 VALUES($1,$2,$3,'RU',$4,$5,$6) ON CONFLICT(id) DO UPDATE SET
 status=excluded.status,metadata_json=excluded.metadata_json,credential_secret_id=excluded.credential_secret_id,updated_at=clock_timestamp()`, p.id(), p.Kind, name, status, raw, id)
	return err
}

type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func load(ctx context.Context, db reader, project, kind string, lock bool) (record, error) {
	p := record{Kind: kind, Project: project}
	q := "SELECT metadata_json FROM external_probe_providers WHERE id=$1"
	if lock {
		q += " FOR UPDATE"
	}
	var raw []byte
	err := db.QueryRowContext(ctx, q, p.id()).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		p.Revision = "initial"
		p.Readings = map[string]Reading{}
		p.Policy = Policy{Interval: 360, Telegram: true, Targets: []Target{}}
		if kind == Lab {
			p.Policy.Interval = 120
			p.Policy.Daily = 20
		}
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal(raw, &p); err != nil || p.Project != project || p.Kind != kind || p.Readings == nil {
		return p, ErrInvalid
	}
	return p, nil
}

var hostname = regexp.MustCompile(`(?i)^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
}

func public(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, prefix := range reserved {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}
func validHost(host string) bool {
	if ip, e := netip.ParseAddr(host); e == nil {
		return public(ip)
	}
	return len(host) <= 253 && hostname.MatchString(host) && !strings.HasSuffix(host, ".local") && !strings.HasSuffix(host, ".internal")
}

const eligible = `(status='active' AND management_mode IN ('axottle_managed','agentless') OR status='imported' AND remnawave_node_id IS NOT NULL)`

func inventory(ctx context.Context, db reader, pid string) ([]Node, error) {
	rows, err := db.QueryContext(ctx, "SELECT id,name,ip,status='imported' FROM nodes WHERE project_id=$1 AND "+eligible+" ORDER BY status,lower(name),id", pid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Node{}
	for rows.Next() {
		var n Node
		if e := rows.Scan(&n.ID, &n.Name, &n.Address, &n.Imported); e != nil {
			return nil, e
		}
		if validHost(n.Address) {
			list = append(list, n)
		}
	}
	return list, rows.Err()
}
func (s Service) View(ctx context.Context, pid string, manage bool) (map[string]any, error) {
	nodes, e := inventory(ctx, s.DB, pid)
	if e != nil {
		return nil, e
	}
	h, _, e := healthstore.Load(ctx, s.DB)
	if e != nil {
		return nil, e
	}
	var watch, ready bool
	if e = s.DB.QueryRowContext(ctx, "SELECT to_regclass('axottle_watch.runtime') IS NOT NULL").Scan(&watch); e != nil {
		return nil, e
	}
	if watch {
		e = s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM axottle_watch.runtime r JOIN axottle_watch.scope sc ON sc.project_id=$1 WHERE r.singleton AND r.updated_at>now()-interval '2 minutes' AND r.value_json @> '{"probe_telegram_ready": true}')`, pid).Scan(&ready)
		if e != nil {
			return nil, e
		}
	}
	providers := map[string]any{}
	for _, kind := range []string{Lab, IW} {
		p, e := load(ctx, s.DB, pid, kind, false)
		if e != nil {
			return nil, e
		}
		var used int
		if p.Hash != "" {
			e = s.DB.QueryRowContext(ctx, `SELECT (value_json->>'used')::int FROM system_settings WHERE key=$1 AND value_json->>'day'=$2`, p.usage(), day()).Scan(&used)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return nil, e
			}
		}
		providers[kind] = map[string]any{"state": p.State, "key_set": p.Hash != "", "used": used}
	}
	return map[string]any{"items": []any{}, "project": pid, "can_manage": manage, "nodes": nodes, "probes": providers, "providers": []any{}, "scheduler": h.Scheduler, "telegram": ready && h.Has("telegram") && h.Scheduler, "now": time.Now().Unix()}, nil
}

// CurrentIW only uses an enabled, consented target matching the current node IP and port.
func CurrentIW(ctx context.Context, db reader, pid string) (map[string]Reading, error) {
	p, e := load(ctx, db, pid, IW, false)
	if e != nil || !p.Policy.Enabled || !p.Policy.Consent {
		return nil, e
	}
	nodes, e := inventory(ctx, db, pid)
	if e != nil {
		return nil, e
	}
	out := map[string]Reading{}
	for _, t := range p.Policy.Targets {
		if t.Port != 443 {
			continue
		}
		for _, n := range nodes {
			if t.Node == n.ID && t.Address == n.Address {
				if v, ok := p.Readings[t.key()]; ok {
					v.Sites = nil
					v.Complete = false
					out[t.Node] = v
				}
			}
		}
	}
	return out, nil
}
func day() string { return time.Now().UTC().Format(time.DateOnly) }

var ErrInvalid = errors.New("invalid probe settings")
var ErrConflict = errors.New("settings changed")

func (s Service) Update(ctx context.Context, pid, actor string, in Update) error {
	v := in.Policy
	if in.Project != pid || v == nil || v.Targets == nil || len(v.Targets) > 256 || v.Interval < 5 || v.Interval > 1440 || v.Enabled && (!v.Consent || len(v.Targets) == 0) {
		return ErrInvalid
	}
	switch in.Kind {
	case Lab:
		if v.Daily < 1 || v.Daily > 10000 || in.Key != "" && (!safeKey.MatchString(in.Key) || in.Clear) {
			return ErrInvalid
		}
	case IW:
		if in.Key != "" || in.Clear || v.Daily != 0 {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,137))", pid+":"+in.Kind); e != nil {
		return e
	}
	p, e := load(ctx, tx, pid, in.Kind, true)
	if e != nil {
		return e
	}
	if p.Revision != in.Revision {
		return ErrConflict
	}
	list, e := inventory(ctx, tx, pid)
	if e != nil {
		return e
	}
	allowed := map[string]string{}
	for _, n := range list {
		allowed[n.ID] = n.Address
	}
	counts := map[string]int{}
	readings := map[string]Reading{}
	for _, t := range v.Targets {
		counts[t.Node]++
		k := t.key()
		if _, dup := readings[k]; dup || counts[t.Node] > 8 || t.Address == "" || allowed[t.Node] != t.Address || t.Port < 1 || t.Port > 65535 {
			return ErrInvalid
		}
		var r Reading
		for _, prev := range p.Policy.Targets {
			if t == prev && p.Policy.Enabled && v.Enabled {
				r = p.Readings[k]
				if r.At > 0 {
					r.Next = r.At + int64(v.Interval*60)
				}
			}
		}
		readings[k] = r
	}
	if in.Clear || in.Key != "" {
		if s.Vault == nil {
			return errors.New("secret store unavailable")
		}
		vault := s.Vault.WithTx(tx)
		if in.Clear {
			if e = vault.Delete(ctx, p.secret()); e != nil {
				return e
			}
			p.Hash = ""
		} else {
			if e = vault.Put(ctx, p.secret(), "latencylab", []byte(in.Key), nil); e != nil {
				return e
			}
			p.Hash = hash(in.Key)
		}
		p.Account = nil
		p.AccountAt = 0
		if p.Reason == "key_rejected" {
			p.Reason = ""
			p.BlockedUntil = 0
		}
	}
	if v.Enabled && in.Kind == Lab && p.Hash == "" {
		return ErrInvalid
	}
	if p.Reason == "daily_limit" && v.Daily > p.Policy.Daily || in.Key != "" && (p.Reason == "daily_limit" || p.Reason == "account_limit") {
		p.Reason = ""
		p.BlockedUntil = 0
		for k, r := range readings {
			if r.Status == "daily_limit" || r.Status == "account_limit" {
				r.Next = 0
				readings[k] = r
			}
		}
	}
	p.LeaseRevision = ""
	p.Revision = rand.Text()
	p.Policy = *v
	p.Readings = readings
	if e = p.save(ctx, tx); e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,resource_name,summary,status,metadata_json)
 VALUES('admin',$1,'probe.update','settings',$2,$3,'Обновлены настройки внешних проверок','ok',jsonb_build_object('enabled',$4::boolean,'endpoints',$5::int,'key_changed',$6::boolean))`, actor, p.id(), p.Kind, v.Enabled, len(v.Targets), in.Clear || in.Key != "")
	if e != nil {
		return e
	}
	return tx.Commit()
}
