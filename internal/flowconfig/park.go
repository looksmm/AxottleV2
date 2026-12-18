package flowconfig

import (
	"encoding/json"
	"net/netip"
	"regexp"
	"strings"
)

// Public endpoints only. Reject URL syntax, local network destinations and
// ambiguous numeric hostnames before they can reach a server configuration.
var dnsLabel = regexp.MustCompile("^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$")

func Endpoint(host string, port int) bool {
	if port < 1 || port > 65535 || len(host) > 253 {
		return false
	}
	if ip, e := netip.ParseAddr(host); e == nil {
		ip = ip.Unmap()
		return ip.Zone() == "" && ip.IsGlobalUnicast() && !ip.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
	}
	parts := strings.Split(strings.ToLower(host), ".")
	last := parts[len(parts)-1]
	if len(parts) < 2 || last == "local" || last == "localhost" || last == "internal" || strings.Trim(last, "0123456789") == "" {
		return false
	}
	for _, v := range parts {
		if !dnsLabel.MatchString(v) {
			return false
		}
	}
	return true
}

type Proxy struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"proxy_type"`
	Address     string `json:"address"`
	Port        int    `json:"port"`
	Group       string `json:"group_id,omitempty"`
	Enabled     bool   `json:"enabled"`
	Health      string `json:"health_status"`
	Credentials bool   `json:"has_credentials"`
	Secret      string `json:"-"`
	Version     string `json:"-"`
}
type HALink struct {
	ID         string `json:"id"`
	Instance   string `json:"instance_id"`
	Listener   string `json:"listener_id"`
	Bind       string `json:"bind_address"`
	Address    string `json:"address"`
	Advertise  string `json:"advertise_address"`
	Port       int    `json:"port"`
	ListenPort int    `json:"listen_port"`
	Shaping    struct {
		Upload   int64 `json:"upload_mbps"`
		Download int64 `json:"download_mbps"`
	} `json:"shaping"`
	Source string `json:"source_address"`
	Weight int    `json:"weight"`
	Backup bool   `json:"backup"`
	Max    int    `json:"max_connections"`
}
type HASpec struct {
	Instance *struct {
		Node      string   `json:"node_id"`
		Address   string   `json:"address"`
		Listeners []HALink `json:"listeners"`
	} `json:"instance"`
	Pool *struct {
		Members  []HALink `json:"members"`
		Balance  string   `json:"balance"`
		Interval int      `json:"check_interval_ms"`
		Fall     int      `json:"check_fall"`
		Rise     int      `json:"check_rise"`
	} `json:"pool"`
}
type HAResource struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Kind    string          `json:"kind"`
	Version int64           `json:"version"`
	Spec    json.RawMessage `json:"spec"`
}

// Listener resolves the same port and address aliases for the park and compiler.
func (s HASpec) Listener(id, nodeIP string) (HALink, bool) {
	if id == "" || s.Instance == nil {
		return HALink{}, false
	}
	for _, l := range s.Instance.Listeners {
		if l.ID != id {
			continue
		}
		if l.Port == 0 {
			l.Port = l.ListenPort
		}
		for _, address := range []string{l.Address, l.Advertise, s.Instance.Address, nodeIP} {
			if host := strings.TrimSpace(address); host != "" {
				l.Address = host
				break
			}
		}
		if l.Bind = strings.TrimSpace(l.Bind); l.Bind == "" {
			l.Bind = "0.0.0.0"
		}
		bind, err := netip.ParseAddr(l.Bind)
		if err != nil || bind.Zone() != "" || !Endpoint(l.Address, l.Port) {
			return HALink{}, false
		}
		if l.Source != "" {
			if ip, err := netip.ParseAddr(l.Source); err != nil || ip.Zone() != "" {
				return HALink{}, false
			}
		}
		return l, true
	}
	return HALink{}, false
}
