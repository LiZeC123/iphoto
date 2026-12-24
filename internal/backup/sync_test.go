package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"iphoto/internal/config"
	"iphoto/internal/store"
)

type backupFixture struct {
	paths config.Paths
	hash  string
}

func newBackupFixture(t *testing.T) backupFixture {
	t.Helper()
	base := t.TempDir()
	paths, err := config.LoadFromBase(base)
	if err != nil {
		t.Fatal(err)
	}
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return backupFixture{paths: paths}
}

// addSourceAsset 直接写入一个用于备份测试的资产及其 library blob。
// status 不是 ready/hidden 时仍写文件，用于验证备份按状态筛选而不是按文件存在筛选。
func addSourceAsset(t *testing.T, fixture *backupFixture, name, status string, data []byte) string {
	t.Helper()
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	fixture.hash = hash
	rel := filepath.ToSlash(filepath.Join(hash[:2], hash[2:4], name))
	blobPath := fixture.paths.BlobPath(rel)
	if err := os.MkdirAll(filepath.Dir(blobPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blobPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(fixture.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, err = st.DB().Exec(`
		INSERT INTO assets (hash, original_name, storage_name, rel_path, size, mime, added_at, status)
		VALUES (?, ?, ?, ?, ?, 'image/jpeg', '2025-01-01T00:00:00', ?)`,
		hash, name, name, rel, len(data), status)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func targetAssets(t *testing.T, paths config.Paths) ([]store.BackupAsset, error) {
	t.Helper()
	st, err := store.OpenMaintenance(filepath.Join(paths.Library, databaseName), true)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	return st.ListBackupAssets(context.Background())
}

func TestSyncFirstRunFullThenSkipsCommittedContent(t *testing.T) {
	source := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "remote", "library")
	hashA := addSourceAsset(t, &source, "a.jpg", "ready", []byte("first photo"))
	hashB := addSourceAsset(t, &source, "b.jpg", "hidden", []byte("second photo"))
	addSourceAsset(t, &source, "trash.jpg", "trashed", []byte("do not backup"))
	st, err := store.Open(source.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	album, err := st.CreateAlbum(context.Background(), "备份相册", "manual", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddAlbumItems(context.Background(), album.ID, []string{hashA}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	report, err := Sync(ctx, source.paths, target)
	if err != nil {
		t.Fatalf("first Sync: %v", err)
	}
	if report.FilesTotal != 2 || report.FilesCopied != 2 || report.FilesSkipped != 0 ||
		report.BytesCopied != int64(len("first photo")+len("second photo")) || !report.DatabaseCopied {
		t.Fatalf("first report = %+v", report)
	}
	for hash, want := range map[string]string{hashA: "first photo", hashB: "second photo"} {
		rel := filepath.ToSlash(filepath.Join(hash[:2], hash[2:4], map[string]string{hashA: "a.jpg", hashB: "b.jpg"}[hash]))
		got, err := os.ReadFile(filepath.Join(target, blobsName, filepath.FromSlash(rel)))
		if err != nil || string(got) != want {
			t.Fatalf("target blob %s = %q, %v; want %q", rel, got, err, want)
		}
	}
	assets, err := targetAssets(t, config.Paths{Library: target})
	if err != nil {
		t.Fatal(err)
	}
	if len(assets) != 2 {
		t.Fatalf("target assets = %d, want 2: %+v", len(assets), assets)
	}
	targetStore, err := store.OpenMaintenance(filepath.Join(target, databaseName), true)
	if err != nil {
		t.Fatal(err)
	}
	gotAlbum, err := targetStore.GetAlbum(ctx, album.ID)
	targetStore.Close()
	if err != nil {
		t.Fatalf("target database metadata is not usable: %v", err)
	}
	if gotAlbum.Name != "备份相册" || gotAlbum.Count != 1 {
		t.Fatalf("target album = %+v", gotAlbum)
	}
	trashSum := sha256.Sum256([]byte("do not backup"))
	trashHash := hex.EncodeToString(trashSum[:])
	trashRel := filepath.ToSlash(filepath.Join(trashHash[:2], trashHash[2:4], "trash.jpg"))
	if _, err := os.Stat(filepath.Join(target, blobsName, filepath.FromSlash(trashRel))); !os.IsNotExist(err) {
		t.Fatalf("trashed asset should not be copied, stat err = %v", err)
	}

	report, err = Sync(ctx, source.paths, target)
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if report.FilesTotal != 2 || report.FilesCopied != 0 || report.FilesSkipped != 2 ||
		report.BytesCopied != 0 || report.DatabaseCopied {
		t.Fatalf("second report = %+v", report)
	}
}

func TestSyncTrustsTargetAndCopiesOnlyNewPaths(t *testing.T) {
	source := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "library")
	hashA := addSourceAsset(t, &source, "a.jpg", "ready", []byte("photo A"))
	if _, err := Sync(context.Background(), source.paths, target); err != nil {
		t.Fatal(err)
	}

	// 这个测试故意破坏目标文件，以证明“已经写入的文件不再检查或复制”是真实行为。
	// 正常运行中由目标只被备份写入且写入后不变的约束保证文件内容可靠。
	aRel := filepath.ToSlash(filepath.Join(hashA[:2], hashA[2:4], "a.jpg"))
	targetA := filepath.Join(target, blobsName, filepath.FromSlash(aRel))
	if err := os.WriteFile(targetA, []byte("trusted existing bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	addSourceAsset(t, &source, "b.jpg", "ready", []byte("photo B"))
	report, err := Sync(context.Background(), source.paths, target)
	if err != nil {
		t.Fatal(err)
	}
	if report.FilesCopied != 1 || report.FilesSkipped != 1 {
		t.Fatalf("report = %+v, want one copied and one skipped", report)
	}
	got, err := os.ReadFile(targetA)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "trusted existing bytes" {
		t.Fatalf("existing target file was read/replaced: %q", got)
	}
}

func TestSyncDoesNotTreatDatabaseSizeCorrectionAsTargetConflict(t *testing.T) {
	source := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "library")
	hash := addSourceAsset(t, &source, "sized.jpg", "ready", []byte("unchanged bytes"))
	ctx := context.Background()
	if _, err := Sync(ctx, source.paths, target); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(source.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE assets SET size = size + 123 WHERE hash = ?`, hash); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	report, err := Sync(ctx, source.paths, target)
	if err != nil {
		t.Fatalf("a changed size field must not block an unchanged hash/path: %v", err)
	}
	if report.FilesCopied != 0 || report.FilesSkipped != 1 || !report.DatabaseCopied {
		t.Fatalf("report = %+v", report)
	}
}

func TestSyncCopiesAssetRestoredFromTrashEvenIfOldTargetDBHasAStaleRow(t *testing.T) {
	source := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "library")
	hash := addSourceAsset(t, &source, "restore.jpg", "ready", []byte("restore me"))
	ctx := context.Background()
	if _, err := Sync(ctx, source.paths, target); err != nil {
		t.Fatal(err)
	}
	rel := filepath.ToSlash(filepath.Join(hash[:2], hash[2:4], "restore.jpg"))
	blobPath := source.paths.BlobPath(rel)
	if err := os.Remove(blobPath); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(source.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE assets SET status = 'trashed' WHERE hash = ?`, hash); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	report, err := Sync(ctx, source.paths, target)
	if err != nil {
		t.Fatal(err)
	}
	if report.FilesTotal != 0 || report.FilesCopied != 0 {
		t.Fatalf("trashed asset should not be part of library: %+v", report)
	}

	// 恢复后目标上一份数据库仍保留着这行，但状态为 trashed，不能再把它
	// 当作“文件已经在目标上”的依据；目标上可能残留的旧 blob 也要重写。
	if err := os.WriteFile(blobPath, []byte("restore me"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(source.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE assets SET status = 'ready' WHERE hash = ?`, hash); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	report, err = Sync(ctx, source.paths, target)
	if err != nil {
		t.Fatal(err)
	}
	if report.FilesTotal != 1 || report.FilesCopied != 1 || report.FilesSkipped != 0 {
		t.Fatalf("restored asset report = %+v", report)
	}
}

func TestSyncRenamesAndSourceRemovalDoNotDeleteOldTargetFiles(t *testing.T) {
	source := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "library")
	hash := addSourceAsset(t, &source, "old.jpg", "ready", []byte("rename me"))
	if _, err := Sync(context.Background(), source.paths, target); err != nil {
		t.Fatal(err)
	}
	oldRel := filepath.ToSlash(filepath.Join(hash[:2], hash[2:4], "old.jpg"))
	oldTarget := filepath.Join(target, blobsName, filepath.FromSlash(oldRel))

	// 模拟库内文件重命名：移动本地 blob 并同步更新数据库路径。
	newRel := filepath.ToSlash(filepath.Join(hash[:2], hash[2:4], "new.jpg"))
	if err := os.Rename(source.paths.BlobPath(oldRel), source.paths.BlobPath(newRel)); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(source.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE assets SET original_name = 'new.jpg', storage_name = 'new.jpg', rel_path = ? WHERE hash = ?`, newRel, hash); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	report, err := Sync(context.Background(), source.paths, target)
	if err != nil {
		t.Fatal(err)
	}
	if report.FilesCopied != 1 || report.FilesSkipped != 0 {
		t.Fatalf("rename report = %+v", report)
	}
	if got, err := os.ReadFile(filepath.Join(target, blobsName, filepath.FromSlash(newRel))); err != nil || string(got) != "rename me" {
		t.Fatalf("new target path = %q, %v", got, err)
	}
	if _, err := os.Stat(oldTarget); err != nil {
		t.Fatalf("old target path should remain after rename: %v", err)
	}

	// 源端删掉记录及文件后，目标旧 blob 仍保留，但目标数据库已经更新。
	if err := os.Remove(source.paths.BlobPath(newRel)); err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(source.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`DELETE FROM assets WHERE hash = ?`, hash); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	report, err = Sync(context.Background(), source.paths, target)
	if err != nil {
		t.Fatal(err)
	}
	if report.FilesTotal != 0 || report.FilesCopied != 0 || report.FilesSkipped != 0 {
		t.Fatalf("delete report = %+v", report)
	}
	if _, err := os.Stat(oldTarget); err != nil {
		t.Fatalf("old target blob should be left as an orphan: %v", err)
	}
	assets, err := targetAssets(t, config.Paths{Library: target})
	if err != nil {
		t.Fatal(err)
	}
	if len(assets) != 0 {
		t.Fatalf("target manifest still lists deleted asset: %+v", assets)
	}
}

func TestSyncWarnsOnSourceMismatchAndCopiesDiskContent(t *testing.T) {
	source := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "library")
	dataA := []byte("size differs from database")
	dataB := []byte("hash differs from database")
	hashA := addSourceAsset(t, &source, "a.jpg", "ready", dataA)
	hashB := addSourceAsset(t, &source, "b.jpg", "ready", dataB)
	st, err := store.Open(source.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE assets SET size = size + 17 WHERE hash = ?`, hashA); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE assets SET hash = ? WHERE hash = ?`,
		"not-a-sha256", hashB); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	report, err := Sync(context.Background(), source.paths, target)
	if err != nil {
		t.Fatalf("source record mismatches should be warnings, not abort the backup: %v", err)
	}
	if report.FilesTotal != 2 || report.FilesCopied != 2 || report.FilesUnavailable != 0 ||
		report.FilesSkipped != 0 || !report.DatabaseCopied || len(report.Warnings) != 2 {
		t.Fatalf("report = %+v", report)
	}
	message := report.Warnings[0].Message + " " + report.Warnings[1].Message
	if !strings.Contains(message, "大小与数据库记录不一致") || !strings.Contains(message, "hash 与数据库记录不一致") {
		t.Fatalf("warnings = %+v", report.Warnings)
	}
	relA := filepath.ToSlash(filepath.Join(hashA[:2], hashA[2:4], "a.jpg"))
	relB := filepath.ToSlash(filepath.Join(hashB[:2], hashB[2:4], "b.jpg"))
	if got, err := os.ReadFile(filepath.Join(target, blobsName, filepath.FromSlash(relA))); err != nil || string(got) != string(dataA) {
		t.Fatalf("A target = %q, %v; want disk content", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(target, blobsName, filepath.FromSlash(relB))); err != nil || string(got) != string(dataB) {
		t.Fatalf("B target = %q, %v; want disk content", got, err)
	}
	if _, err := os.Stat(filepath.Join(target, databaseName)); err != nil {
		t.Fatalf("database should still be committed after source warnings: %v", err)
	}
	// 目标数据库现在保存了畸形 hash；下一轮读取旧清单时也必须容忍它，
	// 不能把上一轮已经按警告复制过去的数据变成新的阻塞。
	report, err = Sync(context.Background(), source.paths, target)
	if err != nil {
		t.Fatalf("second run should tolerate the malformed hash copied with a warning: %v", err)
	}
	if report.FilesCopied != 0 || report.FilesSkipped != 2 || report.DatabaseCopied || len(report.Warnings) != 0 {
		t.Fatalf("second report = %+v", report)
	}
}

func TestSyncWarnsOnMissingSourceAndRetriesAfterItAppears(t *testing.T) {
	source := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "library")
	data := []byte("temporarily missing")
	hash := addSourceAsset(t, &source, "missing.jpg", "ready", data)
	addSourceAsset(t, &source, "good.jpg", "ready", []byte("good"))
	rel := filepath.ToSlash(filepath.Join(hash[:2], hash[2:4], "missing.jpg"))
	sourceBlob := source.paths.BlobPath(rel)
	if err := os.Remove(sourceBlob); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	report, err := Sync(ctx, source.paths, target)
	if err != nil {
		t.Fatalf("a missing source file should be a warning, not abort the backup: %v", err)
	}
	if report.FilesTotal != 2 || report.FilesCopied != 1 || report.FilesUnavailable != 1 ||
		len(report.Warnings) != 1 || !report.DatabaseCopied {
		t.Fatalf("first report = %+v", report)
	}
	incomplete, err := readIncompleteTarget(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := incomplete[rel]; !ok || len(incomplete) != 1 {
		t.Fatalf("incomplete list = %v, want missing path", incomplete)
	}
	if _, err := os.Stat(filepath.Join(target, blobsName, filepath.FromSlash(rel))); !os.IsNotExist(err) {
		t.Fatalf("missing source must not create target file: %v", err)
	}

	// 目标数据库已经包含该 ready 记录，但文件没有复制成功；必须依靠告警
	// 清单在下一轮排除它，源文件恢复后才会重新尝试。
	if err := os.WriteFile(sourceBlob, data, 0o644); err != nil {
		t.Fatal(err)
	}
	report, err = Sync(ctx, source.paths, target)
	if err != nil {
		t.Fatal(err)
	}
	if report.FilesCopied != 1 || report.FilesSkipped != 1 || report.FilesUnavailable != 0 ||
		len(report.Warnings) != 0 {
		t.Fatalf("retry report = %+v", report)
	}
	if got, err := os.ReadFile(filepath.Join(target, blobsName, filepath.FromSlash(rel))); err != nil || string(got) != string(data) {
		t.Fatalf("recovered target blob = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(target, incompleteName)); !os.IsNotExist(err) {
		t.Fatalf("incomplete ledger should be removed after recovery: %v", err)
	}

	report, err = Sync(ctx, source.paths, target)
	if err != nil {
		t.Fatal(err)
	}
	if report.FilesCopied != 0 || report.FilesSkipped != 2 || len(report.Warnings) != 0 {
		t.Fatalf("steady-state report = %+v", report)
	}
}

func TestSyncAbortsOnTargetWriteFailureWithoutSwitchingDatabase(t *testing.T) {
	source := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "library")
	addSourceAsset(t, &source, "old.jpg", "ready", []byte("safe photo"))
	if _, err := Sync(context.Background(), source.paths, target); err != nil {
		t.Fatal(err)
	}
	oldDB, err := os.ReadFile(filepath.Join(target, databaseName))
	if err != nil {
		t.Fatal(err)
	}

	data := []byte("new photo")
	hash := addSourceAsset(t, &source, "blocked.jpg", "ready", data)
	rel := filepath.ToSlash(filepath.Join(hash[:2], hash[2:4], "blocked.jpg"))
	// 预先把最终文件路径占成目录，制造目标端写入/改名的操作错误。
	if err := os.MkdirAll(filepath.Join(target, blobsName, filepath.FromSlash(rel)), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := Sync(context.Background(), source.paths, target); err == nil {
		t.Fatal("target-side write failure should abort the backup")
	}
	gotDB, err := os.ReadFile(filepath.Join(target, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotDB) != string(oldDB) {
		t.Fatal("target database changed even though a new blob could not be written")
	}
}

func TestSyncRejectsUnsafeOrOverlappingTarget(t *testing.T) {
	source := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "library")

	for _, bad := range []string{"", filepath.Join(source.paths.Library, "inside"), source.paths.Library, source.paths.Base} {
		if _, err := Sync(context.Background(), source.paths, bad); err == nil {
			t.Fatalf("Sync target %q should be rejected", bad)
		}
	}
	if _, err := Sync(context.Background(), source.paths, target); err != nil {
		t.Fatalf("separate sibling target should work: %v", err)
	}
	if _, err := validateRelPath("../escape"); err == nil {
		t.Fatal("path traversal should be rejected")
	}
}

func TestSyncDoesNotEnumerateTargetDirectories(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不使用 Unix 目录读权限来证明未枚举")
	}
	source := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "library")
	addSourceAsset(t, &source, "first.jpg", "ready", []byte("already there"))
	if _, err := Sync(context.Background(), source.paths, target); err != nil {
		t.Fatal(err)
	}

	// 去掉目标上所有目录的读权限但保留读写文件和创建已知路径所需的执行/写权限。
	// 任何 ReadDir/Walk 都会失败；只按已知路径访问目录仍然成功。
	var dirs []string
	if err := filepath.WalkDir(target, func(name string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			dirs = append(dirs, name)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, dir := range dirs {
			_ = os.Chmod(dir, 0o755)
		}
	})
	for _, dir := range dirs {
		if err := os.Chmod(dir, 0o311); err != nil {
			t.Fatal(err)
		}
	}

	addSourceAsset(t, &source, "second.jpg", "ready", []byte("new content"))
	if _, err := Sync(context.Background(), source.paths, target); err != nil {
		t.Fatalf("Sync tried to enumerate the target or otherwise needs directory read permission: %v", err)
	}
}
