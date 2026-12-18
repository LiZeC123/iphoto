//go:build !windows

package main

// showStartupError 在命令行平台无需额外窗口；错误已经写入 stderr。
func showStartupError(string, string) {}

// 端口被占用时直接打开已有服务并退出属于 Windows GUI 的重复启动体验，其他平台保持报错。
func shouldOpenExistingServiceOnListenError(error) bool { return false }
