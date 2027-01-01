package flowtools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-sdk/agenttasks"
)

func TestPreviewTransitChecksTerminalSiteOnce(t *testing.T) {
	_, n, _, _, cfg := starterFixture()
	n.siteVersion = "v1"
	in := sliceAny(cfg["inbounds"])[0].(map[string]any)
	in["port"] = 2053
	setRealityTarget(in, n.Domain+":443")
	tag := stringVal(in["tag"])
	profile := compiledProfile{Role: "transit", Body: cfg, InboundNodeIDs: map[string][]string{tag: {n.ID}}, InboundBlockIDs: map[string]string{tag: "exit/pool/a"}}
	plan := compiledPlanDoc{Profiles: []compiledProfile{profile, profile}}
	for _, tc := range []struct {
		mode                  string
		legacy, local, reject bool
	}{
		{"staged", true, false, false}, {"public", true, false, false},
		{"staged", false, true, false}, {"local", false, true, false},
		{"local", true, false, true}, {"unsupported", false, false, true},
	} {
		calls := 0
		s := LocalReality{PostTask: func(r *http.Request, path string, body, out any) int {
			calls++
			p := body.(map[string]any)["payload"].(map[string]any)
			if !agenttasks.IsFlowSite(r.Context()) || p["action"] != "flow_check" || p["version"] != "v1" {
				t.Fatal("unexpected agent operation")
			}
			raw, _ := json.Marshal(map[string]any{"path": p["path"], "valid": true, "flow_mode": tc.mode, "revision": strings.Repeat("a", 64), "legacy_public": tc.legacy})
			*out.(*firewallTask) = firewallTask{ID: "tk_test", Node: n.ID, Kind: "webserver.config", Status: "succeeded", Result: raw}
			return 200
		}}
		doc := map[string]any{"status": "compiled"}
		nodes := map[string]nodeMeta{n.ID: n}
		r := fixtureRequest("POST", "connection-units/test/compile", "{}")
		s.previewLocalSites(r, nil, nodes, doc, &plan)
		if calls != 1 || (doc["status"] == "failed") != tc.reject || nodes[n.ID].localSite != tc.local {
			t.Fatalf("%+v: calls=%d, preview=%v", tc, calls, doc)
		}
		if tc.reject {
			issues := doc["issues"].([]map[string]any)
			if len(issues) != 1 || issues[0]["block_id"] != "exit" || issues[0]["severity"] != "error" {
				t.Fatal(issues)
			}
		}
		nodes[n.ID] = n
		err := s.confirmLocalSites(r, nil, nodes, nil, &profile)
		if calls != 2 || (err != nil) != tc.reject || nodes[n.ID].localSite != tc.local {
			t.Fatalf("Apply mismatch for %+v: %v", tc, err)
		}
		if !tc.reject {
			copy := cloneMap(in)
			nodes[n.ID].resolveSiteTarget(copy, 2053)
			want := n.Domain + ":443"
			if tc.local {
				want = localSiteTarget
			}
			if realityTargetOf(copy) != want {
				t.Fatalf("%v: %s", tc, realityTargetOf(copy))
			}
		}
	}
}

func TestManagedSiteProxyHeader(t *testing.T) {
	x, n, remote, _, cfg := starterFixture()
	in := sliceAny(cfg["inbounds"])[0].(map[string]any)
	rs := in["streamSettings"].(map[string]any)["realitySettings"].(map[string]any)
	g := &profileGuard{node: remote, meta: n, starter: &x}
	for _, v := range []any{0, float64(0), json.Number("0"), 1, float64(2), "1", false, nil} {
		rs["xVer"] = v
		ok := v == 0 || v == float64(0) || v == json.Number("0")
		if err := g.checkSiteHeaders(cfg); (err == nil) != ok {
			t.Fatalf("starter xver %T(%v): %v", v, v, err)
		}
		if err := validateVLESS(map[string]any{"reality": rs}); (err == nil) != ok {
			t.Fatalf("graph xver %T(%v): %v", v, v, err)
		}
	}
	delete(rs, "xVer")
	rs["xver"] = 1
	g.starter = nil
	if err := g.checkSiteHeaders(cfg); err != nil {
		t.Fatal("unmanaged origin", err)
	}
	g.meta.siteVersion = x.Version
	for _, target := range []string{"127.0.0.1:12053", "other.example.org:443"} {
		setRealityTarget(in, target)
		if err := g.checkSiteHeaders(cfg); err != nil {
			t.Fatal("independent target", target, err)
		}
	}
	for _, target := range []string{n.Domain + ":443", n.Domain + ":8443", localSiteTarget} {
		setRealityTarget(in, target)
		if err := g.checkSiteHeaders(cfg); err == nil || !strings.Contains(err.Error(), "PROXY") {
			t.Fatal("incompatible target accepted", target, err)
		}
	}
	g.live.Inbounds = []remnaInboundRef{{"disabled", "entry-test"}}
	if err := g.checkSiteHeaders(cfg); err != nil {
		t.Fatal("disabled inbound", err)
	}
	g.node.ConfigProfile.ActiveInbounds = g.live.Inbounds
	if err := g.checkSiteHeaders(cfg); err == nil {
		t.Fatal("active inbound with PROXY header accepted")
	}
}

