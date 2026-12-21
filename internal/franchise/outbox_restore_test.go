package franchise

import (
	"context"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-sdk/botpoll"
)

// The same outbox can contain new and pre-restore JSON payloads.
func TestFranchiseOutboxCredentials(t *testing.T) {
	s := paidJourneyService(t)
	ctx := t.Context()
	pid, id := uid(), uid()
	defer lanes.Delete(id)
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
	c := Config{Name: "Shop", Domain: "shop.invalid", External: external, Cabinet: &Cabinet{Enabled: true}}
	exec("INSERT INTO projects(id,name) VALUES($1,$1)", pid)
	exec(`INSERT INTO franchise_services(id,project_id,revision,draft,live,published,running)
 VALUES ($1,$2,1,$3,$3,1,true)`, id, pid, Encode(c))
	exec("INSERT INTO franchise_clients(service,chat) VALUES($1,45),($1,46)", id)
	exec("INSERT INTO franchise_merchants(service,provider,shop,token_digest,enabled) VALUES($1,'cardlink','demo',$2,true)", id, uid())
	must(s.Vault.Put(ctx, botKey(id), "franchise_telegram", []byte("123456:"+uid()), nil))
	previous := callBot
	defer func() { callBot = previous }()
	var messages []obj
	var onAttempt func() error
	callBot = func(_ context.Context, _, method string, payload, _ any) error {
		if method != "sendMessage" && method != "editMessageText" {
			t.Fatal("unexpected Telegram request")
		}
		messages = append(messages, payload.(obj))
		if onAttempt != nil {
			action := onAttempt
			onAttempt = nil
			return action()
		}
		return nil
	}
	var seq int64
	queue := func(r reply) {
		t.Helper()
		seq++
		exec("INSERT INTO franchise_replies(service,update_id,epoch,payload) VALUES($1,$2,1,$3)", id, seq, Encode(r))
	}
	flush := func(want int) {
		t.Helper()
		messages = nil
		if !s.flush(ctx, id) || len(messages) != want {
			t.Fatalf("delivery count %d, want %d", len(messages), want)
		}
	}
	login := func() reply {
		t.Helper()
		tx, err := s.DB.BeginTx(ctx, nil)
		must(err)
		defer tx.Rollback()
		r, err := loginCode(ctx, tx, id, 45, c)
		must(err)
		must(tx.Commit())
		return r
	}
	// Legacy text-only entries must match the current code, even when two
	// requests were made before either message was sent.
	{
		old := login()
		old.LoginDigest = ""
		queue(old)
		current := login()
		current.LoginDigest = ""
		queue(current)
		flush(0)
		flush(1)
		if messages[0]["text"] != current.Text {
			t.Fatal("valid login was not preserved")
		}
		queue(current)
		_, err := s.exchange(ctx, owner{order: order{Service: id}, Epoch: 1}, strings.Split(current.Text, "\n\n")[1])
		must(err)
		flush(0)
		expired := login()
		expired.Text = "New login template"
		queue(expired)
		exec("UPDATE franchise_login SET expires=now()")
		flush(0)
		queue(login())
		exec("DELETE FROM franchise_login")
		queue(message(45, "Обычное уведомление"))
		flush(0)
		flush(1)
		if messages[0]["text"] != "Обычное уведомление" {
			t.Fatal("ordinary notification was lost")
		}
		// A temporary database error is not proof of revocation.
		current = login()
		queue(current)
		exec("ALTER TABLE franchise_login RENAME TO unavailable_login")
		messages = nil
		if s.flush(ctx, id) || len(messages) != 0 {
			t.Fatal("sent or dropped an unverifiable login")
		}
		exec("ALTER TABLE unavailable_login RENAME TO franchise_login")
		exec("UPDATE franchise_replies SET due=now()")
		flush(1)
		if messages[0]["text"] != current.Text || messages[0]["LoginDigest"] != nil {
			t.Fatal("retry changed the login or exposed internal metadata")
		}
	}
	link := func(chat int64) string {
		t.Helper()
		raw, err := s.issueLink(ctx, s.DB, id, chat, c, "")
		must(err)
		return "https://" + c.Domain + "/shop#code=" + raw
	}
	buy := func(url string) obj { return obj{"text": "Buy", "url": url} }
	support := obj{"text": "Support", "callback_data": "support"}
	invoice := buy("https://billing.invalid/invoice")
	menu := func(rows ...[]obj) reply { return keyboard(message(45, "Select"), rows) }
	expect := func(rows ...[]obj) {
		t.Helper()
		if len(messages) == 0 {
			t.Fatal("menu was lost")
		}
		markup, _ := messages[len(messages)-1]["reply_markup"].(obj)
		if len(rows) == 0 && markup != nil || len(rows) > 0 && string(Encode(markup["inline_keyboard"])) != string(Encode(rows)) {
			t.Fatal("wrong buttons in Telegram menu")
		}
	}
	// Keep adjacent non-shop buttons and the newest link for this chat.
	{
		old, current, other := link(45), link(45), link(46)
		queue(menu([]obj{buy(old)}, []obj{support, buy(other)}, []obj{buy(current), invoice}))
		flush(1)
		expect([]obj{support}, []obj{buy(current), invoice})
		queue(menu([]obj{buy(current)}))
		exec("UPDATE franchise_store_sessions SET expires=now()")
		flush(1)
		expect()
		queue(menu([]obj{buy(link(45)), invoice}))
		exec("DELETE FROM franchise_store_sessions")
		flush(1)
		expect([]obj{invoice})
	}
	// A refused edit may be retried as a fresh message by the same flush.
	{
		current := link(45)
		r := menu([]obj{buy(current), support})
		r.Message = 1
		queue(r)
		onAttempt = func() error {
			expect([]obj{buy(current), support})
			exec("DELETE FROM franchise_store_sessions")
			return botpoll.ErrNotEditable
		}
		flush(2)
		expect([]obj{support})
	}
}
