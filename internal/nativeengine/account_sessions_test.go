package nativeengine

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAccountSessionsPostgres(t *testing.T) {
	db, exec := abuseTestDB(t)
	for _, table := range strings.Fields("admins admin_projects admin_totp sessions") {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	digest := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	exec(fmt.Sprintf(`INSERT INTO admins(id,username,permissions) VALUES('u','reader','[]'),('v','owner','["*"]');
 INSERT INTO sessions(id,admin_id,token_hash,expires_at) VALUES
 ('session-private','u','%s',now()+interval '1 hour'),
 ('old','u','%s',now()+interval '1 hour'),('expired','u','%s',now()-interval '1 hour'),
 ('foreign','v','%s',now()+interval '1 hour')`, digest("phone"), digest("laptop"), digest("expired"), digest("owner")))
	api := NewAPIPlane(db, nil)
	call := func(token, method, origin string, want int, revisions ...string) string {
		t.Helper()
		url := "https://panel.example.org/api/v1/auth/sessions"
		if method == "DELETE" {
			url += "/others?admin_id=v"
		}
		req := httptest.NewRequest(method, url, nil)
		for _, rev := range revisions {
			req.Header.Add("X-Axottle-Session-Revision", rev)
		}
		req.Header.Set("Origin", origin)
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
		w := httptest.NewRecorder()
		if !api.Handle(w, req) || w.Code != want || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s %d expected %d", method, w.Code, want)
		}
		return w.Body.String()
	}
	const origin = "https://panel.example.org"
	call("", "GET", origin, 401)
	call("expired", "DELETE", origin, 401)
	call("phone", "DELETE", "https://other.example.org", 403)
	b := call("phone", "GET", origin, 200)
	var v struct {
		Items    []sessionSummary
		Total    int
		Revision string
	}
	if json.Unmarshal([]byte(b), &v) != nil || v.Total != 2 || len(v.Items) != 2 || !v.Items[0].Current || v.Items[1].Current || v.Items[0].Started.IsZero() || v.Items[1].Expires.IsZero() {
		t.Fatal("wrong session list")
	}
	for _, s := range []string{"session-private", "token_hash", digest("phone"), digest("laptop"), "foreign"} {
		if strings.Contains(b, s) {
			t.Fatal("private session data returned")
		}
	}
	if len(v.Revision) != 64 {
		t.Fatal("missing revision")
	}
	call("phone", "DELETE", origin, 400, "")
	call("phone", "DELETE", origin, 400, v.Revision, v.Revision)
	call("laptop", "DELETE", origin, 409, v.Revision)
	exec(`INSERT INTO sessions(id,admin_id,token_hash,created_at,expires_at)
 SELECT 'new-'||i,'u','test-'||i,now()-interval '1 day',now()+interval '1 hour' FROM generate_series(1,21) i`)
	call("phone", "DELETE", origin, 409, v.Revision)
	if json.Unmarshal([]byte(call("phone", "GET", origin, 200)), &v) != nil || len(v.Items) != 20 || v.Total != 23 {
		t.Fatal("unexpected page or sessions removed despite conflict")
	}
	// Replace a session outside the visible page without changing the total.
	prev := v.Revision
	exec(`UPDATE sessions SET id='substitute' WHERE id='new-9'`)
	if !strings.Contains(call("phone", "DELETE", origin, 409, prev), "sessions_changed") {
		t.Fatal("missing conflict reason")
	}
	if json.Unmarshal([]byte(call("phone", "GET", origin, 200)), &v) != nil || v.Total != 23 || v.Revision == prev {
		t.Fatal("expected all sessions to remain and revision to change")
	}
	if !strings.Contains(call("phone", "DELETE", origin, 200, v.Revision), `"revoked":22`) {
		t.Fatal("unexpected revocation count")
	}
	if !strings.Contains(call("phone", "DELETE", origin, 200), `"revoked":0`) {
		t.Fatal("legacy request not idempotent")
	}
	call("laptop", "GET", origin, 401)
	call("phone", "GET", origin, 200)
	call("owner", "GET", origin, 200)
	var count int
	if err := db.QueryRow("SELECT count(*) FROM audit_log WHERE action='auth.sessions.revoked' AND resource_id='u'").Scan(&count); err != nil || count != 1 {
		t.Fatal("revocation not audited once", err, count)
	}
}
