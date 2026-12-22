package flowtools

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/looksmm/AxottleV2-sdk/version"
	"github.com/looksmm/AxottleV2/internal/releasechannel"
)

const Repository = releasechannel.Repository
const repositoryURL = releasechannel.URL
const devUpdateReason = "Автоматические обновления отключены для сборки AxottleV2 dev."

var statePath = "/var/lib/axottlev2/status.json"
var requestPath = "/run/axottlev2/request"

var releaseChannelURL = repositoryURL
var releaseKeyPath = "/usr/local/lib/axottlev2/release.pub"

// The signed archive supports release discovery without a privileged updater.
// Never adopt a request queue or a channel journal from a previous installation.
var distribution string

func archiveRelease() bool { return distribution == "archive-v1" }

var errInvalidManifest = errors.New("release manifest verification failed")
var errPendingUpdate = errors.New("a different release is already queued")

type channelState struct {
	Version string          `json:"version,omitempty"`
	Latest  int             `json:"latest"`
	Status  string          `json:"status"`
	Base    string          `json:"base"`
	Checked time.Time       `json:"-"`
	Release releaseManifest `json:"-"`
}

func diskState() (channelState, error) {
	f, err := os.Open(statePath)
	if err != nil {
		return channelState{}, err
	}
	defer f.Close()
	var s channelState
	if err = json.NewDecoder(io.LimitReader(f, 8192)).Decode(&s); err != nil {
		return s, err
	}
	if s.Base != version.Compatibility() || s.Latest < 1 || s.Latest > 999999 {
		return s, errors.New("incompatible fork channel")
	}
	info, err := f.Stat()
	if err == nil {
		s.Checked = info.ModTime().UTC()
	}
	return s, err
}

func tag(n int) string    { return "flow-" + strconv.Itoa(n) }
func installedBuild() int { n, _ := strconv.Atoi(Build); return n }

// Only numeric sequences are queued and compared. The public label comes
// from this binary or the verified release manifest, never from a client.
func publicVersion(v string) bool { return !strings.HasPrefix(v, "v") && stableAgent.MatchString(v) }
func installedLabel() string {
	if installedBuild() <= 0 {
		return "dev"
	}
	if publicVersion(version.Current()) {
		return version.Current()
	}
	return tag(installedBuild())
}
func (s channelState) label() string {
	if s.Latest == installedBuild() && s.Latest > 0 {
		return installedLabel()
	}
	if publicVersion(s.Version) {
		return s.Version
	}
	return tag(s.Latest)
}
func (s channelState) notesURL() string {
	v := s.label()
	if publicVersion(v) {
		v = "v" + v
	}
	return repositoryURL + "/releases/tag/" + v
}

func versionInfo(s channelState) map[string]any {
	installed := installedBuild()
	stamped := installed > 0
	currentVersion := installedLabel()
	available := stamped && s.Latest > installed && s.Status != "offline"
	manual := archiveRelease() && (!updaterPresent() || (available && !s.Release.installable()))
	current := map[string]any{"stamped": stamped, "current_version": currentVersion,
		"update_available": available, "can_apply": available && s.Status == "available" && !manual}
	info := map[string]any{
		"build":   map[string]string{"release": "axottle@" + currentVersion, "commit": version.Commit, "dist": runtime.GOOS + "-" + runtime.GOARCH},
		"current": current,
	}
	if manual {
		current["install_mode"] = "manual"
	}
	if !stamped {
		current["blocked_reason"] = devUpdateReason
		return info
	}
	if s.Latest == 0 {
		if !archiveRelease() {
			current["blocked_reason"] = "Состояние канала обновлений недоступно."
		}
		return info
	}
	latest := s.label()
	current["latest_version"] = latest
	current["latest"] = map[string]any{"version": latest, "type": "regular", "channel": "stable", "notes": s.notesURL()}
	if s.Status == "offline" {
		current["blocked_reason"] = "GitHub недоступен. Повторите проверку позже."
	}
	info["last_check"] = map[string]any{"status": s.Status, "created_at": s.Checked, "current_version": currentVersion, "latest_version": latest, "update_available": available}
	return info
}

