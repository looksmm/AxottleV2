package nativeengine

import (
	"archive/tar"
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
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-engine/runtime/subpool"
	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
	"github.com/looksmm/AxottleV2-sdk/tcprelay"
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
func setupTestSSH(t *testing.T, s *nodeInstaller, script chan<- string, authCalls *atomic.Int32, failTools *atomic.Bool) string {
	return setupTestSSHWith(t, s, script, authCalls, failTools, nil)
}

func setupTestSSHWith(t *testing.T, s *nodeInstaller, script chan<- string, authCalls *atomic.Int32, failTools *atomic.Bool, configure func(*ssh.ServerConfig)) string {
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
	if configure != nil {
		configure(cfg)
	}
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
					var status uint32
					if bytes.Contains(req.Payload, []byte("AXOTTLE_ADOPT")) {
						switch string(raw) {
						case "check\nsub.example.org\n1.2.3.4\n11.22.33.45\nsub\n":
							io.WriteString(link, "amd64\n")
						case "backup\nsub.example.org\n1.2.3.4\n11.22.33.45\nsub\n":
							if failTools != nil && failTools.Swap(false) {
								status = 98
							}
						default:
							t.Error("unexpected input when adopting SUB")
							status = 90
						}
					} else if bytes.Contains(req.Payload, []byte("AXO_SUB_READY")) {
						switch string(raw) {
						case "check\n1.2.3.4\n":
							io.WriteString(link, "amd64\n")
						case "prepare\n1.2.3.4\n":
							io.WriteString(link, "AXO_SUB_READY\n")
						default:
							t.Error("unexpected subscription bootstrap input")
							status = 80
						}
					} else if bytes.Contains(req.Payload, []byte("AXO_MISSING")) {
						if len(raw) != 0 {
							t.Error("credentials sent to package manager")
						}
						if failTools != nil && failTools.Swap(false) {
							io.WriteString(link, "untrusted output\nAXO_MISSING python3 sample-pass\n")
							status = 61
						}
					} else if len(raw) > 0 {
						script <- string(raw)
					} else {
						io.WriteString(link, "x86 login banner\namd64\n")
					}
					link.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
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
	expected := setupTestSSH(t, s, nil, &sent, nil)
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
	t.Run("subscription", func(t *testing.T) { checkNodeInstall(t, "subscription") })
	t.Run("subscription_pool", func(t *testing.T) { checkNodeInstall(t, "subscription_pool") })
	t.Run("bot_runner", func(t *testing.T) { checkNodeInstall(t, "bot_runner") })
	t.Run("relay", func(t *testing.T) { checkNodeInstall(t, "relay") })
	t.Run("immediate", func(t *testing.T) { checkNodeInstall(t, "immediate") })
	t.Run("standby", func(t *testing.T) { checkNodeInstall(t, "standby") })
	t.Run("attach", func(t *testing.T) { checkNodeInstall(t, "attach") })
}
func checkNodeInstall(t *testing.T, mode string) {
	bots := mode == "bot_runner"
	subscription := mode == "subscription" || mode == "subscription_pool"
	standby, attach, relay := mode == "standby", mode == "attach", mode == "relay"
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("node_install_recipes node_install_steps node_domains node_current_status remnawave_connections agent_enrollment_tokens admins admin_projects admin_totp sessions") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	// Production creates the primary domain row in an AFTER INSERT trigger
	// before the wizard can save the results of its DNS lookup.
	exec(`CREATE FUNCTION init_install_domain() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
  IF coalesce(NEW.domain,'')<>'' THEN
   INSERT INTO node_domains(id,node_id,domain)VALUES('primary-'||NEW.id,NEW.id,lower(NEW.domain));
  END IF;
  RETURN NEW;
 END $$;
 CREATE TRIGGER primary_setup_domain AFTER INSERT ON nodes FOR EACH ROW EXECUTE FUNCTION init_install_domain();`)
	var created atomic.Int32
	rw := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if relay || bots || subscription {
			t.Error("agent only installation contacted Remnawave")
			w.WriteHeader(403)
			return
		}
		if r.Header.Get("Authorization") != "Bearer remna-test" {
			t.Error("wrong api credential")
			w.WriteHeader(401)
			return
		}
		if attach && r.Method != "GET" {
			t.Error("mutation of existing node")
			w.WriteHeader(403)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/nodes":
			if attach {
				fmt.Fprint(w, `{"response":[{"uuid":"registered","name":"RU-6","address":"1.2.3.4","port":3000,"isConnected":true,"configProfile":{"activeConfigProfileUuid":"manualprofile","activeInbounds":[{"uuid":"manual1"},{"uuid":"manual2"}]}}]}`)
				return
			}
			fmt.Fprint(w, `{"response":[]}`)
		case "GET /api/config-profiles/profile":
			fmt.Fprint(w, `{"response":{"uuid":"profile","inbounds":[{"uuid":"in","port":1234,"type":"shadowsocks"},{"uuid":"unselected","port":3981,"type":"vless"}]}}`)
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
	var registeredID, registeredPrefix string
	agent.RegisterNative = func(project, id, agentID, prefix, version string) error {
		if project != "p" || id == "" || version != "looksmm-aaaaaaaaaaaa" {
			t.Fatal("wrong native enrollment scope")
		}
		registeredID, registeredPrefix = agentID, prefix
		return nil
	}
	api := NewAPIPlane(db, agent)
	api.StartNodeInstalls(t.Context(), "https://panel.example.org", "146", strings.Repeat("a", 40))
	s := api.install
	s.rw = rw.Client()
	s.bundle = func(ctx context.Context, arch string) (io.Reader, error) {
		if arch != "amd64" {
			return nil, errors.New("wrong architecture")
		}
		return strings.NewReader("pinned-script\nraw-bundle"), nil
	}
	var calls atomic.Int32
	script := make(chan string, 1)
	var failTools atomic.Bool
	pin := setupTestSSH(t, s, script, &calls, &failTools)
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
		if want == 204 {
			return nil
		}
		if json.Unmarshal(w.Body.Bytes(), &doc) != nil {
			t.Fatal(path)
		}
		return doc
	}
	q := setupRequest{setupSSH: setupSSH{IP: "1.2.3.4", Port: 22, User: "root", Auth: "password", Password: "sample-pass", Fingerprint: pin}, Name: "RU-6", Domain: "ru6.example.org", DNS: "manual", Cert: "auto_issue", Mode: "create_new", Conn: "c", Profile: "profile", NodePort: 3000, Inbounds: []string{"in"}, Location: map[string]string{"country_code": "RU"}}
	if standby {
		q.Inbounds = nil
	}
	if attach {
		exec(`INSERT INTO nodes(id,project_id,name,ip,status,management_mode,connection_id,remnawave_node_id) VALUES('manual','p','RU-6','1.2.3.4','imported','unmanaged','c','registered')`)
		q.Mode = "attach_existing"
		q.Node = "registered"
		q.Inbounds = nil
		q.Profile = ""
		q.NodePort = 0
		q.Cert = "existing"
	}
	base := "/api/v1/nodes/install/"
	if subscription {
		t.Setenv("AXOTTLE_SUBSCRIPTION_SERVER", "")
		t.Setenv("AXOTTLE_REMNAWAVE_CACHE_LISTEN", "127.0.0.1:18089")
		t.Setenv("AXOTTLE_REMNAWAVE_CACHE_UPSTREAM", "https://panel.example.org/")
		q.Mode, q.Cert, q.Profile, q.Inbounds, q.NodePort = "subscription", "none", "", nil, 0
		if mode == "subscription_pool" {
			q.Domain = ""
		}
		call("POST", base+"start", q, 403)
		exec(`CREATE TABLE franchise_claims (LIKE public.franchise_claims INCLUDING ALL);
 UPDATE admins SET is_bootstrap_superuser=true WHERE id='admin';
 UPDATE remnawave_connections SET api_url='http://127.0.0.1:18089/api' WHERE id='c';
 INSERT INTO franchise_claims(resource,service) VALUES ('host:partner.example.org','partner')`)
		partner := q
		partner.Domain = "partner.example.org"
		call("POST", base+"start", partner, 422)
		partner.Domain = "gateway.example.org"
		if _, err := db.Exec(`INSERT INTO system_settings(key,value_json)
 VALUES($1,'{"domain":"gateway.example.org","project":"p","connection":"c","node":"gateway","ip":"11.22.33.55","txt":"fixture"}')`,
			subpool.Key(partner.Domain)); err != nil {
			t.Fatal(err)
		}
		call("POST", base+"start", partner, 422)
		tx, err := db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		err = partner.checkSubscriptionDomain(t.Context(), tx, true)
		tx.Rollback()
		if err != errSubscriptionDomain {
			t.Fatal("gateway domain was available during registration", err)
		}
		// The existing SUB keeps the main domain while a second machine is prepared.
		inventory := t.TempDir() + "/delivery.json"
		if err := os.WriteFile(inventory, []byte(`{"Project":"p","Connection":"c","Domain":"ru6.example.org","Target":"11.22.33.44","Origin":"11.22.33.45","Prefix":"sub","Identity":"/fixture","OriginKey":"SHA256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","PanelBinding":true}`), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AXOTTLE_SUBSCRIPTION_SERVER", inventory)
		exec(`INSERT INTO nodes(id,project_id,name,ip,domain,status,node_type,runtime_mode,management_mode,connection_id)
 VALUES('primary','p','SUB-primary','11.22.33.44','ru6.example.org','active','subscription','subscription_page','axottle_managed','c')`)
		if q.Domain == "" {
			for _, ip := range []string{"11.22.33.44", "11.22.33.45"} {
				reserved := q
				reserved.IP = ip
				call("POST", base+"start", reserved, 422)
			}
		}
		// The subscription domain stays on the original machine until the
		// owner verifies the service and chooses to transfer DNS separately.
		s.lookup = func(context.Context, string) ([]string, error) {
			t.Error("delivery setup must not require DNS changes")
			return nil, errors.New("unexpected lookup")
		}
	}
	if relay {
		exec(tcprelaystore.Schema)
		exec(`CREATE TABLE node_config_contributions (LIKE public.node_config_contributions INCLUDING ALL);
   CREATE TABLE connection_bundles (LIKE public.connection_bundles INCLUDING ALL);
   INSERT INTO nodes(id,project_id,ip,name,domain,management_mode,status,connection_id,remnawave_node_id) VALUES('bridge','p','5.6.7.8','RU-test','bridge.example.org','axottle_managed','active','c','remote');
   INSERT INTO agents(id,node_id,auth_token_hash,status,last_heartbeat_at) VALUES('bridge-agent','bridge','bridge-hash','online',now());
   INSERT INTO connection_bundles(id,project_id,name,status,work_state,active_version_id)VALUES('flow','p','flow','applied','applied','v');
   INSERT INTO node_config_contributions(id,node_id,bundle_id,version_id,profile_role,status,body_fragment_json) VALUES('contrib','bridge','flow','v','entry','active','{"inbounds":[{"port":443,"protocol":"vless","streamSettings":{"network":"xhttp","security":"reality","realitySettings":{"serverNames":["bridge.example.org"]}}}]}');`)
		q.Mode, q.Cert, q.Profile, q.Inbounds = "relay", "none", "", nil
		q.RelayTarget, q.RelayLimit, q.NodePort = "bridge", 256, 8443
		s.verifyRelay = func(ctx context.Context, c tcprelay.Config) error {
			if c.ListenIP != "1.2.3.4" || c.Port != 8443 || c.TargetIP != "5.6.7.8" || c.ServerName != "bridge.example.org" {
				return errors.New("wrong relay probe")
			}
			return nil
		}
		if len(call("POST", base+"relay-targets", map[string]string{"connection_id": "c"}, 200)["targets"].([]any)) != 1 {
			t.Fatal("missing relay target")
		}
	}
	if bots {
		q.Mode, q.Domain, q.Cert, q.Conn, q.Profile, q.Inbounds, q.NodePort = "bot_runner", "", "none", "", "", nil, 0
		q.Profile = "forbidden"
		call("POST", base+"start", q, 400)
		q.Profile = ""
	}
	if !attach && !standby && !relay && !bots && !subscription {
		q.UFW = true
		call("POST", base+"start", q, 403)
		exec(`UPDATE admins SET permissions='["nodes.create","nodes.operate","nodes.edit","nodes.view","remnawave.manage","security.manage"]' WHERE id='admin'`)
	}
	if !bots && !subscription {
		if call("POST", base+"dns", q, 200)["dns_ready"] != true {
			t.Fatal("dns")
		}
		if !attach {
			addrs = []string{"1.2.3.5"}
			call("POST", base+"start", q, 422)
			addrs = []string{"1.2.3.4"}
		}
	}
	q.Conn = "other"
	if bots {
		call("POST", base+"start", q, 400)
		q.Conn = ""
	} else {
		call("POST", base+"start", q, 422)
		q.Conn = "c"
		call("POST", "/api/v1/nodes", q, 409)
	}
	if calls.Load() != 0 {
		t.Fatal("unexpected SSH login")
	}
	// No bundle or invitation may be sent when package preparation failed.
	failTools.Store(true)
	prep := call("POST", base+"start", q, 202)
	var prepError string
	for i := 0; i < 100; i++ {
		err := db.QueryRow(`SELECT r.error FROM node_install_recipes r
			JOIN agent_enrollment_tokens t ON t.id=r.id
			JOIN node_install_steps s ON s.recipe_id=r.id AND s.type='agent.dependencies'
			JOIN node_install_steps b ON b.recipe_id=r.id AND b.type='agent.ssh_install'
			WHERE r.id=$1 AND r.status='failed' AND t.revoked_at IS NOT NULL AND t.used_at IS NULL
			AND s.status='failed' AND b.status='skipped'`, prep["recipe_id"]).Scan(&prepError)
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if prepError != toolSetupError(61, []byte("\nAXO_MISSING python3\n")).Error() || len(script) != 0 {
		t.Fatal("unexpected tool failure or premature enrollment", prepError)
	}
	if subscription {
		// A failed VPN setup sharing the same name, IP, connection and
		// domain must never be repurposed as a delivery node on retry.
		exec("UPDATE nodes SET node_type='worker' WHERE ip='1.2.3.4'")
		call("POST", base+"start", q, 409)
		exec("UPDATE nodes SET node_type='subscription' WHERE ip='1.2.3.4'")
	}
	// Failed downloads must revoke an unused invitation, keep only the safe
	// selection and allow a fresh attempt without a second node row.
	original := s.bundle
	var attempt atomic.Int32
	s.bundle = func(ctx context.Context, arch string) (io.Reader, error) {
		if attempt.Add(1) == 1 {
			return nil, errors.New("release unavailable")
		}
		return original(ctx, arch)
	}
	failed := call("POST", base+"start", q, 202)
	if failed["id"] != prep["id"] {
		t.Fatal("tool failure retry created a second node")
	}
	var revoked bool
	for i := 0; i < 100; i++ {
		err := db.QueryRow(`SELECT t.revoked_at IS NOT NULL AND t.used_at IS NULL AND r.status='failed' AND r.error='release unavailable' FROM agent_enrollment_tokens t JOIN node_install_recipes r ON r.id=t.id WHERE r.id=$1`, failed["recipe_id"]).Scan(&revoked)
		if err != nil {
			t.Fatal(err)
		}
		if revoked {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !revoked {
		t.Fatal("failed download left invitation active")
	}
	start := call("POST", base+"start?background=1", q, 202)
	if start["status"] == "connecting" {
		ticket := map[string]any{"ticket": start["ticket"]}
		call("POST", base+"start-status", map[string]string{"ticket": "unknown"}, 404)
		deadline := time.Now().Add(5 * time.Second)
		for start["status"] == "connecting" && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
			start = call("POST", base+"start-status", ticket, 202)
		}
		if start["id"] == nil || call("POST", base+"start-status", ticket, 202)["id"] != start["id"] {
			t.Fatal("lost installation result after polling")
		}
	}
	if start["id"] != failed["id"] || start["recipe_id"] == failed["recipe_id"] {
		t.Fatal("retry failed")
	}
	node := start["id"].(string)
	select {
	case wire := <-script:
		parts := strings.SplitN(wire, "\n", 4)
		if len(parts) != 4 || parts[0] != "https://panel.example.org" || parts[1] != node || parts[3] != "pinned-script\nraw-bundle" || !enrollTokenRe.MatchString(parts[2]) {
			t.Fatal("invalid bootstrap")
		}
		invitation := map[string]any{"enrollment_token": parts[2], "agent_version": "looksmm-aaaaaaaaaaaa"}
		registered := call("POST", "/agent/v1/enroll", invitation, 200)
		auth = registered["auth_token"].(string)
		if registeredID != registered["agent_id"] || registeredPrefix != auth[:12] {
			t.Fatal("missing initial policy")
		}
		call("POST", "/agent/v1/enroll", invitation, 401)
	case <-time.After(4 * time.Second):
		t.Fatal("missing SSH bootstrap")
	}
	heartbeat := map[string]any{"version": "test"}
	if subscription {
		heartbeat["capabilities"] = map[string]bool{"subscription_delivery": true}
	}
	call("POST", "/agent/v1/heartbeat", heartbeat, 200)
	tasks := []string{"cert.issue", "remnanode.install"}
	if bots || subscription {
		tasks = nil
	}
	if relay {
		tasks = []string{"relay.apply"}
	}
	if q.UFW {
		tasks = append([]string{"ufw.bootstrap"}, tasks...)
	}
	for _, kind := range tasks {
		if attach {
			break
		}
		const poll = "/agent/v1/tasks/poll?wait=4&poll_id=AGENT_REQUEST_NONCE_12345"
		task := call("GET", poll, nil, 200)
		if task["kind"] != kind {
			t.Fatal("wrong task", task["kind"])
		}
		payload := task["payload"].(map[string]any)
		res := map[string]any{"container_up": true}
		if kind == "relay.apply" {
			if len(payload) != 6 || payload["axottle_expected_agent_id"] != registeredID || payload["target_ip"] != "5.6.7.8" || payload["port"] != float64(8443) {
				t.Fatal("unexpected relay payload")
			}
			res = map[string]any{"verified": true}
		} else if kind == "ufw.bootstrap" {
			if payload["ssh_port"] != float64(22) || payload["node_port"] != float64(3000) || payload["http"] != true || len(payload["inbounds"].([]any)) != 2 {
				t.Fatal("wrong firewall payload")
			}
			res = map[string]any{"active": true, "changed": true}
		} else if kind == "cert.issue" {
			if payload["domain"] != q.Domain {
				t.Fatal("wrong domain")
			}
			res = map[string]any{"domain": q.Domain, "expires_at": time.Now().Add(time.Hour)}
		} else if payload["secret_key"] != "example-node-secret" {
			t.Fatal("missing remnanode credential")
		}
		if kind == "remnanode.install" {
			old := task["id"].(string)
			replay := call("GET", poll, nil, 200)
			if replay["resume_install"] != nil || replay["id"] != old || replay["payload"].(map[string]any)["secret_key"] != payload["secret_key"] {
				t.Fatal("lost poll was not replayed")
			}
			call("GET", "/agent/v1/tasks/poll?wait=0&poll_id=ANOTHER_AGENT_REQUEST_345", nil, 204)
			call("GET", "/agent/v1/tasks/poll?wait=0", nil, 204)
			exec("UPDATE agent_tasks SET lease_expires_at=now()+interval '5 minutes' WHERE id='" + old + "'")
			call("GET", strings.Replace(poll, "wait=4", "wait=0", 1), nil, 204)
			call("POST", "/agent/v1/tasks/"+old+"/result", map[string]any{"status": "failed", "error_message": "install docker.io: context deadline exceeded"}, 200)
			for i := 0; i < 100; i++ {
				var failed bool
				if e := db.QueryRow("SELECT status='failed' AND error LIKE '%Docker%' FROM node_install_recipes WHERE id=$1", start["recipe_id"]).Scan(&failed); e == nil && failed {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			if standby {
				exec("UPDATE agent_tasks SET status='canceled' WHERE id='" + old + "'")
			} else {
				// Pre-1.1.36 journals do not contain the tools step.
				exec(fmt.Sprintf("DELETE FROM node_install_steps WHERE recipe_id='%s' AND type='agent.dependencies'; UPDATE node_install_steps SET step_order=step_order-1 WHERE recipe_id='%s'", start["recipe_id"], start["recipe_id"]))
			}
			row := call("POST", base+"standby", map[string]string{}, 200)
			items := row["resumable"].([]any)
			if len(items) != 1 || items[0].(map[string]any)["failed_task_id"] != old {
				t.Fatal("missing retry", row)
			}
			body := map[string]any{"recipe_id": start["recipe_id"], "failed_task_id": old}
			call("POST", base+"resume", map[string]any{"recipe_id": start["recipe_id"], "failed_task_id": "stale"}, 409)
			exec("UPDATE nodes SET ip='4.4.4.4' WHERE id='" + node + "'")
			call("POST", base+"resume", body, 409)
			exec("UPDATE nodes SET ip='1.2.3.4' WHERE id='" + node + "'")
			if standby {
				// A canceled installer may have completed locally. Check with the original
				// agent each time, before changing any steps in the recipe.
				for _, state := range []string{"active", "unknown", "absent"} {
					wire, _ := json.Marshal(body)
					req := httptest.NewRequest("POST", base+"resume", bytes.NewReader(wire))
					req.Header.Set(nativeSessionHeader, "setup-test")
					req.Header.Set("X-Axottle-Project", "p")
					rec := httptest.NewRecorder()
					done := make(chan bool, 1)
					go func() { done <- api.Handle(rec, req) }()
					check := call("GET", "/agent/v1/tasks/poll?wait=4", nil, 200)
					if check["kind"] != "service.status" || check["payload"].(map[string]any)["axottle_expected_agent_id"] != registeredID {
						t.Fatal("missing agent check")
					}
					result := map[string]any{"services": []map[string]string{{"name": "docker:remnanode", "state": state}}}
					call("POST", "/agent/v1/tasks/"+check["id"].(string)+"/result", map[string]any{"status": "succeeded", "result": result}, 200)
					want := 409
					if state == "absent" {
						want = 202
					}
					if !<-done || rec.Code != want {
						t.Fatal(state, rec.Code, rec.Body.String())
					}
				}
			} else if call("POST", base+"resume", body, 202)["id"] != node {
				t.Fatal("wrong node")
			}
			call("POST", base+"resume", body, 409)
			task = call("GET", "/agent/v1/tasks/poll?wait=4", nil, 200)
			if task["resume_install"] != true || task["kind"] != kind || task["id"] == old || task["payload"].(map[string]any)["secret_key"] != "example-node-secret" {
				t.Fatal("retry must only enqueue a fresh Remnanode task")
			}
		}
		call("POST", "/agent/v1/tasks/"+task["id"].(string)+"/result", map[string]any{"status": "succeeded", "result": res}, 200)
	}
	waitRecipe := func(id any) {
		t.Helper()
		var status, msg string
		for i := 0; i < 100; i++ {
			if err := db.QueryRow("SELECT status,coalesce(error,'') FROM node_install_recipes WHERE id=$1", id).Scan(&status, &msg); err != nil {
				t.Fatal(err)
			}
			if status != "running" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if status != "success" {
			t.Fatal(status, msg)
		}
	}
	waitRecipe(start["recipe_id"])
	if subscription {
		var ok bool
		err := db.QueryRow(`SELECT n.node_type='subscription' AND n.runtime_mode='subscription_page'
 AND n.connection_id='c' AND n.domain=$2 AND n.cert_mode='none' AND n.dns_mode='manual'
 AND n.remnawave_node_id IS NULL AND n.node_port=0 AND n.management_mode='axottle_managed'
 AND NOT EXISTS (SELECT 1 FROM agent_tasks WHERE node_id=n.id)
 AND NOT EXISTS (SELECT 1 FROM node_domains WHERE node_id=n.id AND ($2='' OR dns_checked_at IS NOT NULL))
 AND EXISTS (SELECT 1 FROM nodes WHERE id='primary' AND domain='ru6.example.org' AND ip='11.22.33.44')
 FROM nodes n WHERE n.id=$1`, node, q.Domain).Scan(&ok)
		if err != nil || !ok || created.Load() != 0 {
			t.Fatal("subscription role must remain unbound and ready for the delivery wizard", err)
		}
		job := &setupJob{api: api, agent: registeredID, node: node, project: "p", q: q}
		exec("UPDATE agents SET capabilities_json='{}'")
		if job.verifySubscriptionAgent(t.Context()) == nil {
			t.Fatal("accepted a delivery agent without subscription support")
		}
		return
	}
	if bots {
		var ok bool
		if err := db.QueryRow(`select node_type='bot_runner' and runtime_mode='telegram' and connection_id IS NULL and remnawave_node_id IS NULL and status='active' and management_mode='axottle_managed' and NOT EXISTS(select 1 from agent_tasks where node_id=n.id) from nodes n where id=$1`, node).Scan(&ok); err != nil || !ok {
			t.Fatal("bot runner was not ready or queued an unexpected task", err)
		}
		if _, err := db.Exec(`INSERT INTO agent_tasks(id,node_id,kind,payload_json,status,created_by) VALUES ('foreign',$1,'warp.install','{}','pending','legacy')`, node); err != nil {
			t.Fatal(err)
		}
		if task, err := agent.leaseNextTask(t.Context(), AgentIdentity{ID: registeredID, NodeID: node, Role: "node"}, ""); err != nil || task != nil {
			t.Fatal("bot runner received a VPN task", err)
		}
		if err := db.QueryRow("SELECT status='failed' FROM agent_tasks WHERE id='foreign'").Scan(&ok); err != nil || !ok {
			t.Fatal("task should fail closed", err)
		}
		return
	}
	if relay {
		if item := call("POST", base+"relay-status", map[string]string{"node_id": node}, 200); item["state"] != "verified" || item["target_id"] != "bridge" {
			t.Fatal(item)
		}
		var ok bool
		if e := db.QueryRow(`SELECT n.node_type='relay' AND n.runtime_mode='systemd_relay' AND n.remnawave_node_id IS NULL AND n.config_profile_uuid='' AND NOT EXISTS(SELECT FROM agent_tasks WHERE node_id=n.id AND kind<>'relay.apply') FROM nodes n WHERE n.id=$1`, node).Scan(&ok); e != nil || !ok {
			t.Fatal("unexpected node roles", e)
		}
		return
	}
	if attach {
		var ok bool
		err := db.QueryRow(`select config_profile_uuid='manualprofile' and remnawave_node_id='registered' and status='active' and management_mode='axottle_managed' and not exists(select 1 from agent_tasks where node_id='manual') from nodes where id='manual'`).Scan(&ok)
		if err != nil || !ok || node != "manual" || created.Load() != 0 {
			t.Fatal("failed to preserve imported node", err)
		}
		return
	}
	if standby {
		if created.Load() != 0 {
			t.Fatal("empty registration posted")
		}
		list := func() []any { return call("POST", base+"standby", map[string]string{}, 200)["nodes"].([]any) }
		if l := list(); len(l) != 1 || l[0].(map[string]any)["id"] != node {
			t.Fatal("missing standby", l)
		}
		body := map[string]any{"id": node, "config_profile_uuid": "profile", "active_inbounds": []string{}}
		call("POST", base+"register", body, 400)
		body["active_inbounds"] = []string{"invalid"}
		call("POST", base+"register", body, 422)
		body["active_inbounds"] = []string{"in"}
		body["id"] = "other"
		call("POST", base+"register", body, 409)
		body["id"] = node
		exec("UPDATE nodes SET project_id='other' WHERE name='RU-6'")
		if len(list()) != 0 {
			t.Fatal("cross-project listing")
		}
		call("POST", base+"register", body, 409)
		exec("UPDATE nodes SET project_id='p' WHERE name='RU-6'")
		exec(`UPDATE admins SET permissions='["nodes.create","nodes.operate","nodes.view","remnawave.manage"]' WHERE id='admin'`)
		call("POST", base+"register", body, 403)
		exec(`UPDATE admins SET permissions='["*"]' WHERE id='admin'`)
		exec("UPDATE agents SET last_heartbeat_at=now()-interval '10 minutes'")
		call("POST", base+"register", body, 409)
		exec("UPDATE agents SET last_heartbeat_at=now()")
		body["allow_ufw_inbounds"] = true
		call("POST", base+"register", body, 403)
		exec(`UPDATE admins SET permissions='["nodes.create","nodes.operate","nodes.edit","nodes.view","remnawave.manage","security.manage"]' WHERE id='admin'`)
		res := call("POST", base+"register", body, 202)
		call("POST", base+"register", body, 409)
		for _, kind := range []string{"ufw.status", "ufw.apply_rule", "ufw.apply_rule"} {
			task := call("GET", "/agent/v1/tasks/poll?wait=4", nil, 200)
			if task["kind"] != kind {
				t.Fatal("wrong standby task", task["kind"])
			}
			if kind == "ufw.apply_rule" && task["payload"].(map[string]any)["port"] != float64(1234) {
				t.Fatal("wrong standby port")
			}
			call("POST", "/agent/v1/tasks/"+task["id"].(string)+"/result", map[string]any{"status": "succeeded", "result": map[string]any{"enabled": true, "applied": true}}, 200)
		}
		waitRecipe(res["recipe_id"])
		if len(list()) != 0 || res["id"] != node {
			t.Fatal("registration pending after success")
		}
	}
	// One login per explicit start (packages fail, download fails, success).
	if created.Load() != 1 || calls.Load() != 3 {
		t.Fatal("unexpected SSH or registration count")
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM node_install_recipes WHERE node_id=$1 AND status='success' AND params->'active_inbounds'='["in"]'::jsonb AND params->>'config_profile_uuid'='profile'`, node).Scan(&count); err != nil || count != 1 {
		t.Fatal("missing selection", err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM nodes n JOIN node_domains d ON d.node_id=n.id WHERE n.id=$1 AND n.management_mode='axottle_managed' AND n.remnawave_node_id='registered' AND d.dns_ready AND d.cert_not_after>now() AND n.cert_not_after=d.cert_not_after AND coalesce(n.ssh_key_encrypted,'')=''`, node).Scan(&count); err != nil || count != 1 {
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

func TestSSHBundleTransport(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash unavailable")
	}
	tmp := t.TempDir()
	var input bytes.Buffer
	input.WriteString("https://panel.example.org\nnode\naxe_temp\n")
	w := tar.NewWriter(&input)
	for name, text := range map[string]string{
		"install.sh": `set -eu
test "$AXE_TOKEN" = axe_temp
test "$AXE_NODE_ID" = node
test "$AXE_URL" = https://panel.example.org
test "$(cat "$AXE_BUNDLE/test")" = sample
! grep -q axe_temp "$AXE_BUNDLE/test"
exit 53`,
		"test": "sample",
	} {
		if err := w.WriteHeader(&tar.Header{Name: name, Size: int64(len(text)), Mode: 0600}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, text); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", sshBootstrap)
	cmd.Env = append(os.Environ(), "TMPDIR="+tmp)
	cmd.Stdin = &input
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 53 || !strings.Contains(setupExit(exit.ExitCode()).Error(), "HTTPS") {
		t.Fatal("lost stage code", err)
	}
	if files, err := os.ReadDir(tmp); err != nil || len(files) != 0 {
		t.Fatal("archive left on disk", err)
	}
}

func TestInstallPorts(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{"port":1234,"type":"shadowsocks","rawInbound":{"protocol":"shadowsocks","settings":{"network":"tcp,udp"}}}`, "1234/tcp 1234/udp "},
		{`{"port":"443","type":"hysteria2"}`, "443/udp "},
		{`{"port":8443,"type":"vless","network":"xhttp"}`, "8443/tcp "},
		{`{"port":2053,"type":"vless","rawInbound":{"listen":"127.0.0.1"}}`, ""},
		{`{"port":2053,"type":"vless","rawInbound":{"listen":"::1"}}`, ""},
		{`{"port":0,"type":"vless"}`, "error"},
		{`{"port":3000,"type":"unknown"}`, "error"},
	} {
		var in setupInbound
		if err := json.Unmarshal([]byte(tc.raw), &in); err != nil {
			t.Fatal(err)
		}
		list, err := in.ports()
		got := ""
		if err != nil {
			got = "error"
		}
		for _, p := range list {
			got += fmt.Sprintf("%d/%s ", p.Port, p.Protocol)
		}
		if got != tc.want {
			t.Fatal(tc.raw, got)
		}
	}
}
