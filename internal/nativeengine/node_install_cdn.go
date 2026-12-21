package nativeengine

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-sdk/cdnsite"
	"github.com/looksmm/AxottleV2-sdk/flowconfig"
	"github.com/looksmm/AxottleV2-sdk/selfsteal"
)

//go:embed node_install_cdn.sh
var installCDNScript string

var installCDN = strings.Replace(installCDNScript, "@CDN_VHOST@\n", cdnsite.ShellTemplate(), 1)

func (q setupRequest) validCDN() bool {
	if q.CDN == "" {
		return q.CDNSite == ""
	}
	if len(selfsteal.Files(q.CDNSite)) == 0 {
		return false
	}
	y := flowconfig.NewYandexOrigin("check", q.Domain, q.CDN)
	ip, e := netip.ParseAddr(q.IP)
	if e != nil || !ip.Is4() || !y.Valid("check", q.Domain) || q.Mode != "create_new" || !q.Primary || q.Standby || q.Inkdown || !q.UFW || q.Cert != "auto_issue" || len(q.APIFrom) == 0 {
		return false
	}
	for _, p := range []int{q.NodePort, q.Port} {
		switch p {
		case 80, 443, flowconfig.YandexPort:
			return false
		}
	}
	return true
}

func (j *setupJob) prepareCDN(ctx context.Context) error {
	return j.cdnSSH(ctx, "prepare", make(setupTail, 128))
}
func (j *setupJob) publishCDN(ctx context.Context) error {
	defer j.client.Close()
	return j.cdnSSH(ctx, "publish", make(setupTail, 128))
}
func cdnExpiry(report setupTail) (time.Time, error) {
	_, s, ok := strings.Cut(string(report), "AXO_EXPIRY=")
	s, tail, _ := strings.Cut(s, "\n")
	expiry, err := time.Parse(time.RFC3339, s)
	if !ok || tail != "AXO_CDN_OK\n" || err != nil || !expiry.After(time.Now()) {
		return time.Time{}, errors.New("Не удалось подтвердить срок действия сертификата источника.")
	}
	return expiry, nil
}

func (j *setupJob) cdnSSH(ctx context.Context, action string, report setupTail) error {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()
	y := flowconfig.NewYandexOrigin(j.node, j.q.Domain, j.q.CDN)
	if !y.Valid(j.node, j.q.Domain) || j.client == nil {
		return errors.New("Не удалось подтвердить параметры источника CDN.")
	}
	args := strings.Join([]string{action, y.Origin, y.Address, y.Path, ""}, "\n")
	if err := setupRun(ctx, j.client, j.q.User, installCDN, strings.NewReader(args), report); err != nil || !strings.HasSuffix(string(report), "AXO_CDN_OK\n") {
		if strings.HasSuffix(string(report), "AXO_CDN_LOG_CONFIG\n") {
			return errors.New("Для CDN нужен штатный nginx.conf из пакета nginx-common. Не удалось подтвердить настройки журнала запросов. Существующая конфигурация сохранена.")
		}
		if action == "issue" {
			return errors.New("Не удалось подтвердить сертификат источника CDN. Проверьте DNS, доступность TCP/80 для HTTP-01 и журнал Certbot.")
		}
		if action == "prepare" {
			return errors.New("Для CDN нужен чистый Debian или Ubuntu со свободными TCP/80, 443, 9003 и доступом к APT. Проверьте Nginx и модуль Certbot.")
		}
		return errors.New("Nginx не подтвердил HTTPS источника CDN. Проверьте сертификат, конфликты сайтов и состояние nginx.service.")
	}
	return nil
}
func (j *setupJob) domainConfig() string {
	if j.q.CDN == "" {
		return "{}"
	}
	raw, _ := json.Marshal(map[string]any{"yandex_cdn": flowconfig.NewYandexOrigin(j.node, j.q.Domain, j.q.CDN)})
	return string(raw)
}

func (j *setupJob) cdnTemplate(ctx context.Context) (string, error) {
	var id string
	if len(selfsteal.Files(j.q.CDNSite)) == 0 {
		return "", errSiteBundle
	}
	err := j.api.db.QueryRowContext(ctx, `SELECT id FROM decoy_site_templates WHERE slug=$1 AND status IN ('active','available') ORDER BY id LIMIT 1`, j.q.CDNSite).Scan(&id)
	if err != nil {
		return "", errSiteBundle
	}
	return id, nil
}

// Allow the five-minute task lease to expire and a second poll to complete.
// This stays below the sixteen-minute stale recipe threshold.
const cdnSiteWait = 12 * time.Minute

func (j *setupJob) cdnSiteTarget(ctx context.Context) (siteReadiness, string, error) {
	v, err := j.api.siteReadiness(ctx, j.node)
	if err != nil || v.agent != j.agent || v.project != j.project || v.IP != j.q.IP || v.Domain != j.q.Domain || v.CDN == nil || v.CDN.Address != j.q.CDN {
		return v, "", errors.New("Не удалось подтвердить привязку сайта CDN к ноде.")
	}
	if !v.CanEnable {
		return v, "", errors.New(v.Reasons[0]["message"])
	}
	template, err := j.cdnTemplate(ctx)
	return v, template, err
}

