package franchise

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/looksmm/AxottleV2-sdk/botpoll"
)

type mailSpec struct {
	Text, Button, Action string
	Filter               audienceFilter
}

var errMail = errors.New("Проверьте текст, выборку и подтверждение тестового чата. При изменении условий обновите предпросмотр.")

func (m mailSpec) valid() bool {
	if strings.TrimSpace(m.Text) == "" || len(utf16.Encode([]rune(m.Text))) > 3000 || strings.ContainsAny(variableRE.ReplaceAllString(m.Text, ""), "{}") {
		return false
	}
	if !slices.Contains([]string{"", "home", "support", "trial", "account", "invite", "renew"}, m.Action) || len([]rune(m.Button)) > 48 || (m.Action != "") != (strings.TrimSpace(m.Button) != "") {
		return false
	}
	for _, v := range variableRE.FindAllStringSubmatch(m.Text, -1) {
		if !slices.Contains([]string{"имя", "тариф", "дата"}, v[1]) {
			return false
		}
	}
	return true
}
func (m mailSpec) render(chat int64, name, plan string, expires sql.NullTime) reply {
	date := ""
	if expires.Valid {
		date = mskDate(expires.Time)
	}
	if plan == "" {
		plan = "без тарифа"
	}
	text := (NoticeTemplate{Text: m.Text}).render(name, map[string]string{"тариф": plan, "дата": date})
	msg := message(chat, text)
	if m.Action != "" {
		msg.Rows = append(msg.Rows, []obj{{"text": m.Button, "callback_data": m.Action}})
	}
	msg.Rows = append(msg.Rows, []obj{{"text": "Отписаться от рассылок", "callback_data": "mail_off"}})
	return msg
}

const eligibleMail = `NOT banned AND NOT blocked AND NOT muted`

