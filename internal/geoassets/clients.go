package geoassets

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Publication state stores identifiers and content hashes, never access keys,
// customer subscription URLs, original templates, or other response headers.
const clientSchema = `CREATE TABLE IF NOT EXISTS core_geo_clients (
 project_id text PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
 token text NOT NULL UNIQUE, meta jsonb NOT NULL,
 sing bytea, clash bytea, checked_at timestamptz NOT NULL DEFAULT now())`

type clientOptions struct {
	All        bool              `json:"all"`
	Inline     bool              `json:"inline"`
	Connection string            `json:"connection"`
	Origin     string            `json:"origin"`
	Clients    []string          `json:"clients"`
	Sources    map[string]string `json:"sources"`
	Page       string            `json:"page"`
	Detect     bool              `json:"detect"`
	Auto       bool              `json:"auto"`
	Updates    bool              `json:"updates"`
}
type clientRequest struct {
	App      string        `json:"app"`
	Username string        `json:"username"`
	OS       string        `json:"os"`
	Action   string        `json:"action"`
	Version  int64         `json:"version"`
	Options  clientOptions `json:"options"`
	Revision string        `json:"revision"`
	Link     string        `json:"link"`
}
type templateRef struct{ ID, Hash, Intended string }
type publication struct {
	HeaderUpdated          int64
	Profile                clientProfile
	Key, Backend, PageHash string
	Options                clientOptions
	Copies                 map[string]templateRef
	Rules                  map[string]string
	// NextHapp permits recovery after losing the response to a header refresh.
	NextHapp string
	NextIncy string
	Skipped  []string
	Policy   Policy
	Tag      string
	Version  int64
	Pending  bool
	Updated  time.Time
	Note     string
}

func (b publication) link() string { return b.Options.Origin + "/routing/" + b.Key + "/" }
func (b publication) templateName(f clientFormat) string {
	return "Axottle_" + b.Key[:12] + "_" + f.Key
}
func (o clientOptions) has(key string) bool { return slices.Contains(o.Clients, key) }
func (o clientOptions) remote() bool        { return o.Detect || o.Page != "" }
func (o clientOptions) native() bool {
	return o.has("singbox") || o.has("mihomo") || o.has("clash") || o.has("stash")
}
func (b publication) release() *Release {
	if b.Policy.Inline() {
		return &Release{Tag: InlineTag}
	}
	prefix := "https://github.com/" + repo + "/releases/download/" + b.Tag + "/"
	if b.Options.Updates {
		prefix = b.link()
	}
	return &Release{Tag: b.Tag, Site: File{URL: prefix + "geosite.dat"}, IP: File{URL: prefix + "geoip.dat"}}
}
func (b publication) happ() string {
	return b.Policy.subscriptionHeader(b.release(), b.clientProfile(), b.HeaderUpdated)
}
func (b publication) info(s state) object {
	return object{"current": b.current(s), "link": b.Key, "url": b.link(), "options": b.Options, "version": b.Version, "tag": b.Tag, "updated": b.Updated, "pending": b.Pending, "note": b.Note, "skipped": b.Skipped}
}
func getPublication(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, project string) (*publication, error) {
	var raw []byte
	err := q.QueryRowContext(ctx, "SELECT meta FROM core_geo_clients WHERE project_id=$1", project).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	var b publication
	if err != nil || json.Unmarshal(raw, &b) != nil || len(b.Key) != 32 {
		return nil, errStorage
	}
	return &b, nil
}
func (b *publication) store(ctx context.Context, db *sql.DB, project string, files *providers, create bool) error {
	raw, err := json.Marshal(b)
	if err != nil {
		return errStorage
	}
	var res sql.Result
	if create {
		res, err = db.ExecContext(ctx, "INSERT INTO core_geo_clients(project_id,token,meta,sing,clash) VALUES($1,$2,$3,$4,$5)", project, b.Key, string(raw), files.Sing, files.Clash)
	} else if files != nil {
		res, err = db.ExecContext(ctx, "UPDATE core_geo_clients SET meta=$3,sing=$4,clash=$5,checked_at=now() WHERE project_id=$1 AND token=$2", project, b.Key, string(raw), files.Sing, files.Clash)
	} else {
		res, err = db.ExecContext(ctx, "UPDATE core_geo_clients SET meta=$3 WHERE project_id=$1 AND token=$2", project, b.Key, string(raw))
	}
	if err != nil {
		return errStorage
	}
	if n, err := res.RowsAffected(); n != 1 || err != nil {
		return errChanged
	}
	return nil
}
func (o *clientOptions) validate(host string) error {
	u, err := url.Parse(o.Origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || o.Origin != "https://"+u.Host || !strings.EqualFold(host, u.Host) {
		return errors.New("Откройте панель по её публичному HTTPS-адресу для публикации профиля.")
	}
	if err := o.selectClients(); err != nil {
		return err
	}
	if o.remote() && o.Connection == "" {
		return errors.New("Выберите подключение Remnawave.")
	}
	return nil
}
func (o clientOptions) compile(ctx context.Context, s state) (providers, error) {
	if !o.native() {
		return providers{}, nil
	}
	pr, e := compileProviders(ctx, s)
	if e != nil {
		return providers{}, e
	}
	if (o.has("mihomo") || o.has("clash") || o.has("stash")) && pr.ClashIssue != "" {
		return providers{}, errors.New(pr.ClashIssue)
	}
	if o.has("clash") && pr.LegacyIssue != "" && (!o.All || pr.Count == pr.Regex) {
		return providers{}, errors.New(pr.LegacyIssue)
	}
	return pr, nil
}

func clientLockForUpdates(ctx context.Context, db *sql.DB) (*sql.Tx, error) {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return nil, errStorage
	}
	var ok bool
	if tx.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock(hashtext('axottle.geo.happ.srr'))").Scan(&ok) != nil || !ok {
		tx.Rollback()
		return nil, errors.New("Уже идёт операция выдачи. Повторите через несколько секунд.")
	}
	return tx, nil
}
func clientLock(ctx context.Context, db *sql.DB, project string, version int64) (*sql.Tx, error) {
	tx, err := clientLockForUpdates(ctx, db)
	if err != nil {
		return nil, err
	}
	var current int64
	if tx.QueryRowContext(ctx, "SELECT version FROM core_geo_direct WHERE project_id=$1 FOR UPDATE", project).Scan(&current) != nil || version != current {
		tx.Rollback()
		return nil, errChanged
	}
	return tx, nil
}

