package pedagogy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/xiaomai1011/Aporis/core/experiment"
	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

func TestMain(m *testing.M) {
	if experiment.Worker() {
		return
	}
	os.Exit(m.Run())
}

var v2TestNow = time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

func newV2TestTutor(
	t *testing.T,
	provider llm.Provider,
	configure func(*TutorConfig),
) (*Tutor, *memory.Store) {
	t.Helper()
	store, err := memory.Open(filepath.Join(t.TempDir(), "v2-pedagogy.db"))
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	t.Cleanup(func() {
		_ = store.Close()
	})
	cfg := TutorConfig{
		Provider: provider,
		Store:    store,
		Now: func() time.Time {
			return v2TestNow
		},
	}
	if configure != nil {
		configure(&cfg)
	}
	tutor, err := NewTutor(cfg)
	if err != nil {
		t.Fatalf("new tutor: %v", err)
	}
	return tutor, store
}

func mustV2StudySession(t *testing.T, store *memory.Store, title string) memory.StudySession {
	t.Helper()
	session, err := store.CreateStudySession(memory.StudySession{Title: title})
	if err != nil {
		t.Fatalf("create study session: %v", err)
	}
	return session
}

func seedV2Material(
	t *testing.T,
	store *memory.Store,
	sessionID string,
	fileName string,
	pages map[int]string,
) memory.ManagedFile {
	t.Helper()
	pageNumbers := make([]int, 0, len(pages))
	for page := range pages {
		pageNumbers = append(pageNumbers, page)
	}
	sort.Ints(pageNumbers)
	chunks := make([]memory.Chunk, 0, len(pageNumbers))
	var joined strings.Builder
	maxPage := 0
	for _, page := range pageNumbers {
		content := pages[page]
		chunks = append(chunks, memory.Chunk{
			Seq:     len(chunks) + 1,
			Heading: fmt.Sprintf("第 %d 页", page),
			PageNo:  page,
			Content: content,
		})
		joined.WriteString(content)
		if page > maxPage {
			maxPage = page
		}
	}
	sum := sha256.Sum256([]byte(fileName + "\x00" + joined.String()))
	hash := fmt.Sprintf("%x", sum[:])
	source, err := store.SaveSource(memory.Source{
		Title:       fileName,
		SourceType:  "txt",
		ContentHash: hash,
		Subject:     "测试课程",
	})
	if err != nil {
		t.Fatalf("save source: %v", err)
	}
	if err := store.SaveChunks(source.ID, chunks); err != nil {
		t.Fatalf("save chunks: %v", err)
	}
	file, err := store.UpsertManagedFile(memory.ManagedFile{
		ContentHash: hash,
		OrigName:    fileName,
		StoredPath:  filepath.Join("sources", fileName),
		MIMEType:    "text/plain",
		PageCount:   maxPage,
		ByteSize:    int64(len(joined.String())),
		SourceID:    source.ID,
	})
	if err != nil {
		t.Fatalf("upsert managed file: %v", err)
	}
	if sessionID != "" {
		if err := store.AttachFileToSession(sessionID, file.ID, "primary"); err != nil {
			t.Fatalf("attach file to session: %v", err)
		}
	}
	return file
}

func seedV2ConceptCard(t *testing.T, store *memory.Store, card memory.ConceptCard) memory.ConceptCard {
	t.Helper()
	saved, err := store.SaveConceptCard(card)
	if err != nil {
		t.Fatalf("save concept card: %v", err)
	}
	return saved
}

func v2ToolOutputFromRequest(req llm.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		message := req.Messages[i]
		if message.Role == llm.RoleTool {
			return message.Content
		}
		if message.Role == llm.RoleUser && strings.HasPrefix(message.Content, "工具 ") && strings.Contains(message.Content, " 返回：\n") {
			return message.Content
		}
	}
	return ""
}

func assertNoForbiddenCopy(t *testing.T, text string) {
	t.Helper()
	for _, forbidden := range []string{
		"Harness 透视",
		"Harness透视",
		"改判",
		"标为手动掌握",
		"能力证据",
		"错因假设",
		"确认忘记",
		"独立作答防透题",
		"知识点速查",
		"盲区中心",
		"L1",
		"L2",
		"L3",
		"l1",
		"l2",
		"l3",
	} {
		if strings.Contains(text, forbidden) {
			t.Errorf("copy contains forbidden engineering term %q: %q", forbidden, text)
		}
	}
}

type v2TestSearcher struct {
	results []grounding.SearchResult
	calls   int
	queries []string
}

func (s *v2TestSearcher) Name() string { return "test-searcher" }

func (s *v2TestSearcher) Search(_ context.Context, query string, _ int) ([]grounding.SearchResult, error) {
	s.calls++
	s.queries = append(s.queries, query)
	return append([]grounding.SearchResult(nil), s.results...), nil
}

type v2TestFetcher struct {
	pages map[string]grounding.FetchedPage
}

func (f *v2TestFetcher) Fetch(_ context.Context, rawURL string) (grounding.FetchedPage, error) {
	page, ok := f.pages[rawURL]
	if !ok {
		return grounding.FetchedPage{}, fmt.Errorf("unexpected url: %s", rawURL)
	}
	return page, nil
}

func newV2TestGrounder(searcher grounding.Searcher) *grounding.Grounder {
	return grounding.NewGrounder(grounding.Config{
		Enabled:    true,
		Provider:   "test",
		Timeout:    time.Second,
		MaxResults: 1,
	}, searcher)
}

func makeV2TestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			img.Set(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
	return buffer.Bytes()
}

