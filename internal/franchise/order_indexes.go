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
	indexes := []struct{ name, keys string }{
		{"franchise_delivered_orders", "(service,id) WHERE delivered IS NOT NULL AND status IN ('delivered','refunded','refund_check')"},
		{"franchise_order_history", "(service,chat,(status IN ('creating','review','invoiced','paid','verify')) DESC,created_at DESC,id)"},
		{"franchise_open_orders", "(service,chat) WHERE status IN ('creating','review','invoiced','paid','verify')"},
		{"franchise_reconcile_due", "(retry) WHERE status IN ('invoiced','closed')"},
	}
	var problems []error
	for _, index := range indexes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// All identifiers and expressions are constants. Never drop an
		// existing object, even if a previous build was interrupted.
		_, err := s.DB.ExecContext(ctx, "CREATE INDEX CONCURRENTLY IF NOT EXISTS "+index.name+" ON franchise_orders "+index.keys)
		if err == nil {
			var ready bool
			err = s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM pg_index
				WHERE indexrelid=to_regclass($1) AND indrelid='franchise_orders'::regclass
				AND indisvalid AND indisready)`, index.name).Scan(&ready)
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
