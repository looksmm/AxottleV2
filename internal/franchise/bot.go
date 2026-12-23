package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2-sdk/botpoll"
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
	var hook struct{ URL *string }
	if !tokenRE.MatchString(key) {
		return p, errBotIdentity
	}
	if callBot(ctx, key, "getMe", struct{}{}, &p) != nil {
		return p, errBotUnavailable
	}
	if p.ID <= 0 || !p.Bot || strings.TrimSpace(p.Username) == "" || !strings.HasPrefix(key, fmt.Sprint(p.ID)+":") {
		return p, errBotIdentity
	}
	if callBot(ctx, key, "getWebhookInfo", struct{}{}, &hook) != nil || hook.URL == nil {
		return p, errBotUnavailable
	}
	if *hook.URL != "" {
		return p, errBotWebhook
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
	membership membership
	ID         int64 `json:"update_id"`
	Message    *struct {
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
			ID    int64 `json:"message_id"`
			Photo []photoSize
			Chat  struct {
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
	ready := list[:0]
	for _, v := range list {
		key, e := s.token(ctx, v.ID)
		if e != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			_, _ = s.DB.ExecContext(ctx, "UPDATE franchise_services SET fault='Проверьте доступ к токену бота.' WHERE id=$1 AND published=$2 AND fault=''", v.ID, v.Epoch)
			continue
		}
		v.Token = key
		ready = append(ready, v)
	}
	return ready, nil
}

type obj = map[string]any
type reply struct {
	ChannelVersion            string `json:",omitempty"`
	campaign                  string
	epoch                     int64 // set only when dispatching a persisted reply
	Chat, Message             int64
	Current                   photoSize
	Text, Image, ImageVersion string
	Rows                      [][]obj
	Entities                  []messageEntity `json:",omitempty"`
	Account                   bool
	Manage                    string `json:",omitempty"`
	LoginDigest               string `json:",omitempty"`
	Invoice, Check            obj
}

func message(id int64, txt string) reply     { return reply{Chat: id, Text: txt} }
func keyboard(msg reply, rows [][]obj) reply { msg.Rows = rows; return msg }

func (s Service) Event(ctx context.Context, pid, node, owner string, req botpoll.Request) error {
	membership := s.preflight(ctx, pid, node, owner, req)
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
	var cb, alert string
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
			u.membership = membership
			result, e = s.process(ctx, tx, req.ID, username, c, u)
			if e != nil {
				return e
			}
			if u.Callback != nil {
				cb = u.Callback.ID
				if u.Callback.Data == "check_channel" && result.ChannelVersion != "" {
					alert = "Подписка на канал не найдена. Подпишитесь и повторите проверку."
					if !membership.known || membership.version != result.ChannelVersion {
						alert = "Не удалось проверить подписку в Telegram. Попробуйте позже."
					}
				}
				if result.Chat > 0 && result.Invoice == nil {
					result.Message = u.Callback.Message.ID
					result.Current = largest(u.Callback.Message.Photo)
				}
			}
			if result.Chat > 0 {
				if e = enqueue(ctx, tx, req.ID, req.Epoch, u.ID, result); e != nil {
					return e
				}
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
	if result.Chat > 0 && result.Check == nil && s.Replies != nil {
		select {
		case s.Replies <- req.ID:
		default:
		} // the periodic drain covers a full channel
	}
	if cb != "" {
		ack, cancel := context.WithTimeout(ctx, 2*time.Second)
		answer := obj{"callback_query_id": cb}
		if alert != "" {
			answer["text"], answer["show_alert"] = alert, true
		}
		_ = callBot(ack, key, "answerCallbackQuery", answer, nil)
		cancel()
	}
	if result.Check != nil {
		_ = callBot(ctx, key, "answerPreCheckoutQuery", result.Check, nil)
	} else if result.Chat > 0 && s.Replies == nil {
		// Synchronous mode for a service used without background workers.
		s.flush(context.WithoutCancel(ctx), req.ID)
	}
	return nil
}

// Normalize commands before both membership preflight and dispatch. A suffix
// for another bot must never turn into a command for this one.
func botCommand(text string) (cmd, recipient, arg string) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return text, "", ""
	}
	if i := strings.IndexAny(text, " \t\n\r"); i >= 0 {
		arg = strings.TrimSpace(text[i+1:])
		text = text[:i]
	}
	cmd, recipient, _ = strings.Cut(text, "@")
	return cmd, recipient, arg
}

