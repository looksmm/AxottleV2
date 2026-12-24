package flowtools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/looksmm/AxottleV2-sdk/agenttasks"
	"github.com/looksmm/AxottleV2/internal/sitehealth"
)

func starterFixture() (firstEntry, nodeMeta, remnaNode, remnaConfigProfile, map[string]any) {
	n := remnaNode{UUID: "remote"}
	n.ConfigProfile.ActiveConfigProfileUUID = "old"
	n.ConfigProfile.ActiveInbounds = []remnaInboundRef{{"in", "Shadowsocks_12345"}}
	old := remnaConfigProfile{UUID: "old", Name: "Primary config", Inbounds: n.ConfigProfile.ActiveInbounds, Config: map[string]any{"inbounds": []any{map[string]any{"tag": "Shadowsocks_12345", "port": 1234, "protocol": "shadowsocks", "settings": map[string]any{"clients": []any{}}}}}}
	meta := nodeMeta{ID: "node", Name: "entry", IP: "8.8.8.8", Domain: "site.example.com", RemnawaveNodeID: n.UUID}
	x := firstEntry{Node: n.UUID, Profile: "old", Inbound: "in", Version: "v1", Site: flowSiteState{Mode: "public", Revision: strings.Repeat("a", 64)}}
	x.Hash = x.starterHash(n, old)
	in := map[string]any{"tag": "entry-test", "port": 443, "protocol": "vless", "streamSettings": map[string]any{"network": "xhttp", "security": "reality", "realitySettings": map[string]any{"target": localSiteTarget, "serverNames": []any{meta.Domain}}}}
	return x, meta, n, old, map[string]any{"inbounds": []any{in}}
}

func TestWizardStarterSafety(t *testing.T) {
	for _, mode := range []string{"normal", "manual", "password", "clients", "different port", "second inbound", "disabled host", "squad", "missing memberships", "drift"} {
		t.Run(mode, func(t *testing.T) {
			x, meta, n, p, _ := starterFixture()
			if x.Hash == "" {
				t.Fatal("not recognized")
			}
			hosts := []any{}
			inbounds := []any{}
			in := sliceAny(p.Config["inbounds"])[0].(map[string]any)
			settings := in["settings"].(map[string]any)
			switch mode {
			case "manual":
				p.Name = "manual"
			case "password":
				settings["password"] = "set"
			case "clients":
				settings["clients"] = []any{map[string]any{}}
			case "different port":
				in["port"] = 1235
			case "second inbound":
				n.ConfigProfile.ActiveInbounds = append(n.ConfigProfile.ActiveInbounds, remnaInboundRef{"other", "other"})
			case "disabled host":
				hosts = append(hosts, map[string]any{"isDisabled": true, "inbound": map[string]any{"configProfileInboundUuid": "in"}})
			case "squad":
				inbounds = append(inbounds, map[string]any{"uuid": "in"})
			case "missing memberships":
				inbounds = nil
			case "drift":
				p.Config["routing"] = map[string]any{}
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("remote mutation")
				}
				var v any
				switch r.URL.Path {
				case "/api/config-profiles/old":
					v = p
				case "/api/hosts":
					v = hosts
				case "/api/internal-squads":
					v = map[string]any{"internalSquads": []any{map[string]any{"uuid": "sq", "inbounds": inbounds}}}
				default:
					t.Error(r.URL.Path)
				}
				json.NewEncoder(w).Encode(map[string]any{"response": v})
			}))
			defer srv.Close()
			rw := &remnawaveClient{base: srv.URL, http: srv.Client()}
			_, err := x.verify(t.Context(), rw, n, meta)
			if (err == nil) != (mode == "normal") {
				t.Fatalf("unexpected verification %v", err)
			}
		})
	}
}

