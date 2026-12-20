package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// User-facing limits are versioned with the tariff. Money on the site uses
// kopecks, XTR has its own ledger. Partner is never the bot's polling lease.
type PersonalDiscount struct {
	Chat, Until string
	Percent     int
}
type Business struct {
	BrandMark                                        string             `json:",omitempty"`
	ArtVariation                                     int                `json:",omitempty"`
	Personal                                         []PersonalDiscount `json:",omitempty"`
	Partner                                          string
	Rate, Hold, MaxDiscount, PromoPercent, PromoUses int
	Floor, Budget                                    int64
	Promo, Theme, Accent                             string
	PageTitle                                        string `json:",omitempty"`
}

var brandMarkRE = regexp.MustCompile(`^[\p{L}\p{N}]$`)
var colorRE = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func partnerID(value string) int64 {
	n, e := strconv.ParseInt(value, 10, 64)
	if e != nil || n < 1 || n > 9007199254740991 || strconv.FormatInt(n, 10) != value {
		return 0
	}
	return n
}
func (v Business) valid() error {
	if (v.Partner != "" || v.Rate != 0) && partnerID(v.Partner) == 0 || v.Rate < 0 || v.Rate > 10000 || v.Hold < 0 || v.Hold > 365 {
		return errors.New("Укажите числовой Telegram ID партнёра, долю 0–100% и срок ожидания до 365 дней.")
	}
	if (v.BrandMark != "" && !brandMarkRE.MatchString(v.BrandMark)) || v.ArtVariation < 0 || v.ArtVariation > 9999 {
		return errors.New("Проверьте знак и номер пейзажа.")
	}
	if len([]rune(v.PageTitle)) > 60 || strings.ContainsAny(v.PageTitle, "\r\n") {
		return errors.New("Название страницы должно быть в одну строку до 60 символов.")
	}
	if v.Theme != "" && v.Theme != "horizon" && v.Theme != "north" && v.Theme != "orbit" && v.Theme != "forma" || v.Accent != "" && !colorRE.MatchString(v.Accent) {
		return errors.New("Проверьте тему и цвет страницы.")
	}
	if len(v.Personal) > 100 {
		return errors.New("На одну франшизу можно добавить до 100 личных скидок.")
	}
	seen := map[string]bool{}
	for _, d := range v.Personal {
		if _, err := time.Parse(time.DateOnly, d.Until); err != nil || partnerID(d.Chat) == 0 || seen[d.Chat] || d.Percent <= 0 || d.Percent > v.MaxDiscount || v.Budget == 0 {
			return errors.New("Для личной скидки нужны уникальный Telegram ID, дата окончания, бюджет и процент в пределах лимита.")
		}
		seen[d.Chat] = true
	}
	if v.MaxDiscount < 0 || v.MaxDiscount > 99 || v.Floor < 0 || v.Floor > 100000000 || v.Budget < 0 || v.Budget > 10000000000 || v.PromoUses < 0 || v.PromoUses > 100000 || v.PromoPercent < 0 || v.PromoPercent > v.MaxDiscount || v.Promo != "" && (!idRE.MatchString(v.Promo) || len(v.Promo) > 32 || v.PromoPercent == 0 || v.PromoUses == 0 || v.Budget == 0) {
		return errors.New("Проверьте промокод, потолок скидки, число активаций и бюджет на месяц.")
	}
	return nil
}

type BusinessInput struct {
	ID, Project, Provider, Token, Shop, Reference, Currency, Beneficiary, Payment string
	Enabled                                                                       bool
	Revision, Amount                                                              int64
}
type MerchantView struct {
	Provider, Shop string
	Enabled        bool
}
type Balance struct {
	Beneficiary, Currency                      string
	Earned, Waiting, Reserved, Paid, Available int64
}
type Payout struct {
	ID, Beneficiary, Currency, Reference, State, Contact string
	Amount                                               int64
	Created                                              time.Time
}
type Summary struct {
	ID                                                 string
	Clients, NewClients, FirstOrders, Active, RUB, XTR int64
	Balances                                           []Balance
	Merchants                                          []MerchantView
	Payouts                                            []Payout
}

