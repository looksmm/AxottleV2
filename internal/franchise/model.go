// Package franchise manages independent subscriber bots backed by Remnawave.
package franchise

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
)

//go:embed schema.sql
var schema string

//go:embed defaults.json
var catalogJSON []byte

// The administrator UI and provisioning integrations share one catalog.
func Defaults() json.RawMessage { return json.RawMessage(catalogJSON) }

type Service struct {
	// Hints only. The durable tables remain authoritative across restarts.
	Replies chan string
	Billing chan struct{}
	DB      *sql.DB
	Vault   *secretstore.Service
	Resolve func(context.Context, string, string) (string, string, string, error)
}

func (s Service) Init(ctx context.Context) error {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(8441214141)"); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, schema); e != nil {
		return e
	}
	return tx.Commit()
}

type Plan struct {
	Product                  string `json:",omitempty"`
	Description              string `json:",omitempty"`
	Name                     string
	Kopecks                  int64 `json:",omitempty"`
	PartnerRate              *int  `json:",omitempty"`
	Days, Devices, GB, Stars int
	Squads                   []string
	Extra                    []string
	ExtraGB                  int
}
type Screen struct {
	ArtScene                  string `json:",omitempty"`
	Text, Image, ImageVersion string
	Buttons                   []Button
}
type Button struct {
	Label, Action, Icon string
	Pair                bool
}
type Config struct {
	Notifications                                           *NotificationSettings `json:",omitempty"`
	BotAvatar                                               string                `json:",omitempty"`
	Favicon                                                 string                `json:",omitempty"`
	PartnerDomain                                           bool                  `json:",omitempty"`
	Privacy, Agreement                                      string                `json:",omitempty"`
	Cabinet                                                 *Cabinet              `json:",omitempty"`
	Name, Node, Connection, Domain, External, Support, Logo string
	Business                                                Business
	Trial                                                   *Plan
	Plans                                                   []Plan
	Screens                                                 map[string]Screen
	Icons                                                   map[string]string
}
type Record struct {
	DeviceHook                         bool
	LiveNode                           string
	ID, Project, Username              string
	Revision, Published                int64
	Draft                              Config
	Running, HasToken, Bound, Deleting bool
	Last                               *time.Time
	Fault                              string
}
type Change struct {
	SkipBound          bool `json:"-"` // The delivery worker may race a manual bind.
	ID, Project, Token string
	Revision, Restore  int64
	Draft              Config
}
type Option struct {
	ID   string `json:"uuid"`
	Name string `json:"name"`
	Page string `json:"subpageConfigUuid,omitempty"`
}
type Catalog struct{ Internal, External []Option }

var (
	idRE           = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
	tokenRE        = regexp.MustCompile(`^[0-9]{5,16}:[A-Za-z0-9_-]{30,80}$`)
	domainRE       = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	uuidRE         = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
	ErrConflict    = errors.New("Данные изменились. Обновите список франшиз.")
	ErrUnavailable = errors.New("Хранилище франшиз недоступно.")
	ErrAccess      = errors.New("Нет доступа к этой франшизе.")
)

