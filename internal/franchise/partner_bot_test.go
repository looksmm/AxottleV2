package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2-sdk/botpoll"
)

// Exercise the actual agent event, cursor, transactional reply and accounting
// paths. No Telegram account, browser session or payment provider is used.
func TestPartnerTelegramJourney(t *testing.T) {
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
	db, e := sql.Open("pgx", dsn)
	must(e)
	defer db.Close()
	vault, e := secretstore.New(db, strings.Repeat("x", 36))
	must(e)
	s := Service{DB: db, Vault: vault, Replies: make(chan string, 1)}
	must(s.Init(ctx))
	prev := callBot
	defer func() { callBot = prev }()
	var delivered int
	callBot = func(_ context.Context, _, method string, payload, out any) error {
		switch method {
		case "answerCallbackQuery":
		case "sendMessage", "editMessageText":
			raw := string(Encode(payload))
			if !strings.Contains(raw, "inline_keyboard") || strings.Contains(raw, `"url"`) {
				t.Fatalf("expected inline Telegram actions in %s", raw)
			}
			delivered++
		default:
			t.Fatal(method)
		}
		return nil
	}
	exec := func(q string, args ...any) { t.Helper(); _, err := db.ExecContext(ctx, q, args...); must(err) }
	pid, id, orderID := uid(), uid(), uid()
	b := Business{Partner: "123", Rate: 5000, Hold: 7, MaxDiscount: 15, PromoUses: 4, Budget: 20000}
	p := Plan{Name: "Месяц", Kopecks: 100000}
	c := Config{Name: "Тест", Node: "n", Business: b, Plans: []Plan{p}}
	exec("INSERT INTO projects(id,name) VALUES($1,$1)", pid)
	defer func() {
		exec("DELETE FROM franchise_payouts WHERE service=$1", id)
		exec("DELETE FROM projects WHERE id=$1", pid)
	}()
	exec(`INSERT INTO franchise_services(id,project_id,revision,draft,live,published,running,owner,lease_until)
 VALUES($1,$2,1,$3,$3,1,true,'lease',now()+interval '10 minutes')`, id, pid, Encode(c))
	must(vault.Put(ctx, botKey(id), "franchise_telegram", []byte("123456:"+strings.Repeat("x", 36)), nil))
	var seq int
	who := 123
	send := func(text string, callback bool) reply {
		t.Helper()
		seq++
		from := obj{"id": who, "username": "partner123"}
		chat := obj{"id": who, "type": "private"}
		u := obj{"update_id": seq}
		if callback {
			u["callback_query"] = obj{"id": "cb", "from": from, "data": text, "message": obj{"message_id": 51, "chat": chat}}
		} else {
			u["message"] = obj{"from": from, "chat": chat, "text": text}
		}
		req := botpoll.Request{ID: id, Epoch: 1, Update: Encode(u)}
		must(s.Event(ctx, pid, "n", "lease", req))
		must(s.Event(ctx, pid, "n", "lease", req))
		var raw []byte
		must(db.QueryRowContext(ctx, "SELECT payload FROM franchise_replies WHERE service=$1 AND update_id=$2", id, seq).Scan(&raw))
		var r reply
		must(json.Unmarshal(raw, &r))
		if r.Chat != int64(who) {
			t.Fatal("wrong recipient")
		}
		for _, row := range r.Rows {
			for _, k := range row {
				if v, _ := k["callback_data"].(string); len(v) > 64 || len(v) == 0 || k["url"] != nil {
					t.Fatal("unexpected external action or invalid callback", k)
				}
			}
		}
		if !s.flush(ctx, id) || delivered != seq || s.flush(ctx, id) {
			t.Fatal("expected exactly one Telegram response", seq, delivered)
		}
		return r
	}
	press := func(data string) reply { t.Helper(); return send(data, true) }
	has := func(r reply, want string) {
		t.Helper()
		if !strings.Contains(string(Encode(r)), want) {
			t.Fatalf("missing %q in %s", want, Encode(r))
		}
	}
	key := func(r reply, prefix string) string {
		t.Helper()
		for _, row := range r.Rows {
			for _, k := range row {
				if v, _ := k["callback_data"].(string); strings.HasPrefix(v, prefix) {
					return v
				}
			}
		}
		t.Fatalf("button %q not found in %s", prefix, Encode(r))
		return ""
	}
	has(send("/start", false), "Кабинет партнёра")
	has(send("/partner", false), "fp:funds")
	has(press("fp:codes"), "Создать промокод")
	press("fp:new")
	has(send("не код", false), "латинских")
	has(send("sale10", false), "выберите скидку")
	has(send("99", false), "от 1 до 15")
	preview := send("10%", false)
	has(preview, "Вам 400,00 ₽")
	has(preview, "Платформе 500,00 ₽")
	approve := key(preview, "fp:ok:")
	who = 456
	has(press(approve), "только владельцу")
	who = 123
	has(press(approve), "создан")
	has(press(approve), "истёк")
	check := func(want int64) {
		t.Helper()
		tx, e := db.BeginTx(ctx, nil)
		must(e)
		defer tx.Rollback()
		price, used, err := quote(ctx, tx, id, 456, b, p, "sale10")
		if want == 0 {
			if err == nil {
				t.Fatal("disabled code accepted")
			}
			return
		}
		must(err)
		if !used || price != want {
			t.Fatal(used, price, want)
		}
	}
	check(90000)
	has(press("fp:code:SALE10"), "Изменить скидку")
	press(key(press("fp:pause:SALE10"), "fp:ok:"))
	check(0)
	press(key(press("fp:resume:SALE10"), "fp:ok:"))
	check(90000)
	press("fp:edit:SALE10")
	press(key(send("5", false), "fp:ok:"))
	check(95000)
	press("fp:edit:SALE10")
	press(key(send("10", false), "fp:ok:"))
	check(90000)
	exec(`INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid,delivered) VALUES($1,$2,456,$3,90000,'RUB','delivered',now()-interval '6 days',now())`, orderID, id, Encode(p))
	tx, e := db.BeginTx(ctx, nil)
	must(e)
	defer tx.Rollback()
	must(recordTerms(ctx, tx, id, orderID, b, p, 100000, 10000, "SALE10"))
	must(tx.Commit())
	has(press("fp:funds"), "Ближайшее начисление")
	has(press("fp:withdraw:RUB"), "остаток изменился")
	exec("UPDATE franchise_orders SET paid=now()-interval '8 days' WHERE id=$1", orderID)
	has(press("fp:funds"), "fp:withdraw:RUB")
	req := press("fp:withdraw:RUB")
	has(req, "@partner123")
	pay := key(req, "fp:ok:")
	exec("UPDATE franchise_partner_dialogs SET expires=now()-interval '1 minute' WHERE service=$1", id)
	has(press(pay), "истёк")
	pay = key(press("fp:withdraw:RUB"), "fp:ok:")
	// A browser confirmation can race the Telegram button. Both see the
	// same available amount, and exactly one must reserve it.
	session := uid()
	exec("INSERT INTO franchise_sessions(digest,service,chat,epoch) VALUES($1,$2,123,1)", session, id)
	o := owner{order: order{Service: id, Chat: 123, Live: c}, Epoch: 1, Session: session}
	web := make(chan error, 1)
	go func() {
		_, err := s.accountAction(ctx, o, accountRequest{Action: "withdraw", Currency: "RUB", Amount: 40000, Contact: "@partner123", Request: uid()})
		web <- err
	}()
	sent := strings.Contains(press(pay).Text, "отправлена")
	if err := <-web; (err == nil) == sent {
		t.Fatal("expected one successful submission", sent, err)
	}
	has(press(pay), "истёк")
	reserved, err := s.ProjectPayouts(ctx, pid, "reserved", 0)
	must(err)
	if len(reserved.Items) != 1 {
		t.Fatal("duplicate reservation", reserved)
	}
	must(s.BusinessChange(ctx, pid, "admin", "cancel", BusinessInput{Project: pid, ID: id, Revision: 1, Payment: reserved.Items[0].ID}))
	has(press("fp:funds"), "отменено")
	pay = key(press("fp:withdraw:RUB"), "fp:ok:")
	has(press(pay), "отправлена")
	has(press(pay), "истёк")
	report, err := s.Summary(ctx, pid, id)
	must(err)
	queue, err := s.ProjectPayouts(ctx, pid, "reserved", 0)
	must(err)
	if queue.Pending != 1 || len(queue.Items) != 1 || queue.Items[0].Service != id || queue.Items[0].Contact != "@partner123" {
		t.Fatal(queue)
	}
	other, err := s.ProjectPayouts(ctx, uid(), "reserved", 0)
	must(err)
	if other.Pending != 0 || len(other.Items) != 0 {
		t.Fatal("cross-project payout")
	}
	if len(report.Payouts) != 2 || report.Payouts[0].Amount != 40000 || report.Payouts[0].Beneficiary != "123" || report.Payouts[0].Contact != "@partner123" {
		t.Fatal(report)
	}
	in := BusinessInput{Project: pid, ID: id, Payment: report.Payouts[0].ID, Revision: 1}
	must(s.BusinessChange(ctx, pid, "admin", "settle", in))
	history, err := s.ProjectPayouts(ctx, pid, "paid", 0)
	must(err)
	if history.Pending != 0 || history.Total != 1 || len(history.Items) != 1 {
		t.Fatal(history)
	}
	if s.BusinessChange(ctx, pid, "admin", "settle", in) == nil {
		t.Fatal("double settlement")
	}
	has(press("fp:funds"), "оплачено")
	press(key(press("fp:remove:SALE10"), "fp:ok:"))
	check(0)
	setRules := func(b Business) {
		c.Business = b
		exec("UPDATE franchise_services SET live=$2 WHERE id=$1", id, Encode(c))
	}
	b.Budget, b.PromoUses, b.MaxDiscount = 0, 0, 30
	setRules(b)
	has(press("fp:codes"), "без лимита")
	press("fp:new")
	send("sale10", false)
	has(send("31", false), "от 1 до 30")
	preview = send("30", false)
	has(preview, "Клиент заплатит 700,00 ₽")
	has(preview, "Платформе 500,00 ₽")
	has(preview, "Вам 200,00 ₽")
	approve = key(preview, "fp:ok:")
	press("partner")
	has(press(approve), "истёк")
	check(0)
	press("fp:new")
	send("sale10", false)
	approve = key(send("30%", false), "fp:ok:")
	has(press(approve), "создан")
	check(70000)
	// Each optional cap must also work in isolation.
	b.Budget = 31000
	check(0)
	b.Budget, b.PromoUses = 0, 1
	check(0)
	b.PromoUses = 0
	check(70000)
	tx, e = db.BeginTx(ctx, nil)
	must(e)
	defer tx.Rollback()
	second := uid()
	_, e = tx.ExecContext(ctx, `INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status) VALUES($1,$2,456,$3,70000,'RUB','creating')`, second, id, Encode(p))
	must(e)
	must(recordTerms(ctx, tx, id, second, b, p, 100000, 30000, "SALE10"))
	var share int64
	must(tx.QueryRowContext(ctx, "SELECT share FROM franchise_splits WHERE order_id=$1", second).Scan(&share))
	if share != 20000 {
		t.Fatal("30% partner share", share)
	}
	must(tx.Rollback())
	approve = key(press("fp:remove:SALE10"), "fp:ok:")
	b.Partner = "456"
	setRules(b)
	has(press(approve), "только владельцу")
	check(0)
	b.Partner, b.MaxDiscount = "123", 0
	setRules(b)
	has(press("fp:codes"), "потолок скидки")
	check(0)
}
