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
	f.chat(15, "/mail_off")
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
	f.chat(11, "/mail_off")
	old := mailHTTP
	t.Cleanup(func() { mailHTTP = old })
	calls := 0
	mailHTTP = &http.Client{Transport: payTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		defer r.Body.Close()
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
	f.chat(11, "/start "+code)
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
