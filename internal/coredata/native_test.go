package coredata

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func nativeFixture(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	url := os.Getenv("TEST_ENGINE_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	admin := stdlib.OpenDB(*cfg)
	ns := fmt.Sprintf("native_%d", time.Now().UnixNano())
	if _, err = admin.Exec("CREATE SCHEMA " + ns); err != nil {
		t.Fatal(err)
	}
	cfg.RuntimeParams["search_path"] = ns
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { db.Close(); admin.Exec("DROP SCHEMA " + ns + " CASCADE"); admin.Close() })
	return db, t.Context()
}
func TestNativeWorkspace(t *testing.T) {
	db, ctx := nativeFixture(t)
	for i := 0; i < 2; i++ {
		if err := MigrateNative(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	var ok bool
	if err := db.QueryRow(`SELECT count(*)=7 AND (SELECT count(*)=4 FROM decoy_site_templates WHERE slug IN ('huelab','inkdown','textbench','jsonsmith') AND status='available') AND to_regclass('flow_blocks') IS NOT NULL AND to_regclass('agent_tasks') IS NOT NULL AND to_regclass('proxy_park_items') IS NOT NULL AND to_regclass('schema_migrations') IS NULL AND to_regclass('support_tickets') IS NULL FROM core_schema_migrations`).Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
	if _, err := db.Exec(`INSERT INTO projects(id,name) VALUES ('a','A'),('b','B');
 INSERT INTO nodes(id,project_id,name,ip) VALUES ('n','a','node','192.0.2.1'); INSERT INTO connection_bundles(id,project_id,name) VALUES('flow','b','B')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE nodes SET project_id='b' WHERE id='n'`); err == nil {
		t.Fatal("cross-project reassignment")
	}
	if _, err := db.Exec(`INSERT INTO node_groups(id, project_id, name) VALUES
		('pa', 'a', 'Transit'), ('pb', 'b', 'Transit'), ('old', NULL, 'Transit')`); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []any{"a", nil} {
		_, err := db.Exec(`INSERT INTO node_groups(id, project_id, name) VALUES ('duplicate', $1, 'Transit')`, owner)
		if err == nil {
			t.Fatalf("duplicate pool accepted for owner %v", owner)
		}
	}
}
func TestNativeNoPartialAdoption(t *testing.T) {
	db, ctx := nativeFixture(t)
	if _, err := db.Exec(`CREATE TABLE nodes (old_data text); INSERT INTO nodes VALUES('preserve')`); err != nil {
		t.Fatal(err)
	}
	if MigrateNative(ctx, db) == nil {
		t.Fatal("accepted conflicting database")
	}
	var ok bool
	if err := db.QueryRow(`SELECT to_regclass('flow_blocks') IS NULL AND to_regclass('admins') IS NULL AND old_data='preserve' FROM nodes`).Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
}

func TestTaskLookupUpgrade(t *testing.T) {
	db, ctx := nativeFixture(t)
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var recorded bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT FROM core_schema_migrations WHERE version='007_task_lookup')`).Scan(&recorded); err != nil || recorded {
		t.Fatal("recorded before task table exists", err)
	}
	// A restored database can already have an index built concurrently.
	if _, err := db.Exec(`CREATE TABLE agent_tasks(node_id text, kind text, created_at timestamptz, status text);
		CREATE INDEX idx_agent_tasks_node_kind_recent ON agent_tasks(node_id, kind, created_at DESC);
		INSERT INTO agent_tasks VALUES ('n','listener.inspect',now(),'pending'),('n','listener.inspect',now(),'succeeded')`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	var ok bool
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM agent_tasks)=2 AND
		EXISTS(SELECT FROM core_schema_migrations WHERE version='007_task_lookup') AND
		(SELECT count(*) FROM pg_index WHERE indrelid='agent_tasks'::regclass AND indisvalid AND indisready)=2 AND
		(SELECT indpred IS NOT NULL FROM pg_index WHERE indexrelid='idx_agent_tasks_active_node_kind'::regclass)`).Scan(&ok); err != nil || !ok {
		t.Fatal("missing indexes or modified history", err)
	}
}
