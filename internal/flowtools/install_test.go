package flowtools

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/looksmm/AxottleV2-sdk/version"
	"github.com/looksmm/AxottleV2/internal/releasechannel"
)

func testArchive(t *testing.T, m releaseManifest, kind byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(name string, data []byte, kind byte) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(data)), Typeflag: kind}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	label := strings.TrimSuffix(m.Linux[runtime.GOARCH].Archive, ".tar.gz")
	add("BUILD.txt", []byte(label+"\n"+repositoryURL+"\nSource commit "+m.Commit+"\n"), tar.TypeReg)
	elf := make([]byte, 20)
	copy(elf, "\x7fELF\x02\x01")
	elf[18] = map[string]byte{"amd64": 62, "arm64": 183}[runtime.GOARCH]
	if kind != tar.TypeReg {
		elf = nil
	}
	add("axottle", elf, kind)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestManagedArchiveUpgrade(t *testing.T) {
	oldMode, oldBuild, oldVersion, oldCommit := distribution, Build, version.Version, version.Commit
	oldURL, oldClient, oldKey, oldSocket := releaseChannelURL, http.DefaultClient, releasechannel.PublicKey, updateSocket
	defer func() {
		distribution, Build, version.Version, version.Commit = oldMode, oldBuild, oldVersion, oldCommit
		releaseChannelURL, http.DefaultClient, releasechannel.PublicKey, updateSocket = oldURL, oldClient, oldKey, oldSocket
		checks.when = time.Time{}
	}()
	distribution, Build, version.Version, version.Commit = "archive-v1", "27", "1.22.0", strings.Repeat("c", 40)
	checks.when = time.Time{}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	releasechannel.PublicKey = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub}))
	sign := func(b []byte) []byte {
		digest := sha256.Sum256(b)
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		return sig
	}
	m := releaseManifest{Repository: Repository, Version: "1.23.0", Sequence: 28, Commit: strings.Repeat("a", 40), Base: version.Compatibility(), Purpose: "AxottleV2-release-v1", CoreUpdateFrom: 27}
	asset := releaseAsset{Archive: "AxottleV2-1.23.0-linux-" + runtime.GOARCH + ".tar.gz"}
	m.Linux = map[string]releaseAsset{runtime.GOARCH: asset}
	data := testArchive(t, m, tar.TypeReg)
	asset.Size = int64(len(data))
	asset.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
	m.Linux[runtime.GOARCH] = asset
	raw, _ := json.Marshal(m)
	sig, archiveSig := sign(raw), sign(data)
	var broken atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest/download/fork-manifest.json":
			w.Write(raw)
		case "/releases/download/v1.23.0/fork-manifest.sig":
			w.Write(sig)
		case "/releases/download/v1.23.0/" + asset.Archive + ".sig":
			if broken.Load() == 1 {
				w.Write(sig)
			} else {
				w.Write(archiveSig)
			}
		case "/releases/download/v1.23.0/" + asset.Archive:
			w.Write(data)
			if broken.Load() == 2 {
				w.Write([]byte("X"))
			}
		default:
			t.Errorf("unknown request: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	http.DefaultClient, releaseChannelURL = server.Client(), server.URL
	dir := t.TempDir()
	for _, mode := range []int32{1, 2, 0} {
		broken.Store(mode)
		want := requestFor(m)
		if mode == 0 {
			want.Commit = strings.Repeat("f", 40)
		}
		if _, err := stageRelease(context.Background(), want, dir); !errors.Is(err, errInvalidManifest) {
			t.Fatal(mode, err)
		}
	}
	if _, err := extractCore(bytes.NewReader(testArchive(t, m, tar.TypeSymlink)), m, dir); err == nil {
		t.Fatal("accepted symlink")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatal(entries)
	}

	// Simulate systemd's Accept=yes and an installer that outlives the POST.
	short, err := os.MkdirTemp("/tmp", "axottle-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(short)
	updateSocket = filepath.Join(short, "update.sock")
	ln, err := net.Listen("unix", updateSocket)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(updateSocket, 0600); err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	proceed := make(chan struct{})
	done := make(chan struct{}, 1)
	defer func() { ln.Close(); close(proceed); workers.Wait() }()
	workers.Add(1)
	go func() {
		defer workers.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer conn.Close()
				install := func(req updateRequest) error {
					<-proceed
					file, err := stageRelease(context.Background(), req, dir)
					if err != nil {
						return err
					}
					return os.Rename(file, filepath.Join(dir, "installed"))
				}
				if err := handleUpdate(conn, dir, install); err != nil {
					t.Error(err)
				}
				if _, err := os.Stat(filepath.Join(dir, "installed")); err == nil {
					select {
					case done <- struct{}{}:
					default:
					}
				}
			}()
		}
	}()
	call := func(method, path, body string, code int) string {
		t.Helper()
		req := httptest.NewRequest(method, "https://panel.test/api/v1/panel/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		PanelRoute(w, req, func(_ *http.Request, _ string, u any) int { u.(*session).Admin = true; return 200 })
		if w.Code != code {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	if body := call("POST", "check", "{}", 200); !strings.Contains(body, `"can_apply":true`) || strings.Contains(body, "manual") {
		t.Fatal(body)
	}
	if body := call("GET", "upgrade/status", "", 200); !strings.Contains(body, `"can_trigger":true`) || !strings.Contains(body, `"target_version":"1.23.0"`) {
		t.Fatal(body)
	}
	for _, body := range []string{"{}", `{"target_version":"1.22.0"}`, `{"target_version":"1.23.0","url":"other"}`, `{"target_version":"flow-28"}`} {
		call("POST", "upgrade", body, 409)
	}
	post := `{"target_version":"1.23.0"}`
	call("POST", "upgrade", post, 202)
	call("POST", "upgrade", post, 409)
	if body := call("GET", "upgrade/status", "", 200); !strings.Contains(body, `"status":"running"`) {
		t.Fatal(body)
	}
	select {
	case proceed <- struct{}{}:
	case <-time.After(5 * time.Second):
		t.Fatal("install did not start")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("install did not complete")
	}
	job, err := readJob(dir)
	if err != nil || job.Status != "succeeded" || job.Target != m.Version {
		t.Fatal(job, err)
	}
}

func TestCoreRollback(t *testing.T) {
	for _, fail := range []bool{false, true} {
		dir := t.TempDir()
		current, file := filepath.Join(dir, "current"), filepath.Join(dir, "new")
		os.WriteFile(current, []byte("old"), 0755)
		os.WriteFile(file, []byte("new"), 0755)
		read := func(path string) string {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		restored := false
		err := switchCore(current, file, func() error {
			if read(current) != "new" || read(current+".previous") != "old" {
				t.Fatal("missing binary")
			}
			if fail {
				return errors.New("unhealthy")
			}
			return nil
		}, func() error { restored = read(current) == "old"; return nil })
		if restored != fail || (err != nil) != fail || (!fail && read(current) != "new") {
			t.Fatal("rollback", restored, fail, err)
		}
	}
}

func TestCoreHealthRequiresNativeVersionAndCommit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			fmt.Fprint(w, `{"status":"ok","component":"axottle","product_version":"1.22.0","native_engine":true}`)
			return
		}
		fmt.Fprint(w, `{"build":{"commit":"expected"}}`)
	}))
	defer server.Close()
	for _, tc := range []struct {
		version, commit string
		ok              bool
	}{{"1.22.0", "expected", true}, {"1.22.0", "other", false}, {"1.21.0", "expected", false}} {
		if (checkHealth(context.Background(), server.URL, tc.version, tc.commit) == nil) != tc.ok {
			t.Fatal(tc)
		}
	}
}
