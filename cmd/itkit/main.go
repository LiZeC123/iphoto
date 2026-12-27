// Command itkit 对已有 iphoto 数据目录执行低频维护操作。
//
// 默认只预览，不修改数据库或文件。执行清理前会在终端列出候选并询问是否确认；
// 只有输入大写 Y 才继续，其它输入都终止。
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"iphoto/internal/applock"
	"iphoto/internal/backup"
	"iphoto/internal/config"
	"iphoto/internal/maintenance"
	"iphoto/internal/store"
)

const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

type globalOptions struct {
	baseDir string
	asJSON  bool
}

type historyOutput struct {
	Applied   bool                              `json:"applied"`
	Cancelled bool                              `json:"cancelled,omitempty"`
	Preview   store.ImportHistoryCleanupPlan    `json:"preview"`
	Result    *store.ImportHistoryCleanupResult `json:"result,omitempty"`
}

type derivedOutput struct {
	Applied   bool                              `json:"applied"`
	Cancelled bool                              `json:"cancelled,omitempty"`
	Preview   maintenance.DerivedCleanupReport  `json:"preview"`
	Result    *maintenance.DerivedCleanupReport `json:"result,omitempty"`
}

type verifyOutput struct {
	Plan      maintenance.RepairPlan    `json:"plan"`
	Applied   bool                      `json:"applied"`
	Cancelled bool                      `json:"cancelled,omitempty"`
	Snapshot  string                    `json:"snapshot,omitempty"`
	Result    *maintenance.RepairResult `json:"result,omitempty"`
}

// serviceRunning 可在测试中替换，避免测试依赖本机是否恰好启动了 iphoto。
var serviceRunning = probeIPhotoService

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var opt globalOptions
	global := flag.NewFlagSet("itkit", flag.ContinueOnError)
	global.SetOutput(stderr)
	global.StringVar(&opt.baseDir, "base-dir", "", "iphoto 数据基准目录（默认取可执行文件旁或 IPHOTO_BASE_DIR）")
	global.BoolVar(&opt.asJSON, "json", false, "以 JSON 输出最终报告")
	global.Usage = func() {
		fmt.Fprintln(stderr, "用法: itkit [全局选项] <命令> [命令选项]")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "命令:")
		fmt.Fprintln(stderr, "  clean-history   清理终态导入历史（先预览，再确认）")
		fmt.Fprintln(stderr, "  clean-derived   清理没有资产记录的缩略图/预览图（先预览，再确认）")
		fmt.Fprintln(stderr, "  verify          检查缺失/不一致/孤儿，列出计划并确认后修复")
		fmt.Fprintln(stderr, "  build-storyboards 离线为还没有故事板的在库视频生成故事板")
		fmt.Fprintln(stderr, "  backup          将 library 增量复制到另一位置（先停止 iphoto）")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "全局选项:")
		global.PrintDefaults()
	}
	if err := global.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if global.NArg() == 0 {
		global.Usage()
		return exitUsage
	}
	command := global.Arg(0)
	commandArgs := global.Args()[1:]

	paths, err := resolvePaths(opt.baseDir)
	if err != nil {
		fmt.Fprintln(stderr, "解析数据目录失败:", err)
		return exitFailure
	}
	dataLock, err := applock.Acquire(paths)
	if err != nil {
		if errors.Is(err, applock.ErrLocked) {
			fmt.Fprintln(stderr, "数据目录正在被 iphoto 或另一个 itkit 使用，请先关闭服务。")
		} else {
			fmt.Fprintln(stderr, "锁定数据目录失败:", err)
		}
		return exitFailure
	}
	defer dataLock.Release()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	switch command {
	case "clean-history":
		return runCleanHistory(ctx, paths, opt, commandArgs, stdin, stdout, stderr)
	case "clean-derived":
		return runCleanDerived(ctx, paths, opt, commandArgs, stdin, stdout, stderr)
	case "verify":
		return runVerify(ctx, paths, opt, commandArgs, stdin, stdout, stderr)
	case "build-storyboards":
		return runBuildStoryboards(ctx, paths, opt, commandArgs, stdout, stderr)
	case "backup":
		return runBackup(ctx, paths, opt, commandArgs, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "未知命令: %s\n\n", command)
		global.Usage()
		return exitUsage
	}
}

