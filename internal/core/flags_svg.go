package core

import (
	"fmt"
	"strings"

	"github.com/looksmm/axottle/internal/countryflags"
)

func renderFlagSVG(filename string) ([]byte, bool) {
	base := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(filename), ".svg"))
	if base == "" {
		return nil, false
	}
	if svg, ok := countryflags.Lookup(base); ok {
		return []byte(svg), true
	}
	if len(base) == 2 && base[0] >= 'a' && base[0] <= 'z' && base[1] >= 'a' && base[1] <= 'z' {
		code := strings.ToUpper(base)
		svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 48"><rect width="64" height="48" rx="6" fill="#1f2937"/><text x="32" y="30" text-anchor="middle" font-family="system-ui,sans-serif" font-size="20" font-weight="700" fill="#e5e7eb">%s</text></svg>`, code)
		return []byte(svg), true
	}
	svg, _ := countryflags.Lookup("unknown")
	return []byte(svg), true
}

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
