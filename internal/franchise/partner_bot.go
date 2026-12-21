package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Event holds the service row lock. Dialogs contain no bot token or session.
// A confirmation belongs to one service, publication, partner and draft.
type partnerDraft struct {
	Step, Action, Nonce, Code, Currency, Contact string
	Percent                                      int
	Amount                                       int64
}
type partnerMenu struct {
	ctx  context.Context
	tx   *sql.Tx
	id   string
	c    Config
	from person
}

func (m partnerMenu) page(text string, rows ...[]obj) reply {
	return keyboard(message(m.from.ID, text), rows)
}
func (m partnerMenu) back(title, action string) []obj { return []obj{m.c.key(title, action)} }
func (m partnerMenu) cancel() []obj                   { return m.back("Отмена", "partner") }
func (m partnerMenu) clear() error {
	_, err := m.tx.ExecContext(m.ctx, "DELETE FROM franchise_partner_dialogs WHERE service=$1", m.id)
	return err
}
func (m partnerMenu) save(d partnerDraft) error {
	_, err := m.tx.ExecContext(m.ctx, `INSERT INTO franchise_partner_dialogs(service,chat,epoch,draft,expires)
 SELECT id,$2,published,$3,now()+interval '10 minutes' FROM franchise_services WHERE id=$1
 ON CONFLICT(service) DO UPDATE SET chat=excluded.chat,epoch=excluded.epoch,draft=excluded.draft,expires=excluded.expires`, m.id, m.from.ID, Encode(d))
	return err
}
func (m partnerMenu) load() (partnerDraft, error) {
	var d partnerDraft
	var raw []byte
	err := m.tx.QueryRowContext(m.ctx, `SELECT d.draft FROM franchise_partner_dialogs d JOIN franchise_services s ON s.id=d.service
 WHERE d.service=$1 AND d.chat=$2 AND d.expires>now() AND d.epoch=s.published`, m.id, m.from.ID).Scan(&raw)
	if err == sql.ErrNoRows {
		return d, nil
	}
	if err != nil || json.Unmarshal(raw, &d) != nil {
		return d, ErrUnavailable
	}
	return d, nil
}

func partnerChat(ctx context.Context, tx *sql.Tx, id string, c Config, from person, action string, u update) (reply, bool, error) {
	m := partnerMenu{ctx, tx, id, c, from}
	if from.ID <= 0 || partnerID(c.Business.Partner) != from.ID {
		return m.page("Раздел доступен только владельцу франшизы.", m.back("Главное меню", "home")), true, nil
	}
	if (u.Callback != nil && action == "partner") || (u.Message != nil && (u.Message.Text == "/partner" || u.Message.Text == "/cancel" || u.Message.Text == "/start partner")) {
		if err := m.clear(); err != nil {
			return reply{}, true, err
		}
		r, e := partnerReport(ctx, tx, id, from.ID, c)
		return r, true, e
	}
	if u.Message != nil {
		if strings.HasPrefix(u.Message.Text, "/") {
			return reply{}, false, m.clear()
		}
		d, err := m.load()
		if err != nil {
			return reply{}, true, err
		}
		if d.Step == "" {
			return reply{}, false, nil
		}
		r, e := m.input(d, strings.TrimSpace(u.Message.Text))
		return r, true, e
	}
	if !strings.HasPrefix(action, "fp:") {
		return reply{}, false, m.clear()
	}
	r, e := m.callback(strings.TrimPrefix(action, "fp:"))
	return r, true, e
}

