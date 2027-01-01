package nativeengine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2-sdk/nodediag"
	"github.com/looksmm/AxottleV2-sdk/selfsteal"
)

type siteReadiness struct {
	CDN            *flowconfig.YandexOrigin `json:"yandex_cdn,omitempty"`
	Node           string                   `json:"node_id"`
	Name           string                   `json:"node_name"`
	IP             string                   `json:"node_ip"`
	Domain         string                   `json:"domain"`
	DomainBound    bool                     `json:"domain_bound"`
	Online         bool                     `json:"agent_online"`
	Status         string                   `json:"agent_status"`
	DNS            bool                     `json:"dns_resolves"`
	TLS            bool                     `json:"ssl_valid"`
	Expires        *time.Time               `json:"cert_not_after,omitempty"`
	Days           int                      `json:"cert_days_left"`
	CanEnable      bool                     `json:"can_enable"`
	Reasons        []map[string]string      `json:"reasons"`
	LocalTLS       bool                     `json:"local_tls"`
	SiteFirewall   bool                     `json:"site_https_ufw,omitempty"`
	agent, project string
}

func (a *APIPlane) siteReadiness(ctx context.Context, id string) (siteReadiness, error) {
	v := siteReadiness{Node: id, Reasons: []map[string]string{}}
	var raw, cdnRaw string
	var capable, cdnCapable bool
	err := a.db.QueryRowContext(ctx, `
 SELECT n.project_id,n.name,coalesce(n.ip,''),lower(coalesce(n.domain,'')),coalesce(d.cert_not_after,n.cert_not_after),
 coalesce(a.id,''),coalesce(a.status,'missing'), coalesce(a.status='online' AND a.last_heartbeat_at>now()-interval '2 minutes',false),
 coalesce(a.capabilities_json->>'can_site_install',a.capabilities_json->>'can_manage_systemd','false')='true',
 coalesce(a.capabilities_json->>'can_site_local_tls','false')='true',
 coalesce(a.capabilities_json->>'can_site_cdn','false')='true',coalesce(n.domain_config_json->'yandex_cdn','null'::jsonb)::text,
 coalesce((SELECT json_agg(ip)::text FROM node_ips WHERE node_id=n.id AND present AND NOT standby),'[]')
 FROM nodes n LEFT JOIN agents a ON a.node_id=n.id
 LEFT JOIN node_domains d ON d.node_id=n.id AND lower(d.domain)=lower(n.domain)
 WHERE n.id=$1 AND n.status<>'removed'`, id).Scan(&v.project, &v.Name, &v.IP, &v.Domain, &v.Expires, &v.agent, &v.Status, &v.Online, &capable, &v.LocalTLS, &cdnCapable, &cdnRaw, &raw)
	if err != nil {
		return v, err
	}
	problem := func(code, msg string) { v.Reasons = append(v.Reasons, map[string]string{"code": code, "message": msg}) }
	switch {
	case v.agent == "":
		problem("agent_missing", "Агент ещё не подключён.")
	case !v.Online:
		v.Status = "offline"
		problem("agent_offline", "Нет свежего отчёта агента.")
	case !capable:
		problem("agent_capability_missing", "Агент не разрешает установку сайтов.")
	}
	if cdnRaw != "null" {
		v.LocalTLS = false
		if json.Unmarshal([]byte(cdnRaw), &v.CDN) != nil || v.CDN == nil || !v.CDN.Valid(id, v.Domain) {
			problem("cdn_invalid", "Проверьте привязку домена к источнику CDN.")
		} else if !cdnCapable {
			problem("cdn_agent_required", "Обновите агент ноды для управления сайтом CDN.")
		}
	}
	var ips []string
	if err = json.Unmarshal([]byte(raw), &ips); err != nil {
		return v, err
	}
	known := map[netip.Addr]bool{}
	for _, ip := range append(ips, v.IP) {
		if setupAddress(ip) {
			known[netip.MustParseAddr(ip)] = true
		}
	}
	v.DomainBound = len(v.Domain) <= 253 && installHost.MatchString(v.Domain) && !strings.HasSuffix(v.Domain, ".local") && !strings.HasSuffix(v.Domain, ".internal")
	switch {
	case !v.DomainBound:
		problem("no_domain", "Укажите домен ноды.")
		problem("dns_lookup_failed", "Для проверки DNS нужен домен.")
	case len(known) == 0:
		problem("no_ip", "У ноды нет публичного IP.")
	default:
		lookup := net.DefaultResolver.LookupHost
		if a.install != nil && a.install.lookup != nil {
			lookup = a.install.lookup
		}
		dnsCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		addresses, e := lookup(dnsCtx, v.Domain+".")
		cancel()
		if e != nil || len(addresses) == 0 {
			problem("dns_lookup_failed", "Не удалось получить адреса домена. Повторите проверку.")
		} else {
			v.DNS = true
			for _, s := range addresses {
				ip, e := netip.ParseAddr(s)
				if e != nil || !known[ip.Unmap()] {
					v.DNS = false
					problem("dns_mismatch", "Проверьте записи A и AAAA. Один из адресов не принадлежит ноде.")
					break
				}
			}
		}
	}
	switch {
	case v.Expires == nil || !v.DomainBound:
		problem("ssl_missing", "Выпустите сертификат домена.")
	case !v.Expires.After(time.Now()):
		problem("ssl_expired", "Срок действия сертификата истёк.")
	default:
		v.TLS = true
		v.Days = int(time.Until(*v.Expires) / (24 * time.Hour))
	}
	v.CanEnable = len(v.Reasons) == 0
	return v, nil
}

