package nativeagent

import (
	"archive/tar"
	"bytes"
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
	"io"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSSHBundle(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pub := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	rev := strings.Repeat("a", 40)
	files := map[string][]byte{"looksmm-agent-linux-amd64": []byte("amd64\x00\n"), "looksmm-agent-linux-arm64": []byte("arm64"), "looksmm-node-tools.sh": []byte("tools")}
	digest := func(name string) string { return fmt.Sprintf("%x", sha256.Sum256(files[name])) }
	raw, _ := json.Marshal(map[string]any{"sequence": 146, "commit": rev, "repository": "looksmm/AxottleV2", "native_agent": map[string]string{
		"version": "looksmm-" + rev[:12], "amd64": digest("looksmm-agent-linux-amd64"), "arm64": digest("looksmm-agent-linux-arm64"), "tools": digest("looksmm-node-tools.sh")}})
	hash := sha256.Sum256(raw)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
	if err != nil {
		t.Fatal(err)
	}
	files["fork-manifest.json"], files["fork-manifest.sig"] = raw, sig
	var calls atomic.Int32
	fetch := func(ctx context.Context, path string, limit int64) ([]byte, error) {
		calls.Add(1)
		name, ok := strings.CutPrefix(path, "flow-146/")
		if !ok || files[name] == nil {
			return nil, errors.New("private upstream error")
		}
		return files[name], nil
	}
	src := bundleSource("146", rev, pub, fetch)
	if _, err := src(t.Context(), "../../other"); err == nil || calls.Load() != 0 {
		t.Fatal("untrusted path")
	}
	for _, arch := range []string{"amd64", "amd64", "arm64", "arm64"} {
		reader, err := src(t.Context(), arch)
		if err != nil {
			t.Fatal(err)
		}
		tr := tar.NewReader(reader)
		for _, want := range []string{"install.sh", "fork-manifest.json", "fork-manifest.sig", "looksmm-agent-linux-" + arch, "looksmm-node-tools.sh"} {
			h, err := tr.Next()
			if err != nil || h.Name != want || h.Mode != 0600 || h.Typeflag != tar.TypeReg {
				t.Fatal(h, err)
			}
			data, err := io.ReadAll(tr)
			expected := files[want]
			if want == "install.sh" {
				expected = []byte(Script("146", rev))
			}
			if err != nil || !bytes.Equal(expected, data) {
				t.Fatal(want)
			}
		}
		if _, err = tr.Next(); err != io.EOF {
			t.Fatal("unexpected file")
		}
	}
	if calls.Load() != 8 {
		t.Fatal("cache missed", calls.Load())
	}
	mirror := releaseFiles("146", src)
	for _, arch := range []string{"amd64", "arm64"} {
		for _, name := range []string{"looksmm-agent-linux-" + arch, "looksmm-node-tools.sh", "fork-manifest.json", "fork-manifest.sig"} {
			url := ReleasePath + "flow-146/" + arch + "/" + name
			w := httptest.NewRecorder()
			mirror.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
			if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), files[name]) {
				t.Fatal("altered file", name)
			}
			w = httptest.NewRecorder()
			mirror.ServeHTTP(w, httptest.NewRequest("HEAD", url, nil))
			if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
				t.Fatal("invalid headers")
			}
		}
	}
	for _, path := range []string{"flow-146/amd64/install.sh", "flow-145/amd64/fork-manifest.json", "flow-146/arm64/looksmm-agent-linux-amd64", "flow-146/amd64/../fork-manifest.sig", "flow-146/other/fork-manifest.json", "flow-146/amd64/fork-manifest.json?tag=x"} {
		w := httptest.NewRecorder()
		mirror.ServeHTTP(w, httptest.NewRequest("GET", ReleasePath+path, nil))
		if w.Code != 404 {
			t.Fatal(path)
		}
	}
	if calls.Load() != 8 {
		t.Fatal("unexpected mirror fetch")
	}
	bad := releaseFiles("146", bundleSource("146", rev, "bad key", fetch))
	w := httptest.NewRecorder()
	bad.ServeHTTP(w, httptest.NewRequest("GET", ReleasePath+"flow-146/amd64/fork-manifest.json", nil))
	if w.Code != 503 || bytes.Contains(w.Body.Bytes(), raw) {
		t.Fatal("exposed unsigned content")
	}
	for _, name := range []string{"fork-manifest.sig", "fork-manifest.json", "looksmm-agent-linux-amd64", "looksmm-node-tools.sh"} {
		src := bundleSource("146", rev, pub, fetch)
		saved := files[name]
		files[name] = []byte("tampered")
		if r, err := src(t.Context(), "amd64"); r != nil || err == nil {
			t.Fatal("accepted", name)
		}
		files[name] = saved
		if _, err := src(t.Context(), "amd64"); err != nil {
			t.Fatal("cached invalid data", err)
		}
	}
	if _, err := bundleSource("146", strings.Repeat("b", 40), pub, fetch)(t.Context(), "amd64"); err == nil {
		t.Fatal("unmatched commit")
	}
	if _, err := bundleSource("146", rev, "bad key", fetch)(t.Context(), "amd64"); err == nil {
		t.Fatal("invalid public key")
	}
	// A valid signature for the other repository is insufficient, even when
	// the release sequence, commit, version and file hashes all match.
	const legacy = "391911a7c1b0d347cc82393686d273e30e1d4171"
	for _, repo := range []string{"looksmm/AxottleV2", "looksmm/axottle"} {
		manifest, err := json.Marshal(map[string]any{"sequence": 229, "commit": legacy, "repository": repo,
			"native_agent": map[string]string{"version": "looksmm-" + legacy[:12], "amd64": digest("looksmm-agent-linux-amd64"), "tools": digest("looksmm-node-tools.sh")}})
		if err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256(manifest)
		signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
		if err != nil {
			t.Fatal(err)
		}
		files["fork-manifest.json"], files["fork-manifest.sig"] = manifest, signature
		load := bundleSource("229", legacy, pub, func(ctx context.Context, path string, limit int64) ([]byte, error) {
			return fetch(ctx, strings.Replace(path, "flow-229/", "flow-146/", 1), limit)
		})
		if _, err = load(t.Context(), "amd64"); (err == nil) != (repo == "looksmm/axottle") {
			t.Fatalf("unexpected migration verification for %s: %v", repo, err)
		}
	}
	delete(files, "fork-manifest.json")
	if _, err := bundleSource("146", rev, pub, fetch)(t.Context(), "amd64"); err == nil || strings.Contains(err.Error(), "private") || !strings.Contains(err.Error(), "fork-manifest.json") {
		t.Fatal(err)
	}
}
