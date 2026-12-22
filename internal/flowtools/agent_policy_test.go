package flowtools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-sdk/version"
	"github.com/looksmm/AxottleV2/packaging/agentupdates"
)

func TestNativeEnrollmentDefaultAndManualOverride(t *testing.T) {
	before, commit := Build, version.Commit
	Build, version.Commit = "157", strings.Repeat("a", 40)
	t.Cleanup(func() { Build, version.Commit = before, commit })
	s := &AgentPolicies{Dir: t.TempDir()}
	register := func(v string) {
		t.Helper()
		if err := s.RegisterNative("p", "node", "ag_one", "testprefix12", v); err != nil {
			t.Fatal(err)
		}
	}
	key := enrollmentHandle("ag_one", "node", "testprefix12")
	poll := func() any {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/agent-policy/v1/"+key, nil)
		r.Header.Set("X-Axottle-Update-Proof", pollProof("ag_one", "node", "testprefix12"))
		r.Header.Set("X-Axottle-Manager-Version", "2026.12.12")
		s.Serve(w, r, nil)
		var response map[string]any
		if json.Unmarshal(w.Body.Bytes(), &response) != nil || response["enabled"] != false {
			t.Fatal("unsafe legacy response")
		}
		return response["source_tag"]
	}
	register("v2.0.5")
	if poll() != nil {
		t.Fatal("legacy registration")
	}
	register("looksmm-aaaaaaaaaaaa")
	if poll() != "flow-157" {
		t.Fatal("first poll without opening card")
	}
	t.Setenv("AXOTTLE_AGENT_STAGED_TAG", "flow-157")
	if poll() != nil {
		t.Fatal("unselected agent received staged release")
	}
	t.Setenv("AXOTTLE_AGENT_STAGED_TAG", "flow-156")
	if poll() != "flow-157" {
		t.Fatal("hold leaked across releases")
	}
	p, err := s.load(key)
	if err != nil || !p.Enabled {
		t.Fatal("registration missing")
	}
	p.Enabled = false
	if err := s.store(key, p); err != nil {
		t.Fatal(err)
	}
	s = &AgentPolicies{Dir: s.Dir}
	register("looksmm-aaaaaaaaaaaa")
	if poll() != nil {
		t.Fatal("forgot manual opt-out")
	}
}

