package flowconfig

import (
	"fmt"
	"net/netip"
	"strings"
)

// CascadeIPv6 accepts a public unicast address, never a loopback listener,
// an IPv4-mapped address or an interface-specific address.
func CascadeIPv6(raw string) string {
	ip, err := netip.ParseAddr(strings.Trim(strings.TrimSpace(raw), "[]"))
	if err != nil || !ip.Is6() || ip.Zone() != "" || ip.As16()[0]>>5 != 1 {
		return ""
	}
	return ip.String()
}

// UsesIPv6 is shared by the draft inspector and compiler. A saved rollback
// snapshot and a local listener for another hop do not select a dial family.
func UsesIPv6(data map[string]any) bool {
	adv, _ := data["advanced"].(map[string]any)
	so, _ := data["sockopt"].(map[string]any)
	if so["v6only"] == true {
		return true
	}
	for _, v := range []any{data["address"], adv["listen"], adv["sendThrough"]} {
		if s, ok := v.(string); ok && CascadeIPv6(s) != "" {
			return true
		}
	}
	return false
}

// A CDN entry can override a shared pool for this draft only. Route keys
// include the member as one transit block can contain several destinations.
func CDNRouteKey(block, node string) string { return block + "@" + node }

type CDNCascade struct {
	Family string
	Routes map[string]any
}

func ReadCDNCascade(data map[string]any) (CDNCascade, error) {
	c := CDNCascade{Family: "pool"}
	if raw, ok := data["cdn_family"]; ok {
		c.Family, _ = raw.(string)
		if !validFamily(c.Family) {
			return c, fmt.Errorf("Для каскада CDN выберите IPv4, IPv6 или настройки пула.")
		}
	}
	if raw, ok := data["cdn_routes"]; ok {
		var valid bool
		c.Routes, valid = raw.(map[string]any)
		if !valid {
			return c, fmt.Errorf("Проверьте настройки выходов CDN.")
		}
		for key, raw := range c.Routes {
			family, _ := raw.(string)
			if key == "" || !validFamily(family) {
				return c, fmt.Errorf("Проверьте семейство адресов выхода CDN.")
			}
		}
	}
	return c, nil
}

func validFamily(s string) bool { return s == "ipv4" || s == "ipv6" || s == "pool" }

func (c CDNCascade) FamilyFor(key string) string {
	if v, ok := c.Routes[key].(string); ok {
		return v
	}
	return c.Family
}