func TestV2AgentSchedulesSixTools(t *testing.T) {
	t.Run("read_material", func(t *testing.T) {
		provider := &llm.MockProvider{
			Caps: llm.Capabilities{Tools: true},
			Replies: []llm.MockReply{
				{ToolCalls: []llm.ToolCall{{ID: "read-1", Name: v2ToolReadMaterial, Arguments: `{"page":2,"query":"主成分"}`}}},
				{Content: "第 2 页说明主成分通过正交变换得到。"},
			},
		}
		tutor, store := newV2TestTutor(t, provider, nil)
		session := mustV2StudySession(t, store, "PCA 精读")
		seedV2Material(t, store, session.ID, "pca.pdf", map[int]string{
			1: "第一页：先回顾方差与协方差。",
			2: "第二页：主成分分析通过正交变换得到互不相关的新方向。",
		})

		result, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
			SessionID:   session.ID,
			UserText:    "请读一下第二页",
			CurrentPage: 1,
		})
		if err != nil {
			t.Fatalf("RunV2Turn: %v", err)
		}
		calls := provider.Calls()
		if len(calls) != 2 {
			t.Fatalf("expected 2 provider calls, got %d", len(calls))
		}
		if len(calls[0].Tools) != 6 {
			t.Fatalf("expected 6 tool definitions, got %d", len(calls[0].Tools))
		}
		toolOutput := v2ToolOutputFromRequest(calls[1])
		if !strings.Contains(toolOutput, "[P2]") || !strings.Contains(toolOutput, "主成分分析") {
			t.Fatalf("read_material output missing page content: %q", toolOutput)
		}
		if len(result.ToolHistory) != 1 || !strings.HasPrefix(result.ToolHistory[0], v2ToolReadMaterial) {
			t.Fatalf("unexpected tool history: %#v", result.ToolHistory)
		}
		foundPageTwo := false
		for _, citation := range result.Citations {
			if citation.Page == 2 && citation.Verified {
				foundPageTwo = true
			}
		}
		if !foundPageTwo {
			t.Fatalf("expected verified page 2 citation, got %#v", result.Citations)
		}
	})

	t.Run("search_knowledge", func(t *testing.T) {
		provider := &llm.MockProvider{
			Caps: llm.Capabilities{Tools: true},
			Replies: []llm.MockReply{
				{ToolCalls: []llm.ToolCall{{ID: "search-1", Name: v2ToolSearchKnowledge, Arguments: `{"query":"PCA"}`}}},
				{Content: "旧笔记里记过 PCA 的易错点。"},
			},
		}
		tutor, store := newV2TestTutor(t, provider, nil)
		session := mustV2StudySession(t, store, "今日学习")
		card := seedV2ConceptCard(t, store, memory.ConceptCard{
			CanonicalName: "PCA 主成分分析",
			Course:        "机器学习",
			CoreSummary:   "把相关变量转成少数互不相关的主成分。",
			UserInsights:  []memory.ConceptInsight{{Text: "我理解为找新的坐标轴", SessionID: "old-session"}},
			Pitfalls:      []memory.ConceptPitfall{{Description: "把主成分方向对应到单个原始变量"}},
			EvidenceLevel: memory.EvidenceParaphrased,
		})

		result, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
			SessionID: session.ID,
			UserText:  "帮我回顾一下",
		})
		if err != nil {
			t.Fatalf("RunV2Turn: %v", err)
		}
		calls := provider.Calls()
		if len(calls) != 2 {
			t.Fatalf("expected 2 provider calls, got %d", len(calls))
		}
		toolOutput := v2ToolOutputFromRequest(calls[1])
		if !strings.Contains(toolOutput, card.CanonicalName) ||
			!strings.Contains(toolOutput, "把相关变量转成少数互不相关的主成分") ||
			!strings.Contains(toolOutput, "把主成分方向对应到单个原始变量") {
			t.Fatalf("search_knowledge output missing card details: %q", toolOutput)
		}
		if !strings.Contains(result.WhisperNote, card.CanonicalName) {
			t.Fatalf("whisper note missing searched card: %q", result.WhisperNote)
		}
	})

	t.Run("web_verify_verified", func(t *testing.T) {
		searcher := &v2TestSearcher{results: []grounding.SearchResult{{
			Title:   "PCA overview",
			URL:     "https://example.org/pca",
			Snippet: "Principal component analysis transforms correlated variables.",
			Source:  "test",
		}}}
		fetcher := &v2TestFetcher{pages: map[string]grounding.FetchedPage{
			"https://example.org/pca": {
				URL:         "https://example.org/pca",
				StatusCode:  200,
				ContentType: "text/plain",
				CleanText:   "PCA transforms correlated variables into uncorrelated components.",
			},
		}}
		provider := &llm.MockProvider{
			Caps: llm.Capabilities{Tools: true},
			Replies: []llm.MockReply{
				{ToolCalls: []llm.ToolCall{{ID: "web-1", Name: v2ToolWebVerify, Arguments: `{"public_query":"PCA principal component analysis"}`}}},
				{Content: "已核实公开定义。"},
			},
		}
		tutor, store := newV2TestTutor(t, provider, func(cfg *TutorConfig) {
			cfg.Grounder = newV2TestGrounder(searcher)
			cfg.PageFetcher = fetcher
		})
		session := mustV2StudySession(t, store, "PCA")

		result, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
			SessionID:      session.ID,
			UserText:       "请核实 PCA 的公开定义",
			AllowWebVerify: true,
		})
		if err != nil {
			t.Fatalf("RunV2Turn: %v", err)
		}
		if searcher.calls != 1 {
			t.Fatalf("expected one search call, got %d", searcher.calls)
		}
		calls := provider.Calls()
		if len(calls) != 2 {
			t.Fatalf("expected 2 provider calls, got %d", len(calls))
		}
		toolOutput := v2ToolOutputFromRequest(calls[1])
		if !strings.Contains(toolOutput, `"verified":true`) || !strings.Contains(toolOutput, "https://example.org/pca") {
			t.Fatalf("web_verify output not verified: %q", toolOutput)
		}
		foundWebCitation := false
		for _, citation := range result.Citations {
			if citation.URL == "https://example.org/pca" && citation.Verified {
				foundWebCitation = true
			}
		}
		if !foundWebCitation {
			t.Fatalf("missing verified web citation: %#v", result.Citations)
		}
		if !strings.Contains(result.WhisperNote, "已联网核实") {
			t.Fatalf("whisper note missing web verification: %q", result.WhisperNote)
		}
	})

	t.Run("web_verify_rejects_overlong_and_private", func(t *testing.T) {
		t.Run("overlong", func(t *testing.T) {
			searcher := &v2TestSearcher{results: []grounding.SearchResult{{
				Title: "PCA",
				URL:   "https://example.org/pca",
			}}}
			provider := &llm.MockProvider{
				Caps: llm.Capabilities{Tools: true},
				Replies: []llm.MockReply{
					{ToolCalls: []llm.ToolCall{{ID: "web-2", Name: v2ToolWebVerify, Arguments: fmt.Sprintf(`{"public_query":%q}`, strings.Repeat("公开主题", 31))}}},
					{Content: "这个查询太长了，先不联网。"},
				},
			}
			tutor, store := newV2TestTutor(t, provider, func(cfg *TutorConfig) {
				cfg.Grounder = newV2TestGrounder(searcher)
			})
			session := mustV2StudySession(t, store, "PCA")
			result, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
				SessionID:      session.ID,
				UserText:       "请核实",
				AllowWebVerify: true,
			})
			if err != nil {
				t.Fatalf("RunV2Turn: %v", err)
			}
			if searcher.calls != 0 {
				t.Fatalf("overlong query should not reach searcher, got %d calls", searcher.calls)
			}
			toolOutput := v2ToolOutputFromRequest(provider.Calls()[1])
			if !strings.Contains(toolOutput, `"verified":false`) || !strings.Contains(toolOutput, "当前未开启联网核实或查询包含私有内容") {
				t.Fatalf("unexpected overlong rejection: %q", toolOutput)
			}
			for _, citation := range result.Citations {
				if citation.URL != "" {
					t.Fatalf("overlong query should not create web citation: %#v", citation)
				}
			}
		})

		t.Run("private_material", func(t *testing.T) {
			searcher := &v2TestSearcher{results: []grounding.SearchResult{{
				Title: "PCA",
				URL:   "https://example.org/pca",
			}}}
			provider := &llm.MockProvider{
				Caps: llm.Capabilities{Tools: true},
				Replies: []llm.MockReply{
					{ToolCalls: []llm.ToolCall{{ID: "web-3", Name: v2ToolWebVerify, Arguments: fmt.Sprintf(`{"public_query":%q}`, "私有课件原文：主成分方向由协方差矩阵的最大特征值对应，禁止外发。")}}},
					{Content: "查询包含私有资料，不联网。"},
				},
			}
			tutor, store := newV2TestTutor(t, provider, func(cfg *TutorConfig) {
				cfg.Grounder = newV2TestGrounder(searcher)
			})
			session := mustV2StudySession(t, store, "私有资料")
			seedV2Material(t, store, session.ID, "private.pdf", map[int]string{
				1: "私有课件原文：主成分方向由协方差矩阵的最大特征值对应，禁止外发。",
			})
			_, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
				SessionID:      session.ID,
				UserText:       "请核实",
				AllowWebVerify: true,
			})
			if err != nil {
				t.Fatalf("RunV2Turn: %v", err)
			}
			if searcher.calls != 0 {
				t.Fatalf("private query should not reach searcher, got %d calls", searcher.calls)
			}
			toolOutput := v2ToolOutputFromRequest(provider.Calls()[1])
			if !strings.Contains(toolOutput, `"verified":false`) || !strings.Contains(toolOutput, "当前未开启联网核实或查询包含私有内容") {
				t.Fatalf("unexpected private rejection: %q", toolOutput)
			}
		})

		t.Run("nil_grounder_offline_degrade", func(t *testing.T) {
			provider := &llm.MockProvider{
				Caps: llm.Capabilities{Tools: true},
				Replies: []llm.MockReply{
					{ToolCalls: []llm.ToolCall{{ID: "web-4", Name: v2ToolWebVerify, Arguments: `{"public_query":"PCA definition"}`}}},
					{Content: "当前离线，无法核实公开来源。"},
				},
			}
			tutor, store := newV2TestTutor(t, provider, nil)
			session := mustV2StudySession(t, store, "PCA")
			result, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
				SessionID:      session.ID,
				UserText:       "请核实 PCA",
				AllowWebVerify: true,
			})
			if err != nil {
				t.Fatalf("RunV2Turn: %v", err)
			}
			toolOutput := v2ToolOutputFromRequest(provider.Calls()[1])
			if !strings.Contains(toolOutput, `"verified":false`) || !strings.Contains(toolOutput, "请直接向学生坦白依据不足") {
				t.Fatalf("unexpected offline degrade output: %q", toolOutput)
			}
			for _, citation := range result.Citations {
				if citation.URL != "" {
					t.Fatalf("offline degrade should not create web citation: %#v", citation)
				}
			}
		})
	})

	t.Run("update_handout", func(t *testing.T) {
		args := `{
			"title":"PCA 学习路线",
			"steps":[
				{"title":"直观理解","status":"active","summary":"先看投影后的方向"},
				{"title":"数学形式","status":"todo","summary":"写出协方差矩阵"},
				{"title":"练习判断","status":"todo","summary":"判断主成分是否相关"}
			],
			"sections":[{"heading":"核心","body":"用新坐标轴概括相关变量","formula":"C w = λ w","source_note":"课堂讲义"}],
			"widgets":[
				{"kind":"stepper","title":"推导步骤","steps":["中心化","协方差矩阵","特征分解"]},
				{"kind":"compare_table","title":"方法对比","columns":["方法","是否正交"],"rows":[["PCA","是"],["LDA","否"]]},
				{"kind":"param_slider","title":"保留主成分数","min":1,"max":10,"value":2},
				{"kind":"raw_html","title":"非法组件","html":"<script>alert(1)</script>"},
				{"kind":"stepper","title":"带危险字段","onclick":"alert(1)","data":{"javascript":"bad","safe":"kept"}}
			],
			"citations":[{"page":3,"label":"pca.pdf","snippet":"主成分互不相关","verified":true}]
		}`
		provider := &llm.MockProvider{
			Caps: llm.Capabilities{Tools: true},
			Replies: []llm.MockReply{
				{ToolCalls: []llm.ToolCall{{ID: "handout-1", Name: v2ToolUpdateHandout, Arguments: args}}},
				{Content: "学习路线已经整理到右侧讲义。"},
			},
		}
		tutor, store := newV2TestTutor(t, provider, nil)
		session := mustV2StudySession(t, store, "PCA")
		var callbackHandout *memory.DynamicHandout
		result, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
			SessionID: session.ID,
			UserText:  "给我一条学习路线",
			OnHandoutUpdated: func(handout memory.DynamicHandout) {
				copy := handout
				callbackHandout = &copy
			},
		})
		if err != nil {
			t.Fatalf("RunV2Turn: %v", err)
		}
		if result.HandoutUpdated == nil {
			t.Fatal("expected handout update result")
		}
		handout := result.HandoutUpdated
		if handout.Title != "PCA 学习路线" || len(handout.Steps) != 3 || len(handout.Sections) != 1 {
			t.Fatalf("unexpected handout structure: %#v", handout)
		}
		if len(handout.Widgets) != 4 {
			t.Fatalf("expected 4 allowed widgets after filtering invalid kind, got %d: %#v", len(handout.Widgets), handout.Widgets)
		}
		wantKinds := []string{"stepper", "compare_table", "param_slider", "stepper"}
		for i, kind := range wantKinds {
			if handout.Widgets[i].Kind != kind {
				t.Fatalf("widget %d kind = %q, want %q", i, handout.Widgets[i].Kind, kind)
			}
		}
		lastWidgetData := handout.Widgets[3].Data
		if _, exists := lastWidgetData["onclick"]; exists {
			t.Fatalf("unsafe onclick key should be removed: %#v", lastWidgetData)
		}
		if _, exists := lastWidgetData["javascript"]; exists {
			t.Fatalf("unsafe javascript key should be removed: %#v", lastWidgetData)
		}
		if lastWidgetData["safe"] != "kept" {
			t.Fatalf("safe widget data should remain: %#v", lastWidgetData)
		}
		if callbackHandout == nil || callbackHandout.Title != handout.Title {
			t.Fatalf("OnHandoutUpdated callback not invoked with persisted handout: %#v", callbackHandout)
		}
		if len(result.Citations) == 0 || result.Citations[0].Page != 3 {
			t.Fatalf("handout citations not merged into result: %#v", result.Citations)
		}
		toolOutput := v2ToolOutputFromRequest(provider.Calls()[1])
		if !strings.Contains(toolOutput, `"widgets":4`) || !strings.Contains(toolOutput, `"filtered_widgets":1`) {
			t.Fatalf("handout tool output did not report widget filtering: %q", toolOutput)
		}
		reloaded, err := store.GetStudySession(session.ID)
		if err != nil {
			t.Fatalf("reload session: %v", err)
		}
		if !strings.Contains(reloaded.HandoutJSON, "PCA 学习路线") {
			t.Fatalf("handout was not persisted: %q", reloaded.HandoutJSON)
		}
	})

	t.Run("run_sandbox", func(t *testing.T) {
		provider := &llm.MockProvider{
			Caps: llm.Capabilities{Tools: true},
			Replies: []llm.MockReply{
				{ToolCalls: []llm.ToolCall{{ID: "sandbox-1", Name: v2ToolRunSandbox, Arguments: `{"starlark_code":"print(2 + 3)"}`}}},
				{Content: "沙箱输出是 5。"},
			},
		}
		tutor, store := newV2TestTutor(t, provider, nil)
		session := mustV2StudySession(t, store, "计算验证")
		result, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
			SessionID: session.ID,
			UserText:  "请运行 print(2 + 3)",
		})
		if err != nil {
			t.Fatalf("RunV2Turn: %v", err)
		}
		toolOutput := v2ToolOutputFromRequest(provider.Calls()[1])
		if !strings.Contains(toolOutput, `"ok":true`) || !strings.Contains(toolOutput, `"stdout":"5"`) {
			t.Fatalf("run_sandbox did not return real stdout 5: %q", toolOutput)
		}
		if len(result.ToolHistory) != 1 || !strings.HasPrefix(result.ToolHistory[0], v2ToolRunSandbox) {
			t.Fatalf("unexpected tool history: %#v", result.ToolHistory)
		}
	})

	t.Run("start_quiz", func(t *testing.T) {
		provider := &llm.MockProvider{
			Caps: llm.Capabilities{Tools: true},
			Replies: []llm.MockReply{
				{ToolCalls: []llm.ToolCall{{ID: "quiz-1", Name: v2ToolStartQuiz, Arguments: `{"scope":"PCA 主成分分析","count":4,"mode":"comprehensive"}`}}},
				{Content: "已经准备好这次检验，请在界面上作答。"},
			},
		}
		tutor, store := newV2TestTutor(t, provider, nil)
		session := mustV2StudySession(t, store, "PCA")
		result, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
			SessionID: session.ID,
			UserText:  "考考我 PCA",
		})
		if err != nil {
			t.Fatalf("RunV2Turn: %v", err)
		}
		if result.QuizTrigger == nil {
			t.Fatal("expected QuizTrigger")
		}
		if result.QuizTrigger.Scope != "PCA 主成分分析" ||
			result.QuizTrigger.Count != 4 ||
			result.QuizTrigger.Mode != "comprehensive" {
			t.Fatalf("unexpected quiz trigger: %#v", result.QuizTrigger)
		}
		if !strings.Contains(result.WhisperNote, "已准备随堂检验") {
			t.Fatalf("whisper note missing quiz trigger: %q", result.WhisperNote)
		}
	})
}

