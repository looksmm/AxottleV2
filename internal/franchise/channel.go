package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-sdk/botpoll"
)

type channelRule struct {
	Mode, Handle, Invite, Prompt, Version string
	Channel                               int64
}
type membership struct {
	version       string
	member, known bool
}

var errChannel = errors.New("Проверьте канал, ссылку и права администратора у бота. Повторите проверку.")
var publicHandle = regexp.MustCompile(`^@[a-zA-Z][a-zA-Z0-9_]{3,31}$`)
var privateURL = regexp.MustCompile(`^https://t\.me/(\+|joinchat/)[a-zA-Z0-9_-]{6,128}$`)

func channelKey(id string) string { return "franchise:channel:" + id }
func telegramMember(ctx context.Context, key string, channel, chat int64) (string, bool) {
	var v struct {
		Status string
		Member bool `json:"is_member"`
		User   person
	}
	if callBot(ctx, key, "getChatMember", obj{"chat_id": channel, "user_id": chat}, &v) != nil || v.User.ID != chat {
		return "", false
	}
	switch v.Status {
	case "creator", "administrator", "member":
		return v.Status, true
	case "restricted":
		return v.Status, v.Member
	case "left", "kicked":
		return v.Status, false
	default:
		return "", false
	}
}
func admin(ctx context.Context, key string, channel, bot int64) bool {
	status, _ := telegramMember(ctx, key, channel, bot)
	return status == "administrator" || status == "creator"
}
func (a audience) channel(ctx context.Context) (any, error) {
	var old channelRule
	var title string
	var fault bool
	err := a.DB.QueryRowContext(ctx, "SELECT mode,handle,channel,prompt,version,title,fault FROM franchise_channel WHERE service=$1", a.ID).Scan(&old.Mode, &old.Handle, &old.Channel, &old.Prompt, &old.Version, &title, &fault)
	if errors.Is(err, sql.ErrNoRows) {
		old.Mode = "off"
	} else if err != nil {
		return nil, err
	}
	if a.Action == "channel" {
		return obj{"rule": old, "title": title, "fault": fault}, nil
	}
	v := a.Channel
	if old.Version != v.Version {
		return nil, errStale
	}
	if v.Mode == "off" {
		if a.Action == "check" {
			return nil, errChannel
		}
		v = channelRule{Mode: "off"}
		title = ""
	} else {
		if v.Mode != "entry" && v.Mode != "trial" || a.botID <= 0 || len(v.Prompt) > 2000 {
			return nil, errChannel
		}
		var target any
		private := strings.HasPrefix(v.Handle, "-100")
		if private {
			if !regexp.MustCompile(`^-100[0-9]{6,14}$`).MatchString(v.Handle) {
				return nil, errChannel
			}
			if v.Invite == "" && old.Handle == v.Handle {
				raw, _, e := a.Vault.Get(ctx, channelKey(a.ID))
				if e != nil {
					return nil, errChannel
				}
				v.Invite = string(raw)
			}
			if !privateURL.MatchString(v.Invite) {
				return nil, errChannel
			}
			target = partnerID(strings.TrimPrefix(v.Handle, "-")) * -1
		} else {
			if !publicHandle.MatchString(v.Handle) {
				return nil, errChannel
			}
			target = v.Handle
			v.Invite = ""
		}
		key, e := a.token(ctx, a.ID)
		var chat struct {
			ID                    int64
			Type, Title, Username string
		}
		if e != nil || callBot(ctx, key, "getChat", obj{"chat_id": target}, &chat) != nil || chat.Type != "channel" || chat.ID >= 0 ||
			private && fmt.Sprint(chat.ID) != v.Handle || !private && !strings.EqualFold("@"+chat.Username, v.Handle) || !admin(ctx, key, chat.ID, a.botID) {
			return nil, errChannel
		}
		if a.Action == "check" {
			return obj{"channel": chat.ID, "title": chat.Title}, nil
		}
		if v.Channel != chat.ID {
			return nil, errStale
		}
		title = chat.Title
	}
	tx, e := a.DB.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var lock string
	if tx.QueryRowContext(ctx, `SELECT id FROM franchise_services WHERE id=$1 AND project_id=$2 AND deletion IS NULL FOR UPDATE`, a.ID, a.Project).Scan(&lock) != nil {
		return nil, errStale
	}
	var current string
	if tx.QueryRowContext(ctx, "SELECT coalesce((SELECT version FROM franchise_channel WHERE service=$1),'')", a.ID).Scan(&current) != nil || current != old.Version {
		return nil, errStale
	}
	if v.Invite != "" {
		e = a.Vault.WithTx(tx).Put(ctx, channelKey(a.ID), "franchise_channel", []byte(v.Invite), nil)
	} else if strings.HasPrefix(old.Handle, "-") {
		e = a.Vault.WithTx(tx).Delete(ctx, channelKey(a.ID))
	}
	if e != nil {
		return nil, e
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO franchise_channel(service,version,mode,channel,handle,title,prompt) VALUES($1,$2,$3,$4,$5,$6,$7)
 ON CONFLICT(service) DO UPDATE SET version=$2,mode=$3,channel=$4,handle=$5,title=$6,prompt=$7,fault=false`, a.ID, uid(), v.Mode, v.Channel, v.Handle, title, v.Prompt)
	if e != nil {
		return nil, e
	}
	return true, tx.Commit()
}

// Telegram calls must not hold the event transaction or the service lock.
// process checks the current version again under the lock.
func (s Service) preflight(ctx context.Context, pid, node, owner string, req botpoll.Request) membership {
	var u update
	if len(req.Update) == 0 || json.Unmarshal(req.Update, &u) != nil {
		return membership{}
	}
	var chat int64
	var cmd string
	if m := u.Message; m != nil && m.Payment == nil && m.Refund == nil && m.Chat.Type == "private" && m.Chat.ID == m.From.ID {
		chat = m.From.ID
		cmd = strings.TrimPrefix(m.Text, "/")
	} else if q := u.Callback; q != nil && q.Message.Chat.Type == "private" && q.From.ID == q.Message.Chat.ID {
		chat = q.From.ID
		cmd = q.Data
	}
	if chat <= 0 || skipChannel(cmd) {
		return membership{}
	}
	var v membership
	var channel, bot int64
	if s.DB.QueryRowContext(ctx, `SELECT g.version,g.channel,f.bot_id FROM franchise_services f JOIN franchise_channel g ON g.service=f.id
 WHERE f.project_id=$1 AND f.id=$2 AND f.running AND f.owner=$3 AND f.published=$4 AND f.live->>'Node'=$5 AND f.lease_until>now()
 AND f.cursor_id<=$6 AND (g.mode='entry' OR (g.mode='trial' AND $7 IN ('trial','check_channel')))`, pid, req.ID, owner, req.Epoch, node, u.ID, cmd).Scan(&v.version, &channel, &bot) != nil {
		return membership{}
	}
	return s.checkMembership(ctx, req.ID, chat, bot, channel, v)
}

var errJoinChannel = errors.New("Подпишитесь на канал в Telegram и повторите попытку.")

func (s Service) checkMembership(ctx context.Context, id string, chat, bot, channel int64, v membership) membership {
	op, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	key, e := s.token(op, id)
	if e == nil && admin(op, key, channel, bot) {
		status, ok := telegramMember(op, key, channel, chat)
		v.known = status != ""
		v.member = ok
	}
	return v
}

// Do not hold a DB lock during Telegram calls. The service lock serializes
// bans, rule changes and the consuming transaction. Always check the version
// again, even if the rule did not require a membership check at preflight.
func (s Service) webMembership(ctx context.Context, id string, chat int64, trial bool) (membership, error) {
	var v membership
	var mode string
	var bot, channel int64
	err := s.DB.QueryRowContext(ctx, `SELECT coalesce(g.version,''),coalesce(g.mode,'off'),coalesce(g.channel,0),coalesce(f.bot_id,0)
 FROM franchise_services f JOIN franchise_clients c ON c.service=f.id LEFT JOIN franchise_channel g ON g.service=f.id
 WHERE f.id=$1 AND f.running AND f.deletion IS NULL AND c.chat=$2 AND NOT c.banned`, id, chat).Scan(&v.version, &mode, &channel, &bot)
	if errors.Is(err, sql.ErrNoRows) {
		return v, errSession
	}
	if err != nil {
		return v, ErrUnavailable
	}
	if mode == "off" || mode == "trial" && !trial {
		return v, nil
	}
	v = s.checkMembership(ctx, id, chat, bot, channel, v)
	if _, err = s.DB.ExecContext(ctx, "UPDATE franchise_channel SET fault=$3 WHERE service=$1 AND version=$2 AND fault<>$3", id, v.version, !v.known); err != nil || !v.known {
		return v, ErrUnavailable
	}
	if !v.member {
		return v, errJoinChannel
	}
	return v, nil
}

func (v membership) current(ctx context.Context, tx *sql.Tx, id string, chat int64) bool {
	var version string
	return tx.QueryRowContext(ctx, `SELECT coalesce(g.version,'') FROM franchise_clients c LEFT JOIN franchise_channel g USING(service)
 WHERE c.service=$1 AND c.chat=$2 AND NOT c.banned`, id, chat).Scan(&version) == nil && version == v.version
}

func skipChannel(action string) bool {
	switch action {
	case "help", "contact", "support", "paysupport", "renew", "account", "reminders", "reminders_on", "reminders_off", "mail_on", "mail_off", "partner":
		return true
	}
	return deviceAction(action) || strings.HasPrefix(action, "fp:")
}
func checkChannelGate(ctx context.Context, tx *sql.Tx, id string, chat int64, c Config, action string, m membership) (reply, bool, error) {
	if skipChannel(action) {
		return reply{}, false, nil
	}
	var version, prompt string
	e := tx.QueryRowContext(ctx, "SELECT version,prompt FROM franchise_channel WHERE service=$1 AND (mode='entry' OR (mode='trial' AND $2='trial'))", id, action).Scan(&version, &prompt)
	if errors.Is(e, sql.ErrNoRows) {
		return reply{}, false, nil
	}
	if e != nil {
		return reply{}, true, e
	}
	if version == m.version {
		if _, e = tx.ExecContext(ctx, "UPDATE franchise_channel SET fault=$2 WHERE service=$1 AND fault<>$2", id, !m.known); e != nil {
			return reply{}, true, e
		}
		if m.known && m.member {
			return reply{}, false, nil
		}
	}
	if action == "" || len(action) > 64 {
		action = "home"
	}
	if _, e = tx.ExecContext(ctx, "UPDATE franchise_clients SET pending_action=$3 WHERE service=$1 AND chat=$2", id, chat, action); e != nil {
		return reply{}, true, e
	}
	if strings.TrimSpace(prompt) == "" {
		prompt = "Подпишитесь на канал и нажмите «Проверить подписку»."
	}
	if !m.known || version != m.version {
		prompt = "Не удалось проверить подписку. Попробуйте ещё раз или обратитесь в поддержку."
	}
	msg := keyboard(message(chat, prompt), [][]obj{{c.key("Проверить подписку", "check_channel")}, {c.key("Моя подписка", "account"), c.key("Поддержка", "support")}})
	msg.ChannelVersion = version
	return msg, true, nil
}

// Resolve a private invitation only at dispatch, never in the durable outbox.
func (s Service) channelButton(ctx context.Context, id string, r *reply) error {
	var handle string
	err := s.DB.QueryRowContext(ctx, "SELECT handle FROM franchise_channel WHERE service=$1 AND version=$2 AND mode<>'off'", id, r.ChannelVersion).Scan(&handle)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	url := "https://t.me/" + strings.TrimPrefix(handle, "@")
	if strings.HasPrefix(handle, "-") {
		v, _, e := s.Vault.Get(ctx, channelKey(id))
		if e != nil {
			return e
		}
		url = string(v)
	}
	r.Rows = append([][]obj{{{"text": "Открыть канал", "url": url}}}, r.Rows...)
	return nil
}
