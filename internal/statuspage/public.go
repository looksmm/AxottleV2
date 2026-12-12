package statuspage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// An installation may have a separate, single-project Watch collector.
// Never use that view to populate a different project's public data.
func (s *Store) detailed(ctx context.Context, project string) (bool, error) {
	var installed, scoped bool
	if err := s.db.QueryRowContext(ctx, `SELECT to_regclass('axottle_watch.scope') IS NOT NULL AND to_regclass('axottle_status.regions') IS NOT NULL`).Scan(&installed); err != nil || !installed {
		return false, err
	}
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM axottle_watch.scope WHERE project_id=$1 AND singleton)`, project).Scan(&scoped)
	return scoped, err
}

const agentSummary = `SELECT upper(n.country_code),a.last_heartbeat_at,
 CASE WHEN a.status='online' AND a.last_heartbeat_at >= now()-interval '2 minutes' THEN 'up' ELSE 'unknown' END
 FROM nodes n LEFT JOIN LATERAL (
 SELECT last_heartbeat_at,status FROM agents WHERE node_id=n.id ORDER BY last_heartbeat_at DESC NULLS LAST LIMIT 1
 ) a ON true WHERE n.project_id=$1 AND n.status='active' AND n.management_mode='axottle_managed' AND n.country_code ~ '^[A-Za-z]{2}$'`

const watchSummary = `SELECT country,checked_at,state FROM axottle_status.regions WHERE EXISTS (
 SELECT 1 FROM axottle_watch.scope WHERE project_id=$1 AND singleton)`

func (s *Store) update(ctx context.Context, p record, now time.Time) error {
	keys := p.Draft.keys()
	if p.Published != nil {
		for _, k := range p.Published.keys() {
			if !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
	}
	if len(keys) == 0 {
		return nil
	}
	detailed, err := s.detailed(ctx, p.Project)
	if err != nil {
		return err
	}
	query := agentSummary
	if detailed {
		query = watchSummary
	}
	samples, err := collectQuery(ctx, s.db, now, query, p.Project)
	if err != nil {
		return err
	}
	h := p.Archive
	if slices.Contains(keys, "subscription") && p.Endpoint != "" {
		// An administrator-provisioned endpoint is independent of the display URL.
		u, err := url.Parse(p.Endpoint)
		if err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" {
			result := probe(ctx, p.Endpoint)
			if result == down {
				if !h.ProbeFailed {
					samples["subscription"] = unknown
				} else {
					samples["subscription"] = down
				}
			} else {
				samples["subscription"] = result
			}
			h.ProbeFailed = result == down
		}
	} else {
		h.ProbeFailed = false
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	h.Detailed = detailed
	if h.Updated.Equal(now.UTC().Truncate(time.Minute)) {
		// Keep at most one observation per minute, including on an edit.
		return nil
	}
	h.record(now, keys, samples)
	b, err := json.Marshal(h)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE core_status_pages SET archive=$3 WHERE project_id=$1 AND version=$2`, p.Project, p.Version, string(b))
	return err
}
func (s *Store) sweep(ctx context.Context) error {
	if err := s.ensure(ctx); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+columns+" FROM core_status_pages ORDER BY archive->>'updated' NULLS FIRST, project_id")
	if err != nil {
		return err
	}
	defer rows.Close()
	var pages []record
	for rows.Next() {
		p, err := scan(rows)
		if err != nil {
			return err
		}
		pages = append(pages, p)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, p := range pages {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		now := time.Now().UTC()
		if !now.Truncate(time.Minute).After(p.Archive.Updated) {
			continue
		}
		child, cancel := context.WithTimeout(ctx, 10*time.Second)
		if err := s.update(child, p, now); err != nil {
			log.Print("statuspage: project snapshot unavailable")
		}
		cancel()
	}
	return nil
}
func (s *Store) Start(ctx context.Context) {
	go func() {
		for ctx.Err() == nil {
			c, cancel := context.WithTimeout(ctx, 50*time.Second)
			if err := s.sweep(c); err != nil && ctx.Err() == nil {
				log.Print("statuspage: collection unavailable")
			}
			cancel()
			wait := time.Until(time.Now().Truncate(time.Minute).Add(time.Minute + 3*time.Second))
			select {
			case <-ctx.Done():
				return
			case <-s.wake:
			case <-time.After(wait):
			}
		}
	}()
}

type feed struct {
	Settings Settings    `json:"settings"`
	Updated  time.Time   `json:"updated"`
	Since    time.Time   `json:"since"`
	Items    []component `json:"items"`
	Events   []incident  `json:"events"`
	Detailed bool        `json:"detailed"`
}

func projectFeed(p record, preview bool) feed {
	v := p.Draft
	if !preview {
		v = *p.Published
	}
	h := p.Archive
	out := feed{Settings: v, Updated: h.Updated, Since: h.Since, Items: []component{}, Events: []incident{}, Detailed: h.Detailed}
	keys := v.keys()
	for _, k := range keys {
		c := component{Key: k, State: unknown, Days: []day{}}
		for _, old := range h.Items {
			if old.Key == k {
				c = old
				break
			}
		}
		out.Items = append(out.Items, c)
	}
	for _, e := range h.Events {
		if slices.Contains(keys, e.Key) {
			out.Events = append(out.Events, e)
		}
	}
	return out
}

var slugPattern = regexp.MustCompile("^[a-z0-9][a-z0-9-]{2,62}$")

func (s *Store) Public(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	slug, path, found := strings.Cut(strings.TrimPrefix(r.URL.Path, "/status/"), "/")
	if !slugPattern.MatchString(slug) {
		http.NotFound(w, r)
		return
	}
	if !found {
		http.Redirect(w, r, "/status/"+slug+"/", http.StatusTemporaryRedirect)
		return
	}
	s.serve(w, r, slug, path, false)
}
func (s *Store) Preview(w http.ResponseWriter, r *http.Request, project, path string) {
	s.serve(w, r, project, path, true)
}
func (s *Store) serve(w http.ResponseWriter, r *http.Request, id, path string, preview bool) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "GET" && r.Method != "HEAD" {
		w.WriteHeader(405)
		return
	}
	if path != "" && path != "api/status" {
		req := r.Clone(r.Context())
		req.URL.Path = "/" + path
		new(api).ServeHTTP(w, req)
		return
	}
	if err := s.ensure(r.Context()); err != nil {
		unavailable(w)
		return
	}
	query := "SELECT " + columns + " FROM core_status_pages WHERE slug=$1 AND published IS NOT NULL"
	if preview {
		query = "SELECT " + columns + " FROM core_status_pages WHERE project_id=$1"
	}
	p, err := scan(s.db.QueryRowContext(r.Context(), query, id))
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		unavailable(w)
		return
	}
	a := new(api)
	if path == "api/status" {
		raw, err := json.Marshal(projectFeed(p, preview))
		if err != nil {
			unavailable(w)
			return
		}
		a.latest.Store(&raw)
	}
	req := r.Clone(r.Context())
	req.URL.Path = "/" + path
	a.ServeHTTP(w, req)
}
