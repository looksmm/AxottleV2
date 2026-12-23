package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/looksmm/AxottleV2-sdk/botpoll"
)

// Unset fields preserve the original bot's schedule. Explicit zeroes disable
// a benefit or reminder independently. All times are elapsed durations.
type NotificationSettings struct {
	TrialHours, ExpiryDays, ReferralPercent, ReferralDays *int                      `json:",omitempty"`
	TrialRepeatHours, ExpiryRepeatHours                   *int                      `json:",omitempty"`
	ExpiryScope                                           string                    `json:",omitempty"`
	Templates                                             map[string]NoticeTemplate `json:",omitempty"`
}

type noticeRules struct{ trial, expiry, percent, days int }

func (c Config) notifications() noticeRules {
	r := noticeRules{24, 3, 10, 5}
	if v := c.Notifications; v != nil {
		if v.TrialHours != nil {
			r.trial = *v.TrialHours
		}
		if v.ExpiryDays != nil {
			r.expiry = *v.ExpiryDays
		}
		if v.ReferralPercent != nil {
			r.percent = *v.ReferralPercent
		}
		if v.ReferralDays != nil {
			r.days = *v.ReferralDays
		}
	}
	return r
}
func (r noticeRules) valid() bool {
	return r.trial >= 0 && r.trial <= 720 && r.expiry >= 0 && r.expiry <= 30 && r.percent >= 0 && r.percent <= 100 && r.days >= 0 && r.days <= 365
}

// Use the same eligibility predicates at scheduling and at dispatch.
// Existing access, including expired access, rules out the first trial.
const trialDue = `NOT c.banned AND NOT c.blocked AND NOT c.mute_reminders AND c.started_at IS NOT NULL
 AND NOT coalesce((f.live#>>'{Notifications,Templates,trial,Paused}')::boolean,false)
 AND jsonb_typeof(f.live->'Trial')='object'
 AND coalesce((f.live#>>'{Notifications,TrialHours}')::int,24)>0
 AND c.started_at<=now()-coalesce((f.live#>>'{Notifications,TrialHours}')::int,24)*interval '1 hour'
 AND NOT EXISTS(SELECT FROM franchise_access a WHERE a.service=c.service AND a.chat=c.chat)
 AND NOT EXISTS(SELECT FROM franchise_orders o WHERE o.service=c.service AND o.chat=c.chat
 AND (currency='TRIAL' OR paid IS NOT NULL OR status NOT IN ('failed','pending','cancelled')))`
const expiryDue = `NOT c.banned AND NOT c.blocked AND NOT c.mute_reminders
 AND NOT coalesce((f.live#>>'{Notifications,Templates,expiry,Paused}')::boolean,false)
 AND EXISTS(SELECT FROM franchise_access a
 WHERE a.service=c.service AND a.chat=c.chat AND a.slot='main' AND a.expires>now()
 AND a.expires<=now()+coalesce((f.live#>>'{Notifications,ExpiryDays}')::int,3)*interval '24 hours')
 AND (coalesce(f.live#>>'{Notifications,ExpiryScope}','all')='all' OR
 (SELECT CASE WHEN o.currency='TRIAL' THEN 'trial' ELSE 'paid' END FROM franchise_orders o
 WHERE o.service=c.service AND o.chat=c.chat AND o.status='delivered' AND coalesce(o.purchase->>'Kind','subscription')='subscription'
 ORDER BY o.delivered DESC LIMIT 1)=f.live#>>'{Notifications,ExpiryScope}')
 AND NOT EXISTS(SELECT FROM franchise_orders o WHERE o.service=c.service AND o.chat=c.chat AND o.status IN ('paid','verify'))`

