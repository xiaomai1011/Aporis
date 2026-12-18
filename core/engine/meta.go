// Package engine 提供应用级共享元信息与默认规范文件加载。
package engine

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"
)

const (
	// AppName 是应用与 CLI 的共享名称。
	AppName = "pedagogy-harness"
	// AppVersion 是当前阶段版本号。
	AppVersion = "0.6.0-phase1"
	// DefaultAgentSpecPath 是默认 Agent 行为规范文件路径。
	DefaultAgentSpecPath = "agent.md"
)

// LoadAgentSpec 读取并校验 UTF-8 编码的 Agent 规范文件。
// 空文件视为已加载但内容为空，返回 "", nil。
func LoadAgentSpec(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.New("agent 规范文件路径不能为空")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("未找到 agent 规范文件 %q: %w", path, err)
		}
		return "", fmt.Errorf("读取 agent 规范文件 %q 失败: %w", path, err)
	}
	// 去掉 UTF-8 BOM（EF BB BF），避免首字符污染规范解析。
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(data) {
		return "", fmt.Errorf("agent 规范文件 %q 不是有效的 UTF-8 编码", path)
	}
	return string(data), nil
}
