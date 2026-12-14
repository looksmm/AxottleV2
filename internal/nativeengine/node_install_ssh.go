package nativeengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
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
	IP          string `json:"ip"`
	Port        int    `json:"ssh_port"`
	User        string `json:"ssh_user"`
	Fingerprint string `json:"ssh_fingerprint"`
	Auth        string `json:"ssh_auth_mode"`
	Password    string `json:"ssh_password"`
	Key         string `json:"ssh_key"`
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
	if !preview {
		if !installPin.MatchString(q.Fingerprint) {
			return nil, "", errors.New("Подтвердите отпечаток ключа SSH.")
		}
		switch q.Auth {
		case "password":
			if q.Password == "" || q.Key != "" {
				return nil, "", errors.New("Проверьте пароль SSH.")
			}
			cfg.Auth = []ssh.AuthMethod{ssh.Password(q.Password)}
		case "key":
			signer, err := ssh.ParsePrivateKey([]byte(q.Key))
			if err != nil || q.Password != "" {
				return nil, "", errors.New("Нужен корректный приватный ключ SSH без парольной фразы.")
			}
			cfg.Auth = []ssh.AuthMethod{ssh.PublicKeys(signer)}
		default:
			return nil, "", errors.New("Выберите способ входа по SSH.")
		}
	}
	addr := net.JoinHostPort(q.IP, strconv.Itoa(q.Port))
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c, err := s.dial(ctx, "tcp", addr)
	if err != nil {
		return nil, "", errors.New("Панель не смогла подключиться к SSH. Проверьте IP, порт и доступ с панели.")
	}
	deadline, _ := ctx.Deadline()
	c.SetDeadline(deadline)
	remote, ch, requests, err := ssh.NewClientConn(c, addr, cfg)
	if err != nil {
		c.Close()
		switch {
		case got == "":
			return nil, "", errors.New("Сервер не предоставил ключ SSH. Проверьте порт SSH.")
		case preview:
			return nil, got, nil
		case got != q.Fingerprint:
			return nil, "", errors.New("Ключ SSH изменился. Сверьте его с консолью сервера и повторите проверку.")
		default:
			return nil, "", errors.New("SSH отклонил вход. Проверьте пользователя и данные доступа.")
		}
	}
	c.SetDeadline(time.Time{})
	return ssh.NewClient(remote, ch, requests), got, nil
}

const sshReadiness = `set -eu
[ "$(id -u)" = 0 ] || exit 40
test -d /run/systemd/system || exit 41
case "$(uname -sm)" in "Linux x86_64"|"Linux aarch64") ;; *) exit 42;; esac
for cmd in curl python3 openssl sha256sum flock systemctl; do command -v "$cmd" >/dev/null || exit 43; done
test ! -e /var/lib/axottle-agent/state.json && test ! -e /etc/axottle-agent/source-policy.json || exit 44
`

// Read the invitation on stdin. The installer must run from a real file to
// persist its update driver. Only the public, version-pinned script goes there.
const sshBootstrap = `set -eu; umask 077
IFS= read -r AXE_URL
IFS= read -r AXE_NODE_ID
IFS= read -r AXE_TOKEN
file=$(mktemp)
trap 'rm -f -- "$file"' EXIT
cat > "$file"
export AXE_URL AXE_NODE_ID AXE_TOKEN
bash "$file"`

func setupRun(ctx context.Context, client *ssh.Client, user, command string, stdin io.Reader) error {
	stop := context.AfterFunc(ctx, func() { client.Close() })
	defer stop()
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	session.Stdin = stdin
	// Both commands are fixed programs. Never interpolate login data or
	// addresses into the remote command, nor persist arbitrary server output.
	prefix := "/bin/bash -c "
	if user != "root" {
		prefix = "sudo -n -- " + prefix
	}
	return session.Run(prefix + "'" + strings.ReplaceAll(command, "'", "'\\''") + "'")
}

func checkSSH(ctx context.Context, client *ssh.Client, q setupRequest) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	command := sshReadiness
	if q.Mode == "create_new" {
		command += "test ! -e /opt/remnanode/.env && test ! -e /opt/remnanode/docker-compose.yml || exit 45\n"
	}
	err := setupRun(ctx, client, q.User, command, nil)
	if err == nil {
		return nil
	}
	var e *ssh.ExitError
	if errors.As(err, &e) {
		switch e.ExitStatus() {
		case 41, 42:
			return errors.New("Нужен Linux с systemd на amd64 или arm64.")
		case 43:
			return errors.New("На сервере нужны curl, python3, openssl, sha256sum, flock и systemctl.")
		case 44:
			return errors.New("Сервер уже зарегистрирован. Проверьте существующую ноду.")
		case 45:
			return errors.New("На сервере есть Remnanode. Выберите привязку существующей ноды.")
		}
	}
	return errors.New("SSH подключён, но проверка сервера не прошла. Нужен root или sudo без пароля.")
}

func (j *setupJob) bootstrap(ctx context.Context) error {
	defer j.client.Close()
	data := io.MultiReader(strings.NewReader(fmt.Sprintf("%s\n%s\n%s\n", j.api.install.origin, j.node, j.ticket)), strings.NewReader(j.api.install.script))
	ctx, cancel := context.WithTimeout(ctx, 12*time.Minute)
	defer cancel()
	if setupRun(ctx, j.client, j.q.User, sshBootstrap, data) != nil {
		return errors.New("Установщик агента завершился с ошибкой. Проверьте доступ сервера к GitHub и HTTPS панели, а также журнал axottle-agent.")
	}
	return nil
}
