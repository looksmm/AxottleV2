package coreapi_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type requestBodyReader func([]byte) (int, error)

func (f requestBodyReader) Read(buf []byte) (int, error) { return f(buf) }

// The initial middleware has already authenticated the request by the time
// the body is read. Both HTTP entry points must refresh grants before commit.
func TestGeneralSettingsAccessDB(t *testing.T) {
	for _, handler := range []string{"panel", "engine"} {
		for name, change := range map[string]string{
			"session": "DELETE FROM sessions WHERE admin_id='editor'",
			"manage":  `UPDATE admins SET permissions='["settings.view"]' WHERE id='editor'`,
			"view":    `UPDATE admins SET permissions='["settings.manage"]' WHERE id='editor'`,
		} {
			t.Run(handler+"/"+name, func(t *testing.T) {
				p := openNativePanel(t)
				if _, err := p.db.Exec(`INSERT INTO admins(id,username,permissions,password_hash)
					SELECT 'editor','editor','["settings.manage","settings.view"]',password_hash FROM admins WHERE username='owner'`); err != nil {
					t.Fatal(err)
				}
				token := panelLogin(t, p.http, `{"username":"editor","password":"panel-test-password"}`)
				var endpoint http.Handler = p.http
				if handler == "engine" {
					endpoint = p.app
				}
				const path = "/api/v1/settings/general"
				res := call(endpoint, "GET", path, "", token, "")
				if res.Code != 200 || !strings.Contains(res.Body.String(), `"can_manage":true`) {
					t.Fatal(res.Code, res.Body)
				}
				sent := false
				payload := strings.NewReader(`{"settings":{"panel.name":"Uncommitted"}}`)
				body := requestBodyReader(func(b []byte) (int, error) {
					if !sent {
						sent = true
						if _, err := p.db.Exec(change); err != nil {
							t.Fatal(err)
						}
					}
					return payload.Read(b)
				})
				r := httptest.NewRequest("PATCH", "http://core.example"+path, body)
				r.Header.Set("Authorization", "Bearer "+token)
				w := httptest.NewRecorder()
				endpoint.ServeHTTP(w, r)
				if !sent || w.Code != 403 {
					t.Fatalf("body=%t status=%d response=%s", sent, w.Code, w.Body.String())
				}
				if name == "manage" {
					read := call(endpoint, "GET", path, "", token, "")
					if read.Code != 200 || !strings.Contains(read.Body.String(), `"can_manage":false`) {
						t.Fatal(read.Code, read.Body)
					}
				}
				var changed bool
				if err := p.db.QueryRow(`SELECT EXISTS(SELECT FROM system_settings WHERE key='panel.name' AND value_json #>> '{}'='Uncommitted')
 OR EXISTS(SELECT FROM audit_log WHERE action='settings.updated' AND resource_id='general')`).Scan(&changed); err != nil || changed {
					t.Fatal("unexpected preference or audit entry", err)
				}
			})
		}
	}
}
