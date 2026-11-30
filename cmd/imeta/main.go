// Command imeta 读取 PNG/JPEG 图片的容器结构与元数据。
//
// 用法：
//
//	imeta [选项] <图片文件或目录>
//
// 传入文件时输出该文件的报告；传入目录时递归解析其中所有 PNG/JPEG
// （按魔数识别，不依赖扩展名），其它文件计入 skipped。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"iphoto/internal/metadata"
)

const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2

	defaultMaxChunkSize    int64 = 4 << 20  // 4 MiB，与 metadata 库默认值一致
	defaultDecompressLimit int64 = 64 << 20 // 64 MiB，与 metadata 库默认值一致
)

type options struct {
	asJSON          bool
	maxChunkSize    int64
	decompressLimit int64
	noCRC           bool
	noPrintable     bool
	timeout         time.Duration
}

// fileResult 是目录模式下单个文件的解析结果：report 与 error 二选一。
type fileResult struct {
	Path   string           `json:"path"`
	Report *metadata.Report `json:"report,omitempty"`
	Error  string           `json:"error,omitempty"`
}

// dirReport 是目录模式 -json 的输出信封。
type dirReport struct {
	Root    string       `json:"root"`
	Total   int          `json:"total"`
	Parsed  int          `json:"parsed"`
	Failed  int          `json:"failed"`
	Skipped int          `json:"skipped"`
	Items   []fileResult `json:"items"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	var opt options
	flags := flag.NewFlagSet("imeta", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.BoolVar(&opt.asJSON, "json", false, "以 JSON 输出完整报告")
	flags.Int64Var(&opt.maxChunkSize, "max-chunk-size", defaultMaxChunkSize, "单个块读入内存的上限（字节）")
	flags.Int64Var(&opt.decompressLimit, "decompress-limit", defaultDecompressLimit, "zlib 解压输出上限（字节）")
	flags.BoolVar(&opt.noCRC, "no-crc", false, "跳过 PNG CRC 校验")
	flags.BoolVar(&opt.noPrintable, "no-printable", false, "不为未知块提取可打印字符串")
	flags.DurationVar(&opt.timeout, "timeout", 0, "整体超时（如 30s）；0 表示不限")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "用法: imeta [选项] <图片文件或目录>")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "递归解析目录下所有 PNG/JPEG 图片（按魔数识别）。")
		fmt.Fprintln(stderr)
		flags.PrintDefaults()
	}

	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return exitUsage
	}

	path := flags.Arg(0)
	info, err := os.Stat(path)
	if err != nil {
		fmt.Fprintln(stderr, "读取路径失败:", err)
		return exitFailure
	}

	ctx := context.Background()
	if opt.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opt.timeout)
		defer cancel()
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()

	metaOpts := []metadata.Option{
		metadata.WithMaxChunkSize(opt.maxChunkSize),
		metadata.WithDecompressLimit(opt.decompressLimit),
	}
	if opt.noCRC {
		metaOpts = append(metaOpts, metadata.WithCRCVerify(false))
	}
	if opt.noPrintable {
		metaOpts = append(metaOpts, metadata.WithPrintableExtraction(false))
	}

	switch {
	case info.IsDir():
		return runDir(ctx, path, opt, metaOpts, stdout, stderr)
	case info.Mode().IsRegular():
		return runFile(ctx, path, opt, metaOpts, stdout, stderr)
	default:
		fmt.Fprintln(stderr, "不是普通文件或目录:", path)
		return exitFailure
	}
}

func runFile(ctx context.Context, path string, opt options, metaOpts []metadata.Option, stdout, stderr io.Writer) int {
	rep, err := metadata.ExtractFile(ctx, path, metaOpts...)
	if err != nil {
		if errors.Is(err, metadata.ErrUnsupportedFormat) {
			fmt.Fprintf(stderr, "不支持的格式（仅 PNG/JPEG）: %s\n", path)
		} else {
			fmt.Fprintf(stderr, "解析失败: %s: %v\n", path, err)
		}
		return exitFailure
	}
	if opt.asJSON {
		if err := writeJSON(stdout, rep); err != nil {
			fmt.Fprintln(stderr, "输出失败:", err)
			return exitFailure
		}
		return exitOK
	}
	printReport(stdout, path, rep)
	return exitOK
}

func runDir(ctx context.Context, root string, opt options, metaOpts []metadata.Option, stdout, stderr io.Writer) int {
	out := dirReport{Root: root, Items: make([]fileResult, 0, 32)}
	walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if path == root {
				return err
			}
			out.Failed++
			out.Items = append(out.Items, fileResult{Path: path, Error: "无法读取: " + err.Error()})
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if path == root {
			return nil
		}

		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			// 与导入扫描一致：隐藏文件/目录不参与。
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		// WalkDir 本身不跟随符号链接，这里显式跳过链接条目。
		if entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			out.Skipped++
			return nil
		}

		format, detectErr := detectFile(path)
		if detectErr != nil {
			out.Failed++
			out.Items = append(out.Items, fileResult{Path: path, Error: detectErr.Error()})
			return nil
		}
		if format == metadata.FormatUnknown {
			out.Skipped++
			return nil
		}

		rep, extractErr := metadata.ExtractFile(ctx, path, metaOpts...)
		if extractErr != nil {
			out.Failed++
			out.Items = append(out.Items, fileResult{Path: path, Error: extractErr.Error()})
			return nil
		}
		out.Parsed++
		out.Items = append(out.Items, fileResult{Path: path, Report: rep})
		return nil
	})
	if walkErr != nil {
		if errors.Is(walkErr, context.Canceled) || errors.Is(walkErr, context.DeadlineExceeded) {
			fmt.Fprintln(stderr, "已中断:", walkErr)
		} else {
			fmt.Fprintln(stderr, "扫描失败:", walkErr)
		}
		return exitFailure
	}

	out.Total = out.Parsed + out.Failed
	sort.SliceStable(out.Items, func(i, j int) bool { return out.Items[i].Path < out.Items[j].Path })

	if opt.asJSON {
		if err := writeJSON(stdout, out); err != nil {
			fmt.Fprintln(stderr, "输出失败:", err)
			return exitFailure
		}
	} else {
		fmt.Fprintf(stdout, "目录: %s\n\n", root)
		for _, item := range out.Items {
			if item.Error != "" {
				fmt.Fprintf(stdout, "!! %s\n   %s\n\n", item.Path, item.Error)
				continue
			}
			printReport(stdout, item.Path, item.Report)
		}
		fmt.Fprintf(stdout, "共 %d 个 PNG/JPEG：解析成功 %d，失败 %d；跳过 %d 个非 PNG/JPEG 文件。\n",
			out.Total, out.Parsed, out.Failed, out.Skipped)
	}

	if out.Failed > 0 {
		return exitFailure
	}
	return exitOK
}

func detectFile(path string) (metadata.Format, error) {
	f, err := os.Open(path)
	if err != nil {
		return metadata.FormatUnknown, err
	}
	defer f.Close()
	return metadata.Detect(f)
}

func writeJSON(w io.Writer, v any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(v)
}

func printReport(w io.Writer, path string, rep *metadata.Report) {
	fmt.Fprintf(w, "%s\n", path)
	fmt.Fprintf(w, "  格式: %s  大小: %s  块: %d  错误: %d\n",
		rep.Format, formatBytes(rep.FileSize), len(rep.Chunks), len(rep.Errors))

	for _, c := range rep.Chunks {
		switch data := c.Data.(type) {
		case *metadata.ExifData:
			fmt.Fprintf(w, "  EXIF: %s\n", exifSummary(data))
		case *metadata.XMPData:
			fmt.Fprintf(w, "  XMP: %d 字节（%s）\n", data.PacketLength, data.Encoding)
		case *metadata.ICCData:
			fmt.Fprintf(w, "  ICC: %s / %s，%d 个 tag\n",
				cleanOneLine(data.Header.ColorSpace), cleanOneLine(data.Header.PCS), len(data.Tags))
		case *metadata.IPTCData:
			fmt.Fprintf(w, "  IPTC: %d 个数据集\n", len(data.Datasets))
		case *metadata.PNGTextData:
			fmt.Fprintf(w, "  文本[%s]: %s\n", cleanOneLine(data.Keyword), truncate(cleanOneLine(data.Text), 120))
		case *metadata.COMData:
			fmt.Fprintf(w, "  JPEG 注释: %s\n", truncate(cleanOneLine(data.Text), 120))
		}
	}

	unknown := 0
	for _, c := range rep.Chunks {
		if c.RecognizedAs == nil && c.Type != "IDAT" && (c.RawHex != "" || c.Printable != "") {
			unknown++
		}
	}
	if unknown > 0 {
		fmt.Fprintf(w, "  未知块: %d 个（未识别，完整字节见 -json）\n", unknown)
	}
	for _, e := range rep.Errors {
		fmt.Fprintf(w, "  ! offset %d [%s]: %s\n", e.ChunkOffset, e.Stage, cleanOneLine(e.Message))
	}
	fmt.Fprintln(w)
}

func exifSummary(e *metadata.ExifData) string {
	if e == nil {
		return ""
	}
	parts := make([]string, 0, 4)
	add := func(label string, ifd map[string]any, key string) {
		if v, ok := ifd[key]; ok {
			if text := formatValue(v); text != "" {
				parts = append(parts, label+"="+text)
			}
		}
	}
	add("Make", e.IFD0, "Make")
	add("Model", e.IFD0, "Model")
	add("DateTimeOriginal", e.ExifIFD, "DateTimeOriginal")
	add("DateTime", e.IFD0, "DateTime")
	if len(parts) > 0 {
		return strings.Join(parts, " ")
	}
	return fmt.Sprintf("已解析（IFD0 %d / Exif %d / GPS %d）", len(e.IFD0), len(e.ExifIFD), len(e.GPSIFD))
}

func formatValue(v any) string {
	switch value := v.(type) {
	case nil:
		return ""
	case string:
		return cleanOneLine(value)
	case []any:
		parts := make([]string, 0, len(value))
		for _, item := range value {
			parts = append(parts, formatValue(item))
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		num, hasNum := value["num"]
		den, hasDen := value["den"]
		if hasNum && hasDen {
			return fmt.Sprintf("%v/%v", num, den)
		}
		b, err := json.Marshal(value)
		if err != nil {
			return fmt.Sprint(value)
		}
		return string(b)
	default:
		return fmt.Sprint(value)
	}
}

func cleanOneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncate(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

func formatBytes(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	div, exp := int64(unit), 0
	for n := size / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(size)/float64(div), "KMGTPE"[exp])
}
