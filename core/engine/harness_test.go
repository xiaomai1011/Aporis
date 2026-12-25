package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/guardrail"
	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/knowledge"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
)

const harnessTestMarkdown = `# 计算机网络基础

## TCP 三次握手
TCP 建立连接需要三次握手：客户端发送 SYN 报文，服务端回复 SYN+ACK 报文，客户端再发送 ACK 报文。三次握手确保双方收发能力正常并同步初始序列号。

## HTTP 与 HTTPS
HTTP 以明文传输数据；HTTPS 在 HTTP 与 TCP 之间加入 TLS 加密层，通过证书校验身份并保护传输内容，默认使用 443 端口。
`

const harnessExtractionJSON = `{"subject":"计算机网络","knowledge_points":[{"title":"TCP 三次握手","summary":"TCP 建立连接前需完成三次握手，以确认双方收发能力并同步初始序列号。","chunk_seq":1,"source_locator":"L3-L4","rubric":[{"criterion":"客户端先发送 SYN 报文请求建立连接","weight":1.0,"must_hit":true},{"criterion":"服务端回复 SYN+ACK 报文表示同意并确认","weight":1.0,"must_hit":true},{"criterion":"客户端再发送 ACK 报文完成第三次确认","weight":1.0,"must_hit":false}]},{"title":"HTTP 与 HTTPS 的区别","summary":"HTTPS 在 HTTP 与 TCP 之间加入 TLS 加密层，通过证书校验身份并保护传输数据。","chunk_seq":2,"source_locator":"L6-L7","rubric":[{"criterion":"说明 HTTP 以明文传输，HTTPS 通过 TLS 加密","weight":1.0,"must_hit":true},{"criterion":"说明 HTTPS 使用证书校验服务端身份，默认端口 443","weight":1.0,"must_hit":false}]}],"quickref_cards":[{"title":"TCP 三次握手速查","kp_title":"TCP 三次握手","summary":"SYN → SYN+ACK → ACK，同步序列号并确认双方收发能力。","pitfalls":"容易漏掉第三次 ACK。","comparisons":"与四次挥手对比。","locator":"L3-L4"},{"title":"HTTPS 与 HTTP 速查","kp_title":"HTTP 与 HTTPS 的区别","summary":"HTTP 明文，HTTPS 加 TLS 加密与证书校验，默认 443 端口。","pitfalls":"混淆 80 与 443。","comparisons":"HTTP 不加密；HTTPS = HTTP + TLS。","locator":"L6-L7"}]}`

const harnessGradeJSON = `{"items":[{"seq":1,"criterion":"","hit":true,"evidence":"e1"},{"seq":2,"criterion":"","hit":true,"evidence":"e2"},{"seq":3,"criterion":"","hit":true,"evidence":"e3"}],"feedback":"回答完整"}`

const (
	harnessSafeHint = "关键词：握手流程；请先回到原文定位对应段落，梳理双方发送的报文。"
	harnessQuestion = "问题：TCP 建立连接为什么需要三次握手？"
	harnessSpoiler  = "答案是：TCP 必须通过三次握手建立连接并同步序列号。"
	harnessSubtle   = "简单说，双方各确认一次就能确保都能收发数据，并商定起始编号。"
)