func (a audience) preview(ctx context.Context) (any, error) {
	m := a.Mail
	m.Filter = a.Filter
	if !m.valid() {
		return nil, errMail
	}
	tx, e := a.DB.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, "DELETE FROM franchise_campaigns WHERE service=$1 AND state='preview' AND created<now()-interval '30 minutes'", a.ID); e != nil {
		return nil, e
	}
	id := uid()
	if _, e = tx.ExecContext(ctx, `INSERT INTO franchise_campaigns(id,service,actor,spec,state) VALUES($1,$2,$3,$4,'preview')`, id, a.ID, a.actor, Encode(m)); e != nil {
		return nil, e
	}
	var matched, missing, ready int
	var name, plan string
	var expires sql.NullTime
	e = tx.QueryRowContext(ctx, audienceRows+`, valid AS (SELECT * FROM selected WHERE `+eligibleMail+`),
 added AS (INSERT INTO franchise_recipients(service,campaign,chat)
 SELECT $1,$4,chat FROM valid WHERE NOT $5 OR expires IS NOT NULL RETURNING chat),
 sample AS (SELECT * FROM valid WHERE NOT $5 OR expires IS NOT NULL ORDER BY chat LIMIT 1)
 SELECT (SELECT count(*) FROM selected),(SELECT count(*) FROM valid WHERE $5 AND expires IS NULL),(SELECT count(*) FROM added),
 coalesce((SELECT name FROM sample),''),coalesce((SELECT plan FROM sample),''),(SELECT expires FROM sample)`,
		a.ID, Encode(m.Filter), 0, id, strings.Contains(m.Text, "{дата}")).Scan(&matched, &missing, &ready, &name, &plan, &expires)
	if e != nil {
		return nil, e
	}
	_, e = tx.ExecContext(ctx, "UPDATE franchise_campaigns SET matched=$2,missing=$3 WHERE id=$1", id, matched, missing)
	if e != nil {
		return nil, e
	}
	return obj{"id": id, "matched": matched, "missing": missing, "ready": ready, "example": m.render(0, name, plan, expires).Text}, tx.Commit()
}
func (a audience) campaign(ctx context.Context) (any, error) {
	switch a.Action {
	case "preview":
		return a.preview(ctx)
	case "campaigns":
		return a.query(ctx, `SELECT json_build_object('paired',(SELECT chat FROM franchise_pairing WHERE service=$1 AND actor=$2 AND expires>now()),
 'items',coalesce(json_agg(t ORDER BY t.created DESC),'[]')) FROM
 (SELECT c.id,c.state,c.actor,c.created,c.spec->>'Text' body,c.matched,count(r.chat) total,
 count(*) FILTER(WHERE r.state='sent') sent,count(*) FILTER(WHERE r.state='failed') failed,
 count(*) FILTER(WHERE r.state='unknown') unknown,count(*) FILTER(WHERE r.state='skipped') skipped,
 count(*) FILTER(WHERE r.state='blocked') blocked,count(*) FILTER(WHERE r.state IN ('pending','sending')) pending
 FROM franchise_campaigns c LEFT JOIN franchise_recipients r ON r.campaign=c.id
 WHERE c.service=$1 AND c.state<>'preview' GROUP BY c.id ORDER BY c.created DESC LIMIT 50)t`, a.ID, a.actor)
	case "pair":
		if a.bot == "" {
			return nil, errMail
		}
		code := uid()
		_, e := a.DB.ExecContext(ctx, `INSERT INTO franchise_pairing(service,actor,digest,expires) VALUES($1,$2,$3,now()+interval '10 minutes')
 ON CONFLICT(service,actor) DO UPDATE SET digest=$3,chat=NULL,expires=excluded.expires`, a.ID, a.actor, hash(code))
		return obj{"url": "https://t.me/" + strings.TrimPrefix(a.bot, "@") + "?start=pair_" + code}, e
	case "test":
		var chat int64
		var spec []byte
		var m mailSpec
		if a.DB.QueryRowContext(ctx, `SELECT p.chat,c.spec FROM franchise_campaigns c JOIN franchise_pairing p USING(service,actor)
 WHERE c.service=$1 AND c.actor=$2 AND c.id=$3 AND c.state='preview' AND c.created>now()-interval '30 minutes'
 AND p.chat=$4 AND p.expires>now()`, a.ID, a.actor, a.Request, a.Chat).Scan(&chat, &spec) != nil || json.Unmarshal(spec, &m) != nil {
			return nil, errMail
		}
		msg := m.render(chat, "Алексей", "Пример", sql.NullTime{Time: time.Now().Add(48 * time.Hour), Valid: true})
		msg.Text = "Тест · " + msg.Text
		msg.Rows = msg.Rows[:len(msg.Rows)-1]
		key, e := a.token(ctx, a.ID)
		if e != nil || a.send(ctx, a.ID, key, msg) != nil {
			return nil, errMail
		}
		return true, nil
	}
	from, to := "", ""
	switch a.Action {
	case "start":
		from, to = "preview", "running"
	case "pause":
		from, to = "running", "paused"
	case "resume":
		from, to = "paused", "running"
	case "stop":
		to = "stopped"
	default:
		return nil, errMail
	}
	tx, e := a.DB.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var raw []byte
	e = tx.QueryRowContext(ctx, `UPDATE franchise_campaigns c SET state=$5 WHERE c.service=$1 AND c.id=$2
 AND (state=$3 OR ($5='stopped' AND state IN ('running','paused')))
 AND (state<>'preview' OR (actor=$4 AND missing=0 AND created>now()-interval '30 minutes' AND EXISTS(SELECT FROM franchise_recipients WHERE campaign=c.id)))
 AND ($5<>'running' OR EXISTS(SELECT FROM franchise_services WHERE id=c.service AND running AND deletion IS NULL)) RETURNING spec`, a.ID, a.Request, from, a.actor, to).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, errStale
	}
	if e != nil {
		return nil, e
	}
	if to == "stopped" {
		_, e = tx.ExecContext(ctx, "UPDATE franchise_recipients SET state='skipped' WHERE campaign=$1 AND state='pending'", a.Request)
	} else if to == "running" {
		var m mailSpec
		if json.Unmarshal(raw, &m) != nil {
			return nil, errMail
		}
		_, e = tx.ExecContext(ctx, audienceRows+` UPDATE franchise_recipients SET state='skipped' WHERE campaign=$4 AND state='pending'
 AND chat NOT IN (SELECT chat FROM selected WHERE `+eligibleMail+` AND (NOT $5 OR expires IS NOT NULL))`, a.ID, Encode(m.Filter), 0, a.Request, strings.Contains(m.Text, "{дата}"))
	}
	if e != nil {
		return nil, e
	}
	return true, tx.Commit()
}

