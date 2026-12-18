package flowtools

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// Reviewed against https://www.cloudflare.com/ips-v4 and /ips-v6.
// This check never adds grants. Fail closed if policy or port ownership
// cannot be established from a fresh agent result.
var edgeSources = []string{"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22", "141.101.64.0/18", "108.162.192.0/18", "190.93.240.0/20", "188.114.96.0/20", "197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13", "104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22", "2400:cb00::/32", "2606:4700::/32", "2803:f800::/32", "2405:b500::/32", "2405:8100::/32", "2a06:98c0::/29", "2c0f:f248::/32"}

type webFirewall struct {
	Enabled  bool
	Incoming string `json:"default_incoming"`
	Rules    []udpRule
}

func (f webFirewall) scoped(port int) bool {
	if !f.Enabled || f.Incoming != "deny" {
		return false
	}
	matched := false
	for _, r := range f.Rules {
		if !strings.HasSuffix(r.Action, " IN") || strings.HasPrefix(r.Action, "DENY") || strings.HasPrefix(r.Action, "REJECT") {
			continue
		}
		dest := strings.TrimSpace(strings.TrimSuffix(r.To, "(v6)"))
		if strings.HasSuffix(dest, "/udp") {
			continue
		}
		parts := strings.Fields(strings.TrimSuffix(dest, "/tcp"))
		if len(parts) == 0 {
			return false
		}
		switch dest {
		case "OpenSSH", "Nginx Full", "Nginx HTTP", "Nginx HTTPS":
			continue
		}
		for _, span := range strings.Split(parts[len(parts)-1], ",") {
			left, right, ranged := strings.Cut(span, ":")
			lo, e := strconv.Atoi(left)
			if e != nil {
				return false
			}
			hi := lo
			if ranged {
				hi, e = strconv.Atoi(right)
				if e != nil || hi < lo {
					return false
				}
			}
			if port < lo || port > hi {
				continue
			}
			if r.Action != "ALLOW IN" || !slices.Contains(edgeSources, strings.TrimSpace(strings.TrimSuffix(r.From, "(v6)"))) {
				return false
			}
			matched = true
		}
	}
	return matched
}

func (s *LocalReality) checkWebACL(r *http.Request, read Reader, node nodeMeta, port int) error {
	var status webFirewall
	if err := s.ufwTask(r, read, cascadeGrant{Node: node.ID, Name: node.Name, Port: port}, "status", map[string]any{}, &status); err != nil {
		return err
	}
	if !status.scoped(port) {
		return fmt.Errorf("%s · проверьте UFW. Для TCP/%d разрешите вход только с сетей Cloudflare при политике deny", node.Name, port)
	}
	return nil
}
