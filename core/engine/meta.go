// Package engine 提供应用级共享元信息与默认规范文件加载。
package engine

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	// BrandName 是产品品牌名。
	BrandName = "Aporis"
	// AppTagline 是品牌副标题。
	AppTagline = "Local Learning Harness"
	// AppName 是应用与 CLI 的共享名称。
	AppName = "pedagogy-harness"
	// AppVersion 是当前阶段版本号。
	AppVersion = "0.7.0-mvp"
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

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// ResolveAgentSpecPath 按优先级查找真实存在的 agent.md：
// 指定路径 → 当前工作目录 → 可执行文件同级目录 → 可执行文件上级目录。
// 均不存在时返回 preferred（非空）或 DefaultAgentSpecPath。
func ResolveAgentSpecPath(preferred string) string {
	preferred = strings.TrimSpace(preferred)
	if preferred != "" && isRegularFile(preferred) {
		return preferred
	}
	if isRegularFile(DefaultAgentSpecPath) {
		return DefaultAgentSpecPath
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		if p := filepath.Join(dir, DefaultAgentSpecPath); isRegularFile(p) {
			return p
		}
		if p := filepath.Join(filepath.Dir(dir), DefaultAgentSpecPath); isRegularFile(p) {
			return p
		}
	}
	if preferred != "" {
		return preferred
	}
	return DefaultAgentSpecPath
}

// SaveAgentSpec 校验 UTF-8 与路径后，通过同目录临时文件原子写入规范内容。
func SaveAgentSpec(path, content string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("agent 规范文件路径不能为空")
	}
	if !utf8.ValidString(content) {
		return errors.New("agent 规范内容不是有效的 UTF-8 编码")
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("创建 agent 规范目录 %q 失败: %w", dir, err)
		}
	}
	tmp, err := os.CreateTemp(dir, ".agent-spec-*.tmp")
	if err != nil {
		return fmt.Errorf("创建临时规范文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("写入临时规范文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("关闭临时规范文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		cleanup()
		return fmt.Errorf("替换 agent 规范文件 %q 失败: %w", path, err)
	}
	return nil
}
