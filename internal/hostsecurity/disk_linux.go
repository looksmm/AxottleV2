package hostsecurity

import "syscall"

func diskUsage(dir string) *float64 {
	var s syscall.Statfs_t
	if syscall.Statfs(dir, &s) != nil {
		return nil
	}
	return ratio(s.Blocks-s.Bavail, s.Blocks)
}
