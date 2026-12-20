package nativeengine

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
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
	for _, table := range []string{"franchise_services", "audit_log", "franchise_history", "franchise_merchants", "secrets"} {
		var found bool
		if err := db.QueryRow("SELECT EXISTS(SELECT FROM "+table+" s WHERE to_jsonb(s)::text LIKE '%'||$1||'%')", token).Scan(&found); err != nil || found {
			t.Fatal(table, "payment key visible or data unavailable", err)
		}
	}
}
