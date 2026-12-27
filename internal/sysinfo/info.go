// Package sysinfo 提供运行信息面板使用的低频设备信息，不采集 CPU 利用率。
package sysinfo

import (
	"os"
	"path/filepath"
	"runtime"
)

type CPUInfo struct {
	Model        string `json:"model"`
	LogicalCores int    `json:"logical_cores"`
	Architecture string `json:"architecture"`
}

type DiskInfo struct {
	Path       string `json:"path"`
	TotalBytes uint64 `json:"total_bytes"`
	FreeBytes  uint64 `json:"free_bytes"`
	UsedBytes  uint64 `json:"used_bytes"`
}

type Info struct {
	CPU   CPUInfo    `json:"cpu"`
	Disks []DiskInfo `json:"disks"`
}

// Snapshot 读取 CPU 型号/逻辑核心数和指定目录所在文件系统的空间。
// 相同文件系统只展示一次。
func Snapshot(paths ...string) Info {
	info := Info{
		CPU: CPUInfo{
			Model:        cpuModel(),
			LogicalCores: runtime.NumCPU(),
			Architecture: runtime.GOARCH,
		},
		Disks: make([]DiskInfo, 0, len(paths)),
	}
	for _, p := range paths {
		if p == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		for _, existing := range info.Disks {
			if sameFilesystem(abs, existing.Path) {
				goto nextPath
			}
		}
		if d, err := diskUsage(abs); err == nil {
			d.Path = abs
			info.Disks = append(info.Disks, d)
		}
	nextPath:
	}
	return info
}

// FreeBytes 返回指定目录所在文件系统当前可用字节数。
func FreeBytes(path string) (uint64, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return 0, err
	}
	d, err := diskUsage(abs)
	if err != nil {
		return 0, err
	}
	return d.FreeBytes, nil
}

// FreeForNewFile 在不存在的目标目录上也能寻找最近的现有父目录并读取空间。
func FreeForNewFile(path string) (uint64, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return 0, err
	}
	current := abs
	for {
		if _, err := os.Stat(current); err == nil {
			return FreeBytes(current)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return 0, os.ErrNotExist
		}
		current = parent
	}
}

// SameFilesystem 比较两个路径是否位于同一个文件系统，不通过路径前缀判断。
func SameFilesystem(a, b string) bool {
	aa, err := filepath.Abs(a)
	if err != nil {
		return false
	}
	bb, err := filepath.Abs(b)
	if err != nil {
		return false
	}
	return sameFilesystem(aa, bb)
}