func TestV2AgentWeakModelToolCallJSONFallback(t *testing.T) {
	provider := &llm.MockProvider{
		Caps: llm.Capabilities{Tools: false},
		Replies: []llm.MockReply{
			{Content: `{"tool_call":{"name":"update_handout","arguments":{"title":"弱模型讲义","steps":["认识 PCA","理解投影方向","练习判断"]}}}`},
			{Content: "已经根据工具结果生成动态讲义。"},
		},
	}
	tutor, store := newV2TestTutor(t, provider, nil)
	session := mustV2StudySession(t, store, "弱模型测试")
	result, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
		SessionID: session.ID,
		UserText:  "请给我 PCA 路线",
	})
	if err != nil {
		t.Fatalf("RunV2Turn: %v", err)
	}
	calls := provider.Calls()
	if len(calls) != 2 {
		t.Fatalf("expected 2 provider calls, got %d", len(calls))
	}
	if len(calls[0].Tools) != 0 || calls[0].ToolChoice != "" {
		t.Fatalf("weak model request should not advertise native tools: %#v", calls[0])
	}
	if result.HandoutUpdated == nil || result.HandoutUpdated.Title != "弱模型讲义" {
		t.Fatalf("weak model JSON tool call did not update handout: %#v", result.HandoutUpdated)
	}
	if len(result.ToolHistory) != 1 || !strings.HasPrefix(result.ToolHistory[0], v2ToolUpdateHandout) {
		t.Fatalf("unexpected weak-model tool history: %#v", result.ToolHistory)
	}
	foundToolResult := false
	for _, message := range calls[1].Messages {
		if message.Role == llm.RoleUser && strings.Contains(message.Content, "工具 update_handout 返回：\n") {
			foundToolResult = true
		}
	}
	if !foundToolResult {
		t.Fatalf("weak model follow-up did not include tool result: %#v", calls[1].Messages)
	}
	if !strings.Contains(result.Reply, "已经根据工具结果生成动态讲义") {
		t.Fatalf("unexpected weak model reply: %q", result.Reply)
	}
}