func TestExplicitLocalOriginRequiresLocalSite(t *testing.T) {
	_, n, _, _, cfg := starterFixture()
	n.siteVersion = "v1"
	calls := 0
	s := LocalReality{PostTask: func(r *http.Request, path string, body, out any) int {
		calls++
		p := body.(map[string]any)["payload"].(map[string]any)
		if p["action"] != "flow_check" {
			t.Fatal(p["action"])
		}
		result, _ := json.Marshal(map[string]any{"path": p["path"], "valid": true, "flow_mode": "public", "revision": strings.Repeat("a", 64)})
		*out.(*firewallTask) = firewallTask{ID: "tk_test", Node: n.ID, Kind: "webserver.config", Status: "succeeded", Result: result}
		return 200
	}}
	p := &compiledProfile{Role: "entry", Body: cfg, InboundNodeIDs: map[string][]string{"entry-test": {n.ID}}}
	r := fixtureRequest("POST", "connection-units/test/compile", "{}")
	if err := s.confirmLocalSites(r, nil, map[string]nodeMeta{n.ID: n}, nil, p); err == nil || !strings.Contains(err.Error(), localSiteTarget) || calls != 1 {
		t.Fatalf("public site accepted for loopback target: %v, %d calls", err, calls)
	}
}

func TestSitePortDependencies(t *testing.T) {
	a := siteAddresses{}
	for _, name := range []string{"192.0.2.3", "2001:db8::4", "site.example.org"} {
		a.add(name)
	}
	for _, tc := range []struct {
		raw          string
		local, block bool
	}{
		{`{"realitySettings":{"target":"127.0.0.1:8443"}}`, true, true},
		{`{"realitySettings":{"target":"127.0.0.1:8443"}}`, false, false},
		{`{"dest":"[::1]:8443"}`, true, true},
		{`{"target":"site.example.org:443"}`, true, false},
		{`{"dest":"[2001:0db8::4]:8443"}`, false, true},
		{`{"servers":[{"address":"192.0.2.3","port":"8443"}]}`, false, true},
		{`{"target":"SITE.EXAMPLE.ORG.:8443"}`, false, true},
		{`{"url":"https://site.example.org:8443/index.html"}`, false, true},
		{`{"port":8443,"address":"another.example.org"}`, false, false},
		{`{"port":8443,"address":"[::ffff:192.0.2.3]"}`, false, true},
	} {
		var v any
		if json.Unmarshal([]byte(tc.raw), &v) != nil || a.uses8443(v, tc.local) != tc.block {
			t.Error(tc)
		}
	}
}