var (
	errMailSkip     = errors.New("recipient no longer eligible")
	errMailBlocked  = errors.New("bot blocked")
	errMailRejected = errors.New("message rejected")
	errMailUnknown  = errors.New("delivery unconfirmed")
	mailHTTP        = &http.Client{Timeout: 9 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
)

// Called inside the shared per-bot lane, after any delay. The SDK merges
// 403 with transport errors. Inspect the response code without logging the
// Telegram description or replaying an ambiguous send.
func (s Service) sendCampaign(ctx context.Context, id, token, campaign string, chat int64, payload any) error {
	var ok bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM franchise_clients p JOIN franchise_campaigns c USING(service)
 WHERE p.service=$1 AND p.chat=$2 AND c.id=$3 AND c.state='running' AND NOT p.banned AND NOT p.mute_mail AND NOT p.blocked)`, id, chat, campaign).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return errMailSkip
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://api.telegram.org/bot"+token+"/sendMessage", bytes.NewReader(Encode(payload)))
	if err != nil {
		return errMailRejected
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := mailHTTP.Do(req)
	if err != nil {
		return errMailUnknown
	}
	defer res.Body.Close()
	var body struct {
		OK         bool
		Parameters struct {
			Seconds int `json:"retry_after"`
		}
	}
	e := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&body)
	switch res.StatusCode {
	case 200:
		if e == nil && body.OK {
			return nil
		}
	case 429:
		return &botpoll.RetryAfter{Seconds: max(1, body.Parameters.Seconds)}
	case 403:
		return errMailBlocked
	case 400, 401, 404:
		return errMailRejected
	}
	return errMailUnknown
}

func (s Service) dispatchMail(ctx context.Context) (bool, error) {
	var service, id string
	var chat int64
	var raw []byte
	e := s.DB.QueryRowContext(ctx, `WITH next AS (
 SELECT r.campaign,r.chat,c.spec FROM franchise_recipients r JOIN franchise_campaigns c ON c.id=r.campaign
 JOIN franchise_services f ON f.id=c.service WHERE c.state='running' AND r.state='pending' AND r.due<=now()
 AND f.running AND f.deletion IS NULL AND coalesce(f.send_after,'-infinity')<=now()
 AND NOT EXISTS(SELECT FROM franchise_recipients b WHERE b.service=f.id AND b.state='sending')
 AND NOT EXISTS(SELECT FROM franchise_replies b WHERE b.service=f.id AND b.epoch=f.published AND b.due<=now())
 AND NOT EXISTS(SELECT FROM franchise_orders b WHERE b.service=f.id AND b.status='paid' AND b.retry<=now())
 ORDER BY r.due,r.chat LIMIT 1 FOR UPDATE OF r,f SKIP LOCKED)
 UPDATE franchise_recipients r SET state='sending',due=now()+interval '90 seconds' FROM next n
 WHERE r.campaign=n.campaign AND r.chat=n.chat RETURNING r.service,r.campaign,r.chat,n.spec`).Scan(&service, &id, &chat, &raw)
	if e != nil {
		return false, ignoreEmpty(e)
	}
	finish := func(state string, delay int) error {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_, err := s.DB.ExecContext(cleanup, `WITH done AS (UPDATE franchise_recipients r SET state=CASE WHEN $3='pending' AND
 EXISTS(SELECT FROM franchise_campaigns WHERE id=$1 AND state='stopped') THEN 'skipped' ELSE $3 END,due=now()+$4*interval '1 second'
 WHERE campaign=$1 AND chat=$2 AND state='sending' RETURNING service,chat,state)
 UPDATE franchise_clients p SET blocked=true FROM done d WHERE d.state='blocked' AND p.service=d.service AND p.chat=d.chat`, id, chat, state, delay)
		return err
	}
	var m mailSpec
	var name, plan string
	var expires sql.NullTime
	if json.Unmarshal(raw, &m) != nil {
		return true, errors.Join(errMail, finish("failed", 0))
	}
	e = s.DB.QueryRowContext(ctx, audienceRows+` SELECT name,coalesce(plan,''),expires FROM selected WHERE `+eligibleMail+` AND (NOT $4 OR expires IS NOT NULL)`, service, Encode(m.Filter), chat, strings.Contains(m.Text, "{дата}")).Scan(&name, &plan, &expires)
	state := "skipped"
	delay := 0
	if e == nil {
		key, err := s.token(ctx, service)
		if err != nil {
			return true, errors.Join(err, finish("pending", 10))
		}
		msg := m.render(chat, name, plan, expires)
		msg.campaign = id
		if len(utf16.Encode([]rune(msg.Text))) > 4096 {
			err = errMailRejected
		} else {
			err = s.send(ctx, service, key, msg)
		}
		var retry *botpoll.RetryAfter
		switch {
		case err == nil:
			state = "sent"
		case errors.As(err, &retry):
			state = "pending"
			delay = max(1, retry.Seconds)
		case errors.Is(err, errMailBlocked):
			state = "blocked"
		case errors.Is(err, errMailRejected):
			state = "failed"
		case errors.Is(err, errMailSkip):
			state = "skipped"
		case errors.Is(err, errMailUnknown):
			state = "unknown"
		default:
			// Only sendCampaign can report an ambiguous Telegram response.
			return true, errors.Join(err, finish("pending", 10))
		}
	} else if !errors.Is(e, sql.ErrNoRows) {
		return true, errors.Join(e, finish("pending", 10))
	}
	return true, finish(state, delay)
}
func (s Service) settleMail(ctx context.Context) error {
	if _, err := s.DB.ExecContext(ctx, "UPDATE franchise_recipients SET state='unknown' WHERE state='sending' AND due<now()"); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE franchise_campaigns c SET state='done' WHERE state='running' AND NOT EXISTS
 (SELECT FROM franchise_recipients WHERE campaign=c.id AND state IN ('sending','pending'))`)
	return err
}
func (s Service) mailLoop(ctx context.Context) {
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	slots := make(chan struct{}, 4)
	for i := 0; ; i++ {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if i%9000 == 0 {
			_, _ = s.DB.ExecContext(ctx, "DELETE FROM franchise_campaigns WHERE state='preview' AND created<now()-interval '30 minutes'")
			_, _ = s.DB.ExecContext(ctx, "DELETE FROM franchise_pairing WHERE expires<now()")
		}
		if i%15 == 0 {
			_ = s.settleMail(ctx)
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				op, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				_, _ = s.dispatchMail(op)
			}()
		default:
		}
	}
}
