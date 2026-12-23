package franchise

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-sdk/botpoll"
)

type noticeTest struct {
	Service
	t                    *testing.T
	ctx                  context.Context
	id, pid              string
	live                 Config
	sent                 []reply
	users                map[string]account
	inventory            []hwRecord
	patches              int
	loseRead, brokenPage bool
	retry                bool
}

func newNoticeTest(t *testing.T) *noticeTest {
	f := &noticeTest{Service: paidJourneyService(t), t: t, ctx: t.Context(), id: uid(), pid: uid(), users: map[string]account{},
		live: Config{Name: "Fixture", Node: "n", Domain: "client.invalid", Connection: "rw", External: external, Trial: &Plan{Name: "Пробный", Days: 3}}}
	f.exec("INSERT INTO projects(id,name) VALUES($1,$1)", f.pid)
	f.exec(`INSERT INTO franchise_services(id,project_id,revision,draft,live,published,running)
 VALUES($1,$2,1,$3,$3,1,true)`, f.id, f.pid, Encode(f.live))
	f.must(f.Vault.Put(f.ctx, botKey(f.id), "franchise_telegram", []byte("123456:"+uid()), nil))
	oldBot, oldRemote, oldBilling := callBot, remoteClient, billingHTTP
	t.Cleanup(func() { callBot, remoteClient, billingHTTP = oldBot, oldRemote, oldBilling; lanes.Delete(f.id) })
	callBot = func(_ context.Context, _, method string, payload, _ any) error {
		if method != "sendMessage" {
			t.Fatalf("unexpected method %s", method)
		}
		if f.retry {
			f.retry = false
			return &botpoll.RetryAfter{Seconds: 3}
		}
		p := payload.(obj)
		f.sent = append(f.sent, reply{Chat: p["chat_id"].(int64), Text: p["text"].(string)})
		return nil
	}
	f.Resolve = func(_ context.Context, pid, connection string) (string, string, string, error) {
		if pid != f.pid || connection != "rw" {
			return "", "", "", ErrAccess
		}
		return "rw", "https://rw.invalid", "test", nil
	}
	remoteClient = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		var out any
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/hwid/devices/"):
			out = obj{"devices": []hwRecord{}, "total": 0}
		case r.Method == "GET" && r.URL.Path == "/api/users":
			users := []account{}
			for _, v := range f.users {
				users = append(users, v)
			}
			out = obj{"total": len(users), "users": users}
		case r.URL.Path == "/api/hwid/devices":
			total := len(f.inventory)
			if f.brokenPage {
				total++
			}
			if r.URL.Query().Get("start") != "0" {
				return nil, errRemote
			}
			out = obj{"devices": f.inventory, "total": total}
		case strings.HasPrefix(r.URL.Path, "/api/users/by-username/"):
			if f.loseRead && f.patches > 0 {
				f.loseRead = false
				return nil, errRemote
			}
			out = f.users[strings.TrimPrefix(r.URL.Path, "/api/users/by-username/")]
		case r.Method == "PATCH" && r.URL.Path == "/api/users":
			var change struct {
				ID       int64
				Status   string
				ExpireAt time.Time
			}
			decoder := json.NewDecoder(r.Body)
			decoder.DisallowUnknownFields()
			f.must(decoder.Decode(&change))
			for name, a := range f.users {
				if a.ID == change.ID {
					a.ExpireAt = change.ExpireAt
					if change.Status != "" {
						a.Status = change.Status
					}
					f.users[name] = a
					out = a
					f.patches++
				}
			}
			if f.loseRead {
				return nil, errRemote
			}
		default:
			t.Fatalf("unexpected request %s", r.URL.Path)
		}
		return response(string(Encode(obj{"response": out})))
	})}
	return f
}
func (f *noticeTest) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}
func (f *noticeTest) exec(query string, args ...any) {
	f.t.Helper()
	_, err := f.DB.ExecContext(f.ctx, query, args...)
	f.must(err)
}
func (f *noticeTest) check(query string, args ...any) {
	f.t.Helper()
	var ok bool
	f.must(f.DB.QueryRowContext(f.ctx, query, args...).Scan(&ok))
	if !ok {
		f.t.Fatal(query)
	}
}
func (f *noticeTest) chat(chat int64, text string) reply {
	f.t.Helper()
	var u update
	f.must(json.Unmarshal(Encode(obj{"message": obj{"chat": obj{"type": "private", "id": chat}, "from": obj{"id": chat}, "text": text}}), &u))
	tx, err := f.DB.BeginTx(f.ctx, nil)
	f.must(err)
	defer tx.Rollback()
	msg, err := f.process(f.ctx, tx, f.id, "fixture_bot", f.live, u)
	f.must(err)
	f.must(tx.Commit())
	return msg
}
func (f *noticeTest) access(chat, id int64, slot string, until time.Time) string {
	f.t.Helper()
	name := userName(f.id, chat, slot)
	f.users[name] = account{ID: id, TelegramID: chat, Username: name, ExternalSquadUUID: external, Status: "ACTIVE", ShortUUID: "issued", ExpireAt: until}
	f.exec("INSERT INTO franchise_access(service,chat,slot,remote_id,expires) VALUES($1,$2,$3,$4,$5)", f.id, chat, slot, id, until)
	return name
}
func (f *noticeTest) dispatch(expect bool) {
	f.t.Helper()
	more, err := f.dispatchNotice(f.ctx)
	f.must(err)
	if more != expect {
		f.t.Fatalf("notice dispatch = %t, want %t", more, expect)
	}
}
func (f *noticeTest) expect(n int, chat int64, text string) {
	f.t.Helper()
	if len(f.sent) != n || n > 0 && (f.sent[n-1].Chat != chat || !strings.Contains(f.sent[n-1].Text, text)) {
		f.t.Fatalf("wanted %d messages, last to %d containing %q, got %+v", n, chat, text, f.sent)
	}
}

