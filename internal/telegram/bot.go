// Package telegram supplies the same bounded Bot API client to Core and Watch.
package telegram

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Recipient struct {
	Chat  string `json:"chat"`
	Topic string `json:"topic"`
}

func (r Recipient) ID() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(r.Chat+"/"+r.Topic)))[:32]
}

var chat = regexp.MustCompile(`^-?[1-9][0-9]{0,15}$`)
var token = regexp.MustCompile(`^[1-9][0-9]{0,18}:[a-zA-Z0-9_-]{1,128}$`)
var username = regexp.MustCompile(`^[a-zA-Z0-9_]{1,64}$`)

func (r Recipient) Valid() bool {
	if !chat.MatchString(r.Chat) {
		return false
	}
	if r.Topic == "" {
		return true
	}
	n, e := strconv.ParseUint(r.Topic, 10, 31)
	return e == nil && n > 0 && strconv.FormatUint(n, 10) == r.Topic
}
func ValidRecipients(list []Recipient) bool {
	if len(list) > 5 {
		return false
	}
	seen := map[Recipient]bool{}
	for _, r := range list {
		if !r.Valid() || seen[r] {
			return false
		}
		seen[r] = true
	}
	return true
}

type Failure string

func (e Failure) Error() string { return string(e) }

type result struct {
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	Bot       bool   `json:"is_bot"`
	MessageID *int64 `json:"message_id"`
	ThreadID  *int64 `json:"message_thread_id"`
	Chat      struct {
		ID int64 `json:"id"`
	} `json:"chat"`
}

func call(ctx context.Context, key, method string, data url.Values) (result, error) {
	var reply struct {
		OK        bool   `json:"ok"`
		ErrorCode int    `json:"error_code"`
		Result    result `json:"result"`
	}
	if !token.MatchString(key) {
		return result{}, Failure("invalid_token")
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://api.telegram.org/bot"+key+"/"+method, strings.NewReader(data.Encode()))
	if err != nil {
		return result{}, Failure("transport")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := http.Client{Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	// URL errors contain the token. Never return the raw error or Telegram description.
	if err != nil {
		return result{}, Failure("transport")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 401, 404:
		return result{}, Failure("invalid_token")
	case 400, 403:
		return result{}, Failure("chat_rejected")
	case 429:
		return result{}, Failure("rate_limit")
	}
	if resp.StatusCode != http.StatusOK {
		return result{}, Failure("unavailable")
	}
	const limit = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &reply) != nil || !reply.OK || reply.ErrorCode != 0 {
		return result{}, Failure("unavailable")
	}
	return reply.Result, nil
}
func Verify(ctx context.Context, key string, recipients []Recipient) (string, error) {
	if !ValidRecipients(recipients) {
		return "", Failure("invalid_recipient")
	}
	me, e := call(ctx, key, "getMe", nil)
	if e != nil {
		return "", e
	}
	if !me.Bot || !username.MatchString(me.Username) || !strings.HasPrefix(key, strconv.FormatInt(me.ID, 10)+":") {
		return "", Failure("invalid_token")
	}
	for _, r := range recipients {
		c, e := call(ctx, key, "getChat", url.Values{"chat_id": {r.Chat}})
		if e != nil {
			return "", e
		}
		if strconv.FormatInt(c.ID, 10) != r.Chat {
			return "", Failure("chat_rejected")
		}
	}
	return me.Username, nil
}
func Send(ctx context.Context, key string, r Recipient, text string) error {
	if !r.Valid() {
		return Failure("invalid_recipient")
	}
	args := url.Values{"chat_id": {r.Chat}, "text": {text}, "link_preview_options": {`{"is_disabled":true}`}}
	if r.Topic != "" {
		args.Set("message_thread_id", r.Topic)
	}
	msg, e := call(ctx, key, "sendMessage", args)
	if e != nil {
		return e
	}
	// Telegram can return zero for a scheduled message. A missing ID or
	// another chat is never an acknowledgement for this recipient.
	if msg.MessageID == nil || *msg.MessageID < 0 || strconv.FormatInt(msg.Chat.ID, 10) != r.Chat {
		return Failure("unavailable")
	}
	if r.Topic != "" && msg.ThreadID != nil && strconv.FormatInt(*msg.ThreadID, 10) != r.Topic {
		return Failure("unavailable")
	}
	return nil
}