func (m partnerMenu) stale() reply {
	return m.page("Срок подтверждения истёк или данные изменились. Откройте раздел заново.", m.back("Кабинет партнёра", "partner"))
}
func (m partnerMenu) callback(action string) (reply, error) {
	name, arg, _ := strings.Cut(action, ":")
	if name == "ok" || name == "rate" || name == "contact" {
		d, err := m.load()
		if err != nil {
			return reply{}, err
		}
		token, value, _ := strings.Cut(arg, ":")
		if d.Nonce == "" || d.Nonce != token {
			if name == "ok" && len(token) == 32 && idRE.MatchString(token) {
				return m.priorWithdrawal(token)
			}
			return m.stale(), nil
		}
		if name == "rate" && d.Step == "percent" {
			return m.input(d, value)
		}
		if name == "contact" && d.Step == "confirm" && d.Action == "withdraw" {
			d.Step, d.Contact, d.Nonce = "contact", "", ""
			return m.askContact(d)
		}
		if name != "ok" || d.Step != "confirm" {
			return m.stale(), nil
		}
		if err = m.clear(); err != nil {
			return reply{}, err
		}
		q := accountRequest{Action: d.Action, Code: d.Code, Percent: d.Percent, Amount: d.Amount, Currency: d.Currency, Contact: d.Contact, Request: d.Nonce}
		err = changePartner(m.ctx, m.tx, m.id, m.from.ID, m.c.Business, q)
		if err == ErrUnavailable || err == ErrAccess {
			return reply{}, err
		}
		if d.Action == "withdraw" {
			back := m.back("Мои выплаты", "fp:funds")
			if err != nil {
				return m.page("Сумма изменилась или заявка уже существует. Проверьте доступный остаток.", back), nil
			}
			return m.page("Заявка на "+partnerMoney(d.Amount, d.Currency)+" отправлена владельцу платформы.\nКонтакт · "+d.Contact+"\nСумма в резерве до подтверждения перевода.", back), nil
		}
		back := m.back("Мои промокоды", "fp:codes")
		if err == ErrConflict {
			return m.stale(), nil
		}
		if err != nil {
			return m.page(err.Error(), back), nil
		}
		result := map[string]string{"promoAdd": "создан", "promoEdit": "изменён", "promoPause": "приостановлен", "promoResume": "включён", "promoRemove": "удалён"}
		return m.page("Промокод "+d.Code+" "+result[d.Action]+".", back, m.back("Кабинет партнёра", "partner")), nil
	}
	if err := m.clear(); err != nil {
		return reply{}, err
	}
	switch name {
	case "codes":
		page, _ := strconv.Atoi(arg)
		return m.codes(max(0, min(page, 19)))
	case "new":
		if m.c.Business.promoLimit() == 0 {
			return m.codes(0)
		}
		d := partnerDraft{Action: "promoAdd", Step: "code"}
		return m.page("Создать промокод\n\nПришлите код одним сообщением. От 1 до 32 латинских букв, цифр, дефисов или подчёркиваний. Например, SUMMER10.\n\nСкидка оплачивается из вашей доли.", m.cancel()), m.save(d)
	case "code", "edit", "pause", "resume", "remove":
		return m.codeAction(name, arg)
	case "funds":
		return m.funds()
	case "withdraw":
		if arg == "RUB" || arg == "XTR" {
			return m.withdraw(arg)
		}
	}
	return m.stale(), nil
}

// A published rate override can keep an old code valid on a subset of
// plans, even when it could no longer be created at the new base rate.
func (m partnerMenu) eligible(percent int, uses, spent int64) int {
	available := 0
	for _, plan := range m.c.Plans {
		if discount, _ := m.c.Business.promoDiscount(plan, percent, uses, spent); discount > 0 {
			available++
		}
	}
	return available
}

