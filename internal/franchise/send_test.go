package franchise

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/looksmm/AxottleV2-sdk/botpoll"
)

func TestMenuIcons(t *testing.T) {
	for _, v := range []string{"", "-", "5134602083466479299", "🚀", "🇷🇺", "👨‍👩‍👦", "👩🏼‍💻", "⬅️"} {
		if !validIcon(v) {
			t.Errorf("rejected %q", v)
		}
	}
	for _, v := range []string{"0", "001", "18446744073709551616", "hi", "🇷", "🚀🚀", "<b>", "👩‍"} {
		if validIcon(v) {
			t.Errorf("accepted %q", v)
		}
	}
	c := Config{}
	b := c.key("Купить", "buy")
	if b["icon_custom_emoji_id"] != "5134483443584861960" || b["style"] != "success" {
		t.Fatal(b)
	}
	c.Icons = map[string]string{"buy": "-", "plan": "🚀", "support": "5134175189487060488"}
	if c.key("Купить", "buy")["icon_custom_emoji_id"] != nil || c.key("Тариф", "plan:abc")["text"] != "🚀 Тариф" {
		t.Fatal("default override")
	}
	if k := c.decorate(obj{"text": "Купить"}, "buy", "🥇"); k["text"] != "🥇 Купить" {
		t.Fatal(k)
	}
	link := c.url("Связаться", "support", "https://example.org")
	if link["icon_custom_emoji_id"] != c.Icons["support"] {
		t.Fatal(link)
	}
	rows := [][]obj{{b, link}}
	if !simpleKeys(rows) || simpleKeys(rows) || b["callback_data"] != "buy" || link["url"] != "https://example.org" || b["text"] != "🛒 Купить" {
		t.Fatal(rows)
	}
}

