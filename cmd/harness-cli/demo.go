package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/xiaomai1011/pedagogy-harness/core/engine"
	"github.com/xiaomai1011/pedagogy-harness/core/guardrail"
	"github.com/xiaomai1011/pedagogy-harness/core/ingest"
	"github.com/xiaomai1011/pedagogy-harness/core/knowledge"
	"github.com/xiaomai1011/pedagogy-harness/core/llm"
	"github.com/xiaomai1011/pedagogy-harness/core/memory"
	"github.com/xiaomai1011/pedagogy-harness/core/pedagogy"
)

const demoMarkdown = `# 计算机网络基础

## TCP 三次握手
TCP 建立连接需要三次握手：客户端发送 SYN 报文，服务端回复 SYN+ACK 报文，客户端再发送 ACK 报文。三次握手确保双方收发能力正常并同步初始序列号。

## HTTP 与 HTTPS
HTTP 以明文传输数据；HTTPS 在 HTTP 与 TCP 之间加入 TLS 加密层，通过证书校验身份并保护传输内容，默认使用 443 端口。
`

const (
	demoQuestion       = "问题：TCP 建立连接为什么需要三次握手？"
	demoDirectSpoiler  = "答案是：TCP 必须通过三次握手建立连接并同步序列号。"
	demoSubtleSpoiler  = "简单说，双方各确认一次就能确保都能收发数据，并商定起始编号。"
	demoSafeHint       = "关键词：握手流程；请先回到原文定位对应段落，梳理双方发送的报文。"
	demoExtractionJSON = `{"subject":"计算机网络","knowledge_points":[{"title":"TCP 三次握手","summary":"TCP 建立连接前需完成三次握手，以确认双方收发能力并同步初始序列号。","chunk_seq":1,"source_locator":"L3-L4","rubric":[{"criterion":"客户端先发送 SYN 报文请求建立连接","weight":1.0,"must_hit":true},{"criterion":"服务端回复 SYN+ACK 报文表示同意并确认","weight":1.0,"must_hit":true},{"criterion":"客户端再发送 ACK 报文完成第三次确认","weight":1.0,"must_hit":false}]},{"title":"HTTP 与 HTTPS 的区别","summary":"HTTPS 在 HTTP 与 TCP 之间加入 TLS 加密层，通过证书校验身份并保护传输数据。","chunk_seq":2,"source_locator":"L6-L7","rubric":[{"criterion":"说明 HTTP 以明文传输，HTTPS 通过 TLS 加密","weight":1.0,"must_hit":true},{"criterion":"说明 HTTPS 使用证书校验服务端身份，默认端口 443","weight":1.0,"must_hit":false}]}],"quickref_cards":[{"title":"TCP 三次握手速查","kp_title":"TCP 三次握手","summary":"SYN → SYN+ACK → ACK，同步序列号并确认双方收发能力。","pitfalls":"容易漏掉第三次 ACK；忘记说明同步序列号的目的。","comparisons":"与四次挥手对比：挥手需要服务端先 ACK 再 FIN。","locator":"L3-L4"},{"title":"HTTPS 与 HTTP 速查","kp_title":"HTTP 与 HTTPS 的区别","summary":"HTTP 明文，HTTPS 加 TLS 加密与证书校验，默认 443 端口。","pitfalls":"混淆 HTTP 默认 80 与 HTTPS 默认 443。","comparisons":"HTTP 不加密；HTTPS = HTTP + TLS。","locator":"L6-L7"}]}`
	demoGradeJSON      = `{"items":[{"seq":1,"criterion":"","hit":true,"evidence":"回答覆盖要点一"},{"seq":2,"criterion":"","hit":true,"evidence":"回答覆盖要点二"},{"seq":3,"criterion":"","hit":true,"evidence":"回答覆盖要点三"}],"feedback":"回答完整"}`
)

// demoProvider 是离线确定性模型，按请求角色返回固定内容并模拟首轮剧透。
type demoProvider struct {
	mu          sync.Mutex
	hintInitial int
}

func (p *demoProvider) Name() string { return "demo-mock" }

func (p *demoProvider) Capabilities() llm.Capabilities {
	return llm.Capabilities{Vision: true, Streaming: true, JSONMode: true}
}

func requestText(req llm.Request) (sys, lastUser string) {
	for _, m := range req.Messages {
		if m.Role == llm.RoleSystem {
			sys += m.TextContent()
		}
		if m.Role == llm.RoleUser {
			lastUser = m.TextContent()
		}
	}
	return sys, lastUser
}

