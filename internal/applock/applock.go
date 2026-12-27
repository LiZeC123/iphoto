// Package applock 使用操作系统文件锁保证一个数据目录同时只有一个写者。
package applock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"iphoto/internal/config"
)

var ErrLocked = errors.New("数据目录正在被 iphoto 或另一个维护工具使用")

type Lock struct {
	file *os.File
}

func Acquire(paths config.Paths) (*Lock, error) {
	if err := os.MkdirAll(paths.Runtime, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(paths.Runtime, ".iphoto-writer.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		if errors.Is(err, ErrLocked) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("锁定数据目录: %w", err)
	}
	return &Lock{file: f}, nil
}

func (l *Lock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	err := unlockFile(l.file)
	closeErr := l.file.Close()
	l.file = nil
	if err != nil {
		return err
	}
	return closeErr
}
