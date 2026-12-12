package flowconfig

import (
	"strings"
	"time"
)

// ConfigureXHTTPPing operates only on a server inbound. Xray decodes h2Params
// directly into http.HTTP2Config, so both durations must be in nanoseconds.
func ConfigureXHTTPPing(inbound map[string]any, disabled bool) {
	ss, _ := inbound["streamSettings"].(map[string]any)
	network, _ := ss["network"].(string)
	if !strings.EqualFold(network, "xhttp") && !strings.EqualFold(network, "splithttp") {
		return
	}
	key := "xhttpSettings"
	if ss[key] == nil && ss["splithttpSettings"] != nil {
		key = "splithttpSettings"
	}
	settings, _ := ss[key].(map[string]any)
	if settings == nil {
		if disabled || ss[key] != nil {
			return
		}
		settings = map[string]any{}
		ss[key] = settings
	}
	// With extra present, Xray takes the advanced fields from that object.
	if settings["extra"] != nil {
		settings, _ = settings["extra"].(map[string]any)
		if settings == nil {
			return
		}
	}
	params, _ := settings["h2Params"].(map[string]any)
	if params == nil {
		if disabled || settings["h2Params"] != nil {
			return
		}
		params = map[string]any{}
		settings["h2Params"] = params
	}
	for k := range params {
		if strings.EqualFold(k, "SendPingTimeout") || strings.EqualFold(k, "PingTimeout") {
			delete(params, k)
		}
	}
	if disabled {
		if len(params) == 0 {
			delete(settings, "h2Params")
		}
		return
	}
	params["SendPingTimeout"] = int64(60 * time.Second)
	params["PingTimeout"] = int64(30 * time.Second)
}
