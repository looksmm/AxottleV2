package nativeengine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2/internal/remnapage"
	"github.com/looksmm/AxottleV2/internal/subpage"
	"golang.org/x/crypto/ssh"
)

// The SSH controller stays responsible for the running page and DNS. This
// path enrols a node agent only. It never bootstraps a second page on top.
//
//go:embed node_adopt_subscription.sh
var sshAdoptSubscription string

type subscriptionAdoption struct {
	server   subpage.Server
	revision string
}

type adoptionStatus struct {
	State          string `json:"state"`
	Name           string `json:"name"`
	Node           string `json:"node_id,omitempty"`
	Online         bool   `json:"online"`
	Revision       string `json:"revision,omitempty"`
	VerifyRevision string `json:"verify_revision,omitempty"`
	recipe, agent  string
}

func canAdoptServer(c *subpage.Server) bool {
	return c != nil && !c.CheckOnly && !c.PanelBinding && c.SetupNode == "" && c.TargetNodeID == "" && installPin.MatchString(c.TargetKey) && subpage.ValidServerIP(c.Target) && subpage.ValidServerIP(c.Origin)
}

// A stale form may not attach a different server after a DNS switch,
// replacement, failed setup, or change in the controller's binding.
func adoptionInventory(ctx context.Context, db bindingReader, c *subpage.Server) (adoptionStatus, error) {
	v := adoptionStatus{Name: "SUB-1", State: "ready"}
	var id, name, mode, recipe, status string
	var matches, adopted, registered, online, claimed bool
	err := db.QueryRowContext(ctx, `
 SELECT EXISTS(SELECT FROM franchise_claims WHERE resource='host:'||$4),
 coalesce(n.id,''),coalesce(n.name,''),coalesce(n.management_mode,''),
 coalesce(n.project_id=$1 AND n.connection_id=$2 AND n.status='active' AND n.node_type='subscription' AND
 n.runtime_mode='subscription_page' AND n.domain=$4 AND n.remnawave_node_id IS NULL,false),
 coalesce(r.id,''),coalesce(r.status,''),coalesce(r.params @> '{"adopt_subscription":true}',false),
 EXISTS(SELECT FROM agents WHERE node_id=n.id),
 EXISTS(SELECT FROM agents WHERE node_id=n.id AND role='node' AND status='online' AND last_heartbeat_at>now()-interval '3 minutes')
 FROM (SELECT 1) anchor LEFT JOIN nodes n ON n.ip=$3 AND n.status<>'removed'
 LEFT JOIN LATERAL (SELECT id,status,params FROM node_install_recipes WHERE node_id=n.id ORDER BY created_at DESC,id DESC LIMIT 1) r ON true
 ORDER BY n.id LIMIT 1`, c.Project, c.Connection, c.Target, c.Domain).Scan(&claimed, &id, &name, &mode, &matches, &recipe, &status, &adopted, &registered, &online)
	if err != nil {
		return v, err
	}
	if claimed || id != "" && !matches {
		return adoptionStatus{State: "conflict", Name: v.Name}, nil
	}
	if id != "" {
		v.Node, v.Name, v.Online = id, name, online
		switch {
		case status == "running" && adopted:
			v.State = "running"
		case registered && adopted && status == "failed":
			v.State = "incomplete"
			if mode == "axottle_managed" && online {
				// A failed post-check must belong to this exact enrollment.
				// Neither a failed bootstrap nor a replacement agent may resume here.
				var enrolled, step string
				err = db.QueryRowContext(ctx, `
SELECT a.id,extract(epoch from a.enrolled_at)::text,s.id FROM agent_enrollment_tokens t
 JOIN agents a ON a.id=t.used_by_agent AND a.node_id=t.node_id
 JOIN node_install_steps s ON s.recipe_id=t.id AND s.type='subscription.verify' AND s.status='failed'
 WHERE t.id=$1 AND t.node_id=$2 AND t.project_id=$3 AND t.used_at IS NOT NULL AND t.revoked_at IS NULL
 AND a.role='node' AND a.status='online' AND a.last_heartbeat_at>t.used_at
 AND a.last_heartbeat_at>clock_timestamp()-interval '3 minutes' AND a.capabilities_json @> '{"subscription_delivery":true}'
 AND EXISTS(SELECT FROM node_install_steps h WHERE h.recipe_id=t.id AND h.type='agent.await_heartbeat' AND h.status='success')
 AND NOT EXISTS(SELECT FROM node_install_steps x WHERE x.recipe_id=t.id AND x.id<>s.id AND x.status<>'success')`, recipe, id, c.Project).Scan(&v.agent, &enrolled, &step)
				if err == nil {
					v.recipe = recipe
					v.VerifyRevision = remnapage.Hash([]any{"verify", c, c.BindingRevision, id, name, recipe, step, v.agent, enrolled})
				} else if !errors.Is(err, sql.ErrNoRows) {
					return v, err
				}
			}
		case registered && mode == "axottle_managed" && status != "running":
			v.State = "linked"
		case !registered && mode == "managed" && adopted && status == "failed":
			v.State = "failed"
		default:
			v.State = "conflict"
		}
	}
	if v.State == "ready" || v.State == "failed" {
		v.Revision = remnapage.Hash([]any{c, c.BindingRevision, id, name, recipe, status})
	}
	return v, nil
}

