package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
)

type payTransport func(*http.Request) (*http.Response, error)

func (fn payTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }
func response(v string) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(v)), Header: make(http.Header)}, nil
}
func TestProviderContract(t *testing.T) {
	old := billingHTTP
	defer func() { billingHTTP = old }()
	for _, p := range []string{"cardlink", "rollypay", "cryptobot"} {
		t.Run(p, func(t *testing.T) {
			m := merchant{p, "fake-test-token", "shop"}
			b := bill{"order", 45005, "1234"}
			stage := 0
			billingHTTP = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Scheme != "https" || strings.Contains(r.URL.String(), m.token) {
					t.Fatal("unsafe request")
				}
				if r.Method == "GET" {
					switch r.URL.Path {
					case "/api/v1/bill/search":
						if r.URL.Query().Get("shop_id") != "shop" {
							t.Fatal("wrong store")
						}
						return response(`{"success":true,"data":[]}`)
					case "/api/v1/payments":
						return response(`{"items":[],"total":0}`)
					case "/api/getMe":
						return response(`{"ok":true,"result":{"app_id":181}}`)
					}
				}
				create := r.Method == "POST"
				amount := "450.05"
				order := b.ID
				if stage == 1 {
					amount = "450.00"
				}
				if stage == 2 {
					order = "another"
				}
				if stage == 3 {
					amount = "450.051"
				}
				if create && p != "cardlink" {
					var data obj
					if json.NewDecoder(r.Body).Decode(&data) != nil || data["amount"] != "450.05" {
						t.Fatal("json amount")
					}
				}
				switch p {
				case "cardlink":
					if r.Header.Get("Authorization") != "Bearer "+m.token || r.URL.Host != "cardlink.link" {
						t.Fatal("cardlink auth")
					}
					if create {
						if r.FormValue("amount") != "450.05" || r.FormValue("shop_id") != "shop" || r.FormValue("order_id") != b.ID {
							t.Fatal("cardlink form")
						}
						return response(`{"success":"true","bill_id":"1234","link_page_url":"https://cardlink.link/pay"}`)
					}
					return response(fmt.Sprintf(`{"success":true,"id":"1234","status":"SUCCESS","type":"NORMAL","currency_in":"RUB","amount":%s,"order_id":"%s"}`, amount, order))
				case "rollypay":
					if r.Header.Get("X-API-Key") != m.token || r.Header.Get("X-Nonce") == "" || r.URL.Host != "rollypay.io" {
						t.Fatal("rollypay auth")
					}
					return response(fmt.Sprintf(`{"payment_id":"1234","pay_url":"https://pay.rollypay.io/o","status":"paid","payment_currency":"RUB","order_id":"%s","amount":"%s"}`, order, amount))
				default:
					if r.Header.Get("Crypto-Pay-API-Token") != m.token || r.URL.Host != "pay.crypt.bot" {
						t.Fatal("cryptopay auth")
					}
					if create {
						return response(`{"ok":true,"result":{"invoice_id":1234,"bot_invoice_url":"https://t.me/CryptoBot"}}`)
					}
					return response(fmt.Sprintf(`{"ok":true,"result":{"items":[{"invoice_id":1234,"status":"paid","currency_type":"fiat","fiat":"RUB","payload":"%s","amount":"%s"}]}}`, order, amount))
				}
			})}
			if err := m.probe(t.Context()); err != nil {
				t.Fatal(err)
			}
			in, err := m.create(t.Context(), b)
			if err != nil || in.ID != b.External {
				t.Fatal(in, err)
			}
			for stage = 0; stage < 4; stage++ {
				state, err := m.check(t.Context(), b)
				if (stage == 0) != (err == nil && state == "paid") {
					t.Fatal(stage, state, err)
				}
			}
		})
	}
}
func TestFranchiseWebOnlyPlan(t *testing.T) {
	c := Config{Name: "Example", Domain: "sub.example.org", Node: "n", External: external, Support: "https://support.example.org", Connection: "rw", Plans: []Plan{{Name: "Website", Kopecks: 50000, Devices: 2, Days: 30, Squads: []string{primary}}}}
	if !c.offersWeb() || c.validate(true) != nil {
		t.Fatal("web-only tariff", c.validate(true))
	}
	c.Plans[0].Kopecks = 0
	if c.validate(true) == nil {
		t.Fatal("published paid plan with no price")
	}
	c.Plans[0].Stars = 15
	if c.offersWeb() || c.validate(true) == nil {
		t.Fatal("Stars-only tariff")
	}
}

