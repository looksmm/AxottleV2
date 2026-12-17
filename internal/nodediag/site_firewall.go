package nodediag

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

type siteRule struct {
	To, From, Action string
}
type siteUFW struct {
	Enabled  bool       `json:"enabled"`
	Incoming string     `json:"default_incoming"`
	Rules    []siteRule `json:"rules"`
}

// Only add an inbound allow for each confirmed DNS destination. A source
// restriction, deny, port range, application alias or unknown policy needs
// operator review. Never override it or broaden it to "Anywhere".
func (u siteUFW) missing(ips []netip.Addr) ([]netip.Addr, bool) {
	if !u.Enabled || u.Incoming != "deny" || len(u.Rules) == 0 {
		return nil, false
	}
	allowed := map[netip.Addr]bool{}
	for _, rule := range u.Rules {
		if strings.HasSuffix(rule.Action, " OUT") {
			continue
		}
		to := strings.Fields(strings.TrimSuffix(rule.To, " (v6)"))
		if len(to) < 1 || len(to) > 2 {
			return nil, false
		}
		field := to[len(to)-1]
		port, proto, _ := strings.Cut(field, "/")
		n, e := strconv.ParseUint(port, 10, 16)
		if e != nil || n == 0 {
			return nil, false
		}
		if n != 443 || proto == "udp" {
			continue
		}
		if (proto != "" && proto != "tcp") || rule.Action != "ALLOW IN" || strings.TrimSuffix(rule.From, " (v6)") != "Anywhere" {
			return nil, false
		}
		var dest netip.Addr
		if len(to) == 2 {
			dest, e = netip.ParseAddr(to[0])
			if e != nil || dest.Zone() != "" || dest.Is4In6() {
				return nil, false
			}
		}
		for _, ip := range ips {
			if dest == ip || !dest.IsValid() && ip.Is6() == (strings.HasSuffix(rule.To, " (v6)") || strings.HasSuffix(rule.From, " (v6)")) {
				allowed[ip] = true
			}
		}
	}
	var missing []netip.Addr
	for _, ip := range ips {
		if !publicNodeIP(ip) {
			return nil, false
		}
		if !allowed[ip] {
			missing = append(missing, ip)
		}
	}
	return missing, true
}

func (s siteDeployment) managedSiteFirewall() bool {
	d := s.Deployment
	return s.Validation.SiteFirewall && d.Enabled && !d.Metadata.LocalTLS && d.Metadata.Kind == "decoy.install" && d.Metadata.Status == "succeeded" && d.Metadata.Version != "" && len(d.Metadata.NativeIndex) == sha256.Size*2
}

// An existing public listener may have been set up by an earlier release.
// Only accept the exact generated public vhost, never an edited, staged or
// loopback-only one. The listener and the active deployment are checked again.
func generatedPublicSite(t publicationTask, s siteDeployment, ips []netip.Addr) bool {
	d := s.Deployment
	r := t.Result
	if r.Path != siteConfigPath(d.Domain) || fmt.Sprintf("%x", sha256.Sum256([]byte(r.Content))) != r.Revision {
		return false
	}
	for _, ip := range []string{"127.0.0.1", "127.0.0.2"} {
		plain := fmt.Sprintf("server {\n    listen %s:8080;\n    server_name %s;\n    root %s;\n    index index.html;\n    location / { try_files $uri $uri/ /index.html =404; }\n}\n", ip, d.Domain, d.Root)
		if want, ok := SiteHTTPSConfig(plain, d.Domain, d.Root, ips, r.HTTP4, r.HTTP6); ok && r.Content == want {
			return true
		}
	}
	return false
}

func siteConfigPath(domain string) string {
	return "/etc/nginx/conf.d/axottle-decoy-domain-" + strings.ReplaceAll(domain, ".", "-") + ".conf"
}
func (p publisher) siteListener(r *http.Request, node string) (target, bool) {
	t, ok := p.agent(r, node, "listener.inspect", map[string]any{"targets": []map[string]any{{"port": 443, "protocol": "tcp"}}})
	if !ok || len(t.Result.Targets) != 1 {
		return target{}, false
	}
	x := t.Result.Targets[0]
	return x, x.Protocol == "tcp" && x.Port == 443 && x.Supported && x.Free != nil
}
func (x target) nginxOn(ips []netip.Addr) bool {
	if x.Free == nil || *x.Free || len(x.Sockets) == 0 {
		return false
	}
	for _, ip := range ips {
		found := false
		for _, s := range x.Sockets {
			if s.Address != netip.AddrPortFrom(ip, 443).String() {
				continue
			}
			if len(s.Owners) == 0 {
				return false
			}
			for _, o := range s.Owners {
				if o.Process != "nginx" || o.PID <= 0 {
					return false
				}
			}
			found = true
		}
		if !found {
			return false
		}
	}
	return true
}

func (p publisher) openSiteHTTPS(r *http.Request, node string, s siteDeployment, ips []netip.Addr) string {
	if !s.managedSiteFirewall() || len(ips) == 0 {
		return "firewall_unconfirmed"
	}
	read := func() (siteUFW, bool) {
		t, ok := p.agent(r, node, "ufw.status", map[string]any{"reason": "site_publish"})
		return t.Result.siteUFW, ok
	}
	u, ok := read()
	if !ok {
		return "firewall_unconfirmed"
	}
	if !u.Enabled {
		return ""
	}
	missing, safe := u.missing(ips)
	if !safe {
		return "firewall_review"
	}
	if len(missing) == 0 {
		return ""
	}
	var flows flowOccupancy
	if p.read(r, "/api/v1/connection-units/node-occupancies", &flows) != 200 || flows.Occupancies == nil {
		return "flow_unknown"
	}
	if len(flows.Occupancies[node]) != 0 {
		return "flow_owns_node"
	}
	d := s.Deployment
	t, ok := p.agent(r, node, "webserver.config", map[string]any{"service": "nginx.service", "path": siteConfigPath(d.Domain), "action": "read"})
	if !ok || !generatedPublicSite(t, s, ips) {
		return "config_unrecognized"
	}
	listener, ok := p.siteListener(r, node)
	if !ok || !listener.nginxOn(ips) {
		return "listener_unknown"
	}
	for _, ip := range missing {
		var current siteDeployment
		if p.read(r, "/api/v1/nodes/"+node+"/selfsteal", &current) != 200 || current != s {
			return "deployment_changed"
		}
		u, ok = read()
		if !ok {
			return "firewall_unconfirmed"
		}
		next, safe := u.missing(ips)
		if !safe {
			return "firewall_review"
		}
		if !slices.Contains(next, ip) {
			continue
		}
		applied, ok := p.agent(r, node, "ufw.apply_rule", map[string]any{"action": "allow_port", "direction": "in", "confirmed": true, "port": 443, "protocol": "tcp", "destination": ip.String()})
		if !ok || !applied.Result.Applied {
			return "firewall_unconfirmed"
		}
	}
	u, ok = read()
	left, safe := u.missing(ips)
	if !ok || !safe || len(left) != 0 {
		return "firewall_unconfirmed"
	}
	return ""
}
