// Package geoassets manages pinned client-side routing data. It never writes
// to the node's asset directory or to the server's outbound configuration.
package geoassets

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const repo = "runetfreedom/russia-v2ray-rules-dat"
const maxSize = 128 << 20

type File struct {
	Name   string   `json:"name"`
	URL    string   `json:"url"`
	Size   int64    `json:"size"`
	SHA256 string   `json:"sha256"`
	Codes  []string `json:"codes"`
}
type Release struct {
	Tag       string    `json:"tag"`
	Published time.Time `json:"published"`
	Verified  time.Time `json:"verified"`
	Site      File      `json:"site"`
	IP        File      `json:"ip"`
}

var versionPattern = regexp.MustCompile(`^[0-9]{12}$`)
var codePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._!-]{0,99}$`)
var checksumPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var badData = errors.New("не удалось разобрать список групп .dat")

// Both GeoSiteList and GeoIPList use a repeated length-delimited field 1.
// Read just country_code (field 1) of each entry. Skip domain and CIDR bodies
// without keeping the lists, potentially millions of entries, in memory.
func codesFrom(r io.Reader) ([]string, error) {
	b := bufio.NewReaderSize(r, 64<<10)
	var out []string
	for {
		tag, err := b.ReadByte()
		if err == io.EOF && len(out) > 0 {
			break
		}
		if err != nil || tag != 10 || len(out) >= 10000 {
			return nil, badData
		}
		length, err := binary.ReadUvarint(b)
		if err != nil || length < 3 || length > maxSize {
			return nil, badData
		}
		n, err := b.ReadByte()
		if err != nil || n != 10 {
			return nil, badData
		}
		size, err := b.ReadByte()
		if err != nil || size == 0 || size > 100 || uint64(size)+2 > length {
			return nil, badData
		}
		code := make([]byte, size)
		if _, err = io.ReadFull(b, code); err != nil {
			return nil, badData
		}
		name := strings.ToLower(string(code))
		if !codePattern.MatchString(name) {
			return nil, badData
		}
		out = append(out, name)
		if _, err = b.Discard(int(length) - int(size) - 2); err != nil {
			return nil, badData
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

type manifest struct {
	Tag        string    `json:"tag_name"`
	Published  time.Time `json:"published_at"`
	Draft      bool      `json:"draft"`
	Prerelease bool      `json:"prerelease"`
	Assets     []struct {
		Name   string `json:"name"`
		Size   int64  `json:"size"`
		URL    string `json:"browser_download_url"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

func (m manifest) file(name string) (File, error) {
	path := "https://github.com/" + repo + "/releases/download/" + m.Tag + "/" + name
	for _, a := range m.Assets {
		if a.Name != name {
			continue
		}
		sum, ok := strings.CutPrefix(a.Digest, "sha256:")
		if a.URL != path || a.Size <= 0 || a.Size > maxSize || !ok || !checksumPattern.MatchString(sum) {
			break
		}
		return File{Name: name, Size: a.Size, URL: path, SHA256: sum}, nil
	}
	return File{}, fmt.Errorf("%s отсутствует или у файла нет проверяемой контрольной суммы", name)
}

var upstream = &http.Client{Timeout: 70 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
	u := req.URL
	if len(via) > 4 || u.Scheme != "https" || u.User != nil || !slices.Contains([]string{"github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com"}, u.Host) {
		return errors.New("unexpected release redirect")
	}
	return nil
}}

func fetch(ctx context.Context, path string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", path, nil)
	if err != nil {
		return nil, errors.New("ошибка адреса источника")
	}
	req.Header.Set("User-Agent", "Axottle-GeoAssets")
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := upstream.Do(req)
	if err != nil {
		return nil, errors.New("не удалось связаться с GitHub")
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("GitHub вернул HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}
func (f *File) verify(reader io.Reader) error {
	sum := sha256.New()
	limited := &io.LimitedReader{R: reader, N: f.Size + 1}
	codes, err := codesFrom(io.TeeReader(limited, sum))
	if err != nil {
		return fmt.Errorf("%s — %w", f.Name, err)
	}
	if limited.N != 1 || hex.EncodeToString(sum.Sum(nil)) != f.SHA256 {
		return fmt.Errorf("%s — размер или SHA-256 не совпадает с релизом", f.Name)
	}
	f.Codes = codes
	return nil
}

var checked struct {
	sync.Mutex
	recent []*Release
}

func cached(tag string) *Release {
	checked.Lock()
	defer checked.Unlock()
	for _, rel := range checked.recent {
		if rel.Tag == tag {
			return rel
		}
	}
	return nil
}

var checking = make(chan struct{}, 1)

// Release metadata can become visible before GitHub attaches the files.
// A pinned request is strict. Automatic selection considers complete public
// releases only, without retrying a failed checksum against a different tag.
func selectRelease(in []manifest, tag string) (*Release, error) {
	var best *Release
	for _, m := range in {
		if m.Draft || m.Prerelease || m.Published.IsZero() || !versionPattern.MatchString(m.Tag) || tag != "" && m.Tag != tag || best != nil && m.Tag <= best.Tag {
			continue
		}
		site, e := m.file("geosite.dat")
		if e != nil {
			if tag != "" {
				return nil, e
			}
			continue
		}
		ip, e := m.file("geoip.dat")
		if e != nil {
			if tag != "" {
				return nil, e
			}
			continue
		}
		best = &Release{Tag: m.Tag, Published: m.Published, Site: site, IP: ip}
	}
	if best == nil {
		return nil, errors.New("У выбранных релизов нет полной пары geosite.dat и geoip.dat с контрольными суммами. Укажите версию вручную.")
	}
	return best, nil
}

func Check(ctx context.Context, tag string) (*Release, error) {
	suffix := "?per_page=6"
	if tag != "" {
		if !versionPattern.MatchString(tag) {
			return nil, errors.New("укажите 12 цифр версии Runet Freedom")
		}
		suffix = "/tags/" + tag
	}
	select {
	case checking <- struct{}{}:
		defer func() { <-checking }()
	default:
		return nil, errors.New("проверка баз уже выполняется, повторите позже")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	raw, err := fetch(ctx, "https://api.github.com/repos/"+repo+"/releases"+suffix)
	if err != nil {
		return nil, err
	}
	var candidates []manifest
	dec := json.NewDecoder(io.LimitReader(raw, 2<<20))
	if tag != "" {
		var pin manifest
		err = dec.Decode(&pin)
		candidates = []manifest{pin}
	} else {
		err = dec.Decode(&candidates)
	}
	raw.Close()
	if err != nil {
		return nil, errors.New("GitHub вернул некорректные данные релиза")
	}
	rel, err := selectRelease(candidates, tag)
	if err != nil {
		return nil, err
	}
	for _, f := range []*File{&rel.IP, &rel.Site} {
		body, err := fetch(ctx, f.URL)
		if err != nil {
			return nil, err
		}
		err = f.verify(body)
		body.Close()
		if err != nil {
			return nil, err
		}
	}
	rel.Verified = time.Now().UTC()
	checked.Lock()
	checked.recent = slices.DeleteFunc(checked.recent, func(r *Release) bool { return r.Tag == rel.Tag })
	checked.recent = append([]*Release{rel}, checked.recent[:min(len(checked.recent), 7)]...)
	checked.Unlock()
	return rel, nil
}
