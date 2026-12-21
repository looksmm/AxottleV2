package coreapi_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/nativeengine"
	"gopkg.in/yaml.v3"
)

func workspaceFixture(t *testing.T) (*sql.DB, string, func(string, string, string, int) *httptest.ResponseRecorder) {
	t.Helper()
	app, cfg, db, token := panelDB(t, true)
	owner := `{"username":"owner","password":"workspace-test-pass"}`
	req := httptest.NewRequest("POST", "/api/v1/setup/admin", strings.NewReader(owner))
	req.Header.Set("X-Axottle-Setup-Token", token)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatal(rec.Code)
	}
	session := panelLogin(t, app, owner)
	_, err := db.Exec(`INSERT INTO projects(id,name) VALUES ('p','primary'),('q','other');
 INSERT INTO nodes(id,project_id,name,ip) VALUES ('n1','p','A','192.0.2.1'),('n2','p','B','192.0.2.2'),('n3','q','C','192.0.2.3')`)
	if err != nil {
		t.Fatal(err)
	}
	callAPI := func(method, path, data string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/workspace/"+path, strings.NewReader(data))
		r.Host = "attacker.invalid"
		r.Header.Set("Origin", cfg.PublicURL)
		r.Header.Set("X-Axottle-Project", "p")
		r.AddCookie(&http.Cookie{Name: "axo_session", Value: session})
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s got %d want %d", path, w.Code, status)
		}
		return w
	}
	return db, cfg.PublicURL, callAPI
}

func TestFleetEligibilityDB(t *testing.T) {
	db, _, callAPI := workspaceFixture(t)
	if _, err := db.Exec(`INSERT INTO nodes(id,project_id,name,ip,status,management_mode) VALUES
		('n4','p','Static','192.0.2.4','active','agentless'),
		('n5','p','Retired','192.0.2.5','removed','unmanaged')`); err != nil {
		t.Fatal(err)
	}
	var candidates struct{ Nodes []struct{ ID string } }
	if json.Unmarshal(callAPI("GET", "fleet", "", 200).Body.Bytes(), &candidates) != nil ||
		len(candidates.Nodes) != 2 || candidates.Nodes[0].ID != "n1" || candidates.Nodes[1].ID != "n2" {
		t.Fatal("unexpected cloud-init candidates")
	}
	for _, excluded := range []string{"n3", "n4", "n5"} {
		callAPI("POST", "fleet", fmt.Sprintf(`{"password":"workspace-test-pass","node_ids":["n1","%s"]}`, excluded), 409)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM agent_enrollment_tokens").Scan(&n); err != nil || n != 0 {
		t.Fatal("partial batch", n, err)
	}
}

func TestWorkspaceIntegrationDB(t *testing.T) {
	db, origin, callAPI := workspaceFixture(t)
	callAPI("GET", "checklist", "", 200)
	var batch struct {
		ID    string `json:"batch_id"`
		Files []struct {
			Config string `json:"cloud_init"`
		} `json:"files"`
	}
	issue := callAPI("POST", "fleet", `{"password":"workspace-test-pass","node_ids":["n2","n1"]}`, 201)
	if json.Unmarshal(issue.Body.Bytes(), &batch) != nil || len(batch.Files) != 2 {
		t.Fatal("batch not issued")
	}
	tokens := []string{}
	for i, file := range batch.Files {
		var doc struct {
			Run [][]string `yaml:"runcmd"`
		}
		if err := yaml.Unmarshal([]byte(file.Config), &doc); err != nil || len(doc.Run) != 1 || len(doc.Run[0]) != 3 {
			t.Fatal("malformed cloud-config", err)
		}
		command := doc.Run[0][2]
		if strings.Contains(command, "attacker") || !strings.Contains(command, "AXE_URL=https://admin.example") || !strings.Contains(command, fmt.Sprintf("AXE_NODE_ID=n%d ", i+1)) {
			t.Fatal("wrong issuer or target")
		}
		tokens = append(tokens, regexp.MustCompile("axe_[a-f0-9]{48}").FindString(command))
	}
	if tokens[0] == "" || tokens[0] == tokens[1] || strings.Contains(callAPI("GET", "fleet", "", 200).Body.String(), "axe_") {
		t.Fatal("unexpected credential disclosure or reuse")
	}
	plane := nativeengine.NewAgentPlane(db, nil)
	enroll := func(raw string, code int) {
		r := httptest.NewRequest("POST", "/agent/v1/enroll", strings.NewReader(fmt.Sprintf(`{"enrollment_token":%q,"hostname":"test"}`, raw)))
		w := httptest.NewRecorder()
		if !plane.Handle(w, r) || w.Code != code {
			t.Fatal("enrollment", w.Code)
		}
	}
	enroll(tokens[0], 200)
	var paired bool
	if err := db.QueryRow("SELECT management_mode='axottle_managed' AND agent_status='online' FROM nodes WHERE id='n1'").Scan(&paired); err != nil || !paired {
		t.Fatal("agent not connected", err)
	}
	enroll(tokens[0], 401)
	callAPI("DELETE", "fleet/"+batch.ID, "", 200)
	enroll(tokens[1], 401)
	callAPI("POST", "fleet", `{"password":"workspace-test-pass","node_ids":["n1"]}`, 409)
	next := callAPI("POST", "fleet", `{"password":"workspace-test-pass","node_ids":["n2"]}`, 201)
	if json.Unmarshal(next.Body.Bytes(), &batch) != nil || len(batch.Files) != 1 {
		t.Fatal("new invitation failed")
	}
	if _, err := db.Exec("INSERT INTO agents(id,node_id,auth_token_hash) VALUES('other','n2','preserved')"); err != nil {
		t.Fatal(err)
	}
	enroll(regexp.MustCompile("axe_[a-f0-9]{48}").FindString(batch.Files[0].Config), 409)
	callAPI("POST", "telegram", `{"enabled":true,"client_id":"123456789","client_secret":"example-test-secret","password":"workspace-test-pass"}`, 200)
	if strings.Contains(callAPI("GET", "telegram", "", 200).Body.String(), "example-test-secret") {
		t.Fatal("leaked OIDC secret")
	}
	login := callAPI("POST", "telegram/login", "{}", 200)
	var data struct{ URL string }
	if json.Unmarshal(login.Body.Bytes(), &data) != nil {
		t.Fatal("missing OIDC URL")
	}
	u, err := url.Parse(data.URL)
	if err != nil || u.Host != "oauth.telegram.org" || u.Query().Get("code_challenge_method") != "S256" || u.Query().Get("redirect_uri") != origin+"/api/v1/workspace/telegram/callback" || u.Query().Get("nonce") == "" {
		t.Fatal("wrong OIDC authorization request")
	}
	if c := login.Result().Cookies()[0]; !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
		t.Fatal("insecure challenge cookie")
	}
	callAPI("POST", "telegram/finish", "{}", 401)
}

