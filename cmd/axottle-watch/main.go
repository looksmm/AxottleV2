package main

import (
	"context"
	"database/sql"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/looksmm/AxottleV2/internal/telegram"
	"github.com/looksmm/AxottleV2/internal/watchdog"
)

func credential(name string) string {
	dir := os.Getenv("CREDENTIALS_DIRECTORY")
	b, err := os.ReadFile(filepath.Join(dir, name))
	if dir == "" || err != nil || len(b) == 0 {
		if name != "database-url" {
			return ""
		}
		log.Fatalf("missing credential %s", name)
	}
	return strings.TrimSpace(string(b))
}

func main() {
	dry := flag.Bool("dry-run", false, "inspect once without writing or sending")
	once := flag.Bool("once", false, "run one cycle")
	announce := flag.Bool("announce", false, "send a one-time startup report")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	db, err := sql.Open("pgx", credential("database-url"))
	if err != nil {
		log.Fatal("invalid database configuration")
	}
	defer db.Close()
	db.SetMaxOpenConns(2)
	dir := os.Getenv("STATE_DIRECTORY")
	if dir == "" {
		log.Fatal("STATE_DIRECTORY is required")
	}
	monitor := watchdog.Monitor{DB: db, StateFile: filepath.Join(dir, "state.json"), Announce: *announce}
	if !*dry {
		if _, err := os.Stat(filepath.Join(os.Getenv("CREDENTIALS_DIRECTORY"), "telegram-key")); !os.IsNotExist(err) {
			monitor.Managed = true
			monitor.Key = telegram.Key()
		} else {
			monitor.Token = credential("bot-token")
			monitor.Chat = credential("chat-id")
		}
		f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil || syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			log.Fatal("cannot lock watchdog state")
		}
		defer f.Close()
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	previous := ""
	for {
		summary, err := monitor.Tick(ctx, *dry)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Print(err)
			if *once || *dry {
				os.Exit(1)
			}
		} else if summary.String() != previous || summary.Enqueued > 0 {
			log.Printf("%s · поставлено проверок %d", summary.String(), summary.Enqueued)
			previous = summary.String()
		}
		if *once || *dry {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