func TestTrialSchedule(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.chat(12, "/start ref_11")
	f.chat(13, "/start 11")
	f.chat(14, "/start 14")
	f.chat(15, "/help")
	f.check("SELECT count(*)=2 FROM franchise_clients WHERE ref=11")
	f.check("SELECT count(*)=0 FROM franchise_clients WHERE ref=14 OR (chat=15 AND started_at IS NOT NULL)")
	f.exec("UPDATE franchise_clients SET started_at=now()-interval '23 hours' WHERE chat=12")
	f.must(f.scheduleReminders(f.ctx))
	f.dispatch(false)
	f.exec("UPDATE franchise_clients SET started_at=now()-interval '24 hours' WHERE chat=12")
	f.chat(12, "/start ref_13")
	f.check("SELECT ref=11 AND started_at<=now()-interval '24 hours' FROM franchise_clients WHERE chat=12")
	f.must(f.scheduleReminders(f.ctx))
	f.must(f.scheduleReminders(f.ctx))
	f.retry = true
	f.dispatch(true)
	f.expect(0, 0, "")
	f.check("SELECT state='pending' AND due>now() FROM franchise_notices")
	f.exec("UPDATE franchise_notices SET due=now()")
	f.exec("UPDATE franchise_services SET send_after=NULL")
	f.dispatch(true)
	f.expect(1, 12, "пробный период")
	f.must(f.scheduleReminders(f.ctx))
	f.dispatch(false)
	f.exec("UPDATE franchise_notices SET attempted=now()-interval '24 hours'")
	f.must(f.scheduleReminders(f.ctx))
	f.chat(12, "/reminders_off")
	f.dispatch(true)
	f.expect(1, 12, "")
	f.chat(12, "/reminders_on")
	f.exec("UPDATE franchise_notices SET attempted=now()-interval '25 hours'")
	f.must(f.scheduleReminders(f.ctx))
	f.dispatch(true)
	f.expect(2, 12, "пробный период")
	f.exec("UPDATE franchise_notices SET attempted=now()-interval '25 hours'")
	f.must(f.scheduleReminders(f.ctx))
	f.chat(12, "/trial")
	f.dispatch(true)
	f.expect(2, 12, "")
}