func TestFlowSiteApply(t *testing.T) {
	for _, scenario := range []string{"ok", "refused", "drift", "stage failed", "tls", "tls-free", "tls-occupied", "site 400", "site delayed", "site drift", "site 400 journal", "site drift journal"} {
		t.Run(scenario, func(t *testing.T) {
			mode, journal := strings.CutSuffix(scenario, " journal")
			x, meta, n, old, config := starterFixture()
			x.Digest = strings.Repeat("a", 64)
			port := 443
			if strings.HasPrefix(mode, "tls") {
				p := readPalette(t, swedenFixture(), "compiled")
				in := cloneMap(sliceAny(p.Profiles[0].Body["inbounds"])[0])
				meta.Domain = "se.example.org"
				if mode == "tls-free" || mode == "tls-occupied" {
					x.Site = flowSiteState{}
					port = 9443
					in["port"] = port
				}
				in["tag"] = "entry-test"
				ensureEntryInboundCredentials(in, nil)
				x.Direct = directSignature(in, meta)
				if !x.Direct.present() {
					t.Fatal("empty signature")
				}
				config["inbounds"] = []any{in}
			}
			g := &profileGuard{node: n, starter: &x, meta: meta}
			var steps []string
			var patched, created bool
			var probes int
			fresh := remnaConfigProfile{UUID: "fresh", Name: "axottle-entry-test", Inbounds: []remnaInboundRef{{"new", "entry-test"}}, Config: config}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var v any
				switch r.Method + " " + r.URL.Path {
				case "GET /api/nodes/remote":
					v = n
				case "GET /api/config-profiles/old":
					v = old
				case "GET /api/internal-squads":
					v = map[string]any{"internalSquads": []any{}}
				case "GET /api/hosts":
					v = []any{}
					if mode == "drift" && created {
						v = []any{map[string]any{"inbound": map[string]any{"configProfileInboundUuid": "in"}}}
					}
				case "POST /api/config-profiles":
					created = true
					v = fresh
				case "GET /api/config-profiles/fresh":
					if mode == "site drift" {
						fresh.Config = map[string]any{"manual": true}
					}
					v = fresh
				case "PATCH /api/nodes":
					var body struct {
						ConfigProfile struct {
							ActiveConfigProfileUUID string
							ActiveInbounds          []string
						}
					}
					if json.NewDecoder(r.Body).Decode(&body) != nil {
						t.Error("invalid node request")
					}
					if mode == "site 400" && body.ConfigProfile.ActiveConfigProfileUUID == "old" && fmt.Sprint(body.ConfigProfile.ActiveInbounds) == "[in]" {
						patched = false
						n.ConfigProfile.ActiveConfigProfileUUID = "old"
						n.ConfigProfile.ActiveInbounds = old.Inbounds
						v = n
						break
					}
					if body.ConfigProfile.ActiveConfigProfileUUID != "fresh" || fmt.Sprint(body.ConfigProfile.ActiveInbounds) != "[new]" {
						t.Error("wrong patch")
					}
					if mode == "refused" {
						w.WriteHeader(409)
						return
					}
					patched = true
					n.ConfigProfile.ActiveConfigProfileUUID = "fresh"
					n.ConfigProfile.ActiveInbounds = []remnaInboundRef{{"new", "entry-test"}}
					v = n
				default:
					t.Error("unexpected request", r.Method, r.URL.Path)
				}
				json.NewEncoder(w).Encode(map[string]any{"response": v})
			}))
			defer srv.Close()
			rw := &remnawaveClient{base: srv.URL, http: srv.Client()}
			if journal {
				db := engineFixture(t, "core_flow_apply_operations")
				fixtureSQL(t, db, `ALTER TABLE core_flow_apply_operations ADD COLUMN IF NOT EXISTS confirmed_profiles jsonb NOT NULL DEFAULT '{}'::jsonb`)
				if _, _, err := recordApplyIntent(t.Context(), db, "project", "flow", "plan", "rev", "draft", "{}"); err != nil {
					t.Fatal(err)
				}
				rw.journal = &profileJournal{db, "project", "conn", "flow", "plan"}
				g.pending = true
			}
			var s LocalReality
			s.checkSite = func(_ context.Context, target sitehealth.Target) error {
				if !patched || target.Host != meta.Domain || target.IP != meta.IP || target.Digest != x.Digest || port != 443 {
					t.Fatal("wrong publication or premature probe", target)
				}
				probes++
				if mode == "site 400" || mode == "site drift" || mode == "site delayed" && probes == 1 {
					return errors.New("HTTP 400")
				}
				return nil
			}
			s.PostTask = func(r *http.Request, path string, body, out any) int {
				req := body.(map[string]any)
				kind := req["kind"].(string)
				var v any
				if kind == "ufw.management.apply" {
					if mode == "site 400" || mode == "site drift" || port == 443 && probes == 0 {
						t.Fatal("cleanup before confirmed HTTPS")
					}
					if !patched || !agenttasks.IsFlowSite(r.Context()) || req["payload"].(map[string]any)["cleanup_starter"] != true {
						t.Fatal("cleanup before verified binding")
					}
					v = map[string]any{"removed": []string{"1234/tcp"}}
				} else if kind == "listener.inspect" {
					owners := []any{}
					if patched {
						owners = append(owners, map[string]any{"process": "xray"})
					}
					v = map[string]any{"targets": []any{map[string]any{"port": port, "protocol": "tcp", "supported": true, "free": !patched && mode != "tls-occupied", "owners": owners}}}
				} else {
					if kind != "webserver.config" || !agenttasks.IsFlowSite(r.Context()) {
						t.Fatal("wrong task")
					}
					payload := req["payload"].(map[string]any)
					action := stringVal(payload["action"])
					steps = append(steps, action)
					if action == "flow_stage" && mode == "stage failed" {
						return 500
					}
					state := "staged"
					if action == "flow_release" || action == "flow_check" {
						state = "local"
					}
					v = map[string]any{"revision": strings.Repeat("b", 64), "flow_mode": state, "valid": true, "applied": true, "path": payload["path"]}
				}
				raw, _ := json.Marshal(v)
				*out.(*firewallTask) = firewallTask{ID: "tk_test", Node: "node", Kind: kind, Status: "succeeded", Result: raw}
				return 200
			}
			req := httptest.NewRequest("POST", "/apply", nil)
			_, e := s.saveEntryProfile(req, nil, rw, g, "axottle-entry-test", config, "entry-test")
			success := mode == "ok" || mode == "site delayed" || mode == "tls-free"
			if success != (e == nil) || patched != (success || mode == "site drift") {
				t.Fatalf("err %v patched %v", e, patched)
			}
			want := map[string]string{"ok": "[flow_stage flow_release]", "refused": "[flow_stage flow_release flow_check flow_restore]", "drift": "[flow_stage]", "stage failed": "[flow_stage]"}
			want["tls"], want["tls-free"], want["tls-occupied"] = "[]", "[]", "[]"
			want["site 400"], want["site delayed"], want["site drift"] = want["refused"], want["ok"], want["ok"]
			if mode == "tls" && (created || !strings.Contains(e.Error(), "TCP/443")) {
				t.Fatal("unguarded site handoff", e)
			}
			if mode == "site 400" && (probes != 3 || !strings.Contains(e.Error(), "HTTP 400")) {
				t.Fatal("failed site was not confirmed", e)
			}
			if journal {
				proof, err := rw.journal.lookup(t.Context(), meta.ID, n)
				if err != nil || (proof.Profile == "fresh") != patched {
					t.Fatal("journal and actual binding disagree", proof, err, e)
				}
			}
			if fmt.Sprint(steps) != want[mode] {
				t.Fatalf("%v %v", steps, e)
			}
			if mode == "stage failed" && created {
				t.Fatal("premature profile creation")
			}
		})
	}
}

