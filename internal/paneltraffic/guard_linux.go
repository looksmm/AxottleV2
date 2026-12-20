package paneltraffic

import (
	"os"
	"syscall"
)

func openPolicy(root *os.Root) (*os.File, error) {
	return root.OpenFile("panel-security/policy.json", os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}
