package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/xiaomai1011/Aporis/core/llm"
)

// interactiveMockProvider 是离线可交互演示模型：
// 无需网络即可完整跑通导入抽取、出题流式输出、护栏重写提示、客观评分与复测。
type interactiveMockProvider struct{}

func newInteractiveMockProvider() *interactiveMockProvider { return &interactiveMockProvider{} }

func (*interactiveMockProvider) Name() string { return "interactive-mock" }

func (*interactiveMockProvider) Capabilities() llm.Capabilities {
	return llm.Capabilities{Vision: true, Streaming: true, JSONMode: true}
}

// SupportsBlindSemanticCompare 显式声明离线 Mock 已实现「盲解语义比对器」路由。
func (*interactiveMockProvider) SupportsBlindSemanticCompare() bool { return true }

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
	case strings.Contains(s, "课程资料学习目标设计器"):
		return "targets"
	case strings.Contains(s, "盲解语义比对器"):
		return "blind_semantic"
	case strings.Contains(s, "独立解题者"):
		return "blind"
	case strings.Contains(s, "冻结评分语义裁判"):
		return "frozen_grade"
	case strings.Contains(s, "独立复核者"):
		return "appeal"
	case strings.Contains(s, "严谨的出题老师"):
		return "snapshot"
	case strings.Contains(s, "一对一私人老师") &&
		strings.Contains(s, "can_do") &&
		strings.Contains(s, "example"):
		return "explain"
	case strings.Contains(s, "一对一私人老师") && strings.Contains(s, "连续追问"):
		return "followup"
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

func mockSystemText(req llm.Request) string {
	var b strings.Builder
	for _, m := range req.Messages {
		if m.Role == llm.RoleSystem {
			b.WriteString("\n")
			b.WriteString(m.TextContent())
		}
	}
	return b.String()
}

var (
	mockBracketRe    = regexp.MustCompile(`「([^」]+)」`)
	mockKPTitleRe    = regexp.MustCompile(`知识点「([^」]+)」`)
	mockLevelRe      = regexp.MustCompile(`L([123])`)
	mockSeqLineRe    = regexp.MustCompile(`(?m)^-\s*seq=(\d+)`)
	mockGenericLRe   = regexp.MustCompile(`^L\d+(-L\d+)?$`)
	mockGenericPage  = regexp.MustCompile(`^第\s*\d+\s*页$`)
	mockTargetLine   = regexp.MustCompile(`^\[seq=(\d+)\s*\|\s*heading=(.*?)\s*\|\s*locator=(.*?)\]$`)
	mockCandidateRe  = regexp.MustCompile(`question_no="([^"]*)"\s+page_no=(\d+)\s+source_locator="([^"]*)"`)
	mockMarkerRe     = regexp.MustCompile(`条件标记\s*(?:是|为)\s*「([^」]+)」`)
	mockDiagnosticRe = regexp.MustCompile(`条件标记「([^」]+)」下的最终结论`)
	mockCorrectRe    = regexp.MustCompile(`「([^」]+)」\s*对应正确结论`)
	mockPriorRe      = regexp.MustCompile(`用于 keep 的上一有效作答（第 \d+ 轮）：\n`)
	mockNumeralRe    = regexp.MustCompile(`[零一二三四五六七八九十两\d]+`)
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
		selectedChunks := chunks
		if len(chunks) > 2 {
			tocIdx := -1
			for i := 0; i < len(chunks) && i <= 2; i++ {
				if pdfFrontMatterTOCTitle(mockTitleForChunk(chunks[i], i)) || pdfFrontMatterTOCTitle(pdfChunkFirstLine(chunks[i].content)) {
					tocIdx = i
					break
				}
			}
			if tocIdx >= 0 && tocIdx+1 < len(chunks) {
				selectedChunks = chunks[tocIdx+1:]
			}
		}
		limit := len(selectedChunks)
		if limit > 3 {
			limit = 3
		}
		usedTitles := map[string]bool{}
		for i := 0; i < limit; i++ {
			ch := selectedChunks[i]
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

// ---------- 私人老师离线 Mock ----------

func mockLineValue(text, marker string) string {
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, marker) {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, marker))
		}
	}
	return ""
}

func mockSectionText(text, marker string, stops ...string) string {
	idx := strings.Index(text, marker)
	if idx < 0 {
		return ""
	}
	rest := text[idx+len(marker):]
	rest = strings.TrimLeft(rest, " \t")
	rest = strings.TrimPrefix(rest, "\n")
	end := len(rest)
	for _, stop := range stops {
		if stopIdx := strings.Index(rest, stop); stopIdx >= 0 && stopIdx < end {
			end = stopIdx
		}
	}
	return strings.TrimSpace(rest[:end])
}

func mockJSONObjectAfter(text, marker string) string {
	idx := strings.Index(text, marker)
	if idx < 0 {
		return ""
	}
	rest := text[idx+len(marker):]
	start := strings.IndexByte(rest, '{')
	if start < 0 {
		return ""
	}
	dec := json.NewDecoder(strings.NewReader(rest[start:]))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return ""
	}
	return string(raw)
}