var resourceID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func (r *Routing) clientAction(ctx context.Context, db *sql.DB, project, host string, in clientRequest) (object, error) {
	current, err := read(ctx, db, project)
	if err != nil || current.Release == nil || current.Version != in.Version {
		return nil, errors.New("Сохраните настройки Direct и обновите страницу.")
	}
	b, err := getPublication(ctx, db, project)
	if err != nil {
		return nil, err
	}
	out := object{"project_id": project}
	if b != nil {
		out["active"] = b.info(current)
	}
	if in.Action == "status" {
		return out, nil
	}
	if in.Action == "verify" {
		if b == nil || b.Key != in.Link || !b.current(current) || !b.Options.Detect || !b.Options.has(in.App) {
			return nil, errChanged
		}
		panel, e := r.remote(ctx, project, b.Options.Connection)
		if e != nil {
			return nil, e
		}
		probe, e := panel.probeClient(ctx, in.Username, in.OS, in.App, b, subscriptionHTTP)
		if e != nil {
			return nil, e
		}
		// Network I/O is outside a transaction. Never label an observation
		// as current if the publication changed during the catalog read.
		after, e := getPublication(ctx, db, project)
		if e != nil {
			return nil, e
		}
		var version int64
		if after == nil || digest(after) != digest(b) ||
			db.QueryRowContext(ctx, "SELECT version FROM core_geo_direct WHERE project_id=$1", project).Scan(&version) != nil || version != in.Version {
			return nil, errChanged
		}
		return object{"project_id": project, "version": version, "probe": probe}, nil
	}
	if in.Action == "catalog" {
		p, e := r.remote(ctx, project, in.Options.Connection)
		if e != nil {
			return nil, e
		}
		return out, clientCatalog(ctx, p, out)
	}
	var files *providers
	var skipped []string
	if in.Action == "publish" {
		saved, e := readDelivery(ctx, db, project)
		if e != nil || saved == nil {
			return nil, errors.New("Сохраните настройки выдачи.")
		}
		in.Options = *saved
		in.Options.Origin = "https://" + host
	}
	if current.Policy.Inline() {
		in.Options.Updates = false
		if in.Action == "daily" || in.Action == "pin" {
			return nil, errors.New("Подписки работают без геобаз.")
		}
	}
	switch in.Action {
	case "preview", "apply", "publish":
		if b != nil {
			return nil, errors.New("Сначала откатите предыдущую публикацию.")
		}
		if err = in.Options.validate(host); err != nil {
			return nil, err
		}
		var p remotePanel
		if in.Options.remote() {
			p, err = r.remote(ctx, project, in.Options.Connection)
			if err != nil {
				return nil, err
			}
		}
		var compiled providers
		compiled, skipped, err = in.Options.prepare(ctx, current, p)
		files = &compiled
	case "sync", "pause", "resume", "rollback", "daily", "pin":
		if b == nil || b.Key != in.Link {
			return nil, errChanged
		}
		if (in.Action == "pin" || in.Action == "daily") && (!b.Options.Auto || !current.Policy.Default || !b.current(current)) {
			return nil, errChanged
		}
		if (in.Action == "sync" && !b.sameRules(current) || in.Action == "pin") && (b.Tag != current.Policy.Tag || !slices.Equal(b.Policy.Domains, current.Policy.Domains) || !slices.Equal(b.Policy.IPs, current.Policy.IPs)) {
			var compiled providers
			compiled, err = b.Options.compile(ctx, current)
			files = &compiled
		}
	default:
		return nil, errors.New("Неизвестная операция публикации.")
	}
	if err != nil {
		return nil, err
	}
	tx, err := clientLock(ctx, db, project, current.Version)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	latest, err := getPublication(ctx, tx, project)
	if err != nil || digest(latest) != digest(b) {
		return nil, errChanged
	}
	if b != nil {
		var p remotePanel
		if in.Action == "pause" || in.Action == "resume" {
			if b.Pending {
				return nil, errChanged
			}
			b.Options.Auto = in.Action == "resume"
			if !b.Options.Auto {
				b.Options.Updates = false
			}
			// Stable file URLs already in clients keep resolving to the last checked tag.
			err = b.store(ctx, db, project, nil, false)
		} else {
			if b.Options.remote() {
				p, err = r.remote(ctx, project, b.Options.Connection)
				if err != nil {
					return nil, err
				}
			}
			if in.Action == "rollback" {
				err = b.rollback(ctx, db, project, p)
				if err == nil {
					delete(out, "active")
					return out, nil
				}
			} else {
				err = b.refresh(ctx, db, project, p, current, files, in.Action)
			}
		}
		out["active"] = b.info(current)
		return out, err
	}
	if in.Options.has("happ") && in.Options.Detect {
		j, e := loadJournal(ctx, r.Secrets, project)
		if e != nil {
			return nil, e
		}
		if j.Intent != nil {
			return nil, errUnknown
		}
		if j.target() != nil && !in.Options.Inline {
			return nil, errors.New("У Happ уже есть привязка. Откатите её или снимите отметку Happ в новой публикации.")
		}
	}
	key := make([]byte, 16)
	if _, err = rand.Read(key); err != nil {
		return nil, err
	}
	b = &publication{Profile: current.Profile, Skipped: skipped, Key: hex.EncodeToString(key), Options: in.Options, Version: current.Version, Tag: current.Release.Tag, Policy: current.Policy, Updated: time.Now().UTC(), Pending: true, Rules: map[string]string{}, Copies: map[string]templateRef{}}
	if current.Policy.Default && !current.Policy.Inline() {
		b.HeaderUpdated = b.Updated.Unix()
	}
	plan := &publishPlan{}
	if b.Options.remote() {
		p, e := r.remote(ctx, project, b.Options.Connection)
		if e != nil {
			return nil, e
		}
		plan, err = b.plan(ctx, p)
		if err != nil {
			return nil, err
		}
	}
	out["revision"] = digest([]any{project, current.Version, in.Options, plan.Revision})
	out["steps"] = plan.Steps
	out["count"] = files.Count
	out["skipped"] = b.Skipped
	out["buttons"] = plan.Buttons
	out["tag"] = current.Release.Tag
	if in.Action == "preview" {
		return out, nil
	}
	if in.Action != "publish" && in.Revision != out["revision"] {
		return nil, errChanged
	}
	if err = b.store(ctx, db, project, files, true); err != nil {
		return nil, err
	}
	if err = b.publish(ctx, db, project, plan); err != nil {
		return nil, errors.New("Публикация не завершена. Выполните откат перед повтором. " + err.Error())
	}
	b.Pending = false
	if err = b.store(ctx, db, project, nil, false); err != nil {
		return nil, err
	}
	out["active"] = b.info(current)
	return out, nil
}
func (r *Routing) serveClients(w http.ResponseWriter, req *http.Request, db *sql.DB, project string, can func(string) bool) {
	if req.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	if !canPublish(can) {
		problem(w, 403, errDenied.Error())
		return
	}
	if r == nil || r.Secrets == nil || r.Resolve == nil || ensure(req.Context(), db) != nil {
		unavailable(w)
		return
	}
	var in clientRequest
	if !decode(w, req, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), 110*time.Second)
	defer cancel()
	result, e := r.clientAction(ctx, db, project, req.Host, in)
	if e != nil {
		problem(w, 409, e.Error())
		return
	}
	send(w, 200, result)
}
