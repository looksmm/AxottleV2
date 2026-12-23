package franchise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
)

var errInvoiceGone = errors.New("Касса не вернула счёт.")

func (o owner) canCancel(clientRequest string) bool {
	if !o.Guest {
		return o.Session != ""
	}
	return o.ownerPayment || (len(o.Request) == 32 && idRE.MatchString(o.Request) && clientRequest == o.digestOf(o.Request))
}

// The token identifies one invoice, it does not confer cancellation rights.
// Queue under the same service lock as checkout. Only the leased billing
// worker may speak to the provider and decide what happened to the money.
func (s Service) requestCancellation(ctx context.Context, o owner, ref string) (any, error) {
	if len(ref) != 64 || !idRE.MatchString(ref) {
		return nil, ErrAccess
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer tx.Rollback()
	if !lockOwner(ctx, tx, o) {
		return nil, ErrAccess
	}
	var id, digest string
	e = tx.QueryRowContext(ctx, `SELECT id,coalesce(client_request,'') FROM franchise_orders
 WHERE service=$1 AND chat=$2 AND status='invoiced' AND paid IS NULL AND delivered IS NULL
 AND currency='RUB' AND charge IS NULL AND external_id IS NOT NULL AND invoice_url IS NOT NULL
 AND (expires_at IS NULL OR expires_at>now())
 AND encode(sha256(convert_to('cancel/'||id,'UTF8')),'hex')=$3 FOR UPDATE`, o.Service, o.Chat, ref).Scan(&id, &digest)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, ErrConflict
	}
	if e != nil {
		return nil, ErrUnavailable
	}
	if !o.canCancel(digest) {
		return nil, ErrAccess
	}
	_, e = tx.ExecContext(ctx, `UPDATE franchise_orders SET cancel_requested=true,retry=greatest(now(),poll_until) WHERE id=$1`, id)
	if e != nil || tx.Commit() != nil {
		return nil, ErrUnavailable
	}
	select {
	case s.Billing <- struct{}{}:
	default:
	}
	return obj{}, nil
}

// Only invoked after verifying the unpaid bill against the stored order.
// Never issue a refund or retry an uncertain POST.
func (m merchant) cancelPending(ctx context.Context, b bill) (string, error) {
	var acknowledged bool
	switch m.provider {
	case "cryptobot":
		id, e := strconv.ParseInt(b.External, 10, 64)
		if e != nil || id < 1 {
			return "", errProvider
		}
		var v struct{ OK, Result bool }
		acknowledged = m.request(ctx, "deleteInvoice", obj{"invoice_id": id}, &v) == nil && v.OK && v.Result
	case "cardlink":
		// Deactivation is best effort for one-time links. The toggle response
		// can omit success and is never sufficient to confirm a payment.
		var v struct {
			cardlinkActivity
			ID      string
			Success json.RawMessage
		}
		acknowledged = m.request(ctx, "bill/toggle_activity", url.Values{"id": {b.External}, "active": {"0"}}, &v) == nil &&
			v.ID == b.External && v.inactive() && (len(v.Success) == 0 || truth(v.Success))
	case "rollypay":
		// The one-time payments API has no merchant-side stop method.
		return "closed", nil
	default:
		return "", errProvider
	}
	// A rejection can mean that the customer paid just before our request.
	next, e := m.check(ctx, b)
	if e != nil {
		if acknowledged && m.provider == "cryptobot" && errors.Is(e, errInvoiceGone) {
			return "cancelled", nil
		}
		if acknowledged && m.provider == "cardlink" {
			// Don't put a disabled link back on screen. Poll it as closed.
			return "closed", nil
		}
		return "", e
	}
	switch next {
	case "paid", "failed", "closed":
		return next, nil
	case "pending", "processing":
		if m.provider == "cardlink" {
			// The link may still work. Keep reconciling late payments.
			return "closed", nil
		}
	}
	return "", errProvider
}
