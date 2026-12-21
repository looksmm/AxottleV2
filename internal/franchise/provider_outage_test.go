package franchise

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Simulate worker ticks by advancing only persisted due times. Neither mock
// opens a socket, and a fresh Service can resume at every boundary.
func TestFranchiseLongProviderOutage(t *testing.T) {
	s := paidJourneyService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(sql string, args ...any) { t.Helper(); _, err := s.DB.ExecContext(ctx, sql, args...); must(err) }
	check := func(sql string, args ...any) {
		t.Helper()
		var ok bool
		must(s.DB.QueryRowContext(ctx, sql, args...).Scan(&ok))
		if !ok {
			t.Fatal(sql)
		}
	}
	work := func(fn func(context.Context) (bool, error), want bool) {
		t.Helper()
		did, err := fn(ctx)
		must(err)
		if did != want {
			t.Fatalf("worker picked work=%v, expected %v", did, want)
		}
	}
	pid, id := uid(), uid()
	defer lanes.Delete(id)
	plan := Plan{Name: "Month", Days: 30, Kopecks: 100000, Devices: 3, Squads: []string{primary}}
	c := Config{Name: "Fixture", Domain: "outage.invalid", External: external, Connection: "rw", Plans: []Plan{plan},
		Business: Business{Partner: "123", Rate: 5000, Hold: 7, MaxDiscount: 30, Promo: "SALE10", PromoPercent: 10}}
	exec("INSERT INTO projects(id,name) VALUES($1,$1)", pid)
	exec("INSERT INTO franchise_services(id,project_id,revision,draft,live,published,running) VALUES($1,$2,1,$3,$3,1,true)", id, pid, Encode(c))
	exec("INSERT INTO franchise_clients(service,chat) VALUES($1,45)", id)
	exec("INSERT INTO franchise_claims(resource,service) VALUES ($1,$2)", "host:"+c.Domain, id)
	must(s.Vault.Put(ctx, botKey(id), "franchise_telegram", []byte("123456:"+uid()), nil))
	must(s.BusinessChange(ctx, pid, "fixture", "merchant", BusinessInput{ID: id, Project: pid, Revision: 1, Provider: "cardlink", Shop: "demo", Token: uid(), Enabled: true}))
	prevBot, prevBilling, prevRemote := callBot, billingHTTP, remoteClient
	defer func() { callBot, billingHTTP, remoteClient = prevBot, prevBilling, prevRemote }()
	var orderID string
	var posts, reads, writes, notifications int
	var billingReady, remoteReady bool
	var issued account
	billingHTTP = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v1/bill/create":
			posts++
			orderID = r.FormValue("order_id")
			if posts != 1 || orderID == "" || r.FormValue("amount") != "900.00" {
				t.Fatal("wrong or duplicate bill")
			}
			return response(`{"success":true,"bill_id":"outage","link_page_url":"https://pay.invalid/outage"}`)
		case "GET /api/v1/bill/status":
			reads++
			if r.URL.Query().Get("id") != "outage" {
				t.Fatal("wrong invoice")
			}
			if !billingReady {
				return nil, context.DeadlineExceeded
			}
			return response(fmt.Sprintf(`{"success":true,"type":"NORMAL","id":"outage","order_id":"%s","status":"SUCCESS","amount":"900.00","currency_in":"RUB"}`, orderID))
		default:
			return nil, errProvider
		}
	})}
	s.Resolve = func(context.Context, string, string) (string, string, string, error) {
		return "rw", "https://rw.invalid", "fixture", nil
	}
	remoteClient = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		if !remoteReady {
			return nil, context.DeadlineExceeded
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/internal-squads":
			return response(string(Encode(obj{"response": obj{"internalSquads": []Option{{ID: primary}}}})))
		case "GET /api/external-squads":
			return response(string(Encode(obj{"response": obj{"externalSquads": []Option{{ID: external}}}})))
		case "GET /api/users/by-username/" + userName(id, 45, "main"):
			if issued.ID != 0 {
				return response(string(Encode(obj{"response": issued})))
			}
			res, err := response(`{"errorCode":"A063"}`)
			res.StatusCode = 404
			return res, err
		case "POST /api/users":
			writes++
			var req struct {
				ExpireAt time.Time
				Username string
			}
			if writes != 1 || json.NewDecoder(r.Body).Decode(&req) != nil || req.Username != userName(id, 45, "main") || req.ExpireAt.IsZero() {
				t.Fatal("wrong or duplicate subscription")
			}
			issued = account{ID: 91, Username: req.Username, ExpireAt: req.ExpireAt, Status: "ACTIVE", TelegramID: 45, ExternalSquadUUID: external,
				HWIDDeviceLimit: 3, ActiveInternalSquads: []Option{{ID: primary}}, ShortUUID: "issued"}
			// The mutation was applied, but both its reply and subsequent reads
			// are lost. Returning to service must not write or extend it again.
			remoteReady = false
			return nil, context.DeadlineExceeded
		default:
			t.Errorf("unexpected Remnawave operation")
			return nil, errRemote
		}
	})}
	callBot = func(_ context.Context, _, method string, payload, _ any) error {
		notifications++
		if method != "sendMessage" || payload.(obj)["chat_id"] != int64(45) || !strings.Contains(payload.(obj)["text"].(string), "https://"+c.Domain+"/issued") {
			t.Fatal("wrong notice")
		}
		// Another worker arriving before Telegram acknowledges this send.
		work(s.next, false)
		return nil
	}
	code, err := s.issueLink(ctx, s.DB, id, 45, c, "")
	must(err)
	q := storeInput{Code: code, Plan: planID(plan), Provider: "cardlink", Amount: 90000, Promo: "sale10"}
	bill, err := s.checkout(ctx, c.Domain, external, q, true)
	must(err)
	if bill.Status != "invoiced" || bill.Order != orderID {
		t.Fatal("missing invoice")
	}
	due := func() { exec("UPDATE franchise_orders SET retry=now() WHERE id=$1", orderID) }
	// Keep the original bill beyond its checkout expiry and exhaust every
	// automated provider retry. Manual reconciliation must use the same ID.
	exec("UPDATE franchise_orders SET created_at=now()-interval '6 hours',expires_at=now()-interval '330 minutes' WHERE id=$1", orderID)
	for i := 1; i <= 180; i++ {
		due()
		work(s.pollAmount, true)
		check(`SELECT status='invoiced' AND paid IS NULL AND charge IS NULL AND poll_until IS NULL AND attempt=$2
 AND retry-checked_at=least(120,10+attempt*3)*interval '1 second' FROM franchise_orders WHERE id=$1`, orderID, i)
	}
	due()
	work(s.pollAmount, true)
	check("SELECT status='review' AND external_id='outage' AND paid IS NULL AND charge IS NULL AND invoice_url IS NULL FROM franchise_orders WHERE id=$1", orderID)
	billingReady = true
	work(s.pollAmount, false)
	work(s.next, false)
	in := BusinessInput{ID: id, Project: pid, Revision: 2, Payment: orderID}
	must(s.BusinessChange(ctx, pid, "fixture", "recheck", in))
	if s.BusinessChange(ctx, pid, "fixture", "recheck", in) != ErrConflict {
		t.Fatal("duplicated manual check")
	}
	work(s.pollAmount, true)
	work(s.pollAmount, false)
	check(`SELECT status='paid' AND charge='cardlink:outage' AND paid IS NOT NULL AND delivered IS NULL AND target IS NULL FROM franchise_orders WHERE id=$1`, orderID)
	// Fail before the first write, then again after Remnawave accepted it.
	for phase := 0; phase < 2; phase++ {
		remoteReady = phase == 1
		for range 12 {
			due()
			work(s.next, true)
			work(s.next, false)
		}
		check(`SELECT status='paid' AND delivered IS NULL AND notice IS NULL AND attempt=$2 AND retry>now()+interval '14 minutes'
 AND NOT EXISTS(SELECT FROM franchise_access) FROM franchise_orders WHERE id=$1`, orderID, 12*(phase+1))
		list, err := balances(ctx, s.DB, id, 0)
		must(err)
		if len(list) != 0 || writes != phase || notifications != 0 {
			t.Fatal("premature credit, access or notice")
		}
	}
	worker := Service{DB: s.DB, Vault: s.Vault, Resolve: s.Resolve}
	remoteReady = true
	due()
	work(worker.next, true)
	check(`SELECT o.status='delivered' AND o.target=$2 AND a.expires=o.target AND a.remote_id=91 AND o.attempt=0
 FROM franchise_orders o JOIN franchise_access a USING(service,chat) WHERE o.id=$1`, orderID, issued.ExpireAt)
	// The remote service fails again while preparing the Telegram notice.
	// No attempt to send it can be made until the link has been verified.
	remoteReady = false
	for i := 1; i <= 12; i++ {
		due()
		if ok, err := worker.next(ctx); err != nil || !ok {
			t.Fatalf("notice verification stopped at attempt %d: %v", i, err)
		}
		work(worker.next, false)
	}
	if notifications != 0 {
		t.Fatal("notified customer without a verified link")
	}
	remoteReady = true
	due()
	work(worker.next, true)
	due()
	work(worker.next, false)
	work(worker.pollAmount, false)
	check(`SELECT o.notice IS NOT NULL AND o.target=$2 AND o.status='delivered' AND o.amount=90000 AND o.amount-x.share=50000
 AND (SELECT count(*) FROM franchise_orders)=1 AND (SELECT count(*) FROM franchise_splits)=1 AND (SELECT count(*) FROM franchise_access)=1
 FROM franchise_orders o JOIN franchise_splits x ON x.order_id=o.id WHERE o.id=$1`, orderID, issued.ExpireAt)
	ledger, err := balances(ctx, s.DB, id, 123)
	must(err)
	if len(ledger) != 1 || ledger[0].Earned != 40000 || ledger[0].Waiting != 40000 || ledger[0].Available != 0 || posts != 1 || reads != 182 || writes != 1 || notifications != 1 {
		t.Fatalf("billing posts=%d reads=%d access writes=%d notifications=%d ledger=%+v", posts, reads, writes, notifications, ledger)
	}
}

