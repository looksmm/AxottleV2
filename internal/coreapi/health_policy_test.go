package coreapi_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestGlobalHealthPolicyDB(t *testing.T) {
	p := openNativePanel(t)
	const path = "/api/v1/health/settings"
	_, err := p.db.Exec(`INSERT INTO projects(id,name) VALUES ('pa','A'),('pb','B');
 INSERT INTO system_settings(key,value_json) VALUES ('health.tunnels.pa','{"count":3,"private":"never-return"}')`)
	if err != nil {
		t.Fatal(err)
	}
	request := func(token, method, suffix, data string, code int) string {
		t.Helper()
		w := call(p.http, method, path+suffix, data, token, "")
		if w.Code != code || strings.Contains(w.Body.String(), "never-return") {
			t.Fatalf("%s %s %d %s", method, suffix, w.Code, w.Body)
		}
		return w.Body.String()
	}
	for _, raw := range []string{`{"notification_channels":false}`, `{"unknown":4}`, `{"metrics_retention_days":-2}`, `{"scheduler_enabled":false}{}`} {
		request(p.owner, "PATCH", "", raw, 400)
	}
	initial := request(p.owner, "GET", "", "", 200)
	var v struct{ Revision string }
	if json.Unmarshal([]byte(initial), &v) != nil || v.Revision == "" || !strings.Contains(initial, `"path_repeat_enabled":false`) {
		t.Fatal(initial)
	}
	change := fmt.Sprintf(`{"revision":%q,"notification_channels":["telegram"],"scheduler_enabled":false,"path_repeat_enabled":true}`, v.Revision)
	saved := request(p.owner, "PATCH", "", change, 200)
	if !strings.Contains(saved, `"notification_channels":["audit_log","telegram"]`) || !strings.Contains(saved, `"scheduler_enabled":false`) || !strings.Contains(saved, `"path_repeat_enabled":true`) {
		t.Fatal(saved)
	}
	request(p.owner, "PATCH", "", change, 409)
	w := call(p.http, "POST", "/api/v1/auth/accounts", `{"username":"viewer","password":"test-viewer-password","project_ids":["pa"],"permissions":["health.view","health.manage"]}`, p.owner, "")
	if w.Code != 201 && w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	token := panelLogin(t, p.http, `{"username":"viewer","password":"test-viewer-password"}`)
	if !strings.Contains(request(token, "GET", "", "", 200), `"can_manage":false`) {
		t.Fatal("scoped account may change global settings")
	}
	request(token, "PATCH", "", `{"scheduler_enabled":true}`, 403)
	request(token, "GET", "/runtime?project_id=pb", "", 403)
	if !strings.Contains(request(token, "GET", "/runtime?project_id=pa", "", 200), `"count":3`) {
		t.Fatal("missing runtime")
	}
	if !strings.Contains(request(p.owner, "GET", "/runtime?project_id=pb", "", 200), `"tunnels":null`) {
		t.Fatal("leaked scope")
	}
	if request(p.owner, "GET", "", "", 200) != saved {
		t.Fatal("failed writes changed policy")
	}
}
