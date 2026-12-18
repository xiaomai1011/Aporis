package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAgentSpecOK(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.md")
	want := "# 规范\n\n以原文为第一依据，标注出处。\n"
	content := append([]byte{0xEF, 0xBB, 0xBF}, []byte(want)...)
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("写入临时规范失败: %v", err)
	}
	got, err := LoadAgentSpec(path)
	if err != nil {
		t.Fatalf("LoadAgentSpec 返回错误: %v", err)
	}
	if got != want {
		t.Fatalf("内容不符: got %q, want %q", got, want)
	}
}

func TestLoadAgentSpecMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-exist.md")
	_, err := LoadAgentSpec(path)
	if err == nil {
		t.Fatal("不存在路径应返回错误")
	}
	if !strings.Contains(err.Error(), "未找到 agent 规范文件") {
		t.Fatalf("错误信息不明确: %v", err)
	}
}

func TestLoadAgentSpecEmptyPathAndFile(t *testing.T) {
	if _, err := LoadAgentSpec("  "); err == nil {
		t.Fatal("空路径应返回错误")
	}
	path := filepath.Join(t.TempDir(), "empty.md")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatalf("写入空文件失败: %v", err)
	}
	got, err := LoadAgentSpec(path)
	if err != nil {
		t.Fatalf("空文件不应报错: %v", err)
	}
	if got != "" {
		t.Fatalf("空文件应返回空字符串，实际 %q", got)
	}
}
