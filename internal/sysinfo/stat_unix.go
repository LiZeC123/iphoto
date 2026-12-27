//go:build !windows

package sysinfo

import (
	"os"
	"syscall"
)

func osStatDevice(path string) (uint64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Dev), nil
	}
	return 0, os.ErrInvalid
}
