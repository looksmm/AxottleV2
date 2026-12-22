// Package subpool stores operator-selected SUB assignments separately from
// the controller inventory and franchise publication leases.
package subpool

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const Prefix = "delivery.domain.v1."

type Entry struct {
	Project    string    `json:"project"`
	Connection string    `json:"connection"`
	Domain     string    `json:"domain"`
	Node       string    `json:"node"`
	IP         string    `json:"ip"`
	TXT        string    `json:"txt"`
	VerifiedAt time.Time `json:"verified_at"`
	CheckedAt  time.Time `json:"checked_at"`
	Initial    bool      `json:"initial,omitempty"`
	HTTPS      bool      `json:"https"`
}

func Key(host string) string { return Prefix + host }
func (e Entry) Ready() bool {
	age := time.Since(e.VerifiedAt)
	return e.TXT != "" && age >= 0 && age < 15*time.Minute
}

type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func Read(ctx context.Context, q reader, host string, lock bool) (Entry, error) {
	key := Key(host)
	if lock {
		// Lock missing entries as well, so creation and first use cannot race.
		var held bool
		if err := q.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))", key).Scan(&held); err != nil || !held {
			return Entry{}, errors.New("повторите операцию с доменом")
		}
	}
	var b []byte
	err := q.QueryRowContext(ctx, "SELECT value_json FROM system_settings WHERE key=$1", key).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, nil
	}
	if err != nil {
		return Entry{}, err
	}
	return decode(key, b)
}

func decode(key string, b []byte) (Entry, error) {
	var e Entry
	if json.Unmarshal(b, &e) != nil || e.Domain == "" || Key(e.Domain) != key || e.Project == "" || e.Connection == "" || e.TXT == "" || e.Node == "" || e.IP == "" {
		return Entry{}, errors.New("не удалось прочитать назначение домена")
	}
	return e, nil
}

type batchReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// ReadMany resolves only the requested hosts. As with Read, callers must
// match the project and connection before using an assignment.
func ReadMany(ctx context.Context, q batchReader, hosts []string) (map[string]Entry, error) {
	if len(hosts) == 0 {
		return nil, nil
	}
	keys := make([]string, len(hosts))
	for i, host := range hosts {
		keys[i] = Key(host)
	}
	raw, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, `SELECT key,value_json FROM system_settings
 WHERE key IN (SELECT jsonb_array_elements_text($1::jsonb))`, raw)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := make(map[string]Entry)
	for rows.Next() {
		var key string
		var value []byte
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		entry, err := decode(key, value)
		if err != nil {
			return nil, err
		}
		entries[entry.Domain] = entry
	}
	return entries, rows.Err()
}
