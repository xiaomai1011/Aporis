//go:build windows

package plugin

import (
	"os/exec"
	"syscall"
)

// hideSubprocessWindow 在 Windows 下隐藏外部插件子进程的控制台窗口，避免 GUI 宿主闪烁黑框。
func hideSubprocessWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
