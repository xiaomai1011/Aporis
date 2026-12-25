package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/grounding"
)

func TestShouldSearchRespectsGlobalPermissionAndExplicitIntent(t *testing.T) {
	online := func() *AppState {
		return &AppState{
			EnableWebSearch: true,
			Cfg: AppConfig{
				WebSearchEnabled:  true,
				WebSearchProvider: "auto",
			},
		}
	}

	positives := []string{
		"请帮我核实一下 Go 最新版本",
		"帮我查证一下 Python 3.13 的发布时间",
		"请联网核实一下 Go 最新版本",
		"帮我查一下最新版 Go 的发布时间",
		"请联网搜索一下 Go 最近的消息",
		"search online for the latest Go release",
	}
	for _, q := range positives {
		if !online().shouldSearch(q) {
			t.Fatalf("明确要求核实/时效且有公开目标的提问应触发搜索: %q", q)
		}
	}

	negatives := []string{
		"TCP 为什么需要三次握手？",
		"课件里为什么说 KNN 不需要标准化？",
		"搜索引擎的工作原理是什么？",
		"为什么不能联网搜索？",
		"不用搜索，直接讲 KNN",
		"别核实了，按课件讲",
		"帮我查一下课件里的公式",
		"课件里最新的定义是什么",
		"这个结论对吗？",
		"为什么没有标准答案？",
		"请联网核实最新版本",
		"请帮我核实一下这个结论",
		"帮我查证一下这个说法",
		"最近有什么新闻？请联网搜索一下",
		"我的目标是弄懂什么叫“联网搜索”，举个例子",
		"",
	}
	for _, q := range negatives {
		if online().shouldSearch(q) {
			t.Fatalf("普通课件问题、无公开目标或否定词不应触发搜索: %q", q)
		}
	}

	// 全局关闭时，即使明确提出核实也不外搜。
	offline := &AppState{
		EnableWebSearch: false,
		Cfg: AppConfig{
			WebSearchEnabled:  false,
			WebSearchProvider: "off",
		},
	}
	for _, q := range positives {
		if offline.shouldSearch(q) {
			t.Fatalf("全局关闭时不应搜索: %q", q)
		}
	}
	var nilState *AppState
	if nilState.shouldSearch("请联网核实 Go 最新版本") {
		t.Fatal("nil AppState 不应触发搜索")
	}
}

func TestSearchPlanExactQueryAndUnavailable(t *testing.T) {
	online := func() *AppState {
		return &AppState{
			EnableWebSearch: true,
			Cfg: AppConfig{
				WebSearchEnabled:  true,
				WebSearchProvider: "auto",
			},
		}
	}
	cases := []struct {
		name        string
		state       *AppState
		question    string
		query       string
		unavailable bool
	}{
		{
			name:     "public software version",
			state:    online(),
			question: "请联网查一下 scikit-learn 最新版",
			query:    "scikit-learn 最新版本",
		},
		{
			name:     "private fields stripped",
			state:    online(),
			question: "学号 STUDENT_QA_42，我上次考试只有43分，请联网查一下 scikit-learn 最新版",
			query:    "scikit-learn 最新版本",
		},
		{
			name:     "multiline extraction",
			state:    online(),
			question: "第一行“scikit-learn 的版本说明”，第二行“请联网查一下最新版”",
			query:    "scikit-learn 最新版本",
		},
		{
			name:     "go release date",
			state:    online(),
			question: "帮我查一下最新版 Go 的发布时间",
			query:    "Go 最新版本",
		},
		{
			name:        "offline requested verification",
			state:       &AppState{Cfg: AppConfig{WebSearchProvider: "off"}},
			question:    "请联网查一下 scikit-learn 最新版",
			unavailable: true,
		},
		{
			name:        "explicit refusal",
			state:       online(),
			question:    "请用本地内容，别去外网上找。帮我查一下 scikit-learn 最新版",
			unavailable: true,
		},
		{
			name:        "vague latest version",
			state:       online(),
			question:    "请联网核实最新版本",
			unavailable: true,
		},
		{
			name:     "concept discussion",
			state:    online(),
			question: "我的目标是弄懂什么叫“联网搜索”，举个例子",
		},
		{
			name:        "vague news",
			state:       online(),
			question:    "最近有什么新闻？请联网搜索一下",
			unavailable: true,
		},
		{
			name:     "lesson stays local",
			state:    online(),
			question: "帮我查一下课件里的公式",
		},
		{
			name:     "refusal without verification request",
			state:    online(),
			question: "不用搜索，直接讲 KNN",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotQuery, gotUnavailable := tc.state.searchPlan(tc.question)
			if gotQuery != tc.query || gotUnavailable != tc.unavailable {
				t.Fatalf("searchPlan(%q) = (%q, %v), want (%q, %v)",
					tc.question, gotQuery, gotUnavailable, tc.query, tc.unavailable)
			}
		})
	}
}

