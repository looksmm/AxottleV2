package regionprobe

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
)

type stub func(*http.Request) string

func (f stub) RoundTrip(req *http.Request) (*http.Response, error) {
	r := httptest.NewRecorder()
	v := f(req)
	switch v {
	case "redirect":
		r.Header().Set("Location", "https://example.invalid/")
		r.WriteHeader(307)
	case "throttle":
		r.Header().Set("Retry-After", "1800")
		r.WriteHeader(429)
	default:
		r.WriteString(v)
	}
	return r.Result(), nil
}

const mockKey = "ll_test_no_real_credentials"

func TestIWTSY(t *testing.T) {
	start := `{"check_id":"job_a","nodes":[{},{}]}`
	for _, tc := range []struct {
		reply, stream, status string
		sites                 int
	}{
		{start, "data: {\"t\":\"node_result\",\"node\":{\"id\":12,\"region\":\"Москва\"},\"final\":false}\n" +
			`data: {"t":"node_result","node":{"id":12,"region":"Москва","operator":"ISP"},"tone":"ok","banner":"ignore"}` + "\n\n" +
			`data: {"t":"check_done","ok":1,"total":2,"verdict":"lossy"}`, "partial", 1},
		{start, `data: {"t":"check_done","ok":0,"total":3,"verdict":"closed"}`, "closed", 0},
		{start, `data: {"t":"check_done","ok":4,"total":5,"verdict":"ok"}`, "ok", 0},
		{start, `data: {"t":"check_done","total":5,"verdict":"ok"}`, "invalid_reply", 0},
		{start, "data: {", "incomplete", 0},
		{`{"check_id":123}`, `data: {"t":"check_done","ok":0,"total":3,"verdict":"banned"}`, "unreachable", 0},
		{`{"cached":true,"ok":0,"total":4,"verdict":"banned"}`, "", "cached", 0},
		{`{"check_id":"../../bad"}`, "", "invalid_reply", 0}, {"throttle", "", "rate_limit", 0}, {"redirect", "", "provider_error", 0},
	} {
		c := client{stub(func(r *http.Request) string {
			if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "iwtsy_consent=yes" {
				t.Fatal("headers")
			}
			switch r.URL.String() {
			case iwURL:
				if r.Method != "POST" {
					t.Fatal("wrong method")
				}
				return tc.reply
			case iwURL + "/job_a/events", iwURL + "/123/events":
				if r.Method != "GET" {
					t.Fatal("wrong method")
				}
				return tc.stream
			default:
				t.Fatal("unexpected target")
				return ""
			}
		})}
		got := c.iwtsy(t.Context(), "192.0.2.1", 443)
		if got.Status != tc.status || len(got.Sites) != tc.sites || got.Status == "rate_limit" && got.Retry != 1800 {
			t.Fatal(got, tc.status)
		}
	}
}

const ops = `{"ok":true,"result":{"operators":[{"id":"mts","online":true,"wl":true},{"id":"t2","online":true,"wl":false},{"id":"off","online":false,"wl":true}]}}`
const balance = `{"ok":true,"result":{"window":{"used":2,"limit":5}}}`

