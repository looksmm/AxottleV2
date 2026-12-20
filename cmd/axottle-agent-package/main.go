// Command axottle-agent-package emits the same bootstrap served by Core.
package main

import (
	"fmt"
	"os"

	"github.com/looksmm/AxottleV2/packaging/agentupdates"
	"github.com/looksmm/AxottleV2/packaging/nativeagent"
	"github.com/looksmm/AxottleV2/packaging/siterecovery"
)

func main() {
	script := agentupdates.Script()
	if len(os.Args) == 2 && os.Args[1] == "node-tools" {
		script = "#!/bin/sh\nset -eu\n(\n" + siterecovery.Script() + ")\n(\n" + agentupdates.SourceScript() + ")\n"
		// Old installations retained the original update driver indefinitely.
		// Ship changes under the signed tools digest, independent of enrollment.
		script += `(
base=/opt/axottle-looksmm/native
test "$(readlink /etc/systemd/system/axottle-agent.service)" = "$base/current/axottle-agent.service"
test -f "$base/install.sh"
driver=$(mktemp "$base/.driver-XXXXXXXX")
trap 'rm -f -- "$driver"' EXIT
cat > "$driver" <<'AXOTTLE_SIGNED_UPDATE_DRIVER'
` + nativeagent.UpdateDriver() + `AXOTTLE_SIGNED_UPDATE_DRIVER
bash -n "$driver"
chmod 0700 "$driver"
mv -fT "$driver" "$base/install.sh"
)
`
	} else if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: axottle-agent-package [node-tools]")
		os.Exit(2)
	}
	if _, err := fmt.Print(script); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
