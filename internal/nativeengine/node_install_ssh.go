package nativeengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

var (
	installHost   = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
	installUser   = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]{0,62}$`)
	installPin    = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
	installOrigin = regexp.MustCompile(`^https://[a-zA-Z0-9.-]+(:[0-9]{1,5})?$`)
)

func setupAddress(raw string) bool {
	ip, e := netip.ParseAddr(raw)
	if e != nil || ip.Zone() != "" || ip.Is4In6() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	if ip.Is6() && !isPublicGlobalV6(raw) {
		return false
	}
	for _, prefix := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001::/32", "2001:db8::/32", "2002::/16"} {
		if netip.MustParsePrefix(prefix).Contains(ip) {
			return false
		}
	}
	return true
}

type setupDNS struct {
	Ready     bool     `json:"dns_ready"`
	Addresses []string `json:"dns_addresses"`
	Message   string   `json:"message"`
}

func (s *nodeInstaller) dns(ctx context.Context, q setupRequest) setupDNS {
	status := setupDNS{Addresses: []string{}}
	if q.Domain == "" {
		return status
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	addrs, err := s.lookup(ctx, q.Domain+".")
	if err != nil || len(addrs) == 0 {
		status.Message = "Панель не получила адрес домена. Проверьте запись и повторите проверку DNS."
		return status
	}
	status.Addresses = addrs
	match, _, _ := matchDomainAddresses(addrs, map[string]bool{q.IP: true})
	status.Ready = match == "full"
	if !status.Ready {
		status.Message = "Адреса DNS не совпадают с IP ноды. Проверьте A и AAAA, отключите проксирование и повторите проверку."
		if match == "partial" {
			status.Message = "В DNS есть дополнительные адреса. Для автовыпуска все адреса должны принадлежать этой ноде. Проверьте A и AAAA."
		}
	}
	return status
}

type setupSSH struct {
	pinnedED25519 bool
	IP            string `json:"ip"`
	Port          int    `json:"ssh_port"`
	User          string `json:"ssh_user"`
	Fingerprint   string `json:"ssh_fingerprint"`
	Auth          string `json:"ssh_auth_mode"`
	Password      string `json:"ssh_password"`
	Key           string `json:"ssh_key"`
}

// Connecting to the port and authenticating have separate budgets. A slow
// TCP connect must not consume the time needed by sshd and PAM.
const (
	sshDialBudget  = 15 * time.Second
	sshLoginBudget = 2 * time.Minute
	sshCheckBudget = 90 * time.Second
)

type installSSHError struct{ code, message string }

func (e *installSSHError) Error() string { return e.message }

func sshTimedOut(ctx context.Context, err error) bool {
	var netErr net.Error
	return errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) ||
		(errors.As(err, &netErr) && netErr.Timeout())
}