func TestSiteTaskConflictLocation(t *testing.T) {
	const prefix = "Nginx port 8443 conflict in "
	const location = "/etc/nginx/conf.d/independent-8443.conf:6"
	n := nodeMeta{ID: "node", Name: "NE-1", Domain: "site.example.org"}
	r := fixtureRequest("POST", "flow-tools/managed-sites/node", "{}")
	task := firewallTask{ID: "tk_test", Node: n.ID, Kind: "webserver.config", Status: "failed"}
	s := LocalReality{PostTask: func(_ *http.Request, _ string, body, out any) int {
		*out.(*firewallTask) = task
		return http.StatusCreated
	}}
	for _, step := range []string{"", "normalize local step 1: ", "normalize public step 2: ", "normalize staged step 3: "} {
		task.ErrorMessage = step + prefix + location
		_, err := s.siteOperation(r, nil, n, "v1", flowSiteState{}, "normalize_public")
		if err == nil || !strings.Contains(err.Error(), location) || !strings.Contains(err.Error(), n.Name) ||
			!strings.Contains(err.Error(), task.ID) || strings.Contains(err.Error(), prefix) {
			t.Errorf("missing localized file and line for %q: %v", step, err)
		}
	}
	for _, msg := range []string{
		prefix + "/etc/nginx/../private/file:6", prefix + "/etc/nginx//other:6",
		prefix + "/etc/other.conf:1", prefix + "/etc/nginx/<html>:6",
		prefix + "/etc/nginx/site.conf:0", prefix + "/etc/nginx/site.conf:-1",
		prefix + location + " proxy_pass https://private", prefix + location + "\nrollback failed",
		"stdout: " + prefix + location, "normalize local step 4: " + prefix + location,
	} {
		task.ErrorMessage = msg
		_, err := s.siteOperation(r, nil, n, "v1", flowSiteState{}, "normalize_public")
		if err == nil || !strings.Contains(err.Error(), "статусом failed") || strings.Contains(err.Error(), "/etc/") {
			t.Errorf("expected a redacted diagnostic for %q, got %v", msg, err)
		}
	}
	task.ErrorMessage = prefix + location
	task.Kind = "ufw.status"
	if err := s.ufwTask(r, nil, cascadeGrant{Node: n.ID}, "status", nil, nil); err == nil || strings.Contains(err.Error(), location) {
		t.Errorf("another task exposed a filename: %v", err)
	}
}

func TestManagedSiteRequiresScopeAndReviewedRevision(t *testing.T) {
	for _, tc := range []struct {
		body          string
		grants, scope bool
		want          int
	}{
		{`{"action":"flow_check"}`, false, true, 403},
		{`{"action":"flow_check"}`, true, false, 404},
		{`{"action":"flow_release"}`, true, true, 400},
		{`{"action":"normalize_public","version":"v1"}`, true, true, 400},
		{`{"action":"flow_check","path":"/tmp/other"}`, true, true, 400},
	} {
		r := fixtureRequest("POST", "flow-tools/managed-sites/node", tc.body)
		r.Header.Set("X-Axottle-Action", "flow-tools")
		w := httptest.NewRecorder()
		s := LocalReality{}
		s.ManagedSite(w, r, func(_ *http.Request, path string, out any) int {
			if path == "/api/v1/auth/me" && tc.grants {
				if json.Unmarshal([]byte(`{"is_admin":true}`), out) != nil {
					t.Fatal("auth")
				}
			} else if path == "/api/v1/nodes/node" && tc.scope {
				out.(*node).ID = "node"
			}
			return 200
		})
		if w.Code != tc.want {
			t.Errorf("%v: HTTP %d", tc, w.Code)
		}
	}
}