func TestExpirySchedule(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.chat(12, "/start")
	f.chat(13, "/start")
	now := time.Now()
	name := f.access(11, 101, "main", now.Add(71*time.Hour))
	f.access(11, 102, "wl", now.Add(46*time.Hour))
	f.access(12, 103, "main", now.Add(73*time.Hour))
	f.access(13, 104, "main", now.Add(-time.Hour))
	f.must(f.scheduleReminders(f.ctx))
	f.dispatch(true)
	f.expect(1, 11, "Осталось 2 д.")
	f.must(f.scheduleReminders(f.ctx))
	f.dispatch(false)
	f.exec("UPDATE franchise_notices SET attempted=now()-interval '25 hours'")
	f.must(f.scheduleReminders(f.ctx))
	a := f.users[name]
	a.ExpireAt = now.Add(30 * 24 * time.Hour)
	f.users[name] = a
	f.dispatch(true)
	f.expect(1, 11, "")
}

func TestDeclineOnlyOnConfirmedRefusal(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.must(f.BusinessChange(f.ctx, f.pid, "test", "merchant", BusinessInput{ID: f.id, Project: f.pid, Revision: 1, Provider: "cardlink", Shop: "demo", Token: uid(), Enabled: true}))
	billingHTTP = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		id := r.URL.Query().Get("id")
		if id == "timeout" {
			return nil, errProvider
		}
		return response(fmt.Sprintf(`{"success":true,"type":"NORMAL","id":"%s","order_id":"%s","status":"FAIL","amount":"490.00","currency_in":"RUB"}`, id, id))
	})}
	for _, id := range []string{"timeout", "cancel", "declined", "obsolete"} {
		f.exec(`INSERT INTO franchise_orders(id,service,chat,amount,currency,status,plan,provider,external_id,cancel_requested)
   VALUES($1,$2,11,49000,'RUB','invoiced','{}','cardlink',$1,$3)`, id, f.id, id == "cancel")
		_, err := f.pollAmount(f.ctx)
		f.must(err)
		if id == "obsolete" {
			f.exec("UPDATE franchise_orders SET status='paid',paid=now() WHERE id='timeout'")
		}
		f.dispatch(id == "declined" || id == "obsolete")
	}
	f.expect(1, 11, "Платёж не прошёл")
	f.dispatch(false)
}

