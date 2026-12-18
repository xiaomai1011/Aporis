package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/xiaomai1011/pedagogy-harness/core/llm"
)

// interactiveMockProvider 是离线可交互演示模型：
// 无需网络即可完整跑通导入抽取、出题流式输出、护栏重写提示、客观评分与复测。
type interactiveMockProvider struct{}

func newInteractiveMockProvider() *interactiveMockProvider { return &interactiveMockProvider{} }

func (*interactiveMockProvider) Name() string { return "interactive-mock" }

func (*interactiveMockProvider) Capabilities() llm.Capabilities {
	return llm.Capabilities{Vision: true, Streaming: true, JSONMode: true}
}

func mockKindOf(req llm.Request) string {
	var sys, user strings.Builder
	for _, m := range req.Messages {
		text := m.TextContent()
		if m.Role == llm.RoleSystem {
			sys.WriteString("\n")
			sys.WriteString(text)
		} else {
			user.WriteString("\n")
			user.WriteString(text)
		}
	}
	s := sys.String()
	u := user.String()
	switch {
	case strings.Contains(s, "语义复查器"):
		return "semantic"
	case strings.Contains(s, "知识抽取") || strings.Contains(s, "knowledge_points"):
		return "extract"
	case strings.Contains(u, "上一次输出未通过防泄题护栏"):
		return "rewrite"
	case strings.Contains(s, "出题导师") || strings.Contains(u, "出考察题"):
		return "question"
	case strings.Contains(s, "提示导师") || strings.Contains(u, "请给出 L"):
		return "hint"
	case strings.Contains(s, "客观评分员") || (strings.Contains(u, "评分细则") && strings.Contains(u, "学习者回答")):
		return "grade"
	case strings.Contains(u, "请给出简明参考解析") || strings.Contains(s, "答疑导师"):
		return "giveup"
	case strings.Contains(s, "自由追问") || strings.Contains(u, "学习者问题：") || strings.Contains(u, "原文片段："):
		return "freeask"
	default:
		return "unknown"
	}
}

func mockLastUserText(req llm.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role != llm.RoleSystem {
			return req.Messages[i].TextContent()
		}
	}
	if len(req.Messages) > 0 {
		return req.Messages[len(req.Messages)-1].TextContent()
	}
	return ""
}

func mockAllText(req llm.Request) string {
	var b strings.Builder
	for _, m := range req.Messages {
		b.WriteString("\n")
		b.WriteString(m.TextContent())
	}
	return b.String()
}

var (
	mockBracketRe   = regexp.MustCompile(`「([^」]+)」`)
	mockKPTitleRe   = regexp.MustCompile(`知识点「([^」]+)」`)
	mockLevelRe     = regexp.MustCompile(`L([123])`)
	mockSeqLineRe   = regexp.MustCompile(`(?m)^-\s*seq=(\d+)`)
	mockGenericLRe  = regexp.MustCompile(`^L\d+(-L\d+)?$`)
	mockGenericPage = regexp.MustCompile(`^第\s*\d+\s*页$`)
)

