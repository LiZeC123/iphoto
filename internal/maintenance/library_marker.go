package maintenance

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"iphoto/internal/config"
)

const libraryMarkerName = ".iphoto-library-id"

// EnsureLibraryMarker 在首次运行时给图库根目录写入稳定标识。
// 该文件随 library 一起备份/迁移，不绑定文件系统卷号。
func EnsureLibraryMarker(paths config.Paths) error {
	path := filepath.Join(paths.Library, libraryMarkerName)
	if validLibraryMarker(path) {
		return nil
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(hex.EncodeToString(b[:])+"\n"), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func validLibraryMarker(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	value := strings.TrimSpace(string(data))
	if len(value) != 32 {
		return false
	}
	_, err = hex.DecodeString(value)
	return err == nil
}

func guardAllMissing(paths config.Paths, plan *RepairPlan) {
	if len(plan.Actions) == 0 || len(plan.Actions) != plan.Checked {
		return
	}
	// 没有标识时（手工构造的测试库或很旧的库）不能直接作此判断；启动当前版本
	// iphoto 会补写标识。有标识却所有原文件同时消失，首先怀疑错误挂载点。
	if !validLibraryMarker(filepath.Join(paths.Library, libraryMarkerName)) {
		return
	}
	allMissing := true
	for _, a := range plan.Actions {
		if a.Kind != RepairDeleteMissing {
			allMissing = false
			break
		}
	}
	if !allMissing {
		return
	}
	plan.Actions = []RepairAction{}
	plan.Conflicts = append(plan.Conflicts,
		"图库标识存在但数据库中的全部原文件同时缺失，疑似磁盘未挂载或目录错误；未生成任何删除计划。")
}