func TestDeviceHookAndFallback(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.chat(12, "/start")
	until := time.Now().Add(10 * 24 * time.Hour)
	f.access(11, 101, "main", until)
	f.access(11, 102, "wl", until)
	f.access(12, 103, "main", until)
	f.exec("UPDATE franchise_clients SET known_devices=NULL WHERE chat=11")
	f.inventory = []hwRecord{{HWID: "legacy", UserID: 101}, {HWID: "first", UserID: 103, DeviceModel: "Pixel"}, {HWID: "foreign", UserID: 1024}}
	scan := func(want bool) {
		t.Helper()
		// Holding rows across reconcileDevices would deadlock this pool.
		old := f.DB.Stats().MaxOpenConnections
		f.DB.SetMaxOpenConns(1)
		defer f.DB.SetMaxOpenConns(old)
		ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
		defer cancel()
		ok, err := f.scanDevices(ctx)
		f.must(err)
		if ok != want {
			t.Fatalf("scan=%t want %t", ok, want)
		}
	}
	scan(true)
	f.dispatch(true)
	f.expect(1, 12, "Pixel")
	f.dispatch(false)
	f.check("SELECT devices_due BETWEEN now() AND now()+interval '30 seconds' FROM franchise_services")
	secret := uid()
	f.must(f.BusinessChange(f.ctx, f.pid, "test", "device-webhook", BusinessInput{ID: f.id, Project: f.pid, Revision: 1, Enabled: true, Token: secret}))
	scan(true)
	f.check("SELECT devices_due>now()+interval '4 minutes' FROM franchise_services")
	post := func(key, event string, want int) {
		t.Helper()
		raw := Encode(obj{"event": event, "data": obj{"userId": 103}})
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write(raw)
		req := httptest.NewRequest("POST", "/franchise-hooks/remnawave/"+f.id, strings.NewReader(string(raw)))
		req.Header.Set("X-Remnawave-Signature", hex.EncodeToString(mac.Sum(nil)))
		w := httptest.NewRecorder()
		f.DeviceWebhook(w, req, f.id)
		if w.Code != want {
			t.Fatalf("webhook status %d want %d", w.Code, want)
		}
	}
	const event = "user_hwid_devices.added"
	post(uid(), event, 403)
	post(secret, "user.updated", 204)
	scan(false)
	f.inventory = append(f.inventory, hwRecord{HWID: "raw-serial", UserID: 101, DeviceModel: "iPhone"}, hwRecord{HWID: "raw-serial", UserID: 102, DeviceModel: "iPhone"})
	post(secret, event, 204)
	f.brokenPage = true
	if _, err := f.scanDevices(f.ctx); err == nil {
		t.Fatal("accepted incomplete inventory")
	}
	f.dispatch(false)
	f.brokenPage = false
	for range 2 {
		post(secret, event, 204)
		scan(true)
	}
	f.dispatch(true)
	f.dispatch(false)
	f.expect(2, 11, "iPhone")
	f.check("SELECT NOT EXISTS(SELECT FROM franchise_clients WHERE known_devices::text LIKE '%raw-serial%') AND NOT EXISTS(SELECT FROM franchise_notices WHERE data::text LIKE '%raw-serial%')")
	f.must(f.BusinessChange(f.ctx, f.pid, "test", "device-webhook", BusinessInput{ID: f.id, Project: f.pid, Revision: 2}))
	post(secret, event, 403)
	scan(true)
	f.dispatch(false)
}

func TestReferralCreditAndDays(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.chat(12, "/start 11")
	f.chat(11, "/reminders_off")
	add := func(id, currency string, amount int) {
		t.Helper()
		f.exec(`INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid,delivered,notice)
   VALUES($1,$2,12,'{}',$3,$4,'paid',now(),NULL,now())`, id, f.id, amount, currency)
		tx, err := f.DB.BeginTx(f.ctx, nil)
		f.must(err)
		defer tx.Rollback()
		for range 2 {
			f.must(finishDelivery(f.ctx, tx, order{ID: id, Live: f.live}))
		}
		f.must(tx.Commit())
	}
	add("trial", "TRIAL", 0)
	f.dispatch(false)
	add("first", "RUB", 49009)
	f.dispatch(true)
	f.expect(1, 11, "49,00 ₽")
	f.dispatch(false)
	if more, err := f.nextReferral(f.ctx); err != nil || more {
		t.Fatalf("grant before activation: %t %v", more, err)
	}
	until := time.Now().UTC().Truncate(time.Millisecond).Add(10 * 24 * time.Hour)
	main := f.access(11, 101, "main", until)
	wl := f.access(11, 102, "wl", until)
	f.loseRead = true
	if _, err := f.nextReferral(f.ctx); err == nil {
		t.Fatal("accepted unverified extension")
	}
	f.check("SELECT targets IS NOT NULL AND granted IS NULL FROM franchise_referrals")
	f.exec(`INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid)
 VALUES('queued',$1,11,'{}',700,'RUB','paid',now())`, f.id)
	if more, err := f.next(f.ctx); err != nil || more {
		t.Fatal("renewal overtook an unfinished bonus", more, err)
	}
	f.dispatch(false)
	f.exec("UPDATE franchise_referrals SET retry=now()")
	more, err := f.nextReferral(f.ctx)
	f.must(err)
	if !more || f.patches != 2 || !f.users[main].ExpireAt.Equal(until.AddDate(0, 0, 5)) || !f.users[wl].ExpireAt.Equal(until.AddDate(0, 0, 5)) {
		t.Fatal("duplicate or missing day grant", f.patches)
	}
	f.dispatch(true)
	f.expect(2, 11, "5 дн.")
	f.check("SELECT NOT " + awaitingDays + " FROM franchise_orders o WHERE o.id='queued'")
	f.exec("DELETE FROM franchise_orders WHERE id='queued'")
	add("renew", "RUB", 10000)
	f.check("SELECT count(*)=2 AND sum(days)=5 FROM franchise_referrals")
	f.dispatch(true)
	f.expect(3, 11, "59,00 ₽")
	f.dispatch(false)
	if more, err = f.nextReferral(f.ctx); err != nil || more {
		t.Fatalf("duplicate grant: %t %v", more, err)
	}
	msg := f.chat(11, "/invite")
	if !strings.Contains(msg.Text, "59,00 ₽") || !strings.Contains(msg.Text, "Покупок подписки · 2") {
		t.Fatal(msg.Text)
	}
}

