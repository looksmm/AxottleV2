package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/looksmm/AxottleV2/internal/flowconfig"
)

// Serialize changes to instances and pools, including concurrent additions
// to previously empty membership sets. Read after acquiring the lock.
func validateParkHA(ctx context.Context, tx *sql.Tx, project, id string, spec flowconfig.HASpec, update bool) (string, error) {
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('flow.haproxy'),hashtext($1))`, project); err != nil {
		return "", err
	}
	if spec.Pool != nil {
		return validateParkMembers(ctx, tx, project, spec)
	}
	ids, ports := map[string]bool{}, map[int]bool{}
	if len(spec.Instance.Listeners) == 0 {
		return "Добавьте хотя бы один порт сервера.", nil
	}
	for i, l := range spec.Instance.Listeners {
		if strings.TrimSpace(l.ID) == "" || ids[l.ID] {
			return fmt.Sprintf("Порт №%d. Проверьте идентификатор порта.", i+1), nil
		}
		normalized, ok := spec.Listener(l.ID, "")
		if !ok {
			return fmt.Sprintf("Порт №%d. Проверьте номер порта и адреса.", i+1), nil
		}
		if ports[normalized.Port] {
			return fmt.Sprintf("Порт TCP/%d указан дважды.", normalized.Port), nil
		}
		if l.Max < 0 || l.Shaping.Upload < 0 || l.Shaping.Download < 0 || l.Shaping.Upload > 100000 || l.Shaping.Download > 100000 {
			return fmt.Sprintf("Порт TCP/%d. Проверьте лимиты подключений и скорости.", normalized.Port), nil
		}
		ids[l.ID], ports[normalized.Port] = true, true
	}
	if !update {
		return "", nil
	}
	var old []byte
	err := tx.QueryRowContext(ctx, `SELECT spec_json FROM haproxy_park_resources WHERE project_id=$1 AND id=$2 AND kind='instance' FOR UPDATE`, project, id).Scan(&old)
	if err == sql.ErrNoRows {
		return "Сервер HAProxy недоступен.", nil
	}
	if err != nil {
		return "", err
	}
	var before flowconfig.HASpec
	if err = json.Unmarshal(old, &before); err != nil {
		return "", err
	}
	if before.Instance == nil {
		return "Проверьте настройки сервера.", nil
	}
	var removed []string
	for _, l := range before.Instance.Listeners {
		if !ids[l.ID] {
			removed = append(removed, l.ID)
		}
	}
	if len(removed) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(removed)
	if err != nil {
		return "", err
	}
	var used bool
	err = tx.QueryRowContext(ctx, parkSourceSQL+`, removed AS (SELECT jsonb_array_elements_text($3::jsonb) AS listener)
 SELECT EXISTS (
 SELECT FROM haproxy_park_resources h CROSS JOIN LATERAL jsonb_array_elements(h.spec_json#>'{pool,members}') m
 WHERE h.project_id=$1 AND h.kind='pool' AND m->>'instance_id'=$2 AND m->>'listener_id' IN (SELECT listener FROM removed)
 UNION ALL
 SELECT FROM (SELECT kind,data FROM blocks UNION ALL SELECT kind,data FROM transit) t
 WHERE t.kind='l4_relay' AND t.data->>'haproxy_resource_id'=$2 AND t.data->>'haproxy_listener_id' IN (SELECT listener FROM removed)
 )`, project, id, string(raw)).Scan(&used)
	if err != nil {
		return "", err
	}
	if used {
		return "Этот порт ещё используется в пуле или Flow. Сначала замените привязку.", nil
	}
	return "", nil
}

func validateParkMembers(ctx context.Context, tx *sql.Tx, project string, spec flowconfig.HASpec) (string, error) {
	members := spec.Pool.Members
	if len(members) == 0 || len(members) > 128 {
		return "Выберите от 1 до 128 серверов HAProxy.", nil
	}
	switch spec.Pool.Balance {
	case "", "roundrobin", "leastconn", "source", "first", "random", "static-rr":
	default:
		return "Проверьте режим балансировки HAProxy.", nil
	}
	if spec.Pool.Interval < 0 || spec.Pool.Interval > 3600000 || spec.Pool.Rise < 0 || spec.Pool.Fall < 0 {
		return "Проверьте интервал и пороги проверки HAProxy.", nil
	}
	raw, err := json.Marshal(members)
	if err != nil {
		return "", err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,name,spec_json FROM haproxy_park_resources
 WHERE project_id=$1 AND kind='instance' AND node_id=spec_json#>>'{instance,node_id}'
 AND id IN (SELECT m->>'instance_id' FROM jsonb_array_elements($2::jsonb) m)`, project, string(raw))
	if err != nil {
		return "", err
	}
	defer rows.Close()
	type server struct {
		name string
		spec flowconfig.HASpec
	}
	servers := map[string]server{}
	for rows.Next() {
		var srv server
		var id string
		var data []byte
		if err := rows.Scan(&id, &srv.name, &data); err != nil {
			return "", err
		}
		if err := json.Unmarshal(data, &srv.spec); err != nil {
			return "", err
		}
		servers[id] = srv
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	used := map[string]bool{}
	for i, m := range members {
		if m.Weight < 0 || m.Weight > 256 {
			return fmt.Sprintf("Участник №%d. Допустимый вес от 0 до 256.", i+1), nil
		}
		srv, ok := servers[m.Instance]
		if !ok || srv.spec.Instance == nil {
			return fmt.Sprintf("Участник №%d. Выберите доступный сервер HAProxy.", i+1), nil
		}
		if _, ok := srv.spec.Listener(m.Listener, ""); !ok {
			return fmt.Sprintf("Участник №%d «%s». Выберите существующий порт сервера.", i+1, srv.name), nil
		}
		node := srv.spec.Instance.Node
		if used[node] {
			return fmt.Sprintf("«%s». Нода может участвовать в пуле только один раз.", srv.name), nil
		}
		used[node] = true
	}
	return "", nil
}
