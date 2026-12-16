package flowconfig

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// Keep this value comparable. Settings equality is also used to invalidate
// plans, and the zero value leaves operator-managed host extras alone.
type XHTTP struct {
	Managed     bool   `json:"managed,omitempty"`
	Mode        string `json:"mode,omitempty"`
	Padding     string `json:"xPaddingBytes,omitempty"`
	Connections string `json:"maxConnections,omitempty"`
	Concurrency string `json:"maxConcurrency,omitempty"`
	Reuse       string `json:"cMaxReuseTimes,omitempty"`
	Requests    string `json:"hMaxRequestTimes,omitempty"`
	Lifetime    string `json:"hMaxReusableSecs,omitempty"`
	KeepAlive   int    `json:"hKeepAlivePeriod,omitempty"`
}

func (v *XHTTP) Scan(src any) error {
	var b []byte
	switch x := src.(type) {
	case string:
		b = []byte(x)
	case []byte:
		b = x
	default:
		return errInvalid
	}
	if json.Unmarshal(b, v) != nil || !v.Valid() {
		return errInvalid
	}
	return nil
}
func (v XHTTP) raw() string { b, _ := json.Marshal(v); return string(b) }
func transportRange(s string, low, high int) bool {
	if s == "" {
		return true
	}
	a, b, pair := strings.Cut(s, "-")
	if !pair {
		b = a
	}
	from, e1 := strconv.Atoi(a)
	to, e2 := strconv.Atoi(b)
	return e1 == nil && e2 == nil && strconv.Itoa(from) == a && strconv.Itoa(to) == b && low <= from && from <= to && to <= high
}
func (v XHTTP) Valid() bool {
	if !v.Managed {
		return v == (XHTTP{})
	}
	if v.Connections != "" && v.Concurrency != "" {
		return false
	}
	return slices.Contains([]string{"", "auto", "stream-one", "stream-up", "packet-up"}, v.Mode) &&
		transportRange(v.Connections, 1, 64) && transportRange(v.Concurrency, 1, 1024) && transportRange(v.Padding, 100, 1000) &&
		transportRange(v.Reuse, 1, 100000) && transportRange(v.Requests, 1, 100000) && transportRange(v.Lifetime, 1, 86400) && v.KeepAlive >= -1 && v.KeepAlive <= 3600
}
func (v XHTTP) Extra(prev map[string]any) map[string]any {
	result := map[string]any{}
	for k, x := range prev {
		result[k] = x
	}
	if !v.Managed {
		return result
	}
	mux := map[string]any{}
	old, _ := prev["xmux"].(map[string]any)
	for k, x := range old {
		mux[k] = x
	}
	for k, x := range map[string]string{"maxConnections": v.Connections, "maxConcurrency": v.Concurrency, "cMaxReuseTimes": v.Reuse, "hMaxRequestTimes": v.Requests, "hMaxReusableSecs": v.Lifetime} {
		delete(mux, k)
		if x != "" {
			mux[k] = x
		}
	}
	if v.Connections != "" {
		mux["maxConcurrency"] = "0"
	}
	if v.Concurrency != "" {
		mux["maxConnections"] = "0"
	}
	delete(mux, "hKeepAlivePeriod")
	if v.KeepAlive != 0 {
		mux["hKeepAlivePeriod"] = v.KeepAlive
	}
	delete(result, "xPaddingBytes")
	if v.Padding != "" {
		result["xPaddingBytes"] = v.Padding
	}
	delete(result, "xmux")
	if len(mux) > 0 {
		result["xmux"] = mux
	}
	if len(result) == 0 {
		return nil
	}
	return result
}