func fakeLab(t *testing.T, count *int, operators, quota, report string) client {
	return client{stub(func(r *http.Request) string {
		if r.Header.Get("Authorization") != "Bearer "+mockKey || r.Header.Get("Cookie") != "" {
			t.Fatal("headers")
		}
		switch r.URL.String() {
		case labURL + "/operators":
			return operators
		case labURL + "/account/stats":
			return quota
		case labURL + "/multiscan":
			b, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(b), `"operators":["mts"]`) || !strings.Contains(string(b), `"tcp_port":443`) {
				t.Fatal("wrong operator set or port")
			}
			*count++
			return report
		default:
			t.Fatal("unexpected provider")
			return ""
		}
	})}
}
func TestCarrierChecks(t *testing.T) {
	for _, tc := range []struct {
		board, usage, report, expected string
		count                          int
	}{
		{ops, balance, `{"ok":true,"result":{"results":[{"operator":"mts","ok":true,"tcp_ok":false}]}}`, "unreachable", 1},
		{ops, balance, `{"ok":true,"result":{"results":[{"operator":"t2","ok":true}]}}`, "incomplete", 1},
		{ops, `{"ok":true}`, "", "quota_unknown", 0},
		{strings.Replace(ops, `"wl":true`, `"wl":false`, 1), balance, "", "no_wl", 0},
		{strings.Replace(ops, `"operators"`, `"cache_age_sec":999,"operators"`, 1), balance, "", "operators_unavailable", 0},
	} {
		calls := 0
		c := fakeLab(t, &calls, tc.board, tc.usage, tc.report)
		got := c.lab(t.Context(), mockKey, "192.0.2.1", 443, func(w window) string { return "" })
		if got.Status != tc.expected || calls != tc.count {
			t.Fatal(got, calls)
		}
	}
}
func TestIncidents(t *testing.T) {
	r := Reading{}
	for i, step := range []struct {
		code  string
		alert bool
	}{
		{"partial", false}, {"cached", false}, {"closed", false}, {"unreachable", true}, {"provider_error", true}, {"cached", true}, {"ok", false},
	} {
		r = r.update(10000+int64(i*300), 5, issue(step.code))
		if r.Alert != step.alert {
			t.Fatal(step.code, r)
		}
	}
	for _, host := range []string{"127.0.0.1", "10.0.0.4", "100.64.1.1", "localhost", "bad.invalid/24", "https://node.example", "169.254.169.254", "::1", "10.0.0.0/8", "foo.local", "198.18.0.8"} {
		if validHost(host) {
			t.Fatal(host)
		}
	}
}
func TestTwoFreshMeasurements(t *testing.T) {
	var r Reading
	for i, step := range []struct {
		status string
		alert  bool
	}{
		{"cached", false}, {"partial", false}, {"provider_error", false}, {"cached", false},
		{"closed", false}, {"ok", false}, {"closed", false}, {"unreachable", true}, {"ok", false},
	} {
		at := int64(100000 + i*21600)
		r = r.update(at, 360, issue(step.status))
		if replay := r.update(at, 360, issue(step.status)); replay.Failures != r.Failures || replay.Alert != r.Alert {
			t.Fatal("duplicate observation")
		}
		if r.Alert != step.alert {
			t.Fatal(step, r)
		}
	}
	r = r.update(r.At, 360, issue("closed"))
	if r.Status != "closed" || r.Failures != 1 || r.Alert {
		t.Fatal("lost a distinct result in the same second", r)
	}
}

func TestConfirmationSchedule(t *testing.T) {
	for _, interval := range []int{360, 120, 5} {
		for _, status := range []string{"partial", "closed", "unreachable"} {
			first := Reading{}.update(100000, interval, issue(status))
			if first.Failures != 1 || first.Alert || first.Next != first.At+240 {
				t.Fatal("first failure should schedule a four-minute confirmation", first)
			}
			for _, result := range []string{"ok", status, "cached", "rate_limit", "incomplete", "daily_limit"} {
				second := first.update(first.Next, interval, issue(result))
				if second.Next != second.At+int64(interval)*60 || second.Alert != (result == status) {
					t.Fatal("confirmation must return to regular cadence", second)
				}
			}
		}
	}
}

