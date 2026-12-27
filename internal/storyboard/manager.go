// Package storyboard 按视频内部时间点直接定位取帧，并合并为一张本地阅览用故事板。
package storyboard

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"iphoto/internal/config"
	"iphoto/internal/media"
	"iphoto/internal/store"
)

const (
	cacheVersion = "v1"
	cellLongEdge = 960
)

type Status struct {
	State      string `json:"state"` // ready | pending | unavailable | failed
	Message    string `json:"message,omitempty"`
	ImageURL   string `json:"image_url,omitempty"`
	ImageCount int    `json:"image_count,omitempty"`
	Columns    int    `json:"columns,omitempty"`
	Rows       int    `json:"rows,omitempty"`
	CellWidth  int    `json:"cell_width,omitempty"`
	CellHeight int    `json:"cell_height,omitempty"`
}

type cachedState struct {
	status Status
	at     time.Time
}

type Manager struct {
	store *store.Store
	paths config.Paths
	log   *slog.Logger

	mu       sync.Mutex
	inFlight map[string]bool
	states   map[string]cachedState
	sem      chan struct{}
}

func NewManager(st *store.Store, paths config.Paths, log *slog.Logger) *Manager {
	return &Manager{store: st, paths: paths, log: log, inFlight: map[string]bool{},
		states: map[string]cachedState{}, sem: make(chan struct{}, 2)}
}

func imageURL(hash string) string {
	return "/api/assets/" + hash + "/storyboard/image?" + cacheVersion
}

// Ensure 触发一次按需生成并立即返回当前状态。同一哈希同时最多一份工作。
func (m *Manager) Ensure(hash, relPath string) Status {
	path := m.paths.StoryboardPath(hash)
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		return m.readyStatus(hash)
	}
	if meta, err := m.store.GetVideoMetadata(context.Background(), hash); err == nil && meta.DurationMS > 0 && meta.DurationMS < 1000 {
		return Status{State: "unavailable", Message: "视频不足一秒，继续使用原封面"}
	}
	m.mu.Lock()
	if m.inFlight[hash] {
		m.mu.Unlock()
		return Status{State: "pending", Message: "正在生成故事板"}
	}
	if st, ok := m.states[hash]; ok && st.status.State == "failed" && time.Since(st.at) < 30*time.Second {
		m.mu.Unlock()
		return st.status
	}
	m.inFlight[hash] = true
	m.mu.Unlock()
	go m.generate(hash, relPath)
	return Status{State: "pending", Message: "正在生成故事板"}
}

func (m *Manager) readyStatus(hash string) Status {
	st := Status{State: "ready", ImageURL: imageURL(hash)}
	if meta, err := m.store.GetVideoMetadata(context.Background(), hash); err == nil {
		if p, err := makePlan(meta.DurationMS, meta.Width, meta.Height); err == nil {
			st.ImageCount, st.Columns, st.Rows = p.n, p.cols, p.rows
			st.CellWidth, st.CellHeight = p.cellW, p.cellH
		}
	}
	return st
}

// File 返回已生成的图片路径，不负责开始生成。
func (m *Manager) File(hash string) (string, bool) {
	path := m.paths.StoryboardPath(hash)
	info, err := os.Stat(path)
	return path, err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func (m *Manager) generate(hash, relPath string) {
	defer func() {
		m.mu.Lock()
		delete(m.inFlight, hash)
		m.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	_, _ = m.GenerateNow(ctx, hash, relPath)
}

// GenerateNow 同步生成一个故事板。供离线 itkit 与按需后台任务共用；生成成功后
// 文件已经落在缓存路径。视频不足一秒时返回 unavailable 状态而不是错误。
func (m *Manager) GenerateNow(ctx context.Context, hash, relPath string) (Status, error) {
	if _, ok := m.File(hash); ok {
		return m.readyStatus(hash), nil
	}
	select {
	case m.sem <- struct{}{}:
		defer func() { <-m.sem }()
	case <-ctx.Done():
		return Status{State: "failed", Message: "生成故事板被取消"}, ctx.Err()
	}
	status := m.build(ctx, hash, relPath)
	status.ImageURL = ""
	if status.State == "ready" {
		status.ImageURL = imageURL(hash)
	}
	m.mu.Lock()
	m.states[hash] = cachedState{status: status, at: time.Now()}
	m.mu.Unlock()
	if status.State == "failed" {
		return status, errors.New(status.Message)
	}
	return status, nil
}

func (m *Manager) build(ctx context.Context, hash, relPath string) Status {
	src := m.paths.BlobPath(relPath)
	probe, err := media.ProbeVideo(ctx, src)
	if err != nil {
		return Status{State: "failed", Message: "读取视频时长失败: " + err.Error()}
	}
	_ = m.store.PutVideoMetadata(context.Background(), hash, store.VideoMetadata{
		DurationMS: probe.DurationMS, VideoCodec: probe.VideoCodec, VideoBitRate: probe.VideoBitRate,
		AudioBitRate: probe.AudioBitRate, Width: probe.Width, Height: probe.Height,
	})
	if probe.DurationMS < 1000 {
		return Status{State: "unavailable", Message: "视频不足一秒，继续使用原封面"}
	}
	plan, err := makePlan(probe.DurationMS, probe.Width, probe.Height)
	if err != nil {
		return Status{State: "unavailable", Message: err.Error()}
	}
	tmpDir := filepath.Join(m.paths.Temp, "storyboards", hash)
	_ = os.RemoveAll(tmpDir)
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return Status{State: "failed", Message: "创建故事板临时目录失败: " + err.Error()}
	}
	defer os.RemoveAll(tmpDir)

	frames := make([]string, 0, plan.n)
	for i, at := range plan.timesMS {
		frame := filepath.Join(tmpDir, fmt.Sprintf("frame-%02d.jpg", i))
		if err := extractFrame(ctx, src, at, frame, plan.cellW, plan.cellH); err != nil {
			return Status{State: "failed", Message: fmt.Sprintf("第 %d 张截图失败: %v", i+1, err)}
		}
		frames = append(frames, frame)
	}
	out := filepath.Join(tmpDir, "storyboard.jpg")
	if err := compose(frames, out, plan); err != nil {
		return Status{State: "failed", Message: "合并故事板失败: " + err.Error()}
	}
	final := m.paths.StoryboardPath(hash)
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return Status{State: "failed", Message: "创建故事板缓存目录失败: " + err.Error()}
	}
	if err := os.Rename(out, final); err != nil {
		return Status{State: "failed", Message: "保存故事板失败: " + err.Error()}
	}
	return Status{State: "ready", ImageURL: imageURL(hash), ImageCount: plan.n,
		Columns: plan.cols, Rows: plan.rows, CellWidth: plan.cellW, CellHeight: plan.cellH}
}