// Called with the node locked. Reuse an in-flight or verified deployment,
// including a matching manual repair. A different site must not be overwritten.
func existingCDNTask(ctx context.Context, tx *sql.Tx, v siteReadiness, template, recipe string) (string, error) {
	var previous string
	err := tx.QueryRowContext(ctx, `SELECT coalesce(params->>'cdn_task_id','') FROM node_install_recipes r
 WHERE id=$1 AND node_id=$2 AND status='running' AND params->>'cdn_origin'=$3 AND params->>'cdn_address'=$4
 AND EXISTS (SELECT FROM node_install_steps WHERE recipe_id=r.id AND type='cdn.site' AND status='running') FOR UPDATE`, recipe, v.Node, v.Domain, v.CDN.Address).Scan(&previous)
	if err != nil {
		return "", errSiteChanged
	}
	var task, state string
	var matches, deployed bool
	cdn, _ := json.Marshal(v.CDN)
	err = tx.QueryRowContext(ctx, `SELECT coalesce(t.id,''),coalesce(t.status,''),
 coalesce(t.kind='decoy.install' AND t.payload_json->>'axottle_expected_agent_id'=$3 AND t.payload_json->>'deployment_id'=d.id
 AND t.payload_json->>'domain'=$2 AND t.payload_json#>>'{metadata,template_id}'=$4 AND t.payload_json->'yandex_cdn'=$5::jsonb,false),
 coalesce(d.enabled AND d.deploy_status='deployed' AND d.template_id=$4 AND d.metadata_json->>'cdn_site'='true' AND t.agent_id=$3
 AND d.metadata_json->>'active_version'=t.payload_json->>'version',false)
 FROM decoy_site_deployments d LEFT JOIN agent_tasks t ON t.node_id=d.node_id AND t.id=d.metadata_json->>'last_task_id'
 WHERE d.node_id=$1 AND lower(d.domain)=$2 ORDER BY d.enabled DESC,d.updated_at DESC LIMIT 1 FOR UPDATE OF d`, v.Node, v.Domain, v.agent, template, string(cdn)).Scan(&task, &state, &matches, &deployed)
	if errors.Is(err, sql.ErrNoRows) && previous == "" {
		return "", nil
	}
	if err != nil || !matches {
		return "", errSiteChanged
	}
	switch state {
	case "pending", "leased", "running":
		return task, nil
	case "succeeded":
		if deployed {
			return task, nil
		}
	case "failed", "canceled":
		if task == previous {
			return "", nil
		}
	}
	return "", errSiteChanged
}

type siteFailure struct {
	Code    string `json:"code"`
	Task    string `json:"task_id,omitempty"`
	Action  string `json:"action"`
	Message string `json:"-"`
}

func (e *siteFailure) Error() string { return e.Message }
func siteWaitFailure(task string, err error) *siteFailure {
	cause := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		return &siteFailure{"site.timeout", task, "check_task", "Агент не подтвердил завершение в срок. Проверьте задачу перед продолжением установки."}
	case strings.Contains(cause, "шаблон") || strings.Contains(cause, "template"):
		return &siteFailure{"site.template", task, "check_template", "Агент отклонил шаблон. Проверьте его доступность и привязку домена."}
	case strings.Contains(cause, "не подтвердил") || strings.Contains(cause, "https") || strings.Contains(cause, "nginx"):
		return &siteFailure{"site.verify", task, "check_site", "Не подтверждена публикация сайта. Проверьте Nginx и HTTPS источника."}
	case strings.Contains(cause, "canceled"):
		return &siteFailure{"site.canceled", task, "check_task", "Задача отменена. Сверьте состояние сайта перед повтором."}
	default:
		return &siteFailure{"site.agent", task, "check_task", "Не удалось получить подтверждение от агента. Проверьте его состояние и результат задачи."}
	}
}
func (j *setupJob) setupCDNSite(ctx context.Context) error {
	v, template, err := j.cdnSiteTarget(ctx)
	if err != nil {
		if errors.Is(err, errSiteBundle) {
			return &siteFailure{"site.template", "", "check_template", errSiteBundle.Error()}
		}
		return &siteFailure{"site.target", "", "check_site", err.Error()}
	}
	task, err := j.api.scheduleRecipeSite(ctx, v, template, j.op.Username, j.recipe)
	if err != nil {
		if errors.Is(err, errSiteBundle) {
			return &siteFailure{"site.template", "", "check_template", errSiteBundle.Error()}
		}
		if errors.Is(err, errSiteBusy) || errors.Is(err, errSiteChanged) {
			return &siteFailure{"site.conflict", "", "check_site", err.Error()}
		}
		return &siteFailure{"site.queue", "", "check_task", "Не удалось поставить задачу публикации сайта CDN. Проверьте журнал установки."}
	}
	if _, _, _, err = j.api.waitAgentTask(ctx, j.node, task, cdnSiteWait); err != nil {
		return siteWaitFailure(task, err)
	}
	var verified bool
	err = j.api.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM decoy_site_deployments d JOIN nodes n ON n.id=d.node_id
 WHERE d.node_id=$1 AND n.project_id=$2 AND n.domain=$3 AND d.domain=$3 AND n.domain_config_json#>>'{yandex_cdn,address}'=$4
 AND d.template_id=$5 AND d.enabled AND d.deploy_status='deployed' AND d.metadata_json->>'cdn_site'='true' AND d.metadata_json->>'last_task_id'=$6)`, j.node, j.project, v.Domain, v.CDN.Address, template, task).Scan(&verified)
	if err != nil || !verified {
		return &siteFailure{"site.receipt", task, "check_site", "Нода не подтвердила выбранный сайт CDN. Проверьте домен и результат задачи."}
	}
	return nil
}
