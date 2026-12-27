package transcode

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"iphoto/internal/config"
	"iphoto/internal/importer"
	"iphoto/internal/media"
	"iphoto/internal/store"
	"iphoto/internal/sysinfo"
	"iphoto/internal/thumbs"
)

// QuoteItem 是某个资产的当前码率、推荐码率和空间预计。
type QuoteItem struct {
	Hash               string  `json:"hash"`
	OriginalName       string  `json:"original_name"`
	DurationMS         int64   `json:"duration_ms"`
	Width              int     `json:"width"`
	Height             int     `json:"height"`
	FPS                float64 `json:"fps"`
	ActualBitRate      int64   `json:"actual_bit_rate"`
	RecommendedBitRate int64   `json:"recommended_bit_rate"`
	TargetBitRate      int64   `json:"target_bit_rate"`
	EstimatedBytes     int64   `json:"estimated_bytes"`
	RequiredBytes      int64   `json:"required_bytes"`
	VideoCodec         string  `json:"video_codec"`
	Supported          bool    `json:"supported"`
	Reason             string  `json:"reason,omitempty"`
}

type Quote struct {
	Capabilities Capabilities `json:"capabilities"`
	Codec        string       `json:"codec"`
	Tier         string       `json:"tier"`
	Items        []QuoteItem  `json:"items"`
}

type Manager struct {
	store  *store.Store
	paths  config.Paths
	thumbs *thumbs.Queue
	log    *slog.Logger

	ctx        context.Context
	cancel     context.CancelFunc
	wake       chan struct{}
	wg         sync.WaitGroup
	mu         sync.Mutex
	cancelJobs map[string]context.CancelFunc
}

func NewManager(st *store.Store, paths config.Paths, q *thumbs.Queue, log *slog.Logger) *Manager {
	return &Manager{store: st, paths: paths, thumbs: q, log: log, wake: make(chan struct{}, 1), cancelJobs: map[string]context.CancelFunc{}}
}

// Start 恢复上次进程的中断状态并启动唯一的串行 worker。
func (m *Manager) Start(parent context.Context) {
	m.ctx, m.cancel = context.WithCancel(parent)
	m.recoverCommitting()
	_ = m.store.InterruptTranscodeJobs(context.Background())
	m.wg.Add(1)
	go m.loop()
	m.signal()
}

func (m *Manager) Wait() { m.wg.Wait() }
func (m *Manager) Stop() {
	if m.cancel != nil {
		m.cancel()
	}
	m.wg.Wait()
}