func mockTruncate(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func mockCollapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

type mockPromptChunk struct {
	seq     int
	heading string
	locator string
	content string
}

func mockParseExtractPrompt(user string) (title, hint string, chunks []mockPromptChunk) {
	lines := strings.Split(strings.ReplaceAll(user, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		switch {
		case strings.HasPrefix(trimmed, "资料标题："):
			if title == "" {
				title = strings.TrimSpace(strings.TrimPrefix(trimmed, "资料标题："))
			}
		case strings.HasPrefix(trimmed, "学科提示："):
			h := strings.TrimSpace(strings.TrimPrefix(trimmed, "学科提示："))
			if h != "" && !strings.Contains(h, "自动归类") {
				hint = h
			}
		}
		if !strings.HasPrefix(trimmed, "[seq=") || !strings.HasSuffix(trimmed, "]") {
			continue
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(trimmed, "[seq="), "]")
		parts := strings.SplitN(inner, "|", 3)
		if len(parts) != 3 {
			continue
		}
		seq, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err != nil {
			continue
		}
		ch := mockPromptChunk{
			seq:     seq,
			heading: strings.TrimSpace(parts[1]),
			locator: strings.TrimSpace(parts[2]),
		}
		var body []string
		for j := i + 1; j < len(lines); j++ {
			next := strings.TrimSpace(lines[j])
			if strings.HasPrefix(next, "[seq=") && strings.HasSuffix(next, "]") {
				break
			}
			body = append(body, lines[j])
			i = j
		}
		ch.content = strings.TrimSpace(strings.Join(body, "\n"))
		chunks = append(chunks, ch)
	}
	return title, hint, chunks
}

func mockIsGenericHeading(h string) bool {
	h = strings.TrimSpace(h)
	if h == "" {
		return true
	}
	return mockGenericLRe.MatchString(h) || mockGenericPage.MatchString(h)
}

func mockTitleForChunk(ch mockPromptChunk, idx int) string {
	if !mockIsGenericHeading(ch.heading) {
		parts := strings.Split(ch.heading, " > ")
		t := strings.TrimSpace(parts[len(parts)-1])
		if !mockIsGenericHeading(t) {
			return mockTruncate(t, 24)
		}
	}
	for _, ln := range strings.Split(ch.content, "\n") {
		t := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(ln), "#"))
		if t != "" && !strings.HasPrefix(t, "[seq=") {
			return mockTruncate(t, 24)
		}
	}
	return fmt.Sprintf("资料要点 %d", idx+1)
}

func mockSummaryFor(title, content string) string {
	var picked []string
	for _, ln := range strings.Split(content, "\n") {
		t := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(ln), "#"))
		if t == "" {
			continue
		}
		picked = append(picked, t)
		if len(picked) >= 2 {
			break
		}
	}
	summary := mockCollapseSpace(strings.Join(picked, " "))
	if summary == "" {
		return fmt.Sprintf("围绕「%s」的核心要点与原文说明。", title)
	}
	return mockTruncate(summary, 80)
}

type mockExtractPayload struct {
	Subject         string             `json:"subject"`
	KnowledgePoints []mockExtractPoint `json:"knowledge_points"`
	QuickRefCards   []mockExtractCard  `json:"quickref_cards"`
}

type mockExtractPoint struct {
	Title         string            `json:"title"`
	Summary       string            `json:"summary"`
	ChunkSeq      int               `json:"chunk_seq"`
	SourceLocator string            `json:"source_locator"`
	Rubric        []mockExtractRule `json:"rubric"`
}

type mockExtractRule struct {
	Criterion string  `json:"criterion"`
	Weight    float64 `json:"weight"`
	MustHit   bool    `json:"must_hit"`
}

type mockExtractCard struct {
	Title       string `json:"title"`
	KPTitle     string `json:"kp_title"`
	Summary     string `json:"summary"`
	Pitfalls    string `json:"pitfalls"`
	Comparisons string `json:"comparisons"`
	Locator     string `json:"locator"`
}

func mockBuildPoint(title, summary string, seq int, locator string) mockExtractPoint {
	if strings.TrimSpace(summary) == "" {
		summary = fmt.Sprintf("围绕「%s」的核心要点与原文说明。", title)
	}
	if strings.TrimSpace(locator) == "" {
		locator = "原文"
	}
	return mockExtractPoint{
		Title:         title,
		Summary:       summary,
		ChunkSeq:      seq,
		SourceLocator: locator,
		Rubric: []mockExtractRule{
			{Criterion: fmt.Sprintf("能准确说明「%s」的核心含义与关键要点", title), Weight: 1.0, MustHit: true},
			{Criterion: fmt.Sprintf("能结合原文细节说明「%s」的作用或应用场景", title), Weight: 1.0, MustHit: false},
			{Criterion: fmt.Sprintf("能指出与「%s」相关的常见误区或易混点", title), Weight: 1.0, MustHit: false},
		},
	}
}