func TestV2AgentZeroMaterialHandoutThenAttachKeepsContext(t *testing.T) {
	searcher := &v2TestSearcher{results: []grounding.SearchResult{{
		Title:   "PCA overview",
		URL:     "https://example.org/pca",
		Snippet: "Principal component analysis transforms correlated variables.",
		Source:  "test",
	}}}
	fetcher := &v2TestFetcher{pages: map[string]grounding.FetchedPage{
		"https://example.org/pca": {
			URL:         "https://example.org/pca",
			StatusCode:  200,
			ContentType: "text/plain",
			CleanText:   "PCA transforms correlated variables into uncorrelated components.",
		},
	}}
	provider := &llm.MockProvider{
		Caps: llm.Capabilities{Tools: true},
		Replies: []llm.MockReply{
			{ToolCalls: []llm.ToolCall{{ID: "web-zero", Name: v2ToolWebVerify, Arguments: `{"public_query":"PCA principal component analysis"}`}}},
			{ToolCalls: []llm.ToolCall{{ID: "handout-zero", Name: v2ToolUpdateHandout, Arguments: `{"title":"PCA 入门路线","steps":["先看投影直觉","再看协方差矩阵","最后判断主成分"],"citations":[{"label":"PCA overview","url":"https://example.org/pca","verified":true}]}`}}},
			{Content: "第一轮先建立直觉：PCA 是在找让方差最大的新方向。"},
		},
	}
	tutor, store := newV2TestTutor(t, provider, func(cfg *TutorConfig) {
		cfg.Grounder = newV2TestGrounder(searcher)
		cfg.PageFetcher = fetcher
	})
	session := mustV2StudySession(t, store, "零资料 PCA")

	first, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
		SessionID:      session.ID,
		UserText:       "请从零讲起 PCA",
		AllowWebVerify: true,
	})
	if err != nil {
		t.Fatalf("first RunV2Turn: %v", err)
	}
	if first.HandoutUpdated == nil || len(first.HandoutUpdated.Steps) < 3 {
		t.Fatalf("zero-material first turn did not generate handout: %#v", first.HandoutUpdated)
	}
	if len(first.HandoutUpdated.Citations) == 0 ||
		first.HandoutUpdated.Citations[0].URL != "https://example.org/pca" ||
		!first.HandoutUpdated.Citations[0].Verified {
		t.Fatalf("zero-material handout missing verified source: %#v", first.HandoutUpdated.Citations)
	}
	if len(provider.Calls()) != 3 {
		t.Fatalf("expected 3 first-turn provider calls, got %d", len(provider.Calls()))
	}
	firstSystem := provider.Calls()[0].Messages[0].Content
	if !strings.Contains(firstSystem, "零资料模式") || !strings.Contains(firstSystem, "这是第一轮") {
		t.Fatalf("first-turn prompt missing zero-material instructions: %q", firstSystem)
	}
	foundVerifiedSource := false
	for _, citation := range first.Citations {
		if citation.URL == "https://example.org/pca" && citation.Verified {
			foundVerifiedSource = true
		}
	}
	if !foundVerifiedSource {
		t.Fatalf("zero-material first turn missing verified source: %#v", first.Citations)
	}
	if !strings.Contains(first.WhisperNote, "已更新动态讲义") || !strings.Contains(first.WhisperNote, "已联网核实") {
		t.Fatalf("zero-material whisper note incomplete: %q", first.WhisperNote)
	}

	file := seedV2Material(t, store, session.ID, "pca-notes.pdf", map[int]string{
		1: "PCA 通过正交变换把原始变量变成互不相关的主成分。",
	})
	provider.Reset()
	provider.Replies = []llm.MockReply{{Content: "结合刚挂接的讲义，我们继续看正交变换。"}}

	second, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
		SessionID: session.ID,
		UserText:  "请结合刚挂接的资料继续讲",
	})
	if err != nil {
		t.Fatalf("second RunV2Turn: %v", err)
	}
	if second.Reply == "" {
		t.Fatal("second turn reply is empty")
	}
	secondCalls := provider.Calls()
	if len(secondCalls) != 1 {
		t.Fatalf("expected 1 second-turn provider call, got %d", len(secondCalls))
	}
	secondMessages := secondCalls[0].Messages
	if !strings.Contains(secondMessages[0].Content, "当前会话已挂接资料：pca-notes.pdf") ||
		!strings.Contains(secondMessages[0].Content, "PCA 通过正交变换把原始变量变成互不相关的主成分") {
		t.Fatalf("second-turn system prompt missing attached material: %q", secondMessages[0].Content)
	}
	foundFirstUser := false
	foundFirstAssistant := false
	for _, message := range secondMessages {
		if message.Role == llm.RoleUser && message.Content == "请从零讲起 PCA" {
			foundFirstUser = true
		}
		if message.Role == llm.RoleAssistant && strings.Contains(message.Content, "第一轮先建立直觉") {
			foundFirstAssistant = true
		}
	}
	if !foundFirstUser || !foundFirstAssistant {
		t.Fatalf("second-turn context lost first-turn messages: %#v", secondMessages)
	}
	if _, err := store.GetStudySession(session.ID); err != nil {
		t.Fatalf("reload session: %v", err)
	}
	files, err := store.ListSessionFiles(session.ID)
	if err != nil {
		t.Fatalf("list session files: %v", err)
	}
	messages, err := store.ListSessionMessages(session.ID)
	if err != nil {
		t.Fatalf("list session messages: %v", err)
	}
	if len(files) != 1 || files[0].ID != file.ID {
		t.Fatalf("attached file missing from session: %#v", files)
	}
	if len(messages) != 4 {
		t.Fatalf("expected 4 persisted messages, got %d", len(messages))
	}
}