func (m *Manager) signal() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) loop() {
	defer m.wg.Done()
	for {
		if m.ctx.Err() != nil {
			return
		}
		job, ok, err := m.store.ClaimNextTranscodeJob(m.ctx)
		if err != nil {
			if m.ctx.Err() == nil {
				m.log.Error("领取转码任务失败", "err", err)
			}
			select {
			case <-m.ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		if ok {
			m.process(job)
			continue
		}
		select {
		case <-m.ctx.Done():
			return
		case <-m.wake:
		}
	}
}

func (m *Manager) probeAsset(ctx context.Context, hash string) (store.Asset, media.VideoProbe, error) {
	asset, err := m.store.GetAsset(ctx, hash)
	if err != nil {
		return asset, media.VideoProbe{}, err
	}
	if asset.Status != "ready" {
		return asset, media.VideoProbe{}, errors.New("资产不在可转码状态")
	}
	if !strings.HasPrefix(asset.Mime, "video/") {
		return asset, media.VideoProbe{}, errors.New("所选资产不是视频")
	}
	probe, err := media.ProbeVideo(ctx, m.paths.BlobPath(asset.RelPath))
	if err != nil {
		return asset, probe, err
	}
	if probe.FPS <= 0 {
		probe.FPS = 30
	}
	_ = m.store.PutVideoMetadata(ctx, hash, store.VideoMetadata{
		DurationMS: probe.DurationMS, VideoCodec: probe.VideoCodec, VideoBitRate: probe.VideoBitRate,
		AudioBitRate: probe.AudioBitRate, Width: probe.Width, Height: probe.Height,
	})
	return asset, probe, nil
}

func inputProblem(p media.VideoProbe) string {
	if p.VideoStreams != 1 {
		return "仅支持一条主视频流"
	}
	if p.SubtitleStreams > 0 {
		return "视频包含字幕轨，当前无法无损放入 MP4 转码结果"
	}
	pix := strings.ToLower(p.PixelFormat)
	if strings.Contains(pix, "10") || strings.Contains(pix, "12") || strings.Contains(pix, "16") {
		return "暂不支持 10 bit 及以上源视频"
	}
	transfer := strings.ToLower(p.ColorTransfer)
	primaries := strings.ToLower(p.ColorPrimaries)
	if transfer == "smpte2084" || transfer == "arib-std-b67" || primaries == "bt2020" {
		return "暂不支持 HDR 源视频"
	}
	return ""
}

func defaultCodecAndTier(caps Capabilities, codec, tier string) (string, string, error) {
	if codec == "" {
		codec = caps.DefaultCodec
	}
	if tier == "" {
		tier = TierHigh
	}
	if codec != CodecAV1 && codec != CodecH264 {
		return "", "", fmt.Errorf("未知编码格式: %s", codec)
	}
	if tier != TierHigh && tier != TierLow {
		return "", "", fmt.Errorf("未知码率档位: %s", tier)
	}
	if _, ok := encoderFor(caps, codec); !ok {
		return "", "", fmt.Errorf("ffmpeg 当前没有可用的 %s 编码器", codec)
	}
	return codec, tier, nil
}

// Preview 在开始任务前探测一组资产生成实际码率、推荐码率及空间预计，不创建任务。
func (m *Manager) Preview(ctx context.Context, hashes []string, codec, tier string, override int64) (Quote, error) {
	caps := DetectCapabilities(ctx)
	q := Quote{Capabilities: caps, Items: make([]QuoteItem, 0, len(hashes))}
	if !caps.Available {
		q.Codec, q.Tier = codec, tier
		for _, h := range hashes {
			q.Items = append(q.Items, QuoteItem{Hash: h, Reason: caps.Reason})
		}
		return q, nil
	}
	codec, tier, err := defaultCodecAndTier(caps, codec, tier)
	if err != nil {
		return q, err
	}
	q.Codec, q.Tier = codec, tier
	if override != 0 {
		if err := validTargetBitRate(override); err != nil {
			return q, err
		}
	}
	for _, hash := range hashes {
		item := QuoteItem{Hash: hash, TargetBitRate: override}
		asset, probe, err := m.probeAsset(ctx, hash)
		if err != nil {
			item.Reason = err.Error()
			q.Items = append(q.Items, item)
			continue
		}
		item.OriginalName = asset.OriginalName
		item.DurationMS = probe.DurationMS
		item.Width, item.Height, item.FPS = probe.Width, probe.Height, probe.FPS
		item.ActualBitRate = probe.VideoBitRate
		item.VideoCodec = probe.VideoCodec
		item.RecommendedBitRate = RecommendBitRate(codec, tier, probe.Width, probe.Height, probe.FPS, float64(probe.VideoBitRate))
		if item.TargetBitRate == 0 {
			item.TargetBitRate = item.RecommendedBitRate
		}
		item.EstimatedBytes = estimatedBytes(float64(item.TargetBitRate), float64(audioEstimate(probe, tier)), probe.DurationMS)
		item.RequiredBytes = requiredSpace(item.EstimatedBytes)
		item.Supported = true
		if problem := inputProblem(probe); problem != "" {
			item.Supported = false
			item.Reason = problem
		}
		if err := validTargetBitRate(item.TargetBitRate); err != nil {
			item.Supported = false
			item.Reason = err.Error()
		}
		q.Items = append(q.Items, item)
	}
	return q, nil
}

// CreateBatch 校验并持久化一组独立任务。目标码率为 0 时每项取自己的推荐值；
// 非 0 表示用户本次明确填写的统一目标值。
func (m *Manager) CreateBatch(ctx context.Context, hashes []string, codec, tier string, override int64) (store.TranscodeBatch, error) {
	if len(hashes) == 0 {
		return store.TranscodeBatch{}, errors.New("至少选择一个视频")
	}
	if len(hashes) > 500 {
		return store.TranscodeBatch{}, errors.New("一次最多选择 500 个视频")
	}
	caps := DetectCapabilities(ctx)
	if !caps.Available {
		return store.TranscodeBatch{}, errors.New(caps.Reason)
	}
	codec, tier, err := defaultCodecAndTier(caps, codec, tier)
	if err != nil {
		return store.TranscodeBatch{}, err
	}
	enc, _ := encoderFor(caps, codec)
	if override != 0 {
		if err := validTargetBitRate(override); err != nil {
			return store.TranscodeBatch{}, err
		}
	}
	now := time.Now().Format(store.TimeLayout)
	batch := store.TranscodeBatch{ID: newID(), CreatedAt: now, Jobs: make([]store.TranscodeJob, 0, len(hashes))}
	seen := map[string]bool{}
	for _, hash := range hashes {
		if seen[hash] {
			continue
		}
		seen[hash] = true
		if !importer.ValidateHash(hash) {
			return store.TranscodeBatch{}, fmt.Errorf("非法资产哈希: %s", hash)
		}
		active, err := m.store.ActiveTranscodeJobForAsset(ctx, hash)
		if err != nil {
			return store.TranscodeBatch{}, err
		}
		if active {
			return store.TranscodeBatch{}, fmt.Errorf("资产 %s 已有转码任务或正在等待空间", hash[:8])
		}
		asset, probe, err := m.probeAsset(ctx, hash)
		if err != nil {
			return store.TranscodeBatch{}, fmt.Errorf("%s: %w", hash[:8], err)
		}
		if problem := inputProblem(probe); problem != "" {
			return store.TranscodeBatch{}, fmt.Errorf("%s: %s", hash[:8], problem)
		}
		target := override
		if target == 0 {
			target = RecommendBitRate(codec, tier, probe.Width, probe.Height, probe.FPS, float64(probe.VideoBitRate))
		}
		if err := validTargetBitRate(target); err != nil {
			return store.TranscodeBatch{}, err
		}
		estimate := estimatedBytes(float64(target), float64(audioEstimate(probe, tier)), probe.DurationMS)
		batch.Jobs = append(batch.Jobs, store.TranscodeJob{
			ID: newID(), BatchID: batch.ID, AssetHash: hash, Codec: codec, Encoder: enc.Name,
			Tier: tier, TargetBitRate: target, EstimatedBytes: estimate, Status: "queued",
			CreatedAt: now,
		})
		_ = asset
	}
	if len(batch.Jobs) == 0 {
		return store.TranscodeBatch{}, errors.New("没有可转码的视频")
	}
	if err := m.store.CreateTranscodeBatch(ctx, batch); err != nil {
		return store.TranscodeBatch{}, err
	}
	m.signal()
	return batch, nil
}

// ListJobs 返回某资产的最远一次批次及该批次全部任务，供详情和批量状态展示。
func (m *Manager) ListJobs(ctx context.Context, hash string) (store.TranscodeBatch, bool, error) {
	jobs, err := m.store.ListTranscodeJobs(ctx, "")
	if err != nil {
		return store.TranscodeBatch{}, false, err
	}
	latest := ""
	for i := len(jobs) - 1; i >= 0; i-- {
		if jobs[i].AssetHash == hash {
			latest = jobs[i].BatchID
			break
		}
	}
	if latest == "" {
		return store.TranscodeBatch{}, false, nil
	}
	batch := store.TranscodeBatch{ID: latest, Jobs: []store.TranscodeJob{}}
	for _, j := range jobs {
		if j.BatchID == latest {
			if batch.CreatedAt == "" {
				batch.CreatedAt = j.CreatedAt
			}
			batch.Jobs = append(batch.Jobs, j)
		}
	}
	return batch, true, nil
}

// GetBatch 返回批次任务。
func (m *Manager) GetBatch(ctx context.Context, id string) (store.TranscodeBatch, error) {
	jobs, err := m.store.ListTranscodeJobs(ctx, id)
	if err != nil {
		return store.TranscodeBatch{}, err
	}
	if len(jobs) == 0 {
		return store.TranscodeBatch{}, sql.ErrNoRows
	}
	return store.TranscodeBatch{ID: id, CreatedAt: jobs[0].CreatedAt, Jobs: jobs}, nil
}

// Cancel 取消排队或运行中的任务；提交临界区不再接受取消。
func (m *Manager) Cancel(ctx context.Context, id string) error {
	job, err := m.store.GetTranscodeJob(ctx, id)
	if err != nil {
		return err
	}
	switch job.Status {
	case "queued", "blocked":
		now := time.Now().Format(store.TimeLayout)
		job.Status, job.Error, job.FinishedAt = "cancelled", "用户取消", &now
		return m.store.UpdateTranscodeJob(ctx, job)
	case "running", "verifying":
		m.mu.Lock()
		cancel := m.cancelJobs[id]
		m.mu.Unlock()
		if cancel == nil {
			return errors.New("任务当前不可取消")
		}
		cancel()
		return nil
	default:
		return fmt.Errorf("任务状态为 %s，无法取消", job.Status)
	}
}

func newID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func (m *Manager) updateJob(job *store.TranscodeJob, status string, progress int, msg, result, temp string, finished bool) {
	job.Status, job.Progress, job.Error, job.ResultHash, job.TempPath = status, progress, msg, result, temp
	if finished {
		now := time.Now().Format(store.TimeLayout)
		job.FinishedAt = &now
	}
	if err := m.store.UpdateTranscodeJob(context.Background(), *job); err != nil {
		m.log.Error("保存转码任务状态失败", "job", job.ID, "err", err)
	}
}

func (m *Manager) process(job store.TranscodeJob) {
	ctx, cancel := context.WithCancel(m.ctx)
	m.mu.Lock()
	m.cancelJobs[job.ID] = cancel
	m.mu.Unlock()
	defer func() {
		cancel()
		m.mu.Lock()
		delete(m.cancelJobs, job.ID)
		m.mu.Unlock()
	}()

	fail := func(msg string) {
		status := "failed"
		if ctx.Err() != nil {
			if m.ctx.Err() != nil {
				status = "interrupted"
				msg = "服务关闭，任务未提交"
			} else {
				status = "cancelled"
				msg = "用户取消"
			}
		}
		m.updateJob(&job, status, job.Progress, msg, "", job.TempPath, true)
		_ = os.RemoveAll(filepath.Join(m.paths.Temp, "transcode", job.ID))
	}

	if !sysinfo.SameFilesystem(m.paths.Temp, m.paths.Library) {
		m.updateJob(&job, "blocked", 0, "runtime 临时目录与 library 不在同一文件系统，无法安全转码", "", "", true)
		return
	}
	asset, probe, err := m.probeAsset(ctx, job.AssetHash)
	if err != nil {
		fail(err.Error())
		return
	}
	if problem := inputProblem(probe); problem != "" {
		fail(problem)
		return
	}
	free, err := sysinfo.FreeBytes(m.paths.Temp)
	if err != nil {
		fail("读取临时目录可用空间失败: " + err.Error())
		return
	}
	need := requiredSpace(job.EstimatedBytes)
	if free < uint64(need) {
		now := time.Now().Format(store.TimeLayout)
		job.Status, job.Progress, job.Error, job.FinishedAt = "blocked", 0,
			fmt.Sprintf("空间不足，未开始：需要约 %s，当前可用 %s", humanBytes(need), humanBytes(int64(free))), &now
		_ = m.store.UpdateTranscodeJob(context.Background(), job)
		return
	}
	tmpDir := filepath.Join(m.paths.Temp, "transcode", job.ID)
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		fail("创建临时目录失败: " + err.Error())
		return
	}
	tmpOut := filepath.Join(tmpDir, "output.mp4")
	_ = os.Remove(tmpOut)
	args := transcodeArgs(probe, job, m.paths.BlobPath(asset.RelPath), tmpOut)
	err = m.runFFmpeg(ctx, args, &job, probe.DurationMS)
	if err != nil {
		if ctx.Err() != nil {
			fail("取消")
		} else {
			fail("ffmpeg 转码失败: " + err.Error())
		}
		return
	}
	job.Progress = 99
	job.Status = "verifying"
	_ = m.store.UpdateTranscodeJob(context.Background(), job)
	result, err := media.ProbeVideo(ctx, tmpOut)
	if err != nil {
		fail("转码结果探测失败: " + err.Error())
		return
	}
	if result.VideoStreams != 1 || result.DurationMS <= 0 ||
		int64(float64(probe.DurationMS)*0.97) > result.DurationMS ||
		int64(float64(probe.DurationMS)*1.03) < result.DurationMS {
		fail("转码结果时长或视频流异常")
		return
	}
	newHash, size, err := importer.HashFile(tmpOut)
	if err != nil {
		fail("计算转码结果哈希失败: " + err.Error())
		return
	}
	if _, err := m.store.GetAsset(context.Background(), newHash); err == nil {
		fail("转码结果与库内已有资产内容相同，未自动合并")
		return
	} else if !errors.Is(err, sql.ErrNoRows) {
		fail("检查结果哈希失败: " + err.Error())
		return
	}
	relPath, storageName, err := importer.PlanTarget(m.paths.Blobs, asset.OriginalName, newHash)
	if err != nil {
		fail("规划结果路径失败: " + err.Error())
		return
	}
	finalAbs := m.paths.BlobPath(relPath)
	if err := os.Rename(tmpOut, finalAbs); err != nil {
		fail("发布转码结果失败: " + err.Error())
		return
	}
	_ = os.RemoveAll(tmpDir)
	job.ResultHash, job.TempPath = newHash, relPath
	job.Status, job.Progress = "committing", 99
	if err := m.store.UpdateTranscodeJob(context.Background(), job); err != nil {
		_ = os.Remove(finalAbs)
		fail("保存提交状态失败: " + err.Error())
		return
	}
	ext := filepath.Ext(asset.StorageName)
	if ext == "" {
		ext = filepath.Ext(asset.RelPath)
	}
	oldAbs := m.paths.BlobPath(asset.RelPath)
	trashAbs := filepath.Join(m.paths.Trash, asset.Hash+ext)
	if err := os.MkdirAll(m.paths.Trash, 0o755); err != nil {
		_ = os.Remove(finalAbs)
		fail("准备回收站失败: " + err.Error())
		return
	}
	if _, err := os.Stat(trashAbs); err == nil {
		_ = os.Remove(finalAbs)
		fail("回收站已有同一资产文件，拒绝覆盖")
		return
	}
	if err := os.Rename(oldAbs, trashAbs); err != nil {
		_ = os.Remove(finalAbs)
		fail("把原视频移入回收站失败: " + err.Error())
		return
	}
	now := time.Now().Format(store.TimeLayout)
	newWidth, newHeight := result.Width, result.Height
	_, err = m.store.ReplaceAssetContent(context.Background(), asset.Hash, newHash,
		storageName, relPath, size, "video/mp4", &newWidth, &newHeight, true, &now,
		&store.VideoMetadata{DurationMS: result.DurationMS, VideoCodec: result.VideoCodec,
			VideoBitRate: result.VideoBitRate, AudioBitRate: result.AudioBitRate,
			Width: result.Width, Height: result.Height, ProbedAt: now})
	if err != nil {
		_ = os.Rename(trashAbs, oldAbs)
		_ = os.Remove(finalAbs)
		fail("更新资产记录失败: " + err.Error())
		return
	}
	if m.thumbs != nil {
		m.thumbs.Enqueue(newHash, relPath)
	}
	m.updateJob(&job, "done", 100, "", newHash, "", true)
	m.log.Info("视频转码完成", "job", job.ID, "old", asset.Hash, "new", newHash)
}

func (m *Manager) runFFmpeg(ctx context.Context, args []string, job *store.TranscodeJob, durationMS int64) error {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return errors.New("未找到 ffmpeg")
	}
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	lastUpdate := time.Time{}
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		line := scanner.Text()
		value := ""
		for _, prefix := range []string{"out_time_us=", "out_time_ms="} {
			if strings.HasPrefix(line, prefix) {
				value = strings.TrimPrefix(line, prefix)
			}
		}
		if value == "" || durationMS <= 0 {
			continue
		}
		us, err := strconv.ParseInt(value, 10, 64)
		if err != nil || us < 0 {
			continue
		}
		progress := int(us / 1000 * 100 / durationMS)
		if progress > 99 {
			progress = 99
		}
		if time.Since(lastUpdate) > 400*time.Millisecond {
			job.Progress = progress
			_ = m.store.UpdateTranscodeJob(context.Background(), *job)
			lastUpdate = time.Now()
		}
	}
	waitErr := cmd.Wait()
	if waitErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 600 {
			msg = msg[len(msg)-600:]
		}
		if msg == "" {
			msg = waitErr.Error()
		}
		return errors.New(msg)
	}
	return nil
}

