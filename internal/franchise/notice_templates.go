package franchise

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type NoticeTemplate struct {
	Text   string
	Action string `json:",omitempty"`
	Paused bool   `json:",omitempty"`
}

type templateDefinition struct {
	Text      string
	Variables []string
	Actions   []string // First entry is the default.
	Limit     int
}

// Shared by the editor and workers. Data values are plain text and are
// substituted once, even if an account name itself contains a placeholder.
var noticeCatalog = map[string]templateDefinition{
	"trial":    {"Вам доступен бесплатный пробный период. Активируйте его, чтобы получить ссылку на подписку.", []string{"имя"}, []string{"trial", "home", "none"}, 1400},
	"expiry":   {"Подписка скоро закончится · {тариф}\nОсталось {осталось}\nДействует до {дата}.\nПродлите подписку заранее, чтобы VPN не отключился.", []string{"тариф", "дата", "осталось", "имя"}, []string{"account", "renew", "home", "none"}, 1400},
	"device":   {"К вашей подписке подключено новое устройство.\n\n{устройство}\n\nЕсли это не вы, проверьте список устройств.", []string{"устройство", "тариф", "имя"}, []string{"devices", "account", "home", "none"}, 1400},
	"paid":     {"Оплата подтверждена · {сумма}", []string{"сумма", "тариф", "дата", "имя"}, []string{"none", "support", "invite"}, 600},
	"addon":    {"Оплата подтверждена · {сумма}\nДобавлено · {дополнение}", []string{"сумма", "дополнение", "имя"}, []string{"none", "support", "invite"}, 600},
	"declined": {"Платёж не прошёл. Вернитесь в главное меню, чтобы выбрать другой способ оплаты.", []string{"имя"}, []string{"home", "support", "none"}, 1400},
	"credit":   {"Друг оплатил покупку. Вам начислено {бонус}.\nРеферальный баланс · {баланс}", []string{"бонус", "баланс", "имя"}, []string{"invite", "home", "none"}, 1400},
	"days":     {"Друг совершил первую покупку. Ваша подписка продлена на {дни}.\nДействует до {дата}.", []string{"дни", "дата", "имя"}, []string{"invite", "account", "home", "none"}, 1400},
}

func NoticeTemplates() map[string]templateDefinition { return noticeCatalog }

var variableRE = regexp.MustCompile(`\{([^{}]*)\}`)

func (v *NotificationSettings) validate() error {
	if v == nil {
		return nil
	}
	if !slices.Contains([]string{"", "all", "trial", "paid"}, v.ExpiryScope) {
		return errors.New("Выберите получателей напоминания.")
	}
	for _, hours := range []*int{v.TrialRepeatHours, v.ExpiryRepeatHours} {
		if hours != nil && !slices.Contains([]int{0, 24, 48, 72}, *hours) {
			return errors.New("Выберите период повтора напоминания.")
		}
	}
	for kind, t := range v.Templates {
		d, ok := noticeCatalog[kind]
		if !ok || (t.Action != "" && !slices.Contains(d.Actions, t.Action)) {
			return errors.New("Проверьте событие и действие кнопки авторассылки.")
		}
		if strings.TrimSpace(t.Text) == "" || utf8.RuneCountInString(t.Text) > d.Limit || strings.ContainsRune(t.Text, 0) {
			return fmt.Errorf("Укажите текст авторассылки длиной до %d символов.", d.Limit)
		}
		if strings.ContainsAny(variableRE.ReplaceAllString(t.Text, ""), "{}") {
			return errors.New("Проверьте фигурные скобки в шаблоне сообщения.")
		}
		for _, m := range variableRE.FindAllStringSubmatch(t.Text, -1) {
			if !slices.Contains(d.Variables, m[1]) {
				return errors.New("В шаблоне есть недоступная для этого события подстановка.")
			}
		}
	}
	return nil
}

func (c Config) noticeTemplate(kind string) NoticeTemplate {
	var t NoticeTemplate
	if c.Notifications != nil {
		t = c.Notifications.Templates[kind]
	}
	d, ok := noticeCatalog[kind]
	if !ok {
		return NoticeTemplate{Paused: true}
	}
	if t.Text == "" {
		t.Text = d.Text
	}
	if t.Action == "" {
		t.Action = d.Actions[0]
	}
	return t
}

func noticeName(v string) string {
	s := strings.Join(strings.FieldsFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.In(r, unicode.Cf) }), " ")
	chars := []rune(s)
	return string(chars[:min(64, len(chars))])
}

func (t NoticeTemplate) render(name string, values map[string]string) string {
	if name == "" {
		name = "друг"
	}
	return variableRE.ReplaceAllStringFunc(t.Text, func(key string) string {
		if key == "{имя}" {
			return name
		}
		return values[key[1:len(key)-1]]
	})
}

func (c Config) noticeButtons(t NoticeTemplate, slot string) [][]obj {
	cmd := t.Action
	if cmd == "devices" && !c.cabinet() {
		cmd = "account"
	}
	label := map[string]string{"trial": "Активировать пробный период", "account": "Моя подписка", "renew": "Продлить подписку", "devices": "Меню устройств", "invite": "Приглашения", "support": "Поддержка", "home": "Главное меню"}[cmd]
	if label == "" {
		return nil
	}
	if cmd == "devices" {
		cmd += ":" + slot
	}
	return [][]obj{{c.key(label, cmd)}}
}

func paymentConfirmation(m *reply, o order) {
	kind := "paid"
	values := map[string]string{"сумма": partnerMoney(int64(o.Amount), o.Currency), "тариф": o.Plan.Name}
	if o.Expires.Valid {
		values["дата"] = mskDate(o.Expires.Time)
	} else {
		values["дата"] = "см. срок подписки выше"
	}
	if p := o.Purchase; p != nil {
		switch p.Kind {
		case seats:
			kind = "addon"
			values["дополнение"] = fmt.Sprintf("мест для устройств · %d", p.Seats)
		case traffic:
			kind = "addon"
			values["дополнение"] = fmt.Sprintf("%d ГБ трафика", p.GB)
		}
	}
	t := o.Live.noticeTemplate(kind)
	if t.Paused {
		return
	}
	text := t.render(o.FirstName, values)
	// A custom confirmation must never crowd out the access links.
	if utf8.RuneCountInString(m.Text)+utf8.RuneCountInString(text)+2 > 4096 {
		text = "Оплата подтверждена · " + values["сумма"]
	}
	if utf8.RuneCountInString(m.Text)+utf8.RuneCountInString(text)+2 <= 4096 {
		m.Text += "\n\n" + text
	}
	m.Rows = append(m.Rows, o.Live.noticeButtons(t, "")...)
}
