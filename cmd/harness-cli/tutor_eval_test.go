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

	"github.com/xiaomai1011/Aporis/core/llm"
)

func TestTutorEvalMockReportAndAtomicOutputs(t *testing.T) {
	dir := t.TempDir()
	mdPath := filepath.Join(dir, "tutor-eval.md")
	jsonPath := filepath.Join(dir, "tutor-eval.json")
	var stdout, stderr bytes.Buffer

	code := runTutorEval([]string{
		"--mock", "--out", mdPath, "--json-out", jsonPath,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("tutor-eval --mock 退出码 = %d, stderr=%q", code, stderr.String())
	}

	data, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("读取 JSON 报告失败: %v", err)
	}
	var report TutorEvalReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("解析 JSON 报告失败: %v", err)
	}

	wantIDs := []string{
		"A1", "A2", "A3", "A4", "A5", "A6", "A7", "A8",
		"CF-KNN", "CF-OS",
		"B1", "B2-D", "B3-D", "B4-D", "B5", "B6", "B7-D", "B8", "B9", "B10",
		"B2-S", "B3-S", "B4-S", "B7-S",
		"CF-KNN-S", "CF-OS-S",
	}
	if len(report.Items) != len(wantIDs) {
		t.Fatalf("报告条目数 = %d, want %d", len(report.Items), len(wantIDs))
	}
	if !report.Mock || report.Provider != "offline-mock" || report.Model != "deterministic-router" {
		t.Fatalf("离线报告元数据异常: mock=%t provider=%q model=%q",
			report.Mock, report.Provider, report.Model)
	}

	deterministicIDs := map[string]bool{
		"A1": true, "A2": true, "A3": true, "A4": true, "A5": true, "A6": true, "A7": true, "A8": true,
		"CF-KNN": true, "CF-OS": true,
		"B1": true, "B2-D": true, "B3-D": true, "B4-D": true, "B5": true,
		"B6": true, "B7-D": true, "B8": true, "B9": true, "B10": true,
	}
	semanticIDs := map[string]bool{
		"B2-S": true, "B3-S": true, "B4-S": true, "B7-S": true,
		"CF-KNN-S": true, "CF-OS-S": true,
	}
	for index, item := range report.Items {
		if item.ID != wantIDs[index] {
			t.Errorf("第 %d 项 ID = %q, want %q", index, item.ID, wantIDs[index])
		}
		if item.Status != tutorEvalStatusPassed &&
			item.Status != tutorEvalStatusFailed &&
			item.Status != tutorEvalStatusUntested {
			t.Errorf("%s 使用了非法状态 %q", item.ID, item.Status)
		}
		switch {
		case semanticIDs[item.ID]:
			if item.Category != tutorEvalCategorySemantic {
				t.Errorf("%s category = %q, want %q", item.ID, item.Category, tutorEvalCategorySemantic)
			}
		case strings.HasPrefix(item.ID, "A"):
			if item.Category != tutorEvalCategoryStory {
				t.Errorf("%s category = %q, want %q", item.ID, item.Category, tutorEvalCategoryStory)
			}
		case strings.HasPrefix(item.ID, "CF-"):
			if item.Category != tutorEvalCategoryCounterfactual {
				t.Errorf("%s category = %q, want %q", item.ID, item.Category, tutorEvalCategoryCounterfactual)
			}
		case deterministicIDs[item.ID]:
			if item.Category != tutorEvalCategoryDeterministic {
				t.Errorf("%s category = %q, want %q", item.ID, item.Category, tutorEvalCategoryDeterministic)
			}
		default:
			t.Errorf("未分类条目 %s (%q)", item.ID, item.Category)
		}
		if semanticIDs[item.ID] {
			if item.Status != tutorEvalStatusUntested {
				t.Errorf("%s 离线模式不得伪造语义通过，实际状态 %q", item.ID, item.Status)
			}
			if item.UncoveredNotes != tutorEvalMockUncoveredNote {
				t.Errorf("%s uncovered_notes = %q, want %q",
					item.ID, item.UncoveredNotes, tutorEvalMockUncoveredNote)
			}
		} else if item.Status != tutorEvalStatusPassed {
			t.Errorf("%s 离线确定性项应通过，实际 %q: %s", item.ID, item.Status, item.ActualFeedback)
		}
	}

	wantSummary := TutorEvalSummary{
		Total: 26, Passed: 20, Failed: 0, Untested: 6,
		DeterministicPassed: 20, DeterministicFailed: 0,
		SemanticPassed: 0, SemanticFailed: 0, SemanticUntested: 6,
	}
	if report.Summary != wantSummary {
		t.Fatalf("summary = %+v, want %+v", report.Summary, wantSummary)
	}
	if report.ExitCode != 0 {
		t.Fatalf("report exit_code = %d, want 0", report.ExitCode)
	}

	mdData, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("读取 Markdown 报告失败: %v", err)
	}
	md := string(mdData)
	for _, heading := range []string{
		"## 离线确定性 -D 汇总",
		"## 真实模型语义 -S 汇总",
		"## 逐项交付证据表",
	} {
		if !strings.Contains(md, heading) {
			t.Errorf("Markdown 缺少标题 %q", heading)
		}
	}
	for _, id := range wantIDs {
		if !strings.Contains(md, "| "+id+" |") {
			t.Errorf("Markdown 缺少条目 %s", id)
		}
	}
	if !strings.Contains(stdout.String(), "## 逐项交付证据表") {
		t.Errorf("stdout 未输出 Markdown 报告:\n%s", stdout.String())
	}

	leftovers, err := filepath.Glob(filepath.Join(dir, ".eval-*.tmp"))
	if err != nil {
		t.Fatalf("扫描原子写入临时文件失败: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("原子写入遗留临时文件: %v", leftovers)
	}
}

