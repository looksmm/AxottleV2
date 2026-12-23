package subpage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// The inventory and restricted SSH key are provisioned by the host administrator.
// Addresses, SSH keys, commands and images cannot be selected over HTTP.
type Server struct {
	// Fields derived from a binding never come from the inventory or HTTP.
	// SetupNode is an isolated deployment from the node wizard. It has no DNS
	// controller and can never move, roll back or update the main publication.
	SetupNode                                                                           string `json:"-"`
	SetupRetired                                                                        bool   `json:"-"`
	BindingRevision                                                                     string `json:"-"`
	BoundPanelURL                                                                       string `json:"-"`
	PanelBinding                                                                        bool   `json:",omitempty"`
	TargetEnrollment                                                                    string `json:"-"`
	TargetNodeID                                                                        string `json:",omitempty"`
	TargetAgentID                                                                       string `json:",omitempty"`
	PageTokenFile                                                                       string `json:",omitempty"`
	Project, Connection, Domain, Prefix, Target, Origin, TargetKey, OriginKey, Identity string
	CheckOnly                                                                           bool   `json:",omitempty"`
	ProbeUser                                                                           string `json:",omitempty"`
	// Host inventory always takes priority over owner-managed probes.
	PartnerProbes *map[string]string `json:",omitempty"`
}

type AgentStatus struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

type Report struct {
	Agent        *AgentStatus `json:"agent,omitempty"`
	Healthy      bool         `json:"healthy"`
	Checked      int64        `json:"checked"`
	CheckedUntil int64        `json:"checked_until"`
	EvaluatedAt  int64        `json:"evaluated_at"`
	Domain       string       `json:"domain"`
	Prefix       string       `json:"prefix"`
	Target       string       `json:"target"`
	Origin       string       `json:"origin"`
	Current      string       `json:"current"`
	Revision     string       `json:"revision"`
	Installed    bool         `json:"installed"`
	Ready        bool         `json:"ready"`
	HTTPS        bool         `json:"https"`
	OriginReady  bool         `json:"origin_ready"`
	Synced       bool         `json:"synced"`
	Pages        int          `json:"pages"`
	Days         int          `json:"days"`
	Installation string       `json:"installation,omitempty"`
	Problem      string       `json:"problem,omitempty"`
}

type remoteState = TargetState

type TargetState struct {
	Healthy                                          bool
	Checked                                          int64
	Domain, Target, Origin, Prefix, Current, Problem string
	Installed, HTTPS, Synced, OriginReady            bool
	Pages, Days                                      int
	Installation                                     string
}

type remoteCall func(context.Context, bool, string) (remoteState, error)

// Match the origin monitor's lifetime in packaging/subscription-pages/control.py.
const originCheckSeconds = 11 * 60

// Keep the original timestamp for diagnostics. A future timestamp cannot become
// valid while Core waits for the destination or a DNS confirmation.
func (r *Report) evaluateOrigin(origin remoteState, received int64) {
	r.EvaluatedAt = time.Now().Unix()
	r.Checked = origin.Checked
	if r.Checked <= 0 || r.Checked > received || r.Checked > r.EvaluatedAt ||
		received-r.Checked >= originCheckSeconds || r.EvaluatedAt-r.Checked >= originCheckSeconds {
		r.CheckedUntil, r.Healthy, r.Ready = 0, false, false
		return
	}
	r.CheckedUntil = r.Checked + originCheckSeconds
	r.Healthy = origin.Healthy
}

var (
	ErrInventory = errors.New("Проверьте параметры сервера выдачи на Core.")
	ErrChanged   = errors.New("Настройки сервера или запись DNS изменились. Повторите проверку.")
	ErrNotReady  = errors.New("Сервер не прошёл проверку. DNS остался без изменений.")
	ErrRemote    = errors.New("Нет подтверждения от службы выдачи. Проверьте подключение и текущее состояние.")
	ErrDNS       = errors.New("Нет подтверждения от менеджера DNS. Проверьте текущую запись перед повтором.")
	fingerprint  = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
	dnsLabel     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	urlPrefix    = regexp.MustCompile(`^[a-zA-Z0-9_-]{0,100}$`)
	probeUser    = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
)

func privateFile(path string) ([]byte, error) {
	st, e := os.Lstat(path)
	if e != nil || !filepath.IsAbs(path) || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 16384 {
		return nil, ErrInventory
	}
	return os.ReadFile(path)
}

func LoadServer(project, connection string) (*Server, error) {
	s, err := ConfiguredServer()
	if err != nil || s == nil || s.Project != project || s.Connection != connection {
		return nil, err
	}
	return s, nil
}

// ConfiguredServer reads the private inventory for the background delivery
// agent. HTTP handlers must always use the project-scoped LoadServer.
func ConfiguredServer() (*Server, error) {
	path := os.Getenv("AXOTTLE_SUBSCRIPTION_SERVER")
	if path == "" {
		return nil, nil
	}
	raw, err := privateFile(path)
	var s Server
	if err != nil || json.Unmarshal(raw, &s) != nil || !s.valid() {
		return nil, ErrInventory
	}
	return &s, nil
}

