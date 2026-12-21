package nativeengine

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2/internal/franchise"
)

func TestOrderIndexesPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	exec(`CREATE TABLE franchise_store_sessions (expires timestamptz NOT NULL);
	CREATE TABLE franchise_gifts (expires timestamptz NOT NULL);
	CREATE TABLE franchise_orders (
		id text PRIMARY KEY, service text, chat bigint, created_at timestamptz, status text, retry timestamptz, delivered timestamptz
	)`)
	s := franchise.Service{DB: db}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	writer, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err := writer.ExecContext(ctx, "INSERT INTO franchise_orders(id) VALUES ('before')"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.EnsureOrderIndexes(ctx) }()
	// Observe the first build waiting for the old writer. A second writer
	// must still be able to commit before the first transaction finishes.
	for {
		var building bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM pg_locks
			WHERE relation='franchise_orders'::regclass AND mode='ShareUpdateExclusiveLock' AND granted)`).Scan(&building)
		if err != nil {
			t.Fatal(err)
		}
		if building {
			break
		}
		select {
		case err := <-done:
			t.Fatal("index build ended before writer", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	short, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	if _, err := db.ExecContext(short, "INSERT INTO franchise_orders(id) VALUES ('during')"); err != nil {
		t.Fatal("index build blocked checkout", err)
	}
	if err := writer.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureOrderIndexes(ctx); err != nil {
		t.Fatal("repeat build", err)
	}
	// A conflicting relation must survive and cannot count as a valid index.
	exec("DROP INDEX franchise_open_orders; CREATE TABLE franchise_open_orders (id int)")
	if err := s.EnsureOrderIndexes(ctx); err == nil || !strings.Contains(err.Error(), "franchise_open_orders") {
		t.Fatal("did not detect conflicting object", err)
	}
	exec("INSERT INTO franchise_open_orders VALUES(1)")
}
