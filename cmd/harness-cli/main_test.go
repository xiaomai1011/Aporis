package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaomai1011/pedagogy-harness/core/engine"
)

func TestVersionOutput(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"--version"}, &out, &errOut); code != 0 {
		t.Fatalf("--version 退出码 = %d, stderr=%q", code, errOut.String())
	}
	want := engine.AppName + " " + engine.AppVersion
	if got := strings.TrimSpace(out.String()); got != want {
		t.Fatalf("版本输出 = %q, want %q", got, want)
	}
}

func TestDoctorSuccess(t *testing.T) {
	specPath := filepath.Join(t.TempDir(), "agent.md")
	if err := os.WriteFile(specPath, []byte("# 测试规范\n以原文为第一依据。\n"), 0o644); err != nil {
		t.Fatalf("写入临时 agent.md 失败: %v", err)
	}
	var out, errOut bytes.Buffer
	if code := runWithAgentSpec([]string{"doctor"}, &out, &errOut, specPath); code != 0 {
		t.Fatalf("doctor 退出码 = %d, stderr=%q", code, errOut.String())
	}
	for _, want := range []string{"Go 环境", "SQLite", "Agent 规范", engine.AppName} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("doctor 输出缺少 %q:\n%s", want, out.String())
		}
	}
}

func TestDoctorMissingAgentSpec(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.md")
	var out, errOut bytes.Buffer
	if code := runWithAgentSpec([]string{"doctor"}, &out, &errOut, missing); code == 0 {
		t.Fatal("缺少 agent.md 时 doctor 应返回非零退出码")
	}
	if !strings.Contains(errOut.String(), "Agent 规范加载失败") {
		t.Fatalf("错误提示不清晰: %q", errOut.String())
	}
}
