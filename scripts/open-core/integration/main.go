// Command integration creates its own databases on a disposable PostgreSQL
// cluster. It never uses the application's connection string.
package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2-engine/runtime/coredata"
)

func main() {
	hourly := flag.Bool("hourly", false, "run only the one-hour Linux workload")
	profile := flag.Bool("memory-profile", false, "replay 12000 rounds with buffer counters on a disposable PostgreSQL 16+ cluster")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Getenv("AXOTTLE_TEST_CLUSTER_URL"), *hourly, *profile); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, dsn string, hourly, profile bool) (result error) {
	if hourly && profile {
		return errors.New("choose only one load mode")
	}
	base, err := url.Parse(dsn)
	if err != nil || (base.Scheme != "postgres" && base.Scheme != "postgresql") ||
		base.Query().Has("dbname") || base.Query().Has("database") || base.Query().Has("service") {
		return errors.New("set AXOTTLE_TEST_CLUSTER_URL to a disposable PostgreSQL URL with CREATEDB")
	}
	if hourly && runtime.GOOS != "linux" {
		return errors.New("hourly mode requires Linux")
	}
	if (hourly || profile) && (base.Hostname() != "localhost" ||
		!filepath.IsAbs(base.Query().Get("host")) || strings.Contains(base.Query().Get("host"), ",") ||
		len(base.Query()["host"]) != 1) {
		return errors.New("load modes require a dedicated local PostgreSQL socket")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		return err
	}
	defer admin.Close()
	var created []string
	defer func() {
		for i := len(created) - 1; i >= 0; i-- {
			cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, err := admin.ExecContext(cleanup, "DROP DATABASE "+created[i])
			cancel()
			result = errors.Join(result, err)
		}
	}()
	newDB := func(prefix string) (string, error) {
		var id [8]byte
		_, _ = rand.Read(id[:])
		name := fmt.Sprintf("%s%x", prefix, id)
		if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name+" TEMPLATE template0"); err != nil {
			return "", err
		}
		created = append(created, name)
		target := *base
		target.Path, target.RawPath = "/"+name, ""
		db, err := sql.Open("pgx", target.String())
		if err != nil {
			return "", err
		}
		defer db.Close()
		var actual string
		if err := db.QueryRowContext(ctx, "SELECT current_database()").Scan(&actual); err != nil {
			return "", err
		}
		if actual != name {
			return "", errors.New("refusing to test outside the newly created database")
		}
		return target.String(), nil
	}
	engine, err := newDB("axottle_engine_")
	if err != nil {
		return err
	}
	migrate := func(target string) error {
		db, err := sql.Open("pgx", target)
		if err != nil {
			return err
		}
		if err := coredata.MigrateNative(ctx, db); err != nil {
			db.Close()
			return err
		}
		return db.Close()
	}
	if err := migrate(engine); err != nil {
		return err
	}
	if hourly || profile {
		test, timeout, enable := "TestHourlyCoreLoadPostgres", "75m", "AXOTTLE_TEST_HOURLY=1"
		if profile {
			// Install only in the newly created database. Never change server
			// settings or extensions of the database supplied by the caller.
			db, err := sql.Open("pgx", engine)
			if err != nil {
				return err
			}
			_, err = db.ExecContext(ctx, "CREATE EXTENSION pg_buffercache WITH SCHEMA public")
			db.Close()
			if err != nil {
				return err
			}
			test, timeout, enable = "TestCoreMemoryProfilePostgres", "18m", "AXOTTLE_TEST_MEMORY_PROFILE=1"
		}
		cmd := exec.CommandContext(ctx, "go", "test", "-mod=readonly", "-count=1", "-v",
			"-timeout="+timeout, "-run=^"+test+"$", "./internal/nativeengine")
		cmd.Env = append(os.Environ(), "AXOTTLE_TEST_CLUSTER_URL=", "TEST_ENGINE_DATABASE_URL="+engine, enable)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		return cmd.Run()
	}
	empty, err := newDB("axottle_test_")
	if err != nil {
		return err
	}
	restore, err := newDB("axottle_source_")
	if err != nil {
		return err
	}
	// Watch owns a fixed schema. Keep its fixtures out of other tests that
	// exercise the native engine without Watch installed.
	watch, err := newDB("axottle_watch_test_")
	if err != nil {
		return err
	}
	if err := migrate(watch); err != nil {
		return err
	}
	// Watch and the API exercise different versions of the optional views.
	// Their tests run concurrently and must never share the same schema.
	notifications, err := newDB("axottle_watch_test_")
	if err != nil {
		return err
	}
	if err := migrate(notifications); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "go", "test", "-mod=readonly", "-count=1", "-timeout=5m",
		"./...", "github.com/looksmm/AxottleV2-engine/...")
	cmd.Env = append(os.Environ(),
		"AXOTTLE_TEST_CLUSTER_URL=", "TEST_WATCH_FIXTURE_URL="+watch,
		"TEST_NOTIFICATION_WATCH_URL="+notifications,
		"TEST_DATABASE_URL="+empty, "TEST_SCHEDULE_DATABASE_URL="+empty,
		"POINTJSON_TEST_DSN="+empty, "TEST_ENGINE_DATABASE_URL="+engine, "TEST_FRANCHISE_DATABASE_URL="+engine,
		"APPLY_RECEIPT_TEST_DSN="+empty, "TEST_RESTORE_DATABASE_URL="+restore)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}
