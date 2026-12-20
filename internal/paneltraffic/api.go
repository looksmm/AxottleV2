package paneltraffic

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strconv"
)

// Core has already checked the installation owner's session. Changing
// installation-wide limits additionally requires the browser's exact origin.
func (c *Center) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if c == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut, http.MethodPatch:
		if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != r.URL.Scheme+"://"+r.Host {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || typ != "application/json" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		d.DisallowUnknownFields()
		var code int
		if r.Method == http.MethodPatch {
			var change struct {
				Revision int64 `json:"revision"`
				Enabled  *bool `json:"enabled"`
				Fail2Ban *bool `json:"fail2ban_enabled"`
			}
			if d.Decode(&change) != nil || d.Decode(&struct{}{}) != io.EOF || (change.Enabled == nil) == (change.Fail2Ban == nil) || change.Revision <= 0 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			code = c.setProtection(change.Revision, change.Enabled, change.Fail2Ban)
		} else {
			var v Settings
			if d.Decode(&v) != nil || d.Decode(&struct{}{}) != io.EOF {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			code = c.Update(v)
		}
		if code != http.StatusOK {
			w.WriteHeader(code)
			return
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = json.NewEncoder(w).Encode(c.Overview(days))
}
