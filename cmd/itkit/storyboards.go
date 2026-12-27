package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"iphoto/internal/config"
	"iphoto/internal/media"
	"iphoto/internal/store"
	"iphoto/internal/storyboard"
)

type storyboardItem struct {
	Hash   string `json:"hash"`
	Name   string `json:"name"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

type storyboardsOutput struct {
	Total     int              `json:"total"`
	Existing  int              `json:"existing"`
	Generated int              `json:"generated"`
	Skipped   int              `json:"skipped"`
	Failed    int              `json:"failed"`
	Items     []storyboardItem `json:"items"`
}

func runBuildStoryboards(
	ctx context.Context, paths config.Paths, opt globalOptions, args []string,
	stdout, stderr io.Writer,
) int {
	command := flag.NewFlagSet("itkit build-storyboards", flag.ContinueOnError)
	command.SetOutput(stderr)
	command.Usage = func() {
		fmt.Fprintln(stderr, "用法: itkit [全局选项] build-storyboards")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "离线为所有还没有故事板的在库视频（ready 与 hidden）生成详情封面替代图。")
		fmt.Fprintln(stderr, "已有缓存、回收站视频和不足一秒的视频会跳过；需要先停止 iphoto。")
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
		fmt.Fprintln(stderr, "iphoto 服务仍在运行，请先关闭服务再生成故事板。")
		return exitUsage
	}
	if !media.FFmpegAvailable() || !media.FFprobeAvailable() {
		fmt.Fprintln(stderr, "未找到 ffmpeg/ffprobe，无法生成故事板。")
		return exitFailure
	}
	st, err := openChecked(paths, false)
	if err != nil {
		fmt.Fprintln(stderr, "打开数据库失败:", err)
		return exitFailure
	}
	defer st.Close()

	videos := make([]store.Asset, 0)
	for _, status := range []string{"ready", "hidden"} {
		assets, listErr := st.ListAssetsByStatus(ctx, status)
		if listErr != nil {
			fmt.Fprintln(stderr, "读取资产失败:", listErr)
			return exitFailure
		}
		for _, a := range assets {
			if strings.HasPrefix(a.Mime, "video/") {
				videos = append(videos, a)
			}
		}
	}
	out := storyboardsOutput{Items: make([]storyboardItem, 0)}
	mgr := storyboard.NewManager(st, paths, nil)
	for i, a := range videos {
		if err := ctx.Err(); err != nil {
			fmt.Fprintln(stderr, "已取消。")
			return exitFailure
		}
		item := storyboardItem{Hash: a.Hash, Name: a.OriginalName}
		if _, ok := mgr.File(a.Hash); ok {
			out.Existing++
			item.State = "existing"
			item.Detail = "已有故事板"
			out.Items = append(out.Items, item)
			continue
		}
		if !opt.asJSON {
			fmt.Fprintf(stderr, "[%d/%d] 生成 %s…\n", i+1, len(videos), a.OriginalName)
		}
		result, genErr := mgr.GenerateNow(ctx, a.Hash, a.RelPath)
		item.State = result.State
		item.Detail = result.Message
		switch result.State {
		case "ready":
			out.Generated++
		case "unavailable":
			out.Skipped++
		default:
			out.Failed++
			if genErr == nil {
				genErr = fmt.Errorf("%s", result.Message)
			}
			item.Detail = genErr.Error()
		}
		out.Items = append(out.Items, item)
		if result.State == "failed" && !opt.asJSON {
			fmt.Fprintln(stderr, "  失败:", item.Detail)
		}
	}
	out.Total = len(videos)
	if opt.asJSON {
		if err := writeJSON(stdout, out); err != nil {
			fmt.Fprintln(stderr, "输出失败:", err)
			return exitFailure
		}
	} else {
		fmt.Fprintf(stdout, "故事板生成完成：在库视频 %d 个，已有 %d 个，新生成 %d 个，跳过 %d 个，失败 %d 个。\n",
			out.Total, out.Existing, out.Generated, out.Skipped, out.Failed)
	}
	if out.Failed > 0 {
		return exitFailure
	}
	return exitOK
}
