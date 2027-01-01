package pedagogy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xiaomai1011/Aporis/core/guardrail"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

// V2QuizItem 是冻结在检验会话中的一道题及其批改结果。
type V2QuizItem struct {
	Index         int      `json:"index"`
	ConceptCardID string   `json:"concept_card_id,omitempty"`
	ConceptName   string   `json:"concept_name"`
	Question      string   `json:"question"`
	Expected      string   `json:"expected"`
	CheckPoints   []string `json:"check_points"`
	SourcePage    int      `json:"source_page,omitempty"`
	SourceSnippet string   `json:"source_snippet,omitempty"`
	HintUsedCount int      `json:"hint_used_count"`
	HintsShown    []string `json:"hints_shown,omitempty"`
	UserAnswer    string   `json:"user_answer,omitempty"`
	Graded        bool     `json:"graded"`
	Passed        bool     `json:"passed"`
	Independent   bool     `json:"independent"`
	Feedback      string   `json:"feedback,omitempty"`
	PitfallNote   string   `json:"pitfall_note,omitempty"`
}

// V2QuizSession 是一次按需检验的冻结快照与批改状态。
type V2QuizSession struct {
	ID          string       `json:"id"`
	SessionID   string       `json:"session_id"`
	Mode        string       `json:"mode"` // "quick" | "comprehensive"
	Scope       string       `json:"scope"`
	Active      bool         `json:"active"`
	Submitted   bool         `json:"submitted"`
	Items       []V2QuizItem `json:"items"`
	Summary     string       `json:"summary,omitempty"`
	RevealPage  int          `json:"reveal_page,omitempty"`
	RevealQuote string       `json:"reveal_quote,omitempty"`
}

// V2QuizStartRequest 是发起一次随堂快测或综合小测的请求。
type V2QuizStartRequest struct {
	SessionID     string
	ConceptCardID string // 可选：从知识库直接针对某张概念卡发起检验
	Scope         string
	Mode          string // "quick" (1-3题) | "comprehensive" (3-5题)
	Count         int
}

type v2RawQuizItem struct {
	Index         int
	ConceptCardID string
	ConceptName   string
	Question      string
	Expected      string
	CheckPoints   []string
	SourcePage    int
	SourceSnippet string
}

type v2QuizGrade struct {
	Index       int
	Passed      bool
	HasPassed   bool
	Feedback    string
	PitfallNote string
}

func v2NormalizeQuizMode(mode string, count int) (string, int) {
	normalized := strings.ToLower(strings.TrimSpace(mode))
	switch normalized {
	case "comprehensive", "综合", "综合小测":
		normalized = "comprehensive"
	case "quick", "随堂", "快测", "随堂快测", "":
		normalized = "quick"
	default:
		if count > 3 {
			normalized = "comprehensive"
		} else {
			normalized = "quick"
		}
	}
	if normalized == "comprehensive" {
		if count <= 0 {
			count = 4
		}
		if count < 3 {
			count = 3
		}
		if count > 5 {
			count = 5
		}
		return normalized, count
	}
	if count <= 0 {
		count = 2
	}
	if count < 1 {
		count = 1
	}
	if count > 3 {
		count = 3
	}
	return normalized, count
}

func v2NewQuizID() string {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return "quiz-" + hex.EncodeToString(buf[:])
	}
	return fmt.Sprintf("quiz-%d", time.Now().UnixNano())
}

// StartV2Quiz 生成并冻结题面快照，逐题通过题目质量护栏校验。
func (t *Tutor) StartV2Quiz(ctx context.Context, req V2QuizStartRequest) (*V2QuizSession, error) {
	if t == nil || t.cfg.Provider == nil || t.cfg.Store == nil {
		return nil, errors.New("教学编排器未就绪")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		return nil, errors.New("发起检验缺少会话 ID")
	}
	session, err := t.cfg.Store.GetStudySession(sessionID)
	if err != nil {
		return nil, err
	}
	mode, count := v2NormalizeQuizMode(req.Mode, req.Count)
	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = strings.TrimSpace(session.Title)
	}
	if scope == "" {
		scope = "当前学习内容"
	}
	scope = v2SanitizeCopy(scope)

	cards, err := t.v2QuizTargetCards(session, strings.TrimSpace(req.ConceptCardID), scope)
	if err != nil {
		return nil, err
	}
	files, _ := t.cfg.Store.ListSessionFiles(session.ID)
	chunks := t.v2LoadSessionChunks(files)
	currentPage := session.LastPage
	if currentPage <= 0 {
		currentPage = 1
	}
	background := t.v2MaterialBackground(files, session.ActiveFileID, currentPage)
	baseMessages := v2BuildQuizGenMessages(session, scope, mode, count, cards, background)

	temperature := 0.25
	resp, callErr := t.cfg.Provider.Chat(ctx, llm.Request{
		Messages:       baseMessages,
		Temperature:    &temperature,
		MaxTokens:      2200,
		ResponseFormat: &llm.ResponseFormat{Type: "json_object"},
	})
	if callErr != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var rawItems []v2RawQuizItem
	if callErr == nil {
		parsed, parseErr := v2ParseQuizGeneration(resp.Content)
		if parseErr == nil {
			rawItems = parsed
		}
	}
	if len(rawItems) == 0 {
		rawItems = v2DeterministicQuizItems(cards, scope, count)
	}
	if len(rawItems) > count {
		rawItems = rawItems[:count]
	}
	if len(rawItems) < count && len(cards) > 0 {
		used := map[string]bool{}
		for _, raw := range rawItems {
			if raw.ConceptCardID != "" {
				used[raw.ConceptCardID] = true
			}
		}
		for _, card := range cards {
			if len(rawItems) >= count {
				break
			}
			if used[card.ID] {
				continue
			}
			rawItems = append(rawItems, v2RawItemFromCard(card, scope))
			used[card.ID] = true
		}
	}

	items := make([]V2QuizItem, 0, len(rawItems))
	for i, raw := range rawItems {
		item := v2MaterializeQuizItem(raw, i+1, cards, scope, chunks)
		items = append(items, item)
	}
	if len(items) == 0 {
		return nil, errors.New("未能生成有效题目")
	}

	invalid := map[int][]guardrail.Violation{}
	for i := range items {
		res := v2ValidateQuizQuestion(items[i])
		if !res.Allowed {
			invalid[i] = res.Violations
		}
	}
	if len(invalid) > 0 && callErr == nil {
		rewritten, rewriteErr := t.v2RewriteQuizItems(ctx, baseMessages, resp.Content, invalid, items)
		if rewriteErr == nil {
			for index, raw := range rewritten {
				if index < 0 || index >= len(items) {
					continue
				}
				candidate := v2MaterializeQuizItem(raw, index+1, cards, scope, chunks)
				if v2ValidateQuizQuestion(candidate).Allowed {
					items[index] = candidate
				}
			}
		}
	}
	for i := range items {
		if v2ValidateQuizQuestion(items[i]).Allowed {
			continue
		}
		items[i] = v2SafeQuizFallback(items[i], cards, scope, chunks)
	}
	for i := range items {
		items[i].Index = i + 1
	}

	return &V2QuizSession{
		ID:        v2NewQuizID(),
		SessionID: session.ID,
		Mode:      mode,
		Scope:     scope,
		Active:    true,
		Submitted: false,
		Items:     items,
	}, nil
}

