package nativeagent

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2/internal/releasechannel"
	"github.com/looksmm/AxottleV2/packaging/fork"
)

// SSHBundle returns a reader for a verified release. The cache is private to
// this Core build, contains no invitations, and can hold only two architectures.
func SSHBundle(build, revision string) func(context.Context, string) (io.Reader, error) {
	repository := releasechannel.AgentRepository(build, revision)
	return bundleSource(build, revision, fork.PublicKey, func(ctx context.Context, path string, limit int64) ([]byte, error) {
		return download(ctx, repository, path, limit)
	})
}

type fetchFile func(context.Context, string, int64) ([]byte, error)

func bundleSource(build, revision, public string, fetch fetchFile) func(context.Context, string) (io.Reader, error) {
	script := Script(build, revision)
	type entry struct {
		mu   sync.Mutex
		data []byte
	}
	cache := map[string]*entry{"amd64": {}, "arm64": {}}
	return func(ctx context.Context, arch string) (io.Reader, error) {
		c := cache[arch]
		if script == "" || c == nil {
			return nil, errors.New("Нет подписанной сборки агента для этой платформы.")
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if c.data == nil {
			ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
			defer cancel()
			data, err := buildArchive(ctx, build, revision, arch, public, script, fetch)
			if err != nil {
				return nil, err
			}
			c.data = data
		}
		return bytes.NewReader(c.data), nil
	}
}

func download(ctx context.Context, repository, path string, limit int64) ([]byte, error) {
	client := http.Client{Timeout: 80 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 4 || r.URL.Scheme != "https" || r.URL.User != nil {
			return http.ErrUseLastResponse
		}
		switch r.URL.Host {
		case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
			return nil
		}
		return http.ErrUseLastResponse
	}}
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://github.com/"+repository+"/releases/download/"+path, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Axottle-Core")
		resp, err := client.Do(req)
		if err == nil {
			var data []byte
			if resp.StatusCode == http.StatusOK && resp.ContentLength <= limit {
				data, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
			}
			resp.Body.Close()
			if err == nil && len(data) > 0 && int64(len(data)) <= limit {
				return data, nil
			}
			if resp.StatusCode >= 300 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
				break
			}
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, errors.New("release download failed")
}

func buildArchive(ctx context.Context, build, revision, arch, public, script string, fetch fetchFile) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	add := func(name string, b []byte) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(b))}); err != nil {
			return err
		}
		_, err := tw.Write(b)
		return err
	}
	if err := add("install.sh", []byte(script)); err != nil {
		return nil, err
	}
	get := func(name string, limit int64) ([]byte, error) {
		b, err := fetch(ctx, "flow-"+build+"/"+name, limit)
		if err != nil || len(b) == 0 || int64(len(b)) > limit {
			return nil, fmt.Errorf("Core не смог загрузить %s для flow-%s. Проверьте доступ панели к GitHub Releases.", name, build)
		}
		return b, add(name, b)
	}
	raw, err := get("fork-manifest.json", 65536)
	if err != nil {
		return nil, err
	}
	sig, err := get("fork-manifest.sig", 4096)
	if err != nil {
		return nil, err
	}
	var m struct {
		Repository, Commit string
		Sequence           int
		Agent              map[string]string `json:"native_agent"`
	}
	if !signed(public, raw, sig) || json.Unmarshal(raw, &m) != nil || m.Repository != releasechannel.AgentRepository(build, revision) || strconv.Itoa(m.Sequence) != build || m.Commit != revision || m.Agent["version"] != "looksmm-"+revision[:12] {
		return nil, errors.New("Core отклонил подпись или версию манифеста агента. Установка остановлена.")
	}
	for _, file := range []struct {
		name, key string
		limit     int64
	}{
		{"looksmm-agent-linux-" + arch, arch, 64 << 20},
		{"looksmm-node-tools.sh", "tools", 2 << 20},
	} {
		b, err := get(file.name, file.limit)
		if err != nil {
			return nil, err
		}
		if fmt.Sprintf("%x", sha256.Sum256(b)) != m.Agent[file.key] {
			return nil, fmt.Errorf("Core отклонил %s. Контрольная сумма SHA-256 не совпадает с манифестом.", file.name)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func signed(public string, data, sig []byte) bool {
	block, _ := pem.Decode([]byte(public))
	if block == nil {
		return false
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	key, ok := parsed.(*rsa.PublicKey)
	digest := sha256.Sum256(data)
	return err == nil && ok && rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig) == nil
}
