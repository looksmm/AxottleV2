package flowprobe

import (
	"encoding/json"
	"reflect"

	"github.com/looksmm/axottle/internal/flowconfig"
)

func yandexRoute(id, iid, name string, h host, s stream, protocol, decryption string) route {
	bad := route{name: name, problem: "cdn_identity"}
	x := s.XHTTPSettings
	extra := flowconfig.YandexClient(x.Path)
	if id == "" || protocol != "vless" || decryption != "none" || !flowconfig.WebDomain(h.Address) || h.Address != h.SNI || h.Host != h.Address || h.Path != x.Path || h.Port != 443 || h.KeepSniBlank || h.OverrideSniFromAddress || x.Mode != "packet-up" || extra == nil {
		return bad
	}
	// Compare only with the installed preset, never run arbitrary host options.
	var expected, observed map[string]any
	raw, _ := json.Marshal(extra)
	if json.Unmarshal(raw, &expected) != nil || json.Unmarshal(h.XHTTPExtra, &observed) != nil || !reflect.DeepEqual(expected, observed) {
		return bad
	}
	return route{inbound: iid, name: name, address: h.Address, outbound: map[string]any{
		"protocol": "vless", "settings": map[string]any{"vnext": []any{map[string]any{"port": 443, "users": []any{map[string]any{"id": id, "encryption": "none"}}}}},
		"streamSettings": map[string]any{"network": "xhttp", "security": "tls", "tlsSettings": map[string]any{"serverName": h.Address, "alpn": []string{"h2"}, "fingerprint": first(h.Fingerprint, "firefox")}, "xhttpSettings": map[string]any{"host": h.Address, "path": x.Path, "mode": x.Mode, "extra": extra}},
	}}
}