func (m partnerMenu) preview(percent int) (string, error) {
	b := m.c.Business
	var uses, spent int64
	if b.PromoUses > 0 || b.Budget > 0 {
		var err error
		uses, spent, err = discountUsage(m.ctx, m.tx, m.id)
		if err != nil {
			return "", err
		}
	}
	if len(m.c.Plans) == 0 {
		return "Нет платных тарифов. Код можно подготовить заранее.", nil
	}
	var out strings.Builder
	n := m.eligible(percent, uses, spent)
	if n == 0 {
		out.WriteString("Сейчас код не подходит ни к одному тарифу.")
	} else {
		fmt.Fprintf(&out, "Доступно тарифов · %d из %d. Скидка вычитается из вашей доли.", n, len(m.c.Plans))
	}
	// A Telegram text is limited to 4096 characters. Keep the full
	// calculation for the first example, compact the other 24 plans.
	detailed := false
	for _, p := range m.c.Plans {
		discount, reason := b.promoDiscount(p, percent, uses, spent)
		if discount == 0 {
			fmt.Fprintf(&out, "\n%s · %s", p.Name, reason)
			continue
		}
		share := partnerShare(p.Kopecks, b.rate(p))
		price, platform, partner := rub(p.Kopecks-discount), rub(p.Kopecks-share), rub(share-discount)
		if !detailed {
			fmt.Fprintf(&out, "\n\n%s · %s\nКлиент заплатит %s\nПлатформе %s\nВам %s\n", p.Name, rub(p.Kopecks), price, platform, partner)
			if n > 1 {
				out.WriteString("\nКлиент / платформа / вам")
			}
			detailed = true
		} else {
			fmt.Fprintf(&out, "\n%s · %s / %s / %s", p.Name, price, platform, partner)
		}
	}
	if n > 0 {
		out.WriteString("\n\nПример для одной покупки в рублях без личной скидки. Остатки лимитов проверяются при выставлении счёта.")
	}
	return out.String(), nil
}

func (m partnerMenu) codes(page int) (reply, error) {
	b := m.c.Business
	count, spent, err := discountUsage(m.ctx, m.tx, m.id)
	if err != nil {
		return reply{}, err
	}
	text := fmt.Sprintf("Промокоды · %s\n\nНовые коды до %d%% · базовая доля %.2f%%\nАктивации за месяц · %d", m.c.Name, b.promoLimit(), float64(b.Rate)/100, count)
	if b.PromoUses > 0 {
		text += fmt.Sprintf(" из %d", b.PromoUses)
	} else {
		text += " · без лимита"
	}
	if b.Budget > 0 {
		text += "\nОстаток общего бюджета · " + rub(max(0, b.Budget-spent)) + " из " + rub(b.Budget)
	}
	if b.Floor > 0 {
		text += "\nМинимальная цена · " + rub(b.Floor)
	}
	text += "\n\nСкидка целиком вычитается из вашей доли. Нажмите на код, чтобы увидеть расчёт по тарифам."
	if b.Budget > 0 || b.PromoUses > 0 {
		text += " Месячные лимиты общие для всех кодов и обновляются по Москве."
	}
	var rows [][]obj
	if b.promoLimit() > 0 {
		rows = append(rows, m.back("Создать промокод", "fp:new"))
		if (b.PromoUses > 0 && count >= int64(b.PromoUses)) || (b.Budget > 0 && spent >= b.Budget) {
			text += "\n\nЛимит на этот месяц исчерпан. Новые коды можно подготовить заранее."
		}
	} else {
		var missing []string
		if b.MaxDiscount <= 0 {
			missing = append(missing, "потолок скидки")
		}
		if b.Rate < 100 {
			missing = append(missing, "долю не меньше 1%")
		}
		text += "\n\nСоздание недоступно. Попросите владельца платформы задать и опубликовать " + strings.Join(missing, ", ") + "."
	}
	result, err := m.tx.QueryContext(m.ctx, `SELECT code,percent,enabled FROM franchise_promos WHERE service=$1 AND beneficiary=$2 ORDER BY created_at DESC,code LIMIT 6 OFFSET $3`, m.id, m.from.ID, page*5)
	if err != nil {
		return reply{}, err
	}
	defer result.Close()
	n := 0
	for result.Next() {
		var p partnerPromo
		if err = result.Scan(&p.Code, &p.Percent, &p.Enabled); err != nil {
			return reply{}, err
		}
		n++
		if n > 5 {
			continue
		}
		label := fmt.Sprintf("%s · %d%%", p.Code, p.Percent)
		if !p.Enabled {
			label += " · пауза"
		} else if n := m.eligible(p.Percent, count, spent); n == 0 || strings.EqualFold(b.Promo, p.Code) {
			label += " · недоступен"
		} else if n < len(m.c.Plans) {
			label += fmt.Sprintf(" · %d из %d", n, len(m.c.Plans))
		}
		rows = append(rows, m.back(label, "fp:code:"+p.Code))
	}
	if err = result.Err(); err != nil {
		return reply{}, err
	}
	if n == 0 && page == 0 {
		text += "\n\nУ вас пока нет промокодов."
	}
	var nav []obj
	if page > 0 {
		nav = append(nav, m.c.key("Назад", fmt.Sprintf("fp:codes:%d", page-1)))
	}
	if n > 5 {
		nav = append(nav, m.c.key("Дальше", fmt.Sprintf("fp:codes:%d", page+1)))
	}
	if len(nav) > 0 {
		rows = append(rows, nav)
	}
	rows = append(rows, m.back("Кабинет партнёра", "partner"))
	return m.page(text, rows...), nil
}

