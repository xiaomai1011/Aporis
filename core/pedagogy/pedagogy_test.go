package pedagogy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	hctx "github.com/xiaomai1011/Aporis/core/context"
	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/guardrail"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

const allHitJSON = `{"items":[{"seq":1,"criterion":"指出气压随海拔升高而降低","hit":true,"evidence":"e1"},{"seq":2,"criterion":"说明沸点随之降低","hit":true,"evidence":"e2"}],"feedback":"回答完整"}`

type fixture struct {
	tutor     *Tutor
	store     *memory.Store
	mock      *llm.MockProvider
	notes     string
	kpID      string
	sourceID  string
	sessionID string
	chunkID   string
}

func setup(t *testing.T, replies ...llm.MockReply) *fixture {
	t.Helper()
	store, err := memory.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	src, err := store.SaveSource(memory.Source{Title: "物理讲义", SourceType: "text", Subject: "物理"})
	if err != nil {
		t.Fatalf("save source: %v", err)
	}
	chunk := memory.Chunk{ID: "c1", SourceID: src.ID, Seq: 1, Heading: "气压与沸点",
		Content: "海拔越高，大气压越低，水的沸点随之降低。在高原上用普通锅很难把水烧到一百摄氏度。"}
	if err := store.SaveChunks(src.ID, []memory.Chunk{chunk}); err != nil {
		t.Fatalf("save chunks: %v", err)
	}
	kp, err := store.SaveKnowledgePoint(memory.KnowledgePoint{
		SourceID: src.ID, ChunkID: chunk.ID, Subject: "物理", Title: "气压与沸点",
		Summary: "气压降低导致沸点降低", SourceLocator: "第 1 页", Status: memory.StatusUntested, Enabled: true,
	})
	if err != nil {
		t.Fatalf("save kp: %v", err)
	}
	if err := store.ReplaceRubricItems(kp.ID, []memory.RubricItem{
		{Criterion: "指出气压随海拔升高而降低", Seq: 1, Weight: 1, MustHit: true},
		{Criterion: "说明沸点随之降低", Seq: 2, Weight: 1, MustHit: true},
	}); err != nil {
		t.Fatalf("save rubrics: %v", err)
	}
	sess, err := store.CreateSession(memory.Session{
		Subject: "物理", SourceID: src.ID, TargetKPID: kp.ID, Title: "物理学习", Mode: memory.SessionStudy,
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	mock := &llm.MockProvider{Replies: replies}
	tutor, err := NewTutor(TutorConfig{Provider: mock, Store: store, NotesDir: t.TempDir(), PassThreshold: 0.80})
	if err != nil {
		t.Fatalf("new tutor: %v", err)
	}
	return &fixture{tutor: tutor, store: store, mock: mock, notes: tutor.cfg.NotesDir,
		kpID: kp.ID, sourceID: src.ID, sessionID: sess.ID, chunkID: chunk.ID}
}

func (f *fixture) docPath(sessionID string) string {
	return filepath.Join(f.notes, "weaknesses", "物理", sessionID+".md")
}

func eventTypes(t *testing.T, store *memory.Store, sessionID string) map[string]int {
	t.Helper()
	events, err := store.ListEvents(sessionID, 0)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	out := map[string]int{}
	for _, ev := range events {
		out[ev.EventType]++
	}
	return out
}

func TestDecideMasteryMatrix(t *testing.T) {
	cases := []struct {
		name    string
		verdict guardrail.GradeVerdict
		hint    int
		gaveUp  bool
		status  memory.MasteryStatus
		record  bool
		resolve bool
		reason  string
	}{
		{"independent pass", guardrail.GradeVerdict{Passed: true}, 0, false, memory.StatusMastered, false, true, "independent_mastery"},
		{"pass with L1", guardrail.GradeVerdict{Passed: true}, 1, false, memory.StatusWeakness, true, false, "used_hint_L1"},
		{"pass with L3", guardrail.GradeVerdict{Passed: true}, 3, false, memory.StatusWeakness, true, false, "used_hint_L3"},
		{"fail no hint", guardrail.GradeVerdict{Passed: false}, 0, false, memory.StatusWeakness, true, false, "rubric_miss"},
		{"fail with L2", guardrail.GradeVerdict{Passed: false}, 2, false, memory.StatusWeakness, true, false, "used_hint_L2_and_miss"},
		{"give up", guardrail.GradeVerdict{Passed: true}, 0, true, memory.StatusWeakness, true, false, "gave_up"},
		{"give up with hint", guardrail.GradeVerdict{Passed: true}, 2, true, memory.StatusWeakness, true, false, "gave_up"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DecideMastery(tc.verdict, tc.hint, tc.gaveUp)
			if got.NewStatus != tc.status || got.RecordWeakness != tc.record || got.ResolveWeakness != tc.resolve || got.Reason != tc.reason {
				t.Fatalf("unexpected outcome: %+v", got)
			}
		})
	}
	for in, want := range map[int]int{-2: 1, 0: 1, 1: 1, 2: 2, 3: 3, 9: 3} {
		if got := ClampHintLevel(in); got != want {
			t.Fatalf("ClampHintLevel(%d)=%d want %d", in, got, want)
		}
	}
}

func TestNewTutorValidation(t *testing.T) {
	store, err := memory.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := NewTutor(TutorConfig{Store: store}); err == nil {
		t.Fatal("expected error for nil provider")
	}
	if _, err := NewTutor(TutorConfig{Provider: &llm.MockProvider{}}); err == nil {
		t.Fatal("expected error for nil store")
	}
}

func TestAskQuestionStreams(t *testing.T) {
	f := setup(t, llm.MockReply{Content: "问题：为什么高原上用普通锅很难把水烧到一百摄氏度？"})
	var streamed strings.Builder
	res, err := f.tutor.AskQuestion(context.Background(), AskQuestionRequest{
		SessionID: f.sessionID, KPID: f.kpID,
		OnChunk: func(c llm.StreamChunk) error {
			streamed.WriteString(c.Delta)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("AskQuestion: %v", err)
	}
	if res.Question == "" || streamed.String() != res.Question {
		t.Fatalf("stream mismatch: %q vs %q", streamed.String(), res.Question)
	}
	if len(res.Trace.SelectedChunkIDs) == 0 || res.Trace.SelectedChunkIDs[0] != f.chunkID {
		t.Fatalf("expected focus chunk selected: %v", res.Trace.SelectedChunkIDs)
	}
	if eventTypes(t, f.store, f.sessionID)["ask_question"] != 1 {
		t.Fatal("expected ask_question event")
	}
}

func TestRequestHintRewriteAndFallback(t *testing.T) {
	t.Run("rewrite passes", func(t *testing.T) {
		f := setup(t,
			llm.MockReply{Content: "答案是：海拔越高气压越低，沸点降低。"},
			llm.MockReply{Content: "关键词：气压、沸点；请定位原文第 1 页相关段落。"},
		)
		res, err := f.tutor.RequestHint(context.Background(), HintRequest{
			SessionID: f.sessionID, KPID: f.kpID, Level: 1, LearnerAttempt: "不知道",
		})
		if err != nil {
			t.Fatalf("RequestHint: %v", err)
		}
		if res.Level != 1 || res.Action != guardrail.ActionRewritten {
			t.Fatalf("unexpected hint result: %+v", res)
		}
		if !strings.Contains(res.Content, "关键词") || res.Trace.Guard == nil || !res.Trace.Guard.RewriteAttempted {
			t.Fatalf("unexpected trace/content: %+v", res)
		}
		if len(res.Trace.Guard.InitialViolations) == 0 || len(res.Trace.Guard.FinalViolations) != 0 {
			t.Fatalf("unexpected guard trace: %+v", res.Trace.Guard)
		}
		calls := f.mock.Calls()
		if len(calls) != 2 {
			t.Fatalf("expected 2 model calls, got %d", len(calls))
		}
		lastMsg := calls[1].Messages[len(calls[1].Messages)-1].Content
		if !strings.Contains(lastMsg, "违规项") || !strings.Contains(lastMsg, "direct_conclusion") {
			t.Fatalf("rewrite prompt missing violation detail: %s", lastMsg)
		}
		events := eventTypes(t, f.store, f.sessionID)
		if events["hint"] != 1 || events["guardrail_rewrite"] != 1 {
			t.Fatalf("unexpected events: %v", events)
		}
	})

	t.Run("second leak falls back", func(t *testing.T) {
		f := setup(t,
			llm.MockReply{Content: "答案是：海拔越高气压越低，沸点降低。"},
			llm.MockReply{Content: "正确答案就是气压越低沸点越低。"},
		)
		res, err := f.tutor.RequestHint(context.Background(), HintRequest{
			SessionID: f.sessionID, KPID: f.kpID, Level: 1,
		})
		if err != nil {
			t.Fatalf("RequestHint: %v", err)
		}
		if res.Action != guardrail.ActionFallback {
			t.Fatalf("expected fallback, got %s", res.Action)
		}
		if !strings.Contains(res.Content, "请先回到原文") {
			t.Fatalf("expected safe fallback content, got %q", res.Content)
		}
		if res.Trace.Guard == nil || len(res.Trace.Guard.FinalViolations) == 0 {
			t.Fatalf("expected final violations in trace: %+v", res.Trace.Guard)
		}
		events := eventTypes(t, f.store, f.sessionID)
		if events["hint"] != 1 || events["guardrail_rewrite"] != 1 {
			t.Fatalf("unexpected events: %v", events)
		}
	})
}

func TestFullWeaknessLifecycle(t *testing.T) {
	f := setup(t, llm.MockReply{Content: allHitJSON}, llm.MockReply{Content: allHitJSON})
	ctx := context.Background()

	// 1) 使用 L1 提示后答对：仍强制记入盲区并生成 Markdown。
	first, err := f.tutor.SubmitAnswer(ctx, SubmitAnswerRequest{
		SessionID: f.sessionID, KPID: f.kpID, Answer: "海拔高气压低所以沸点低", HintLevelUsed: 1,
	})
	if err != nil {
		t.Fatalf("SubmitAnswer: %v", err)
	}
	if !first.Verdict.Passed || first.Outcome.NewStatus != memory.StatusWeakness || !first.Outcome.RecordWeakness || first.WeaknessID == "" {
		t.Fatalf("unexpected first result: %+v", first)
	}
	kp, err := f.store.GetKnowledgePoint(f.kpID)
	if err != nil || kp.Status != memory.StatusWeakness {
		t.Fatalf("expected weakness status, got %+v err=%v", kp, err)
	}
	docPath := f.docPath(f.sessionID)
	data, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("expected weakness doc: %v", err)
	}
	if !strings.Contains(string(data), "气压与沸点") || !strings.Contains(string(data), "used_hint_L1") {
		t.Fatalf("unexpected doc content: %s", string(data))
	}

	// 2) 从盲区单开专项复测会话。
	retest, err := f.tutor.StartWeaknessRetest(ctx, first.WeaknessID)
	if err != nil {
		t.Fatalf("StartWeaknessRetest: %v", err)
	}
	if retest.Mode != memory.SessionWeaknessRetest || retest.TargetKPID != f.kpID || retest.SourceID != f.sourceID || retest.Subject != "物理" {
		t.Fatalf("unexpected retest session: %+v", retest)
	}

	// 3) 复测零提示独立答对：KP 变 mastered，活跃盲区清零，归档保留，原盲区文档删除。
	second, err := f.tutor.SubmitAnswer(ctx, SubmitAnswerRequest{
		SessionID: retest.ID, KPID: f.kpID, Answer: "海拔升高气压降低，因此沸点降低", HintLevelUsed: 0,
	})
	if err != nil {
		t.Fatalf("retest SubmitAnswer: %v", err)
	}
	if second.Outcome.NewStatus != memory.StatusMastered || !second.Outcome.ResolveWeakness || second.ResolvedCount != 1 || second.WeaknessID != "" {
		t.Fatalf("unexpected second result: %+v", second)
	}
	kp, _ = f.store.GetKnowledgePoint(f.kpID)
	if kp.Status != memory.StatusMastered || kp.ManualOverride {
		t.Fatalf("expected mastered non-manual kp, got %+v", kp)
	}
	active, _ := f.store.ListWeaknesses(memory.WeaknessFilter{KPID: f.kpID, Status: memory.WeaknessActive})
	if len(active) != 0 {
		t.Fatalf("expected no active weaknesses, got %d", len(active))
	}
	resolved, _ := f.store.ListWeaknesses(memory.WeaknessFilter{KPID: f.kpID, Status: memory.WeaknessResolved})
	if len(resolved) != 1 || resolved[0].ResolvedSessionID != retest.ID || resolved[0].ResolvedAt == nil {
		t.Fatalf("expected resolved archive, got %+v", resolved)
	}
	if _, err := os.Stat(docPath); !os.IsNotExist(err) {
		t.Fatalf("expected original weakness doc removed, err=%v", err)
	}
}

func TestGiveUpRecordsWeaknessAndExplanation(t *testing.T) {
	f := setup(t)
	res, err := f.tutor.GiveUp(context.Background(), f.sessionID, f.kpID)
	if err != nil {
		t.Fatalf("GiveUp: %v", err)
	}
	if res.Outcome.NewStatus != memory.StatusWeakness || res.Outcome.Reason != "gave_up" || res.WeaknessID == "" {
		t.Fatalf("unexpected outcome: %+v", res)
	}
	if !strings.Contains(res.Explanation, "参考解析") || !strings.Contains(res.Explanation, "指出气压随海拔升高而降低") {
		t.Fatalf("unexpected explanation: %q", res.Explanation)
	}
	w, err := f.store.GetWeakness(res.WeaknessID)
	if err != nil || !w.GaveUp || w.Reason != "gave_up" || w.Status != memory.WeaknessActive {
		t.Fatalf("unexpected weakness: %+v err=%v", w, err)
	}
	kp, _ := f.store.GetKnowledgePoint(f.kpID)
	if kp.Status != memory.StatusWeakness {
		t.Fatalf("expected weakness status, got %s", kp.Status)
	}
	data, err := os.ReadFile(f.docPath(f.sessionID))
	if err != nil || !strings.Contains(string(data), "是否放弃：是") {
		t.Fatalf("expected give-up doc, err=%v content=%s", err, string(data))
	}
	if eventTypes(t, f.store, f.sessionID)["give_up"] != 1 {
		t.Fatal("expected give_up event")
	}
}

func TestFreeAskAndSaveWeakness(t *testing.T) {
	longReply := "高原上水烧不开是因为海拔越高大气压越低，水的沸点随之降低。\n" +
		strings.Repeat("下面给出完整原理解析与逐步推导：", 40) + "\n" +
		"```go\nfunc boilAtAltitude(alt float64) float64 {\n\treturn 100 - alt*0.0033\n}\n```"
	f := setup(t,
		llm.MockReply{Content: longReply},
		llm.MockReply{Content: `{"items":[{"seq":1,"criterion":"准确解释「高原烧水」的核心概念或原因","hit":true,"evidence":"e1"},{"seq":2,"criterion":"结合原文片段或备注说明关键细节或应用","hit":true,"evidence":"e2"}],"feedback":"ok"}`},
	)
	ctx := context.Background()
	excerpt := "海拔越高，大气压越低，水的沸点随之降低。在高原上用普通锅很难把水烧到一百摄氏度。"

	// 自由追问已退出考试防剧透模式：可不传 Excerpt，允许完整代码块与长篇理论讲解，不被护栏拦截。
	res, err := f.tutor.FreeAsk(ctx, FreeAskRequest{
		SessionID: f.sessionID, SourceID: f.sourceID, Question: "为什么高原上水烧不开？请给出完整代码示例与推导",
	})
	if err != nil {
		t.Fatalf("FreeAsk: %v", err)
	}
	if res.Action != guardrail.ActionPass || res.Reply != longReply || res.Trace.Guard != nil || res.OffTopic {
		t.Fatalf("unexpected free ask result: %+v", res)
	}
	if !strings.Contains(res.Reply, "```go") || len([]rune(res.Reply)) < 450 {
		t.Fatalf("long reply should be preserved intact: %q", res.Reply)
	}
	if eventTypes(t, f.store, f.sessionID)["free_ask"] != 1 {
		t.Fatal("expected free_ask event")
	}

	saved, err := f.tutor.SaveFreeAskWeakness(ctx, SaveFreeAskWeaknessRequest{
		SessionID: f.sessionID, SourceID: f.sourceID, Title: "高原烧水",
		Excerpt: excerpt, Note: "不懂气压与沸点的关系",
	})
	if err != nil {
		t.Fatalf("SaveFreeAskWeakness: %v", err)
	}
	if saved.KP.ID == "" || saved.KP.Status != memory.StatusWeakness || saved.KP.Subject != "物理" {
		t.Fatalf("unexpected kp: %+v", saved.KP)
	}
	if saved.Weakness.ID == "" || saved.Weakness.Status != memory.WeaknessActive || saved.Weakness.Reason != "free_ask" {
		t.Fatalf("unexpected weakness: %+v", saved.Weakness)
	}
	if saved.SyncedDoc == "" {
		t.Fatal("expected synced doc path")
	}
	data, err := os.ReadFile(saved.SyncedDoc)
	if err != nil || !strings.Contains(string(data), "高原烧水") {
		t.Fatalf("expected weakness doc, err=%v content=%s", err, string(data))
	}

	// 自由追问盲区自带基础 Rubric，可直接单开复测并走完零提示独立掌握闭环。
	rubrics, err := f.store.ListRubricItems(saved.KP.ID)
	if err != nil || len(rubrics) != 2 || !rubrics[0].MustHit || rubrics[1].MustHit {
		t.Fatalf("expected 2 basic rubrics, got %+v err=%v", rubrics, err)
	}
	retest, err := f.tutor.StartWeaknessRetest(ctx, saved.Weakness.ID)
	if err != nil {
		t.Fatalf("StartWeaknessRetest: %v", err)
	}
	ans, err := f.tutor.SubmitAnswer(ctx, SubmitAnswerRequest{
		SessionID: retest.ID, KPID: saved.KP.ID, Answer: "高原气压低导致水的沸点降低", HintLevelUsed: 0,
	})
	if err != nil {
		t.Fatalf("retest SubmitAnswer: %v", err)
	}
	if ans.Outcome.NewStatus != memory.StatusMastered || !ans.Outcome.ResolveWeakness || ans.ResolvedCount != 1 {
		t.Fatalf("unexpected retest result: %+v", ans)
	}
	kp, _ := f.store.GetKnowledgePoint(saved.KP.ID)
	if kp.Status != memory.StatusMastered {
		t.Fatalf("expected mastered kp, got %s", kp.Status)
	}
	active, _ := f.store.ListWeaknesses(memory.WeaknessFilter{KPID: saved.KP.ID, Status: memory.WeaknessActive})
	if len(active) != 0 {
		t.Fatalf("expected no active weaknesses, got %d", len(active))
	}
	if _, err := os.Stat(saved.SyncedDoc); !os.IsNotExist(err) {
		t.Fatalf("expected original weakness doc removed, err=%v", err)
	}
}

type stubSearcher struct {
	name    string
	results []grounding.SearchResult
	err     error
	query   string
}

func (s *stubSearcher) Name() string { return s.name }

func (s *stubSearcher) Search(ctx context.Context, query string, maxResults int) ([]grounding.SearchResult, error) {
	s.query = query
	if s.err != nil {
		return nil, s.err
	}
	if maxResults > 0 && len(s.results) > maxResults {
		return s.results[:maxResults], nil
	}
	return s.results, nil
}

func TestFreeAskWithoutExcerptStreams(t *testing.T) {
	reply := "水的沸点随气压降低而降低：海拔升高时大气压下降，于是不到 100℃ 水就沸腾了。"
	f := setup(t, llm.MockReply{Content: reply})
	var streamed strings.Builder
	res, err := f.tutor.FreeAsk(context.Background(), FreeAskRequest{
		SessionID: f.sessionID, SourceID: f.sourceID, Question: "详细讲讲沸点和气压的关系",
		OnChunk: func(c llm.StreamChunk) error {
			streamed.WriteString(c.Delta)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("FreeAsk: %v", err)
	}
	if res.Reply != reply || streamed.String() != reply {
		t.Fatalf("stream mismatch: reply=%q streamed=%q", res.Reply, streamed.String())
	}
	if res.Action != guardrail.ActionPass || res.OffTopic || res.Trace.Guard != nil {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(res.Trace.SelectedChunkIDs) == 0 || res.Trace.SelectedChunkIDs[0] != f.chunkID {
		t.Fatalf("expected source chunks recalled without excerpt: %v", res.Trace.SelectedChunkIDs)
	}
	if !strings.Contains(strings.Join(res.Trace.Plugins, ","), "stream") {
		t.Fatalf("expected stream plugin: %v", res.Trace.Plugins)
	}
	calls := f.mock.Calls()
	if len(calls) != 1 {
		t.Fatalf("expected 1 model call, got %d", len(calls))
	}
	var sys, user strings.Builder
	for _, m := range calls[0].Messages {
		if m.Role == llm.RoleSystem {
			sys.WriteString(m.TextContent())
		} else {
			user.WriteString(m.TextContent())
		}
	}
	if strings.Contains(sys.String(), "绝不一口气讲透答案") || strings.Contains(sys.String(), "绝不直接给出完整答案") {
		t.Fatalf("free ask should not use exam anti-spoiler discipline: %s", sys.String())
	}
	for _, want := range []string{"自由追问", "理论精讲", "完整代码示例", "放弃看答案", "[偏题提示]", "联网参考依据"} {
		if !strings.Contains(sys.String(), want) {
			t.Fatalf("free ask system prompt missing %q: %s", want, sys.String())
		}
	}
	if strings.Contains(user.String(), "参考原文片段") {
		t.Fatalf("empty excerpt should not inject excerpt block: %s", user.String())
	}
	if !strings.Contains(user.String(), "学习者问题：详细讲讲沸点和气压的关系") {
		t.Fatalf("user turn missing question: %s", user.String())
	}
}

func TestFreeAskWithGrounding(t *testing.T) {
	t.Run("citations and context injected", func(t *testing.T) {
		searcher := &stubSearcher{name: "stub", results: []grounding.SearchResult{
			{Title: "沸点", URL: "https://example.com/boiling", Snippet: "气压降低时水的沸点降低", Source: "stub"},
		}}
		f := setup(t, llm.MockReply{Content: "结合原文与联网资料，气压降低导致沸点下降。"})
		f.tutor.cfg.Grounder = grounding.NewGrounder(grounding.Config{Enabled: true, Provider: "stub", MaxResults: 3}, searcher)
		res, err := f.tutor.FreeAsk(context.Background(), FreeAskRequest{
			SessionID: f.sessionID, SourceID: f.sourceID, Excerpt: "海拔越高，大气压越低，水的沸点随之降低。",
			Question: "水的沸点与气压是什么关系？", EnableWebSearch: true, SearchQuery: "沸点 气压",
			ActiveQuestion: "1. 为什么高原上水烧不开？",
		})
		if err != nil {
			t.Fatalf("FreeAsk: %v", err)
		}
		if len(res.Citations) != 1 || res.Citations[0].URL != "https://example.com/boiling" || res.Citations[0].Label != "沸点" {
			t.Fatalf("unexpected citations: %+v", res.Citations)
		}
		if res.Trace.Grounding == nil || res.Trace.Grounding.Provider != "stub" || len(res.Trace.Grounding.Results) != 1 {
			t.Fatalf("unexpected grounding trace: %+v", res.Trace.Grounding)
		}
		if !strings.Contains(strings.Join(res.Trace.Plugins, ","), "grounding") {
			t.Fatalf("expected grounding plugin: %v", res.Trace.Plugins)
		}
		if searcher.query == "" {
			t.Fatal("searcher was not invoked")
		}
		calls := f.mock.Calls()
		var user strings.Builder
		for _, m := range calls[0].Messages {
			if m.Role != llm.RoleSystem {
				user.WriteString(m.TextContent())
			}
		}
		for _, want := range []string{"https://example.com/boiling", "气压降低时水的沸点降低", "联网参考依据", "当前正在闯关的考题", "1. 为什么高原上水烧不开？", "参考原文片段", "学习者问题：水的沸点与气压是什么关系？"} {
			if !strings.Contains(user.String(), want) {
				t.Fatalf("free ask user turn missing %q: %s", want, user.String())
			}
		}
	})

	t.Run("search failure does not block reply", func(t *testing.T) {
		searcher := &stubSearcher{name: "stub", err: errors.New("network down")}
		f := setup(t, llm.MockReply{Content: "即使联网失败也能基于原文回答。"})
		f.tutor.cfg.Grounder = grounding.NewGrounder(grounding.Config{Enabled: true, Provider: "stub", MaxResults: 3}, searcher)
		res, err := f.tutor.FreeAsk(context.Background(), FreeAskRequest{
			SessionID: f.sessionID, SourceID: f.sourceID, Question: "解释一下气压与沸点", EnableWebSearch: true, SearchQuery: "气压 沸点",
		})
		if err != nil {
			t.Fatalf("FreeAsk should not fail on grounding error: %v", err)
		}
		if res.Reply == "" || len(res.Citations) != 0 {
			t.Fatalf("unexpected result: %+v", res)
		}
		if res.Trace.Grounding == nil || len(res.Trace.Grounding.Warnings) == 0 {
			t.Fatalf("expected grounding warnings in trace: %+v", res.Trace.Grounding)
		}
	})
}

func TestFreeAskOffTopicPrefix(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"[偏题提示] 晚饭可以吃番茄牛腩面。", "晚饭可以吃番茄牛腩面。"},
		{"[偏题提示]：晚饭可以吃番茄牛腩面。", "晚饭可以吃番茄牛腩面。"},
		{"[偏题提示]: 晚饭可以吃番茄牛腩面。", "晚饭可以吃番茄牛腩面。"},
		{"【偏题提示】晚饭可以吃番茄牛腩面。", "晚饭可以吃番茄牛腩面。"},
	}
	for _, tc := range cases {
		got, ok := stripOffTopicPrefix(tc.raw)
		if !ok || got != tc.want {
			t.Fatalf("stripOffTopicPrefix(%q) = %q, %t; want %q, true", tc.raw, got, ok, tc.want)
		}
	}
	if got, ok := stripOffTopicPrefix("正常回答"); ok || got != "正常回答" {
		t.Fatalf("normal reply should not be flagged: %q, %t", got, ok)
	}

	f := setup(t, llm.MockReply{Content: "[偏题提示]：晚饭可以吃番茄牛腩面，祝你胃口好！"})
	res, err := f.tutor.FreeAsk(context.Background(), FreeAskRequest{
		SessionID: f.sessionID, SourceID: f.sourceID, Question: "晚饭吃什么？",
	})
	if err != nil {
		t.Fatalf("FreeAsk: %v", err)
	}
	if !res.OffTopic || res.Reply != "晚饭可以吃番茄牛腩面，祝你胃口好！" || strings.HasPrefix(res.Reply, "[偏题提示]") {
		t.Fatalf("unexpected off-topic result: %+v", res)
	}
	events, err := f.store.ListEvents(f.sessionID, 0)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	found := false
	for _, ev := range events {
		if ev.EventType != "free_ask" {
			continue
		}
		var payload struct {
			Reply    string `json:"reply"`
			OffTopic bool   `json:"off_topic"`
		}
		if err := json.Unmarshal([]byte(ev.PayloadJSON), &payload); err != nil {
			t.Fatalf("unmarshal free_ask payload: %v", err)
		}
		if payload.Reply == res.Reply && payload.OffTopic {
			found = true
		}
	}
	if !found {
		t.Fatalf("free_ask event missing reply/off_topic: %+v", events)
	}
}

func TestFreeAskAndGradeEventsPersistFullPayload(t *testing.T) {
	firstGrade := `{"items":[{"seq":1,"criterion":"达特茅斯学院","status":"hit","hit":true,"credit":1.0,"evidence":"e1"},{"seq":2,"criterion":"1956年","status":"miss","hit":false,"credit":0.0,"evidence":"e2"}],"feedback":"再想想年份。"}`
	secondGrade := `{"items":[{"seq":2,"criterion":"1956年","status":"hit","hit":true,"credit":1.0,"evidence":"e2"}],"feedback":"补答正确。"}`
	f := setup(t,
		llm.MockReply{Content: "自由追问的完整回复。"},
		llm.MockReply{Content: checkQuestionJSON},
		llm.MockReply{Content: firstGrade},
		llm.MockReply{Content: secondGrade},
	)
	ctx := context.Background()

	freeRes, err := f.tutor.FreeAsk(ctx, FreeAskRequest{
		SessionID: f.sessionID, SourceID: f.sourceID, Question: "解释气压与沸点",
	})
	if err != nil {
		t.Fatalf("FreeAsk: %v", err)
	}
	if freeRes.Reply == "" {
		t.Fatal("empty free ask reply")
	}
	if _, err := f.tutor.AskQuestion(ctx, AskQuestionRequest{SessionID: f.sessionID, KPID: f.kpID}); err != nil {
		t.Fatalf("AskQuestion: %v", err)
	}
	first, err := f.tutor.SubmitAnswer(ctx, SubmitAnswerRequest{
		SessionID: f.sessionID, KPID: f.kpID, Answer: "  达特茅斯学院  ",
	})
	if err != nil {
		t.Fatalf("SubmitAnswer first: %v", err)
	}
	second, err := f.tutor.SubmitAnswer(ctx, SubmitAnswerRequest{
		SessionID: f.sessionID, KPID: f.kpID, Answer: "1956年", IsRetry: true, PassedSeqs: first.PassedSeqs,
	})
	if err != nil {
		t.Fatalf("SubmitAnswer second: %v", err)
	}
	if second.WeaknessID == "" {
		t.Fatal("expected weakness id on retry pass")
	}

	events, err := f.store.ListEvents(f.sessionID, 0)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	type freeAskPayload struct {
		SourceID  string            `json:"source_id"`
		Excerpt   string            `json:"excerpt"`
		Question  string            `json:"question"`
		Reply     string            `json:"reply"`
		Citations []memory.Citation `json:"citations"`
		OffTopic  bool              `json:"off_topic"`
		Action    guardrail.Action  `json:"action"`
	}
	type gradePayload struct {
		Answer     string `json:"answer"`
		IsRetry    bool   `json:"is_retry"`
		CanRetry   bool   `json:"can_retry"`
		PassedSeqs []int  `json:"passed_seqs"`
		MissedSeqs []int  `json:"missed_seqs"`
	}
	var freeFound bool
	var grades []gradePayload
	for _, ev := range events {
		switch ev.EventType {
		case "free_ask":
			var p freeAskPayload
			if err := json.Unmarshal([]byte(ev.PayloadJSON), &p); err != nil {
				t.Fatalf("unmarshal free_ask: %v", err)
			}
			if p.Reply == freeRes.Reply && p.Question == "解释气压与沸点" && p.SourceID == f.sourceID && p.Action == guardrail.ActionPass && !p.OffTopic {
				freeFound = true
			}
		case "grade":
			var p gradePayload
			if err := json.Unmarshal([]byte(ev.PayloadJSON), &p); err != nil {
				t.Fatalf("unmarshal grade: %v", err)
			}
			grades = append(grades, p)
		}
	}
	if !freeFound {
		t.Fatalf("free_ask event missing reply/citations/off_topic/action: %+v", events)
	}
	if len(grades) != 2 {
		t.Fatalf("expected 2 grade events, got %d", len(grades))
	}
	g1, g2 := grades[0], grades[1]
	if g1.Answer != "达特茅斯学院" || g1.IsRetry || !g1.CanRetry || len(g1.PassedSeqs) != 1 || g1.PassedSeqs[0] != 1 || len(g1.MissedSeqs) != 1 || g1.MissedSeqs[0] != 2 {
		t.Fatalf("unexpected first grade payload: %+v", g1)
	}
	if g2.Answer != "1956年" || !g2.IsRetry || g2.CanRetry || len(g2.PassedSeqs) != 2 || len(g2.MissedSeqs) != 0 {
		t.Fatalf("unexpected second grade payload: %+v", g2)
	}
}

func TestManualSetStatus(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	w, err := f.store.RecordWeakness(memory.Weakness{
		KPID: f.kpID, SessionID: f.sessionID, SourceID: f.sourceID, Subject: "物理",
		Title: "气压与沸点", Reason: "used_hint_L1", HintLevelUsed: 1, RetestBindingToken: "keep-token",
	})
	if err != nil {
		t.Fatalf("record weakness: %v", err)
	}
	target, err := f.store.SaveLearningTarget(memory.LearningTarget{
		KPID: f.kpID, SourceID: f.sourceID, Subject: "物理",
		Title: "气压与沸点", ActionGoal: "说明气压与沸点的关系",
	})
	if err != nil {
		t.Fatalf("save target: %v", err)
	}
	if _, err := f.store.SyncSessionWeaknessDoc(f.notes, f.sessionID); err != nil {
		t.Fatalf("sync doc: %v", err)
	}
	docPath := f.docPath(f.sessionID)
	if _, err := os.Stat(docPath); err != nil {
		t.Fatalf("expected doc before manual status: %v", err)
	}

	if err := f.tutor.ManualSetStatus(ctx, f.kpID, memory.StatusMastered, "x"); err == nil {
		t.Fatal("expected reject for non-manual status")
	}
	if err := f.tutor.ManualSetStatus(ctx, f.kpID, memory.StatusWeakness, "x"); err == nil {
		t.Fatal("expected reject for weakness status")
	}

	if err := f.tutor.ManualSetStatus(ctx, f.kpID, memory.StatusManualMastered, "老师复核"); err != nil {
		t.Fatalf("ManualSetStatus manual_mastered: %v", err)
	}
	kp, _ := f.store.GetKnowledgePoint(f.kpID)
	if kp.Status != memory.StatusManualMastered || !kp.ManualOverride || kp.ManualReason != "老师复核" {
		t.Fatalf("unexpected kp after manual mastered: %+v", kp)
	}
	gotW, err := f.store.GetWeakness(w.ID)
	if err != nil {
		t.Fatalf("get weakness: %v", err)
	}
	if gotW.Status != memory.WeaknessActive {
		t.Fatalf("manual_mastered must not resolve objective weakness, got %s", gotW.Status)
	}
	if !gotW.PersonalArchived {
		t.Fatal("manual_mastered should personally archive the active weakness")
	}
	if gotW.ResolvedAt != nil {
		t.Fatalf("manual_mastered must not set resolved_at: %v", gotW.ResolvedAt)
	}
	if gotW.RetestBindingToken != "keep-token" {
		t.Fatalf("manual_mastered changed retest binding token: %q", gotW.RetestBindingToken)
	}
	gotTarget, err := f.store.GetLearningTarget(target.ID)
	if err != nil {
		t.Fatalf("get target: %v", err)
	}
	if gotTarget.PersonalTag != memory.PersonalTagManualKnown {
		t.Fatalf("manual_mastered should mark target manual_known, got %q", gotTarget.PersonalTag)
	}
	if _, err := os.Stat(docPath); err != nil {
		t.Fatalf("manual_mastered must keep weakness doc, err=%v", err)
	}

	if err := f.tutor.ManualSetStatus(ctx, f.kpID, memory.StatusManualWeakness, "仍需加强"); err != nil {
		t.Fatalf("ManualSetStatus manual_weakness: %v", err)
	}
	kp, _ = f.store.GetKnowledgePoint(f.kpID)
	if kp.Status != memory.StatusManualWeakness || !kp.ManualOverride || kp.ManualReason != "仍需加强" {
		t.Fatalf("unexpected kp after manual weakness: %+v", kp)
	}
	if eventTypes(t, f.store, "")["manual_status"] != 2 {
		t.Fatal("expected manual_status events")
	}
}

func TestAskQuestionInjectsRubricCoverage(t *testing.T) {
	f := setup(t, llm.MockReply{Content: "请说明气压与沸点的关系。"})
	if _, err := f.tutor.AskQuestion(context.Background(), AskQuestionRequest{SessionID: f.sessionID, KPID: f.kpID}); err != nil {
		t.Fatalf("AskQuestion: %v", err)
	}
	calls := f.mock.Calls()
	if len(calls) != 1 {
		t.Fatalf("expected 1 model call, got %d", len(calls))
	}
	var userText strings.Builder
	for _, m := range calls[0].Messages {
		if m.Role != llm.RoleSystem {
			userText.WriteString(m.TextContent())
		}
	}
	prompt := userText.String()
	for _, want := range []string{"指出气压随海拔升高而降低", "说明沸点随之降低", "[必答]", "内部考察覆盖清单", "严禁使用 ASCII 下划线", "禁止要求学习者标注原文页码/段落出处", "待核实", "僵硬公文模板", "严禁在问题里直接叫学生翻第几页"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("AskQuestion prompt missing %q: %s", want, prompt)
		}
	}
}

func TestSanitizeMarkdownBlanks(t *testing.T) {
	in := "① 1950 年，____（人物）提出了著名的____，该测试的目的是______。\n" +
		"普通标识符 snake_case 与 my_var_name 保持不变。\n" +
		"行内代码 `____` 与 `snake_case` 保持不变。\n" +
		"```go\n" +
		"func __init__() { x := ____ }\n" +
		"```\n" +
		"~~~\n" +
		"____\n" +
		"~~~\n"
	got := sanitizeMarkdownBlanks(in)
	want := "① 1950 年，＿＿＿＿（人物）提出了著名的＿＿＿＿，该测试的目的是＿＿＿＿＿＿。\n" +
		"普通标识符 snake_case 与 my_var_name 保持不变。\n" +
		"行内代码 `____` 与 `snake_case` 保持不变。\n" +
		"```go\n" +
		"func __init__() { x := ____ }\n" +
		"```\n" +
		"~~~\n" +
		"____\n" +
		"~~~\n"
	if got != want {
		t.Fatalf("sanitizeMarkdownBlanks mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestAskQuestionSanitizesBlankUnderscores(t *testing.T) {
	f := setup(t, llm.MockReply{Content: "① 1950 年，____（人物）提出了著名的____，该测试的目的是______。"})
	res, err := f.tutor.AskQuestion(context.Background(), AskQuestionRequest{SessionID: f.sessionID, KPID: f.kpID})
	if err != nil {
		t.Fatalf("AskQuestion: %v", err)
	}
	if strings.Contains(res.Question, "____") {
		t.Fatalf("question still contains ASCII blanks: %q", res.Question)
	}
	if !strings.Contains(res.Question, "＿＿＿＿（人物）") || !strings.Contains(res.Question, "目的是＿＿＿＿＿＿") {
		t.Fatalf("question blanks not converted to full-width: %q", res.Question)
	}
}

func TestSubmitAnswerPassesHistoryToProvider(t *testing.T) {
	f := setup(t, llm.MockReply{Content: allHitJSON})
	_, err := f.tutor.SubmitAnswer(context.Background(), SubmitAnswerRequest{
		SessionID: f.sessionID, KPID: f.kpID, Answer: "海拔升高气压降低，沸点降低",
		History: []hctx.Turn{
			{Role: llm.RoleUser, Content: "历史提问标记：请出题"},
			{Role: llm.RoleAssistant, Content: "历史题目标记：为什么高原上水烧不开？"},
		},
	})
	if err != nil {
		t.Fatalf("SubmitAnswer: %v", err)
	}
	calls := f.mock.Calls()
	if len(calls) != 1 {
		t.Fatalf("expected 1 model call, got %d", len(calls))
	}
	var all strings.Builder
	for _, m := range calls[0].Messages {
		all.WriteString(m.TextContent())
		all.WriteString("\n")
	}
	text := all.String()
	for _, want := range []string{"历史提问标记：请出题", "历史题目标记：为什么高原上水烧不开？", "结合对话历史中实际给出的考察题", "防泄题铁律", "not_asked", "语义等价优先", "partial", "LearnLM 温暖人话反馈"} {
		if !strings.Contains(text, want) {
			t.Fatalf("SubmitAnswer provider prompt missing %q: %s", want, text)
		}
	}
}

func TestSubmitAnswerNotAskedEnablesMastery(t *testing.T) {
	// 原题未问及第二条必答要点，模型标 not_asked；有效条目全部命中应判通过并独立掌握。
	notAskedJSON := `{"items":[{"seq":1,"criterion":"指出气压随海拔升高而降低","status":"hit","hit":true,"credit":1.0,"evidence":"e1"},{"seq":2,"criterion":"说明沸点随之降低","status":"not_asked","hit":false,"credit":0,"not_asked":true,"evidence":"原题只问了气压变化"}],"feedback":"你准确抓住了气压随海拔升高的变化，很好。"}`
	f := setup(t, llm.MockReply{Content: notAskedJSON})
	res, err := f.tutor.SubmitAnswer(context.Background(), SubmitAnswerRequest{
		SessionID: f.sessionID, KPID: f.kpID, Answer: "海拔越高大气压越低",
	})
	if err != nil {
		t.Fatalf("SubmitAnswer: %v", err)
	}
	if !res.Verdict.Passed || res.Verdict.Score != 1 || res.Verdict.TotalCount != 1 {
		t.Fatalf("expected passed with not_asked excluded: %+v", res.Verdict)
	}
	if !res.Verdict.ItemResults[1].NotAsked {
		t.Fatalf("expected second item marked NotAsked: %+v", res.Verdict.ItemResults)
	}
	if res.Outcome.NewStatus != memory.StatusMastered || !res.Outcome.ResolveWeakness {
		t.Fatalf("expected independent mastery outcome: %+v", res.Outcome)
	}
}

func TestSubmitAnswerWithoutRubricFails(t *testing.T) {
	f := setup(t)
	kp, err := f.store.SaveKnowledgePoint(memory.KnowledgePoint{
		SourceID: f.sourceID, Subject: "物理", Title: "无细则知识点", Status: memory.StatusUntested, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.tutor.SubmitAnswer(context.Background(), SubmitAnswerRequest{
		SessionID: f.sessionID, KPID: kp.ID, Answer: "随便答",
	})
	if err == nil || !strings.Contains(err.Error(), "评分细则") {
		t.Fatalf("expected missing rubric error, got %v", err)
	}
}

func TestDecideMasteryWithRetryMatrix(t *testing.T) {
	cases := []struct {
		name    string
		verdict guardrail.GradeVerdict
		hint    int
		gaveUp  bool
		isRetry bool
		status  memory.MasteryStatus
		record  bool
		resolve bool
		reason  string
	}{
		{"independent pass", guardrail.GradeVerdict{Passed: true}, 0, false, false, memory.StatusMastered, false, true, "independent_mastery"},
		{"pass with hint", guardrail.GradeVerdict{Passed: true}, 2, false, false, memory.StatusWeakness, true, false, "used_hint_L2"},
		{"fail", guardrail.GradeVerdict{Passed: false}, 0, false, false, memory.StatusWeakness, true, false, "rubric_miss"},
		{"retry pass", guardrail.GradeVerdict{Passed: true}, 0, false, true, memory.StatusWeakness, true, false, "passed_on_retry"},
		{"retry fail", guardrail.GradeVerdict{Passed: false}, 0, false, true, memory.StatusWeakness, true, false, "rubric_miss"},
		{"give up", guardrail.GradeVerdict{Passed: true}, 0, true, true, memory.StatusWeakness, true, false, "gave_up"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DecideMasteryWithRetry(tc.verdict, tc.hint, tc.gaveUp, tc.isRetry)
			if got.NewStatus != tc.status || got.RecordWeakness != tc.record || got.ResolveWeakness != tc.resolve || got.Reason != tc.reason {
				t.Fatalf("unexpected outcome: %+v", got)
			}
		})
	}
}

const checkQuestionJSON = `{"question_type":"recall","question":"1. 研讨会举办地是（ ？ ）。\n2. 首次举办年份是（ ？ ）。","check_items":[{"seq":1,"ask":"研讨会举办地","expected":"达特茅斯学院","must_hit":true},{"seq":2,"ask":"首次举办年份","expected":"1956年","must_hit":true}]}`

func TestQuestionStreamFilterExtractsJSONQuestion(t *testing.T) {
	raw := `{"question_type":"recall","question":"1. 会议\n2. \"引号\" 😀","check_items":[{"seq":1,"ask":"公开维度","expected":"SECRET_ANSWER","must_hit":true}]}`
	var out strings.Builder
	f := newQuestionStreamFilter(func(c llm.StreamChunk) error {
		out.WriteString(c.Delta)
		return nil
	})
	for i := 0; i < len(raw); i++ {
		if err := f.onChunk(llm.StreamChunk{Delta: raw[i : i+1]}); err != nil {
			t.Fatalf("onChunk: %v", err)
		}
	}
	want := "1. 会议\n2. \"引号\" 😀"
	if out.String() != want {
		t.Fatalf("streamed = %q, want %q", out.String(), want)
	}
	if strings.Contains(out.String(), "{") || strings.Contains(out.String(), "SECRET_ANSWER") || strings.Contains(out.String(), "check_items") {
		t.Fatalf("stream leaked raw JSON or answer: %q", out.String())
	}

	rawUnicode := "{\"question\":\"A " + "\\u4f1a\\u8bae" + " " + "\\ud83d\\ude00" + "\",\"check_items\":[{\"expected\":\"SECRET\"}]}"
	var out2 strings.Builder
	f2 := newQuestionStreamFilter(func(c llm.StreamChunk) error {
		out2.WriteString(c.Delta)
		return nil
	})
	for i := 0; i < len(rawUnicode); i++ {
		if err := f2.onChunk(llm.StreamChunk{Delta: rawUnicode[i : i+1]}); err != nil {
			t.Fatalf("onChunk unicode: %v", err)
		}
	}
	if got, want := out2.String(), "A 会议 😀"; got != want {
		t.Fatalf("unicode escape streamed = %q, want %q", got, want)
	}
}

func TestQuestionStreamFilterPassesThroughPlainText(t *testing.T) {
	var out strings.Builder
	f := newQuestionStreamFilter(func(c llm.StreamChunk) error {
		out.WriteString(c.Delta)
		return nil
	})
	for _, part := range []string{"  问题：", "为什么高原上", "水烧不开？"} {
		if err := f.onChunk(llm.StreamChunk{Delta: part}); err != nil {
			t.Fatalf("onChunk: %v", err)
		}
	}
	if got, want := out.String(), "  问题：为什么高原上水烧不开？"; got != want {
		t.Fatalf("plain passthrough = %q, want %q", got, want)
	}
}

func TestAskQuestionParsesJSONCheckItemsAndPersists(t *testing.T) {
	f := setup(t, llm.MockReply{Content: checkQuestionJSON})
	var streamed strings.Builder
	res, err := f.tutor.AskQuestion(context.Background(), AskQuestionRequest{
		SessionID: f.sessionID, KPID: f.kpID,
		OnChunk: func(c llm.StreamChunk) error {
			streamed.WriteString(c.Delta)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("AskQuestion: %v", err)
	}
	if res.QuestionType != "recall" || len(res.CheckItems) != 2 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.CheckItems[0].Ask != "研讨会举办地" || res.CheckItems[0].Expected != "达特茅斯学院" || !res.CheckItems[0].MustHit {
		t.Fatalf("unexpected first check item: %+v", res.CheckItems[0])
	}
	if res.CheckItems[1].Seq != 2 || res.CheckItems[1].Ask != "首次举办年份" || res.CheckItems[1].Expected != "1956年" {
		t.Fatalf("unexpected second check item: %+v", res.CheckItems[1])
	}
	if streamed.String() != res.Question {
		t.Fatalf("stream mismatch: %q vs %q", streamed.String(), res.Question)
	}
	if strings.Contains(streamed.String(), "{") || strings.Contains(streamed.String(), "check_items") || strings.Contains(streamed.String(), "达特茅斯学院") {
		t.Fatalf("stream leaked raw JSON or answer: %q", streamed.String())
	}
	if !strings.Contains(res.Question, "（ ？ ）") || strings.Contains(res.Question, "\\n") {
		t.Fatalf("question not cleanly decoded: %q", res.Question)
	}
	calls := f.mock.Calls()
	if len(calls) != 1 || calls[0].ResponseFormat == nil || calls[0].ResponseFormat.Type != "json_object" {
		t.Fatalf("expected json_object response format, got %+v", calls)
	}
	events, err := f.store.ListEvents(f.sessionID, 0)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	found := false
	for _, ev := range events {
		if ev.EventType != "ask_question" {
			continue
		}
		var payload struct {
			QuestionType string              `json:"question_type"`
			CheckItems   []QuestionCheckItem `json:"check_items"`
		}
		if err := json.Unmarshal([]byte(ev.PayloadJSON), &payload); err != nil {
			t.Fatalf("unmarshal event payload: %v", err)
		}
		if payload.QuestionType == "recall" && len(payload.CheckItems) == 2 && payload.CheckItems[0].Expected == "达特茅斯学院" {
			found = true
		}
	}
	if !found {
		t.Fatalf("ask_question event missing check_items: %+v", events)
	}
}

func TestAskQuestionRewritesRejectedClozeOnce(t *testing.T) {
	badJSON := `{"question_type":"recall","question":"1956 年，（ ？ ）。","check_items":[{"seq":1,"ask":"会议名称","expected":"达特茅斯会议","must_hit":true}]}`
	goodJSON := `{"question_type":"recall","question":"1. 1956 年，人工智能诞生标志性的研讨会举办于（ ？ ，学院名称）。","check_items":[{"seq":1,"ask":"研讨会举办地","expected":"达特茅斯学院","must_hit":true}]}`
	f := setup(t, llm.MockReply{Content: badJSON}, llm.MockReply{Content: goodJSON})
	res, err := f.tutor.AskQuestion(context.Background(), AskQuestionRequest{SessionID: f.sessionID, KPID: f.kpID})
	if err != nil {
		t.Fatalf("AskQuestion: %v", err)
	}
	wantQuestion := "1. 1956 年，人工智能诞生标志性的研讨会举办于（ ？ ，学院名称）。"
	if res.Question != wantQuestion {
		t.Fatalf("expected rewritten question %q, got %q", wantQuestion, res.Question)
	}
	if len(res.CheckItems) != 1 || res.CheckItems[0].Expected != "达特茅斯学院" {
		t.Fatalf("expected rewritten check items, got %+v", res.CheckItems)
	}
	plugins := strings.Join(res.Trace.Plugins, ",")
	if !strings.Contains(plugins, "question_guard") || !strings.Contains(plugins, "question_rewrite") {
		t.Fatalf("expected question_guard and question_rewrite plugins, got %v", res.Trace.Plugins)
	}
	calls := f.mock.Calls()
	if len(calls) != 2 {
		t.Fatalf("expected 2 model calls (generate + rewrite), got %d", len(calls))
	}
	if calls[1].ResponseFormat == nil || calls[1].ResponseFormat.Type != "json_object" {
		t.Fatalf("expected rewrite in json_object mode, got %+v", calls[1].ResponseFormat)
	}
	var rewriteUser string
	for i := len(calls[1].Messages) - 1; i >= 0; i-- {
		if calls[1].Messages[i].Role == llm.RoleUser {
			rewriteUser = calls[1].Messages[i].TextContent()
			break
		}
	}
	for _, want := range []string{"ambiguous_cloze", "重写硬规则", "question_type"} {
		if !strings.Contains(rewriteUser, want) {
			t.Fatalf("rewrite prompt missing %q: %s", want, rewriteUser)
		}
	}
	events := eventTypes(t, f.store, f.sessionID)
	if events["question_rewrite"] != 1 || events["ask_question"] != 1 {
		t.Fatalf("unexpected events: %v", events)
	}
}

func TestSubmitAnswerUsesCheckItemsAndRetryKeepsPassedSeqs(t *testing.T) {
	firstGrade := `{"items":[{"seq":1,"criterion":"达特茅斯学院","status":"hit","hit":true,"credit":1.0,"evidence":"答对举办地"},{"seq":2,"criterion":"1956年","status":"miss","hit":false,"credit":0.0,"evidence":"未答年份"}],"feedback":"你答对了举办地，再想想首次举办年份。"}`
	secondGrade := `{"items":[{"seq":2,"criterion":"1956年","status":"hit","hit":true,"credit":1.0,"evidence":"答对年份"}],"feedback":"补答正确。"}`
	f := setup(t,
		llm.MockReply{Content: checkQuestionJSON},
		llm.MockReply{Content: firstGrade},
		llm.MockReply{Content: secondGrade},
	)
	ctx := context.Background()
	if _, err := f.tutor.AskQuestion(ctx, AskQuestionRequest{SessionID: f.sessionID, KPID: f.kpID}); err != nil {
		t.Fatalf("AskQuestion: %v", err)
	}

	first, err := f.tutor.SubmitAnswer(ctx, SubmitAnswerRequest{
		SessionID: f.sessionID, KPID: f.kpID, Answer: "达特茅斯学院",
	})
	if err != nil {
		t.Fatalf("SubmitAnswer first: %v", err)
	}
	if first.Verdict.Passed || len(first.Verdict.ItemResults) != 2 {
		t.Fatalf("unexpected first verdict: %+v", first.Verdict)
	}
	if first.Verdict.ItemResults[0].Ask != "研讨会举办地" || first.Verdict.ItemResults[1].Ask != "首次举办年份" {
		t.Fatalf("Ask not filled from check items: %+v", first.Verdict.ItemResults)
	}
	if !first.CanRetry || first.IsRetry || len(first.PassedSeqs) != 1 || first.PassedSeqs[0] != 1 || len(first.MissedSeqs) != 1 || first.MissedSeqs[0] != 2 {
		t.Fatalf("unexpected retry metadata: %+v", first)
	}
	if first.Outcome.Reason != "rubric_miss" || first.WeaknessID == "" {
		t.Fatalf("unexpected first outcome: %+v", first.Outcome)
	}
	var firstGradeUser string
	for i := len(f.mock.Calls()[1].Messages) - 1; i >= 0; i-- {
		if f.mock.Calls()[1].Messages[i].Role != llm.RoleSystem {
			firstGradeUser = f.mock.Calls()[1].Messages[i].TextContent()
			break
		}
	}
	for _, want := range []string{
		"- seq=1 [必答]: 研讨会举办地｜参考答案：达特茅斯学院",
		"- seq=2 [必答]: 首次举办年份｜参考答案：1956年",
	} {
		if !strings.Contains(firstGradeUser, want) {
			t.Fatalf("首轮评分细则缺少维度与参考答案 %q: %s", want, firstGradeUser)
		}
	}

	second, err := f.tutor.SubmitAnswer(ctx, SubmitAnswerRequest{
		SessionID: f.sessionID, KPID: f.kpID, Answer: "1956年",
		IsRetry: true, PassedSeqs: first.PassedSeqs,
	})
	if err != nil {
		t.Fatalf("SubmitAnswer retry: %v", err)
	}
	calls := f.mock.Calls()
	if len(calls) != 3 {
		t.Fatalf("expected 3 model calls, got %d", len(calls))
	}
	var retryUser string
	for i := len(calls[2].Messages) - 1; i >= 0; i-- {
		if calls[2].Messages[i].Role != llm.RoleSystem {
			retryUser = calls[2].Messages[i].TextContent()
			break
		}
	}
	if !strings.Contains(retryUser, "- seq=2 [必答]: 首次举办年份｜参考答案：1956年") || strings.Contains(retryUser, "- seq=1") {
		t.Fatalf("retry should only grade pending seq=2: %s", retryUser)
	}
	if !strings.Contains(retryUser, "首轮已命中部分维度并由系统自动保留") || !strings.Contains(retryUser, "请在 feedback 中热情肯定其已补齐缺口") {
		t.Fatalf("retry prompt missing preserved-dimension note: %s", retryUser)
	}
	if !second.Verdict.Passed || second.Outcome.NewStatus != memory.StatusWeakness || second.Outcome.Reason != "passed_on_retry" || !second.Outcome.RecordWeakness {
		t.Fatalf("unexpected retry outcome: %+v verdict=%+v", second.Outcome, second.Verdict)
	}
	if len(second.Verdict.ItemResults) != 2 {
		t.Fatalf("expected merged item results: %+v", second.Verdict.ItemResults)
	}
	kept := second.Verdict.ItemResults[0]
	if !kept.Hit || kept.Credit != 1.0 || !strings.Contains(kept.Evidence, "首轮已命中") {
		t.Fatalf("passed seq not deterministically kept: %+v", kept)
	}
	if second.CanRetry || !second.IsRetry || len(second.MissedSeqs) != 0 || len(second.PassedSeqs) != 2 {
		t.Fatalf("unexpected retry metadata: %+v", second)
	}
	if second.WeaknessID != first.WeaknessID {
		t.Fatalf("retry should reuse active weakness: first=%q second=%q", first.WeaknessID, second.WeaknessID)
	}
	active, err := f.store.ListWeaknesses(memory.WeaknessFilter{SessionID: f.sessionID, KPID: f.kpID, Status: memory.WeaknessActive})
	if err != nil {
		t.Fatalf("list weaknesses: %v", err)
	}
	if len(active) != 1 {
		t.Fatalf("expected exactly 1 active weakness (no duplicate), got %d: %+v", len(active), active)
	}
	events := eventTypes(t, f.store, f.sessionID)
	if events["ask_question"] != 1 || events["grade"] != 2 {
		t.Fatalf("unexpected events: %v", events)
	}
}

func TestSubmitAnswerExplicitCheckItemsOverrideRubrics(t *testing.T) {
	f := setup(t, llm.MockReply{Content: `{"items":[{"seq":1,"criterion":"x","status":"hit","hit":true,"credit":1.0,"evidence":"e1"},{"seq":2,"criterion":"y","status":"hit","hit":true,"credit":1.0,"evidence":"e2"}],"feedback":"ok"}`})
	res, err := f.tutor.SubmitAnswer(context.Background(), SubmitAnswerRequest{
		SessionID: f.sessionID, KPID: f.kpID, Answer: "达特茅斯学院 1956 年",
		CheckItems: []QuestionCheckItem{
			{Seq: 1, Ask: "研讨会举办地", Expected: "达特茅斯学院", MustHit: true},
			{Seq: 2, Ask: "首次举办年份", Expected: "1956年", MustHit: true},
		},
	})
	if err != nil {
		t.Fatalf("SubmitAnswer: %v", err)
	}
	if !res.Verdict.Passed || res.Verdict.HitCount != 2 || res.Verdict.TotalCount != 2 {
		t.Fatalf("unexpected verdict: %+v", res.Verdict)
	}
	if res.Verdict.ItemResults[0].Ask != "研讨会举办地" || res.Verdict.ItemResults[1].Ask != "首次举办年份" {
		t.Fatalf("explicit check items Ask not applied: %+v", res.Verdict.ItemResults)
	}
	if res.Outcome.NewStatus != memory.StatusMastered || res.Outcome.Reason != "independent_mastery" {
		t.Fatalf("unexpected outcome: %+v", res.Outcome)
	}
}
