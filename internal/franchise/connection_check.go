package franchise

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
)

// ConnectionCheck intentionally accepts no token, shop, URL or bot destination.
// Only credentials saved for this revision may be sent to a provider.
type ConnectionCheck struct {
	Project, ID, Provider string
	Revision              int64
}

var (
	errNotConfigured  = errors.New("Подключение ещё не настроено.")
	errBotIdentity    = errors.New("Telegram не подтвердил идентификатор сохранённого бота.")
	errBotWebhook     = errors.New("У бота настроен webhook. Опрос сообщений недоступен.")
	errBotUnavailable = errors.New("Не удалось проверить токен и состояние бота в Telegram.")
	errMerchantDenied = errors.New("Касса отказала в доступе к API.")
)

// ConnectionFailure exposes only known diagnostics, never the upstream text.
func ConnectionFailure(err error) string {
	switch err {
	case errNotConfigured:
		return "not_configured"
	case errBotIdentity:
		return "bot_identity"
	case errBotWebhook:
		return "bot_webhook"
	case errBotUnavailable:
		return "bot_unavailable"
	case errMerchantDenied:
		return "merchant_denied"
	case errProvider:
		return "merchant_unavailable"
	}
	return ""
}

type savedConnection struct {
	botID       int64
	shop, token string
}

// Use one snapshot for the revision, account binding and secret. Close it
// before making the network request, including with a one-connection pool.
func (s Service) savedConnection(ctx context.Context, in ConnectionCheck) (savedConnection, error) {
	var saved savedConnection
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return saved, ErrUnavailable
	}
	defer tx.Rollback()
	var revision int64
	var digest string
	err = tx.QueryRowContext(ctx, `SELECT s.revision, coalesce(s.bot_id,0),coalesce(m.shop,''),coalesce(m.token_digest,'')
 FROM franchise_services s LEFT JOIN franchise_merchants m ON m.service=s.id AND m.provider=$3
 WHERE s.project_id=$1 AND s.id=$2 AND s.deletion IS NULL`, in.Project, in.ID, in.Provider).Scan(&revision, &saved.botID, &saved.shop, &digest)
	if err == sql.ErrNoRows {
		return saved, ErrAccess
	}
	if err != nil {
		return saved, ErrUnavailable
	}
	if revision != in.Revision {
		return saved, ErrConflict
	}
	key := merchantKey(in.ID, in.Provider)
	if in.Provider == "telegram" {
		if saved.botID <= 0 {
			return saved, errNotConfigured
		}
		key = botKey(in.ID)
	} else if digest == "" {
		return saved, errNotConfigured
	}
	raw, _, err := s.Vault.WithTx(tx).Get(ctx, key)
	if err != nil {
		return saved, ErrUnavailable
	}
	saved.token = string(raw)
	if in.Provider == "telegram" {
		if !tokenRE.Match(raw) || !strings.HasPrefix(saved.token, strconv.FormatInt(saved.botID, 10)+":") {
			return saved, errBotIdentity
		}
	} else if hash(saved.token) != digest {
		return saved, ErrUnavailable
	}
	return saved, nil
}

// CheckConnection neither starts polling nor creates or updates an invoice.
func (s Service) CheckConnection(ctx context.Context, pid string, in ConnectionCheck) error {
	if s.Vault == nil || s.DB == nil {
		return ErrUnavailable
	}
	if pid == "" || pid != in.Project || in.ID == "" || in.Revision <= 0 || in.Provider != "telegram" && !providerName(in.Provider) {
		return ErrAccess
	}
	saved, err := s.savedConnection(ctx, in)
	if err != nil {
		return err
	}
	probe, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if in.Provider == "telegram" {
		_, err = checkBot(probe, saved.token)
	} else {
		err = (merchant{provider: in.Provider, shop: saved.shop, token: saved.token}).probe(probe)
	}
	// A late failure is just as misleading as a late success after key rotation.
	latest, recheck := s.savedConnection(ctx, in)
	if recheck != nil {
		return recheck
	}
	if latest != saved {
		return ErrConflict
	}
	return err
}
