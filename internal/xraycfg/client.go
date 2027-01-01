package xraycfg

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// Destination is an in-memory projection only. Never return account data,
// names, paths, certificate material or original JSON in a diagnostic.
type Destination struct {
	address, id, flow, network, security, sni, host, path, mode, effective string
	publicKey, shortID, service, authority, fingerprint                    string
	alpn                                                                   []string
	port                                                                   int
	multi, legacy, split                                                   bool
	mux                                                                    *XMUX
}

func (d Destination) MarshalJSON() ([]byte, error) { return nil, errors.New("private destination") }

// TransportFacts deliberately contains only enums, booleans and bounded
// numeric ranges. The browser does not need the identity of the subscriber.
type TransportFacts struct {
	Network   string `json:"network"`
	Security  string `json:"security"`
	Mode      string `json:"mode,omitempty"`
	Effective string `json:"effective,omitempty"`
	Legacy    bool   `json:"legacy,omitempty"`
	Vision    bool   `json:"vision,omitempty"`
	XMUX      *XMUX  `json:"xmux,omitempty"`
}

func (d Destination) Facts() TransportFacts {
	return TransportFacts{Network: d.network, Security: d.security, Mode: d.mode, Effective: d.effective, Legacy: d.legacy, Vision: d.flow == Vision, XMUX: d.mux}
}

type streamView struct {
	Network, Security string
	TLSSettings       struct {
		ServerName, Fingerprint string
		ALPN                    []string
		AllowInsecure           bool
	}
	RealitySettings struct {
		ServerName, PublicKey, Password, ShortID, Fingerprint string
	}
	XHTTPSettings, SplitHTTPSettings map[string]any
	WSSettings                       struct {
		Host, Path string
		Headers    struct{ Host string }
	}
	GRPCSettings struct {
		Authority, ServiceName string
		MultiMode              bool
	}
	HysteriaSettings struct {
		Version int
		Auth    string
	}
	Sockopt struct{ DialerProxy string }
}

// Project reads a single endpoint without passing the response to Xray.
// Callers compare the projection with a separately built, allowlisted probe.
func Project(out map[string]any) (Destination, error) {
	var zero Destination
	protocol, _ := out["protocol"].(string)
	settings, _ := out["settings"].(map[string]any)
	peer, err := Single(protocol, settings)
	if err != nil || (protocol != "vless" && protocol != "hysteria") || out["proxySettings"] != nil {
		return zero, errTransport
	}
	var d Destination
	d.address, _ = peer["address"].(string)
	d.port = Port(peer["port"])
	_, d.legacy = settings["vnext"]
	if d.address == "" || d.port == 0 {
		return zero, errTransport
	}
	raw, err := json.Marshal(out["streamSettings"])
	var ss streamView
	if err != nil || json.Unmarshal(raw, &ss) != nil || ss.Sockopt.DialerProxy != "" {
		return zero, errTransport
	}
	d.network, d.security = ss.Network, ss.Security
	switch d.network {
	case "tcp", "raw":
		d.network = "raw"
	case "xhttp", "splithttp":
		d.network = "xhttp"
	case "grpc", "ws", "hysteria":
	default:
		return zero, errTransport
	}
	switch d.security {
	case "tls":
		t := ss.TLSSettings
		if t.AllowInsecure {
			return zero, errTransport
		}
		d.sni, d.alpn, d.fingerprint = t.ServerName, t.ALPN, t.Fingerprint
	case "reality":
		r := ss.RealitySettings
		d.sni, d.fingerprint = r.ServerName, r.Fingerprint
		d.publicKey, d.shortID = r.PublicKey, r.ShortID
		if r.Password != "" {
			if d.publicKey != "" && d.publicKey != r.Password {
				return zero, errTransport
			}
			d.publicKey = r.Password
		}
		if d.publicKey == "" {
			return zero, errTransport
		}
	default:
		return zero, errTransport
	}
	if d.sni == "" {
		return zero, errTransport
	}
	if protocol == "hysteria" {
		d.id = ss.HysteriaSettings.Auth
		if d.network != "hysteria" || d.security != "tls" || ss.HysteriaSettings.Version != 2 || Port(peer["version"]) != 2 {
			return zero, errTransport
		}
	} else {
		d.id, _ = peer["id"].(string)
		var ok bool
		d.flow, ok = peer["flow"].(string)
		if (!ok && peer["flow"] != nil) || !ValidFlow(d.network, d.security, d.flow) || d.network == "hysteria" ||
			peer["encryption"] != "none" {
			return zero, errTransport
		}
	}
	if d.id == "" {
		return zero, errTransport
	}
	switch d.network {
	case "xhttp":
		x := ss.XHTTPSettings
		if x != nil && ss.SplitHTTPSettings != nil {
			return zero, errTransport
		}
		if x == nil {
			x = ss.SplitHTTPSettings
		}
		m, split, e := XHTTP(x)
		if e != nil {
			return zero, e
		}
		d.mux, d.split = &m, split
		for k, ptr := range map[string]*string{"mode": &d.mode, "host": &d.host, "path": &d.path} {
			if raw, found := x[k]; found {
				v, ok := raw.(string)
				if !ok {
					return zero, errTransport
				}
				*ptr = v
			}
		}
		if d.mode == "" {
			d.mode = "auto"
		}
		d.effective = ClientMode(d.mode, d.security, split)
		if d.effective == "" {
			return zero, errTransport
		}
	case "ws":
		d.host, d.path = ss.WSSettings.Host, ss.WSSettings.Path
		if v := ss.WSSettings.Headers.Host; v != "" {
			if d.host != "" && !strings.EqualFold(v, d.host) {
				return zero, errTransport
			}
			d.host = v
		}
	case "grpc":
		d.service, d.authority, d.multi = ss.GRPCSettings.ServiceName, ss.GRPCSettings.Authority, ss.GRPCSettings.MultiMode
	}
	if d.network == "xhttp" || d.network == "ws" {
		if d.path == "" {
			d.path = "/"
		}
		if d.host == "" {
			d.host = d.sni
		}
	}
	if !SupportsALPN(d.network, d.effective, d.alpn) {
		return zero, errTransport
	}
	return d, nil
}

func (d Destination) Differences(other Destination) []string {
	var out []string
	add := func(diff bool, key string) {
		if diff {
			out = append(out, key)
		}
	}
	add(!strings.EqualFold(d.address, other.address), "address")
	add(d.port != other.port, "port")
	add(d.id != other.id, "account_route")
	add(d.network != other.network, "network")
	add(d.security != other.security, "security")
	add(d.publicKey != other.publicKey || !strings.EqualFold(d.shortID, other.shortID), "reality")
	add(d.flow != other.flow, "vision")
	add(!strings.EqualFold(d.sni, other.sni), "sni")
	add(!strings.EqualFold(d.host, other.host), "host")
	add(d.path != other.path, "path")
	add(d.mode != other.mode || d.effective != other.effective || d.split != other.split, "mode")
	add(!slices.Equal(d.alpn, other.alpn), "alpn")
	add(d.fingerprint != other.fingerprint, "fingerprint")
	add(d.service != other.service || d.multi != other.multi || d.authority != other.authority, "grpc")
	add((d.mux == nil) != (other.mux == nil) || d.mux != nil && other.mux != nil && d.mux.Values != other.mux.Values, "xmux")
	return out
}
