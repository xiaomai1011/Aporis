//go:build !windows

package experiment

import (
	"errors"
	"os/exec"
)

func hideWorker(*exec.Cmd) {}
func limitWorker() error   { return errors.New("当前系统未配置实验进程限制") }
