// The fork's Engine listens only on the private Unix socket supervised by Core.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/looksmm/AxottleV2-engine/bridgecli"
	"github.com/looksmm/AxottleV2-engine/enginebridge"
	"github.com/looksmm/AxottleV2-sdk/version"
	"github.com/looksmm/AxottleV2/internal/coreapi"
	"github.com/looksmm/AxottleV2/internal/coreui"
)

func main() {
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(50)
	}
	if len(os.Args) == 2 && os.Args[1] == "migrate-restored" {
		d, err := sql.Open("pgx", os.Getenv("AXOTTLE_DB_URL"))
		if err != nil {
			log.Fatal(err)
		}
		defer d.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		r, err := coreapi.MigrateRestored(ctx, d, os.Getenv("AXOTTLE_SECRET_KEY"))
		if err != nil {
			log.Fatal(err)
		}
		if err = json.NewEncoder(os.Stdout).Encode(r); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "prepare-bridge-transit" {
		if err := bridgecli.PrepareTransit(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) >= 2 && os.Args[1] == "preview-bridge" {
		if err := bridgecli.Preview(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println(version.Current())
		return
	}
	if len(os.Args) != 2 || os.Args[1] != "serve" {
		log.Fatal("usage: axottle-engine serve | version")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx); err != nil {
		log.Fatal(err)
	}
}

func serve(ctx context.Context) error {
	socket := os.Getenv("AXOTTLE_ENGINE_SOCKET")
	data := os.Getenv("AXOTTLE_DATA_DIR")
	dsn := os.Getenv("AXOTTLE_DB_URL")
	key := os.Getenv("AXOTTLE_SECRET_KEY")
	if !filepath.IsAbs(socket) || !filepath.IsAbs(data) || dsn == "" || len(key) < 32 {
		return errors.New("set an absolute AXOTTLE_DATA_DIR, private AXOTTLE_ENGINE_SOCKET, AXOTTLE_DB_URL and a persistent AXOTTLE_SECRET_KEY of at least 32 characters")
	}
	return enginebridge.Serve(ctx, socket, version.Current(), func(ctx context.Context) (enginebridge.Application, error) {
		return coreapi.Open(ctx, coreapi.Config{
			SourceEngine: true, DatabaseURL: dsn, DataDir: data, SecretKey: key,
			PublicURL: os.Getenv("AXOTTLE_PUBLIC_URL"), UI: coreui.Handler(),
		})
	})
}
