package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strconv"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
	"github.com/looksmm/AxottleV2-engine/runtime/secretstore"
)

func bindFranchise(parent context.Context, domain, revision string) error {
	ctx, cancel := context.WithTimeout(parent, 35*time.Second)
	defer cancel()
	rev, err := strconv.ParseInt(revision, 10, 64)
	if err != nil || rev <= 0 || domain == "" {
		return errors.New("usage: franchise-bind DOMAIN REVISION")
	}
	dsn := os.Getenv("AXOTTLE_DB_URL")
	if dsn == "" {
		return errors.New("missing database")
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
		return errors.New("cannot open database")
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
	api := nativeengine.NewAPIPlane(db, nil)
	api.Secrets = vault
	return api.BindFranchiseDomain(ctx, domain, rev)
}
