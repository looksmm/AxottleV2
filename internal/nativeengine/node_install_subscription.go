package nativeengine

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/subpool"
	"github.com/looksmm/AxottleV2/internal/subpage"
	"golang.org/x/crypto/ssh"
)

//go:embed node_install_subscription.sh
var sshSubscription string

// Only the primary in the same inventory may already use the requested
// domain. IP, name and CDN conflicts are checked independently by reserve.
func (j *setupJob) primaryForStandby() (string, error) {
	if j.q.Mode != "subscription" || j.q.Domain == "" {
		return "", nil
	}
	c, err := subpage.LoadServer(j.project, j.q.Conn)
	if err != nil || c == nil || c.CheckOnly || c.Domain != j.q.Domain || c.Target == j.q.IP {
		return "", err
	}
	return c.Target, nil
}

var (
	subscriptionTLD       = regexp.MustCompile(`\.[a-z]{2,63}$`)
	errSubscriptionAccess = errors.New("Изменились права владельца или подключение Remnawave. Проверьте проект и войдите повторно.")
	errSubscriptionDomain = errors.New("Не удалось зарезервировать домен. Проверьте его назначение в разделе «Агенты и домены».")
)

func (q setupRequest) validSubscription() bool {
	// A pool member needs only an agent. Adopting existing delivery still
	// requires the exact domain recorded by its controller.
	if q.Domain == "" {
		if q.adopt != nil {
			return false
		}
	} else if !subpage.ValidServerDomain(q.Domain) || !subscriptionTLD.MatchString(q.Domain) {
		return false
	}
	return subpage.ValidServerIP(q.IP) &&
		q.Port > 0 && q.Port <= 65535 && q.Port != 80 && q.Port != 443 &&
		q.DNS == "manual" && q.Cert == "none" &&
		q.Node == "" && q.NodePort == 0 && q.Profile == "" && len(q.Inbounds) == 0 &&
		q.CDN == "" && !q.Primary && !q.Standby
}

func canSetupSubscription(op *Operator) bool {
	return op != nil && op.Can("nodes.create") && canSetupDelivery(op)
}

// Domains on the partner gateway need not appear in nodes.domain. Check
// before SSH and serialize registration with concurrent pool assignments.
func (q setupRequest) checkSubscriptionDomain(ctx context.Context, db bindingReader, lock bool) error {
	if q.Domain == "" || q.adopt != nil {
		return nil
	}
	entry, err := subpool.Read(ctx, db, q.Domain, lock)
	if err != nil || entry.Domain != "" {
		return errSubscriptionDomain
	}
	return nil
}

// Recheck the exact requesting session and project connection under the
// installation lock. Login and server inspection may outlive the HTTP request.
func (j *setupJob) lockSubscriptionAccess(ctx context.Context, tx *sql.Tx) error {
	var base string
	var grants []byte
	err := tx.QueryRowContext(ctx, `SELECT c.api_url,a.permissions
 FROM remnawave_connections c, sessions s JOIN admins a ON s.admin_id=a.id
 WHERE c.project_id=$1 AND c.id=$2 AND a.id=$3 AND a.status='active' AND a.is_bootstrap_superuser
 AND s.token_hash=$4 AND s.expires_at>clock_timestamp() FOR SHARE OF a,s,c`,
		j.project, j.q.Conn, j.op.ID, j.ownerSessionHash).Scan(&base, &grants)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	server := subpage.Server{Domain: j.q.Domain}
	owner := Operator{IsBootstrapSuperuser: true}
	if err != nil || subscriptionPanelURL(server, base) == "" || json.Unmarshal(grants, &owner.Permissions) != nil || !canSetupSubscription(&owner) {
		return errSubscriptionAccess
	}
	return j.q.checkSubscriptionDomain(ctx, tx, true)
}

func (j *setupJob) prepareSubscription(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()
	result := make(setupTail, 64)
	err := setupRun(ctx, j.client, j.q.User, sshReadiness+sshSubscription, strings.NewReader("prepare\n"+j.q.IP+"\n"), result)
	if err == nil && strings.HasSuffix(string(result), "AXO_SUB_READY\n") {
		return nil
	}
	if ctx.Err() != nil {
		return errors.New("Превышено время подготовки сервера подписок. Проверьте доступ к репозиториям Ubuntu.")
	}
	var exit *ssh.ExitError
	if errors.As(err, &exit) {
		return subscriptionSetupError(exit.ExitStatus())
	}
	return errors.New("Нет подтверждения подготовки сервера подписок. Проверьте соединение SSH и журнал установки.")
}

// Do not confuse the registration of an agent with support for delivery,
// or with a completed installation of the Subscription Page itself.
func (j *setupJob) verifySubscriptionAgent(ctx context.Context) error {
	tx, err := j.api.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("Не удалось проверить возможности агента сервера подписок.")
	}
	defer tx.Rollback()
	target, err := lockRoleTarget(ctx, tx, &subpage.Server{
		Project: j.project, Connection: j.q.Conn, Target: j.q.IP, TargetNodeID: j.node, TargetAgentID: j.agent,
	})
	if err != nil || target.State != "ready" {
		return errors.New("Агент не подтвердил поддержку сервера подписок. Проверьте регистрацию, версию агента и права на управление службами и пакетами.")
	}
	return nil
}

func subscriptionSetupError(code int) error {
	switch code {
	case 44, 80:
		return errors.New("На сервере уже есть установка. Для новой ноды подписок выберите свободный сервер.")
	case 81:
		return errors.New("Для автоматической подготовки сервера подписок нужна Ubuntu 24.04 с systemd.")
	case 82:
		return errors.New("Публичный IPv4 не назначен интерфейсу сервера. Проверьте адрес ноды.")
	case 83:
		return errors.New("Для сервера подписок нужны свободные порты TCP 80 и 443.")
	case 84:
		return errors.New("Не удалось подтвердить, что локальный Docker свободен. Проверьте службы, контейнеры и тома.")
	case 85:
		return errors.New("Нужны Python 3.11 или новее и Docker Compose 2.17 или новее с поддержкой --wait-timeout и --policy.")
	case 86:
		return errors.New("Не удалось установить зависимости сервера подписок. Проверьте репозитории Ubuntu и журнал APT.")
	case 87:
		return errors.New("Не удалось запустить установленный Docker. Проверьте docker.service на ноде.")
	}
	return errors.New("Не удалось подготовить сервер подписок. Проверьте состояние системы и права на запуск команд.")
}
