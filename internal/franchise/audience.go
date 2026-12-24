package franchise

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type audienceFilter struct {
	Search, Group, Sort string
	IDs                 []int64
	Parent              int64
	Days                int
}
type AudienceInput struct {
	Project, ID, Action   string
	Filter                audienceFilter
	Page                  int
	Chat, Amount          int64
	Slot, Request, Reason string
	Reward                string
	ReviewVersion         *int
	Rate                  *int
	Banned                bool
	Mail                  mailSpec
	Channel               channelRule
	Import                legacyData
}
type audience struct {
	Service
	AudienceInput
	actor, bot string
	botID      int64
	live       Config
}

var errAudience = errors.New("Проверьте параметры аудитории и повторите запрос.")
var errStale = errors.New("Данные изменились или срок подтверждения истёк. Обновите раздел.")

func (s Service) Audience(ctx context.Context, actor string, in AudienceInput) (any, error) {
	a := audience{Service: s, AudienceInput: in, actor: actor}
	if actor == "" || in.ID == "" || in.Project == "" || in.Page < 0 || in.Page > 1000000 || len(in.Filter.Search) > 128 || len(in.Filter.IDs) > 1000 {
		return nil, errAudience
	}
	var raw []byte
	err := s.DB.QueryRowContext(ctx, `SELECT coalesce(live,'{}'::jsonb),username,coalesce(bot_id,0) FROM franchise_services WHERE project_id=$1 AND id=$2 AND deletion IS NULL`, in.Project, in.ID).Scan(&raw, &a.bot, &a.botID)
	if err != nil || json.Unmarshal(raw, &a.live) != nil {
		return nil, ErrAccess
	}
	if a.Filter.Days != 7 && a.Filter.Days != 90 {
		a.Filter.Days = 30
	}
	var out any
	switch in.Action {
	case "users":
		out, err = a.users(ctx)
	case "profile", "link":
		out, err = a.profile(ctx)
	case "stats":
		out, err = a.stats(ctx)
	case "sync":
		out, err = a.syncVPN(ctx)
	case "rate", "ban", "adjust":
		err = a.editClient(ctx)
	case "confirmDays", "cancelDays", "retryDays":
		err = a.reviewDays(ctx)
	case "report", "import":
		out, err = a.migrate(ctx)
	case "channel", "check", "saveChannel":
		out, err = a.channel(ctx)
	case "campaigns", "preview", "start", "pause", "resume", "stop", "pair", "test":
		out, err = a.campaign(ctx)
	default:
		return nil, errAudience
	}
	if err != nil {
		if errors.Is(err, errAudience) || errors.Is(err, errStale) || errors.Is(err, errChannel) || errors.Is(err, errFunds) || errors.Is(err, errMail) || errors.Is(err, errMigration) || errors.Is(err, errDayRetry) {
			return nil, err
		}
		return nil, ErrUnavailable
	}
	return out, nil
}

