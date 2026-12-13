// Package subpage owns the Horizon presentation, not subscription credentials.
package subpage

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
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const schema = `CREATE TABLE IF NOT EXISTS core_subscription_themes (
 project_id text PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
 slug text NOT NULL UNIQUE,
 version bigint NOT NULL DEFAULT 1,
 draft jsonb NOT NULL,
 published jsonb,
 published_at timestamptz,
 edited_by text NOT NULL,
 edited_at timestamptz NOT NULL DEFAULT now()
)`

type Settings struct {
	Brand     string `json:"brand"`
	Preferred string `json:"preferred"`
	Traffic   bool   `json:"traffic"`
	Devices   bool   `json:"devices"`
	QR        bool   `json:"qr"`
	StatusURL string `json:"status_url"`
	HelpURL   string `json:"help_url"`
	RenewURL  string `json:"renew_url"`
}

func (s *Settings) valid() bool {
	s.Brand = strings.TrimSpace(s.Brand)
	if s.Brand == "" || utf8.RuneCountInString(s.Brand) > 40 || strings.IndexFunc(s.Brand, unicode.IsControl) >= 0 {
		return false
	}
	switch s.Preferred {
	case "Happ", "INCY", "":
	default:
		return false
	}
	for _, f := range []*string{&s.StatusURL, &s.HelpURL, &s.RenewURL} {
		*f = strings.TrimSpace(*f)
		if *f == "" {
			continue
		}
		u, e := url.Parse(*f)
		if e != nil || len(*f) > 512 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(*f, "\\ \t\r\n") {
			return false
		}
	}
	return true
}

type record struct {
	Project     string     `json:"project_id"`
	Slug        string     `json:"slug"`
	Version     int64      `json:"version"`
	Draft       Settings   `json:"draft"`
	Published   *Settings  `json:"published"`
	PublishedAt *time.Time `json:"published_at"`
	Deploy      bool       `json:"deploy"`
}
type Store struct {
	db    *sql.DB
	mu    sync.Mutex
	ready bool
}

func New(db *sql.DB) *Store { return &Store{db: db} }
func (s *Store) ensure(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready {
		if _, err := s.db.ExecContext(ctx, schema); err != nil {
			return err
		}
		s.ready = true
	}
	return nil
}
func (s *Store) load(ctx context.Context, id string) (record, error) {
	p := record{Project: id}
	if err := s.ensure(ctx); err != nil {
		return p, err
	}
	var raw, live []byte
	err := s.db.QueryRowContext(ctx, `SELECT slug,version,draft,published,published_at FROM core_subscription_themes WHERE project_id=$1`, id).Scan(&p.Slug, &p.Version, &raw, &live, &p.PublishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		p.Draft = Settings{Traffic: true, Devices: true, QR: true, Preferred: "Happ"}
		err = s.db.QueryRowContext(ctx, `SELECT left(name,40) FROM projects WHERE id=$1`, id).Scan(&p.Draft.Brand)
		return p, err
	}
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal(raw, &p.Draft); err == nil && live != nil {
		err = json.Unmarshal(live, &p.Published)
	}
	return p, err
}

type change struct {
	Version *int64    `json:"version"`
	Draft   *Settings `json:"draft"`
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
func problem(w http.ResponseWriter, code int, msg string) {
	reply(w, code, map[string]string{"error": msg})
}
func (s *Store) Manage(w http.ResponseWriter, r *http.Request, id, actor, action string, can func(string) bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	method := map[string]string{"page": "GET", "draft": "PUT", "publish": "POST", "unpublish": "POST"}[action]
	if method == "" {
		http.NotFound(w, r)
		return
	}
	deploy := can("subscription_page.deploy")
	if !can("subscription_page.view") || action != "page" && !deploy {
		problem(w, 403, "Недостаточно прав для этой операции.")
		return
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		problem(w, 405, "Неверный метод запроса.")
		return
	}
	var input change
	if action != "page" {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		d.DisallowUnknownFields()
		if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF || input.Version == nil || (input.Draft != nil) != (action == "draft") {
			problem(w, 400, "Проверьте версию и настройки.")
			return
		}
		if input.Draft != nil && !input.Draft.valid() {
			problem(w, 400, "Нужно название до 40 символов, допустимое приложение и корректные HTTPS-ссылки.")
			return
		}
	}
	ctx := r.Context()
	p, err := s.load(ctx, id)
	if err != nil {
		problem(w, 503, "Не удалось загрузить настройки страницы.")
		return
	}
	p.Deploy = deploy
	if action == "page" {
		reply(w, 200, p)
		return
	}
	conflict := func() {
		problem(w, 409, "Версия изменилась или нет сохранённого черновика. Обновите страницу.")
	}
	if *input.Version != p.Version || action != "draft" && p.Version == 0 {
		conflict()
		return
	}
	var result sql.Result
	switch action {
	case "draft":
		p.Draft = *input.Draft
		raw, _ := json.Marshal(p.Draft)
		if p.Version == 0 {
			var nonce [16]byte
			if _, err = rand.Read(nonce[:]); err != nil {
				problem(w, 503, "Не удалось создать страницу.")
				return
			}
			p.Slug = hex.EncodeToString(nonce[:])
			result, err = s.db.ExecContext(ctx, `INSERT INTO core_subscription_themes(project_id,slug,draft,edited_by) VALUES($1,$2,$3,$4) ON CONFLICT(project_id) DO NOTHING`, id, p.Slug, string(raw), actor)
		} else {
			result, err = s.db.ExecContext(ctx, `UPDATE core_subscription_themes SET draft=$3,version=version+1,edited_at=now(),edited_by=$4 WHERE project_id=$1 AND version=$2`, id, p.Version, string(raw), actor)
		}
	case "publish", "unpublish":
		if action == "publish" {
			now := time.Now().UTC()
			p.PublishedAt = &now
			p.Published = &p.Draft
		} else {
			p.PublishedAt = nil
			p.Published = nil
		}
		result, err = s.db.ExecContext(ctx, `UPDATE core_subscription_themes SET published=CASE WHEN $3 THEN draft ELSE NULL END,published_at=$4,version=version+1,edited_at=now(),edited_by=$5 WHERE project_id=$1 AND version=$2`, id, p.Version, action == "publish", p.PublishedAt, actor)
	}
	if err != nil {
		problem(w, 503, "Не удалось сохранить изменения.")
		return
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		conflict()
		return
	}
	p.Version++
	reply(w, 200, p)
}

var slugPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Public is deliberately read-only. No user ID, token, project metadata or drafts.
func (s *Store) Public(w http.ResponseWriter, r *http.Request, slug string) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(405)
		return
	}
	if !slugPattern.MatchString(slug) {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	var data []byte
	var out Settings
	if s.ensure(ctx) != nil || s.db.QueryRowContext(ctx, `SELECT published FROM core_subscription_themes WHERE slug=$1 AND published IS NOT NULL`, slug).Scan(&data) != nil || json.Unmarshal(data, &out) != nil || !out.valid() {
		http.NotFound(w, r)
		return
	}
	reply(w, 200, out)
}
