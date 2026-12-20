// Package coredata owns the database schema required by the standalone core.
package coredata

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"

	"github.com/looksmm/AxottleV2-sdk/tcprelay"
	"github.com/looksmm/AxottleV2/internal/db"
)

//go:embed schema.sql
var schema string

//go:embed security.sql
var securitySchema string

//go:embed native.sql
var nativeSchema string

//go:embed inspector.sql
var inspectorSchema string

//go:embed workspace.sql
var workspaceSchema string

// Migrate installs only common tables. Legacy installations must first finish
// their existing migrations in the matching engine, which preserves all module
// data and performs historical account conversions before this baseline opens.
func Migrate(ctx context.Context, database *sql.DB) error {
	return migrate(ctx, database, false)
}

// MigrateNative initializes the embedded API in a new workspace. The legacy
// migration ledger and the recovery engine are never populated by this path.
func MigrateNative(ctx context.Context, database *sql.DB) error {
	return migrate(ctx, database, true)
}

func migrate(ctx context.Context, database *sql.DB, native bool) error {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := migrateTx(ctx, tx, native); err != nil {
		return err
	}
	return tx.Commit()
}

// MigrateRestoreTx keeps common schema changes and the restore receipt in the
// caller's transaction, so a failed import leaves the clone eligible for retry.
func MigrateRestoreTx(ctx context.Context, tx *sql.Tx) error {
	return migrateTx(ctx, tx, false)
}

func migrateTx(ctx context.Context, tx *sql.Tx, native bool) error {
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1::bigint)`, db.MigrationLockID); err != nil {
		return err
	}
	var legacy bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass('schema_migrations') IS NOT NULL`).Scan(&legacy); err != nil {
		return err
	}
	if legacy {
		var ready bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version='192_remove_commercial_licensing')`).Scan(&ready); err != nil {
			return err
		}
		if !ready {
			return fmt.Errorf("existing Axottle database needs migrations from the matching engine before the core can open it")
		}
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS core_schema_migrations(version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW())`); err != nil {
		return err
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM core_schema_migrations WHERE version='001_common')`).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return fmt.Errorf("install core schema: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO core_schema_migrations(version) VALUES('001_common')`); err != nil {
			return err
		}
	}
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM core_schema_migrations WHERE version='002_security')`).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if _, err := tx.ExecContext(ctx, securitySchema); err != nil {
			return fmt.Errorf("install core security schema: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO core_schema_migrations(version) VALUES('002_security')`); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS core_flow_apply_operations (
		project_id text NOT NULL, flow_id text NOT NULL, plan_id text NOT NULL, revision text NOT NULL,
		draft_id text NOT NULL, source_graph jsonb NOT NULL, status text NOT NULL, version_id text, version_number integer, updated_at timestamptz NOT NULL DEFAULT now(),
		PRIMARY KEY(project_id,flow_id,plan_id)
	); ALTER TABLE core_flow_apply_operations ADD COLUMN IF NOT EXISTS confirmed_profiles jsonb NOT NULL DEFAULT '{}'::jsonb;
	CREATE UNIQUE INDEX IF NOT EXISTS core_flow_apply_pending ON core_flow_apply_operations(project_id,flow_id) WHERE status='reconciliation_required'`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, tcprelay.Schema); err != nil {
		return err
	}
	if native && !legacy {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM core_schema_migrations WHERE version='003_native_workspace')`).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			// Never adopt or overwrite a partial restoration. All native tables,
			// indexes, ownership triggers and the receipt commit together.
			if _, err := tx.ExecContext(ctx, nativeSchema); err != nil {
				return fmt.Errorf("install native workspace: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO core_schema_migrations(version) VALUES('003_native_workspace')`); err != nil {
				return err
			}
		}
	}
	if native {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM core_schema_migrations WHERE version='004_workspace')`).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := tx.ExecContext(ctx, workspaceSchema); err != nil {
				return fmt.Errorf("install workspace tools: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO core_schema_migrations(version) VALUES('004_workspace')`); err != nil {
				return err
			}
		}
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM core_schema_migrations WHERE version='005_project_pool_names')`).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			// Keep unassigned legacy pools unique too. The replacement and
			// migration receipt commit together under the migration lock.
			if _, err := tx.ExecContext(ctx, `
				ALTER TABLE node_groups ADD CONSTRAINT node_groups_project_name_key UNIQUE (project_id, name);
				CREATE UNIQUE INDEX node_groups_unassigned_name_key ON node_groups(name) WHERE project_id IS NULL;
				ALTER TABLE node_groups DROP CONSTRAINT IF EXISTS node_groups_name_key;
				INSERT INTO core_schema_migrations(version) VALUES('005_project_pool_names');
			`); err != nil {
				return fmt.Errorf("scope pool names to projects: %w", err)
			}
		}
		// Do not change administrator choices or the IDs of imported templates.
		if _, err := tx.ExecContext(ctx, `
 WITH applied AS (
 INSERT INTO core_schema_migrations(version) VALUES('006_bundled_sites') ON CONFLICT DO NOTHING RETURNING version
 )
 INSERT INTO decoy_site_templates(id,slug,name)
 SELECT 'builtin_'||s.slug,s.slug,s.name FROM applied CROSS JOIN
 (VALUES ('huelab','HueLab'),('inkdown','Inkdown'),('jsonsmith','JSONsmith'),('textbench','TextBench')) AS s(slug,name)
 WHERE NOT EXISTS (SELECT 1 FROM decoy_site_templates t WHERE lower(t.slug)=s.slug)
 ON CONFLICT DO NOTHING`); err != nil {
			return fmt.Errorf("install bundled site catalog: %w", err)
		}
		if _, err := tx.ExecContext(ctx, inspectorSchema); err != nil {
			return fmt.Errorf("install account schedule: %w", err)
		}
	}
	// Both restored and native workspaces have task history. A Core-only
	// bootstrap may run before that table exists. Leave it eligible for a
	// later migration, including when a workspace is restored in place.
	var pending bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass('agent_tasks') IS NOT NULL AND
		NOT EXISTS (SELECT FROM core_schema_migrations WHERE version='007_task_lookup')`).Scan(&pending); err != nil {
		return err
	}
	if pending {
		// Watch and statuspage fetch the latest task per node and kind.
		// A separate small index also makes empty queue checks inexpensive.
		if _, err := tx.ExecContext(ctx, `
			CREATE INDEX IF NOT EXISTS idx_agent_tasks_node_kind_recent ON agent_tasks (node_id, kind, created_at DESC);
			CREATE INDEX IF NOT EXISTS idx_agent_tasks_active_node_kind ON agent_tasks (node_id, kind, created_at DESC)
				WHERE status IN ('pending','leased','running');
			INSERT INTO core_schema_migrations(version) VALUES('007_task_lookup');`); err != nil {
			return fmt.Errorf("install task lookup indexes: %w", err)
		}
	}
	return nil
}