type lessonSearchCounter struct{ queries []string }

func (*lessonSearchCounter) Name() string { return "local-counter" }
func (c *lessonSearchCounter) Search(_ context.Context, q string, _ int) ([]grounding.SearchResult, error) {
	c.queries = append(c.queries, q)
	return nil, nil
}

func TestStudyMaterialControlsAndSearchCalls(t *testing.T) {
	s, dir := newHeadlessState(t)
	counter := new(lessonSearchCounter)
	s.Cfg.WebSearchProvider = "auto"
	s.Cfg.WebSearchEnabled = true
	s.EnableWebSearch = true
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
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ask := func(q string) {
		s.FreeAskQuestion = q
		s.sendStudyQuestion()
		settle(s)
		if s.ErrorBanner != "" {
			t.Fatal(s.ErrorBanner)
		}
	}
	load := func(p, want, bad string) {
		s.ImportFileAsync(p)
		settle(s)
		m := lastMessage(s)
		if s.ErrorBanner != "" || m.Badge != "课程导览" || !strings.Contains(m.Body, want) || strings.Contains(m.Body, bad) {
			t.Fatal(p, s.ErrorBanner, m.Body)
		}
		t.Log("guide", m.Body)
	}
	load(write("vote.md", "# 等权投票\n\n只取最近的 K 个邻居，各投一票，得票最多且唯一的类别胜出。讲义没有规定平票处理方式。"), "等权", "Wine")
	ask("只取几个邻居，留到下次。")
	if s.pendingStudy() == nil {
		t.Fatal("missing reminder")
	}
	osFile := write("scheduler.md", "# 进程状态\n\n进程等待的 I/O 已完成，调度器尚未选择它运行，此时进程处于就绪态。")
	load(osFile, "进程", "KNN")
	if s.pendingStudy() != nil {
		t.Fatal("cross-source reminder")
	}
	ask("进程为什么在等待调度？")
	if len(counter.queries) != 0 {
		t.Fatal("unexpected search", counter.queries)
	}
	t.Log("ordinary imports and questions, search calls", len(counter.queries))
	sid, target := s.ActiveSession.ID, s.SelectedTargetID
	s.FreeAskQuestion = "不要丢掉我的草稿"
	bad := write("broken.pdf", "%PDF-1.4 invalid no readable pages")
	for i := 0; i < 2; i++ {
		s.ImportFileAsync(bad)
		settle(s)
		if s.ErrorBanner == "" || s.ActiveSession.ID != sid || s.SelectedTargetID != target || s.FreeAskQuestion != "不要丢掉我的草稿" {
			t.Fatal("failed import lost position", s.ErrorBanner)
		}
	}
	s.ImportFileAsync(osFile)
	settle(s)
	sessions, e := s.harness.ListSessions("")
	if e != nil || len(sessions) != 2 || len(s.Sources) != 2 || s.ActiveSession.ID != sid || s.FreeAskQuestion != "不要丢掉我的草稿" {
		t.Fatal("reimport changed state", e, len(sessions))
	}
	// Two real-call paths: global offline sends nothing, allowed mode sends one
	// explicit lookup, and searchPlan supplies the exact public query.
	clearQuestion := "请联网核实 Go 最新版本"
	planQuery, unavailable := s.searchPlan(clearQuestion)
	if planQuery != "Go 最新版本" || unavailable {
		t.Fatalf("public plan = (%q, %v)", planQuery, unavailable)
	}
	s.EnableWebSearch = false
	ask(clearQuestion)
	if len(counter.queries) != 0 {
		t.Fatal("offline search", counter.queries)
	}
	s.EnableWebSearch = true
	ask(clearQuestion)
	if len(counter.queries) != 1 || counter.queries[0] != planQuery {
		t.Fatal("expected one explicit lookup", counter.queries)
	}
	t.Log("offline requests 0, allowed explicit lookup calls", len(counter.queries), "query", counter.queries[0])
	const private = "学号 STUDENT_QA_42，我上次考试只有43分，请联网查一下 scikit-learn 最新版"
	for _, send := range []func(){s.sendStudyQuestion, s.FreeAskAsync} {
		counter.queries = nil
		s.FreeAskExcerpt = "课件片段不得外发"
		s.FreeAskQuestion = private
		send()
		settle(s)
		if len(counter.queries) != 1 || counter.queries[0] != "scikit-learn 最新版本" {
			t.Fatal("unexpected outgoing query", counter.queries, s.ErrorBanner)
		}
		s.FreeAskQuestion = "请用本地内容，别去外网上找。帮我查一下 scikit-learn 最新版"
		send()
		settle(s)
		if len(counter.queries) != 1 || !strings.Contains(lastMessage(s).Body, "没有联网搜索") {
			t.Fatal("refusal", counter.queries, lastMessage(s).Body)
		}
	}
}