func runBackup(
	ctx context.Context, paths config.Paths, opt globalOptions, args []string,
	stdout, stderr io.Writer,
) int {
	command := flag.NewFlagSet("itkit backup", flag.ContinueOnError)
	command.SetOutput(stderr)
	target := command.String("target", "", "目标机器上的 library 目录")
	command.Usage = func() {
		fmt.Fprintln(stderr, "用法: itkit [全局选项] backup --target DIR")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "将本地 library/ 增量复制到 DIR（DIR 本身是目标 library 目录）。")
		fmt.Fprintln(stderr, "DIR 中应有或将被写入 library.sqlite 与 blobs/；不会备份 runtime/。")
		fmt.Fprintln(stderr, "必须先停止 iphoto。目标只会被备份程序写入，已写入文件之后不再变化。")
		fmt.Fprintln(stderr)
		command.PrintDefaults()
	}
	if err := command.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if command.NArg() != 0 {
		command.Usage()
		return exitUsage
	}
	if strings.TrimSpace(*target) == "" {
		fmt.Fprintln(stderr, "必须用 --target 指定目标 library 目录。")
		command.Usage()
		return exitUsage
	}
	if serviceRunning(ctx) {
		fmt.Fprintln(stderr, "iphoto 服务仍在运行，请先关闭服务再执行备份。")
		return exitUsage
	}

	var progress backup.ProgressFunc
	showProgress := !opt.asJSON && writerIsTerminal(stderr)
	if showProgress {
		progress = func(p backup.Progress) { renderBackupProgress(stderr, p) }
	}
	report, err := backup.SyncWithProgress(ctx, paths, *target, progress)
	if showProgress {
		fmt.Fprintln(stderr)
	}
	for _, warning := range report.Warnings {
		if warning.Path != "" {
			fmt.Fprintf(stderr, "警告: %s: %s\n", warning.Path, warning.Message)
		} else {
			fmt.Fprintln(stderr, "警告:", warning.Message)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "备份失败:", err)
		return exitFailure
	}
	if opt.asJSON {
		if err := writeJSON(stdout, report); err != nil {
			fmt.Fprintln(stderr, "输出失败:", err)
			return exitFailure
		}
		return exitOK
	}
	fmt.Fprintf(stdout,
		"备份完成：共 %d 条资产记录，复制 %d 张（%d 字节），跳过 %d 张，源端不可用 %d 张，警告 %d 条；",
		report.FilesTotal, report.FilesCopied, report.BytesCopied, report.FilesSkipped,
		report.FilesUnavailable, len(report.Warnings))
	if report.DatabaseCopied {
		fmt.Fprintln(stdout, "数据库已更新。")
	} else {
		fmt.Fprintln(stdout, "数据库无变化。")
	}
	fmt.Fprintf(stdout, "目标：%s\n", report.Target)
	return exitOK
}

func writerIsTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func renderBackupProgress(w io.Writer, p backup.Progress) {
	if p.BytesTotal <= 0 {
		fmt.Fprint(w, "\r\x1b[2K准备中：没有待复制的新原图…")
		return
	}
	ratio := float64(p.BytesDone) / float64(p.BytesTotal)
	if ratio > 1 {
		ratio = 1
	}
	const width = 28
	filled := int(ratio * width)
	bar := strings.Repeat("#", filled) + strings.Repeat("-", width-filled)
	phase := "复制"
	if p.Phase == "database" {
		phase = "切换数据库"
	}
	fmt.Fprintf(w, "\r\x1b[2K%s [%s] %5.1f%%  %s / %s",
		phase, bar, ratio*100, formatBytes(p.BytesDone), formatBytes(p.BytesTotal))
}

func formatBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1<<20 {
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	}
	if n < 1<<30 {
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30))
}

