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

func TestResolveAgentSpecPath(t *testing.T) {
	dir := t.TempDir()
	preferred := filepath.Join(dir, "custom.md")
	if err := os.WriteFile(preferred, []byte("# 自定义"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ResolveAgentSpecPath(preferred); got != preferred {
		t.Fatalf("应优先返回存在的 preferred: got %q", got)
	}

	cwdDir := t.TempDir()
	cwdSpec := filepath.Join(cwdDir, "agent.md")
	if err := os.WriteFile(cwdSpec, []byte("# cwd"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwdDir)
	if got := ResolveAgentSpecPath(filepath.Join(dir, "missing.md")); got != "agent.md" {
		t.Fatalf("应命中当前目录 agent.md: got %q", got)
	}

	emptyDir := t.TempDir()
	t.Chdir(emptyDir)
	fallback := filepath.Join(emptyDir, "missing.md")
	got := ResolveAgentSpecPath(fallback)
	if got != fallback && got != "agent.md" && !strings.HasSuffix(got, "agent.md") {
		t.Fatalf("兜底返回值不符: %q", got)
	}
	if got := ResolveAgentSpecPath(""); got != "agent.md" && !strings.HasSuffix(got, "agent.md") {
		t.Fatalf("空 preferred 兜底不符: %q", got)
	}
}

func TestSaveAgentSpecAtomicOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "agent.md")
	if err := SaveAgentSpec(path, "第一版"); err != nil {
		t.Fatalf("SaveAgentSpec 首次写入失败: %v", err)
	}
	if err := SaveAgentSpec(path, "第二版\n内容"); err != nil {
		t.Fatalf("SaveAgentSpec 覆盖写入失败: %v", err)
	}
	got, err := LoadAgentSpec(path)
	if err != nil || got != "第二版\n内容" {
		t.Fatalf("覆盖后内容不符: got=%q err=%v", got, err)
	}
	if err := SaveAgentSpec("  ", "x"); err == nil {
		t.Fatal("空路径应报错")
	}
	if err := SaveAgentSpec(filepath.Join(t.TempDir(), "bad.md"), string([]byte{0xff, 0xfe})); err == nil {
		t.Fatal("非法 UTF-8 应报错")
	}
}
