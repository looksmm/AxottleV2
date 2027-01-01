// Package flowprobe checks the managed VLESS and Hysteria2 entries of applied flows, without
// importing executable routing, DNS, or arbitrary outbounds from a subscription.
package flowprobe

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/pointjson"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2/internal/xraycfg"
)

type getFunc func(context.Context, string, any) error

type host struct {
	ALPN                                                                                     json.RawMessage
	VerifyPeerCertByName                                                                     string
	AllowInsecure                                                                            bool
	XHTTPExtra                                                                               json.RawMessage `json:"xhttpExtraParams"`
	UUID, Remark, Address, Host, SNI, Path, Fingerprint, SecurityLayer, XrayJSONTemplateUUID string
	IsHidden, IsDisabled, OverrideSniFromAddress, KeepSniBlank                               bool
	Port, VlessRouteID                                                                       int
	Inbound                                                                                  struct{ ConfigProfileUUID, ConfigProfileInboundUUID string }
}
type ref struct{ UUID, Tag string }
type stream struct {
	WSSettings        flowconfig.WebSocket
	Security, Network string
	RealitySettings   struct {
		PrivateKey            string
		ServerNames, ShortIDs []string
		Target, Dest          json.RawMessage
	}
	HysteriaSettings struct{ Version int }
	TLSSettings      struct {
		ServerName string
		MinVersion string
		ALPN       []string
	}
	XHTTPSettings struct{ Mode, Path, Host string }
	GRPCSettings  struct {
		ServiceName, Authority string
		MultiMode              bool
	}
}
type profile struct {
	UUID     string
	Inbounds []ref
	Config   struct {
		Inbounds []struct {
			Tag, Protocol, Listen string
			StreamSettings        stream
			Port                  int
			Settings              struct {
				Decryption string
				Flow       *string
				Version    int
			}
		}
	}
}
type catalog struct {
	get      getFunc
	user     string
	hosts    []host
	allowed  map[string]bool
	profiles map[string]profile
}
type route struct {
	cdnPath  string
	ws       *wsCheck
	inbound  string
	node     string
	name     string
	outbound map[string]any
	address  string
	problem  string
}
type plan struct {
	routes []route
	direct int
}