func TestAgentOptInIsBoundToOneEnrollment(t *testing.T) {
	before, commit := Build, version.Commit
	Build = "146"
	version.Commit = strings.Repeat("a", 40)
	t.Cleanup(func() { Build = before; version.Commit = commit })
	store := &AgentPolicies{Dir: t.TempDir()}
	read := func(r *http.Request, path string, out any) int {
		var item any
		switch path {
		case "/api/v1/auth/me":
			item = map[string]any{"permissions": []string{"nodes.operate"}}
		case "/api/v1/nodes/one/agent", "/api/v1/nodes/two/agent":
			node := strings.Split(path, "/")[4]
			if r.Header.Get("X-Axottle-Project") != "project" {
				return 403
			}
			item = map[string]any{"agent": map[string]string{"id": "ag_" + node, "node_id": node, "auth_token_prefix": "testprefix12", "agent_version": "looksmm-bbbbbbbbbbbb"}}
		default:
			return 404
		}
		b, _ := json.Marshal(item)
		if json.Unmarshal(b, out) != nil {
			t.Fatal("test response shape")
		}
		return 200
	}
	req := func(method, path, project, body, proof string) (int, map[string]any) {
		r := httptest.NewRequest(method, "https://panel.test"+path, strings.NewReader(body))
		r.Header.Set("X-Axottle-Action", "flow-tools")
		r.Header.Set("X-Axottle-Project", project)
		r.Header.Set("X-Axottle-Update-Proof", proof)
		if !strings.HasSuffix(path, "?legacy") {
			r.Header.Set("X-Axottle-Manager-Version", "2026.12.6")
		}
		w := httptest.NewRecorder()
		store.Serve(w, r, read)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	const route = "/api/v1/flow-tools/agent-policy/"
	public := "/agent-policy/v1/" + enrollmentHandle("ag_one", "one", "testprefix12")
	proof := pollProof("ag_one", "one", "testprefix12")
	const enable = `{"agent":"ag_one","expected":false,"enabled":true}`
	if c, _ := req("PUT", route+"one", "other", enable, ""); c != 403 {
		t.Fatal(c)
	}
	if c, _ := req("PUT", route+"two", "project", enable, ""); c != 409 {
		t.Fatal(c)
	}
	if c, _ := req("PUT", route+"one", "project", enable, ""); c != 200 {
		t.Fatal(c)
	}
	if c, _ := req("PUT", route+"one", "project", enable, ""); c != 409 {
		t.Fatal(c)
	}
	if _, d := req("GET", public, "", "", ""); d["enabled"] != false {
		t.Fatal("unauthenticated poll")
	}
	if _, d := req("GET", public, "", "", proof); d["enabled"] != false || d["source_tag"] != "flow-146" {
		t.Fatal(d)
	}
	if _, d := req("GET", route+"two", "project", "", ""); d["enabled"] != false {
		t.Fatal("other enrollment changed")
	}
	if _, d := req("GET", public+"?legacy", "", "", proof); d["enabled"] != false || d["manager_target"] != nil {
		t.Fatal("legacy timer followed upstream", d)
	}
	if _, d := req("GET", public, "", "", proof); d["manager_target"] != nil || d["source_version"] != availableSourceAgent() {
		t.Fatal("fork release missing", d)
	}
	if _, d := req("GET", route+"one", "project", "", ""); d["installed_manager"] != "2026.12.6" || d["runtime_version"] != "looksmm-bbbbbbbbbbbb" {
		t.Fatal("confused actual and available versions", d)
	}
	if c, _ := req("PUT", route+"two", "project", `{"agent":"ag_one","manager_target":"`+agentupdates.Release.Version+`","installed_manager":"2026.12.6"}`, ""); c != 409 {
		t.Fatal("wrong enrollment")
	}
	if c, _ := req("PUT", route+"one", "project", `{"agent":"ag_one","manager_target":"`+agentupdates.Release.Version+`","installed_manager":"2026.12.6"}`, ""); c != 409 {
		t.Fatal("legacy updater accepted", c)
	}
	after := AgentPolicies{Dir: store.Dir}
	store = &after
	if _, d := req("GET", route+"one", "project", "", ""); d["enabled"] != true {
		t.Fatal("lost after restart")
	}
	store.Revoke("other", "one")
	if _, d := req("GET", public, "", "", proof); d["source_tag"] != "flow-146" {
		t.Fatal("other project revoked consent")
	}
	store.Revoke("project", "one")
	if _, d := req("GET", public, "", "", proof); d["enabled"] != false || d["source_tag"] != nil {
		t.Fatal("deleted node retained consent")
	}
}

func TestManagerOrderSurvivesRestartAndConfirmsOnlyNewInterpreter(t *testing.T) {
	now := time.Now().UTC()
	p := nodePolicy{Requested: "2026.12.12", Changed: now, Installed: "2026.12.10"}
	if !p.bindLegacyOrder() || p.RequestedTag != "flow-30" || !p.RequestedAt.Equal(now) {
		t.Fatal("legacy order lost its release or timestamp")
	}
	store := AgentPolicies{Dir: t.TempDir()}
	if !p.recordUpdate(now.Add(time.Minute), p.Installed, "manager_staged") {
		t.Fatal("missing staged receipt")
	}
	if err := store.store("test", p); err != nil {
		t.Fatal(err)
	}
	restarted := AgentPolicies{Dir: store.Dir}
	p, err := restarted.load("test")
	if err != nil {
		t.Fatal(err)
	}
	if p.recordUpdate(now.Add(2*time.Minute), p.Installed, "checking") || p.Delivery != "manager_staged" || p.Requested == "" {
		t.Fatal("old interpreter erased the staged receipt")
	}
	if !p.recordUpdate(now.Add(3*time.Minute), p.Requested, "checking") || p.Delivery != "confirmed" || p.Requested != "" || p.RequestedTag != "" {
		t.Fatal("new interpreter did not complete the exact order")
	}
}

func TestManagerErrorsAndRetriesAreReported(t *testing.T) {
	now := time.Now().UTC()
	p := nodePolicy{Requested: "2026.12.11", RequestedTag: "flow-25"}
	for _, state := range []string{"checking", "network_error", "checking", "integrity"} {
		if !p.recordUpdate(now, "2026.12.10", state) || p.Delivery != state || p.Requested != "2026.12.11" {
			t.Fatalf("lost %s or retargeted requested package", state)
		}
	}
}

func TestSourceAgentUpdateGoesOnlyToSelectedEnrollment(t *testing.T) {
	t.Setenv("AXOTTLE_AGENT_STAGED_TAG", "flow-35")
	before, commit := Build, version.Commit
	Build = "35"
	version.Commit = strings.Repeat("a", 40)
	t.Cleanup(func() { Build = before; version.Commit = commit })
	current := "looksmm-bbbbbbbbbbbb"
	repo := &AgentPolicies{Dir: t.TempDir()}
	read := func(r *http.Request, path string, out any) int {
		var item any = map[string]any{"permissions": []string{"nodes.operate"}}
		if path != "/api/v1/auth/me" {
			n := strings.Split(path, "/")[4]
			item = map[string]any{"agent": map[string]string{"id": "ag_" + n, "node_id": n, "auth_token_prefix": "testprefix12", "agent_version": current}}
		}
		b, _ := json.Marshal(item)
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
		return 200
	}
	req := func(method, node, body string, agent bool) (int, map[string]any) {
		path := "/api/v1/flow-tools/agent-policy/" + node
		if agent {
			path = "/agent-policy/v1/" + enrollmentHandle("ag_"+node, node, "testprefix12")
		}
		r := httptest.NewRequest(method, "https://panel.test"+path, strings.NewReader(body))
		r.Header.Set("X-Axottle-Project", "project")
		r.Header.Set("X-Axottle-Action", "flow-tools")
		r.Header.Set("X-Axottle-Update-Proof", pollProof("ag_"+node, node, "testprefix12"))
		r.Header.Set("X-Axottle-Manager-Version", "2026.12.12")
		r.Header.Set("X-Axottle-Running-SHA256", strings.Repeat("c", 64))
		r.Header.Set("X-Axottle-Release-Count", "2")
		r.Header.Set("X-Axottle-Old-Directory", "0")
		w := httptest.NewRecorder()
		repo.Serve(w, r, read)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	target := availableSourceAgent()
	for _, n := range []string{"one", "two"} {
		if c, _ := req("GET", n, "", false); c != 200 {
			t.Fatal(c)
		}
	}
	order := `{"agent":"ag_one","source_target":"` + target + `"}`
	if c, _ := req("PUT", "two", order, false); c != 409 {
		t.Fatal("cross-node order", c)
	}
	if c, _ := req("PUT", "one", order, false); c != 200 {
		t.Fatal(c)
	}
	if _, b := req("GET", "one", "", true); b["source_tag"] != "flow-35" || b["source_version"] != target || b["source_attempt"] == nil {
		t.Fatal(b)
	}
	if _, b := req("GET", "two", "", true); b["source_tag"] != nil {
		t.Fatal("unselected agent received order", b)
	}
	current = target
	if c, b := req("PUT", "one", order, false); c != 200 || b["files"] == nil || b["runtime_version"] != target || b["source_target"] != "" {
		t.Fatalf("already installed in the GET/PUT interval: %d %#v", c, b)
	}
	if _, b := req("GET", "one", "", false); b["source_target"] != "" {
		t.Fatal("order not acknowledged", b)
	}
	if _, b := req("GET", "one", "", true); b["source_tag"] != nil {
		t.Fatal("completed order still being delivered", b)
	}
	current = "v1.3.23"
	if c, _ := req("PUT", "one", order, false); c != 409 {
		t.Fatal("upstream agent accepted source order", c)
	}
}

func TestRolloutPreviewChecksIndependentPolicyWithoutRegistering(t *testing.T) {
	s := &AgentPolicies{Dir: t.TempDir()}
	const id, node, prefix = "agent", "n", "testprefix12"
	check := func(want string) {
		t.Helper()
		if got := s.CheckRollout("project", node, id, prefix); got != want {
			t.Fatalf("admission %q, want %q", got, want)
		}
	}
	check("")
	if entries, err := os.ReadDir(s.Dir); err != nil || len(entries) != 0 {
		t.Fatal("preview registered an agent")
	}
	key := enrollmentHandle(id, node, prefix)
	for reason, p := range map[string]nodePolicy{
		"registration": {Project: "other", Node: node},
		"auto_update":  {Project: "project", Node: node, Enabled: true},
		"scheduled":    {Project: "project", Node: node, SourceTarget: "target"},
	} {
		if err := s.store(key, p); err != nil {
			t.Fatal(err)
		}
		check(reason)
		if _, err := s.RegisterRollout("project", node, id, prefix); err == nil {
			t.Fatalf("registered despite %s", reason)
		}
		check(reason)
	}
}
func TestV2AgentMigrationPreservesConsent(t *testing.T) {
	before, rev := agentBuild, agentCommit
	t.Cleanup(func() { agentBuild, agentCommit = before, rev })
	agentBuild, agentCommit = "230", strings.Repeat("b", 40)
	t.Setenv("AXOTTLE_AGENT_STAGED_TAG", "")
	s := AgentPolicies{Dir: t.TempDir()}
	const aid = "ag_test"
	const prefix = "testprefix12"
	key := enrollmentHandle(aid, "n", prefix)
	if err := s.RegisterNative("p", "n", aid, prefix, "looksmm-391911a7c1b0"); err != nil {
		t.Fatal(err)
	}
	poll := func(channel, tag, reason string) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/agent-policy/v1/"+key, nil)
		r.Header.Set("X-Axottle-Update-Proof", pollProof(aid, "n", prefix))
		r.Header.Set("X-Axottle-Manager-Version", "2026.12.12")
		r.Header.Set("X-Axottle-Agent-Channel", channel)
		s.Serve(w, r, nil)
		var resp struct {
			Tag string `json:"source_tag"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Tag != tag {
			t.Fatalf("channel %q reply %s", channel, w.Body.String())
		}
		if got := s.CheckRollout("p", "n", aid, prefix); got != reason {
			t.Errorf("%q, want %q", got, reason)
		}
		if p, e := s.load(key); e != nil || !p.Enabled {
			t.Fatal("preference lost")
		}
	}
	poll("", "", "migration_required")
	poll("axottlev2", "flow-230", "auto_update")
	poll("", "", "migration_required")
}

func TestStagedAgentOnlyDeliversManualOrder(t *testing.T) {
	before, rev := agentBuild, agentCommit
	t.Cleanup(func() { agentBuild, agentCommit = before, rev })
	agentBuild, agentCommit = "232", strings.Repeat("a", 40)
	t.Setenv("AXOTTLE_AGENT_STAGED_TAG", "flow-232")
	s := AgentPolicies{Dir: t.TempDir()}
	const aid, prefix = "ag_test", "testprefix12"
	key := enrollmentHandle(aid, "n", prefix)
	if err := s.RegisterNative("p", "n", aid, prefix, "looksmm-111111111111"); err != nil {
		t.Fatal(err)
	}
	var ordered bool
	calls := 0
	s.Rollout = func(ctx context.Context, project, registration, state string) (string, error) {
		calls++
		if project != "p" || registration != key {
			t.Error("wrong enrollment")
		}
		if ordered {
			return "0123456789abcdef", nil
		}
		return "", nil
	}
	poll := func(channel, version, attempt string) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/agent-policy/v1/"+key, nil)
		r.Header.Set("X-Axottle-Update-Proof", pollProof(aid, "n", prefix))
		r.Header.Set("X-Axottle-Manager-Version", "2026.12.21")
		r.Header.Set("X-Axottle-Agent-Channel", channel)
		s.Serve(w, r, nil)
		var result struct {
			Tag     string `json:"source_tag"`
			Attempt string `json:"source_attempt"`
			Version string `json:"source_version"`
			Enabled bool   `json:"enabled"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Enabled || result.Attempt != attempt || result.Tag != version ||
			(version == "" && result.Version != "") || (version != "" && result.Version != availableSourceAgent()) {
			t.Fatal(w.Code, w.Body.String())
		}
		if p, e := s.load(key); e != nil || !p.Enabled {
			t.Fatal("preference changed")
		}
	}
	poll("", "", "")
	if calls != 0 || s.CheckRollout("p", "n", aid, prefix) != "migration_required" {
		t.Fatal("legacy channel")
	}
	poll("axottlev2", "", "")
	if reason, auto, staged := s.RolloutStatus("p", "n", aid, prefix); reason != "" || !auto || !staged {
		t.Fatal(reason, auto, staged)
	}
	if got, e := s.RegisterRollout("p", "n", aid, prefix); e != nil || got != key {
		t.Fatal(got, e)
	}
	poll("axottlev2", "", "")
	ordered = true
	poll("axottlev2", "flow-232", "0123456789abcdef")
	ordered = false
	poll("axottlev2", "", "")
	if calls != 4 {
		t.Fatal(calls)
	}
	p, err := s.load(key)
	if err != nil {
		t.Fatal(err)
	}
	p.SourceTarget = availableSourceAgent()
	p.SourceAttempt = "manual"
	if e := s.store(key, p); e != nil {
		t.Fatal(e)
	}
	if s.CheckRollout("p", "n", aid, prefix) != "scheduled" {
		t.Fatal("one-time order not protected")
	}
	poll("axottlev2", "flow-232", "manual")
	if calls != 4 {
		t.Fatal("overrode individual update")
	}
	p.SourceTarget, p.SourceAttempt = "", ""
	if e := s.store(key, p); e != nil {
		t.Fatal(e)
	}
	t.Setenv("AXOTTLE_AGENT_STAGED_TAG", "flow-230")
	poll("axottlev2", "flow-232", "")
	if reason, auto, staged := s.RolloutStatus("p", "n", aid, prefix); reason != "auto_update" || !auto || staged || calls != 4 {
		t.Fatal(reason, auto, staged, calls)
	}
}