func (m partnerMenu) codeAction(action, code string) (reply, error) {
	var p partnerPromo
	err := m.tx.QueryRowContext(m.ctx, "SELECT code,percent,enabled FROM franchise_promos WHERE service=$1 AND beneficiary=$2 AND code=$3", m.id, m.from.ID, code).Scan(&p.Code, &p.Percent, &p.Enabled)
	if err == sql.ErrNoRows {
		return m.stale(), nil
	}
	if err != nil {
		return reply{}, err
	}
	d := partnerDraft{Code: p.Code, Percent: p.Percent}
	b := m.c.Business
	occupied := strings.EqualFold(b.Promo, p.Code)
	if action == "edit" && !occupied && b.promoLimit() > 0 {
		d.Action = "promoEdit"
		return m.chooseRate(d)
	}
	label, cmd := "Приостановить", "pause"
	if !p.Enabled {
		label, cmd = "Возобновить", "resume"
	}
	canResume := !occupied && p.Percent <= b.promoLimit()
	if action == "code" || action == "edit" || action == "resume" && !canResume {
		text := fmt.Sprintf("%s · скидка %d%%\n", code, p.Percent)
		var rows [][]obj
		if !p.Enabled {
			text += "На паузе. "
		}
		if occupied {
			text += "Этот код занят промокодом платформы. Для своей скидки создайте другой код."
		} else {
			if !p.Enabled && !canResume {
				text += "Возобновить код с этой скидкой нельзя. "
			}
			text += fmt.Sprintf("Создание и изменение · до %d%%. Изменения действуют на новые счета.", b.promoLimit())
			calc, err := m.preview(p.Percent)
			if err != nil {
				return reply{}, err
			}
			text += "\n\n" + calc
			if b.promoLimit() > 0 {
				rows = append(rows, m.back("Изменить скидку", "fp:edit:"+code))
			}
		}
		if p.Enabled || canResume {
			rows = append(rows, m.back(label, "fp:"+cmd+":"+code))
		}
		rows = append(rows, m.back("Удалить", "fp:remove:"+code), m.back("Все промокоды", "fp:codes"))
		return m.page(text, rows...), nil
	}
	if action != cmd && action != "remove" {
		return m.stale(), nil
	}
	if action == "remove" {
		label = "Удалить"
	}
	d.Action = map[string]string{"pause": "promoPause", "resume": "promoResume", "remove": "promoRemove"}[action]
	text := fmt.Sprintf("%s промокод %s со скидкой %d%%?\nУже выставленные счета не изменятся.", label, code, p.Percent)
	if action == "pause" && !canResume {
		text += "\nПо текущим условиям возобновить код с этой скидкой не получится."
	}
	return m.confirm(d, text, label)
}

