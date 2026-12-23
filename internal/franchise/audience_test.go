package franchise

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-sdk/botpoll"
)

func (f *noticeTest) audience(in AudienceInput) []byte {
	f.t.Helper()
	in.ID, in.Project = f.id, f.pid
	out, e := f.Service.Audience(f.ctx, "owner", in)
	f.must(e)
	return Encode(out)
}
func TestAudienceScopeAndBalance(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.chat(12, "/start ref_11")
	f.access(11, 101, "main", time.Now().Add(time.Hour))
	f.access(11, 102, "wl", time.Now().Add(time.Hour))
	if _, e := f.Service.Audience(f.ctx, "owner", AudienceInput{Project: uid(), ID: f.id, Action: "users"}); !errors.Is(e, ErrAccess) {
		t.Fatal(e)
	}
	f.exec("INSERT INTO franchise_services(id,project_id,revision,draft) VALUES('other',$1,1,'{}')", f.pid)
	f.exec("INSERT INTO franchise_clients(service,chat,first_name) VALUES('other',11,'private-name')")
	var result struct {
		Total, Active int
		Rows          []struct {
			Chat   int64
			Online *bool
		}
	}
	users := f.audience(AudienceInput{Action: "users", Filter: audienceFilter{Group: "active"}})
	f.must(json.Unmarshal(users, &result))
	if result.Total != 1 || result.Active != 1 || len(result.Rows) != 1 || result.Rows[0].Online != nil || strings.Contains(string(users), "private-name") {
		t.Fatal(string(users))
	}
	a := f.users[userName(f.id, 11, "wl")]
	now := time.Now()
	a.UserTraffic = &trafficUsage{OnlineAt: &now}
	f.users[a.Username] = a
	f.audience(AudienceInput{Action: "sync"})
	f.must(json.Unmarshal(f.audience(AudienceInput{Action: "users", Filter: audienceFilter{Group: "online"}}), &result))
	if result.Total != 1 || result.Rows[0].Online == nil || !*result.Rows[0].Online {
		t.Fatal(result)
	}
	if strings.Contains(string(f.audience(AudienceInput{Action: "profile", Chat: 11})), "issued") {
		t.Fatal("secret in profile")
	}
	if !strings.Contains(string(f.audience(AudienceInput{Action: "link", Chat: 11, Slot: "wl"})), "client.invalid/issued") {
		t.Fatal("no published URL")
	}
	f.exec("UPDATE franchise_access SET remote_id=404 WHERE service=$1 AND slot='wl'", f.id)
	if _, e := f.Service.Audience(f.ctx, "owner", AudienceInput{Project: f.pid, ID: f.id, Action: "link", Chat: 11, Slot: "main"}); e == nil {
		t.Fatal("wrong account")
	}
	rate := 0
	f.audience(AudienceInput{Action: "rate", Chat: 11, Rate: &rate})
	for i := 1; i <= 2; i++ {
		id := uid()
		f.exec("INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid) VALUES($1,$2,12,'{}',19900,'RUB','paid',now())", id, f.id)
		tx, e := f.DB.BeginTx(f.ctx, nil)
		f.must(e)
		f.must(finishDelivery(f.ctx, tx, order{ID: id, Live: f.live}))
		f.must(tx.Commit())
		f.audience(AudienceInput{Action: "ban", Chat: 11, Banned: true})
	}
	f.check("SELECT count(*)=1 AND max(percent)=0 FROM franchise_referrals WHERE service=$1", f.id)
	f.audience(AudienceInput{Action: "ban", Chat: 11})
	adj := AudienceInput{Project: f.pid, ID: f.id, Action: "adjust", Chat: 11, Request: strings.Repeat("x", 36), Reason: "manual", Amount: 899}
	f.audience(adj)
	f.audience(adj)
	adj.Request = strings.Repeat("y", 36)
	adj.Amount = -900
	if _, e := f.Service.Audience(f.ctx, "owner", adj); !errors.Is(e, errFunds) {
		t.Fatal(e)
	}
	if !strings.Contains(f.chat(11, "/invite").Text, "8,99") {
		t.Fatal("balance")
	}
	var days []struct{ Joined, Buyers, Revenue, Converted int }
	f.must(json.Unmarshal(f.audience(AudienceInput{Action: "stats", Filter: audienceFilter{Days: 7}}), &days))
	if len(days) != 7 || days[0].Joined != 2 || days[0].Buyers != 1 || days[0].Revenue != 39800 || days[0].Converted != 1 {
		t.Fatal(days)
	}
}
func TestAudienceCampaign(t *testing.T) {
	f := newNoticeTest(t)
	for _, n := range []int64{11, 12, 13, 14, 15} {
		f.chat(n, "/start")
	}
	f.audience(AudienceInput{Action: "ban", Chat: 15, Banned: true})
	// A legacy column must not change the preview or final delivery.
	f.exec("UPDATE franchise_clients SET mute_mail=true WHERE service=$1", f.id)
	var preview struct {
		ID                      string
		Ready, Missing, Matched int
	}
	in := AudienceInput{ID: f.id, Project: f.pid, Action: "preview", Mail: mailSpec{Text: "Дата {дата}"}}
	f.must(json.Unmarshal(f.audience(in), &preview))
	if preview.Ready != 0 || preview.Missing != 4 || preview.Matched != 5 {
		t.Fatal(preview)
	}
	in.Mail.Text = "Привет, {имя}"
	f.must(json.Unmarshal(f.audience(in), &preview))
	if preview.Ready != 4 {
		t.Fatal(preview)
	}
	f.chat(16, "/start")
	in.Request = preview.ID
	in.Action = "start"
	f.audience(in)
	if _, e := f.Service.Audience(f.ctx, "owner", in); !errors.Is(e, errStale) {
		t.Fatal("duplicate launch", e)
	}
	in.Action = "pause"
	f.audience(in)
	if more, e := f.dispatchMail(f.ctx); more || e != nil {
		t.Fatal(more, e)
	}
	in.Action = "resume"
	f.audience(in)
	f.audience(AudienceInput{Action: "ban", Chat: 11, Banned: true})
	old := mailHTTP
	t.Cleanup(func() { mailHTTP = old })
	calls := 0
	mailHTTP = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		defer r.Body.Close()
		var body obj
		f.must(json.NewDecoder(r.Body).Decode(&body))
		if body["reply_markup"] != nil {
			t.Fatal("unexpected action in buttonless campaign")
		}
		switch calls {
		case 1:
			return &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader(`{"parameters":{"retry_after":2}}`))}, nil
		case 2:
			return nil, io.ErrUnexpectedEOF
		case 3:
			return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	})}
	for range 5 {
		more, e := f.dispatchMail(f.ctx)
		f.must(e)
		if !more {
			t.Fatal("work unexpectedly stopped", calls)
		}
		if calls == 1 {
			f.check("SELECT send_after>now() FROM franchise_services WHERE id=$1", f.id)
			f.exec("UPDATE franchise_services SET send_after=NULL WHERE id=$1", f.id)
			f.exec("UPDATE franchise_recipients SET due=now() WHERE campaign=$1 AND state='pending'", preview.ID)
		}
	}
	f.must(f.settleMail(f.ctx))
	f.check("SELECT count(*)=1 FROM franchise_clients WHERE service=$1 AND blocked", f.id)
	data := string(f.audience(AudienceInput{Action: "campaigns"}))
	for _, key := range []string{"unknown", "sent", "blocked", "skipped"} {
		if !strings.Contains(strings.ReplaceAll(data, " ", ""), `"`+key+`":1`) {
			t.Fatal(data)
		}
	}
	if calls != 4 || !strings.Contains(data, "done") {
		t.Fatal(data)
	}
}
func TestAudienceChannel(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.exec("UPDATE franchise_services SET bot_id=123456,owner='agent',lease_until=now()+interval '10 minutes' WHERE id=$1", f.id)
	status := "left"
	rights := true
	callBot = func(ctx context.Context, key, method string, payload, out any) error {
		switch method {
		case "getChat":
			return json.Unmarshal([]byte(`{"type":"channel","id":-1001234567890,"title":"Test","username":"example"}`), out)
		case "getChatMember":
			chat := payload.(obj)["user_id"].(int64)
			state := status
			if chat == 123456 && rights {
				state = "administrator"
			}
			return json.Unmarshal(Encode(obj{"status": state, "user": obj{"id": chat}}), out)
		}
		return fmt.Errorf("unexpected method %s", method)
	}
	f.Replies = make(chan string, 10)
	rule := channelRule{Mode: "entry", Handle: "@example", Channel: -1001234567890}
	f.audience(AudienceInput{Action: "check", Channel: rule})
	f.audience(AudienceInput{Action: "saveChannel", Channel: rule})
	event := func(id int, text string) {
		u := obj{"update_id": id, "message": obj{"chat": obj{"type": "private", "id": 12}, "from": obj{"id": 12, "username": "new_user"}, "text": text}}
		f.must(f.Event(f.ctx, f.pid, "n", "agent", botpoll.Request{ID: f.id, Epoch: 1, Update: Encode(u)}))
	}
	event(1, "/start 11")
	event(2, "/trial")
	f.check("SELECT ref=11 AND pending_action='trial' AND username='new_user' FROM franchise_clients WHERE service=$1 AND chat=12", f.id)
	rights = false
	event(3, "/check_channel")
	f.check("SELECT fault FROM franchise_channel WHERE service=$1", f.id)
	f.check("SELECT count(*)=0 FROM franchise_orders WHERE service=$1", f.id)
	rights = true
	status = "member"
	event(4, "/check_channel")
	event(5, "/trial")
	f.check("SELECT count(*)=1 FROM franchise_orders WHERE service=$1 AND currency='TRIAL'", f.id)
	f.live.Cabinet = &Cabinet{Enabled: true}
	f.exec("UPDATE franchise_services SET live=$1", Encode(f.live))
	status = "left"
	event(6, "/start cabinet")
	f.check("SELECT count(*)=0 FROM franchise_login")
	f.check("SELECT pending_action='login' FROM franchise_clients WHERE chat=12")
	status = "member"
	event(7, "/check_channel")
	f.check("SELECT count(*)=1 FROM franchise_login WHERE chat=12")
	f.check("SELECT pending_action='' FROM franchise_clients WHERE chat=12")
}
func TestAudienceMigration(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.chat(12, "/start")
	f.exec("UPDATE franchise_services SET bot_id=123456 WHERE id=$1", f.id)
	in := AudienceInput{Action: "report", ID: f.id, Project: f.pid}
	f.must(json.Unmarshal([]byte(`{"Bot":123456,"Cutoff":"2025-01-01T00:00:00Z","Rows":[{"Chat":11,"Balance":1200,"Days":3,"Rate":0},{"Chat":12,"Ref":11}]}`), &in.Import))
	var report struct {
		Ready   bool
		Request string
	}
	f.must(json.Unmarshal(f.audience(in), &report))
	if !report.Ready {
		t.Fatal(report)
	}
	f.check("SELECT count(*)=0 FROM franchise_opening")
	in.Action = "import"
	in.Request = report.Request
	f.audience(in)
	if _, e := f.Service.Audience(f.ctx, "owner", in); !errors.Is(e, errMigration) {
		t.Fatal("duplicate", e)
	}
	f.check("SELECT ref=11 FROM franchise_clients WHERE service=$1 AND chat=12", f.id)
	f.check("SELECT count(*)=1 AND min(amount)=1200 FROM franchise_adjustments WHERE service=$1", f.id)
	f.access(11, 101, "main", time.Now().UTC().Truncate(time.Millisecond).Add(time.Hour))
	more, e := f.nextReferral(f.ctx)
	f.must(e)
	if !more {
		t.Fatal("no opening grant")
	}
	f.check("SELECT granted IS NOT NULL FROM franchise_opening WHERE chat=11")
}

