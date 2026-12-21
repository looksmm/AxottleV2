// Package releasechannel pins the origin of paired panel and agent releases.
// Component repositories hold sources. The panel distributes the tested set.
package releasechannel

import _ "embed"

// PublicKey authenticates the signed release notes and archive digests
// independently of the files served by GitHub or the installation directory.
//
//go:embed release-v1.pub
var PublicKey string

const (
	Owner      = "looksmm"
	Name       = "AxottleV2"
	Repository = Owner + "/" + Name
	URL        = "https://github.com/" + Repository
)

// AgentRepository keeps the signed agent paired with 1.9.5 available during
// a panel-only migration. Both values are pinned at build time. Never fall
// back to the old channel on a network or verification error.
func AgentRepository(build, revision string) string {
	if build == "229" && revision == "391911a7c1b0d347cc82393686d273e30e1d4171" {
		return Owner + "/axottle"
	}
	return Repository
}
