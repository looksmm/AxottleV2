package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2-sdk/botpoll"
)

// Commit a prepared menu alongside the event cursor. Personal subscription
// URLs are resolved just before delivery and are never queued or logged.
func enqueue(ctx context.Context, tx *sql.Tx, id string, epoch, updateID int64, r reply) error {
	_, e := tx.ExecContext(ctx, `INSERT INTO franchise_replies(service,update_id,epoch,payload) VALUES($1,$2,$3,$4)`, id, updateID, epoch, Encode(r))
	return e
}

// Older outboxes contain the rendered login text and fully formed buttons.
// Check the original credentials without issuing a replacement on a retry.
var legacyLogin = regexp.MustCompile(`(?s)^Вход в .*\n\n([A-F0-9]{20})\n\nКод действует `)
var errCheckReply = errors.New("cannot verify queued reply")

func (s Service) currentReply(ctx context.Context, id string, r *reply) (bool, error) {
	if r.LoginDigest == "" {
		if code := legacyLogin.FindStringSubmatch(r.Text); code != nil {
			r.LoginDigest = hash(code[1])
		}
	}
	if r.LoginDigest != "" {
		var ok bool
		err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM franchise_login l
 JOIN franchise_services f ON f.id=l.service AND f.published=l.epoch
 WHERE l.service=$1 AND l.chat=$2 AND l.epoch=$3 AND l.digest=$4 AND l.expires>now()
 AND f.running AND f.deletion IS NULL AND f.live#>'{Cabinet,Enabled}'='true'::jsonb)`,
			id, r.Chat, r.epoch, r.LoginDigest).Scan(&ok)
		if err != nil || !ok {
			return false, err
		}
	}
	// One active shop session per chat. Discard just stale payment buttons,
	// preserving other actions in the same row and the rest of the message.
	var domain, digest string
	var checked bool
	rows := r.Rows[:0]
	for _, row := range r.Rows {
		buttons := row[:0]
		for _, button := range row {
			link, _ := button["url"].(string)
			if host, code, shop := strings.Cut(link, "/shop#code="); shop {
				if !checked {
					err := s.DB.QueryRowContext(ctx, `SELECT f.live->>'Domain',t.digest FROM franchise_store_sessions t
 JOIN franchise_services f ON f.id=t.service AND f.published=t.epoch
 WHERE t.service=$1 AND t.chat=$2 AND t.epoch=$3 AND t.expires>now() AND f.running AND f.deletion IS NULL`,
						id, r.Chat, r.epoch).Scan(&domain, &digest)
					if err != nil && err != sql.ErrNoRows {
						return false, err
					}
					checked = true
				}
				if digest == "" || host != "https://"+domain {
					continue
				}
				if got, err := s.paymentDigest(domain, code); err != nil || got != digest {
					continue
				}
			}
			buttons = append(buttons, button)
		}
		if len(buttons) > 0 {
			rows = append(rows, buttons)
		}
	}
	r.Rows = rows
	return true, nil
}