func (s Service) process(ctx context.Context, tx *sql.Tx, id, username string, c Config, u update) (reply, error) {
	if q := u.Check; q != nil {
		var valid bool
		e := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM franchise_orders WHERE service=$1 AND chat=$2 AND id=$3 AND amount=$4 AND currency='XTR' AND status='pending' AND created_at>now()-interval '30 minutes'
 AND EXISTS(SELECT FROM franchise_clients WHERE service=$1 AND chat=$2 AND NOT banned)
 AND NOT EXISTS(SELECT FROM franchise_channel WHERE service=$1 AND mode='entry' AND NOT (version=$5 AND $6)))`, id, q.From.ID, q.Payload, q.Amount, u.membership.version, u.membership.known && u.membership.member).Scan(&valid)
		answer := obj{"pre_checkout_query_id": q.ID, "ok": valid && q.Currency == "XTR"}
		if answer["ok"] == false {
			answer["error_message"] = "Заказ истёк. Выберите тариф заново."
		}
		return reply{Check: answer}, e
	}
	var from person
	var action string
	var ref int64
	var started bool
	if m := u.Message; m != nil && m.Chat.Type == "private" && m.Chat.ID == m.From.ID {
		from = m.From
		cmd, recipient, arg := botCommand(m.Text)
		if recipient != "" && !strings.EqualFold(recipient, strings.TrimPrefix(username, "@")) {
			return reply{}, nil
		}
		m.Text = cmd
		if arg != "" {
			m.Text += " " + arg
		}
		action = strings.TrimPrefix(m.Text, "/")
		if cmd == "/start" {
			started = true
			ref = partnerID(strings.TrimPrefix(arg, "ref_"))
			action = "home"
			if c.cabinet() && arg == "account" {
				action = "account"
			}
			if c.cabinet() && arg == "cabinet" {
				action = "login"
			}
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
	_, e := tx.ExecContext(ctx, `INSERT INTO franchise_clients(service,chat,ref,started_at,first_name,username)
 VALUES($1,$2,(SELECT chat FROM franchise_clients WHERE service=$1 AND chat=$3 AND chat<>$2),CASE WHEN $4 THEN now() END,$5,$6)
 ON CONFLICT(service,chat) DO UPDATE SET seen=now(),username=excluded.username,blocked=false,started_at=coalesce(franchise_clients.started_at,excluded.started_at),
 first_name=coalesce(nullif(excluded.first_name,''),franchise_clients.first_name)`, id, chat, ref, started, noticeName(from.Name), noticeName(from.Username))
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
	if chat == partnerID(c.Business.Partner) {
		if r, handled, err := partnerChat(ctx, tx, id, c, from, action, u); handled || err != nil {
			return r, err
		}
	}
	var banned bool
	var pendingAction string
	if e = tx.QueryRowContext(ctx, "SELECT banned,pending_action FROM franchise_clients WHERE service=$1 AND chat=$2", id, chat).Scan(&banned, &pendingAction); e != nil {
		return reply{}, e
	}
	if banned {
		return message(chat, "Действие ограничено администратором."), nil
	}
	if started && strings.HasPrefix(u.Message.Text, "/start pair_") {
		res, err := tx.ExecContext(ctx, "UPDATE franchise_pairing SET chat=$3,digest=NULL WHERE service=$1 AND digest=$2 AND expires>now()", id, hash(strings.TrimPrefix(u.Message.Text, "/start pair_")), chat)
		if err != nil {
			return reply{}, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return message(chat, "Чат подтверждён для тестовых рассылок на 10 минут."), nil
		}
		return message(chat, "Ссылка устарела. Создайте новую в панели."), nil
	}
	if action == "servers" {
		action = "home"
	}
	if action == "check_channel" {
		action = pendingAction
		if action == "" {
			action = "home"
		}
	}
	if msg, stop, err := checkChannelGate(ctx, tx, id, chat, c, action, u.membership); stop {
		return msg, err
	}
	if pendingAction != "" && action == pendingAction {
		if _, e = tx.ExecContext(ctx, "UPDATE franchise_clients SET pending_action='' WHERE service=$1 AND chat=$2", id, chat); e != nil {
			return reply{}, e
		}
	}
	if action == "partner" || strings.HasPrefix(action, "fp:") {
		return keyboard(message(chat, "Раздел доступен только владельцу франшизы."), [][]obj{{c.key("Главное меню", "home")}}), nil
	}
	if action == "reminders" || action == "reminders_off" || action == "reminders_on" {
		var muted bool
		e := tx.QueryRowContext(ctx, `UPDATE franchise_clients SET mute_reminders=CASE $3::text
 WHEN 'reminders_off' THEN true WHEN 'reminders_on' THEN false ELSE mute_reminders END
 WHERE service=$1 AND chat=$2 RETURNING mute_reminders`, id, chat, action).Scan(&muted)
		label, text, next := "Отключить", "Напоминания о пробном периоде и продлении включены.", "reminders_off"
		if muted {
			label, text, next = "Включить", "Напоминания отключены. Уведомления о платежах, устройствах и бонусах сохранятся.", "reminders_on"
		}
		return keyboard(message(chat, text), [][]obj{{c.key(label, next)}, {c.key("Главное меню", "home")}}), e
	}
	if c.cabinet() && action == "login" {
		return loginCode(ctx, tx, id, chat, c)
	}
	var used, active bool
	var expires sql.NullTime
	if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM franchise_orders WHERE service=$1 AND chat=$2 AND (currency='TRIAL' OR currency='XTR' AND status<>'pending' OR currency='RUB' AND paid IS NOT NULL)),coalesce(max(expires)>now(),false),max(expires) FROM franchise_access WHERE service=$1 AND chat=$2 AND slot='main'`, id, chat).Scan(&used, &active, &expires); e != nil {
		return reply{}, e
	}
	fallback := func(t string) reply {
		return keyboard(message(chat, t), [][]obj{{c.key("Назад", "home")}})
	}
	if action == "trial" {
		if c.cabinet() {
			var pending bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM franchise_orders WHERE service=$1 AND chat=$2 AND status IN ('creating','review','invoiced','verify')) OR EXISTS(SELECT FROM franchise_access WHERE service=$1 AND chat=$2)", id, chat).Scan(&pending); err != nil {
				return reply{}, err
			}
			used = used || pending
		}
		if used || c.Trial == nil {
			return fallback("Пробный период недоступен."), nil
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO franchise_orders(id,service,chat,plan,amount,currency,status,paid) VALUES($1,$2,$3,$4,0,'TRIAL','paid',now()) ON CONFLICT DO NOTHING`, uid(), id, chat, Encode(c.Trial))
		return fallback("Готовим пробную подписку. Пришлём ссылку сюда."), e
	}
	if c.cabinet() && u.Message == nil && u.Callback != nil && len(action) <= 64 && deviceAction(action) {
		return reply{Chat: chat, Manage: action}, nil
	}
	if !expires.Valid && c.cabinet() && c.offersWeb() && (action == "buy" || action == "renew" || action == "account") {
		return keyboard(message(chat, "Выберите тариф в личном кабинете."), [][]obj{{c.purchaseButton()}, {c.key("Назад", "home")}}), nil
	}
	if action == "account" || action == "renew" {
		if !expires.Valid {
			return fallback("У вас пока нет подписки."), nil
		}
		// Returning to the account also cancels an outstanding key rotation.
		if action == "account" {
			if _, e = tx.ExecContext(ctx, "DELETE FROM franchise_key_confirmations WHERE service=$1 AND chat=$2 AND device_hash=''", id, chat); e != nil {
				return reply{}, e
			}
		}
		return reply{Chat: chat, Account: true}, nil
	}
	if action == "support" {
		for _, b := range c.Screens["help"].Buttons {
			if b.Action == "contact" {
				action = "help"
				break
			}
		}
	}
	if action == "paysupport" || action == "support" || action == "contact" {
		return keyboard(message(chat, "Поддержка "+c.Name), [][]obj{{c.url("Написать в поддержку", "support", c.Support)}, {c.key("Назад", "home")}}), nil
	}
	if action == "invite" {
		refURL := fmt.Sprintf("https://t.me/%s?start=ref_%d", username, chat)
		msg := message(chat, "")
		details, err := referralSummary(ctx, tx, id, chat, c)
		if err != nil {
			return reply{}, err
		}
		msg.line(c, "invite", details+"\n\nВаша ссылка для приглашения\n"+refURL)
		return keyboard(msg, [][]obj{{c.url("Поделиться с другом", "share", "https://t.me/share/url?url="+url.QueryEscape(refURL))}, {c.key("Вывод через поддержку", "support")}, {c.key("Назад", "home")}}), nil
	}
	// Old inline keyboards now refresh the menu and cannot create an invoice.
	if action == "buy" || strings.HasPrefix(action, "plan:") {
		action = "home"
	}
	state := "new"
	if active {
		state = "active"
	} else if used {
		state = "expired"
	}
	screen, ok := c.Screens[action]
	home := !ok || action == "home" || action == "start"
	if home {
		screen = c.Screens[state]
		action = state
	}
	if screen.Text == "" {
		screen.Text = "Добро пожаловать в {service}, {name}!"
	}
	date := "—"
	if expires.Valid {
		date = expires.Time.In(time.FixedZone("MSK", 10800)).Format("02.01.2006")
	}
	limit := 15
	if c.Cabinet != nil && c.Cabinet.MaxDevices > 0 {
		limit = c.Cabinet.MaxDevices
	}
	fields := strings.NewReplacer("{name}", from.Name, "{service}", c.Name, "{date}", date, "{max_devices}", strconv.Itoa(limit), "{extra}", c.extraName())
	msg := c.screenMessage(chat, action, screen.Text, fields)
	if screen.Image != "" {
		msg.Image = screen.Image
		msg.ImageVersion = screen.ImageVersion
	}
	var rows [][]obj
	hasPurchase := false
	for _, b := range screen.Buttons {
		if c.cabinet() && !expires.Valid && (b.Action == "buy" || b.Action == "renew") {
			if c.offersWeb() && !hasPurchase {
				rows = append(rows, []obj{c.purchaseButton()})
				hasPurchase = true
			}
			continue
		}
		if c.cabinet() && b.Action == "buy" {
			b.Label = "Продлить подписку"
			b.Action = "renew"
		}
		if b.Action == "renew" && (!c.cabinet() || !expires.Valid || !c.offersWeb()) {
			continue
		}
		if b.Action == "partner" || b.Action == "servers" {
			continue
		}
		if b.Action == "trial" && (used || c.Trial == nil) || b.Action == "buy" && !c.offersWeb() || b.Action == "account" && !expires.Valid {
			continue
		}
		button := c.decorate(obj{"text": b.Label, "callback_data": b.Action}, b.Action, b.Icon)
		if b.Action == "privacy" || b.Action == "agreement" || b.Action == "contact" {
			target := map[string]string{"privacy": c.Privacy, "agreement": c.Agreement, "contact": c.Support}[b.Action]
			if !goodURL(target) {
				continue
			}
			delete(button, "callback_data")
			button["url"] = target
		}
		if b.Pair && len(rows) > 0 && len(rows[len(rows)-1]) < 2 {
			rows[len(rows)-1] = append(rows[len(rows)-1], button)
		} else {
			rows = append(rows, []obj{button})
		}
	}
	if len(rows) == 0 {
		if c.Trial != nil && !used {
			rows = append(rows, []obj{c.key("Бесплатный пробный период", "trial")})
		}
		if expires.Valid {
			rows = append(rows, []obj{c.key("Моя подписка", "account")})
		}
		if !c.cabinet() && c.offersWeb() {
			rows = append(rows, []obj{c.key("Купить подписку", "buy")})
		}
		rows = append(rows, []obj{c.key("Поддержка", "support")})
	}
	if home && c.cabinet() && !expires.Valid && !hasPurchase && (c.Trial == nil || used) && c.offersWeb() {
		rows = append([][]obj{{c.purchaseButton()}}, rows...)
	}
	if home && partnerID(c.Business.Partner) == chat {
		rows = append(rows, []obj{c.key("Кабинет партнёра", "partner")})
	}
	return keyboard(msg, s.paymentButtons(ctx, tx, id, chat, c, rows)), nil
}

func (c Config) purchaseButton() obj {
	return c.url("Купить подписку", "buy", "https://"+c.Domain+"/#renew")
}

func (s Service) accountReply(ctx context.Context, pid, id string, chat int64, c Config) (reply, error) {
	r, e := s.remna(ctx, pid, c.Connection)
	if e != nil {
		return reply{}, e
	}
	msg := message(chat, "")
	msg.line(c, "info", c.Name)
	msg.line(c, "id", fmt.Sprintf("ID · %d", chat))
	var tariff string
	if s.DB.QueryRowContext(ctx, `SELECT coalesce((SELECT plan->>'Name' FROM franchise_orders WHERE service=$1 AND chat=$2 AND delivered IS NOT NULL AND coalesce(purchase->>'Kind','subscription')='subscription' ORDER BY delivered DESC LIMIT 1),'')`, id, chat).Scan(&tariff) == nil {
		if tariff != "" {
			msg.line(c, "plan", "Тариф · "+tariff)
		}
	}
	rows := [][]obj{}
	renewURL := ""
	activeKeys := 0
	// Fetch only this subscriber's two provisioned keys. Keep the display
	// order stable even when the second request finishes first.
	var keys [2]struct {
		id      int64
		current bool
		user    account
		err     error
	}
	slots := [2]string{"main", "wl"}
	var reads sync.WaitGroup
	for i, slot := range slots {
		k := &keys[i]
		e = s.DB.QueryRowContext(ctx, "SELECT remote_id,expires>now() FROM franchise_access WHERE service=$1 AND chat=$2 AND slot=$3", id, chat, slot).Scan(&k.id, &k.current)
		if errors.Is(e, sql.ErrNoRows) {
			continue
		}
		if e != nil {
			return reply{}, e
		}
		if k.id <= 0 {
			return reply{}, errRemote
		}
	}
	for i, slot := range slots {
		k := &keys[i]
		if k.id != 0 {
			reads.Go(func() { k.user, k.err = r.lookup(ctx, id, chat, slot, c) })
		}
	}
	reads.Wait()
	for i, slot := range slots {
		k := keys[i]
		if k.id == 0 {
			continue
		}
		v, current := k.user, k.current
		if k.err != nil || v.ID != k.id || link(v, c) == "" {
			return reply{}, errRemote
		}
		if slot == "main" {
			renewURL = link(v, c) + "#renew"
		}
		title := "Основная подписка"
		if slot == "wl" {
			title = c.extraName()
		}
		if !current {
			if c.cabinet() && usable(v) {
				rows = append(rows, []obj{c.key("Заменить · "+title, "reissue:"+slot)})
			}
			continue
		}
		activeKeys++
		state := map[string]string{"ACTIVE": "Активна", "DISABLED": "Отключена", "LIMITED": "Трафик исчерпан", "EXPIRED": "Срок истёк"}[v.Status]
		msg.Text += "\n"
		msg.line(c, "link", title)
		msg.Text += "\n" + link(v, c)
		msg.line(c, "status", "Статус · "+state)
		msg.line(c, "expiry", "До "+v.ExpireAt.In(time.FixedZone("MSK", 10800)).Format("02.01.2006 15:04")+" МСК")
		if v.HWIDDeviceLimit > 0 {
			msg.line(c, "devices", fmt.Sprintf("Устройств · до %d", v.HWIDDeviceLimit))
		}
		if v.TrafficLimitBytes > 0 && v.UserTraffic != nil {
			msg.line(c, "traffic", fmt.Sprintf("Осталось %.2f из %.2f ГБ", float64(max(0, v.TrafficLimitBytes-v.UserTraffic.UsedTrafficBytes))/float64(gib), float64(v.TrafficLimitBytes)/float64(gib)))
		} else if v.TrafficLimitBytes == 0 {
			msg.line(c, "traffic", "Трафик · безлимит")
		}
		rows = append(rows, []obj{c.url("Открыть · "+title, "open", link(v, c))})
		if c.cabinet() && usable(v) {
			rows = append(rows, []obj{c.key("Устройства", "devices:"+slot), c.key("Заменить ссылку", "reissue:"+slot)})
		}
	}
	if activeKeys == 0 {
		msg.line(c, "inactive", "Срок подписки истёк.")
	}
	if pic := c.Screens["account"]; pic.Image != "" {
		msg.Image = pic.Image
		msg.ImageVersion = pic.ImageVersion
	}
	if c.cabinet() && c.offersWeb() && renewURL != "" {
		rows = append(rows, []obj{c.url("Продлить подписку", "renew", renewURL)})
	}
	if !c.cabinet() && c.offersWeb() {
		rows = append(rows, []obj{c.key("Продлить подписку", "buy")})
		rows = s.paymentButtons(ctx, s.DB, id, chat, c, rows)
	}
	return keyboard(msg, append(rows, []obj{c.key("Назад", "home")})), nil
}