func TestHarnessEndToEnd(t *testing.T) {
	notesDir := t.TempDir()
	mock := &llm.MockProvider{Replies: []llm.MockReply{
		{Content: harnessExtractionJSON},
		{Content: harnessQuestion},
		{Content: harnessSpoiler},
		{Content: harnessSafeHint},
		{Content: harnessGradeJSON},
		{Content: harnessGradeJSON},
	}}
	h, err := NewHarness(Config{Provider: mock, NotesDir: notesDir, PassThreshold: 0.80})
	if err != nil {
		t.Fatalf("NewHarness: %v", err)
	}
	defer h.Close()
	ctx := context.Background()

	// 导入 → 抽取 → 速查卡导出。
	outcome, err := h.ImportBytes(ctx, "net.md", []byte(harnessTestMarkdown),
		ingest.Options{}, knowledge.ExtractOptions{MaxPoints: 4, MinRubricPerPoint: 2, MaxRubricPerPoint: 4})
	if err != nil {
		t.Fatalf("ImportBytes: %v", err)
	}
	if outcome.Ingest == nil || outcome.Extraction == nil {
		t.Fatalf("导入结果不完整: %+v", outcome)
	}
	if outcome.Extraction.Subject != "计算机网络" || len(outcome.Extraction.Points) != 2 {
		t.Fatalf("抽取结果不符: subject=%q points=%d", outcome.Extraction.Subject, len(outcome.Extraction.Points))
	}
	if len(outcome.QuickRefDocs) != 2 {
		t.Fatalf("速查卡 Markdown 导出数量 = %d, want 2", len(outcome.QuickRefDocs))
	}
	for _, doc := range outcome.QuickRefDocs {
		if _, err := os.Stat(doc); err != nil {
			t.Fatalf("速查卡 Markdown 未生成 %s: %v", doc, err)
		}
	}

	kp := outcome.Extraction.Points[0].Point
	if len(outcome.Extraction.Points[0].Rubrics) != 3 {
		t.Fatalf("期望 3 条隐藏 Rubric，实际 %d", len(outcome.Extraction.Points[0].Rubrics))
	}

	// 学习会话。
	sess, err := h.StartStudySession(outcome.Extraction.Source.ID, "计网学习")
	if err != nil {
		t.Fatalf("StartStudySession: %v", err)
	}
	if sess.Mode != memory.SessionStudy || sess.Subject != "计算机网络" || sess.SourceID != outcome.Extraction.Source.ID {
		t.Fatalf("会话字段不符: %+v", sess)
	}

	// 出题与护栏重写提示。
	qres, err := h.AskQuestion(ctx, pedagogy.AskQuestionRequest{SessionID: sess.ID, KPID: kp.ID})
	if err != nil || qres.Question == "" {
		t.Fatalf("AskQuestion: %+v err=%v", qres, err)
	}
	hint, err := h.RequestHint(ctx, pedagogy.HintRequest{SessionID: sess.ID, KPID: kp.ID, Level: 1, LearnerAttempt: "不知道"})
	if err != nil {
		t.Fatalf("RequestHint: %v", err)
	}
	if hint.Action != guardrail.ActionRewritten || !strings.Contains(hint.Content, "关键词") {
		t.Fatalf("期望护栏重写通过，实际 action=%s content=%q", hint.Action, hint.Content)
	}
	if hint.Trace.Guard == nil || len(hint.Trace.Guard.InitialViolations) == 0 || len(hint.Trace.Guard.FinalViolations) != 0 {
		t.Fatalf("护栏轨迹不符: %+v", hint.Trace.Guard)
	}

	// 用过提示后答对：强制记盲区并生成 Markdown。
	first, err := h.SubmitAnswer(ctx, pedagogy.SubmitAnswerRequest{
		SessionID: sess.ID, KPID: kp.ID, Answer: "客户端发 SYN，服务端回 SYN+ACK，客户端再发 ACK。", HintLevelUsed: 1,
	})
	if err != nil {
		t.Fatalf("SubmitAnswer(first): %v", err)
	}
	if !first.Verdict.Passed || first.Outcome.NewStatus != memory.StatusWeakness || !first.Outcome.RecordWeakness || first.WeaknessID == "" {
		t.Fatalf("首次裁决不符: %+v", first)
	}
	if len(first.SyncedDocs) != 1 {
		t.Fatalf("期望同步盲区文档，实际 %v", first.SyncedDocs)
	}
	docPath := first.SyncedDocs[0]
	docData, err := os.ReadFile(docPath)
	if err != nil || !strings.Contains(string(docData), "TCP 三次握手") || !strings.Contains(string(docData), "used_hint_L1") {
		t.Fatalf("盲区文档内容不符: err=%v content=%s", err, string(docData))
	}

	// 专项复测：零提示独立答对，掌握升级、活跃清零、归档保留、文档清理。
	retest, err := h.StartWeaknessRetest(ctx, first.WeaknessID)
	if err != nil {
		t.Fatalf("StartWeaknessRetest: %v", err)
	}
	if retest.Mode != memory.SessionWeaknessRetest || retest.TargetKPID != kp.ID || retest.Subject != "计算机网络" {
		t.Fatalf("复测会话不符: %+v", retest)
	}
	second, err := h.SubmitAnswer(ctx, pedagogy.SubmitAnswerRequest{
		SessionID: retest.ID, KPID: kp.ID, Answer: "三次握手同步序列号并确认双方收发能力。", HintLevelUsed: 0,
	})
	if err != nil {
		t.Fatalf("SubmitAnswer(retest): %v", err)
	}
	if second.Outcome.NewStatus != memory.StatusMastered || !second.Outcome.ResolveWeakness || second.ResolvedCount != 1 {
		t.Fatalf("复测裁决不符: %+v", second)
	}
	gotKP, err := h.Store().GetKnowledgePoint(kp.ID)
	if err != nil || gotKP.Status != memory.StatusMastered {
		t.Fatalf("KP 状态未升级: %+v err=%v", gotKP, err)
	}
	active, _ := h.ListWeaknesses(memory.WeaknessFilter{KPID: kp.ID, Status: memory.WeaknessActive})
	if len(active) != 0 {
		t.Fatalf("活跃盲区未清零: %d", len(active))
	}
	resolved, _ := h.ListWeaknesses(memory.WeaknessFilter{KPID: kp.ID, Status: memory.WeaknessResolved})
	if len(resolved) != 1 || resolved[0].ResolvedSessionID != retest.ID || resolved[0].ResolvedAt == nil {
		t.Fatalf("resolved 归档不符: %+v", resolved)
	}
	if _, err := os.Stat(docPath); !os.IsNotExist(err) {
		t.Fatalf("原盲区文档应被清理，err=%v", err)
	}

	// 速查检索与只读查询转发。
	cards, err := h.SearchQuickRef("握手", "", "", 10)
	if err != nil || len(cards) == 0 {
		t.Fatalf("SearchQuickRef: cards=%d err=%v", len(cards), err)
	}
	subjects, err := h.ListWeaknessSubjects()
	if err != nil || len(subjects) != 1 || subjects[0] != "计算机网络" {
		t.Fatalf("ListWeaknessSubjects: %v err=%v", subjects, err)
	}
	kps, err := h.ListKnowledgePoints(memory.KPFilter{SourceID: outcome.Extraction.Source.ID})
	if err != nil || len(kps) != 2 {
		t.Fatalf("ListKnowledgePoints: %d err=%v", len(kps), err)
	}

	// 透视记录与格式化。
	traces := h.RecentTraces(0)
	if len(traces) != 5 {
		t.Fatalf("期望 5 条透视记录，实际 %d", len(traces))
	}
	if recent := h.RecentTraces(2); len(recent) != 2 || recent[1].Step.Action != "grade" {
		t.Fatalf("RecentTraces(2) 不符: %+v", recent)
	}
	var hintTrace, gradeTrace *Trace
	for i := range traces {
		switch traces[i].Step.Action {
		case "hint":
			hintTrace = &traces[i]
		case "grade":
			gradeTrace = &traces[i]
		}
	}
	if hintTrace == nil || gradeTrace == nil {
		t.Fatalf("缺少 hint/grade 透视: %+v", traces)
	}
	text := FormatTrace(*hintTrace)
	for _, want := range []string{"动作：hint", "插件：", "命中切片数：", "分区统计：", "护栏动作：rewritten", "违规数：初始", "Rubric 命中数：", "耗时："} {
		if !strings.Contains(text, want) {
			t.Errorf("FormatTrace(hint) 缺少 %q:\n%s", want, text)
		}
	}
	gradeText := FormatTrace(*gradeTrace)
	if !strings.Contains(gradeText, "Rubric 命中数：3/3") || !strings.Contains(gradeText, "得分：1.00") {
		t.Errorf("FormatTrace(grade) 缺少评分信息:\n%s", gradeText)
	}
}

