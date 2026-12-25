package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

const imageLocator = "图片素材"

// Extractor 基于模型供应商从导入资料中抽取考点、Rubric 与速查卡。
type Extractor struct {
	provider llm.Provider
}

// NewExtractor 创建抽取器。
func NewExtractor(provider llm.Provider) *Extractor {
	return &Extractor{provider: provider}
}

type rawExtraction struct {
	Intro           json.RawMessage `json:"intro"`
	Subject         string          `json:"subject"`
	KnowledgePoints []rawPoint      `json:"knowledge_points"`
	QuickRefCards   []rawQuickRef   `json:"quickref_cards"`
}
type rawPoint struct {
	Title         string      `json:"title"`
	Summary       string      `json:"summary"`
	ChunkSeq      int         `json:"chunk_seq"`
	SourceLocator string      `json:"source_locator"`
	Rubric        []rawRubric `json:"rubric"`
}
type rawRubric struct {
	Criterion string  `json:"criterion"`
	Weight    float64 `json:"weight"`
	MustHit   bool    `json:"must_hit"`
}
type rawQuickRef struct {
	Title       string `json:"title"`
	KPTitle     string `json:"kp_title"`
	Summary     string `json:"summary"`
	Pitfalls    string `json:"pitfalls"`
	Comparisons string `json:"comparisons"`
	Locator     string `json:"locator"`
}

func (e *Extractor) validateInput(in *ingest.Result) error {
	if e == nil || e.provider == nil {
		return errors.New("知识抽取器未配置模型供应商 provider")
	}
	if in == nil {
		return errors.New("资料导入结果不能为空")
	}
	if len(in.Chunks) == 0 && in.Image == nil {
		return errors.New("资料既无文本切片也无图片，无法抽取考点")
	}
	if in.Image != nil && !e.provider.Capabilities().Vision {
		return llm.ErrVisionNotSupported
	}
	return nil
}

// Extract 调用模型抽取考点，并在 Go 侧强制执行溯源与 Rubric 不变量。
func (e *Extractor) Extract(ctx context.Context, in *ingest.Result, opts ExtractOptions) (*ExtractionResult, error) {
	if err := e.validateInput(in); err != nil {
		return nil, err
	}
	// Chinese slide decks include repeated page headers and multibyte text.
	// Keep a bounded PDF budget while preserving any explicit caller limit.
	if opts.MaxPromptBytes <= 0 && in.Source.SourceType == ingest.TypePDF {
		opts.MaxPromptBytes = 32 * 1024
	}
	opts = opts.normalized()
	warnings := make([]string, 0, len(in.Warnings))
	warnings = append(warnings, in.Warnings...)

	chunks := sortedChunks(in.Chunks)
	chunkText, truncated := formatChunksForPrompt(chunks, opts.MaxPromptBytes)
	if truncated {
		warnings = append(warnings, fmt.Sprintf("原文内容超过 %d 字节上限，已按 UTF-8 安全截断", opts.MaxPromptBytes))
	}

	systemPrompt := buildSystemPrompt(opts)
	userPrompt := buildUserPrompt(in, chunkText, opts)
	var messages []llm.Message
	if in.Image != nil {
		messages = []llm.Message{
			llm.SystemMessage(systemPrompt),
			llm.UserMultimodalMessage(llm.TextPart(userPrompt), llm.ImageBytesPart(in.Image.Data, in.Image.MIME)),
		}
	} else {
		messages = []llm.Message{llm.SystemMessage(systemPrompt), llm.UserMessage(userPrompt)}
	}
	temp := 0.2
	resp, err := e.provider.Chat(ctx, llm.Request{
		Messages:       messages,
		Temperature:    &temp,
		ResponseFormat: &llm.ResponseFormat{Type: "json_object"},
	})
	if err != nil {
		if errors.Is(err, llm.ErrVisionNotSupported) {
			return nil, err
		}
		return nil, fmt.Errorf("模型抽取考点失败: %w", err)
	}

	raw, err := parseExtraction(resp.Content)
	if err != nil {
		return nil, err
	}
	if len(raw.KnowledgePoints) == 0 {
		return nil, errors.New("模型返回结果中没有知识考点（knowledge_points 为空）")
	}

	subject := resolveSubject(opts.SubjectHint, raw.Subject, in.Source.Subject)
	points := buildPoints(in, raw.KnowledgePoints, subject, chunks, opts, &warnings)
	cards, cardIdx := buildQuickRefCards(in, raw.QuickRefCards, points, subject, chunks, opts, &warnings)
	if opts.Grounder != nil && shouldGroundQuickRef(opts.WebGroundingMode) {
		groundQuickRefCards(ctx, opts.Grounder, cards, subject, &warnings)
	}

	src := in.Source
	src.Subject = subject
	var intro LessonIntro
	if err := json.Unmarshal(raw.Intro, &intro); err != nil {
		intro = LessonIntro{}
	}
	return &ExtractionResult{
		Intro:         intro,
		Subject:       subject,
		Source:        src,
		Points:        points,
		QuickRefCards: cards,
		RawResponse:   resp.Content,
		Warnings:      warnings,
		quickRefKPIdx: cardIdx,
	}, nil
}

