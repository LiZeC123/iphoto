package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"iphoto/internal/applock"
	"iphoto/internal/config"
	"iphoto/internal/httpapi"
	"iphoto/internal/importer"
	"iphoto/internal/logging"
	"iphoto/internal/maintenance"
	"iphoto/internal/media"
	"iphoto/internal/similar"
	"iphoto/internal/store"
	"iphoto/internal/storyboard"
	"iphoto/internal/thumbs"
	"iphoto/internal/transcode"
	"iphoto/web"
)

// version 由构建时 -ldflags 覆盖；未注入时显示 dev，避免伪装成正式版本。
var version = "dev"

// profileVault 是隐藏图片模式的启动 profile；帮助信息不枚举该取值（HIDDEN.md）。
const profileVault = "vault"

func main() {
	os.Exit(runMain(os.Args[1:]))
}

func runMain(args []string) int {
	flags := flag.NewFlagSet("iphoto", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	noBrowser := flags.Bool("no-browser", false, "启动后不自动打开浏览器")
	noLocal := flags.Bool("no-local", false, "监听所有地址")
	profile := flags.String("profile", "", "启动模式（默认为普通模式，仅接受预设值）")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		reportStartupError(err)
		return 2
	}
	hiddenMode, err := resolveProfile(*profile)
	if err != nil {
		reportStartupError(err)
		return 2
	}
	if err := run(*noBrowser, *noLocal, hiddenMode); err != nil {
		reportStartupError(err)
		return 1
	}
	return 0
}

func reportStartupError(err error) {
	fmt.Fprintf(os.Stderr, "iphoto 启动失败: %v\n", err)
	// 非 Windows 平台已在上面的 stderr 输出；Windows GUI 构建没有控制台，会弹出原生窗口。
	showStartupError("iPhoto 启动失败", err.Error())
}

// resolveProfile 把启动 profile 转换为是否启用隐藏图片功能。
// 合法取值只有空字符串（普通模式）与 vault；错误信息不回显合法值。
func resolveProfile(raw string) (bool, error) {
	switch strings.TrimSpace(raw) {
	case "":
		return false, nil
	case profileVault:
		return true, nil
	default:
		return false, fmt.Errorf("未知的启动模式: %q", raw)
	}
}

func run(noBrowser, noLocal, hiddenMode bool) error {
	paths, err := config.Load()
	if err != nil {
		return err
	}
	if err := paths.Ensure(); err != nil {
		return fmt.Errorf("初始化目录: %w", err)
	}
	if err := maintenance.EnsureLibraryMarker(paths); err != nil {
		slog.Warn("写入图库标识失败", "err", err)
	}

	logger, closeLog, err := logging.Setup(paths.LogFile, 10<<20)
	if err != nil {
		return fmt.Errorf("初始化日志: %w", err)
	}
	defer closeLog()
	slog.SetDefault(logger)

	logger.Info("iphoto 启动", "version", version, "base", paths.Base, "library", paths.Library, "runtime", paths.Runtime, "hidden_mode", hiddenMode)

	bindAddr := config.BindAddr
	if noLocal {
		bindAddr = "0.0.0.0"
	}
	addr := net.JoinHostPort(bindAddr, strconv.Itoa(config.Port))
	url := "http://" + addr
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		// Windows GUI 常见场景是重复双击：已有实例占用端口时直接打开页面后安静退出。
		// 必须在打开数据库和启动恢复之前检查，避免第二个进程碰到正在导入的数据。
		if shouldOpenExistingServiceOnListenError(err) {
			logger.Info("端口已被占用，打开已有服务后退出", "url", url)
			if !noBrowser {
				if openErr := openBrowser(url); openErr != nil {
					logger.Warn("自动打开浏览器失败，请手动访问", "url", url, "err", openErr)
				}
			}
			return nil
		}
		return fmt.Errorf("监听 %s 失败（端口固定为 %d，请先释放该端口）: %w", addr, config.Port, err)
	}
	defer ln.Close()

	if !media.FFmpegAvailable() {
		logger.Warn("未检测到 ffmpeg，视频缩略图将不可用（MP4 仍可导入与播放）")
	}
	dataLock, err := applock.Acquire(paths)
	if err != nil {
		if errors.Is(err, applock.ErrLocked) {
			return fmt.Errorf("数据目录已被另一个 iphoto 或 itkit 实例占用: %w", err)
		}
		return fmt.Errorf("锁定数据目录: %w", err)
	}
	defer dataLock.Release()

	st, err := store.Open(paths.DB)
	if err != nil {
		return fmt.Errorf("打开数据库: %w", err)
	}
	defer st.Close()

	queue := thumbs.New(paths, logger, 2)
	queueCtx, stopQueue := context.WithCancel(context.Background())
	defer stopQueue()
	queue.Start(queueCtx)

	if rec, recErr := maintenance.RecoverInterrupted(context.Background(), st, paths, logger); recErr != nil {
		logger.Warn("启动修复失败", "err", recErr)
	} else if rec.Ready > 0 || rec.Removed > 0 || rec.Batches > 0 {
		logger.Info("启动修复完成", "ready", rec.Ready, "removed", rec.Removed, "interrupted_batches", rec.Batches)
	}

	manager := importer.NewManager(st, paths, queue, logger)
	similarManager := similar.NewManager(st, paths, logger)
	transcodeManager := transcode.NewManager(st, paths, queue, logger)
	transcodeManager.Start(queueCtx)
	storyboardManager := storyboard.NewManager(st, paths, logger)

	// 设置页的「关闭服务」通过该通道触发与信号一致的优雅退出路径。
	shutdownCh := make(chan struct{})
	var shutdownOnce sync.Once
	requestShutdown := func() {
		shutdownOnce.Do(func() { close(shutdownCh) })
	}

	handler := httpapi.New(httpapi.Options{
		Store:      st,
		Paths:      paths,
		Web:        web.Dist(),
		Version:    version,
		Logger:     logger,
		Importer:   manager,
		Similar:    similarManager,
		Thumbs:     queue,
		Transcode:  transcodeManager,
		Storyboard: storyboardManager,
		Shutdown:   requestShutdown,
		HiddenMode: hiddenMode,
	})

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(ln)
	}()

	logger.Info("服务已就绪", "url", url, "db", paths.DB)
	if !noBrowser {
		if err := openBrowser(url); err != nil {
			logger.Warn("自动打开浏览器失败，请手动访问", "url", url, "err", err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	select {
	case <-ctx.Done():
		logger.Info("收到退出信号，正在关闭")
	case <-shutdownCh:
		logger.Info("收到页面关闭请求，正在关闭")
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("http 服务异常: %w", err)
		}
		return nil
	}

	// 优雅关闭：先取消进行中的后台任务并等待其收尾，再关闭 HTTP 服务。
	if batchID := manager.CancelActive(); batchID != 0 {
		logger.Info("正在取消进行中的导入批次", "batch", batchID)
		if !manager.WaitIdle(3 * time.Second) {
			logger.Warn("导入批次未在 3 秒内结束，继续关闭（启动时会做中断修复）", "batch", batchID)
		}
	}
	if similarManager.CancelActive() {
		logger.Info("正在取消进行中的相似图片检测")
		if !similarManager.WaitIdle(2 * time.Second) {
			logger.Warn("相似图片检测未在 2 秒内结束，继续关闭")
		}
	}
	transcodeManager.Stop()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("关闭 http 服务: %w", err)
	}
	logger.Info("已退出")
	return nil
}

func openBrowser(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}
