package experiment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

const workerArg = "--aporis-evaluate-starlark"
const inputLimit = MaxCodeBytes

type evaluation struct{ Output, Error string }

// Worker runs before desktop initialization. It inherits no model keys or
// learning state. The only capabilities of a lesson are Starlark builtins.
func Worker() bool {
	if len(os.Args) != 2 || os.Args[1] != workerArg {
		return false
	}
	var result evaluation
	if err := limitWorker(); err != nil {
		result.Error = "无法建立实验资源限制，已取消运行。"
	} else if code, err := io.ReadAll(io.LimitReader(os.Stdin, inputLimit+1)); err != nil || len(code) > inputLimit {
		result.Error = "请提供不超过 16 KB 的代码。"
	} else if output, err := Evaluate(string(code)); err != nil {
		result.Error = err.Error()
	} else {
		result.Output = output
	}
	_ = json.NewEncoder(os.Stdout).Encode(result)
	return true
}

// Run never evaluates student input in the desktop process. No code, file
// path or executable name supplied by the learner becomes an OS argument.
func Run(ctx context.Context, code string) (string, error) {
	if len(code) > inputLimit || strings.TrimSpace(code) == "" {
		return "", errors.New("请提供非空且不超过 16 KB 的代码。")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	child, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(child, exe, workerArg)
	cmd.Env = []string{"GOMAXPROCS=1", "GOMEMLIMIT=64MiB"}
	hideWorker(cmd)
	cmd.Stdin = bytes.NewBufferString(code)
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if child.Err() != nil {
		return "", errors.New("实验超时，已停止。")
	}
	var r evaluation
	if err != nil || json.Unmarshal(out, &r) != nil {
		return "", errors.New("实验进程已停止，未获得结果。请缩小样本或简化代码。")
	}
	if r.Error != "" {
		return "", errors.New(r.Error)
	}
	return r.Output, nil
}