func (l *installLogins) pending(project, ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range l.items {
		if p.project == project && p.ip == ip && p.result.status == 0 {
			return true
		}
	}
	return false
}

func (a *APIPlane) adoptionAvailable() bool {
	return a.install != nil && a.agents != nil && a.install.bundle != nil && installOrigin.MatchString(a.install.origin)
}

func activeDelivery(report subpage.Report, c *subpage.Server) bool {
	return report.Domain == c.Domain && report.Origin == c.Origin && report.Target == c.Target && report.Prefix == c.Prefix &&
		report.Current == c.Target && report.Healthy && report.Ready && report.OriginReady && report.Installed && report.HTTPS && report.Synced &&
		report.CheckedUntil > time.Now().Unix()
}

func (a *APIPlane) adoptionView(ctx context.Context, c *subpage.Server, report subpage.Report) adoptionStatus {
	v, err := adoptionInventory(ctx, a.db, c)
	if err != nil {
		return adoptionStatus{State: "unavailable", Name: "SUB-1"}
	}
	if v.VerifyRevision != "" && (!a.adoptionAvailable() || !activeDelivery(report, c)) {
		v.VerifyRevision = ""
	}
	if v.Revision != "" {
		if !a.adoptionAvailable() || !activeDelivery(report, c) {
			v.State, v.Revision = "unavailable", ""
		} else if a.install.logins.pending(c.Project, c.Target) {
			v.State, v.Revision = "running", ""
		}
	}
	return v
}

