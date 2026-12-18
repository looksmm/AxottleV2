package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// A connection revision and an operation revision must both match. This also
// protects against replay by another tab after the first request timed out.
type inspection struct {
	ID        string     `json:"connection_id"`
	Revision  string     `json:"revision"`
	Enabled   bool       `json:"enabled"`
	Hours     int        `json:"hours"`
	Partial   bool       `json:"partial"`
	Interval  int        `json:"interval"`
	Attempt   *time.Time `json:"attempt"`
	Synced    *time.Time `json:"synced"`
	Active    *time.Time `json:"active"`
	Next      *time.Time `json:"next"`
	Busy      bool       `json:"busy"`
	Problem   bool       `json:"problem"`
	Operation string     `json:"operation"`
	Outcome   string     `json:"outcome"`
	Actions   []string   `json:"actions"`
	Service   string     `json:"service,omitempty"`
	State     string     `json:"state,omitempty"`
	Source    string     `json:"source,omitempty"`
	Target    string     `json:"target,omitempty"`
	Archives  []string   `json:"archives"`
}

type inspectRequest struct {
	Revision string `json:"revision"`
	Action   string `json:"action"`
	Confirm  string `json:"confirm"`
	Archive  string `json:"archive"`
	Enabled  bool   `json:"enabled"`
	Hours    int    `json:"hours"`
	Partial  bool   `json:"partial"`
	Interval int    `json:"interval"`
}

func (a *APIPlane) inspection(ctx context.Context, id, project string) (v inspection, err error) {
	err = a.db.QueryRowContext(ctx, `SELECT c.id,c.xmin::text||'.'||coalesce(s.xmin::text,'')||'.'||coalesce(u.xmin::text,''),
 coalesce(s.enabled,false),coalesce(u.full_interval_hours,24),coalesce(u.partial_enabled,false),coalesce(u.active_interval_hours,6),
 u.last_attempt_at,u.total_synced_at,u.active_synced_at,s.next_at,coalesce(s.claimed_until>now(),false),coalesce(u.last_error!='',false),coalesce(s.last_operation,''),coalesce(s.outcome,'')
 FROM remnawave_connections c LEFT JOIN core_rw_schedule s ON s.connection_id=c.id LEFT JOIN remnawave_user_sync u ON u.connection_id=c.id
 WHERE c.id=$1 AND c.project_id=$2`, id, project).Scan(&v.ID, &v.Revision, &v.Enabled, &v.Hours, &v.Partial, &v.Interval, &v.Attempt, &v.Synced, &v.Active, &v.Next, &v.Busy, &v.Problem, &v.Operation, &v.Outcome)
	return
}

func (a *APIPlane) claimInspection(ctx context.Context, id, project string, in inspectRequest) (string, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var revision string
	err = tx.QueryRowContext(ctx, `SELECT xmin::text FROM remnawave_connections WHERE id=$1 AND project_id=$2 FOR UPDATE`, id, project).Scan(&revision)
	if err != nil {
		return "", err
	}
	var old, settings string
	err = tx.QueryRowContext(ctx, `SELECT xmin::text FROM core_rw_schedule WHERE connection_id=$1 AND coalesce(claimed_until,'-infinity')<now() FOR UPDATE`, id).Scan(&old)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx, `INSERT INTO core_rw_schedule(connection_id) VALUES($1)`, id)
	}
	if err != nil {
		return "", err
	}
	err = tx.QueryRowContext(ctx, `SELECT xmin::text FROM remnawave_user_sync WHERE connection_id=$1 FOR UPDATE`, id).Scan(&settings)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx, `INSERT INTO remnawave_user_sync(connection_id) VALUES($1)`, id)
	}
	if err != nil || in.Revision != revision+"."+old+"."+settings {
		return "", errors.New("changed")
	}
	if in.Action == "schedule" {
		_, err = tx.ExecContext(ctx, `UPDATE remnawave_user_sync SET full_interval_hours=$2,partial_enabled=$3,active_interval_hours=$4 WHERE connection_id=$1`, id, in.Hours, in.Partial, in.Interval)
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE core_rw_schedule SET enabled=$2,next_at=CASE WHEN $2 THEN now() END,claimed_until=NULL,last_operation='schedule',outcome='done' WHERE connection_id=$1`, id, in.Enabled)
		}
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE core_rw_schedule SET claimed_until=now()+interval '3 minutes',last_operation=$2,outcome='running' WHERE connection_id=$1`, id, in.Action)
	}
	if err != nil {
		return "", err
	}
	return revision, tx.Commit()
}

