package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/llm"
)

type searchGuardStubProvider struct{}

func (*searchGuardStubProvider) Name() string { return "stub-real-model" }
func (*searchGuardStubProvider) Capabilities() llm.Capabilities {
	return llm.Capabilities{}
}
func (*searchGuardStubProvider) Chat(context.Context, llm.Request) (llm.Response, error) {
	return llm.Response{Content: "ok"}, nil
}
func (*searchGuardStubProvider) StreamChat(ctx context.Context, req llm.Request, onChunk llm.StreamCallback) (llm.Response, error) {
	return (&searchGuardStubProvider{}).Chat(ctx, req)
}

func TestDemoMockModeBuildsNoSearchGrounder(t *testing.T) {
	s, _ := newHeadlessState(t)
	s.Cfg.ProviderMode = "mock"
	s.Cfg.WebSearchEnabled = true
	s.Cfg.WebSearchProvider = "auto"
	cfg := s.buildHarnessConfig(newInteractiveMockProvider())
	if cfg.Grounding.Enabled || cfg.Grounder != nil {
		t.Fatalf("演示 mock 模式不应构建外搜 Grounder: %+v", cfg.Grounding)
	}

	// A real model keeps the user's explicit search setting.
	s.Cfg.ProviderMode = "openai"
	cfg = s.buildHarnessConfig(&searchGuardStubProvider{})
	if !cfg.Grounding.Enabled || cfg.Grounder == nil {
		t.Fatalf("真实模型应沿用已开启的搜索配置: %+v", cfg.Grounding)
	}
}

func TestRefusedAndQuotedSearchSendsZeroLocalRequests(t *testing.T) {
	s, dir := newHeadlessState(t)
	counter := new(lessonSearchCounter)
	s.Cfg.WebSearchProvider = "auto"
	s.Cfg.WebSearchEnabled = true
	s.EnableWebSearch = true
	p := filepath.Join(dir, "lesson.md")
	if err := os.WriteFile(p, []byte("# KNN\n\n只取最近的 K 个邻居投票。"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := s.buildHarnessConfig(s.provider)
	cfg.Grounder = grounding.NewGrounder(grounding.Config{Enabled: true, Provider: "local-counter"}, counter)
	if e := s.harness.Close(); e != nil {
		t.Fatal(e)
	}
	h, e := engine.NewHarness(cfg)
	if e != nil {
		t.Fatal(e)
	}
	s.harness = h
	s.ImportFileAsync(p)
	settle(s)
	if s.ErrorBanner != "" {
		t.Fatal(s.ErrorBanner)
	}

	denied := []string{
		"这轮保持离线，帮我查一下 scikit-learn 最新版",
		"这次不要发出任何网络请求，帮我查一下 scikit-learn 最新版",
		"只用我上传的材料，帮我查一下 scikit-learn 最新版",
		"你刚才说“帮我查一下 scikit-learn 最新版”是什么意思？",
	}
	for _, q := range denied {
		counter.queries = nil
		s.FreeAskExcerpt = ""
		s.FreeAskQuestion = q
		s.FreeAskAsync()
		settle(s)
		if len(counter.queries) != 0 {
			t.Fatalf("拒绝/引用话语不应外发 %q: %v", q, counter.queries)
		}
	}

	counter.queries = nil
	s.FreeAskExcerpt = ""
	s.FreeAskQuestion = "请联网查一下 scikit-learn 最新版"
	s.FreeAskAsync()
	settle(s)
	if len(counter.queries) != 1 || counter.queries[0] != "scikit-learn 最新版本" {
		t.Fatalf("明确允许的查询应只发出最小公开词: %v", counter.queries)
	}
}

func mockFollowUpRequestForTest(question string) llm.Request {
	user := "学生追问（必须完整阅读）：\n" + question
	return llm.Request{Messages: []llm.Message{llm.UserMessage(user)}}
}

func TestMockFollowUpGivesDistinctLocalStdAndPCAExamples(t *testing.T) {
	std := mockFollowUpResponse(mockFollowUpRequestForTest("为什么要标准化？"))
	pca := mockFollowUpResponse(mockFollowUpRequestForTest("PCA 是什么？"))
	both := mockFollowUpResponse(mockFollowUpRequestForTest("标准化和 PCA 有什么区别？"))
	out := mockFollowUpResponse(mockFollowUpRequestForTest("请证明黎曼猜想"))

	if !strings.Contains(std, "标准化") || !strings.Contains(std, "身高") || !strings.Contains(std, "演示") {
		t.Fatalf("standardization demo missing concrete local example: %s", std)
	}
	if !strings.Contains(pca, "PCA") || !strings.Contains(pca, "主成分") || !strings.Contains(pca, "演示") {
		t.Fatalf("PCA demo missing concrete local example: %s", pca)
	}
	if std == pca || std == both || pca == both {
		t.Fatal("标准化、PCA 与两者对比应给出可区分的回答")
	}
	if !strings.Contains(both, "标准化") || !strings.Contains(both, "PCA") || !strings.Contains(both, "降维") {
		t.Fatalf("combined answer should distinguish both operations: %s", both)
	}
	for _, answer := range []string{std, pca, both} {
		if !strings.Contains(answer, "不是真实模型") {
			t.Fatalf("demo answer must admit it is not real tutoring: %s", answer)
		}
	}
	if !strings.Contains(out, "演示") || !strings.Contains(out, "超出") || !strings.Contains(out, "不能冒充") {
		t.Fatalf("out-of-scope demo answer should be honest about limits: %s", out)
	}
}
