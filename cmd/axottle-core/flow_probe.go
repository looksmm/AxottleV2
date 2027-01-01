package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
	"github.com/looksmm/AxottleV2/internal/flowprobe"
	"github.com/looksmm/AxottleV2/internal/flowtools"
)

// The timer uses a separate, bounded process. Never bootstrap or migrate the
// application DB from a diagnostic run.
func probeFlows(parent context.Context, args []string) error {
	dry := len(args) == 1 && args[0] == "--dry-run"
	scheduled := len(args) == 1 && args[0] == "--scheduled"
	access := len(args) == 1 && (args[0] == "--check-access" || args[0] == "--sync-access")
	if len(args) != 0 && !dry && !scheduled && !access {
		return errors.New("usage: flow-probe [--dry-run|--scheduled|--check-access|--sync-access]")
	}
	ctx, cancel := context.WithTimeout(parent, 210*time.Second)
	defer cancel()
	dsn, project, binary := os.Getenv("AXOTTLE_DB_URL"), os.Getenv("AXOTTLE_PROBE_PROJECT"), os.Getenv("AXOTTLE_PROBE_XRAY")
	if dsn == "" || project == "" || binary == "" {
		return errors.New("missing probe database, project or Xray path")
	}
	if endpoint := os.Getenv("AXOTTLE_LOCAL_DB_ENDPOINT"); endpoint != "" {
		var err error
		if dsn, err = localDatabaseURL(dsn, endpoint); err != nil {
			return errors.New("invalid database endpoint")
		}
	}
	key, err := installationKey(standaloneDataDir(), os.Getenv("AXOTTLE_SECRET_KEY"))
	if err != nil {
		return errors.New("cannot read installation key")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return errors.New("cannot open probe database")
	}
	defer db.Close()
	db.SetMaxOpenConns(3)
	var legacy []string
	if os.Getenv("AXOTTLE_ALLOW_LEGACY_DEV_KEY") == "1" {
		legacy = []string{legacyDevelopmentKey}
	}
	vault, err := secretstore.New(db, key, legacy...)
	if err != nil {
		return errors.New("cannot open secret store")
	}
	if access {
		return flowprobe.SyncAccess(ctx, db, vault, project, args[0] == "--sync-access", flowtools.GrantPublishedHealth)
	}
	if scheduled {
		return flowprobe.Scheduled(ctx, db, vault, project, binary)
	}
	return flowprobe.Run(ctx, db, vault, project, binary, dry)
}