func TestAudienceRestoreAndPairing(t *testing.T) {
	f := newNoticeTest(t)
	f.exec("UPDATE franchise_services SET username='testbot' WHERE id=$1", f.id)
	f.chat(11, "/start")
	f.chat(12, "/start")
	var pair struct{ URL string }
	f.must(json.Unmarshal(f.audience(AudienceInput{Action: "pair"}), &pair))
	code := strings.TrimPrefix(pair.URL, "https://t.me/testbot?start=")
	f.chat(11, "  /start@Fixture_Bot   "+code+"  ")
	f.chat(12, "/start "+code)
	var p struct{ ID string }
	f.must(json.Unmarshal(f.audience(AudienceInput{Action: "preview", Filter: audienceFilter{IDs: []int64{12}}, Mail: mailSpec{Text: "test"}}), &p))
	in := AudienceInput{ID: f.id, Project: f.pid, Action: "test", Request: p.ID, Chat: 12}
	if _, err := f.Service.Audience(f.ctx, "owner", in); !errors.Is(err, errMail) {
		t.Fatal(err)
	}
	in.Chat = 11
	f.audience(in)
	if len(f.sent) != 1 || f.sent[0].Chat != 11 {
		t.Fatal("test sent to wrong user")
	}
	var withButton struct{ ID string }
	f.must(json.Unmarshal(f.audience(AudienceInput{Action: "preview", Mail: mailSpec{Text: "test", Button: "Меню", Action: "home"}}), &withButton))
	callBot = func(_ context.Context, _, method string, payload, _ any) error {
		rows := payload.(obj)["reply_markup"].(obj)["inline_keyboard"].([][]obj)
		if method != "sendMessage" || len(rows) != 1 || len(rows[0]) != 1 || rows[0][0]["callback_data"] != "home" {
			t.Fatal(method, rows)
		}
		return nil
	}
	f.audience(AudienceInput{Action: "test", Request: withButton.ID, Chat: 11})
	in.Action = "start"
	f.audience(in)
	f.check("SELECT count(*)=1 AND min(chat)=12 FROM franchise_recipients WHERE campaign=$1", p.ID)
	f.exec("UPDATE franchise_recipients SET state='sending' WHERE campaign=$1", p.ID)
	// Exercise the real restore branch inside the disposable schema.
	restore := strings.Replace(schema, "current_database() ~ '^axottle_restore_[a-f0-9]{24}$'", "true", 1)
	f.exec(restore)
	f.check("SELECT state='paused' FROM franchise_campaigns WHERE id=$1", p.ID)
	f.check("SELECT state='unknown' FROM franchise_recipients WHERE campaign=$1", p.ID)
	f.check("SELECT count(*)=0 FROM franchise_pairing")
	in.Action = "resume"
	f.audience(in)
	f.exec(restore)
	f.check("SELECT state='running' FROM franchise_campaigns WHERE id=$1", p.ID)
}