func TestFirstExitActiveInboundSet(t *testing.T) {
	for _, mode := range []string{"reordered", "missing", "extra", "replaced"} {
		t.Run(mode, func(t *testing.T) {
			x, meta, n, old, _ := starterFixture()
			x.Transit = true
			g := &profileGuard{node: n, starter: &x, meta: meta}
			// Remnawave returns profile order, independent of the UUID order.
			refs := []remnaInboundRef{{"z", "exit-direct"}, {"a", "exit-client"}}
			config := map[string]any{"inbounds": []any{
				map[string]any{"tag": refs[0].Tag, "protocol": "vless", "port": 2053},
				map[string]any{"tag": refs[1].Tag, "protocol": "vless", "port": 12053},
			}}
			next := remnaConfigProfile{UUID: "fresh", Name: "axottle-exit-test", Config: config, Inbounds: refs}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var v any
				switch r.Method + " " + r.URL.Path {
				case "GET /api/nodes/remote":
					v = n
				case "GET /api/config-profiles/old":
					v = old
				case "GET /api/internal-squads":
					v = map[string]any{"internalSquads": []any{}}
				case "GET /api/hosts":
					v = []any{}
				case "POST /api/config-profiles":
					v = next
				case "PATCH /api/nodes":
					var body struct {
						ConfigProfile struct{ ActiveInbounds []string }
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.ConfigProfile.ActiveInbounds) != 2 {
						t.Error("expected both inbounds")
					}
					n.ConfigProfile.ActiveConfigProfileUUID = next.UUID
					n.ConfigProfile.ActiveInbounds = append([]remnaInboundRef(nil), refs...)
					switch mode {
					case "missing":
						n.ConfigProfile.ActiveInbounds = refs[:1]
					case "extra":
						n.ConfigProfile.ActiveInbounds = append(n.ConfigProfile.ActiveInbounds, remnaInboundRef{"b", "other"})
					case "replaced":
						n.ConfigProfile.ActiveInbounds[0].UUID = "b"
					}
					v = n
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"response": v})
			}))
			defer srv.Close()
			rw := &remnawaveClient{base: srv.URL, http: srv.Client()}
			got, err := rw.saveBoundProfile(t.Context(), g, next.Name, config)
			if mode == "reordered" {
				if err != nil || got.UUID != next.UUID || g.starter != nil || !sameBinding(g.node, n) {
					t.Fatalf("valid first binding was not confirmed: %v", err)
				}
			} else if err == nil || g.starter == nil {
				t.Fatal("accepted a different active inbound set")
			}
		})
	}
}

