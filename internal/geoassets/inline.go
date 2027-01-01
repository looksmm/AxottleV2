package geoassets

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// InlineTag is a policy identifier, never a download version. Keep numeric
// revisions readable until the operator explicitly saves their replacement.
const InlineTag = "inline"

// One anchored matcher for Xray routes and DNS. Formats without compatible
// regex support receive the same three suffixes from compileProviders.
const RussianZones = `regexp:(?i)(^|\.)(ru|su|xn--p1ai)\.?$`

var localNames = []string{"domain:localhost", "domain:local", "domain:lan", "domain:home.arpa", "domain:localdomain", "domain:internal"}
var localNetworks = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8", "169.254.0.0/16", "::1/128", "fc00::/7", "fe80::/10"}

func (p Policy) Inline() bool { return p.Tag == InlineTag }

func validPolicyTag(tag string) bool { return tag == InlineTag || versionPattern.MatchString(tag) }

func (p Policy) LocalDomains() []string {
	var names []string
	for _, d := range p.Domains {
		if d == "geosite:private" || slices.Contains(localNames, d) {
			names = append(names, d)
		}
	}
	return names
}

func (p Policy) validateInline() error {
	if !p.Default {
		return errors.New("Для правил без геобаз выберите Default.")
	}
	for _, list := range [][]string{p.Domains, p.IPs, p.ProxyDomains, p.ProxyIPs, p.BlockDomains, p.BlockIPs} {
		for _, v := range list {
			if fileSelector(v) {
				return errors.New("Замените группы геобаз доменами, адресами или подсетями.")
			}
		}
	}
	return nil
}

func fileSelector(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, prefix := range []string{"geosite:", "geoip:", "ext:", "ext-ip:", "ext-domain:", "ext-geoip:", "ext-geosite:"} {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

// An explicit Flow condition must not silently disappear or broaden to an
// unrestricted rule. Reject unresolved file selectors before publishing.
func CheckClientSelectors(v any) error {
	switch data := v.(type) {
	case string:
		if fileSelector(data) {
			return fmt.Errorf("Для условия %q нужна геобаза. Замените его доменом или подсетью в правилах Flow.", data)
		}
	case object:
		for key, child := range data {
			// Xray's dns.hosts also accepts a selector as the key.
			if fileSelector(key) {
				return fmt.Errorf("Для ключа %q нужна геобаза. Замените его доменом.", key)
			}
			if e := CheckClientSelectors(child); e != nil {
				return e
			}
		}
	case []any:
		for _, child := range data {
			if e := CheckClientSelectors(child); e != nil {
				return e
			}
		}
	case []string:
		for _, s := range data {
			if e := CheckClientSelectors(s); e != nil {
				return e
			}
		}
	}
	return nil
}