func TestHarnessLayer2ReusesProvider(t *testing.T) {
	hintCalls := 0
	handler := func(ctx context.Context, req llm.Request) (llm.Response, error) {
		sys, lastUser := "", ""
		for _, m := range req.Messages {
			if m.Role == llm.RoleSystem {
				sys += m.TextContent()
			}
			if m.Role == llm.RoleUser {
				lastUser = m.TextContent()
			}
		}
		switch {
		case strings.Contains(sys, "语义复查器"):
			if strings.Contains(lastUser, "简单说") {
				return llm.Response{Content: `{"leaked":true,"reason":"大白话剧透"}`}, nil
			}
			return llm.Response{Content: `{"leaked":false}`}, nil
		case strings.Contains(lastUser, "上一次输出未通过防泄题护栏"):
			return llm.Response{Content: harnessSafeHint}, nil
		case strings.Contains(sys, "知识抽取助手"):
			return llm.Response{Content: harnessExtractionJSON}, nil
		case strings.Contains(sys, "你是提示导师"):
			hintCalls++
			if hintCalls == 1 {
				return llm.Response{Content: harnessSpoiler}, nil
			}
			return llm.Response{Content: harnessSubtle}, nil
		default:
			return llm.Response{Content: harnessQuestion}, nil
		}
	}
	provider := &llm.MockProvider{Handler: handler}
	guardCfg := guardrail.DefaultConfig()
	guardCfg.EnableSemanticCheck = true
	h, err := NewHarness(Config{Provider: provider, GuardConfig: &guardCfg})
	if err != nil {
		t.Fatalf("NewHarness: %v", err)
	}
	defer h.Close()
	ctx := context.Background()
	outcome, err := h.ImportBytes(ctx, "net.md", []byte(harnessTestMarkdown), ingest.Options{}, knowledge.ExtractOptions{})
	if err != nil {
		t.Fatalf("ImportBytes: %v", err)
	}
	kp := outcome.Extraction.Points[0].Point
	sess, err := h.StartStudySession(outcome.Extraction.Source.ID, "layer2")
	if err != nil {
		t.Fatalf("StartStudySession: %v", err)
	}
	first, err := h.RequestHint(ctx, pedagogy.HintRequest{SessionID: sess.ID, KPID: kp.ID, Level: 1})
	if err != nil || first.Action != guardrail.ActionRewritten {
		t.Fatalf("L1 重写失败: %+v err=%v", first, err)
	}
	second, err := h.RequestHint(ctx, pedagogy.HintRequest{SessionID: sess.ID, KPID: kp.ID, Level: 2})
	if err != nil {
		t.Fatalf("Layer2 RequestHint: %v", err)
	}
	if second.Action != guardrail.ActionRewritten || second.Trace.Guard == nil || !second.Trace.Guard.Layer2Checked {
		t.Fatalf("Layer2 未生效: %+v guard=%+v", second, second.Trace.Guard)
	}
	foundSemantic := false
	for _, v := range second.Trace.Guard.InitialViolations {
		if v.Rule == "semantic_spoiler" {
			foundSemantic = true
		}
	}
	if !foundSemantic {
		t.Fatalf("Layer2 未记录 semantic_spoiler: %+v", second.Trace.Guard.InitialViolations)
	}
}