func TestFranchiseBilling(t *testing.T) {
	dsn := os.Getenv("TEST_FRANCHISE_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated engine schema")
	}
	ctx := t.Context()
	db, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	db.SetMaxOpenConns(8)
	vault, e := secretstore.New(db, strings.Repeat("x", 36))
	if e != nil {
		t.Fatal(e)
	}
	s := Service{DB: db, Vault: vault}
	if e = s.Init(ctx); e != nil {
		t.Fatal(e)
	}
	pid, id, other := uid(), uid(), uid()
	host := "b" + id + ".example"
	var code string
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := db.ExecContext(ctx, q, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec("INSERT INTO projects(id,name) VALUES($1,$2)", pid, pid)
	defer func() {
		exec("DELETE FROM franchise_reversals WHERE order_id IN (SELECT id FROM franchise_orders WHERE service=$1)", id)
		exec("DELETE FROM franchise_payouts WHERE service=$1", id)
		exec("DELETE FROM franchise_services WHERE project_id=$1", pid)
		exec("DELETE FROM projects WHERE id=$1", pid)
		vault.Delete(context.Background(), merchantKey(id, "cardlink"))
	}()
	rate := 3000
	plan := Plan{PartnerRate: &rate, Name: "Standard", Kopecks: 50000, Stars: 100, Days: 30, Devices: 3, Squads: []string{primary}}
	c := Config{Name: "Nordline", Connection: "rw", Plans: []Plan{plan}, External: external, Domain: host, Support: "https://support.example", Business: Business{Theme: "north", Partner: "1234567", Rate: 500, MaxDiscount: 15, PromoPercent: 10, Promo: "NORD", PromoUses: 1, Floor: 40000, Budget: 5000}}
	for _, x := range []string{id, other} {
		exec(`INSERT INTO franchise_services(id,project_id,revision,draft,live,published,running) VALUES($1,$2,1,$3,$3,1,true)`, x, pid, Encode(c))
	}
	exec(`INSERT INTO franchise_claims(resource,service) VALUES ($1,$2),($3,$2)`, "host:"+host, id, "external:"+external)
	exec(`INSERT INTO franchise_clients(service,chat) VALUES($1,45)`, id)

	input := BusinessInput{ID: id, Project: pid, Revision: 1, Provider: "cardlink", Shop: "s" + id, Token: uid(), Enabled: true}
	do := func(action string, in BusinessInput) error { return s.BusinessChange(ctx, pid, "admin", action, in) }
	if err := do("merchant", input); err != nil {
		t.Fatal(err)
	}
	start := func() string {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		var u update
		if err = json.Unmarshal(Encode(obj{"message": obj{"chat": obj{"id": 45, "type": "private"}, "from": obj{"id": 45}, "text": "/start"}}), &u); err != nil {
			t.Fatal(err)
		}
		m, err := s.process(ctx, tx, id, "test", c, u)
		if err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
		for _, row := range m.Rows {
			for _, b := range row {
				if b["callback_data"] == "buy" {
					t.Fatal("payment requires extra command")
				}
				link, _ := b["url"].(string)
				if token, ok := strings.CutPrefix(link, "https://"+host+"/shop#code="); ok {
					return token
				}
			}
		}
		t.Fatal("no payment link")
		return ""
	}
	code = start()
	if _, err := s.linkDetails(ctx, host, external, code); err != nil {
		t.Fatal(err)
	}
	if _, err := s.paymentDigest("other."+host, code); err == nil {
		t.Fatal("wrong tenant")
	}
	tamper := []byte(code)
	tamper[0] ^= 1
	if _, err := s.paymentDigest(host, string(tamper)); err == nil {
		t.Fatal("modified link")
	}
	exec(`UPDATE franchise_store_sessions SET expires=now()-interval '1 minute' WHERE service=$1`, id)
	if _, err := s.linkDetails(ctx, host, external, code); err == nil {
		t.Fatal("expired link")
	}
	code = start()
	dup := input
	dup.ID = other
	dup.Shop = "another"
	if do("merchant", dup) == nil {
		t.Fatal("shared token accepted")
	}
	dup.Provider, dup.Shop = "rollypay", ""
	if do("merchant", dup) == nil {
		t.Fatal("cross-provider token reuse accepted")
	}
	dup.Provider, dup.Shop, dup.Token = "cardlink", input.Shop, uid()
	if do("merchant", dup) == nil {
		t.Fatal("shared Cardlink shop accepted")
	}
	summary, e := s.Summary(ctx, pid, id)
	if e != nil || len(summary.Merchants) != 1 || strings.Contains(string(Encode(summary)), input.Token) {
		t.Fatal("merchant summary", e)
	}
	if _, e = s.Summary(ctx, uid(), id); e == nil {
		t.Fatal("cross-project read")
	}
	r := httptest.NewRequest("GET", "/franchise-store/shop", nil)
	r.Header.Set("X-Subscription-Host", host)
	r.Header.Set("X-Subscription-Squad", external)
	rec := httptest.NewRecorder()
	s.Store(rec, r)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "Standard") || !strings.Contains(rec.Body.String(), "payment-entry") || strings.Contains(rec.Body.String(), input.Token) {
		t.Fatal("public storefront", rec.Code)
	}
	priorHost := "previous." + host
	exec(`INSERT INTO franchise_claims(resource,service) VALUES ($1,$2)`, "host:"+priorHost, id)
	if v, err := s.site(ctx, priorHost, external, true); err != nil || v.Name != c.Name || len(v.Methods) != 0 || len(v.Plans) != 0 {
		t.Fatal("previous domain failed", err)
	}
	if _, err := s.site(ctx, priorHost, external, false); err == nil {
		t.Fatal("shop on retired domain")
	}
	if _, err := s.site(ctx, "unassigned."+host, external, true); err == nil {
		t.Fatal("unclaimed domain")
	}
	old := billingHTTP
	defer func() { billingHTTP = old }()
	var posts atomic.Int32
	var orderID string
	billingHTTP = &http.Client{Transport: payTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method == "POST" {
			posts.Add(1)
			orderID = req.FormValue("order_id")
			return response(`{"success":true,"bill_id":"bill1","link_page_url":"https://cardlink.link/pay"}`)
		}
		return response(fmt.Sprintf(`{"id":"bill1","type":"NORMAL","success":true,"order_id":"%s","amount":"450.00","currency_in":"RUB","status":"SUCCESS"}`, orderID))
	})}
	qtx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer qtx.Rollback()
	for _, tc := range []struct {
		pc        int
		until     string
		want      int64
		usesPromo bool
	}{
		{10, "2099-12-01", 45000, false}, {5, "2099-12-01", 45000, true}, {12, "2099-12-01", 44000, false}, {14, "2001-12-01", 45000, true},
	} {
		b := c.Business
		b.Personal = []PersonalDiscount{{Chat: "45", Until: tc.until, Percent: tc.pc}}
		b.Budget = 10000
		price, promo, e := quote(ctx, qtx, id, 45, b, plan, "nord")
		if e != nil || price != tc.want || promo != tc.usesPromo {
			t.Fatal(tc, price, promo, e)
		}
	}
	qtx.Rollback()
	q := storeInput{Code: code, Plan: planID(plan), Provider: "cardlink", Promo: "NORD", Amount: 10}
	if _, err := s.checkout(ctx, host, external, q, true); err == nil {
		t.Fatal("client price accepted")
	}
	if _, err := s.checkout(ctx, host, primary, q, false); err == nil {
		t.Fatal("wrong squad")
	}
	offer, e := s.checkout(ctx, host, external, q, false)
	if e != nil || offer.Amount != 45000 {
		t.Fatal(offer, e)
	}
	q.Amount = offer.Amount
	web := httptest.NewServer(http.HandlerFunc(s.Store))
	defer web.Close()
	g := gate{store: web.URL, domains: map[string]string{host: external}}
	form := url.Values{"code": {code}, "provider": {q.Provider}, "plan": {q.Plan}, "action": {"quote"}, "promo": {q.Promo}}
	post := func(origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "https://"+host+"/shop", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, req)
		return rec
	}
	if got := post("https://other.example"); got.Code != http.StatusForbidden {
		t.Fatal("cross-origin checkout", got.Code)
	}
	t.Run("link restricts quotes and invoices to its plan", func(t *testing.T) {
		second := plan
		second.Name = "Alternative"
		digest, err := s.paymentDigest(host, code)
		if err != nil {
			t.Fatal(err)
		}
		exec("UPDATE franchise_services SET live=jsonb_set(live,'{Plans}',$2::jsonb) WHERE id=$1", id, Encode([]Plan{plan, second}))
		defer exec("UPDATE franchise_services SET live=jsonb_set(live,'{Plans}',$2::jsonb) WHERE id=$1", id, Encode(c.Plans))
		exec("UPDATE franchise_store_sessions SET plan_id=$2 WHERE service=$1 AND digest=$3", id, q.Plan, digest)
		defer exec("UPDATE franchise_store_sessions SET plan_id='' WHERE service=$1 AND digest=$2", id, digest)
		form.Set("plan", planID(second))
		form.Set("amount", "45000")
		defer form.Del("amount")
		defer form.Set("action", "quote")
		defer form.Set("plan", q.Plan)
		defer form.Set("promo", q.Promo)
		for _, action := range []string{"quote", "invoice"} {
			form.Set("action", action)
			if got := post("https://" + host); got.Code != 200 || !strings.Contains(got.Body.String(), "Ссылка недоступна") || posts.Load() != 0 {
				t.Fatal("link allowed a different plan", action, got.Code)
			}
		}
		form.Set("plan", q.Plan)
		form.Set("promo", "NOT_A_PROMO")
		got := post("https://" + host)
		if body := got.Body.String(); !strings.Contains(body, errLimit.Error()) || !strings.Contains(body, plan.Name) ||
			strings.Contains(body, second.Name) || posts.Load() != 0 {
			t.Fatal("retry form lost the plan restriction")
		}
	})
	if got := post("https://" + host); got.Code != 200 || !strings.Contains(got.Body.String(), "450,00 ₽") || posts.Load() != 0 {
		t.Fatal("quote on site", got.Code)
	}
	form.Set("action", "invoice")
	form.Set("amount", "45000")
	if got := post("https://" + host); got.Code != 200 || !strings.Contains(got.Body.String(), "https://cardlink.link/pay") || strings.Contains(got.Body.String(), code) {
		t.Fatal("invoice via gateway", got.Code)
	}
	for range 2 {
		out, err := s.checkout(ctx, host, external, q, true)
		if err != nil || out.Status != "invoiced" || out.Order != orderID {
			t.Fatal("checkout", out, err)
		}
	}
	if posts.Load() != 1 {
		t.Fatal("duplicate external charge")
	}
	altered := q
	altered.Plan = "wrong"
	if _, err := s.checkout(ctx, host, external, altered, true); err == nil {
		t.Fatal("changed plan on replay")
	}
	q.Code = start()
	if _, err := s.checkout(ctx, host, external, q, true); err != errLimit {
		t.Fatal("promo double spend", err)
	}
	input.Revision = 2
	input.Token = uid()
	if do("merchant", input) == nil {
		t.Fatal("credential replaced despite unresolved bill")
	}
	exec(`UPDATE franchise_orders SET retry=now() WHERE id=$1`, orderID)
	if ok, err := s.pollAmount(ctx); !ok || err != nil {
		t.Fatal("poll", err)
	}
	var status string
	if db.QueryRowContext(ctx, "SELECT status FROM franchise_orders WHERE id=$1", orderID).Scan(&status) != nil || status != "paid" {
		t.Fatal(status)
	}
	if x, err := balances(ctx, db, id, 0); err != nil || len(x) != 0 {
		t.Fatal("credited before delivery", x, err)
	}
	// End-to-end fulfilment through the normal Remnawave worker. A lost
	// response to the user creation still issues exactly one subscription.
	var user atomic.Pointer[account]
	var created atomic.Int32
	rw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res := func(v any) { json.NewEncoder(w).Encode(obj{"response": v}) }
		switch r.URL.Path {
		case "/api/internal-squads":
			res(obj{"internalSquads": []Option{{ID: primary, Name: "base"}}})
		case "/api/external-squads":
			res(obj{"externalSquads": []Option{{ID: external, Name: "brand"}}})
		case "/api/users":
			var u account
			var raw struct {
				Username             string
				TelegramID           int64
				ExternalSquadUUID    string
				ExpireAt             time.Time
				HWIDDeviceLimit      int
				ActiveInternalSquads []string
			}
			if json.NewDecoder(r.Body).Decode(&raw) != nil || raw.TelegramID != 45 || raw.Username != userName(id, 45, "main") || raw.ExternalSquadUUID != external || len(raw.ActiveInternalSquads) != 1 || raw.ActiveInternalSquads[0] != primary {
				t.Error("foreign customer or group")
				w.WriteHeader(400)
				return
			}
			u = account{ID: 1, Username: raw.Username, Status: "ACTIVE", TelegramID: raw.TelegramID, ExternalSquadUUID: raw.ExternalSquadUUID, ShortUUID: "issued", HWIDDeviceLimit: raw.HWIDDeviceLimit, ExpireAt: raw.ExpireAt, ActiveInternalSquads: []Option{{ID: primary}}}
			created.Add(1)
			user.Store(&u)
			w.WriteHeader(503)
		default:
			if a := user.Load(); a != nil && r.URL.Path == "/api/users/by-username/"+a.Username {
				res(a)
				return
			}
			w.WriteHeader(404)
			fmt.Fprint(w, `{"errorCode":"A063"}`)
		}
	}))
	defer rw.Close()
	s.Resolve = func(context.Context, string, string) (string, string, string, error) {
		return "rw", rw.URL, "stub", nil
	}
	if ok, err := s.next(ctx); err != nil || !ok {
		t.Fatal("delivery", ok, err)
	}
	if db.QueryRowContext(ctx, "SELECT status FROM franchise_orders WHERE id=$1", orderID).Scan(&status) != nil || status != "delivered" || created.Load() != 1 || link(*user.Load(), c) != "https://"+host+"/issued" {
		t.Fatal("subscription", status, created.Load())
	}
	summary, e = s.Summary(ctx, pid, id)
	if e != nil || summary.Active != 1 || summary.FirstOrders != 1 || len(summary.Balances) != 1 || summary.Balances[0].Earned != 10000 {
		t.Fatal("fulfilment and commission", summary, e)
	}

	input.Beneficiary = c.Business.Partner
	input.Amount = 9000
	input.Currency = "RUB"
	input.Reference = "test"
	results := make(chan error, 2)
	for _, key := range []string{"one", "two"} {
		v := input
		v.Reference = key
		go func() { results <- do("reserve", v) }()
	}
	if a, b := <-results, <-results; (a == nil) == (b == nil) {
		t.Fatal("reserve race", a, b)
	}
	summary, e = s.Summary(ctx, pid, id)
	if e != nil || len(summary.Payouts) != 1 || summary.Balances[0].Available != 1000 {
		t.Fatal("summary", summary, e)
	}
	input.Payment = summary.Payouts[0].ID
	if do("settle", input) != nil || do("settle", input) == nil {
		t.Fatal("double settlement")
	}
	input.Payment = orderID
	input.Amount = 10000
	if e = do("reverse", input); e != nil {
		t.Fatal(e)
	}
	if do("reverse", input) == nil {
		t.Fatal("refund replay")
	}
	report, err := s.Report(ctx, pid, id)
	if err != nil || len(report.Orders) != 1 || report.Orders[0].Returned != 10000 || len(report.Days) != 90 || report.Days[89].RUB != 35000 {
		t.Fatal("wrong return in the report", err)
	}
	summary, e = s.Summary(ctx, pid, id)
	if e != nil || summary.RUB != 35000 || summary.Balances[0].Available != -1223 {
		t.Fatal(summary, e)
	}
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	msg, err := partnerReport(ctx, tx, id, 45, c)
	if err != nil || strings.Contains(string(Encode(msg)), "Баланс") {
		t.Fatal("customer access")
	}
	msg, err = partnerReport(ctx, tx, id, 1234567, c)
	if err != nil || !strings.Contains(string(Encode(msg)), "Баланс") || !strings.Contains(msg.Text, "90,00 ₽ · выплачено") {
		t.Fatal("partner access", err)
	}
}
func TestBrandedPage(t *testing.T) {
	var calls atomic.Int32
	h := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		json.NewEncoder(w).Encode(site{Name: "Orbit", Bot: "OrbitBot", Support: "https://example.com", Theme: "orbit"})
	}))
	defer h.Close()
	old := http.DefaultTransport
	http.DefaultTransport = h.Client().Transport
	defer func() { http.DefaultTransport = old }()
	g := gate{store: h.URL, themes: &themeCache{}}
	r := httptest.NewRequest("GET", "https://sub.example.org/abc", nil)
	r.Header.Set("User-Agent", "Mozilla/5.0")
	r.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	if !g.branded(rec, r, "sub.example.org", external, account{ShortUUID: "abc", Status: "active", ExpireAt: time.Now().Add(time.Hour)}) || !strings.Contains(rec.Body.String(), "account-data") || !strings.Contains(rec.Body.String(), "OrbitBot") {
		t.Fatal("missing account data or bot")
	}
	if !strings.Contains(rec.Body.String(), "/assets/franchise/horizon.js") {
		t.Fatal("missing local import")
	}
	r.Header.Set("User-Agent", "Happ/3.5.0")
	r.Header.Set("Accept", "application/json, text/html;q=0")
	rec = httptest.NewRecorder()
	if g.branded(rec, r, "sub.example.org", external, account{ShortUUID: "abc"}) || rec.Header().Get("Profile-Title") == "" || calls.Load() != 1 {
		t.Fatal("branded import or theme cache failed")
	}
	g.branded(rec, r, "sub.example.org", primary, account{ShortUUID: "abc"})
	if calls.Load() != 2 {
		t.Fatal("cache crossed squad")
	}
}