func (t *Tutor) v2QuizTargetCards(session memory.StudySession, conceptCardID, scope string) ([]memory.ConceptCard, error) {
	if strings.TrimSpace(conceptCardID) != "" {
		card, err := t.cfg.Store.GetConceptCard(strings.TrimSpace(conceptCardID))
		if err != nil {
			return nil, err
		}
		if card.Deleted {
			return nil, errors.New("目标概念卡已删除")
		}
		return []memory.ConceptCard{card}, nil
	}
	seen := map[string]bool{}
	var cards []memory.ConceptCard
	add := func(card memory.ConceptCard) {
		if card.Deleted || seen[card.ID] || len(cards) >= 8 {
			return
		}
		seen[card.ID] = true
		cards = append(cards, card)
	}

	all, err := t.cfg.Store.ListConceptCards(memory.ConceptCardFilter{Limit: 30})
	if err != nil {
		return nil, err
	}
	for _, card := range all {
		if v2CardMentionsSession(card, session.ID) {
			add(card)
		}
	}
	if strings.TrimSpace(scope) != "" {
		if matched, searchErr := t.cfg.Store.SearchConceptCards(scope, "", 8); searchErr == nil {
			for _, card := range matched {
				add(card)
			}
		}
		for _, token := range v2QueryTokens(scope) {
			if len(cards) >= 8 {
				break
			}
			if matched, searchErr := t.cfg.Store.SearchConceptCards(token, "", 4); searchErr == nil {
				for _, card := range matched {
					add(card)
				}
			}
		}
	}
	return cards, nil
}

func v2CardMentionsSession(card memory.ConceptCard, sessionID string) bool {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	for _, source := range card.Sources {
		if strings.EqualFold(strings.TrimSpace(source.SessionID), sessionID) {
			return true
		}
	}
	for _, insight := range card.UserInsights {
		if strings.EqualFold(strings.TrimSpace(insight.SessionID), sessionID) {
			return true
		}
	}
	for _, pitfall := range card.Pitfalls {
		if strings.EqualFold(strings.TrimSpace(pitfall.SessionID), sessionID) {
			return true
		}
	}
	return false
}

func v2BuildQuizGenMessages(
	session memory.StudySession,
	scope, mode string,
	count int,
	cards []memory.ConceptCard,
	background v2MaterialBackground,
) []llm.Message {
	system := "你是出题老师，根据给定概念卡与资料生成随堂检验题。只输出一个 JSON 对象，不要输出解释或 Markdown 代码块。\n" +
		"要求：\n" +
		"1. 题面清晰、可作答，不能直接泄露参考答案；不要使用连续下划线，也不要写“标注页码/待核实/作答要求/【简答题】”这类模板话术。\n" +
		"2. expected 填隐藏参考答案，check_points 填 2–4 个关键要点。\n" +
		"3. 优先覆盖易混点和待巩固处；随堂快测聚焦一个重点，综合小测覆盖多个概念。\n" +
		"4. source_page 只填真实页码，source_snippet 摘录对应原文短句；没有依据就留空，不要编造。\n" +
		"5. 不要使用编号层级或内部系统术语。\n" +
		"JSON 结构：{\"items\":[{\"concept_card_id\":\"\",\"concept_name\":\"\",\"question\":\"\",\"expected\":\"\",\"check_points\":[],\"source_page\":0,\"source_snippet\":\"\"}]}"

	type cardView struct {
		ID            string   `json:"id"`
		CanonicalName string   `json:"canonical_name"`
		Aliases       []string `json:"aliases,omitempty"`
		CoreSummary   string   `json:"core_summary,omitempty"`
		Boundaries    []string `json:"boundaries,omitempty"`
		Pitfalls      []string `json:"pitfalls,omitempty"`
		Evidence      string   `json:"evidence,omitempty"`
		SourcePages   []int    `json:"source_pages,omitempty"`
	}
	views := make([]cardView, 0, len(cards))
	for _, card := range cards {
		view := cardView{
			ID:            card.ID,
			CanonicalName: card.CanonicalName,
			Aliases:       card.Aliases,
			CoreSummary:   v2TruncateRunes(card.CoreSummary, 260),
			Boundaries:    card.Boundaries,
			Evidence:      v2EvidenceLabel(card),
		}
		for _, pitfall := range card.Pitfalls {
			if !pitfall.Resolved && strings.TrimSpace(pitfall.Description) != "" {
				view.Pitfalls = append(view.Pitfalls, v2TruncateRunes(pitfall.Description, 140))
			}
		}
		for _, source := range card.Sources {
			if page := v2PageFromSource(source); page > 0 {
				view.SourcePages = append(view.SourcePages, page)
			}
		}
		views = append(views, view)
	}
	cardJSON, _ := json.Marshal(views)

	var b strings.Builder
	fmt.Fprintf(&b, "会话标题：%s\n范围：%s\n模式：%s（%d 题）\n", session.Title, scope, mode, count)
	fmt.Fprintf(&b, "目标概念卡：%s\n", string(cardJSON))
	if background.excerpt != "" {
		fmt.Fprintf(&b, "当前资料摘录（%s 第 %d 页）：\n%s\n", background.fileName, background.page, v2TruncateRunes(background.excerpt, 1200))
	}
	b.WriteString("请按系统要求输出 JSON。")
	return []llm.Message{
		llm.SystemMessage(system),
		llm.UserMessage(strings.TrimSpace(b.String())),
	}
}