func runVerify(
	ctx context.Context, paths config.Paths, opt globalOptions, args []string,
	stdin io.Reader, stdout, stderr io.Writer,
) int {
	command := flag.NewFlagSet("itkit verify", flag.ContinueOnError)
	command.SetOutput(stderr)
	deep := command.Bool("deep", false, "额外重算完整 SHA-256 并核对全部技术元数据")
	dryRun := command.Bool("dry-run", false, "只列出计划，不修改")
	command.Usage = func() {
		fmt.Fprintln(stderr, "用法: itkit [全局选项] verify [--deep] [--dry-run]")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "列出缺失文件、技术元数据不一致、内容变化和孤儿文件。")
		fmt.Fprintln(stderr, "只有终端中输入大写 Y 并确认后才执行；--json 和非终端输入只生成报告。")
		fmt.Fprintln(stderr)
		command.PrintDefaults()
	}
	if err := command.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if command.NArg() != 0 {
		command.Usage()
		return exitUsage
	}
	if serviceRunning(ctx) {
		fmt.Fprintln(stderr, "iphoto 服务仍在运行，请先关闭服务再执行完整性检查和修复。")
		return exitUsage
	}
	st, err := openChecked(paths, true)
	if err != nil {
		fmt.Fprintln(stderr, "打开数据库失败:", err)
		return exitFailure
	}
	plan, err := maintenance.PlanIntegrity(ctx, st, paths, *deep)
	st.Close()
	if err != nil {
		fmt.Fprintln(stderr, "完整性检查失败:", err)
		return exitFailure
	}
	if opt.asJSON || *dryRun || !stdinIsTerminal(stdin) {
		if opt.asJSON {
			if err := writeJSON(stdout, verifyOutput{Plan: plan}); err != nil {
				fmt.Fprintln(stderr, "输出失败:", err)
				return exitFailure
			}
		} else {
			printVerifyPlan(stdout, plan)
			if len(plan.Actions) > 0 {
				fmt.Fprintln(stdout, "\n当前为只读预览；在可交互终端运行 itkit verify 并确认后才会执行。")
			}
		}
		return exitOK
	}
	printVerifyPlan(stdout, plan)
	if len(plan.Actions) == 0 {
		return exitOK
	}
	if !confirmVerify(stdin, stderr) {
		fmt.Fprintln(stdout, "已取消，未修改任何数据。")
		return exitOK
	}
	if serviceRunning(ctx) {
		fmt.Fprintln(stderr, "iphoto 服务仍在运行，请先关闭服务再执行修复。")
		return exitUsage
	}

	snapshot, err := writeSnapshot(ctx, paths)
	if err != nil {
		fmt.Fprintln(stderr, "保存数据库快照失败，未执行修复:", err)
		return exitFailure
	}
	fmt.Fprintln(stdout, "数据库快照：", snapshot)
	writeStore, err := openChecked(paths, false)
	if err != nil {
		fmt.Fprintln(stderr, "重新打开数据库失败:", err)
		return exitFailure
	}
	result := maintenance.ApplyIntegrity(ctx, writeStore, paths, plan)
	writeStore.Close()
	printVerifyResult(stdout, result, snapshot)
	if len(result.Failed) > 0 {
		return exitFailure
	}
	return exitOK
}

func stdinIsTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func printVerifyPlan(w io.Writer, plan maintenance.RepairPlan) {
	fmt.Fprintf(w, "完整性检查完成：检查 %d 条，重算哈希 %d 条，发现 %d 项可执行变更，%d 项冲突（耗时 %d ms）。\n",
		plan.Checked, plan.Hashed, len(plan.Actions), len(plan.Conflicts), plan.DurationMS)
	for _, a := range plan.Actions {
		name := a.OriginalName
		if name == "" {
			name = filepath.Base(a.RelPath)
		}
		fmt.Fprintf(w, "\n[%s] %s\n  路径：%s\n  %s\n", repairKindName(a.Kind), name, a.RelPath, a.Detail)
	}
	for _, c := range plan.Conflicts {
		fmt.Fprintln(w, "冲突：", c)
	}
}

func repairKindName(kind string) string {
	switch kind {
	case maintenance.RepairDeleteMissing:
		return "删除缺失记录"
	case maintenance.RepairUpdateTechnical:
		return "更新技术信息"
	case maintenance.RepairReplaceContent:
		return "替换内容并继承关联"
	case maintenance.RepairImportOrphan:
		return "登记孤儿文件"
	default:
		return kind
	}
}

