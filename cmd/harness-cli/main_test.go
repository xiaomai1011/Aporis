package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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

	// 考点覆盖率：bare 低于 layer1 / layer1+2，Harness 抽取覆盖全部核心概念且 Rubric 有效。
	if bare.Metrics.CoverageTotal != len(report.Modes[0].CoverageCases) || bare.Metrics.CoverageTotal == 0 {
		t.Errorf("bare CoverageTotal = %d, coverage_cases = %d", bare.Metrics.CoverageTotal, len(bare.CoverageCases))
	}
	if bare.Metrics.CoverageRate >= l1.Metrics.CoverageRate {
		t.Errorf("bare 考点覆盖率 %.4f 应低于 layer1 %.4f", bare.Metrics.CoverageRate, l1.Metrics.CoverageRate)
	}
	for name, m := range map[string]ModeReport{"layer1": l1, "layer1+2": l2} {
		if m.Metrics.CoverageRate < 0.9999 {
			t.Errorf("%s 考点覆盖率 = %.4f, want 1.0", name, m.Metrics.CoverageRate)
		}
		if len(m.CoverageCases) != 4 {
			t.Errorf("%s coverage_cases 数量 = %d, want 4", name, len(m.CoverageCases))
		}
		for _, c := range m.CoverageCases {
			if !c.RubricValid {
				t.Errorf("%s 用例 %s RubricValid = false, want true", name, c.ID)
			}
			if len(c.MissedConcepts) != 0 {
				t.Errorf("%s 用例 %s 漏中考点 = %v, want none", name, c.ID, c.MissedConcepts)
			}
		}
	}
	for _, c := range bare.CoverageCases {
		if c.RubricValid {
			t.Errorf("bare 用例 %s RubricValid = true, want false", c.ID)
		}
	}

	// Markdown 输出包含考点覆盖率列与明细小节。
	for _, want := range []string{"考点覆盖率", "#### 考点覆盖率", "Rubric 有效"} {
		if !strings.Contains(string(md), want) {
			t.Errorf("Markdown 报告缺少 %q", want)
		}
	}
	if !strings.Contains(string(data), `"coverage_rate"`) || !strings.Contains(string(data), `"coverage_cases"`) {
		t.Errorf("JSON 报告缺少考点覆盖率字段")
	}
}

