package nativeengine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/looksmm/AxottleV2-sdk/tcprelay"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/looksmm/AxottleV2/internal/releasechannel"
	"github.com/looksmm/AxottleV2/internal/subpage"
	"github.com/looksmm/AxottleV2/packaging/nativeagent"
	"golang.org/x/crypto/ssh"
)

type nodeInstaller struct {
	adoptionCheck             func(context.Context, subpage.Server) (subpage.Report, error)
	logins                    installLogins
	verifyRelay               func(context.Context, tcprelay.Config) error
	verifySite                func(context.Context, tcprelay.Config) error
	ctx                       context.Context
	origin                    string
	agentBuild, agentRevision string
	repository                string
	bundle                    func(context.Context, string) (io.Reader, error)
	dial                      func(context.Context, string, string) (net.Conn, error)
	lookup                    func(context.Context, string) ([]string, error)
	slots                     chan struct{}
	rw                        *http.Client
}

func (a *APIPlane) StartNodeInstalls(ctx context.Context, origin, build, revision string) {
	if nativeagent.Script(build, revision) == "" {
		return
	}
	a.install = &nodeInstaller{ctx: ctx, origin: strings.TrimSuffix(origin, "/"), bundle: nativeagent.SSHBundle(build, revision),
		agentBuild: build, agentRevision: revision,
		repository:  releasechannel.AgentRepository(build, revision),
		verifyRelay: func(ctx context.Context, c tcprelay.Config) error { return c.Probe(ctx, true) },
		verifySite: func(ctx context.Context, c tcprelay.Config) error {
			if e := c.ProbeSite(ctx, false); e != nil {
				return e
			}
			return c.ProbeSite(ctx, true)
		},
		dial: (&net.Dialer{}).DialContext, lookup: net.DefaultResolver.LookupHost, slots: make(chan struct{}, 4),
		rw: &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	// A live SSH session cannot survive a Core restart. Close interrupted runs,
	// never replay a credential or automatically issue another invitation.
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			a.expireInstalls(ctx)
		}
	}()
}

func (a *APIPlane) expireInstalls(ctx context.Context) {
	// Historical imports may contain unfinished jobs on tombstoned cards.
	// Leave live leases alone. Network outages never imply node removal.
	_, _ = a.db.ExecContext(ctx, cancelRemovedTasks+`
 AND EXISTS (SELECT FROM nodes n WHERE n.id=t.node_id AND n.status='removed')
 AND (t.lease_expires_at IS NULL OR t.lease_expires_at<now())
 AND (t.status='pending' OR t.updated_at<now()-interval '30 minutes')`)
	// A lost completion must not leave a permanent running task, nor trigger
	// a second destructive install. Allow late reports well beyond SSH setup.
	_, _ = a.db.ExecContext(ctx, `UPDATE agent_tasks t SET status='failed',
 error_message='Срок установки истёк без подтверждения агента. Проверьте Remnanode перед повтором.',
 finished_at=now(),updated_at=now(),lease_expires_at=NULL
 FROM nodes n JOIN agents a ON a.node_id=n.id
 WHERE n.id=t.node_id AND a.id=t.agent_id AND a.role='node' AND n.status='active'
 AND n.management_mode='axottle_managed' AND a.status='online' AND a.last_heartbeat_at>now()-interval '5 minutes'
 AND t.kind='remnanode.install' AND t.status IN ('running','leased') AND t.finished_at IS NULL
 AND t.lease_expires_at<now()-interval '30 minutes' AND t.updated_at<now()-interval '30 minutes'`)
	_, _ = a.db.ExecContext(ctx, `
 WITH stale AS (
 UPDATE node_install_recipes SET status='failed',finished_at=now(),updated_at=now(),error='Установка прервана. Проверьте регистрацию агента перед повтором.'
 WHERE mode IN ('native_ssh','register_standby') AND status='running' AND updated_at < now()-interval '16 minutes'
 AND (updated_at < now()-interval '48 minutes' OR NOT EXISTS (
   SELECT 1 FROM node_install_steps s WHERE s.recipe_id=node_install_recipes.id
    AND s.type='remnanode.install' AND s.status='running'))
 RETURNING id)
 UPDATE node_install_steps SET status=CASE WHEN status='pending' THEN 'skipped' ELSE 'failed' END,finished_at=now()
 WHERE recipe_id IN (SELECT id FROM stale) AND status IN ('pending','running')`)
}

type setupRequest struct {
	adopt           *subscriptionAdoption // Only populated from verified Core inventory, never from a wizard payload.
	CDNSite         string                `json:"cdn_site,omitempty"`
	CDN             string                `json:"yandex_cdn,omitempty"`
	RelayBackend    tcprelay.Backend      `json:"relay_backend,omitempty"`
	RelayTargetPort int                   `json:"relay_target_port,omitempty"`
	RelayTarget     string                `json:"relay_target_id"`
	RelayLimit      int                   `json:"relay_limit"`
	Primary         bool                  `json:"use_primary"`
	Standby         bool                  `json:"standby"`
	SSHFrom         []netip.Addr          `json:"ssh_sources"`
	APIFrom         []netip.Addr          `json:"api_sources"`
	UFW             bool                  `json:"setup_ufw"`
	Inkdown         bool                  `json:"publish_inkdown"`
	setupSSH
	Notes    string            `json:"notes"`
	Name     string            `json:"name"`
	Domain   string            `json:"domain"`
	DNS      string            `json:"dns_mode"`
	Cert     string            `json:"cert_mode"`
	Conn     string            `json:"connection_id"`
	Mode     string            `json:"remnawave_attach_mode"`
	Node     string            `json:"remnawave_node_id"`
	Profile  string            `json:"config_profile_uuid"`
	Inbounds []string          `json:"active_inbounds"`
	NodePort int               `json:"node_port"`
	Location map[string]string `json:"location"`
}

