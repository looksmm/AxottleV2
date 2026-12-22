package nativeengine

import (
	"crypto/sha256"
	"fmt"
	"regexp"

	"github.com/looksmm/AxottleV2/packaging/nativeagent"
)

var migrationOrigin = regexp.MustCompile(`^https://[a-zA-Z0-9][a-zA-Z0-9.-]*(:[0-9]{1,5})?$`)
var migrationID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// A legacy updater cannot verify the V2 signing key. The owner performs
// this single transition locally, without disclosing any node credentials.
// Bind the copyable command to the enrolled node and the exact installer
// bytes served by this release. A newer panel makes the old command inert.
func (s *nodeInstaller) migrationCommand(node, agent, from, target string) string {
	script := nativeagent.Script(s.agentBuild, s.agentRevision)
	if script == "" || !migrationOrigin.MatchString(s.origin) || !migrationID.MatchString(node) ||
		!migrationID.MatchString(agent) || !forkAgentVersion.MatchString(from) ||
		from == target || target != "looksmm-"+s.agentRevision[:12] {
		return ""
	}
	return fmt.Sprintf(`(
set -eu
test "$(id -u)" = 0 || { echo 'Откройте консоль выбранной ноды от root.' >&2; exit 1; }
%s
umask 077
file=$(mktemp)
trap 'rm -f -- "$file"' EXIT
curl -q --proto '=https' -fsS --max-time 60 --max-filesize 131072 '%s/install/axottle-agent.sh' -o "$file"
echo '%x  '"$file" | sha256sum -c -
AXE_MIGRATION='%s %s %s %s' bash "$file" --update flow-%s
)`, nativeagent.MigrationPreflight, s.origin, sha256.Sum256([]byte(script)), node, agent, from, s.origin, s.agentBuild)
}