func mockBuildCard(p mockExtractPoint) mockExtractCard {
	return mockExtractCard{
		Title:       p.Title + "速查",
		KPTitle:     p.Title,
		Summary:     p.Summary,
		Pitfalls:    fmt.Sprintf("容易忽略「%s」的关键条件或适用前提。", p.Title),
		Comparisons: "注意与相近概念区分：先确认定义、条件与适用场景。",
		Locator:     p.SourceLocator,
	}
}

func mockExtractResponse(req llm.Request) string {
	user := mockLastUserText(req)
	docTitle, hint, chunks := mockParseExtractPrompt(user)
	if docTitle == "" {
		docTitle = "学习资料"
	}
	subject := hint
	if subject == "" && len(chunks) > 0 && strings.Contains(chunks[0].heading, " > ") {
		subject = strings.TrimSpace(strings.Split(chunks[0].heading, " > ")[0])
	}
	if subject == "" {
		subject = "综合学习"
	}

	var points []mockExtractPoint
	if len(chunks) == 0 {
		// 图片或无可解析切片：仍生成 2 个可用考点。
		t1 := mockTruncate(docTitle, 24)
		if t1 == "" {
			t1 = "图片素材核心内容"
		}
		t2 := mockTruncate(t1+"的关键细节", 28)
		points = append(points,
			mockBuildPoint(t1, fmt.Sprintf("围绕图片资料「%s」提炼的核心要点与说明。", t1), 0, "图片素材"),
			mockBuildPoint(t2, fmt.Sprintf("围绕图片资料「%s」的细节补充与易错点。", t1), 0, "图片素材"),
		)
	} else {
		limit := len(chunks)
		if limit > 3 {
			limit = 3
		}
		usedTitles := map[string]bool{}
		for i := 0; i < limit; i++ {
			ch := chunks[i]
			title := mockTitleForChunk(ch, i)
			if usedTitles[title] {
				title = mockTruncate(fmt.Sprintf("%s（%d）", title, i+1), 24)
			}
			usedTitles[title] = true
			points = append(points, mockBuildPoint(title, mockSummaryFor(title, ch.content), ch.seq, ch.locator))
		}
		if len(points) == 1 {
			base := points[0]
			title := mockTruncate("「"+base.Title+"」的关键细节", 26)
			points = append(points, mockBuildPoint(title,
				fmt.Sprintf("补充说明「%s」的细节、易错点与应用场景。", base.Title),
				base.ChunkSeq, base.SourceLocator))
		}
	}

	cards := make([]mockExtractCard, 0, len(points))
	for _, p := range points {
		cards = append(cards, mockBuildCard(p))
	}
	payload := mockExtractPayload{Subject: subject, KnowledgePoints: points, QuickRefCards: cards}
	data, err := json.Marshal(payload)
	if err != nil {
		return `{"subject":"综合学习","knowledge_points":[],"quickref_cards":[]}`
	}
	return string(data)
}

type mockQuestionCheckItem struct {
	Seq      int    `json:"seq"`
	Ask      string `json:"ask"`
	Expected string `json:"expected"`
	MustHit  bool   `json:"must_hit"`
}

type mockQuestionPayload struct {
	QuestionType string                  `json:"question_type"`
	Question     string                  `json:"question"`
	CheckItems   []mockQuestionCheckItem `json:"check_items"`
}

