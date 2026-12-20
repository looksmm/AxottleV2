package flowtools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-sdk/version"
	"golang.org/x/crypto/bcrypt"
)

func TestAgentlessUpdateAndDiagnosticChannels(t *testing.T) {
	db := engineFixture(t, "nodes agents")
	const token = "testprefix12-fixture"
	hash, err := bcrypt.GenerateFromPassword([]byte(token), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	fixtureSQL(t, db, `INSERT INTO nodes(id,project_id,name,ip,status,management_mode) VALUES ('n','project','One','192.0.2.3','active','axottle_managed')`)
	fixtureSQL(t, db, `INSERT INTO agents(id,node_id,auth_token_hash,auth_token_prefix) VALUES ('ag_one','n',$1,'testprefix12')`, string(hash))
	old, rev := Build, version.Commit
	Build, version.Commit = "102", strings.Repeat("a", 40)
	t.Cleanup(func() { Build, version.Commit = old, rev })
	t.Setenv("AXOTTLE_AGENT_STAGED_TAG", "")
	p := AgentPolicies{Dir: t.TempDir(), Database: db}
	key := enrollmentHandle("ag_one", "n", token[:12])
	policy := nodePolicy{Node: "n", Project: "project", Proof: pollProof("ag_one", "n", token[:12]), Enabled: true}
	poll := func(want bool) {
		t.Helper()
		if err := p.store(key, policy); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("GET", "/agent-policy/v1/"+key, nil)
		r.Header.Set("X-Axottle-Update-Proof", policy.Proof)
		r.Header.Set("X-Axottle-Manager-Version", "2026.12.12")
		w := httptest.NewRecorder()
		p.Serve(w, r, nil)
		var resp map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil || (resp["source_tag"] != nil) != want ||
			(!want && (resp["source_version"] != nil || resp["source_attempt"] != nil || resp["enabled"] != false)) {
			t.Fatalf("update offer: %d %v", w.Code, resp)
		}
	}
	verify := RegionVerifier(db)
	if !verify(t.Context(), "ag_one", "n", "project", token) || verify(t.Context(), "ag_one", "n", "other", token) {
		t.Fatal("diagnostic scope")
	}
	job := &localJob{ID: "job", State: "pending", node: "n", agent: "ag_one", project: "project", expires: time.Now().Add(time.Minute)}
	local := LocalReality{jobs: map[string]*localJob{"job": job}}
	diagnostic := func(method string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, "/agent-policy/v1/local-reality/ag_one", strings.NewReader(`{"id":"job","status":"tcp_failed"}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		local.Agent(w, r, verify)
		if w.Code != want || job.State != "pending" {
			t.Fatal(method, w.Code, job.State)
		}
	}
	diagnostic("GET", 200)
	poll(true)
	fixtureSQL(t, db, "UPDATE nodes SET management_mode='agentless' WHERE id='n'")
	diagnostic("GET", 401)
	diagnostic("POST", 401)
	poll(false)
	policy.Enabled = false
	policy.SourceTarget, policy.SourceAttempt = availableSourceAgent(), "pending"
	poll(false)
	req := httptest.NewRequest("PUT", "https://panel.test/api/v1/flow-tools/agent-policy/n", strings.NewReader(`{"agent":"ag_one","source_target":"looksmm-aaaaaaaaaaaa"}`))
	req.Header.Set("X-Axottle-Project", "project")
	req.Header.Set("X-Axottle-Action", "flow-tools")
	w := httptest.NewRecorder()
	p.Serve(w, req, func(r *http.Request, path string, out any) int {
		raw := `{"permissions":["nodes.operate"]}`
		if path != "/api/v1/auth/me" {
			raw = `{"agent":{"id":"ag_one","node_id":"n","auth_token_prefix":"testprefix12","agent_version":"looksmm-bbbbbbbbbbbb"}}`
		}
		if err := json.Unmarshal([]byte(raw), out); err != nil {
			t.Fatal(err)
		}
		return 200
	})
	if w.Code != 409 {
		t.Fatalf("scheduled update for agentless node: %d", w.Code)
	}
	fixtureSQL(t, db, "UPDATE nodes SET management_mode='axottle_managed' WHERE id='n'")
	poll(true)
}