func TestAudienceConcurrentDebits(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	in := AudienceInput{ID: f.id, Project: f.pid, Action: "adjust", Amount: 1000, Reason: "balance", Chat: 11, Request: "test" + uid()}
	f.audience(in)
	in.Amount = -700
	done := make(chan error, 2)
	for range 2 {
		go func(v AudienceInput) {
			v.Request = "test" + uid()
			_, err := f.Service.Audience(f.ctx, "owner", v)
			done <- err
		}(in)
	}
	first, second := <-done, <-done
	if !(first == nil && errors.Is(second, errFunds) || second == nil && errors.Is(first, errFunds)) {
		t.Fatal(first, second)
	}
	f.check("SELECT sum(amount)=300 FROM franchise_adjustments WHERE service=$1", f.id)
}

func TestChannelCallbackWithBanner(t *testing.T) {
	f := newNoticeTest(t)
	f.Replies = make(chan string, 1)
	const banner = "https://example.org/welcome.jpg"
	f.live.Screens = map[string]Screen{"new": {Text: "Добро пожаловать", Image: banner}}
	f.exec("UPDATE franchise_services SET live=$1,bot_id=123456,owner='agent',lease_until=now()+interval '10 minutes' WHERE id=$2", Encode(f.live), f.id)
	f.exec("INSERT INTO franchise_channel(service,version,mode,channel,handle,title,prompt) VALUES($1,'v1','entry',-1001234567890,'@example','Test','')", f.id)
	status := "left"
	var ack obj
	var calls []string
	callBot = func(_ context.Context, _, method string, payload, out any) error {
		body := payload.(obj)
		switch method {
		case "getChatMember":
			chat := body["user_id"].(int64)
			state := status
			if chat == 123456 {
				state = "administrator"
			} else if status == "unavailable" {
				return errors.New("unavailable")
			}
			return json.Unmarshal(Encode(obj{"status": state, "user": obj{"id": chat}}), out)
		case "answerCallbackQuery":
			ack = body
			return nil
		case "sendMessage", "editMessageText":
			rows := body["reply_markup"].(obj)["inline_keyboard"].([][]obj)
			if len(rows) != 2 || len(rows[0]) != 1 || len(rows[1]) != 1 || rows[0][0]["url"] != "https://t.me/example" || rows[1][0]["callback_data"] != "check_channel" {
				t.Fatal(rows)
			}
			calls = append(calls, method)
			if method == "editMessageText" && status == "left" {
				return botpoll.ErrNotModified
			}
			return nil
		case "sendPhoto":
			if body["photo"] != banner || body["caption"] != "Добро пожаловать" || body["message_id"] != nil {
				t.Fatal(body)
			}
			calls = append(calls, method)
			return json.Unmarshal(Encode(obj{"photo": []obj{{"file_id": "banner", "file_unique_id": "unique"}}}), out)
		default:
			t.Fatalf("unexpected Telegram method %s", method)
		}
		return nil
	}
	chat := obj{"type": "private", "id": 11}
	for i, st := range []string{"left", "left", "unavailable", "member"} {
		status = st
		ack = nil
		event := obj{"update_id": i + 1}
		if i == 0 {
			event["message"] = obj{"chat": chat, "from": chat, "text": "/start"}
		} else {
			event["callback_query"] = obj{"id": "cb", "data": "check_channel", "from": chat, "message": obj{"chat": chat, "message_id": 51}}
		}
		f.must(f.Event(f.ctx, f.pid, "n", "agent", botpoll.Request{ID: f.id, Epoch: 1, Update: Encode(event)}))
		if i > 0 && ack["callback_query_id"] != "cb" {
			t.Fatal("missing callback", ack)
		}
		if i == 1 || i == 2 {
			want := "не найдена"
			if i == 2 {
				want = "Не удалось проверить"
			}
			if ack["show_alert"] != true || !strings.Contains(fmt.Sprint(ack["text"]), want) {
				t.Fatal(ack)
			}
		} else if ack["text"] != nil || ack["show_alert"] != nil {
			t.Fatal(ack)
		}
		if !f.flush(f.ctx, f.id) || f.flush(f.ctx, f.id) {
			t.Fatal("expected one durable reply")
		}
	}
	if strings.Join(calls, ",") != "sendMessage,editMessageText,editMessageText,sendPhoto" {
		t.Fatal(calls)
	}
	f.check("SELECT pending_action='' FROM franchise_clients WHERE service=$1 AND chat=11", f.id)
	f.check("SELECT fault='' AND media_fault='' FROM franchise_services WHERE id=$1", f.id)
}

