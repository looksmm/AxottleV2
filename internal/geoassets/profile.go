package geoassets

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The subscription profile is stored beside the Direct policy in the same
// project revision. Flow plans read only Policy, never client presentation.
type clientProfile struct {
	Name     string `json:"name"`
	Strategy string `json:"domain_strategy"`
}

type directDocument struct {
	Settings *routingSettings `json:"settings,omitempty"`
	Standby  *Release         `json:"standby,omitempty"`
	Policy
	Profile clientProfile `json:"profile"`
}

func defaultProfile() clientProfile {
	return clientProfile{Name: "Direct", Strategy: "IPIfNonMatch"}
}

// Older publications had no metadata. Keep their exact bytes until an
// operator updates the profile, including when generating an install link.
func legacyProfile() clientProfile {
	return clientProfile{Name: "Axottle Direct", Strategy: "AsIs"}
}

func (p *clientProfile) normalize() error {
	if strings.IndexFunc(p.Name, unicode.IsControl) >= 0 {
		return errors.New("Уберите управляющие символы из названия профиля.")
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || utf8.RuneCountInString(p.Name) > 64 {
		return errors.New("Укажите название профиля длиной от 1 до 64 символов.")
	}
	switch p.Strategy {
	case "AsIs", "IPIfNonMatch", "IPOnDemand":
		return nil
	default:
		return errors.New("Выберите стратегию обработки доменов.")
	}
}

func (s state) happ() string { return s.Policy.header(s.Release, s.Profile) }

// A project save also covers bindings and delivery preferences. Their version
// alone cannot tell whether the published routes are stale.
func (b publication) sameRules(s state) bool {
	policy := b.Policy
	if b.Options.Updates && policy.Tag > s.Policy.Tag {
		// The automatic updater legitimately advances the public files independently.
		policy.Tag = s.Policy.Tag
	}
	return policy.Equal(&s.Policy)
}

func (b publication) clientProfile() clientProfile {
	if b.Profile == (clientProfile{}) {
		return legacyProfile()
	}
	return b.Profile
}

func (b publication) current(s state) bool {
	return !b.Pending && b.NextHapp == "" && b.NextIncy == "" && b.sameRules(s) &&
		(!(b.Options.has("happ") || b.Options.has("incy")) || b.clientProfile() == s.Profile)
}