func mockQuestionResponse(req llm.Request) string {
	user := mockLastUserText(req)
	title := "当前知识点"
	if m := mockKPTitleRe.FindStringSubmatch(user); len(m) == 2 {
		title = strings.TrimSpace(m[1])
	} else if m := mockBracketRe.FindStringSubmatch(user); len(m) == 2 {
		title = strings.TrimSpace(m[1])
	}
	payload := mockQuestionPayload{
		QuestionType: "recall",
		Question:     fmt.Sprintf("1. 请说明「%s」的核心机制是（ ？ ）。\n2. 它在实际场景中的关键作用是（ ？ ）。", title),
		CheckItems: []mockQuestionCheckItem{
			{Seq: 1, Ask: "核心机制", Expected: fmt.Sprintf("围绕「%s」的核心机制与关键条件", title), MustHit: true},
			{Seq: 2, Ask: "实际作用", Expected: fmt.Sprintf("结合原文说明「%s」在实际场景中的关键作用", title), MustHit: true},
		},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Sprintf(`{"question_type":"recall","question":"请说明「%s」的核心机制是（ ？ ）。","check_items":[]}`, title)
	}
	return string(data)
}

func mockHintResponse(req llm.Request) string {
	// 首次提示故意输出带「答案是：」的泄题句式，触发第一层护栏重写。
	return "答案是：直接把这一节的核心结论背下来，照着原文完整复述一遍即可。"
}

func mockRewriteResponse(req llm.Request) string {
	text := mockAllText(req)
	level := 1
	if m := mockLevelRe.FindStringSubmatch(text); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			level = n
		}
	}
	switch level {
	case 2:
		return "试着把这个问题拆成「已知条件 → 中间推理 → 目标」三个部分，检查你目前卡在哪一环，再回到原文找线索。"
	case 3:
		return "请逐步写出你的推理过程，并对照原文自查每一步的依据；如果卡住，先检查条件是否用全、步骤之间是否连贯。"
	default:
		return "请先回到原文对应段落，圈出这一步的关键词，再尝试用自己的话说明你的初步理解。"
	}
}

func mockGradeResponse(req llm.Request) string {
	user := mockLastUserText(req)
	answer := ""
	if idx := strings.Index(user, "学习者回答："); idx >= 0 {
		answer = strings.TrimSpace(user[idx+len("学习者回答："):])
	}
	seqs := make([]int, 0, 4)
	for _, m := range mockSeqLineRe.FindAllStringSubmatch(user, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil {
			seqs = append(seqs, n)
		}
	}
	if len(seqs) == 0 {
		seqs = []int{1, 2, 3}
	}
	trimmed := strings.TrimSpace(answer)
	runes := utf8.RuneCountInString(trimmed)
	miss := trimmed == "" || runes < 6 ||
		strings.Contains(trimmed, "不知道") || strings.Contains(trimmed, "不会")
	partial := strings.Contains(trimmed, "只答第一点")

	type gradeItem struct {
		Seq       int    `json:"seq"`
		Criterion string `json:"criterion"`
		Hit       bool   `json:"hit"`
		Evidence  string `json:"evidence"`
	}
	type gradePayload struct {
		Items    []gradeItem `json:"items"`
		Feedback string      `json:"feedback"`
	}
	items := make([]gradeItem, 0, len(seqs))
	for _, seq := range seqs {
		hit := !miss
		evidence := "回答覆盖了该评分要点。"
		switch {
		case partial && seq == 1:
			hit = true
			evidence = "回答覆盖了第一项要点。"
		case partial:
			hit = false
			evidence = "回答未覆盖该项要点。"
		case miss:
			hit = false
			evidence = "回答为空、过短或明确表示不会，未命中该要点。"
		}
		items = append(items, gradeItem{Seq: seq, Criterion: "", Hit: hit, Evidence: evidence})
	}
	feedback := "回答覆盖了主要评分要点。"
	if partial {
		feedback = "你答对了第一项要点，其余要点还可以继续补全。"
	} else if miss {
		feedback = "回答未命中核心要点，建议回到原文重新梳理后再试。"
	}
	data, err := json.Marshal(gradePayload{Items: items, Feedback: feedback})
	if err != nil {
		return `{"items":[],"feedback":"评分结果序列化失败"}`
	}
	return string(data)
}