func TestMuteOptionIdentity(t *testing.T) {
	const one = `data: {"t":"node_result","node":{"id":12,"region":" Север  1 ","operator":"A"},"tone":"ok"}`
	const two = `data: {"t":"node_result","node":{"id":"b","region":"Север 1","operator":"B"},"tone":"bad"}`
	const done = `data: {"t":"check_done","ok":1,"total":2,"verdict":"lossy"}`
	read := func(body string) Reading {
		return Reading{Result: readEvents(strings.NewReader(body + "\n" + done)), At: 900, Fresh: 900}
	}
	r := read(one + "\n" + two)
	opts := r.muteOptions(IW, 443, 5, 1000)
	if len(opts) != 4 || opts[1].Region != "Север 1" || opts[2].SiteID != "12" || opts[3].SiteID != "b" {
		t.Fatal(opts)
	}
	for _, row := range []string{"", "data: {", one, strings.Replace(two, `"b"`, `"12"`, 1),
		strings.Replace(two, `"b"`, `"x/y"`, 1), strings.Replace(two, `"B"`, `"A"`, 1),
		strings.Replace(two, "bad", "ok", 1), one + "\n" + two} {
		got := read(one + "\n" + row)
		if got.Complete || len(got.muteOptions(IW, 443, 5, 1000)) != 1 {
			t.Errorf("ambiguous sample accepted: %+v", got)
		}
	}
	for _, now := range []int64{889, 1321} {
		if len(r.muteOptions(IW, 443, 5, now)) != 1 {
			t.Fatal("expired or future sample offered")
		}
	}
	r.Fresh--
	if len(r.muteOptions(IW, 443, 5, 1000)) != 1 {
		t.Fatal("old result offered")
	}
}

