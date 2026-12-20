package coreapi

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/looksmm/AxottleV2/internal/coredata"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
	"gopkg.in/yaml.v3"
)

func TestTelegramSignatureAndBinding(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ks := &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&key.PublicKey}}
	token := func(iss, nonce, client string, exp time.Time) string {
		pack := base64.RawURLEncoding.EncodeToString
		claims, _ := json.Marshal(map[string]any{"iss": iss, "aud": client, "nonce": nonce, "sub": "42", "iat": time.Now().Unix(), "exp": exp.Unix()})
		body := pack([]byte(`{"alg":"RS256"}`)) + "." + pack(claims)
		hash := sha256.Sum256([]byte(body))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
		if err != nil {
			t.Fatal(err)
		}
		return body + "." + pack(sig)
	}
	exp := time.Now().Add(time.Minute)
	good := token(telegramIssuer, "n", "12345", exp)
	if sub, err := verifyTelegram(t.Context(), ks, good, "12345", "n"); err != nil || sub != "42" {
		t.Fatal("valid token rejected", err)
	}
	for _, bad := range []string{token("https://invalid.example", "n", "12345", exp), token(telegramIssuer, "n", "12346", exp), token(telegramIssuer, "x", "12345", exp), token(telegramIssuer, "n", "12345", exp.Add(-2*time.Minute)), good + "evil"} {
		if _, err := verifyTelegram(t.Context(), ks, bad, "12345", "n"); err == nil {
			t.Fatal("invalid OIDC proof accepted")
		}
	}
	ws := newWorkspace(Config{PublicURL: "https://admin.example/"})
	id := ws.remember(telegramChallenge{Browser: "client"}, time.Minute)
	if _, ok := ws.consume(id, "other"); ok {
		t.Fatal("cross-browser callback")
	}
	if _, ok := ws.consume(id, "client"); !ok {
		t.Fatal("challenge not found")
	}
	if _, ok := ws.consume(id, "client"); ok {
		t.Fatal("callback replay")
	}
	if _, ok := ws.consume(ws.remember(telegramChallenge{}, -time.Second), ""); ok {
		t.Fatal("expired challenge")
	}
}

func TestWorkspaceIntegrationDB(t *testing.T) {
	app, cfg := standaloneDB(t)
	if err := coredata.MigrateNative(t.Context(), app.db.DB); err != nil {
		t.Fatal(err)
	}
	cfg.PublicURL = "https://admin.example"
	app.sessions.PublicURL = cfg.PublicURL
	app.workspace = newWorkspace(cfg)
	app.routes()
	owner := `{"username":"owner","password":"workspace-test-pass"}`
	req := httptest.NewRequest("POST", "/api/v1/setup/admin", strings.NewReader(owner))
	req.Header.Set("X-Axottle-Setup-Token", app.setupTokenForTest())
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatal(rec.Code)
	}
	session := panelLogin(t, app, owner)
	_, err := app.db.Exec(`INSERT INTO projects(id,name) VALUES ('p','primary'),('q','other');
 INSERT INTO nodes(id,project_id,name,ip) VALUES ('n1','p','A','192.0.2.1'),('n2','p','B','192.0.2.2'),('n3','q','C','192.0.2.3')`)
	if err != nil {
		t.Fatal(err)
	}
	callAPI := func(method, path, data string, status int) *httptest.ResponseRecorder {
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
	callAPI("GET", "checklist", "", 200)
	callAPI("POST", "fleet", `{"password":"workspace-test-pass","node_ids":["n1","n3"]}`, 409)
	var n int
	if err = app.db.QueryRow("SELECT count(*) FROM agent_enrollment_tokens").Scan(&n); err != nil || n != 0 {
		t.Fatal("partial batch", n, err)
	}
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
		if err = yaml.Unmarshal([]byte(file.Config), &doc); err != nil || len(doc.Run) != 1 || len(doc.Run[0]) != 3 {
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
	plane := nativeengine.NewAgentPlane(app.db.DB, nil)
	enroll := func(raw string, code int) {
		r := httptest.NewRequest("POST", "/agent/v1/enroll", strings.NewReader(fmt.Sprintf(`{"enrollment_token":%q,"hostname":"test"}`, raw)))
		w := httptest.NewRecorder()
		if !plane.Handle(w, r) || w.Code != code {
			t.Fatal("enrollment", w.Code)
		}
	}
	enroll(tokens[0], 200)
	var paired bool
	if err := app.db.QueryRow("SELECT management_mode='axottle_managed' AND agent_status='online' FROM nodes WHERE id='n1'").Scan(&paired); err != nil || !paired {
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
	if _, err := app.db.Exec("INSERT INTO agents(id,node_id,auth_token_hash) VALUES('other','n2','preserved')"); err != nil {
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
	if err != nil || u.Host != "oauth.telegram.org" || u.Query().Get("code_challenge_method") != "S256" || u.Query().Get("redirect_uri") != cfg.PublicURL+"/api/v1/workspace/telegram/callback" || u.Query().Get("nonce") == "" {
		t.Fatal("wrong OIDC authorization request")
	}
	if c := login.Result().Cookies()[0]; !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
		t.Fatal("insecure challenge cookie")
	}
	callAPI("POST", "telegram/finish", "{}", 401)
}
