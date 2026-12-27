//go:build windows

package sysinfo

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func diskUsage(path string) (DiskInfo, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return DiskInfo{}, err
	}
	var free, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, &totalFree); err != nil {
		return DiskInfo{}, err
	}
	return DiskInfo{TotalBytes: total, FreeBytes: free, UsedBytes: total - totalFree}, nil
}

func sameFilesystem(a, b string) bool {
	return strings.EqualFold(filepath.VolumeName(a), filepath.VolumeName(b))
}