func v2ParseQuizGeneration(raw string) ([]v2RawQuizItem, error) {
	jsonText, err := v2ExtractJSONValue(raw)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(jsonText)
	if strings.HasPrefix(trimmed, "[") {
		var list []json.RawMessage
		if err := json.Unmarshal([]byte(trimmed), &list); err != nil {
			return nil, err
		}
		return v2ParseRawQuizList(list)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &object); err != nil {
		return nil, err
	}
	for _, key := range []string{"items", "questions", "quiz_items", "results"} {
		if rawList, ok := object[key]; ok {
			var list []json.RawMessage
			if err := json.Unmarshal(rawList, &list); err == nil {
				if items, parseErr := v2ParseRawQuizList(list); parseErr == nil && len(items) > 0 {
					return items, nil
				}
			}
		}
	}
	for _, key := range []string{"item", "question"} {
		if rawItem, ok := object[key]; ok {
			if item, parseErr := v2ParseRawQuizItem(rawItem); parseErr == nil && item.Question != "" {
				return []v2RawQuizItem{item}, nil
			}
		}
	}
	if item, parseErr := v2ParseRawQuizItem([]byte(trimmed)); parseErr == nil && item.Question != "" {
		return []v2RawQuizItem{item}, nil
	}
	return nil, errors.New("未解析到题目")
}

func v2ParseRawQuizList(list []json.RawMessage) ([]v2RawQuizItem, error) {
	out := make([]v2RawQuizItem, 0, len(list))
	for _, raw := range list {
		item, err := v2ParseRawQuizItem(raw)
		if err != nil {
			continue
		}
		if strings.TrimSpace(item.Question) == "" {
			continue
		}
		out = append(out, item)
	}
	if len(out) == 0 {
		return nil, errors.New("没有有效题目")
	}
	return out, nil
}

func v2ParseRawQuizItem(raw []byte) (v2RawQuizItem, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return v2RawQuizItem{}, errors.New("空题目")
	}
	if strings.HasPrefix(trimmed, `"`) {
		var question string
		if err := json.Unmarshal(raw, &question); err != nil {
			return v2RawQuizItem{}, err
		}
		return v2RawQuizItem{Question: strings.TrimSpace(question)}, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return v2RawQuizItem{}, err
	}
	item := v2RawQuizItem{
		ConceptCardID: v2RawString(fields, "concept_card_id", "card_id"),
		ConceptName:   v2RawString(fields, "concept_name", "concept", "topic", "name"),
		Question:      v2RawString(fields, "question", "stem", "prompt", "text"),
		Expected:      v2RawString(fields, "expected", "answer", "reference_answer", "standard_answer", "expected_answer"),
		CheckPoints:   v2RawStrings(fields, "check_points", "key_points", "points", "rubric"),
		SourceSnippet: v2RawString(fields, "source_snippet", "snippet", "quote", "excerpt"),
	}
	item.Index = v2RawInt(fields, "index", "seq", "number")
	item.SourcePage = v2RawInt(fields, "source_page", "page", "page_no")
	return item, nil
}

func v2RawInt(fields map[string]json.RawMessage, keys ...string) int {
	for _, key := range keys {
		raw, ok := fields[key]
		if !ok {
			continue
		}
		var number json.Number
		if json.Unmarshal(raw, &number) == nil {
			if n, err := number.Int64(); err == nil {
				return int(n)
			}
			if f, err := number.Float64(); err == nil {
				return int(f)
			}
		}
		var text string
		if json.Unmarshal(raw, &text) == nil {
			var n int
			if _, err := fmt.Sscanf(strings.TrimSpace(text), "%d", &n); err == nil {
				return n
			}
		}
	}
	return 0
}

func v2DeterministicQuizItems(cards []memory.ConceptCard, scope string, count int) []v2RawQuizItem {
	if count <= 0 {
		count = 1
	}
	out := make([]v2RawQuizItem, 0, count)
	if len(cards) == 0 {
		return []v2RawQuizItem{{
			ConceptName: scope,
			Question:    fmt.Sprintf("请用自己的话解释「%s」的核心内容，并说明它的适用条件或举一个具体例子。", scope),
			Expected:    "能用自己的话说明核心内容、适用条件，并给出一个具体例子。",
			CheckPoints: []string{"核心内容", "适用条件"},
		}}
	}
	for i := 0; i < len(cards) && len(out) < count; i++ {
		out = append(out, v2RawItemFromCard(cards[i], scope))
	}
	if len(out) == 0 {
		out = append(out, v2DeterministicQuizItems(nil, scope, 1)...)
	}
	return out
}

func v2RawItemFromCard(card memory.ConceptCard, scope string) v2RawQuizItem {
	name := strings.TrimSpace(card.CanonicalName)
	if name == "" {
		name = strings.TrimSpace(scope)
	}
	if name == "" {
		name = "当前概念"
	}
	expected := strings.TrimSpace(card.CoreSummary)
	if expected == "" {
		expected = "能用自己的话说明核心含义、适用条件，并给出一个具体例子。"
	}
	checkPoints := append([]string(nil), card.Boundaries...)
	if len(checkPoints) == 0 {
		checkPoints = []string{"核心含义", "适用条件"}
	}
	page, snippet := v2CardSourcePageSnippet(card)
	return v2RawQuizItem{
		ConceptCardID: card.ID,
		ConceptName:   name,
		Question:      fmt.Sprintf("请用自己的话解释「%s」的核心含义，并说明它的适用边界或举一个具体例子。", name),
		Expected:      expected,
		CheckPoints:   checkPoints,
		SourcePage:    page,
		SourceSnippet: snippet,
	}
}