func transcodeArgs(probe media.VideoProbe, job store.TranscodeJob, input, output string) []string {
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-progress", "pipe:1", "-nostats", "-y"}
	vaapi := strings.HasSuffix(job.Encoder, "_vaapi")
	if vaapi {
		if dev, ok := vaapiDevice(); ok {
			args = append(args, "-vaapi_device", dev)
		}
	}
	args = append(args, "-i", input, "-map", "0:v:0", "-map", "0:a?")
	args = append(args, "-c:v", job.Encoder, "-b:v", strconv.FormatInt(job.TargetBitRate, 10),
		"-maxrate", strconv.FormatInt(int64(float64(job.TargetBitRate)*1.2), 10),
		"-bufsize", strconv.FormatInt(job.TargetBitRate*2, 10))
	if vaapi {
		args = append(args, "-vf", "format=nv12,hwupload")
	} else {
		args = append(args, "-pix_fmt", "yuv420p")
	}
	allAAC := len(probe.AudioCodecs) > 0
	for _, codec := range probe.AudioCodecs {
		if codec != "aac" {
			allAAC = false
		}
	}
	if len(probe.AudioCodecs) == 0 {
		// -map 0:a? 没有音轨时不产生流，不影响 -c:a 设置。
		args = append(args, "-an")
	} else if allAAC {
		args = append(args, "-c:a", "copy")
	} else {
		audioRate := "128k"
		if job.Tier == TierHigh {
			audioRate = "192k"
		}
		args = append(args, "-c:a", "aac", "-b:a", audioRate)
	}
	args = append(args, "-movflags", "+faststart", output)
	return args
}

