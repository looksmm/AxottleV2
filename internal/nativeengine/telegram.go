package nativeengine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/healthstore"
	"github.com/looksmm/AxottleV2-sdk/healthpolicy"
	"github.com/looksmm/AxottleV2/internal/regionprobe"
	tg "github.com/looksmm/AxottleV2/internal/telegram"
)

var telegramConflict = errors.New("telegram settings changed")

type telegramRoutes struct {
	Enabled bool `json:"enabled"`
	Health  bool `json:"health"`
	Abuse   bool `json:"abuse"`
	Lab     bool `json:"latencylab"`
	IW      bool `json:"iwtsy"`
}
type telegramEdit struct {
	Revision   string          `json:"revision"`
	Project    string          `json:"project"`
	Token      string          `json:"token"`
	Remove     bool            `json:"remove"`
	Recipients []tg.Recipient  `json:"recipients"`
	Routes     *telegramRoutes `json:"routes"`
	Index      *int            `json:"index"`
}
type telegramState struct {
	conn     tg.Connection
	health   healthpolicy.Policy
	abuse    abuseConfig
	routes   telegramRoutes
	revision string
	lab, iw  bool
}

func readTelegram(ctx context.Context, tx *sql.Tx, key []byte, pid string, lock bool) (telegramState, error) {
	var s telegramState
	if lock {
		for _, id := range []int64{tg.Lock, 781624589707, abuseLock} {
			if _, e := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", id); e != nil {
				return s, e
			}
		}
	}
	c, e := tg.Load(ctx, tx, key)
	if e != nil {
		return s, e
	}
	h, hRev, e := healthstore.Load(ctx, tx)
	if e != nil {
		return s, e
	}
	a, e := loadAbuse(ctx, tx)
	if e != nil {
		return s, e
	}
	lab, lRev, e := regionprobe.Notification(ctx, tx, pid, regionprobe.Lab, lock)
	if e != nil {
		return s, e
	}
	iw, iRev, e := regionprobe.Notification(ctx, tx, pid, regionprobe.IW, lock)
	if e != nil {
		return s, e
	}
	s.conn, s.health, s.abuse, s.lab, s.iw = c, h, a, lab.Enabled, iw.Enabled
	s.routes = telegramRoutes{h.Has("telegram"), c.Health, a.Policy.Telegram, lab.Telegram, iw.Telegram}
	s.revision = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{pid, c.Revision, hRev, a.Revision, lRev, iRev}, "\x00"))))
	return s, nil
}

func (a *APIPlane) telegramView(ctx context.Context, pid string, key []byte, manage bool) (telegramState, map[string]any, error) {
	var s telegramState
	tx, e := a.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if e != nil {
		return s, nil, e
	}
	defer tx.Rollback()
	s, e = readTelegram(ctx, tx, key, pid, false)
	if e != nil {
		return s, nil, e
	}
	var runtime healthpolicy.Runtime
	var raw []byte
	var at time.Time
	e = tx.QueryRowContext(ctx, "SELECT value_json,updated_at FROM axottle_watch.runtime WHERE singleton").Scan(&raw, &at)
	if e != nil || json.Unmarshal(raw, &runtime) != nil {
		return s, nil, errors.New("invalid Watch status")
	}
	c := s.conn
	now := time.Now().UTC()
	out := map[string]any{"project": pid, "now": now, "can_manage": manage, "revision": s.revision, "routes": s.routes,
		"configured": c.Token != "", "count": len(c.Recipients), "verified": c.Verified,
		"sources": map[string]bool{"health": s.health.Scheduler, "abuse": s.abuse.Policy.Enabled, "latencylab": s.lab, "iwtsy": s.iw},
		"watch": map[string]any{"at": at, "fresh": now.Sub(at) < 2*time.Minute && at.Sub(now) < time.Minute,
			"applied": runtime.TelegramRevision == c.Revision, "state": runtime.Telegram,
			"abuse": runtime.AbuseTelegram, "probes": runtime.ProbeTelegram}}
	if manage {
		out["username"] = c.Username
		out["recipients"] = c.Recipients
		rows, e := tx.QueryContext(ctx, "SELECT at,recipient,test,result FROM axottle_watch.telegram_attempts WHERE revision=$1 AND at>=now()-interval '30 days' ORDER BY at DESC LIMIT 20", c.Revision)
		if e != nil {
			return s, nil, e
		}
		defer rows.Close()
		entries := []map[string]any{}
		for rows.Next() {
			var at time.Time
			var recipient int
			var test bool
			var result string
			if e = rows.Scan(&at, &recipient, &test, &result); e != nil {
				return s, nil, e
			}
			entries = append(entries, map[string]any{"at": at, "recipient": recipient, "test": test, "result": result})
		}
		if e = rows.Err(); e != nil {
			return s, nil, e
		}
		out["attempts"] = entries
	}
	return s, out, nil
}

