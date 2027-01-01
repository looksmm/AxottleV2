package xraycfg

import (
	"errors"
	"slices"
	"strings"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
)

var errTransport = errors.New("несовместимые настройки транспорта Xray")

// XMUX describes what the Xray parser reads, not negotiated connection counts.
// With all six fields zero, limits depend on the *client* build. Do not copy
// the server's defaults to a subscriber whose core version is not known.
type XMUX struct {
	Source   string           `json:"source"`
	Shadowed bool             `json:"shadowed,omitempty"`
	Defaults bool             `json:"defaults"`
	Values   flowconfig.XHTTP `json:"values"`
}

// XHTTP follows infra/conf/transport_method.go. Even an empty extra replaces
// the entire advanced section. The outer mode, path and host still win.
func XHTTP(settings map[string]any) (XMUX, bool, error) {
	if settings == nil {
		return XMUX{}, false, errTransport
	}
	options := settings
	source := "settings"
	shadowed := false
	if raw, present := settings["extra"]; present {
		var ok bool
		options, ok = raw.(map[string]any)
		if !ok && raw != nil {
			return XMUX{}, false, errTransport
		}
		source = "extra"
		_, shadowed = settings["xmux"]
	}
	download := options["downloadSettings"] != nil
	var mux flowconfig.XHTTP
	if raw, explicit := options["xmux"]; explicit && raw != nil {
		var err error
		mux, err = flowconfig.ParseXHTTPExtra(map[string]any{"xmux": raw})
		if err != nil {
			return XMUX{}, false, errTransport
		}
		mux.Managed = false
	} else if source == "settings" {
		source = "engine"
	}
	return XMUX{Source: source, Shadowed: shadowed, Defaults: mux == (flowconfig.XHTTP{}), Values: mux}, download, nil
}

func ValidMode(mode string) bool {
	switch mode {
	case "", "auto", "packet-up", "stream-up", "stream-one":
		return true
	}
	return false
}

// ClientMode resolves the client's local choice. Server auto accepts the
// request formats below, it does not negotiate them with the client.
func ClientMode(mode, security string, download bool) string {
	if !ValidMode(mode) {
		return ""
	}
	if mode != "" && mode != "auto" {
		if mode == "stream-one" && download {
			return ""
		}
		return mode
	}
	if security == "reality" {
		if download {
			return "stream-up"
		}
		return "stream-one"
	}
	return "packet-up"
}

func AcceptsMode(listener, resolved string) bool {
	if resolved == "auto" || resolved == "" || !ValidMode(resolved) {
		return false
	}
	return listener == "" || listener == "auto" || listener == resolved || listener == "stream-up" && resolved == "stream-one"
}

const Vision = "xtls-rprx-vision"

func ValidFlow(network, security, flow string) bool {
	if flow == "" {
		return true
	}
	return flow == Vision && (network == "raw" || network == "tcp") && (security == "tls" || security == "reality")
}

// Check the known leg only. No ALPN declaration on REALITY is not proof of
// HTTP/1.1. A CDN's public TLS session is separate from its origin connection.
func SupportsALPN(network, mode string, protocols []string) bool {
	if len(protocols) == 0 {
		return true
	}
	for _, p := range protocols {
		if strings.TrimSpace(p) == "" {
			return false
		}
	}
	switch network {
	case "grpc":
		return slices.Contains(protocols, "h2")
	case "ws", "httpupgrade":
		return slices.Contains(protocols, "http/1.1")
	case "xhttp", "splithttp":
		if mode == "stream-one" {
			return slices.Contains(protocols, "h2") || slices.Contains(protocols, "h3")
		}
		return slices.Contains(protocols, "h2") || slices.Contains(protocols, "http/1.1") || slices.Contains(protocols, "h3")
	case "hysteria":
		return slices.Contains(protocols, "h3")
	case "tcp", "raw":
		return !slices.Equal(protocols, []string{"h3"})
	}
	return false
}
