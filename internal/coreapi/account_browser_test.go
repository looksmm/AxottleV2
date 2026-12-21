package coreapi_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/authhttp"
	"github.com/looksmm/AxottleV2/internal/core"
	"github.com/looksmm/AxottleV2/internal/coreui"
)

// TestAccountBrowserDB drives the shipped sign-in and account forms against
// the real Core handlers. The temporary server is local and owns a new schema.
// Run with AXOTTLE_TEST_ACCOUNT_BROWSER=1 make integration after make browser.
func TestAccountBrowserDB(t *testing.T) {
	if os.Getenv("AXOTTLE_TEST_ACCOUNT_BROWSER") != "1" {
		t.Skip("requires built Web and Playwright")
	}
	mux := http.NewServeMux()
	srv := httptest.NewUnstartedServer(mux)
	defer srv.Close()
	app, cfg, db, token := panelDBAt(t, true, "https://"+srv.Listener.Addr().String())
	h, err := core.New(core.Config{Version: "test", DatabaseURL: cfg.DatabaseURL, Application: app, Secrets: app.SecretStore(), SecurityDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	r := httptest.NewRequest("POST", "/api/v1/setup/admin", strings.NewReader(`{"username":"owner","password":"workspace-test-pass"}`))
	r.Header.Set("X-Axottle-Setup-Token", token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 201 {
		t.Fatal("setup", w.Code)
	}
	if _, err := db.Exec("INSERT INTO projects(id,name) VALUES ('p','Sandbox')"); err != nil {
		t.Fatal(err)
	}
	mux.Handle("/api/", h)
	ui := coreui.Handler()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { authhttp.SecurityHeaders(w, true); ui.ServeHTTP(w, r) })
	srv.StartTLS()
	cmd := exec.CommandContext(t.Context(), "node", "../../scripts/browser/account-db.cjs", srv.URL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser failed %v\n%s", err, out)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM admins WHERE username='qa_editor'").Scan(&count); err != nil || count != 0 {
		t.Fatal("temporary account still present", err)
	}
}