func TestPublishedReminderRulesAndRestart(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.chat(12, "/start")
	f.access(12, 104, "main", time.Now().Add(46*time.Hour))
	f.exec("UPDATE franchise_clients SET started_at=now()-interval '30 hours'")
	zero, one := 0, 1
	rules := &NotificationSettings{TrialHours: &zero, ExpiryDays: &one}
	f.live.Notifications = rules
	publish := func() {
		f.exec("UPDATE franchise_services SET live=$1,published=published+1", Encode(f.live))
		f.must(f.scheduleReminders(f.ctx))
	}
	publish()
	f.dispatch(false)
	rules.TrialHours = &one
	publish()
	f.must(f.Init(f.ctx))
	f.dispatch(true)
	f.expect(1, 11, "пробный период")
	f.must(f.Init(f.ctx))
	f.must(f.scheduleReminders(f.ctx))
	f.dispatch(false)
	f.exec("UPDATE franchise_notices SET attempted=now()-interval '25 hours'")
	f.must(f.scheduleReminders(f.ctx))
	rules.TrialHours = &zero
	publish()
	f.dispatch(true)
	f.expect(1, 11, "")
}

func TestAmbiguousNoticeNotReplayed(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.exec("UPDATE franchise_clients SET started_at=now()-interval '2 days'")
	f.must(f.scheduleReminders(f.ctx))
	callBot = func(context.Context, string, string, any, any) error { return context.DeadlineExceeded }
	f.dispatch(true)
	f.check("SELECT state='unknown' FROM franchise_notices")
	f.must(f.Init(f.ctx))
	f.must(f.scheduleReminders(f.ctx))
	f.dispatch(false)
}