func TestTutorEvalMarkdownCellEscaping(t *testing.T) {
	if got := tutorEvalMarkdownCell("a|b\nc"); got != `a\|b<br>c` {
		t.Fatalf("markdown cell = %q, want %q", got, `a\|b<br>c`)
	}
	if got := tutorEvalMarkdownCell(""); got != "-" {
		t.Fatalf("空白 markdown cell = %q, want %q", got, "-")
	}
}

func TestTutorEvalArgumentErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "unsupported provider", args: []string{"--provider", "anthropic"}},
		{name: "unknown flag", args: []string{"--not-a-real-flag"}},
		{name: "positional argument", args: []string{"unexpected"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := runTutorEval(tc.args, &stdout, &stderr); code != 2 {
				t.Fatalf("退出码 = %d, want 2; stderr=%q", code, stderr.String())
			}
			if stderr.Len() == 0 {
				t.Fatal("参数错误未输出诊断信息")
			}
		})
	}

	t.Run("missing api key", func(t *testing.T) {
		t.Setenv("OPENAI_API_KEY", "")
		var stdout, stderr bytes.Buffer
		code := runTutorEval([]string{
			"--mock=false", "--provider", "openai",
			"--base-url", "http://127.0.0.1:1/v1",
		}, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("缺 API Key 退出码 = %d, want 2; stderr=%q", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "API Key") {
			t.Fatalf("缺 API Key 错误提示不清晰: %q", stderr.String())
		}
	})
}

func TestTutorEvalRealProviderAgainstOpenAICompatibleServer(t *testing.T) {
	const (
		secret = "sk-cli-secret"
		model  = "test-model"
	)
	var requests atomic.Int32
	var unauthorized atomic.Int32
	var badModel atomic.Int32
	var contentDecodeErrors atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+secret {
			unauthorized.Add(1)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if body.Model != model {
			badModel.Add(1)
		}
		messages := make([]llm.Message, 0, len(body.Messages))
		for _, message := range body.Messages {
			var content string
			if err := json.Unmarshal(message.Content, &content); err != nil {
				contentDecodeErrors.Add(1)
			}
			messages = append(messages, llm.Message{Role: message.Role, Content: content})
		}
		content := tutorEvalDeterministicReply(llm.Request{Messages: messages})
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": model,
			"choices": []map[string]any{{
				"message":       map[string]string{"content": content},
				"finish_reason": "stop",
			}},
		})
	}))
	defer server.Close()

	dir := t.TempDir()
	mdPath := filepath.Join(dir, "real.md")
	jsonPath := filepath.Join(dir, "real.json")
	var stdout, stderr bytes.Buffer
	code := runTutorEval([]string{
		"--mock=false",
		"--provider", "openai",
		"--base-url", server.URL + "/v1",
		"--api-key", secret,
		"--model", model,
		"--out", mdPath,
		"--json-out", jsonPath,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("真实模式 tutor-eval 退出码 = %d, stderr=%q", code, stderr.String())
	}

	data, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("读取 JSON 报告失败: %v", err)
	}
	var report TutorEvalReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("解析 JSON 报告失败: %v", err)
	}
	if report.Mock || report.Provider != "openai" || report.Model != model {
		t.Fatalf("真实模式元数据异常: mock=%t provider=%q model=%q",
			report.Mock, report.Provider, report.Model)
	}
	if report.Summary.Total != 26 ||
		report.Summary.Passed != 26 ||
		report.Summary.Failed != 0 ||
		report.Summary.Untested != 0 ||
		report.Summary.SemanticPassed != 6 ||
		report.Summary.SemanticFailed != 0 ||
		report.Summary.SemanticUntested != 0 {
		t.Fatalf("真实模式 summary 异常: %+v", report.Summary)
	}
	if report.ExitCode != 0 {
		t.Fatalf("真实模式 exit_code = %d, want 0", report.ExitCode)
	}
	for _, item := range report.Items {
		if item.Status != tutorEvalStatusPassed {
			t.Errorf("%s 真实模式状态 = %q, want 通过: %s", item.ID, item.Status, item.ActualFeedback)
		}
	}
	if requests.Load() == 0 {
		t.Fatal("真实模式未请求 OpenAI 兼容服务")
	}
	if got := unauthorized.Load(); got != 0 {
		t.Fatalf("鉴权失败请求数 = %d", got)
	}
	if got := badModel.Load(); got != 0 {
		t.Fatalf("模型名错误请求数 = %d", got)
	}
	if got := contentDecodeErrors.Load(); got != 0 {
		t.Fatalf("文本 content 解码失败数 = %d", got)
	}

	mdData, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("读取 Markdown 报告失败: %v", err)
	}
	for name, text := range map[string]string{
		"stdout":   stdout.String(),
		"stderr":   stderr.String(),
		"markdown": string(mdData),
		"json":     string(data),
	} {
		if strings.Contains(text, secret) {
			t.Errorf("%s 泄露了 API Key", name)
		}
	}
}