func TestStorageAndSchedule(t *testing.T) {
	url := os.Getenv("TEST_ENGINE_DATABASE_URL")
	if url == "" {
		t.Skip("requires disposable postgres database")
	}
	cfg, e := pgx.ParseConfig(url)
	if e != nil {
		t.Fatal("fixture URL")
	}
	base := stdlib.OpenDB(*cfg)
	defer base.Close()
	schema := "test_probe_" + hash(t.TempDir())[:15]
	if _, e = base.Exec("CREATE SCHEMA " + schema); e != nil {
		t.Fatal(e)
	}
	defer base.Exec("DROP SCHEMA " + schema + " CASCADE")
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	exec := func(q string) {
		t.Helper()
		if _, e := db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	for _, name := range strings.Fields("external_probe_providers external_probe_results system_settings secrets nodes node_suppressions audit_log") {
		exec("CREATE TABLE " + name + " (LIKE public." + name + " INCLUDING ALL)")
	}
	exec(`INSERT INTO nodes(id,project_id,name,ip,status,management_mode) VALUES ('n','a','Demo','11.22.33.44','active','axottle_managed'),('other','b','Other','11.22.33.44','active','axottle_managed')`)
	v, e := secretstore.New(db, strings.Repeat("x", 32))
	if e != nil {
		t.Fatal(e)
	}
	calls := 0
	svc := Service{DB: db, Vault: v, http: fakeLab(t, &calls, ops, balance, `{"ok":true,"result":{"results":[{"operator":"mts","tcp_ok":true}]}}`)}
	ctx := context.Background()
	defaults, e := load(ctx, db, "a", IW, false)
	if e != nil || defaults.Policy.Enabled || defaults.Policy.Interval != 360 || defaults.Policy.Consent {
		t.Fatal("unexpected IWTSY defaults", e)
	}
	u := Update{Kind: Lab, Project: "a", Revision: "initial", Key: mockKey, Policy: &Policy{Interval: 10, Daily: 1, Targets: []Target{{"n", "11.22.33.44", 443}}, Enabled: true}}
	if e := svc.Update(ctx, "a", "test", u); e != ErrInvalid {
		t.Fatal("missing consent")
	}
	u.Policy.Consent = true
	if e := svc.Update(ctx, "b", "test", u); e != ErrInvalid {
		t.Fatal("project")
	}
	u.Policy.Targets[0].Node = "other"
	if e := svc.Update(ctx, "a", "test", u); e != ErrInvalid {
		t.Fatal("foreign node")
	}
	u.Policy.Targets[0].Node = "n"
	if e := svc.Update(ctx, "a", "test", u); e != nil {
		t.Fatal(e)
	}
	if e := svc.Update(ctx, "a", "test", u); e != ErrConflict {
		t.Fatal("conflict")
	}
	// External probes retain the owner's saved consent after the agent is retired.
	exec(`UPDATE nodes SET management_mode='agentless' WHERE id='n'`)
	tick := func(want bool) {
		t.Helper()
		ok, e := svc.tick(ctx, Lab)
		if ok != want || e != nil {
			t.Fatal(ok, e)
		}
	}
	tick(true)
	tick(false)
	view, e := svc.View(ctx, "a", true)
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(view)
	if strings.Contains(string(raw), mockKey) || strings.Contains(string(raw), hash(mockKey)) || !strings.Contains(string(raw), `"used":1`) || !strings.Contains(string(raw), `"status":"ok"`) {
		t.Fatal("invalid view")
	}
	func() {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if o, err := MuteOptions(ctx, tx, "a", "n"); err != nil || len(o) != 0 {
			t.Fatal(o, err)
		}
		if err := SetNotification(ctx, tx, "a", Lab, true); err != nil {
			t.Fatal(err)
		}
		if o, err := MuteOptions(ctx, tx, "a", "n"); err != nil || len(o) != 2 || o[1].Source != Lab || o[1].Port != 443 || o[1].SiteID != "mts" {
			t.Fatal(o, err)
		}
		if o, err := MuteOptions(ctx, tx, "b", "n"); err != nil || len(o) != 0 {
			t.Fatal(o, err)
		}
	}()
	due := func() {
		exec(`UPDATE external_probe_providers SET metadata_json=jsonb_set(jsonb_set(metadata_json,'{readings,n:443,next}','0'),'{blocked_until}','0')`)
	}
	due()
	tick(true)
	if calls != 1 {
		t.Fatal("daily cap bypassed")
	}
	p, e := load(ctx, db, "a", Lab, false)
	if e != nil || p.Reason != "daily_limit" || p.BlockedUntil < time.Now().Unix() {
		t.Fatal("daily reset not scheduled", e)
	}
	exec(`UPDATE system_settings SET value_json='{"day":"2000-01-01","used":9}' WHERE key LIKE 'probe.usage.%'`)
	due()
	tick(true)
	if calls != 2 {
		t.Fatal("new day")
	}
	due()
	j, e := svc.claim(ctx, Lab)
	if e != nil || j == nil {
		t.Fatal("missing lease", e)
	}
	tick(false)
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = SetNotification(ctx, tx, "a", Lab, true); e != nil || tx.Commit() != nil {
		t.Fatal("notify", e)
	}
	if svc.current(ctx, j) != "" || svc.finish(ctx, j, issue("closed")) != nil {
		t.Fatal("notification invalidated measurement")
	}
	before := p.Revision
	p, e = load(ctx, db, "a", Lab, false)
	if e != nil || p.Revision == before || !p.Policy.Telegram || p.Readings["n:443"].Status != "closed" {
		t.Fatal("lost measurement")
	}
	first := p.Readings["n:443"]
	u.Revision, u.Key, u.Policy.Interval = p.Revision, "", 360
	if e := svc.Update(ctx, "a", "test", u); e != nil {
		t.Fatal(e)
	}
	p, e = load(ctx, db, "a", Lab, false)
	if e != nil || first.Next != first.At+240 || p.Readings["n:443"].Next != first.Next {
		t.Fatal("pending confirmation changed on policy save", e)
	}
	tick(false)
	exec(`UPDATE external_probe_providers SET metadata_json=jsonb_set(jsonb_set(metadata_json,'{readings,n:443,next}','0'),
	'{blocked_until}',to_jsonb(extract(epoch from now())::bigint+3600))`)
	tick(false)
	due()
	tick(true)
	if calls != 2 {
		t.Fatal("confirmation bypassed daily quota")
	}
	due()
	j, e = svc.claim(ctx, Lab)
	if e != nil || j == nil {
		t.Fatal("missing lease after switch", e)
	}
	u.Revision = p.Revision
	u.Key = ""
	u.Policy.Enabled = false
	u.Clear = true
	if e := svc.Update(ctx, "a", "test", u); e != nil {
		t.Fatal(e)
	}
	if e := svc.finish(ctx, j, issue("closed")); e != nil {
		t.Fatal(e)
	}
	if _, _, e := v.Get(ctx, p.secret()); e != secretstore.ErrNotFound {
		t.Fatal("secret retained")
	}
	p, e = load(ctx, db, "a", Lab, false)
	if e != nil || p.Policy.Enabled || p.Readings["n:443"].Status != "" {
		t.Fatal("stale worker result")
	}
	tick(false)
}