func TestEntryGateCommandsAndBans(t *testing.T) {
	f, _ := cabinetFixture(t)
	f.live.Business.Partner = "44"
	f.exec("INSERT INTO franchise_channel(service,version,mode,channel,handle,title,prompt) VALUES($1,'v1','entry',-1001234567890,'@example','Test','')", f.id)
	for _, cmd := range []string{"/start account", "/start@fixture_bot cabinet", " /login@Fixture_Bot ", "/reminders_off", "/reminders", "/account", "/renew", "/support", "/help", "/paysupport", "/device:main:foo", "/devices:main", "/trial", "/partner", "/fp:balance", "/invite"} {
		msg := f.chat(11, cmd)
		if msg.ChannelVersion != "v1" || len(msg.Rows) != 1 || msg.Rows[0][0]["callback_data"] != "check_channel" || msg.LoginDigest != "" || msg.Manage != "" || msg.Account {
			t.Fatal(cmd, msg)
		}
	}
	f.check("SELECT NOT mute_reminders FROM franchise_clients WHERE chat=11")
	f.check("SELECT count(*)=0 FROM franchise_login")
	f.check("SELECT count(*)=0 FROM franchise_orders")
	if msg := f.chat(44, "/partner@fixture_bot"); msg.ChannelVersion != "" || !strings.Contains(msg.Text, "Кабинет партнёра") {
		t.Fatal(msg)
	}
	if msg := f.chat(44, "/account"); msg.ChannelVersion != "v1" {
		t.Fatal("partner used customer action")
	}
	f.audience(AudienceInput{Action: "ban", Banned: true, Chat: 11})
	for _, cmd := range []string{"/reminders_off", "/login", "/start cabinet", "/account", "/trial", "/devices:main", "/start account"} {
		msg := f.chat(11, cmd)
		if !strings.Contains(msg.Text, "ограничено") || msg.ChannelVersion != "" || len(msg.Rows) > 0 {
			t.Fatal(cmd, msg)
		}
	}
	f.check("SELECT NOT mute_reminders AND pending_action='' FROM franchise_clients WHERE chat=11")
	f.audience(AudienceInput{Action: "ban", Chat: 11})
	f.exec("UPDATE franchise_channel SET mode='trial',version='v2'")
	for _, cmd := range []string{"  /login@fixture_bot  ", " /start@Fixture_Bot    cabinet  "} {
		if msg := f.chat(11, cmd); msg.LoginDigest == "" {
			t.Fatal(cmd, msg)
		}
	}
	if msg := f.chat(11, "/trial@Fixture_Bot"); msg.ChannelVersion != "v2" {
		t.Fatal(msg)
	}
	if msg := f.chat(11, "/login@another_bot"); msg.Chat != 0 {
		t.Fatal("another bot mentioned")
	}
}

func TestAudienceSyncedWithoutVPNActivity(t *testing.T) {
	f := newNoticeTest(t)
	f.chat(11, "/start")
	f.access(11, 101, "main", time.Now().Add(time.Hour))
	f.audience(AudienceInput{Action: "sync"})
	var data struct {
		Verified, Online int
		Rows             []struct{ Online *bool }
	}
	f.must(json.Unmarshal(f.audience(AudienceInput{Action: "users"}), &data))
	if len(data.Rows) != 1 || data.Verified != 1 || data.Online != 0 || data.Rows[0].Online == nil || *data.Rows[0].Online {
		t.Fatal(data)
	}
	f.exec("UPDATE franchise_access SET synced=now()-interval '6 minutes',vpn_seen=now()")
	f.must(json.Unmarshal(f.audience(AudienceInput{Action: "users"}), &data))
	if data.Verified != 0 || data.Rows[0].Online != nil {
		t.Fatal(data)
	}
}