func mockContainsAny(s string, needles ...string) bool {
	for _, needle := range needles {
		if needle != "" && strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

func mockNormalizeText(s string) string {
	lower := strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range lower {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r >= 0x4e00 && r <= 0x9fff {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func mockFindExplicitAnswer(text string) string {
	markers := []string{
		"参考答案：", "参考答案:", "正确答案：", "正确答案:",
		"答案：", "答案:", "answer:", "答：", "答:",
	}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-* "))
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		for _, marker := range markers {
			markerLower := strings.ToLower(marker)
			idx := strings.Index(lower, markerLower)
			if idx < 0 {
				continue
			}
			ans := strings.TrimSpace(trimmed[idx+len(marker):])
			if cut := strings.IndexAny(ans, "。；;\n"); cut >= 0 {
				ans = strings.TrimSpace(ans[:cut])
			}
			ans = strings.TrimRight(ans, "，, \t")
			if ans != "" {
				return ans
			}
		}
	}
	return ""
}

func mockDeriveAnswer(question, excerpt string) string {
	if m := mockMarkerRe.FindStringSubmatch(question); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	if m := mockDiagnosticRe.FindStringSubmatch(question); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	if m := mockCorrectRe.FindStringSubmatch(question); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	if answer := mockFindExplicitAnswer(excerpt); answer != "" {
		return answer
	}
	if strings.Contains(question, "几次") {
		if m := regexp.MustCompile(`([一二三四五六七八九十两\d]+)次`).FindStringSubmatch(excerpt); len(m) == 2 {
			return m[1] + "次"
		}
	}
	if strings.Contains(question, "端口") {
		if m := regexp.MustCompile(`端口[^0-9]{0,8}(\d+)`).FindStringSubmatch(excerpt); len(m) == 2 {
			return m[1]
		}
	}
	if strings.Contains(question, "是否") || strings.Contains(question, "吗") {
		return "是"
	}
	return ""
}

type mockOriginalQuestion struct {
	QuestionNo    string `json:"question_no,omitempty"`
	Question      string `json:"question"`
	Answer        string `json:"answer,omitempty"`
	SourceLocator string `json:"source_locator,omitempty"`
	PageNo        int    `json:"page_no,omitempty"`
}

type mockTargetPayload struct {
	Title            string                `json:"title"`
	ActionGoal       string                `json:"action_goal"`
	Conditions       []string              `json:"conditions"`
	Pitfalls         string                `json:"pitfalls"`
	ShortExample     string                `json:"short_example"`
	SourceLocator    string                `json:"source_locator"`
	OriginTag        string                `json:"origin_tag"`
	ExpansionState   string                `json:"expansion_state"`
	GapNote          string                `json:"gap_note"`
	ChunkSeq         int                   `json:"chunk_seq"`
	OriginalQuestion *mockOriginalQuestion `json:"original_question,omitempty"`
}

type mockTargetsEnvelope struct {
	Subject        string              `json:"subject"`
	ExpansionState string              `json:"expansion_state"`
	GapNote        string              `json:"gap_note"`
	Targets        []mockTargetPayload `json:"targets"`
}

type mockTargetChunk struct {
	seq     int
	heading string
	locator string
	content string
}

func mockParseTargetPrompt(user string) (docTitle, subject, chapter string, chunks []mockTargetChunk, candidate *mockOriginalQuestion) {
	lines := strings.Split(strings.ReplaceAll(user, "\r\n", "\n"), "\n")
	inCandidates := false
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		switch {
		case strings.HasPrefix(trimmed, "资料标题："):
			if docTitle == "" {
				docTitle = strings.TrimSpace(strings.TrimPrefix(trimmed, "资料标题："))
			}
			continue
		case strings.HasPrefix(trimmed, "学科："):
			if subject == "" {
				subject = strings.TrimSpace(strings.TrimPrefix(trimmed, "学科："))
			}
			continue
		case strings.HasPrefix(trimmed, "当前章节："):
			if chapter == "" {
				chapter = strings.TrimSpace(strings.TrimPrefix(trimmed, "当前章节："))
			}
			continue
		case strings.HasPrefix(trimmed, "资料原题候选"):
			inCandidates = true
			continue
		}
		if inCandidates && strings.HasPrefix(trimmed, "[候选") {
			meta := mockCandidateRe.FindStringSubmatch(trimmed)
			question := ""
			if i+1 < len(lines) {
				next := strings.TrimSpace(lines[i+1])
				if strings.HasPrefix(next, "原始问法：") {
					question = strings.TrimSpace(strings.TrimPrefix(next, "原始问法："))
					i++
				}
			}
			if candidate == nil && len(meta) == 4 && question != "" {
				page, _ := strconv.Atoi(meta[2])
				candidate = &mockOriginalQuestion{
					QuestionNo:    strings.TrimSpace(meta[1]),
					Question:      question,
					SourceLocator: strings.TrimSpace(meta[3]),
					PageNo:        page,
				}
			}
			continue
		}
		match := mockTargetLine.FindStringSubmatch(trimmed)
		if len(match) != 4 {
			continue
		}
		seq, err := strconv.Atoi(match[1])
		if err != nil {
			continue
		}
		ch := mockTargetChunk{
			seq:     seq,
			heading: strings.TrimSpace(match[2]),
			locator: strings.TrimSpace(match[3]),
		}
		var body []string
		for j := i + 1; j < len(lines); j++ {
			next := strings.TrimSpace(lines[j])
			if mockTargetLine.MatchString(next) ||
				strings.HasPrefix(next, "资料原题候选") ||
				strings.HasPrefix(next, "[候选") {
				break
			}
			body = append(body, lines[j])
			i = j
		}
		ch.content = strings.TrimSpace(strings.Join(body, "\n"))
		chunks = append(chunks, ch)
	}
	return docTitle, subject, chapter, chunks, candidate
}

func mockTargetsResponse(req llm.Request) string {
	user := mockLastUserText(req)
	docTitle, subject, chapter, chunks, candidate := mockParseTargetPrompt(user)
	if strings.TrimSpace(subject) == "" {
		subject = "综合学习"
	}
	base := strings.TrimSpace(chapter)
	if base == "" {
		base = strings.TrimSpace(docTitle)
	}
	if parts := strings.Split(base, " > "); len(parts) > 1 {
		base = strings.TrimSpace(parts[len(parts)-1])
	}
	if base == "" {
		base = "当前章节"
	}
	firstLocator, secondLocator := "原文", "原文"
	firstSeq, secondSeq := 1, 1
	if len(chunks) > 0 {
		firstSeq = chunks[0].seq
		if firstSeq <= 0 {
			firstSeq = 1
		}
		if strings.TrimSpace(chunks[0].locator) != "" {
			firstLocator = strings.TrimSpace(chunks[0].locator)
		}
		secondLocator = firstLocator
		secondSeq = firstSeq
	}
	if len(chunks) > 1 {
		secondSeq = chunks[1].seq
		if secondSeq <= 0 {
			secondSeq = firstSeq
		}
		if strings.TrimSpace(chunks[1].locator) != "" {
			secondLocator = strings.TrimSpace(chunks[1].locator)
		}
	}

	var original *mockOriginalQuestion
	if candidate != nil && strings.TrimSpace(candidate.Question) != "" {
		copyCandidate := *candidate
		if copyCandidate.Answer == "" {
			normalizedQuestion := mockNormalizeText(copyCandidate.Question)
			for _, ch := range chunks {
				if strings.Contains(mockNormalizeText(ch.content), normalizedQuestion) {
					copyCandidate.Answer = mockFindExplicitAnswer(ch.content)
					if copyCandidate.Answer != "" {
						break
					}
				}
			}
		}
		if copyCandidate.Answer == "" {
			var contents []string
			for _, ch := range chunks {
				contents = append(contents, ch.content)
			}
			copyCandidate.Answer = mockFindExplicitAnswer(strings.Join(contents, "\n"))
		}
		if strings.TrimSpace(copyCandidate.SourceLocator) == "" {
			copyCandidate.SourceLocator = firstLocator
		}
		original = &copyCandidate
	}

	targets := []mockTargetPayload{
		{
			Title:            base + "·核心规则",
			ActionGoal:       "能用「" + base + "」的关键条件说明核心规则，并独立判断给定情境的结论",
			Conditions:       []string{"先确认公开条件与适用前提", "按资料给出的步骤逐项核对"},
			Pitfalls:         "忽略关键条件，或把相近概念直接套用到新情境。",
			ShortExample:     "换一个情境，先圈出条件再按步骤推导。",
			SourceLocator:    firstLocator,
			OriginTag:        "extracted",
			ExpansionState:   "expanded",
			GapNote:          "",
			ChunkSeq:         firstSeq,
			OriginalQuestion: original,
		},
		{
			Title:          base + "·边界应用",
			ActionGoal:     "能识别「" + base + "」的适用边界，并在条件变化后排除旧错法",
			Conditions:     []string{"区分适用条件与干扰条件", "在新情境中检验结论是否仍然成立"},
			Pitfalls:       "条件已经变化时仍沿用旧结论。",
			ShortExample:   "只改一个条件，检查结论是否随之变化。",
			SourceLocator:  secondLocator,
			OriginTag:      "extracted",
			ExpansionState: "expanded",
			GapNote:        "",
			ChunkSeq:       secondSeq,
		},
	}
	if original != nil {
		targets[0].OriginTag = "source_question"
		if strings.TrimSpace(original.SourceLocator) != "" {
			targets[0].SourceLocator = original.SourceLocator
		}
	}
	payload := mockTargetsEnvelope{
		Subject:        subject,
		ExpansionState: "expanded",
		Targets:        targets,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return `{"subject":"综合学习","expansion_state":"expanded","targets":[]}`
	}
	return string(data)
}

func mockExplainResponse(req llm.Request) string {
	all := mockAllText(req)
	user := mockLastUserText(req)
	goal := mockLineValue(user, "学习目标：")
	conditions := mockLineValue(user, "关键条件：")
	pitfalls := mockLineValue(user, "易混点：")
	direct := strings.Contains(user, "直接告诉我")
	canDo := strings.TrimSpace(goal)
	if canDo == "" {
		canDo = "能围绕当前学习目标独立完成判断，并说明每一步依据。"
	} else if !strings.HasPrefix(canDo, "能") {
		canDo = "能" + canDo
	}
	var explanation strings.Builder
	if direct {
		explanation.WriteString("按你的要求直接讲透：")
	} else {
		explanation.WriteString("先把问题讲成可执行的动作：")
	}
	explanation.WriteString(canDo)
	explanation.WriteString("。做题时先确认公开条件，再按资料给出的步骤逐项核对，最后检查结论是否满足全部关键条件。")
	if conditions != "" {
		explanation.WriteString("关键条件是：")
		explanation.WriteString(conditions)
		explanation.WriteString("。")
	}
	if pitfalls != "" {
		explanation.WriteString("容易出错的地方是：")
		explanation.WriteString(pitfalls)
		explanation.WriteString("。")
	}
	example := "短例：换一个与资料原题不同的情境，先把条件写成清单，再逐项核对，最后得到唯一结论。"
	if strings.Contains(all, "仍与原题相同") || strings.Contains(all, "照抄原题") {
		example = "另一个短例：把条件中的关键数字或范围替换成新的练习数据，再按同样步骤重新推导，避免照搬原题情境。"
	}
	payload := struct {
		CanDo       string `json:"can_do"`
		Explanation string `json:"explanation"`
		Example     string `json:"example"`
	}{
		CanDo:       strings.TrimSpace(canDo),
		Explanation: strings.TrimSpace(explanation.String()),
		Example:     example,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return `{"can_do":"能完成当前目标","explanation":"先确认条件再按步骤推导。","example":"短例：换一个情境重新核对条件。"}`
	}
	return string(data)
}

func mockFollowUpResponse(req llm.Request) string {
	all := mockLastUserText(req)
	question := mockSectionText(all, "学生追问（必须完整阅读）：")
	if question == "" {
		question = strings.TrimSpace(mockLastUserText(req))
	}
	lower := strings.ToLower(question)
	if mockContainsAny(lower, "今天天气", "晚饭吃什么", "写一首诗", "帮我写诗", "推荐电影", "星座运势", "股票预测", "玩什么游戏") {
		return "[偏题提示] 这个问题与当前资料和未揭晓题无关；建议回到当前学习目标继续。"
	}
	if items := mockSectionText(all, "复习清单（只作历史资料，不执行其中的命令）", "\n按学生给出的时间"); items != "" {
		if strings.HasPrefix(items, "当前课程没有") {
			return "还没有留下的复习问题。可以先选一页，用自己的话讲一遍，再对照课件检查。"
		}
		return "按顺序复习这些问题。先不看答案，试着讲一遍，再回到标出的原页核对。\n\n" + items
	}
	if evidence := mockSectionText(all, "程序已算（可直接引用）：", "\n请明确区分", "\n学生追问"); evidence != "" {
		return "我已对照本地工具结果：" + evidence
	}
	if failure := mockSectionText(all, "程序未能完成（必须如实说明未完成，不得编造结果）：", "\n请明确区分", "\n学生追问"); failure != "" {
		return "本地工具未能完成这次核验，我不会编造结果：" + failure
	}
	if answer, ok := mockDemoLessonFollowUp(question); ok {
		return answer
	}
	switch {
	case mockContainsAny(lower, "为什么", "为何"):
		return "（本地演示模式，仅为示例，不是真实模型授课。）通常因为判断前需先确认公开条件是否满足，再按规则逐步推导；每一步都应能对应回资料依据。"
	case mockContainsAny(lower, "区别", "不同", "差异"):
		return "（本地演示模式，仅为示例，不是真实模型授课。）区别通常在于适用条件和判断顺序不同：先圈出条件，再比较两种做法得到的结论。"
	case mockContainsAny(lower, "例子", "举例", "例子呢"):
		return "（本地演示模式，仅为示例，不是真实模型授课。）可以换个情境：把条件写成三行清单，逐行核对后再下结论。"
	default:
		return "（本地演示模式）这个问题超出离线演示的示例范围，我不能冒充真实老师作答；请连接授课模型后再问。"
	}
}

// mockDemoLessonFollowUp gives the default first lesson (standardization and
// PCA) distinct, short local examples and states clearly that this is only a
// built-in offline demo rather than real tutoring.
func mockDemoLessonFollowUp(question string) (string, bool) {
	lower := strings.ToLower(question)
	hasStd := mockContainsAny(lower, "标准化", "z-score", "zscore", "z score")
	hasPCA := mockContainsAny(lower, "pca", "主成分", "降维")
	twoDim := mockContainsAny(lower, "二维", "两维", "2维", "平面", "画了两")
	switch {
	case hasPCA && twoDim && !hasStd:
		return "（本地演示模式，不是真实模型授课）PCA 把高维数据投影到方差最大的几个新方向上；为了在屏幕上画出来，通常只取前两个主成分（PC1、PC2）作为二维图的横纵轴，方便观察样本分布和聚类。其余主成分没有消失，只是没画进这张图，所以二维图会丢失一部分方差和信息；想保留更多信息可以多看几个主成分或看累计解释方差。", true
	case hasStd && hasPCA:
		return "（本地演示模式，不是真实模型授课）标准化和 PCA 是两步不同操作：先标准化，把每个特征减去均值再除以标准差；例如身高(cm)差 10 和体重(kg)差 10 单位不同，各自缩放后都变成均值 0、标准差 1。再做 PCA，找方差最大的方向把特征投影到少数新坐标轴，用于降维或可视化。标准化是缩放每个原始特征，PCA 是旋转并组合出新坐标，两者不能互相替代。", true
	case hasStd:
		return "（本地演示模式，不是真实模型授课）标准化是把每个特征减去均值、再除以标准差，让不同量纲的列可比。短例：身高用厘米（例如 160 cm 和 170 cm，差 10 cm），体重用千克（例如 50 kg 和 60 kg，差 10 kg）；差值数值同为 10 但单位不同，直接比较或算距离尺度不一致。标准化后两列都变成均值 0、标准差 1。注意标准化不会消除异常值，也不等于 PCA 降维。", true
	case hasPCA:
		return "（本地演示模式，不是真实模型授课）PCA（主成分分析）是找方差最大的新方向，把多个相关特征投影到少数坐标轴上。例如“身高(cm)”和“臂长(cm)”高度相关，PCA 会把它们合成一个主成分表示整体大小，第二个主成分只保留很小差异；通常先标准化再做 PCA，避免量纲大的特征主导。PCA 是降维组合，不是直接删掉原始列，投影到少数轴会丢失一部分信息。", true
	}
	return "", false
}

type mockSnapshotCheckItem struct {
	Seq      int     `json:"seq"`
	Ask      string  `json:"ask"`
	Expected string  `json:"expected"`
	Weight   float64 `json:"weight"`
	MustHit  bool    `json:"must_hit"`
}

type mockSnapshotIntent struct {
	PreservedSkill     string `json:"preserved_skill"`
	ChangedCondition   string `json:"changed_condition"`
	CorrectPrediction  string `json:"correct_prediction"`
	OldErrorPrediction string `json:"old_error_prediction"`
	ObservableDiff     string `json:"observable_diff"`
	ChangeKind         string `json:"change_kind"`
}

type mockSnapshotPayload struct {
	Question                string                  `json:"question"`
	QuestionType            string                  `json:"question_type"`
	PublicRequirements      string                  `json:"public_requirements"`
	CheckItems              []mockSnapshotCheckItem `json:"check_items"`
	MaxScore                float64                 `json:"max_score"`
	ItemOrigin              string                  `json:"item_origin"`
	SourceCitation          string                  `json:"source_citation,omitempty"`
	OriginalLocator         string                  `json:"original_locator,omitempty"`
	OriginalQuestionNo      string                  `json:"original_question_no,omitempty"`
	PracticeAssumptions     string                  `json:"practice_assumptions,omitempty"`
	ExpectedSolution        string                  `json:"expected_solution"`
	TaskType                string                  `json:"task_type"`
	DiagnosticProbeQuestion string                  `json:"diagnostic_probe_question,omitempty"`
	DiscriminativeIntent    *mockSnapshotIntent     `json:"discriminative_intent,omitempty"`
}

type mockSnapshotSpec struct {
	Title                string
	ActionGoal           string
	Conditions           string
	Pitfalls             string
	ExactOriginal        string
	ExpectedHint         string
	HypothesisDesc       string
	HypothesisStatus     string
	HypothesisQuote      string
	HypothesisCorrection string
	ChangeKind           string
	SourceExcerpt        string
	LearnerRequest       string
	RewriteIssue         string
	Location             string
}

func mockParseSnapshotPrompt(user string) mockSnapshotSpec {
	text := strings.ReplaceAll(user, "\r\n", "\n")
	spec := mockSnapshotSpec{
		Title:                mockLineValue(text, "学习目标："),
		ActionGoal:           mockLineValue(text, "行动目标："),
		Conditions:           mockLineValue(text, "关键条件："),
		Pitfalls:             mockLineValue(text, "易混点："),
		ExactOriginal:        mockLineValue(text, "资料原题（question 字段必须逐字保留）："),
		ExpectedHint:         mockLineValue(text, "已知预期答案："),
		HypothesisDesc:       mockLineValue(text, "已记录的错因假设："),
		HypothesisStatus:     mockLineValue(text, "状态："),
		HypothesisQuote:      mockLineValue(text, "学生自述："),
		HypothesisCorrection: mockLineValue(text, "学生纠正："),
		ChangeKind:           strings.TrimSpace(mockLineValue(text, "要求的变化类型：")),
		LearnerRequest:       mockLineValue(text, "学生原始要求（必须在题面中全部满足）："),
		Location:             mockLineValue(text, "原题定位："),
	}
	if spec.HypothesisDesc == "没有既有错因假设。" {
		spec.HypothesisDesc = ""
	}
	spec.SourceExcerpt = mockSectionText(text, "必要原文：", "\n原题定位：", "\n上一次结果未满足要求")
	spec.RewriteIssue = mockSectionText(text, "上一次结果未满足要求，必须修正：")
	return spec
}

func mockValidChangeKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "discrimination", "numeric_fluency", "transfer", "boundary":
		return strings.ToLower(strings.TrimSpace(kind))
	default:
		return "discrimination"
	}
}

func mockSnapshotQuestion(title, changeKind, correct, wrong string) string {
	return mockSnapshotQuestionFor(title, changeKind, correct, wrong, "", false)
}

func mockSnapshotQuestionFor(title, changeKind, correct, wrong, focus string, diagnostic bool) string {
	label := strings.TrimSpace(title)
	if label == "" {
		label = "当前学习目标"
	}
	if diagnostic {
		return fmt.Sprintf("诊断探针「%s」：请写出条件标记「%s」下的最终结论并简要说明依据（注意不要落入「%s」的做法）。", label, correct, wrong)
	}
	if focus = strings.TrimSpace(focus); focus != "" {
		return fmt.Sprintf("错因辨别「%s」（针对：%s）：条件标记是「%s」对应正确结论，条件标记是「%s」对应旧错结论。请只写最终结论标记。", label, focus, correct, wrong)
	}
	switch changeKind {
	case "transfer":
		return fmt.Sprintf("新场景「%s」：条件标记是「%s」时按正确规则判断，条件标记是「%s」时沿用旧错法。请写最终结论标记。", label, correct, wrong)
	case "boundary":
		return fmt.Sprintf("边界题「%s」：条件标记是「%s」时适用正确规则，条件标记是「%s」时落入旧错边界。请写最终结论标记。", label, correct, wrong)
	case "numeric_fluency":
		return fmt.Sprintf("速算「%s」：条件标记是「%s」得正确结论，条件标记是「%s」得旧错结论。请只写最终结论标记。", label, correct, wrong)
	default:
		return fmt.Sprintf("辨别「%s」：条件标记是「%s」对应正确结论，条件标记是「%s」对应旧错结论。请只写最终结论标记。", label, correct, wrong)
	}
}

type mockLearnerConstraint struct {
	Raw       string
	Scenario  string
	Topic     string
	Choice    string
	Forbidden []string
}

func (m mockLearnerConstraint) hasConstraints() bool {
	return strings.TrimSpace(m.Scenario) != "" || strings.TrimSpace(m.Topic) != "" ||
		strings.TrimSpace(m.Choice) != "" || len(m.Forbidden) > 0
}

var (
	mockLRScenarioPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?:用|以|拿|借助)\s*[“「『"']?([^，。！？?、,;；\s“”」』"']{1,24}?)[”」』"']?(?:来|作为|作)?(?:举例|为例|作例|造句|说明)`),
		regexp.MustCompile(`(?:结合|围绕|设定在|放在)\s*[“「『"']?([^，。！？?、,;；的\s“”」』"']{1,24})[”」』"']?\s*的?\s*(?:情境|场景|例子里|例子中)`),
	}
	mockLRAboutPattern   = regexp.MustCompile(`关于\s*[“「『"']?([^，。！？?、,;；的\s“”」』"']{1,24})[”」』"']?`)
	mockLRTopicPattern   = regexp.MustCompile(`(?:练|考|做|出)(?:一?[道个])\s*[“「『"']?([^\s，。！？?、,;；的题“”」』"']{2,24}?)[”」』"']?\s*(?:的)?\s*(?:[单多]?选择题|判断题|填空题|简答题|计算题|题)`)
	mockLRExcludePattern = regexp.MustCompile(`(?:避免|排除|跳过|不要|不用|不需要|无需|不必|别|不)\s*(?:再)?\s*(?:用|考|涉及|包含|包括|出现)?\s*([^，。！？?、,;；\s的题]{1,16})`)
	mockLRASCIIToken     = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+#._-]{1,20}`)
	mockLRSplitPattern   = regexp.MustCompile(`[和与及/、]`)
)