func (s Service) flush(parent context.Context, service string) bool {
	ctx, cancel := context.WithTimeout(parent, 35*time.Second)
	defer cancel()
	var pid, id string
	var updateID, epoch int64
	var attempts int
	var payload, live []byte
	// The lease only covers one response. A concurrent worker may serve
	// another bot, but cannot reorder two updates from the same chat.
	err := s.DB.QueryRowContext(ctx, `WITH next AS (
 SELECT q.service,q.update_id,f.project_id,f.live FROM franchise_replies q
 JOIN franchise_services f ON f.id=q.service AND f.running AND f.published=q.epoch
 WHERE ($1='' OR q.service=$1) AND q.due<=now() AND coalesce(f.send_after,'-infinity')<=now()
 AND NOT EXISTS(SELECT FROM franchise_replies prev WHERE prev.service=q.service AND prev.epoch=q.epoch AND prev.update_id<q.update_id)
 ORDER BY q.due LIMIT 1 FOR UPDATE OF q SKIP LOCKED)
 UPDATE franchise_replies q SET due=now()+interval '60 seconds'
 FROM next WHERE q.service=next.service AND q.update_id=next.update_id
 RETURNING q.service,q.update_id,q.epoch,q.payload,q.attempt,next.project_id,next.live`, service).Scan(&id, &updateID, &epoch, &payload, &attempts, &pid, &live)
	if err != nil {
		return false
	}
	var msg reply
	if json.Unmarshal(payload, &msg) != nil {
		return false
	}
	key, err := s.token(ctx, id)
	if err != nil {
		return false
	}
	if msg.Account || msg.Manage != "" {
		var c Config
		if json.Unmarshal(live, &c) != nil {
			return false
		}
		var body reply
		var e error
		if msg.Manage != "" {
			body, e = s.deviceReply(ctx, pid, id, epoch, msg.Chat, c, msg.Manage)
		} else {
			body, e = s.accountReply(ctx, pid, id, msg.Chat, c)
		}
		if e != nil {
			body = keyboard(message(msg.Chat, "Не удалось проверить подписку. Повторите попытку через минуту."), [][]obj{{c.key("Моя подписка", "account")}, {c.key("Назад", "home")}})
		}
		body.Message, body.Current = msg.Message, msg.Current
		msg = body
	}
	// Resolve the current import URL outside the event transaction. The outbox
	// stores a button action, never a long-lived subscriber credential.
	var renewURL string
	for _, row := range msg.Rows {
		for _, button := range row {
			if button["callback_data"] != "renew" {
				continue
			}
			if renewURL == "" {
				var c Config
				if json.Unmarshal(live, &c) != nil || !c.cabinet() {
					continue
				}
				renewURL = "https://" + c.Domain + "/#renew"
				if api, e := s.remna(ctx, pid, c.Connection); e == nil {
					if u, e := api.lookup(ctx, id, msg.Chat, "main", c); e == nil && link(u, c) != "" {
						var ok bool
						if s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM franchise_access WHERE service=$1 AND chat=$2 AND slot='main' AND remote_id=$3)", id, msg.Chat, u.ID).Scan(&ok) == nil && ok {
							renewURL = link(u, c) + "#renew"
						}
					}
				}
			}
			delete(button, "callback_data")
			button["url"] = renewURL
		}
	}
	msg.epoch = epoch
	err = s.send(ctx, id, key, msg)
	if errors.Is(err, errCheckReply) {
		return false // leave the leased reply for another database read
	}
	// An expired request context must not replay an invoice or an already
	// accepted send. Telegram provides no idempotency key for sendMessage.
	finish, done := context.WithTimeout(context.WithoutCancel(parent), 4*time.Second)
	defer done()
	var retry *botpoll.RetryAfter
	if errors.As(err, &retry) && attempts < 3 {
		_, _ = s.DB.ExecContext(finish, `UPDATE franchise_replies SET due=clock_timestamp()+$3*interval '1 second',attempt=attempt+1 WHERE service=$1 AND update_id=$2`, id, updateID, retry.Seconds)
		return true
	}
	if err != nil {
		_, _ = s.DB.ExecContext(finish, `UPDATE franchise_services SET fault='Telegram не принял ответ бота.' WHERE id=$1 AND published=$2 AND deletion IS NULL`, id, epoch)
	}
	_, _ = s.DB.ExecContext(finish, "DELETE FROM franchise_replies WHERE service=$1 AND update_id=$2", id, updateID)
	return true
}

func (s Service) drain(ctx context.Context) {
	// Do not hold an agent poll open while looking up subscriptions or
	// editing media. SQL orders deliveries even when two workers wake together.
	var workers sync.WaitGroup
	defer workers.Wait()
	for range 4 {
		workers.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case id := <-s.Replies:
					for i := 0; i < 16 && ctx.Err() == nil && s.flush(ctx, id); i++ {
					}
				}
			}
		})
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			for i := 0; i < 32 && s.flush(ctx, ""); i++ {
			}
		}
	}
}
