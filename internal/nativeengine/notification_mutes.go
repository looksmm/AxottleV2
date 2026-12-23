package nativeengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/looksmm/AxottleV2-engine/runtime/healthstore"
	"github.com/looksmm/AxottleV2-sdk/availability"
	"github.com/looksmm/AxottleV2/internal/regionprobe"
)

const notificationMutesKey = "notification_mutes.v1."

// Scope is compared as a whole. A display name is never used for matching.
type notificationScope struct {
	Source string `json:"source"`
	Port   int    `json:"port"`
	SiteID string `json:"site_id"`
	Region string `json:"region"`
}

type notificationOption struct {
	notificationScope
	Label string `json:"label"`
}

type notificationRule struct {
	notificationOption
	ID      string     `json:"id"`
	Author  string     `json:"author,omitempty"`
	Reason  string     `json:"reason,omitempty"`
	Created time.Time  `json:"created_at"`
	Expires *time.Time `json:"expires_at"`
}

type notificationRules struct {
	Project string             `json:"project"`
	Node    string             `json:"node_id"`
	Rules   []notificationRule `json:"rules"`
}

type notificationView struct {
	notificationRules
	Now     time.Time            `json:"now"`
	Ready   bool                 `json:"ready"`
	Manage  bool                 `json:"can_manage"`
	Options []notificationOption `json:"options"`
}

type notificationChange struct {
	notificationScope
	Project string `json:"project"`
	Node    string `json:"node_id"`
	Action  string `json:"action"`
	ID      string `json:"id"`
	Seconds *int   `json:"seconds"`
	Reason  string `json:"reason"`
}

func (q notificationChange) valid() bool {
	switch q.Action {
	case "revoke":
		return agentIDPattern.MatchString(q.ID) && q.notificationScope == (notificationScope{}) && q.Seconds == nil && q.Reason == ""
	case "create":
		if q.ID != "" || q.Seconds == nil || !slices.Contains([]int{0, 3600, 86400, 604800}, *q.Seconds) ||
			q.Reason == "" || utf8.RuneCountInString(q.Reason) > 300 || strings.IndexFunc(q.Reason, unicode.IsControl) >= 0 {
			return false
		}
		if q.Source == regionprobe.IW || q.Source == regionprobe.Lab {
			return q.Port > 0 && q.Port <= 65535 && (q.SiteID == "" || q.Region == "") &&
				(q.SiteID == "" || agentIDPattern.MatchString(q.SiteID)) && utf8.RuneCountInString(q.Region) <= 72
		}
		peer, ok := strings.CutPrefix(q.Source, "peer:")
		return q.Port == 0 && q.SiteID == "" && q.Region == "" &&
			(q.Source == "core" || q.Source == "xray" || ok && agentIDPattern.MatchString(peer))
	}
	return false
}

