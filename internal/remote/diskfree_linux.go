//go:build linux

package remote

import "syscall"

// diskFreeBytes returns the bytes an unprivileged user may still write on
// the file system that holds dir.
func diskFreeBytes(dir string) (int64, error) {
	var stats syscall.Statfs_t
	if err := syscall.Statfs(dir, &stats); err != nil {
		return 0, err
	}
	return int64(stats.Bavail) * stats.Bsize, nil
}
