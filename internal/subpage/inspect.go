package subpage

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2/internal/geoassets"
	"github.com/looksmm/AxottleV2/internal/remnapage"

	"github.com/looksmm/AxottleV2/internal/xraycfg"
)

// The public client has no cookies, API credentials, proxies or redirect
// handling. Resolve and dial the same validated public IP for each request.
var publicCheck = &http.Client{
	Timeout:       7 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport:     &http.Transport{DialContext: geoassets.DialSubscription, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10},
}

type Inspection struct {
	Domain      string                     `json:"domain"`
	Prefix      string                     `json:"prefix"`
	Checked     int64                      `json:"checked"`
	Settings    remnapage.DeliverySettings `json:"settings"`
	Gateway     *bool                      `json:"gateway,omitempty"`
	Certificate *time.Time                 `json:"certificate,omitempty"`
	Probe       string                     `json:"probe"`
	Status      string                     `json:"status,omitempty"`
	Public      *Responses                 `json:"public,omitempty"`
	Direct      *Responses                 `json:"direct,omitempty"`
}

type Responses struct {
	Browser string `json:"browser"`
	Client  string `json:"client"`
}

// ProbeAssignment is read only from the encrypted store. The host inventory
// has priority and does not require the opt-in tag used by the panel.
type ProbeAssignment struct {
	Username string
	Identity string
}

func (s Server) InventoryProbe(partner string) string {
	if partner == "" {
		return s.ProbeUser
	}
	if s.PartnerProbes != nil {
		return (*s.PartnerProbes)[partner]
	}
	return ""
}

func (s Server) ProbeBase() string {
	base := "https://" + s.Domain + "/"
	if s.Prefix != "" {
		base += s.Prefix + "/"
	}
	return base
}

func ValidProbeName(name string) bool { return probeUser.MatchString(name) }

func (s Server) Inspect(ctx context.Context, c remnapage.Client, partner, squad, page string, gateway *bool, allowProbe bool) Inspection {
	return s.InspectWithProbe(ctx, c, partner, squad, page, gateway, allowProbe, nil, nil)
}

// A partner domain must also be claimed and serve the current squad's challenge.
func (s Server) InspectWithProbe(ctx context.Context, c remnapage.Client, partner, squad, page string, gateway *bool, allowProbe bool, assigned *ProbeAssignment, current func() bool) Inspection {
	d := Inspection{Domain: s.Domain, Prefix: s.Prefix, Probe: "unset", Gateway: gateway}
	user := s.InventoryProbe(partner)
	if partner != "" {
		d.Domain, d.Prefix = partner, ""
	}
	if user != "" || s.CheckOnly {
		assigned = nil
	}
	if assigned != nil {
		user = assigned.Username
	}
	if deliveryDomain(d.Domain) {
		publicResponse(ctx, "https://"+d.Domain+"/", "HEAD", "", &d)
	}
	d.Settings = c.Delivery(ctx, squad, page)
	if current == nil {
		current = func() bool { return true }
	}
	if user != "" && allowProbe {
		d.Probe = "unverified"
		if s.valid() && current() && (partner == "" && squad == "" || partner != "" && squad != "" && gateway != nil && *gateway) {
			base := s.ProbeBase()
			var short, status string
			if assigned != nil {
				short, status = c.PinnedProbe(ctx, user, squad, base, assigned.Identity)
			} else {
				short, status = c.ProbeAccount(ctx, user, squad, base)
			}
			if short != "" && current() {
				d.Status, d.Probe = status, "checked"
				link := base + short
				if partner != "" {
					d.Direct = responses(ctx, link, &d)
					link = "https://" + partner + "/" + short
				}
				if partner == "" || current() {
					d.Public = responses(ctx, link, &d)
				}
			}
		}
	} else if !allowProbe {
		d.Probe = "denied"
	}
	d.Checked = time.Now().Unix()
	return d
}

func responses(ctx context.Context, link string, d *Inspection) *Responses {
	return &Responses{Browser: publicResponse(ctx, link, "GET", "Mozilla/5.0", d), Client: publicResponse(ctx, link, "GET", "Happ/1.0/android", d)}
}

func publicResponse(ctx context.Context, link, method, agent string, d *Inspection) string {
	req, err := http.NewRequestWithContext(ctx, method, link, nil)
	if err != nil {
		return "error"
	}
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("User-Agent", agent)
	browser := agent == "Mozilla/5.0"
	if browser {
		req.Header.Set("Accept", "text/html")
	} else {
		req.Header.Set("Accept", "*/*")
	}
	res, err := publicCheck.Do(req)
	if err != nil {
		return "error"
	}
	defer res.Body.Close()
	if req.URL.Host == d.Domain && res.TLS != nil && len(res.TLS.PeerCertificates) > 0 {
		until := res.TLS.PeerCertificates[0].NotAfter.UTC()
		d.Certificate = &until
	}
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return "redirect"
	}
	if res.StatusCode != 200 {
		return "error"
	}
	for _, key := range []string{"Location", "Profile-Web-Page-Url", "Support-Url"} {
		for _, raw := range res.Header.Values(key) {
			u, e := url.Parse(raw)
			if e != nil || u.Scheme != "https" || u.User != nil || !deliveryDomain(u.Hostname()) || u.Port() != "" && u.Port() != "443" ||
				key != "Support-Url" && !strings.EqualFold(u.Hostname(), req.URL.Hostname()) {
				return "headers"
			}
		}
	}
	body, e := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
	if e != nil || len(body) == 0 || len(body) > 2<<20 {
		return "error"
	}
	if browser {
		if strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "text/html") &&
			strings.Contains(strings.ToLower(string(body)), "<html") {
			return browserContent(string(body), req.URL.Path, d.Status)
		}
		return "unknown"
	}
	return clientContent(body, d.Status, d.Settings.Messages(d.Status))
}