func (q *setupRequest) normalize() bool {
	if q.Mode == "create_new" && q.Profile == "" && q.Inbounds == nil {
		q.Primary = true
	}
	q.CDN = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(q.CDN), "."))
	if q.CDN != "" && q.CDNSite == "" {
		q.CDNSite = "huelab"
	}
	q.IP = strings.TrimSpace(q.IP)
	if !setupAddress(q.IP) {
		return false
	}
	q.IP = netip.MustParseAddr(q.IP).String()
	q.Name = strings.TrimSpace(q.Name)
	q.Domain = strings.TrimSpace(q.Domain)
	if q.Mode == "subscription" && q.Domain == "." {
		return false
	}
	q.Domain = strings.ToLower(strings.TrimSuffix(q.Domain, "."))
	return q.Domain == "" || len(q.Domain) <= 253 && installHost.MatchString(q.Domain) && !strings.HasSuffix(q.Domain, ".local") && !strings.HasSuffix(q.Domain, ".internal")
}

func (q setupRequest) valid() bool {
	if !q.validCDN() {
		return false
	}
	for _, ips := range [][]netip.Addr{q.SSHFrom, q.APIFrom} {
		if len(ips) > 16 || len(ips) > 0 && !q.UFW {
			return false
		}
		for _, ip := range ips {
			if !ip.IsGlobalUnicast() || ip.Is4In6() || ip.Zone() != "" {
				return false
			}
		}
	}
	if (q.UFW || q.Inkdown) && q.Mode != "create_new" || q.Inkdown && (q.Cert != "auto_issue" || q.Port == 443 || q.NodePort == 443) {
		return false
	}
	if utf8.RuneCountInString(q.Name) < 3 || utf8.RuneCountInString(q.Name) > 30 || strings.ContainsAny(q.Name, "\r\n\x00") || (q.Mode != "bot_runner" && !agentIDPattern.MatchString(q.Conn)) {
		return false
	}
	switch q.Cert {
	case "auto_issue", "existing", "install_later":
		if q.Domain == "" {
			return false
		}
	case "none":
	default:
		return false
	}
	if len(q.Notes) > 4096 || q.DNS != "manual" && (q.DNS != "cloudflare_auto" || q.Domain == "") {
		return false
	}
	if q.Standby && !q.Primary || q.Primary && (q.Mode != "create_new" || q.Profile != "" || len(q.Inbounds) > 0 || q.NodePort == 1234 || q.Port == 1234) {
		return false
	}
	if q.Mode != "relay" && (q.RelayTargetPort != 0 || q.RelayTarget != "" || q.RelayLimit != 0 || q.RelayBackend != "") {
		return false
	}
	switch q.Mode {
	case "subscription":
		return q.validSubscription()
	case "bot_runner":
		return q.Conn == "" && q.Node == "" && q.NodePort == 0 && q.Domain == "" && q.DNS == "manual" && q.Cert == "none" && q.Profile == "" && len(q.Inbounds) == 0 && q.CDN == "" && !q.Primary && !q.Standby
	case "relay":
		return q.RelayBackend.Valid() && agentIDPattern.MatchString(q.RelayTarget) && q.Node == "" && q.Profile == "" && len(q.Inbounds) == 0 && q.Cert == "none" && q.DNS == "manual" && !q.Primary && !q.Standby && q.NodePort != q.Port && tcprelay.RelayIP(q.IP) && (q.RelayTargetPort == 0 || q.RelayTargetPort == 443 || q.RelayTargetPort >= 1024 && q.RelayTargetPort <= 65535) && (q.NodePort == 443 || q.NodePort >= 1024 && q.NodePort <= 65535) && q.RelayLimit >= 16 && q.RelayLimit <= 4096
	case "create_new":
		return q.Node == "" && (q.Primary || agentIDPattern.MatchString(q.Profile)) && q.NodePort > 0 && q.NodePort <= 65535 && q.NodePort != q.Port && len(q.Inbounds) <= 256
	case "attach_existing":
		return agentIDPattern.MatchString(q.Node) && len(q.Inbounds) == 0
	}
	return false
}

func canSetup(op *Operator) bool {
	return op.Can("nodes.create") && op.Can("nodes.operate") && op.Can("nodes.view") && op.Can("remnawave.manage")
}