func confirmVerify(stdin io.Reader, out io.Writer) bool {
	fmt.Fprint(out, "\n输入大写 Y 并回车确认执行以上全部修复；其他任意输入都将取消: ")
	line, _ := bufio.NewReader(stdin).ReadString('\n')
	return strings.TrimSpace(line) == "Y"
}

func printVerifyResult(w io.Writer, result maintenance.RepairResult, snapshot string) {
	fmt.Fprintf(w, "修复完成：成功 %d 项，跳过 %d 项，失败 %d 项。\n", result.Applied, len(result.Skipped), len(result.Failed))
	for _, s := range result.Skipped {
		fmt.Fprintln(w, "跳过：", s)
	}
	for _, f := range result.Failed {
		fmt.Fprintln(w, "失败：", f)
	}
	fmt.Fprintln(w, "数据库快照：", snapshot)
}

func writeSnapshot(ctx context.Context, paths config.Paths) (string, error) {
	st, err := openChecked(paths, false)
	if err != nil {
		return "", err
	}
	if err := st.CheckpointWAL(ctx); err != nil {
		st.Close()
		return "", err
	}
	st.Close()
	dir := filepath.Join(paths.Runtime, "maintenance-backups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := "library-" + time.Now().Format("20060102-150405.000000000") + ".sqlite"
	dstPath := filepath.Join(dir, name)
	src, err := os.Open(paths.DB)
	if err != nil {
		return "", err
	}
	defer src.Close()
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return "", err
	}
	if err := dst.Close(); err != nil {
		return "", err
	}
	return dstPath, nil
}

func resolvePaths(baseDir string) (config.Paths, error) {
	if baseDir != "" {
		return config.LoadFromBase(baseDir)
	}
	return config.Load()
}

func openChecked(paths config.Paths, readOnly bool) (*store.Store, error) {
	st, err := store.OpenMaintenance(paths.DB, readOnly)
	if err != nil {
		return nil, err
	}
	version, err := st.SchemaVersion()
	if err != nil {
		st.Close()
		return nil, fmt.Errorf("读取数据库 schema 版本: %w", err)
	}
	latest := store.LatestSchemaVersion()
	if version != latest {
		st.Close()
		return nil, fmt.Errorf(
			"数据库 schema 版本为 %d，当前 itkit 需要 %d；请先启动当前版本 iphoto 完成迁移",
			version, latest)
	}
	return st, nil
}

func runCleanHistory(
	ctx context.Context, paths config.Paths, opt globalOptions, args []string,
	stdin io.Reader, stdout, stderr io.Writer,
) int {
	command := flag.NewFlagSet("itkit clean-history", flag.ContinueOnError)
	command.SetOutput(stderr)
	olderThan := command.String("older-than", "", "只选择开始时间早于该时长的终态批次（如 30d 或 720h）")
	command.Usage = func() {
		fmt.Fprintln(stderr, "用法: itkit [全局选项] clean-history [选项]")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "先列出可清理的终态导入批次，确认后删除批次及 import_items/import_album_groups。")
		fmt.Fprintln(stderr, "running 批次、资产、相册和手机同步账本不会被删除。")
		fmt.Fprintln(stderr)
		command.PrintDefaults()
	}
	if err := command.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if command.NArg() != 0 {
		command.Usage()
		return exitUsage
	}

	before := ""
	if *olderThan != "" {
		age, err := parseAge(*olderThan)
		if err != nil {
			fmt.Fprintln(stderr, "older-than 非法:", err)
			return exitUsage
		}
		before = time.Now().Add(-age).Format(store.TimeLayout)
	}

	st, err := openChecked(paths, true)
	if err != nil {
		fmt.Fprintln(stderr, "打开数据库失败:", err)
		return exitFailure
	}
	plan, err := st.PlanImportHistoryCleanup(ctx, before)
	st.Close()
	if err != nil {
		fmt.Fprintln(stderr, "生成预览失败:", err)
		return exitFailure
	}

	previewWriter := stdout
	if opt.asJSON {
		previewWriter = stderr
	}
	printHistoryPreview(previewWriter, plan, *olderThan)
	if len(plan.Batches) == 0 {
		if opt.asJSON {
			if err := writeJSON(stdout, historyOutput{Preview: plan}); err != nil {
				fmt.Fprintln(stderr, "输出失败:", err)
				return exitFailure
			}
		}
		return exitOK
	}
	if !confirm(stdin, stderr) {
		if opt.asJSON {
			if err := writeJSON(stdout, historyOutput{Cancelled: true, Preview: plan}); err != nil {
				fmt.Fprintln(stderr, "输出失败:", err)
				return exitFailure
			}
		} else {
			fmt.Fprintln(stdout, "已取消，未修改任何数据。")
		}
		return exitOK
	}
	if serviceRunning(ctx) {
		fmt.Fprintln(stderr, "iphoto 服务仍在运行，请先关闭服务再执行清理。")
		return exitUsage
	}

	ids := make([]int64, 0, len(plan.Batches))
	for _, batch := range plan.Batches {
		ids = append(ids, batch.ID)
	}
	writeStore, err := openChecked(paths, false)
	if err != nil {
		fmt.Fprintln(stderr, "重新打开数据库失败:", err)
		return exitFailure
	}
	result, err := writeStore.ApplyImportHistoryCleanup(ctx, ids)
	writeStore.Close()
	if err != nil {
		fmt.Fprintln(stderr, "清理失败，数据库事务已回滚:", err)
		return exitFailure
	}
	if opt.asJSON {
		if err := writeJSON(stdout, historyOutput{Applied: true, Preview: plan, Result: &result}); err != nil {
			fmt.Fprintln(stderr, "输出失败:", err)
			return exitFailure
		}
		return exitOK
	}
	fmt.Fprintf(stdout,
		"清理完成：删除导入批次 %d 个、明细 %d 行、相册分组 %d 行；置空手机历史批次引用 %d 个。\n",
		result.Batches, result.ImportItems, result.AlbumGroups, result.PhoneLastBatchRef)
	return exitOK
}