// Do not treat a generic HTML placeholder as proof of synchronization.
// Read the same fields as horizon/web/{public,franchise}.js, then discard
// the document. No scripts, assets or session cookies are replayed.
func browserContent(body, path, status string) string {
	var actual string
	if _, rest, found := strings.Cut(body, `data-panel="`); found {
		encoded, _, closed := strings.Cut(rest, `"`)
		raw, err := base64.StdEncoding.DecodeString(encoded)
		var data struct {
			Response struct {
				IsFound bool
				User    struct{ ShortUUID, UserStatus string }
			}
		}
		if !closed || err != nil || json.Unmarshal(raw, &data) != nil || !data.Response.IsFound ||
			!strings.HasSuffix(path, "/"+data.Response.User.ShortUUID) {
			return "mismatch"
		}
		actual = data.Response.User.UserStatus
	} else if _, rest, found := strings.Cut(body, `id="account-data">`); found {
		payload, _, closed := strings.Cut(rest, "</script>")
		var account struct {
			Status  string
			Preview bool
		}
		if !closed || json.Unmarshal([]byte(payload), &account) != nil || account.Preview {
			return "mismatch"
		}
		actual = account.Status
	}
	if actual == "" {
		return "html"
	}
	if actual != status {
		return "mismatch"
	}
	return "matched"
}

// Recognize Remnawave's placeholder endpoint in URI lists and Xray profiles.
// Do not mark an unrecognized client format or templated remark as verified.
func clientContent(body []byte, status string, messages []string) string {
	raw := strings.TrimSpace(string(body))
	if b, e := base64.StdEncoding.DecodeString(raw); e == nil {
		raw = string(b)
	} else if b, e := base64.RawStdEncoding.DecodeString(raw); e == nil {
		raw = string(b)
	}
	var profiles []struct {
		Remarks   string
		Outbounds []struct {
			Protocol string
			Settings map[string]any
		}
	}
	var remarks []string
	// A single remaining endpoint matters after expiration. For active
	// accounts, check the full profile before marking delivery successful.
	var endpoints, unknown bool
	observe := func(host string, port int, label string, vless bool) {
		switch ip, err := netip.ParseAddr(host); {
		case vless && host == "0.0.0.0" && port == 1:
			remarks = append(remarks, label)
		case port < 1 || port > 65535 || host == "" || strings.ContainsAny(host, " \t\r\n/") ||
			err == nil && ip.Unmap().IsUnspecified():
			unknown = true
		default:
			endpoints = true
		}
	}
	if strings.HasPrefix(raw, "{") {
		raw = "[" + raw + "]"
	}
	if json.Unmarshal([]byte(raw), &profiles) == nil {
		for _, profile := range profiles {
			found := false
			for _, out := range profile.Outbounds {
				// The native Xray JSON generator uses a distinct settings
				// shape per protocol. DNS and local routes are not nodes.
				settings := out.Settings
				protocol := out.Protocol
				switch protocol {
				case "blackhole", "freedom", "dns", "loopback":
					continue
				case "": // A legacy notice may have vnext without protocol.
					if _, ok := settings["vnext"]; !ok {
						unknown = true
						continue
					}
					protocol = "vless"
				case "vless", "trojan", "shadowsocks", "hysteria":
				default:
					unknown = true
					continue
				}
				// For a malformed or mixed layout never certify active delivery.
				// Still flag any remaining live address in an expired account.
				check := func(m map[string]any) {
					found = true
					host, _ := m["address"].(string)
					observe(host, xraycfg.Port(m["port"]), profile.Remarks, protocol == "vless")
				}
				peer, err := xraycfg.Single(protocol, settings)
				if err == nil {
					check(peer)
					continue
				}
				unknown = true
				if _, ok := settings["address"]; ok {
					check(settings)
				}
				for _, field := range []string{"vnext", "servers"} {
					list, _ := settings[field].([]any)
					for _, item := range list {
						m, _ := item.(map[string]any)
						check(m)
					}
				}
			}
			if !found {
				unknown = true
			}
		}
	} else {
		for line := range strings.SplitSeq(raw, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			u, e := url.Parse(line)
			if e != nil || u.User == nil || u.User.Username() == "" {
				unknown = true
				continue
			}
			switch u.Scheme {
			case "vless", "ss", "trojan", "hysteria2":
			default:
				unknown = true
				continue
			}
			port, err := strconv.ParseUint(u.Port(), 10, 16)
			if err != nil {
				unknown = true
				continue
			}
			observe(u.Hostname(), int(port), u.Fragment, u.Scheme == "vless")
		}
	}
	if endpoints && (status != "ACTIVE" || !unknown && len(remarks) == 0) {
		return "endpoints"
	}
	if unknown || endpoints || len(remarks) == 0 {
		return "unknown"
	}
	if status == "ACTIVE" || len(remarks) != len(messages) {
		return "placeholder"
	}
	for i, value := range messages {
		if remarks[i] != value {
			return "placeholder"
		}
	}
	return "remarks"
}
