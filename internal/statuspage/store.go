package statuspage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// This table is deliberately separate from the remote Engine's SSH deployments.
// Published settings are a snapshot. Saving a draft must never change a live page.
const schema = `CREATE TABLE IF NOT EXISTS core_status_pages (
 project_id text PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
 slug text NOT NULL UNIQUE,
 version bigint NOT NULL DEFAULT 1,
 draft jsonb NOT NULL,
 published jsonb,
 archive jsonb NOT NULL DEFAULT '{}',
 edited_at timestamptz NOT NULL DEFAULT now(),
 edited_by text NOT NULL DEFAULT '',
 published_at timestamptz,
 public_origin text NOT NULL DEFAULT '',
 subscription_probe text NOT NULL DEFAULT ''
)`

type Settings struct {
	Brand        string   `json:"brand"`
	Description  string   `json:"description"`
	Countries    []string `json:"countries"`
	Subscription bool     `json:"subscription"`
	Period       int      `json:"period"`
	Alerts       bool     `json:"alerts"`
	Incident     string   `json:"incident"`
	Maintenance  string   `json:"maintenance"`
}
type record struct {
	Project     string     `json:"project_id"`
	Slug        string     `json:"slug"`
	Version     int64      `json:"version"`
	Draft       Settings   `json:"draft"`
	Published   *Settings  `json:"published"`
	PublishedAt *time.Time `json:"published_at"`
	Origin      string     `json:"origin"`
	Endpoint    string     `json:"-"`
	Archive     history    `json:"-"`
}
type Store struct {
	db    *sql.DB
	mu    sync.Mutex
	ready bool
	wake  chan struct{}
}

func New(db *sql.DB) *Store { return &Store{db: db, wake: make(chan struct{}, 1)} }
func (s *Store) ensure(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ready {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return err
	}
	s.ready = true
	return nil
}

const columns = `project_id,slug,version,draft,published,published_at,public_origin,subscription_probe,archive`

func scan(row interface{ Scan(...any) error }) (record, error) {
	var p record
	var draft, live, h []byte
	if err := row.Scan(&p.Project, &p.Slug, &p.Version, &draft, &live, &p.PublishedAt, &p.Origin, &p.Endpoint, &h); err != nil {
		return record{}, err
	}
	if err := json.Unmarshal(draft, &p.Draft); err != nil {
		return record{}, err
	}
	if len(live) > 0 {
		if err := json.Unmarshal(live, &p.Published); err != nil {
			return record{}, err
		}
	}
	err := json.Unmarshal(h, &p.Archive)
	return p, err
}

func (s *Store) get(ctx context.Context, project string) (record, error) {
	if err := s.ensure(ctx); err != nil {
		return record{}, err
	}
	p, err := scan(s.db.QueryRowContext(ctx, "SELECT "+columns+" FROM core_status_pages WHERE project_id=$1", project))
	if !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	var name string
	if err = s.db.QueryRowContext(ctx, "SELECT name FROM projects WHERE id=$1", project).Scan(&name); err != nil {
		return record{}, err
	}
	return record{Project: project, Draft: Settings{Brand: string([]rune(name)[:min(40, utf8.RuneCountInString(name))]), Countries: []string{}, Period: 30, Alerts: true}}, nil
}

type access struct {
	Edit        bool `json:"edit"`
	Publish     bool `json:"publish"`
	Incidents   bool `json:"incidents"`
	Maintenance bool `json:"maintenance"`
	Deploy      bool `json:"deploy"`
}
type options struct {
	Countries    []string `json:"countries"`
	Subscription bool     `json:"subscription"`
	Detailed     bool     `json:"detailed"`
}
type response struct {
	record
	Access  access  `json:"access"`
	Options options `json:"options"`
}

var countryCode = regexp.MustCompile("^[A-Z]{2}$")

