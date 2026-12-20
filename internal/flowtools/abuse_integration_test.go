package flowtools

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func TestAbuseAccessAndActions(t *testing.T) {
	db := engineFixture(t, "nodes connection_bundles abuse_incidents abuse_incident_events abuse_signals abuse_policy abuse_qos_overrides audit_log system_settings")
	fixtureSQL(t, db, `INSERT INTO projects(id,name) VALUES('other','Other');
 INSERT INTO nodes(id,project_id,name,ip) VALUES('mine','project','Local','192.0.2.1'),('theirs','other','Remote','192.0.2.2');
 INSERT INTO abuse_incidents(id,node_id,title) VALUES('one','mine','visible'),('two','theirs','private'),('three',NULL,'private');
 INSERT INTO abuse_signals(source,node_id,signal_type) VALUES('local','mine','smtp_count'),('private','theirs','udp_fanout')`)
	api := nativeengine.NewAPIPlane(db, nil)
	call := func(method, path, body string, status int, key string) {
		t.Helper()
		w := httptest.NewRecorder()
		if !api.Handle(w, fixtureRequest(method, "abuse/"+path, body)) || w.Code != status || !strings.Contains(w.Body.String(), key) || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("%s %d %s", path, w.Code, w.Body.String())
		}
	}
	call("GET", "incidents", "", 200, "visible")
	call("GET", "incidents/two", "", 404, "error")
	call("GET", "signals", "", 200, "smtp_count")
	call("GET", "summary", "", 200, `"open_incidents":1`)
	call("GET", "runtime", "", 200, `"nodes"`)
	call("PATCH", "policy", `{"revision":"none","monitor":{"enabled":true}}`, 200, `"enabled":true`)
	call("PATCH", "policy", `{"revision":"none","monitor":{"enabled":false}}`, 409, "error")
	call("PATCH", "policy", `{"auto_disable_user_enabled":true}`, 400, "error")
	call("POST", "incidents/two/resolve", "{}", 404, "error")
	call("POST", "incidents/one/close", `{"status":"open"}`, 400, "error")
	call("POST", "incidents/one/close", `{"resolution":"false_positive","reason":"test"}`, 200, "false_positive")
	call("POST", "incidents/one/close", "{}", 404, "error")
	call("GET", "summary", "", 200, `"false_positives_24h":1`)
	fixtureSQL(t, db, `INSERT INTO admin_projects(admin_id,project_id) VALUES('operator','project');
 UPDATE admins SET global_projects=false,permissions='["abuse.view"]'`)
	api = nativeengine.NewAPIPlane(db, nil)
	call("GET", "policy", "", 200, `"can_manage":false`)
	call("PATCH", "policy", "{}", 403, "error")
	call("POST", "incidents/one/close", "{}", 403, "error")
	fixtureSQL(t, db, "ALTER TABLE abuse_signals RENAME TO unavailable")
	call("GET", "signals", "", 503, "error")
	call("GET", "summary", "", 503, "error")
}