func TestV2AgentFormulaImageMultimodalAndTextDegrade(t *testing.T) {
	pngData := makeV2TestPNG(t)
	attachment := memory.SessionMessageAttachment{
		Kind:     "image_crop",
		Label:    "公式框选",
		Text:     "σ² = (1/n) Σ (x_i - μ)²",
		ImageB64: base64.StdEncoding.EncodeToString(pngData),
		MIME:     "image/png",
	}

	t.Run("multimodal", func(t *testing.T) {
		provider := &llm.MockProvider{
			Caps:    llm.Capabilities{Tools: true, Vision: true},
			Replies: []llm.MockReply{{Content: "我看到框选的是方差公式。"}},
		}
		tutor, store := newV2TestTutor(t, provider, nil)
		session := mustV2StudySession(t, store, "公式学习")
		result, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
			SessionID:   session.ID,
			UserText:    "这个公式怎么理解？",
			Attachments: []memory.SessionMessageAttachment{attachment},
		})
		if err != nil {
			t.Fatalf("RunV2Turn: %v", err)
		}
		if result.Reply == "" {
			t.Fatal("multimodal reply is empty")
		}
		calls := provider.Calls()
		if len(calls) != 1 || !calls[0].HasImages() {
			t.Fatalf("expected one multimodal request, got %#v", calls)
		}
		userMessage := calls[0].Messages[len(calls[0].Messages)-1]
		foundImage := false
		for _, part := range userMessage.Parts {
			if part.Type == llm.PartImage && part.ImageMIME == "image/png" && string(part.ImageData) == string(pngData) {
				foundImage = true
			}
		}
		if !foundImage {
			t.Fatalf("image part was not passed to provider: %#v", userMessage.Parts)
		}
		if !strings.Contains(userMessage.TextContent(), "公式框选") {
			t.Fatalf("multimodal text part missing attachment context: %q", userMessage.TextContent())
		}
		if !strings.Contains(calls[0].Messages[0].Content, "框选截图") {
			t.Fatalf("system prompt missing image-crop instruction: %q", calls[0].Messages[0].Content)
		}
	})

	t.Run("text_only_model_degrades", func(t *testing.T) {
		provider := &llm.MockProvider{
			Caps:    llm.Capabilities{Tools: true, Vision: false},
			Replies: []llm.MockReply{{Content: "我先按文字里的公式解释。"}},
		}
		tutor, store := newV2TestTutor(t, provider, nil)
		session := mustV2StudySession(t, store, "公式学习")
		result, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
			SessionID:   session.ID,
			UserText:    "这个公式怎么理解？",
			Attachments: []memory.SessionMessageAttachment{attachment},
		})
		if err != nil {
			t.Fatalf("RunV2Turn: %v", err)
		}
		calls := provider.Calls()
		if len(calls) != 1 {
			t.Fatalf("text-only model should receive one degraded request, got %d", len(calls))
		}
		if calls[0].HasImages() {
			t.Fatalf("text-only model request should not include image part: %#v", calls[0])
		}
		userMessage := calls[0].Messages[len(calls[0].Messages)-1]
		if !strings.Contains(userMessage.TextContent(), "当前模型无法查看这张框选图片") ||
			!strings.Contains(userMessage.TextContent(), "当前只能依据文字内容回答") {
			t.Fatalf("degraded user message missing explanation: %q", userMessage.TextContent())
		}
		if !strings.Contains(result.Reply, "当前模型暂时看不了图片") || !strings.Contains(result.Reply, "我先按文字里的公式解释") {
			t.Fatalf("degraded reply missing explanation or model answer: %q", result.Reply)
		}
	})

	t.Run("vision_rejection_retries_text_only", func(t *testing.T) {
		provider := &llm.MockProvider{
			Caps: llm.Capabilities{Tools: true, Vision: true},
			Handler: func(_ context.Context, req llm.Request) (llm.Response, error) {
				if req.HasImages() {
					return llm.Response{}, llm.ErrVisionNotSupported
				}
				return llm.Response{Content: "已改为只读文字说明。"}, nil
			},
		}
		tutor, store := newV2TestTutor(t, provider, nil)
		session := mustV2StudySession(t, store, "公式学习")
		result, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
			SessionID:   session.ID,
			UserText:    "这个公式怎么理解？",
			Attachments: []memory.SessionMessageAttachment{attachment},
		})
		if err != nil {
			t.Fatalf("RunV2Turn: %v", err)
		}
		calls := provider.Calls()
		if len(calls) != 2 {
			t.Fatalf("expected image attempt plus text retry, got %d calls", len(calls))
		}
		if !calls[0].HasImages() || calls[1].HasImages() {
			t.Fatalf("expected first call image and retry text-only: %#v", calls)
		}
		if !strings.Contains(result.Reply, "当前模型暂时看不了图片") || !strings.Contains(result.Reply, "已改为只读文字说明") {
			t.Fatalf("vision rejection fallback missing explanation: %q", result.Reply)
		}
	})
}

