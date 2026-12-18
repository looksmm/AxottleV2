package core

import (
	"fmt"
	"strings"
)

func renderOSIconSVG(filename string) ([]byte, bool) {
	base := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(filename), ".svg"))
	if base == "" {
		return nil, false
	}
	color := "#64748b"
	label := "LNX"
	switch {
	case strings.Contains(base, "ubuntu"):
		color, label = "#e95420", "UBU"
	case strings.Contains(base, "debian"):
		color, label = "#a80030", "DEB"
	case strings.Contains(base, "alpine"):
		color, label = "#0d597f", "ALP"
	case strings.Contains(base, "rocky"):
		color, label = "#10b981", "RCK"
	case strings.Contains(base, "centos"):
		color, label = "#932279", "CNT"
	case strings.Contains(base, "fedora"):
		color, label = "#3c6eb4", "FED"
	case strings.Contains(base, "arch"):
		color, label = "#1793d1", "ARC"
	}
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect width="32" height="32" rx="7" fill="%s"/><text x="16" y="20" text-anchor="middle" font-family="system-ui,sans-serif" font-size="9" font-weight="700" fill="#fff">%s</text></svg>`, color, label)
	return []byte(svg), true
}
