package flowtools

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-sdk/version"
	"github.com/looksmm/AxottleV2/internal/releasechannel"
)

func TestNativeUpdatesKeepSourcePinned(t *testing.T) {
	if Repository != "looksmm/AxottleV2" || releaseChannelURL != "https://github.com/looksmm/AxottleV2" {
		t.Fatal("panel update origin must be independent from the original project")
	}
	cases := []struct {
		method, path, body, origin string
		admin                      bool
		want                       int
	}{
		{"GET", "update-config", "", "", true, 200},
		{"GET", "update-config", "", "", false, 403},
		{"PUT", "update-config", `{"channel":"stable"}`, "https://panel.test", true, 200},
		{"PUT", "update-config", `{"channel":"beta"}`, "https://panel.test", true, 400},
		{"PUT", "update-config", `{"channel":"stable","github_owner":"another"}`, "https://panel.test", true, 400},
		{"POST", "upgrade", `{"target_version":"flow-4"}`, "https://unrelated.test", true, 403},
		{"POST", "upgrade", `{"target_version":"flow-4"}`, "https://panel.test", false, 403},
		{"DELETE", "upgrade", "", "", true, 405},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, "https://panel.test/api/v1/panel/"+c.path, strings.NewReader(c.body))
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		w := httptest.NewRecorder()
		read := func(_ *http.Request, path string, out any) int {
			if path != "/api/v1/auth/me" {
				t.Fatalf("unexpected Engine route %s", path)
			}
			out.(*session).Admin = c.admin
			return 200
		}
		if !PanelRoute(w, r, read) || w.Code != c.want {
			t.Fatalf("%+v => %d", c, w.Code)
		}
		if c.want == 200 {
			var result struct {
				Config struct {
					Owner   string `json:"github_owner"`
					Repo    string `json:"github_repo"`
					Mode    string `json:"mode"`
					Channel string `json:"channel"`
				}
				SourceUnpinned *bool `json:"source_unpinned"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			cfg := result.Config
			if cfg.Mode != "github" || cfg.Channel != "stable" || cfg.Owner+"/"+cfg.Repo != Repository || result.SourceUnpinned == nil || *result.SourceUnpinned {
				t.Fatalf("unexpected source %s", w.Body)
			}
		}
	}
}

func TestSignedChannelLifecycle(t *testing.T) {
	dir := t.TempDir()
	oldState, oldRequest, oldURL, oldKey, oldBuild, oldClient := statePath, requestPath, releaseChannelURL, releaseKeyPath, Build, http.DefaultClient
	defer func() {
		statePath, requestPath, releaseChannelURL, releaseKeyPath, Build, http.DefaultClient = oldState, oldRequest, oldURL, oldKey, oldBuild, oldClient
		checks.when = time.Time{}
	}()
	statePath, requestPath, releaseKeyPath, Build = filepath.Join(dir, "status"), filepath.Join(dir, "request"), filepath.Join(dir, "release.pub"), "96"
	writeState := func(status string, latest int) {
		raw, _ := json.Marshal(channelState{Latest: latest, Base: version.Current(), Status: status})
		if err := os.WriteFile(statePath, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err = os.WriteFile(releaseKeyPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub}), 0600); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(releaseManifest{Repository: Repository, Base: version.Current(), Sequence: 97})
	hash := sha256.Sum256(raw)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
	if err != nil {
		t.Fatal(err)
	}
	var invalid, offline bool
	ch := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case offline:
			w.WriteHeader(503)
		case strings.HasSuffix(r.URL.Path, ".json"):
			w.Write(raw)
		case invalid:
			w.Write([]byte("invalid"))
		default:
			w.Write(sig)
		}
	}))
	defer ch.Close()
	http.DefaultClient = ch.Client()
	releaseChannelURL = ch.URL
	run := func(method, path, body string, want int) string {
		r := httptest.NewRequest(method, "https://panel.test/api/v1/panel/"+path, strings.NewReader(body))
		r.Header.Set("Origin", "https://panel.test")
		w := httptest.NewRecorder()
		PanelRoute(w, r, func(_ *http.Request, _ string, out any) int { out.(*session).Admin = true; return 200 })
		if w.Code != want {
			t.Fatalf("%s %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	// The shipped Settings card reads "current" on both initial load and Check.
	assertCard := func(raw, installed, latest string, stamped, canApply bool) {
		t.Helper()
		var v struct {
			Current struct {
				Installed string `json:"current_version"`
				Latest    string `json:"latest_version"`
				Stamped   bool   `json:"stamped"`
				Available bool   `json:"update_available"`
				CanApply  bool   `json:"can_apply"`
			}
			LastCheck *struct {
				CreatedAt time.Time `json:"created_at"`
			} `json:"last_check"`
		}
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			t.Fatal(err)
		}
		if v.Current.Installed != installed || v.Current.Latest != latest || v.Current.Stamped != stamped || v.Current.Available != canApply || v.Current.CanApply != canApply {
			t.Fatalf("unexpected Settings card: %s", raw)
		}
		if latest == "" && v.LastCheck != nil || latest != "" && (v.LastCheck == nil || v.LastCheck.CreatedAt.IsZero()) {
			t.Fatalf("unexpected check timestamp: %s", raw)
		}
	}
	assertCard(run("GET", "version", "", 200), "flow-96", "", true, false)
	run("POST", "check", "", 503)
	writeState("current", 96)
	checks.when = time.Time{}
	assertCard(run("GET", "version", "", 200), "flow-96", "flow-96", true, false)
	assertCard(run("POST", "check", "", 200), "flow-96", "flow-97", true, true)
	assertCard(run("GET", "version", "", 200), "flow-96", "flow-97", true, true)
	run("POST", "upgrade", `{"target_version":"flow-97"}`, 202)
	if b, e := os.ReadFile(requestPath); e != nil || string(b) != "97" {
		t.Fatal(e, string(b))
	}
	if statusBody := run("GET", "upgrade/status", "", 200); !strings.Contains(statusBody, "running") || !strings.Contains(statusBody, "flow-97") {
		t.Fatalf("missing progress/target in upgrade/status: %s", statusBody)
	}
	// A repeated request for the same target is idempotent. A different
	// build already waiting for systemd must never receive a false 202.
	run("POST", "upgrade", `{"target_version":"flow-97"}`, 202)
	if err := os.WriteFile(requestPath, []byte("98"), 0600); err != nil {
		t.Fatal(err)
	}
	run("POST", "upgrade", `{"target_version":"flow-97"}`, 409)
	status := run("GET", "upgrade/status", "", 200)
	if !strings.Contains(status, `"target_version":"flow-98"`) || !strings.Contains(status, `"phase":"queued"`) || !strings.Contains(status, `"can_trigger":false`) {
		t.Fatalf("unexpected queue state: %s", status)
	}
	if b, err := os.ReadFile(requestPath); err != nil || string(b) != "98" {
		t.Fatal("pending request changed", err)
	}
	if err := os.WriteFile(requestPath, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	run("POST", "upgrade", `{"target_version":"flow-97"}`, 409)
	if status := run("GET", "upgrade/status", "", 200); !strings.Contains(status, `"code":"queue_unavailable"`) || !strings.Contains(status, `"can_trigger":false`) {
		t.Fatalf("invalid queue treated as ready: %s", status)
	}
	os.Remove(requestPath)
	// Empty JSON body defaults to the verified latest build.
	run("POST", "upgrade", `{}`, 202)
	if b, e := os.ReadFile(requestPath); e != nil || string(b) != "97" {
		t.Fatal(e, string(b))
	}
	os.Remove(requestPath)
	Build = "97"
	writeState("current", 97)
	if !strings.Contains(run("GET", "upgrade/status", "", 200), "succeeded") {
		t.Fatal("missing success")
	}
	assertCard(run("POST", "check", "", 200), "flow-97", "flow-97", true, false)
	Build = "dev"
	assertCard(run("GET", "version", "", 200), "dev", "", false, false)
	if statusBody := run("GET", "upgrade/status", "", 200); !strings.Contains(statusBody, `"can_trigger":false`) || strings.Contains(statusBody, "flow-97") {
		t.Fatal(statusBody)
	}
	run("POST", "check", "", 409)
	run("POST", "upgrade", `{"target_version":"flow-97"}`, 409)
	if _, err := os.Stat(requestPath); !os.IsNotExist(err) {
		t.Fatal("development build queued an update")
	}
	Build = "97"
	// The old release channel still uses flow-N paths and numeric triggers.
	// Only the verified label appears in the UI and in links to release notes.
	oldProduct, oldBase := version.Version, version.EngineBase
	defer func() { version.Version, version.EngineBase = oldProduct, oldBase }()
	version.Version, version.EngineBase = "1.0.0", "v2.0.5"
	Build = "139"
	stamp := func(v string) {
		raw, _ = json.Marshal(releaseManifest{Repository: Repository, Base: "v2.0.5", Sequence: 140, Version: v})
		hash = sha256.Sum256(raw)
		sig, err = rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
		if err != nil {
			t.Fatal(err)
		}
		checks.when = time.Time{}
	}
	if err := os.WriteFile(statePath, []byte(`{"latest":139,"base":"v2.0.5","status":"current"}`), 0600); err != nil {
		t.Fatal(err)
	}
	checks.when = time.Time{}
	info := run("GET", "version", "", 200)
	assertCard(info, "1.0.0", "1.0.0", true, false)
	if !strings.Contains(info, "/releases/tag/v1.0.0") || !strings.Contains(info, "axottle@1.0.0") {
		t.Fatal(info)
	}
	// A valid signature from a different release stream is insufficient.
	raw, _ = json.Marshal(releaseManifest{Repository: "looksmm/axottle", Base: "v2.0.5", Sequence: 140, Version: "1.0.1"})
	hash = sha256.Sum256(raw)
	sig, err = rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
	if err != nil {
		t.Fatal(err)
	}
	checks.when = time.Time{}
	run("POST", "check", "", 422)
	stamp("1.0.1")
	info = run("POST", "check", "", 200)
	assertCard(info, "1.0.0", "1.0.1", true, true)
	if !strings.Contains(info, "/releases/tag/v1.0.1") {
		t.Fatal(info)
	}
	run("POST", "upgrade", `{"target_version":"1.0.0"}`, 409)
	run("POST", "upgrade", `{"target_version":"1.0.1"}`, 202)
	if b, err := os.ReadFile(requestPath); err != nil || string(b) != "140" {
		t.Fatal(err, string(b))
	}
	os.Remove(requestPath)
	stamp("../v1.0.1")
	run("POST", "check", "", 422)
	stamp("1.0.1")
	invalid = true
	checks.when = time.Time{}
	run("POST", "check", "", 422)
	offline = true
	checks.when = time.Time{}
	run("POST", "check", "", 502)
}

func TestIndependentPanelAgentBuild(t *testing.T) {
	oldBuild, oldAgent, oldCommit := Build, agentBuild, agentCommit
	defer func() { Build, agentBuild, agentCommit = oldBuild, oldAgent, oldCommit }()
	Build, agentBuild, agentCommit = "139", "138", strings.Repeat("a", 40)
	release, ref := new(AgentPolicies).Release()
	if release != "looksmm-aaaaaaaaaaaa" || ref != "flow-138" || installedBuild() != 139 {
		t.Fatal(release, ref)
	}
}

func TestArchiveChannel(t *testing.T) {
	oldMode, oldBuild, oldVersion, oldCommit := distribution, Build, version.Version, version.Commit
	oldURL, oldClient, oldKey := releaseChannelURL, http.DefaultClient, releasechannel.PublicKey
	oldState, oldRequest := statePath, requestPath
	defer func() {
		distribution, Build, version.Version, version.Commit = oldMode, oldBuild, oldVersion, oldCommit
		releaseChannelURL, http.DefaultClient, releasechannel.PublicKey = oldURL, oldClient, oldKey
		statePath, requestPath = oldState, oldRequest
		checks.when = time.Time{}
	}()
	distribution, Build, version.Version, version.Commit = "archive-v1", "1", "1.0.0", strings.Repeat("c", 40)
	dir := t.TempDir()
	statePath, requestPath = filepath.Join(dir, "status"), filepath.Join(dir, "request")
	if err := os.WriteFile(statePath, []byte(`{"base":"1.0.0","status":"available","latest":229}`), 0600); err != nil {
		t.Fatal(err)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	releasechannel.PublicKey = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub}))
	m := releaseManifest{Purpose: "AxottleV2-release-v1", Repository: Repository, Version: version.Current(),
		Commit: version.Commit, Sequence: 1, Base: version.Compatibility()}
	broken := false
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := json.Marshal(m)
		switch r.URL.Path {
		case "/releases/latest/download/fork-manifest.json":
			w.Write(raw)
		case "/releases/download/v" + m.Version + "/fork-manifest.sig":
			h := sha256.Sum256(raw)
			signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, h[:])
			if err != nil {
				t.Error(err)
				return
			}
			if broken {
				signature[0] ^= 1
			}
			w.Write(signature)
		default:
			t.Error("unexpected release path", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	http.DefaultClient, releaseChannelURL = server.Client(), server.URL
	request := func(method, path string, code int) string {
		checks.when = time.Time{}
		req := httptest.NewRequest(method, "https://panel.test/api/v1/panel/"+path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		if !PanelRoute(w, req, func(_ *http.Request, _ string, v any) int { v.(*session).Admin = true; return 200 }) || w.Code != code {
			t.Fatalf("%s %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	first := request("GET", "version", 200)
	if !strings.Contains(first, `"current_version":"1.0.0"`) || strings.Contains(first, "latest_version") {
		t.Fatal(first)
	}
	if raw := request("POST", "check", 200); !strings.Contains(raw, `"latest_version":"1.0.0"`) {
		t.Fatal(raw)
	}
	m.Commit = strings.Repeat("b", 40)
	request("POST", "check", 422)
	m.Sequence, m.Version = 2, "1.0.1"
	if raw := request("POST", "check", 200); !strings.Contains(raw, `"update_available":true`) || !strings.Contains(raw, `"can_apply":false`) {
		t.Fatal(raw)
	}
	request("POST", "upgrade", 409)
	if raw := request("GET", "upgrade/status", 200); !strings.Contains(raw, `"can_trigger":false`) {
		t.Fatal(raw)
	}
	if _, err := os.Stat(requestPath); !os.IsNotExist(err) {
		t.Fatal("archive build queued an installation")
	}
	broken = true
	request("POST", "check", 422)
}
