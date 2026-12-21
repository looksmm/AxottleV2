package franchise

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
)

func TestPartnerAccounting(t *testing.T) {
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
	vault, e := secretstore.New(db, strings.Repeat("x", 36))
	if e != nil {
		t.Fatal(e)
	}
	s := Service{DB: db, Vault: vault}
	if e = s.Init(ctx); e != nil {
		t.Fatal(e)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := db.ExecContext(ctx, q, args...); e != nil {
			t.Fatal(e)
		}
	}
	pid, id, orderID, session := uid(), uid(), uid(), uid()
	exec("INSERT INTO projects(id,name) VALUES($1,$1)", pid)
	defer func() {
		exec("DELETE FROM franchise_payouts WHERE service=$1", id)
		exec("DELETE FROM projects WHERE id=$1", pid)
	}()
	b := Business{Partner: "123", Rate: 5000, Hold: 7, MaxDiscount: 15, PromoUses: 1, Budget: 20000}
	p := Plan{Name: "Monthly", Kopecks: 100000}
	c := Config{Business: b, Cabinet: &Cabinet{Enabled: true}, Plans: []Plan{p}}
	exec("INSERT INTO franchise_services(id,project_id,revision,draft,live,published,running) VALUES($1,$2,1,$3,$3,1,true)", id, pid, Encode(c))
	exec("INSERT INTO franchise_clients(service,chat) VALUES($1,123),($1,456)", id)
	exec("INSERT INTO franchise_sessions(digest,service,chat,epoch) VALUES($1,$2,123,1)", session, id)
	o := owner{order: order{Service: id, Chat: 123, Live: c}, Epoch: 1, Session: session}
	call := func(o owner, q accountRequest) error { _, err := s.accountAction(ctx, o, q); return err }
	add := accountRequest{Action: "promoAdd", Code: "test10", Percent: 10}
	t.Run("read committed data while checkout holds the service", func(t *testing.T) {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err = tx.ExecContext(ctx, "UPDATE franchise_services SET running=false WHERE id=$1", id); err != nil {
			t.Fatal(err)
		}
		read, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if _, err = s.partnerCabinet(read, o, accountRequest{Action: "partner"}); err != nil {
			t.Fatalf("read waited for a concurrent service change: %v", err)
		}
		write, stop := context.WithTimeout(ctx, 150*time.Millisecond)
		defer stop()
		if _, err = s.partnerCabinet(write, o, add); err == nil || write.Err() != context.DeadlineExceeded {
			t.Fatal("promo mutation did not wait for service lock", err)
		}
	})
	t.Run("background updates leave the session row untouched", func(t *testing.T) {
		token := uid() + uid()
		key := hash(token)
		exec("INSERT INTO franchise_sessions(digest,service,chat,epoch,touched) VALUES($1,$2,456,1,now()-interval '1 hour')", key, id)
		defer exec("DELETE FROM franchise_sessions WHERE digest=$1", key)
		version := func() string {
			var xmin string
			if err := db.QueryRowContext(ctx, "SELECT xmin::text FROM franchise_sessions WHERE digest=$1", key).Scan(&xmin); err != nil {
				t.Fatal(err)
			}
			return xmin
		}
		start := version()
		browser := owner{order: order{Service: id}, Epoch: 1}
		for _, action := range []string{"poll", "state"} {
			if err := s.session(ctx, &browser, token, action); err != nil || browser.Chat != 456 || version() != start {
				t.Fatal(action, "must read without issuing an update", err)
			}
		}
		if err := s.session(ctx, &browser, token, "partner"); err != nil || version() == start {
			t.Fatal("active request did not update session")
		}
		fresh := version()
		if err := s.session(ctx, &browser, token, "partner"); err != nil || version() != fresh {
			t.Fatal("repeated partner view rewrote a fresh session", err)
		}
		exec("UPDATE franchise_sessions SET touched=now()-interval '61 seconds' WHERE digest=$1", key)
		previous := version()
		if err := s.session(ctx, &browser, token, "partner"); err != nil || version() == previous {
			t.Fatal("partner activity was not refreshed after a minute", err)
		}
		other := browser
		other.Epoch++
		if err := s.session(ctx, &other, token, "partner"); err != errSession {
			t.Fatal("fresh session accepted a different publication")
		}
		for _, ages := range []string{"touched=now()-interval '8 days'", "touched=now(), issued=now()-interval '31 days'"} {
			exec("UPDATE franchise_sessions SET "+ages+" WHERE digest=$1", key)
			for _, action := range []string{"poll", "state", "partner"} {
				if err := s.session(ctx, &browser, token, action); err != errSession {
					t.Fatal(action, "accepted expired session")
				}
			}
		}
	})
	for _, change := range []func(*owner){func(o *owner) { o.Guest = true }, func(o *owner) { o.Chat = 456 }, func(o *owner) { o.Epoch = 2 }, func(o *owner) { o.Service = uid() }, func(o *owner) { o.Session = uid() }} {
		other := o
		change(&other)
		if call(other, add) == nil || call(other, accountRequest{Action: "partner"}) == nil {
			t.Fatal("unauthorized partner action")
		}
	}
	for _, n := range []int{-1, 0, 16, 99} {
		q := add
		q.Percent = n
		if call(o, q) == nil {
			t.Fatal("invalid promo", n)
		}
	}
	if err := call(o, add); err != nil {
		t.Fatal(err)
	}
	if call(o, add) == nil {
		t.Fatal("duplicate promo")
	}
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	if !lockOwner(ctx, tx, o) {
		t.Fatal("no session lock")
	}
	low := 900
	restricted := p
	restricted.PartnerRate = &low
	if _, _, err := quote(ctx, tx, id, 456, b, restricted, add.Code); err == nil {
		t.Fatal("discount consumed platform share")
	}
	changed := b
	changed.MaxDiscount = 5
	if _, _, err := quote(ctx, tx, id, 456, changed, p, add.Code); err == nil {
		t.Fatal("ignored new limit")
	}
	changed = b
	changed.Partner = "456"
	if _, _, err := quote(ctx, tx, id, 456, changed, p, add.Code); err == nil {
		t.Fatal("previous owner's code")
	}
	price, promo, e := quote(ctx, tx, id, 456, b, p, "TEST10")
	if e != nil || !promo || price != 90000 {
		t.Fatal(price, promo, e)
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid,delivered)
 VALUES($1,$2,456,$3,$4,'RUB','delivered',now()-interval '6 days',now())`, orderID, id, Encode(p), price); e != nil {
		t.Fatal(e)
	}
	if e = recordTerms(ctx, tx, id, orderID, b, p, p.Kopecks, p.Kopecks-price, "TEST10"); e != nil {
		t.Fatal(e)
	}
	if _, _, err := quote(ctx, tx, id, 456, b, p, "TEST10"); err == nil {
		t.Fatal("monthly usage ignored")
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	summary := func() Summary {
		t.Helper()
		v, err := s.Summary(ctx, pid, id)
		if err != nil || len(v.Balances) != 1 {
			t.Fatal(err, v)
		}
		return v
	}
	v := summary()
	if v.Balances[0].Waiting != 40000 || v.Balances[0].Available != 0 || v.RUB-v.Balances[0].Earned != 50000 {
		t.Fatal(v)
	}
	request := accountRequest{Action: "withdraw", Currency: "RUB", Amount: 40000, Contact: "@example_user", Request: strings.Repeat("a", 32)}
	if call(o, request) == nil {
		t.Fatal("withdrawal before hold")
	}
	exec("UPDATE franchise_orders SET paid=now()-interval '7 days' WHERE id=$1", orderID)
	q := request
	q.Contact = "invalid"
	if call(o, q) == nil {
		t.Fatal("invalid contact")
	}
	q = request
	q.Amount++
	if call(o, q) == nil {
		t.Fatal("client price")
	}
	result := make(chan error, 2)
	for _, key := range []string{"a", "b"} {
		q := request
		q.Request = strings.Repeat(key, 32)
		go func() { result <- call(o, q) }()
	}
	if a, b := <-result, <-result; (a == nil) == (b == nil) {
		t.Fatal("concurrent withdrawals", a, b)
	}
	v = summary()
	if len(v.Payouts) != 1 || v.Payouts[0].Beneficiary != "123" || v.Payouts[0].Contact != request.Contact || v.Balances[0].Reserved != 40000 || v.Balances[0].Available != 0 {
		t.Fatal(v)
	}
	if call(o, accountRequest{Action: "settle"}) == nil {
		t.Fatal("partner settled a payment")
	}
	in := BusinessInput{ID: id, Project: pid, Payment: v.Payouts[0].ID, Revision: 1}
	if s.BusinessChange(ctx, pid, "admin", "settle", in) != nil || s.BusinessChange(ctx, pid, "admin", "settle", in) == nil {
		t.Fatal("settlement")
	}
	if summary().Balances[0].Paid != 40000 || call(o, request) == nil {
		t.Fatal("payment replay")
	}
	if err := call(o, accountRequest{Action: "promoRemove", Code: add.Code}); err != nil {
		t.Fatal(err)
	}

	// Existing invoices used a net-price commission and a hold from delivery.
	// Enabling the new policy must not rewrite them.
	legacy := uid()
	exec(`INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid,delivered)
 VALUES($1,$2,456,$3,90000,'RUB','delivered',now()-interval '10 days',now())`, legacy, id, Encode(p))
	exec(`INSERT INTO franchise_splits(order_id,service,beneficiary,basis_points,gross,discount,share,delay_days)
 VALUES($1,$2,123,5000,100000,10000,45000,7)`, legacy, id)
	if e := s.Init(ctx); e != nil {
		t.Fatal(e)
	}
	previous := summary().Balances[0]
	if previous.Waiting != 45000 || previous.Available != 0 || previous.Earned != 85000 {
		t.Fatal(previous)
	}
	exec("UPDATE franchise_orders SET delivered=now()-interval '8 days' WHERE id=$1", legacy)
	next := request
	next.Amount = 45000
	next.Request = strings.Repeat("c", 32)
	if e = call(o, next); e != nil {
		t.Fatal(e)
	}
	in.Payment = summary().Payouts[0].ID
	if s.BusinessChange(ctx, pid, "admin", "cancel", in) != nil || summary().Balances[0].Available != 45000 {
		t.Fatal("cancel did not release funds")
	}
	if call(o, next) == nil {
		t.Fatal("cancelled request replay")
	}
}