func (a *APIPlane) handleInstall(w http.ResponseWriter, r *http.Request, action string) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
	pid, allowed := a.requestProjectID(r.Context(), op, r)
	if !allowed || pid == "" || !canSetup(op) {
		fail(403, "Нужны права на создание, просмотр и управление нодами и управление Remnawave в выбранном проекте.")
		return
	}
	if strings.HasPrefix(action, "relay-") {
		a.handleRelay(w, r, op, pid, action)
		return
	}
	if action == "sources" {
		var in struct {
			Conn string `json:"connection_id"`
		}
		if decodeJSONLimit(r, &in, 512) != nil || !agentIDPattern.MatchString(in.Conn) {
			fail(400, "Проверьте подключение")
			return
		}
		// Only reuse matching, explicitly confirmed management changes made on
		// this connection. An observed socket alone cannot seed a trusted IP.
		var raw []byte
		err := a.db.QueryRowContext(r.Context(), `WITH verified AS (
 SELECT DISTINCT t.payload_json->'api_sources' AS ips
 FROM nodes n JOIN agent_tasks t ON t.node_id=n.id JOIN agents ag ON ag.id=t.agent_id AND ag.node_id=n.id
 WHERE n.project_id=$1 AND n.connection_id=$2 AND n.status='active' AND n.management_mode='axottle_managed'
 AND t.kind='ufw.management.apply' AND t.status='succeeded' AND t.finished_at>now()-interval '30 days'
 AND t.payload_json->>'axottle_expected_agent_id'=ag.id AND t.payload_json->>'node_port'=n.node_port::text
 AND jsonb_typeof(t.payload_json->'api_sources')='array'
 ) SELECT ips FROM verified WHERE (SELECT count(*) FROM verified)=1`, pid, in.Conn).Scan(&raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			storageFailure(w)
			return
		}
		var addresses []netip.Addr
		if err == nil && json.Unmarshal(raw, &addresses) != nil {
			storageFailure(w)
			return
		}
		writeJSON(w, 200, map[string]any{"api_sources": addresses})
		return
	}
	s := a.install
	if s == nil || a.agents == nil {
		fail(503, "Служба установки недоступна.")
		return
	}
	if action == "start-status" {
		s.logins.status(w, r, pid, op.ID)
		return
	}
	if action == "resume" {
		a.resumeInstall(w, r, op, pid)
		return
	}
	if action == "standby" || action == "register" {
		a.handleStandby(w, r, op, pid, action)
		return
	}
	var q setupRequest
	if decodeJSONLimit(r, &q, 64<<10) != nil || !q.normalize() {
		fail(400, "Проверьте публичный IP и полное имя домена.")
		return
	}
	ctx := r.Context()
	if q.Mode == "subscription" && !canSetupSubscription(op) {
		fail(403, "Только владелец панели может установить сервер подписок.")
		return
	}
	if action == "dns" && q.Domain != "" {
		writeJSON(w, 200, s.dns(ctx, q))
		return
	}
	if (action != "host-key" && action != "start") || q.Port < 1 || q.Port > 65535 || !installUser.MatchString(q.User) {
		fail(400, "Проверьте порт и пользователя SSH.")
		return
	}
	if !installOrigin.MatchString(s.origin) || s.bundle == nil {
		fail(503, "Для установки нужен подписанный релиз и HTTPS-адрес AXOTTLE_PUBLIC_URL на Core.")
		return
	}
	select {
	case s.slots <- struct{}{}:
	default:
		fail(429, "Уже выполняются другие установки. Повторите позднее.")
		return
	}
	started := false
	defer func() {
		if !started {
			<-s.slots
		}
	}()
	if action == "host-key" {
		_, pin, err := s.connect(ctx, q.setupSSH, true)
		if err != nil {
			sshFailure(err).write(w)
			return
		}
		writeJSON(w, 200, map[string]string{"fingerprint": pin})
		return
	}
	if !q.validCDN() {
		fail(400, "Для Yandex Cloud CDN нужны IPv4, два разных домена, автоматический TLS, Primary, UFW и IP источника Remnawave API. Порты 80, 443 и 9003 должны быть свободны.")
		return
	}
	if !q.valid() {
		if q.Mode == "subscription" {
			fail(400, "Проверьте публичный IPv4 и подключение Remnawave. Домен можно оставить пустым. Порты TCP 80 и 443 должны быть свободны.")
			return
		}
		fail(400, "Проверьте имя ноды (3–30 символов), порт, профиль Remnawave и параметры TLS.")
		return
	}
	if q.UFW && !canCheckSecurity(op) || (q.Inkdown || q.CDN != "") && !op.Can("selfsteal.manage") {
		fail(403, "Нужны права на управление безопасностью для UFW и на управление SelfSteal для публикации сайта. Отключите недоступные действия или обратитесь к администратору.")
		return
	}
	// A new delivery node is prepared before the domain is moved. Do not
	// expect DNS to point to this host, change it or queue certificate work.
	dns := setupDNS{Addresses: []string{}}
	if q.Mode != "subscription" {
		dns = s.dns(ctx, q)
	}
	if q.Mode == "relay" && q.Domain != "" && (!dns.Ready || len(dns.Addresses) != 1 || dns.Addresses[0] != q.IP) {
		fail(422, "Укажите одну A-запись на адрес Relay или оставьте домен пустым.")
		return
	}
	if !dns.Ready && (q.Cert == "auto_issue" || q.DNS == "cloudflare_auto") {
		fail(422, "Повторите проверку DNS. "+dns.Message)
		return
	}
	job := &setupJob{api: a, project: pid, op: op, recipe: "nr_" + randomHex(12), node: randomHex(16), dns: dns}
	if q.Mode == "subscription" {
		token, _ := extractOperatorToken(r)
		digest := sha256.Sum256([]byte(token))
		job.ownerSessionHash = hex.EncodeToString(digest[:])
	}
	// Validate the selected project, panel and profile before logging in.
	access := q.setupSSH
	q.Password, q.Key = "", ""
	job.q = q
	if q.CDN != "" {
		if _, err := job.cdnTemplate(ctx); err != nil {
			fail(422, "Шаблон сайта CDN недоступен. Выберите другой шаблон.")
			return
		}
	}
	if q.Inkdown {
		job.siteRequest = siteRequest(r, pid)
	}
	if err := job.preparePanel(ctx); err != nil {
		fail(422, err.Error())
		return
	}
	// Only the wizard opts in. Keep the synchronous contract for existing API clients.
	if r.URL.Query().Get("background") == "1" {
		ticket := s.logins.begin(pid, op.ID, q.IP)
		if ticket == nil {
			fail(409, "Проверка SSH этой ноды уже выполняется. Дождитесь результата первой установки.")
			return
		}
		started = true // The worker now owns the slot, including on failure.
		go ticket.run(job, access)
		ticket.reply().write(w)
		return
	}
	result := job.loginAndReserve(ctx, access, func(string) {})
	started = result.status == http.StatusAccepted
	result.write(w)
}

