package telegram

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type roundtrip func(*http.Request) (*http.Response, error)

func (f roundtrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestChatRules(t *testing.T) {
	for _, r := range []Recipient{{"0", ""}, {"-0", ""}, {"100", "-1"}, {"1", "02"}, {"@other", ""}, {"1", "2147483648"}} {
		if r.Valid() {
			t.Fatal(r)
		}
	}
	r := Recipient{"-1000000000001", "7"}
	if !r.Valid() || ValidRecipients([]Recipient{r, r}) || ValidRecipients(make([]Recipient, 6)) {
		t.Fatal("recipient bounds")
	}
}
func TestVerifyAndSend(t *testing.T) {
	orig := http.DefaultTransport
	defer func() { http.DefaultTransport = orig }()
	key := "100:fake_secret"
	r := Recipient{Chat: "-100002", Topic: "678"}
	sent := 0
	http.DefaultTransport = roundtrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.telegram.org" || req.Method != "POST" {
			t.Fatal("wrong endpoint")
		}
		w := httptest.NewRecorder()
		switch req.URL.Path {
		case "/bot" + key + "/getMe":
			w.WriteString(`{"ok":true,"result":{"id":100,"username":"BotTest","is_bot":true}}`)
		case "/bot" + key + "/getChat":
			w.WriteString(`{"ok":true,"result":{"id":-100002}}`)
		case "/bot" + key + "/sendMessage":
			if req.FormValue("message_thread_id") != "678" || req.FormValue("chat_id") != r.Chat || req.FormValue("text") != "hello" {
				t.Fatal("bad target")
			}
			sent++
			w.WriteString(`{"ok":true}`)
		default:
			return nil, errors.New(req.URL.String())
		}
		return w.Result(), nil
	})
	if user, e := Verify(t.Context(), key, []Recipient{r}); e != nil || user != "BotTest" || sent != 0 {
		t.Fatal("verify")
	}
	if Send(t.Context(), key, r, "hello") != nil || sent != 1 {
		t.Fatal("send")
	}
	if e := Send(t.Context(), key+"bad", r, "hello"); e == nil || strings.Contains(e.Error(), key) {
		t.Fatal("token leak")
	}
}