func v2MaterializeQuizItem(
	raw v2RawQuizItem,
	index int,
	cards []memory.ConceptCard,
	scope string,
	chunks []memory.Chunk,
) V2QuizItem {
	card, found := v2MatchQuizCard(raw, cards, index-1)
	item := V2QuizItem{
		Index:         index,
		ConceptCardID: strings.TrimSpace(raw.ConceptCardID),
		ConceptName:   strings.TrimSpace(v2SanitizeCopy(raw.ConceptName)),
		Question:      strings.TrimSpace(v2SanitizeCopy(raw.Question)),
		Expected:      strings.TrimSpace(v2SanitizeCopy(raw.Expected)),
		CheckPoints:   v2CleanStringList(raw.CheckPoints),
		SourcePage:    raw.SourcePage,
		SourceSnippet: strings.TrimSpace(v2SanitizeCopy(raw.SourceSnippet)),
	}
	if found {
		if item.ConceptCardID == "" {
			item.ConceptCardID = card.ID
		}
		if item.ConceptName == "" {
			item.ConceptName = card.CanonicalName
		}
		if item.Expected == "" {
			item.Expected = strings.TrimSpace(card.CoreSummary)
		}
		if len(item.CheckPoints) == 0 {
			item.CheckPoints = v2CleanStringList(card.Boundaries)
		}
		if item.SourcePage <= 0 || item.SourceSnippet == "" {
			page, snippet := v2CardSourcePageSnippet(card)
			if item.SourcePage <= 0 {
				item.SourcePage = page
			}
			if item.SourceSnippet == "" {
				item.SourceSnippet = snippet
			}
		}
	}
	if item.ConceptName == "" {
		item.ConceptName = strings.TrimSpace(scope)
	}
	if item.ConceptName == "" {
		item.ConceptName = "当前概念"
	}
	if item.Expected == "" {
		item.Expected = "能用自己的话说明核心含义、适用条件，并给出一个具体例子。"
	}
	if len(item.CheckPoints) == 0 {
		item.CheckPoints = []string{"核心含义", "适用条件"}
	}
	if item.SourceSnippet == "" && item.SourcePage > 0 {
		item.SourceSnippet = v2SnippetForPage(chunks, item.SourcePage)
	}
	if item.SourcePage > 0 && item.SourceSnippet == "" {
		item.SourceSnippet = v2SnippetForPage(chunks, item.SourcePage)
	}
	return item
}

func v2MatchQuizCard(raw v2RawQuizItem, cards []memory.ConceptCard, position int) (memory.ConceptCard, bool) {
	if len(cards) == 0 {
		return memory.ConceptCard{}, false
	}
	if raw.ConceptCardID != "" {
		for _, card := range cards {
			if card.ID == raw.ConceptCardID {
				return card, true
			}
		}
	}
	nameKey := v2CardNameKey(raw.ConceptName)
	if nameKey != "" {
		for _, card := range cards {
			if v2CardNameKey(card.CanonicalName) == nameKey {
				return card, true
			}
			for _, alias := range card.Aliases {
				if v2CardNameKey(alias) == nameKey {
					return card, true
				}
			}
		}
	}
	if len(cards) == 1 {
		return cards[0], true
	}
	if position >= 0 && position < len(cards) {
		return cards[position], true
	}
	return cards[0], true
}

func v2CardSourcePageSnippet(card memory.ConceptCard) (int, string) {
	for _, source := range card.Sources {
		if page := v2PageFromSource(source); page > 0 {
			return page, v2TruncateRunes(strings.TrimSpace(source.Note), 180)
		}
	}
	return 0, ""
}

