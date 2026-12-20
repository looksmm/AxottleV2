package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/looksmm/AxottleV2/internal/telegram"
)

// One-time import of the two legacy Watch credentials. Refuse to overwrite
// even a deliberately disconnected bot. Never send a message during import.
func importTelegram(parent context.Context) error {
	dir := os.Getenv("CREDENTIALS_DIRECTORY")
	key := telegram.Key()
	dsn := os.Getenv("AXOTTLE_DB_URL")
	if dsn == "" || len(key) != 32 {
		return errors.New("missing database or Telegram key")
	}
	token, e := os.ReadFile(filepath.Join(dir, "bot-token"))
	if e != nil {
		return errors.New("missing bot token")
	}
	chat, e := os.ReadFile(filepath.Join(dir, "chat-id"))
	if e != nil {
		return errors.New("missing chat id")
	}
	c := telegram.Config{Token: strings.TrimSpace(string(token)), Recipients: []telegram.Recipient{{Chat: strings.TrimSpace(string(chat))}}, Health: true}
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	if endpoint := os.Getenv("AXOTTLE_LOCAL_DB_ENDPOINT"); endpoint != "" {
		dsn, e = localDatabaseURL(dsn, endpoint)
		if e != nil {
			return errors.New("invalid database endpoint")
		}
	}
	db, e := sql.Open("pgx", dsn)
	if e != nil {
		return errors.New("invalid database configuration")
	}
	defer db.Close()
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return errors.New("database unavailable")
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", telegram.Lock); e != nil {
		return errors.New("lock unavailable")
	}
	old, e := telegram.Load(ctx, tx, key)
	if e != nil || old.Revision != "initial" {
		return errors.New("Telegram storage unavailable or already initialized")
	}
	c.Username, e = telegram.Verify(ctx, c.Token, c.Recipients)
	if e != nil {
		return e
	}
	c.Verified = time.Now().UTC()
	if telegram.Save(ctx, tx, key, c) != nil {
		return errors.New("cannot store bot")
	}
	check, e := telegram.Load(ctx, tx, key)
	if e != nil || check.Token != c.Token || len(check.Recipients) != 1 || check.Recipients[0] != c.Recipients[0] {
		return errors.New("Telegram readback failed")
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO audit_log(actor_type,actor_id,action,resource_type,resource_id,resource_name,summary,status,metadata_json)
 VALUES('system','axottle-core','notifications.telegram.import','settings','telegram','Telegram','Перенесено подключение Watch','ok','{}')`)
	if e != nil || tx.Commit() != nil {
		return errors.New("cannot commit Telegram import")
	}
	return nil
}