func mockGiveUpResponse(req llm.Request) string {
	user := mockLastUserText(req)
	title := "该知识点"
	if m := mockKPTitleRe.FindStringSubmatch(user); len(m) == 2 {
		title = strings.TrimSpace(m[1])
	} else if m := mockBracketRe.FindStringSubmatch(user); len(m) == 2 {
		title = strings.TrimSpace(m[1])
	}
	return fmt.Sprintf("参考解析：围绕「%s」，先抓住定义与关键条件，再按「条件 → 过程 → 结论」梳理要点，最后回到原文核对细节。", title)
}

func mockFreeAskResponse() string {
	return "**理论要点**\n\n" +
		"理解这个问题可以抓住「对象 → 条件 → 过程 → 结果」这条主线：先明确输入和前提条件，再观察中间发生了什么变化，最后用结果反推每一步为什么成立。\n\n" +
		"**代码示例**\n\n" +
		"```go\n" +
		"func stepByStep(input int) int {\n" +
		"    // 1. 先检查前提条件是否满足\n" +
		"    if input < 0 {\n" +
		"        return 0\n" +
		"    }\n" +
		"    // 2. 按核心机制逐步推导并返回结果\n" +
		"    return input * 2\n" +
		"}\n" +
		"```\n\n" +
		"你可以把原文中的具体条件代入第一步，再对照第二步验证结果是否符合预期；如果某一步卡住，回看对应原文段落即可。"
}

func (p *interactiveMockProvider) respond(req llm.Request) (llm.Response, error) {
	var content string
	switch mockKindOf(req) {
	case "semantic":
		content = `{"leaked":false,"reason":"安全提示"}`
	case "extract":
		content = mockExtractResponse(req)
	case "rewrite":
		content = mockRewriteResponse(req)
	case "question":
		content = mockQuestionResponse(req)
	case "hint":
		content = mockHintResponse(req)
	case "grade":
		content = mockGradeResponse(req)
	case "giveup":
		content = mockGiveUpResponse(req)
	case "freeask":
		content = mockFreeAskResponse()
	default:
		content = "我可以帮你围绕这份资料学习：请先导入资料并选择知识点，我会按阶梯提示引导你逐步理解。"
	}
	return llm.Response{
		Content:      content,
		Model:        req.Model,
		FinishReason: "stop",
		Usage: llm.Usage{
			PromptTokens:     mockEstimateTokens(req),
			CompletionTokens: utf8.RuneCountInString(content),
			TotalTokens:      mockEstimateTokens(req) + utf8.RuneCountInString(content),
		},
	}, nil
}

func mockEstimateTokens(req llm.Request) int {
	total := 0
	for _, m := range req.Messages {
		total += utf8.RuneCountInString(m.TextContent())
	}
	return total
}

func (p *interactiveMockProvider) Chat(ctx context.Context, req llm.Request) (llm.Response, error) {
	if err := ctx.Err(); err != nil {
		return llm.Response{}, err
	}
	return p.respond(req)
}

func (p *interactiveMockProvider) StreamChat(ctx context.Context, req llm.Request, onChunk llm.StreamCallback) (llm.Response, error) {
	resp, err := p.Chat(ctx, req)
	if err != nil {
		return llm.Response{}, err
	}
	if onChunk == nil {
		return resp, nil
	}
	var built strings.Builder
	for _, r := range []rune(resp.Content) {
		if err := ctx.Err(); err != nil {
			resp.Content = built.String()
			return resp, err
		}
		delta := string(r)
		built.WriteString(delta)
		if err := onChunk(llm.StreamChunk{Delta: delta}); err != nil {
			resp.Content = built.String()
			return resp, err
		}
	}
	usage := resp.Usage
	if err := onChunk(llm.StreamChunk{FinishReason: resp.FinishReason, Usage: &usage, Done: true}); err != nil {
		resp.Content = built.String()
		return resp, err
	}
	return resp, nil
}

var _ llm.Provider = (*interactiveMockProvider)(nil)
