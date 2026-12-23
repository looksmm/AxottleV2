package franchise

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2-sdk/botpoll"
)

// Both workers take the next eligible order across all services. Give them a
// private schema so they cannot pick up another test's pending transaction.
func paidJourneyService(t *testing.T) Service {
	t.Helper()
	dsn := os.Getenv("TEST_FRANCHISE_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "paid_journey_" + uid()
	base := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { base.Close() })
	if _, err := base.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := base.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
	})
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { db.Close() })
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE projects (LIKE public.projects INCLUDING ALL);
 CREATE TABLE secrets (LIKE public.secrets INCLUDING ALL)`); err != nil {
		t.Fatal(err)
	}
	vault, err := secretstore.New(db, uid()+uid())
	if err != nil {
		t.Fatal(err)
	}
	s := Service{DB: db, Vault: vault}
	if err := s.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPaidTelegramOrderRecovery(t *testing.T) {
	paidTelegramOrder(t, false)
}

func TestPaidTelegramOrderReversal(t *testing.T) {
	paidTelegramOrder(t, true)
}

func paidTelegramOrder(t *testing.T, reverse bool) {
	t.Helper()
	s := paidJourneyService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := s.DB.ExecContext(ctx, q, args...)
		must(err)
	}
	check := func(q string, args ...any) {
		t.Helper()
		var ok bool
		must(s.DB.QueryRowContext(ctx, q, args...).Scan(&ok))
		if !ok {
			t.Fatal(q)
		}
	}
	const host = "shop.invalid"
	const partner, buyer int64 = 123, 45
	pid, id := uid(), uid()
	defer lanes.Delete(id)
	plan := Plan{Name: "Month", Days: 30, Kopecks: 100000, Devices: 3, Squads: []string{primary}}
	c := Config{Name: "Fixture", Node: "n", Domain: host, External: external, Connection: "rw", Plans: []Plan{plan},
		Business: Business{Partner: "123", Rate: 5000, Hold: 7, MaxDiscount: 30}}
	exec("INSERT INTO projects(id,name) VALUES($1,$1)", pid)
	exec(`INSERT INTO franchise_services(id,project_id,revision,draft,live,published,running,owner,lease_until)
 VALUES($1,$2,1,$3,$3,1,true,'lease',now()+interval '10 minutes')`, id, pid, Encode(c))
	exec("INSERT INTO franchise_claims(resource,service) VALUES ($1,$2),($3,$2)", "host:"+host, id, "external:"+external)
	must(s.Vault.Put(ctx, botKey(id), "franchise_telegram", []byte("123456:"+uid()), nil))
	// Drive the Telegram conversation through Event and its persisted outbox.
	// Capture the actual inline buttons, including the one-time confirmation.
	prevBot, prevBilling, prevRemote := callBot, billingHTTP, remoteClient
	defer func() { callBot, billingHTTP, remoteClient = prevBot, prevBilling, prevRemote }()
	billingHTTP = &http.Client{Transport: payTransport(func(*http.Request) (*http.Response, error) {
		t.Error("unexpected provider request before checkout")
		return nil, errProvider
	})}
	must(s.BusinessChange(ctx, pid, "fixture", "merchant", BusinessInput{ID: id, Project: pid, Revision: 1, Provider: "cardlink", Shop: "demo", Token: uid(), Enabled: true}))
	var last reply
	var sent, seq int
	callBot = func(_ context.Context, _, method string, payload, _ any) error {
		switch method {
		case "answerCallbackQuery":
			return nil
		case "sendMessage", "editMessageText":
			p := payload.(obj)
			last = reply{Chat: p["chat_id"].(int64), Text: p["text"].(string)}
			if markup, ok := p["reply_markup"].(obj); ok {
				last.Rows, _ = markup["inline_keyboard"].([][]obj)
			}
			sent++
		default:
			t.Errorf("unexpected Telegram method %s", method)
		}
		return nil
	}
	send := func(chat int64, text string) botpoll.Request {
		t.Helper()
		before := sent
		seq++
		from := obj{"id": chat}
		room := obj{"id": chat, "type": "private"}
		u := obj{"update_id": seq}
		if strings.HasPrefix(text, "fp:") {
			u["callback_query"] = obj{"id": uid(), "from": from, "data": text, "message": obj{"message_id": 51, "chat": room}}
		} else {
			u["message"] = obj{"from": from, "chat": room, "text": text}
		}
		req := botpoll.Request{ID: id, Epoch: 1, Update: Encode(u)}
		for range 2 {
			must(s.Event(ctx, pid, "n", "lease", req))
		}
		if sent != before+1 || last.Chat != chat {
			t.Fatal("missing, duplicate or misdirected Telegram reply", seq, sent)
		}
		return req
	}
	button := func(field, prefix string) string {
		t.Helper()
		for _, row := range last.Rows {
			for _, key := range row {
				if value, _ := key[field].(string); strings.HasPrefix(value, prefix) {
					return value
				}
			}
		}
		t.Fatal("missing Telegram button", field)
		return ""
	}
	send(partner, "/partner")
	send(partner, button("callback_data", "fp:new"))
	send(partner, "sale10")
	send(partner, "10%")
	if !strings.Contains(last.Text, "Платформе 500,00 ₽") || !strings.Contains(last.Text, "Вам 400,00 ₽") {
		t.Fatal("wrong promo preview")
	}
	send(partner, button("callback_data", "fp:ok:"))
	send(78, "/start")
	start := send(buyer, "/start ref_78")
	const prefix = "https://" + host + "/shop#code="
	q := storeInput{Code: strings.TrimPrefix(button("url", prefix), prefix), Plan: planID(plan), Provider: "cardlink", Promo: "sale10"}

	// A temporary outage during status lookup must leave the single bill open.
	var orderID string
	var creates, checks int
	started, release := make(chan struct{}), make(chan struct{})
	type slowCheck struct{}
	billingHTTP = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v1/bill/create":
			creates++
			orderID = r.FormValue("order_id")
			if creates != 1 || orderID == "" || r.FormValue("amount") != "900.00" || r.FormValue("currency_in") != "RUB" || r.FormValue("shop_id") != "demo" {
				t.Fatal("wrong or duplicate invoice")
			}
			return response(`{"success":true,"bill_id":"bill1","link_page_url":"https://pay.invalid/bill1"}`)
		case "GET /api/v1/bill/status":
			if r.URL.Query().Get("id") != "bill1" {
				t.Error("unexpected bill identifier")
				return nil, errProvider
			}
			success := fmt.Sprintf(`{"success":true,"type":"NORMAL","id":"bill1","order_id":"%s","status":"SUCCESS","amount":"900.00","currency_in":"RUB"}`, orderID)
			if r.Context().Value(slowCheck{}) != nil {
				close(started)
				select {
				case <-release:
					return response(success)
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			}
			checks++
			if checks > 2 {
				t.Fatal("unexpected reconciliation")
			}
			res, err := response(success)
			if checks == 1 {
				if reverse {
					// The response ended while the gateway was still writing.
					res.ContentLength = int64(len(success) + 1)
				} else {
					res.StatusCode = http.StatusServiceUnavailable
				}
			}
			return res, err
		default:
			return nil, fmt.Errorf("unexpected provider endpoint")
		}
	})}
	preview, err := s.checkout(ctx, host, external, q, false)
	must(err)
	if preview.Status != "quote" || preview.Amount != 90000 || creates != 0 {
		t.Fatal("incorrect quote")
	}
	q.Amount = preview.Amount
	form := url.Values{"action": {"invoice"}, "amount": {"90000"}, "plan": {q.Plan}, "code": {q.Code}, "provider": {q.Provider}, "promo": {q.Promo}}
	for range 2 {
		r := httptest.NewRequestWithContext(ctx, "POST", "/franchise-store/shop", strings.NewReader(form.Encode()))
		r.Header.Set("X-Subscription-Host", host)
		r.Header.Set("X-Subscription-Squad", external)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.Store(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `href="https://pay.invalid/bill1"`) || creates != 1 {
			t.Fatal("checkout failed or repeated the bill")
		}
	}
	work := func(fn func(context.Context) (bool, error), want bool) {
		t.Helper()
		got, err := fn(ctx)
		must(err)
		if got != want {
			t.Fatalf("worker picked work=%v, expected %v", got, want)
		}
	}
	retry := func() { exec("UPDATE franchise_orders SET retry=now() WHERE id=$1", orderID) }
	retry()
	work(s.pollAmount, true)
	check(`SELECT status='invoiced' AND paid IS NULL AND charge IS NULL AND attempt=1 AND retry>checked_at FROM franchise_orders WHERE id=$1`, orderID)
	work(s.next, false)
	// Cardlink is polled. Simulate a stalled reader whose lease expires while
	// a second worker confirms the same payment and delivers the subscription.
	done := make(chan error, 1)
	if reverse {
		retry()
		go func() {
			ok, err := s.pollAmount(context.WithValue(ctx, slowCheck{}, true))
			if !ok && err == nil {
				err = fmt.Errorf("delayed poll did not claim the invoice")
			}
			done <- err
		}()
		select {
		case <-started:
		case err := <-done:
			t.Fatal("delayed poll stopped before provider request", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		exec("UPDATE franchise_orders SET poll_until=now() WHERE id=$1", orderID)
	}
	retry()
	work(s.pollAmount, true)
	work(s.pollAmount, false)
	check(`SELECT o.status='paid' AND o.chat=45 AND o.charge='cardlink:bill1' AND o.currency='RUB'
 AND o.amount=90000 AND o.amount-x.share=50000 AND x.gross=100000 AND x.share=40000 AND x.discount=10000
 AND x.beneficiary=123 AND x.basis_points=5000 AND x.delay_days=7 AND x.partner_funded AND x.used_promo AND x.promo_code='SALE10'
 FROM franchise_orders o JOIN franchise_splits x ON x.order_id=o.id AND x.service=o.service WHERE o.id=$1`, orderID)

	// Remnawave creates the account, then loses both the POST reply and
	// the immediate confirmation read. A new worker must reuse the persisted
	// absolute deadline rather than extending the subscription again.
	s.Resolve = func(_ context.Context, project, connection string) (string, string, string, error) {
		if project != pid || connection != "rw" {
			return "", "", "", ErrAccess
		}
		return "rw", "https://rw.invalid", "fixture", nil
	}
	var remoteUser account
	var writes, confirmFailures int
	recovered := false
	remoteClient = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		respond := func(code int, v obj) (*http.Response, error) {
			res, e := response(string(Encode(v)))
			res.StatusCode = code
			return res, e
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/internal-squads":
			return respond(200, obj{"response": obj{"internalSquads": []Option{{ID: primary}}}})
		case "GET /api/external-squads":
			return respond(200, obj{"response": obj{"externalSquads": []Option{{ID: external}}}})
		case "GET /api/users/by-username/" + userName(id, buyer, "main"):
			if remoteUser.ID == 0 {
				return respond(404, obj{"errorCode": "A063"})
			}
			if !recovered {
				confirmFailures++
				if reverse {
					// A partial response must not credit the partner.
					res, err := respond(200, obj{"response": remoteUser})
					res.ContentLength = int64(len(Encode(obj{"response": remoteUser})) + 1)
					return res, err
				}
				return respond(503, obj{})
			}
			return respond(200, obj{"response": remoteUser})
		case "POST /api/users":
			writes++
			var in struct {
				Username, ExternalSquadUUID, Status string
				TelegramID                          int64
				HWIDDeviceLimit                     int
				ExpireAt                            time.Time
				ActiveInternalSquads                []string
			}
			if writes != 1 || json.NewDecoder(r.Body).Decode(&in) != nil || in.Username != userName(id, buyer, "main") ||
				in.Status != "ACTIVE" || in.TelegramID != buyer || in.ExternalSquadUUID != external || in.HWIDDeviceLimit != 3 ||
				len(in.ActiveInternalSquads) != 1 || in.ActiveInternalSquads[0] != primary {
				t.Error("duplicate or misdirected Remnawave write")
				return respond(400, obj{})
			}
			check(`SELECT status='paid' AND target=$2 AND target-paid BETWEEN interval '29 days 23 hours'
 AND interval '30 days 1 hour' FROM franchise_orders WHERE id=$1`, orderID, in.ExpireAt)
			remoteUser = account{ID: 91, TelegramID: buyer, Username: in.Username, ExternalSquadUUID: external, ShortUUID: "issued",
				Status: "ACTIVE", ExpireAt: in.ExpireAt, HWIDDeviceLimit: 3, ActiveInternalSquads: []Option{{ID: primary}}}
			return respond(503, obj{})
		default:
			t.Errorf("unexpected Remnawave operation %s %s", r.Method, r.URL.Path)
			return respond(400, obj{})
		}
	})}
	work(s.next, true)
	check(`SELECT status='paid' AND paid IS NOT NULL AND delivered IS NULL AND notice IS NULL
 AND attempt=1 AND retry>now() AND target=$2 AND NOT EXISTS(SELECT FROM franchise_access)
 FROM franchise_orders WHERE id=$1`, orderID, remoteUser.ExpireAt)
	ledger, err := balances(ctx, s.DB, id, 0)
	must(err)
	if len(ledger) != 0 || sent != seq || writes != 1 || confirmFailures != 1 {
		t.Fatal("unconfirmed access was credited or announced")
	}
	work(s.next, false)
	recovered = true
	retry()
	worker := Service{DB: s.DB, Vault: s.Vault, Resolve: s.Resolve}
	work(worker.next, true)
	check(`SELECT o.status='delivered' AND o.target=$2 AND o.attempt=0 AND o.delivered IS NOT NULL
 AND o.notice IS NULL AND a.remote_id=91 AND a.expires=o.target AND a.slot='main'
 FROM franchise_orders o JOIN franchise_access a USING(service,chat) WHERE o.id=$1`, orderID, remoteUser.ExpireAt)
	again, err := s.checkout(ctx, host, external, q, true)
	must(err)
	if again.Order != orderID || again.Status != "delivered" || again.Amount != 90000 || again.URL != "" {
		t.Fatal("duplicate checkout did not resolve to the original order")
	}
	work(worker.next, true)
	must(s.Event(ctx, pid, "n", "lease", start))
	work(worker.next, false)
	work(worker.pollAmount, false)
	if creates != 1 || checks != 2 || writes != 1 || sent != seq+1 || last.Chat != buyer ||
		!strings.Contains(last.Text, "https://"+host+"/issued") || strings.Count(last.Text, "Оплата подтверждена · 900,00 ₽") != 1 {
		t.Fatalf("bills=%d checks=%d remote writes=%d notifications=%d", creates, checks, writes, sent-seq)
	}
	check(`SELECT (SELECT count(*) FROM franchise_orders)=1 AND (SELECT count(*) FROM franchise_splits)=1
 AND (SELECT count(*) FROM franchise_access)=1 AND notice IS NOT NULL AND target=$2
 FROM franchise_orders WHERE id=$1`, orderID, remoteUser.ExpireAt)
	check(`SELECT recipient=78 AND credit=9000 AND days=5 FROM (`+referralLedger+`) l WHERE order_id=$1`, orderID)

	var paid time.Time
	must(s.DB.QueryRowContext(ctx, "SELECT paid FROM franchise_orders WHERE id=$1", orderID).Scan(&paid))
	ledger, err = balances(ctx, s.DB, id, 0)
	must(err)
	if len(ledger) != 1 || ledger[0].Beneficiary != "123" || ledger[0].Currency != "RUB" ||
		ledger[0].Earned != 40000 || ledger[0].Waiting != 40000 || ledger[0].Available != 0 ||
		ledger[0].Next == nil || !ledger[0].Next.Equal(paid.Add(7*24*time.Hour)) {
		t.Fatal("wrong credit or hold after delayed fulfilment", ledger)
	}
	if reverse {
		close(release)
		must(<-done)
		work(worker.pollAmount, false)
		work(worker.next, false)
		check(`SELECT status='delivered' AND charge='cardlink:bill1' AND paid=$2 AND target=$3 AND notice IS NOT NULL
 FROM franchise_orders WHERE id=$1`, orderID, paid, remoteUser.ExpireAt)
		send(partner, "fp:funds")
		if strings.Contains(string(Encode(last.Rows)), "fp:withdraw:RUB") || !strings.Contains(last.Text, "Ожидает · 400,00 ₽") {
			t.Fatal("partner can withdraw before release or duplicate payment changed earnings")
		}
	}
	// Advance only the payment timestamp. Delivery is still recent.
	exec("UPDATE franchise_orders SET paid=now()-interval '168 hours' WHERE id=$1", orderID)
	ledger, err = balances(ctx, s.DB, id, 0)
	must(err)
	if len(ledger) != 1 || ledger[0] != (Balance{Beneficiary: "123", Currency: "RUB", Earned: 40000, Available: 40000}) {
		t.Fatal("partner credit did not mature exactly once from payment", ledger)
	}
	if reverse {
		verifyReversals(t, ctx, s, pid, id, orderID, func(action string) reply {
			send(partner, action)
			return last
		}, button)
		check(`SELECT credit=0 FROM (`+referralLedger+`) l WHERE order_id=$1`, orderID)
		work(worker.dispatchNotice, true)
		work(worker.dispatchNotice, false)
		work(worker.pollAmount, false)
		work(worker.next, false)
		if creates != 1 || writes != 1 || sent != seq+1 {
			t.Fatal("duplicate invoice, access or message after return")
		}
	}
}

func verifyReversals(t *testing.T, ctx context.Context, s Service, pid, id, orderID string, send func(string) reply, button func(string, string) string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	withdraw := func(want string) string {
		t.Helper()
		send("fp:funds")
		send(button("callback_data", "fp:withdraw:RUB"))
		last := send("@fixture_partner")
		if !strings.Contains(last.Text, "Сумма · "+want) {
			t.Fatal("incorrect withdrawal preview", want)
		}
		return button("callback_data", "fp:ok:")
	}
	change := func(action, payment, reference string, amount int64) error {
		return s.BusinessChange(ctx, pid, "fixture", action, BusinessInput{
			ID: id, Project: pid, Revision: 2, Payment: payment, Reference: reference, Amount: amount,
		})
	}
	assertBalance := func(net, earned, reserved, paid int64) Summary {
		t.Helper()
		got, err := s.Summary(ctx, pid, id)
		must(err)
		want := Balance{Beneficiary: "123", Currency: "RUB", Earned: earned, Reserved: reserved, Paid: paid, Available: earned - reserved - paid}
		if got.RUB != net || len(got.Balances) != 1 || got.Balances[0] != want {
			t.Fatalf("net %d, balances %+v, want %d and %+v", got.RUB, got.Balances, net, want)
		}
		return got
	}
	// Reverse one quarter of the payment after the partner saw the full sum.
	// The original 400 ₽ share falls proportionally to 300 ₽.
	stale := withdraw("400,00 ₽")
	must(change("reverse", orderID, "part", 22500))
	var credit int64
	must(s.DB.QueryRowContext(ctx, `SELECT credit FROM (`+referralLedger+`) l WHERE order_id=$1`, orderID).Scan(&credit))
	if credit != 6750 {
		t.Fatal("incorrect credit after partial reversal", credit)
	}
	if change("reverse", orderID, "part", 22500) == nil || change("reverse", orderID, "too-much", 67501) == nil {
		t.Fatal("accepted replay or excessive reversal")
	}
	send(stale)
	if got := assertBalance(67500, 30000, 0, 0); len(got.Payouts) != 0 {
		t.Fatal("stale confirmation reserved a payout")
	}
	valid := withdraw("300,00 ₽")
	send(valid)
	send(valid)
	got := assertBalance(67500, 30000, 30000, 0)
	if got.Pending != 1 || len(got.Payouts) != 1 || got.Payouts[0].Amount != 30000 || got.Payouts[0].Contact != "@fixture_partner" {
		t.Fatal("duplicate or misdirected partner request")
	}
	request := got.Payouts[0].ID
	must(change("settle", request, "", 0))
	if change("settle", request, "", 0) != ErrConflict {
		t.Fatal("payout settled twice")
	}
	assertBalance(67500, 30000, 0, 30000)
	// A full return after manual settlement is partner debt. The payment
	// cannot be credited again or turn into another withdrawal.
	must(change("reverse", orderID, "rest", 67500))
	send("fp:withdraw:RUB")
	send(valid)
	if got := assertBalance(0, 0, 0, 30000); len(got.Payouts) != 1 || got.Pending != 0 || got.Payouts[0].State != "paid" {
		t.Fatal("replayed withdrawal after return changed the settled payout")
	}
	last := send("fp:funds")
	if strings.Contains(string(Encode(last.Rows)), "fp:withdraw:RUB") || !strings.Contains(last.Text, "Долг · 300,00 ₽") {
		t.Fatal("wrong partner debt or withdrawal offered after full return")
	}
	report, err := s.Report(ctx, pid, id)
	must(err)
	if len(report.Orders) != 1 || report.Orders[0].Returned != 90000 || report.Orders[0].Amount != 90000 {
		t.Fatal("wrong total returned in payment history")
	}
}