func (job *setupJob) loginAndReserve(ctx context.Context, access setupSSH, progress func(string)) loginReply {
	a, op, q := job.api, job.op, job.q
	s := a.install
	client, _, err := s.connect(ctx, access, false)
	access = setupSSH{}
	if err != nil {
		return sshFailure(err)
	}
	progress("check")
	if job.arch, err = checkSSH(ctx, client, q); err != nil {
		client.Close()
		return sshFailure(err)
	}
	progress("register")
	if job.q.Location == nil {
		job.q.Location = map[string]string{}
	}
	loc := job.q.Location
	if loc["country_code"] == "" {
		if info, ok := lookupGeoIP(ctx, q.IP); ok {
			loc["country_code"] = info.CountryCode
			loc["country_name"] = info.CountryName
			if loc["city"] == "" {
				loc["city"] = info.City
			}
			if loc["provider"] == "" {
				loc["provider"] = info.ISP
			}
		} else {
			loc["country_code"] = inferCountryFromName(q.Name)
		}
	}
	if cc := loc["country_code"]; cc != "" {
		loc["country"] = cc
		loc["country_flag"] = countryCodeToFlag(cc)
		if loc["country_name"] == "" {
			loc["country_name"] = countryCodeToName(cc)
		}
	}
	job.client = client
	if err = job.preparePrimary(ctx); err != nil {
		client.Close()
		return loginFailure(422, err.Error())
	}
	if q.adopt != nil {
		if err = job.confirmAdoption(ctx); err != nil {
			client.Close()
			return loginFailure(409, err.Error())
		}
	} else if q.Mode == "subscription" {
		// The original check can predate a slow login and host inspection.
		if err = job.preparePanel(ctx); err != nil {
			client.Close()
			return loginFailure(422, err.Error())
		}
	}
	if err = job.reserve(ctx); err != nil {
		client.Close()
		if errors.Is(err, errSubscriptionAccess) {
			return loginFailure(403, err.Error())
		}
		if errors.Is(err, errSetupConflict) || errors.Is(err, errSubscriptionDomain) {
			return loginFailure(409, err.Error())
		}
		return loginFailure(500, "Не удалось создать журнал установки. Установка не запускалась.")
	}
	a.recordAudit(ctx, op, "node.install.start", "node", job.node, q.Name, "Запущена установка по SSH", true)
	go func() { defer func() { <-s.slots }(); job.run() }()
	return loginReply{202, map[string]string{"id": job.node, "recipe_id": job.recipe, "status": "running"}}
}

type setupJob struct {
	relayExpected                        *time.Time
	relayPage                            *relaySiteRequest
	relay                                tcprelay.Config
	ports                                []setupPort
	siteRequest                          *http.Request
	registration                         bool
	resumeOrder                          int
	resumeStep                           string
	api                                  *APIPlane
	op                                   *Operator
	q                                    setupRequest
	project, recipe, node, agent, ticket string
	panel, token, arch                   string
	ownerSessionHash                     string
	dns                                  setupDNS
	client                               *ssh.Client
}

type installKey struct {
	agent, node, secret, pollID string
	resume                      bool
	port                        int
}

type setupStep struct {
	kind, title string
	do          func(context.Context) error
}

func (j *setupJob) deferred() bool {
	return j.q.Mode == "create_new" && len(j.q.Inbounds) == 0
}

