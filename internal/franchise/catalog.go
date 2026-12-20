package franchise

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

type TrafficPack struct {
	GB      int
	Kopecks int64
}
type Cabinet struct {
	Enabled        bool
	ExtraName      string
	SeatPrice      int64
	MaxDevices     int
	Packs          []TrafficPack
	TrafficSquads  []string `json:",omitempty"`
	DiscountExtras bool
	// Missing entries use all enabled providers. An explicit empty list disables a category.
	Methods map[string][]string
}

const (
	renew   = "subscription"
	seats   = "devices"
	traffic = "traffic"
)

func (c Config) cabinet() bool { return c.Cabinet != nil && c.Cabinet.Enabled }
func (c Config) extraName() string {
	if c.Cabinet != nil && strings.TrimSpace(c.Cabinet.ExtraName) != "" {
		return strings.TrimSpace(c.Cabinet.ExtraName)
	}
	return "Белые списки"
}
func trialOrZero(v *Plan) Plan {
	if v != nil {
		return *v
	}
	return Plan{}
}
func (c Config) validCabinet(publish bool) error {
	v := c.Cabinet
	seen := map[string]bool{}
	for _, p := range c.Plans {
		if p.Product != "" {
			if !idRE.MatchString(p.Product) || seen[p.Product] {
				return errors.New("Проверьте идентификаторы тарифов.")
			}
			seen[p.Product] = true
		}
	}
	if v == nil {
		return nil
	}
	if utf8.RuneCountInString(v.ExtraName) > 40 || strings.ContainsAny(v.ExtraName, "\r\n") || len(v.Packs) > 24 || v.MaxDevices < 0 || v.MaxDevices > 100 || v.SeatPrice < 0 || v.SeatPrice > 1000000 || v.SeatPrice > 0 && (v.MaxDevices < 1 || v.SeatPrice < c.Business.Floor) {
		return errors.New("Проверьте название второго ключа, цену места и предел устройств.")
	}
	if publish && v.Enabled && (c.Domain == "" || c.Business.Theme == "") {
		return errors.New("Для кабинета выберите домен и оформление страницы.")
	}
	if v.Enabled && v.MaxDevices > 0 {
		for _, p := range c.Plans {
			if p.Devices > v.MaxDevices {
				return errors.New("Лимит мест меньше числа устройств в тарифе.")
			}
		}
	}
	if len(v.TrafficSquads) > 48 {
		return ErrConflict
	}
	seenGroups := map[string]bool{}
	for _, g := range v.TrafficSquads {
		if !uuidRE.MatchString(g) || seenGroups[g] {
			return ErrConflict
		}
		seenGroups[g] = true
		for _, p := range append(slices.Clone(c.Plans), trialOrZero(c.Trial)) {
			if slices.Contains(p.Squads, g) {
				return errors.New("Сквад пакетов трафика совпадает с основным.")
			}
		}
	}
	if publish && v.Enabled && len(v.Packs) > 0 && len(c.addonSquads()) == 0 {
		for _, p := range c.Plans {
			if len(p.Extra) > 0 {
				return errors.New("Выберите сквад для первого пакета трафика. У тарифов разные дополнительные сквады.")
			}
		}
	}
	volumes := map[int]bool{}
	for _, p := range v.Packs {
		if p.GB < 1 || p.GB > 100000 || volumes[p.GB] || p.Kopecks < 1 || p.Kopecks < c.Business.Floor || p.Kopecks > 100000000 {
			return errors.New("Проверьте объём, уникальность и цену пакетов трафика.")
		}
		volumes[p.GB] = true
	}
	for k, methods := range v.Methods {
		if k != renew && k != seats && k != traffic || len(methods) > 3 {
			return ErrConflict
		}
		for _, m := range methods {
			if !providerName(m) {
				return ErrConflict
			}
		}
	}
	return nil
}
func (v Cabinet) allowed(kind, name string) bool {
	list, ok := v.Methods[kind]
	return !ok || slices.Contains(list, name)
}
func productID(p Plan) string {
	if p.Product != "" {
		return p.Product
	}
	return planID(p)
}

type selection struct {
	Kind, Product, Request, Provider, Promo string
	Seats, GB                               int
	Amount                                  int64
	Revision                                int64
}
type purchase struct {
	Kind, Product  string
	Seats, GB, Max int
	Revision       int64
	Selection      string
}

func (q selection) fingerprint() string { q.Amount = 0; return hash(string(Encode(q))) }
func (c Config) product(q selection) (Plan, purchase, error) {
	v := c.Cabinet
	bad := func() (Plan, purchase, error) { return Plan{}, purchase{}, ErrConflict }
	if !c.cabinet() || !v.allowed(q.Kind, q.Provider) || q.Seats > 0 && !v.allowed(seats, q.Provider) || q.Seats < 0 || q.Seats > 100 || q.Seats > 0 && (v.SeatPrice == 0 || q.Seats > v.MaxDevices) || q.Kind != traffic && q.GB != 0 || q.Kind != renew && q.Product != "" {
		return bad()
	}
	var p Plan
	switch q.Kind {
	case renew:
		for _, item := range c.Plans {
			if productID(item) == q.Product && item.Kopecks > 0 {
				p = item
				break
			}
		}
		if p.Kopecks == 0 || q.Seats > 0 && p.Devices+q.Seats > v.MaxDevices {
			return bad()
		}
	case seats:
		if q.Seats == 0 {
			return bad()
		}
		p.Name = fmt.Sprintf("Устройства · +%d", q.Seats)
	case traffic:
		if q.Seats != 0 {
			return bad()
		}
		for _, pack := range v.Packs {
			if pack.GB == q.GB {
				p.Kopecks = pack.Kopecks
				break
			}
		}
		if p.Kopecks == 0 {
			return bad()
		}
		p.Extra = slices.Clone(c.addonSquads())
		p.Name = fmt.Sprintf("%s · +%d ГБ", c.extraName(), q.GB)
	default:
		return bad()
	}
	p.Kopecks += int64(q.Seats) * v.SeatPrice
	if p.Kopecks <= 0 || p.Kopecks > 100000000 {
		return bad()
	}
	return p, purchase{q.Kind, q.Product, q.Seats, q.GB, v.MaxDevices, q.Revision, q.fingerprint()}, nil
}