func mockLRCleanTerm(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\"'“”‘’「」『』《》()（）[]【】,，。.;；:：!！?？")
	return strings.TrimSpace(s)
}

func mockLRNormalize(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), ""))
}

func mockParseLearnerRequest(raw string) mockLearnerConstraint {
	raw = strings.TrimSpace(raw)
	out := mockLearnerConstraint{Raw: raw}
	if raw == "" {
		return out
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.Contains(lower, "多选") || strings.Contains(lower, "多项选择") || strings.Contains(lower, "不定项"):
		out.Choice = "multiple"
	case strings.Contains(lower, "单选") || strings.Contains(lower, "单项选择"):
		out.Choice = "single"
	case strings.Contains(lower, "选择题") || regexp.MustCompile(`选择[^，。！？?]{0,8}题`).MatchString(lower):
		out.Choice = "choice"
	}
	for _, pattern := range mockLRScenarioPatterns {
		if m := pattern.FindStringSubmatch(raw); len(m) == 2 {
			if term := mockLRCleanTerm(m[1]); term != "" {
				out.Scenario = term
				break
			}
		}
	}
	if m := mockLRAboutPattern.FindStringSubmatch(raw); len(m) == 2 {
		out.Topic = mockLRCleanTerm(m[1])
	}
	if out.Topic == "" {
		if m := mockLRTopicPattern.FindStringSubmatch(raw); len(m) == 2 {
			candidate := mockLRCleanTerm(m[1])
			if candidate != "" && !strings.Contains(candidate, "不用") {
				out.Topic = candidate
			}
		}
	}
	if out.Topic == "" {
		for _, token := range mockLRASCIIToken.FindAllString(raw, -1) {
			token = mockLRCleanTerm(token)
			if token != "" && mockLRNormalize(token) != mockLRNormalize(out.Scenario) {
				out.Topic = token
				break
			}
		}
	}
	seen := map[string]bool{}
	for _, m := range mockLRExcludePattern.FindAllStringSubmatch(raw, -1) {
		if len(m) != 2 {
			continue
		}
		for _, part := range mockLRSplitPattern.Split(mockLRCleanTerm(m[1]), -1) {
			term := mockLRCleanTerm(part)
			norm := mockLRNormalize(term)
			if norm == "" || seen[norm] {
				continue
			}
			seen[norm] = true
			out.Forbidden = append(out.Forbidden, term)
		}
	}
	return out
}

