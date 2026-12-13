package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/looksmm/axottle/internal/botpoll"
)

var callBot = botpoll.Call

type person struct {
	ID       int64
	Username string
	Name     string `json:"first_name"`
	Bot      bool   `json:"is_bot"`
}

func checkBot(ctx context.Context, key string) (person, error) {
	var p person
	var hook struct{ URL string }
	if !tokenRE.MatchString(key) || callBot(ctx, key, "getMe", struct{}{}, &p) != nil || p.ID <= 0 || !p.Bot || p.Username == "" || !strings.HasPrefix(key, fmt.Sprint(p.ID)+":") {
		return p, errors.New("Telegram не подтвердил токен BotFather.")
	}
	if callBot(ctx, key, "getWebhookInfo", struct{}{}, &hook) != nil || hook.URL != "" {
		return p, errors.New("У бота есть webhook или его состояние неизвестно. Подключение остановлено.")
	}
	return p, nil
}

type payment struct {
	Payload  string `json:"invoice_payload"`
	Amount   int    `json:"total_amount"`
	Currency string
	Charge   string `json:"telegram_payment_charge_id"`
}
type update struct {
	ID      int64 `json:"update_id"`
	Message *struct {
		Chat struct {
			ID   int64
			Type string
		}
		From    person
		Text    string
		Payment *payment `json:"successful_payment"`
		Refund  *payment `json:"refunded_payment"`
	}
	Callback *struct {
		ID, Data string
		From     person
		Message  struct {
			Chat struct {
				ID   int64
				Type string
			}
		}
	} `json:"callback_query"`
	Check *struct {
		ID   string
		From person
		payment
	} `json:"pre_checkout_query"`
}

func (s Service) Lease(ctx context.Context, pid, node, owner string) ([]botpoll.Assignment, error) {
	rows, e := s.DB.QueryContext(ctx, `UPDATE franchise_services SET owner=$3,lease_until=now()+interval '40 seconds' WHERE project_id=$1 AND running AND live->>'Node'=$2 AND (owner=$3 OR lease_until IS NULL OR lease_until<now()) RETURNING id,published,cursor_id`, pid, node, owner)
	if e != nil {
		return nil, ErrUnavailable
	}
	list := []botpoll.Assignment{}
	for rows.Next() {
		var a botpoll.Assignment
		if rows.Scan(&a.ID, &a.Epoch, &a.Cursor) != nil {
			rows.Close()
			return nil, ErrUnavailable
		}
		list = append(list, a)
	}
	rows.Close()
	if rows.Err() != nil {
		return nil, ErrUnavailable
	}
	for i, v := range list {
		key, e := s.token(ctx, v.ID)
		if e != nil {
			return nil, e
		}
		list[i].Token = key
	}
	return list, nil
}

type obj = map[string]any
type reply struct {
	method string
	data   obj
}

