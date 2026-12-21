package franchise

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestCabinetHistoryPollPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_FRANCHISE_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("pgx", dsn)
	must(err)
	defer db.Close()
	s := Service{DB: db}
	must(s.Init(ctx))
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, q, args...)
		must(err)
	}
	pid, id, token := uid(), uid(), uid()+uid()
	host := "p" + id + ".example"
	c := Config{Domain: host, External: external, Cabinet: &Cabinet{Enabled: true}}
	exec("INSERT INTO projects(id,name) VALUES($1,$1)", pid)
	defer exec("DELETE FROM projects WHERE id=$1", pid)
	exec(`INSERT INTO franchise_services(id,project_id,revision,draft,live,published,running)
 VALUES($1,$2,1,$3,$3,1,true)`, id, pid, Encode(c))
	exec("INSERT INTO franchise_claims(resource,service) VALUES ($1,$3),($2,$3)", "host:"+host, "external:"+external, id)
	exec("INSERT INTO franchise_clients(service,chat) VALUES($1,45),($1,46)", id)
	exec(`INSERT INTO franchise_sessions(digest,service,chat,epoch,touched)
 VALUES($1,$2,45,1,now()-interval '2 hours')`, hash(token), id)
	poll := func(cookie string, body accountRequest, status int) []byte {
		t.Helper()
		body.Action = "poll"
		r := httptest.NewRequestWithContext(ctx, "POST", "/franchise-store/account", bytes.NewReader(Encode(body)))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://"+host)
		r.AddCookie(&http.Cookie{Name: cabinetCookie, Value: cookie})
		w := httptest.NewRecorder()
		s.cabinetAPI(w, r, host, external)
		if w.Code != status || status != 200 && bytes.Contains(w.Body.Bytes(), []byte("invoice-name")) {
			t.Fatalf("unexpected poll response, HTTP %d (want %d)", w.Code, status)
		}
		return w.Body.Bytes()
	}
	q := accountRequest{}
	if string(poll(token, q, 200)) != "[]\n" {
		t.Fatal("empty history must be a JSON array")
	}
	poll("", q, 401)
	poll(uid()+uid(), q, 401)
	gift, request := uid()+uid(), uid()
	visitor := owner{order: order{Service: id}, Guest: true, Gift: hash(gift), Request: request}
	exec("INSERT INTO franchise_gifts(service,chat,digest,epoch,expires) VALUES($1,45,$2,1,now()+interval '1 hour')", id, visitor.Gift)
	exec(`INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,created_at)
 SELECT $1||'-'||i,$1,45,'{"Name":"past"}',99,'RUB','delivered',now()-i*interval '1 minute'
 FROM generate_series(1,60) i`, id)
	open := uid()
	exec(`INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,provider,invoice_url,created_at,client_request)
 VALUES ($1,$2,45,'{"Name":"invoice-name"}',109,'RUB','invoiced','cardlink','https://pay.example/open',now()-interval '1 day',$3),
 ($4,$2,46,'{"Name":"other"}',100,'RUB','paid',NULL,NULL,now(),NULL)`, open, id, visitor.digestOf(request), uid())
	var bills []billInfo
	raw := poll(token, q, 200)
	must(json.Unmarshal(raw, &bills))
	if len(bills) != 50 || bills[0].ID != open || bills[0].Cancel != hash("cancel/"+open) ||
		bills[0].URL != "https://pay.example/open" || bills[1].ID != id+"-1" || bills[49].ID != id+"-49" {
		t.Fatal("wrong owner scope, ordering or page size")
	}
	g := accountRequest{Gift: gift, Request: request}
	bills = nil
	must(json.Unmarshal(poll(token, g, 200), &bills))
	if len(bills) != 1 || bills[0].ID != hash(open)[:16]+open[len(open)-8:] || bills[0].Cancel != hash("cancel/"+open) {
		t.Fatal("gift scope or masked id changed")
	}
	g.Request = uid()
	if string(poll(token, g, 200)) != "[]\n" {
		t.Fatal("gift can see another request")
	}
	poll(token, accountRequest{Access: "invalid"}, 403)
	poll(token, accountRequest{Gift: gift, Access: "invalid"}, 403)
	exec("DELETE FROM franchise_gifts WHERE service=$1", id)
	poll(token, g, 403)
	exec("UPDATE franchise_orders SET cancel_requested=true WHERE id=$1", open)
	raw = poll(token, q, 200)
	bills = nil
	must(json.Unmarshal(raw, &bills))
	if len(bills) == 0 || bills[0].Status != "cancelling" || bills[0].URL != "" || bytes.Contains(raw, []byte(`"Cancel"`)) {
		t.Fatal("poll reused outdated payment data")
	}
	var untouched bool
	must(db.QueryRowContext(ctx, "SELECT touched<now()-interval '1 hour' FROM franchise_sessions WHERE digest=$1", hash(token)).Scan(&untouched))
	if !untouched {
		t.Fatal("poll extended the idle session")
	}
	for _, change := range []string{"touched=now()-interval '8 days'", "touched=now(),issued=now()-interval '31 days'", "issued=now(),epoch=2"} {
		exec("UPDATE franchise_sessions SET "+change+" WHERE digest=$1", hash(token))
		poll(token, q, 401)
	}
	exec("UPDATE franchise_sessions SET epoch=1 WHERE digest=$1", hash(token))
	poll(token, q, 200)
	exec("UPDATE franchise_services SET live=jsonb_set(live,'{Cabinet,Enabled}','false') WHERE id=$1", id)
	poll(token, q, 404)
	exec("UPDATE franchise_services SET live=draft WHERE id=$1", id)
	exec("DELETE FROM franchise_sessions WHERE digest=$1", hash(token))
	poll(token, q, 401)
	exec("DELETE FROM franchise_claims WHERE service=$1 AND resource=$2", id, "external:"+external)
	poll(token, q, 404)
}
