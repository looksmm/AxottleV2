// Package botpoll contains only the Telegram transport. No Remnawave or billing credentials leave Core.
package botpoll

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

type Assignment struct {
	ID, Token     string
	Epoch, Cursor int64
}
type Request struct {
	Session string
	ID      string
	Epoch   int64
	Update  json.RawMessage `json:"Update,omitempty"`
	Fault   string
}

var client = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func Call(ctx context.Context, key, method string, body, out any) error {
	raw, _ := json.Marshal(body)
	req, e := http.NewRequestWithContext(ctx, "POST", "https://api.telegram.org/bot"+key+"/"+method, bytes.NewReader(raw))
	if e != nil {
		return errors.New("bot request")
	}
	req.Header.Set("Content-Type", "application/json")
	res, e := client.Do(req)
	if e != nil {
		return errors.New("telegram unavailable")
	}
	defer res.Body.Close()
	var env struct {
		OK     bool
		Result json.RawMessage
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&env) != nil || !env.OK {
		return errors.New("telegram rejected request")
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

type Relay func(context.Context, Request) error

func Poll(ctx context.Context, a Assignment, session string, relay Relay) error {
	var updates []json.RawMessage
	req := Request{Session: session, ID: a.ID, Epoch: a.Epoch}
	err := Call(ctx, a.Token, "getUpdates", map[string]any{"timeout": 5, "limit": 8, "offset": a.Cursor, "allowed_updates": []string{"message", "callback_query", "pre_checkout_query"}}, &updates)
	if err != nil {
		req.Fault = "telegram"
		_ = relay(ctx, req)
		return err
	}
	if len(updates) == 0 {
		return relay(ctx, req)
	}
	for _, u := range updates {
		req.Update = u
		if err = relay(ctx, req); err != nil {
			return err
		}
	}
	return nil
}
