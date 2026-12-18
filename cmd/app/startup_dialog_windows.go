//go:build windows

package main

import (
	"errors"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	user32     = syscall.NewLazyDLL("user32.dll")
	messageBox = user32.NewProc("MessageBoxW")
)

// showStartupError 使用 Win32 原生消息框。发布构建带 -H=windowsgui，
// 没有控制台可供查看 stderr；弹窗关闭后 main 再以非零状态退出。
func showStartupError(title, message string) {
	titlePtr, titleErr := syscall.UTF16PtrFromString(title)
	messagePtr, messageErr := syscall.UTF16PtrFromString(message)
	if titleErr != nil || messageErr != nil {
		return
	}
	const mbOK = 0x00000000
	const mbIconError = 0x00000010
	_, _, _ = messageBox.Call(0, uintptr(unsafe.Pointer(messagePtr)), uintptr(unsafe.Pointer(titlePtr)), mbOK|mbIconError)
	runtime.KeepAlive(titlePtr)
	runtime.KeepAlive(messagePtr)
}

// shouldOpenExistingServiceOnListenError 只在 Win32 地址占用时返回 true。
// Go 在 Windows 上可能返回通用 EADDRINUSE，也可能保留 WSAEADDRINUSE(10048)。
func shouldOpenExistingServiceOnListenError(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	return errno == syscall.EADDRINUSE || errno == syscall.Errno(10048)
}