// Before confirmation stop at the host key exchange, before user authentication.
// On start, repeat the exchange against the exact public IP and approved key.
func (s *nodeInstaller) connect(ctx context.Context, q setupSSH, preview bool) (*ssh.Client, string, error) {
	var got string
	cfg := &ssh.ClientConfig{User: q.User, HostKeyCallback: func(_ string, _ net.Addr, p ssh.PublicKey) error {
		got = ssh.FingerprintSHA256(p)
		if preview || got != q.Fingerprint {
			return errors.New("unconfirmed host key")
		}
		return nil
	}}
	var offered, partial bool
	if q.pinnedED25519 {
		cfg.HostKeyAlgorithms = []string{ssh.KeyAlgoED25519}
	}
	if !preview {
		if !installPin.MatchString(q.Fingerprint) {
			return nil, "", errors.New("Подтвердите отпечаток ключа SSH.")
		}
		method := "password"
		switch q.Auth {
		case "password":
			if q.Password == "" || q.Key != "" {
				return nil, "", errors.New("Проверьте пароль SSH.")
			}
			cfg.Auth = []ssh.AuthMethod{ssh.Password(q.Password)}
		case "key":
			method = "publickey"
			signer, err := ssh.ParsePrivateKey([]byte(q.Key))
			if err != nil || q.Password != "" {
				return nil, "", errors.New("Нужен корректный приватный ключ SSH без парольной фразы.")
			}
			cfg.Auth = []ssh.AuthMethod{ssh.PublicKeys(signer)}
		default:
			return nil, "", errors.New("Выберите способ входа по SSH.")
		}
		cfg.AuthCallback = func(info *ssh.ClientAuthContext) (ssh.AuthMethod, error) {
			offered = offered || slices.Contains(info.AllowedMethods, method)
			partial = len(info.PartialSuccessMethods) > 0
			return nil, nil // Only use the single method selected by the operator.
		}
	}
	addr := net.JoinHostPort(q.IP, strconv.Itoa(q.Port))
	dialCtx, cancel := context.WithTimeout(ctx, sshDialBudget)
	c, err := s.dial(dialCtx, "tcp", addr)
	cancel()
	if err != nil {
		if sshTimedOut(dialCtx, err) {
			return nil, "", &installSSHError{"ssh.connect_timeout", "Истекло время подключения к порту SSH. Проверьте адрес, порт и доступ с сервера панели."}
		}
		return nil, "", &installSSHError{"ssh.connect_failed", "Панель не смогла подключиться к SSH. Проверьте IP, порт и доступ с панели."}
	}
	budget := sshLoginBudget
	if preview {
		budget = 30 * time.Second
	}
	loginCtx, end := context.WithTimeout(ctx, budget)
	defer end()
	deadline, _ := loginCtx.Deadline()
	if err := c.SetDeadline(deadline); err != nil {
		c.Close()
		return nil, "", &installSSHError{"ssh.transport", "Не удалось настроить соединение SSH."}
	}
	stop := context.AfterFunc(loginCtx, func() { c.Close() })
	remote, ch, requests, err := ssh.NewClientConn(c, addr, cfg)
	stopped := stop()
	if err != nil {
		c.Close()
		switch {
		case got != "" && preview:
			return nil, got, nil
		case got != "" && got != q.Fingerprint:
			return nil, "", &installSSHError{"ssh.host_key_changed", "Ключ SSH изменился. Сверьте его с консолью сервера и повторите проверку."}
		case sshTimedOut(loginCtx, err):
			if got == "" {
				return nil, "", &installSSHError{"ssh.handshake_timeout", "Порт SSH доступен, но сервер не успел передать ключ. Данные входа не отправлялись."}
			}
			return nil, "", &installSSHError{"ssh.auth_timeout", "Ключ SSH совпал, но истекло время ожидания входа. Проверьте время авторизации и журнал SSH на сервере."}
		case got == "":
			return nil, "", &installSSHError{"ssh.handshake_failed", "Сервер не предоставил ключ SSH. Проверьте порт и журнал SSH."}
		case partial:
			return nil, "", &installSSHError{"ssh.auth_partial", "Сервер требует дополнительный способ входа. Мастер поддерживает вход одним ключом или паролем."}
		// x/crypto/ssh has no exported client error for exhausted methods.
		// A disconnect, EOF or protocol error is not a credential rejection.
		case strings.HasPrefix(err.Error(), "ssh: handshake failed: ssh: unable to authenticate, attempted methods "):
			if !offered {
				return nil, "", &installSSHError{"ssh.auth_method", "Сервер не предложил выбранный способ входа SSH. Проверьте пользователя и доступные способы входа."}
			}
			return nil, "", &installSSHError{"ssh.auth_rejected", "SSH отклонил вход. Проверьте пользователя, данные доступа и разрешение на вход для этого пользователя."}
		}
		return nil, "", &installSSHError{"ssh.auth_interrupted", "Соединение SSH прервалось после проверки ключа. Вход не подтверждён. Проверьте журнал SSH на сервере."}
	}
	if !stopped || loginCtx.Err() != nil || c.SetDeadline(time.Time{}) != nil {
		remote.Close()
		return nil, "", &installSSHError{"ssh.auth_interrupted", "Соединение SSH прервалось при завершении входа. Установка не запускалась."}
	}
	return ssh.NewClient(remote, ch, requests), got, nil
}

const sshReadiness = `set -eu
[ "$(id -u)" = 0 ] || exit 40
test -d /run/systemd/system || exit 41
case "$(uname -sm)" in "Linux x86_64") arch=amd64;; "Linux aarch64") arch=arm64;; *) exit 42;; esac
test ! -e /var/lib/axottle-agent/state.json && test ! -e /etc/axottle-agent/source-policy.json || exit 44
`

// Read the invitation on stdin. The installer must run from a real file to
// persist its update driver. The archive only contains public release files.
const sshBootstrap = `set -eu; umask 077
IFS= read -r AXE_URL
IFS= read -r AXE_NODE_ID
IFS= read -r AXE_TOKEN
dir=$(mktemp -d)
trap 'rm -rf -- "$dir"' EXIT
tar -xf - -C "$dir" || exit 50
export AXE_URL AXE_NODE_ID AXE_TOKEN
AXE_BUNDLE="$dir" bash "$dir/install.sh"`

func setupRun(ctx context.Context, client *ssh.Client, user, command string, stdin io.Reader, stdout io.Writer) error {
	stop := context.AfterFunc(ctx, func() { client.Close() })
	defer stop()
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	session.Stdin = stdin
	session.Stdout = stdout
	// All commands are fixed programs. Never interpolate login data or
	// addresses into the remote command, nor persist arbitrary server output.
	prefix := "/bin/bash -c "
	if user != "root" {
		prefix = "sudo -n -- " + prefix
	}
	return session.Run(prefix + "'" + strings.ReplaceAll(command, "'", "'\\''") + "'")
}