func TestV2AgentToolStatusAndWhisperNoteUseCleanCopy(t *testing.T) {
	provider := &llm.MockProvider{
		Caps: llm.Capabilities{Tools: true},
		Replies: []llm.MockReply{
			{ToolCalls: []llm.ToolCall{
				{ID: "status-read", Name: v2ToolReadMaterial, Arguments: `{"page":2}`},
				{ID: "status-search", Name: v2ToolSearchKnowledge, Arguments: `{"query":"PCA 改判 能力证据"}`},
				{ID: "status-handout", Name: v2ToolUpdateHandout, Arguments: `{"title":"PCA 路线","steps":["认识投影方向"]}`},
				{ID: "status-quiz", Name: v2ToolStartQuiz, Arguments: `{"scope":"PCA","count":2,"mode":"quick"}`},
			}},
			{Content: "整理完成。"},
		},
	}
	tutor, store := newV2TestTutor(t, provider, nil)
	session := mustV2StudySession(t, store, "状态测试")
	seedV2Material(t, store, session.ID, "pca.pdf", map[int]string{
		1: "第一页",
		2: "第二页：主成分方向由协方差矩阵决定。",
	})
	seedV2ConceptCard(t, store, memory.ConceptCard{
		CanonicalName: "PCA 改判 能力证据 错因假设 确认忘记 独立作答防透题 知识点速查 盲区中心 L1/L2/L3 Harness 透视",
		Course:        "机器学习",
		CoreSummary:   "核心摘要",
		EvidenceLevel: memory.EvidenceTouched,
	})

	var statuses []string
	result, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
		SessionID: session.ID,
		UserText:  "整理一下",
		OnToolStatus: func(whisper string) {
			statuses = append(statuses, whisper)
		},
	})
	if err != nil {
		t.Fatalf("RunV2Turn: %v", err)
	}
	if len(statuses) < 4 {
		t.Fatalf("expected at least 4 tool statuses, got %#v", statuses)
	}
	for _, status := range statuses {
		if strings.TrimSpace(status) == "" {
			t.Fatalf("empty tool status received: %#v", statuses)
		}
		assertNoForbiddenCopy(t, status)
	}
	if result.WhisperNote == "" {
		t.Fatal("expected non-empty whisper note")
	}
	assertNoForbiddenCopy(t, result.WhisperNote)
	for _, want := range []string{"已参考 P1、P2", "旧笔记", "已更新动态讲义", "已准备随堂检验"} {
		if !strings.Contains(result.WhisperNote, want) {
			t.Fatalf("whisper note missing %q: %q", want, result.WhisperNote)
		}
	}
	if result.AssistantMsg.WhisperNote != result.WhisperNote {
		t.Fatalf("assistant message whisper note = %q, want %q", result.AssistantMsg.WhisperNote, result.WhisperNote)
	}
}