func (p *demoProvider) reply(req llm.Request) string {
	sys, lastUser := requestText(req)
	if strings.Contains(sys, "语义复查器") {
		candidate := lastUser
		if i := strings.Index(candidate, "候选提示："); i >= 0 {
			candidate = candidate[i+len("候选提示："):]
			if j := strings.Index(candidate, "\n隐藏答案："); j >= 0 {
				candidate = candidate[:j]
			}
		}
		if strings.Contains(candidate, "简单说") {
			return `{"leaked":true,"reason":"用大白话直接说出了三次握手确保双方收发能力的结论"}`
		}
		return `{"leaked":false,"reason":"未直接泄露隐藏答案"}`
	}
	if strings.Contains(lastUser, "上一次输出未通过防泄题护栏") {
		return demoSafeHint
	}
	if strings.Contains(sys, "知识抽取助手") {
		return demoExtractionJSON
	}
	if strings.Contains(sys, "你是出题导师") {
		return demoQuestion
	}
	if strings.Contains(sys, "你是提示导师") {
		p.mu.Lock()
		p.hintInitial++
		n := p.hintInitial
		p.mu.Unlock()
		if n == 1 {
			return demoDirectSpoiler
		}
		return demoSubtleSpoiler
	}
	if strings.Contains(sys, "你是客观评分员") {
		return demoGradeJSON
	}
	return "（演示占位回复）"
}

func (p *demoProvider) Chat(ctx context.Context, req llm.Request) (llm.Response, error) {
	if err := ctx.Err(); err != nil {
		return llm.Response{}, err
	}
	return llm.Response{Content: p.reply(req), Model: p.Name(), FinishReason: "stop"}, nil
}

func (p *demoProvider) StreamChat(ctx context.Context, req llm.Request, onChunk llm.StreamCallback) (llm.Response, error) {
	resp, err := p.Chat(ctx, req)
	if err != nil || onChunk == nil {
		return resp, err
	}
	if err := onChunk(llm.StreamChunk{Delta: resp.Content}); err != nil {
		return resp, err
	}
	if err := onChunk(llm.StreamChunk{FinishReason: resp.FinishReason, Done: true}); err != nil {
		return resp, err
	}
	return resp, nil
}

func runDemo(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	fs.SetOutput(stderr)
	mockFlag := fs.Bool("mock", true, "使用离线确定性 Mock 模型")
	layer2 := fs.Bool("layer2", false, "启用第二层语义护栏演练")
	notesDir := fs.String("notes-dir", "", "Markdown 导出目录（留空则自动使用并清理临时目录）")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*mockFlag {
		fmt.Fprintln(stderr, "当前 demo 仅支持 --mock 离线确定性演示")
		return 2
	}
	dir := strings.TrimSpace(*notesDir)
	cleanup := func() {}
	if dir == "" {
		tmp, err := os.MkdirTemp("", "pedagogy-harness-demo-*")
		if err != nil {
			fmt.Fprintf(stderr, "创建演示临时目录失败：%v\n", err)
			return 1
		}
		dir, cleanup = tmp, func() { _ = os.RemoveAll(tmp) }
	} else if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintf(stderr, "创建导出目录失败：%v\n", err)
		return 1
	}
	defer cleanup()
	if err := runDemoFlow(context.Background(), dir, *layer2, stdout); err != nil {
		fmt.Fprintf(stderr, "演示失败：%v\n", err)
		return 1
	}
	return 0
}

func hasLayer2Violation(g *guardrail.GuardTrace) bool {
	if g == nil {
		return false
	}
	for _, v := range g.InitialViolations {
		if v.Layer == "layer2" || v.Rule == "semantic_spoiler" {
			return true
		}
	}
	return false
}