func uid() string          { var b [16]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func hash(k string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(k))) }
func Encode(v any) []byte  { b, _ := json.Marshal(v); return b }
func goodURL(v string) bool {
	u, e := url.Parse(v)
	return e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && len(v) <= 800
}
func reserved(n string) bool {
	n = strings.ToLower(strings.TrimSpace(n))
	return n == "system" || n == "axottle-health" || strings.HasPrefix(n, "axottle-cu-") || strings.HasPrefix(n, "hn-route-") || strings.HasPrefix(n, "hn-fleet-")
}
func (c Config) offersWeb() bool {
	for _, p := range c.Plans {
		if p.Kopecks > 0 && c.Domain != "" {
			return true
		}
	}
	return false
}
func (c Config) validate(publish bool) error {
	if err := c.Notifications.validate(); err != nil {
		return err
	}
	if !c.notifications().valid() {
		return errors.New("Проверьте сроки напоминаний и условия приглашений.")
	}
	if err := c.validCabinet(publish); err != nil {
		return err
	}
	if err := c.Business.valid(); err != nil {
		return err
	}
	if strings.TrimSpace(c.Name) == "" || utf8.RuneCountInString(c.Name) > 48 {
		return errors.New("Введите название до 48 символов.")
	}
	if c.Domain != "" && (!domainRE.MatchString(c.Domain) || len(c.Domain) > 253) {
		return errors.New("Укажите домен без протокола и пути.")
	}
	if c.Privacy != "" && !goodURL(c.Privacy) || c.Agreement != "" && !goodURL(c.Agreement) {
		return errors.New("Укажите ссылки HTTPS для документов.")
	}
	if c.Logo != "" && !goodURL(c.Logo) || c.Support != "" && !goodURL(c.Support) {
		return errors.New("Для логотипа и поддержки нужен адрес HTTPS.")
	}
	if c.BotAvatar != "" && (!goodURL(c.BotAvatar) || managedJPEG(c.BotAvatar) == "") || c.Favicon != "" && (!goodURL(c.Favicon) || iconKey(c.Favicon) == "") {
		return errors.New("Используйте аватар и значок из редактора оформления.")
	}
	if publish && (c.Connection == "" || c.Node == "" || c.External == "" || c.Support == "") {
		return errors.New("Для запуска выберите ноду, подключение, внешний сквад и укажите поддержку.")
	}
	if len(c.Plans) > 25 || publish && len(c.Plans) == 0 && c.Trial == nil {
		return errors.New("Укажите доступный тариф или пробный период.")
	}
	plans := append([]Plan{}, c.Plans...)
	if c.Trial != nil {
		plans = append(plans, *c.Trial)
	}
	for i, p := range plans {
		if utf8.RuneCountInString(p.Description) > 600 {
			return errors.New("Сократите описание тарифа до 600 символов.")
		}
		if p.PartnerRate != nil && (i == len(c.Plans) || *p.PartnerRate < 0 || *p.PartnerRate > 10000 || c.Business.Partner == "") {
			return errors.New("Укажите партнёра и его долю по тарифу от 0 до 100%.")
		}
		if p.Kopecks < 0 || p.Kopecks > 100000000 || p.Kopecks > 0 && (i == len(c.Plans) || p.Kopecks < c.Business.Floor || publish && c.Domain == "") {
			return errors.New("Проверьте цену на сайте, минимальную сумму и домен. Пробный тариф бесплатный.")
		}
		if len(p.Squads) > 48 || len(p.Extra) > 48 || utf8.RuneCountInString(p.Name) > 32 || p.Days < 1 || p.Days > 3660 || p.GB < 0 || p.GB > 100000 || p.ExtraGB < 0 || p.ExtraGB > 100000 || p.Devices < 1 || p.Devices > 100 || p.Stars < 0 || p.Stars > 10000 {
			return errors.New("Проверьте срок, цену, трафик и число устройств в тарифах.")
		}
		if publish && (len(p.Squads) == 0 || strings.TrimSpace(p.Name) == "" || i < len(c.Plans) && (c.Domain == "" || p.Kopecks == 0)) {
			return errors.New("Каждому тарифу нужны название и сквад, платному также нужна цена в рублях и домен франшизы.")
		}
		seen := map[string]bool{}
		for _, v := range append(append([]string{}, p.Squads...), p.Extra...) {
			if !uuidRE.MatchString(v) || seen[v] {
				return errors.New("Один сквад нельзя одновременно выдать в двух ключах.")
			}
			seen[v] = true
		}
	}
	for k, value := range c.Icons {
		if _, ok := icons[k]; !ok || !validIcon(value) {
			return errIcon
		}
	}
	if len(c.Screens) > 30 {
		return errors.New("Слишком много экранов.")
	}
	for k, v := range c.Screens {
		if v.ArtScene != "" && (len(v.ArtScene) > 32 || !idRE.MatchString(v.ArtScene)) || v.ImageVersion != "" && !idRE.MatchString(v.ImageVersion) || !idRE.MatchString(k) || len(v.Buttons) > 18 || utf8.RuneCountInString(v.Text) > 640 || v.Image != "" && !goodURL(v.Image) {
			return errors.New("Проверьте текст, кнопки и HTTPS-баннер экрана.")
		}
		for _, b := range v.Buttons {
			if !validIcon(b.Icon) {
				return errIcon
			}
			if strings.TrimSpace(b.Label) == "" || utf8.RuneCountInString(b.Label) > 44 {
				return errors.New("Введите подпись кнопки до 44 символов.")
			}
			switch b.Action {
			case "privacy", "agreement":
				if publish && (b.Action == "privacy" && c.Privacy == "" || b.Action == "agreement" && c.Agreement == "") {
					return errors.New("Заполните ссылки документов в разделе Telegram.")
				}
			case "home", "trial", "buy", "account", "support", "invite", "contact", "renew":
			default:
				if _, ok := c.Screens[b.Action]; !ok {
					return errors.New("Кнопка ведёт на отсутствующий экран.")
				}
			}
		}
	}
	return nil
}
func (c Config) checkAccess(items Catalog) error {
	ok := false
	for _, e := range items.External {
		if e.ID == c.External {
			ok = true
		}
	}
	if !ok {
		return errors.New("Выберите доступный внешний сквад сервиса.")
	}
	valid := map[string]bool{}
	for _, i := range items.Internal {
		if !reserved(i.Name) {
			valid[i.ID] = true
		}
	}
	plans := append([]Plan{}, c.Plans...)
	if c.Trial != nil {
		plans = append(plans, *c.Trial)
	}
	if c.Cabinet != nil {
		plans = append(plans, Plan{Extra: c.Cabinet.TrafficSquads})
	}
	for _, p := range plans {
		for _, g := range [][]string{p.Squads, p.Extra} {
			for _, id := range g {
				if !valid[id] {
					return errors.New("Сквад недоступен или зарезервирован для служебных задач.")
				}
			}
		}
	}
	return nil
}
