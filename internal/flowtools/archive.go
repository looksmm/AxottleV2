package flowtools

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/looksmm/AxottleV2/internal/releasechannel"
)

type releaseAsset struct {
	Archive string `json:"archive"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
}

func newerVersion(next, current string) bool {
	if !publicVersion(next) || !publicVersion(current) {
		return false
	}
	old := strings.Split(current, ".")
	for i, part := range strings.Split(next, ".") {
		a, _ := strconv.Atoi(part)
		b, _ := strconv.Atoi(old[i])
		if a != b {
			return a > b
		}
	}
	return false
}

// A signed release must explicitly allow a Core-only replacement from
// this build. A release requiring a separate migration stays manual.
func (m releaseManifest) installable() bool {
	a := m.Linux[runtime.GOARCH]
	return m.CoreUpdateFrom > 0 && m.CoreUpdateFrom <= installedBuild() &&
		m.Sequence > installedBuild() && newerVersion(m.Version, installedLabel()) &&
		a.Archive == "AxottleV2-"+m.Version+"-linux-"+runtime.GOARCH+".tar.gz" &&
		a.Size > 0 && a.Size <= 128<<20 && len(a.SHA256) == 64 && strings.Trim(a.SHA256, "0123456789abcdef") == ""
}

// The privileged process obtains its own copy of the signed manifest. The
// request is only a comparison value. No path, URL or command comes from Core.
func stageRelease(ctx context.Context, want updateRequest, dir string) (string, error) {
	m, err := getLatest(ctx)
	if err != nil {
		return "", err
	}
	if !m.installable() || requestFor(m) != want {
		return "", errInvalidManifest
	}
	asset := m.Linux[runtime.GOARCH]
	url := releaseChannelURL + "/releases/download/v" + m.Version + "/" + asset.Archive
	signature, err := fetchSmall(ctx, url+".sig", 1024)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Request.URL.Scheme != "https" {
		return "", fmt.Errorf("release download failed (%d)", res.StatusCode)
	}
	archive, err := os.CreateTemp("", "axottle-*.tar.gz")
	if err != nil {
		return "", err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	digest := sha256.New()
	n, err := io.Copy(io.MultiWriter(archive, digest), io.LimitReader(res.Body, asset.Size+1))
	if err != nil {
		return "", err
	}
	if n != asset.Size || hex.EncodeToString(digest.Sum(nil)) != asset.SHA256 ||
		!validSignature([]byte(releasechannel.PublicKey), digest.Sum(nil), signature) {
		return "", errInvalidManifest
	}
	if _, err = archive.Seek(0, 0); err != nil {
		return "", err
	}
	return extractCore(archive, m, dir)
}

// Never extract an archive path. Write only the regular Core executable
// into a fresh root-owned file on the same filesystem as the live binary.
func extractCore(src io.Reader, m releaseManifest, dir string) (result string, err error) {
	stream, err := gzip.NewReader(src)
	if err != nil {
		return "", err
	}
	defer stream.Close()
	tr := tar.NewReader(io.LimitReader(stream, 512<<20))
	file, err := os.CreateTemp(dir, ".axottle-candidate-*")
	if err != nil {
		return "", err
	}
	defer func() {
		file.Close()
		if result == "" {
			os.Remove(file.Name())
		}
	}()
	build, core := false, false
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return "", e
		}
		switch h.Name {
		case "BUILD.txt":
			if build || h.Typeflag != tar.TypeReg || h.Size > 4096 {
				return "", errInvalidManifest
			}
			data, e := io.ReadAll(tr)
			label := strings.TrimSuffix(m.Linux[runtime.GOARCH].Archive, ".tar.gz")
			if e != nil || !strings.HasPrefix(string(data), label+"\n"+repositoryURL+"\nSource commit "+m.Commit+"\n") {
				return "", errInvalidManifest
			}
			build = true
		case "axottle":
			if core || h.Typeflag != tar.TypeReg || h.Size < 20 || h.Size > 192<<20 || h.Mode&0111 == 0 {
				return "", errInvalidManifest
			}
			if _, err = io.CopyN(file, tr, h.Size); err != nil {
				return "", err
			}
			var header [20]byte
			machine := map[string]byte{"amd64": 62, "arm64": 183}[runtime.GOARCH]
			if _, err = file.ReadAt(header[:], 0); err != nil || machine == 0 || string(header[:6]) != "\x7fELF\x02\x01" || header[18] != machine || header[19] != 0 {
				return "", errInvalidManifest
			}
			core = true
		}
	}
	if !build || !core {
		return "", errInvalidManifest
	}
	if err = file.Chmod(0755); err != nil {
		return "", err
	}
	if err = file.Sync(); err != nil {
		return "", err
	}
	if err = file.Close(); err != nil {
		return "", err
	}
	return file.Name(), nil
}