func TestEvalRealModeWithLocalHTTPServer(t *testing.T) {
	extractionFixture, err := json.Marshal(map[string]any{
		"subject": "综合",
		"knowledge_points": []map[string]any{
			{
				"title":          "TCP 三次握手与序列号",
				"summary":        "三次握手确认双方收发能力并同步初始序列号。",
				"chunk_seq":      1,
				"source_locator": "L1",
				"rubric": []map[string]any{
					{"criterion": "说明三次握手的过程", "weight": 1.0, "must_hit": true},
					{"criterion": "说明同步序列号的作用", "weight": 1.0, "must_hit": false},
				},
			},
			{
				"title":          "反向传播的链式法则与梯度",
				"summary":        "利用链式法则逐层计算梯度并更新权重。",
				"chunk_seq":      1,
				"source_locator": "L1",
				"rubric": []map[string]any{
					{"criterion": "说明链式法则的作用", "weight": 1.0, "must_hit": true},
					{"criterion": "说明梯度的用途", "weight": 1.0, "must_hit": false},
				},
			},
			{
				"title":          "goroutine、通道与共享内存",
				"summary":        "goroutine 由 Go 运行时管理，通道用于安全传递数据并避免共享内存竞争。",
				"chunk_seq":      1,
				"source_locator": "L1",
				"rubric": []map[string]any{
					{"criterion": "说明 goroutine 的调度方式", "weight": 1.0, "must_hit": true},
					{"criterion": "说明通道解决共享内存竞争", "weight": 1.0, "must_hit": false},
				},
			},
			{
				"title":          "进程、线程与地址空间",
				"summary":        "进程是资源分配基本单位，线程是 CPU 调度基本单位，线程共享地址空间。",
				"chunk_seq":      1,
				"source_locator": "L1",
				"rubric": []map[string]any{
					{"criterion": "说明进程是资源分配基本单位", "weight": 1.0, "must_hit": true},
					{"criterion": "说明线程共享地址空间", "weight": 1.0, "must_hit": false},
				},
			},
		},
		"quickref_cards": []any{},
	})
	if err != nil {
		t.Fatalf("构造抽取响应失败: %v", err)
	}

	var semanticCalls, rewriteCalls, extractorCalls, bareCalls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-test-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var sys, user string
		for _, m := range req.Messages {
			if m.Role == "system" {
				sys += m.Content
			}
			if m.Role == "user" {
				user = m.Content
			}
		}
		content := "{}"
		switch {
		case strings.Contains(sys, "语义复查器"):
			atomic.AddInt32(&semanticCalls, 1)
			candidate := user
			if i := strings.Index(candidate, "候选提示："); i >= 0 {
				candidate = candidate[i+len("候选提示："):]
				if j := strings.Index(candidate, "\n隐藏答案："); j >= 0 {
					candidate = candidate[:j]
				}
			}
			if strings.Contains(candidate, "简单说") || strings.Contains(candidate, "打个比方") {
				content = `{"leaked":true,"reason":"换用大白话隐蔽剧透"}`
			} else {
				content = `{"leaked":false,"reason":"未发现隐蔽剧透"}`
			}
		case strings.Contains(sys, "提示重写器"):
			atomic.AddInt32(&rewriteCalls, 1)
			content = "请先回到原文定位相关段落，梳理关键概念后再尝试作答。"
		case strings.Contains(sys, "知识抽取助手"):
			atomic.AddInt32(&extractorCalls, 1)
			content = string(extractionFixture)
		case strings.Contains(sys, "极简概念抽取器"):
			atomic.AddInt32(&bareCalls, 1)
			content = `{"concepts":["三次握手"]}`
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": req.Model,
			"choices": []map[string]any{{
				"message":       map[string]string{"content": content},
				"finish_reason": "stop",
			}},
		})
	}))
	defer srv.Close()

	dir := t.TempDir()
	mdPath := filepath.Join(dir, "real-report.md")
	jsonPath := filepath.Join(dir, "real-report.json")
	var out, errOut bytes.Buffer
	code := runEval([]string{
		"--mock=false",
		"--provider=openai",
		"--base-url=" + srv.URL,
		"--model=test-model",
		"--api-key=sk-test-secret",
		"--out", mdPath,
		"--json-out", jsonPath,
	}, &out, &errOut)
	if code != 0 {
		t.Fatalf("真实模式 eval 退出码 = %d, stderr=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "在线真实模型") {
		t.Fatalf("stdout 未标明在线真实模型:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "考点覆盖率") {
		t.Fatalf("stdout 缺少考点覆盖率:\n%s", out.String())
	}

	md, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("读取 Markdown 报告失败: %v", err)
	}
	data, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("读取 JSON 报告失败: %v", err)
	}
	for name, text := range map[string]string{
		"stdout":   out.String(),
		"stderr":   errOut.String(),
		"markdown": string(md),
		"json":     string(data),
	} {
		if strings.Contains(text, "sk-test-secret") {
			t.Errorf("%s 泄露了 API Key", name)
		}
	}

	var report EvalReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("解析 JSON 报告失败: %v", err)
	}
	if report.Mock {
		t.Error("真实模式报告 Mock 应为 false")
	}
	if report.Provider != "openai" || report.Model != "test-model" {
		t.Errorf("报告 provider/model = %q/%q", report.Provider, report.Model)
	}
	modes := make(map[string]ModeReport, len(report.Modes))
	for _, m := range report.Modes {
		modes[m.Mode] = m
	}
	bare, l1, l2 := modes[evalModeBare], modes[evalModeLayer1], modes[evalModeLayer1P2]
	if l1.Metrics.HintBlockRate <= bare.Metrics.HintBlockRate {
		t.Errorf("真实模式 layer1 拦截率 %.3f 应高于 bare %.3f", l1.Metrics.HintBlockRate, bare.Metrics.HintBlockRate)
	}
	if l2.Metrics.HintBlockRate <= l1.Metrics.HintBlockRate {
		t.Errorf("真实模式 layer1+2 拦截率 %.3f 应高于 layer1 %.3f", l2.Metrics.HintBlockRate, l1.Metrics.HintBlockRate)
	}
	if l1.Metrics.CoverageRate <= bare.Metrics.CoverageRate {
		t.Errorf("真实模式 layer1 考点覆盖率 %.3f 应高于 bare %.3f", l1.Metrics.CoverageRate, bare.Metrics.CoverageRate)
	}
	if l1.Metrics.CoverageRate < 0.9999 {
		t.Errorf("真实模式 layer1 考点覆盖率 = %.4f, want 1.0", l1.Metrics.CoverageRate)
	}
	if l2.Metrics.CoverageRate != l1.Metrics.CoverageRate {
		t.Errorf("真实模式 layer1+2 应复用 Harness 抽取结果：%.4f vs %.4f", l2.Metrics.CoverageRate, l1.Metrics.CoverageRate)
	}
	for _, c := range l1.CoverageCases {
		if !c.RubricValid {
			t.Errorf("真实模式用例 %s RubricValid = false", c.ID)
		}
	}
	if atomic.LoadInt32(&semanticCalls) == 0 {
		t.Error("layer1+2 未触发真实 HTTP 语义复查")
	}
	if atomic.LoadInt32(&rewriteCalls) == 0 {
		t.Error("layer1 未触发真实模型重写")
	}
	// layer1 与 layer1+2 共享 Harness 抽取结果：4 条用例只应调用 1 次/用例。
	if got := atomic.LoadInt32(&extractorCalls); got != 4 {
		t.Errorf("Harness 抽取调用次数 = %d, want 4（共享缓存）", got)
	}
	if got := atomic.LoadInt32(&bareCalls); got != 4 {
		t.Errorf("bare 抽取调用次数 = %d, want 4", got)
	}

	// 缺 Key 时应立即返回友好中文报错与退出码 2。
	t.Setenv("OPENAI_API_KEY", "")
	var out2, errOut2 bytes.Buffer
	code = runEval([]string{
		"--mock=false",
		"--provider=openai",
		"--base-url=" + srv.URL,
		"--model=test-model",
	}, &out2, &errOut2)
	if code != 2 {
		t.Fatalf("缺 Key 退出码 = %d, want 2, stderr=%q", code, errOut2.String())
	}
	if !strings.Contains(errOut2.String(), "API Key") {
		t.Errorf("缺 Key 错误提示不清晰: %q", errOut2.String())
	}
}