// ExtractAndSave 保存资料、切片、考点、Rubric 与速查卡，并回填真实 ID。
func (e *Extractor) ExtractAndSave(ctx context.Context, store *memory.Store, in *ingest.Result, opts ExtractOptions) (*ExtractionResult, error) {
	if err := e.validateInput(in); err != nil {
		return nil, err
	}
	if store == nil {
		return nil, errors.New("记忆库 store 不能为空")
	}
	src := in.Source
	if strings.TrimSpace(src.Subject) == "" && strings.TrimSpace(opts.SubjectHint) != "" {
		src.Subject = strings.TrimSpace(opts.SubjectHint)
	}
	// Allocate chunk IDs before asking the model. On a timeout or invalid
	// response, leave both new and previously imported lessons untouched.
	work := *in
	work.Source = src
	work.Chunks = assignChunkIDs(prepareChunksForSource(in.Chunks, src.ID))
	result, err := e.Extract(ctx, &work, opts)
	if err != nil {
		return nil, err
	}
	src.Subject = result.Subject
	savedSrc, err := store.SaveSource(src)
	if err != nil {
		return nil, fmt.Errorf("保存资料失败: %w", err)
	}
	if len(work.Chunks) > 0 {
		if err := store.SaveChunks(savedSrc.ID, work.Chunks); err != nil {
			return nil, fmt.Errorf("保存切片失败: %w", err)
		}
	}
	result.Source = savedSrc

	for i := range result.Points {
		kp := result.Points[i].Point
		kp.SourceID = savedSrc.ID
		kp.Subject = result.Subject
		kp.Status = memory.StatusUntested
		kp.Enabled = true
		savedKP, err := store.SaveKnowledgePoint(kp)
		if err != nil {
			return nil, fmt.Errorf("保存知识点失败: %w", err)
		}
		rubrics := result.Points[i].Rubrics
		for j := range rubrics {
			rubrics[j].KPID = savedKP.ID
		}
		if err := store.ReplaceRubricItems(savedKP.ID, rubrics); err != nil {
			return nil, fmt.Errorf("保存评分要点失败: %w", err)
		}
		savedRubrics, err := store.ListRubricItems(savedKP.ID)
		if err != nil {
			return nil, fmt.Errorf("读取已保存评分要点失败: %w", err)
		}
		result.Points[i].Point = savedKP
		result.Points[i].Rubrics = savedRubrics
	}

	for i := range result.QuickRefCards {
		card := result.QuickRefCards[i]
		card.SourceID = savedSrc.ID
		card.Subject = result.Subject
		if card.KPID == "" && i < len(result.quickRefKPIdx) {
			idx := result.quickRefKPIdx[i]
			if idx >= 0 && idx < len(result.Points) {
				card.KPID = result.Points[idx].Point.ID
			}
		}
		if card.KPID == "" {
			if idx := matchPointIndex(result.Points, card.Title); idx >= 0 {
				card.KPID = result.Points[idx].Point.ID
			}
		}
		if len(card.Citations) == 0 {
			card.Citations = []memory.Citation{{SourceID: savedSrc.ID, Label: savedSrc.Title}}
		}
		for j := range card.Citations {
			// 仅回填本地原文引用；外部网页引用保留 URL 与空 SourceID。
			if strings.TrimSpace(card.Citations[j].URL) != "" {
				continue
			}
			card.Citations[j].SourceID = savedSrc.ID
			if card.Citations[j].Label == "" {
				card.Citations[j].Label = savedSrc.Title
			}
		}
		savedCard, err := store.SaveQuickRefCard(card)
		if err != nil {
			return nil, fmt.Errorf("保存速查卡失败: %w", err)
		}
		result.QuickRefCards[i] = savedCard
	}
	return result, nil
}

