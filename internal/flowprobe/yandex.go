package flowprobe

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"reflect"
	"time"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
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
	if json.Unmarshal(raw, &expected) != nil || json.Unmarshal(h.XHTTPExtra, &observed) != nil {
		return bad
	}
	if !reflect.DeepEqual(expected, observed) {
		// Previously issued profiles keep the old upload limits until reapplied.
		expected["uplinkChunkSize"], expected["scMaxEachPostBytes"] = float64(16384), float64(32768)
		if !reflect.DeepEqual(expected, observed) {
			return bad
		}
		extra = expected
	}
	return route{cdnPath: x.Path, inbound: iid, name: name, address: h.Address, outbound: map[string]any{
		"protocol": "vless", "settings": map[string]any{"vnext": []any{map[string]any{"port": 443, "users": []any{map[string]any{"id": id, "encryption": "none"}}}}},
		"streamSettings": map[string]any{"network": "xhttp", "security": "tls", "tlsSettings": map[string]any{"serverName": h.Address, "alpn": []string{"h2"}, "fingerprint": first(h.Fingerprint, "firefox")}, "xhttpSettings": map[string]any{"host": h.Address, "path": x.Path, "mode": x.Mode, "extra": extra}},
	}}
}

// Inspect the same CDN address that the failed Xray process used. No
// credentials or redirects, and a fresh origin response never clears an
// unsuccessful end-to-end check.
func (r route) diagnoseCDN(ctx context.Context, ip string) result {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	tr := &http.Transport{ForceAttemptHTTP2: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 32768,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(ip, "443"))
		}}
	defer tr.CloseIdleConnections()
	return r.inspectCDN(ctx, tr)
}

func (r route) inspectCDN(ctx context.Context, tr http.RoundTripper) result {
	failure := result{Name: r.name, Status: "failed", Code: "cdn_origin"}
	for i := range 2 {
		req, nonce, err := flowconfig.CDNProbe(ctx, r.address, r.cdnPath, i == 1)
		if err != nil {
			return failure
		}
		resp, err := tr.RoundTrip(req)
		if err != nil {
			return failure
		}
		if !flowconfig.ValidCDNAnswer(resp, r.cdnPath, nonce) {
			return failure
		}
		failure.Code = "cdn_large_request"
	}
	failure.Code = "cdn_tunnel"
	return failure
}
