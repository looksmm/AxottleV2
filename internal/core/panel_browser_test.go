package core

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"

	"github.com/looksmm/AxottleV2-engine/runtime/authhttp"
	"github.com/looksmm/AxottleV2/internal/coreui"
	"github.com/looksmm/AxottleV2/internal/flowtools"
	"github.com/looksmm/AxottleV2/internal/franchise"
	"github.com/looksmm/AxottleV2/internal/geoassets"
	"github.com/looksmm/AxottleV2/internal/statuspage"
	"github.com/looksmm/AxottleV2/internal/subpage"
)

// Exercise the shipping HTML, React runtime, embedded assets and adapters
// together. The browser supplies fixtures for every API and forbids egress.
func TestPanelBrowser(t *testing.T) {
	dir := os.Getenv("AXOTTLE_PANEL_FIXTURE")
	if dir == "" {
		t.Skip("set AXOTTLE_PANEL_FIXTURE to embedded or the path to a prepared export")
	}
	var h http.Handler
	if dir == "embedded" {
		h = coreui.Handler()
	} else {
		export := newStaticUIHandler(dir)
		if export == nil {
			t.Fatal("missing export")
		}
		export.geoDirect = true
		h = export
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authhttp.SecurityHeaders(w, false)
		if franchise.Asset(w, r) || geoassets.AdminAsset(w, r) || statuspage.AdminAsset(w, r) || subpage.Asset(w, r) {
			return
		}
		switch r.URL.Path {
		case "/axottle-assets/flow-tools.js":
			flowtools.Script(w, r)
		case "/axottle-assets/operations.css":
			flowtools.Styles(w, r)
		default:
			h.ServeHTTP(w, r)
		}
	}))
	defer srv.Close()
	cmd := exec.CommandContext(t.Context(), "node", "../../scripts/browser/panel.cjs", srv.URL)
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, raw)
	} else {
		t.Log(string(raw))
	}
}

// Run the actual Flow editor against the exact API adapter that Core serves.
// The isolated palette test also runs on earlier exports that lack this adapter.
func TestFlowBrowser(t *testing.T) {
	if os.Getenv("AXOTTLE_UI_BASE") == "" {
		t.Skip("set AXOTTLE_UI_BASE to a build 191 export")
	}
	res := httptest.NewRecorder()
	flowtools.Script(res, httptest.NewRequest("GET", "/axottle-assets/flow-tools.js", nil))
	file := t.TempDir() + "/client.js"
	if err := os.WriteFile(file, res.Body.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "node", "--test", "../../scripts/open-core/flow-relay.test.cjs", "../../scripts/open-core/flow-actions.test.cjs")
	cmd.Env = append(os.Environ(), "AXOTTLE_CLIENT_MODULE="+file, "AXOTTLE_TEST_BROWSER=1")
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, raw)
	} else {
		t.Log(string(raw))
	}
}
