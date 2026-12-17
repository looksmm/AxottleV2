package tcprelay

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"
)

func validName(s string) bool {
	return len(s) <= 253 && domain.MatchString(s) && !strings.HasSuffix(s, ".local") && !strings.HasSuffix(s, ".internal")
}

// Prefer the inventory domain so switching the web page cannot move a
// subscription to a different hostname. Never derive it from the bridge.
func ClientDomain(primary, site string) string {
	if strings.TrimSpace(primary) == "" {
		primary = site
	}
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(primary)), ".")
}

func (b Binding) Address() string {
	if b.ClientAddress != "" {
		return b.ClientAddress
	}
	return b.ListenIP
}

func (b Binding) Valid() bool {
	return b.Config.Valid() && (b.ClientAddress == "" || validName(b.ClientAddress) && b.ClientAddress != b.ServerName)
}

// The agent currently binds one IPv4. An extra A or AAAA can send a client
// to a different endpoint even when the pinned listener probe succeeds.
func (b Binding) CheckAddress(ctx context.Context, lookup func(context.Context, string) ([]string, error)) error {
	if !b.Valid() {
		return ErrBinding
	}
	if b.ClientAddress == "" {
		return nil
	}
	if lookup == nil {
		lookup = net.DefaultResolver.LookupHost
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	ips, err := lookup(ctx, b.ClientAddress+".")
	if err != nil || len(ips) == 0 {
		return fmt.Errorf("%s · не удалось получить DNS-записи для %s. Проверьте домен ретранслятора и пересоберите план.", b.Name, b.ClientAddress)
	}
	for _, ip := range ips {
		if ip != b.ListenIP {
			return fmt.Errorf("%s · домен %s должен указывать только на %s. Проверьте записи A и AAAA и пересоберите план.", b.Name, b.ClientAddress, b.ListenIP)
		}
	}
	return nil
}
