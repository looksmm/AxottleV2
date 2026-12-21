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
	// Only this loopback test server supplies the incoming order and request.
	// Creation of the draft, all reads and settlement use the actual API.
	mux.HandleFunc("POST /fixture/franchise-request", func(w http.ResponseWriter, r *http.Request) {
		err := db.QueryRowContext(r.Context(), `WITH service AS (
   SELECT id FROM franchise_services WHERE draft->>'Name'='Тест выплат'
  ), customer AS (
   INSERT INTO franchise_clients(service,chat) SELECT id,456 FROM service RETURNING service,chat
  ), sale AS (
   INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid,delivered)
   SELECT 'test-sale',service,chat,'{"Name":"Месяц"}',90000,'RUB','delivered',now()-interval '8 days',now() FROM customer
   RETURNING service,id
  ), split AS (
   INSERT INTO franchise_splits(order_id,service,beneficiary,basis_points,gross,discount,share,delay_days,partner_funded)
   SELECT id,service,123456789,5000,100000,10000,40000,7,true FROM sale RETURNING service,beneficiary,share
  ) INSERT INTO franchise_payouts(id,service,beneficiary,currency,amount,reference,actor,state,contact)
    SELECT 'test-transfer',service,beneficiary,'RUB',share,'tg-test','partner','reserved','@partner_test' FROM split RETURNING id`).Scan(new(string))
		if err != nil {
			t.Errorf("preparing payout fixture: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusCreated)
	})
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
	if err := db.QueryRow(`SELECT count(*) FROM audit_log
		WHERE action='settings.updated' AND resource_id='general' AND actor_id='owner' AND status='ok'`).Scan(&count); err != nil || count != 2 {
		t.Fatal("expected exactly two committed settings changes across both windows", count, err)
	}
	var panelName string
	if err := db.QueryRow(`SELECT value_json #>> '{}' FROM system_settings WHERE key='panel.name'`).Scan(&panelName); err != nil || panelName != "Имя из первого окна" {
		t.Fatal("conflicting preference overwrote the committed value", panelName, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM audit_log a JOIN projects p ON p.id=a.resource_id
		WHERE p.name='Северная Европа' AND a.resource_type='project'
		AND a.metadata_json->>'project_id'=p.id AND a.status='ok'
		AND a.action='security.schedule.updated'`).Scan(&count); err != nil || count != 2 {
		t.Fatal("expected schedule activation and pause in project audit", count, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM projects WHERE name='Северная Европа' AND description='Связь с Хельсинки'`).Scan(&count); err != nil || count != 1 {
		t.Fatal("project edits not preserved", count, err)
	}
	var paid int
	if err := db.QueryRow(`SELECT count(*) FROM franchise_payouts p JOIN franchise_services s ON s.id=p.service
  WHERE p.id='test-transfer' AND p.state='paid' AND p.resolved_at IS NOT NULL AND p.amount=40000 AND s.published IS NULL`).Scan(&paid); err != nil || paid != 1 {
		t.Fatal("manual transfer not recorded against unpublished draft", paid, err)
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