// SSH stdout is untrusted. Only keep a bounded suffix for fixed probes.
type setupTail []byte

func (a setupTail) Write(p []byte) (int, error) {
	n := len(p)
	if n > len(a) {
		p = p[n-len(a):]
	}
	copy(a[:], a[len(p):])
	copy(a[len(a)-len(p):], p)
	return n, nil
}

func checkSSH(ctx context.Context, client *ssh.Client, q setupRequest) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, sshCheckBudget)
	defer cancel()
	command := sshReadiness
	var stdin io.Reader
	if q.adopt != nil {
		command += sshAdoptSubscription + "\n"
		stdin = q.adopt.input("check")
	} else if q.Mode == "subscription" {
		command += sshSubscription + "\n"
		stdin = strings.NewReader("check\n" + q.IP + "\n")
	}
	if q.Mode == "relay" && q.RelayBackend.Effective() == "systemd" {
		command += "test -x /usr/lib/systemd/systemd-socket-proxyd || exit 46\n"
	}
	if q.Mode == "create_new" || q.Mode == "relay" {
		command += "test ! -e /opt/remnanode/.env && test ! -e /opt/remnanode/docker-compose.yml || exit 45\n"
	}
	arch := make(setupTail, 6)
	err := setupRun(ctx, client, q.User, command+"echo \"$arch\"\n", stdin, arch)
	if err == nil {
		switch string(arch[:]) {
		case "amd64\n", "arm64\n":
			return string(arch[:5]), nil
		}
		return "", errors.New("Не удалось определить архитектуру сервера.")
	}
	if sshTimedOut(ctx, err) {
		return "", &installSSHError{"ssh.check_timeout", "Вход по SSH выполнен. Истекло время ожидания проверки сервера. Проверьте запуск команд и sudo без пароля."}
	}
	var e *ssh.ExitError
	if errors.As(err, &e) {
		if q.adopt != nil && e.ExitStatus() >= 90 {
			return "", adoptionError(e.ExitStatus())
		}
		if q.Mode == "subscription" && e.ExitStatus() >= 80 {
			return "", subscriptionSetupError(e.ExitStatus())
		}
		switch e.ExitStatus() {
		case 41, 42:
			return "", errors.New("Нужен Linux с systemd на amd64 или arm64.")
		case 44:
			return "", errors.New("Сервер уже зарегистрирован. Проверьте существующую ноду.")
		case 46:
			return "", errors.New("Требуется Linux с systemd-socket-proxyd.")
		case 45:
			return "", errors.New("На сервере есть Remnanode. Выберите привязку существующей ноды.")
		}
	}
	return "", errors.New("SSH подключён, но проверка сервера не прошла. Нужен root или sudo без пароля.")
}

func (j *setupJob) bootstrap(ctx context.Context) error {
	if j.q.CDN == "" {
		defer j.client.Close()
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Minute)
	defer cancel()
	archive, err := j.api.install.bundle(ctx, j.arch)
	if err != nil {
		return err
	}
	data := io.MultiReader(strings.NewReader(fmt.Sprintf("%s\n%s\n%s\n", j.api.install.origin, j.node, j.ticket)), archive)
	err = setupRun(ctx, j.client, j.q.User, sshBootstrap, data, nil)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return errors.New("Истекло время установки агента по SSH. Проверьте регистрацию перед повтором.")
	}
	var exit *ssh.ExitError
	if !errors.As(err, &exit) {
		return errors.New("Соединение SSH прервалось при установке агента. Проверьте журнал axottle-agent на сервере.")
	}
	return setupExit(exit.ExitStatus())
}

// Only fixed exit codes cross the SSH boundary. Raw logs may contain credentials.
func setupExit(code int) error {
	switch code {
	case 50:
		return errors.New("Нода не смогла распаковать архив агента. Проверьте tar и свободное место во временном каталоге.")
	case 51:
		return errors.New("Нода отклонила подпись или версию манифеста агента.")
	case 52:
		return errors.New("Проверка файлов агента на ноде не прошла. Проверьте место на диске и права запуска в /opt.")
	case 53:
		return errors.New("С ноды нет связи с панелью по HTTPS. Проверьте DNS, исходящий TCP/443 и сертификат панели.")
	case 54:
		return errors.New("Панель не подтвердила регистрацию агента. Проверьте доступ к /agent/v1/enroll и состояние приглашения.")
	case 55:
		return errors.New("Агент не подтвердил запуск. Проверьте systemctl status axottle-agent и журнал службы.")
	case 56:
		return errors.New("Агент подключён, но установка служебных инструментов не завершилась. Проверьте журнал на ноде.")
	}
	return fmt.Errorf("Установщик агента завершился с кодом %d. Проверьте каталог /opt/axottle-looksmm/native и службу axottle-agent.", code)
}