func (a *APIPlane) adoptSubscription(w http.ResponseWriter, r *http.Request, op *Operator, c *subpage.Server) {
	fail := func(code int, msg string) { loginFailure(code, msg).write(w) }
	if r.Method != "POST" || !canSetupSubscription(op) || r.URL.Query().Has("node_id") || r.URL.Query().Has("partner") {
		fail(403, "Только владелец панели может подключить действующую выдачу.")
		return
	}
	if !a.adoptionAvailable() || !canAdoptServer(c) {
		fail(409, "Подключение действующей выдачи недоступно.")
		return
	}
	if r.URL.Query().Get("view") == "verify" {
		a.verifyAdoption(w, r, op, c)
		return
	}
	var in struct {
		Revision string `json:"revision"`
		Name     string `json:"name"`
		User     string `json:"ssh_user"`
		Auth     string `json:"ssh_auth_mode"`
		Password string `json:"ssh_password"`
		Key      string `json:"ssh_private_key"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || len(in.Revision) != 64 || !installUser.MatchString(in.User) ||
		!((in.Auth == "password" && in.Password != "" && in.Key == "") || (in.Auth == "key" && in.Key != "" && in.Password == "")) {
		fail(400, "Проверьте имя ноды и данные входа SSH.")
		return
	}
	ctx := r.Context()
	c, err := effectiveServer(ctx, a.db, c)
	if err != nil || !canAdoptServer(c) {
		fail(409, "Обновите состояние выдачи.")
		return
	}
	v, err := adoptionInventory(ctx, a.db, c)
	if err != nil {
		storageFailure(w)
		return
	}
	if v.Revision != in.Revision || v.Node != "" && v.Name != strings.TrimSpace(in.Name) {
		fail(409, "Настройки выдачи или нода изменились. Обновите состояние.")
		return
	}
	q := setupRequest{Mode: "subscription", Name: in.Name, Domain: c.Domain, Conn: c.Connection, DNS: "manual", Cert: "none",
		setupSSH: setupSSH{IP: c.Target, Port: 22, User: in.User, Auth: in.Auth, Fingerprint: c.TargetKey, pinnedED25519: true},
		adopt:    &subscriptionAdoption{server: *c, revision: v.Revision}}
	if !q.normalize() || !q.valid() {
		fail(422, "Укажите имя ноды от 3 до 30 символов и проверьте настройки SUB.")
		return
	}
	s := a.install
	select {
	case s.slots <- struct{}{}:
	default:
		fail(429, "Все места установки заняты. Повторите позже.")
		return
	}
	ticket := s.logins.begin(c.Project, op.ID, c.Target)
	if ticket == nil {
		<-s.slots
		fail(409, "Подключение уже выполняется.")
		return
	}
	token, _ := extractOperatorToken(r)
	digest := sha256.Sum256([]byte(token))
	job := &setupJob{op: op, api: a, recipe: "nr_" + randomHex(12), node: randomHex(16), project: c.Project, q: q, ownerSessionHash: hex.EncodeToString(digest[:])}
	access := q.setupSSH
	access.Password, access.Key = in.Password, in.Key
	go ticket.run(job, access)
	ticket.reply().write(w)
}

func (j *setupJob) confirmAdoption(ctx context.Context) error {
	c := j.q.adopt.server
	check := j.api.install.adoptionCheck
	if check == nil {
		check = func(ctx context.Context, c subpage.Server) (subpage.Report, error) {
			return c.Run(ctx, "check", "", "")
		}
	}
	// Both controllers use a non-blocking lock. An overlapping status
	// refresh can briefly report "busy". Only repeat read-only checks.
	for attempt := 0; attempt < 3; attempt++ {
		r, err := check(ctx, c)
		if err == nil && activeDelivery(r, &c) {
			return nil
		}
		if j.agent == "" || (r.Current != "" && r.Current != c.Target) || attempt == 2 || !waitInstall(ctx, time.Duration(2+attempt)*time.Second) {
			break
		}
	}
	return errors.New("Не подтверждена рабочая выдача, синхронизация или возможность возврата. Обновите состояние сервера.")
}

func (j *setupJob) lockAdoption(ctx context.Context, tx *sql.Tx) error {
	old := j.q.adopt
	if _, err := lockDelivery(ctx, tx, bindingKey(&old.server)); err != nil {
		return errSetupConflict
	}
	c, err := subpage.LoadServer(j.project, j.q.Conn)
	if err != nil || !canAdoptServer(c) {
		return errSetupConflict
	}
	c, err = effectiveServer(ctx, tx, c)
	if err != nil || !canAdoptServer(c) {
		return errSetupConflict
	}
	v, err := adoptionInventory(ctx, tx, c)
	if err != nil {
		return err
	}
	if j.agent != "" {
		if v.VerifyRevision == "" || v.VerifyRevision != old.revision || v.Node != j.node || v.recipe != j.recipe || v.agent != j.agent {
			return errSetupConflict
		}
		return nil
	}
	if v.Revision == "" || v.Revision != old.revision {
		return errSetupConflict
	}
	return nil
}

func (c *subscriptionAdoption) input(phase string) io.Reader {
	s := c.server
	return strings.NewReader(strings.Join([]string{phase, s.Domain, s.Target, s.Origin, s.Prefix, ""}, "\n"))
}

func (j *setupJob) backupSubscription(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var exit *ssh.ExitError
	err := setupRun(ctx, j.client, j.q.User, sshReadiness+sshAdoptSubscription, j.q.adopt.input("backup"), io.Discard)
	if err == nil {
		return nil
	}
	if errors.As(err, &exit) {
		return adoptionError(exit.ExitStatus())
	}
	return errors.New("Нет подтверждения резервной копии. Агент не установлен.")
}

func adoptionError(code int) error {
	msg := map[int]string{
		90: "Проверьте параметры действующей выдачи и наличие Python 3.",
		91: "Домен, адреса или префикс отличаются от данных Core.",
		92: "Проверьте владельца и права файлов действующей выдачи.",
		93: "Контроллер или файлы выдачи отличаются от штатной версии.",
		94: "На сервере обнаружены другие службы или незавершённая установка.",
		95: "Проверьте Docker, Compose и состав контейнеров выдачи.",
		96: "Сервер выполняет другую операцию. Повторите после её окончания.",
		97: "Проверьте HTTPS и синхронизацию страниц.",
		98: "Не удалось сохранить и проверить резервную копию выдачи.",
	}[code]
	if msg == "" {
		msg = "Проверка работающей выдачи не завершена. Проверьте состояние сервера."
	}
	return &installSSHError{"subscription.check." + strconv.Itoa(code), msg}
}

// verifyAdoption only rechecks a registered SUB. No enrollment, installer,
// user-supplied SSH access, or DNS operation is involved.
func (a *APIPlane) verifyAdoption(w http.ResponseWriter, r *http.Request, op *Operator, c *subpage.Server) {
	var in struct {
		Revision string `json:"revision"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || len(in.Revision) != 64 {
		loginFailure(400, "Обновите состояние сервера.").write(w)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 125*time.Second)
	defer cancel()
	conflict := func() {
		loginFailure(409, "Нода или её привязка изменились. Обновите состояние.").write(w)
	}
	c, err := effectiveServer(ctx, a.db, c)
	if err != nil || !canAdoptServer(c) {
		conflict()
		return
	}
	v, err := adoptionInventory(ctx, a.db, c)
	if err != nil {
		storageFailure(w)
		return
	}
	if v.VerifyRevision != in.Revision || v.agent == "" || v.recipe == "" {
		conflict()
		return
	}
	token, _ := extractOperatorToken(r)
	digest := sha256.Sum256([]byte(token))
	j := &setupJob{op: op, api: a, recipe: v.recipe, node: v.Node, agent: v.agent, project: c.Project, ownerSessionHash: hex.EncodeToString(digest[:]),
		q: setupRequest{Conn: c.Connection, Domain: c.Domain, Mode: "subscription", setupSSH: setupSSH{IP: c.Target}, adopt: &subscriptionAdoption{server: *c, revision: v.VerifyRevision}}}
	started := time.Now()
	if err = j.confirmAdoption(ctx); err != nil {
		a.recordAudit(ctx, op, "node.install.verify", "node", v.Node, v.Name, "Повторная проверка выдачи", false)
		loginFailure(502, err.Error()).write(w)
		return
	}
	if err = j.finishAdoption(ctx, started); err != nil {
		switch {
		case errors.Is(err, errSubscriptionAccess):
			loginFailure(403, err.Error()).write(w)
		case errors.Is(err, errSetupConflict):
			conflict()
		default:
			storageFailure(w)
		}
		return
	}
	a.recordAudit(ctx, op, "node.install.verify", "node", v.Node, v.Name, "Повторная проверка выдачи", true)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (j *setupJob) finishAdoption(ctx context.Context, started time.Time) error {
	tx, err := j.api.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = j.lockSubscriptionAccess(ctx, tx); err != nil {
		return err
	}
	if err = j.lockAdoption(ctx, tx); err != nil {
		return err
	}
	target, err := lockRoleTarget(ctx, tx, &subpage.Server{Project: j.project, Connection: j.q.Conn, Target: j.q.IP, TargetNodeID: j.node, TargetAgentID: j.agent})
	if err != nil {
		return err
	}
	if target.State != "ready" {
		return errSetupConflict
	}
	// Keep the first observation in the same journal, including why it failed.
	result, err := tx.ExecContext(ctx, `UPDATE node_install_steps SET
 result=result||jsonb_build_object('previous_check',jsonb_build_object('started_at',started_at,'finished_at',finished_at,'error',error)),
 started_at=$2,finished_at=clock_timestamp(),status='success',error=NULL
 WHERE recipe_id=$1 AND type='subscription.verify' AND status='failed'`, j.recipe, started)
	if err != nil {
		return err
	}
	if !oneSetupRow(result) {
		return errSetupConflict
	}
	result, err = tx.ExecContext(ctx, `UPDATE node_install_recipes SET status='success',updated_at=clock_timestamp(),finished_at=clock_timestamp(),error=NULL
 WHERE id=$1 AND node_id=$2 AND mode='native_ssh' AND status='failed' AND params @> '{"adopt_subscription":true}'
 AND NOT EXISTS (SELECT FROM node_install_steps WHERE recipe_id=$1 AND status<>'success')`, j.recipe, j.node)
	if err != nil {
		return err
	}
	if !oneSetupRow(result) {
		return errSetupConflict
	}
	return tx.Commit()
}
