package nativeengine

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestManualDNS(t *testing.T) {
	for _, raw := range []string{"localhost", "127.0.0.1", "169.254.169.254", "10.0.0.4", "::1", "fc00::7", "100.64.1.1", "::ffff:127.0.0.1", "198.18.1.2", "fe80::2%eth0"} {
		if setupAddress(raw) {
			t.Fatal(raw)
		}
	}
	q := setupRequest{setupSSH: setupSSH{IP: "1.2.3.4", Port: 22}, Name: "RU-6", DNS: "manual", Cert: "auto_issue", Mode: "create_new", Domain: "Ru6.example.org.", Conn: "c", Profile: "pr", NodePort: 3000}
	if !q.normalize() || !q.valid() || q.Domain != "ru6.example.org" {
		t.Fatal("valid manual DNS rejected")
	}
	for _, tc := range []struct {
		ips []string
		ok  bool
	}{
		{[]string{"1.2.3.4"}, true}, {[]string{"1.2.3.4", "5.6.7.8"}, false}, {[]string{"1.2.3.4", "2001:4860::1"}, false}, {nil, false},
	} {
		s := &nodeInstaller{lookup: func(_ context.Context, fqdn string) ([]string, error) {
			if fqdn != "ru6.example.org." {
				t.Fatal(fqdn)
			}
			return tc.ips, nil
		}}
		if r := s.dns(t.Context(), q); r.Ready != tc.ok || (!r.Ready && r.Message == "") {
			t.Fatal(r)
		}
	}
	if canSetup(&Operator{Permissions: []string{"nodes.create", "nodes.operate", "nodes.view"}}) {
		t.Fatal("missing remnawave permission")
	}
	if !canSetup(&Operator{Permissions: []string{"nodes.create", "nodes.operate", "nodes.view", "remnawave.manage"}}) {
		t.Fatal("setup denied")
	}
}

// Real SSH transport against an ephemeral local server. No shell is executed.
func setupTestSSH(t *testing.T, s *nodeInstaller, script chan<- string, authCalls *atomic.Int32) string {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(m ssh.ConnMetadata, b []byte) (*ssh.Permissions, error) {
		authCalls.Add(1)
		if m.User() == "root" && string(b) == "sample-pass" {
			return nil, nil
		}
		return nil, errors.New("denied")
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	s.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "1.2.3.4:22" {
			return nil, errors.New("unexpected address")
		}
		return (&net.Dialer{}).DialContext(ctx, network, l.Addr().String())
	}
	go func() {
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			go func() {
				defer c.Close()
				_, ch, reqs, e := ssh.NewServerConn(c, cfg)
				if e != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for channel := range ch {
					link, in, e := channel.Accept()
					if e != nil {
						return
					}
					req := <-in
					if req == nil || req.Type != "exec" || bytes.Contains(req.Payload, []byte("axe_")) || bytes.Contains(req.Payload, []byte("sample-pass")) {
						link.Close()
						return
					}
					req.Reply(true, nil)
					raw, _ := io.ReadAll(link)
					if len(raw) > 0 {
						script <- string(raw)
					}
					link.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
					link.Close()
				}
			}()
		}
	}()
	return ssh.FingerprintSHA256(signer.PublicKey())
}
func TestInstallSSHKeyMismatch(t *testing.T) {
	s := &nodeInstaller{}
	var sent atomic.Int32
	expected := setupTestSSH(t, s, nil, &sent)
	q := setupSSH{IP: "1.2.3.4", Port: 22, User: "root", Auth: "password", Password: "sample-pass"}
	if _, pin, e := s.connect(t.Context(), q, true); e != nil || pin != expected {
		t.Fatal(e)
	}
	q.Fingerprint = "SHA256:" + strings.Repeat("x", 43)
	if _, _, e := s.connect(t.Context(), q, false); e == nil || sent.Load() != 0 {
		t.Fatal("credential sent before host key check")
	}
}

func TestNodeInstallPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("node_install_recipes node_install_steps node_domains node_current_status remnawave_connections agent_enrollment_tokens admins admin_projects admin_totp sessions") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	var created atomic.Int32
	rw := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer remna-test" {
			t.Error("wrong api credential")
			w.WriteHeader(401)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/nodes":
			fmt.Fprint(w, `{"response":[]}`)
		case "GET /api/config-profiles/profile":
			fmt.Fprint(w, `{"response":{"uuid":"profile","inbounds":[{"uuid":"in"}]}}`)
		case "GET /api/keygen":
			fmt.Fprint(w, `{"response":{"secretKey":"example-node-secret"}}`)
		case "POST /api/nodes":
			var q struct {
				Name, Address string
				ConfigProfile struct {
					ActiveConfigProfileUuid string
					ActiveInbounds          []string
				}
			}
			if json.NewDecoder(r.Body).Decode(&q) != nil || q.Name != "RU-6" || q.Address != "1.2.3.4" || q.ConfigProfile.ActiveConfigProfileUuid != "profile" || strings.Join(q.ConfigProfile.ActiveInbounds, "/") != "in" {
				t.Error("bad remote node")
			}
			created.Add(1)
			w.WriteHeader(201)
			fmt.Fprint(w, `{"response":{"uuid":"registered","port":3000,"address":"1.2.3.4"}}`)
		case "GET /api/nodes/registered":
			fmt.Fprint(w, `{"response":{"uuid":"registered","address":"1.2.3.4","isConnected":true,"port":3000}}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer rw.Close()
	exec(fmt.Sprintf(`INSERT INTO admins(id,username,permissions)VALUES('admin','admin','["*"]');
 INSERT INTO sessions(id,admin_id,token_hash,expires_at)VALUES('s','admin','%x',now()+interval '1 hour');
 INSERT INTO admin_projects(admin_id,project_id)VALUES('admin','p');
 INSERT INTO remnawave_connections(id,project_id,name,api_url,api_token_encrypted)VALUES('c','p','test','%s/api','remna-test');
 INSERT INTO nodes(id,project_id,name,ip,domain,status)VALUES('former','p','RU-6','5.6.7.8','ru6.example.org','removed');`, sha256.Sum256([]byte("setup-test")), rw.URL))
	agent := NewAgentPlane(db, nil)
	api := NewAPIPlane(db, agent)
	api.StartNodeInstalls(t.Context(), "https://panel.example.org", "pinned-script")
	s := api.install
	s.rw = rw.Client()
	var calls atomic.Int32
	script := make(chan string, 1)
	pin := setupTestSSH(t, s, script, &calls)
	addrs := []string{"1.2.3.4"}
	s.lookup = func(context.Context, string) ([]string, error) { return addrs, nil }
	var auth string
	call := func(method, path string, data any, want int) map[string]any {
		t.Helper()
		wire, _ := json.Marshal(data)
		req := httptest.NewRequest(method, path, bytes.NewReader(wire))
		w := httptest.NewRecorder()
		if strings.HasPrefix(path, "/agent") {
			req.Header.Set("Authorization", "Bearer "+auth)
			if !agent.Handle(w, req) {
				t.Fatal(path)
			}
		} else {
			req.Header.Set(nativeSessionHeader, "setup-test")
			req.Header.Set("X-Axottle-Project", "p")
			if !api.Handle(w, req) {
				t.Fatal(path)
			}
		}
		if w.Code != want {
			t.Fatalf("%s %d expected %d: %.200s", path, w.Code, want, w.Body.String())
		}
		var doc map[string]any
		if json.Unmarshal(w.Body.Bytes(), &doc) != nil {
			t.Fatal(path)
		}
		return doc
	}
	q := setupRequest{setupSSH: setupSSH{IP: "1.2.3.4", Port: 22, User: "root", Auth: "password", Password: "sample-pass", Fingerprint: pin}, Name: "RU-6", Domain: "ru6.example.org", DNS: "manual", Cert: "auto_issue", Mode: "create_new", Conn: "c", Profile: "profile", NodePort: 3000, Inbounds: []string{"in"}, Location: map[string]string{"country_code": "RU"}}
	base := "/api/v1/nodes/install/"
	if call("POST", base+"dns", q, 200)["dns_ready"] != true {
		t.Fatal("dns")
	}
	addrs = []string{"1.2.3.5"}
	call("POST", base+"start", q, 422)
	addrs = []string{"1.2.3.4"}
	q.Conn = "other"
	call("POST", base+"start", q, 422)
	q.Conn = "c"
	call("POST", "/api/v1/nodes", q, 409)
	if calls.Load() != 0 {
		t.Fatal("unexpected SSH login")
	}
	start := call("POST", base+"start", q, 202)
	node := start["id"].(string)
	select {
	case wire := <-script:
		parts := strings.Split(wire, "\n")
		if len(parts) != 4 || parts[0] != "https://panel.example.org" || parts[1] != node || parts[3] != "pinned-script" || !enrollTokenRe.MatchString(parts[2]) {
			t.Fatal("invalid bootstrap")
		}
		invitation := map[string]any{"enrollment_token": parts[2]}
		registered := call("POST", "/agent/v1/enroll", invitation, 200)
		auth = registered["auth_token"].(string)
		call("POST", "/agent/v1/enroll", invitation, 401)
	case <-time.After(4 * time.Second):
		t.Fatal("missing SSH bootstrap")
	}
	call("POST", "/agent/v1/heartbeat", map[string]string{"version": "test"}, 200)
	for _, kind := range []string{"cert.issue", "remnanode.install"} {
		task := call("GET", "/agent/v1/tasks/poll?wait=4", nil, 200)
		if task["kind"] != kind {
			t.Fatal("wrong task", task["kind"])
		}
		payload := task["payload"].(map[string]any)
		res := map[string]any{"container_up": true}
		if kind == "cert.issue" {
			if payload["domain"] != q.Domain {
				t.Fatal("wrong domain")
			}
			res = map[string]any{"domain": q.Domain, "expires_at": time.Now().Add(time.Hour)}
		} else if payload["secret_key"] != "example-node-secret" {
			t.Fatal("missing remnanode credential")
		}
		call("POST", "/agent/v1/tasks/"+task["id"].(string)+"/result", map[string]any{"status": "succeeded", "result": res}, 200)
	}
	var status, msg string
	for i := 0; i < 100; i++ {
		if err := db.QueryRow("SELECT status,coalesce(error,'') FROM node_install_recipes WHERE node_id=$1", node).Scan(&status, &msg); err != nil {
			t.Fatal(err)
		}
		if status != "running" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status != "success" || created.Load() != 1 || calls.Load() != 1 {
		t.Fatal(status, msg)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM nodes n JOIN node_domains d ON d.node_id=n.id WHERE n.id=$1 AND n.management_mode='axottle_managed' AND n.remnawave_node_id='registered' AND d.dns_ready AND d.cert_not_after>now() AND coalesce(n.ssh_key_encrypted,'')=''`, node).Scan(&count); err != nil || count != 1 {
		t.Fatal("node missing", err)
	}
	for _, table := range strings.Fields("node_install_recipes node_install_steps agent_tasks audit_log nodes") {
		if err := db.QueryRow("SELECT count(*) FROM " + table + " r WHERE row_to_json(r)::text ~ 'sample-pass|example-node-secret|remna-test'").Scan(&count); err != nil || count != 0 {
			t.Fatal("secret in", table, err)
		}
	}
	follow := setupJob{api: api, node: randomHex(16), op: &Operator{}, project: "p", q: q}
	if !errors.Is(follow.reserve(t.Context()), errSetupConflict) {
		t.Fatal("duplicate accepted")
	}
}

func TestSetupPanelURL(t *testing.T) {
	for u, ok := range map[string]bool{"https://example.com/api": true, "http://127.0.0.1:18089/api": true, "http://127.0.0.1:8080": false, "http://example.com": false, "https://wrong@example.com": false} {
		if setupPanelURL(u, "127.0.0.1:18089") != ok {
			t.Fatal(u)
		}
	}
	if setupPanelURL("http://example.com:8080", "example.com:8080") {
		t.Fatal("nonlocal proxy")
	}
}