func sortedChunks(chunks []memory.Chunk) []memory.Chunk {
	out := make([]memory.Chunk, len(chunks))
	copy(out, chunks)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out
}

// shouldGroundQuickRef 判断是否应为速查卡触发联网查证。
// 默认（"" / "auto"）不自动外搜：短讲义、图片等普通导入都只使用本地资料；
// 仅显式 "always" 才触发外部搜索，保留内核显式搜索语义。
func shouldGroundQuickRef(mode string) bool {
	return strings.ToLower(strings.TrimSpace(mode)) == "always"
}

const maxGroundedQuickRefCards = 3

// groundQuickRefCards 为前 maxGroundedQuickRefCards 张速查卡按需联网查证并追加网页引用。
func groundQuickRefCards(ctx context.Context, g *grounding.Grounder, cards []memory.QuickRefCard, subject string, warnings *[]string) {
	seenWarn := map[string]bool{}
	limit := len(cards)
	if limit > maxGroundedQuickRefCards {
		limit = maxGroundedQuickRefCards
	}
	for i := 0; i < limit; i++ {
		query := strings.TrimSpace(cards[i].Title + " " + subject)
		if query == "" {
			continue
		}
		outcome := g.Ground(ctx, query)
		for _, w := range outcome.Warnings {
			w = strings.TrimSpace(w)
			if w == "" || seenWarn[w] {
				continue
			}
			seenWarn[w] = true
			*warnings = append(*warnings, w)
		}
		seenURL := map[string]bool{}
		for _, c := range cards[i].Citations {
			if u := strings.TrimSpace(c.URL); u != "" {
				seenURL[u] = true
			}
		}
		for _, c := range outcome.Citations {
			url := strings.TrimSpace(c.URL)
			if url == "" || seenURL[url] {
				continue
			}
			seenURL[url] = true
			cards[i].Citations = append(cards[i].Citations, memory.Citation{
				Label:    c.Label,
				URL:      url,
				Locator:  "联网参考",
				SourceID: "",
			})
		}
	}
}

func effectiveSeq(ch memory.Chunk, idx int) int {
	if ch.Seq > 0 {
		return ch.Seq
	}
	return idx + 1
}

func formatChunksForPrompt(chunks []memory.Chunk, maxBytes int) (string, bool) {
	var b strings.Builder
	for i, ch := range chunks {
		fmt.Fprintf(&b, "[seq=%d | %s | %s]\n%s\n\n", effectiveSeq(ch, i), ch.Heading, FormatChunkLocator(ch), ch.Content)
	}
	return truncateUTF8(b.String(), maxBytes)
}