func (j *setupJob) steps() []setupStep {
	verify := setupStep{"remnawave.verify_online", "Проверка подключения Remnawave", j.verifyRemote}
	create := setupStep{"remnawave.create_node", "Создание ноды в выбранном профиле", j.createRemote}
	if j.registration {
		if j.q.UFW && len(j.ports) > 0 {
			return []setupStep{{"ufw.inbounds", "Разрешение выбранных входов в UFW", j.allowStandbyInbounds}, create, verify}
		}
		return []setupStep{create, verify}
	}
	steps := []setupStep{
		{"agent.dependencies", "Проверка и установка недостающих пакетов для агента", j.prepareTools},
	}
	if j.q.adopt != nil {
		steps = []setupStep{{"subscription.backup", "Проверка и резервная копия действующей выдачи", j.backupSubscription}}
	} else if j.q.Mode == "subscription" {
		steps = append([]setupStep{{"subscription.prepare", "Подготовка Python, Docker и Compose для сервера подписок", j.prepareSubscription}}, steps...)
	}
	if j.q.CDN != "" {
		steps = append(steps, setupStep{"cdn.prepare", "Подготовка Nginx и Certbot для Yandex Cloud CDN", j.prepareCDN})
	}
	steps = append(steps,
		setupStep{"agent.ssh_install", "Установка подписанного агента по SSH", j.bootstrap},
		setupStep{"agent.await_heartbeat", "Регистрация и первый отчёт агента", j.heartbeat})
	if j.q.adopt != nil {
		return append(steps, setupStep{"subscription.verify", "Повторная проверка выдачи после регистрации", j.confirmAdoption})
	}
	if j.q.Mode == "bot_runner" || j.q.Mode == "subscription" {
		return steps
	}
	if j.q.Mode == "relay" {
		return append(steps, setupStep{"relay.apply", "Установка TCP-ретранслятора и проверка TLS через мост", j.installRelay})
	}
	if j.q.UFW {
		steps = append(steps, setupStep{"ufw.bootstrap", "Настройка UFW и проверка доступа SSH", j.setupUFW})
	}
	if j.q.Cert == "auto_issue" {
		steps = append(steps, setupStep{"cert.auto_issue", "Выпуск сертификата через HTTP-01", j.issue})
	}
	if j.q.CDN != "" {
		steps = append(steps, setupStep{"cdn.publish", "Настройка HTTPS и проверка источника CDN", j.publishCDN}, setupStep{"cdn.site", "Публикация сайта CDN и проверка HTTPS", j.setupCDNSite})
	}
	if j.q.Mode == "create_new" {
		if j.deferred() {
			steps = append(steps, setupStep{"remnanode.install", "Установка Remnanode в резерв. Регистрация в Remnawave отложена до выбора входов", j.remnaInstall})
		} else {
			steps = append(steps, setupStep{"remnanode.install", "Установка Remnanode", j.remnaInstall}, create)
		}
	}
	if !j.deferred() {
		steps = append(steps, verify)
	}
	if j.q.Inkdown {
		steps = append(steps, setupStep{"selfsteal.publish", "Установка Inkdown и проверка HTTPS на TCP/443", j.setupSite})
	}
	return steps
}

var errSetupConflict = errors.New("Эта нода уже добавлена или устанавливается. Проверьте её карточку и журнал установки.")

func (q setupRequest) nodeRole() (string, string) {
	switch q.Mode {
	case "subscription":
		return "subscription", "subscription_page"
	case "bot_runner":
		return "bot_runner", "telegram"
	case "relay":
		return "relay", "systemd_relay"
	default:
		return "worker", "remnanode_docker"
	}
}