type plan struct {
	n       int
	cols    int
	rows    int
	timesMS []int64
	cellW   int
	cellH   int
}

// makePlan 实现文档中的时长分档、网格和时间点。所有时间都严格在首尾之内。
func makePlan(durationMS int64, width, height int) (plan, error) {
	var p plan
	switch {
	case durationMS < 1000:
		return p, errors.New("视频不足一秒，不生成故事板")
	case durationMS < 10000:
		p.n = int(durationMS / 1000)
		p.cols = (p.n + 1) / 2
		p.rows = 2
		if p.cols == 1 {
			p.rows = 1
		}
	case durationMS < 16000:
		p.n, p.cols, p.rows = 9, 3, 3
	case durationMS < 25000:
		p.n, p.cols, p.rows = 16, 4, 4
	default:
		p.n, p.cols, p.rows = 25, 5, 5
	}
	if p.n < 1 {
		return p, errors.New("视频不足一秒，不生成故事板")
	}
	if durationMS < 10000 {
		for i := 0; i < p.n; i++ {
			p.timesMS = append(p.timesMS, 500+int64(i)*1000)
		}
	} else {
		for i := 0; i < p.n; i++ {
			p.timesMS = append(p.timesMS, 500+int64(i)*(durationMS-1000)/int64(p.n-1))
		}
	}
	if width <= 0 || height <= 0 {
		return p, errors.New("无法取得视频宽高，不能生成故事板")
	}
	if width >= height {
		p.cellW = cellLongEdge
		p.cellH = evenAtLeastTwo(int(math.Round(float64(height) * cellLongEdge / float64(width))))
	} else {
		p.cellH = cellLongEdge
		p.cellW = evenAtLeastTwo(int(math.Round(float64(width) * cellLongEdge / float64(height))))
	}
	return p, nil
}

func evenAtLeastTwo(n int) int {
	if n < 2 {
		return 2
	}
	if n%2 != 0 {
		return n + 1
	}
	return n
}

func extractFrame(ctx context.Context, src string, atMS int64, out string, w, h int) error {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return errors.New("未找到 ffmpeg")
	}
	sec := strconv.FormatFloat(float64(atMS)/1000.0, 'f', 3, 64)
	filter := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:black", w, h, w, h)
	// -ss 必须在 -i 前：直接定位后只解码目标附近，不对全片使用 select/fps/tile 滤镜。
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "error",
		"-y", "-ss", sec, "-i", src, "-frames:v", "1", "-vf", filter, "-q:v", "2", out)
	output, err := cmd.CombinedOutput()
	if err != nil {
		msg := string(output)
		if len(msg) > 300 {
			msg = msg[len(msg)-300:]
		}
		return fmt.Errorf("%w: %s", err, msg)
	}
	info, err := os.Stat(out)
	if err != nil || info.Size() == 0 {
		return errors.New("ffmpeg 未生成截图")
	}
	return nil
}

func compose(frames []string, out string, p plan) error {
	sheet := image.NewRGBA(image.Rect(0, 0, p.cols*p.cellW, p.rows*p.cellH))
	draw.Draw(sheet, sheet.Bounds(), image.Black, image.Point{}, draw.Src)
	for i, path := range frames {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		img, err := jpeg.Decode(f)
		f.Close()
		if err != nil {
			return err
		}
		x, y := (i%p.cols)*p.cellW, (i/p.cols)*p.cellH
		draw.Draw(sheet, image.Rect(x, y, x+p.cellW, y+p.cellH), img, img.Bounds().Min, draw.Over)
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	if err := jpeg.Encode(f, sheet, &jpeg.Options{Quality: 90}); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Plan 供测试验证时间点和网格，不访问文件。
func Plan(durationMS int64, width, height int) (int, int, int, []int64, error) {
	p, err := makePlan(durationMS, width, height)
	if err != nil {
		return 0, 0, 0, nil, err
	}
	return p.cols, p.rows, p.n, p.timesMS, nil
}