func truncateUTF8(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	if maxBytes <= 0 {
		return "", true
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

func buildSystemPrompt(opts ExtractOptions) string {
	prompt := `你是一名严谨的学科教研专家与知识抽取助手。请根据用户提供的学习资料抽取核心考点、隐藏评分要点（rubric）与精简易懂的速查卡。
只输出一个合法 JSON 对象，不要输出 Markdown 代码块或额外解释。JSON 结构如下：
{"subject":"自动归类的学科名称","intro":{"overview":"这份资料要解决的具体问题及几个主题之间的联系","start_title":"从下方考点标题中原样选一个适合入门的起点","reason":"从这个起点入手的理由"},"knowledge_points":[{"title":"考点标题","summary":"考点简明解释","chunk_seq":1,"source_locator":"原文定位（如 第 3 页 / L10-L20 / 章节标题）","rubric":[{"criterion":"评分要点","weight":1.0,"must_hit":true}]}],"quickref_cards":[{"title":"速查卡标题","kp_title":"对应考点标题","summary":"一眼能懂的要点","pitfalls":"易错点","comparisons":"易混对比","locator":"原文定位"}]}
要求：
1. 考点聚焦真正值得理解和考查的核心概念、原理机制、关键对比或里程碑事件；不要把目录页、页码、章节编号或零碎边角信息拆成考点。
2. 每个考点必须给出 ` + fmt.Sprintf("%d–%d", opts.MinRubricPerPoint, opts.MaxRubricPerPoint) + ` 条 rubric，至少 1 条 must_hit=true，weight 为数字。每条 rubric 只对应 1 个清晰、单一、语义可验证的理解要点，不要把三四个孤立事实硬塞进一条必答项；且必须 100% 来自原文切片中明确出现的内容，严禁编造或脑补原文未提及的年份、人名、事件或细节。绝不把「标注页码/出处」写进 rubric。
3. 考点数量不超过 ` + fmt.Sprintf("%d", opts.MaxPoints) + ` 个；chunk_seq 必须来自资料中的 [seq=...] 标头，source_locator 尽量引用原文定位。
4. 速查卡要精简易懂，每张卡通过 kp_title 关联一个考点标题。
5. 若资料为图片，请结合图片内容抽取。
6. intro 用学生听得懂的话，overview 只用一两句话说明任务、材料或例子和方法之间的关系，限 90 字。reason 用一句话说明这个起点对理解后续内容有什么帮助，限 45 字。不要编造页码、时长、实验结果或透露练习答案。依据不足时留空。`
	if spec := strings.TrimSpace(opts.AgentSpec); spec != "" {
		prompt += "\n\n额外行为规范：\n" + spec
	}
	return prompt
}

func buildUserPrompt(in *ingest.Result, chunkText string, opts ExtractOptions) string {
	var b strings.Builder
	title := strings.TrimSpace(in.Source.Title)
	if title == "" {
		title = "未命名资料"
	}
	fmt.Fprintf(&b, "资料标题：%s\n", title)
	if in.Source.SourceType != "" {
		fmt.Fprintf(&b, "资料类型：%s\n", in.Source.SourceType)
	}
	hint := strings.TrimSpace(opts.SubjectHint)
	if hint == "" {
		hint = "请根据内容自动归类学科"
	}
	fmt.Fprintf(&b, "学科提示：%s\n", hint)
	if in.Image != nil {
		b.WriteString("资料包含图片素材，请结合图片内容抽取考点。\n")
	}
	if in.Source.SourceType == ingest.TypePDF {
		b.WriteString("先通读所有可见页面，按章节挑选知识点。合并同一主题的连续讲解，兼顾后半部分的新主题，chunk_seq 取对应的关键页。\n")
	}
	if chunkText != "" {
		b.WriteString("\n原文切片（按 seq 编号）：\n")
		b.WriteString(chunkText)
	} else if in.Image != nil {
		b.WriteString("\n（仅图片素材，无文本切片）\n")
	}
	return b.String()
}

func parseExtraction(content string) (rawExtraction, error) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return rawExtraction{}, errors.New("模型返回内容为空，无法解析 JSON")
	}
	start := strings.IndexByte(trimmed, '{')
	if start < 0 {
		return rawExtraction{}, fmt.Errorf("模型返回内容中未找到 JSON 对象: %s", truncateRunes(strings.ReplaceAll(trimmed, "\n", " "), 120))
	}
	var raw rawExtraction
	dec := json.NewDecoder(strings.NewReader(trimmed[start:]))
	if err := dec.Decode(&raw); err != nil {
		return rawExtraction{}, fmt.Errorf("解析模型返回的 JSON 失败: %w", err)
	}
	return raw, nil
}

