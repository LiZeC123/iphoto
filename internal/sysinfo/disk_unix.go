//go:build !windows

package sysinfo

import (
	"syscall"
)

func diskUsage(path string) (DiskInfo, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return DiskInfo{}, err
	}
	bsize := uint64(st.Bsize)
	total := uint64(st.Blocks) * bsize
	free := uint64(st.Bavail) * bsize
	var used uint64
	if uint64(st.Blocks) >= uint64(st.Bfree) {
		used = (uint64(st.Blocks) - uint64(st.Bfree)) * bsize
	}
	return DiskInfo{TotalBytes: total, FreeBytes: free, UsedBytes: used}, nil
}

func sameFilesystem(a, b string) bool {
	sa, err := osStatDevice(a)
	if err != nil {
		return false
	}
	sb, err := osStatDevice(b)
	return err == nil && sa == sb
}