func v2PageFromSource(source memory.ConceptSourceRef) int {
	var digits strings.Builder
	for _, ru := range source.PageRange {
		if ru >= '0' && ru <= '9' {
			digits.WriteRune(ru)
			continue
		}
		if digits.Len() > 0 {
			break
		}
	}
	if digits.Len() > 0 {
		if n, err := strconv.Atoi(digits.String()); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func (t *Tutor) v2LoadSessionChunks(files []memory.ManagedFile) []memory.Chunk {
	if t == nil || t.cfg.Store == nil {
		return nil
	}
	var out []memory.Chunk
	for _, file := range files {
		if strings.TrimSpace(file.SourceID) == "" {
			continue
		}
		chunks, err := t.cfg.Store.ListChunks(file.SourceID)
		if err != nil {
			continue
		}
		out = append(out, chunks...)
	}
	return out
}

func v2SnippetForPage(chunks []memory.Chunk, page int) string {
	if page <= 0 {
		return ""
	}
	for _, chunk := range chunks {
		chunkPage := chunk.PageNo
		if chunkPage <= 0 {
			chunkPage = 1
		}
		if chunkPage == page && strings.TrimSpace(chunk.Content) != "" {
			return v2TruncateRunes(strings.TrimSpace(chunk.Content), 220)
		}
	}
	return ""
}

func v2ValidateQuizQuestion(item V2QuizItem) guardrail.CheckResult {
	res := guardrail.ValidateQuestion(guardrail.QuestionCheckInput{
		Question:     item.Question,
		QuestionType: "concept",
		CheckItems: []guardrail.QuestionItemSpec{{
			Seq:      1,
			Ask:      "要点",
			Expected: item.Expected,
			MustHit:  true,
		}},
	})
	expectedNorm := v2NormalizeForMatch(item.Expected)
	questionNorm := v2NormalizeForMatch(item.Question)
	conceptNorm := v2NormalizeForMatch(item.ConceptName)
	conceptIsPartOfAnswer := conceptNorm != "" && (expectedNorm == conceptNorm || strings.Contains(conceptNorm, expectedNorm))
	if utf8.RuneCountInString(expectedNorm) >= 3 && questionNorm != "" &&
		!conceptIsPartOfAnswer && strings.Contains(questionNorm, expectedNorm) {
		res.Violations = append(res.Violations, guardrail.Violation{
			Rule:   "question_answer_spoiler",
			Layer:  "layer1",
			Detail: "题干直接包含了隐藏参考答案",
		})
	}
	res.Allowed = len(res.Violations) == 0
	return res
}

func (t *Tutor) v2RewriteQuizItems(
	ctx context.Context,
	baseMessages []llm.Message,
	rawContent string,
	invalid map[int][]guardrail.Violation,
	items []V2QuizItem,
) (map[int]v2RawQuizItem, error) {
	var b strings.Builder
	b.WriteString("上一次生成的题目未通过题目质量检查，请只重写有问题的题目。返回 JSON 对象 {\"items\":[...]}，每项保留 index 字段，且不要泄露参考答案。\n违规项：\n")
	indices := make([]int, 0, len(invalid))
	for index := range invalid {
		indices = append(indices, index)
	}
	for i := 0; i < len(indices); i++ {
		for j := i + 1; j < len(indices); j++ {
			if indices[j] < indices[i] {
				indices[i], indices[j] = indices[j], indices[i]
			}
		}
	}
	for _, index := range indices {
		fmt.Fprintf(&b, "- 第 %d 题：", index+1)
		for _, violation := range invalid[index] {
			fmt.Fprintf(&b, "[%s] %s；", violation.Rule, violation.Detail)
		}
		b.WriteString("\n")
	}
	b.WriteString("要求：题面清晰完整，不使用连续下划线或模板话术，不直接泄露答案；每项包含 index、question、expected、check_points、source_page、source_snippet。")
	messages := append([]llm.Message(nil), baseMessages...)
	messages = append(messages, llm.AssistantMessage(rawContent), llm.UserMessage(b.String()))
	temperature := 0.2
	resp, err := t.cfg.Provider.Chat(ctx, llm.Request{
		Messages:       messages,
		Temperature:    &temperature,
		MaxTokens:      1600,
		ResponseFormat: &llm.ResponseFormat{Type: "json_object"},
	})
	if err != nil {
		return nil, err
	}
	rewritten, err := v2ParseQuizGeneration(resp.Content)
	if err != nil || len(rewritten) == 0 {
		return nil, errors.New("题目重写结果无效")
	}
	out := map[int]v2RawQuizItem{}
	hasExplicitIndex := false
	for _, item := range rewritten {
		if item.Index > 0 {
			hasExplicitIndex = true
			idx := item.Index - 1
			if _, ok := invalid[idx]; ok {
				out[idx] = item
			}
		}
	}
	if len(out) == 0 && !hasExplicitIndex {
		if len(rewritten) == len(indices) {
			for i, item := range rewritten {
				out[indices[i]] = item
			}
		} else if len(indices) == 1 {
			out[indices[0]] = rewritten[0]
		} else if len(rewritten) == len(items) {
			for i, item := range rewritten {
				if _, ok := invalid[i]; ok {
					out[i] = item
				}
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("题目重写未覆盖违规项")
	}
	return out, nil
}

func v2SafeQuizFallback(item V2QuizItem, cards []memory.ConceptCard, scope string, chunks []memory.Chunk) V2QuizItem {
	name := strings.TrimSpace(item.ConceptName)
	expected := strings.TrimSpace(item.Expected)
	checkPoints := item.CheckPoints
	card, found := v2MatchQuizCard(v2RawQuizItem{ConceptCardID: item.ConceptCardID, ConceptName: item.ConceptName}, cards, 0)
	if found {
		if name == "" {
			name = card.CanonicalName
		}
		if expected == "" {
			expected = card.CoreSummary
		}
		if len(checkPoints) == 0 {
			checkPoints = card.Boundaries
		}
		if item.SourcePage <= 0 {
			item.SourcePage, _ = v2CardSourcePageSnippet(card)
		}
	}
	if name == "" {
		name = strings.TrimSpace(scope)
	}
	if name == "" {
		name = "当前概念"
	}
	if expected == "" {
		expected = "能用自己的话说明核心含义、适用条件，并给出一个具体例子。"
	}
	if len(checkPoints) == 0 {
		checkPoints = []string{"核心含义", "适用条件"}
	}
	candidate := item
	candidate.ConceptName = v2SanitizeCopy(name)
	candidate.Expected = v2SanitizeCopy(expected)
	candidate.CheckPoints = v2CleanStringList(checkPoints)
	candidate.Question = fmt.Sprintf("请用自己的话解释「%s」的核心含义，并说明它的适用条件或举一个具体例子。", candidate.ConceptName)
	candidate.SourceSnippet = strings.TrimSpace(v2SanitizeCopy(item.SourceSnippet))
	if candidate.SourcePage > 0 && candidate.SourceSnippet == "" {
		candidate.SourceSnippet = v2SnippetForPage(chunks, candidate.SourcePage)
	}
	if v2ValidateQuizQuestion(candidate).Allowed {
		return candidate
	}
	candidate.Question = "请用自己的话解释这个概念的核心含义，并说明它的适用条件或举一个具体例子。"
	return candidate
}

// RequestV2QuizHint 返回一条自然渐进提示，经防泄题护栏校验后记录使用次数。
func (t *Tutor) RequestV2QuizHint(ctx context.Context, quiz *V2QuizSession, itemIndex int) (string, error) {
	if t == nil || t.cfg.Provider == nil {
		return "", errors.New("教学编排器未就绪")
	}
	if quiz == nil {
		return "", errors.New("检验会话为空")
	}
	if quiz.Submitted {
		return "", errors.New("本次检验已交卷")
	}
	if itemIndex < 0 || itemIndex >= len(quiz.Items) {
		return "", errors.New("题目序号超出范围")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	item := quiz.Items[itemIndex]
	stage := item.HintUsedCount + 1
	if stage < 1 {
		stage = 1
	}
	if stage > 3 {
		stage = 3
	}
	stageInstruction := "先帮学生定位相关概念、条件或原文位置，只给方向。"
	if stage == 2 {
		stageInstruction = "给出思考框架或步骤拆分，不要说出关键结论。"
	} else if stage >= 3 {
		stageInstruction = "点出最容易忽略的关键检查点，但仍不要直接给最终答案。"
	}
	messages := v2BuildHintMessages(item, stageInstruction)
	temperature := 0.35
	resp, callErr := t.cfg.Provider.Chat(ctx, llm.Request{
		Messages:    messages,
		Temperature: &temperature,
		MaxTokens:   220,
	})
	candidate := ""
	if callErr == nil {
		candidate = v2ExtractHintText(resp.Content)
	}
	if candidate == "" {
		candidate = v2DeterministicHint(item, stage)
	}
	candidate = v2SanitizeHint(candidate)

	guard := t.v2Guard()
	input := guardrail.HintCheckInput{
		Candidate:     candidate,
		HintLevel:     stage,
		HiddenAnswer:  item.Expected,
		SourceExcerpt: v2FirstNonEmpty(item.SourceSnippet, strings.Join(item.CheckPoints, "；")),
		SourceLocator: v2PageLocator(item.SourcePage),
		Keywords:      v2HintKeywords(item),
	}
	outcome, err := guard.EnforceHint(ctx, input, func(ctx context.Context, violations []guardrail.Violation) (string, error) {
		rewriteMessages := append([]llm.Message(nil), messages...)
		rewriteMessages = append(rewriteMessages, llm.AssistantMessage(candidate))
		var b strings.Builder
		b.WriteString("上一次提示过于接近答案，请重写为一条自然、简短、不泄题的提示。不要出现直接结论、完整推导、代码块或答案原文。\n违规项：\n")
		for _, violation := range violations {
			fmt.Fprintf(&b, "- [%s] %s\n", violation.Rule, violation.Detail)
		}
		rewriteMessages = append(rewriteMessages, llm.UserMessage(b.String()))
		rewriteTemp := 0.25
		rewriteResp, rewriteErr := t.cfg.Provider.Chat(ctx, llm.Request{
			Messages:    rewriteMessages,
			Temperature: &rewriteTemp,
			MaxTokens:   220,
		})
		if rewriteErr != nil {
			return "", rewriteErr
		}
		return v2ExtractHintText(rewriteResp.Content), nil
	})
	if err != nil {
		outcome.Content = v2DeterministicHint(item, stage)
	}
	hint := v2SanitizeHint(outcome.Content)
	if hint == "" || !guard.CheckHintLeak(guardrail.HintCheckInput{
		Candidate:     hint,
		HintLevel:     stage,
		HiddenAnswer:  item.Expected,
		SourceExcerpt: v2FirstNonEmpty(item.SourceSnippet, strings.Join(item.CheckPoints, "；")),
		SourceLocator: v2PageLocator(item.SourcePage),
		Keywords:      v2HintKeywords(item),
	}).Allowed {
		hint = "先别急着下结论，回到原文找出这一步涉及的关键条件，再试着说说你的思路。"
	}
	item.HintsShown = append(item.HintsShown, hint)
	item.HintUsedCount++
	quiz.Items[itemIndex] = item
	return hint, nil
}

func (t *Tutor) v2Guard() *guardrail.Guard {
	if t != nil && t.guard != nil {
		return t.guard
	}
	return guardrail.New(guardrail.DefaultConfig(), nil)
}

func v2BuildHintMessages(item V2QuizItem, stageInstruction string) []llm.Message {
	system := "你是学习教练，给学生一条自然、简短、渐进的提示。只提供思考方向、原文定位或检查点，不直接说出参考答案或完整推导；不要使用编号层级或内部术语。只输出提示正文。"
	var b strings.Builder
	fmt.Fprintf(&b, "题目：%s\n", item.Question)
	if item.ConceptName != "" {
		fmt.Fprintf(&b, "概念：%s\n", item.ConceptName)
	}
	if len(item.CheckPoints) > 0 {
		fmt.Fprintf(&b, "可关注要点：%s\n", strings.Join(item.CheckPoints, "；"))
	}
	if item.SourcePage > 0 {
		fmt.Fprintf(&b, "原文位置：第 %d 页\n", item.SourcePage)
	}
	if len(item.HintsShown) > 0 {
		fmt.Fprintf(&b, "已经给过的提示：%s\n", strings.Join(item.HintsShown, "；"))
	}
	fmt.Fprintf(&b, "这次提示的目标：%s\n", stageInstruction)
	return []llm.Message{
		llm.SystemMessage(system),
		llm.UserMessage(strings.TrimSpace(b.String())),
	}
}

func v2ExtractHintText(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "{") {
		if jsonText, err := extractFirstJSONObject(trimmed); err == nil {
			var fields map[string]json.RawMessage
			if json.Unmarshal([]byte(jsonText), &fields) == nil {
				if hint := v2RawString(fields, "hint", "text", "content", "message"); hint != "" {
					return hint
				}
			}
		}
	}
	return strings.TrimSpace(trimmed)
}

func v2DeterministicHint(item V2QuizItem, stage int) string {
	name := strings.TrimSpace(item.ConceptName)
	if name == "" {
		name = "这个概念"
	}
	switch {
	case stage <= 1 && item.SourcePage > 0:
		return fmt.Sprintf("先回到第 %d 页，看看「%s」在这段原文里对应哪些条件和关键词。", item.SourcePage, name)
	case stage <= 1:
		return fmt.Sprintf("先想想「%s」要解决什么问题，以及它成立需要哪些前提。", name)
	case stage == 2:
		return "试着把思路拆成「已知条件 → 中间推理 → 结论」三步，看看自己卡在哪一环。"
	default:
		return "再检查一下最容易忽略的边界或易混点，把关键一步说清楚，先别急着下最终结论。"
	}
}

func v2SanitizeHint(s string) string {
	s = strings.TrimSpace(s)
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		for _, prefix := range []string{"l1", "l2", "l3"} {
			if strings.HasPrefix(lower, prefix) {
				rest := trimmed[len(prefix):]
				if rest == "" || strings.ContainsRune("：:（( -—·.、", rune(rest[0])) {
					trimmed = strings.TrimLeft(rest, "：:（( -—·.、")
					break
				}
			}
		}
		trimmed = strings.TrimSpace(v2SanitizeCopy(trimmed))
		trimmed = strings.TrimLeft(trimmed, "：:（( -—·.、")
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return strings.TrimSpace(v2SanitizeCopy(strings.Join(out, "\n")))
}

func v2HintKeywords(item V2QuizItem) []string {
	if len(item.CheckPoints) > 0 {
		return append([]string(nil), item.CheckPoints...)
	}
	if strings.TrimSpace(item.ConceptName) != "" {
		return []string{item.ConceptName}
	}
	return nil
}

func v2PageLocator(page int) string {
	if page > 0 {
		return fmt.Sprintf("第 %d 页", page)
	}
	return ""
}

func v2FirstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// SubmitV2Quiz 逐题批改并冻结结果，区分独立通过，揭示错题出处，静默回写概念卡。
func (t *Tutor) SubmitV2Quiz(ctx context.Context, quiz *V2QuizSession, answers []string, notesDir string) (*V2QuizSession, error) {
	if t == nil || t.cfg.Store == nil {
		return nil, errors.New("教学编排器未就绪")
	}
	if quiz == nil {
		return nil, errors.New("检验会话为空")
	}
	if quiz.Submitted {
		return quiz, nil
	}
	if len(quiz.Items) == 0 {
		return nil, errors.New("检验会话没有题目")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	grades := t.v2GradeQuiz(ctx, quiz, answers)
	independentPass, hintedPass, failed := 0, 0, 0
	for i := range quiz.Items {
		item := &quiz.Items[i]
		answer := ""
		if i < len(answers) {
			answer = strings.TrimSpace(answers[i])
		}
		item.UserAnswer = answer
		deterministic := v2DeterministicGrade(*item, answer)
		grade := deterministic
		if modelGrade, ok := grades[i]; ok {
			if answer == "" {
				grade.Passed = false
			} else if modelGrade.HasPassed {
				grade.Passed = modelGrade.Passed
			}
			if feedback := strings.TrimSpace(v2SanitizeCopy(modelGrade.Feedback)); feedback != "" {
				grade.Feedback = feedback
			}
			if note := strings.TrimSpace(v2SanitizeCopy(modelGrade.PitfallNote)); note != "" && !grade.Passed {
				grade.PitfallNote = note
			}
		}
		item.Graded = true
		item.Passed = grade.Passed
		item.Independent = grade.Passed && item.HintUsedCount == 0
		item.Feedback = strings.TrimSpace(v2SanitizeCopy(grade.Feedback))
		if item.Passed {
			item.PitfallNote = ""
			if item.Independent {
				independentPass++
			} else {
				hintedPass++
			}
		} else {
			failed++
			item.PitfallNote = strings.TrimSpace(v2SanitizeCopy(grade.PitfallNote))
			if item.PitfallNote == "" {
				item.PitfallNote = v2ConcretePitfall(*item)
			}
		}
	}
	quiz.Active = false
	quiz.Submitted = true
	quiz.Summary = v2SanitizeCopy(fmt.Sprintf("本次共 %d 题：独立通过 %d 题，借助提示通过 %d 题，待巩固 %d 题。",
		len(quiz.Items), independentPass, hintedPass, failed))

	session, sessionErr := t.cfg.Store.GetStudySession(quiz.SessionID)
	var files []memory.ManagedFile
	var chunks []memory.Chunk
	if sessionErr == nil {
		files, _ = t.cfg.Store.ListSessionFiles(session.ID)
		chunks = t.v2LoadSessionChunks(files)
	}
	t.v2SetQuizReveal(quiz, session, sessionErr == nil, chunks)
	t.v2WriteQuizEvidence(quiz, strings.TrimSpace(notesDir))
	return quiz, nil
}

func (t *Tutor) v2GradeQuiz(ctx context.Context, quiz *V2QuizSession, answers []string) map[int]v2QuizGrade {
	type gradeInput struct {
		Index       int      `json:"index"`
		Question    string   `json:"question"`
		Expected    string   `json:"expected"`
		CheckPoints []string `json:"check_points,omitempty"`
		UserAnswer  string   `json:"user_answer"`
	}
	inputs := make([]gradeInput, 0, len(quiz.Items))
	for i, item := range quiz.Items {
		answer := ""
		if i < len(answers) {
			answer = strings.TrimSpace(answers[i])
		}
		inputs = append(inputs, gradeInput{
			Index:       i + 1,
			Question:    item.Question,
			Expected:    item.Expected,
			CheckPoints: item.CheckPoints,
			UserAnswer:  answer,
		})
	}
	rawInputs, _ := json.Marshal(inputs)
	system := "你是客观批改老师。逐题判断学生答案是否真正覆盖核心要点，允许同义表达，不要因为措辞不同扣分。只输出 JSON 对象：{\"results\":[{\"index\":1,\"passed\":true,\"feedback\":\"简短反馈\",\"pitfall_note\":\"答错时的具体易错点，答对时留空\"}]}。反馈面向学生，简洁自然，不使用内部术语。"
	messages := []llm.Message{
		llm.SystemMessage(system),
		llm.UserMessage("请批改以下作答：\n" + string(rawInputs)),
	}
	temperature := 0.1
	resp, err := t.cfg.Provider.Chat(ctx, llm.Request{
		Messages:       messages,
		Temperature:    &temperature,
		MaxTokens:      1600,
		ResponseFormat: &llm.ResponseFormat{Type: "json_object"},
	})
	if err != nil {
		return nil
	}
	return v2ParseQuizGrades(resp.Content)
}

func v2ParseQuizGrades(raw string) map[int]v2QuizGrade {
	jsonText, err := v2ExtractJSONValue(raw)
	if err != nil {
		return nil
	}
	var list []json.RawMessage
	trimmed := strings.TrimSpace(jsonText)
	if strings.HasPrefix(trimmed, "[") {
		if json.Unmarshal([]byte(trimmed), &list) != nil {
			return nil
		}
	} else {
		var object map[string]json.RawMessage
		if json.Unmarshal([]byte(trimmed), &object) != nil {
			return nil
		}
		parsed := false
		for _, key := range []string{"results", "grades", "items", "graded"} {
			if rawList, ok := object[key]; ok {
				if json.Unmarshal(rawList, &list) == nil {
					parsed = true
					break
				}
			}
		}
		if !parsed {
			if _, ok := object["passed"]; ok {
				list = []json.RawMessage{[]byte(trimmed)}
			} else {
				return nil
			}
		}
	}
	out := map[int]v2QuizGrade{}
	for pos, rawItem := range list {
		var fields map[string]json.RawMessage
		if json.Unmarshal(rawItem, &fields) != nil {
			continue
		}
		index := v2RawInt(fields, "index", "seq", "number")
		if index <= 0 {
			index = pos + 1
		}
		grade := v2QuizGrade{
			Index:       index,
			Feedback:    v2RawString(fields, "feedback", "comment", "reason", "explanation"),
			PitfallNote: v2RawString(fields, "pitfall_note", "pitfall", "mistake", "error_note", "weakness"),
		}
		if passed := v2RawBoolPtr(fields, "passed", "correct", "is_correct"); passed != nil {
			grade.Passed = *passed
			grade.HasPassed = true
		}
		out[index-1] = grade
	}
	return out
}

func v2DeterministicGrade(item V2QuizItem, answer string) v2QuizGrade {
	grade := v2QuizGrade{Feedback: "还没有覆盖关键要点，可以回到原文再检查一下。"}
	if strings.TrimSpace(answer) == "" {
		grade.Feedback = "这道题还没有作答。"
		grade.PitfallNote = v2ConcretePitfall(item)
		return grade
	}
	answerNorm := v2NormalizeForMatch(answer)
	expectedNorm := v2NormalizeForMatch(item.Expected)
	if expectedNorm != "" {
		if answerNorm == expectedNorm || strings.Contains(answerNorm, expectedNorm) ||
			(len([]rune(answerNorm)) >= 4 && strings.Contains(expectedNorm, answerNorm)) {
			grade.Passed = true
			grade.HasPassed = true
			grade.Feedback = "回答抓住了核心要点。"
			return grade
		}
	}
	if len(item.CheckPoints) > 0 {
		matched := 0
		for _, point := range item.CheckPoints {
			pointNorm := v2NormalizeForMatch(point)
			if pointNorm == "" {
				continue
			}
			if strings.Contains(answerNorm, pointNorm) || strings.Contains(pointNorm, answerNorm) {
				matched++
				continue
			}
			shared, total := v2TokenOverlapCounts(answer, point)
			if total > 0 && float64(shared)/float64(total) >= 0.5 {
				matched++
			}
		}
		if matched > 0 && (matched == len(item.CheckPoints) || (len(item.CheckPoints) >= 3 && matched*4 >= len(item.CheckPoints)*3)) {
			grade.Passed = true
			grade.HasPassed = true
			grade.Feedback = "回答覆盖了主要检查点。"
			return grade
		}
	}
	if expectedNorm != "" {
		shared, total := v2TokenOverlapCounts(answer, item.Expected)
		if total > 0 && float64(shared)/float64(total) >= 0.6 {
			grade.Passed = true
			grade.HasPassed = true
			grade.Feedback = "回答基本抓住了核心意思。"
			return grade
		}
	}
	grade.PitfallNote = v2ConcretePitfall(item)
	return grade
}

func v2ConcretePitfall(item V2QuizItem) string {
	answer := strings.TrimSpace(item.UserAnswer)
	name := strings.TrimSpace(item.ConceptName)
	if name == "" {
		name = "本题"
	}
	if answer == "" {
		return fmt.Sprintf("「%s」没有作答，尚未说明核心要点。", name)
	}
	expected := strings.TrimSpace(item.Expected)
	if expected == "" {
		return fmt.Sprintf("「%s」的作答没有覆盖关键要点，容易遗漏适用条件。", name)
	}
	return fmt.Sprintf("作答「%s」没有覆盖「%s」的关键要点：%s", v2TruncateRunes(answer, 36), name, v2TruncateRunes(expected, 70))
}

func (t *Tutor) v2SetQuizReveal(quiz *V2QuizSession, session memory.StudySession, hasSession bool, chunks []memory.Chunk) {
	chosenIndex := -1
	for i, item := range quiz.Items {
		if !item.Passed && item.SourcePage > 0 {
			chosenIndex = i
			break
		}
	}
	if chosenIndex < 0 {
		for i, item := range quiz.Items {
			if item.Passed {
				continue
			}
			page := item.SourcePage
			if page <= 0 && item.ConceptCardID != "" {
				if card, err := t.cfg.Store.GetConceptCard(item.ConceptCardID); err == nil {
					page, _ = v2CardSourcePageSnippet(card)
				}
			}
			if page > 0 {
				quiz.Items[i].SourcePage = page
				chosenIndex = i
				break
			}
		}
	}
	if chosenIndex < 0 {
		for i, item := range quiz.Items {
			if item.SourcePage > 0 {
				chosenIndex = i
				break
			}
		}
	}
	if chosenIndex >= 0 {
		item := quiz.Items[chosenIndex]
		quiz.RevealPage = item.SourcePage
		quiz.RevealQuote = item.SourceSnippet
		if quiz.RevealQuote == "" && quiz.RevealPage > 0 {
			quiz.RevealQuote = v2SnippetForPage(chunks, quiz.RevealPage)
		}
	}
	if quiz.RevealPage <= 0 && hasSession && session.LastPage > 0 {
		quiz.RevealPage = session.LastPage
		if quiz.RevealQuote == "" {
			quiz.RevealQuote = v2SnippetForPage(chunks, quiz.RevealPage)
		}
	}
	quiz.RevealQuote = strings.TrimSpace(v2SanitizeCopy(quiz.RevealQuote))
}

func (t *Tutor) v2WriteQuizEvidence(quiz *V2QuizSession, notesDir string) {
	if t == nil || t.cfg.Store == nil || quiz == nil {
		return
	}
	if notesDir == "" {
		notesDir = strings.TrimSpace(t.cfg.NotesDir)
	}
	date := t.now().UTC().Format("2006-01-02")
	stamp := t.now().UTC().Format(time.RFC3339Nano)
	for _, item := range quiz.Items {
		var card memory.ConceptCard
		var found bool
		if strings.TrimSpace(item.ConceptCardID) != "" {
			if loaded, err := t.cfg.Store.GetConceptCard(item.ConceptCardID); err == nil && !loaded.Deleted {
				card, found = loaded, true
			}
		}
		if !found && strings.TrimSpace(item.ConceptName) != "" {
			if loaded, ok, err := t.cfg.Store.FindConceptCardByNameOrAlias(item.ConceptName, ""); err == nil && ok && !loaded.Deleted {
				card, found = loaded, true
			}
		}
		if !found {
			continue
		}
		updatedID := ""
		switch {
		case item.Passed && item.Independent:
			if _, err := t.cfg.Store.UpdateConceptEvidence(card.ID, memory.EvidenceVerifiedIndependent, date, nil, ""); err == nil {
				updatedID = card.ID
			}
		case !item.Passed:
			note := strings.TrimSpace(v2SanitizeCopy(item.PitfallNote))
			if note == "" {
				note = v2ConcretePitfall(item)
			}
			duplicate := false
			for _, pitfall := range card.Pitfalls {
				if strings.EqualFold(strings.TrimSpace(pitfall.Description), note) {
					duplicate = true
					break
				}
			}
			if !duplicate {
				if _, err := t.cfg.Store.UpdateConceptEvidence(card.ID, memory.EvidenceTouched, "", &memory.ConceptPitfall{
					Description: note,
					SessionID:   quiz.SessionID,
					CreatedAt:   stamp,
				}, ""); err == nil {
					updatedID = card.ID
				}
			}
		}
		if updatedID != "" && notesDir != "" {
			_, _ = memory.SyncConceptCardAndPersistPath(t.cfg.Store, notesDir, updatedID)
		}
	}
}
