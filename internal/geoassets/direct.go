package geoassets

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Policy is the small immutable snapshot embedded in a reviewed Flow plan.
// The catalog and transport metadata never become arbitrary Xray fields.
type Policy struct {
	RoutesOff    bool     `json:"routes_off,omitempty"`
	Layered      bool     `json:"layered,omitempty"`
	Default      bool     `json:"default,omitempty"`
	Strategy     string   `json:"strategy,omitempty"`
	DirectDNS    string   `json:"direct_dns,omitempty"`
	ProxyDNS     string   `json:"proxy_dns,omitempty"`
	FallbackDNS  string   `json:"fallback_dns,omitempty"`
	ProxyDomains []string `json:"proxy_domains,omitempty"`
	ProxyIPs     []string `json:"proxy_ips,omitempty"`
	BlockDomains []string `json:"block_domains,omitempty"`
	BlockIPs     []string `json:"block_ips,omitempty"`
	Tag          string   `json:"tag"`
	Domains      []string `json:"domains"`
	IPs          []string `json:"ips"`
	Torrent      bool     `json:"torrent"`
}

func (p *Policy) Equal(q *Policy) bool {
	if p == nil || q == nil {
		return p == q
	}
	return p.RoutesOff == q.RoutesOff && p.Layered == q.Layered && p.Default == q.Default && p.Strategy == q.Strategy && p.DirectDNS == q.DirectDNS &&
		p.ProxyDNS == q.ProxyDNS && p.FallbackDNS == q.FallbackDNS &&
		slices.Equal(p.ProxyDomains, q.ProxyDomains) && slices.Equal(p.ProxyIPs, q.ProxyIPs) &&
		slices.Equal(p.BlockDomains, q.BlockDomains) && slices.Equal(p.BlockIPs, q.BlockIPs) &&
		p.Tag == q.Tag && p.Torrent == q.Torrent && slices.Equal(p.Domains, q.Domains) && slices.Equal(p.IPs, q.IPs)
}

// Recommended is region-neutral. Only a project's explicit policy may
// bypass the tunnel for public domains or countries.
func Recommended() Policy {
	return Policy{Domains: slices.Clone(localNames), IPs: slices.Clone(localNetworks), Torrent: true}
}