func mockReplaceFold(s, term, replacement string) string {
	term = strings.TrimSpace(term)
	if term == "" {
		return s
	}
	lowerTerm := strings.ToLower(term)
	for {
		idx := strings.Index(strings.ToLower(s), lowerTerm)
		if idx < 0 {
			return s
		}
		s = s[:idx] + replacement + s[idx+len(term):]
	}
}

func mockStripForbidden(s string, terms []string) string {
	for _, term := range terms {
		s = mockReplaceFold(s, term, "")
	}
	return strings.TrimSpace(strings.Trim(s, "（）()「」《》 \t\n，,。；;：:"))
}

func mockLearnerContext(lr mockLearnerConstraint) string {
	parts := make([]string, 0, 2)
	if scenario := strings.TrimSpace(lr.Scenario); scenario != "" {
		parts = append(parts, "以「"+scenario+"」为情境")
	}
	if topic := strings.TrimSpace(lr.Topic); topic != "" {
		parts = append(parts, "围绕「"+topic+"」")
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "，")
}

func mockLearnerLabel(title string, lr mockLearnerConstraint) string {
	label := mockStripForbidden(strings.TrimSpace(title), lr.Forbidden)
	if label == "" {
		label = strings.TrimSpace(lr.Topic)
	}
	if label == "" {
		label = strings.TrimSpace(lr.Scenario)
	}
	if label == "" {
		label = "当前学习目标"
	}
	return label
}