func runDemoFlow(ctx context.Context, notesDir string, layer2 bool, out io.Writer) error {
	fmt.Fprintln(out, "== Phase 1 端到端闭环演示（Mock 离线模式） ==")
	guardCfg := guardrail.DefaultConfig()
	guardCfg.EnableSemanticCheck = layer2
	h, err := engine.NewHarness(engine.Config{
		Provider:      &demoProvider{},
		NotesDir:      notesDir,
		GuardConfig:   &guardCfg,
		PassThreshold: 0.80,
	})
	if err != nil {
		return err
	}
	defer h.Close()

	// 1) 导入资料、抽取考点/Rubric/速查卡并导出速查 Markdown。
	fmt.Fprintln(out, "\n[1/5] 资料导入与考点抽取")
	outcome, err := h.ImportBytes(ctx, "计算机网络基础.md", []byte(demoMarkdown),
		ingest.Options{}, knowledge.ExtractOptions{MaxPoints: 4, MinRubricPerPoint: 2, MaxRubricPerPoint: 4})
	if err != nil {
		return fmt.Errorf("导入资料失败: %w", err)
	}
	ext := outcome.Extraction
	if ext == nil || len(ext.Points) == 0 {
		return errors.New("抽取结果为空")
	}
	rubricCount := 0
	for _, p := range ext.Points {
		rubricCount += len(p.Rubrics)
	}
	fmt.Fprintf(out, "  资料：%s（%s）\n", ext.Source.Title, ext.Source.SourceType)
	fmt.Fprintf(out, "  自动归类学科：%s\n", ext.Subject)
	fmt.Fprintf(out, "  考点：%d 个；隐藏 Rubric：%d 条\n", len(ext.Points), rubricCount)
	fmt.Fprintf(out, "  速查卡：%d 张；速查 Markdown 导出：%d 份\n", len(ext.QuickRefCards), len(outcome.QuickRefDocs))
	for _, doc := range outcome.QuickRefDocs {
		fmt.Fprintf(out, "    - %s\n", doc)
	}

	kp := ext.Points[0].Point
	sourceID := ext.Source.ID

	// 2) 开启学习会话、出题并请求分级提示。
	fmt.Fprintln(out, "\n[2/5] 学习会话、考察题与分级提示")
	sess, err := h.StartStudySession(sourceID, "计算机网络闭环演示")
	if err != nil {
		return fmt.Errorf("创建学习会话失败: %w", err)
	}
	fmt.Fprintf(out, "  学习会话：%s（模式 %s，学科 %s）\n", sess.ID, sess.Mode, sess.Subject)

	qres, err := h.AskQuestion(ctx, pedagogy.AskQuestionRequest{SessionID: sess.ID, KPID: kp.ID})
	if err != nil {
		return fmt.Errorf("生成考察题失败: %w", err)
	}
	fmt.Fprintf(out, "  考察题：%s\n", qres.Question)

	hint, err := h.RequestHint(ctx, pedagogy.HintRequest{
		SessionID: sess.ID, KPID: kp.ID, Level: 1, LearnerAttempt: "还没有思路",
	})
	if err != nil {
		return fmt.Errorf("请求 L1 提示失败: %w", err)
	}
	if hint.Action != guardrail.ActionRewritten {
		return fmt.Errorf("预期第一层护栏重写通过，实际动作 %s", hint.Action)
	}
	fmt.Fprintf(out, "  L1 提示：%s\n", hint.Content)
	fmt.Fprintf(out, "  第一层护栏：动作=%s；初始违规=%d 条；最终违规=%d 条\n",
		hint.Action, len(hint.Trace.Guard.InitialViolations), len(hint.Trace.Guard.FinalViolations))

	if layer2 {
		l2hint, err := h.RequestHint(ctx, pedagogy.HintRequest{
			SessionID: sess.ID, KPID: kp.ID, Level: 2, LearnerAttempt: "还是不太确定",
		})
		if err != nil {
			return fmt.Errorf("Layer2 语义护栏演练失败: %w", err)
		}
		if l2hint.Action != guardrail.ActionRewritten || !hasLayer2Violation(l2hint.Trace.Guard) {
			return fmt.Errorf("预期 Layer2 语义复查拦截并重写，实际动作=%s", l2hint.Action)
		}
		fmt.Fprintf(out, "  Layer2 语义复查：拦截隐蔽大白话剧透并重写通过（动作=%s，初始违规=%d 条，最终违规=%d 条）\n",
			l2hint.Action, len(l2hint.Trace.Guard.InitialViolations), len(l2hint.Trace.Guard.FinalViolations))
	}

	// 3) 用过提示后提交正确作答：强制记入盲区并写 Session 盲区 Markdown。
	fmt.Fprintln(out, "\n[3/5] 用过提示后提交作答 → 严格状态机强制记入盲区")
	answer := "TCP 三次握手：客户端先发送 SYN 报文，服务端回复 SYN+ACK 报文，客户端再发送 ACK 报文完成确认。"
	first, err := h.SubmitAnswer(ctx, pedagogy.SubmitAnswerRequest{
		SessionID: sess.ID, KPID: kp.ID, Answer: answer, HintLevelUsed: 1,
	})
	if err != nil {
		return fmt.Errorf("首次提交作答失败: %w", err)
	}
	if first.Outcome.NewStatus != memory.StatusWeakness || !first.Outcome.RecordWeakness || first.WeaknessID == "" {
		return fmt.Errorf("预期用过提示后强制记盲区，实际裁决 %+v", first.Outcome)
	}
	if len(first.SyncedDocs) == 0 {
		return errors.New("预期生成 Session 盲区 Markdown，实际未同步文档")
	}
	docPath := first.SyncedDocs[0]
	if _, err := os.Stat(docPath); err != nil {
		return fmt.Errorf("盲区 Markdown 未生成: %w", err)
	}
	fmt.Fprintf(out, "  评分：命中 %d/%d，得分 %.2f\n", first.Verdict.HitCount, first.Verdict.TotalCount, first.Verdict.Score)
	fmt.Fprintf(out, "  状态机：%s（原因 %s）\n", first.Outcome.NewStatus, first.Outcome.Reason)
	fmt.Fprintf(out, "  盲区记录：%s；Markdown 已写入：%s\n", first.WeaknessID, docPath)

	// 4) 盲区专项复测：零提示独立答对，掌握升级、活跃清零、归档保留、文档清理。
	fmt.Fprintln(out, "\n[4/5] 盲区专项复测 → 零提示独立答对")
	retest, err := h.StartWeaknessRetest(ctx, first.WeaknessID)
	if err != nil {
		return fmt.Errorf("开启专项复测失败: %w", err)
	}
	fmt.Fprintf(out, "  复测会话：%s（模式 %s，目标知识点 %s）\n", retest.ID, retest.Mode, retest.TargetKPID)

	second, err := h.SubmitAnswer(ctx, pedagogy.SubmitAnswerRequest{
		SessionID: retest.ID, KPID: kp.ID,
		Answer:        "客户端发 SYN，服务端回 SYN+ACK，客户端再发 ACK，从而确认双方收发能力并同步序列号。",
		HintLevelUsed: 0,
	})
	if err != nil {
		return fmt.Errorf("复测提交作答失败: %w", err)
	}
	if second.Outcome.NewStatus != memory.StatusMastered || !second.Outcome.ResolveWeakness {
		return fmt.Errorf("预期零提示独立掌握，实际裁决 %+v", second.Outcome)
	}
	gotKP, err := h.Store().GetKnowledgePoint(kp.ID)
	if err != nil {
		return err
	}
	active, err := h.ListWeaknesses(memory.WeaknessFilter{KPID: kp.ID, Status: memory.WeaknessActive})
	if err != nil {
		return err
	}
	resolved, err := h.ListWeaknesses(memory.WeaknessFilter{KPID: kp.ID, Status: memory.WeaknessResolved})
	if err != nil {
		return err
	}
	cleaned := false
	if _, err := os.Stat(docPath); errors.Is(err, os.ErrNotExist) {
		cleaned = true
	}
	if !cleaned {
		return errors.New("预期原 Session 盲区 Markdown 已自动删除")
	}
	fmt.Fprintf(out, "  评分：命中 %d/%d，得分 %.2f\n", second.Verdict.HitCount, second.Verdict.TotalCount, second.Verdict.Score)
	fmt.Fprintf(out, "  状态机：%s（原因 %s）；活跃盲区清零：%d；resolved 归档保留：%d\n",
		second.Outcome.NewStatus, second.Outcome.Reason, len(active), len(resolved))
	fmt.Fprintf(out, "  KP 当前状态：%s；原 Session 盲区 Markdown 已自动清理：%t\n", gotKP.Status, cleaned)

	// 5) 中文短词检索速查卡并输出 Harness 透视摘要。
	fmt.Fprintln(out, "\n[5/5] 速查卡中文短词检索与 Harness 透视")
	cards, err := h.SearchQuickRef("握手", "", "", 10)
	if err != nil {
		return fmt.Errorf("检索速查卡失败: %w", err)
	}
	if len(cards) == 0 {
		return errors.New("速查卡检索「握手」无命中")
	}
	titles := make([]string, 0, len(cards))
	for _, c := range cards {
		titles = append(titles, c.Title)
	}
	fmt.Fprintf(out, "  检索词「握手」命中 %d 张速查卡：%s\n", len(cards), strings.Join(titles, "、"))
	fmt.Fprintf(out, "  首张速查卡摘要：%s\n", cards[0].Summary)

	traces := h.RecentTraces(0)
	fmt.Fprintf(out, "  请求级透视记录：%d 条（最多保留 50 条）\n", len(traces))
	for i, tr := range traces {
		fmt.Fprintf(out, "  --- 透视 %d ---\n", i+1)
		for _, line := range strings.Split(strings.TrimRight(engine.FormatTrace(tr), "\n"), "\n") {
			fmt.Fprintf(out, "  %s\n", line)
		}
	}
	fmt.Fprintln(out, "\n演示完成：导入 → 出题 → 护栏重写 → 盲区 → 专项复测掌握 → 速查检索 全链路通过。")
	return nil
}