// Project only owner-visible fields. A double-key account is one customer.
// Use the same filter for pagination, preview and the final recipient check.
const audienceRows = `WITH filters AS (SELECT $2::jsonb f),
 people AS (
 SELECT c.chat,c.first_name AS name,c.username,c.joined,c.seen,c.ref,c.banned,c.blocked,
 c.personal_rate AS rate,c.mute_reminders AS reminders_off,
 a.expires,CASE WHEN a.synced>now()-interval '5 minutes' THEN a.remote_status END AS status,greatest(a.synced,w.synced) AS synced,
 CASE WHEN greatest(a.synced,w.synced)>now()-interval '5 minutes'
 THEN coalesce(greatest(CASE WHEN a.synced>now()-interval '5 minutes' THEN a.vpn_seen END,
 CASE WHEN w.synced>now()-interval '5 minutes' THEN w.vpn_seen END),'-infinity'::timestamptz)>now()-interval '5 minutes' END AS online,
 greatest(a.vpn_seen,w.vpn_seen) AS vpn_seen,
 (SELECT count(*) FROM franchise_clients i WHERE i.service=c.service AND i.ref=c.chat) AS invites,
 (SELECT o.plan->>'Name' FROM franchise_orders o WHERE o.service=c.service AND o.chat=c.chat AND o.status='delivered' AND o.delivered IS NOT NULL
 AND coalesce(o.purchase->>'Kind','subscription')='subscription' ORDER BY o.delivered DESC LIMIT 1) AS plan,
 EXISTS(SELECT FROM franchise_orders o WHERE o.service=c.service AND o.chat=c.chat AND o.currency='TRIAL' AND o.status='delivered' AND o.delivered IS NOT NULL) AS trial,
 (SELECT min(o.delivered) FROM franchise_orders o WHERE o.service=c.service AND o.chat=c.chat AND o.status='delivered' AND o.delivered IS NOT NULL AND o.amount>0) AS first_paid
 FROM franchise_clients c LEFT JOIN franchise_access a ON a.service=c.service AND a.chat=c.chat AND a.slot='main'
 LEFT JOIN franchise_access w ON w.service=c.service AND w.chat=c.chat AND w.slot='wl' CROSS JOIN filters
 WHERE c.service=$1 AND ($3::bigint=0 OR c.chat=$3)
 AND (coalesce(jsonb_array_length(nullif(f->'IDs','null')),0)=0 OR c.chat IN (SELECT value::bigint FROM jsonb_array_elements_text(nullif(f->'IDs','null'))))
 AND (coalesce((f->>'Parent')::bigint,0)=0 OR c.ref=(f->>'Parent')::bigint)
 AND strpos(lower(concat_ws(' ',c.chat,c.first_name,'@'||c.username)),lower(trim(coalesce(f->>'Search',''))))>0
 ), selected AS (
 SELECT p.* FROM people p CROSS JOIN filters WHERE CASE coalesce(f->>'Group','')
 WHEN '' THEN true WHEN 'active' THEN expires>now() WHEN 'expired' THEN expires<=now() WHEN 'none' THEN expires IS NULL
 WHEN 'trial' THEN trial AND first_paid IS NULL WHEN 'online' THEN online WHEN 'invited' THEN ref IS NOT NULL
 WHEN 'parents' THEN invites>0 WHEN 'banned' THEN banned OR blocked WHEN 'paid' THEN first_paid IS NOT NULL
 WHEN 'dayReview' THEN EXISTS(SELECT FROM (` + reviewedDays + `) d WHERE d.service=$1 AND d.recipient=p.chat AND d.review)
 WHEN 'ending' THEN expires>now() AND expires<=now()+interval '72 hours'
 WHEN 'new' THEN joined>=(((now() AT TIME ZONE 'Europe/Moscow')::date-(f->>'Days')::int+1)::timestamp AT TIME ZONE 'Europe/Moscow')
 WHEN 'buyers' THEN first_paid>=(((now() AT TIME ZONE 'Europe/Moscow')::date-(f->>'Days')::int+1)::timestamp AT TIME ZONE 'Europe/Moscow')
 ELSE false END) `