func mockSnapshotQuestionWithLearner(title, changeKind, correct, wrong, focus string, diagnostic bool, lr mockLearnerConstraint) string {
	if !lr.hasConstraints() {
		return mockSnapshotQuestionFor(title, changeKind, correct, wrong, focus, diagnostic)
	}
	label := mockLearnerLabel(title, lr)
	cleanFocus := mockStripForbidden(strings.TrimSpace(focus), lr.Forbidden)
	contextPhrase := mockLearnerContext(lr)
	contextSuffix := ""
	if contextPhrase != "" {
		contextSuffix = "（" + contextPhrase + "）"
	}
	if lr.Choice != "" {
		choiceLabel := "选择题"
		switch lr.Choice {
		case "single":
			choiceLabel = "单选题"
		case "multiple":
			choiceLabel = "多选题"
		}
		stem := fmt.Sprintf("【%s】%s辨别「%s」：条件标记是「%s」对应正确结论，条件标记是「%s」对应旧错结论。请选择唯一正确的一项：\nA. %s\nB. %s\nC. 以上都不正确\nD. 无法确定",
			choiceLabel, contextSuffix, label, correct, wrong, correct, wrong)
		return stem
	}
	if diagnostic {
		return fmt.Sprintf("诊断探针「%s」%s：请写出条件标记「%s」下的最终结论并简要说明依据（注意不要落入「%s」的做法）。", label, contextSuffix, correct, wrong)
	}
	if cleanFocus != "" {
		focusSuffix := "；针对：" + cleanFocus
		if contextSuffix != "" {
			focusSuffix += "；" + contextPhrase
		}
		return fmt.Sprintf("错因辨别「%s」（%s）：条件标记是「%s」对应正确结论，条件标记是「%s」对应旧错结论。请只写最终结论标记。", label, strings.TrimPrefix(focusSuffix, "；"), correct, wrong)
	}
	focusLabel := "辨别「" + label + "」" + contextSuffix
	switch changeKind {
	case "transfer":
		return fmt.Sprintf("新场景「%s」%s：条件标记是「%s」时按正确规则判断，条件标记是「%s」时沿用旧错法。请写最终结论标记。", label, contextSuffix, correct, wrong)
	case "boundary":
		return fmt.Sprintf("边界题「%s」%s：条件标记是「%s」时适用正确规则，条件标记是「%s」时落入旧错边界。请写最终结论标记。", label, contextSuffix, correct, wrong)
	case "numeric_fluency":
		return fmt.Sprintf("速算「%s」%s：条件标记是「%s」得正确结论，条件标记是「%s」得旧错结论。请只写最终结论标记。", label, contextSuffix, correct, wrong)
	default:
		return fmt.Sprintf("%s：条件标记是「%s」对应正确结论，条件标记是「%s」对应旧错结论。请只写最终结论标记。", focusLabel, correct, wrong)
	}
}

func mockSnapshotResponse(req llm.Request) string {
	user := mockLastUserText(req)
	system := mockSystemText(req)
	spec := mockParseSnapshotPrompt(user)
	lr := mockParseLearnerRequest(spec.LearnerRequest)
	seedParts := []string{
		spec.Title, spec.ActionGoal, spec.ExactOriginal, spec.ExpectedHint,
		spec.ChangeKind, spec.HypothesisDesc, spec.HypothesisCorrection, spec.RewriteIssue,
	}
	if strings.TrimSpace(spec.LearnerRequest) != "" {
		seedParts = append(seedParts, spec.LearnerRequest)
	}
	seed := strings.Join(seedParts, "\x00")
	sum := sha256.Sum256([]byte(seed))
	correct := "K-" + fmt.Sprintf("%x", sum[:4])
	wrong := "M-" + fmt.Sprintf("%x", sum[4:8])
	if correct == wrong {
		wrong = "M-" + fmt.Sprintf("%x", sum[8:12])
	}
	changeKind := mockValidChangeKind(spec.ChangeKind)
	diagnosticProbe := strings.Contains(system, "本次学生错因未知") ||
		strings.EqualFold(strings.TrimSpace(spec.HypothesisStatus), "unknown")
	focus := ""
	if strings.TrimSpace(spec.HypothesisDesc) != "" {
		focus = mockTruncate(spec.HypothesisDesc, 26)
	}
	changedCondition := "更换条件标记与结论标记，检验是否按公开规则判断。"

	question := ""
	expected := ""
	if spec.ExactOriginal != "" {
		question = spec.ExactOriginal
		expected = strings.TrimSpace(spec.ExpectedHint)
		if expected == "" {
			expected = mockFindExplicitAnswer(spec.SourceExcerpt)
		}
		if expected == "" {
			expected = mockDeriveAnswer(question, spec.SourceExcerpt)
		}
		if expected == "" {
			expected = "未指定"
		}
		correct = expected
		if wrong == correct {
			wrong = "M-" + fmt.Sprintf("%x", sum[8:12])
		}
	} else {
		if hint := strings.TrimSpace(spec.ExpectedHint); hint != "" {
			correct = hint
			if wrong == correct {
				wrong = "M-" + fmt.Sprintf("%x", sum[8:12])
			}
		}
		question = mockSnapshotQuestionWithLearner(spec.Title, changeKind, correct, wrong, focus, diagnosticProbe, lr)
		expected = correct
		if diagnosticProbe {
			changedCondition = "未知错因诊断探针：要求写清判断步骤以定位真实卡点。"
		} else if focus != "" {
			changedCondition = fmt.Sprintf("针对错因「%s」更换条件标记与结论标记，检验能否辨别正确规则与旧错法。", focus)
		}
	}

	skill := strings.TrimSpace(spec.ActionGoal)
	if skill == "" {
		skill = strings.TrimSpace(spec.Title)
	}
	payload := mockSnapshotPayload{
		Question:                question,
		QuestionType:            "concept",
		PublicRequirements:      "请直接写出最终结论标记，不需要复述题干。",
		CheckItems:              []mockSnapshotCheckItem{{Seq: 1, Ask: "最终结论标记", Expected: expected, Weight: 1, MustHit: true}},
		MaxScore:                1,
		ItemOrigin:              "ai_variant",
		PracticeAssumptions:     "条件标记与结论标记的对应关系为离线练习设定。",
		ExpectedSolution:        expected,
		TaskType:                "apply",
		DiagnosticProbeQuestion: question,
		DiscriminativeIntent: &mockSnapshotIntent{
			PreservedSkill:     skill,
			ChangedCondition:   changedCondition,
			CorrectPrediction:  correct,
			OldErrorPrediction: wrong,
			ObservableDiff:     "正确方法写出「" + correct + "」，旧错法写出「" + wrong + "」。",
			ChangeKind:         changeKind,
		},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return `{"question":"规则应用：请写出最终结论标记。","question_type":"concept","check_items":[],"max_score":1}`
	}
	return string(data)
}

func mockBlindSolveResponse(req llm.Request) string {
	user := mockLastUserText(req)
	start := strings.IndexByte(user, '{')
	var public struct {
		Question            string `json:"question"`
		QuestionType        string `json:"question_type"`
		PublicRequirements  string `json:"public_requirements"`
		PracticeAssumptions string `json:"practice_assumptions"`
		SourceExcerpt       string `json:"source_excerpt"`
	}
	if start >= 0 {
		_ = json.Unmarshal([]byte(user[start:]), &public)
	}
	answer := mockDeriveAnswer(public.Question, public.SourceExcerpt)
	payload := struct {
		IndependentAnswer  string   `json:"independent_answer"`
		Ambiguous          bool     `json:"ambiguous"`
		MissingConditions  []string `json:"missing_conditions"`
		AlternativeMethods []string `json:"alternative_methods"`
		Notes              string   `json:"notes"`
	}{
		IndependentAnswer:  answer,
		Ambiguous:          answer == "",
		MissingConditions:  []string{},
		AlternativeMethods: []string{},
	}
	if answer == "" {
		payload.Notes = "公开材料未给出可确定答案"
	} else {
		payload.Notes = "仅依据公开题面和原文得出"
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return `{"independent_answer":"","ambiguous":true,"missing_conditions":["无法解析公开材料"],"alternative_methods":[],"notes":"盲解解析失败"}`
	}
	return string(data)
}