var uuid = regexp.MustCompile("(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var suffix = regexp.MustCompile("^[a-zA-Z0-9_-]{1,60}$")

func openCatalog(ctx context.Context, f flow, token string) (*catalog, string) {
	c := &catalog{get: pointjson.ReadOnly(f.base, token), allowed: map[string]bool{}, profiles: map[string]profile{}}
	var user struct {
		Username, ShortUUID, VlessUUID, Status string
		ExpireAt                               time.Time
		ActiveInternalSquads                   []ref
	}
	if !uuid.MatchString(f.squad) || !suffix.MatchString(f.username) || f.short == "" || c.get(ctx, "/users/by-username/"+url.PathEscape(f.username), &user) != nil {
		return nil, "user_lookup"
	}
	if user.Username != f.username || user.ShortUUID != f.short || !uuid.MatchString(user.VlessUUID) || user.Status != "ACTIVE" || !user.ExpireAt.After(time.Now()) || !slices.ContainsFunc(user.ActiveInternalSquads, func(r ref) bool { return r.UUID == f.squad }) {
		return nil, "service_account"
	}
	var sq struct {
		UUID, Name string
		Inbounds   []ref
	}
	if c.get(ctx, "/internal-squads/"+f.squad, &sq) != nil || sq.UUID != f.squad || sq.Name != f.squadName {
		return nil, "squad_lookup"
	}
	for _, in := range sq.Inbounds {
		if uuid.MatchString(in.UUID) {
			c.allowed[in.UUID] = true
		}
	}
	if c.get(ctx, "/hosts", &c.hosts) != nil {
		return nil, "hosts_lookup"
	}
	c.user = user.VlessUUID
	return c, ""
}

// Remnawave's setVlessRouteForUuid replaces the third UUID group (16 bits).
func routeUser(id string, n int) string {
	if !uuid.MatchString(id) || n < 0 || n > 65535 {
		return ""
	}
	if n == 0 {
		return id
	}
	return id[:14] + fmt.Sprintf("%04x", n) + id[18:]
}

func first(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func (c *catalog) dial(ctx context.Context, h host, name string) route {
	skip := func(reason string) route { return route{name: name, problem: reason} }
	if h.IsDisabled {
		return skip("disabled")
	}
	pid, iid := h.Inbound.ConfigProfileUUID, h.Inbound.ConfigProfileInboundUUID
	if !c.allowed[iid] || !uuid.MatchString(pid) {
		return skip("no_access")
	}
	if _, ok := c.profiles[pid]; !ok {
		var p profile
		if c.get(ctx, "/config-profiles/"+pid, &p) != nil || p.UUID != pid {
			return skip("profile_lookup")
		}
		c.profiles[pid] = p
	}
	p := c.profiles[pid]
	var tag string
	for _, in := range p.Inbounds {
		if in.UUID == iid {
			if tag != "" || in.Tag == "" {
				return skip("entry_changed")
			}
			tag = in.Tag
		}
	}
	count := 0
	for _, in := range p.Config.Inbounds {
		if in.Tag == tag {
			count++
		}
	}
	if count > 1 {
		return skip("entry_changed")
	}
	for _, in := range p.Config.Inbounds {
		if tag == "" || in.Tag != tag {
			continue
		}
		s := in.StreamSettings
		r := s.RealitySettings
		id := routeUser(c.user, h.VlessRouteID)
		if in.Settings.Flow != nil && !xraycfg.ValidFlow(s.Network, s.Security, *in.Settings.Flow) {
			return skip("unsupported")
		}
		if h.AllowInsecure || !hostTransport(h, s) {
			return skip("entry_changed")
		}
		if in.Protocol == "hysteria" {
			if id == "" || h.VlessRouteID != 0 || h.Port < 1 || h.Port > 65535 || in.Port != h.Port || s.Network != "hysteria" || s.Security != "tls" || s.HysteriaSettings.Version != 2 || in.Settings.Version != 2 || !slices.Contains(s.TLSSettings.ALPN, "h3") || h.SecurityLayer != "DEFAULT" || h.KeepSniBlank || h.OverrideSniFromAddress || !strings.EqualFold(h.Address, s.TLSSettings.ServerName) || !strings.EqualFold(h.Address, first(h.SNI, s.TLSSettings.ServerName)) {
				return skip("unsupported")
			}
			// Remnawave resolves an unset client TLS fingerprint to chrome
			// even on Hysteria2. Match the wire field without copying inbound
			// certificates or changing QUIC's required h3 ALPN.
			tls := map[string]any{"serverName": h.Address, "alpn": []string{"h3"}, "minVersion": "1.3", "fingerprint": first(h.Fingerprint, "chrome")}
			return route{inbound: iid, name: name, address: h.Address, outbound: map[string]any{
				"protocol": "hysteria", "settings": map[string]any{"port": h.Port, "version": 2},
				"streamSettings": map[string]any{"network": "hysteria", "security": "tls", "tlsSettings": tls, "hysteriaSettings": map[string]any{"version": 2, "auth": id}},
			}}
		}
		if h.SecurityLayer == "TLS" && in.Listen == "127.0.0.1" && in.Port == flowconfig.YandexPort && s.Security == "none" && s.Network == "xhttp" {
			return yandexRoute(id, iid, name, h, s, in.Protocol, in.Settings.Decryption)
		}
		if id == "" || h.Port < 1 || h.Port > 65535 || in.Protocol != "vless" || in.Settings.Decryption != "none" || h.SecurityLayer != "DEFAULT" || h.KeepSniBlank || h.OverrideSniFromAddress {
			return skip("unsupported")
		}
		if s.Network == "ws" {
			return wsRoute(id, iid, name, h, s)
		}
		if !slices.Contains([]string{"xhttp", "raw", "tcp", "grpc"}, s.Network) {
			return skip("unsupported")
		}
		clientFlow := ""
		ss := map[string]any{"network": s.Network, "security": s.Security}
		switch s.Security {
		case "tls":
			tls, ok := directTLSSettings(h, s, in.Port)
			if !ok {
				return skip("entry_changed")
			}
			ss["tlsSettings"] = tls
		case "reality":
			raw, err := base64.RawURLEncoding.DecodeString(r.PrivateKey)
			if err != nil {
				return skip("reality")
			}
			key, err := ecdh.X25519().NewPrivateKey(raw)
			if err != nil || len(r.ShortIDs) == 0 || len(r.ServerNames) == 0 ||
				(h.SNI != "" && !slices.ContainsFunc(r.ServerNames, func(name string) bool { return strings.EqualFold(name, h.SNI) })) {
				return skip("reality")
			}
			sid := r.ShortIDs[0]
			if b, err := hex.DecodeString(sid); err != nil || len(b) > 8 {
				return skip("reality")
			}
			public := base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
			ss["realitySettings"] = map[string]string{"serverName": first(h.SNI, r.ServerNames[0]), "fingerprint": first(h.Fingerprint, "chrome"), "publicKey": public, "shortId": sid}
		default:
			return skip("unsupported")
		}
		switch s.Network {
		case "raw", "tcp":
			ss["network"] = "raw"
			switch flow := in.Settings.Flow; {
			case flow == nil || *flow == "xtls-rprx-vision":
				clientFlow = "xtls-rprx-vision"
			case *flow != "":
				return skip("unsupported")
			}
		case "grpc":
			g := s.GRPCSettings
			ss["grpcSettings"] = map[string]any{"serviceName": g.ServiceName, "authority": g.Authority, "multiMode": g.MultiMode}
		case "xhttp":
			ss["xhttpSettings"] = probeXHTTP(h, s)
		}
		return route{inbound: iid, name: name, address: h.Address, outbound: map[string]any{
			"protocol":       "vless",
			"settings":       xraycfg.VLESS("", h.Port, id, clientFlow),
			"streamSettings": ss,
		}}
	}
	return skip("inbound_missing")
}

// Do not treat a conflicting Host override as a successful server probe.
func hostTransport(h host, s stream) bool {
	var alpn []string
	if len(h.ALPN) > 0 && json.Unmarshal(h.ALPN, &alpn) != nil {
		var raw string
		if json.Unmarshal(h.ALPN, &raw) != nil {
			return false
		}
		if raw != "" {
			alpn = strings.Split(raw, ",")
		}
	}
	mode := ""
	if s.Network == "xhttp" {
		x := s.XHTTPSettings
		mode = xraycfg.ClientMode(x.Mode, s.Security, false)
		if !xraycfg.AcceptsMode(x.Mode, mode) || h.Path != "" && h.Path != first(x.Path, "/") ||
			x.Host != "" && h.Host != "" && !strings.EqualFold(x.Host, h.Host) {
			return false
		}
	}
	if s.Security == "tls" && !xraycfg.SupportsALPN(s.Network, mode, s.TLSSettings.ALPN) {
		return false
	}
	if len(alpn) == 0 {
		return true
	}
	if !xraycfg.SupportsALPN(s.Network, mode, alpn) {
		return false
	}
	// Match the protocol the synthetic client actually offers. Merely
	// sharing *some* ALPN can mask a Host that only uses HTTP/1.1 when the
	// managed direct or CDN probe always tests h2.
	if s.Security == "tls" || h.SecurityLayer == "TLS" {
		protocol := "h2"
		switch s.Network {
		case "ws":
			protocol = "http/1.1"
		case "hysteria":
			protocol = "h3"
		}
		return slices.Contains(alpn, protocol) &&
			(s.Security != "tls" || len(s.TLSSettings.ALPN) == 0 || slices.Contains(s.TLSSettings.ALPN, protocol))
	}
	return true
}

// Direct TLS terminates on the managed entry. Bind the probe to the
// published address and port and keep certificate verification enabled.
func directTLSSettings(h host, s stream, port int) (map[string]any, bool) {
	tls := s.TLSSettings
	if port != h.Port || !flowconfig.WebDomain(strings.ToLower(h.Address)) ||
		!strings.EqualFold(tls.ServerName, h.Address) || !slices.Contains(tls.ALPN, "h2") ||
		(h.SNI != "" && !strings.EqualFold(h.SNI, h.Address)) || h.AllowInsecure ||
		(h.VerifyPeerCertByName != "" && !strings.EqualFold(h.VerifyPeerCertByName, h.Address)) {
		return nil, false
	}
	minTLS, fingerprint := first(tls.MinVersion, "1.2"), "chrome"
	if s.Network == "xhttp" {
		x := s.XHTTPSettings
		if !strings.EqualFold(x.Host, h.Address) || (h.Path != "" && h.Path != x.Path) ||
			!flowconfig.DirectXHTTP(h.Address, h.Host, h.SNI, x.Path, x.Mode) {
			return nil, false
		}
		minTLS, fingerprint = first(tls.MinVersion, flowconfig.DirectXHTTPMinTLS), "firefox"
	}
	if minTLS != "1.2" && minTLS != "1.3" {
		return nil, false
	}
	return map[string]any{"serverName": h.Address, "alpn": []string{"h2"}, "minVersion": minTLS, "fingerprint": first(h.Fingerprint, fingerprint)}, true
}

func probeXHTTP(h host, s stream) map[string]any {
	x := s.XHTTPSettings
	// Whitelist transport fields. In particular do not inherit sockopt,
	// downloadSettings, DNS, local listeners or proxy chaining.
	xs := map[string]any{"mode": first(x.Mode, "auto"), "host": first(h.Host, x.Host), "path": first(h.Path, x.Path)}
	var extra map[string]any
	if json.Unmarshal(h.XHTTPExtra, &extra) == nil {
		safe := map[string]any{}
		for _, k := range []string{"xPaddingBytes", "xmux"} {
			if v, ok := extra[k]; ok {
				safe[k] = v
			}
		}
		if v, err := flowconfig.ParseXHTTPExtra(safe); err == nil {
			if opts := v.Extra(nil); opts != nil {
				xs["extra"] = opts
			}
		}
	}
	return xs
}

func (r route) directVLESSTLS() bool {
	ss, _ := r.outbound["streamSettings"].(map[string]any)
	return r.cdnPath == "" && r.ws == nil && r.outbound["protocol"] == "vless" && ss["security"] == "tls"
}

func (c *catalog) relay(ctx context.Context, f flow, main, h host, name string) route {
	changed := route{name: name, problem: "entry_changed"}
	if main.VlessRouteID == 0 && h.VlessRouteID == 0 && h.Address == main.Address && h.Port == main.Port && h.Inbound == main.Inbound {
		if r := c.dial(ctx, h, name); r.outbound["protocol"] == "hysteria" {
			return r
		}
	}
	if h.VlessRouteID <= 0 || h.VlessRouteID > 65535 {
		return changed
	}
	if h.Address == main.Address && h.Port == main.Port && h.Inbound == main.Inbound {
		return c.dial(ctx, h, name)
	}
	return c.bound(ctx, f.entries, h, name)
}

func (c *catalog) bound(ctx context.Context, entries []entryBinding, h host, name string) route {
	changed := route{name: name, problem: "entry_changed"}
	for _, entry := range entries {
		if h.Address != entry.address || h.Port != entry.port || h.Inbound.ConfigProfileUUID != entry.profile {
			continue
		}
		// dial builds a config only. Verify the applied tag before passing it
		// to the Xray worker, even if the account has other inbounds enabled.
		r := c.dial(ctx, h, name)
		r.node = entry.node
		if r.problem != "" {
			return r
		}
		if slices.Contains(c.profiles[entry.profile].Inbounds, ref{UUID: h.Inbound.ConfigProfileInboundUUID, Tag: entry.tag}) {
			return r
		}
	}
	return changed
}

// Follow only builder-owned selectors of this flow's bound template.
// Direct exits must match the applied client tag and external port, never
// an arbitrary hidden host or the private port behind the REALITY listener.
func (c *catalog) selectRoutes(ctx context.Context, f flow) plan {
	bad := func(reason string) plan { return plan{routes: []route{{name: "entry", problem: reason}}} }
	var main host
	for _, h := range c.hosts {
		if h.UUID == f.host && !h.IsHidden {
			main = h
		}
	}
	if main.UUID == "" || main.Inbound.ConfigProfileInboundUUID != f.inbound || main.Inbound.ConfigProfileUUID != f.profile || main.Address != f.address || main.Port != f.port {
		return bad("entry_changed")
	}
	carrier := c.dial(ctx, main, "entry")
	result := plan{routes: []route{carrier}}
	if result.routes[0].problem != "" {
		return result
	}
	var doc struct {
		UUID, TemplateType string
		TemplateJSON       *struct {
			Remnawave struct {
				InjectHosts []struct {
					Selector struct{ Type, Pattern string }
				}
			}
		}
	}
	t := main.XrayJSONTemplateUUID
	templateFailure := func(code string) plan {
		result.routes = append(result.routes, route{name: "template", problem: code})
		return result
	}
	if t == "" {
		return templateFailure("template_missing")
	}
	if !uuid.MatchString(t) {
		return templateFailure("template_id")
	}
	if err := c.get(ctx, "/subscription-templates/"+t, &doc); err != nil {
		var timeout interface{ Timeout() bool }
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
			return templateFailure("template_timeout")
		}
		return templateFailure("template_lookup")
	}
	if doc.UUID != t {
		return templateFailure("template_mismatch")
	}
	if doc.TemplateType != "XRAY_JSON" || doc.TemplateJSON == nil {
		return templateFailure("template_format")
	}
	prefix := "axo_" + strings.ToLower(f.id[:min(len(f.id), 8)]) + "_"
	selected := map[string]bool{}
	for _, i := range doc.TemplateJSON.Remnawave.InjectHosts {
		if i.Selector.Type == "remarkRegex" {
			selected[i.Selector.Pattern] = true
		}
	}
	for _, part := range []string{"r_", "ai_r_", "d_", "ai_d_"} {
		pattern := prefix + part
		if !selected["^"+pattern] {
			continue
		}
		count := 0
		for _, h := range c.hosts {
			tail, match := strings.CutPrefix(h.Remark, pattern)
			if !match || !h.IsHidden || !suffix.MatchString(tail) {
				continue
			}
			count++
			name := part + tail
			if strings.HasSuffix(part, "d_") {
				result.direct++
				r := route{name: name, problem: "entry_changed"}
				if h.VlessRouteID == 0 {
					r = c.bound(ctx, f.exits, h, name)
				}
				result.routes = append(result.routes, r)
			} else {
				relay := c.relay(ctx, f, main, h, name)
				// Do not count the public host twice when it is also injected.
				sameWS := carrier.ws != nil && relay.ws != nil && *relay.ws == *carrier.ws
				sameCDN := carrier.cdnPath != "" && carrier.cdnPath == relay.cdnPath && reflect.DeepEqual(carrier.outbound, relay.outbound)
				sameTLS := carrier.directVLESSTLS() && relay.directVLESSTLS() && reflect.DeepEqual(carrier.outbound, relay.outbound)
				if (sameWS || sameCDN || sameTLS) && h.Inbound == main.Inbound &&
					h.VlessRouteID == main.VlessRouteID && relay.address == carrier.address &&
					result.routes[0].name == "entry" {
					relay.node = f.node
					result.routes[0] = relay
				} else {
					result.routes = append(result.routes, relay)
				}
			}
			if len(result.routes) > 32 {
				return bad("too_many")
			}
		}
		if count == 0 {
			result.routes = append(result.routes, route{name: part, problem: "route_missing"})
		}
	}
	return result
}
