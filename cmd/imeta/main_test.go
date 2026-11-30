package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"iphoto/internal/metadata"
)

// buildTestPNG 现场构造一个最小的 PNG：签名 + IHDR + tEXt + IEND。
// 测试不依赖仓库内的真实图片。
func buildTestPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})

	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], 1) // width
	binary.BigEndian.PutUint32(ihdr[4:8], 1) // height
	ihdr[8] = 8                              // bit depth
	ihdr[9] = 2                              // color type: truecolor

	writeTestChunk(t, &buf, "IHDR", ihdr)
	writeTestChunk(t, &buf, "tEXt", []byte("Comment\x00hello meta"))
	writeTestChunk(t, &buf, "IEND", nil)
	return buf.Bytes()
}

func writeTestChunk(t *testing.T, w *bytes.Buffer, typ string, data []byte) {
	t.Helper()
	var header [8]byte
	binary.BigEndian.PutUint32(header[0:4], uint32(len(data)))
	copy(header[4:8], typ)
	w.Write(header[:])
	w.Write(data)
	crc := crc32.NewIEEE()
	crc.Write([]byte(typ))
	crc.Write(data)
	var sum [4]byte
	binary.BigEndian.PutUint32(sum[:], crc.Sum32())
	w.Write(sum[:])
}

// buildTestJPEG 现场构造一个最小的 JPEG：SOI + COM + EOI。
func buildTestJPEG() []byte {
	payload := []byte("hello comment")
	buf := []byte{0xFF, 0xD8, 0xFF, 0xFE, 0x00, byte(len(payload) + 2)}
	buf = append(buf, payload...)
	buf = append(buf, 0xFF, 0xD9)
	return buf
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRunSingleFileText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "photo.png")
	writeFile(t, path, buildTestPNG(t))

	var stdout, stderr bytes.Buffer
	code := run([]string{path}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}
	output := stdout.String()
	for _, want := range []string{"格式: png", "块: 3", "文本[Comment]: hello meta"} {
		if !strings.Contains(output, want) {
			t.Errorf("输出缺少 %q:\n%s", want, output)
		}
	}
}

func TestRunSingleFileJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "photo.jpg")
	writeFile(t, path, buildTestJPEG())

	var stdout, stderr bytes.Buffer
	code := run([]string{"-json", path}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}

	var rep metadata.Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("JSON 解析失败: %v\n%s", err, stdout.String())
	}
	if rep.Format != "jpeg" {
		t.Fatalf("format = %q, want jpeg", rep.Format)
	}
	if rep.FileSize != int64(len(buildTestJPEG())) {
		t.Fatalf("file_size = %d, want %d", rep.FileSize, len(buildTestJPEG()))
	}
}

func TestRunDirectoryRecursesAndSkipsUnsupported(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.png"), buildTestPNG(t))
	writeFile(t, filepath.Join(root, "sub", "b.jpg"), buildTestJPEG())
	writeFile(t, filepath.Join(root, "skip.gif"), []byte("GIF89a not supported"))
	writeFile(t, filepath.Join(root, "notes.txt"), []byte("plain text"))
	writeFile(t, filepath.Join(root, ".hidden.png"), buildTestPNG(t))

	var stdout, stderr bytes.Buffer
	code := run([]string{"-json", root}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}

	var out dirReport
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("JSON 解析失败: %v\n%s", err, stdout.String())
	}
	if out.Total != 2 || out.Parsed != 2 || out.Failed != 0 {
		t.Fatalf("total/parsed/failed = %d/%d/%d, want 2/2/0", out.Total, out.Parsed, out.Failed)
	}
	if out.Skipped != 2 {
		t.Fatalf("skipped = %d, want 2（gif + txt）", out.Skipped)
	}
	if len(out.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(out.Items))
	}
	for _, item := range out.Items {
		if item.Report == nil || item.Error != "" {
			t.Fatalf("条目 %q 缺少 report: %+v", item.Path, item)
		}
		if strings.Contains(item.Path, ".hidden") {
			t.Fatalf("隐藏文件不应被解析: %s", item.Path)
		}
	}
}

func TestRunDirectoryTextSummary(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.png"), buildTestPNG(t))
	writeFile(t, filepath.Join(root, "skip.bin"), []byte("not an image"))

	var stdout, stderr bytes.Buffer
	code := run([]string{root}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}
	output := stdout.String()
	for _, want := range []string{"目录:", "共 1 个 PNG/JPEG：解析成功 1，失败 0；跳过 1 个非 PNG/JPEG 文件。", "文本[Comment]: hello meta"} {
		if !strings.Contains(output, want) {
			t.Errorf("输出缺少 %q:\n%s", want, output)
		}
	}
}

func TestRunUnsupportedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clip.mp4")
	writeFile(t, path, []byte("\x00\x00\x00\x18ftypmp42"))

	var stdout, stderr bytes.Buffer
	code := run([]string{path}, &stdout, &stderr)
	if code != exitFailure {
		t.Fatalf("exit = %d, want %d", code, exitFailure)
	}
	if !strings.Contains(stderr.String(), "不支持的格式") {
		t.Fatalf("stderr = %q, want 不支持的格式", stderr.String())
	}
}

func TestRunDirectoryReportsTruncatedPNG(t *testing.T) {
	root := t.TempDir()
	// 只有 PNG 签名，容器层会判定为截断。
	writeFile(t, filepath.Join(root, "broken.png"), []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})

	var stdout, stderr bytes.Buffer
	code := run([]string{root}, &stdout, &stderr)
	if code != exitFailure {
		t.Fatalf("exit = %d, want %d", code, exitFailure)
	}
	if !strings.Contains(stdout.String(), "!!") {
		t.Fatalf("输出应包含失败条目:\n%s", stdout.String())
	}
}

func TestRunUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(nil, &stdout, &stderr); code != exitUsage {
		t.Fatalf("无参数 exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "用法: imeta") {
		t.Fatalf("stderr 缺少用法说明: %q", stderr.String())
	}
}
