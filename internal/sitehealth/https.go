// Package sitehealth checks the public page of an installed site. The
// availability probe has a different contract: even a 4xx proves connectivity.
package sitehealth

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-sdk/availability"
)

type Target struct {
	Host, IP, Digest string
}

const (
	Timeout = 8 * time.Second
	maxPage = 2 << 20
)

// Check only returns bounded diagnostics suitable for a Watch incident.
// Neither the response body nor a transport error is sent to the operator.
func Check(ctx context.Context, t Target) error {
	return check(ctx, t, net.DefaultResolver.LookupNetIP, (&net.Dialer{Timeout: Timeout}).DialContext, nil, 2)
}

// CheckOnce is for the Flow switch, which already retries while waiting for
// the newly published listener. Do not nest the Watch retry loop there.
func CheckOnce(ctx context.Context, t Target) error {
	return check(ctx, t, net.DefaultResolver.LookupNetIP, (&net.Dialer{Timeout: Timeout}).DialContext, nil, 1)
}

func check(ctx context.Context, t Target, resolve func(context.Context, string, string) ([]netip.Addr, error),
	dial func(context.Context, string, string) (net.Conn, error), roots *x509.CertPool, attempts int) error {
	if !(availability.Target{IP: t.IP, Host: t.Host}).Valid() {
		return errors.New("проверьте домен и публичный IP ноды")
	}
	if t.Digest != "" {
		if digest, err := hex.DecodeString(t.Digest); err != nil || len(digest) != sha256.Size {
			return errors.New("некорректная контрольная сумма страницы")
		}
	}
	ip, _ := netip.ParseAddr(t.IP) // Valid has already checked the address.
	if ip.Zone() != "" {
		return errors.New("проверьте публичный IP ноды")
	}
	for attempt := 1; ; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := request(ctx, t, ip, resolve, dial, roots)
		if _, retry := err.(transient); !retry || attempt >= attempts {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// A changed digest, a wrong DNS answer or a certificate mismatch requires
// operator attention. Only repeat transient network and upstream failures.
type transient struct{ error }

func request(ctx context.Context, t Target, ip netip.Addr, resolve func(context.Context, string, string) ([]netip.Addr, error),
	dial func(context.Context, string, string) (net.Conn, error), roots *x509.CertPool) error {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	addrs, err := resolve(ctx, "ip", t.Host+".")
	if err != nil {
		return transient{errors.New("DNS не подтверждает адрес ноды")}
	}
	if !slices.ContainsFunc(addrs, func(a netip.Addr) bool { return a.Unmap() == ip }) {
		return errors.New("DNS не подтверждает адрес ноды")
	}
	// Pin the connection to the registered address. A second DNS answer,
	// a proxy or a redirect must never select the destination.
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dial(ctx, network, net.JoinHostPort(t.IP, "443"))
		},
		TLSClientConfig:   &tls.Config{ServerName: t.Host, RootCAs: roots, MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2: true, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 32768,
	}
	defer tr.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+t.Host+"/", nil)
	if err != nil {
		return errors.New("некорректный адрес сайта")
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := tr.RoundTrip(req)
	if err != nil {
		var cert *tls.CertificateVerificationError
		if errors.As(err, &cert) {
			return errors.New("проверка сертификата не прошла")
		}
		return transient{errors.New("не удалось получить ответ по HTTPS")}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("HTTP %d", resp.StatusCode)
		if resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500 {
			return transient{err}
		}
		return err
	}
	if enc := resp.Header.Get("Content-Encoding"); enc != "" && !strings.EqualFold(enc, "identity") {
		return errors.New("неподдерживаемое сжатие страницы")
	}
	// Older installations may lack a trusted hash. Never learn a baseline
	// from a public response that might already be an error page.
	if t.Digest == "" {
		if typ, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); typ != "text/html" {
			return errors.New("вместо страницы получен ответ другого типа")
		}
	}
	sum := sha256.New()
	n, err := io.Copy(sum, io.LimitReader(resp.Body, maxPage+1))
	if err != nil {
		return transient{errors.New("не удалось прочитать страницу целиком")}
	}
	if n == 0 || n > maxPage {
		return errors.New("не удалось прочитать страницу целиком")
	}
	if t.Digest != "" && !strings.EqualFold(hex.EncodeToString(sum.Sum(nil)), t.Digest) {
		return errors.New("страница отличается от установленной")
	}
	return nil
}