// Exercise a service published before Icons and ImageVersion existed.
func checkMenus(t *testing.T, s Service, x Record, node, otherID string) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(sql string, args ...any) { t.Helper(); _, err := s.DB.ExecContext(ctx, sql, args...); must(err) }
	_, err := s.Lease(ctx, x.Project, node, "owner")
	must(err)
	const banner = "https://example.org/main.jpg"
	const second = "https://example.org/about.jpg"
	home := Screen{Text: "Home", Image: banner, Buttons: []Button{{Label: "Поддержка", Action: "support"}}}
	screens := map[string]Screen{"active": home, "new": home, "about": {Text: "About", Image: second}}
	save := func() {
		exec(`UPDATE franchise_services SET live=jsonb_set(live,'{Screens}',$2::jsonb) WHERE id=$1`, x.ID, Encode(screens))
	}
	save()
	prev := callBot
	defer func() { callBot = prev }()
	var methods []string
	var data []obj
	var fail error
	file := "big"
	callBot = func(_ context.Context, _, method string, payload, out any) error {
		methods = append(methods, method)
		var body obj
		must(json.Unmarshal(Encode(payload), &body))
		data = append(data, body)
		if method == "answerCallbackQuery" {
			return nil
		}
		if e := fail; e != nil {
			fail = nil
			return e
		}
		if method == "sendPhoto" || method == "editMessageMedia" {
			return json.Unmarshal(Encode(obj{"photo": []obj{{"file_id": file, "file_unique_id": "unique-" + file, "width": 200, "height": 120}, {"file_id": "small", "width": 10, "height": 10}}}), out)
		}
		return nil
	}
	check := func(want string) []obj {
		t.Helper()
		if got := strings.Join(methods, ","); got != want {
			t.Fatalf("methods %q, want %q", got, want)
		}
		result := data
		methods = nil
		data = nil
		return result
	}
	chat := obj{"id": 17, "type": "private"}
	act := func(uid int, action string, hasPhoto bool) {
		t.Helper()
		v := obj{"update_id": uid}
		if action == "" {
			v["message"] = obj{"from": chat, "chat": chat, "text": "/start"}
		} else {
			msg := obj{"chat": chat, "message_id": 501}
			if hasPhoto {
				msg["photo"] = []obj{{"file_id": "rotated", "file_unique_id": "unique-big"}}
			}
			v["callback_query"] = obj{"id": "cb", "from": chat, "data": action, "message": msg}
		}
		must(s.Event(ctx, x.Project, node, "owner", botpoll.Request{ID: x.ID, Epoch: x.Published, Update: Encode(v)}))
	}
	act(100, "", false)
	if b := check("sendPhoto")[0]; b["photo"] != banner || !strings.Contains(string(Encode(b)), "5134642413209390485") {
		t.Fatal(b)
	}
	must(s.Init(ctx))
	if p, e := s.photo(ctx, otherID, hash(banner+"\n")); e != nil || p.File != "" {
		t.Fatal("photo crossed bot boundary", e)
	}
	act(101, "", false)
	if b := check("sendPhoto")[0]; b["photo"] != "big" {
		t.Fatal(b)
	}
	act(102, "home", true)
	if b := check("answerCallbackQuery,editMessageCaption")[1]; b["message_id"] != float64(501) || b["caption"] != "Home" {
		t.Fatal(b)
	}
	act(102, "home", true)
	check("")
	act(103, "support", true)
	check("answerCallbackQuery,editMessageCaption")
	act(104, "support", false)
	check("answerCallbackQuery,editMessageText")
	file = "other"
	act(105, "about", true)
	if b := check("answerCallbackQuery,editMessageMedia")[1]; b["media"].(obj)["media"] != second {
		t.Fatal(b)
	}
	act(106, "about", false)
	if b := check("answerCallbackQuery,sendPhoto")[1]; b["photo"] != "other" || b["message_id"] != nil {
		t.Fatal(b)
	}
	fail = botpoll.ErrNotModified
	act(107, "support", false)
	check("answerCallbackQuery,editMessageText")
	fail = botpoll.ErrNotEditable
	act(108, "support", false)
	if b := check("answerCallbackQuery,editMessageText,sendMessage")[2]; b["message_id"] != nil {
		t.Fatal(b)
	}
	fail = botpoll.ErrImage
	file = "refreshed"
	act(109, "", false)
	if b := check("sendPhoto,sendPhoto"); b[0]["photo"] != "big" || b[1]["photo"] != banner {
		t.Fatal(b)
	}
	act(110, "", false)
	if b := check("sendPhoto")[0]; b["photo"] != "refreshed" {
		t.Fatal(b)
	}
	fail = botpoll.ErrDecorations
	act(111, "support", false)
	if b := check("answerCallbackQuery,editMessageText,editMessageText"); strings.Contains(string(Encode(b[2])), "icon_custom_emoji_id") {
		t.Fatal(b)
	}
	home.ImageVersion = "rev2"
	screens["active"], screens["new"] = home, home
	save()
	act(112, "", false)
	if b := check("sendPhoto")[0]; b["photo"] != banner {
		t.Fatal(b)
	}
	fail = &botpoll.RetryAfter{Seconds: 10}
	act(113, "support", false)
	check("answerCallbackQuery,editMessageText")
	var waiting bool
	must(s.DB.QueryRowContext(ctx, `SELECT send_after>now() AND q.due>now() AND q.attempt=1 FROM franchise_services f JOIN franchise_replies q ON q.service=f.id WHERE f.id=$1 AND q.update_id=113`, x.ID).Scan(&waiting))
	if !waiting || s.flush(ctx, x.ID) {
		t.Fatal("rate limit not respected")
	}
	act(114, "support", false)
	check("answerCallbackQuery")
	exec("UPDATE franchise_services SET send_after=NULL WHERE id=$1", x.ID)
	exec("UPDATE franchise_replies SET due=now() WHERE service=$1", x.ID)
	if !s.flush(ctx, x.ID) || !s.flush(ctx, x.ID) || s.flush(ctx, x.ID) {
		t.Fatal("unexpected queue state")
	}
	if b := check("editMessageText,editMessageText"); strings.Contains(string(Encode(b)), "icon_custom_emoji_id") {
		t.Fatal("previously rejected icons retried")
	}
	act(115, "account", true)
	card := check("answerCallbackQuery,editMessageCaption")[1]
	if !strings.Contains(card["caption"].(string), "Основная подписка") || !strings.Contains(string(Encode(card["caption_entities"])), "5134658978898249174") {
		t.Fatal("menu did not resolve account with custom emoji")
	}
	fail = botpoll.ErrDecorations
	act(116, "account", false)
	retry := check("answerCallbackQuery,editMessageText,editMessageText")
	if retry[1]["entities"] == nil || retry[2]["entities"] != nil || !strings.Contains(retry[2]["text"].(string), "Основная подписка") || !strings.Contains(string(Encode(retry[2]["reply_markup"])), "https://team.example.org/abc") {
		t.Fatal("emoji fallback lost the account")
	}
	fail = context.DeadlineExceeded
	act(117, "support", false)
	check("answerCallbackQuery,editMessageText")
	if s.flush(ctx, x.ID) {
		t.Fatal("ambiguous response replayed")
	}
	// In production the transport returns as soon as the event and reply are
	// durable. A full notification channel must not drop or reorder a message.
	check("")
	s.Replies = make(chan string, 1)
	act(118, "support", false)
	act(119, "about", false)
	check("answerCallbackQuery,answerCallbackQuery")
	if len(s.Replies) != 1 || <-s.Replies != x.ID {
		t.Fatal("outbox not signalled")
	}
	if !s.flush(ctx, x.ID) || !s.flush(ctx, x.ID) || s.flush(ctx, x.ID) {
		t.Fatal("async delivery count")
	}
	check("editMessageText,sendPhoto")

}