func resolveSubject(hint, modelSubject, sourceSubject string) string {
	for _, s := range []string{hint, modelSubject, sourceSubject} {
		if t := strings.TrimSpace(s); t != "" {
			return t
		}
	}
	return DefaultSubject
}

func buildPoints(in *ingest.Result, rawPoints []rawPoint, subject string, chunks []memory.Chunk, opts ExtractOptions, warnings *[]string) []ExtractedPoint {
	chunkBySeq := make(map[int]memory.Chunk, len(chunks))
	for i, ch := range chunks {
		chunkBySeq[effectiveSeq(ch, i)] = ch
	}
	if len(rawPoints) > opts.MaxPoints {
		*warnings = append(*warnings, fmt.Sprintf("模型返回 %d 个考点，超过上限 %d，已截断", len(rawPoints), opts.MaxPoints))
		rawPoints = rawPoints[:opts.MaxPoints]
	}

	points := make([]ExtractedPoint, 0, len(rawPoints))
	for _, rp := range rawPoints {
		title := strings.TrimSpace(rp.Title)
		summary := strings.TrimSpace(rp.Summary)
		if title == "" {
			if summary == "" {
				*warnings = append(*warnings, "已忽略标题与摘要均为空的考点")
				continue
			}
			title = truncateRunes(summary, 30)
		}
		kp := memory.KnowledgePoint{
			SourceID:      in.Source.ID,
			Subject:       subject,
			Title:         title,
			Summary:       summary,
			SourceLocator: strings.TrimSpace(rp.SourceLocator),
			Status:        memory.StatusUntested,
			Enabled:       true,
		}
		var matched *memory.Chunk
		if ch, ok := chunkBySeq[rp.ChunkSeq]; ok {
			matched = &ch
			kp.ChunkID = ch.ID
		}
		if kp.SourceLocator == "" {
			kp.SourceLocator = fallbackLocator(matched, chunks, in.Image != nil)
		}
		rubrics := normalizeRubrics(rp.Rubric, title, summary, opts, warnings)
		points = append(points, ExtractedPoint{Point: kp, Rubrics: rubrics})
	}
	return points
}

func fallbackLocator(matched *memory.Chunk, chunks []memory.Chunk, isImage bool) string {
	if matched != nil {
		if loc := strings.TrimSpace(FormatChunkLocator(*matched)); loc != "" {
			return loc
		}
	}
	if isImage {
		return imageLocator
	}
	if len(chunks) > 0 {
		return strings.TrimSpace(FormatChunkLocator(chunks[0]))
	}
	return ""
}

func normalizeRubrics(raw []rawRubric, title, summary string, opts ExtractOptions, warnings *[]string) []memory.RubricItem {
	items := make([]memory.RubricItem, 0, opts.MaxRubricPerPoint)
	for _, r := range raw {
		crit := strings.TrimSpace(r.Criterion)
		if crit == "" || len(items) >= opts.MaxRubricPerPoint {
			continue
		}
		weight := r.Weight
		if weight <= 0 {
			weight = 1.0
		}
		items = append(items, memory.RubricItem{Criterion: crit, Weight: weight, MustHit: r.MustHit})
	}
	if len(items) < opts.MinRubricPerPoint {
		need := opts.MinRubricPerPoint - len(items)
		*warnings = append(*warnings, fmt.Sprintf("考点「%s」的评分要点不足 %d 条，已自动补充 %d 条兜底要点", title, opts.MinRubricPerPoint, need))
		templates := fallbackRubricCriteria(title, summary)
		for _, crit := range templates {
			if len(items) >= opts.MinRubricPerPoint {
				break
			}
			items = append(items, memory.RubricItem{Criterion: crit, Weight: 1.0})
		}
		for len(items) < opts.MinRubricPerPoint {
			items = append(items, memory.RubricItem{Criterion: fmt.Sprintf("能准确说明「%s」的核心要点", title), Weight: 1.0})
		}
	}
	hasMustHit := false
	for _, it := range items {
		if it.MustHit {
			hasMustHit = true
			break
		}
	}
	for i := range items {
		items[i].Seq = i + 1
		if i == 0 && !hasMustHit {
			items[i].MustHit = true
		}
	}
	return items
}

