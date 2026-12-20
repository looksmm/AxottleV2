package botpoll

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type stub func(*http.Request) (*http.Response, error)

func (s stub) RoundTrip(r *http.Request) (*http.Response, error) { return s(r) }

func TestAgentPoll(t *testing.T) {
	old := client
	defer func() { client = old }()
	token := "only-for-api"
	response := `{"ok":true,"result":[]}`
	client = &http.Client{Transport: stub(func(r *http.Request) (*http.Response, error) {
		var q struct{ Offset int64 }
		if r.Method != "POST" || r.URL.Host != "api.telegram.org" || r.URL.Path != "/bot"+token+"/getUpdates" || json.NewDecoder(r.Body).Decode(&q) != nil || q.Offset != 123 {
			t.Fatal("invalid polling request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response)), Header: make(http.Header)}, nil
	})}
	a := Assignment{ID: "service", Epoch: 7, Cursor: 123, Token: token}
	stop := errors.New("stop")
	var got []Request
	relay := func(ctx context.Context, r Request) error {
		raw, _ := json.Marshal(r)
		if strings.Contains(string(raw), token) || r.Session != "worker" || r.ID != a.ID || r.Epoch != 7 {
			t.Fatal("bad relay metadata")
		}
		var v Request
		if json.Unmarshal(raw, &v) != nil {
			t.Fatal("bad relay encoding")
		}
		got = append(got, v)
		if len(v.Update) > 0 {
			return stop
		}
		return nil
	}
	poll := func() error { return Poll(context.Background(), a, "worker", relay) }
	if poll() != nil || len(got) != 1 || got[0].Update != nil || got[0].Fault != "" {
		t.Fatal("idle heartbeat")
	}
	response = `{"ok":false}`
	if poll() == nil || len(got) != 2 || got[1].Fault != "telegram" || got[1].Update != nil {
		t.Fatal("missing fault")
	}
	response = `{"ok":true,"result":[{"update_id":123},{"update_id":124}]}`
	if poll() != stop || len(got) != 3 || string(got[2].Update) != `{"update_id":123}` {
		t.Fatal("advanced past failed relay")
	}
}

func TestTelegramRecovery(t *testing.T) {
	old := client
	defer func() { client = old }()
	for _, tc := range []struct {
		code int
		msg  string
		want error
	}{
		{400, "message is not modified", ErrNotModified},
		{400, "message to edit not found", ErrNotEditable},
		{400, "wrong file identifier/HTTP URL specified", ErrImage},
		{400, "BUTTON_ICON_CUSTOM_EMOJI_ID_INVALID", ErrDecorations},
		{400, "CUSTOM_EMOJI_NOT_ALLOWED", ErrDecorations},
		{429, "Too Many Requests", nil},
		{500, "message can't be edited", nil},
	} {
		client = &http.Client{Transport: stub(func(r *http.Request) (*http.Response, error) {
			raw, _ := json.Marshal(map[string]any{"ok": false, "error_code": tc.code, "description": "private " + tc.msg, "parameters": map[string]int{"retry_after": 17}})
			return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
		})}
		err := Call(t.Context(), "secret", "editMessageText", nil, nil)
		if err == nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "secret") {
			t.Fatal("unsafe error")
		}
		if tc.want != nil && !errors.Is(err, tc.want) {
			t.Error(tc.msg, err)
		}
		var throttle *RetryAfter
		if tc.code == 429 && (!errors.As(err, &throttle) || throttle.Seconds != 17) {
			t.Fatal("lost rate limit")
		}
		if tc.code == 500 && errors.Is(err, ErrNotEditable) {
			t.Fatal("ambiguous response")
		}
	}
}

func TestPhotoMultipart(t *testing.T) {
	old := client
	defer func() { client = old }()
	for _, method := range []string{"sendPhoto", "editMessageMedia", "setMyProfilePhoto"} {
		fields := map[string]any{"chat_id": int64(12), "caption": "Тест", "photo": "attach://artwork", "reply_markup": map[string]any{"inline_keyboard": [][]any{}}}
		if method == "editMessageMedia" {
			delete(fields, "photo")
			fields["media"] = map[string]string{"type": "photo", "media": "attach://artwork", "caption": "Тест"}
		}
		if method == "setMyProfilePhoto" {
			fields = map[string]any{"photo": map[string]string{"type": "static", "photo": "attach://artwork"}}
		}
		client = &http.Client{Transport: stub(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/botx/"+method || r.ParseMultipartForm(1<<20) != nil {
				t.Fatal("multipart request")
			}
			f, h, e := r.FormFile("artwork")
			if e != nil {
				t.Fatal(e)
			}
			defer f.Close()
			b, _ := io.ReadAll(f)
			if string(b) != "jpeg data" || h.Header.Get("Content-Type") != "image/jpeg" {
				t.Fatal("file")
			}
			for k, v := range fields {
				want, ok := v.(string)
				if !ok {
					j, _ := json.Marshal(v)
					want = string(j)
				}
				if got := r.FormValue(k); got != want {
					t.Fatalf("%s: %q, want %q", k, got, want)
				}
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":true}`))}, nil
		})}
		var accepted bool
		if e := Call(t.Context(), "x", method, PhotoUpload{fields, []byte("jpeg data")}, &accepted); e != nil || !accepted {
			t.Fatal(e)
		}
	}
}
