package tcprelay

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/looksmm/axottle/internal/selfsteal"
)

// Site is a listener setting. It never becomes part of a Flow or client export.
type Site struct {
	Domain   string `json:"domain"`
	Template string `json:"template"`
	Unknown  string `json:"unknown"`
}

func (s Site) Valid() bool {
	return len(s.Domain) <= 253 && domain.MatchString(s.Domain) && !strings.HasSuffix(s.Domain, ".local") && !strings.HasSuffix(s.Domain, ".internal") &&
		(s.Unknown == "reject" || s.Unknown == "local") && selfsteal.Files(s.Template) != nil
}
func (c Config) SiteAllowed() bool {
	return c.Site == nil || c.Backend == Nginx && c.Port == 443 && c.Site.Valid() && c.Site.Domain != c.ServerName
}

// Verify the actual template on the fixed listener. Never follow redirects or
// consult HTTP_PROXY. TLS uses the site identity, independent of the bridge.
func (c Config) ProbeSite(ctx context.Context, secure bool) error {
	if c.Site == nil || !c.SiteAllowed() {
		return errors.New("Проверьте параметры локальной страницы")
	}
	scheme, port := "http", "80"
	if secure {
		scheme, port = "https", "443"
	}
	transport := &http.Transport{
		DisableKeepAlives: true, DisableCompression: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp4", net.JoinHostPort(c.ListenIP, port))
		},
		TLSClientConfig: &tls.Config{ServerName: c.Site.Domain, MinVersion: tls.VersionTLS12},
	}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, "GET", scheme+"://"+c.Site.Domain+"/", nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("Страница " + c.Site.Domain + " недоступна по " + strings.ToUpper(scheme) + ". Проверьте DNS, порт " + port + " и сертификат")
	}
	defer res.Body.Close()
	want := selfsteal.Files(c.Site.Template)["index.html"]
	body, err := io.ReadAll(io.LimitReader(res.Body, int64(len(want)+1)))
	if res.StatusCode != 200 || err != nil || string(body) != want || want == "" {
		return errors.New("Содержимое страницы не совпало с шаблоном " + c.Site.Template)
	}
	return nil
}

// Check a negative handshake only after the positive site check. Do not
// interpret a timeout, network failure or certificate mismatch as a rejection.
func (c Config) ProbeRejection(ctx context.Context) error {
	if c.Site == nil || c.Site.Unknown != "reject" {
		return nil
	}
	op, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	for _, sni := range []string{"", "unknown.invalid"} {
		if sni == c.ServerName || sni == c.Site.Domain {
			sni = "other.invalid"
		}
		d := net.Dialer{}
		raw, err := d.DialContext(op, "tcp4", net.JoinHostPort(c.ListenIP, "443"))
		if err != nil {
			return err
		}
		// No application data is exchanged. A peer certificate means a failed test.
		tc := tls.Client(raw, &tls.Config{ServerName: sni, MinVersion: tls.VersionTLS12, InsecureSkipVerify: true})
		err = tc.HandshakeContext(op)
		raw.Close()
		var remote *net.OpError
		if err == nil || !errors.As(err, &remote) || remote.Op != "remote error" || len(tc.ConnectionState().PeerCertificates) > 0 {
			return errors.New("Не удалось подтвердить отказ для неизвестного или пустого SNI")
		}
	}
	return nil
}