// Use the same cookie and request bodies as the sign-in tab. Stop at the
// authorization URL. No external service or real Telegram account is needed.
func TestSignInMethodsDB(t *testing.T) {
	app, cfg, db, token := panelDB(t, true)
	const owner = `{"username":"owner","password":"workspace-test-pass"}`
	req := httptest.NewRequest("POST", "/api/v1/setup/admin", strings.NewReader(owner))
	req.Header.Set("X-Axottle-Setup-Token", token)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatal(rec.Code)
	}
	session := panelLogin(t, app, owner)
	if _, err := db.Exec("INSERT INTO projects(id,name) VALUES ('p','Sandbox')"); err != nil {
		t.Fatal(err)
	}
	const member = `{"username":"reader","password":"example-reader-password","project_ids":["p"],"permissions":["nodes.view"]}`
	if r := call(app, "POST", "/api/v1/auth/accounts", member, session, cfg.PublicURL); r.Code != 201 {
		t.Fatal("account creation", r.Code)
	}
	reader := panelLogin(t, app, `{"username":"reader","password":"example-reader-password"}`)
	check := func(actor, path, body string, status int) map[string]any {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, cfg.PublicURL+"/api/v1/workspace/telegram"+path, strings.NewReader(body))
		r.Header.Set("Origin", cfg.PublicURL)
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "axo_session", Value: actor})
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != status || strings.Contains(w.Body.String(), "example-test-secret") || strings.Contains(w.Body.String(), "client_secret") {
			t.Fatalf("unexpected sign-in response for %s %s, status %d, want %d", method, path, w.Code, status)
		}
		var payload map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			t.Fatal("invalid sign-in response")
		}
		return payload
	}
	const enable = `{"enabled":true,"client_id":"123456789","client_secret":"example-test-secret","password":"workspace-test-pass","totp_code":""}`
	const disable = `{"enabled":false,"password":"workspace-test-pass","totp_code":""}`
	if v := check(session, "", enable, 200); v["configured"] != true || v["enabled"] != true || v["can_manage"] != true {
		t.Fatal("provider not enabled")
	}
	if v := check(reader, "", "", 200); v["can_manage"] != false || v["linked"] != false || v["enabled"] != true {
		t.Fatal("personal binding and provider configuration must be distinct")
	}
	const confirm = `{"password":"example-reader-password","totp_code":""}`
	check(reader, "", `{"enabled":false,"password":"example-reader-password"}`, 403)
	v := check(reader, "/link", confirm, 200)
	address, _ := v["url"].(string)
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host != "oauth.telegram.org" || u.Path != "/auth" || u.Query().Get("state") == "" {
		t.Fatal("invalid account binding URL")
	}
	if v := check(reader, "", "", 200); v["linked"] != false {
		t.Fatal("starting the browser flow must not mark the account as linked")
	}
	if v := check(session, "", disable, 200); v["enabled"] != false || v["configured"] != true || v["client_id"] != "123456789" {
		t.Fatal("disable must preserve the configured client")
	}
	check(reader, "/link", confirm, 409)
	check(session, "", `{"enabled":true,"client_id":"987654321","client_secret":"","password":"workspace-test-pass"}`, 400)
	if v := check(session, "", `{"enabled":true,"client_id":"123456789","client_secret":"","password":"workspace-test-pass"}`, 200); v["enabled"] != true {
		t.Fatal("the existing client must be re-enabled without resending the stored key")
	}
}