func TestV2WebVerifyBlocksLibraryInsightsAndShortPrivateSnippets(t *testing.T) {
	store, err := memory.Open(":memory:")
	if err != nil {
		t.Fatalf("memory.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// Seed a private concept card from another session with a short verbatim student insight.
	seedV2ConceptCard(t, store, memory.ConceptCard{
		CanonicalName: "PCA 主成分分析",
		Course:        "机器学习",
		CoreSummary:   "最大方差方向投影",
		UserInsights: []memory.ConceptInsight{
			{Text: "张三宿舍里红酒实验私密笔记", SessionID: "other-sess"},
		},
		Pitfalls: []memory.ConceptPitfall{
			{Description: "期末卷子第三题偷偷忘掉中心化"},
		},
	})
	sess := mustV2StudySession(t, store, "新会话")
	rt := &v2ToolRuntime{
		tutor: &Tutor{
			cfg: TutorConfig{
				Store:    store,
				Grounder: grounding.NewGrounder(grounding.Config{Enabled: true}, nil),
			},
		},
		session: sess,
		req:     V2TurnRequest{SessionID: sess.ID, AllowWebVerify: true},
	}

	// Private library snippets (even 10-12 runes) and PII must be blocked.
	for _, blocked := range []string{
		"张三宿舍里红酒实验私密",
		"期末卷子第三题偷偷忘掉",
		"test@example.com PCA",
		"13800138000 KNN",
		"我的笔记 PCA",
	} {
		if rt.webQueryAllowed(blocked) {
			t.Fatalf("webQueryAllowed(%q) = true, want false (privacy guard)", blocked)
		}
	}
	// Clean public technical terms remain allowed.
	if !rt.webQueryAllowed("PCA covariance eigenvector") {
		t.Fatal("expected clean public technical query to be allowed")
	}
}

func TestV2CompactSessionAsyncRollingAndPromptPrefixStability(t *testing.T) {
	const agentSpec = "固定人设补充：先问直觉，再讲公式。"
	summaryText := "前情备忘：学生正在学 PCA，喜欢先听生活比喻。"
	provider := &llm.MockProvider{
		Replies: []llm.MockReply{{Content: summaryText}},
	}
	tutor, store := newV2TestTutor(t, provider, func(cfg *TutorConfig) {
		cfg.AgentSpec = agentSpec
	})
	session := mustV2StudySession(t, store, "PCA 长对话")
	if _, err := store.SaveLearnerProfile("平时写 Java，喜欢先听生活比喻"); err != nil {
		t.Fatalf("SaveLearnerProfile: %v", err)
	}
	seedV2Material(t, store, session.ID, "pca.pdf", map[int]string{
		1: "第一页：方差与协方差直觉。",
		2: "第二页：特征向量方向保持不变。",
	})
	handout := memory.DynamicHandout{
		Title: "PCA 学习路线",
		Steps: []memory.HandoutStep{
			{Title: "方差直觉", Status: "done"},
			{Title: "协方差矩阵", Status: "current"},
			{Title: "特征向量", Status: "pending"},
		},
	}
	if err := store.UpdateStudySessionHandout(session.ID, handout); err != nil {
		t.Fatalf("UpdateStudySessionHandout: %v", err)
	}
	longQuote := strings.Repeat("原文摘录", 80)
	for i := 1; i <= 22; i++ {
		role := "user"
		content := fmt.Sprintf("消息-%02d-%s", i, strings.Repeat("内容", 8))
		if i%2 == 0 {
			role = "assistant"
			content = fmt.Sprintf("老师回复-%02d", i)
		}
		msg := memory.SessionMessage{SessionID: session.ID, Role: role, Content: content}
		if role == "user" {
			msg.Attachments = []memory.SessionMessageAttachment{{
				Kind:  "quote",
				Page:  i,
				Label: fmt.Sprintf("引用第 %d 页", i),
				Text:  fmt.Sprintf("引用原文-%02d-%s", i, longQuote),
			}}
			if i == 21 {
				msg.Attachments = append(msg.Attachments, memory.SessionMessageAttachment{
					Kind:     "image_crop",
					Page:     i,
					Label:    "公式截图",
					ImageB64: "iVBORw0KGgo=",
					MIME:     "image/png",
				})
			}
		}
		if _, err := store.AppendSessionMessage(msg); err != nil {
			t.Fatalf("AppendSessionMessage #%d: %v", i, err)
		}
	}
	beforeMsgs, err := store.ListSessionMessages(session.ID)
	if err != nil || len(beforeMsgs) != 22 {
		t.Fatalf("ListSessionMessages before compact: len=%d err=%v", len(beforeMsgs), err)
	}

	compacted, err := tutor.CompactV2Session(context.Background(), session.ID)
	if err != nil {
		t.Fatalf("CompactV2Session: %v", err)
	}
	if !compacted.Compacted || compacted.SummarizedUntil != 8 || compacted.CollapsedCount != 8 || compacted.Summary != summaryText {
		t.Fatalf("unexpected compact result: %#v", compacted)
	}
	calls := provider.Calls()
	if len(calls) != 1 {
		t.Fatalf("expected 1 compaction model call, got %d", len(calls))
	}
	compactPrompt := calls[0].Messages[1].Content
	if !strings.Contains(compactPrompt, "引用第 1 页") || strings.Contains(compactPrompt, longQuote) {
		t.Fatalf("compaction prompt missing truncated quote excerpt: %q", compactPrompt)
	}
	reloaded, err := store.GetStudySession(session.ID)
	if err != nil {
		t.Fatalf("GetStudySession after compact: %v", err)
	}
	if reloaded.RollingSummary != summaryText || reloaded.SummarizedUntilSeq != 8 {
		t.Fatalf("session summary not persisted: %+v", reloaded)
	}
	afterMsgs, err := store.ListSessionMessages(session.ID)
	if err != nil || !reflect.DeepEqual(beforeMsgs, afterMsgs) {
		t.Fatalf("compaction modified session_messages: len=%d err=%v", len(afterMsgs), err)
	}

	second, err := tutor.CompactV2Session(context.Background(), session.ID)
	if err != nil {
		t.Fatalf("second CompactV2Session: %v", err)
	}
	if second.Compacted || len(provider.Calls()) != 1 {
		t.Fatalf("insufficient new messages should not call model again: %#v calls=%d", second, len(provider.Calls()))
	}

	provider.Reset()
	provider.Replies = []llm.MockReply{{Content: "第一轮回答"}}
	firstTurn, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
		SessionID:   session.ID,
		UserText:    "继续讲 PCA",
		CurrentPage: 1,
	})
	if err != nil {
		t.Fatalf("RunV2Turn after compact: %v", err)
	}
	if firstTurn.Reply != "第一轮回答" {
		t.Fatalf("unexpected reply: %q", firstTurn.Reply)
	}
	runCalls := provider.Calls()
	if len(runCalls) != 1 {
		t.Fatalf("expected 1 RunV2Turn call, got %d", len(runCalls))
	}
	systemPrompt := runCalls[0].Messages[0].Content
	for _, want := range []string{
		agentSpec,
		"平时写 Java，喜欢先听生活比喻",
		summaryText,
		"PCA 学习路线",
		"已完成",
		"进行中",
		"待学",
	} {
		if !strings.Contains(systemPrompt, want) {
			t.Fatalf("system prompt missing %q: %q", want, systemPrompt)
		}
	}
	orderMarkers := []string{agentSpec, "平时写 Java，喜欢先听生活比喻", summaryText, "PCA 学习路线", "当前挂接资料上下文："}
	lastIndex := -1
	for _, marker := range orderMarkers {
		idx := strings.Index(systemPrompt, marker)
		if idx <= lastIndex {
			t.Fatalf("system prompt sections out of order at %q: %q", marker, systemPrompt)
		}
		lastIndex = idx
	}
	if len(runCalls[0].Messages) != 16 {
		t.Fatalf("expected system + 14 recent history + current user, got %d", len(runCalls[0].Messages))
	}
	foundRecentQuote := false
	foundImagePlaceholder := false
	for _, msg := range runCalls[0].Messages[1:] {
		if strings.Contains(msg.Content, "消息-01-") || strings.Contains(msg.Content, "老师回复-02") {
			t.Fatalf("compacted old message leaked into history: %q", msg.Content)
		}
		if strings.Contains(msg.Content, "[曾引用第 9 页]") {
			foundRecentQuote = true
		}
		if strings.Contains(msg.Content, "[曾附框选截图：公式截图]") {
			foundImagePlaceholder = true
		}
		if strings.Contains(msg.Content, "iVBORw0KGgo=") {
			t.Fatalf("history leaked base64 image data: %q", msg.Content)
		}
	}
	if !foundRecentQuote || !foundImagePlaceholder {
		t.Fatalf("history missing quote/image placeholders: quote=%v image=%v", foundRecentQuote, foundImagePlaceholder)
	}

	provider.Reset()
	provider.Replies = []llm.MockReply{{Content: "第二轮回答"}}
	if _, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
		SessionID:   session.ID,
		UserText:    "再讲讲特征向量",
		CurrentPage: 2,
	}); err != nil {
		t.Fatalf("second RunV2Turn: %v", err)
	}
	secondSystem := provider.Calls()[0].Messages[0].Content
	firstTail := strings.Index(systemPrompt, "当前挂接资料上下文：")
	secondTail := strings.Index(secondSystem, "当前挂接资料上下文：")
	if firstTail < 0 || secondTail < 0 || systemPrompt[:firstTail] != secondSystem[:secondTail] {
		t.Fatal("system prompt stable prefix changed between turns")
	}
	if !strings.Contains(systemPrompt, "- 当前页：第 1 页") || !strings.Contains(secondSystem, "- 当前页：第 2 页") {
		t.Fatalf("dynamic page context not in tail: first=%q second=%q", systemPrompt[firstTail:], secondSystem[secondTail:])
	}
}