var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func normalize(v string, domains bool, rel *Release) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	if domains && v == RussianZones {
		return v, nil
	}
	prefix := "geoip:"
	codes := rel.IP.Codes
	if domains {
		prefix = "geosite:"
		codes = rel.Site.Codes
	}
	if group, ok := strings.CutPrefix(v, prefix); ok {
		if !slices.Contains(codes, group) {
			return "", fmt.Errorf("группа %q отсутствует в версии %s", v, rel.Tag)
		}
		return v, nil
	}
	if !domains {
		if ip, err := netip.ParseAddr(v); err == nil && ip.Zone() == "" {
			return ip.String(), nil
		}
		if cidr, err := netip.ParsePrefix(v); err == nil && cidr.Bits() > 0 && cidr.Masked() == cidr {
			return cidr.String(), nil
		}
		return "", fmt.Errorf("проверьте IP или подсеть %q", v)
	}
	kind := "domain:"
	if s, ok := strings.CutPrefix(v, "full:"); ok {
		kind = "full:"
		v = s
	} else {
		v = strings.TrimPrefix(v, "domain:")
	}
	v = strings.TrimPrefix(strings.TrimSuffix(v, "."), ".")
	if v == "рф" {
		v = "xn--p1ai"
	}
	if _, err := netip.ParseAddr(v); err == nil || len(v) > 253 {
		return "", fmt.Errorf("проверьте домен %q", v)
	}
	for _, part := range strings.Split(v, ".") {
		if !label.MatchString(part) {
			return "", fmt.Errorf("проверьте домен %q, для IDN используйте Punycode", v)
		}
	}
	return kind + v, nil
}
func (p *Policy) Normalize(rel *Release) error {
	if rel == nil || rel.Tag != p.Tag || !validPolicyTag(p.Tag) {
		return errors.New("сначала проверьте выбранную версию баз")
	}
	if p.Inline() {
		if err := p.validateInline(); err != nil {
			return err
		}
	}
	if p.RoutesOff {
		if !p.Default || p.Torrent || p.Strategy != "" || p.DirectDNS != "" || p.ProxyDNS != "" || p.FallbackDNS != "" {
			return errors.New("Проверьте отключённые маршруты.")
		}
		for _, list := range p.lists() {
			for _, v := range *list {
				if !fileSelector(v) {
					return errors.New("Условия без геобаз задаются во вкладке Маршруты.")
				}
			}
		}
	} else if p.Default {
		if err := p.validateDNS(); err != nil {
			return err
		}
	} else if p.Strategy != "" || p.DirectDNS != "" || p.ProxyDNS != "" || p.FallbackDNS != "" || len(p.ProxyDomains)+len(p.ProxyIPs)+len(p.BlockDomains)+len(p.BlockIPs) > 0 {
		return errors.New("Для дополнительных правил выберите профиль Default.")
	}
	if len(p.Domains)+len(p.IPs)+len(p.ProxyDomains)+len(p.ProxyIPs)+len(p.BlockDomains)+len(p.BlockIPs) > 192 {
		return errors.New("максимум 192 условия")
	}
	for i, list := range p.lists() {
		out := []string{}
		for _, v := range *list {
			if strings.TrimSpace(v) == "" {
				continue
			}
			if len(v) > 270 {
				return errors.New("слишком длинная строка правила")
			}
			n, err := normalize(v, i%2 == 0, rel)
			if err != nil {
				return err
			}
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
		*list = out
	}
	return nil
}

// Rules is used by both the UI preview and the Xray template builder.
// Domain and IP matchers must be separate so either one suffices.
func (p Policy) Rules() []any { return p.directRules(false) }

func (p Policy) directRules(blockIPv6 bool) []any {
	rules := []any{}
	add := func(key, tag string, values []string) {
		if len(values) == 0 {
			return
		}
		list := make([]any, len(values))
		for i, x := range values {
			list[i] = x
		}
		rules = append(rules, map[string]any{"type": "field", "ruleTag": "AXO-GEO-" + tag, key: list, "outboundTag": "direct"})
	}
	add("domain", "DOMAINS", p.Domains)
	add("ip", "IPS", p.IPs)
	if blockIPv6 {
		// Native client policy permits private IPv6 before the public block,
		// even when the subsequent BitTorrent exception is enabled.
		rules = append(rules, object{"type": "field", "ruleTag": "AXO-GEO-IPV6-BLOCK", "ip": []any{"::/0"}, "outboundTag": "axo-block"})
	}
	if p.Torrent {
		add("protocol", "BT", []string{"bittorrent"})
	}
	return rules
}

// Happ reads geofile URLs from the subscription's routing header, not the
// XRAY_JSON document. Never modify a shared Remnawave response rule here.
func (p Policy) header(rel *Release, profile clientProfile) string {
	return p.subscriptionHeader(rel, profile, 0)
}
func (p Policy) subscriptionHeader(rel *Release, profile clientProfile, updated int64) string {
	if p.Inline() {
		return ""
	}
	// Happ routes unmatched destinations directly if GlobalProxy is disabled.
	data := object{
		"Name": profile.Name, "GlobalProxy": "true", "Geoipurl": rel.IP.URL, "Geositeurl": rel.Site.URL,
		"DirectSites": p.Domains, "DirectIp": p.IPs, "DomainStrategy": profile.Strategy,
	}
	if p.Default {
		// Full JSON owns routing. Keep the per-app geofile transport.
		delete(data, "DirectSites")
		delete(data, "DirectIp")
		if updated > 0 {
			data["LastUpdated"] = fmt.Sprint(updated)
		}
		if p.RoutesOff {
			delete(data, "DomainStrategy")
		} else {
			for prefix, name := range map[string]string{"Domestic": p.DirectDNS, "Remote": p.ProxyDNS} {
				server := resolvers[name]
				data[prefix+"DNSType"] = "DoH"
				data[prefix+"DNSDomain"] = server.url()
				data[prefix+"DNSIP"] = server.ip
			}
		}
	}
	payload, _ := json.Marshal(data)
	return "happ://routing/onadd/" + base64.StdEncoding.EncodeToString(payload)
}

const schema = `CREATE TABLE IF NOT EXISTS core_geo_direct (
 project_id text PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
 version bigint NOT NULL, release jsonb NOT NULL, policy jsonb NOT NULL,
 flows jsonb NOT NULL, edited_by text NOT NULL, updated_at timestamptz NOT NULL DEFAULT now())`

type state struct {
	Settings *routingSettings `json:"settings,omitempty"`
	Catalog  *Release         `json:"catalog,omitempty"`
	Profile  clientProfile    `json:"profile"`
	AllFlows bool             `json:"all_flows"`
	Project  string           `json:"project_id"`
	Version  int64            `json:"version"`
	Release  *Release         `json:"release"`
	Policy   Policy           `json:"policy"`
	Flows    []string         `json:"flows"`
	Updated  *time.Time       `json:"updated"`
}

func read(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, project string) (state, error) {
	out := state{Profile: defaultProfile(), Project: project, Policy: Recommended(), Flows: []string{}}
	var rel, p, f []byte
	err := db.QueryRowContext(ctx, `SELECT version,release,policy,flows,updated_at FROM core_geo_direct WHERE project_id=$1`, project).Scan(&out.Version, &rel, &p, &f, &out.Updated)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	doc := directDocument{Profile: legacyProfile()}
	if json.Unmarshal(rel, &out.Release) != nil || json.Unmarshal(p, &doc) != nil || json.Unmarshal(f, &out.Flows) != nil || out.Release == nil {
		return out, errors.New("invalid policy")
	}
	out.Profile, out.Policy = doc.Profile, doc.Policy
	out.Settings, out.Catalog = doc.Settings, doc.Standby
	out.AllFlows = slices.Contains(out.Flows, "*")
	if out.AllFlows {
		out.Flows = slices.DeleteFunc(out.Flows, func(f string) bool { return f == "*" })
	}
	return out, nil
}

// Load reads only a policy explicitly assigned to this project's Flow.
func Load(ctx context.Context, db *sql.DB, project, flow string) (*Policy, error) {
	var installed bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('core_geo_direct') IS NOT NULL`).Scan(&installed); err != nil || !installed {
		return nil, err
	}
	var raw []byte
	err := db.QueryRowContext(ctx, `SELECT policy FROM core_geo_direct WHERE project_id=$1 AND (flows ? $2 OR flows ? '*')`, project, flow).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p Policy
	if err = json.Unmarshal(raw, &p); err != nil || !validPolicyTag(p.Tag) || p.Inline() && p.validateInline() != nil {
		return nil, errors.New("invalid GeoAssets policy")
	}
	return &p, nil
}