type engineStubSearcher struct {
	results []grounding.SearchResult
}

func (s engineStubSearcher) Name() string { return "stub" }

func (s engineStubSearcher) Search(ctx context.Context, query string, maxResults int) ([]grounding.SearchResult, error) {
	return s.results, nil
}

func TestHarnessGrounderPassthroughAndTraceFormat(t *testing.T) {
	provider := &llm.MockProvider{Replies: []llm.MockReply{
		{Content: "TCP 三次握手用于同步序列号并确认双方收发能力。"},
		{Content: "ok"},
	}}
	grounder := grounding.NewGrounder(grounding.Config{Enabled: true, Provider: "stub", MaxResults: 3},
		engineStubSearcher{results: []grounding.SearchResult{
			{Title: "TCP 三次握手", URL: "https://example.com/tcp", Snippet: "三次握手同步初始序列号", Source: "stub"},
		}})
	h, err := NewHarness(Config{Provider: provider, Grounder: grounder})
	if err != nil {
		t.Fatalf("NewHarness: %v", err)
	}
	defer h.Close()
	ctx := context.Background()

	res, err := h.FreeAsk(ctx, pedagogy.FreeAskRequest{
		SessionID: "s1", Question: "TCP 为什么需要三次握手？", EnableWebSearch: true, SearchQuery: "TCP 三次握手",
	})
	if err != nil {
		t.Fatalf("FreeAsk: %v", err)
	}
	if res.Reply == "" || len(res.Citations) != 1 || res.Citations[0].URL != "https://example.com/tcp" {
		t.Fatalf("Config.Grounder 未透传到 Tutor: %+v", res)
	}
	if res.Trace.Grounding == nil || res.Trace.Grounding.Provider != "stub" || len(res.Trace.Grounding.Results) != 1 {
		t.Fatalf("unexpected grounding trace: %+v", res.Trace.Grounding)
	}
	traces := h.RecentTraces(0)
	if len(traces) != 1 {
		t.Fatalf("expected 1 trace, got %d", len(traces))
	}
	text := FormatTrace(traces[0])
	for _, want := range []string{"联网查证：stub", "命中 1 条", "耗时"} {
		if !strings.Contains(text, want) {
			t.Fatalf("FormatTrace missing %q:\n%s", want, text)
		}
	}

	warnText := FormatTrace(Trace{Step: pedagogy.StepTrace{
		Action: "free_ask",
		Grounding: &grounding.Outcome{
			Provider: "stub", Warnings: []string{"network down"}, LatencyMs: 12,
		},
	}})
	if !strings.Contains(warnText, "联网查证：stub；命中 0 条；耗时 12 ms") || !strings.Contains(warnText, "警告：network down") {
		t.Fatalf("FormatTrace grounding warnings missing:\n%s", warnText)
	}

	// 未注入 Grounder 时按 Grounding.Enabled 自动装配，不阻断自由追问。
	h2, err := NewHarness(Config{
		Provider:  &llm.MockProvider{Replies: []llm.MockReply{{Content: "ok"}}},
		Grounding: grounding.Config{Enabled: true, Provider: "off"},
	})
	if err != nil {
		t.Fatalf("NewHarness auto grounding: %v", err)
	}
	defer h2.Close()
	res2, err := h2.FreeAsk(ctx, pedagogy.FreeAskRequest{Question: "测试自动装配", EnableWebSearch: true, SearchQuery: "测试自动装配"})
	if err != nil || res2.Reply != "ok" || res2.Trace.Grounding == nil {
		t.Fatalf("auto grounding FreeAsk failed: %+v err=%v", res2, err)
	}
}

