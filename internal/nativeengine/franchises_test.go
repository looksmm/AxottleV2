package nativeengine

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2/internal/franchise"
)

func TestMerchantScopePostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("projects secrets admins admin_projects admin_totp sessions") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	api := NewAPIPlane(db, NewAgentPlane(db, nil))
	var e error
	api.Secrets, e = secretstore.New(db, strings.Repeat("x", 36))
	if e != nil {
		t.Fatal(e)
	}
	if e = api.franchises().Init(t.Context()); e != nil {
		t.Fatal(e)
	}
	exec(fmt.Sprintf(`INSERT INTO projects(id,name) VALUES ('p','Sandbox'),('q','Other');
 INSERT INTO admins(id,username,permissions,is_bootstrap_superuser) VALUES('a','main','["*"]',true),('b','staff','["*"]',false);
 INSERT INTO sessions(id,admin_id,token_hash,expires_at) VALUES('s1','a','%x',now()+interval '1 hour'),('s2','b','%x',now()+interval '1 hour');
 INSERT INTO admin_projects(admin_id,project_id) VALUES('a','p'),('b','p');
 INSERT INTO franchise_services(id,project_id,revision,draft) VALUES('one','p',1,'{}'),('two','q',1,'{}');`, sha256.Sum256([]byte("owner")), sha256.Sum256([]byte("operator"))))
	const token = "test-only-mock-payment-key"
	call := func(who, method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/franchises/"+path, strings.NewReader(body))
		req.Header.Set(nativeSessionHeader, who)
		req.Header.Set("X-Axottle-Project", "p")
		w := httptest.NewRecorder()
		if !api.Handle(w, req) || w.Code != want || strings.Contains(w.Body.String(), token) {
			t.Fatalf("franchise %s %s unexpected result %d, expected %d", who, path, w.Code, want)
		}
		return w.Body.String()
	}
	payload := fmt.Sprintf(`{"Project":"p","ID":"one","Revision":1,"Provider":"cryptobot","Enabled":true,"Token":"%s"}`, token)
	call("operator", "POST", "merchant", payload, 403)
	call("operator", "POST", "merchant-check", payload, 403)
	call("operator", "POST", "publish", payload, 403)
	call("operator", "GET", "business?id=one", "", 403)
	call("owner", "GET", "business?id=two", "", 404)
	call("owner", "POST", "merchant", payload, 200)
	call("owner", "POST", "merchant", payload, 409)
	var result struct {
		Summary struct {
			Merchants []struct {
				Provider string
				Enabled  bool
			}
		}
	}
	if json.Unmarshal([]byte(call("owner", "GET", "business?id=one", "", 200)), &result) != nil || len(result.Summary.Merchants) != 1 || !result.Summary.Merchants[0].Enabled {
		t.Fatal("missing configured merchant")
	}
	checkSavedConnections(t, api, exec, call)
	hook := fmt.Sprintf(`{"Project":"p","ID":"one","Revision":3,"Enabled":true,"Token":"%s"}`, token)
	call("operator", "POST", "device-webhook", hook, 403)
	call("owner", "POST", "device-webhook", hook, 200)
	call("owner", "POST", "device-webhook", hook, 409)
	bots, err := api.franchises().List(t.Context(), "p")
	if err != nil || len(bots) != 1 || !bots[0].DeviceHook || bots[0].Revision != 4 {
		t.Fatal("webhook setting missing from project", err)
	}
	exec(`INSERT INTO franchise_clients(service,chat) VALUES('one',123);
 INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,provider)
 VALUES('ambiguous','one',123,'{"Name":"Test"}',100,'RUB','review','cryptobot')`)
	const dismiss = `{"Project":"p","ID":"one","Revision":4,"Payment":"ambiguous"}`
	call("operator", "POST", "dismiss", dismiss, 403)
	call("owner", "POST", "dismiss", dismiss, 200)
	call("owner", "POST", "dismiss", dismiss, 409)
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM audit_log WHERE action='franchise.dismiss'
 AND resource_id='one' AND actor_id='main' AND status='ok' AND summary LIKE '%ambiguous%'`).Scan(&count); err != nil || count != 1 {
		t.Fatal("expected one owner audit entry for the closed order", count, err)
	}
	for _, table := range []string{"franchise_services", "audit_log", "franchise_history", "franchise_merchants", "secrets"} {
		var found bool
		if err := db.QueryRow("SELECT EXISTS(SELECT FROM "+table+" s WHERE to_jsonb(s)::text LIKE '%'||$1||'%')", token).Scan(&found); err != nil || found {
			t.Fatal(table, "payment key visible or data unavailable", err)
		}
	}
}

type checkTransport func(*http.Request) (*http.Response, error)

func (fn checkTransport) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func checkSavedConnections(t *testing.T, api *APIPlane, exec func(string), call func(string, string, string, string, int) string) {
	t.Helper()
	const key = "123456789:AAAAABBBBBCCCCCDDDDDEEEEEFFFFF"
	const bot = `{"Project":"p","ID":"one","Revision":2}`
	const merchant = `{"Project":"p","ID":"one","Revision":2,"Provider":"cryptobot"}`
	const me = `{"ok":true,"result":{"id":123456789,"is_bot":true,"username":"ExampleBot"}}`
	const hook = `{"ok":true,"result":{"url":""}}`
	var requests int
	var during func()
	meResult, hookResult, chargeStatus := me, hook, 200
	prev := http.DefaultTransport
	defer func() { http.DefaultTransport = prev }()
	http.DefaultTransport = checkTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.Scheme != "https" || r.URL.RawQuery != "" {
			t.Fatal("unexpected provider address")
		}
		var response string
		status := 200
		switch {
		case r.Host == "api.telegram.org" && r.Method == "POST" && r.URL.Path == "/bot"+key+"/getMe":
			response = meResult
		case r.Host == "api.telegram.org" && r.Method == "POST" && r.URL.Path == "/bot"+key+"/getWebhookInfo":
			response = hookResult
		case r.Host == "pay.crypt.bot" && r.Method == "GET" && r.URL.Path == "/api/getMe" && r.Header.Get("Crypto-Pay-API-Token") == "test-only-mock-payment-key":
			status = chargeStatus
			response = `{"ok":true,"result":{"app_id":181}}`
		default:
			t.Fatal("wrong endpoint or credential")
		}
		if during != nil {
			fn := during
			during = nil
			fn()
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(response)), Header: make(http.Header)}, nil
	})
	verify := func(path, payload string, want int, reason string) {
		t.Helper()
		raw := call("owner", "POST", path, payload, want)
		var result struct {
			Project, ID, Provider, Reason string
			Revision                      int
			Accepted, CanBill             bool
			At                            time.Time `json:"checked_at"`
		}
		if json.Unmarshal([]byte(raw), &result) != nil || strings.Contains(raw, key) || strings.Contains(raw, "private.invalid") || result.Reason != reason || result.Accepted != (want == 200) {
			t.Fatalf("%s: wrong result or provider data exposed, HTTP %d", path, want)
		}
		if want == 200 {
			provider := "cryptobot"
			if path == "bot-check" {
				provider = "telegram"
			}
			if result.Project != "p" || result.ID != "one" || result.Revision != 2 || result.Provider != provider || !result.CanBill || result.At.IsZero() {
				t.Fatal("unbound check response")
			}
		}
	}
	call("operator", "POST", "bot-check", bot, 403)
	verify("bot-check", bot, 422, "not_configured")
	verify("bot-check", merchant, 400, "")
	verify("merchant-check", strings.Replace(merchant, "cryptobot", "telegram", 1), 400, "")
	verify("bot-check", strings.Replace(bot, "one", "two", 1), 403, "")
	verify("merchant-check", strings.Replace(merchant, `"Revision":2`, `"Revision":1`, 1), 409, "")
	verify("merchant-check", strings.Replace(merchant, "cryptobot", "cardlink", 1), 422, "not_configured")
	verify("bot-check", strings.TrimSuffix(bot, "}")+`,"Token":"untrusted"}`, 400, "")
	if requests != 0 {
		t.Fatal("rejected check reached a provider")
	}
	if err := api.Secrets.Put(t.Context(), "franchise:telegram:one", "franchise_telegram", []byte(key), nil); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE franchise_services SET bot_id=123456780 WHERE id='one'")
	verify("bot-check", bot, 422, "bot_identity")
	if requests != 0 {
		t.Fatal("wrong saved bot contacted")
	}
	exec("UPDATE franchise_services SET bot_id=123456789 WHERE id='one'")
	verify("bot-check", bot, 200, "")
	verify("merchant-check", merchant, 200, "")
	if requests != 3 {
		t.Fatalf("expected 3 read-only requests, got %d", requests)
	}
	meResult = strings.Replace(me, "123456789", "123456700", 1)
	verify("bot-check", bot, 422, "bot_identity")
	meResult = me
	hookResult = `{"ok":true,"result":{"url":"https://private.invalid/"}}`
	verify("bot-check", bot, 422, "bot_webhook")
	hookResult = `{"ok":true,"result":{}}`
	verify("bot-check", bot, 422, "bot_unavailable")
	hookResult = hook
	chargeStatus = 403
	verify("merchant-check", merchant, 422, "merchant_denied")
	chargeStatus = 503
	verify("merchant-check", merchant, 422, "merchant_unavailable")
	chargeStatus = 200
	during = func() {
		exec(`UPDATE admins SET permissions='["nodes.operate","settings.manage","remnawave.manage"]' WHERE id='a'`)
	}
	verify("merchant-check", merchant, 403, "")
	exec(`UPDATE admins SET permissions='["*"]' WHERE id='a'`)
	during = func() { exec("UPDATE franchise_services SET revision=revision+1 WHERE id='one'") }
	verify("bot-check", bot, 409, "")
	var ok bool
	if err := api.db.QueryRow(`SELECT revision=3 AND NOT running AND published IS NULL AND (SELECT count(*)=0 FROM franchise_orders)
 AND NOT EXISTS(SELECT FROM audit_log l WHERE to_jsonb(l)::text LIKE '%'||$1||'%') FROM franchise_services WHERE id='one'`, key).Scan(&ok); err != nil || !ok {
		t.Fatal("test changed configuration or exposed secrets", err)
	}
}

func TestBindFranchiseDomainIgnoresDeletionPostgres(t *testing.T) {
	db, exec, api, _, _, _, _ := subscriptionFixture(t)
	var err error
	api.Secrets, err = secretstore.New(db, strings.Repeat("x", 36))
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO franchise_services(id,project_id,revision,draft,deletion) VALUES
 ('old','p',1,'{"Domain":"brand.example"}','{}'),('new','p',1,'{"Domain":"brand.example"}',NULL)`)
	// The only live service is missing its external squad. Reaching that
	// validation proves the deleting draft no longer masks the current one.
	if err = api.BindFranchiseDomain(t.Context(), "brand.example", 1); err == nil || !strings.Contains(err.Error(), "внешний сквад") {
		t.Fatal(err)
	}
	exec("UPDATE franchise_services SET deletion=NULL")
	if err = api.BindFranchiseDomain(t.Context(), "brand.example", 1); err != franchise.ErrConflict {
		t.Fatal(err)
	}
}
