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
		// Recheck the caller in the same statement. A concurrent logout or
		// password change must not let an expired session close a new login.
		var valid bool
		var count int
		err := a.db.QueryRowContext(ctx, `
 WITH active AS (SELECT id,token_hash FROM sessions WHERE admin_id=$1 AND expires_at>now() ORDER BY id FOR UPDATE),
 caller AS (SELECT 1 FROM active HAVING bool_or(token_hash=$2)),
 closed AS (DELETE FROM sessions WHERE admin_id=$1 AND token_hash<>$2 AND expires_at>now()
   AND EXISTS(SELECT FROM caller) RETURNING 1)
 SELECT EXISTS(SELECT FROM caller),count(*) FROM closed`, op.ID, current).Scan(&valid, &count)
		if err != nil {
			unavailable()
			return
		}
		if !valid {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		if count > 0 {
			a.recordAudit(ctx, op, "auth.sessions.revoked", "admin", op.ID, op.Username, "Завершены другие сеансы аккаунта", true)
		}
		writeJSON(w, http.StatusOK, map[string]int{"revoked": count})
		return
	}
	rows, err := a.db.QueryContext(ctx, `
 SELECT token_hash=$2,created_at,expires_at,count(*) OVER () FROM sessions
 WHERE admin_id=$1 AND expires_at>now()
 ORDER BY (token_hash=$2) DESC, created_at DESC, id LIMIT 20`, op.ID, current)
	if err != nil {
		unavailable()
		return
	}
	defer rows.Close()
	var items []sessionSummary
	var total int
	for rows.Next() {
		var s sessionSummary
		if err := rows.Scan(&s.Current, &s.Started, &s.Expires, &total); err != nil {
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
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}
