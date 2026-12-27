package transcode

import (
	"context"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"iphoto/internal/media"
)

const (
	TierHigh  = "high"
	TierLow   = "low"
	CodecAV1  = "av1"
	CodecH264 = "h264"
)

// 码率系数集中定义在这里，便于用真实样片校准。
// 单位是每像素每帧分配的比特数。
var bitRateK = map[string]map[string]float64{
	CodecAV1:  {TierHigh: 0.065, TierLow: 0.022},
	CodecH264: {TierHigh: 0.110, TierLow: 0.040},
}

var bitRateLimits = map[string]map[string][2]int64{
	CodecAV1:  {TierHigh: {300_000, 45_000_000}, TierLow: {150_000, 15_000_000}},
	CodecH264: {TierHigh: {300_000, 60_000_000}, TierLow: {200_000, 20_000_000}},
}

// Encoder 是 ffmpeg -encoders 列表中被识别为可用的一个编码器。
type Encoder struct {
	Codec    string `json:"codec"`
	Name     string `json:"name"`
	Hardware bool   `json:"hardware"`
}

// Capabilities 是转码面板需要的能力信息。硬件只按列表判断，不试编码。
type Capabilities struct {
	Available    bool      `json:"available"`
	Reason       string    `json:"reason,omitempty"`
	Encoders     []Encoder `json:"encoders"`
	DefaultCodec string    `json:"default_codec"`
	DefaultTier  string    `json:"default_tier"`
}

var encoderCandidates = map[string][]struct {
	Name     string
	Hardware bool
}{
	CodecAV1: {
		{"av1_videotoolbox", true}, {"av1_nvenc", true}, {"av1_qsv", true},
		{"av1_amf", true}, {"av1_vaapi", true}, {"libsvtav1", false}, {"libaom-av1", false},
	},
	CodecH264: {
		{"h264_videotoolbox", true}, {"h264_nvenc", true}, {"h264_qsv", true},
		{"h264_amf", true}, {"h264_vaapi", true}, {"libx264", false},
	},
}

// DetectCapabilities 读取 ffmpeg 编码器列表并选出每种格式优先使用的编码器。
func DetectCapabilities(ctx context.Context) Capabilities {
	caps := Capabilities{Encoders: []Encoder{}, DefaultTier: TierHigh}
	ffmpeg, ferr := exec.LookPath("ffmpeg")
	_, perr := exec.LookPath("ffprobe")
	if ferr != nil {
		caps.Reason = "未找到 ffmpeg，无法转码"
		return caps
	}
	if perr != nil {
		caps.Reason = "未找到 ffprobe，无法检查转码输入和结果"
		return caps
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(probeCtx, ffmpeg, "-hide_banner", "-encoders").CombinedOutput()
	if err != nil {
		caps.Reason = "无法读取 ffmpeg 编码器列表: " + err.Error()
		return caps
	}
	listed := parseEncoderList(string(out))
	selected := map[string]Encoder{}
	for _, codec := range []string{CodecAV1, CodecH264} {
		for _, candidate := range encoderCandidates[codec] {
			if _, ok := listed[candidate.Name]; !ok {
				continue
			}
			if candidate.Name == "av1_vaapi" || candidate.Name == "h264_vaapi" {
				if _, ok := vaapiDevice(); !ok {
					continue
				}
			}
			selected[codec] = Encoder{Codec: codec, Name: candidate.Name, Hardware: candidate.Hardware}
			caps.Encoders = append(caps.Encoders, selected[codec])
			break
		}
	}
	if len(caps.Encoders) == 0 {
		caps.Reason = "ffmpeg 未列出可用的 AV1 或 H.264 编码器"
		return caps
	}
	caps.Available = true
	// 有硬件 AV1 时默认 AV1；否则默认 H.264（优先已列出的硬件 H.264）。
	if av1, ok := selected[CodecAV1]; ok && av1.Hardware {
		caps.DefaultCodec = CodecAV1
	} else if _, ok := selected[CodecH264]; ok {
		caps.DefaultCodec = CodecH264
	} else {
		caps.DefaultCodec = CodecAV1
	}
	return caps
}

func parseEncoderList(output string) map[string]struct{} {
	listed := make(map[string]struct{})
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if !strings.Contains(fields[0], "V") {
			continue
		}
		listed[fields[1]] = struct{}{}
	}
	return listed
}

func vaapiDevice() (string, bool) {
	matches, _ := filepath.Glob("/dev/dri/renderD*")
	if len(matches) == 0 {
		return "", false
	}
	return matches[0], true
}

func encoderFor(caps Capabilities, codec string) (Encoder, bool) {
	for _, e := range caps.Encoders {
		if e.Codec == codec {
			return e, true
		}
	}
	return Encoder{}, false
}

// RecommendBitRate 计算文档中的推荐视频码率（bit/s）。
func RecommendBitRate(codec, tier string, width, height int, fps, sourceBitRate float64) int64 {
	k, ok := bitRateK[codec][tier]
	if !ok || width <= 0 || height <= 0 || fps <= 0 {
		return 0
	}
	b0 := float64(width) * float64(height) * fps * k
	limits := bitRateLimits[codec][tier]
	if b0 < float64(limits[0]) {
		b0 = float64(limits[0])
	}
	if b0 > float64(limits[1]) {
		b0 = float64(limits[1])
	}
	if sourceBitRate > 0 && sourceBitRate < b0 {
		b0 = sourceBitRate
	}
	// 以 10 kbps 取整，避免界面出现无意义的个位比特。
	v := int64(math.Round(b0/10000.0)) * 10000
	if v <= 0 && b0 > 0 {
		v = int64(b0)
	}
	return v
}

func validTargetBitRate(v int64) error {
	if v < 10_000 || v > 200_000_000 {
		return fmt.Errorf("目标码率需在 10–200000 kbps 之间")
	}
	return nil
}

func audioEstimate(probe media.VideoProbe, tier string) int64 {
	if len(probe.AudioCodecs) == 0 {
		return 0
	}
	allAAC := true
	for _, codec := range probe.AudioCodecs {
		if codec != "aac" {
			allAAC = false
		}
	}
	if allAAC && probe.AudioBitRate > 0 {
		return probe.AudioBitRate
	}
	perTrack := int64(128_000)
	if tier == TierHigh {
		perTrack = 192_000
	}
	return perTrack * int64(len(probe.AudioCodecs))
}

func estimatedBytes(target, audio float64, durationMS int64) int64 {
	if durationMS <= 0 || target <= 0 {
		return 0
	}
	bytes := (target + audio) * (float64(durationMS) / 1000.0) / 8.0
	return int64(math.Ceil(bytes*1.02)) + (1 << 20)
}

func requiredSpace(estimate int64) int64 {
	if estimate <= 0 {
		return 64 << 20
	}
	return int64(math.Ceil(float64(estimate)*1.25)) + (64 << 20)
}
