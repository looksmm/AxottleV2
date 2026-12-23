package flowtools

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/tcprelaystore"
	"github.com/looksmm/AxottleV2/internal/nativeengine"
)

func TestReadinessPostgres(t *testing.T) {
	db := engineFixture(t, "nodes agents agent_tasks node_ips node_suppressions system_settings node_config_contributions connection_bundles external_probe_providers audit_log")
	fixtureSQL(t, db, tcprelaystore.Schema)
	fixtureSQL(t, db, `INSERT INTO nodes(id,project_id,name,ip,node_port,ssh_port,management_mode,status) VALUES('node','project','Entry','192.0.2.1',3000,22,'axottle_managed','active'),('foreign','outside','Other','192.0.2.55',3000,22,'axottle_managed','active')`)
	api := nativeengine.NewAPIPlane(db, nil)
	call := func(method, path, data string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		if !api.Handle(w, fixtureRequest(method, path, data)) || w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	const p = "security/readiness"
	if data := call("GET", p, "", 200); !strings.Contains(data, `"role":"universal"`) || strings.Contains(data, "foreign") {
		t.Fatal(data)
	}
	const set = `{"action":"role","node_id":"node","project":"project","previous":"universal","role":"standby"}`
	call("POST", p, strings.Replace(set, "node\"", "foreign\"", 1), 404)
	call("POST", p, set, 200)
	call("POST", p, set, 409)
	if !strings.Contains(call("GET", p, "", 200), `"role":"standby"`) {
		t.Fatal("role not saved")
	}
	call("POST", p, `{"action":"cleanup","node_id":"node","project":"project","confirm":"Entry"}`, 409)
	call("POST", "nodes/install/sources", `{"connection_id":"abc"}`, 200)
}
