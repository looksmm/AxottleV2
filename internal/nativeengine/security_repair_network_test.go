package nativeengine

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSecurityRepairNetworkLab needs an explicitly marked disposable Lima VM.
// The guest gateway maps to the host loopback, never a public listener.
// Only the native agent protocol is exposed. The admin API stays in-process.
func TestSecurityRepairNetworkLab(t *testing.T) {
	if os.Getenv("AXOTTLE_TEST_RECOVERY_LAB") != "disposable-network-test" {
		t.Skip("requires a disposable Ubuntu VM")
	}
	home := filepath.Clean(os.Getenv("LIMA_HOME"))
	if filepath.Dir(home) != "/private/tmp" || !strings.HasPrefix(filepath.Base(home), "axo-net.") {
		t.Fatal("expected isolated LIMA_HOME")
	}
	script, err := os.ReadFile("testdata/recovery-lab.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, service := range []string{"fail2ban", "crowdsec"} {
		t.Run(service, func(t *testing.T) {
			f := repairFixture(t)
			f.exec("DELETE FROM agent_tasks; UPDATE agents SET capabilities_json='{}',last_heartbeat_at=now()-interval '1 hour',status='offline'")
			invitation := "axe_" + randomHex(24)
			if _, err := f.db.Exec("UPDATE agent_enrollment_tokens SET token_hash=$1 WHERE id='invite'", fmt.Sprintf("%x", sha256.Sum256([]byte(invitation)))); err != nil {
				t.Fatal(err)
			}
			run := startRecoveryLabAgent(t, f, service, script, invitation)
			wait := func(label, query string) {
				t.Helper()
				waitRecoveryLab(t, f, label, query)
			}
			wait("enrolled, heartbeat", "SELECT EXISTS(SELECT FROM agents WHERE node_id='n' AND status='online' AND capabilities_json->>'can_recover_security_service'='true')")
			// Simulate an existing enrollment and due checks without changing the
			// system clock, schedule or the age of the actual service evidence.
			f.exec("UPDATE agents SET enrolled_at=now()-interval '2 days'")
			cycle := func() {
				t.Helper()
				if err := f.agents.securityCycle(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			check := func(state string) {
				t.Helper()
				f.exec("UPDATE agent_tasks SET created_at=created_at-interval '61 minutes' WHERE kind='security.check' AND status='succeeded'")
				cycle()
				wait("unit "+state, fmt.Sprintf("SELECT EXISTS(SELECT FROM agent_tasks WHERE kind='security.check' AND created_at>now()-interval '1 minute' AND status='succeeded' AND result_json->'ids'->>'%s_unit'='%s')", service, state))
			}
			check("healthy")
			repairAPI(f, service, currentRepair(f, "off").Revision, 200)
			currentRepair(f, "armed")
			run("fail")
			check("failed")
			cycle()
			wait("single recovery", "SELECT count(*)=1 FROM agent_tasks WHERE kind='security.recover' AND status='succeeded'")
			currentRepair(f, "queued")
			cycle()
			wait("verification", "SELECT count(*)=1 FROM agent_tasks WHERE kind='security.check' AND status='succeeded' AND payload_json->>'reason'='panel_security_verify'")
			cycle()
			currentRepair(f, "recovered")
			run("active")
			f.check("SELECT count(*)=1 FROM node_events WHERE kind='security.recovery'")
			f.check("SELECT count(*)=1 FROM audit_log WHERE action='security.recovery.recovered'")
			run("stop")
			check("stopped")
			cycle()
			if currentRepair(f, "blocked").Reason != "stopped" {
				t.Fatal("manual stop not preserved")
			}
			cycle()
			f.check("SELECT count(*)=1 FROM audit_log WHERE action='security.recovery.blocked' AND metadata_json->>'reason'='stopped'")
			f.check("SELECT count(*)=1 FROM agent_tasks WHERE kind='security.recover'")
			run("inactive")
		})
	}
}

func startRecoveryLabAgent(t *testing.T, f agentModeFixture, service string, script []byte, invitation string) func(string) {
	t.Helper()
	origin, cert := recoveryLabServer(t, f)
	guest := func(action string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "limactl", "shell", "--workdir", "/", "lab", "--", "sudo", "bash", "-s", "--", service, action)
		var input strings.Builder
		if action == "start-agent" {
			fmt.Fprintf(&input, "cert='%s'\norigin='%s'\ninvitation='%s'\n", cert, origin, invitation)
		}
		input.Write(script)
		cmd.Stdin = strings.NewReader(input.String())
		// Neither the invitation nor the enrollment state belongs in test logs.
		var stderr strings.Builder
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %w %s", action, err, strings.ReplaceAll(stderr.String(), invitation, "[redacted]"))
		}
		return nil
	}
	run := func(action string) {
		t.Helper()
		if err := guest(action); err != nil {
			t.Fatal(err)
		}
	}
	run("preflight")
	t.Cleanup(func() {
		if err := guest("cleanup"); err != nil {
			t.Error(err)
		}
	})
	run("start-agent")
	return run
}

func waitRecoveryLab(t *testing.T, f agentModeFixture, label, query string) {
	t.Helper()
	deadline := time.Now().Add(40 * time.Second)
	for {
		var ok bool
		if err := f.db.QueryRowContext(t.Context(), query).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		if ok {
			t.Log(label)
			return
		}
		if time.Now().After(deadline) {
			var tasks string
			if err := f.db.QueryRow("SELECT coalesce(string_agg(kind||':'||status,', ' ORDER BY created_at),'none') FROM agent_tasks").Scan(&tasks); err != nil {
				t.Fatal(err)
			}
			t.Fatalf("timeout %s, tasks %s", label, tasks)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func recoveryLabServer(t *testing.T, f agentModeFixture) (string, string) {
	t.Helper()
	gateway := net.ParseIP("192.168.5.2")
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(10 * time.Minute), IPAddresses: []net.IP{gateway}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/agent/v1/heartbeat" || path == "/agent/v1/enroll" || path == "/agent/v1/tasks/poll" || (strings.HasPrefix(path, "/agent/v1/tasks/") && strings.HasSuffix(path, "/result")) {
			if f.agents.Handle(w, r) {
				return
			}
		}
		http.NotFound(w, r)
	}))
	s.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	s.StartTLS()
	t.Cleanup(s.Close)
	return fmt.Sprintf("https://%s:%d", gateway, s.Listener.Addr().(*net.TCPAddr).Port), string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}