func TestHarnessValidationAndStoreOwnership(t *testing.T) {
	if _, err := NewHarness(Config{}); err == nil {
		t.Fatal("缺少 Provider 应返回错误")
	}
	store, err := memory.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	h, err := NewHarness(Config{Store: store, Provider: &llm.MockProvider{}})
	if err != nil {
		t.Fatalf("NewHarness injected store: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := store.SaveSource(memory.Source{Title: "仍可用", SourceType: "text"}); err != nil {
		t.Fatalf("Close 不应关闭外部注入的 Store: %v", err)
	}
	// 缺失的 AgentSpecPath 应报错。
	missing := filepath.Join(t.TempDir(), "missing.md")
	if _, err := NewHarness(Config{Provider: &llm.MockProvider{}, AgentSpecPath: missing}); err == nil {
		t.Fatal("缺失 AgentSpecPath 应返回错误")
	}
}

func TestHarnessStyleDirectivesAndManualKnowledgePoint(t *testing.T) {
	const style = "采用费曼反问风格：要求学习者用大白话讲透概念。"
	var sysPrompts []string
	handler := func(ctx context.Context, req llm.Request) (llm.Response, error) {
		sys := ""
		for _, m := range req.Messages {
			if m.Role == llm.RoleSystem {
				sys += m.TextContent()
			}
		}
		sysPrompts = append(sysPrompts, sys)
		if strings.Contains(sys, "客观评分员") {
			return llm.Response{Content: `{"items":[{"seq":1,"hit":true,"evidence":"e1"},{"seq":2,"hit":true,"evidence":"e2"}],"feedback":"ok"}`}, nil
		}
		return llm.Response{Content: harnessQuestion}, nil
	}
	h, err := NewHarness(Config{
		Provider:        &llm.MockProvider{Handler: handler},
		StyleDirectives: style,
		PassThreshold:   0.80,
	})
	if err != nil {
		t.Fatalf("NewHarness: %v", err)
	}
	defer h.Close()
	ctx := context.Background()

	src, err := h.Store().SaveSource(memory.Source{Title: "手写资料", SourceType: "text", Subject: "操作系统"})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	kp, err := h.AddManualKnowledgePoint(src.ID, "", "进程与线程的区别", "进程是资源分配单位，线程是调度单位。", "L1")
	if err != nil {
		t.Fatalf("AddManualKnowledgePoint: %v", err)
	}
	if kp.Subject != "操作系统" || !kp.Enabled || kp.Status != memory.StatusUntested {
		t.Fatalf("手动考点字段不符: %+v", kp)
	}
	rubrics, err := h.Store().ListRubricItems(kp.ID)
	if err != nil || len(rubrics) != 2 || !rubrics[0].MustHit {
		t.Fatalf("默认 Rubric 不符: %+v err=%v", rubrics, err)
	}

	sess, err := h.StartStudySession(src.ID, "手写学习")
	if err != nil {
		t.Fatalf("StartStudySession: %v", err)
	}
	if _, err := h.AskQuestion(ctx, pedagogy.AskQuestionRequest{SessionID: sess.ID, KPID: kp.ID}); err != nil {
		t.Fatalf("AskQuestion: %v", err)
	}
	if len(sysPrompts) == 0 || !strings.Contains(sysPrompts[0], style) || !strings.Contains(sysPrompts[0], "单步聚焦追问纪律") {
		t.Fatalf("StyleDirectives 未注入系统指令: %v", sysPrompts)
	}

	res, err := h.SubmitAnswer(ctx, pedagogy.SubmitAnswerRequest{
		SessionID: sess.ID, KPID: kp.ID, Answer: "进程负责分配资源，线程负责调度执行。", HintLevelUsed: 0,
	})
	if err != nil {
		t.Fatalf("SubmitAnswer: %v", err)
	}
	if !res.Verdict.Passed || res.Outcome.NewStatus != memory.StatusMastered {
		t.Fatalf("手动考点无法直接开测通过: %+v", res)
	}

	if err := h.ToggleKnowledgePointEnabled(kp.ID, false); err != nil {
		t.Fatalf("ToggleKnowledgePointEnabled: %v", err)
	}
	got, err := h.Store().GetKnowledgePoint(kp.ID)
	if err != nil || got.Enabled {
		t.Fatalf("停用未生效: %+v err=%v", got, err)
	}
	enabled, err := h.ListKnowledgePoints(memory.KPFilter{SourceID: src.ID, OnlyEnabled: true})
	if err != nil || len(enabled) != 0 {
		t.Fatalf("停用后仍出现在启用列表: %d err=%v", len(enabled), err)
	}
	if err := h.ToggleKnowledgePointEnabled("missing-kp", true); err == nil {
		t.Fatal("不存在的知识点应报错")
	}
	sources, err := h.ListSources("操作系统")
	if err != nil || len(sources) != 1 {
		t.Fatalf("ListSources: %d err=%v", len(sources), err)
	}
	chunks, err := h.ListChunks(src.ID)
	if err != nil || len(chunks) != 0 {
		t.Fatalf("ListChunks: %d err=%v", len(chunks), err)
	}
	sessions, err := h.ListSessions("操作系统")
	if err != nil || len(sessions) != 1 {
		t.Fatalf("ListSessions: %d err=%v", len(sessions), err)
	}
}

func TestHarnessWeaknessTemplateAndQuickRefGrounding(t *testing.T) {
	notesDir := t.TempDir()
	searcher := &engineStubSearcher{results: []grounding.SearchResult{
		{Title: "TCP 握手参考", URL: "https://example.com/tcp", Snippet: "三次握手同步序列号", Source: "stub"},
	}}
	grounder := grounding.NewGrounder(grounding.Config{Enabled: true, Provider: "stub", MaxResults: 3}, searcher)
	tmpl := "# 自定义盲区 {{.Title}}\n{{range .Items}}- {{.Title}}｜{{.Reason}}\n{{end}}"
	mock := &llm.MockProvider{Replies: []llm.MockReply{
		{Content: harnessExtractionJSON},
		{Content: harnessGradeJSON},
	}}
	h, err := NewHarness(Config{
		Provider:             mock,
		NotesDir:             notesDir,
		WeaknessNoteTemplate: tmpl,
		Grounder:             grounder,
		PassThreshold:        0.80,
	})
	if err != nil {
		t.Fatalf("NewHarness: %v", err)
	}
	defer h.Close()
	ctx := context.Background()

	// 短资料显式 always 查证：Config.Grounder 自动注入，速查卡追加网页引用且保留 URL。
	outcome, err := h.ImportBytes(ctx, "net.md", []byte(harnessTestMarkdown),
		ingest.Options{}, knowledge.ExtractOptions{MaxPoints: 4, MinRubricPerPoint: 2, MaxRubricPerPoint: 4, WebGroundingMode: "always"})
	if err != nil {
		t.Fatalf("ImportBytes: %v", err)
	}
	if len(outcome.Extraction.QuickRefCards) == 0 {
		t.Fatal("缺少速查卡")
	}
	foundWeb := false
	for _, card := range outcome.Extraction.QuickRefCards {
		for _, c := range card.Citations {
			if c.URL == "https://example.com/tcp" && c.SourceID == "" && c.Locator == "联网参考" {
				foundWeb = true
			}
		}
		stored, err := h.Store().GetQuickRefCard(card.ID)
		if err != nil {
			t.Fatalf("GetQuickRefCard: %v", err)
		}
		hasURL := false
		for _, c := range stored.Citations {
			if c.URL == "https://example.com/tcp" {
				hasURL = true
			}
		}
		if !hasURL {
			t.Fatalf("落库速查卡丢失网页引用 URL: %+v", stored.Citations)
		}
	}
	if !foundWeb {
		t.Fatalf("速查卡未追加网页引用: %+v", outcome.Extraction.QuickRefCards)
	}

	// 触发盲区文档生成：自定义模板生效。
	kp := outcome.Extraction.Points[0].Point
	sess, err := h.StartStudySession(outcome.Extraction.Source.ID, "计网学习")
	if err != nil {
		t.Fatalf("StartStudySession: %v", err)
	}
	res, err := h.SubmitAnswer(ctx, pedagogy.SubmitAnswerRequest{
		SessionID: sess.ID, KPID: kp.ID, Answer: "客户端发 SYN，服务端回 SYN+ACK，客户端再发 ACK。", HintLevelUsed: 1,
	})
	if err != nil {
		t.Fatalf("SubmitAnswer: %v", err)
	}
	if len(res.SyncedDocs) != 1 {
		t.Fatalf("期望同步盲区文档，实际 %v", res.SyncedDocs)
	}
	data, err := os.ReadFile(res.SyncedDocs[0])
	if err != nil {
		t.Fatalf("读取盲区文档失败: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "# 自定义盲区 计网学习") || !strings.Contains(text, "- TCP 三次握手｜") {
		t.Fatalf("自定义盲区模板未生效:\n%s", text)
	}
	if strings.Contains(text, "# 盲区清单：") {
		t.Fatalf("不应输出默认模板:\n%s", text)
	}
}
