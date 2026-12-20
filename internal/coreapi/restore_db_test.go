package coreapi

import (
	"database/sql"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/looksmm/AxottleV2/internal/coredata"
	"github.com/looksmm/AxottleV2/internal/secretstore"
)

func TestRestoreRollbackAndRetryDB(t *testing.T) {
	dsn := os.Getenv("TEST_RESTORE_DATABASE_URL")
	if dsn == "" {
		t.Skip("run make integration with a disposable PostgreSQL cluster")
	}
	ctx := t.Context()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var name string
	var empty bool
	if err := db.QueryRowContext(ctx, `SELECT current_database(), NOT EXISTS
		(SELECT FROM pg_class WHERE relnamespace='public'::regnamespace)`).Scan(&name, &empty); err != nil ||
		!restoreDB.MatchString(name) || !empty {
		t.Fatalf("restore tests require a new, empty clone: %v", err)
	}
	if err := coredata.MigrateNative(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec := func(statement string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	check := func(query string) {
		t.Helper()
		var ok bool
		if err := db.QueryRowContext(ctx, query).Scan(&ok); err != nil || !ok {
			t.Fatalf("expected true: %s (%v)", query, err)
		}
	}
	// Simulate an earlier schema and a dump containing one broken revision.
	exec(`CREATE TABLE public.fork_restore_identity(database_oid oid PRIMARY KEY, name text NOT NULL, ready boolean NOT NULL DEFAULT false);
		INSERT INTO public.fork_restore_identity(database_oid,name) SELECT oid,datname FROM pg_database WHERE datname=current_database();
		CREATE TABLE schema_migrations(version text PRIMARY KEY);
		INSERT INTO schema_migrations VALUES('192_remove_commercial_licensing');
		DELETE FROM core_schema_migrations WHERE version='007_task_lookup';
		DROP INDEX idx_agent_tasks_node_kind_recent;
		INSERT INTO projects(id,name) VALUES('p','Restore');
		INSERT INTO nodes(id,project_id,name,ip) VALUES('node','p','Node','192.0.2.1');
		INSERT INTO connection_bundles(id,project_id,name) VALUES('f','p','Test');
		INSERT INTO connection_bundle_versions(id,bundle_id,version_number,version_type,graph_snapshot_json)
			VALUES('v1','f',1,'saved','{"blocks":[],"edges":[]}'),('v2','f',2,'saved','{}');
		UPDATE connection_bundles SET active_version_id='v1' WHERE id='f';
		INSERT INTO remnawave_connections(id,name,api_url,api_token_encrypted,project_id)
			VALUES('r','Fake','https://panel.example.test/api','dummy','p')`)
	master := strings.Repeat("x", 40)
	vault, err := secretstore.New(db, master)
	if err != nil {
		t.Fatal(err)
	}
	if err := vault.Put(ctx, "existing", "test", []byte("preserved"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := MigrateRestored(ctx, db, strings.Repeat("y", 40)); err == nil || !strings.Contains(err.Error(), "master key") {
		t.Fatalf("expected rejection of incorrect key: %v", err)
	}
	if _, err := MigrateRestored(ctx, db, master); err == nil || !strings.Contains(err.Error(), "invalid restored graph revision 2") {
		t.Fatalf("expected a failed import: %v", err)
	}
	check(`SELECT NOT ready AND to_regclass('fork_flow_archives') IS NULL
		AND to_regclass('idx_agent_tasks_node_kind_recent') IS NULL
		AND NOT EXISTS(SELECT FROM core_schema_migrations WHERE version='007_task_lookup')
		AND (SELECT count(*) FROM secrets)=1 FROM public.fork_restore_identity`)
	exec(`UPDATE connection_bundle_versions SET graph_snapshot_json='{"blocks":[{"id":"b"}],"edges":[]}' WHERE id='v2'`)
	var wg sync.WaitGroup
	var results [2]RestoreSummary
	var failures [2]error
	for i := range results {
		wg.Go(func() { results[i], failures[i] = MigrateRestored(ctx, db, master) })
	}
	wg.Wait()
	if failures[0] != nil || failures[1] != nil || results[0].AlreadyImported == results[1].AlreadyImported {
		t.Fatalf("concurrent retry: %+v %v", results, failures)
	}
	for _, result := range results {
		if !result.AlreadyImported && result != (RestoreSummary{Flows: 1, Revisions: 2, Nodes: 1, Connections: 1}) {
			t.Fatalf("wrong import totals: %+v", result)
		}
	}
	check(`SELECT ready AND to_regclass('idx_agent_tasks_node_kind_recent') IS NOT NULL
		AND (SELECT revision=2 AND restored_active=1 FROM fork_flow_archives WHERE id='f')
		AND (SELECT count(*) FROM fork_flow_revisions)=2 AND (SELECT count(*) FROM secrets)=4
		FROM public.fork_restore_identity`)
	if data, _, err := vault.Get(ctx, "existing"); err != nil || string(data) != "preserved" {
		t.Fatalf("original secret did not survive restore: %v", err)
	}
}