func (m partnerMenu) chooseRate(d partnerDraft) (reply, error) {
	limit := m.c.Business.promoLimit()
	d.Step, d.Nonce = "percent", uid()
	text := fmt.Sprintf("%s · выберите скидку\n\nВведите целое число от 1 до %d или нажмите кнопку. Скидка целиком уменьшит ваше начисление.", d.Code, limit)
	var options []obj
	for _, n := range []int{5, 10, 15, limit} {
		if n > limit {
			continue
		}
		options = append(options, m.c.key(fmt.Sprintf("%d%%", n), fmt.Sprintf("fp:rate:%s:%d", d.Nonce, n)))
		if n == limit {
			break
		}
	}
	return m.page(text, options, m.cancel()), m.save(d)
}
func (m partnerMenu) confirm(d partnerDraft, text, caption string) (reply, error) {
	d.Step, d.Nonce = "confirm", uid()
	rows := [][]obj{m.back(caption, "fp:ok:"+d.Nonce)}
	if d.Action == "withdraw" {
		rows = append(rows, m.back("Изменить контакт", "fp:contact:"+d.Nonce))
	}
	return m.page(text+"\n\nПодтверждение действует 10 минут.", append(rows, m.cancel())...), m.save(d)
}
func (m partnerMenu) input(d partnerDraft, text string) (reply, error) {
	b := m.c.Business
	switch d.Step {
	case "code":
		if len(text) > 32 || !idRE.MatchString(text) {
			return m.page("Используйте до 32 латинских букв, цифр, дефисов или подчёркиваний. Пришлите другой код.", m.cancel()), nil
		}
		d.Code = strings.ToUpper(text)
		var exists bool
		if err := m.tx.QueryRowContext(m.ctx, "SELECT EXISTS(SELECT FROM franchise_promos WHERE service=$1 AND beneficiary=$2 AND code=$3)", m.id, m.from.ID, d.Code).Scan(&exists); err != nil {
			return reply{}, err
		}
		if exists || strings.EqualFold(b.Promo, d.Code) {
			return m.page("Этот код занят. Пришлите другой.", m.cancel()), nil
		}
		return m.chooseRate(d)
	case "percent":
		n, err := strconv.Atoi(strings.TrimSuffix(text, "%"))
		if err != nil || n < 1 || n > b.promoLimit() {
			return m.page(fmt.Sprintf("Недопустимая скидка. Введите целое число от 1 до %d.", b.promoLimit()), m.cancel()), nil
		}
		d.Percent = n
		calc, err := m.preview(n)
		if err != nil {
			return reply{}, err
		}
		body := fmt.Sprintf("%s · скидка %d%%\n\n%s", d.Code, n, calc)
		return m.confirm(d, body, "Сохранить промокод")
	case "contact":
		if !telegramContact.MatchString(text) {
			return m.page("Введите контакт Telegram в формате @username.", m.cancel()), nil
		}
		d.Contact = text
		return m.confirmWithdrawal(d)
	}
	return m.page("Чтобы завершить действие, используйте кнопку подтверждения в предыдущем сообщении.", m.cancel()), nil
}

func partnerMoney(amount int64, currency string) string {
	if currency == "RUB" {
		if amount < 0 {
			return "-" + rub(-amount)
		}
		return rub(amount)
	}
	return fmt.Sprintf("%d ★", amount)
}

func payoutStatus(state string) string {
	switch state {
	case "reserved":
		return "на рассмотрении"
	case "paid":
		return "оплачено"
	case "cancelled":
		return "отменено"
	}
	return "статус неизвестен"
}

// A replay with a new Telegram update ID must neither reserve again nor
// consume the partner's current draft. Report only their original request.
func (m partnerMenu) priorWithdrawal(token string) (reply, error) {
	var currency, state, contact string
	var amount int64
	err := m.tx.QueryRowContext(m.ctx, `SELECT currency,amount,state,contact FROM franchise_payouts
	WHERE service=$1 AND beneficiary=$2 AND reference=$3 AND actor=$4`, m.id, m.from.ID, "tg-"+token, "telegram:"+m.c.Business.Partner).Scan(&currency, &amount, &state, &contact)
	if err == sql.ErrNoRows {
		return m.stale(), nil
	}
	if err != nil {
		return reply{}, ErrUnavailable
	}
	return m.page("Заявка уже отправлена. Повторная заявка не создана.\n\n"+partnerMoney(amount, currency)+" · "+payoutStatus(state)+"\nTelegram · "+contact, m.back("Мои выплаты", "fp:funds")), nil
}

