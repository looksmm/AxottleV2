package nativeengine

import (
	"context"
	_ "embed"
	"errors"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

//go:embed node_install_tools.sh
var sshTools string

// Keep package manager operations out of the synchronous readiness check.
// Only a confirmed, reserved installation can modify the node.
func (j *setupJob) prepareTools(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	report := make(setupTail, 128)
	err := setupRun(ctx, j.client, j.q.User, sshTools, nil, report)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return errors.New("Истекло время подготовки пакетов. Проверьте доступ к репозиториям и дождитесь завершения других установок.")
	}
	var exit *ssh.ExitError
	if !errors.As(err, &exit) {
		return errors.New("При подготовке пакетов прервалась связь по SSH. Проверьте подключение и повторите установку.")
	}
	return toolSetupError(exit.ExitStatus(), report)
}

func toolSetupError(code int, report []byte) error {
	var msg string
	switch code {
	case 40:
		msg = "Для установки пакетов нужен root или sudo без пароля."
	case 41:
		msg = "Для запуска агента нужен сервер с работающим systemd."
	case 60:
		msg = "Не удалось обновить список пакетов APT. Проверьте DNS, доступ к репозиториям и блокировку APT."
	case 61:
		msg = "Не удалось установить пакеты. Проверьте репозитории, свободное место и журнал пакетного менеджера."
	case 62:
		msg = "Не найден apt-get или dnf. Установите недостающие зависимости вручную и повторите установку."
	case 63:
		msg = "После установки часть зависимостей недоступна. Проверьте установленные пакеты и PATH."
	default:
		msg = "Не удалось проверить зависимости агента по SSH."
	}
	// Never copy arbitrary SSH output into a persistent recipe or API response.
	if _, names, ok := strings.Cut(string(report), "\nAXO_MISSING "); ok {
		var known []string
		for _, name := range strings.Fields(names) {
			switch name {
			case "tar", "curl", "python3", "openssl", "sha256sum", "flock", "systemctl", "ca-certificates":
				known = append(known, name)
			}
		}
		if len(known) > 0 {
			msg += " Не удалось найти " + strings.Join(known, ", ") + "."
		}
	}
	return errors.New(msg)
}