func runCleanDerived(
	ctx context.Context, paths config.Paths, opt globalOptions, args []string,
	stdin io.Reader, stdout, stderr io.Writer,
) int {
	command := flag.NewFlagSet("itkit clean-derived", flag.ContinueOnError)
	command.SetOutput(stderr)
	command.Usage = func() {
		fmt.Fprintln(stderr, "用法: itkit [全局选项] clean-derived")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "先列出没有对应资产记录的缩略图/预览图，确认后只删除这些派生缓存文件。")
		fmt.Fprintln(stderr)
		command.PrintDefaults()
	}
	if err := command.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if command.NArg() != 0 {
		command.Usage()
		return exitUsage
	}

	st, err := openChecked(paths, true)
	if err != nil {
		fmt.Fprintln(stderr, "打开数据库失败:", err)
		return exitFailure
	}
	plan, err := maintenance.PlanDerivedCleanup(ctx, st, paths)
	if err != nil {
		st.Close()
		fmt.Fprintln(stderr, "扫描失败:", err)
		return exitFailure
	}
	previewWriter := stdout
	if opt.asJSON {
		previewWriter = stderr
	}
	printDerivedPreview(previewWriter, plan)
	if len(plan.Orphans) == 0 {
		st.Close()
		if opt.asJSON {
			if err := writeJSON(stdout, derivedOutput{Preview: plan}); err != nil {
				fmt.Fprintln(stderr, "输出失败:", err)
				return exitFailure
			}
		}
		return exitOK
	}
	if !confirm(stdin, stderr) {
		st.Close()
		if opt.asJSON {
			if err := writeJSON(stdout, derivedOutput{Cancelled: true, Preview: plan}); err != nil {
				fmt.Fprintln(stderr, "输出失败:", err)
				return exitFailure
			}
		} else {
			fmt.Fprintln(stdout, "已取消，未修改任何文件。")
		}
		return exitOK
	}
	if serviceRunning(ctx) {
		st.Close()
		fmt.Fprintln(stderr, "iphoto 服务仍在运行，请先关闭服务再执行清理。")
		return exitUsage
	}
	result, err := maintenance.ApplyDerivedCleanup(ctx, st, paths, plan)
	st.Close()
	if err != nil {
		fmt.Fprintln(stderr, "清理失败:", err)
		return exitFailure
	}
	if opt.asJSON {
		if err := writeJSON(stdout, derivedOutput{Applied: true, Preview: plan, Result: &result}); err != nil {
			fmt.Fprintln(stderr, "输出失败:", err)
			return exitFailure
		}
	} else {
		printDerivedResult(stdout, result)
	}
	if result.Thumbs.Failed > 0 || result.Previews.Failed > 0 {
		return exitFailure
	}
	return exitOK
}