func (m partnerMenu) funds() (reply, error) {
	list, err := balances(m.ctx, m.tx, m.id, m.from.ID)
	if err != nil {
		return reply{}, err
	}
	payouts, err := recentPayouts(m.ctx, m.tx, m.id, m.from.ID, 5)
	if err != nil {
		return reply{}, err
	}
	text := fmt.Sprintf("Выплаты · %s\n\nОжидание для новых продаж · %d дн. с оплаты. После выдачи подписки и окончания ожидания можно запросить весь доступный остаток отдельно в каждой валюте.", m.c.Name, m.c.Business.Hold)
	var rows [][]obj
	if len(list) == 0 {
		text += "\n\nНачислений пока нет."
	}
	for _, v := range list {
		money := func(x int64) string { return partnerMoney(x, v.Currency) }
		if v.Available < 0 {
			text += "\n\nДолг · " + money(-v.Available)
		} else {
			text += "\n\nДоступно · " + money(v.Available)
		}
		text += fmt.Sprintf("\nОжидает · %s\nВ резерве · %s\nВыплачено · %s", money(v.Waiting), money(v.Reserved), money(v.Paid))
		if v.Next != nil {
			text += "\nБлижайшее начисление · " + v.Next.In(time.FixedZone("MSK", 10800)).Format("02.01.2006 15:04") + " МСК"
		} else if v.Waiting > 0 {
			text += "\nИдёт проверка возврата. Дата начисления ещё не определена."
		}
		if v.Available > 0 && v.Reserved == 0 {
			rows = append(rows, m.back("Запросить "+money(v.Available), "fp:withdraw:"+v.Currency))
		} else if v.Available > 0 && v.Reserved > 0 {
			text += "\nНовая заявка в этой валюте будет доступна после решения по текущей."
		}
	}
	if len(payouts) > 0 {
		text += "\n\nПоследние заявки · МСК"
	}
	for _, p := range payouts {
		text += "\n" + p.Created.In(time.FixedZone("MSK", 10800)).Format("02.01.06") + " · " + partnerMoney(p.Amount, p.Currency) + " · " + payoutStatus(p.State)
		if p.State == "reserved" && p.Contact != "" {
			text += "\nTelegram · " + p.Contact
		}
	}
	rows = append(rows, []obj{m.c.key("Обновить", "fp:funds"), m.c.key("Кабинет партнёра", "partner")})
	return m.page(text, rows...), nil
}
func (m partnerMenu) withdraw(currency string) (reply, error) {
	list, err := balances(m.ctx, m.tx, m.id, m.from.ID)
	if err != nil {
		return reply{}, err
	}
	for _, v := range list {
		if v.Currency != currency || v.Available <= 0 || v.Reserved > 0 {
			continue
		}
		d := partnerDraft{Step: "contact", Action: "withdraw", Amount: v.Available, Currency: currency, Contact: "@" + m.from.Username}
		if telegramContact.MatchString(d.Contact) {
			return m.confirmWithdrawal(d)
		}
		return m.askContact(d)
	}
	return m.page("Доступный остаток изменился или по этой валюте уже есть заявка.", m.back("Мои выплаты", "fp:funds")), nil
}
func (m partnerMenu) askContact(d partnerDraft) (reply, error) {
	return m.page("Заявка на "+partnerMoney(d.Amount, d.Currency)+"\n\nДля связи по выплате пришлите свой контакт Telegram в формате @username.", m.cancel()), m.save(d)
}

func (m partnerMenu) confirmWithdrawal(d partnerDraft) (reply, error) {
	return m.confirm(d, fmt.Sprintf("Заявка на выплату · %s\n\nСумма · %s\nTelegram · %s\nВаш ID · %d\n\nСумма будет зарезервирована. Владелец платформы свяжется с вами в Telegram и выполнит перевод вручную.", m.c.Name, partnerMoney(d.Amount, d.Currency), d.Contact, m.from.ID), "Отправить заявку")
}
