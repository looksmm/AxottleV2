package franchise

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Telegram custom emoji IDs must remain strings through the editor, JSON
// and PostgreSQL. The text glyph is also used for the offline UI preview.
type icon struct{ Name, ID, Glyph, Style string }

var icons = map[string]icon{
	"privacy":   {"Конфиденциальность", "5134434944814155593", "🔐", ""},
	"agreement": {"Соглашение", "5134572839034160675", "📃", ""},
	"contact":   {"Написать в поддержку", "5134642413209390485", "💬", ""},
	"renew":     {"Продлить подписку", "5134483443584861960", "🛒", "success"},
	"trial":     {"Пробный период", "5134602083466479299", "🎁", "primary"},
	"account":   {"Моя подписка", "5134263008683362081", "🔑", "primary"},
	"buy":       {"Купить подписку", "5134483443584861960", "🛒", "success"},
	"servers":   {"Серверы", "5134175189487060488", "🌐", ""},
	"invite":    {"Приглашения", "5134245055720067085", "👥", ""},
	"about":     {"О сервисе", "5134178204554102435", "ℹ️", ""},
	"support":   {"Поддержка", "5134642413209390485", "💬", ""},
	"help":      {"Помощь", "5134642413209390485", "💬", ""},
	"home":      {"Назад", "5134598458514081480", "⬅️", ""},
	"open":      {"Подключить подписку", "5134484732075051047", "🔗", "primary"},
	"share":     {"Поделиться", "", "🎁", ""},
	"plan":      {"Выбор тарифа", "", "", ""},
}
var errIcon = errors.New("Укажите один эмодзи или числовой ID значка Telegram до 20 цифр.")
var customIconRE = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

func validIcon(v string) bool {
	if v == "" || v == "-" {
		return true
	}
	if customIconRE.MatchString(v) {
		_, e := strconv.ParseUint(v, 10, 64)
		return e == nil
	}
	if utf8.RuneCountInString(v) > 16 {
		return false
	}
	// A single emoji, optionally joined with a skin tone, regional indicator,
	// variation selector or ZWJ sequence.
	base, join, flag := false, false, false
	for _, r := range v {
		switch {
		case r == '\ufe0f' || r >= 0x1f3fb && r <= 0x1f3ff:
			if !base || join {
				return false
			}
		case r == '\u200d':
			if !base || join {
				return false
			}
			join = true
		case r >= 0x1f1e6 && r <= 0x1f1ff:
			if base && !flag && !join {
				return false
			}
			flag = !flag
			join = false
			base = true
		case (unicode.Is(unicode.So, r) || r >= 0x2190 && r <= 0x2bff) && r != '\ufffd':
			if base && !join {
				return false
			}
			base = true
			join = false
			flag = false
		default:
			return false
		}
	}
	return base && !join && !flag
}

func (c Config) decorate(b obj, action, override string) obj {
	kind := strings.SplitN(action, ":", 2)[0]
	def := icons[kind]
	if def.Style != "" {
		b["style"] = def.Style
	}
	v := override
	if v == "" {
		v = c.Icons[kind]
	}
	if v == "" {
		v = def.ID
		if v == "" {
			v = def.Glyph
		}
	}
	if v == "" || v == "-" {
		return b
	}
	if customIconRE.MatchString(v) {
		b["icon_custom_emoji_id"] = v
	} else if label, ok := b["text"].(string); ok && !strings.HasPrefix(label, v) {
		b["text"] = v + " " + label
	}
	return b
}
func (c Config) key(label, cmd string) obj {
	return c.decorate(obj{"text": label, "callback_data": cmd}, cmd, "")
}
func (c Config) url(label, action, target string) obj {
	return c.decorate(obj{"text": label, "url": target}, action, "")
}

// Use readable labels if a bot cannot use custom emoji in a private chat.
// Never replace a button's callback or URL when stripping decoration.
func simpleKeys(rows [][]obj) bool {
	changed := false
	for _, row := range rows {
		for _, b := range row {
			if id, ok := b["icon_custom_emoji_id"].(string); ok {
				changed = true
				for _, v := range icons {
					if v.ID == id && v.Glyph != "" {
						if label, ok := b["text"].(string); ok && !strings.HasPrefix(label, v.Glyph) {
							b["text"] = v.Glyph + " " + label
						}
						break
					}
				}
				delete(b, "icon_custom_emoji_id")
			}
			if _, ok := b["style"]; ok {
				changed = true
				delete(b, "style")
			}
		}
	}
	return changed
}
func ButtonIcons() map[string]icon { return icons }
