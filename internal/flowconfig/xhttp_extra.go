package flowconfig

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// ParseXHTTPExtra accepts Xray's client-side extra object, including numeric
// singleton ranges. Keep the same bounds as the Flow-wide transport settings.
// In particular, never accept a second destination or a TLS override here.
func ParseXHTTPExtra(raw any) (XHTTP, error) {
	v := XHTTP{Managed: true}
	extra, ok := raw.(map[string]any)
	if !ok {
		return v, fmt.Errorf("extra должен быть объектом JSON")
	}
	for k, item := range extra {
		switch k {
		case "xPaddingBytes":
			v.Padding = rangeValue(item)
		case "xmux":
			mux, ok := item.(map[string]any)
			if !ok {
				return v, fmt.Errorf("extra.xmux должен быть объектом JSON")
			}
			for field, val := range mux {
				x := rangeValue(val)
				if x == "0" && (field == "cMaxReuseTimes" || field == "hMaxRequestTimes" || field == "hMaxReusableSecs") {
					continue
				}
				switch field {
				case "maxConnections":
					if x != "0" {
						v.Connections = x
					}
				case "maxConcurrency":
					if x != "0" {
						v.Concurrency = x
					}
				case "cMaxReuseTimes":
					v.Reuse = x
				case "hMaxRequestTimes":
					v.Requests = x
				case "hMaxReusableSecs":
					v.Lifetime = x
				case "hKeepAlivePeriod":
					seconds, e := strconv.Atoi(x)
					if e != nil || strconv.Itoa(seconds) != x {
						return v, fmt.Errorf("hKeepAlivePeriod должен быть целым числом секунд")
					}
					v.KeepAlive = seconds
				default:
					return v, fmt.Errorf("неподдерживаемое поле extra.xmux.%s", field)
				}
			}
		default:
			return v, fmt.Errorf("неподдерживаемое поле extra.%s", k)
		}
	}
	if v.Connections != "" && v.Concurrency != "" {
		return v, fmt.Errorf("задайте только один ненулевой лимит maxConnections или maxConcurrency")
	}
	if !v.Valid() {
		return v, fmt.Errorf("проверьте диапазоны extra и xmux")
	}
	return v, nil
}

func rangeValue(x any) string {
	switch n := x.(type) {
	case string:
		if n != "" {
			return n
		}
	case int:
		return strconv.Itoa(n)
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64)
	case json.Number:
		return n.String()
	}
	return "invalid"
}
