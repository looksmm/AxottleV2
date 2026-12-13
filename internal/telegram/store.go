package telegram

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// A separate systemd credential allows Watch to read only its own connection.
// Never give the worker the panel master key or access to the secrets table.
func Key() []byte {
	dir := os.Getenv("CREDENTIALS_DIRECTORY")
	if dir == "" {
		return nil
	}
	b, e := os.ReadFile(filepath.Join(dir, "telegram-key"))
	if e != nil || len(b) != 32 {
		return nil
	}
	return b
}

type Config struct {
	Token      string
	Username   string
	Recipients []Recipient
	Health     bool
	Verified   time.Time
}
type Connection struct {
	Config
	Revision string
}
type Reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

var ErrCredential = errors.New("telegram credential unavailable")

func aead(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, ErrCredential
	}
	c, e := aes.NewCipher(key)
	if e != nil {
		return nil, ErrCredential
	}
	return cipher.NewGCMWithRandomNonce(c)
}
func Load(ctx context.Context, db Reader, key []byte) (Connection, error) {
	var c Connection
	var payload []byte
	err := db.QueryRowContext(ctx, "SELECT revision,payload FROM axottle_watch.telegram WHERE singleton").Scan(&c.Revision, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return Connection{Revision: "initial", Config: Config{Health: true, Recipients: []Recipient{}}}, nil
	}
	if err != nil {
		return c, err
	}
	g, e := aead(key)
	if e != nil {
		return Connection{}, e
	}
	raw, e := g.Open(nil, nil, payload, []byte("axottle.telegram/"+c.Revision))
	if e != nil || json.Unmarshal(raw, &c.Config) != nil || !ValidRecipients(c.Recipients) {
		return Connection{}, ErrCredential
	}
	return c, nil
}

const Lock = 781624589738

func Save(ctx context.Context, tx *sql.Tx, key []byte, config Config) error {
	if !ValidRecipients(config.Recipients) || config.Token != "" && (!token.MatchString(config.Token) || !username.MatchString(config.Username)) {
		return ErrCredential
	}
	g, e := aead(key)
	if e != nil {
		return e
	}
	raw, e := json.Marshal(config)
	if e != nil {
		return e
	}
	rev := rand.Text()
	encrypted := g.Seal(nil, nil, raw, []byte("axottle.telegram/"+rev))
	_, e = tx.ExecContext(ctx, `INSERT INTO axottle_watch.telegram(revision,payload) VALUES ($1,$2)
 ON CONFLICT(singleton) DO UPDATE SET revision=excluded.revision,payload=excluded.payload,updated_at=clock_timestamp()`, rev, encrypted)
	return e
}
func Attempt(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, rev string, index int, test bool, err error) error {
	status := "ok"
	if err != nil {
		status = "unavailable"
		var code Failure
		if errors.As(err, &code) {
			status = string(code)
		}
	}
	query := "INSERT INTO axottle_watch.telegram_attempts(revision,recipient,result) VALUES($1,$2,$3)"
	if test {
		query = "INSERT INTO axottle_watch.telegram_attempts(revision,recipient,result,test) VALUES($1,$2,$3,true)"
	}
	_, e := db.ExecContext(ctx, query, rev, index+1, status)
	return e
}
