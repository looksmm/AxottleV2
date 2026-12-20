//go:build !linux

package paneltraffic

import "os"

func openPolicy(root *os.Root) (*os.File, error) {
	return root.Open("panel-security/policy.json")
}