func validText(v string, n int) bool {
	return utf8.RuneCountInString(v) <= n && !strings.ContainsFunc(v, func(r rune) bool { return unicode.IsControl(r) && r != '\n' })
}
func (v Settings) validate(o options, previous Settings) string {
	if v.Brand == "" || !validText(v.Brand, 40) || strings.Contains(v.Brand, "\n") {
		return "Укажите название до 40 символов."
	}
	if !validText(v.Description, 180) || !validText(v.Incident, 480) || !validText(v.Maintenance, 480) {
		return "Исправьте длину текста или недопустимые символы."
	}
	if v.Period != 7 && v.Period != 30 && v.Period != 90 {
		return "Выберите период в 7, 30 или 90 дней."
	}
	if len(v.Countries) > 64 {
		return "Выберите до 64 локаций."
	}
	if len(v.Countries) == 0 && !v.Subscription && (len(o.Countries) > 0 || o.Subscription) {
		return "Выберите хотя бы один источник данных."
	}
	for i, k := range v.Countries {
		if !countryCode.MatchString(k) || slices.Contains(v.Countries[:i], k) || (!slices.Contains(o.Countries, k) && !slices.Contains(previous.Countries, k)) {
			return "Выберите доступные локации проекта без повторов."
		}
	}
	if v.Subscription && !o.Subscription {
		return "Проверка домена подписок не подключена."
	}
	return ""
}

