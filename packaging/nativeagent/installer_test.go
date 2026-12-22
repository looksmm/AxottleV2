package nativeagent

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrationInstallerRequiresExactAgentPin(t *testing.T) {
	const revision = "391911a7c1b0d347cc82393686d273e30e1d4171"
	for _, tc := range []struct{ build, rev, repo string }{
		{"229", revision, "looksmm/axottle"},
		{"229", revision[:39] + "2", "looksmm/AxottleV2"},
		{"230", revision, "looksmm/AxottleV2"},
	} {
		script := Script(tc.build, tc.rev)
		if !strings.Contains(script, "repo=https://github.com/"+tc.repo+"/releases") ||
			!strings.Contains(script, "m['repository']!='"+tc.repo+"'") ||
			!strings.Contains(script, tc.rev) {
			t.Fatal("wrong signed agent origin", tc.build, tc.rev)
		}
	}
}

func TestMigrationRegistration(t *testing.T) {
	script := Script("230", strings.Repeat("a", 40))
	if at := strings.Index(script, MigrationPreflight); at < 0 || at > strings.Index(script, "install -d") {
		t.Fatal("must stop before creating installation directories")
	}
	start, end := strings.Index(script, " python3 - \"$state/state.json\""), strings.Index(script, "\n unset AXE_MIGRATION")
	if start < 0 || end <= start {
		t.Fatal("missing registration check")
	}
	const secret = "axa_test_only_placeholder_not_a_credential"
	const registration = `{"node_id":"n","agent_id":"ag","role":"node","auth_token":"` + secret + `","source_panel":"https://example.test"}`
	const policy = `{"node_id":"n","agent_id":"ag"}`
	for _, tc := range []struct{ file, value, want string }{
		{"", "", ""},
		{"state.json", "", "state.json"},
		{"state.json", "{", "state.json"},
		{"state.json", "[]", "state.json"},
		{"state.json", strings.Replace(registration, secret, "", 1), "Повреждена"},
		{"state.json", strings.Replace(registration, `"n"`, `"x"`, 1), "другой ноды"},
		{"state.json", strings.Replace(registration, `"ag"`, `"x"`, 1), "Регистрация"},
		{"state.json", strings.Replace(registration, "example.test", "other.test", 1), "другой панели"},
		{"source-policy.json", "", "source-policy.json"},
		{"source-policy.json", `{"node_id":"x","agent_id":"ag"}`, "политика"},
		{"agent.env", "AXE_URL=https://other.test", "другой панели"},
		{"agent.env", "", "agent.env"},
		{"current/VERSION", "", "VERSION"},
		{"current/VERSION", "looksmm-000000000000", "Версия"},
	} {
		t.Run(tc.file+"-"+tc.want, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "current"), 0700); err != nil {
				t.Fatal(err)
			}
			files := map[string]string{"state.json": registration, "source-policy.json": policy,
				"agent.env": "AXE_URL=https://example.test\n", "current/VERSION": "looksmm-391911a7c1b0\n"}
			if tc.file != "" {
				files[tc.file] = tc.value
			}
			for name, content := range files {
				if content != "" {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			cmd := exec.Command("bash", "-c", "state=. base=. cfg=.\n"+script[start:end]+"\n")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "AXE_MIGRATION=n ag looksmm-391911a7c1b0 https://example.test")
			out, err := cmd.CombinedOutput()
			s := string(out)
			if (err != nil) != (tc.want != "") || !strings.Contains(s, tc.want) ||
				strings.Contains(s, "Traceback") || strings.Contains(s, secret) {
				t.Fatalf("unexpected migration result: %v %s", err, s)
			}
		})
	}
}

func TestUpdateDriverMirror(t *testing.T) {
	driver := UpdateDriver()
	if strings.Contains(driver, "@SEQUENCE@") || !strings.Contains(driver, "BEGIN PUBLIC KEY") {
		t.Fatal("unbound signer")
	}
	for _, script := range []string{driver, Script("158", strings.Repeat("a", 40))} {
		if !strings.Contains(script, "repo=https://github.com/looksmm/AxottleV2/releases") ||
			!strings.Contains(script, "m['repository']!='looksmm/AxottleV2'") ||
			strings.Contains(script, "@REPOSITORY@") || strings.Contains(script, "looksmm/axottle") {
			t.Fatal("wrong repository for the signed agent")
		}
		cmd := exec.Command("bash", "-n")
		cmd.Stdin = strings.NewReader(script)
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	start, end := strings.Index(driver, "mirror=\"\""), strings.Index(driver, "read_link(){")
	if start < 0 || end <= start {
		t.Fatal("missing fetch")
	}
	for _, tc := range []struct{ origin, mode, expect string }{
		{"https://example.test", "online", "M"},
		{"https://example.test/", "offline", "MG"},
		{"http://example.test", "online", "G"},
		{"https://example.test/other", "online", "G"},
	} {
		if err := os.WriteFile(filepath.Join(dir, "agent.env"), []byte("AXE_URL="+tc.origin+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		pre := `set -eu
mode=--update
bundle=''
tag_request=flow-158
repo=https://github.com/looksmm/AxottleV2/releases
arch=amd64
cfg=$1
network=$2
curl(){
 case "${!#}" in
 https://example.test/install/agent-releases/flow-158/amd64/fork-manifest.json) printf M; test "$network" = online ;;
 https://github.com/looksmm/AxottleV2/releases/download/flow-158/fork-manifest.json) printf G ;;
 *) exit 88 ;;
 esac
}
`
		cmd := exec.Command("bash", "-c", pre+driver[start:end]+"\nfetch \"$repo/download/$tag_request/fork-manifest.json\" out\n", "test", dir, tc.mode)
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != tc.expect {
			t.Fatalf("mirror %v %s", err, out)
		}
	}
}

func TestServePinnedInstaller(t *testing.T) {
	rev := strings.Repeat("a", 40)
	for _, tc := range []struct {
		method, build, commit string
		code                  int
	}{{"GET", "35", rev, 200}, {"HEAD", "35", rev, 200}, {"POST", "35", rev, 405}, {"GET", "dev", rev, 503}, {"GET", "35", "unknown", 503}} {
		w := httptest.NewRecorder()
		Serve(w, httptest.NewRequest(tc.method, "/install/looksmm-agent.sh", nil), tc.build, tc.commit)
		if w.Code != tc.code {
			t.Fatal(tc, w.Code)
		}
		b := w.Body.String()
		if tc.method == "GET" && tc.code == 200 && (!strings.Contains(b, "BEGIN PUBLIC KEY") || !strings.Contains(b, rev) || strings.Contains(b, "@SEQUENCE@")) {
			t.Fatal("unbound source release")
		}
		if tc.method == "HEAD" && b != "" {
			t.Fatal("unexpected response body")
		}
	}
}
