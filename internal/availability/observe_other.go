//go:build !linux

package availability

import (
	"context"
	"net/netip"
)

func observe(context.Context, netip.AddrPort, netip.Addr) string { return "unknown" }
