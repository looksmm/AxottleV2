// Package tcprelay models one fixed TCP listener linked to one managed entry.
// The client address is separate from the bridge identity used by REALITY.
package tcprelay

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// An omitted backend keeps the wire format of the original socket-proxyd agent.
type Backend string

const (
	Systemd Backend = "systemd"
	Nginx   Backend = "nginx"
)

func (b Backend) Effective() Backend {
	if b == "" {
		return Systemd
	}
	return b
}
func (b Backend) Valid() bool { return b.Effective() == Systemd || b == Nginx }

type Config struct {
	Site       *Site   `json:"site,omitempty"`
	Backend    Backend `json:"backend,omitempty"`
	ListenIP   string  `json:"listen_ip"`
	Port       int     `json:"port"`
	TargetIP   string  `json:"target_ip"`
	ServerName string  `json:"server_name"`
	Limit      int     `json:"limit"`
}

var domain = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// First version: bind the single inventory IPv4 address, never wildcard/dual
// stack. The downstream bridge controls its own egress (including IPv6).
func Public(ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil || !a.Is4() || !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, prefix := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4"} {
		if netip.MustParsePrefix(prefix).Contains(a) {
			return false
		}
	}
	return true
}

func (c Config) Valid() bool {
	return c.SiteAllowed() && c.Backend.Valid() && Public(c.ListenIP) && Public(c.TargetIP) && c.TargetIP != c.ListenIP &&
		(c.Port == 443 || c.Port >= 1024 && c.Port <= 65535) && c.Limit >= 16 && c.Limit <= 4096 &&
		len(c.ServerName) <= 253 && domain.MatchString(c.ServerName) && !strings.HasSuffix(c.ServerName, ".local") && !strings.HasSuffix(c.ServerName, ".internal")
}

// Probe the certificate through a specific listener, without DNS substitution,
// redirects, proxies, or sending user traffic. Xray checks run separately.
func (c Config) Probe(ctx context.Context, public bool) error {
	if !c.Valid() {
		return errors.New("Некорректные параметры TCP-ретранслятора")
	}
	endpoint := net.JoinHostPort(c.TargetIP, "443")
	if public {
		endpoint = net.JoinHostPort(c.ListenIP, strconv.Itoa(c.Port))
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	dialer := tls.Dialer{Config: &tls.Config{ServerName: c.ServerName, MinVersion: tls.VersionTLS12}}
	conn, err := dialer.DialContext(ctx, "tcp4", endpoint)
	if err != nil {
		return errors.New("Не удалось подтвердить TLS на " + endpoint + " для " + c.ServerName)
	}
	return conn.Close()
}
