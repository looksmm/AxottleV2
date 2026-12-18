// Package enrollment creates the same installer for the node card and cloud-init.
package enrollment

import "regexp"

// BatchPrefix identifies single-use invitations which must never replace a paired agent.
const BatchPrefix = "ae_batch_"

var agentIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var enrollTokenRe = regexp.MustCompile(`^axe_[A-Za-z0-9_-]{24,192}$`)

// Download to a file so the installer can persist its own signed update driver.
var enrollmentHost = regexp.MustCompile(`^[a-zA-Z0-9.-]+(:[0-9]{1,5})?$`)

func Command(host, nodeID, token string) string {
	if !enrollmentHost.MatchString(host) || !agentIDPattern.MatchString(nodeID) || !enrollTokenRe.MatchString(token) {
		return ""
	}
	panel := "https://" + host
	return `(set -eu; f=$(mktemp); trap 'rm -f -- "$f"' EXIT; curl --proto =https --proto-redir =https -fsSLo "$f" ` + panel +
		"/install/looksmm-agent.sh; AXE_URL=" + panel + " AXE_NODE_ID=" + nodeID + " AXE_TOKEN=" + token + ` bash "$f")`
}
