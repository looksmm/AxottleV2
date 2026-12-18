package geoassets

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// These are the editable sources. Only the derived Policy is passed to the
// compiler, the public delivery service and the revision check in Flow Apply.
type routingSettings struct {
	RoutesEnabled bool       `json:"routes_enabled"`
	GeoEnabled    bool       `json:"geo_enabled"`
	Routes        Policy     `json:"routes"`
	Groups        []geoGroup `json:"groups"`
	Tag           string     `json:"tag"`
}

type geoGroup struct {
	Selector string `json:"selector"`
	Action   string `json:"action"`
}

func (p *Policy) lists() []*[]string {
	return []*[]string{&p.Domains, &p.IPs, &p.ProxyDomains, &p.ProxyIPs, &p.BlockDomains, &p.BlockIPs}
}

func (p Policy) partition() (Policy, Policy) {
	manual, geo := p, Policy{}
	groups := geo.lists()
	for i, src := range manual.lists() {
		var values []string
		for _, v := range *src {
			if fileSelector(v) {
				*groups[i] = append(*groups[i], v)
			} else {
				values = append(values, v)
			}
		}
		*src = values
	}
	return manual, geo
}

// Old projects are projected into the two tabs on read, without an implicit
// migration, changing their revision or publishing a configuration.
func (s *state) editor() {
	if s.Release != nil && !s.Policy.Inline() {
		s.Catalog = s.Release
	}
	if s.Settings != nil {
		return
	}
	manual, geo := s.Policy.partition()
	manual.Tag, manual.Default = InlineTag, true
	if manual.DirectDNS == "" {
		manual.DirectDNS = "yandex"
		manual.ProxyDNS = "cloudflare"
		manual.FallbackDNS = "google"
	}
	manual.Strategy = s.Profile.Strategy
	cfg := &routingSettings{RoutesEnabled: s.Version > 0, Routes: manual, Groups: []geoGroup{}}
	if s.Catalog != nil {
		cfg.Tag = s.Catalog.Tag
		for i, list := range geo.lists() {
			for _, v := range *list {
				cfg.Groups = append(cfg.Groups, geoGroup{v, []string{"direct", "proxy", "block"}[i/2]})
			}
		}
		cfg.GeoEnabled = len(cfg.Groups) > 0
	}
	s.Settings = cfg
}

func (c *change) derive(saved state, profile clientProfile) (*Release, error) {
	cfg := c.Settings
	if c.Policy.Tag != "" || !c.AllFlows || c.KeepFlows || len(c.Flows) > 0 {
		return nil, errors.New("Укажите две вкладки маршрутизации для всех Flow проекта.")
	}
	// Never accept release URLs, hashes of a different version or group catalogs
	// from a browser. Reuse an earlier verified snapshot even after a restart.
	var catalog *Release
	if cfg.Tag != "" {
		if !versionPattern.MatchString(cfg.Tag) {
			return nil, errors.New("Проверьте версию GeoAssets.")
		}
		catalog = saved.Catalog
		if catalog == nil || catalog.Tag != cfg.Tag || !catalog.matches(*c) {
			catalog = cached(cfg.Tag)
		}
		if catalog == nil || !catalog.matches(*c) || catalog.Site.SHA256 == "" || catalog.IP.SHA256 == "" {
			return nil, errors.New("Проверьте оба файла выбранной версии ещё раз.")
		}
	} else if len(cfg.Groups) > 0 || cfg.GeoEnabled || c.SiteHash != "" || c.IPHash != "" {
		return nil, errors.New("Сначала проверьте версию геобаз.")
	}
	manual := &cfg.Routes
	manual.Default, manual.Tag, manual.Strategy = true, InlineTag, profile.Strategy
	manual.RoutesOff, manual.Layered = false, false
	if err := manual.Normalize(&Release{Tag: InlineTag}); err != nil {
		return nil, err
	}
	if cfg.GeoEnabled && len(cfg.Groups) == 0 {
		return nil, errors.New("Выберите хотя бы одну группу GeoAssets.")
	}
	if len(cfg.Groups) > 192 {
		return nil, errors.New("Допускается до 192 групп.")
	}
	p := Policy{Default: true, Tag: InlineTag, RoutesOff: true}
	if cfg.RoutesEnabled {
		p = *manual
	}
	if cfg.GeoEnabled {
		p.Tag = cfg.Tag
		p.Layered = true
	}
	lists := p.lists()
	seen := map[string]bool{}
	for i, g := range cfg.Groups {
		key := strings.ToLower(strings.TrimSpace(g.Selector))
		idx := slices.Index([]string{"direct", "proxy", "block"}, g.Action)
		if idx < 0 || !(strings.HasPrefix(key, "geoip:") || strings.HasPrefix(key, "geosite:")) {
			return nil, errors.New("Проверьте группу и действие GeoAssets.")
		}
		if seen[key] {
			return nil, fmt.Errorf("Для группы %s выберите одно действие.", key)
		}
		seen[key] = true
		domain := strings.HasPrefix(key, "geosite:")
		if _, err := normalize(key, domain, catalog); err != nil {
			return nil, err
		}
		cfg.Groups[i].Selector = key
		if cfg.GeoEnabled {
			slot := idx * 2
			if !domain {
				slot++
			}
			*lists[slot] = append(*lists[slot], key)
		}
	}
	c.Policy = p
	return catalog, nil
}