func TestPythonMessageEmoji(t *testing.T) {
	var defaults struct{ About, Help Screen }
	if err := json.Unmarshal(Defaults(), &defaults); err != nil {
		t.Fatal(err)
	}
	c := Config{}
	fields := strings.NewReplacer("{max_devices}", "15", "{name}", "👋 <b>& ⭐️")
	body := c.screenMessage(7, "about", defaults.About.Text, fields)
	ids := []string{"5134178204554102435", "5134118513098622450", "5134448482551072071", "5134602766366279491", "5134495186025448714"}
	if len(body.Entities) != len(ids) {
		t.Fatal("about template did not keep all custom emoji")
	}
	units := utf16.Encode([]rune(body.Text))
	for i, e := range body.Entities {
		if e.ID != ids[i] || e.Type != "custom_emoji" || e.Length == 0 || e.Offset+e.Length > len(units) {
			t.Fatal("custom emoji range", i)
		}
		if got := string(utf16.Decode(units[e.Offset : e.Offset+e.Length])); !validIcon(got) {
			t.Fatalf("invalid emoji %q", got)
		}
	}
	help := c.screenMessage(7, "help", defaults.Help.Text, fields)
	if len(help.Entities) != 1 || help.Entities[0].ID != "5134642413209390485" {
		t.Fatal("missing help icon")
	}
	for _, op := range []struct {
		method      string
		msg         int64
		image, file string
	}{
		{"sendMessage", 0, "", ""}, {"editMessageText", 1, "", ""}, {"sendPhoto", 0, "img", ""}, {"sendPhoto", 1, "img", ""}, {"editMessageCaption", 1, "", "file"}, {"editMessageMedia", 1, "img", "file"},
	} {
		body.Message, body.Image, body.Current.File = op.msg, op.image, op.file
		var queued reply
		if e := json.Unmarshal(Encode(body), &queued); e != nil {
			t.Fatal(e)
		}
		method, data := queued.request(photoSize{})
		name := "entities"
		if op.image != "" || op.file != "" {
			name = "caption_entities"
		}
		if method == "editMessageMedia" {
			data = data["media"].(obj)
		}
		if method != op.method || string(Encode(data[name])) != string(Encode(body.Entities)) || data["parse_mode"] != nil {
			t.Fatal("lost formatting", op.method)
		}
	}
	c.Icons = map[string]string{"msg_brand": "-", "msg_about": "☀️", "msg_actions": "5134474814995563968"}
	r := c.screenMessage(42, "active", "⭐️ {name}\n⭐️ О сервисе\n⭐️ Действия", fields)
	if len(r.Entities) != 1 || r.Entities[0].ID != "5134474814995563968" || !strings.HasPrefix(r.Text, "👋 <b>& ⭐️\n☀️ О сервисе") {
		t.Fatal("custom template override or injection")
	}
}
