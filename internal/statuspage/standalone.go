// Package statuspage serves the Horizon site and its project editor.
package statuspage

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

//go:embed web/*
var assets embed.FS

type api struct{ latest atomic.Pointer[[]byte] }

func (a *api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body []byte
	switch r.URL.Path {
	case "/api/status":
		ptr := a.latest.Load()
		if ptr == nil {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		body = *ptr
		h.Set("Content-Type", "application/json; charset=utf-8")
	case "/style.css":
		h.Set("Content-Type", "text/css; charset=utf-8")
		h.Set("Cache-Control", "no-cache")
		body = statusStyles
	case "/site.js":
		h.Set("Content-Type", "text/javascript; charset=utf-8")
		h.Set("Cache-Control", "no-cache")
		body = statusScript
	case "/", "/horizon.js", "/mark.svg", "/fonts.txt", "/manrope-ru.woff2", "/manrope-latin.woff2", "/onest-ru.woff2", "/onest-latin.woff2":
		file := r.URL.Path
		if file == "/" {
			file = "/index.html"
		} else {
			h.Set("Cache-Control", "no-cache")
		}
		var err error
		body, err = assets.ReadFile("web" + file)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		switch {
		case strings.HasSuffix(file, ".woff2"):
			h.Set("Content-Type", "font/woff2")
			h.Set("Cache-Control", "public, max-age=86400")
		case strings.HasSuffix(file, ".js"):
			h.Set("Content-Type", "text/javascript; charset=utf-8")
		case strings.HasSuffix(file, ".svg"):
			h.Set("Content-Type", "image/svg+xml")
		case strings.HasSuffix(file, ".html"):
			h.Set("Content-Type", "text/html; charset=utf-8")
		default:
			h.Set("Content-Type", "text/plain; charset=utf-8")
		}
	default:
		http.NotFound(w, r)
		return
	}
	h.Set("Content-Length", fmt.Sprint(len(body)))
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}

// A region goes red only when all its monitored nodes have a confirmed
// failure. Missing checks never count as a successful connection.
func aggregate(states []status) status {
	if len(states) == 0 {
		return unknown
	}
	ok, bad := 0, 0
	for _, s := range states {
		switch s {
		case up:
			ok++
		case down:
			bad++
		case partial:
			// A confirmed subset of routes has failed on this node.
			return partial
		}
	}
	switch {
	case ok == len(states):
		return up
	case bad == len(states):
		return down
	case bad > 0:
		return partial
	}
	return unknown
}

func collect(ctx context.Context, db *sql.DB, now time.Time) (sample, error) {
	return collectQuery(ctx, db, now, "SELECT country,checked_at,state FROM axottle_status.regions")
}
func collectQuery(ctx context.Context, db *sql.DB, now time.Time, query string, args ...any) (sample, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	grouped := map[string][]status{}
	for rows.Next() {
		var key string
		var t sql.NullTime
		var s status
		if err = rows.Scan(&key, &t, &s); err != nil {
			return nil, err
		}
		if !t.Valid || now.Sub(t.Time) > freshFor || t.Time.After(now.Add(time.Minute)) {
			s = unknown
		}
		grouped[key] = append(grouped[key], s)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	result := sample{}
	for key, v := range grouped {
		result[key] = aggregate(v)
	}
	return result, nil
}

var probeClient = &http.Client{Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func probe(ctx context.Context, endpoint string) status {
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return unknown
	}
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("User-Agent", "Axottle-Status/1.0")
	resp, err := probeClient.Do(req)
	if err != nil {
		return down
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	if resp.StatusCode == 204 {
		return up
	}
	return down
}

type monitor struct {
	api            *api
	db             *sql.DB
	keys           []string
	endpoint, path string
	archive        history
	failed         int
}

func (m *monitor) tick(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 14*time.Second)
	defer cancel()
	now := time.Now().UTC()
	dbctx, done := context.WithTimeout(ctx, 4*time.Second)
	states, err := collect(dbctx, m.db, now)
	done()
	if err != nil {
		log.Print("No fresh agent snapshot available")
		states = sample{}
	}
	if m.endpoint != "" {
		s := probe(ctx, m.endpoint)
		// A single transient request failure is inconclusive.
		if s == down {
			m.failed++
			if m.failed < 2 {
				s = unknown
			}
		} else {
			m.failed = 0
		}
		states["subscription"] = s
	}
	if parent.Err() != nil {
		return
	}
	m.archive.record(now, m.keys, states)
	b, err := json.Marshal(m.archive)
	if err != nil {
		log.Print("Snapshot encoding failed")
		return
	}
	if err = saveHistory(m.path, b); err != nil {
		log.Print("Cannot persist public statistics")
	}
	m.api.latest.Store(&b)
}

func RunStandalone() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	addr := os.Getenv("STATUS_LISTEN")
	if addr == "" {
		addr = "127.0.0.1:18084"
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("STATUS_LISTEN must use a loopback IP")
	}
	keys := strings.Split(os.Getenv("STATUS_COUNTRIES"), ",")
	countryCode := regexp.MustCompile("^[A-Z]{2}$")
	for i, v := range keys {
		if !countryCode.MatchString(v) || slices.Contains(keys[:i], v) {
			log.Fatal("invalid STATUS_COUNTRIES")
		}
	}
	endpoint := os.Getenv("STATUS_SUBSCRIPTION_PROBE")
	if endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || u.Hostname() == "" || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			log.Fatal("invalid subscription probe")
		}
		keys = append(keys, "subscription")
	}
	dsn := os.Getenv("STATUS_DB_URL")
	if dsn == "" {
		log.Fatal("missing STATUS_DB_URL")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		log.Fatal("database configuration unavailable")
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetConnMaxLifetime(30 * time.Minute)
	historyFile := "history.json"
	h, err := loadHistory(historyFile)
	if err != nil {
		log.Fatal("cannot read status history")
	}
	// Ensure stale or no-longer-published components never leak after a restart.
	h.Items = slices.DeleteFunc(h.Items, func(c component) bool { return !slices.Contains(keys, c.Key) })
	h.Events = slices.DeleteFunc(h.Events, func(e incident) bool { return !slices.Contains(keys, e.Key) })
	if h.Updated.After(time.Now().Add(time.Minute)) {
		log.Fatal("check UTC clock before starting")
	}
	a := new(api)
	m := monitor{api: a, db: db, keys: keys, endpoint: endpoint, path: historyFile, archive: h}
	go func() {
		for ctx.Err() == nil {
			m.tick(ctx)
			wait := time.Until(time.Now().Truncate(time.Minute).Add(time.Minute + 3*time.Second))
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}()
	srv := &http.Server{Addr: addr, Handler: a, ReadHeaderTimeout: 4 * time.Second, WriteTimeout: 12 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 32768}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
	}()
	if err = srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal("cannot listen on loopback")
	}
}