func TestV2RecallIncludesOneHopContrastLink(t *testing.T) {
	provider := &llm.MockProvider{
		Replies: []llm.MockReply{{Content: "我们对比着讲。"}},
	}
	tutor, store := newV2TestTutor(t, provider, nil)
	session := mustV2StudySession(t, store, "特征值专题")
	direct := seedV2ConceptCard(t, store, memory.ConceptCard{
		CanonicalName: "特征值分解",
		Aliases:       []string{"EVD"},
		Course:        "线性代数",
		CoreSummary:   "矩阵可对角化时分解为特征向量与特征值。",
	})
	contrast := seedV2ConceptCard(t, store, memory.ConceptCard{
		CanonicalName: "二次型合同",
		Course:        "线性代数",
		CoreSummary:   "可逆线性变换保持正负惯性指数。",
	})
	if err := store.UpsertConceptLink(memory.ConceptLink{
		FromCardID:   direct.ID,
		ToCardID:     contrast.ID,
		RelationType: memory.RelationContrast,
	}); err != nil {
		t.Fatalf("UpsertConceptLink: %v", err)
	}
	result, err := tutor.RunV2Turn(context.Background(), V2TurnRequest{
		SessionID: session.ID,
		UserText:  "请讲讲特征值分解",
	})
	if err != nil {
		t.Fatalf("RunV2Turn: %v", err)
	}
	foundDirect, foundContrast := false, false
	for _, id := range result.RecalledCardIDs {
		if id == direct.ID {
			foundDirect = true
		}
		if id == contrast.ID {
			foundContrast = true
		}
	}
	if !foundDirect || !foundContrast {
		t.Fatalf("one-hop contrast card missing: direct=%v contrast=%v ids=%v", foundDirect, foundContrast, result.RecalledCardIDs)
	}
	systemPrompt := provider.Calls()[0].Messages[0].Content
	if !strings.Contains(systemPrompt, "二次型合同") || !strings.Contains(systemPrompt, "（易混关联）") {
		t.Fatalf("system prompt missing one-hop relation label: %q", systemPrompt)
	}
}