func (s Service) scheduleReminders(ctx context.Context) error {
	for _, r := range []struct{ kind, condition, repeat, cycle string }{
		{"trial", trialDue, "TrialRepeatHours", "c.started_at"},
		{"expiry", expiryDue, "ExpiryRepeatHours", "(SELECT expires FROM franchise_access WHERE service=c.service AND chat=c.chat AND slot='main')"},
	} {
		_, err := s.DB.ExecContext(ctx, `WITH eligible AS (
 SELECT c.service,c.chat,`+r.cycle+` AS cycle,coalesce((f.live->'Notifications'->>$2)::int,24) AS hours
 FROM franchise_clients c JOIN franchise_services f ON f.id=c.service
 WHERE f.running AND f.deletion IS NULL AND `+r.condition+`)
 INSERT INTO franchise_notices(service,chat,kind,source,cycle)
 SELECT e.service,e.chat,$1,'timer',e.cycle FROM eligible e
 WHERE NOT EXISTS(SELECT FROM franchise_notices n WHERE n.service=e.service AND n.chat=e.chat
 AND n.kind=$1 AND n.source='timer' AND n.state<>'skipped' AND n.cycle IS NOT DISTINCT FROM e.cycle
 AND (e.hours=0 OR n.attempted>now()-e.hours*interval '1 hour'))
 ON CONFLICT(service,chat,kind,source) DO UPDATE SET state='pending',due=now(),created=now(),cycle=excluded.cycle
 WHERE franchise_notices.state='skipped' OR (franchise_notices.state<>'pending' AND
 coalesce(franchise_notices.attempted,'-infinity')<=now()-interval '24 hours')`, r.kind, r.repeat)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s Service) reminderLoop(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		op, cancel := context.WithTimeout(ctx, 30*time.Second)
		if err := s.scheduleReminders(op); err != nil && ctx.Err() == nil {
			log.Print("franchises: reminder scheduling failed")
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type notice struct {
	name, plan                 string
	id, chat, epoch            int64
	service, pid, kind, source string
	data                       deviceInfo
	live                       Config
}

func (s Service) reminderMessage(ctx context.Context, n notice) (reply, error) {
	c := n.live
	t := c.noticeTemplate(n.kind)
	values := map[string]string{}
	if n.kind == "expiry" {
		var remoteID int64
		err := s.DB.QueryRowContext(ctx, `SELECT a.remote_id
   FROM franchise_access a WHERE service=$1 AND chat=$2 AND slot='main' AND expires>now()
   AND expires<=now()+$3*interval '24 hours'`, n.service, n.chat, c.notifications().expiry).Scan(&remoteID)
		if errors.Is(err, sql.ErrNoRows) {
			return reply{}, nil
		}
		if err != nil {
			return reply{}, err
		}
		r, err := s.remna(ctx, n.pid, c.Connection)
		if err != nil {
			return reply{}, err
		}
		u, err := r.lookup(ctx, n.service, n.chat, "main", c)
		if errors.Is(err, errMissing) {
			return reply{}, nil
		}
		if err != nil {
			return reply{}, err
		}
		left := time.Until(u.ExpireAt)
		if u.ID != remoteID || u.Status != "ACTIVE" || left <= 0 || left > time.Duration(c.notifications().expiry)*24*time.Hour {
			return reply{}, nil
		}
		rest := "меньше часа"
		if h := int(left.Hours()); h >= 24 {
			rest = fmt.Sprintf("%d д. %d ч.", h/24, h%24)
		} else if h > 0 {
			rest = fmt.Sprintf("%d ч.", h)
		}
		values = map[string]string{"тариф": n.plan, "осталось": rest, "дата": mskDate(u.ExpireAt)}
	}
	rows := append(c.noticeButtons(t, ""), []obj{c.key("Настроить напоминания", "reminders")})
	return keyboard(message(n.chat, t.render(n.name, values)), rows), nil
}

func mskDate(t time.Time) string {
	return t.In(time.FixedZone("MSK", 10800)).Format("02.01.2006 15:04 МСК")
}

func (s Service) noticeMessage(ctx context.Context, n notice) (reply, error) {
	c := n.live
	t := c.noticeTemplate(n.kind)
	if t.Paused {
		return reply{}, nil
	}
	var text string
	switch n.kind {
	case "trial", "expiry":
		return s.reminderMessage(ctx, n)
	case "declined":
		text = t.render(n.name, nil)
	case "device":
		text = t.render(n.name, map[string]string{"устройство": n.data.Device, "тариф": n.plan})
	case "credit", "days":
		var err error
		text, err = s.referralMessage(ctx, n)
		if err != nil || text == "" {
			return reply{}, err
		}
	default:
		return reply{}, nil
	}
	return keyboard(message(n.chat, text), c.noticeButtons(t, n.data.Slot)), nil
}

// Lease before resolving remote data. Only an explicit rate limit can put a
// dispatched notice back into the queue: sendMessage has no idempotency key.
func (s Service) dispatchNotice(ctx context.Context) (bool, error) {
	var n notice
	var live, data []byte
	err := s.DB.QueryRowContext(ctx, `WITH candidate AS (
 SELECT q.id,f.project_id,f.live,f.published,c.first_name,
 CASE WHEN q.kind IN ('device','expiry') THEN coalesce((SELECT o.plan->>'Name' FROM franchise_orders o
 WHERE o.service=q.service AND o.chat=q.chat AND o.status='delivered'
 AND coalesce(o.purchase->>'Kind','subscription')='subscription' ORDER BY o.delivered DESC LIMIT 1),'Подписка') ELSE '' END AS plan
 FROM franchise_notices q JOIN franchise_clients c ON c.service=q.service AND c.chat=q.chat
 JOIN franchise_services f ON f.id=q.service AND f.running AND f.deletion IS NULL
 WHERE q.state='pending' AND q.due<=now() AND coalesce(f.send_after,'-infinity')<=now()
 AND NOT EXISTS(SELECT FROM franchise_replies r WHERE r.service=f.id AND r.epoch=f.published AND r.due<=now())
 ORDER BY q.due,q.id LIMIT 1 FOR UPDATE OF q SKIP LOCKED)
 UPDATE franchise_notices q SET due=now()+interval '60 seconds' FROM candidate x WHERE q.id=x.id
 RETURNING q.id,q.service,q.chat,q.kind,q.source,q.data,x.project_id,x.live,x.published,x.first_name,x.plan`).Scan(&n.id, &n.service, &n.chat, &n.kind, &n.source, &data, &n.pid, &live, &n.epoch, &n.name, &n.plan)
	if err != nil {
		return false, ignoreEmpty(err)
	}
	if json.Unmarshal(live, &n.live) != nil || json.Unmarshal(data, &n.data) != nil {
		return true, ErrUnavailable
	}
	msg, err := s.noticeMessage(ctx, n)
	if err != nil {
		return true, err
	}
	token, err := s.token(ctx, n.service)
	if err != nil {
		return true, err
	}
	condition := "true"
	switch n.kind {
	case "trial":
		condition = trialDue
	case "expiry":
		condition = expiryDue + ` AND q.cycle=(SELECT expires FROM franchise_access WHERE service=c.service AND chat=c.chat AND slot='main')`
	case "device":
		condition = `q.created>now()-interval '24 hours'`
	case "declined":
		condition = `q.created>now()-interval '24 hours' AND EXISTS(SELECT FROM franchise_orders o WHERE o.service=c.service AND o.chat=c.chat
  AND o.id=q.source AND o.status='failed' AND o.paid IS NULL AND NOT EXISTS(
  SELECT FROM franchise_orders ok WHERE ok.service=o.service AND ok.chat=o.chat AND ok.amount>0 AND ok.paid>=o.created_at))`
	}
	var send bool
	err = s.DB.QueryRowContext(ctx, `UPDATE franchise_notices q SET
 state=CASE WHEN $3 AND NOT c.blocked AND NOT c.banned AND f.running AND f.published=$2 AND f.deletion IS NULL AND (`+condition+`)
 THEN 'sending' ELSE 'skipped' END,attempted=clock_timestamp()
 FROM franchise_clients c JOIN franchise_services f ON f.id=c.service
 WHERE q.id=$1 AND q.state='pending' AND q.service=c.service AND q.chat=c.chat RETURNING q.state='sending'`, n.id, n.epoch, msg.Chat > 0).Scan(&send)
	if err != nil || !send {
		return true, ignoreEmpty(err)
	}
	err = s.send(ctx, n.service, token, msg)
	state := "sent"
	delay := 0
	var retry *botpoll.RetryAfter
	if errors.As(err, &retry) {
		state = "pending"
		delay = max(1, retry.Seconds)
	} else if err != nil {
		state = "unknown"
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
	defer cancel()
	_, e := s.DB.ExecContext(finish, `UPDATE franchise_notices SET state=$2,due=now()+$3*interval '1 second' WHERE id=$1 AND state='sending'`, n.id, state, delay)
	return true, e
}

func ignoreEmpty(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// An interrupted Telegram send may have succeeded. Do not replay it.
func (s Service) settleNotices(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE franchise_notices SET state='unknown'
 WHERE state='sending' AND due<now() AND coalesce(attempted, due)<now()-interval '1 minute'`)
	return err
}

func (s Service) noticeLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for i := 0; ; i++ {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if i%60 == 0 {
			if err := s.settleNotices(ctx); err != nil && ctx.Err() == nil {
				log.Print("franchises: notice reconciliation deferred")
			}
		}
		for range 8 {
			op, cancel := context.WithTimeout(ctx, 30*time.Second)
			more, err := s.dispatchNotice(op)
			cancel()
			if err != nil {
				if ctx.Err() == nil {
					log.Print("franchises: notice preparation deferred")
				}
				break
			}
			if !more {
				break
			}
		}
	}
}
