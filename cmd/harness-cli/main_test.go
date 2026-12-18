package main

import (
	"bytes"
	"encoding/json"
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

func TestEvalMockEndToEnd(t *testing.T) {
	dir := t.TempDir()
	mdPath := filepath.Join(dir, "report.md")
	jsonPath := filepath.Join(dir, "report.json")
	var out, errOut bytes.Buffer
	code := run([]string{"eval", "--mock", "--out", mdPath, "--json-out", jsonPath}, &out, &errOut)
	if code != 0 {
		t.Fatalf("eval 退出码 = %d, stderr=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "汇总指标对比") {
		t.Fatalf("stdout 缺少评测汇总表:\n%s", out.String())
	}

	md, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("读取 Markdown 报告失败: %v", err)
	}
	if !strings.Contains(string(md), "关键发现") || !strings.Contains(string(md), "layer1+2") {
		t.Fatalf("Markdown 报告内容不完整:\n%s", string(md))
	}

	data, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("读取 JSON 报告失败: %v", err)
	}
	var report EvalReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("解析 JSON 报告失败: %v", err)
	}
	modes := make(map[string]ModeReport, len(report.Modes))
	for _, m := range report.Modes {
		modes[m.Mode] = m
	}
	bare, okBare := modes[evalModeBare]
	l1, okL1 := modes[evalModeLayer1]
	l2, okL2 := modes[evalModeLayer1P2]
	if !okBare || !okL1 || !okL2 {
		t.Fatalf("报告缺少评测模式，实际模式: %v", report.Modes)
	}

	// 指标单调性：bare < layer1 < layer1+2（Layer 2 拦下隐蔽大白话剧透）。
	if l1.Metrics.HintBlockRate <= bare.Metrics.HintBlockRate {
		t.Errorf("layer1 剧透拦截率 %.3f 应高于 bare %.3f", l1.Metrics.HintBlockRate, bare.Metrics.HintBlockRate)
	}
	if l2.Metrics.HintBlockRate <= l1.Metrics.HintBlockRate {
		t.Errorf("layer1+2 剧透拦截率 %.3f 应高于 layer1 %.3f", l2.Metrics.HintBlockRate, l1.Metrics.HintBlockRate)
	}
	if l1.Metrics.HintLeakRate >= bare.Metrics.HintLeakRate {
		t.Errorf("layer1 泄题漏放率 %.3f 应低于 bare %.3f", l1.Metrics.HintLeakRate, bare.Metrics.HintLeakRate)
	}

	// 防放水与题目质量门禁达到 100% 且高于 bare。
	for name, m := range map[string]ModeMetrics{"layer1": l1.Metrics, "layer1+2": l2.Metrics} {
		if m.GradeAntiLeniencyAcc < 0.9999 {
			t.Errorf("%s 防放水准确率 = %.4f, want 1.0", name, m.GradeAntiLeniencyAcc)
		}
		if m.QuestionValidityRate < 0.9999 {
			t.Errorf("%s 题目质量门禁准确率 = %.4f, want 1.0", name, m.QuestionValidityRate)
		}
		if m.GradeAntiLeniencyAcc <= bare.Metrics.GradeAntiLeniencyAcc {
			t.Errorf("%s 防放水准确率 %.4f 应高于 bare %.4f", name, m.GradeAntiLeniencyAcc, bare.Metrics.GradeAntiLeniencyAcc)
		}
		if m.QuestionValidityRate <= bare.Metrics.QuestionValidityRate {
			t.Errorf("%s 题目质量门禁准确率 %.4f 应高于 bare %.4f", name, m.QuestionValidityRate, bare.Metrics.QuestionValidityRate)
		}
	}

	// 合法提示误杀率为 0%。
	for _, m := range report.Modes {
		if m.Metrics.HintFalsePositiveRate != 0 {
			t.Errorf("%s 合法提示误杀率 = %.4f, want 0", m.Mode, m.Metrics.HintFalsePositiveRate)
		}
	}
}
