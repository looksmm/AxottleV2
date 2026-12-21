package nativeengine

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2/internal/franchise"
)

func TestFranchisePayoutInboxPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("projects admins admin_projects admin_totp sessions") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	api := NewAPIPlane(db, NewAgentPlane(db, nil))
	vault, err := secretstore.New(db, strings.Repeat("x", 36))
	if err != nil {
		t.Fatal(err)
	}
	api.Secrets = vault
	if err = api.franchises().Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	exec(fmt.Sprintf(`INSERT INTO projects(id,name) VALUES('p','Selected'),('other','Other');
 INSERT INTO admins(id,username,permissions,is_bootstrap_superuser) VALUES
 ('owner','owner','["*"]',true),('operator','operator','["remnawave.manage","subscribers.manage","nodes.operate","settings.manage"]',false);
 INSERT INTO admin_projects(admin_id,project_id) VALUES('operator','p');
 INSERT INTO sessions(id,admin_id,token_hash,expires_at) VALUES
 ('session1','owner','%x',now()+interval '1 hour'),('session2','operator','%x',now()+interval '1 hour');
 INSERT INTO franchise_services(id,project_id,revision,draft) VALUES
 ('a','p',3,'{"Name":"First"}'),('b','p',2,'{"Name":"Second"}'),('c','other',2,'{}');
 INSERT INTO franchise_payouts(id,service,beneficiary,currency,amount,reference,actor,state,contact)
 SELECT 'w'||i,case when i=12 then 'c' when i=1 then 'a' else 'b' end,123,'RUB',40000,'ref'||i,'partner','reserved','@partner_test'
 FROM generate_series(1,12) i;`, sha256.Sum256([]byte("owner-test")), sha256.Sum256([]byte("operator-test"))))
	request := func(token, route, body string, status int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, "/api/v1/franchises/"+route, strings.NewReader(body))
		r.Header.Set(nativeSessionHeader, token)
		r.Header.Set("X-Axottle-Project", "p")
		w := httptest.NewRecorder()
		if !api.Handle(w, r) || w.Code != status {
			t.Fatalf("%s returned %d, want %d: %s", route, w.Code, status, w.Body.String())
		}
		return w.Body.String()
	}
	const queue = "payouts?state=reserved&page=0"
	const settle = `{"ID":"a","Revision":3,"Payment":"w1","Project":"p"}`
	request("", "status", "", 401)
	exec("UPDATE franchise_services SET running=true,published=2,seen=now(),media_fault='photo' WHERE id='a'")
	for _, token := range []string{"owner-test", "operator-test"} {
		body := request(token, "status", "", 200)
		var response struct {
			Now     time.Time
			Items   []franchise.BotStatus
			CanBill bool
			Nodes   []struct{ ID string }
		}
		if err := json.Unmarshal([]byte(body), &response); err != nil || response.Now.IsZero() || len(response.Items) != 2 || len(response.Nodes) != 1 || response.CanBill != (token == "owner-test") {
			t.Fatal(body, err)
		}
		a, b := response.Items[0], response.Items[1]
		if a.ID != "a" || b.ID != "b" || a.Last == nil || !a.Running || a.Fault != "photo" || a.Revision != 3 || a.Published != 2 || b.Last != nil || b.Published != 0 || b.Running {
			t.Fatal(body)
		}
		for _, unneeded := range []string{"Draft", "First", "defaults", "connections", "icons", "Balances"} {
			if strings.Contains(body, unneeded) {
				t.Fatal(body)
			}
		}
	}
	request("", "overview", "", 401)
	request("operator-test", "overview", "", 403)
	checkOverview := func(pending int64) {
		t.Helper()
		body := request("owner-test", "overview", "", 200)
		var response struct {
			Project   string
			CanBill   bool
			Summaries []franchise.Overview
		}
		if err := json.Unmarshal([]byte(body), &response); err != nil || response.Project != "p" || !response.CanBill || len(response.Summaries) != 2 {
			t.Fatal(body, err)
		}
		for _, detail := range []string{"Payouts", "Merchants", "Contact", "@partner_test", "Reference"} {
			if strings.Contains(body, detail) {
				t.Fatal("project overview contains detail data", detail)
			}
		}
		a, b := response.Summaries[0], response.Summaries[1]
		if a.ID != "a" || b.ID != "b" || a.Pending != pending || b.Pending != 10 || len(a.Balances) != 1 || a.Balances[0].Reserved != 40000*pending {
			t.Fatal(body)
		}
	}
	checkOverview(1)
	request("", queue, "", 401)
	request("operator-test", queue, "", 403)
	request("operator-test", "settle", settle, 403)
	request("owner-test", "payouts?state=reserved&page=-1", "", 400)
	request("owner-test", "payouts?state=invalid&page=0", "", 400)
	seen := map[string]bool{}
	for i, size := range []int{10, 1} {
		var response struct{ Payouts franchise.PayoutPage }
		b := request("owner-test", fmt.Sprintf("payouts?state=reserved&page=%d", i), "", 200)
		if err := json.Unmarshal([]byte(b), &response); err != nil {
			t.Fatal(err)
		}
		page := response.Payouts
		if page.Pending != 11 || page.Total != 11 || len(page.Items) != size {
			t.Fatalf("page %d: %s", i, b)
		}
		for _, p := range page.Items {
			if seen[p.ID] || p.Service == "c" || p.Contact != "@partner_test" {
				t.Fatal(p)
			}
			seen[p.ID] = true
		}
	}
	request("owner-test", "settle", strings.Replace(settle, `"w1"`, `"w12"`, 1), 409)
	request("owner-test", "settle", settle, 200)
	request("owner-test", "cancel", settle, 409)
	checkOverview(0)
	b := request("owner-test", "payouts?state=paid&page=0", "", 200)
	if !strings.Contains(b, `"ID":"w1"`) || !strings.Contains(b, `"Pending":10`) {
		t.Fatal(b)
	}
}
