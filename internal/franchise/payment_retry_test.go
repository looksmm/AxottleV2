package franchise

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2-sdk/botpoll"
)

// The provider accepted the invoice, but its response never arrived. Retries
// from Telegram and the storefront must use the original order throughout.
func TestFranchiseInvoiceReconciliation(t *testing.T) {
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
	vault, err := secretstore.New(db, strings.Repeat("x", 36))
	must(err)
	s := Service{DB: db, Vault: vault}
	must(s.Init(ctx))
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, q, args...)
		must(err)
	}
	pid, id := uid(), uid()
	host := "b" + id + ".example"
	plan := Plan{Name: "Standard", Kopecks: 100000, Days: 30, Devices: 3, Squads: []string{primary}}
	c := Config{
		Name: "Shop", Node: "n", Domain: host, Connection: "rw", External: external,
		Support: "https://support.example", Plans: []Plan{plan},
		Business: Business{Partner: "1234567", Rate: 5000, Hold: 7, MaxDiscount: 30, Promo: "NORD", PromoPercent: 10},
	}
	exec("INSERT INTO projects(id,name) VALUES($1,$1)", pid)
	defer func() {
		exec("DELETE FROM projects WHERE id=$1", pid)
		vault.Delete(context.Background(), merchantKey(id, "cardlink"))
		vault.Delete(context.Background(), botKey(id))
		lanes.Delete(id)
	}()
	exec(`INSERT INTO franchise_services(id,project_id,revision,draft,live,published,running,owner,lease_until)
 VALUES($1,$2,1,$3,$3,1,true,'lease',now()+interval '10 minutes')`, id, pid, Encode(c))
	exec("INSERT INTO franchise_claims(resource,service) VALUES ($1,$2)", "host:"+host, id)
	must(vault.Put(ctx, botKey(id), "franchise_telegram", []byte("123456:"+strings.Repeat("x", 36)), nil))
	shop := BusinessInput{ID: id, Project: pid, Revision: 1, Provider: "cardlink", Shop: "s" + id, Token: uid(), Enabled: true}
	previousBot, previousHTTP := callBot, billingHTTP
	defer func() { callBot, billingHTTP = previousBot, previousHTTP }()
	var messages, creates, reads int
	var code, order string
	callBot = func(_ context.Context, _, method string, payload, _ any) error {
		messages++
		body, _ := payload.(obj)
		if method != "sendMessage" || body["chat_id"] != int64(45) {
			t.Fatalf("unexpected Telegram delivery via %s", method)
		}
		markup, _ := body["reply_markup"].(obj)
		rows, _ := markup["inline_keyboard"].([][]obj)
		for _, row := range rows {
			for _, button := range row {
				link, _ := button["url"].(string)
				if token, ok := strings.CutPrefix(link, "https://"+host+"/shop#code="); ok {
					code = token
				}
			}
		}
		return nil
	}

	q := storeInput{Plan: planID(plan), Provider: shop.Provider, Promo: "nord"}
	replay := func(status string) {
		t.Helper()
		got, err := s.checkout(ctx, host, external, q, true)
		must(err)
		if got.Order != order || got.Status != status || got.Amount != 90000 || got.URL != "" || creates != 1 {
			t.Fatalf("expected original %s order, got %s, amount %d, creates %d", status, got.Status, got.Amount, creates)
		}
	}
	billID := "bill" + uid()
	billingHTTP = &http.Client{Transport: payTransport(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == "POST" && req.URL.Path == "/api/v1/bill/create":
			creates++
			order = req.FormValue("order_id")
			if creates != 1 || order == "" || req.FormValue("amount") != "900.00" || req.FormValue("currency_in") != "RUB" || req.FormValue("shop_id") != shop.Shop {
				t.Fatal("duplicate or inconsistent invoice request")
			}
			// A second click while the first request is still in flight.
			replay("creating")
			return nil, context.DeadlineExceeded
		case req.Method == "GET" && req.URL.Path == "/api/v1/bill/status" && req.URL.Query().Get("id") == billID:
			reads++
			// A success-shaped body must not settle an order during an outage.
			res, err := response(fmt.Sprintf(`{"id":"%s","type":"NORMAL","success":true,"order_id":"%s","amount":"900.00","currency_in":"RUB","status":"SUCCESS"}`, billID, order))
			if reads == 1 {
				res.StatusCode = http.StatusServiceUnavailable
			}
			return res, err
		default:
			t.Fatalf("unexpected provider request %s %s", req.Method, req.URL.Path)
			return nil, errProvider
		}
	})}

	must(s.BusinessChange(ctx, pid, "fixture", "merchant", shop))
	start := botpoll.Request{ID: id, Epoch: 1, Update: Encode(obj{"update_id": 17, "message": obj{
		"chat": obj{"id": 45, "type": "private"}, "from": obj{"id": 45}, "text": "/start",
	}})}
	must(s.Event(ctx, pid, "n", "lease", start))
	if code == "" || messages != 1 {
		t.Fatal("expected a single Telegram message with a payment link")
	}
	q.Code = code
	quote, err := s.checkout(ctx, host, external, q, false)
	must(err)
	if quote.Status != "quote" || quote.Amount != 90000 || creates != 0 {
		t.Fatal("expected a local quote with a 10% discount")
	}
	q.Amount = quote.Amount
	if _, err := s.checkout(ctx, host, external, q, true); !errors.Is(err, errProvider) {
		t.Fatalf("expected ambiguous provider error, got %v", err)
	}
	must(s.Event(ctx, pid, "n", "lease", start))
	if messages != 1 {
		t.Fatal("duplicate Telegram update replaced the payment link")
	}
	replay("review")

	recheck := func(reference string) error {
		return s.BusinessChange(ctx, pid, "fixture", "recheck", BusinessInput{
			ID: id, Project: pid, Revision: 2, Payment: order, Reference: reference,
		})
	}
	if err := recheck(""); !errors.Is(err, ErrConflict) {
		t.Fatalf("recheck without a bill ID: %v", err)
	}
	must(recheck(billID))
	if err := recheck("other"); !errors.Is(err, ErrConflict) {
		t.Fatalf("replacing attached bill ID: %v", err)
	}
	replay("invoiced")
	poll := func(expected int) {
		t.Helper()
		did, err := s.pollAmount(ctx)
		must(err)
		if !did || reads != expected {
			t.Fatalf("expected status check %d, got %d", expected, reads)
		}
	}
	poll(1)
	var retrying bool
	must(db.QueryRowContext(ctx, `SELECT status='invoiced' AND paid IS NULL AND charge IS NULL
 AND attempt=1 AND retry>checked_at AND poll_until IS NULL FROM franchise_orders WHERE id=$1`, order).Scan(&retrying))
	if !retrying {
		t.Fatal("503 must defer reconciliation without settling the payment")
	}
	replay("invoiced")
	// Simulate the end of the status-check cooldown without a real sleep.
	exec("UPDATE franchise_orders SET checked_at=now()-interval '16 seconds',retry=now()+interval '1 minute' WHERE id=$1", order)
	var payer owner
	payer.Service, payer.Chat = id, 45
	must(s.requestPaymentCheck(ctx, payer))
	poll(2)
	replay("paid")

	var orders int
	var settled bool
	must(db.QueryRowContext(ctx, `SELECT count(*), bool_and(o.id=$2 AND o.paid IS NOT NULL AND o.attempt=0
 AND o.charge=$3 AND o.currency='RUB' AND o.amount=90000 AND o.amount-x.share=50000
 AND x.gross=100000 AND x.discount=10000 AND x.share=40000 AND x.delay_days=7
 AND x.beneficiary=1234567 AND x.partner_funded AND x.used_promo AND x.promo_code='NORD')
 FROM franchise_orders o LEFT JOIN franchise_splits x ON x.order_id=o.id WHERE o.service=$1`,
		id, order, "cardlink:"+billID).Scan(&orders, &settled))
	if orders != 1 || !settled || reads != 2 || creates != 1 {
		t.Fatalf("orders %d, settled with original terms %v, creates %d, reads %d", orders, settled, creates, reads)
	}
	list, err := balances(ctx, db, id, 0)
	must(err)
	if len(list) != 0 {
		t.Fatal("an undelivered order credited the partner")
	}
}
