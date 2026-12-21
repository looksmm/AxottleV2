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
	mux.Handle("/api/", h)
	mux.Handle("/axottle-assets/", h)
	mux.Handle("/status/", h)
	ui := coreui.Handler()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { authhttp.SecurityHeaders(w, true); ui.ServeHTTP(w, r) })
	srv.StartTLS()
	cmd := exec.CommandContext(t.Context(), "node", "../../scripts/browser/account-db.cjs", srv.URL)
	// Supply the temporary bootstrap key only on the private input pipe.
	cmd.Stdin = strings.NewReader(token)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser failed %v\n%s", err, strings.ReplaceAll(string(out), token, "[bootstrap]"))
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM projects WHERE name='Северная Европа' AND description='Связь с Хельсинки'`).Scan(&count); err != nil || count != 1 {
		t.Fatal("project edits not preserved", count, err)
	}
	var actions string
	if err := db.QueryRow(`SELECT string_agg(a.action, ',' ORDER BY a.id)
		FROM audit_log a JOIN projects p ON p.id=a.resource_id
		WHERE p.name='Северная Европа' AND a.resource_type='project'
		AND a.metadata_json->>'project_id'=p.id AND a.status='ok'
		AND a.action IN ('project.created','project.updated')`).Scan(&actions); err != nil || actions != "project.created,project.updated,project.updated" {
		t.Fatal("unexpected project audit trail", actions, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM admins WHERE username='qa_editor'").Scan(&count); err != nil || count != 0 {
		t.Fatal("temporary account still present", err)
	}
}
