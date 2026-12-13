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