func (a audience) query(ctx context.Context, q string, args ...any) (json.RawMessage, error) {
	var raw json.RawMessage
	err := a.DB.QueryRowContext(ctx, q, args...).Scan(&raw)
	return raw, err
}
func (a audience) users(ctx context.Context) (any, error) {
	return a.query(ctx, audienceRows+`, page AS (SELECT * FROM selected ORDER BY
 CASE WHEN $2->>'Sort'='seen' THEN seen WHEN $2->>'Sort'='expires' THEN expires ELSE joined END DESC NULLS LAST,chat LIMIT 25 OFFSET $4)
 SELECT json_build_object('total',(SELECT count(*) FROM selected),'rows',(SELECT coalesce(json_agg(page),'[]') FROM page),
 'active',count(*) FILTER(WHERE expires>now()),'online',count(*) FILTER(WHERE online),'verified',count(online),'synced',max(synced),'all',count(*)) FROM people`, a.ID, Encode(a.Filter), 0, a.Page*25)
}
func (a audience) profile(ctx context.Context) (any, error) {
	if a.Chat <= 0 {
		return nil, errAudience
	}
	info, err := a.query(ctx, audienceRows+`, rewards AS (
 SELECT d.*,CASE WHEN d.review THEN json_build_object(
 'main',json_build_object('before',d.targets#>>'{main,Before}','until',d.targets#>>'{main,Until}'),
 'wl',CASE WHEN d.targets ? 'wl' THEN json_build_object('before',d.targets#>>'{wl,Before}','until',d.targets#>>'{wl,Until}') END) END AS dates
 FROM (`+reviewedDays+`) d WHERE d.service=$1 AND d.recipient=$3)
 SELECT json_build_object('person',p,
 'balance',`+balanceSQL+`,
 'orders',(SELECT coalesce(json_agg(t),'[]') FROM (SELECT o.id,o.plan->>'Name' AS name,o.purchase->>'Kind' AS kind,o.status,o.paid,o.amount,o.currency,o.created_at,
 coalesce((SELECT sum(amount) FROM franchise_reversals WHERE order_id=o.id),0) AS refunded
 FROM franchise_orders o WHERE o.service=$1 AND o.chat=$3 ORDER BY created_at DESC LIMIT 100)t),
 'credits',(SELECT coalesce(json_agg(t),'[]') FROM (SELECT l.payer,l.percent,l.days,l.granted,l.review,l.version,l.decision,l.dates,l.paid,l.credit,o.amount,o.delivered,o.id
 FROM rewards l JOIN franchise_orders o ON o.id=l.order_id WHERE l.payer IS NOT NULL ORDER BY l.review DESC,o.delivered DESC,o.id LIMIT 100)t),
 'adjustments',(SELECT coalesce(json_agg(t),'[]') FROM (SELECT amount,actor,reason,at FROM franchise_adjustments WHERE service=$1 AND chat=$3 ORDER BY at DESC LIMIT 100)t),
 'opening',(SELECT json_build_object('id',o.id,'days',l.days,'granted',l.granted,'review',l.review,'version',l.version,'decision',l.decision,'dates',l.dates,'cutoff',o.cutoff)
 FROM rewards l JOIN franchise_opening o ON o.id=l.order_id WHERE l.payer IS NULL))
 FROM selected p`, a.ID, Encode(audienceFilter{}), a.Chat)
	if err != nil {
		return nil, err
	}
	out := obj{"info": info, "keys": []obj{}, "remote": false, "rate": a.live.notifications().percent}
	r, err := a.remna(ctx, a.Project, a.live.Connection)
	var snap snapshot
	if err == nil {
		snap, err = a.snapshot(ctx, r, order{Service: a.ID, Chat: a.Chat, Live: a.live})
	}
	if a.Action == "link" {
		key, ok := snap.Keys[a.Slot]
		if err != nil || !ok || a.live.Domain == "" || link(key, a.live) == "" {
			return nil, errStale
		}
		var current bool
		if err = a.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM franchise_services f JOIN franchise_access a ON a.service=f.id
 WHERE f.project_id=$1 AND f.id=$2 AND f.deletion IS NULL AND a.chat=$3 AND a.slot=$4 AND a.remote_id=$5 AND
 f.live->>'Domain'=$6 AND f.live->>'Connection'=$7 AND f.live->>'External'=$8)`, a.Project, a.ID, a.Chat, a.Slot, key.ID, a.live.Domain, a.live.Connection, a.live.External).Scan(&current); err != nil || !current {
			return nil, errStale
		}
		return obj{"url": link(key, a.live)}, nil
	}
	if err != nil {
		return out, nil
	}
	keys := []obj{}
	for _, slot := range []string{"main", "wl"} {
		key, ok := snap.Keys[slot]
		if !ok {
			continue
		}
		row := obj{"slot": slot, "status": key.Status, "expires": key.ExpireAt, "limit": key.TrafficLimitBytes, "seats": key.HWIDDeviceLimit}
		if key.UserTraffic != nil {
			row["used"] = key.UserTraffic.UsedTrafficBytes
			row["online"] = key.UserTraffic.OnlineAt
		}
		if key.OnlineAt != nil && (key.UserTraffic == nil || key.UserTraffic.OnlineAt == nil) {
			row["online"] = key.OnlineAt
		}
		if devices, e := r.devices(ctx, key); e == nil {
			labels := []string{}
			for _, d := range devices {
				labels = append(labels, d.label())
			}
			row["devices"] = labels
		}
		keys = append(keys, row)
	}
	out["keys"], out["remote"] = keys, true
	return out, nil
}

func (a audience) syncVPN(ctx context.Context) (any, error) {
	r, err := a.remna(ctx, a.Project, a.live.Connection)
	if err != nil || a.live.External == "" {
		return nil, ErrUnavailable
	}
	type stamp struct {
		Chat, ID     int64
		Slot, Status string
		Seen         *time.Time
	}
	stamps := []stamp{}
	for start := 0; ; {
		var page struct {
			Total *int
			Users []account
		}
		if err = r.call(ctx, "GET", fmt.Sprintf("/users?start=%d&size=100", start), nil, &page); err != nil || page.Total == nil {
			return nil, ErrUnavailable
		}
		for _, v := range page.Users {
			if v.TelegramID <= 0 || v.ExternalSquadUUID != a.live.External {
				continue
			}
			for _, slot := range []string{"main", "wl"} {
				if v.Username != userName(a.ID, v.TelegramID, slot) {
					continue
				}
				t := v.OnlineAt
				if v.UserTraffic != nil && v.UserTraffic.OnlineAt != nil {
					t = v.UserTraffic.OnlineAt
				}
				stamps = append(stamps, stamp{v.TelegramID, v.ID, slot, v.Status, t})
			}
		}
		start += len(page.Users)
		if start >= *page.Total {
			break
		}
		if len(page.Users) == 0 {
			return nil, ErrUnavailable
		}
	}
	res, err := a.DB.ExecContext(ctx, `UPDATE franchise_access a SET synced=now(),vpn_seen=v."Seen",remote_status=v."Status"
 FROM jsonb_to_recordset($2::jsonb) v("Chat" bigint,"ID" bigint,"Slot" text,"Status" text,"Seen" timestamptz)
 WHERE a.service=$1 AND a.chat=v."Chat" AND a.slot=v."Slot" AND a.remote_id=v."ID"`, a.ID, Encode(stamps))
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	return obj{"count": n}, err
}

var errFunds = errors.New("Недостаточно средств на реферальном балансе.")

const balanceSQL = `(SELECT coalesce(sum(credit),0) FROM (` + referralLedger + `) l WHERE service=$1 AND recipient=$3)
 + (SELECT coalesce(sum(amount),0) FROM franchise_adjustments WHERE service=$1 AND chat=$3)`

func (a audience) editClient(ctx context.Context) error {
	tx, e := a.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if a.Action == "ban" {
		var lock string
		if tx.QueryRowContext(ctx, "SELECT id FROM franchise_services WHERE id=$1 AND project_id=$2 AND deletion IS NULL FOR UPDATE", a.ID, a.Project).Scan(&lock) != nil {
			return errStale
		}
	}
	var chat int64
	if tx.QueryRowContext(ctx, "SELECT chat FROM franchise_clients WHERE service=$1 AND chat=$2 FOR UPDATE", a.ID, a.Chat).Scan(&chat) != nil {
		return errStale
	}
	switch a.Action {
	case "rate":
		if a.Rate != nil && (*a.Rate < 0 || *a.Rate > 100) {
			return errAudience
		}
		_, e = tx.ExecContext(ctx, "UPDATE franchise_clients SET personal_rate=$3 WHERE service=$1 AND chat=$2", a.ID, chat, a.Rate)
	case "ban":
		_, e = tx.ExecContext(ctx, "UPDATE franchise_clients SET banned=$3,pending_action='' WHERE service=$1 AND chat=$2", a.ID, chat, a.Banned)
		if e == nil && a.Banned {
			for _, table := range []string{"franchise_login", "franchise_sessions", "franchise_store_sessions", "franchise_gifts", "franchise_key_confirmations"} {
				if _, e = tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE service=$1 AND chat=$2", a.ID, chat); e != nil {
					return e
				}
			}
			// Discard private commands queued before the restriction, including
			// requests to rotate a key that have not reached the worker yet.
			_, e = tx.ExecContext(ctx, "DELETE FROM franchise_replies WHERE service=$1 AND payload->>'Chat'=$2", a.ID, fmt.Sprint(chat))
		}
	case "adjust":
		if a.Amount == 0 || a.Amount > 1e11 || a.Amount < -1e11 || len(a.Request) != 36 || strings.TrimSpace(a.Reason) == "" || len(a.Reason) > 500 {
			return errAudience
		}
		var balance int64
		e = tx.QueryRowContext(ctx, "SELECT "+strings.ReplaceAll(balanceSQL, "$3", "$2"), a.ID, chat).Scan(&balance)
		if e != nil {
			return e
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO franchise_adjustments(service,chat,request,amount,actor,reason) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, a.ID, chat, a.Request, a.Amount, a.actor, a.Reason)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			var same bool
			if tx.QueryRowContext(ctx, "SELECT chat=$3 AND amount=$4 AND actor=$5 AND reason=$6 FROM franchise_adjustments WHERE service=$1 AND request=$2", a.ID, a.Request, chat, a.Amount, a.actor, a.Reason).Scan(&same) != nil || !same {
				return errStale
			}
		} else if a.Amount < 0 && balance+a.Amount < 0 {
			return errFunds
		}
	}
	if e != nil {
		return e
	}
	return tx.Commit()
}

func (a audience) stats(ctx context.Context) (any, error) {
	return a.query(ctx, `WITH dates AS (SELECT ((now() AT TIME ZONE 'Europe/Moscow')::date-i) AS day FROM generate_series(0,$2::int-1) i),
 clients AS (SELECT chat,ref,(joined AT TIME ZONE 'Europe/Moscow')::date joined FROM franchise_clients WHERE service=$1),
 paid AS (SELECT o.id,o.chat,o.currency,(o.delivered AT TIME ZONE 'Europe/Moscow')::date AS day,
 greatest(0,o.amount-coalesce((SELECT sum(amount) FROM franchise_reversals WHERE order_id=o.id),0)) net
 FROM franchise_orders o WHERE o.service=$1 AND o.status='delivered' AND o.delivered IS NOT NULL AND o.amount>0),
 firsts AS (SELECT chat,min(day) AS day FROM paid GROUP BY chat),
 signups AS (SELECT joined AS day,count(*) joined,count(ref) invited,count(f.chat) converted FROM clients c LEFT JOIN firsts f USING(chat) GROUP BY joined),
 buyers AS (SELECT day,count(*) buyers FROM firsts GROUP BY day),
 sales AS (SELECT p.day,sum(p.net) FILTER(WHERE p.currency='RUB') revenue,sum(p.net) FILTER(WHERE p.currency='XTR') stars,sum(l.credit) bonus
 FROM paid p LEFT JOIN (`+referralLedger+`) l ON l.order_id=p.id GROUP BY p.day),
 totals AS (SELECT day,coalesce(joined,0) joined,coalesce(invited,0) invited,coalesce(converted,0) converted,coalesce(buyers,0) buyers,
 coalesce(revenue,0) revenue,coalesce(stars,0) stars,coalesce(bonus,0) bonus FROM dates LEFT JOIN signups USING(day) LEFT JOIN buyers USING(day) LEFT JOIN sales USING(day))
 SELECT json_agg(t ORDER BY day DESC) FROM totals t`, a.ID, a.Filter.Days)
}
