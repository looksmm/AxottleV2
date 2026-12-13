package regionprobe

import (
	"context"
	"crypto/rand"
	"database/sql"
)

// Telegram changes join Core's settings transaction. Keep live leases,
// measurements, billing and targets intact, including retired addresses.
func Notification(ctx context.Context, tx *sql.Tx, project, kind string, lock bool) (Policy, string, error) {
	if lock {
		if _, e := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,137))", project+":"+kind); e != nil {
			return Policy{}, "", e
		}
	}
	p, e := load(ctx, tx, project, kind, lock)
	return p.Policy, p.Revision, e
}
func SetNotification(ctx context.Context, tx *sql.Tx, project, kind string, enabled bool) error {
	p, e := load(ctx, tx, project, kind, true)
	if e != nil || p.Policy.Telegram == enabled {
		return e
	}
	// Do not discard a paid measurement just because its delivery changed.
	if p.Lease != "" && p.LeaseRevision == "" {
		p.LeaseRevision = p.Revision
	}
	p.Policy.Telegram = enabled
	p.Revision = rand.Text()
	return p.save(ctx, tx)
}