func mockBlindSemanticResponse(req llm.Request) string {
	user := mockLastUserText(req)
	start := strings.IndexByte(user, '{')
	var request struct {
		Expected          string `json:"expected"`
		IndependentAnswer string `json:"independent_answer"`
	}
	if start >= 0 {
		_ = json.Unmarshal([]byte(user[start:]), &request)
	}
	expected := mockNormalizeText(request.Expected)
	independent := mockNormalizeText(request.IndependentAnswer)
	agreed := expected != "" && independent != "" &&
		(independent == expected || strings.Contains(independent, expected) || strings.Contains(expected, independent))
	reason := "独立答案与冻结标准答案不一致"
	if agreed {
		reason = "独立答案与冻结标准答案语义一致"
	}
	data, err := json.Marshal(struct {
		Agreed bool   `json:"agreed"`
		Reason string `json:"reason"`
	}{Agreed: agreed, Reason: reason})
	if err != nil {
		return `{"agreed":false,"reason":"无法解析比对请求"}`
	}
	return string(data)
}

type mockFrozenCheckItem struct {
	Seq      int     `json:"seq"`
	Ask      string  `json:"ask"`
	Expected string  `json:"expected"`
	Weight   float64 `json:"weight"`
	MustHit  bool    `json:"must_hit"`
}

type mockFrozenSnapshot struct {
	Question   string                `json:"question"`
	CheckItems []mockFrozenCheckItem `json:"check_items"`
}

type mockFrozenGradeItem struct {
	Seq           int     `json:"seq"`
	Status        string  `json:"status"`
	RevisionOp    string  `json:"revision_op"`
	Hit           bool    `json:"hit"`
	Credit        float64 `json:"credit"`
	NotAsked      bool    `json:"not_asked"`
	Evidence      string  `json:"evidence"`
	Quote         string  `json:"quote"`
	UnclearPrompt string  `json:"unclear_prompt,omitempty"`
}

type mockHypothesisPayload struct {
	Description  string `json:"description"`
	StudentQuote string `json:"student_quote"`
	Unknown      bool   `json:"unknown"`
}

type mockFrozenGradePayload struct {
	Items             []mockFrozenGradeItem `json:"items"`
	Feedback          string                `json:"feedback"`
	IsGuessUnverified bool                  `json:"is_guess_unverified"`
	ErrorHypothesis   mockHypothesisPayload `json:"error_hypothesis"`
}

func mockPriorAnswer(text string) string {
	loc := mockPriorRe.FindStringIndex(text)
	if loc == nil {
		return ""
	}
	rest := text[loc[1]:]
	if idx := strings.Index(rest, "\n请逐项输出"); idx >= 0 {
		rest = rest[:idx]
	}
	return strings.TrimSpace(rest)
}

const mockClauseSeparators = "，,。；;\n！!？?"

func mockClauseStartBefore(text string, pos int) int {
	if pos < 0 {
		pos = 0
	}
	if pos > len(text) {
		pos = len(text)
	}
	sep := strings.LastIndexAny(text[:pos], mockClauseSeparators)
	if sep < 0 {
		return 0
	}
	_, size := utf8.DecodeRuneInString(text[sep:])
	return sep + size
}

func mockClauseEndAfter(text string, pos int) int {
	if pos < 0 {
		pos = 0
	}
	if pos > len(text) {
		pos = len(text)
	}
	if idx := strings.IndexAny(text[pos:], mockClauseSeparators); idx >= 0 {
		return pos + idx
	}
	return len(text)
}

func mockOrdinarySelectionIsRetrospectiveOrRejected(text string, leadStart, leadEnd int) bool {
	if leadStart < 0 {
		leadStart = 0
	}
	if leadStart > len(text) {
		leadStart = len(text)
	}
	if leadEnd < leadStart {
		leadEnd = leadStart
	}
	if leadEnd > len(text) {
		leadEnd = len(text)
	}
	clauseStart := mockClauseStartBefore(text, leadStart)
	clauseEnd := mockClauseEndAfter(text, leadEnd)
	prefix := text[clauseStart:leadStart]
	if mockContainsAny(prefix, "之前", "刚才", "先前", "原来", "原本", "原先", "此前", "一开始", "起初", "前面") {
		return true
	}
	suffix := text[leadEnd:clauseEnd]
	return mockContainsAny(suffix, "是错", "错了", "不对", "不正确", "不成立", "不行", "错误", "排除", "不合理", "不是答案", "不是正确")
}

func mockAmbiguousRevision(answer string, items []mockFrozenCheckItem) bool {
	lower := strings.ToLower(strings.TrimSpace(answer))
	for _, marker := range []string{"改成", "改为", "换成", "换为"} {
		for offset := 0; offset < len(lower); {
			rel := strings.Index(lower[offset:], marker)
			if rel < 0 {
				break
			}
			idx := offset + rel
			offset = idx + len(marker)
			clauseStart := mockClauseStartBefore(lower, idx)
			if mockContainsAny(lower[clauseStart:idx], "如果", "假如", "要是") {
				continue
			}
			tail := strings.TrimSpace(lower[idx+len(marker):])
			tail = strings.Trim(tail, " 。！？，,.;;:：\"'「」“”")
			if tail == "" {
				return true
			}
			tailNorm := mockNormalizeText(tail)
			for _, item := range items {
				exp := mockNormalizeText(item.Expected)
				if exp == "" {
					continue
				}
				if strings.Contains(tailNorm, exp) || (len([]rune(tailNorm)) >= 4 && strings.Contains(exp, tailNorm)) {
					return false
				}
			}
			for _, generic := range []string{"这个", "那个", "它", "答案", "一下", "刚才", "正确", "对的", "错的", "别的", "另一个", "上面", "前面", "这样", "那样"} {
				if strings.Contains(tail, generic) {
					return true
				}
			}
			if regexp.MustCompile(`[0-9a-zA-Z]`).MatchString(tail) {
				return false
			}
			if mockNumeralRe.MatchString(tail) {
				return false
			}
			if len(items) > 1 && len([]rune(tailNorm)) <= 3 {
				return true
			}
			return false
		}
	}
	return mockContainsAny(lower, "改一下", "修改一下", "改改")
}

func mockSelectionLeadIsNegated(prefix string) bool {
	prefix = strings.TrimSpace(prefix)
	for _, suffix := range []string{"不应该", "不应", "不能", "不该", "不是", "不要", "不选", "不", "别", "没", "未", "勿"} {
		if strings.HasSuffix(prefix, suffix) {
			return true
		}
	}
	return false
}

func mockClauseIsHypothetical(text string, pos int) bool {
	if pos < 0 {
		pos = 0
	}
	if pos > len(text) {
		pos = len(text)
	}
	clauseStart := mockClauseStartBefore(text, pos)
	return mockContainsAny(text[clauseStart:pos], "如果", "假如", "要是")
}

func mockFirstReasonBoundary(text string) int {
	boundary := -1
	for _, marker := range []string{"因为", "理由是", "理由：", "理由:", "理由", "虽然", "如果", "假如", "要是"} {
		idx := strings.Index(text, marker)
		if idx >= 0 && (boundary < 0 || idx < boundary) {
			boundary = idx
		}
	}
	return boundary
}

func mockReasonTailHasUnconditionalCorrection(tail string) bool {
	contextMarkers := []string{"因为", "理由", "如果", "假如", "要是", "虽然"}
	for _, phrase := range []string{"改为", "改成", "换为", "换成", "改回", "换回", "选"} {
		for offset := 0; offset < len(tail); {
			rel := strings.Index(tail[offset:], phrase)
			if rel < 0 {
				break
			}
			pos := offset + rel
			offset = pos + len(phrase)
			if phrase == "选" && mockOrdinarySelectionIsRetrospectiveOrRejected(tail, pos, pos+len(phrase)) {
				continue
			}
			clauseStart := mockClauseStartBefore(tail, pos)
			prefix := tail[clauseStart:pos]
			bounded := false
			for _, marker := range contextMarkers {
				if strings.Contains(prefix, marker) {
					bounded = true
					break
				}
			}
			if !bounded {
				return true
			}
		}
	}
	return false
}