// Watch is optional. A missing or incompatible adapter must not make
// revocation impossible, even if its schema changes while this request runs.
func notificationWatchReady(ctx context.Context, tx *sql.Tx, project string) (bool, error) {
	if _, err := tx.ExecContext(ctx, "SAVEPOINT notification_watch"); err != nil {
		return false, err
	}
	var installed, ready bool
	err := tx.QueryRowContext(ctx, `SELECT to_regclass('axottle_watch.runtime') IS NOT NULL AND to_regclass('axottle_watch.scope') IS NOT NULL`).Scan(&installed)
	if err == nil && installed {
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM axottle_watch.runtime r JOIN axottle_watch.scope sc USING(singleton)
 WHERE sc.project_id=$1 AND r.updated_at BETWEEN statement_timestamp()-interval '2 minutes' AND statement_timestamp()+interval '10 seconds'
 AND r.value_json @> '{"notification_filters":true}')`, project).Scan(&ready)
	}
	if err != nil {
		if _, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT notification_watch"); err != nil {
			return false, err
		}
	}
	_, err = tx.ExecContext(ctx, "RELEASE SAVEPOINT notification_watch")
	return ready, err
}

// Match the current node, registration, and relay generation. Use only
// measured sources; never infer a region from a name or from a node's IP.
func pathNotificationOptions(ctx context.Context, tx *sql.Tx, project, node string, now time.Time) ([]notificationOption, error) {
	out := []notificationOption{}
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT s.value_json FROM nodes n
 JOIN system_settings s ON s.key='availability.v1.'||n.id
 WHERE n.id=$1 AND n.project_id=$2 AND n.status='active' AND n.management_mode='axottle_managed' AND n.node_type<>'bot_runner'
 AND s.value_json->>'project'=n.project_id AND s.value_json->>'ip'=coalesce(n.ip::text,'')
 AND s.value_json->>'host'=lower(trim(trailing '.' from coalesce(n.domain,'')))
 AND s.value_json->>'agent'=coalesce((SELECT a.id FROM agents a WHERE a.node_id=n.id ORDER BY enrolled_at DESC,id LIMIT 1),'')
 AND s.updated_at BETWEEN $3::timestamptz-interval '3 minutes' AND $3::timestamptz+interval '10 seconds'
 AND NOT EXISTS(SELECT FROM node_suppressions su WHERE su.node_id=n.id AND su.state='active' AND su.revoked_at IS NULL
 AND (su.expires_at IS NULL OR su.expires_at>$3) AND su.suppress_health)
 AND (n.node_type<>'relay' AND s.value_json->>'relay' IS NULL OR n.node_type='relay' AND EXISTS (
 SELECT FROM core_tcp_relays r WHERE r.node_id=n.id AND r.state='verified' AND r.listen_ip=n.ip AND r.port=n.node_port
 AND s.value_json#>>'{relay,sni}'=r.server_name AND s.value_json#>>'{relay,port}'=r.port::text
 AND s.value_json#>>'{relay,generation}'=((extract(epoch FROM r.updated_at)*1000000)::bigint)::text))`, node, project, now).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var s availability.State
	if json.Unmarshal(raw, &s) != nil {
		return out, nil
	}
	p, _, err := healthstore.Load(ctx, tx)
	if err != nil || !p.Scheduler {
		return out, err
	}
	target := availability.Node{Target: s.Target, Relay: s.Relay}
	fresh := func(key string) bool {
		r := s.Sources[key]
		return !r.Stale && r.Total > 0 && r.OK >= 0 && r.OK <= r.Total &&
			r.At <= now.Unix()+60 && r.At >= now.Unix()-availability.SourceTTL(key, p)
	}
	if p.Front && target.Valid() && fresh("core") {
		out = append(out, notificationOption{notificationScope: notificationScope{Source: "core"}})
	}
	if fresh("xray") {
		out = append(out, notificationOption{notificationScope: notificationScope{Source: "xray"}})
	}
	if !p.Peers || !target.Valid() || target.Relay != nil {
		return out, nil
	}
	var peers []string
	for k := range s.Sources {
		if k != "core" && k != "xray" && k != node && agentIDPattern.MatchString(k) && fresh(k) {
			peers = append(peers, k)
		}
	}
	if len(peers) == 0 {
		return out, nil
	}
	// Match availabilityPeerIDs. A recent observation can outlive a peer's
	// registration or the agent capability that produced it.
	rows, err := tx.QueryContext(ctx, `SELECT n.id,n.name FROM nodes n
 JOIN LATERAL (SELECT status,capabilities_json,last_heartbeat_at,enrolled_at FROM agents
 WHERE node_id=n.id ORDER BY enrolled_at DESC,id LIMIT 1) a ON true
 WHERE n.project_id=$1 AND n.id=ANY($2::text[]) AND coalesce(n.ip::text,'')<>$3 AND n.status='active'
 AND n.management_mode='axottle_managed' AND n.node_type NOT IN ('relay','bot_runner')
 AND a.status='online' AND a.capabilities_json->>'can_check_availability'='true'
 AND a.last_heartbeat_at>=a.enrolled_at
 AND a.last_heartbeat_at BETWEEN $4::timestamptz-interval '2 minutes' AND $4::timestamptz+interval '30 seconds'
 AND NOT EXISTS(SELECT FROM node_suppressions su WHERE su.node_id=n.id AND su.state='active' AND su.revoked_at IS NULL
 AND (su.expires_at IS NULL OR su.expires_at>$4) AND su.suppress_health)
 ORDER BY n.name,n.id`, project, peers, s.IP, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out = append(out, notificationOption{notificationScope: notificationScope{Source: "peer:" + id}, Label: name})
	}
	return out, rows.Err()
}

