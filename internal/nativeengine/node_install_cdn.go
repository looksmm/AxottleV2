package nativeengine

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"time"

	"github.com/looksmm/axottle/internal/cdnsite"
	"github.com/looksmm/axottle/internal/flowconfig"
	"github.com/looksmm/axottle/internal/selfsteal"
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

func (j *setupJob) setupCDNSite(ctx context.Context) error {
	v, err := j.api.siteReadiness(ctx, j.node)
	if err != nil || v.agent != j.agent || v.project != j.project || v.Domain != j.q.Domain || v.CDN == nil || v.CDN.Address != j.q.CDN {
		return errors.New("Не удалось подтвердить привязку сайта CDN к ноде.")
	}
	if !v.CanEnable {
		return errors.New(v.Reasons[0]["message"])
	}
	template, err := j.cdnTemplate(ctx)
	if err != nil {
		return err
	}
	task, err := j.api.scheduleSite(ctx, v, template, j.op.Username)
	if err != nil {
		return errors.New("Не удалось запланировать установку сайта CDN. Проверьте шаблон и журнал агента.")
	}
	if _, _, _, err = j.api.waitAgentTask(ctx, j.node, task, 3*time.Minute); err != nil {
		return errors.New("Агент не подтвердил сайт CDN по HTTPS. Проверьте задачу " + task + " в карточке ноды.")
	}
	return nil
}