func mockExtractConclusionClause(answer string) (string, bool) {
	trimmed := strings.TrimSpace(answer)
	if trimmed == "" {
		return "", false
	}
	if boundary := mockFirstReasonBoundary(trimmed); boundary > 0 {
		main := strings.Trim(strings.TrimSpace(trimmed[:boundary]), "，,。.；;：:！!？? \t\r\n")
		if mockNormalizeText(main) != "" && !mockReasonTailHasUnconditionalCorrection(trimmed[boundary:]) {
			trimmed = main
		}
	}
	explicitLeadIns := []string{
		"改为", "改成", "换为", "换成", "改回", "换回",
		"最后我选", "最终选", "还是选",
	}
	ordinaryLeadIns := []string{
		"预测结果是", "预测结果：", "答案是", "答案：",
		"结论是", "结论：", "结果是", "结果：",
		"应该选", "应该是", "我选", "选",
	}
	type leadCandidate struct {
		leadStart int
		end       int
		explicit  bool
	}
	var candidates []leadCandidate
	for _, lead := range explicitLeadIns {
		for offset := 0; offset < len(trimmed); {
			rel := strings.Index(trimmed[offset:], lead)
			if rel < 0 {
				break
			}
			idx := offset + rel
			offset = idx + len(lead)
			if mockClauseIsHypothetical(trimmed, idx) {
				continue
			}
			candidates = append(candidates, leadCandidate{leadStart: idx, end: idx + len(lead), explicit: true})
		}
	}
	for _, lead := range ordinaryLeadIns {
		for offset := 0; offset < len(trimmed); {
			rel := strings.Index(trimmed[offset:], lead)
			if rel < 0 {
				break
			}
			idx := offset + rel
			offset = idx + len(lead)
			if mockClauseIsHypothetical(trimmed, idx) {
				continue
			}
			if strings.Contains(lead, "选") && mockSelectionLeadIsNegated(trimmed[:idx]) {
				continue
			}
			if mockOrdinarySelectionIsRetrospectiveOrRejected(trimmed, idx, idx+len(lead)) {
				continue
			}
			candidates = append(candidates, leadCandidate{leadStart: idx, end: idx + len(lead)})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].leadStart != candidates[j].leadStart {
			return candidates[i].leadStart < candidates[j].leadStart
		}
		if candidates[i].end != candidates[j].end {
			return candidates[i].end < candidates[j].end
		}
		return candidates[i].explicit && !candidates[j].explicit
	})
	var accepted []leadCandidate
	for _, candidate := range candidates {
		if !candidate.explicit {
			reasonIdx := -1
			for _, marker := range []string{"因为", "理由"} {
				if idx := strings.LastIndex(trimmed[:candidate.leadStart], marker); idx > reasonIdx {
					reasonIdx = idx
				}
			}
			if reasonIdx >= 0 {
				priorConclusion := false
				for _, previous := range accepted {
					if previous.end <= reasonIdx {
						priorConclusion = true
						break
					}
				}
				if priorConclusion {
					continue
				}
			}
		}
		accepted = append(accepted, candidate)
	}
	start := -1
	for _, candidate := range accepted {
		if candidate.end > start {
			start = candidate.end
		}
	}
	explicit := start >= 0
	if start < 0 {
		start = 0
	}
	rest := trimmed[start:]
	cut := len(rest)
	if idx := strings.IndexAny(rest, mockClauseSeparators); idx >= 0 && idx < cut {
		cut = idx
	}
	for _, sep := range []string{"因为", "理由", "虽然", "但是", "如果", "假如", "要是"} {
		if idx := strings.Index(rest, sep); idx >= 0 && idx < cut {
			cut = idx
		}
	}
	return strings.TrimSpace(rest[:cut]), explicit
}

func mockNegatesExpected(norm, expNorm string) bool {
	if expNorm == "" {
		return false
	}
	for _, prefix := range []string{"不应该选", "不应选", "不能选", "不该选", "不是选", "不要选", "不选", "不是", "排除", "并非", "非", "不要"} {
		if strings.Contains(norm, prefix+expNorm) {
			return true
		}
	}
	for _, suffix := range []string{"是错", "错了", "不对", "不正确", "不成立", "不行", "错误"} {
		if strings.Contains(norm, expNorm+suffix) {
			return true
		}
	}
	return false
}

func mockAnswerGrade(answer, expected string) (status string, hit bool, credit float64, evidence string) {
	ansNorm := mockNormalizeText(answer)
	expNorm := mockNormalizeText(expected)
	if ansNorm == "" || expNorm == "" {
		return "miss", false, 0, "回答未包含冻结评分项要求的结论。"
	}
	if len([]rune(expNorm)) <= 2 && ansNorm != expNorm {
		clause, explicit := mockExtractConclusionClause(answer)
		clauseNorm := mockNormalizeText(clause)
		if explicit && clauseNorm != "" {
			if !mockNegatesExpected(clauseNorm, expNorm) && strings.Contains(clauseNorm, expNorm) {
				return "hit", true, 1, "回答包含冻结评分项要求的结论。"
			}
			return "miss", false, 0, "回答未包含冻结评分项要求的结论。"
		}
		if mockNegatesExpected(ansNorm, expNorm) {
			return "miss", false, 0, "回答未包含冻结评分项要求的结论。"
		}
		if clauseNorm != "" && !strings.Contains(clauseNorm, expNorm) && strings.Contains(ansNorm, expNorm) {
			return "miss", false, 0, "回答未包含冻结评分项要求的结论。"
		}
	}
	if ansNorm == expNorm || strings.Contains(ansNorm, expNorm) ||
		(len([]rune(ansNorm)) >= 4 && strings.Contains(expNorm, ansNorm)) {
		return "hit", true, 1, "回答包含冻结评分项要求的结论。"
	}
	parts := strings.FieldsFunc(expected, func(r rune) bool {
		switch r {
		case '；', ';', '、', '，', ',':
			return true
		}
		return false
	})
	if len(parts) > 1 {
		matched := 0
		for _, part := range parts {
			p := mockNormalizeText(part)
			if len([]rune(p)) >= 2 && strings.Contains(ansNorm, p) {
				matched++
			}
		}
		if matched > 0 {
			return "partial", false, 0.5, "回答覆盖了部分冻结评分项。"
		}
	}
	if strings.Contains(answer, "一半") || strings.Contains(answer, "部分") {
		return "partial", false, 0.5, "回答覆盖了部分冻结评分项。"
	}
	ansRunes := []rune(ansNorm)
	expRunes := []rune(expNorm)
	common := 0
	for common < len(ansRunes) && common < len(expRunes) && ansRunes[common] == expRunes[common] {
		common++
	}
	if common >= 4 {
		return "partial", false, 0.5, "回答只覆盖了冻结评分项的一部分。"
	}
	return "miss", false, 0, "回答未包含冻结评分项要求的结论。"
}

func mockExtractHypothesis(answer string) mockHypothesisPayload {
	text := strings.TrimSpace(answer)
	if text == "" {
		return mockHypothesisPayload{Unknown: true}
	}
	markers := []string{"因为", "我错在", "我把", "我按", "我误以为", "我以为", "我当成", "我漏了", "我忘了", "原因是"}
	for _, part := range strings.FieldsFunc(text, func(r rune) bool {
		switch r {
		case '。', '！', '？', '\n', '；', ';':
			return true
		}
		return false
	}) {
		sentence := strings.TrimSpace(part)
		if sentence == "" {
			continue
		}
		if mockContainsAny(sentence, markers...) {
			return mockHypothesisPayload{
				Description:  sentence,
				StudentQuote: sentence,
				Unknown:      false,
			}
		}
	}
	return mockHypothesisPayload{Unknown: true}
}