func writeTelegram(ctx context.Context, db *sql.DB, pid, actor, rev string, key []byte, c tg.Config, r telegramRoutes) error {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	prev, e := readTelegram(ctx, tx, key, pid, true)
	if e != nil {
		return e
	}
	if prev.revision != rev {
		return telegramConflict
	}
	if prev.routes.Enabled != r.Enabled {
		h := prev.health
		if r.Enabled {
			h.Channels = append(h.Channels, "telegram")
		} else {
			h.Channels = slices.DeleteFunc(h.Channels, func(v string) bool { return v == "telegram" })
		}
		raw, _ := json.Marshal(h)
		if _, e = tx.ExecContext(ctx, `INSERT INTO system_settings(key,value_json,updated_at) VALUES('health.settings',$1,clock_timestamp())
 ON CONFLICT(key) DO UPDATE SET value_json=jsonb_set(system_settings.value_json,'{notification_channels}',excluded.value_json->'notification_channels'),updated_at=clock_timestamp()`, raw); e != nil {
			return e
		}
	}
	if prev.routes.Abuse != r.Abuse {
		p := prev.abuse.Policy
		p.Telegram = r.Abuse
		if _, e = writeAbusePolicy(ctx, tx, actor, prev.abuse, p); e != nil {
			return e
		}
	}
	for kind, on := range map[string]bool{regionprobe.IW: r.IW, regionprobe.Lab: r.Lab} {
		if e = regionprobe.SetNotification(ctx, tx, pid, kind, on); e != nil {
			return e
		}
	}
	c.Health = r.Health
	if e = tg.Save(ctx, tx, key, c); e != nil {
		return e
	}
	raw, _ := json.Marshal(r)
	if _, e = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,resource_name,summary,status,metadata_json)
 VALUES('admin',$1,'notifications.telegram.updated','settings','telegram','Telegram','Обновлены настройки уведомлений','ok',
 jsonb_build_object('routes',$2::jsonb,'recipients',$3::int,'token_changed',$4::boolean))`, actor, raw, len(c.Recipients), prev.conn.Token != c.Token); e != nil {
		return e
	}
	return tx.Commit()
}

func (a *APIPlane) telegramSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	fail := func(status int, code string) { writeJSON(w, status, map[string]string{"error": code}) }
	manage := (op.GlobalProjects || op.IsBootstrapSuperuser) && op.Can("settings.manage")
	if !op.Can("settings.view") && !op.Can("settings.manage") || r.Method != "GET" && !manage {
		fail(403, "permission required")
		return
	}
	pid, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	action := strings.TrimPrefix(r.URL.Path, "/api/v1/notifications/telegram")
	if action == "" && r.Method != "GET" && r.Method != "PATCH" || action != "" && r.Method != "POST" {
		fail(405, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 22*time.Second)
	defer cancel()
	var installed, scoped bool
	key := tg.Key()
	if e := a.db.QueryRowContext(ctx, "SELECT to_regclass('axottle_watch.telegram') IS NOT NULL").Scan(&installed); e != nil {
		storageFailure(w)
		return
	}
	if installed {
		if e := a.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM axottle_watch.scope WHERE project_id=$1)", pid).Scan(&scoped); e != nil {
			storageFailure(w)
			return
		}
	}
	if !installed || !scoped || len(key) != 32 {
		if r.Method != "GET" {
			fail(409, "watch unavailable")
			return
		}
		writeJSON(w, 200, map[string]bool{"installed": installed, "scoped": scoped, "key_ready": len(key) == 32})
		return
	}
	s, view, e := a.telegramView(ctx, pid, key, manage)
	if e != nil {
		storageFailure(w)
		return
	}
	if r.Method == "GET" {
		writeJSON(w, 200, view)
		return
	}
	var b telegramEdit
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	d.DisallowUnknownFields()
	if d.Decode(&b) != nil || d.Decode(new(any)) != io.EOF || b.Project != pid || b.Revision == "" {
		fail(400, "invalid request")
		return
	}
	if s.revision != b.Revision {
		fail(409, "settings changed")
		return
	}
	c := s.conn.Config
	if action == "/test" {
		if b.Index == nil || *b.Index < 0 || *b.Index >= len(c.Recipients) || c.Token == "" || b.Routes != nil || b.Recipients != nil || b.Token != "" || b.Remove {
			fail(400, "invalid recipient")
			return
		}
		i := *b.Index
		e = telegramTest(ctx, a.db, op.Username, s.conn, i)
		if errors.Is(e, telegramConflict) {
			fail(409, "settings changed")
			return
		}
		if e != nil {
			var code tg.Failure
			if errors.As(e, &code) {
				fail(422, string(code))
				return
			}
			storageFailure(w)
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	if b.Index != nil || b.Recipients == nil || !tg.ValidRecipients(b.Recipients) || b.Remove && (b.Token != "" || action != "" || len(b.Recipients) > 0) {
		fail(400, "invalid recipients")
		return
	}
	if b.Token != "" {
		c.Token = strings.TrimSpace(b.Token)
		if c.Token == "" {
			fail(400, "invalid token")
			return
		}
	}
	if b.Remove {
		c = tg.Config{Recipients: []tg.Recipient{}}
	}
	if action == "" && (b.Routes == nil || b.Routes.Enabled && (c.Token == "" || len(b.Recipients) == 0)) {
		fail(400, "incomplete settings")
		return
	}
	if action == "/verify" || c.Token != "" && (b.Token != "" || !slices.Equal(c.Recipients, b.Recipients)) {
		name, err := tg.Verify(ctx, c.Token, b.Recipients)
		if err != nil {
			fail(422, err.Error())
			return
		}
		if action == "/verify" {
			writeJSON(w, 200, map[string]string{"username": name})
			return
		}
		c.Username, c.Verified = name, time.Now().UTC()
	}
	c.Recipients = b.Recipients
	if e = writeTelegram(ctx, a.db, pid, op.Username, b.Revision, key, c, *b.Routes); errors.Is(e, telegramConflict) {
		fail(409, "settings changed")
		return
	}
	if e != nil {
		storageFailure(w)
		return
	}
	_, view, e = a.telegramView(ctx, pid, key, manage)
	if e != nil {
		storageFailure(w)
		return
	}
	writeJSON(w, 200, view)
}

// Tests are explicit, rate limited and only use saved destinations and fixed text.
func telegramTest(ctx context.Context, db *sql.DB, actor string, c tg.Connection, i int) error {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", tg.Lock); e != nil {
		return e
	}
	var rev string
	var recent bool
	e = tx.QueryRowContext(ctx, `SELECT revision, EXISTS(SELECT FROM axottle_watch.telegram_attempts
 WHERE test AND at>now()-interval '10 seconds') FROM axottle_watch.telegram WHERE singleton`).Scan(&rev, &recent)
	if e != nil {
		return e
	}
	if c.Revision != rev {
		return telegramConflict
	}
	if recent {
		return tg.Failure("rate_limit")
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,resource_name,summary,status,metadata_json)
 VALUES('admin',$1,'notifications.telegram.test','settings','telegram','Telegram','Запрошена проверка доставки','ok',jsonb_build_object('recipient',$2::int))`, actor, i+1); e != nil {
		return e
	}
	sent := tg.Send(ctx, c.Token, c.Recipients[i], "Axottle · проверка доставки\n✅ Бот может отправлять уведомления в этот чат.")
	if e = tg.Attempt(ctx, tx, rev, i, true, sent); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	return sent
}
