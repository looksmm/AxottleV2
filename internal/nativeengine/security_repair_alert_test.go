package nativeengine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2/internal/paneltraffic"
)

func blockedAlert(t *testing.T) agentModeFixture {
	t.Helper()
	f := repairFixture(t)
	repairAPI(f, "fail2ban", currentRepair(f, "off").Revision, 200)
	serviceReport(f, "stopped", "stopped")
	runConcurrentSecurityCycles(t, f)
	currentRepair(f, "blocked")
	return f
}

func TestRecoveryAlertPostgres(t *testing.T) {
	f := blockedAlert(t)
	ctx := t.Context()
	rev := currentRepair(f, "blocked").Revision
	claim := func(want int) string {
		t.Helper()
		id, n, err := NewAgentPlane(f.db, nil).ClaimRecoveryAlert(ctx)
		if err != nil || n != want || (id == "") != (want == 0) {
			t.Fatalf("want %d blocked nodes, got %d: %v", want, n, err)
		}
		return id
	}
	age := func(interval string) {
		f.exec("UPDATE system_settings SET updated_at=now()-interval '" + interval + "' WHERE key='" + repairAlertKey + "'")
	}
	// Competing replicas and restarts share one reservation.
	batches := make(chan string, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			id, n, err := NewAgentPlane(f.db, nil).ClaimRecoveryAlert(ctx)
			if err != nil || n > 1 {
				t.Errorf("claim %d: %v", n, err)
				return
			}
			if id != "" {
				batches <- id
			}
		})
	}
	wg.Wait()
	if len(batches) != 1 {
		t.Fatalf("%d reserved batches", len(batches))
	}
	first := <-batches
	age("299 seconds")
	claim(0)
	age("301 seconds")
	second := claim(1)
	if first == second || f.agents.ConfirmRecoveryAlert(ctx, first) == nil {
		t.Fatal("late receipt accepted")
	}
	// The next incident can occur while Telegram is answering.
	f.exec(`INSERT INTO agents(id,node_id,auth_token_hash,status,enrolled_at)
 SELECT 'b','other','hash-other','online',enrolled_at FROM agents WHERE id='a';
 INSERT INTO system_settings(key,value_json)
 SELECT 'security.recover.v1.other',value_json||'{"agent":"b","project":"q","revision":"other-1","service":"crowdsec"}'::jsonb
 FROM system_settings WHERE key='security.recover.v1.n'`)
	if err := f.agents.ConfirmRecoveryAlert(ctx, second); err != nil {
		t.Fatal(err)
	}
	age("899 seconds")
	claim(0)
	age("901 seconds")
	third := claim(1)
	if err := f.agents.ConfirmRecoveryAlert(ctx, third); err != nil {
		t.Fatal(err)
	}
	age("1 day")
	claim(0)
	if currentRepair(f, "blocked").Revision != rev {
		t.Fatal("alert changed the owner's grant")
	}
	repairAPI(f, "", rev, 200)
	currentRepair(f, "off")
	claim(0)
	f.check("SELECT count(*)=0 FROM agent_tasks WHERE kind='security.recover'")
}

func TestRecoveryAlertScopePostgres(t *testing.T) {
	for label, change := range map[string]string{
		"agentless":         "UPDATE nodes SET management_mode='agentless' WHERE id='n'",
		"different project": "UPDATE nodes SET project_id='q' WHERE id='n'",
		"bot":               "UPDATE nodes SET node_type='bot_runner' WHERE id='n'",
		"new registration":  "UPDATE agents SET enrolled_at=now() WHERE id='a'",
		"revoked":           "DELETE FROM system_settings WHERE key='security.recover.v1.n'",
	} {
		t.Run(label, func(t *testing.T) {
			f := blockedAlert(t)
			f.exec(change)
			id, n, err := f.agents.ClaimRecoveryAlert(t.Context())
			if err != nil || id != "" || n != 0 {
				t.Fatalf("stale claim %d: %v", n, err)
			}
		})
	}
}

// Run a real sampling cycle and the production Bot API client. All network
// requests terminate at this in-memory transport, including malformed replies.
func TestRecoveryAlertDeliveryPostgres(t *testing.T) {
	f := blockedAlert(t)
	f.db.SetMaxOpenConns(1)
	f.exec("UPDATE nodes SET name='private.example' WHERE id='n'")
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	dir := t.TempDir()
	for i, reply := range []string{`{"ok":true}`, `{"ok":true,"result":{"message_id":12,"chat":{"id":-111}}}`} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		seen := 0
		http.DefaultTransport = checkTransport(func(req *http.Request) (*http.Response, error) {
			seen++
			msg := req.FormValue("text")
			if req.URL.Host != "api.telegram.org" || req.URL.Path != "/bot123:fixture/sendMessage" || req.FormValue("chat_id") != "-111" ||
				!strings.Contains(msg, "Новых случаев — 1") || strings.Contains(msg, "private") || strings.Contains(msg, "192.") || strings.Contains(msg, "fixture") {
				t.Fatal("wrong recovery alert")
			}
			if err := f.db.PingContext(ctx); err != nil {
				t.Fatal("transaction held while sending", err)
			}
			w := httptest.NewRecorder()
			w.WriteString(reply)
			cancel()
			return w.Result(), nil
		})
		center := paneltraffic.OpenCenter(paneltraffic.New(), dir, "123:fixture", "-111")
		center.Recovery = f.agents
		center.Run(ctx)
		cancel()
		if seen != 1 || center.Overview(1).Notification != []string{"failed", "sent"}[i] {
			t.Fatalf("attempt %d, sends=%d", i, seen)
		}
		if _, count, err := f.agents.ClaimRecoveryAlert(t.Context()); err != nil || count != 0 {
			t.Fatal("unexpected repeat", err)
		}
		f.exec("UPDATE system_settings SET updated_at=now()-interval '16 minutes' WHERE key='" + repairAlertKey + "'")
	}
	if _, count, err := f.agents.ClaimRecoveryAlert(t.Context()); err != nil || count != 0 {
		t.Fatal("delivered alert repeated", err)
	}
}

// Hold the row until a delayed receipt and a new claim are both waiting.
// The second transaction must observe the receipt committed ahead of it.
func TestRecoveryAlertLateReceiptPostgres(t *testing.T) {
	f := blockedAlert(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	first, n, err := f.agents.ClaimRecoveryAlert(ctx)
	if err != nil || n != 1 {
		t.Fatal(first, n, err)
	}
	f.exec("UPDATE system_settings SET updated_at=now()-interval '301 seconds' WHERE key='" + repairAlertKey + "'")
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT FROM system_settings WHERE key=$1 FOR UPDATE", repairAlertKey); err != nil {
		t.Fatal(err)
	}
	wait := func(prefix string) {
		t.Helper()
		for {
			var waiting bool
			err := f.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE $1)", prefix).Scan(&waiting)
			if err != nil {
				t.Fatal(prefix, err)
			}
			if waiting {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	ack := make(chan error, 1)
	go func() { ack <- f.agents.ConfirmRecoveryAlert(ctx, first) }()
	wait("UPDATE system_settings%")
	claim := make(chan int, 1)
	go func() {
		_, n, err := f.agents.ClaimRecoveryAlert(ctx)
		if err != nil {
			t.Error(err)
		}
		claim <- n
	}()
	wait("WITH previous AS%")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-ack; err != nil {
		t.Fatal(err)
	}
	if n := <-claim; n != 0 {
		t.Fatalf("claimed sent batch again: pending=%d", n)
	}
}