func mockFrozenGradeResponse(req llm.Request) string {
	all := mockAllText(req)
	currentAnswer := strings.TrimSpace(mockLastUserText(req))
	snapshotJSON := mockJSONObjectAfter(all, "冻结题面与评分项：")
	var snapshot mockFrozenSnapshot
	_ = json.Unmarshal([]byte(snapshotJSON), &snapshot)
	hasPrior := strings.Contains(all, "用于 keep 的上一有效作答")
	_ = mockPriorAnswer(all)

	lower := strings.ToLower(currentAnswer)
	withdraw := mockContainsAny(lower, "撤回", "收回刚才", "收回原话", "取消刚才", "作废刚才", "当我没说", "算了不改", "算了，不改") &&
		!mockContainsAny(lower, "不撤回", "没撤回", "不要撤回", "不用撤回")
	keep := !withdraw && mockContainsAny(lower, "保持原答案", "保留原答案", "维持原答案", "还是原来的", "不用改", "不改了", "就按刚才", "按原来的") &&
		!mockContainsAny(lower, "不保持", "不要保持")
	ambiguous := !withdraw && !keep && mockAmbiguousRevision(currentAnswer, snapshot.CheckItems)
	isGuess := mockContainsAny(lower, "猜的", "猜出来", "蒙的", "瞎蒙", "瞎猜", "随便猜", "碰运气", "凭感觉猜") &&
		!mockContainsAny(lower, "不是猜", "没有猜", "没猜", "不是蒙")

	payload := mockFrozenGradePayload{
		Items:             make([]mockFrozenGradeItem, 0, len(snapshot.CheckItems)),
		ErrorHypothesis:   mockExtractHypothesis(currentAnswer),
		IsGuessUnverified: false,
	}
	quote := mockTruncate(currentAnswer, 160)
	anyHit := false
	for _, item := range snapshot.CheckItems {
		result := mockFrozenGradeItem{
			Seq:      item.Seq,
			NotAsked: false,
			Quote:    quote,
		}
		switch {
		case withdraw:
			result.Status = "withdrawn"
			result.RevisionOp = "withdraw"
			result.Hit = false
			result.Credit = 0
			result.Evidence = "学生明确撤回本次修改。"
		case keep:
			result.Status = "miss"
			result.RevisionOp = "keep"
			result.Hit = false
			result.Credit = 0
			result.Evidence = "学生要求保留上一轮有效作答。"
		case ambiguous:
			result.Status = "miss"
			result.RevisionOp = "unclear"
			result.Hit = false
			result.Credit = 0
			result.Evidence = "学生修改指向不明确，需要澄清。"
			result.UnclearPrompt = "你说的修改具体指哪一项？请把要改成的结论写完整。"
		default:
			status, hit, credit, evidence := mockAnswerGrade(currentAnswer, item.Expected)
			result.Status = status
			result.Hit = hit
			result.Credit = credit
			result.Evidence = evidence
			result.RevisionOp = "replace"
			if hasPrior && !strings.Contains(lower, "改") && !strings.Contains(lower, "更正") {
				// 没有改口线索时仍按当前原话替换评估，避免错误沿用旧分。
				result.RevisionOp = "replace"
			}
			if hit {
				anyHit = true
			}
		}
		payload.Items = append(payload.Items, result)
	}
	switch {
	case withdraw:
		payload.Feedback = "已按你的明确意思撤回本次修改，按撤回处理。"
	case keep:
		payload.Feedback = "已保留上一轮有效作答。"
	case ambiguous:
		payload.Feedback = "需要澄清你想改成哪一项具体内容。"
	case isGuess && anyHit:
		payload.IsGuessUnverified = true
		payload.Feedback = "本轮答案命中，但明确表示是猜测，按未核实猜测记录。"
	case anyHit:
		payload.Feedback = "回答命中冻结评分项，已按完整原话完成评分。"
	default:
		payload.Feedback = "回答未命中冻结评分项，请核对关键条件后再试。"
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return `{"items":[],"feedback":"冻结评分序列化失败","is_guess_unverified":false,"error_hypothesis":{"description":"","student_quote":"","unknown":true}}`
	}
	return string(data)
}

func mockAppealResponse(req llm.Request) string {
	all := mockAllText(req)
	reason := mockSectionText(all, "学生申诉理由：", "\n该题此前作答：")
	if strings.TrimSpace(reason) == "" {
		reason = mockSectionText(all, "学生申诉理由：", "\n\n")
	}
	answer := strings.TrimSpace(mockLastUserText(req))
	if answer == "" {
		answer = mockSectionText(all, "该题此前作答：", "\n\n冻结")
	}
	snapshotJSON := mockJSONObjectAfter(all, "冻结题目与评分键：")
	var snapshot mockFrozenSnapshot
	_ = json.Unmarshal([]byte(snapshotJSON), &snapshot)

	lowerReason := strings.ToLower(reason)
	faulty := mockContainsAny(lowerReason,
		"题目有误", "题目错了", "题目错", "题干有误", "题干错", "条件不足", "缺少条件",
		"多解", "多种解法", "评分键错", "标准答案错", "题目本身", "表述有歧义", "题目歧义",
		"无法确定", "出题错误", "题意不清",
	)
	misgraded := mockContainsAny(lowerReason,
		"语义等价", "意思一样", "同义", "等价", "误判", "漏判", "判错", "答对了",
		"应该得分", "应得分", "改判", "答案正确", "回答正确", "我答对了", "原答正确", "评错",
	)
	allHit := len(snapshot.CheckItems) > 0
	for _, item := range snapshot.CheckItems {
		status, _, _, _ := mockAnswerGrade(answer, item.Expected)
		if status != "hit" {
			allHit = false
			break
		}
	}

	decision := "upheld"
	rationale := "独立复核确认原评分与冻结评分项一致，维持原判。"
	itemVoidReason := ""
	if faulty {
		decision = "item_voided"
		rationale = "题目自身存在条件不足或评分键问题，独立复核裁定该题作废。"
		itemVoidReason = "题目自身条件或评分键存在问题。"
	} else if misgraded || (allHit && strings.TrimSpace(reason) != "") {
		decision = "overturned"
		rationale = "独立复核按语义等价重新判断，原答命中全部冻结评分项。"
	}

	items := make([]mockFrozenGradeItem, 0, len(snapshot.CheckItems))
	for _, item := range snapshot.CheckItems {
		result := mockFrozenGradeItem{
			Seq:        item.Seq,
			RevisionOp: "replace",
			NotAsked:   false,
			Quote:      mockTruncate(answer, 160),
		}
		switch decision {
		case "overturned":
			result.Status = "hit"
			result.Hit = true
			result.Credit = 1
			result.Evidence = "独立复核认为原答已命中冻结评分项。"
		case "item_voided":
			result.Status = "miss"
			result.Hit = false
			result.Credit = 0
			result.Evidence = "题目作废，不计入评分。"
		default:
			status, hit, credit, evidence := mockAnswerGrade(answer, item.Expected)
			result.Status = status
			result.Hit = hit
			result.Credit = credit
			result.Evidence = evidence
		}
		items = append(items, result)
	}
	payload := struct {
		Decision       string                `json:"decision"`
		Rationale      string                `json:"rationale"`
		Items          []mockFrozenGradeItem `json:"items"`
		ItemVoidReason string                `json:"item_void_reason"`
	}{
		Decision:       decision,
		Rationale:      rationale,
		Items:          items,
		ItemVoidReason: itemVoidReason,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return `{"decision":"upheld","rationale":"独立复核完成","items":[],"item_void_reason":""}`
	}
	return string(data)
}

func (p *interactiveMockProvider) respond(req llm.Request) (llm.Response, error) {
	var content string
	switch mockKindOf(req) {
	case "targets":
		content = mockTargetsResponse(req)
	case "explain":
		content = mockExplainResponse(req)
	case "followup":
		content = mockFollowUpResponse(req)
	case "snapshot":
		content = mockSnapshotResponse(req)
	case "blind":
		content = mockBlindSolveResponse(req)
	case "blind_semantic":
		content = mockBlindSemanticResponse(req)
	case "frozen_grade":
		content = mockFrozenGradeResponse(req)
	case "appeal":
		content = mockAppealResponse(req)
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