func readNotificationMutes(ctx context.Context, tx *sql.Tx, project, node string, manage bool) (notificationView, error) {
	v := notificationView{notificationRules: notificationRules{Project: project, Node: node, Rules: []notificationRule{}}, Manage: manage}
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT clock_timestamp(),(SELECT value_json FROM system_settings WHERE key=$1)`,
		notificationMutesKey+node).Scan(&v.Now, &raw)
	if err != nil {
		return v, err
	}
	v.Now = v.Now.UTC()
	if len(raw) > 0 {
		var saved notificationRules
		if err = json.Unmarshal(raw, &saved); err != nil {
			return v, err
		}
		if saved.Project == project && saved.Node == node {
			for _, r := range saved.Rules {
				if r.Expires != nil && !r.Expires.After(v.Now) {
					continue
				}
				if !manage {
					r.Author, r.Reason = "", ""
				}
				v.Rules = append(v.Rules, r)
			}
		}
	}
	v.Ready, err = notificationWatchReady(ctx, tx, project)
	if err != nil {
		return v, err
	}
	v.Options, err = pathNotificationOptions(ctx, tx, project, node, v.Now)
	if err != nil {
		return v, err
	}
	probes, err := regionprobe.MuteOptions(ctx, tx, project, node)
	if err != nil {
		return v, err
	}
	for _, s := range probes {
		v.Options = append(v.Options, notificationOption{notificationScope: notificationScope{Source: s.Source, Port: s.Port, SiteID: s.SiteID, Region: s.Region}, Label: s.Label})
	}
	return v, nil
}

func (v *notificationView) change(q notificationChange, actor string) (notificationRule, string) {
	if q.Action == "revoke" {
		for i, r := range v.Rules {
			if r.ID == q.ID {
				v.Rules = slices.Delete(v.Rules, i, i+1)
				return r, ""
			}
		}
		return notificationRule{}, "Срок правила истёк или его уже отменили."
	}
	if !v.Ready {
		return notificationRule{}, "Watch не подтвердил готовность фильтра уведомлений."
	}
	i := slices.IndexFunc(v.Options, func(o notificationOption) bool { return o.notificationScope == q.notificationScope })
	if i < 0 {
		return notificationRule{}, "Источник проверки недоступен. Обновите список."
	}
	if slices.ContainsFunc(v.Rules, func(r notificationRule) bool { return r.notificationScope == q.notificationScope }) {
		return notificationRule{}, "Для этого источника уже действует правило."
	}
	r := notificationRule{notificationOption: v.Options[i], ID: randomHex(16), Author: actor, Reason: q.Reason, Created: v.Now}
	if *q.Seconds != 0 {
		expires := v.Now.Add(time.Duration(*q.Seconds) * time.Second)
		r.Expires = &expires
	}
	v.Rules = append(v.Rules, r)
	return r, ""
}

func (v notificationRules) save(ctx context.Context, tx *sql.Tx, actor, name, action string, r notificationRule) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO system_settings(key,value_json,updated_at) VALUES($1,$2::jsonb,clock_timestamp())
 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=clock_timestamp()`, notificationMutesKey+v.Node, raw)
	if err != nil {
		return err
	}
	summary := "Отключены уведомления Telegram для источника проверки"
	if action == "revoke" {
		summary = "Отменено правило отключения уведомлений Telegram"
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,resource_name,summary,status,metadata_json,created_at)
 VALUES('admin',$1,$2,'node',$3,$4,$5,'ok',jsonb_build_object('project_id',$6::text,'rule_id',$7::text,'source',$8::text,
 'port',$9::integer,'site_id',$10::text,'region',$11::text,'expires_at',$12::timestamptz),clock_timestamp())`,
		actor, "health.notification_mute."+action, v.Node, name, summary, v.Project, r.ID, r.Source, r.Port, r.SiteID, r.Region, r.Expires)
	return err
}

func (a *APIPlane) notificationMutes(w http.ResponseWriter, r *http.Request) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	write := r.Method == http.MethodPost
	allowed := func(op *Operator) bool {
		return op.Can("nodes.view") && op.Can("health.view") && (!write || op.Can("health.manage"))
	}
	if !allowed(op) {
		fail(403, "Недостаточно прав для управления уведомлениями.")
		return
	}
	project, ok := a.requireProject(w, r, op)
	if !ok {
		return
	}
	var q notificationChange
	lock := " FOR SHARE"
	switch r.Method {
	case http.MethodGet:
		q.Node = r.URL.Query().Get("node_id")
	case http.MethodPost:
		if !securityWrite(r, &q) || q.Project != project {
			fail(400, "Проверьте параметры правила и проект.")
			return
		}
		q.Reason = strings.TrimSpace(q.Reason)
		if !q.valid() {
			fail(400, "Проверьте источник, срок и причину.")
			return
		}
		lock = " FOR NO KEY UPDATE"
	default:
		w.Header().Set("Allow", "GET, POST")
		fail(405, "Метод не поддерживается.")
		return
	}
	if !agentIDPattern.MatchString(q.Node) || len(r.URL.Query()["node_id"]) > 1 || (r.URL.Query().Has("node_id") && r.URL.Query().Get("node_id") != q.Node) {
		fail(400, "Укажите одну ноду.")
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	// Serialize changes even before the first settings row exists. A transfer
	// to another project must not race a write, including a revocation.
	var name string
	err = tx.QueryRowContext(ctx, `SELECT name FROM nodes WHERE id=$1 AND project_id=$2 AND status<>'removed'`+lock, q.Node, project).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		fail(404, "Нода недоступна.")
		return
	}
	if err != nil {
		storageFailure(w)
		return
	}
	current, _, ok := a.authenticateOperator(r, tx)
	if !ok || current.ID != op.ID || !current.allowsResource(r, project) || !allowed(current) {
		fail(403, "Недостаточно прав для управления уведомлениями.")
		return
	}
	v, err := readNotificationMutes(ctx, tx, project, q.Node, current.Can("health.manage"))
	if err != nil {
		storageFailure(w)
		return
	}
	if write {
		rule, msg := v.change(q, current.Username)
		if msg != "" {
			fail(409, msg)
			return
		}
		if err = v.notificationRules.save(ctx, tx, current.Username, name, q.Action, rule); err != nil {
			storageFailure(w)
			return
		}
	}
	if tx.Commit() != nil {
		storageFailure(w)
		return
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, http.StatusOK, v)
}
