// Package botpoll contains only the Telegram transport. No Remnawave or billing credentials leave Core.
package botpoll

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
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

// A Telegram description can contain private text or URLs. Only expose
// the classifications for which the caller has a safe recovery action.
var (
	ErrNotModified = errors.New("telegram edit already applied")
	ErrNotEditable = errors.New("telegram message cannot be edited")
	ErrImage       = errors.New("telegram image rejected")
	ErrDecorations = errors.New("telegram button decoration rejected")
)

type RetryAfter struct{ Seconds int }

func (*RetryAfter) Error() string { return "telegram rate limit" }
func classify(status int, description string, delay int) error {
	if status == 429 {
		if delay < 1 {
			delay = 1
		}
		return &RetryAfter{Seconds: delay}
	}
	if status == 400 {
		d := strings.ToLower(description)
		has := func(terms ...string) bool {
			for _, term := range terms {
				if strings.Contains(d, term) {
					return true
				}
			}
			return false
		}
		switch {
		case has("message is not modified", "canceled by new edit", "cancelled by new edit"):
			return ErrNotModified
		case has("message to edit not found", "message can't be edited", "message can not be edited", "message_id_invalid", "message edit time expired", "message_edit_time_expired"):
			return ErrNotEditable
		case has("custom emoji", "custom_emoji", "button_style", "button style", "customemoji", "emoji_id_invalid", "emoji id", "button_icon", "emoji_not_allowed", "document_invalid"):
			return ErrDecorations
		case has("file identifier", "file_id_invalid", "file reference", "file_reference", "wrong file id", "failed to get http url", "wrong type of the web page", "image_process_failed", "photo_invalid_dimensions", "webpage_curl_failed", "webpage_media_empty", "photo_ext_invalid", "can't parse inputmedia: media not found"):
			return ErrImage
		}
	}
	return errors.New("telegram rejected request")
}

func Call(ctx context.Context, key, method string, body, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return errors.New("bot encoding")
	}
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
		OK          bool
		Result      json.RawMessage
		Description string
		Code        int `json:"error_code"`
		Parameters  struct {
			Delay int `json:"retry_after"`
		}
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&env)
	if res.StatusCode != 200 || err != nil || !env.OK {
		status := res.StatusCode
		if status == 200 && err == nil {
			status = env.Code
		}
		return classify(status, env.Description, env.Parameters.Delay)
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