func deliveryDomain(domain string) bool {
	if len(domain) > 253 || !strings.Contains(domain, ".") || net.ParseIP(domain) != nil {
		return false
	}
	for _, label := range strings.Split(domain, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func (s Server) valid() bool {
	if s.Project == "" || s.Connection == "" || !deliveryDomain(s.Domain) || !urlPrefix.MatchString(s.Prefix) || s.ProbeUser != "" && !probeUser.MatchString(s.ProbeUser) {
		return false
	}
	if s.PartnerProbes != nil {
		for domain, name := range *s.PartnerProbes {
			if !deliveryDomain(domain) || domain == s.Domain || !probeUser.MatchString(name) {
				return false
			}
		}
	}
	if s.PanelBinding && (s.CheckOnly || s.TargetKey != "" || s.TargetNodeID != "" || s.TargetAgentID != "" || s.PageTokenFile != "") {
		return false
	}
	if s.TargetNodeID != "" || s.TargetAgentID != "" || s.PageTokenFile != "" {
		file := filepath.IsAbs(s.PageTokenFile) && s.PageTokenFile != s.Identity
		stored := s.BindingRevision != "" && s.BoundPanelURL != "" && s.PageTokenFile == ""
		if s.CheckOnly || s.TargetKey != "" || s.Prefix == "_axottle_probe_204" || numericTLD.MatchString(s.Domain) ||
			!inventoryID.MatchString(s.TargetNodeID) || !inventoryID.MatchString(s.TargetAgentID) || (!file && !stored) {
			return false
		}
	}
	if s.CheckOnly {
		return true
	}
	if s.SetupNode != "" {
		return !s.SetupRetired && s.TargetNodeID == s.SetupNode && s.BoundPanelURL != "" && s.BindingRevision != "" &&
			s.PageTokenFile == "" && s.Identity == "" && s.OriginKey == "" && s.TargetKey == "" &&
			s.Target != s.Origin && ValidServerIP(s.Origin) && ValidServerIP(s.Target)
	}
	if s.Target == s.Origin || !filepath.IsAbs(s.Identity) || (!s.PanelBinding && s.TargetNodeID == "" && !fingerprint.MatchString(s.TargetKey)) || !fingerprint.MatchString(s.OriginKey) || s.TargetKey == s.OriginKey {
		return false
	}
	for _, ip := range []string{s.Target, s.Origin} {
		a, err := netip.ParseAddr(ip)
		if err != nil || !a.Is4() || !a.IsGlobalUnicast() || a.IsPrivate() || (s.PanelBinding || s.TargetNodeID != "") && !roleAddress(a) {
			return false
		}
	}
	return true
}

func (s Server) call(ctx context.Context, origin bool, op string) (remoteState, error) {
	var out remoteState
	host, key := s.Target, s.TargetKey
	if origin {
		host, key = s.Origin, s.OriginKey
	}
	raw, err := privateFile(s.Identity)
	if err != nil {
		return out, ErrInventory
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return out, ErrInventory
	}
	cfg := &ssh.ClientConfig{User: "root", Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyAlgorithms: []string{ssh.KeyAlgoED25519}, HostKeyCallback: func(_ string, _ net.Addr, p ssh.PublicKey) error {
		if ssh.FingerprintSHA256(p) != key {
			return ErrInventory
		}
		return nil
	}}
	addr := net.JoinHostPort(host, "22")
	conn, err := (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return out, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline := time.Now().Add(18 * time.Second)
	if op == "install" || op == "update" {
		deadline = time.Now().Add(105 * time.Second)
	}
	if op == "move" || op == "rollback" {
		deadline = time.Now().Add(65 * time.Second)
	}
	if err = conn.SetDeadline(deadline); err != nil {
		return out, err
	}
	link, ch, req, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		return out, err
	}
	client := ssh.NewClient(link, ch, req)
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return out, err
	}
	defer session.Close()
	stdout, err := session.StdoutPipe()
	if err != nil {
		return out, err
	}
	if err = session.Start(op); err != nil {
		return out, err
	}
	msg, err := io.ReadAll(io.LimitReader(stdout, 4097))
	if err != nil || len(msg) > 4096 || session.Wait() != nil || json.Unmarshal(msg, &out) != nil ||
		out.Domain != s.Domain || out.Target != s.Target || out.Origin != s.Origin || out.Prefix != s.Prefix {
		return remoteState{}, ErrRemote
	}
	return out, nil
}

func (s Server) revision(current string) string {
	raw, _ := json.Marshal(s)
	if s.BindingRevision != "" {
		current += "|" + s.BindingRevision
	}
	if s.TargetNodeID != "" {
		current += "|" + s.TargetEnrollment
	}
	sum := sha256.Sum256(append(raw, current...))
	return hex.EncodeToString(sum[:])
}

func (s Server) Run(ctx context.Context, action, rev, domain string) (Report, error) {
	if s.TargetNodeID != "" || s.PanelBinding || s.SetupNode != "" {
		return Report{}, ErrInventory
	}
	return s.run(ctx, action, rev, domain, s.call)
}

func (s Server) run(ctx context.Context, action, rev, domain string, call remoteCall) (Report, error) {
	if s.CheckOnly || (s.TargetNodeID != "" && action == "update") {
		return Report{}, ErrInventory
	}
	r := Report{Domain: s.Domain, Target: s.Target, Origin: s.Origin, Prefix: s.Prefix}
	switch action {
	case "check", "install", "update", "move", "rollback":
	default:
		return r, ErrChanged
	}
	var origin remoteState
	if s.SetupNode != "" {
		if action != "check" && action != "install" {
			return r, ErrChanged
		}
	} else {
		var err error
		origin, err = call(ctx, true, "status")
		if err != nil || (origin.Current != s.Origin && origin.Current != s.Target) {
			return r, ErrDNS
		}
	}
	r.Current = origin.Current
	r.OriginReady = origin.OriginReady
	received := time.Now().Unix()
	r.Revision = s.revision(r.Current)
	if action != "check" && (rev != r.Revision || domain != s.Domain) {
		return r, ErrChanged
	}
	if action == "move" && r.Current != s.Origin || action == "rollback" && r.Current != s.Target {
		return r, ErrChanged
	}
	// Only a previously recognised kit may be refreshed on an active
	// target. Never bootstrap a new installation while it is serving DNS.
	if action == "install" && r.Current == s.Target {
		if s.TargetNodeID == "" {
			return r, ErrChanged
		}
		before, err := call(ctx, false, "check")
		if err != nil || before.Installation != "update" || !before.Installed || before.Problem != "" {
			return r, ErrChanged
		}
	}
	// Returning to the original host must also work during a target outage.
	if action != "rollback" {
		op := "check"
		if action == "install" || action == "update" {
			op = action
		}
		dst, e := call(ctx, false, op)
		r.evaluateOrigin(origin, received)
		if e != nil {
			if op != "check" {
				return r, ErrRemote
			}
			r.Problem = ErrRemote.Error()
		} else {
			r.Installed, r.HTTPS, r.Synced, r.Pages, r.Days = dst.Installed, dst.HTTPS, dst.Synced, dst.Pages, dst.Days
			switch dst.Installation {
			case "staged", "running", "failed", "update":
				r.Installation = dst.Installation
			case "":
				// Existing target controllers report only service observations.
			default:
				return r, ErrRemote
			}
			r.Ready = r.Installation == "" && r.Installed && r.HTTPS && r.Days >= 1 && r.Synced && r.Pages > 0 && dst.Problem == "" && r.Healthy
			switch {
			case r.Installation == "failed":
				r.Problem = "Установка не завершена. Проверьте журнал axottle-subscription-bootstrap.service на сервере выдачи."
			case r.Installation != "":
				// The panel provides a localized explanation of the current stage.
			case dst.Problem == "busy":
				r.Problem = "Выполняется другое действие. Повторите проверку позже."
			case dst.Problem == "page_stopped":
				r.Problem = "Контейнер страницы подписки остановлен. Проверьте его состояние в Docker."
			case dst.Problem == "page_unhealthy":
				r.Problem = "Контейнер страницы подписки запущен, но не прошёл проверку готовности."
			case dst.Problem != "":
				r.Problem = "Ошибка службы выдачи. Проверьте Docker и параметры подключения."
			case !r.Installed:
				r.Problem = "Служба выдачи ещё не запущена."
			case !r.HTTPS || r.Days < 1:
				r.Problem = "Проверьте HTTPS, срок сертификата и файлы «Горизонта»."
			case !r.Synced || r.Pages < 1:
				r.Problem = "Ожидается синхронизация страниц Remnawave."
			case s.SetupNode != "":
				// The agent confirms the local service only. DNS is separate.
			case r.CheckedUntil == 0:
				r.Problem = "Нет свежего результата внешней проверки. Проверьте таймер на исходном сервере."
			case !r.Healthy:
				r.Problem = "Не прошла внешняя проверка страницы или обновления подписки."
			}
		}
		if action != "move" {
			return r, nil
		}
		if !r.Ready || !r.OriginReady {
			return r, ErrNotReady
		}
	} else if !r.OriginReady {
		return r, ErrNotReady
	}
	want := s.Target
	if action == "rollback" {
		want = s.Origin
	}
	result, err := call(ctx, true, action)
	if err != nil || result.Current != want {
		return r, ErrDNS
	}
	// The controller may include a new observation after verifying DNS.
	// A repeated timestamp must retain the original receipt time.
	if result.Checked != 0 {
		if result.Checked != origin.Checked {
			received = time.Now().Unix()
		}
		origin = result
	}
	r.evaluateOrigin(origin, received)
	r.Ready = r.Ready && r.Healthy
	r.Current = want
	r.Revision = s.revision(want)
	return r, nil
}