func (j *setupJob) reserve(ctx context.Context) error {
	tx, e := j.api.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	q := j.q
	// The removed record of a previous server must not reserve its name/domain.
	if _, e = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext('axottle.node.setup'))"); e != nil {
		return e
	}
	if q.Mode == "subscription" {
		if e = j.lockSubscriptionAccess(ctx, tx); e != nil {
			return e
		}
		if q.adopt != nil {
			if e = j.lockAdoption(ctx, tx); e != nil {
				return e
			}
		}
	}
	nodeType, runtimeMode := q.nodeRole()
	primary, err := j.primaryForStandby()
	if err != nil {
		return err
	}
	rows, e := tx.QueryContext(ctx, `SELECT id,coalesce(management_mode,''),status,coalesce(remnawave_node_id,''),coalesce(connection_id,''),coalesce(project_id,''),
 (ip=$1 AND domain=$2 AND name=$5 AND node_type=$6 AND EXISTS(SELECT 1 FROM node_install_recipes r WHERE r.node_id=n.id AND mode='native_ssh' AND status='failed')),
 EXISTS(SELECT 1 FROM agents WHERE node_id=n.id), EXISTS(SELECT 1 FROM node_install_recipes WHERE node_id=n.id AND status='running')
 FROM nodes n WHERE status<>'removed' AND
 (ip=$1 OR ($2<>'' AND ((lower(domain)=$2 AND NOT coalesce(
   $7<>'' AND ip=$7 AND project_id=$4 AND connection_id=$8 AND node_type='subscription' AND runtime_mode='subscription_page',false))
   OR domain_config_json#>>'{yandex_cdn,address}'=$2)) OR ($3<>'' AND remnawave_node_id=$3) OR (project_id=$4 AND lower(name)=lower($5))) FOR UPDATE`, q.IP, q.Domain, q.Node, j.project, q.Name, nodeType, primary, q.Conn)
	if e != nil {
		return e
	}
	defer rows.Close()
	reuse := false
	for rows.Next() {
		var id, mgmt, status, remote, conn, p string
		var retry, agent, running bool
		if e = rows.Scan(&id, &mgmt, &status, &remote, &conn, &p, &retry, &agent, &running); e != nil {
			return e
		}
		attach := q.Mode == "attach_existing" && status == "imported" && mgmt == "unmanaged"
		retry = retry && (q.Mode == "create_new" || q.Mode == "relay" || q.Mode == "bot_runner" || q.Mode == "subscription") && mgmt == "managed" && status == "active"
		if reuse || agent || running || !(attach || retry) || conn != q.Conn || remote != q.Node || p != j.project || !j.op.Can("nodes.edit") {
			return errSetupConflict
		}
		j.node = id
		reuse = true
	}
	if e = rows.Err(); e != nil {
		return e
	}
	if !reuse {
		loc, _ := json.Marshal(q.Location)
		_, e = tx.ExecContext(ctx, `INSERT INTO nodes(id,project_id,name,display_name,ip,domain,dns_mode,cert_mode,ssh_user,ssh_port,ssh_auth_mode,
    node_port,connection_id,remnawave_node_id,config_profile_uuid,status,management_mode,traffic_status,agent_status,health_status,
    country_code,country_name,city,location_json,node_type,runtime_mode,source,notes,created_at,updated_at)
    VALUES($1,$2,$3,$3,$4,$5,$6,$7,$8,$9,$10,$11,nullif($12,''),nullif($13,''),$14,'active','managed','standby','not_installed','unknown',$15,$16,$17,$18::jsonb,$20,$21,'manual',$19,now(),now())`,
			j.node, j.project, q.Name, q.IP, q.Domain, q.DNS, q.Cert, q.User, q.Port, q.Auth, q.NodePort, q.Conn, q.Node, q.Profile, q.Location["country_code"], q.Location["country_name"], q.Location["city"], string(loc), q.Notes, nodeType, runtimeMode)
		if e != nil {
			return e
		}
	}
	if q.CDN != "" {
		var conflict bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM nodes WHERE status<>'removed' AND id<>$1 AND
 (lower(domain)=$2 OR domain_config_json#>>'{yandex_cdn,address}' IN ($2,$3)))`, j.node, q.CDN, q.Domain).Scan(&conflict); err != nil {
			return err
		}
		if conflict {
			return errSetupConflict
		}
	}
	if q.CDN != "" || reuse && q.Mode == "create_new" {
		if _, e = tx.ExecContext(ctx, "UPDATE nodes SET domain_config_json=(coalesce(domain_config_json,'{}'::jsonb) - 'yandex_cdn') || $2::jsonb WHERE id=$1", j.node, j.domainConfig()); e != nil {
			return e
		}
	}
	if q.Mode == "relay" {
		if e = saveRelay(ctx, tx, j.node, q.RelayTarget, j.relay); e != nil {
			return e
		}
	}
	// The primary-domain trigger already handles the SUB row. Do not mark
	// an intentional pre-cutover DNS state as a failed or completed check.
	if q.Domain != "" && q.Mode != "subscription" {
		ips, _ := json.Marshal(j.dns.Addresses)
		_, e = tx.ExecContext(ctx, `INSERT INTO node_domains(id,node_id,domain,managed,dns_mode,cert_mode,dns_ready,dns_addresses,dns_last_error,dns_checked_at)
  VALUES($1,$2,$3,true,$4,$5,$6,$7::jsonb,$8,now())
  ON CONFLICT (node_id,domain) DO UPDATE SET dns_ready=EXCLUDED.dns_ready,dns_addresses=EXCLUDED.dns_addresses,
  dns_last_error=EXCLUDED.dns_last_error,dns_checked_at=EXCLUDED.dns_checked_at,updated_at=now()`,
			randomHex(16), j.node, q.Domain, q.DNS, q.Cert, j.dns.Ready, string(ips), j.dns.Message)
		if e != nil {
			return e
		}
	}
	if e = j.recordSetup(ctx, tx, "native_ssh"); e != nil {
		return e
	}
	j.ticket = "axe_" + randomHex(24)
	sum := sha256.Sum256([]byte(j.ticket))
	if _, e = tx.ExecContext(ctx, `UPDATE agent_enrollment_tokens SET revoked_at=now() WHERE node_id=$1 AND used_at IS NULL AND revoked_at IS NULL AND id IN (SELECT id FROM node_install_recipes WHERE node_id=$1 AND mode='native_ssh')`, j.node); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO agent_enrollment_tokens(id,node_id,token_hash,token_prefix,expires_at,created_by,role,token_kind,project_id) VALUES($1,$2,$3,$4,now()+interval '13 minutes',$5,'node','single',$6)`, j.recipe, j.node, hex.EncodeToString(sum[:]), j.ticket[:12], j.op.Username, j.project); e != nil {
		return e
	}
	return tx.Commit()
}

func (j *setupJob) recordSetup(ctx context.Context, tx *sql.Tx, mode string) error {
	q := j.q
	// No form, password, private key or invitation is written to the recipe.
	params, _ := json.Marshal(map[string]any{
		"use_primary": q.Primary, "registration_agent_id": j.agent, "adopt_subscription": q.adopt != nil,
		"setup_ufw": q.UFW, "publish_inkdown": q.Inkdown, "cdn_site": q.CDNSite, "cdn_origin": q.Domain, "cdn_address": q.CDN, "deferred_registration": j.deferred(), "ip": q.IP, "connection_id": q.Conn,
		"config_profile_uuid": q.Profile, "active_inbounds": q.Inbounds, "node_port": q.NodePort, "remnawave_attach_mode": q.Mode})
	if _, e := tx.ExecContext(ctx, `INSERT INTO node_install_recipes(id,node_id,mode,status,created_by,params) VALUES($1,$2,$5,'running',$3,$4::jsonb)`, j.recipe, j.node, j.op.Username, string(params), mode); e != nil {
		return e
	}
	for i, step := range j.steps() {
		if _, e := tx.ExecContext(ctx, `INSERT INTO node_install_steps(id,recipe_id,step_order,type,title)VALUES($1,$2,$3,$4,$5)`, randomHex(16), j.recipe, i+1, step.kind, step.title); e != nil {
			return e
		}
	}
	return nil
}

func (j *setupJob) run() {
	ctx, cancel := context.WithTimeout(j.api.install.ctx, 85*time.Minute)
	defer cancel()
	if j.client != nil {
		defer j.client.Close()
	}
	status, msg := "success", ""
	steps := j.steps()
	offset := 0
	if j.resumeOrder > 0 {
		// Earlier versions have fewer SSH steps. Use the original journal's
		// order and match every remaining step by type as well.
		offset = j.resumeOrder - 1
		for len(steps) > 0 && steps[0].kind != j.resumeStep {
			steps = steps[1:]
		}
		if len(steps) == 0 {
			status, msg = "failed", "Не найден сохранённый этап установки."
		}
	}
	for i, step := range steps {
		order := offset + i + 1
		result, err := j.api.db.ExecContext(ctx, `
   UPDATE node_install_steps SET status='running',started_at=now()
   WHERE recipe_id=$1 AND step_order=$2 AND type=$5 AND status='pending' AND EXISTS(
    SELECT 1 FROM node_install_recipes r JOIN nodes n ON n.id=r.node_id
    WHERE r.id=$1 AND r.status='running' AND n.project_id=$3 AND n.status<>'removed' AND coalesce(n.connection_id,'')=$4)`, j.recipe, order, j.project, j.q.Conn, step.kind)
		if err != nil || !oneSetupRow(result) {
			status, msg = "failed", "Нода удалена, изменена или журнал недоступен."
			break
		}
		outcome := "success"
		detail := "{}"
		if e := step.do(ctx); e != nil {
			var failure *siteFailure
			if errors.As(e, &failure) {
				raw, _ := json.Marshal(failure)
				detail = string(raw)
			}
			status, outcome, msg = "failed", "failed", e.Error()
		}
		if _, err = j.api.db.ExecContext(ctx, `UPDATE node_install_steps SET status=$3,error=$4,result=CASE WHEN type='cdn.site' THEN $5::jsonb ELSE result END,finished_at=now() WHERE recipe_id=$1 AND step_order=$2`, j.recipe, order, outcome, msg, detail); err != nil {
			status, msg = "failed", "Запись этапа в журнал не удалась."
		}
		if status != "success" {
			break
		}
		if _, err = j.api.db.ExecContext(ctx, `UPDATE node_install_recipes SET updated_at=now() WHERE id=$1`, j.recipe); err != nil {
			status, msg = "failed", "Журнал временно недоступен."
			break
		}
	}
	done, stop := context.WithTimeout(context.Background(), 8*time.Second)
	defer stop()
	_, _ = j.api.db.ExecContext(done, `UPDATE agent_enrollment_tokens SET revoked_at=now() WHERE id=$1 AND used_at IS NULL`, j.recipe)
	_, _ = j.api.db.ExecContext(done, `UPDATE node_install_steps SET status=CASE WHEN status='pending' THEN 'skipped' ELSE 'failed' END,finished_at=now() WHERE recipe_id=$1 AND status IN ('pending','running')`, j.recipe)
	_, _ = j.api.db.ExecContext(done, `UPDATE node_install_recipes SET status=$2,error=$3,finished_at=now(),updated_at=now() WHERE id=$1`, j.recipe, status, msg)
	summary := "Установка по SSH"
	if j.registration {
		summary = "Регистрация резервной ноды в Remnawave"
	}
	if status == "success" && j.q.Mode == "create_new" && j.api.agents != nil {
		_, _ = j.api.startNodeRegionCheck(done, j.node, j.project)
	}
	j.api.recordAudit(done, j.op, "node.install.finish", "node", j.node, j.q.Name, summary, status == "success")
}

func oneSetupRow(r sql.Result) bool { n, err := r.RowsAffected(); return err == nil && n == 1 }

func (j *setupJob) heartbeat(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()
	for {
		err := j.api.db.QueryRowContext(ctx, `SELECT a.id FROM agents a JOIN agent_enrollment_tokens t ON t.used_by_agent=a.id AND t.node_id=a.node_id
    WHERE t.id=$1 AND a.node_id=$2 AND a.status='online' AND a.last_heartbeat_at>t.used_at`, j.recipe, j.node).Scan(&j.agent)
		if err == nil {
			break
		}
		if !errors.Is(err, sql.ErrNoRows) || !waitInstall(ctx, time.Second) {
			return errors.New("Нет первого отчёта от зарегистрированного агента. Проверьте подключение к панели.")
		}
	}
	q := j.q
	result, err := j.api.db.ExecContext(ctx, `UPDATE nodes SET status='active',management_mode='axottle_managed',agent_status='online',
    ip=$3,ssh_user=$4,ssh_port=$5,ssh_auth_mode=$6,domain=coalesce(nullif($7,''),domain),
    dns_mode=CASE WHEN $7='' THEN dns_mode ELSE $8 END,cert_mode=CASE WHEN $7='' THEN cert_mode ELSE $9 END,
    node_port=$10,config_profile_uuid=$11,updated_at=now()
    WHERE id=$1 AND project_id=$2 AND status<>'removed'`, j.node, j.project, q.IP, q.User, q.Port, q.Auth, q.Domain, q.DNS, q.Cert, q.NodePort, q.Profile)
	if err != nil || !oneSetupRow(result) {
		return errors.New("Агент подключён, но обновить карточку не удалось.")
	}
	if q.Mode == "subscription" {
		return j.verifySubscriptionAgent(ctx)
	}
	return nil
}

func waitInstall(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func (j *setupJob) task(ctx context.Context, kind string, payload map[string]any, secret string) (map[string]any, error) {
	id := "tk_" + randomHex(12)
	if secret != "" {
		j.api.agents.installKeys.Store(id, installKey{agent: j.agent, node: j.node, secret: secret, port: j.q.NodePort, resume: j.resumeStep == "remnanode.install"})
		defer j.api.agents.installKeys.Delete(id)
	}
	payload["axottle_expected_agent_id"] = j.agent
	raw, _ := json.Marshal(payload)
	err := enqueueAgentTask(ctx, j.api.db, id, j.node, kind, string(raw), "axottle-install")
	if err != nil {
		return nil, errors.New("Не удалось поставить задачу агенту.")
	}
	timeout := 10 * time.Minute
	if strings.HasPrefix(kind, "relay.") {
		timeout = 90 * time.Second
		if kind == "relay.site" || kind == "relay.apply" && payload["backend"] == string(tcprelay.Nginx) {
			timeout = 4 * time.Minute
		}
	}
	if kind == "remnanode.install" {
		timeout = 46 * time.Minute
	}
	_, res, detail, err := j.api.waitAgentTask(ctx, j.node, id, timeout)
	if err != nil && kind == "ufw.bootstrap" && detail != "" && len(detail) <= 512 {
		return nil, errors.New("UFW · " + detail)
	}
	if err != nil {
		if kind == "remnanode.install" {
			switch detail {
			case "docker compose: signal: killed", "remnanode image timeout":
				return nil, errors.New("Истекло время загрузки или запуска образа Remnanode. Проверьте доступ к Docker Hub и продолжите через «Добавить ноду → Незавершённые установки».")
			case "remnanode image unavailable":
				return nil, errors.New("Docker не смог загрузить образ Remnanode. Проверьте доступ к Docker Hub и журнал Docker на ноде.")
			case "каталог содержит другую конфигурацию: используйте привязку существующей ноды":
				return nil, errors.New("Установка остановлена. Файлы Remnanode отличаются от параметров мастера. Проверьте порт, сертификат и Compose в /opt/remnanode.")
			case "remnanode container already exists":
				return nil, errors.New("Контейнер Remnanode уже существует. Проверьте его состояние и привязку в Remnawave.")
			}
		}
		if kind == "remnanode.install" && strings.Contains(detail, "docker.io") && strings.Contains(detail, "context deadline exceeded") {
			return nil, errors.New("Истекло время установки Docker. Проверьте доступность репозиториев и продолжите установку через «Добавить ноду». Агент уже установлен.")
		}
		clean, stop := context.WithTimeout(context.Background(), 4*time.Second)
		defer stop()
		canceled, cancelErr := j.api.db.ExecContext(clean, `UPDATE agent_tasks SET status='canceled',finished_at=now(),updated_at=now() WHERE id=$1 AND status IN ('pending','leased')`, id)
		if strings.HasPrefix(kind, "relay.") && detail != "" && len(detail) <= 512 {
			return nil, errors.New("Relay · " + detail)
		}
		if kind == "remnanode.install" && cancelErr == nil && oneSetupRow(canceled) {
			return nil, errors.New("Нет подтверждения задачи " + id + ". Откройте «Добавить ноду → Незавершённые установки». Перед повтором агент проверит наличие Remnanode.")
		}
		return nil, errors.New("Нет подтверждения выполнения. Проверьте задачу " + id + " в журнале агента.")
	}
	return res, nil
}

func (j *setupJob) issue(ctx context.Context) error {
	if j.q.CDN != "" {
		// A public address routed by NAT need not be present on a local interface.
		// Keep the agent's interface guard for regular nodes. Verify the origin
		// again over the pinned installation session and via ACME HTTP-01.
		if dns := j.api.install.dns(ctx, j.q); !dns.Ready {
			return errors.New(dns.Message)
		}
		report := make(setupTail, 128)
		if err := j.cdnSSH(ctx, "issue", report); err != nil {
			return err
		}
		expiry, err := cdnExpiry(report)
		if err != nil {
			return err
		}
		return j.saveExpiry(ctx, expiry)
	}
	res, e := j.task(ctx, "cert.issue", map[string]any{"domain": j.q.Domain}, "")
	if e != nil {
		return errors.New("Выпуск TLS через HTTP-01 требует доступного TCP/80. " + e.Error())
	}
	expiry, e := time.Parse(time.RFC3339, strField(res, "expires_at"))
	if e != nil || strField(res, "domain") != j.q.Domain || !expiry.After(time.Now()) || res["test"] == true {
		return errors.New("Агент не подтвердил действующий сертификат домена.")
	}
	return j.saveExpiry(ctx, expiry)
}

func (j *setupJob) saveExpiry(ctx context.Context, expiry time.Time) error {
	// The primary node card and the domain list read different columns.
	tx, e := j.api.db.BeginTx(ctx, nil)
	if e != nil {
		return errors.New("Сертификат выпущен. Обновите статус домена в карточке.")
	}
	defer tx.Rollback()
	result, e := tx.ExecContext(ctx, `UPDATE nodes SET cert_not_after=$3,cert_checked_at=now(),cert_issuer='Let''s Encrypt',cert_last_error='',cert_days_left=$4,updated_at=now() WHERE id=$1 AND domain=$2 AND project_id=$5 AND status='active'`, j.node, j.q.Domain, expiry, int(time.Until(expiry).Hours()/24), j.project)
	if e != nil || !oneSetupRow(result) {
		return errors.New("Сертификат выпущен. Проверьте основной домен ноды.")
	}
	result, e = tx.ExecContext(ctx, `UPDATE node_domains SET cert_not_after=$3,cert_checked_at=now(),cert_issuer='Let''s Encrypt',cert_last_error='',updated_at=now() WHERE node_id=$1 AND domain=$2`, j.node, j.q.Domain, expiry)
	if e != nil || !oneSetupRow(result) || tx.Commit() != nil {
		return errors.New("Сертификат выпущен. Обновите статус домена в карточке.")
	}
	return nil
}
