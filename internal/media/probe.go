package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"strings"
)

// VideoProbe 是从 ffprobe 得到的技术信息，不包含用户的拍摄时间覆盖等数据。
type VideoProbe struct {
	DurationMS      int64    `json:"duration_ms"`
	VideoCodec      string   `json:"video_codec"`
	VideoBitRate    int64    `json:"video_bit_rate"`
	AudioBitRate    int64    `json:"audio_bit_rate"`
	Width           int      `json:"width"`
	Height          int      `json:"height"`
	FPS             float64  `json:"fps"`
	PixelFormat     string   `json:"-"`
	ColorTransfer   string   `json:"-"`
	ColorPrimaries  string   `json:"-"`
	VideoStreams    int      `json:"-"`
	SubtitleStreams int      `json:"-"`
	AudioCodecs     []string `json:"-"`
}

type ffprobeOutput struct {
	Format struct {
		Duration string `json:"duration"`
		BitRate  string `json:"bit_rate"`
	} `json:"format"`
	Streams []ffprobeStream `json:"streams"`
}

type ffprobeStream struct {
	CodecType      string `json:"codec_type"`
	CodecName      string `json:"codec_name"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	BitRate        string `json:"bit_rate"`
	PixFmt         string `json:"pix_fmt"`
	ColorTransfer  string `json:"color_transfer"`
	ColorPrimaries string `json:"color_primaries"`
	AvgFrameRate   string `json:"avg_frame_rate"`
	RFrameRate     string `json:"r_frame_rate"`
	Disposition    struct {
		AttachedPic int `json:"attached_pic"`
	} `json:"disposition"`
	SideDataList []struct {
		Rotation float64 `json:"rotation"`
	} `json:"side_data_list"`
	Tags struct {
		Rotate string `json:"rotate"`
	} `json:"tags"`
}

// FFprobeAvailable 报告 PATH 中是否有 ffprobe。
func FFprobeAvailable() bool {
	_, err := exec.LookPath("ffprobe")
	return err == nil
}

// ProbeVideo 用 ffprobe 读取视频技术信息。任何需要转码的调用都应先做这一步，
// 不依赖扩展名或数据库里可能已经过时的记录。
func ProbeVideo(ctx context.Context, path string) (VideoProbe, error) {
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		return VideoProbe{}, errors.New("未找到 ffprobe")
	}
	cmd := exec.CommandContext(ctx, ffprobe, "-v", "error", "-print_format", "json",
		"-show_format", "-show_streams", path)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return VideoProbe{}, fmt.Errorf("ffprobe 读取视频失败: %s", strings.TrimSpace(string(ee.Stderr)))
		}
		return VideoProbe{}, fmt.Errorf("ffprobe 读取视频失败: %w", err)
	}
	var raw ffprobeOutput
	if err := json.Unmarshal(out, &raw); err != nil {
		return VideoProbe{}, fmt.Errorf("解析 ffprobe 输出: %w", err)
	}
	var p VideoProbe
	p.DurationMS = int64(math.Round(parseFloat(raw.Format.Duration) * 1000))
	rotated := false
	foundVideo := false
	for _, st := range raw.Streams {
		switch st.CodecType {
		case "video":
			if st.Disposition.AttachedPic == 1 {
				continue
			}
			p.VideoStreams++
			if !foundVideo {
				foundVideo = true
				p.VideoCodec = st.CodecName
				p.Width, p.Height = st.Width, st.Height
				p.VideoBitRate = parseInt(st.BitRate)
				p.PixelFormat = st.PixFmt
				p.ColorTransfer = strings.ToLower(st.ColorTransfer)
				p.ColorPrimaries = strings.ToLower(st.ColorPrimaries)
				p.FPS = parseRate(st.AvgFrameRate)
				if p.FPS <= 0 {
					p.FPS = parseRate(st.RFrameRate)
				}
				if rotation := videoRotation(st); rotation != 0 {
					rotated = math.Abs(rotation) == 90 || math.Abs(rotation) == 270
				}
			}
		case "audio":
			p.AudioBitRate += parseInt(st.BitRate)
			p.AudioCodecs = append(p.AudioCodecs, strings.ToLower(st.CodecName))
		case "subtitle":
			p.SubtitleStreams++
		}
	}
	if !foundVideo {
		return VideoProbe{}, errors.New("文件中没有可用视频流")
	}
	if rotated {
		p.Width, p.Height = p.Height, p.Width
	}
	return p, nil
}

func videoRotation(st ffprobeStream) float64 {
	for _, side := range st.SideDataList {
		if side.Rotation != 0 {
			return side.Rotation
		}
	}
	return parseFloat(st.Tags.Rotate)
}

func parseRate(s string) float64 {
	parts := strings.Split(strings.TrimSpace(s), "/")
	if len(parts) != 2 {
		return parseFloat(s)
	}
	n, _ := strconv.ParseFloat(parts[0], 64)
	d, _ := strconv.ParseFloat(parts[1], 64)
	if d == 0 {
		return 0
	}
	return n / d
}

func parseFloat(s string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return v
}

func parseInt(s string) int64 {
	v, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return v
}
