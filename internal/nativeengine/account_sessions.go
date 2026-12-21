package nativeengine

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"time"
)

type sessionSummary struct {
	Current bool      `json:"current"`
	Started time.Time `json:"started_at"`
	Expires time.Time `json:"expires_at"`
}

// Include the caller and every live session, even those outside the first page.
// Epoch timestamps keep the revision independent of the database time zone.
const sessionSnapshot = `
 SELECT count(*) AS total, coalesce(bool_or(is_current), false) AS valid,
   encode(sha256(convert_to(jsonb_agg(jsonb_build_array(
     id, is_current, extract(epoch FROM created_at), extract(epoch FROM expires_at)
   ) ORDER BY id)::text, 'UTF8')), 'hex') AS revision
 FROM active`

const activeSessions = `
 SELECT id, token_hash=$2 AS is_current, created_at, expires_at
 FROM sessions WHERE admin_id=$1 AND expires_at>now()`

// Only the authenticated account is a valid target. No session identifiers,
// token hashes or other users' device data are exposed to the client.
func (a *APIPlane) accountSessions(w http.ResponseWriter, r *http.Request, revoke bool) {
	op, ok := a.requireOperator(w, r)
	if !ok {
		return
	}
	raw, _ := extractOperatorToken(r)
	digest := sha256.Sum256([]byte(raw))
	current := hex.EncodeToString(digest[:])
	ctx := r.Context()
	unavailable := func() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "session storage unavailable"})
	}
	if revoke {
		// Older clients did not send a revision. A supplied precondition
		// must never be treated as an unconditional request.
		var expected string
		if values := r.Header.Values("X-Axottle-Session-Revision"); len(values) > 0 {
			if len(values) != 1 || len(values[0]) != sha256.Size*2 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid session revision"})
				return
			}
			expected = values[0]
		}
		// Recheck the caller in the same statement. A concurrent logout or
		// password change must not let an expired session close a new login.
		var valid, unchanged bool
		var count int
		err := a.db.QueryRowContext(ctx, `
 WITH active AS (`+activeSessions+` ORDER BY id FOR UPDATE),
 snapshot AS (`+sessionSnapshot+`),
 checked AS (SELECT valid, ($3='' OR revision IS NOT DISTINCT FROM $3) AS unchanged FROM snapshot),
 closed AS (
   DELETE FROM sessions s USING active a, checked c
   WHERE c.valid AND c.unchanged AND NOT a.is_current AND s.admin_id=$1 AND s.id=a.id
   RETURNING 1
 )
 SELECT valid, unchanged, (SELECT count(*) FROM closed) FROM checked`,
			op.ID, current, expected).Scan(&valid, &unchanged, &count)
		if err != nil {
			unavailable()
			return
		}
		if !valid {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		if !unchanged {
			writeJSON(w, http.StatusConflict, map[string]string{"code": "sessions_changed"})
			return
		}
		if count > 0 {
			a.recordAudit(ctx, op, "auth.sessions.revoked", "admin", op.ID, op.Username, "Завершены другие сеансы аккаунта", true)
		}
		writeJSON(w, http.StatusOK, map[string]int{"revoked": count})
		return
	}
	rows, err := a.db.QueryContext(ctx, `
 WITH active AS (`+activeSessions+`), snapshot AS (`+sessionSnapshot+`)
 SELECT is_current, created_at, expires_at, total, revision FROM active CROSS JOIN snapshot
 ORDER BY is_current DESC, created_at DESC, id LIMIT 20`, op.ID, current)
	if err != nil {
		unavailable()
		return
	}
	defer rows.Close()
	var items []sessionSummary
	var total int
	var revision string
	for rows.Next() {
		var s sessionSummary
		if err := rows.Scan(&s.Current, &s.Started, &s.Expires, &total, &revision); err != nil {
			unavailable()
			return
		}
		items = append(items, s)
	}
	if rows.Err() != nil {
		unavailable()
		return
	}
	if len(items) == 0 || !items[0].Current {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "revision": revision})
}
