//go:build !linux

package hostsecurity

func diskUsage(string) *float64 { return nil }