func parseAge(value string) (time.Duration, error) {
	if strings.HasSuffix(value, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(value, "d"))
		if err != nil || days <= 0 {
			return 0, fmt.Errorf("应为正数天数（如 30d）: %q", value)
		}
		duration := time.Duration(days) * 24 * time.Hour
		if duration <= 0 {
			return 0, fmt.Errorf("时长过大: %q", value)
		}
		return duration, nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, err
	}
	if duration <= 0 {
		return 0, fmt.Errorf("时长必须大于 0: %q", value)
	}
	return duration, nil
}

func confirm(stdin io.Reader, out io.Writer) bool {
	fmt.Fprint(out, "\n输入大写 Y 并回车确认执行清理；其他任意输入（包括小写 y）都将取消: ")
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	line = strings.TrimSuffix(line, "\n")
	line = strings.TrimSuffix(line, "\r")
	return line == "Y"
}

func printHistoryPreview(w io.Writer, plan store.ImportHistoryCleanupPlan, olderThan string) {
	fmt.Fprintln(w, "导入历史清理预览（尚未修改）")
	if olderThan != "" {
		fmt.Fprintf(w, "范围：开始时间早于 %s 的终态批次\n", olderThan)
	}
	for _, batch := range plan.Batches {
		finished := "-"
		if batch.FinishedAt != nil {
			finished = *batch.FinishedAt
		}
		fmt.Fprintf(w, "  #%d %s/%s %s %s → %s  明细=%d 分组=%d\n",
			batch.ID, batch.Source, batch.Mode, batch.Status, batch.StartedAt, finished,
			batch.ImportItems, batch.AlbumGroups)
	}
	fmt.Fprintf(w, "可清理：批次 %d 个，导入明细 %d 行，相册分组 %d 行；需置空手机 last_batch_id %d 个。\n",
		len(plan.Batches), plan.ImportItems, plan.AlbumGroups, plan.PhoneLastBatchRef)
	if plan.RunningBatches > 0 {
		fmt.Fprintf(w, "跳过：%d 个仍在运行的导入批次。\n", plan.RunningBatches)
	}
}

func printDerivedPreview(w io.Writer, plan maintenance.DerivedCleanupReport) {
	fmt.Fprintln(w, "缩略图/预览图孤儿缓存清理预览（尚未删除）")
	fmt.Fprintf(w, "缩略图：扫描 %d 个，保留 %d 个，可清理 %d 个，忽略 %d 个。\n",
		plan.Thumbs.Scanned, plan.Thumbs.Kept, plan.Thumbs.Orphans, plan.Thumbs.Ignored)
	fmt.Fprintf(w, "预览图：扫描 %d 个，保留 %d 个，可清理 %d 个，忽略 %d 个。\n",
		plan.Previews.Scanned, plan.Previews.Kept, plan.Previews.Orphans, plan.Previews.Ignored)
	const maxList = 200
	for i, file := range plan.Orphans {
		if i >= maxList {
			fmt.Fprintf(w, "  … 其余 %d 个孤儿文件未在终端展开\n", len(plan.Orphans)-maxList)
			break
		}
		fmt.Fprintf(w, "  [%s] %s（%d 字节）\n", file.Kind, file.Path, file.Size)
	}
}

func printDerivedResult(w io.Writer, report maintenance.DerivedCleanupReport) {
	fmt.Fprintf(w, "清理完成：删除缩略图 %d 个、预览图 %d 个；失败 %d 个。\n",
		report.Thumbs.Deleted, report.Previews.Deleted, report.Thumbs.Failed+report.Previews.Failed)
	for _, message := range report.Errors {
		fmt.Fprintln(w, "  失败:", message)
	}
}

func probeIPhotoService(ctx context.Context) bool {
	address := net.JoinHostPort(config.BindAddr, strconv.Itoa(config.Port))
	probeCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet,
		"http://"+address+"/api/health", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func writeJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