func merchantKey(id, name string) string { return "franchise:billing:" + id + ":" + name }

type rowsDB interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// Recompute from the immutable order terms. A partial return reduces the
// original share proportionally and a full return cancels it exactly.
func balances(ctx context.Context, db rowsDB, id string, who int64) ([]Balance, error) {
	rows, e := db.QueryContext(ctx, `WITH movements AS (
 SELECT x.beneficiary,o.currency,
 CASE WHEN o.status='refunded' THEN 0
 WHEN x.partner_funded THEN ((o.amount-coalesce(r.total,0))*x.share/nullif(o.amount,0))::bigint
 ELSE ((o.amount-coalesce(r.total,0))*x.basis_points/10000)::bigint END AS earned,
 (CASE WHEN x.partner_funded THEN coalesce(o.paid,o.delivered) ELSE o.delivered END)+x.delay_days*interval '24 hours'>now() OR o.status='refund_check' AS waiting,0::bigint AS reserved,0::bigint AS paid
 FROM franchise_splits x JOIN franchise_orders o ON o.id=x.order_id
 LEFT JOIN LATERAL(SELECT sum(amount)::bigint total FROM franchise_reversals WHERE order_id=o.id) r ON true
 WHERE x.service=$1 AND o.delivered IS NOT NULL AND o.status IN ('delivered','refunded','refund_check')
 UNION ALL
 SELECT beneficiary,currency,0,false,CASE WHEN state='reserved' THEN amount ELSE 0 END,CASE WHEN state='paid' THEN amount ELSE 0 END FROM franchise_payouts WHERE service=$1
 ) SELECT beneficiary::text,currency,sum(earned),coalesce(sum(earned) FILTER(WHERE waiting),0),sum(reserved),sum(paid)
 FROM movements WHERE beneficiary>0 AND ($2::bigint=0 OR beneficiary=$2) GROUP BY beneficiary,currency ORDER BY beneficiary,currency`, id, who)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer rows.Close()
	var out []Balance
	for rows.Next() {
		var b Balance
		if rows.Scan(&b.Beneficiary, &b.Currency, &b.Earned, &b.Waiting, &b.Reserved, &b.Paid) != nil {
			return nil, ErrUnavailable
		}
		b.Available = b.Earned - b.Waiting - b.Paid - b.Reserved
		out = append(out, b)
	}
	if rows.Err() != nil {
		return nil, ErrUnavailable
	}
	return out, nil
}
func (s Service) Summary(ctx context.Context, pid, id string) (Summary, error) {
	var v Summary
	v.ID = id
	tx, e := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if e != nil {
		return v, ErrUnavailable
	}
	defer tx.Rollback()
	e = tx.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM franchise_clients WHERE service=$1),
 (SELECT count(*) FROM franchise_clients WHERE service=$1 AND joined>now()-interval '30 days'),
 (SELECT count(*) FROM (SELECT chat FROM franchise_orders WHERE service=$1 AND delivered IS NOT NULL AND amount>0 GROUP BY chat HAVING min(delivered)>now()-interval '30 days') t),
 (SELECT count(*) FROM franchise_access WHERE service=$1 AND slot='main' AND expires>now()),
 coalesce(sum(o.amount-coalesce(r.total,0)) FILTER(WHERE currency='RUB'),0),coalesce(sum(o.amount) FILTER(WHERE currency='XTR'),0)
 FROM franchise_services s LEFT JOIN franchise_orders o ON o.service=s.id AND o.status='delivered'
 LEFT JOIN LATERAL(SELECT sum(amount) total FROM franchise_reversals WHERE order_id=o.id) r ON true
 WHERE s.project_id=$2 AND s.id=$1 GROUP BY s.id`, id, pid).Scan(&v.Clients, &v.NewClients, &v.FirstOrders, &v.Active, &v.RUB, &v.XTR)
	if e == sql.ErrNoRows {
		return v, ErrAccess
	}
	if e != nil {
		return v, ErrUnavailable
	}
	v.Balances, e = balances(ctx, tx, id, 0)
	if e != nil {
		return v, e
	}
	rows, e := tx.QueryContext(ctx, `SELECT provider,shop,enabled FROM franchise_merchants WHERE service=$1 ORDER BY provider`, id)
	if e != nil {
		return v, ErrUnavailable
	}
	for rows.Next() {
		var m MerchantView
		if rows.Scan(&m.Provider, &m.Shop, &m.Enabled) != nil {
			rows.Close()
			return v, ErrUnavailable
		}
		v.Merchants = append(v.Merchants, m)
	}
	rows.Close()
	if rows.Err() != nil {
		return v, ErrUnavailable
	}
	v.Payouts, e = listPayouts(ctx, tx, id, 0)
	return v, e
}

func (s Service) BusinessChange(ctx context.Context, pid, actor, action string, in BusinessInput) error {
	if s.Vault == nil || pid == "" || actor == "" || pid != in.Project || in.ID == "" {
		return ErrAccess
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return ErrUnavailable
	}
	defer tx.Rollback()
	var revision int64
	if tx.QueryRowContext(ctx, `SELECT revision FROM franchise_services WHERE project_id=$1 AND id=$2 AND deletion IS NULL FOR UPDATE`, pid, in.ID).Scan(&revision) != nil {
		return ErrAccess
	}
	if revision != in.Revision {
		return ErrConflict
	}
	if action == "merchant-check" {
		if !providerName(in.Provider) {
			return ErrAccess
		}
		// Avoid holding a project lock across an external request. Detect a
		// simultaneous replacement before attesting to the saved credential.
		if tx.Rollback() != nil {
			return ErrUnavailable
		}
		m, err := s.merchant(ctx, in.ID, in.Provider)
		if err != nil {
			return err
		}
		if err = m.probe(ctx); err != nil {
			return err
		}
		var current bool
		if s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM franchise_services WHERE project_id=$1 AND id=$2 AND revision=$3 AND deletion IS NULL)", pid, in.ID, in.Revision).Scan(&current) != nil || !current {
			return ErrConflict
		}
		return nil
	}
	switch action {
	case "merchant":
		if !providerName(in.Provider) {
			return ErrAccess
		}
		var shop string
		e = tx.QueryRowContext(ctx, `SELECT shop FROM franchise_merchants WHERE service=$1 AND provider=$2`, in.ID, in.Provider).Scan(&shop)
		if e != nil && e != sql.ErrNoRows {
			return ErrUnavailable
		}
		if in.Token == "" {
			if e == sql.ErrNoRows || in.Shop != shop {
				return errors.New("Для новой кассы или смены магазина нужен новый токен.")
			}
			_, e = tx.ExecContext(ctx, `UPDATE franchise_merchants SET enabled=$3,updated_at=now() WHERE service=$1 AND provider=$2`, in.ID, in.Provider, in.Enabled)
		} else {
			if len(in.Token) < 8 || len(in.Token) > 512 || strings.IndexFunc(in.Token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 || in.Provider == "cardlink" && !idRE.MatchString(in.Shop) || in.Provider != "cardlink" && in.Shop != "" {
				return errors.New("Проверьте формат токена и идентификатор магазина Cardlink.")
			}
			var pending bool
			if tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM franchise_orders WHERE service=$1 AND provider=$2 AND status IN ('closed','invoiced','creating','review'))`, in.ID, in.Provider).Scan(&pending) != nil {
				return ErrUnavailable
			}
			if pending {
				return errors.New("Завершите сверку выставленных счетов до замены ключа.")
			}
			_, e = tx.ExecContext(ctx, `INSERT INTO franchise_merchants(service,provider,shop,token_digest,enabled) VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(service,provider) DO UPDATE SET shop=$3,token_digest=$4,enabled=$5,updated_at=now()`, in.ID, in.Provider, in.Shop, hash(in.Token), in.Enabled)
			if e != nil {
				return errors.New("Касса не сохранена. Проверьте, не привязан ли ключ или магазин к другой франшизе.")
			}
			e = s.Vault.WithTx(tx).Put(ctx, merchantKey(in.ID, in.Provider), "franchise_merchant", []byte(in.Token), nil)
		}
		if e == nil {
			_, e = tx.ExecContext(ctx, "UPDATE franchise_services SET revision=revision+1,modified=now() WHERE id=$1", in.ID)
		}
	case "reserve":
		who := partnerID(in.Beneficiary)
		if who == 0 || in.Amount <= 0 || !idRE.MatchString(in.Reference) || in.Currency != "RUB" && in.Currency != "XTR" {
			return errors.New("Проверьте сумму, получателя и уникальный номер операции.")
		}
		list, err := balances(ctx, tx, in.ID, who)
		if err != nil {
			return err
		}
		ok := false
		for _, b := range list {
			if b.Currency == in.Currency && b.Available >= in.Amount {
				ok = true
			}
		}
		if !ok {
			return errors.New("Сумма превышает доступный баланс.")
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO franchise_payouts(id,service,beneficiary,currency,reference,amount,actor,state) VALUES($1,$2,$3,$4,$5,$6,$7,'reserved')`, uid(), in.ID, who, in.Currency, in.Reference, in.Amount, actor)
		if e != nil {
			return errors.New("Не удалось создать резерв. Проверьте номер выплаты на повтор.")
		}
	case "settle", "cancel":
		state := "paid"
		if action == "cancel" {
			state = "cancelled"
		}
		var r sql.Result
		r, e = tx.ExecContext(ctx, `UPDATE franchise_payouts SET state=$3,resolved_at=now() WHERE service=$1 AND id=$2 AND state='reserved'`, in.ID, in.Payment, state)
		if e == nil {
			if n, _ := r.RowsAffected(); n != 1 {
				return ErrConflict
			}
		}
	case "recheck":
		if in.Reference != "" && !idRE.MatchString(in.Reference) {
			return ErrConflict
		}
		var r sql.Result
		r, e = tx.ExecContext(ctx, `UPDATE franchise_orders SET status='invoiced',external_id=coalesce(external_id,nullif($3,'')),retry=now(),attempt=0,detail=''
 WHERE service=$1 AND id=$2 AND provider IS NOT NULL AND status='review' AND (external_id IS NOT NULL OR $3<>'')`, in.ID, in.Payment, in.Reference)
		if e == nil {
			if n, _ := r.RowsAffected(); n != 1 {
				return ErrConflict
			}
		}
	case "reverse":
		if in.Amount < 1 || !idRE.MatchString(in.Reference) {
			return ErrConflict
		}
		var r sql.Result
		r, e = tx.ExecContext(ctx, `INSERT INTO franchise_reversals(order_id,reference,amount,actor)
 SELECT id,$3,$4,$5 FROM franchise_orders WHERE service=$1 AND id=$2 AND status='delivered' AND currency='RUB'
 AND amount >= $4::bigint+coalesce((SELECT sum(amount) FROM franchise_reversals WHERE order_id=$2),0) ON CONFLICT DO NOTHING`, in.ID, in.Payment, in.Reference, in.Amount, actor)
		if e == nil {
			if n, _ := r.RowsAffected(); n != 1 {
				return errors.New("Проверьте возврат, остаток суммы и номер операции.")
			}
		}
	default:
		return ErrAccess
	}
	if e != nil || tx.Commit() != nil {
		return ErrUnavailable
	}
	return nil
}

func recordTerms(ctx context.Context, tx *sql.Tx, id, order string, b Business, plan Plan, gross, discount int64, code string) error {
	rate := b.rate(plan)
	share := gross * int64(rate) / 10000
	if b.Partner != "" {
		if discount > share {
			return errLimit
		}
		share -= discount
	}
	_, e := tx.ExecContext(ctx, `INSERT INTO franchise_splits(order_id,service,beneficiary,basis_points,gross,discount,share,delay_days,used_promo,partner_funded,promo_code)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,true,$10)`, order, id, partnerID(b.Partner), rate, gross, discount, share, b.Hold, code != "", code)
	return e
}
func partnerReport(ctx context.Context, tx *sql.Tx, id string, chat int64, c Config) (reply, error) {
	if partnerID(c.Business.Partner) != chat {
		return message(chat, "Раздел недоступен."), nil
	}
	var clients, newClients, paid int64
	if tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER(WHERE joined>now()-interval '30 days'),(SELECT count(DISTINCT chat) FROM franchise_orders WHERE service=$1 AND amount>0 AND status='delivered') FROM franchise_clients WHERE service=$1`, id).Scan(&clients, &newClients, &paid) != nil {
		return reply{}, ErrUnavailable
	}
	list, e := balances(ctx, tx, id, chat)
	if e != nil {
		return reply{}, e
	}
	text := fmt.Sprintf("%s · Кабинет партнёра\nКлиентов · %d\nЗа 30 дней пришло · %d\nПлативших за всё время · %d\nБазовая доля · %.2f%%", c.Name, clients, newClients, paid, float64(c.Business.Rate)/100)
	for _, p := range c.Plans {
		if p.PartnerRate != nil {
			text += fmt.Sprintf("\n%s · %.2f%%", p.Name, float64(*p.PartnerRate)/100)
		}
	}
	for _, b := range list {
		format := func(v int64) string {
			if b.Currency == "RUB" {
				return fmt.Sprintf("%.2f ₽", float64(v)/100)
			}
			return fmt.Sprintf("%d ★", v)
		}
		text += fmt.Sprintf("\n\nНачислено · %s\nОжидает · %s\nВ резерве · %s\nВыплачено · %s\nБаланс · %s", format(b.Earned), format(b.Waiting), format(b.Reserved), format(b.Paid), format(b.Available))
	}
	if len(list) == 0 {
		text += "\nНачислений пока нет."
	}
	rows, err := tx.QueryContext(ctx, `SELECT currency,amount,state,coalesce(resolved_at,created_at) AT TIME ZONE 'Europe/Moscow' FROM franchise_payouts WHERE service=$1 AND beneficiary=$2 ORDER BY coalesce(resolved_at,created_at) DESC LIMIT 5`, id, chat)
	if err != nil {
		return reply{}, ErrUnavailable
	}
	defer rows.Close()
	first := true
	for rows.Next() {
		var cur, state string
		var amount int64
		var at time.Time
		if rows.Scan(&cur, &amount, &state, &at) != nil {
			return reply{}, ErrUnavailable
		}
		if first {
			text += "\n\nПоследние выплаты · МСК"
			first = false
		}
		price := fmt.Sprintf("%d ★", amount)
		if cur == "RUB" {
			price = rub(amount)
		}
		text += "\n" + at.Format("02.01.06") + " · " + price + " · " + map[string]string{"reserved": "в резерве", "paid": "выплачено", "cancelled": "отменено"}[state]
	}
	if rows.Err() != nil {
		return reply{}, ErrUnavailable
	}
	rowsUI := [][]obj{{c.key("Обновить", "partner")}, {c.key("Назад", "home")}}
	if c.cabinet() && domainRE.MatchString(c.Domain) {
		rowsUI = append([][]obj{{c.url("Промокоды и выплаты", "partner", "https://"+c.Domain+"/")}}, rowsUI...)
	}
	return keyboard(message(chat, text), rowsUI), nil
}
func liveConfig(raw []byte) (Config, error) {
	var c Config
	err := json.Unmarshal(raw, &c)
	return c, err
}
