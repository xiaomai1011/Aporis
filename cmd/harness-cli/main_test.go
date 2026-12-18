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

func TestDemoMockEndToEnd(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantLayer2 bool
	}{
		{"default mock", []string{"demo"}, false},
		{"mock flag", []string{"demo", "--mock"}, false},
		{"mock layer2", []string{"demo", "--mock", "--layer2"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if code := run(tc.args, &out, &errOut); code != 0 {
				t.Fatalf("demo 退出码 = %d, stderr=%q", code, errOut.String())
			}
			got := out.String()
			for _, want := range []string{
				"自动归类学科：计算机网络",
				"考点：2 个；隐藏 Rubric：5 条",
				"速查卡：2 张",
				"第一层护栏：动作=rewritten",
				"状态机：weakness",
				"Markdown 已写入",
				"状态机：mastered",
				"活跃盲区清零：0；resolved 归档保留：1",
				"原 Session 盲区 Markdown 已自动清理：true",
				"检索词「握手」命中",
				"动作：hint",
				"护栏动作：rewritten",
				"Rubric 命中数：3/3",
				"耗时：",
			} {
				if !strings.Contains(got, want) {
					t.Errorf("demo 输出缺少 %q:\n%s", want, got)
				}
			}
			if tc.wantLayer2 != strings.Contains(got, "Layer2 语义复查") {
				t.Errorf("Layer2 输出存在性不符（want=%t）:\n%s", tc.wantLayer2, got)
			}
		})
	}
}

func TestDemoNotesDirPersistsQuickRef(t *testing.T) {
	notes := t.TempDir()
	var out, errOut bytes.Buffer
	if code := run([]string{"demo", "--mock", "--notes-dir", notes}, &out, &errOut); code != 0 {
		t.Fatalf("demo --notes-dir 退出码 = %d, stderr=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), notes) {
		t.Fatalf("输出未包含导出目录 %q:\n%s", notes, out.String())
	}
	entries, err := filepath.Glob(filepath.Join(notes, "quickref", "*", "*.md"))
	if err != nil || len(entries) != 2 {
		t.Fatalf("速查 Markdown 导出数量 = %d, err=%v", len(entries), err)
	}
}