func message(id int64, txt string) reply {
	return reply{"sendMessage", obj{"chat_id": id, "text": txt}}
}
func key(label, cmd string) obj { return obj{"text": label, "callback_data": cmd} }
func keyboard(msg reply, rows [][]obj) reply {
	if len(rows) > 0 {
		msg.data["reply_markup"] = obj{"inline_keyboard": rows}
	}
	return msg
}
func (s Service) Event(ctx context.Context, pid, node, owner string, req botpoll.Request) error {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var raw []byte
	var cursor int64
	var username string
	if tx.QueryRowContext(ctx, `SELECT live,cursor_id,username FROM franchise_services WHERE project_id=$1 AND id=$2 AND running AND owner=$3 AND published=$4 AND live->>'Node'=$5 AND lease_until>now() FOR UPDATE`, pid, req.ID, owner, req.Epoch, node).Scan(&raw, &cursor, &username) != nil {
		return ErrAccess
	}
	fault := ""
	if req.Fault != "" {
		fault = "Не удалось получить события Telegram. Проверьте токен и второй процесс бота."
	}
	var result reply
	var cb string
	var key string
	if len(req.Update) > 0 && string(req.Update) != "null" {
		var u update
		var c Config
		if json.Unmarshal(req.Update, &u) != nil || json.Unmarshal(raw, &c) != nil || u.ID <= 0 || u.ID > 1<<32 {
			return ErrAccess
		}
		if u.ID < cursor {
			return nil
		}
		r, e := tx.ExecContext(ctx, "INSERT INTO franchise_events(service,update_id) VALUES($1,$2) ON CONFLICT DO NOTHING", req.ID, u.ID)
		if e != nil {
			return e
		}
		if n, _ := r.RowsAffected(); n == 1 {
			key, e = s.token(ctx, req.ID)
			if e != nil {
				return e
			}
			result, e = s.process(ctx, tx, pid, req.ID, username, c, u)
			if e != nil {
				return e
			}
			if u.Callback != nil {
				cb = u.Callback.ID
			}
		}
		cursor = u.ID + 1
	}
	_, e = tx.ExecContext(ctx, "UPDATE franchise_services SET cursor_id=$2,seen=now(),fault=$3 WHERE id=$1", req.ID, cursor, fault)
	if e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	if cb != "" {
		_ = callBot(ctx, key, "answerCallbackQuery", obj{"callback_query_id": cb}, nil)
	}
	if result.method != "" {
		if e = callBot(ctx, key, result.method, result.data, nil); e != nil {
			if result.method == "sendPhoto" {
				delete(result.data, "photo")
				result.data["text"] = result.data["caption"]
				delete(result.data, "caption")
				e = callBot(ctx, key, "sendMessage", result.data, nil)
			}
			if e != nil {
				_, _ = s.DB.ExecContext(ctx, `UPDATE franchise_services SET fault='Telegram не принял ответ бота.' WHERE id=$1 AND published=$2`, req.ID, req.Epoch)
			}
		}
	}
	return nil
}
func (s Service) process(ctx context.Context, tx *sql.Tx, pid, id, username string, c Config, u update) (reply, error) {
	if q := u.Check; q != nil {
		var valid bool
		e := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM franchise_orders WHERE service=$1 AND chat=$2 AND id=$3 AND amount=$4 AND currency='XTR' AND status='pending' AND created_at>now()-interval '30 minutes')`, id, q.From.ID, q.Payload, q.Amount).Scan(&valid)
		answer := obj{"pre_checkout_query_id": q.ID, "ok": valid && q.Currency == "XTR"}
		if answer["ok"] == false {
			answer["error_message"] = "Заказ истёк. Выберите тариф заново."
		}
		return reply{"answerPreCheckoutQuery", answer}, e
	}
	var from person
	var action string
	var ref int64
	if m := u.Message; m != nil && m.Chat.Type == "private" && m.Chat.ID == m.From.ID {
		from = m.From
		action = strings.TrimPrefix(m.Text, "/")
		if strings.HasPrefix(m.Text, "/start ") {
			ref, _ = strconv.ParseInt(strings.TrimPrefix(m.Text, "/start ref_"), 10, 64)
			action = "home"
		}
	} else if q := u.Callback; q != nil && q.Message.Chat.Type == "private" && q.From.ID == q.Message.Chat.ID {
		from = q.From
		action = q.Data
	} else {
		return reply{}, nil
	}
	chat := from.ID
	if chat <= 0 || from.Bot {
		return reply{}, nil
	}
	_, e := tx.ExecContext(ctx, `INSERT INTO franchise_clients(service,chat,ref) VALUES($1,$2,(SELECT chat FROM franchise_clients WHERE service=$1 AND chat=$3 AND chat<>$2)) ON CONFLICT(service,chat) DO UPDATE SET seen=now()`, id, chat, ref)
	if e != nil {
		return reply{}, e
	}
	if m := u.Message; m != nil && (m.Payment != nil || m.Refund != nil) {
		p := m.Payment
		status := "verify"
		if p == nil {
			p = m.Refund
			status = "refund_check"
		}
		if p.Currency != "XTR" || p.Charge == "" {
			return reply{}, nil
		}
		_, e = tx.ExecContext(ctx, `UPDATE franchise_orders SET status=$6,charge=$5,retry=now() WHERE service=$1 AND chat=$2 AND id=$3 AND amount=$4 AND currency='XTR' AND ((status='pending' AND $6='verify') OR (charge=$5 AND status NOT IN ('refunded','refund_check') AND $6='refund_check'))`, id, chat, p.Payload, p.Amount, p.Charge, status)
		return reply{}, e
	}
	var used, active bool
	var expires sql.NullTime
	if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM franchise_orders WHERE service=$1 AND chat=$2 AND currency IN ('TRIAL','XTR') AND status<>'pending'),coalesce(max(expires)>now(),false),max(expires) FROM franchise_access WHERE service=$1 AND chat=$2 AND slot='main'`, id, chat).Scan(&used, &active, &expires); e != nil {
		return reply{}, e
	}
	fallback := func(t string) reply {
		return keyboard(message(chat, t), [][]obj{{key("Главное меню", "home")}})
	}
	if action == "trial" {
		if used || c.Trial == nil {
			return fallback("Пробный период недоступен."), nil
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid) VALUES($1,$2,$3,$4,0,'TRIAL','paid',now()) ON CONFLICT DO NOTHING`, uid(), id, chat, Encode(c.Trial))
		return fallback("Готовим пробную подписку. Пришлём ссылку сюда."), e
	}
	if action == "account" {
		if !expires.Valid {
			return fallback("У вас пока нет подписки."), nil
		}
		msg, err := s.accountReply(ctx, pid, id, chat, c)
		if err != nil {
			return fallback("Не удалось проверить подписку. Повторите попытку через минуту."), nil
		}
		return msg, nil
	}
	if action == "paysupport" || action == "support" {
		return fallback("Поддержка " + c.Name + "\n" + c.Support), nil
	}
	if action == "invite" {
		return fallback(fmt.Sprintf("Ваша ссылка для приглашения\nhttps://t.me/%s?start=ref_%d", username, chat)), nil
	}
	if action == "buy" {
		var rows [][]obj
		for _, p := range c.Plans {
			rows = append(rows, []obj{key(fmt.Sprintf("%s · %d дн. · %d ★", p.Name, p.Days, p.Stars), "plan:"+hash(string(Encode(p)))[:16])})
		}
		if len(rows) == 0 {
			return fallback("Сейчас нет доступных тарифов."), nil
		}
		return keyboard(message(chat, "Выберите тариф"), append(rows, []obj{key("Главное меню", "home")})), nil
	}
	if strings.HasPrefix(action, "plan:") {
		for _, p := range c.Plans {
			if action != "plan:"+hash(string(Encode(p)))[:16] {
				continue
			}
			order := uid()
			_, e = tx.ExecContext(ctx, `INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status) VALUES($1,$2,$3,$4,$5,'XTR','pending')`, order, id, chat, Encode(p), p.Stars)
			return reply{"sendInvoice", obj{"chat_id": chat, "title": p.Name, "description": fmt.Sprintf("%s · %d дн. · до %d устройств", c.Name, p.Days, p.Devices), "payload": order, "currency": "XTR", "prices": []obj{{"label": p.Name, "amount": p.Stars}}}}, e
		}
		return fallback("Тариф изменился. Откройте покупку заново."), nil
	}
	state := "new"
	if active {
		state = "active"
	} else if used {
		state = "expired"
	}
	screen, ok := c.Screens[action]
	if !ok || action == "home" || action == "start" {
		screen = c.Screens[state]
	}
	if screen.Text == "" {
		screen.Text = "Добро пожаловать в {service}, {name}!"
	}
	date := "—"
	if expires.Valid {
		date = expires.Time.UTC().Format("02.01.2006")
	}
	text := strings.NewReplacer("{name}", from.Name, "{service}", c.Name, "{date}", date).Replace(screen.Text)
	msg := message(chat, text)
	if screen.Image != "" {
		msg = reply{"sendPhoto", obj{"chat_id": chat, "photo": screen.Image, "caption": text}}
	}
	var rows [][]obj
	for _, b := range screen.Buttons {
		if b.Action == "trial" && (used || c.Trial == nil) || b.Action == "buy" && len(c.Plans) == 0 || b.Action == "account" && !expires.Valid {
			continue
		}
		button := key(b.Label, b.Action)
		if b.Pair && len(rows) > 0 && len(rows[len(rows)-1]) < 2 {
			rows[len(rows)-1] = append(rows[len(rows)-1], button)
		} else {
			rows = append(rows, []obj{button})
		}
	}
	if len(rows) == 0 {
		if c.Trial != nil && !used {
			rows = append(rows, []obj{key("Бесплатный пробный период", "trial")})
		}
		if expires.Valid {
			rows = append(rows, []obj{key("Моя подписка", "account")})
		}
		if len(c.Plans) > 0 {
			rows = append(rows, []obj{key("Купить подписку", "buy")})
		}
		rows = append(rows, []obj{key("Поддержка", "support")})
	}
	return keyboard(msg, rows), nil
}
func (s Service) accountReply(ctx context.Context, pid, id string, chat int64, c Config) (reply, error) {
	r, e := s.remna(ctx, pid, c.Connection)
	if e != nil {
		return reply{}, e
	}
	text := c.Name
	rows := [][]obj{}
	for _, slot := range []string{"main", "wl"} {
		var remoteID int64
		e = s.DB.QueryRowContext(ctx, "SELECT remote_id FROM franchise_access WHERE service=$1 AND chat=$2 AND slot=$3 AND expires>now()", id, chat, slot).Scan(&remoteID)
		if errors.Is(e, sql.ErrNoRows) {
			continue
		}
		if e != nil {
			return reply{}, e
		}
		v, e := r.lookup(ctx, id, chat, slot, c)
		if e != nil || v.ID != remoteID || link(v, c) == "" {
			return reply{}, errRemote
		}
		title := "Основная"
		if slot == "wl" {
			title = "Белые списки"
		}
		text += "\n\n" + title + " · до " + v.ExpireAt.UTC().Format("02.01.2006") + "\n" + link(v, c)
		rows = append(rows, []obj{{"text": "Открыть · " + title, "url": link(v, c)}})
	}
	if len(rows) == 0 {
		text += "\nСрок подписки истёк."
	}
	msg := message(chat, text)
	msg.data["link_preview_options"] = obj{"is_disabled": true}
	return keyboard(msg, append(rows, []obj{key("Главное меню", "home")})), nil
}