func (v Settings) keys() []string {
	a := slices.Clone(v.Countries)
	if v.Subscription {
		a = append(a, "subscription")
	}
	return a
}
func (s *Store) options(ctx context.Context, p record) (options, error) {
	opts := options{Subscription: p.Endpoint != "", Countries: []string{}}
	var installed bool
	if err := s.db.QueryRowContext(ctx, `SELECT to_regclass('nodes') IS NOT NULL AND to_regclass('agents') IS NOT NULL`).Scan(&installed); err != nil || !installed {
		return opts, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT upper(country_code) FROM nodes WHERE project_id=$1 AND status='active' AND management_mode='axottle_managed' AND country_code ~ '^[A-Za-z]{2}$' ORDER BY 1`, p.Project)
	if err != nil {
		return opts, err
	}
	defer rows.Close()
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return opts, err
		}
		opts.Countries = append(opts.Countries, c)
	}
	if err := rows.Err(); err != nil {
		return opts, err
	}
	opts.Detailed, err = s.detailed(ctx, p.Project)
	return opts, err
}

type change struct {
	Version int64     `json:"version"`
	Draft   *Settings `json:"draft"`
	Text    *string   `json:"text"`
	Origin  *string   `json:"origin"`
}

func send(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
func problem(w http.ResponseWriter, code int, err string) {
	send(w, code, map[string]string{"error": err})
}
func unavailable(w http.ResponseWriter) {
	problem(w, 503, "Не удалось получить данные Statuspage. Повторите запрос.")
}
func conflict(w http.ResponseWriter) {
	problem(w, 409, "Настройки уже изменились. Обновите страницу перед повторным сохранением.")
}

var hostname = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

func validOrigin(raw string) bool {
	if raw == "" {
		return true
	}
	u, e := url.Parse(raw)
	return e == nil && len(u.Hostname()) <= 253 && hostname.MatchString(u.Hostname()) && raw == "https://"+u.Hostname()
}

func (s *Store) Manage(w http.ResponseWriter, r *http.Request, project, actor, action string, can func(string) bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	rights := access{can("statuspage.edit"), can("statuspage.publish"), can("statuspage.incidents"), can("statuspage.maintenance"), can("statuspage.deploy")}
	allowed, ok := map[string]bool{"page": true, "draft": rights.Edit, "publish": rights.Publish, "unpublish": rights.Publish, "incident": rights.Incidents, "maintenance": rights.Maintenance, "origin": rights.Deploy}[action]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !can("statuspage.view") || !allowed {
		problem(w, 403, "Недостаточно прав на эту операцию.")
		return
	}
	want := "POST"
	if action == "page" {
		want = "GET"
	} else if action == "draft" {
		want = "PUT"
	}
	if r.Method != want {
		w.Header().Set("Allow", want)
		problem(w, 405, "Неверный метод запроса.")
		return
	}
	p, err := s.get(r.Context(), project)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		unavailable(w)
		return
	}
	o, err := s.options(r.Context(), p)
	if err != nil {
		unavailable(w)
		return
	}
	if action == "page" {
		send(w, 200, response{p, rights, o})
		return
	}
	var input change
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF {
		problem(w, 400, "Некорректный запрос.")
		return
	}
	if input.Version != p.Version {
		conflict(w)
		return
	}
	if p.Version == 0 && action != "draft" {
		problem(w, 409, "Сначала сохраните черновик.")
		return
	}
	var live any
	when := p.PublishedAt
	switch action {
	case "draft":
		if input.Draft == nil {
			problem(w, 400, "Не переданы настройки.")
			return
		}
		d := *input.Draft
		if d.Countries == nil {
			d.Countries = []string{}
		}
		d.Brand = strings.TrimSpace(d.Brand)
		d.Description = strings.TrimSpace(d.Description)
		// Only the two notice actions can change these fields.
		if d.Incident != p.Draft.Incident || d.Maintenance != p.Draft.Maintenance {
			problem(w, 403, "Измените сообщение в соответствующем разделе.")
			return
		}
		if msg := d.validate(o, p.Draft); msg != "" {
			problem(w, 400, msg)
			return
		}
		p.Draft = d
	case "incident", "maintenance":
		if input.Text == nil || !validText(*input.Text, 480) {
			problem(w, 400, "Текст сообщения должен содержать до 480 символов.")
			return
		}
		if action == "incident" {
			p.Draft.Incident = strings.TrimSpace(*input.Text)
		} else {
			p.Draft.Maintenance = strings.TrimSpace(*input.Text)
		}
	case "origin":
		if input.Origin == nil || !validOrigin(*input.Origin) {
			problem(w, 400, "Укажите HTTPS-адрес без пути и параметров.")
			return
		}
		p.Origin = *input.Origin
	case "publish":
		if len(p.Draft.keys()) == 0 && p.Draft.Description == "" && p.Draft.Incident == "" && p.Draft.Maintenance == "" {
			problem(w, 400, "Добавьте локации или сообщение для посетителей.")
			return
		}
		if msg := p.Draft.validate(o, p.Draft); msg != "" {
			problem(w, 400, msg)
			return
		}
		p.Published = &p.Draft
		now := time.Now().UTC()
		when = &now
	case "unpublish":
		p.Published = nil
		when = nil
	}
	if p.Published != nil {
		b, _ := json.Marshal(p.Published)
		live = string(b)
	}
	raw, _ := json.Marshal(p.Draft)
	var res sql.Result
	if p.Version == 0 {
		var id [12]byte
		if _, err = rand.Read(id[:]); err != nil {
			unavailable(w)
			return
		}
		p.Slug = hex.EncodeToString(id[:])
		res, err = s.db.ExecContext(r.Context(), `INSERT INTO core_status_pages(project_id,slug,draft,edited_by) VALUES($1,$2,$3,$4) ON CONFLICT(project_id) DO NOTHING`, project, p.Slug, string(raw), actor)
	} else {
		res, err = s.db.ExecContext(r.Context(), `UPDATE core_status_pages SET draft=$3,published=$4,published_at=$5,public_origin=$6,version=version+1,edited_at=now(),edited_by=$7 WHERE project_id=$1 AND version=$2`, project, p.Version, string(raw), live, when, p.Origin, actor)
	}
	if err != nil {
		unavailable(w)
		return
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		conflict(w)
		return
	}
	p.Version++
	p.PublishedAt = when
	select {
	case s.wake <- struct{}{}:
	default:
	}
	send(w, 200, response{p, rights, o})
}
