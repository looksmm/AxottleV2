package nativeengine

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/projects"
)

// A slow sshd or PAM login can outlast the HTTP proxy's response timeout.
// The wizard polls an opaque, operator-scoped ticket until a normal recipe
// exists. Never put SSH credentials, the request or the job in this registry.
type installLogins struct {
	mu    sync.Mutex
	items map[string]*installLogin
}

type installLogin struct {
	owner                            *installLogins
	id, project, operator, ip, stage string
	result                           loginReply
}

type loginReply struct {
	status int
	body   map[string]string
}

func (res loginReply) write(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, res.status, res.body)
}

func loginFailure(status int, message string) loginReply {
	return loginReply{status, map[string]string{"error": message}}
}

func sshFailure(err error) loginReply {
	res := loginFailure(422, err.Error())
	var typed *installSSHError
	if errors.As(err, &typed) {
		res.body["code"] = typed.code
	}
	return res
}

func (l *installLogins) begin(project, operator, ip string) *installLogin {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.items == nil {
		l.items = make(map[string]*installLogin)
	}
	for _, p := range l.items {
		if p.project == project && p.ip == ip && p.result.status == 0 {
			return nil
		}
	}
	p := &installLogin{owner: l, id: randomHex(24), project: project, operator: operator, ip: ip, stage: "login"}
	l.items[p.id] = p
	return p
}

func (p *installLogin) reply() loginReply {
	p.owner.mu.Lock()
	defer p.owner.mu.Unlock()
	if p.result.status != 0 {
		return p.result
	}
	return loginReply{202, map[string]string{"status": "connecting", "stage": p.stage, "ticket": p.id}}
}

func (p *installLogin) progress(stage string) {
	p.owner.mu.Lock()
	defer p.owner.mu.Unlock()
	p.stage = stage
}

func (p *installLogin) run(job *setupJob, access setupSSH) {
	s := job.api.install
	ctx, cancel := context.WithTimeout(projects.WithWorkspace(s.ctx, p.project, job.q.Conn), 5*time.Minute)
	defer cancel()
	res := job.loginAndReserve(ctx, access, p.progress)
	if res.status != http.StatusAccepted {
		<-s.slots
	}
	p.owner.mu.Lock()
	p.result = res
	p.owner.mu.Unlock()
	// Keep the terminal reply briefly so that a lost poll can be retried.
	time.AfterFunc(5*time.Minute, func() {
		p.owner.mu.Lock()
		delete(p.owner.items, p.id)
		p.owner.mu.Unlock()
	})
}

func (l *installLogins) status(w http.ResponseWriter, r *http.Request, project, operator string) {
	var q struct {
		Ticket string `json:"ticket"`
	}
	if decodeJSONLimit(r, &q, 256) != nil || q.Ticket == "" {
		loginFailure(400, "Укажите номер проверки SSH.").write(w)
		return
	}
	l.mu.Lock()
	p := l.items[q.Ticket]
	l.mu.Unlock()
	if p == nil || p.project != project || p.operator != operator {
		loginFailure(404, "Результат проверки SSH недоступен. Проверьте список нод перед повторным запуском.").write(w)
		return
	}
	p.reply().write(w)
}
