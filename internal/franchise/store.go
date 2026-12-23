package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/subpool"
)

const columns = `id,project_id,revision,coalesce(published,0),draft,coalesce(live->>'Node',''),username,bot_id is not null,running,seen,concat_ws(' ',nullif(fault,''),nullif(media_fault,'')),deletion IS NOT NULL,device_hook,
exists(select 1 from franchise_claims h join franchise_claims x on x.service=h.service
 where h.service=franchise_services.id and h.resource='host:'||(draft->>'Domain')
 and x.resource='external:'||(draft->>'External'))`

type scanner interface{ Scan(...any) error }

func read(row scanner) (Record, error) {
	var v Record
	var raw []byte
	if e := row.Scan(&v.ID, &v.Project, &v.Revision, &v.Published, &raw, &v.LiveNode, &v.Username, &v.HasToken, &v.Running, &v.Last, &v.Fault, &v.Deleting, &v.DeviceHook, &v.Bound); e != nil {
		return v, e
	}
	return v, json.Unmarshal(raw, &v.Draft)
}
func (s Service) List(ctx context.Context, pid string) ([]Record, error) {
	rows, e := s.DB.QueryContext(ctx, "SELECT "+columns+" FROM franchise_services WHERE project_id=$1 ORDER BY created_at", pid)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer rows.Close()
	res := []Record{}
	for rows.Next() {
		v, e := read(rows)
		if e != nil {
			return nil, ErrUnavailable
		}
		res = append(res, v)
	}
	return res, rows.Err()
}
func botKey(id string) string { return "franchise:telegram:" + id }
func (s Service) token(ctx context.Context, id string) (string, error) {
	if s.Vault == nil {
		return "", ErrUnavailable
	}
	b, _, e := s.Vault.Get(ctx, botKey(id))
	if e != nil || !tokenRE.Match(b) {
		return "", errors.New("Укажите токен BotFather.")
	}
	return string(b), nil
}
func (s Service) eligible(ctx context.Context, pid, node string) bool {
	var yes bool
	return s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM nodes n JOIN agents a ON a.node_id=n.id
 WHERE n.id=$1 AND n.project_id=$2 AND n.status='active' AND n.management_mode='axottle_managed' AND n.node_type<>'subscription'
 AND a.role='node' AND a.status='online' AND a.last_heartbeat_at>now()-interval '2 minutes' AND a.capabilities_json->>'can_franchise_bot'='true')`, node, pid).Scan(&yes) == nil && yes
}
func (s Service) Change(ctx context.Context, pid, actor, action string, in Change) (Record, error) {
	var v Record
	if in.Project != pid || pid == "" || s.Vault == nil {
		return v, ErrAccess
	}
	var live []byte
	if in.ID != "" {
		e := s.DB.QueryRowContext(ctx, `SELECT live FROM franchise_services WHERE id=$1 AND project_id=$2`, in.ID, pid).Scan(&live)
		if e != nil {
			return v, ErrAccess
		}
		v, e = read(s.DB.QueryRowContext(ctx, "SELECT "+columns+" FROM franchise_services WHERE id=$1 AND project_id=$2 AND live IS NOT DISTINCT FROM $3::jsonb", in.ID, pid, live))
		if e != nil || in.Revision != v.Revision || v.Deleting {
			return v, ErrConflict
		}
	} else {
		if action != "save" || in.Revision != 0 {
			return v, ErrConflict
		}
		v.ID = uid()
		v.Project = pid
	}
	var previous Config
	if live != nil && json.Unmarshal(live, &previous) != nil {
		return v, ErrUnavailable
	}
	c := v.Draft
	switch action {
	case "save":
		c = in.Draft
		for i := range c.Plans {
			if c.Plans[i].Product == "" {
				c.Plans[i].Product = uid()
			}
		}
		c.Domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(c.Domain)), ".")
	case "restore":
		var raw []byte
		if s.DB.QueryRowContext(ctx, "SELECT config FROM franchise_history WHERE service=$1 AND revision=$2", v.ID, in.Restore).Scan(&raw) != nil || json.Unmarshal(raw, &c) != nil {
			return v, ErrConflict
		}
	case "provision":
		if c.Connection == "" || c.External != "" || v.Published != 0 {
			return v, errors.New("Нужен сохранённый черновик с подключением, без внешнего сквада и публикаций.")
		}
	case "bind":
		if c.Domain == "" || c.Connection == "" || c.External == "" {
			return v, errors.New("Укажите подключение, домен и внешний сквад и сохраните черновик.")
		}
	case "publish":
	case "pause":
	default:
		return v, ErrAccess
	}
	if action != "pause" {
		if e := c.validate(action == "publish"); e != nil {
			return v, e
		}
		if c.Connection != "" {
			if _, e := s.remna(ctx, pid, c.Connection); e != nil {
				return v, e
			}
		}
		if c.Node != "" {
			var present int
			if s.DB.QueryRowContext(ctx, "SELECT 1 FROM nodes WHERE project_id=$1 AND id=$2 AND status='active' AND management_mode='axottle_managed' AND node_type<>'subscription'", pid, c.Node).Scan(&present) != nil {
				return v, errors.New("Нода недоступна в проекте.")
			}
		}
	}
	var botID int64
	var publishToken string
	secret := strings.TrimSpace(in.Token)
	if secret != "" && (action != "save" || v.Running) {
		return v, errors.New("Перед заменой токена приостановите бота.")
	}
	var claims []string
	if action == "publish" || secret != "" {
		key := secret
		if key == "" {
			var e error
			key, e = s.token(ctx, v.ID)
			if e != nil {
				return v, e
			}
		}
		me, e := checkBot(ctx, key)
		if e != nil {
			return v, e
		}
		botID = me.ID
		v.Username = me.Username
		publishToken = key
	}
	if action == "publish" || action == "bind" {
		if action == "publish" && !s.eligible(ctx, pid, c.Node) {
			return v, errors.New("Нужен активный агент с поддержкой ботов.")
		}
		if live != nil && (c.Connection != previous.Connection || c.External != previous.External) {
			return v, errors.New("Замена панели или внешнего сквада требует отдельного переноса подписок.")
		}
		r, e := s.remna(ctx, pid, c.Connection)
		if e != nil {
			return v, e
		}
		data, e := r.catalog(ctx)
		if e != nil {
			return v, e
		}
		check := c
		if action == "bind" {
			check.Plans = nil
			check.Trial = nil
		}
		if e = check.checkAccess(data); e != nil {
			return v, e
		}
		claims = append(claims, "external:"+c.External)
		if c.Domain != "" {
			claims = append(claims, "host:"+c.Domain)
		}
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return v, ErrUnavailable
	}
	defer tx.Rollback()
	if in.ID == "" {
		if _, e = tx.ExecContext(ctx, `INSERT INTO franchise_services(id,project_id,revision,draft) VALUES($1,$2,0,'{}')`, v.ID, pid); e != nil {
			return v, ErrUnavailable
		}
	}
	var current int64
	var bound sql.NullInt64
	if tx.QueryRowContext(ctx, `SELECT revision,bot_id FROM franchise_services WHERE project_id=$1 AND id=$2 AND deletion IS NULL FOR NO KEY UPDATE`, pid, v.ID).Scan(&current, &bound) != nil || current != in.Revision {
		return v, ErrConflict
	}
	// Managed reservations keep their original draft and publication.
	// Bind using the selected gateway even on the first publication.
	delivery := c
	if !c.PartnerDomain && c.Domain != "" && (live == nil || previous.Domain == c.Domain) && (action == "publish" || action == "bind") {
		entry, err := subpool.Read(ctx, tx, c.Domain, true)
		if err != nil {
			return v, ErrConflict
		}
		delivery.PartnerDomain = entry.Domain != ""
	}
	if selectsDomain(v.Draft, c) {
		if err := selectPoolDomain(ctx, tx, pid, v.ID, c, s.Vault); err != nil {
			return v, err
		}
	} else if delivery.PartnerDomain && c.Domain != "" && (action == "bind" || action == "publish") {
		// Hold the host lock in the outer transaction along with the service
		// row. The separately committed HTTPS challenge must not reacquire it.
		h := partnerHost{pid, c.Connection, v.ID, c.Domain}
		if _, _, err := h.route(ctx, tx, true, s.Vault); err != nil {
			return v, err
		}
	}
	// Binding alone does not increment the revision. Recheck both
	// claims after locking the draft, before making another gateway request.
	if action == "bind" && in.SkipBound {
		var claimed bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM franchise_claims h JOIN franchise_claims x ON h.service=x.service
   WHERE h.service=$1 AND h.resource=$2 AND x.resource=$3)`, v.ID, "host:"+c.Domain, "external:"+c.External).Scan(&claimed); err != nil {
			return v, ErrUnavailable
		}
		if claimed {
			v.Bound = true
			return v, nil
		}
	}
	if (action == "publish" || action == "bind") && v.Published == 0 {
		var different bool
		if tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM franchise_claims WHERE service=$1 AND resource LIKE 'external:%' AND resource<>$2)`, v.ID, "external:"+c.External).Scan(&different) != nil {
			return v, ErrUnavailable
		}
		if different {
			return v, errors.New("За франшизой уже закреплён другой сквад. Верните его в настройках подписки.")
		}
	}
	if action == "provision" {
		r, err := s.remna(ctx, pid, c.Connection)
		if err != nil {
			return v, err
		}
		c.External, err = s.setup(ctx, r, v.ID, c.Connection)
		if err != nil {
			return v, err
		}
	}
	if bound.Valid && botID > 0 && bound.Int64 != botID {
		return v, errors.New("Другой бот требует отдельной франшизы.")
	}
	for _, resource := range claims {
		result, e := tx.ExecContext(ctx, `INSERT INTO franchise_claims(resource,service) VALUES($1,$2) ON CONFLICT(resource) DO UPDATE SET service=$2 WHERE franchise_claims.service=$2`, resource, v.ID)
		if e != nil {
			return v, ErrUnavailable
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return v, errors.New("Домен или внешний сквад уже закреплён за другим сервисом.")
		}
	}
	if (action == "publish" || action == "bind") && c.Domain != "" {
		if e = s.bindDomain(ctx, pid, v.ID, delivery); e != nil {
			return v, e
		}
		v.Bound = true
	}
	if action == "bind" {
		if tx.Commit() != nil {
			return v, ErrUnavailable
		}
		return v, nil
	}
	if secret != "" {
		if e = s.Vault.WithTx(tx).Put(ctx, botKey(v.ID), "franchise_telegram", []byte(secret), nil); e != nil {
			return v, ErrUnavailable
		}
	}
	if action == "publish" || action == "pause" {
		if _, e = tx.ExecContext(ctx, "DELETE FROM franchise_replies WHERE service=$1", v.ID); e != nil {
			return v, ErrUnavailable
		}
	}
	if action == "publish" || action == "pause" {
		if _, e = tx.ExecContext(ctx, "DELETE FROM franchise_sessions WHERE service=$1", v.ID); e != nil {
			return v, ErrUnavailable
		}
		if _, e = tx.ExecContext(ctx, "DELETE FROM franchise_login WHERE service=$1", v.ID); e != nil {
			return v, ErrUnavailable
		}
	}
	if c.Plans == nil {
		c.Plans = []Plan{}
	}
	if c.Screens == nil {
		c.Screens = map[string]Screen{}
	}
	raw := Encode(c)
	v, e = read(tx.QueryRowContext(ctx, `UPDATE franchise_services SET draft=$2,revision=revision+1,modified=now(),username=$3,bot_id=coalesce(nullif($4::bigint,0),bot_id),
 live=CASE WHEN $5='publish' THEN $2::jsonb ELSE live END, published=CASE WHEN $5='publish' THEN revision+1 ELSE published END,
 running=CASE WHEN $5='publish' THEN true WHEN $5='pause' THEN false ELSE running END,
 seen=CASE WHEN $5 IN ('pause','publish') THEN null ELSE seen END,
 fault=CASE WHEN $5 IN ('pause','publish') THEN '' ELSE fault END WHERE id=$1 RETURNING `+columns, v.ID, raw, v.Username, botID, action))
	if e != nil {
		return v, errors.New("Сохранение не удалось. Проверьте, не подключён ли этот бот к другой франшизе.")
	}
	_, e = tx.ExecContext(ctx, "INSERT INTO franchise_history(service,revision,actor,config,action) VALUES($1,$2,$3,$4,$5)", v.ID, v.Revision, actor, raw, action)
	if e != nil {
		return v, ErrUnavailable
	}
	// All validations and the optimistic revision check precede any Telegram
	// profile change. A rejected upload leaves the previous edition live.
	if action == "publish" {
		if e = publishArtwork(ctx, tx, v.ID, publishToken, c); e != nil {
			return v, e
		}
	}
	if tx.Commit() != nil {
		return v, ErrUnavailable
	}
	return v, nil
}

type OrderSummary struct {
	ID, Plan, Currency, Status, Detail, Provider string
	Amount, Returned, Chat                       int64
	At                                           time.Time
	CanDismiss                                   bool
}
type Stat struct {
	Day                        string
	New, Orders, Stars, Trials int
	RUB                        int64
}
type History struct {
	Revision int64
	Action   string
	At       time.Time
}
type Report struct {
	Days            []Stat
	Active, Clients int
	Orders          []OrderSummary
	History         []History
}

func (s Service) Report(ctx context.Context, pid, id string) (Report, error) {
	var out Report
	if s.DB.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM franchise_clients WHERE service=$1),(SELECT count(*) FROM franchise_access WHERE service=$1 AND slot='main' AND expires>now()) FROM franchise_services WHERE project_id=$2 AND id=$1`, id, pid).Scan(&out.Clients, &out.Active) != nil {
		return out, ErrAccess
	}
	rows, e := s.DB.QueryContext(ctx, `WITH d AS (SELECT generate_series((now() AT TIME ZONE 'Europe/Moscow')::date-89,(now() AT TIME ZONE 'Europe/Moscow')::date,'1 day'::interval)::date AS day),
 j AS (SELECT (joined AT TIME ZONE 'Europe/Moscow')::date AS day,count(*) n FROM franchise_clients WHERE service=$1 AND joined>now()-interval '91 days' GROUP BY 1),
 o AS (SELECT (paid AT TIME ZONE 'Europe/Moscow')::date AS day,count(*) filter(where currency='XTR') n,sum(amount) filter(where currency='XTR') stars,count(*) filter(where currency='TRIAL') trials FROM franchise_orders WHERE service=$1 AND paid>now()-interval '91 days' AND status<>'refunded' GROUP BY 1),
 sales AS (SELECT (o.delivered AT TIME ZONE 'Europe/Moscow')::date AS day,
 sum(o.amount-coalesce((SELECT sum(r.amount) FROM franchise_reversals r WHERE r.order_id=o.id),0))::bigint rub
 FROM franchise_orders o WHERE o.service=$1 AND o.currency='RUB' AND o.status='delivered' AND o.delivered>now()-interval '91 days' GROUP BY 1)
 SELECT to_char(d.day,'YYYY-MM-DD'),coalesce(j.n,0),coalesce(o.n,0),coalesce(o.stars,0),coalesce(o.trials,0),coalesce(sales.rub,0) FROM d LEFT JOIN j USING(day) LEFT JOIN o USING(day) LEFT JOIN sales USING(day) ORDER BY d.day`, id)
	if e != nil {
		return out, ErrUnavailable
	}
	defer rows.Close()
	for rows.Next() {
		var v Stat
		if e = rows.Scan(&v.Day, &v.New, &v.Orders, &v.Stars, &v.Trials, &v.RUB); e != nil {
			return out, ErrUnavailable
		}
		out.Days = append(out.Days, v)
	}
	if rows.Err() != nil {
		return out, ErrUnavailable
	}
	rows, e = s.DB.QueryContext(ctx, `SELECT id,chat,plan->>'Name',currency,amount,status,created_at,detail,coalesce(provider,''),
 coalesce((SELECT sum(r.amount)::bigint FROM franchise_reversals r WHERE r.order_id=o.id),0), (`+unissuedReview+`)
 FROM franchise_orders o WHERE service=$1 ORDER BY (status='review') DESC, created_at DESC LIMIT 50`, id)
	if e != nil {
		return out, ErrUnavailable
	}
	defer rows.Close()
	for rows.Next() {
		var o OrderSummary
		if rows.Scan(&o.ID, &o.Chat, &o.Plan, &o.Currency, &o.Amount, &o.Status, &o.At, &o.Detail, &o.Provider, &o.Returned, &o.CanDismiss) != nil {
			return out, ErrUnavailable
		}
		out.Orders = append(out.Orders, o)
	}
	if rows.Err() != nil {
		return out, ErrUnavailable
	}
	rows, e = s.DB.QueryContext(ctx, `SELECT revision,action,at FROM franchise_history WHERE service=$1 ORDER BY revision DESC LIMIT 25`, id)
	if e != nil {
		return out, ErrUnavailable
	}
	defer rows.Close()
	for rows.Next() {
		var h History
		if rows.Scan(&h.Revision, &h.Action, &h.At) != nil {
			return out, ErrUnavailable
		}
		out.History = append(out.History, h)
	}
	return out, rows.Err()
}
