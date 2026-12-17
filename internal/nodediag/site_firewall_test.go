package nodediag

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestSitePortRules(t *testing.T) {
	ips := []netip.Addr{netip.MustParseAddr("1.2.3.4"), netip.MustParseAddr("2600::1234")}
	for _, tc := range []struct {
		to, action, from string
		missing          int
	}{
		{"443/tcp", "ALLOW IN", "Anywhere", 1},
		{"443/tcp (v6)", "ALLOW IN", "Anywhere (v6)", 1},
		{"1.2.3.4 443/tcp", "ALLOW IN", "Anywhere", 1},
		{"1.2.3.5 443/tcp", "ALLOW IN", "Anywhere", 2},
		{"443/udp", "ALLOW IN", "Anywhere", 2},
		{"443/tcp", "ALLOW IN", "8.8.8.8", -1},
		{"443", "DENY IN", "Anywhere", -1},
		{"443/tcp", "LIMIT IN", "Anywhere", -1},
		{"440:450/tcp", "ALLOW IN", "Anywhere", -1},
		{"Nginx Full", "ALLOW IN", "Anywhere", -1},
	} {
		u := siteUFW{Enabled: true, Incoming: "deny", Rules: []siteRule{{To: tc.to, From: tc.from, Action: tc.action}}}
		m, ok := u.missing(ips)
		if ok != (tc.missing >= 0) || ok && len(m) != tc.missing {
			t.Errorf("%+v => %v %v", tc, m, ok)
		}
	}
}

func TestManagedSitePublication(t *testing.T) {
	for _, tc := range []struct {
		mode, state string
		writes      int
	}{
		{"new", "verified", 1}, {"retry", "verified", 1}, {"restricted", "firewall_review", 0}, {"drift", "deployment_changed", 0},
		{"other service", "port_in_use", 0}, {"assigned", "flow_owns_node", 0}, {"edited", "config_unrecognized", 0},
		{"local", "port_in_use", 0}, {"manual", "port_in_use", 0}, {"tls_timeout", "external_check_failed", 0},
		{"unconfirmed", "firewall_unconfirmed", 1}, {"already open", "external_check_failed", 0},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			const node = "node"
			const root = "/var/lib/axottle/decoy-sites/test/current"
			const domain = "site.example"
			const ip = "1.2.3.4"
			ips := []netip.Addr{netip.MustParseAddr(ip)}
			var s siteDeployment
			s.Deployment.Node = node
			s.Deployment.Enabled = true
			s.Deployment.Domain = domain
			s.Deployment.Root = root
			m := &s.Deployment.Metadata
			m.Kind = "decoy.install"
			m.Status = "succeeded"
			m.Version = "v1"
			m.NativeIndex = strings.Repeat("a", 64)
			m.LocalTLS = tc.mode == "local"
			s.Validation.SiteFirewall = tc.mode != "manual"
			original := strings.Replace(exampleSite, "/index.html;", "/index.html =404;", 1)
			public, ok := SiteHTTPSConfig(original, domain, root, ips, true, true)
			if !ok {
				t.Fatal("fixture")
			}
			content := public
			if tc.mode == "new" {
				content = original
			}
			if tc.mode == "edited" {
				content += "# changed"
			}
			writes := 0
			read := func(_ *http.Request, path string, out any) int {
				switch v := out.(type) {
				case *flowOccupancy:
					v.Occupancies = map[string][]json.RawMessage{}
					if tc.mode == "assigned" {
						v.Occupancies[node] = []json.RawMessage{json.RawMessage("{}")}
					}
				case *siteDeployment:
					*v = s
					if tc.mode == "drift" {
						v.Deployment.Metadata.Version = "v2"
					}
				default:
					t.Fatalf("unexpected read %s", path)
				}
				return 200
			}
			write := func(_ *http.Request, path string, body, out any) int {
				if path != "/api/v1/nodes/node/agent/tasks" {
					t.Fatal(path)
				}
				b := body.(map[string]any)
				v := out.(*publicationTask)
				v.ID = "job"
				v.Node = node
				v.Kind = b["kind"].(string)
				v.Status = "succeeded"
				q := b["payload"].(map[string]any)
				switch v.Kind {
				case "listener.inspect":
					free := content == original
					name := "nginx"
					if tc.mode == "other service" {
						name = "rw-core"
					}
					v.Result.Targets = []target{{Free: &free, Supported: true, Protocol: "tcp", Port: 443, Sockets: []socket{{Address: ip + ":443", Owners: []owner{{Process: name, PID: 1}}}}}}
				case "webserver.config":
					if q["path"] != siteConfigPath(domain) {
						t.Fatal(q)
					}
					switch q["action"] {
					case "read":
						v.Result.Path = siteConfigPath(domain)
						v.Result.Content = content
						v.Result.Revision = fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
						v.Result.HTTP4 = true
						v.Result.HTTP6 = true
					case "validate", "apply":
						if tc.mode != "new" || q["content"] != public {
							t.Fatal("unexpected nginx edit")
						}
						v.Result.Valid = true
						if q["action"] == "apply" {
							v.Result.Applied = true
							content = public
						}
					default:
						t.Fatal("invalid action")
					}
				case "ufw.status":
					if content == original {
						t.Fatal("firewall before nginx")
					}
					rules := `{"result":{"enabled":true,"default_incoming":"deny","rules":[{"to":"80/tcp","from":"Anywhere","action":"ALLOW IN"}]}}`
					if err := json.Unmarshal([]byte(rules), v); err != nil {
						t.Fatal(err)
					}
					if tc.mode == "restricted" {
						v.Result.Rules = append(v.Result.Rules, siteRule{To: "443/tcp", From: "1.2.3.5", Action: "ALLOW IN"})
					}
					if tc.mode == "already open" || writes > 0 && tc.mode != "unconfirmed" {
						v.Result.Rules = append(v.Result.Rules, siteRule{To: ip + " 443/tcp", From: "Anywhere", Action: "ALLOW IN"})
					}
				case "ufw.apply_rule":
					if q["action"] != "allow_port" || q["protocol"] != "tcp" || q["direction"] != "in" || q["confirmed"] != true || q["destination"] != ip || q["port"] != 443 || content != public {
						t.Fatal(q)
					}
					writes++
					v.Result.Applied = true
				default:
					t.Fatal(v.Kind)
				}
				return 201
			}
			probe := func(context.Context, string, netip.Addr, string) siteResult {
				if writes == 1 {
					return siteResult{HTTP: 200, State: "verified"}
				}
				if tc.mode == "tls_timeout" {
					return siteResult{State: "tls_timeout"}
				}
				return siteResult{State: "connection_error"}
			}
			p := publisher{read: read, post: write}
			got := p.ensureHTTPS(httptest.NewRequest("POST", "/", nil), node, s, m.NativeIndex, ips, probe)
			if got.State != tc.state || writes != tc.writes {
				t.Fatal(got.State, writes)
			}
		})
	}
}
func TestSiteTransportFailure(t *testing.T) {
	for i, want := range []string{"connection_error", "tls_timeout", "read_error"} {
		if got := siteTransportFailure(int32(i), context.DeadlineExceeded); got != want {
			t.Fatal(got)
		}
	}
	if got := siteTransportFailure(1, errors.New("TLS closed")); got != "tls_error" {
		t.Fatal(got)
	}
}