func humanBytes(n int64) string {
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

// recoverCommitting 处理上次进程在发布结果/移动原文件之后、数据库尚未记录完成的提交。
// 新资产已存在则只补上完成状态；没有数据库结果时清理孤儿结果并恢复唯一原文件。
func (m *Manager) recoverCommitting() {
	jobs, err := m.store.ListTranscodeJobs(context.Background(), "")
	if err != nil {
		m.log.Error("读取待恢复转码任务失败", "err", err)
		return
	}
	for _, job := range jobs {
		if job.Status != "committing" {
			continue
		}
		old, oldErr := m.store.GetAsset(context.Background(), job.AssetHash)
		newAsset, newErr := m.store.GetAsset(context.Background(), job.ResultHash)
		if newErr == nil && oldErr == nil && old.Status == "trashed" {
			m.updateJob(&job, "done", 100, "", newAsset.Hash, "", true)
			continue
		}
		if oldErr == nil && old.Status == "ready" {
			ext := filepath.Ext(old.StorageName)
			trashAbs := filepath.Join(m.paths.Trash, old.Hash+ext)
			oldAbs := m.paths.BlobPath(old.RelPath)
			if _, err := os.Stat(oldAbs); os.IsNotExist(err) {
				_ = os.Rename(trashAbs, oldAbs)
			}
			if job.TempPath != "" {
				_ = os.Remove(m.paths.BlobPath(job.TempPath))
			}
			m.updateJob(&job, "interrupted", job.Progress, "进程中断，已恢复原视频", "", "", true)
			continue
		}
		m.updateJob(&job, "interrupted", job.Progress, "进程中断，任务未提交", "", "", true)
	}
}
