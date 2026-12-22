// Package regionprobe checks explicitly enrolled node endpoints using fixed providers.
package regionprobe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	Lab    = "latencylab"
	IW     = "iwtsy"
	labURL = "https://console.latencylab.ru/api/lab"
	iwURL  = "https://iwtsy.com/api/check"
)

var (
	safeID  = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")
	safeKey = regexp.MustCompile("^ll_[A-Za-z0-9_.~-]{8,500}$")
)

type Site struct {
	ID     string `json:"id,omitempty"`
	Region string `json:"region,omitempty"`
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
}
type Result struct {
	Status   string `json:"status"`
	OK       int    `json:"ok"`
	Total    int    `json:"total"`
	Sites    []Site `json:"sites,omitempty"`
	Complete bool   `json:"complete,omitempty"`
	Retry    int    `json:"-"`
}
type client struct{ transport http.RoundTripper }

// Third-party errors, body text, request headers and SSH banners must not
// enter our API, logs, database or Telegram.
func (c client) request(ctx context.Context, url, key string, body any, read func(io.Reader) Result) Result {
	var data io.Reader
	method := "GET"
	if body != nil {
		raw, _ := json.Marshal(body)
		data = bytes.NewReader(raw)
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, url, data)
	if err != nil {
		return issue("provider_error")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	} else {
		req.Header.Set("Origin", "https://iwtsy.com")
		req.Header.Set("Referer", "https://iwtsy.com/")
		req.AddCookie(&http.Cookie{Name: "iwtsy_consent", Value: "yes"})
	}
	req.Header.Set("User-Agent", "Axottle/1.0 (scheduled endpoint health check)")
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if strings.HasSuffix(url, "/events") {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	h := http.Client{Transport: c.transport, Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := h.Do(req)
	if err != nil {
		return issue("provider_error")
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 200:
		return read(io.LimitReader(res.Body, 1<<20))
	case 429, 503:
		retry := res.Header.Get("Retry-After")
		secs, _ := strconv.Atoi(retry)
		if when, err := http.ParseTime(retry); err == nil {
			secs = int(math.Ceil(time.Until(when).Seconds()))
		}
		code := "rate_limit"
		if res.StatusCode == 503 {
			code = "provider_error"
		}
		return Result{Status: code, Retry: max(900, min(86400, secs))}
	case 401, 403:
		if key != "" {
			return issue("key_rejected")
		}
		return issue("provider_denied")
	default:
		return issue("provider_error")
	}
}
func issue(s string) Result { return Result{Status: s} }
func (c client) json(ctx context.Context, url, key string, body, out any) Result {
	return c.request(ctx, url, key, body, func(r io.Reader) Result {
		b, e := io.ReadAll(r)
		if e != nil || json.Unmarshal(b, out) != nil {
			return issue("invalid_reply")
		}
		return Result{}
	})
}

type event struct {
	Type    string `json:"t"`
	OK      *int   `json:"ok"`
	Total   int    `json:"total"`
	Verdict string `json:"verdict"`
	Final   *bool  `json:"final"`
	Tone    string `json:"tone"`
	Node    struct {
		ID                     json.RawMessage
		Region, City, Operator string
	}
}

func (ev event) summary(cached bool) Result {
	if ev.Total <= 0 || ev.OK == nil || *ev.OK < 0 || *ev.OK > ev.Total || ev.Total > 100000 || !slices.Contains([]string{"ok", "lossy", "trouble", "mostly_down", "banned", "closed"}, ev.Verdict) {
		return issue("invalid_reply")
	}
	r := Result{OK: *ev.OK, Total: ev.Total, Status: "ok"}
	switch {
	case cached:
		r.Status = "cached"
	case ev.Verdict == "closed":
		r.Status = "closed"
	case r.OK == 0:
		r.Status = "unreachable"
	case r.OK*100 < 80*r.Total:
		r.Status = "partial"
	}
	return r
}
func (c client) iwtsy(ctx context.Context, ip string, port int) Result {
	var start struct {
		event
		Cached  bool
		CheckID json.RawMessage `json:"check_id"`
	}
	err := c.json(ctx, iwURL, "", map[string]any{"target": ip, "port": port}, &start)
	if err.Status != "" {
		return err
	}
	if start.Cached {
		return start.summary(true)
	}
	var id string
	if json.Unmarshal(start.CheckID, &id) != nil {
		var n uint64
		if json.Unmarshal(start.CheckID, &n) != nil {
			return issue("invalid_reply")
		}
		id = strconv.FormatUint(n, 10)
	}
	if !safeID.MatchString(id) {
		return issue("invalid_reply")
	}
	return c.request(ctx, iwURL+"/"+id+"/events", "", nil, readEvents)
}
func readEvents(r io.Reader) Result {
	scan := bufio.NewScanner(r)
	seen := map[string]bool{}
	var sites []Site
	complete := true
	for scan.Scan() {
		data, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		var ev event
		if json.Unmarshal([]byte(data), &ev) != nil {
			complete = false
			continue
		}
		switch ev.Type {
		case "node_result":
			if ev.Final != nil && !*ev.Final {
				continue
			}
			if len(sites) >= 40 {
				complete = false
				continue
			}
			id := pointID(ev.Node.ID)
			if id != "" && seen[id] {
				complete = false
				continue
			}
			if id == "" || ev.Tone == "" {
				complete = false
			}
			seen[id] = true
			place := ev.Node.Region
			if place == "" {
				place = ev.Node.City
			}
			name := strings.Join(strings.Fields(place+" "+ev.Node.Operator), " ")
			if name != "" {
				label := []rune(name)
				sites = append(sites, Site{ID: id, Region: regionName(ev.Node.Region), Name: string(label[:min(72, len(label))]), OK: ev.Tone == "ok"})
			} else {
				complete = false
			}
		case "check_done":
			result := ev.summary(false)
			result.Sites = sites
			result.Complete = complete && result.Identifiable()
			return result
		}
	}
	return issue("incomplete")
}

type window struct {
	Used  *int `json:"used"`
	Limit *int `json:"limit"`
}

func (c client) lab(ctx context.Context, key, ip string, port int, reserve func(window) string) Result {
	var board struct {
		OK     bool
		Result struct {
			Age       float64 `json:"cache_age_sec"`
			Updated   float64 `json:"updated_at"`
			Operators []struct {
				ID         string
				Online, WL bool
			}
		}
	}
	if r := c.json(ctx, labURL+"/operators", key, nil, &board); r.Status != "" {
		return r
	}
	if !board.OK || board.Result.Operators == nil || board.Result.Age > 180 || (board.Result.Updated > 0 && time.Since(time.Unix(int64(board.Result.Updated), 0)) > 3*time.Minute) {
		return issue("operators_unavailable")
	}
	var ops []string
	for _, op := range board.Result.Operators {
		if op.Online && op.WL && safeID.MatchString(op.ID) && !slices.Contains(ops, op.ID) {
			ops = append(ops, op.ID)
		}
	}
	if len(ops) == 0 {
		return issue("no_wl")
	}
	var account struct {
		OK     bool
		Result struct{ Window window }
	}
	if r := c.json(ctx, labURL+"/account/stats", key, nil, &account); r.Status != "" {
		return r
	}
	w := account.Result.Window
	if !account.OK || w.Used == nil || w.Limit == nil || *w.Used < 0 || *w.Limit < 1 {
		return issue("quota_unknown")
	}
	// Debit before the single potentially billable request. A lost response
	// is charged locally too. One IP, no CIDR, credentials or subscription.
	if code := reserve(w); code != "" {
		return issue(code)
	}
	var report struct {
		OK     bool
		Result struct {
			Results []struct {
				Operator string
				OK       *bool
				TCP      *bool `json:"tcp_ok"`
				Error    string
			}
		}
	}
	payload := map[string]any{"text": ip, "tcp_port": port, "operators": ops, "ping_method": "tcp", "async": false}
	if r := c.json(ctx, labURL+"/multiscan", key, payload, &report); r.Status != "" {
		return r
	}
	if !report.OK {
		return issue("provider_error")
	}
	result := Result{Status: "ok"}
	seen := map[string]bool{}
	complete := true
	for _, row := range report.Result.Results {
		if !slices.Contains(ops, row.Operator) || seen[row.Operator] || row.Error != "" {
			complete = false
			continue
		}
		success := row.TCP
		if success == nil {
			success = row.OK
		}
		if success == nil {
			complete = false
			continue
		}
		seen[row.Operator] = true
		result.Sites = append(result.Sites, Site{ID: row.Operator, Name: row.Operator, OK: *success})
		result.Total++
		if *success {
			result.OK++
		}
	}
	switch {
	case result.Total != len(ops):
		result.Status = "incomplete"
	case result.OK == 0:
		result.Status = "unreachable"
	case result.OK < result.Total:
		result.Status = "partial"
	}
	result.Complete = complete && len(seen) == len(ops) && result.Identifiable()
	return result
}