func TestFlowReapplyKeepsSite(t *testing.T) {
	_, meta, _, _, config := starterFixture()
	next := cloneMap(config)
	in := sliceAny(next["inbounds"])[0].(map[string]any)
	setRealityTarget(in, meta.Domain+":443")
	if !ownSiteEntry(in, meta) {
		t.Fatal("own site")
	}
	merged, _, e := mergeEntryWithPing(config, next, meta.Domain, "entry-test", 443, "1", false)
	if e != nil {
		t.Fatal(e)
	}
	ins := sliceAny(merged["inbounds"])
	if len(ins) != 1 || realityTargetOf(cloneMap(ins[0])) != localSiteTarget {
		t.Fatal("lost loopback destination")
	}
}

func TestWizardEntryAfterReserveRegistration(t *testing.T) {
	db := engineFixture(t, "nodes agents agent_enrollment_tokens node_install_recipes decoy_site_deployments flow_generated_resources")
	fixtureSQL(t, db, `INSERT INTO nodes(id,project_id,name,ip,domain,status,management_mode,remnawave_node_id,connection_id,node_port,config_profile_uuid)
 VALUES('n','project','Entry','192.0.2.1','n.example.org','active','axottle_managed','remote','conn',3000,'primary');
 INSERT INTO agents(id,node_id,auth_token_hash) VALUES('a','n','hash');
 INSERT INTO agent_enrollment_tokens(id,node_id,project_id,token_hash,token_prefix,used_by_agent,expires_at) VALUES('orig','n','project','hash','token','a',now());
 INSERT INTO node_install_recipes(id,node_id,mode,status,finished_at,params) VALUES
 ('orig','n','native_ssh','success',now()-interval '1 minute','{"ip":"192.0.2.1","connection_id":"conn","node_port":3000,"remnawave_attach_mode":"create_new","deferred_registration":true}'),
 ('reg','n','register_standby','success',now(),'{"ip":"192.0.2.1","connection_id":"conn","node_port":3000,"remnawave_attach_mode":"create_new","deferred_registration":false,"registration_agent_id":"a","active_inbounds":["local"],"config_profile_uuid":"primary"}')`)
	n := nodeMeta{ID: "n", Domain: "n.example.org", IP: "192.0.2.1", RemnawaveNodeID: "remote"}
	x, c, err := wizardEntry(t.Context(), db, "project", n)
	if err != nil || x.Profile != "primary" || x.Inbound != "local" || c != "conn" {
		t.Fatalf("wrong registration %+v %q %v", x, c, err)
	}
	fixtureSQL(t, db, `UPDATE node_install_recipes SET params=params-'registration_agent_id' WHERE id='reg'`)
	if _, _, err = wizardEntry(t.Context(), db, "project", n); err == nil {
		t.Fatal("unconfirmed second registration accepted")
	}
}

