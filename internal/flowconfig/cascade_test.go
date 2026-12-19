package flowconfig

import "testing"

func TestCDNFamilySelection(t *testing.T) {
	key := CDNRouteKey("pool/pool/member", "exit")
	c, err := ReadCDNCascade(map[string]any{"cdn_family": "ipv4", "cdn_routes": map[string]any{key: "pool"}})
	if err != nil || c.FamilyFor(key) != "pool" || c.FamilyFor(key+"2") != "ipv4" {
		t.Fatal(c, err)
	}
	for _, v := range []any{nil, "ipv4", map[string]any{"exit": false}, map[string]any{"exit": "auto"}} {
		if _, err := ReadCDNCascade(map[string]any{"cdn_routes": v}); err == nil {
			t.Fatal("invalid override accepted", v)
		}
	}
}

func TestIPv6SelectionIgnoresRollback(t *testing.T) {
	advanced := map[string]any{"listen": "::1"}
	data := map[string]any{"advanced": advanced, "axottle_transit_v1": map[string]any{"address": "2001:db8::1"}}
	if UsesIPv6(data) {
		t.Fatal("local socket or old choice changed active route")
	}
	advanced["sendThrough"] = "2001:db8::1"
	if !UsesIPv6(data) {
		t.Fatal("IPv6 source ignored")
	}
	for _, bad := range []string{"::1", "fe80::1%eth0", "::ffff:192.0.2.1", "fd00::1", "2001:db8::1%eth0"} {
		if CascadeIPv6(bad) != "" {
			t.Fatal(bad)
		}
	}
}
