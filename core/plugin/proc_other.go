//go:build !windows

package plugin

import "os/exec"

// hideSubprocessWindow 在非 Windows 平台为空实现。
func hideSubprocessWindow(*exec.Cmd) {}