func TestPlanExistingSiteMode(t *testing.T) {
	db := swedenDB(t)
	_, _, remote, _, cfg := starterFixture()
	const id = "node-ru5"
	remote.ConfigProfile.ActiveConfigProfileUUID = "managed"
	remote.ConfigProfile.ActiveInbounds = []remnaInboundRef{{"one", "entry-test"}}
	profile := remnaConfigProfile{UUID: "managed", Name: "axottle-entry-test", Config: cfg, Inbounds: remote.ConfigProfile.ActiveInbounds}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("mutation during preview")
		}
		var v any
		switch r.URL.Path {
		case "/api/nodes/remote":
			v = remote
		case "/api/config-profiles/managed":
			v = profile
		default:
			t.Error(r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{"response": v})
	}))
	defer srv.Close()
	fixtureSQL(t, db, `INSERT INTO remnawave_connections(id,name,api_url,api_token_encrypted,project_id) VALUES('conn','local',$1,'fixture','project')`, srv.URL)
	fixtureSQL(t, db, `INSERT INTO connection_bundles(id,name,project_id,active_version_id) VALUES('owner','Existing','project','ver');
 INSERT INTO flow_generated_resources(id,bundle_id,version_id,resource_type,resource_id,ownership,metadata_json) VALUES('r','owner','ver','remnawave_config_profile','managed','managed_by_flow_builder','{"node_id":"node-ru5","connection_id":"conn"}');
 INSERT INTO decoy_site_deployments(id,template_id,node_id,domain,deploy_status,metadata_json) VALUES('site','inkdown','node-ru5','se.example.org','deployed','{"active_version":"v1"}')`)
	s := LocalReality{Database: db}
	for _, tc := range []struct {
		flow, method, mode, target, want string
		port, checks                     int
	}{
		{"owner", "POST", "local", "se.example.org:8443", localSiteTarget, 443, 1},
		{"second", "POST", "staged", "se.example.org:443", localSiteTarget, 9443, 1},
		{"second", "POST", "public", "se.example.org:8443", "se.example.org:443", 9443, 1},
		{"second", "POST", "local", "other.example.org:443", "other.example.org:443", 9443, 0},
		{"second", "POST", "local", "127.0.0.1:14333", "127.0.0.1:14333", 9443, 0},
		{"second", "GET", "local", "se.example.org:443", "se.example.org:443", 9443, 0},
		{"second", "POST", "invalid", "se.example.org:443", "", 9443, 1},
	} {
		nodes, err := loadProjectNodes(t.Context(), db, "project")
		if err != nil {
			t.Fatal(err)
		}
		checks := 0
		s.PostTask = func(r *http.Request, path string, body, out any) int {
			checks++
			task := body.(map[string]any)
			payload := task["payload"].(map[string]any)
			if path != "/api/v1/nodes/"+id+"/agent/tasks" || !agenttasks.IsFlowSite(r.Context()) || task["kind"] != "webserver.config" || payload["action"] != "flow_check" || payload["version"] != "v1" {
				t.Fatal("wrong preview task")
			}
			raw, _ := json.Marshal(map[string]any{"path": payload["path"], "revision": strings.Repeat("a", 64), "flow_mode": tc.mode, "valid": true})
			*out.(*firewallTask) = firewallTask{ID: "tk_test", Node: id, Kind: "webserver.config", Status: "succeeded", Result: raw}
			return 200
		}
		in, _ := buildEntryInbound("entry-next", map[string]any{"transport": "xhttp", "security": "reality", "advanced": map[string]any{"port": tc.port}}, nodes[id], "")
		setRealityTarget(in, tc.target)
		p := compiledPlanDoc{BundleID: tc.flow, Profiles: []compiledProfile{{Role: "entry", NodeIDs: []string{id}, InboundNodeIDs: map[string][]string{"entry-next": {id}}, Body: map[string]any{"inbounds": []any{in}}}}}
		doc := map[string]any{"status": "compiled"}
		s.planBindings(fixtureRequest(tc.method, "connection-units/"+tc.flow+"/compile", "{}"), nil, "project", nodes, doc, &p)
		if checks != tc.checks || len(p.FirstEntries) != 0 || (doc["status"] == "failed") != (tc.mode == "invalid") {
			t.Fatalf("%v: %d checks, %v", tc, checks, doc)
		}
		if tc.mode == "invalid" {
			continue
		}
		rows := plannedEntries(&p, nodes)
		if len(rows) != 1 || rows[0].Target != tc.want || realityTargetOf(in) != tc.target {
			t.Fatalf("%v: preview=%+v", tc, rows)
		}
	}
}
