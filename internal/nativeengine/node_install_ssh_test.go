package nativeengine

import (
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestInstallSSHFailures(t *testing.T) {
	q := setupSSH{IP: "1.2.3.4", Port: 22, User: "root", Auth: "password", Password: "sample-pass"}
	expect := func(t *testing.T, err error, want string) {
		t.Helper()
		var failure *installSSHError
		if !errors.As(err, &failure) || failure.code != want || strings.Contains(err.Error(), q.Password) {
			t.Fatalf("want %s, got %#v", want, err)
		}
	}
	t.Run("dial timeout", func(t *testing.T) {
		s := &nodeInstaller{dial: func(context.Context, string, string) (net.Conn, error) { return nil, context.DeadlineExceeded }}
		_, _, err := s.connect(t.Context(), q, true)
		expect(t, err, "ssh.connect_timeout")
	})
	t.Run("no banner", func(t *testing.T) {
		c, peer := net.Pipe()
		defer peer.Close()
		s := &nodeInstaller{dial: func(context.Context, string, string) (net.Conn, error) { return c, nil }}
		ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
		defer cancel()
		_, _, err := s.connect(ctx, q, true)
		expect(t, err, "ssh.handshake_timeout")
	})
	t.Run("password rejected", func(t *testing.T) {
		var sent atomic.Int32
		s := &nodeInstaller{}
		auth := q
		auth.Fingerprint = setupTestSSH(t, s, nil, &sent, nil)
		auth.User = "other"
		_, _, err := s.connect(t.Context(), auth, false)
		expect(t, err, "ssh.auth_rejected")
		if sent.Load() != 1 {
			t.Fatal("unexpected password retry")
		}
	})
	t.Run("method unavailable", func(t *testing.T) {
		var sent atomic.Int32
		s := &nodeInstaller{}
		auth := q
		auth.Fingerprint = setupTestSSHWith(t, s, nil, &sent, nil, func(cfg *ssh.ServerConfig) {
			cfg.PasswordCallback = nil
			cfg.PublicKeyCallback = func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, errors.New("key only") }
		})
		_, _, err := s.connect(t.Context(), auth, false)
		expect(t, err, "ssh.auth_method")
		if sent.Load() != 0 {
			t.Fatal("unexpected password submission")
		}
	})
	t.Run("credentials accepted but another factor required", func(t *testing.T) {
		var sent atomic.Int32
		s := &nodeInstaller{}
		auth := q
		auth.Fingerprint = setupTestSSHWith(t, s, nil, &sent, nil, func(cfg *ssh.ServerConfig) {
			cfg.PasswordCallback = func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
				return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{
					PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
						return nil, errors.New("key required")
					},
				}}
			}
		})
		_, _, err := s.connect(t.Context(), auth, false)
		expect(t, err, "ssh.auth_partial")
	})
	for _, test := range []struct{ name, code string }{
		{"auth timeout", "ssh.auth_timeout"},
		{"disconnect", "ssh.auth_interrupted"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var sent atomic.Int32
			s := &nodeInstaller{}
			auth := q
			release := make(chan struct{})
			defer close(release)
			entered := make(chan struct{})
			auth.Fingerprint = setupTestSSHWith(t, s, nil, &sent, nil, func(cfg *ssh.ServerConfig) {
				cfg.PasswordCallback = func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
					close(entered)
					<-release
					return nil, nil
				}
			})
			dial := s.dial
			conn := make(chan net.Conn, 1)
			s.dial = func(ctx context.Context, n, a string) (net.Conn, error) {
				c, err := dial(ctx, n, a)
				conn <- c
				return c, err
			}
			ctx, cancel := context.WithTimeout(t.Context(), 1200*time.Millisecond)
			defer cancel()
			done := make(chan error, 1)
			go func() { _, _, err := s.connect(ctx, auth, false); done <- err }()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("did not reach authentication")
			}
			c := <-conn
			if test.name == "disconnect" {
				c.Close()
			}
			expect(t, <-done, test.code)
		})
	}
}

func TestInstallSSHSessionOutlivesLogin(t *testing.T) {
	var sent atomic.Int32
	s := &nodeInstaller{}
	pin := setupTestSSH(t, s, nil, &sent, nil)
	q := setupSSH{IP: "1.2.3.4", Port: 22, User: "root", Auth: "password", Password: "sample-pass", Fingerprint: pin}
	ctx, cancel := context.WithCancel(t.Context())
	c, _, err := s.connect(ctx, q, false)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if arch, err := checkSSH(t.Context(), c, setupRequest{setupSSH: q}); err != nil || arch != "amd64" {
		t.Fatalf("session lost: %v", err)
	}
	if sent.Load() != 1 {
		t.Fatal("unexpected password retry")
	}
}

func TestInstallSSHScopedPoll(t *testing.T) {
	var l installLogins
	item := l.begin("project", "operator", "192.0.2.1")
	if l.begin("project", "other", "192.0.2.1") != nil {
		t.Fatal("duplicate concurrent login")
	}
	poll := func(project, op string, code int, part string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/nodes/install/start-status", strings.NewReader(`{"ticket":"`+item.id+`"}`))
		w := httptest.NewRecorder()
		l.status(w, req, project, op)
		if w.Code != code || !strings.Contains(w.Body.String(), part) {
			t.Fatalf("unexpected poll %d %q", w.Code, w.Body.String())
		}
	}
	poll("other", "operator", 404, "error")
	poll("project", "other", 404, "error")
	poll("project", "operator", 202, "login")
	item.progress("check")
	poll("project", "operator", 202, "check")
	item.result = sshFailure(&installSSHError{"ssh.auth_timeout", "timeout"})
	poll("project", "operator", 422, "ssh.auth_timeout")
	poll("project", "other", 404, "error")
	if l.begin("project", "operator", "192.0.2.1") == nil {
		t.Fatal("cannot make a new explicit attempt")
	}
}
