package nativeengine

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/looksmm/AxottleV2/internal/flowconfig"
)

func parkWriteFailure(w http.ResponseWriter, err error, duplicate string) {
	var pg interface{ SQLState() string }
	if errors.As(err, &pg) && pg.SQLState() == "23505" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": duplicate})
		return
	}
	storageFailure(w)
}

// The inspector and the compiler refer to the same project-owned resources.
// Only metadata is returned. Proxy credentials live in the secret store.
func (a *APIPlane) flowPark(w http.ResponseWriter, r *http.Request, parts []string) {
	w.Header().Set("Cache-Control", "private, no-store")
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("connection_units.edit") {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return
	}
	project, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	ctx := r.Context()
	ha := parts[0] == "haproxy-park"
	kind := parts[1]
	if parts[0] == "resource-park" {
		if len(parts) == 2 && kind == "usage" && r.Method == http.MethodGet {
			a.parkUsage(w, r, project)
		} else {
			http.NotFound(w, r)
		}
		return
	}
	if (ha && kind != "resources") || (!ha && kind != "items" && kind != "groups") {
		http.NotFound(w, r)
		return
	}
	if r.Method == "GET" && len(parts) == 2 {
		q := `SELECT jsonb_build_object('id',id,'name',name,'kind',kind,'version',version,'spec',spec_json,'project_id',project_id) FROM haproxy_park_resources WHERE project_id=$1 ORDER BY name,id`
		if kind == "items" {
			q = `SELECT (to_jsonb(i)-'credential_secret_id') || jsonb_build_object('has_credentials',credential_secret_id IS NOT NULL,'version',extract(epoch from updated_at)::text) FROM proxy_park_items i WHERE project_id=$1 AND archived_at IS NULL ORDER BY name,id`
		}
		if kind == "groups" {
			q = `SELECT to_jsonb(g) FROM proxy_park_groups g WHERE project_id=$1 ORDER BY sort_order,name,id`
		}
		rows, e := a.db.QueryContext(ctx, q, project)
		if e != nil {
			storageFailure(w)
			return
		}
		defer rows.Close()
		list := []json.RawMessage{}
		for rows.Next() {
			var data []byte
			if rows.Scan(&data) != nil {
				storageFailure(w)
				return
			}
			list = append(list, json.RawMessage(data))
		}
		if rows.Err() != nil {
			storageFailure(w)
			return
		}
		writeJSON(w, 200, map[string]any{kind: list})
		return
	}
	if kind == "items" && len(parts) == 4 && r.Method == "POST" && parts[3] == "check" && agentIDPattern.MatchString(parts[2]) {
		a.checkParkProxy(w, r, op, project, parts[2])
		return
	}
	id := randomHex(16)
	update := len(parts) == 3 && r.Method == "PUT" && agentIDPattern.MatchString(parts[2])
	if update {
		id = parts[2]
	} else if len(parts) != 2 || r.Method != "POST" {
		writeJSON(w, 405, map[string]string{"error": "invalid resource operation"})
		return
	}
	invalid := func(m string) { writeJSON(w, 400, map[string]string{"error": m}) }
	if ha {
		if !op.Can("nodes.operate") {
			writeJSON(w, 403, map[string]string{"error": "nodes.operate required"})
			return
		}
		var res flowconfig.HAResource
		var spec flowconfig.HASpec
		if decodeJSONLimit(r, &res, 128<<10) != nil || json.Unmarshal(res.Spec, &spec) != nil || strings.TrimSpace(res.Name) == "" {
			invalid("Укажите название и настройки HAProxy.")
			return
		}
		node := ""
		switch {
		case res.Kind == "instance" && spec.Instance != nil && spec.Pool == nil:
			node = spec.Instance.Node
			if owner, code := a.verifyNodeAccess(ctx, op, r, node); code != 200 || owner != project || node == "" {
				invalid("Выберите ноду проекта.")
				return
			}
			if !flowconfig.Endpoint(spec.Instance.Address, 443) {
				invalid("Проверьте адрес сервера HAProxy.")
				return
			}
		case res.Kind == "pool" && spec.Pool != nil && spec.Instance == nil:
		default:
			invalid("Выберите сервер или пул HAProxy.")
			return
		}
		tx, e := a.db.BeginTx(ctx, nil)
		if e != nil {
			storageFailure(w)
			return
		}
		defer tx.Rollback()
		if problem, err := validateParkHA(ctx, tx, project, id, spec, update); err != nil {
			storageFailure(w)
			return
		} else if problem != "" {
			invalid(problem)
			return
		}
		if update {
			e = tx.QueryRowContext(ctx, `UPDATE haproxy_park_resources SET name=$1,spec_json=$2,version=version+1,updated_at=now() WHERE project_id=$3 AND id=$4 AND version=$5 AND kind=$6 AND coalesce(node_id,'')=$7 RETURNING version`, res.Name, string(res.Spec), project, id, res.Version, res.Kind, node).Scan(&res.Version)
		} else {
			e = tx.QueryRowContext(ctx, `INSERT INTO haproxy_park_resources(id,project_id,kind,name,spec_json,node_id) VALUES($1,$2,$3,$4,$5,nullif($6,'')) RETURNING version`, id, project, res.Kind, res.Name, string(res.Spec), node).Scan(&res.Version)
		}
		if e == sql.ErrNoRows {
			writeJSON(w, 409, map[string]string{"error": "Сервер или пул HAProxy изменился. Обновите список перед сохранением."})
			return
		} else if e != nil {
			parkWriteFailure(w, e, "Проверьте имя и привязку к ноде. Такая запись HAProxy уже существует.")
			return
		}
		if e = tx.Commit(); e != nil {
			storageFailure(w)
			return
		}
		res.ID = id
		writeJSON(w, 200, res)
		return
	}
	if kind == "groups" {
		var g struct {
			Name  string
			Color string
		}
		if update || decodeJSONLimit(r, &g, 8192) != nil || strings.TrimSpace(g.Name) == "" {
			invalid("Укажите название группы.")
			return
		}
		if g.Color == "" {
			g.Color = "mint"
		}
		g.Name = strings.TrimSpace(g.Name)
		if _, e := a.db.ExecContext(ctx, `INSERT INTO proxy_park_groups(id,project_id,name,color) VALUES($1,$2,$3,$4)`, id, project, g.Name, g.Color); e != nil {
			parkWriteFailure(w, e, "Группа с таким названием уже есть в проекте.")
			return
		}
		writeJSON(w, 200, map[string]string{"id": id, "name": g.Name, "color": g.Color})
		return
	}
	var form struct {
		flowconfig.Proxy
		Enabled            *bool  `json:"enabled"`
		Version            string `json:"version"`
		Username, Password string
	}
	if decodeJSONLimit(r, &form, 65536) != nil || !flowconfig.Endpoint(form.Address, form.Port) || (form.Type != "socks" && form.Type != "http") || len(form.Username) > 255 || len(form.Password) > 255 || (form.Username == "") != (form.Password == "") {
		invalid("Проверьте тип, адрес, порт и данные для входа.")
		return
	}
	if form.Name == "" {
		form.Name = form.Address
	}
	tx, e := a.db.BeginTx(ctx, nil)
	if e != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	if form.Group != "" {
		var grp string
		if tx.QueryRowContext(ctx, `SELECT id FROM proxy_park_groups WHERE project_id=$1 AND id=$2 FOR KEY SHARE`, project, form.Group).Scan(&grp) != nil {
			invalid("Группа недоступна.")
			return
		}
	}
	var secret sql.NullString
	enabled := true
	reset := false
	if update {
		var prev flowconfig.Proxy
		if err := tx.QueryRowContext(ctx, `SELECT credential_secret_id,address,port,proxy_type,enabled,extract(epoch from updated_at)::text FROM proxy_park_items WHERE project_id=$1 AND id=$2 AND archived_at IS NULL FOR UPDATE`, project, id).Scan(&secret, &prev.Address, &prev.Port, &prev.Type, &enabled, &prev.Version); err == sql.ErrNoRows {
			http.NotFound(w, r)
			return
		} else if err != nil {
			storageFailure(w)
			return
		}
		if form.Version != "" && form.Version != prev.Version {
			writeJSON(w, 409, map[string]string{"error": "Прокси уже изменён. Обновите список перед сохранением."})
			return
		}
		reset = prev.Address != form.Address || prev.Port != form.Port || prev.Type != form.Type
		if secret.Valid && form.Username == "" && reset {
			invalid("При смене сервера укажите данные входа заново.")
			return
		}
	}
	if form.Enabled != nil {
		reset = reset || enabled != *form.Enabled
		enabled = *form.Enabled
	}
	if form.Username != "" {
		reset = true
		if a.Secrets == nil {
			storageFailure(w)
			return
		}
		secret = sql.NullString{Valid: true, String: "flow-proxy:" + project + ":" + id}
		raw, _ := json.Marshal(map[string]string{"user": form.Username, "pass": form.Password})
		if a.Secrets.WithTx(tx).Put(ctx, secret.String, "flow_proxy", raw, map[string]any{"project": project, "item": id}) != nil {
			storageFailure(w)
			return
		}
	}
	q := `INSERT INTO proxy_park_items(id,project_id,group_id,name,proxy_type,address,port,credential_secret_id,enabled) VALUES($1,$2,nullif($3,''),$4,$5,$6,$7,$8,$9)`
	if update {
		q = `UPDATE proxy_park_items SET group_id=nullif($3,''),name=$4,proxy_type=$5,address=$6,port=$7,credential_secret_id=$8,enabled=$9,
			updated_at=greatest(clock_timestamp(),updated_at+interval '1 microsecond')`
		if reset {
			q += `,health_status='unknown',latency_ms=NULL,last_checked_at=NULL,public_ip='',last_error='',country_code='',country_name='',city='',provider=''`
		}
		q += ` WHERE id=$1 AND project_id=$2`
	}
	q += ` RETURNING health_status,extract(epoch from updated_at)::text`
	if e = tx.QueryRowContext(ctx, q, id, project, form.Group, form.Name, form.Type, form.Address, form.Port, secret, enabled).Scan(&form.Health, &form.Version); e != nil {
		parkWriteFailure(w, e, "В проекте уже есть прокси с таким адресом, портом и протоколом.")
		return
	}
	if e = tx.Commit(); e != nil {
		storageFailure(w)
		return
	}
	form.ID = id
	form.Credentials = secret.Valid
	form.Proxy.Enabled = enabled
	writeJSON(w, 200, struct {
		flowconfig.Proxy
		Version string `json:"version"`
	}{form.Proxy, form.Version})
}