// Release metadata always comes from the fixed repository.
func fetchSmall(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Request.URL.Scheme != "https" {
		return nil, errors.New("release unavailable")
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if int64(len(b)) > limit {
		return nil, errors.New("release metadata too large")
	}
	return b, err
}

type releaseManifest struct {
	Version          string `json:"version,omitempty"`
	Repository, Base string
	Sequence         int
	Purpose, Commit  string
	CoreUpdateFrom   int                     `json:"core_update_from,omitempty"`
	Linux            map[string]releaseAsset `json:"linux,omitempty"`
}

func getLatest(ctx context.Context) (releaseManifest, error) {
	raw, err := fetchSmall(ctx, releaseChannelURL+"/releases/latest/download/fork-manifest.json", 8192)
	if err != nil {
		return releaseManifest{}, err
	}
	var m releaseManifest
	if json.Unmarshal(raw, &m) != nil || m.Repository != Repository || m.Base != version.Compatibility() || m.Sequence < 1 || m.Sequence > 999999 {
		return releaseManifest{}, errInvalidManifest
	}
	ref := tag(m.Sequence)
	if archiveRelease() {
		if !publicVersion(m.Version) || m.Purpose != "AxottleV2-release-v1" ||
			m.Sequence < installedBuild() || len(m.Commit) != 40 || strings.Trim(m.Commit, "0123456789abcdef") != "" ||
			(m.Sequence == installedBuild() && (m.Version != installedLabel() || m.Commit != version.CurrentCommit())) ||
			(m.Sequence > installedBuild() && m.Version == installedLabel()) {
			return releaseManifest{}, errInvalidManifest
		}
		ref = "v" + m.Version
	}
	sig, err := fetchSmall(ctx, releaseChannelURL+"/releases/download/"+ref+"/fork-manifest.sig", 1024)
	if err != nil {
		return releaseManifest{}, err
	}
	pub := []byte(releasechannel.PublicKey)
	if !archiveRelease() {
		pub, err = os.ReadFile(releaseKeyPath)
		if err != nil {
			return releaseManifest{}, err
		}
	}
	h := sha256.Sum256(raw)
	if !validSignature(pub, h[:], sig) || (m.Version != "" && !publicVersion(m.Version)) {
		return releaseManifest{}, errInvalidManifest
	}
	return m, nil
}

func validSignature(pub, digest, sig []byte) bool {
	block, _ := pem.Decode(pub)
	if block == nil {
		return false
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	k, ok := key.(*rsa.PublicKey)
	return err == nil && ok && rsa.VerifyPKCS1v15(k, crypto.SHA256, digest, sig) == nil
}

var checks struct {
	sync.Mutex
	when     time.Time
	manifest releaseManifest
	err      error
}

func checkedState(r *http.Request, s channelState, refresh bool) (channelState, error) {
	// Public version reads can use the on-disk signed state while a manual check is in flight.
	if refresh {
		checks.Lock()
	} else if !checks.TryLock() {
		return s, nil
	}
	defer checks.Unlock()
	if refresh && time.Since(checks.when) > 15*time.Second {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		checks.manifest, checks.err = getLatest(ctx)
		checks.when = time.Now().UTC()
	}
	if checks.when.After(s.Checked) {
		if checks.err != nil {
			if refresh {
				return s, checks.err
			}
			return s, nil
		}
		if s.Status != "updating" {
			s.Release = checks.manifest
			s.Latest = checks.manifest.Sequence
			s.Version = checks.manifest.Version
			s.Checked = checks.when
			if s.Latest > installedBuild() {
				s.Status = "available"
			} else {
				s.Status = "current"
			}
		}
	}
	return s, nil
}

func nativeWrite(r *http.Request) bool {
	if origin := r.Header.Get("Origin"); origin != "" {
		return origin == r.URL.Scheme+"://"+r.Host
	}
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return typ == "application/json" || r.Header.Get("X-Axottle-Action") == "flow-tools" || r.Header.Get("Sec-Fetch-Site") == "same-origin"
}
func readOnlyJSON(r *http.Request, w http.ResponseWriter, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(&struct{}{}) == io.EOF
}

// The channel can advance while systemd is still waiting for a previous
// request. Only the numeric value in that request identifies the queued build.
func pendingBuild() (int, error) {
	info, err := os.Lstat(requestPath)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16 {
		return 0, errPendingUpdate
	}
	data, err := os.ReadFile(requestPath)
	if err != nil {
		return 0, err
	}
	text := strings.TrimSpace(string(data))
	n, err := strconv.Atoi(text)
	if err != nil || n < 1 || n > 999999 || strconv.Itoa(n) != text {
		return 0, errPendingUpdate
	}
	return n, nil
}

// Publish the target atomically before systemd observes the request path.
func queueUpdate(target int) error {
	f, err := os.CreateTemp(filepath.Dir(requestPath), ".request-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(strconv.Itoa(target))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	err = os.Link(f.Name(), requestPath)
	if os.IsExist(err) {
		queued, readErr := pendingBuild()
		if readErr != nil {
			return readErr
		}
		if queued != target {
			return errPendingUpdate
		}
		return nil
	}
	return err
}
func nativeStatus(s channelState) map[string]any {
	status, phase := "", ""
	target := s.label()
	pending, err := pendingBuild()
	if err != nil {
		return map[string]any{"status": "unavailable", "can_trigger": false, "code": "queue_unavailable",
			"blocked_reason": "Не удалось определить версию в очереди обновлений."}
	}
	switch {
	case pending > 0:
		status, phase = "running", "queued"
		if pending != s.Latest {
			target = tag(pending)
		}
	case s.Status == "updating":
		status, phase = "running", "running"
	case s.Status == "rolled_back" || s.Status == "failed":
		status, phase = "failed", "failed"
	case s.Status == "current" && s.Latest == installedBuild():
		status, phase = "succeeded", "done"
	}
	return map[string]any{"status": status, "phase": phase, "can_trigger": status == "" && s.Status == "available" && s.Latest > installedBuild(), "target_version": target, "updated_at": s.Checked}
}
func PanelRoute(w http.ResponseWriter, r *http.Request, read Reader) bool {
	var method string
	switch r.URL.Path {
	case "/api/v1/panel/version", "/api/v1/panel/upgrade/status":
		method = "GET"
	case "/api/v1/panel/upgrade", "/api/v1/panel/check":
		method = "POST"
	case "/api/v1/panel/update-config":
		method = "GET, PUT"
	default:
		return false
	}
	if r.Method != method && !(method == "GET, PUT" && (r.Method == "GET" || r.Method == "PUT")) {
		w.Header().Set("Allow", method)
		w.WriteHeader(405)
		return true
	}
	if r.URL.Path != "/api/v1/panel/version" {
		if code := authorize(r, read, ""); code != 200 {
			w.WriteHeader(code)
			return true
		}
	}
	if r.Method != "GET" && !nativeWrite(r) {
		w.WriteHeader(403)
		return true
	}
	if strings.HasSuffix(r.URL.Path, "/update-config") {
		config := map[string]any{"mode": "github", "github_owner": releasechannel.Owner, "github_repo": releasechannel.Name, "github_asset_prefix": "", "channel": "stable", "poll_minutes": 15}
		if r.Method == "PUT" {
			var v struct{ Channel string }
			if !readOnlyJSON(r, w, &v) || v.Channel != "stable" {
				response(w, 400, map[string]string{"error": "Канал закреплён за " + Repository + "."})
				return true
			}
		}
		response(w, 200, map[string]any{"config": config, "source_unpinned": false, "has_token": false, "beta_available": false})
		return true
	}
	// A source build must never read a previous installation's release state,
	// check a remote channel or enqueue an update on the host.
	if installedBuild() <= 0 {
		switch r.URL.Path {
		case "/api/v1/panel/version":
			response(w, http.StatusOK, versionInfo(channelState{}))
		case "/api/v1/panel/upgrade/status":
			response(w, http.StatusOK, map[string]any{"status": "unavailable", "phase": "", "can_trigger": false, "blocked_reason": devUpdateReason})
		default:
			response(w, http.StatusConflict, map[string]string{"code": "development_build", "error": devUpdateReason})
		}
		return true
	}
	var s channelState
	var err error
	if !archiveRelease() {
		s, err = diskState()
	}
	if err != nil {
		if r.URL.Path == "/api/v1/panel/version" {
			// The running binary carries its build number independently of the updater.
			response(w, http.StatusOK, versionInfo(channelState{}))
		} else if r.URL.Path == "/api/v1/panel/upgrade/status" && os.IsNotExist(err) {
			response(w, http.StatusOK, map[string]any{"status": "unavailable", "phase": "", "can_trigger": false, "blocked_reason": "Служба обновлений ещё не подключена."})
		} else {
			response(w, http.StatusServiceUnavailable, map[string]string{"code": "channel_state_unavailable", "error": "Не удалось прочитать состояние канала обновлений."})
		}
		return true
	}
	if r.URL.Path == "/api/v1/panel/upgrade/status" {
		s, _ = checkedState(r, s, false)
		if archiveRelease() {
			response(w, 200, archiveStatus(s))
		} else {
			response(w, 200, nativeStatus(s))
		}
		return true
	}
	s, err = checkedState(r, s, r.URL.Path == "/api/v1/panel/check")
	if err != nil {
		if errors.Is(err, errInvalidManifest) {
			response(w, 422, map[string]string{"code": "invalid_manifest", "error": "Манифест релиза отклонён."})
		} else {
			response(w, 502, map[string]string{"code": "channel_unavailable", "error": "Канал обновлений недоступен."})
		}
		return true
	}
	if r.URL.Path == "/api/v1/panel/upgrade" {
		var v struct {
			Target string `json:"target_version"`
		}
		if !readOnlyJSON(r, w, &v) || (v.Target != "" && v.Target != s.label() && v.Target != tag(s.Latest)) || installedBuild() <= 0 || s.Latest <= installedBuild() || s.Status != "available" {
			response(w, 409, map[string]string{"error": "Проверьте доступную версию форка."})
			return true
		}
		target := s.label()
		if archiveRelease() {
			if v.Target != target || !s.Release.installable() || !updaterPresent() {
				response(w, 409, map[string]string{"code": "manual_install", "error": "Для установки требуется служба обновлений и совместимый выпуск."})
				return true
			}
			reply, err := callUpdater(requestFor(s.Release))
			if err != nil {
				response(w, 503, map[string]string{"error": "Служба обновлений недоступна."})
			} else if reply.Status != "running" || reply.Target != target {
				response(w, 409, map[string]string{"error": "Проверьте доступную версию и состояние установки."})
			} else {
				response(w, 202, reply)
			}
			return true
		}
		if err := queueUpdate(s.Latest); errors.Is(err, errPendingUpdate) {
			response(w, http.StatusConflict, map[string]string{"code": "queue_changed", "error": "Состояние очереди изменилось. Обновите сведения об установке."})
			return true
		} else if err != nil {
			w.WriteHeader(503)
			return true
		}
		response(w, 202, map[string]string{"status": "running", "target_version": target})
		return true
	}
	response(w, 200, versionInfo(s))
	return true
}
