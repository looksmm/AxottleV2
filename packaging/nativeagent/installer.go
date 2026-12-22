// Package nativeagent serves the stable fork's node installer.
package nativeagent

import (
	_ "embed"
	"net/http"
	"regexp"
	"strings"

	"github.com/looksmm/AxottleV2/internal/releasechannel"
	"github.com/looksmm/AxottleV2/packaging/fork"
)

//go:embed install.sh
var template string

// MigrationPreflight runs in the copied command before curl and in the
// downloaded installer before it creates any directories on this machine.
// A panel may also run a node agent, so check the enrollment first.
const MigrationPreflight = `if [ ! -f /var/lib/axottle-agent/state.json ]; then
 if [ -e /etc/axottle-agent/source-policy.json ] || [ -L /etc/systemd/system/axottle-agent.service ]; then
  echo 'Не найдена регистрация агента (state.json). Не перезапускайте службу. Проверьте сервер и резервную копию регистрации.' >&2
 elif systemctl is-active --quiet axottle.service 2>/dev/null; then
  echo 'Это сервер панели без локального агента. Откройте консоль выбранной ноды по адресу из её карточки.' >&2
 else
  echo 'Здесь нет регистрации агента. Сверьте адрес сервера в карточке выбранной ноды.' >&2
 fi
 exit 1
fi`

var sequence = regexp.MustCompile("^[1-9][0-9]{0,5}$")
var commit = regexp.MustCompile("^[0-9a-f]{40}$")

// Pinned requires both a release sequence and a full revision. The bundle
// verifier separately checks the signature, repository and file digests.
func Pinned(build, revision string) bool {
	return sequence.MatchString(build) && commit.MatchString(revision)
}

// Never try the other trust anchor after a verification error.
func signingKey(build, revision string) string {
	if releasechannel.AgentRepository(build, revision) == releasechannel.Repository {
		return releasechannel.PublicKey
	}
	return fork.PublicKey
}

func render(build, revision string) string {
	return strings.NewReplacer(
		"@SEQUENCE@", build, "@REVISION@", revision,
		"@REPOSITORY@", releasechannel.AgentRepository(build, revision),
		"@PUBLIC_KEY@", strings.TrimSpace(signingKey(build, revision)),
		"@MIGRATION_PREFLIGHT@", MigrationPreflight,
	).Replace(template)
}

// Script returns the same pinned installer for HTTP enrollment and SSH setup.
func Script(build, revision string) string {
	if !Pinned(build, revision) {
		return ""
	}
	return render(build, revision)
}

// UpdateDriver is shipped inside signed node tools. It has no enrollment
// target and cannot be used to replace the registration on an existing node.
func UpdateDriver() string {
	return strings.Replace(render("0", ""), "\n", "\n# AXOTTLE_UPDATE_CHANNEL=axottlev2\n", 1)
}

func Serve(w http.ResponseWriter, r *http.Request, build, revision string) {
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(405)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	script := Script(build, revision)
	if script == "" {
		http.Error(w, "A signed panel release is required", 503)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == "GET" {
		_, _ = w.Write([]byte(script))
	}
}