func TestNoticeEditorTemplates(t *testing.T) {
	for kind, d := range NoticeTemplates() {
		v := NotificationSettings{Templates: map[string]NoticeTemplate{kind: {Text: d.Text, Action: d.Actions[0]}}}
		if err := v.validate(); err != nil {
			t.Fatalf("invalid built-in template %s: %v", kind, err)
		}
	}
	for _, bad := range []NoticeTemplate{
		{Text: " "}, {Text: "{сумма}"}, {Text: "{{имя}}"}, {Text: "{имя"}, {Text: "ok", Action: "trial"}, {Text: strings.Repeat("x", 1401)},
	} {
		c := Config{Notifications: &NotificationSettings{Templates: map[string]NoticeTemplate{"device": bad}}}
		if c.Notifications.validate() == nil {
			t.Fatal("accepted invalid device template")
		}
	}
	c := Config{Notifications: &NotificationSettings{Templates: map[string]NoticeTemplate{
		"paid":   {Text: "Спасибо, {имя}! Получили {сумма}.", Action: "invite"},
		"addon":  {Paused: true, Text: "{дополнение}"},
		"device": {Text: "{имя}, новое устройство · {устройство}", Action: "none"},
	}}}
	if err := c.Notifications.validate(); err != nil {
		t.Fatal(err)
	}
	o := order{Amount: 49000, Currency: "RUB", Live: c, FirstName: "{сумма}"}
	msg := message(11, "Доступ")
	paymentConfirmation(&msg, o)
	if msg.Text != "Доступ\n\nСпасибо, {сумма}! Получили 490,00 ₽." || len(msg.Rows) != 1 || msg.Rows[0][0]["callback_data"] != "invite" {
		t.Fatal(msg)
	}
	msg = message(11, "Доступ")
	o.Purchase = &purchase{Kind: seats, Seats: 1}
	paymentConfirmation(&msg, o)
	if msg.Text != "Доступ" || len(msg.Rows) != 0 {
		t.Fatal("paused confirmation changed account delivery")
	}
	r, err := (Service{}).noticeMessage(t.Context(), notice{live: c, kind: "device", chat: 11, name: "Анна", data: deviceInfo{"Pixel", "main"}})
	if err != nil || r.Text != "Анна, новое устройство · Pixel" || len(r.Rows) != 0 {
		t.Fatal(r, err)
	}
}

func TestNoticeRepeatAudienceAndCycle(t *testing.T) {
	f := newNoticeTest(t)
	once, twoDays := 0, 48
	f.live.Notifications = &NotificationSettings{ExpiryScope: "trial", ExpiryRepeatHours: &once, TrialRepeatHours: &twoDays, Templates: map[string]NoticeTemplate{
		"expiry": {Text: "{имя} · {тариф} · {дата}", Action: "renew"},
	}}
	f.exec("UPDATE franchise_services SET live=$1", Encode(f.live))
	for _, chat := range []int64{11, 12, 13} {
		f.chat(chat, "/start")
	}
	f.exec("UPDATE franchise_clients SET started_at=now()-interval '25 hours',first_name='Анна'")
	until := time.Now().UTC().Truncate(time.Millisecond).Add(42 * time.Hour)
	name := f.access(11, 101, "main", until)
	f.access(12, 102, "main", until)
	f.exec(`INSERT INTO franchise_orders(id,service,chat,amount,currency,status,plan,paid,delivered)
 VALUES('t',$1,11,0,'TRIAL','delivered','{"Name":"Пробная"}',now(),now()),('p',$1,12,500,'RUB','delivered','{"Name":"Стандарт"}',now(),now())`, f.id)
	f.must(f.scheduleReminders(f.ctx))
	f.dispatch(true)
	f.expect(1, 13, "пробный период")
	f.dispatch(true)
	f.expect(2, 11, "Анна · Пробная · "+mskDate(until))
	f.dispatch(false)
	f.exec("UPDATE franchise_notices SET attempted=now()-interval '25 hours'")
	f.must(f.scheduleReminders(f.ctx))
	f.dispatch(false)
	f.exec("UPDATE franchise_notices SET attempted=now()-interval '49 hours'")
	f.must(f.scheduleReminders(f.ctx))
	f.dispatch(true)
	f.expect(3, 13, "пробный период")
	f.dispatch(false)
	a := f.users[name]
	a.ExpireAt = until.Add(24 * time.Hour)
	f.users[name] = a
	f.exec("UPDATE franchise_access SET expires=$1 WHERE chat=11", a.ExpireAt)
	f.must(f.scheduleReminders(f.ctx))
	f.dispatch(true)
	f.expect(4, 11, mskDate(a.ExpireAt))
	f.dispatch(false)
}