func (a *APIPlane) inspectConnection(w http.ResponseWriter, r *http.Request, id string) {
	w.Header().Set("Cache-Control", "private, no-store")
	op, ok := a.requireAny(w, r, "remnawave.view")
	if !ok {
		return
	}
	project, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 95*time.Second)
	defer cancel()
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	v, err := a.inspection(ctx, id, project)
	if errors.Is(err, sql.ErrNoRows) {
		fail(404, "Подключение не найдено")
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	host := inspectHost(project, id)
	manage := op.Can("remnawave.manage")
	v.Actions = []string{}
	if manage {
		v.Actions = append(v.Actions, "schedule", "sync")
	}
	if host.composeReady() {
		v.Actions = append(v.Actions, "logs")
		if manage {
			v.Actions = append(v.Actions, "start", "stop", "restart")
		}
	}
	if host.backupReady() && backupReader(op) {
		v.Source = host.Source
		v.Archives = host.archives()
		if manage && op.Can("backups.manage") {
			v.Actions = append(v.Actions, "backup")
		}
		if host.restoreReady() && manage && op.Can("backups.restore") {
			v.Target = host.Target
			v.Actions = append(v.Actions, "restore")
		}
	}
	if r.Method == "GET" {
		if host.composeReady() {
			v.Service = host.Service
			v.State = host.state(ctx)
		}
		writeJSON(w, 200, v)
		return
	}
	if r.Method != "POST" {
		fail(405, "Метод недоступен")
		return
	}
	var in inspectRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil {
		fail(400, "Проверьте параметры")
		return
	}
	allowed := false
	for _, act := range v.Actions {
		if act == in.Action {
			allowed = true
		}
	}
	if !allowed {
		fail(403, "Операция недоступна")
		return
	}
	if in.Revision != v.Revision {
		fail(409, "Подключение изменилось. Обновите инспектор.")
		return
	}
	if in.Action == "logs" {
		lines, err := host.log(ctx)
		if err != nil {
			fail(502, "Журнал недоступен")
			return
		}
		writeJSON(w, 200, map[string]any{"logs": lines})
		return
	}
	if in.Confirm != id || in.Action == "schedule" && (in.Hours < 1 || in.Hours > 168 || in.Interval < 1 || in.Interval > 168) || in.Action == "restore" && !host.contains(in.Archive) {
		fail(400, "Подтвердите параметры операции")
		return
	}
	revision, err := a.claimInspection(ctx, id, project, in)
	if err != nil {
		fail(409, "Операция уже запущена или данные изменились")
		return
	}
	a.recordAudit(ctx, op, "remnawave."+in.Action+".start", "remnawave_connection", id, id, "Запрос принят", true)
	var result string
	switch in.Action {
	case "schedule":
	case "sync":
		err = a.refreshAccounts(ctx, project, id, revision, true)
	case "backup":
		result, err = host.dump(ctx)
	case "restore":
		result, err = host.restore(ctx, in.Archive)
	default:
		err = host.apply(ctx, in.Action)
	}
	finish, end := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer end()
	if in.Action != "schedule" {
		if e := a.finishInspection(finish, id, in.Action, err == nil); e != nil {
			err = e
		}
	}
	a.recordAudit(finish, op, "remnawave."+in.Action, "remnawave_connection", id, id, "Итог операции "+result, err == nil)
	if err != nil {
		fail(502, "Не удалось подтвердить результат. Обновите инспектор перед повтором.")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "result": result})
}
