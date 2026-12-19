package flowconfig

import (
	"errors"
	"net/netip"
	"net/url"
	"path"
	"strings"
)

// WebSocket contains the only HTTP fields shared by a public host, an
// applied entry listener and the synthetic client. Do not copy raw headers.
type WebSocket struct {
	Host string `json:"host"`
	Path string `json:"path"`
}

func WebDomain(s string) bool {
	_, err := netip.ParseAddr(s)
	return err != nil && Endpoint(s, 443)
}

// Resolve keeps HTTP authority and TLS identity bound to the reviewed endpoint.
// An empty Host or SNI inherits the public hostname. An explicit conflict is
// an error rather than a silent rewrite on publication.
func (v WebSocket) Resolve(address, sni string) (WebSocket, error) {
	host := strings.ToLower(address)
	if !WebDomain(host) {
		return WebSocket{}, errors.New("Для WebSocket с TLS задайте публичное доменное имя входа.")
	}
	if sni != "" && !strings.EqualFold(sni, host) || v.Host != "" && !strings.EqualFold(v.Host, host) {
		return WebSocket{}, errors.New("Для WebSocket проверьте Host и SNI. Они должны совпадать с доменным именем публичного входа.")
	}
	v.Host = host
	if v.Path == "" {
		v.Path = "/"
	}
	p := v.Path
	if !validHTTPPath(p) {
		return WebSocket{}, errors.New("Путь WebSocket должен начинаться с / и не содержать пробелов, параметров, кодирования или переходов по каталогам.")
	}
	return v, nil
}

func validHTTPPath(p string) bool {
	u, e := url.ParseRequestURI(p)
	if e != nil || len(p) > 1024 || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") ||
		strings.ContainsAny(p, "?#\\") || u.Host != "" || u.RawQuery != "" || u.Path != p {
		return false
	}
	return strings.IndexFunc(p, func(r rune) bool { return r < 0x21 || r > 0x7e }) == -1 && (p == "/" || path.Clean(p) == strings.TrimSuffix(p, "/"))
}
