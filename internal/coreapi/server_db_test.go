package coreapi_test

import (
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2-engine/runtime/coreapi"
	"github.com/looksmm/AxottleV2/internal/core"
)

func panelDB(t *testing.T, workspace bool) (*coreapi.Server, coreapi.Config, *sql.DB, string) {
	t.Helper()
	return panelDBAt(t, workspace, "")
}

func panelDBAt(t *testing.T, workspace bool, origin string) (*coreapi.Server, coreapi.Config, *sql.DB, string) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin := stdlib.OpenDB(*config)
	schema := fmt.Sprintf("core_only_%d", time.Now().UnixNano())
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	// Exclude public from search_path: private tables in the harness's database
	// must never satisfy a missing core dependency accidentally.
	config.RuntimeParams["search_path"] = schema
	registered := stdlib.RegisterConnConfig(config)
	cfg := coreapi.Config{NativeWorkspace: workspace, DataDir: t.TempDir(), DatabaseURL: registered, SecretKey: strings.Repeat("a", 64), PublicURL: "http://core.example", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if workspace {
		cfg.PublicURL = "https://admin.example"
	}
	if origin != "" {
		cfg.PublicURL = origin
	}
	s, err := coreapi.Open(t.Context(), cfg)
	if err != nil {
		_, _ = admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		admin.Close()
		stdlib.UnregisterConnConfig(registered)
		t.Fatal(err)
	}
	rawToken, err := os.ReadFile(cfg.DataDir + "/bootstrap.token")
	if err != nil {
		t.Fatal(err)
	}
	db := stdlib.OpenDB(*config)
	t.Cleanup(func() {
		db.Close()
		s.Close()
		_, err := admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		if err != nil {
			t.Error(err)
		}
		admin.Close()
		stdlib.UnregisterConnConfig(registered)
	})
	return s, cfg, db, strings.TrimSpace(string(rawToken))
}

func call(s http.Handler, method, path, body, token, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://core.example"+path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestConcurrentStandaloneBootstrapDB(t *testing.T) {
	s, cfg, db, token := panelDB(t, false)
	public := func(app *coreapi.Server) *core.Server {
		h, err := core.New(core.Config{Version: "test", DatabaseURL: cfg.DatabaseURL, Application: app})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(h.Close)
		return h
	}
	h := public(s)
	create := func(h http.Handler, username, token string) int {
		r := httptest.NewRequest("POST", "/api/v1/setup/admin", strings.NewReader(fmt.Sprintf(`{"username":%q,"password":"parallel-password"}`, username)))
		r.Header.Set("X-Axottle-Setup-Token", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}

	if got := create(h, "first", ""); got != 403 {
		t.Fatalf("unconfirmed setup: HTTP %d", got)
	}
	results := make(chan int, 2)
	for _, name := range []string{"first", "second"} {
		go func() { results <- create(h, name, token) }()
	}
	winners := 0
	for range 2 {
		switch code := <-results; code {
		case 201:
			winners++
		case 403, 409:
		default:
			t.Fatalf("unexpected setup response: HTTP %d", code)
		}
	}
	var owners int
	if err := db.QueryRow("SELECT count(*) FROM admins WHERE is_bootstrap_superuser").Scan(&owners); err != nil || owners != 1 || winners != 1 {
		t.Fatalf("owners=%d successful requests=%d error=%v", owners, winners, err)
	}
	restarted, err := coreapi.Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if got := create(public(restarted), "late", token); got != 403 {
		t.Fatalf("setup after restart: HTTP %d", got)
	}
}
