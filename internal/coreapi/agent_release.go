package coreapi

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/looksmm/AxottleV2/packaging/fork"
)

var sourceLabel = regexp.MustCompile("^source-[0-9a-f]{12}$")

type agentRelease struct {
	version string
	// Serve exactly the verified bytes, even if a deployment replaces the
	// directory while this process is running. At most two binaries are kept.
	files map[string][]byte
}

func readReleaseFile(path string, limit int64) ([]byte, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > limit {
		return nil, errors.New("invalid agent release file")
	}
	data := make([]byte, info.Size())
	if _, err := io.ReadFull(file, data); err != nil {
		return nil, err
	}
	return data, nil
}

func loadAgentRelease(dir, label, publicKey string) (*agentRelease, error) {
	if !sourceLabel.MatchString(label) {
		return nil, nil
	}
	manifest, err := readReleaseFile(filepath.Join(dir, "SHA256SUMS"), 16384)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sig, err := readReleaseFile(filepath.Join(dir, "SHA256SUMS.sig"), 1024)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode([]byte(publicKey))
	if block == nil {
		return nil, errors.New("invalid agent release key")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*rsa.PublicKey)
	sum := sha256.Sum256(manifest)
	if !ok || rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig) != nil {
		return nil, errors.New("invalid agent release signature")
	}
	release := &agentRelease{version: label, files: map[string][]byte{"SHA256SUMS": manifest, "SHA256SUMS.sig": sig}}
	for _, arch := range []string{"amd64", "arm64"} {
		name := "axottle-" + label + "-agent-linux-" + arch
		checksum := ""
		for _, line := range strings.Split(string(manifest), "\n") {
			digest, file, ok := strings.Cut(line, "  ")
			if ok && file == name {
				if checksum != "" || len(digest) != 64 {
					return nil, errors.New("invalid agent checksum entry")
				}
				checksum = digest
			}
		}
		if checksum == "" {
			continue
		}
		data, err := readReleaseFile(filepath.Join(dir, name), 64<<20)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != checksum {
			return nil, fmt.Errorf("agent checksum mismatch for %s", arch)
		}
		release.files[name] = data
	}
	if len(release.files) == 2 {
		return nil, nil
	}
	return release, nil
}

func (s *Server) availableAgent(arch string) string {
	if s.agentRelease != nil && s.agentRelease.files["axottle-"+s.agentRelease.version+"-agent-linux-"+arch] != nil {
		return s.agentRelease.version
	}
	return ""
}

func (s *Server) agentAsset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("asset")
	if s.agentRelease == nil || r.PathValue("version") != s.agentRelease.version {
		http.NotFound(w, r)
		return
	}
	data := s.agentRelease.files[name]
	if data == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}

func agentReleaseAt(dataDir, label string) (*agentRelease, error) {
	return loadAgentRelease(filepath.Join(dataDir, "agent-releases", label), label, fork.PublicKey)
}