func fallbackRubricCriteria(title, summary string) []string {
	if title == "" {
		title = "该考点"
	}
	detail := fmt.Sprintf("能结合实例正确应用「%s」", title)
	if summary != "" {
		detail = "能结合原文要点完整阐述：" + truncateRunes(summary, 80)
	}
	return []string{
		fmt.Sprintf("能准确说明「%s」的核心概念与定义", title),
		detail,
		fmt.Sprintf("能识别「%s」的常见误区并正确辨析", title),
		fmt.Sprintf("能在题目情境中正确运用「%s」解决问题", title),
	}
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func buildQuickRefCards(in *ingest.Result, rawCards []rawQuickRef, points []ExtractedPoint, subject string, chunks []memory.Chunk, opts ExtractOptions, warnings *[]string) ([]memory.QuickRefCard, []int) {
	if !opts.generateQuickRef() {
		return nil, nil
	}
	cards := make([]memory.QuickRefCard, 0, len(rawCards))
	cardIdx := make([]int, 0, len(rawCards))
	for _, rc := range rawCards {
		title := strings.TrimSpace(rc.Title)
		summary := strings.TrimSpace(rc.Summary)
		if title == "" && summary == "" {
			continue
		}
		if title == "" {
			title = truncateRunes(summary, 30)
		}
		kpIdx := matchPointIndex(points, rc.KPTitle)
		if kpIdx < 0 {
			kpIdx = matchPointIndex(points, rc.Title)
		}
		locator := strings.TrimSpace(rc.Locator)
		card := memory.QuickRefCard{
			SourceID:    in.Source.ID,
			Subject:     subject,
			Title:       title,
			Summary:     summary,
			Pitfalls:    strings.TrimSpace(rc.Pitfalls),
			Comparisons: strings.TrimSpace(rc.Comparisons),
		}
		if kpIdx >= 0 {
			card.KPID = points[kpIdx].Point.ID
			if locator == "" {
				locator = points[kpIdx].Point.SourceLocator
			}
		}
		if locator == "" {
			locator = fallbackLocator(nil, chunks, in.Image != nil)
		}
		card.Citations = []memory.Citation{{SourceID: in.Source.ID, Label: in.Source.Title, Locator: locator}}
		cards = append(cards, card)
		cardIdx = append(cardIdx, kpIdx)
	}
	if len(cards) > 0 {
		return cards, cardIdx
	}

	*warnings = append(*warnings, "模型未返回速查卡，已根据抽取的考点自动生成基础速查卡")
	for i, p := range points {
		cards = append(cards, memory.QuickRefCard{
			KPID:     p.Point.ID,
			SourceID: in.Source.ID,
			Subject:  subject,
			Title:    p.Point.Title,
			Summary:  p.Point.Summary,
			Citations: []memory.Citation{{
				SourceID: in.Source.ID,
				Label:    in.Source.Title,
				Locator:  p.Point.SourceLocator,
			}},
		})
		cardIdx = append(cardIdx, i)
	}
	return cards, cardIdx
}

func matchPointIndex(points []ExtractedPoint, title string) int {
	t := strings.TrimSpace(title)
	if t == "" {
		return -1
	}
	for i, p := range points {
		if strings.EqualFold(strings.TrimSpace(p.Point.Title), t) {
			return i
		}
	}
	return -1
}
