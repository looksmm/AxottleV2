package franchise

import (
	"context"
	"errors"
	"fmt"
)

// EnsureOrderIndexes is optional maintenance. A concurrent build can wait
// for long-lived readers, so it must run outside Init's transaction and
// deadline. PostgreSQL serializes concurrent builds on the same table.
func (s Service) EnsureOrderIndexes(ctx context.Context) error {
	indexes := []struct{ name, table, keys string }{
		{"franchise_delivered_orders", "franchise_orders", "(service,id) WHERE delivered IS NOT NULL AND status IN ('delivered','refunded','refund_check')"},
		{"franchise_order_history", "franchise_orders", "(service,chat,(status IN ('creating','review','invoiced','paid','verify')) DESC,created_at DESC,id)"},
		{"franchise_open_orders", "franchise_orders", "(service,chat) WHERE status IN ('creating','review','invoiced','paid','verify')"},
		{"franchise_reconcile_due", "franchise_orders", "(retry) WHERE status IN ('invoiced','closed')"},
		{"franchise_shop_expiry", "franchise_store_sessions", "(expires)"},
		{"franchise_gift_expiry", "franchise_gifts", "(expires)"},
	}
	var problems []error
	for _, index := range indexes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// All identifiers and expressions are constants. Never drop an
		// existing object, even if a previous build was interrupted.
		_, err := s.DB.ExecContext(ctx, "CREATE INDEX CONCURRENTLY IF NOT EXISTS "+index.name+" ON "+index.table+" "+index.keys)
		if err == nil {
			var ready bool
			err = s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM pg_index
				WHERE indexrelid=to_regclass($1) AND indrelid=to_regclass($2)
				AND indisvalid AND indisready)`, index.name, index.table).Scan(&ready)
			if err == nil && !ready {
				err = errors.New("index not ready")
			}
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", index.name, err))
		}
	}
	return errors.Join(problems...)
}