func (a *APIPlane) siteDeployments(ctx context.Context, project, node string) ([]map[string]any, error) {
	rows, err := a.db.QueryContext(ctx, `
 SELECT jsonb_build_object('id',d.id,'node_id',d.node_id,'node_name',n.name,'template_id',d.template_id,
 'template',jsonb_build_object('id',t.id,'slug',t.slug,'name',t.name),'domain',d.domain,'enabled',d.enabled,
 'deploy_status',d.deploy_status,'deployed_path',d.deployed_path,'web_server',d.web_server,'service_type',d.service_type,
 'metadata',d.metadata_json,'last_deployed_at',d.last_deployed_at,'last_checked_at',d.last_checked_at,'created_at',d.created_at,'updated_at',d.updated_at)
 FROM decoy_site_deployments d JOIN nodes n ON n.id=d.node_id LEFT JOIN decoy_site_templates t ON t.id=d.template_id
 WHERE n.project_id=$1 AND n.status<>'removed' AND ($2='' OR n.id=$2)
 ORDER BY (d.enabled AND lower(d.domain)=lower(n.domain)) DESC,d.updated_at DESC,d.id`, project, node)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []map[string]any{}
	for rows.Next() {
		var raw []byte
		var item map[string]any
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

func (a *APIPlane) handleGetNodeSelfsteal(w http.ResponseWriter, r *http.Request, node string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("selfsteal.view") && !op.Can("selfsteal.manage") && !op.Can("nodes.view") && !op.Can("nodes.operate") {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return
	}
	project, code := a.verifyNodeAccess(r.Context(), op, r, node)
	if code != 200 {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	v, err := a.siteReadiness(r.Context(), node)
	if err != nil || v.project != project {
		storageFailure(w)
		return
	}
	list, err := a.siteDeployments(r.Context(), project, node)
	if err != nil {
		storageFailure(w)
		return
	}
	var dep map[string]any
	if len(list) > 0 && list[0]["enabled"] == true && strings.EqualFold(strField(list[0], "domain"), v.Domain) {
		dep = list[0]
		v.SiteFirewall = a.canPublishSiteHTTPS(r.Context(), op, v)
	}
	response := map[string]any{"validation": v, "deployment": dep, "deployments": list, "items": list}
	if dep != nil && (op.Can("health.view") || op.Can("health.manage")) {
		response["diagnostics"] = a.siteChecks(r.Context(), v)
	}
	w.Header().Set("X-Axottle-Engine", "native-go")
	writeJSON(w, 200, response)
}

var errSiteBusy = errors.New("На этой ноде уже выполняется установка или удаление сайта.")
var errSiteBundle = errors.New("Для этого шаблона нет файлов в текущей версии Axottle.")
var errSiteChanged = errors.New("Данные ноды изменились. Повторите проверку.")

// Serialize the fresh validation snapshot, deployment record and targeted task.
// Progress is finalized by the authenticated agent result, even if the browser leaves.
func (a *APIPlane) scheduleSite(ctx context.Context, v siteReadiness, template, actor string) (string, error) {
	return a.scheduleRecipeSite(ctx, v, template, actor, "")
}

func (a *APIPlane) scheduleRecipeSite(ctx context.Context, v siteReadiness, template, actor, recipe string) (string, error) {
	if !v.CanEnable || v.agent == "" || v.Domain == "" {
		return "", errSiteChanged
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	cdn, err := json.Marshal(v.CDN)
	if err != nil {
		return "", err
	}
	var locked string
	err = tx.QueryRowContext(ctx, `SELECT n.id FROM nodes n JOIN agents a ON a.node_id=n.id WHERE n.id=$1 AND n.project_id=$2 AND n.status<>'removed' AND n.management_mode IS DISTINCT FROM 'agentless' AND lower(n.domain)=$3 AND n.ip=$4
 AND coalesce(n.domain_config_json->'yandex_cdn','null'::jsonb)=$6::jsonb
 AND ($6::jsonb='null'::jsonb OR a.capabilities_json->>'can_site_cdn'='true')
 AND a.id=$5 AND a.status='online' AND a.last_heartbeat_at>now()-interval '2 minutes' FOR UPDATE OF n`, v.Node, v.project, v.Domain, v.IP, v.agent, string(cdn)).Scan(&locked)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errSiteChanged
	}
	if err != nil {
		return "", err
	}
	if recipe != "" {
		task, err := existingCDNTask(ctx, tx, v, template, recipe)
		if err != nil || task != "" {
			return task, err
		}
	}
	if err = checkSiteQueue(ctx, tx, v.Node); err != nil {
		return "", err
	}
	var id, old string
	err = tx.QueryRowContext(ctx, `SELECT id,template_id FROM decoy_site_deployments WHERE node_id=$1 AND lower(domain)=$2 ORDER BY enabled DESC,updated_at DESC LIMIT 1 FOR UPDATE`, v.Node, v.Domain).Scan(&id, &old)
	if errors.Is(err, sql.ErrNoRows) {
		id = "decoy_" + randomHex(12)
	} else if err != nil {
		return "", err
	}
	if template == "" {
		template = old
	}
	var slug, name string
	err = tx.QueryRowContext(ctx, `SELECT slug,name FROM decoy_site_templates WHERE id=$1 AND status IN ('active','available')`, template).Scan(&slug, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errSiteBundle
	}
	if err != nil {
		return "", err
	}
	files := selfsteal.Files(slug)
	if len(files) == 0 {
		return "", errSiteBundle
	}
	content, _ := json.Marshal(files)
	version := fmt.Sprintf("v%x", sha256.Sum256(content))[:21]
	task := "tk_" + randomHex(12)
	now := time.Now().UTC()
	payload := map[string]any{"axottle_expected_agent_id": v.agent, "slug": slug, "domain": v.Domain, "web_server": "nginx", "deployment_id": id, "version": version, "keep_versions": 3, "files": files,
		"metadata": map[string]any{"deployment_id": id, "template_id": template, "template_name": name, "scheduled_by": actor, "scheduled_at": now}}
	if v.CDN != nil {
		payload["yandex_cdn"] = v.CDN
		payload["cdn_node_id"] = v.Node
	} else if v.LocalTLS {
		payload["local_tls"] = true
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	if err = validateTaskSize(task, "decoy.install", body); err != nil {
		return "", err
	}
	meta, _ := json.Marshal(map[string]any{"last_task_id": task, "last_task_kind": "decoy.install", "last_task_status": "pending", "last_install_scheduled_at": now, "requested_template_id": template})
	_, err = tx.ExecContext(ctx, `INSERT INTO decoy_site_deployments(id,node_id,template_id,domain,enabled,web_server,deploy_status,metadata_json)
 VALUES($1,$2,$3,$4,true,'nginx','installing',$5::jsonb) ON CONFLICT(id) DO UPDATE SET deploy_status='installing',metadata_json=(decoy_site_deployments.metadata_json - 'remove_task_id' - 'remove_error') || excluded.metadata_json,updated_at=now()`, id, v.Node, template, v.Domain, string(meta))
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_tasks(id,node_id,kind,payload_json,status,created_by) VALUES($1,$2,'decoy.install',$3::jsonb,'pending',$4)`, task, v.Node, string(body), actor)
	if err != nil {
		return "", err
	}
	if recipe != "" {
		// Persist the task receipt and the enqueue atomically, before an agent can take it.
		result, err := tx.ExecContext(ctx, `UPDATE node_install_recipes SET params=jsonb_set(params,'{cdn_task_id}',to_jsonb($3::text)),updated_at=now() WHERE node_id=$1 AND id=$2 AND status='running'`, v.Node, recipe, task)
		if err != nil || !oneSetupRow(result) {
			return "", errSiteChanged
		}
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return task, nil
}

func (a *APIPlane) handleDeployNodeSelfsteal(w http.ResponseWriter, r *http.Request, node string) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	if !op.Can("selfsteal.manage") || !op.Can("nodes.operate") {
		writeJSON(w, 403, map[string]string{"error": "permission required"})
		return
	}
	pid, code := a.verifyNodeAccess(r.Context(), op, r, node)
	if code != 200 {
		writeJSON(w, code, map[string]string{"error": "node unavailable"})
		return
	}
	req := map[string]string{}
	if (r.ContentLength != 0 && decodeJSONLimit(r, &req, 4096) != nil) || len(req) > 1 || (len(req) > 0 && req["template_id"] == "") || (req["template_id"] == "" && !strings.HasSuffix(r.URL.Path, "/deploy")) {
		writeJSON(w, 400, map[string]string{"error": "Укажите ID шаблона."})
		return
	}
	v, err := a.siteReadiness(r.Context(), node)
	if err != nil || v.project != pid {
		storageFailure(w)
		return
	}
	if !v.CanEnable {
		writeJSON(w, 409, map[string]any{"error": v.Reasons[0]["message"], "validation": v})
		return
	}
	task, err := a.scheduleSite(r.Context(), v, req["template_id"], op.Username)
	if err != nil {
		if errors.Is(err, errSiteBusy) || errors.Is(err, errSiteBundle) || errors.Is(err, errSiteChanged) {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		storageFailure(w)
		return
	}
	a.recordAudit(r.Context(), op, "selfsteal.deploy", "node", node, v.Domain, "Поставлена задача установки SelfSteal", true)
	w.Header().Set("X-Axottle-Engine", "native-go")
	if v.CDN == nil && !v.LocalTLS && !a.HasEngine {
		req := siteRequest(r, pid)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
			defer cancel()
			if _, _, _, err := a.waitAgentTask(ctx, node, task, 5*time.Minute); err == nil {
				a.publishNativeSite(req.WithContext(ctx), node, task, false)
			}
		}()
	}
	_, res, msg, err := a.waitAgentTask(r.Context(), node, task, 12*time.Second)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		writeJSON(w, 202, map[string]any{"task_id": task, "status": "installing"})
	case err != nil:
		siteTaskError(w, task, msg)
	default:
		writeJSON(w, 200, map[string]any{"task_id": task, "ok": true, "result": res})
	}
}

func finishSite(ctx context.Context, tx *sql.Tx, node, task, status, raw string) error {
	var id, index, slug, version, template, agent, expected string
	var local, cdn bool
	err := tx.QueryRowContext(ctx, `
 SELECT d.id,p#>>'{files,index.html}',p->>'slug',p->>'version',p#>>'{metadata,template_id}',t.agent_id,p->>'axottle_expected_agent_id',coalesce(p->>'local_tls','false')='true',p ? 'yandex_cdn'
 FROM agent_tasks t CROSS JOIN LATERAL (SELECT t.payload_json AS p) AS payload
 JOIN decoy_site_deployments d ON d.id=p->>'deployment_id' AND d.domain=p->>'domain'
 WHERE t.id=$1 AND d.node_id=$2 AND d.metadata_json->>'last_task_id'=$1 AND d.deploy_status='installing' FOR UPDATE OF d`, task, node).Scan(&id, &index, &slug, &version, &template, &agent, &expected, &local, &cdn)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	path := "/var/lib/axottle/decoy-sites/" + slug + "/current"
	var res map[string]any
	if status == "succeeded" && (agent != expected || json.Unmarshal([]byte(raw), &res) != nil || strField(res, "slug") != slug || strField(res, "deployment_id") != id || strField(res, "active_version") != version || strField(res, "deployed_path") != path || local && res["local_tls"] != true || cdn && res["cdn_site"] != true) {
		status = "failed"
		if _, err = tx.ExecContext(ctx, `UPDATE agent_tasks SET status='failed',error_message='Агент не подтвердил версию или адрес установленного сайта.' WHERE id=$1`, task); err != nil {
			return err
		}
	}
	meta := map[string]any{"last_task_status": status}
	if status == "succeeded" {
		meta["active_version"] = version
		meta["local_tls"] = local
		meta["cdn_site"] = cdn
		meta["native_index_sha256"] = fmt.Sprintf("%x", sha256.Sum256([]byte(index)))
		meta["files_written"] = res["files_written"]
	}
	update, _ := json.Marshal(meta)
	_, err = tx.ExecContext(ctx, `UPDATE decoy_site_deployments SET
 deploy_status=CASE WHEN $2 THEN 'deployed' ELSE 'failed' END,
 enabled=enabled OR $2,template_id=CASE WHEN $2 THEN $3 ELSE template_id END,
 deployed_path=CASE WHEN $2 THEN $4 ELSE deployed_path END,
 web_server=CASE WHEN $2 THEN 'nginx' ELSE web_server END,
 last_deployed_at=CASE WHEN $2 THEN now() ELSE last_deployed_at END,
 metadata_json=(metadata_json-'requested_template_id'-'last_error'-'last_verify_error') || $5::jsonb,updated_at=now() WHERE id=$1`, id, status == "succeeded", template, path, string(update))
	return err
}

// Keep the operator's project and session for the bounded operation, never
// the wizard request body (which contains the one-time SSH credentials).
func siteRequest(src *http.Request, project string) *http.Request {
	req := &http.Request{Header: make(http.Header), Host: src.Host}
	copyForwardAuthHeaders(req, src)
	if origin := src.Header.Get("Origin"); origin != "" {
		req.Header.Set("Origin", origin)
	} else if ref := src.Header.Get("Referer"); ref != "" {
		req.Header.Set("Referer", ref)
	}
	req.Header.Set("X-Axottle-Project", project)
	return req
}

func (a *APIPlane) publishNativeSite(req *http.Request, node, task string, wait bool) string {
	return nodediag.PublishNative(req, node, task, func(r *http.Request, path string, out any) int {
		code, _ := a.TryReadJSON(r, path, out)
		return code
	}, func(r *http.Request, path string, body, out any) int {
		code, _ := a.TryPostJSON(r, path, body, out)
		return code
	}, wait)
}

// Only the wizard that initialized a fresh UFW may complete its public
// HTTPS setup later. Never adopt a pre-existing firewall or infer ownership
// from a checkbox. A missing receipt disables automation.
func (a *APIPlane) canPublishSiteHTTPS(ctx context.Context, op *Operator, v siteReadiness) bool {
	if !v.CanEnable || v.CDN != nil || v.LocalTLS || !v.Online || v.agent == "" || !canCheckSecurity(op) || !op.Can("selfsteal.manage") {
		return false
	}
	var owned bool
	err := a.db.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM nodes n JOIN agents a ON a.node_id=n.id
 JOIN node_install_recipes r ON r.node_id=n.id AND r.mode='native_ssh' AND r.status='success'
 JOIN agent_enrollment_tokens e ON e.id=r.id AND e.node_id=n.id AND e.project_id=n.project_id AND e.used_by_agent=a.id
 JOIN node_install_steps s ON s.recipe_id=r.id AND s.type='ufw.bootstrap' AND s.status='success'
 JOIN agent_tasks t ON t.node_id=n.id AND t.agent_id=a.id AND t.kind='ufw.bootstrap'
 WHERE n.id=$1 AND n.project_id=$2 AND a.id=$3 AND n.ip=$4 AND lower(n.domain)=$5
 AND n.status='active' AND n.management_mode='axottle_managed' AND n.node_port<>443
 AND r.params->>'setup_ufw'='true' AND r.params->>'ip'=n.ip AND r.params->>'node_port'=n.node_port::text
 AND t.created_by='axottle-install' AND t.status='succeeded' AND t.created_at BETWEEN s.started_at AND s.finished_at
 AND t.payload_json->>'axottle_expected_agent_id'=a.id AND t.payload_json->>'https'='false'
 AND t.payload_json->>'ssh_port'<>'443' AND t.result_json @> '{"active":true,"changed":true}'::jsonb
 AND NOT (t.result_json ? 'existing')
 AND NOT EXISTS(SELECT 1 FROM agent_tasks m WHERE m.node_id=n.id AND m.created_at>t.created_at
 AND m.kind IN ('ufw.delete_rule','ufw.set_policy','ufw.service_action','ufw.bootstrap') AND m.status NOT IN ('failed','canceled'))
 )`, v.Node, v.project, v.agent, v.IP, v.Domain).Scan(&owned)
	return err == nil && owned
}