// A missing or permanently inconsistent remote account must not keep an old
// notification alive forever. The ten actual Telegram attempts remain bounded.
func TestFranchiseNoticeRetryLimits(t *testing.T) {
	s := paidJourneyService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	pid, id := uid(), uid()
	defer lanes.Delete(id)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.DB.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	c := Config{Name: "Fixture", Domain: "outage.invalid", External: external, Connection: "rw"}
	exec("INSERT INTO projects(id,name) VALUES($1,$1)", pid)
	exec("INSERT INTO franchise_services(id,project_id,revision,draft,live,published,running) VALUES($1,$2,1,$3,$3,1,true)", id, pid, Encode(c))
	exec("INSERT INTO franchise_clients(service,chat) VALUES($1,45)", id)
	exec("INSERT INTO franchise_access(service,chat,slot,remote_id,expires) VALUES($1,45,'main',91,now()+interval '30 days')", id)
	if err := s.Vault.Put(ctx, botKey(id), "franchise_telegram", []byte("123456:"+uid()), nil); err != nil {
		t.Fatal(err)
	}
	s.Resolve = func(context.Context, string, string) (string, string, string, error) {
		return "rw", "https://rw.invalid", "fixture", nil
	}
	prevBot, prevRemote := callBot, remoteClient
	defer func() { callBot, remoteClient = prevBot, prevRemote }()
	sent := 0
	callBot = func(context.Context, string, string, any, any) error { sent++; return context.DeadlineExceeded }
	user := account{ID: 91, Username: userName(id, 45, "main"), Status: "ACTIVE", TelegramID: 45, ExternalSquadUUID: external, ShortUUID: "issued", ExpireAt: time.Now().Add(24 * time.Hour)}
	remoteClient = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Path != "/api/users/by-username/"+user.Username {
			t.Error("unexpected remote operation")
			return nil, errRemote
		}
		return response(string(Encode(obj{"response": user})))
	})}
	tick := func(orderID string, want bool) {
		t.Helper()
		exec("UPDATE franchise_orders SET retry=now() WHERE id=$1", orderID)
		if ok, err := s.next(ctx); err != nil || ok != want {
			t.Fatalf("%s: work=%v, expected %v, err=%v", orderID, ok, want, err)
		}
	}
	// The account does not belong to this order. A valid user response for
	// someone else must never be treated as an accessible link.
	user.TelegramID = 46
	for _, tc := range []struct{ id, age, expires string }{
		{"old", "73 hours", "10 days"},
		{"expired", "2 hours", "-1 hour"},
	} {
		exec(`INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,delivered,target)
 VALUES($1,$2,45,'{}',90000,'RUB','delivered',now()-$3::text::interval,now()+$4::text::interval)`, tc.id, id, tc.age, tc.expires)
		tick(tc.id, true)
		tick(tc.id, false)
	}
	exec(`INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,delivered,target,attempt)
 VALUES('current',$1,45,'{}',90000,'RUB','delivered',now()-interval '2 hours',now()+interval '1 day',9)`, id)
	tick("current", true)
	var deferred bool
	err := s.DB.QueryRowContext(ctx, `SELECT attempt=9 AND notice IS NULL AND retry BETWEEN now()+interval '14 minutes' AND now()+interval '15 minutes'
 FROM franchise_orders WHERE id='current'`).Scan(&deferred)
	if err != nil || !deferred || sent != 0 {
		t.Fatal("preflight spent the last send or missed the retry cap", err)
	}
	user.TelegramID = 45
	tick("current", true)
	tick("current", false)
	if sent != 1 {
		t.Fatal("Telegram send limit changed", sent)
	}
}