func TestManagedPublicSiteTransaction(t *testing.T) {
	db := swedenDB(t)
	fixtureSQL(t, db, `CREATE TABLE core_tcp_relays (LIKE public.core_tcp_relays INCLUDING ALL);
	INSERT INTO decoy_site_deployments(id,template_id,node_id,domain,web_server,deploy_status,metadata_json)
	VALUES('site','inkdown','node-ru5','se.example.org','nginx','deployed','{"active_version":"v1"}')`)
	const id = "node-ru5"
	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("mutation of Remnawave")
		}
		var v any
		switch r.URL.Path {
		case "/api/nodes/remote":
			v = map[string]any{"uuid": "remote", "configProfile": map[string]any{"activeInbounds": []any{}, "activeConfigProfileUuid": "profile"}}
		case "/api/nodes":
			peer := func(id, profile string, disabled bool) any {
				return map[string]any{"uuid": id, "isDisabled": disabled, "isConnected": false, "configProfile": map[string]any{"activeConfigProfileUuid": profile}}
			}
			list := []any{peer("remote", "profile", false)}
			switch mode {
			case "disabled", "offline":
				list = append(list, peer("peer", "historical", mode == "disabled"))
			case "incomplete":
				list = append(list, peer("peer", "missing", false))
			case "drift":
				list[0] = peer("remote", "new", false)
			case "duplicate":
				list = append(list, list[0])
			case "no nodes":
				list = nil
			}
			v = list
		case "/api/config-profiles":
			target := "se.example.org:443"
			if mode == "depends" {
				target = localSiteTarget
			}
			v = map[string]any{"configProfiles": []any{
				map[string]any{"uuid": "profile", "config": map[string]any{"inbounds": []any{map[string]any{"target": target}}}},
				map[string]any{"uuid": "historical", "config": map[string]any{"target": "se.example.org:8443"}},
			}}
			if mode == "missing" {
				v = map[string]any{"configProfiles": []any{}}
			}
		case "/api/hosts":
			port := 443
			if mode == "host" {
				port = 8443
			}
			v = []any{map[string]any{"address": "192.0.2.1", "uuid": "hidden", "port": port, "isHidden": true}}
		default:
			t.Error(r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{"response": v})
	}))
	defer srv.Close()
	fixtureSQL(t, db, `INSERT INTO remnawave_connections(id,name,api_url,api_token_encrypted,project_id) VALUES('conn','local',$1,'fixture','project')`, srv.URL)
	read := func(_ *http.Request, path string, out any) int {
		switch path {
		case "/api/v1/auth/me":
			if json.Unmarshal([]byte(`{"is_admin":true}`), out) != nil {
				t.Fatal("auth")
			}
		case "/api/v1/nodes/" + id:
			out.(*node).ID = id
		default:
			t.Fatal(path)
		}
		return 200
	}
	before, after := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, tc := range []string{"stale", "missing", "host", "depends", "locked", "offline", "incomplete", "drift", "duplicate", "no nodes", "conflict", "disabled", "ok"} {
		mode = tc
		writes := 0
		s := LocalReality{Database: db, PostTask: func(r *http.Request, path string, body, out any) int {
			p := body.(map[string]any)["payload"].(map[string]any)
			if !agenttasks.IsFlowSite(r.Context()) || p["version"] != "v1" {
				t.Fatal("untrusted task")
			}
			a := map[string]any{"path": p["path"], "flow_mode": "staged", "valid": true, "legacy_public": true, "revision": before}
			if p["action"] != "flow_check" {
				if p["action"] != "normalize_public" || p["revision"] != before || p["content"] != nil {
					t.Fatal("unexpected write")
				}
				writes++
				if mode == "conflict" {
					*out.(*firewallTask) = firewallTask{ID: "tk_site", Node: id, Kind: "webserver.config", Status: "failed",
						ErrorMessage: "Nginx port 8443 conflict in /etc/nginx/sites-enabled/second:3"}
					return http.StatusCreated
				}
				a = map[string]any{"path": p["path"], "flow_mode": "public", "valid": true, "applied": true, "revision": after}
			}
			raw, _ := json.Marshal(a)
			*out.(*firewallTask) = firewallTask{ID: "tk_test", Node: id, Kind: "webserver.config", Status: "succeeded", Result: raw}
			return 200
		}}
		rev := before
		if mode == "stale" {
			rev = after
		}
		r := fixtureRequest("POST", "flow-tools/managed-sites/"+id, `{"action":"normalize_public","version":"v1","revision":"`+rev+`"}`)
		r.Header.Set("X-Axottle-Action", "flow-tools")
		w := httptest.NewRecorder()
		if mode == "locked" {
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended('project',84))"); err != nil {
				t.Fatal(err)
			}
			s.ManagedSite(w, r, read)
			tx.Rollback()
		} else {
			s.ManagedSite(w, r, read)
		}
		if mode == "ok" || mode == "disabled" {
			if writes != 1 || w.Code != 200 || !strings.Contains(w.Body.String(), after) {
				t.Fatalf("normalization %d %d %s", writes, w.Code, w.Body)
			}
		} else if mode == "conflict" {
			if writes != 1 || w.Code != 409 || !strings.Contains(w.Body.String(), "/etc/nginx/sites-enabled/second:3") {
				t.Fatalf("missing Nginx diagnostic: %d %d %s", writes, w.Code, w.Body)
			}
		} else if writes != 0 || w.Code != 409 {
			t.Fatalf("unsafe %s: %d %d", mode, writes, w.Code)
		}
	}
}
