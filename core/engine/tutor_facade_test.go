package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/knowledge"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
)

const facadeTestMaterial = `# 第1章 规则判断

等权规则只取最近的 K 个对象，每个对象各投一票。得票最多且唯一者胜出。本讲义没有规定并列时怎样处理。

例1：按由近到远甲、乙、乙、甲、甲，取 K=3，预测结果？
答案：乙

# 第2章 边界应用

当参与范围或 K 值改变时，必须重新核对条件，不能沿用上一情境的结论。
`

const facadeTestMaterialV2 = `# 第1章 规则判断

等权规则只取最近的 K 个对象，每个对象各投一票。得票最多且唯一者胜出。若出现并列，则保留最先出现的对象。

例1：按由近到远甲、乙、乙、甲、甲，取 K=3，预测结果？
答案：乙

# 第2章 边界应用

当参与范围或 K 值改变时，必须重新核对条件，并重新统计所有参与对象的票数，不能沿用上一情境的结论。
`

const facadeExtractionJSON = `{"subject":"规则推理","knowledge_points":[{"title":"规则判断","summary":"等权规则只取最近 K 个对象，得票最多且唯一者胜出。","chunk_seq":1,"source_locator":"L1-L4","rubric":[{"criterion":"能说明取最近 K 个对象参与投票","weight":1,"must_hit":true},{"criterion":"能按得票判断唯一胜出者","weight":1,"must_hit":true}]},{"title":"边界应用","summary":"条件改变时需要重新核对参与范围，不能沿用旧结论。","chunk_seq":2,"source_locator":"L5-L8","rubric":[{"criterion":"能识别条件变化","weight":1,"must_hit":true},{"criterion":"能重新核对并计算结论","weight":1,"must_hit":true}]}],"quickref_cards":[{"title":"规则判断速查","kp_title":"规则判断","summary":"取最近 K 项，等权投票，唯一多数胜出。","pitfalls":"漏算参与范围。","comparisons":"与加权投票区分。","locator":"L1-L4"},{"title":"边界应用速查","kp_title":"边界应用","summary":"条件改变时重新核对范围。","pitfalls":"沿用旧结论。","comparisons":"与固定条件区分。","locator":"L5-L8"}]}`

type facadeStubProvider struct {
	mu    sync.Mutex
	calls []llm.Request
}

func (p *facadeStubProvider) Name() string { return "facade-stub" }

func (p *facadeStubProvider) Capabilities() llm.Capabilities {
	return llm.Capabilities{JSONMode: true, Streaming: true}
}

func (p *facadeStubProvider) Chat(ctx context.Context, req llm.Request) (llm.Response, error) {
	if err := ctx.Err(); err != nil {
		return llm.Response{}, err
	}
	p.mu.Lock()
	p.calls = append(p.calls, req)
	p.mu.Unlock()
	content, err := p.respond(req)
	if err != nil {
		return llm.Response{}, err
	}
	return llm.Response{Content: content, Model: req.Model, FinishReason: "stop"}, nil
}

func (p *facadeStubProvider) StreamChat(ctx context.Context, req llm.Request, onChunk llm.StreamCallback) (llm.Response, error) {
	resp, err := p.Chat(ctx, req)
	if err != nil {
		return llm.Response{}, err
	}
	if onChunk != nil {
		if err := onChunk(llm.StreamChunk{Delta: resp.Content}); err != nil {
			return resp, err
		}
		usage := resp.Usage
		if err := onChunk(llm.StreamChunk{FinishReason: resp.FinishReason, Usage: &usage, Done: true}); err != nil {
			return resp, err
		}
	}
	return resp, nil
}

func facadeAllText(req llm.Request) string {
	var b strings.Builder
	for _, msg := range req.Messages {
		b.WriteString(msg.TextContent())
		b.WriteString("\n")
	}
	return b.String()
}

func facadeLastUserText(req llm.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role != llm.RoleSystem {
			return req.Messages[i].TextContent()
		}
	}
	return ""
}

func facadeLineValue(text, marker string) string {
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, marker) {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, marker))
		}
	}
	return ""
}

func facadeSectionText(text, marker string, stops ...string) string {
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

func facadeJSONAfter(text, marker string) string {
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

func facadeFindExplicitAnswer(text string) string {
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		for _, marker := range []string{"参考答案：", "正确答案：", "答案：", "答："} {
			if strings.HasPrefix(trimmed, marker) {
				ans := strings.TrimSpace(strings.TrimPrefix(trimmed, marker))
				ans = strings.TrimRight(ans, "。；;，, ")
				if ans != "" {
					return ans
				}
			}
		}
	}
	return ""
}

func facadeAnswerFromRuleQuestion(question string) string {
	re := regexp.MustCompile(`条件标记\s*(?:是|为)\s*「([^」]+)」`)
	if m := re.FindStringSubmatch(question); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

func facadeSnapshotQuestion(title, changeKind, correct, wrong string) string {
	label := strings.TrimSpace(title)
	if label == "" {
		label = "当前学习目标"
	}
	switch changeKind {
	case "transfer":
		return fmt.Sprintf("迁移情境：把「%s」用到一个新场景。新场景规定：条件标记「%s」采用正确结论，条件标记「%s」采用旧错结论。当前给出的条件标记是「%s」，请写出最终结论标记。", label, correct, wrong, correct)
	case "boundary":
		return fmt.Sprintf("边界判断：针对「%s」的适用边界，条件标记「%s」表示条件满足、对应正确结论；条件标记「%s」表示条件不满足、对应旧错结论。本题给出的条件标记是「%s」，请写出应采用的结论标记。", label, correct, wrong, correct)
	default:
		return fmt.Sprintf("辨别练习：围绕「%s」，规则规定条件标记「%s」对应正确结论，条件标记「%s」对应旧错结论。本次给出的条件标记是「%s」，请直接写出最终结论标记。", label, correct, wrong, correct)
	}
}

func (p *facadeStubProvider) respond(req llm.Request) (string, error) {
	text := facadeAllText(req)
	user := facadeLastUserText(req)
	switch {
	case strings.Contains(text, "课程资料学习目标设计器"):
		return facadeTargetsResponse(user), nil
	case strings.Contains(text, "独立解题者"):
		return facadeBlindResponse(user), nil
	case strings.Contains(text, "冻结评分语义裁判"):
		return facadeFrozenGradeResponse(text, strings.TrimSpace(user)), nil
	case strings.Contains(text, "独立复核者"):
		return facadeAppealResponse(text, strings.TrimSpace(user)), nil
	case strings.Contains(text, "严谨的出题老师"):
		return facadeSnapshotResponse(user), nil
	case strings.Contains(text, "can_do") && strings.Contains(text, "example"):
		goal := facadeLineValue(user, "学习目标：")
		if goal == "" {
			goal = "能围绕当前目标独立完成判断"
		}
		payload := map[string]any{
			"can_do":      goal,
			"explanation": "先确认公开条件，再按资料步骤逐项核对，最后检查结论。",
			"example":     "短例：换一个与资料原题不同的情境，把条件写成清单逐项核对。",
		}
		data, _ := json.Marshal(payload)
		return string(data), nil
	case strings.Contains(text, "连续追问"):
		return "先确认公开条件，再按资料步骤推导；资料未写明的部分需要明确标出未指定。", nil
	case strings.Contains(text, "knowledge_points"):
		return facadeExtractionJSON, nil
	default:
		return "已按当前上下文完成离线响应。", nil
	}
}

func facadeTargetsResponse(user string) string {
	chapter := facadeLineValue(user, "当前章节：")
	if chapter == "" {
		chapter = "资料章节"
	}
	content := facadeSectionText(user, "章节可靠原文切片（按 seq 编号）：", "\n资料原题候选")
	sum := sha256.Sum256([]byte(content))
	tag := fmt.Sprintf("%x", sum[:3])

	headerRe := regexp.MustCompile(`(?m)^\[seq=(\d+)\s*\|\s*heading=.*?\s*\|\s*locator=(.*?)\]$`)
	matches := headerRe.FindAllStringSubmatch(user, -1)
	firstSeq, secondSeq := 1, 1
	firstLoc, secondLoc := "原文", "原文"
	if len(matches) > 0 {
		firstSeq, _ = strconv.Atoi(matches[0][1])
		if strings.TrimSpace(matches[0][2]) != "" {
			firstLoc = strings.TrimSpace(matches[0][2])
		}
		secondSeq, secondLoc = firstSeq, firstLoc
	}
	if len(matches) > 1 {
		secondSeq, _ = strconv.Atoi(matches[1][1])
		if strings.TrimSpace(matches[1][2]) != "" {
			secondLoc = strings.TrimSpace(matches[1][2])
		}
	}

	var original map[string]any
	if candidateSection := facadeSectionText(user, "资料原题候选"); candidateSection != "" {
		metaRe := regexp.MustCompile(`question_no="([^"]*)"\s+page_no=(\d+)\s+source_locator="([^"]*)"`)
		meta := metaRe.FindStringSubmatch(candidateSection)
		question := ""
		if idx := strings.Index(candidateSection, "原始问法："); idx >= 0 {
			question = strings.TrimSpace(strings.SplitN(candidateSection[idx+len("原始问法："):], "\n", 2)[0])
		}
		if question != "" {
			answer := facadeFindExplicitAnswer(content)
			original = map[string]any{
				"question_no":    meta[1],
				"question":       question,
				"answer":         answer,
				"source_locator": meta[3],
				"page_no":        0,
			}
			if page, err := strconv.Atoi(meta[2]); err == nil {
				original["page_no"] = page
			}
		}
	}

	first := map[string]any{
		"title":           chapter + "·核心规则",
		"action_goal":     "能用「" + chapter + "」的关键条件说明核心规则并判断结论（依据版本 " + tag + "）",
		"conditions":      []string{"先确认公开条件与适用前提", "按资料给出的步骤逐项核对"},
		"pitfalls":        "忽略关键条件，或把相近概念直接套用到新情境。",
		"short_example":   "换一个情境，先圈出条件再按步骤推导。",
		"source_locator":  firstLoc,
		"origin_tag":      "extracted",
		"expansion_state": "expanded",
		"gap_note":        "",
		"chunk_seq":       firstSeq,
	}
	if original != nil {
		first["origin_tag"] = "source_question"
		first["original_question"] = original
		if loc, ok := original["source_locator"].(string); ok && loc != "" {
			first["source_locator"] = loc
		}
	}
	second := map[string]any{
		"title":           chapter + "·边界应用",
		"action_goal":     "能识别「" + chapter + "」的适用边界并在条件变化后排除旧错法（依据版本 " + tag + "）",
		"conditions":      []string{"区分适用条件与干扰条件", "在新情境中检验结论是否仍然成立"},
		"pitfalls":        "条件已经变化时仍沿用旧结论。",
		"short_example":   "只改一个条件，检查结论是否随之变化。",
		"source_locator":  secondLoc,
		"origin_tag":      "extracted",
		"expansion_state": "expanded",
		"gap_note":        "",
		"chunk_seq":       secondSeq,
	}
	payload := map[string]any{
		"subject":         "规则推理",
		"expansion_state": "expanded",
		"gap_note":        "",
		"targets":         []any{first, second},
	}
	data, _ := json.Marshal(payload)
	return string(data)
}

func facadeSnapshotResponse(user string) string {
	text := strings.ReplaceAll(user, "\r\n", "\n")
	title := facadeLineValue(text, "学习目标：")
	actionGoal := facadeLineValue(text, "行动目标：")
	exactOriginal := facadeLineValue(text, "资料原题（question 字段必须逐字保留）：")
	expectedHint := facadeLineValue(text, "已知预期答案：")
	changeKind := strings.ToLower(strings.TrimSpace(facadeLineValue(text, "要求的变化类型：")))
	switch changeKind {
	case "discrimination", "numeric_fluency", "transfer", "boundary":
	default:
		changeKind = "discrimination"
	}
	sourceExcerpt := facadeSectionText(text, "必要原文：", "\n原题定位：", "\n上一次结果未满足要求")
	rewriteIssue := facadeSectionText(text, "上一次结果未满足要求，必须修正：")
	seed := strings.Join([]string{title, actionGoal, exactOriginal, expectedHint, changeKind, rewriteIssue}, "\x00")
	sum := sha256.Sum256([]byte(seed))
	correct := "K-" + fmt.Sprintf("%x", sum[:4])
	wrong := "M-" + fmt.Sprintf("%x", sum[4:8])
	if correct == wrong {
		wrong = "M-" + fmt.Sprintf("%x", sum[8:12])
	}
	question := ""
	expected := ""
	if exactOriginal != "" {
		question = exactOriginal
		expected = strings.TrimSpace(expectedHint)
		if expected == "" {
			expected = facadeFindExplicitAnswer(sourceExcerpt)
		}
		if expected == "" {
			expected = facadeAnswerFromRuleQuestion(question)
		}
		if expected == "" && (strings.Contains(question, "是否") || strings.Contains(question, "吗")) {
			expected = "是"
		}
		correct = expected
	} else {
		question = facadeSnapshotQuestion(title, changeKind, correct, wrong)
		expected = correct
	}
	skill := strings.TrimSpace(actionGoal)
	if skill == "" {
		skill = strings.TrimSpace(title)
	}
	payload := map[string]any{
		"question":             question,
		"question_type":        "concept",
		"public_requirements":  "请直接写出最终结论标记。",
		"check_items":          []map[string]any{{"seq": 1, "ask": "最终结论标记", "expected": expected, "weight": 1, "must_hit": true}},
		"max_score":            1,
		"item_origin":          "ai_variant",
		"practice_assumptions": "条件标记与结论标记的对应关系为离线练习设定。",
		"expected_solution":    expected,
		"task_type":            "apply",
		"discriminative_intent": map[string]any{
			"preserved_skill":      skill,
			"changed_condition":    "更换条件标记与结论标记，检验是否按公开规则判断。",
			"correct_prediction":   correct,
			"old_error_prediction": wrong,
			"observable_diff":      "正确方法写出「" + correct + "」，旧错法写出「" + wrong + "」。",
			"change_kind":          changeKind,
		},
	}
	data, _ := json.Marshal(payload)
	return string(data)
}

func facadeBlindResponse(user string) string {
	start := strings.IndexByte(user, '{')
	var public struct {
		Question      string `json:"question"`
		SourceExcerpt string `json:"source_excerpt"`
	}
	if start >= 0 {
		_ = json.Unmarshal([]byte(user[start:]), &public)
	}
	answer := facadeAnswerFromRuleQuestion(public.Question)
	if answer == "" {
		answer = facadeFindExplicitAnswer(public.SourceExcerpt)
	}
	if answer == "" && (strings.Contains(public.Question, "是否") || strings.Contains(public.Question, "吗")) {
		answer = "是"
	}
	payload := map[string]any{
		"independent_answer":  answer,
		"ambiguous":           answer == "",
		"missing_conditions":  []string{},
		"alternative_methods": []string{},
		"notes":               "仅依据公开题面与原文求解",
	}
	data, _ := json.Marshal(payload)
	return string(data)
}

type facadeFrozenSnapshot struct {
	CheckItems []struct {
		Seq      int    `json:"seq"`
		Expected string `json:"expected"`
	} `json:"check_items"`
}

func facadeFrozenGradeResponse(all, answer string) string {
	snapshotJSON := facadeJSONAfter(all, "冻结题面与评分项：")
	var snapshot facadeFrozenSnapshot
	_ = json.Unmarshal([]byte(snapshotJSON), &snapshot)
	lower := strings.ToLower(answer)
	withdraw := strings.Contains(lower, "撤回") && !strings.Contains(lower, "不撤回")
	unclear := strings.Contains(answer, "改成那个") || strings.Contains(answer, "改一下")
	guess := strings.Contains(answer, "猜的") || strings.Contains(answer, "蒙的")
	hypothesis := map[string]any{"description": "", "student_quote": "", "unknown": true}
	if idx := strings.Index(answer, "因为"); idx >= 0 {
		desc := strings.TrimSpace(answer[idx:])
		hypothesis = map[string]any{"description": desc, "student_quote": desc, "unknown": false}
	}
	items := make([]map[string]any, 0, len(snapshot.CheckItems))
	anyHit := false
	for _, item := range snapshot.CheckItems {
		status := "miss"
		hit := false
		credit := 0.0
		revisionOp := "replace"
		unclearPrompt := ""
		evidence := "回答未命中冻结评分项。"
		switch {
		case withdraw:
			status, revisionOp, evidence = "withdrawn", "withdraw", "学生明确撤回。"
		case unclear:
			status, revisionOp, unclearPrompt, evidence = "miss", "unclear", "请说明具体改成哪一项。", "修改指向不明确。"
		case item.Expected != "" && strings.Contains(answer, item.Expected):
			status, hit, credit, evidence = "hit", true, 1.0, "回答命中冻结评分项。"
			anyHit = true
		}
		items = append(items, map[string]any{
			"seq": item.Seq, "status": status, "revision_op": revisionOp,
			"hit": hit, "credit": credit, "not_asked": false,
			"evidence": evidence, "quote": answer, "unclear_prompt": unclearPrompt,
		})
	}
	payload := map[string]any{
		"items":               items,
		"feedback":            "已完成冻结评分。",
		"is_guess_unverified": guess && anyHit,
		"error_hypothesis":    hypothesis,
	}
	data, _ := json.Marshal(payload)
	return string(data)
}

func facadeAppealResponse(all, answer string) string {
	reason := facadeSectionText(all, "学生申诉理由：", "\n该题此前作答：")
	snapshotJSON := facadeJSONAfter(all, "冻结题目与评分键：")
	var snapshot facadeFrozenSnapshot
	_ = json.Unmarshal([]byte(snapshotJSON), &snapshot)
	decision := "upheld"
	rationale := "独立复核维持原判。"
	itemVoidReason := ""
	switch {
	case strings.Contains(reason, "题目有误") || strings.Contains(reason, "条件不足"):
		decision = "item_voided"
		rationale = "题目自身条件不足，裁定作废。"
		itemVoidReason = "题目条件不足。"
	case strings.Contains(reason, "语义等价") || strings.Contains(reason, "改判") || strings.Contains(reason, "误判"):
		decision = "overturned"
		rationale = "原答语义等价，改判命中。"
	}
	items := make([]map[string]any, 0, len(snapshot.CheckItems))
	for _, item := range snapshot.CheckItems {
		status := "miss"
		hit := false
		credit := 0.0
		evidence := "复核维持未命中。"
		if decision == "overturned" {
			status, hit, credit, evidence = "hit", true, 1.0, "复核确认原答命中。"
		} else if decision == "item_voided" {
			evidence = "题目作废，不计分。"
		}
		items = append(items, map[string]any{
			"seq": item.Seq, "status": status, "revision_op": "replace",
			"hit": hit, "credit": credit, "not_asked": false,
			"evidence": evidence, "quote": answer,
		})
	}
	payload := map[string]any{
		"decision":         decision,
		"rationale":        rationale,
		"items":            items,
		"item_void_reason": itemVoidReason,
	}
	data, _ := json.Marshal(payload)
	return string(data)
}

func newFacadeHarness(t *testing.T) (*Harness, *facadeStubProvider) {
	t.Helper()
	provider := &facadeStubProvider{}
	h, err := NewHarness(Config{Provider: provider, PassThreshold: 0.80})
	if err != nil {
		t.Fatalf("NewHarness: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h, provider
}

func facadeImportAndExpand(t *testing.T, h *Harness) (string, []memory.LearningTarget, []knowledge.ChapterOutline) {
	t.Helper()
	ctx := context.Background()
	outcome, err := h.ImportBytes(ctx, "rules.md", []byte(facadeTestMaterial), ingest.Options{}, knowledge.ExtractOptions{
		MaxPoints: 4, MinRubricPerPoint: 2, MaxRubricPerPoint: 4,
	})
	if err != nil {
		t.Fatalf("ImportBytes: %v", err)
	}
	if outcome.Ingest == nil || outcome.Extraction == nil || outcome.Outline == nil {
		t.Fatalf("导入结果不完整: %+v", outcome)
	}
	if outcome.Outline.AutoExpanded {
		t.Fatal("导入默认不应自动展开短讲义")
	}
	if len(outcome.Outline.Chapters) < 2 {
		t.Fatalf("导入应自动建出至少 2 章，实际 %d", len(outcome.Outline.Chapters))
	}
	coarse := 0
	for _, target := range outcome.Outline.Targets {
		if target.ExpansionState == memory.ExpansionCoarse {
			coarse++
		}
	}
	if coarse == 0 {
		t.Fatalf("导入后应保留粗粒度章节目标: %+v", outcome.Outline.Targets)
	}
	sourceID := outcome.Extraction.Source.ID
	var expanded []memory.LearningTarget
	for _, chapter := range outcome.Outline.Chapters {
		targets, err := h.ExpandChapterTargets(ctx, sourceID, chapter.Chapter, knowledge.TargetExpandOptions{})
		if err != nil {
			t.Fatalf("ExpandChapterTargets(%s): %v", chapter.Chapter, err)
		}
		if len(targets) < 2 {
			t.Fatalf("章节 %s 展开目标不足 2 个: %d", chapter.Chapter, len(targets))
		}
		for _, target := range targets {
			if target.ExpansionState != memory.ExpansionExpanded {
				t.Fatalf("章节 %s 目标未展开: %+v", chapter.Chapter, target)
			}
		}
		expanded = append(expanded, targets...)
	}
	return sourceID, expanded, outcome.Outline.Chapters
}

func TestTutorFacadeImportExpandExplainAndVariant(t *testing.T) {
	ctx := context.Background()
	h, provider := newFacadeHarness(t)
	sourceID, targets, _ := facadeImportAndExpand(t, h)

	var originalTarget *memory.LearningTarget
	for i := range targets {
		if targets[i].OriginalQuestion != nil {
			originalTarget = &targets[i]
			break
		}
	}
	if originalTarget == nil {
		t.Fatalf("章节展开应保留资料原题: %+v", targets)
	}
	originalQuestion := originalTarget.OriginalQuestion.Question
	if originalQuestion != "按由近到远甲、乙、乙、甲、甲，取 K=3，预测结果？" {
		t.Fatalf("原题问法被改写: %q", originalQuestion)
	}
	if originalTarget.OriginalQuestion.Answer != "乙" || originalTarget.OriginalQuestion.QuestionNo == "" {
		t.Fatalf("原题答案或题号未保留: %+v", originalTarget.OriginalQuestion)
	}

	session, err := h.StartStudySession(sourceID, "门面测试")
	if err != nil {
		t.Fatalf("StartStudySession: %v", err)
	}

	explain, err := h.ExplainTarget(ctx, pedagogy.ExplainTargetRequest{
		SessionID: session.ID, TargetID: originalTarget.ID,
	})
	if err != nil {
		t.Fatalf("ExplainTarget: %v", err)
	}
	if explain.CanDo == "" || explain.Explanation == "" || explain.Example == "" {
		t.Fatalf("讲解结果不完整: %+v", explain)
	}
	if explain.Example == originalQuestion || strings.Contains(explain.Example, originalQuestion) {
		t.Fatalf("教学短例不得照抄资料原题: %q", explain.Example)
	}

	followUp, err := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
		SessionID: session.ID, SourceID: sourceID, TargetID: originalTarget.ID,
		Mode: memory.ModeExplain, Question: "为什么先确定参与范围？",
	})
	if err != nil {
		t.Fatalf("FollowUpAsk: %v", err)
	}
	if strings.TrimSpace(followUp.Reply) == "" || strings.Contains(followUp.Reply, originalQuestion) {
		t.Fatalf("追问回复为空或重复原题: %q", followUp.Reply)
	}

	diag, err := h.StartSingleActivity(ctx, pedagogy.StartSingleActivityRequest{
		SessionID: session.ID, TargetID: originalTarget.ID,
		Kind: memory.ActivitySingleDiagnostic, Mode: memory.ModeAssessment,
		PreferOriginal: true, RequireBlindSolve: true,
	})
	if err != nil {
		t.Fatalf("StartSingleActivity(diagnostic): %v", err)
	}
	if diag.CurrentItem == nil || diag.CurrentSnapshot == nil || diag.CurrentSnapshot.Question != originalQuestion {
		t.Fatalf("优先原题摸底未冻结原题: %+v", diag)
	}
	diagResult, err := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
		ItemID: diag.CurrentItem.ID, RawAnswer: "乙", OpKey: "facade-diag-correct",
	})
	if err != nil {
		t.Fatalf("SubmitItemAttempt: %v", err)
	}
	if !diagResult.Passed || diagResult.Independence != memory.IndepIndependent {
		t.Fatalf("原题摸底应独立通过: %+v", diagResult)
	}

	variant, intent, err := h.GenerateDiscriminativeVariant(ctx, pedagogy.VariantRequest{
		SessionID: session.ID, TargetID: originalTarget.ID,
		ChangeKind: "discrimination", RequireBlindSolve: true,
	})
	if err != nil {
		t.Fatalf("GenerateDiscriminativeVariant: %v", err)
	}
	if strings.TrimSpace(variant.Question) == "" || variant.BlindSolveSummary == nil || !variant.BlindSolveSummary.Agreed {
		t.Fatalf("变题未通过盲解: %+v", variant)
	}
	if intent.CorrectPrediction == "" || intent.OldErrorPrediction == "" ||
		intent.CorrectPrediction == intent.OldErrorPrediction || intent.ChangeKind != "discrimination" {
		t.Fatalf("辨别力意图不完整: %+v", intent)
	}

	practice, err := h.StartSingleActivity(ctx, pedagogy.StartSingleActivityRequest{
		SessionID: session.ID, TargetID: targets[len(targets)-1].ID,
		Kind: memory.ActivitySinglePractice, Mode: memory.ModePractice, RequireBlindSolve: true,
	})
	if err != nil {
		t.Fatalf("StartSingleActivity(practice): %v", err)
	}
	if err := h.SaveItemDraft(practice.CurrentItem.ID, "草稿：先圈定参与范围", practice.CurrentItem.DraftRevision); err != nil {
		t.Fatalf("SaveItemDraft: %v", err)
	}
	resumed, err := h.ResumeActivity(practice.ActivityID)
	if err != nil {
		t.Fatalf("ResumeActivity: %v", err)
	}
	if resumed.CurrentItem == nil || resumed.CurrentItem.ID != practice.CurrentItem.ID {
		t.Fatalf("恢复题位不一致: %+v", resumed)
	}
	if resumed.DraftText != "草稿：先圈定参与范围" || resumed.ResumeState == "" {
		t.Fatalf("恢复草稿或状态失败: draft=%q state=%q", resumed.DraftText, resumed.ResumeState)
	}
	if len(provider.calls) == 0 {
		t.Fatal("门面流程应实际调用模型供应商")
	}
}

func TestTutorFacadeExamAppealAndMigration(t *testing.T) {
	ctx := context.Background()
	h, _ := newFacadeHarness(t)
	sourceID, targets, _ := facadeImportAndExpand(t, h)
	session, err := h.StartStudySession(sourceID, "整卷与申诉")
	if err != nil {
		t.Fatalf("StartStudySession: %v", err)
	}

	plan, planActivity, err := h.PlanExam(ctx, pedagogy.ExamPlanRequest{
		SessionID: session.ID, SourceIDs: []string{sourceID},
		Kind: memory.ActivityComprehensiveExam, TimeLimitSec: 1800,
		HelpPolicy: memory.HelpWarnBefore, RequireBlindSolve: true,
	})
	if err != nil {
		t.Fatalf("PlanExam: %v", err)
	}
	if plan.ActivityID == "" || planActivity.ID != plan.ActivityID || planActivity.Lifecycle != memory.LifecyclePlanning {
		t.Fatalf("组卷计划未正确保存: plan=%+v activity=%+v", plan, planActivity)
	}
	if plan.PlannedQuestionCount < 2 || len(plan.CoveredTargetIDs) < 2 {
		t.Fatalf("计划题量不足: %+v", plan)
	}

	activity, items, err := h.ConfirmAndFreezeExam(ctx, plan.ActivityID, pedagogy.ExamAdjustments{RequireBlindSolve: true})
	if err != nil {
		t.Fatalf("ConfirmAndFreezeExam: %v", err)
	}
	if len(items) < 2 || activity.Lifecycle != memory.LifecycleActive {
		t.Fatalf("整卷未冻结: lifecycle=%s items=%d", activity.Lifecycle, len(items))
	}

	expectedByItem := make(map[string]string, len(items))
	for _, item := range items {
		var snapshot pedagogy.FrozenItemSnapshot
		if err := json.Unmarshal([]byte(item.FrozenSnapshotJSON), &snapshot); err != nil {
			t.Fatalf("解析冻结快照失败: %v", err)
		}
		if len(snapshot.CheckItems) == 0 || strings.TrimSpace(snapshot.CheckItems[0].Expected) == "" {
			t.Fatalf("冻结题缺少评分项: %+v", snapshot)
		}
		expectedByItem[item.ID] = snapshot.CheckItems[0].Expected
	}
	drafts := make(map[string]string, len(items))
	drafts[items[0].ID] = expectedByItem[items[0].ID]
	drafts[items[1].ID] = "错误答案"
	drafts[items[2].ID] = "错误答案"
	for i := 3; i < len(items); i++ {
		drafts[items[i].ID] = expectedByItem[items[i].ID]
	}
	debrief, err := h.SubmitExam(ctx, pedagogy.SubmitExamRequest{
		ActivityID: activity.ID, OpKey: "facade-exam-submit", Drafts: drafts,
	})
	if err != nil {
		t.Fatalf("SubmitExam: %v", err)
	}
	if !debrief.FullyGraded || debrief.ScoreTotal <= 0 || debrief.ScoreEarned <= 0 || debrief.ScoreEarned >= debrief.ScoreTotal {
		t.Fatalf("整卷讲评分数不符: %+v", debrief)
	}
	debriefAgain, err := h.SubmitExam(ctx, pedagogy.SubmitExamRequest{
		ActivityID: activity.ID, OpKey: "facade-exam-submit", Drafts: drafts,
	})
	if err != nil {
		t.Fatalf("重复 SubmitExam: %v", err)
	}
	if debriefAgain.ScoreEarned != debrief.ScoreEarned {
		t.Fatalf("重复交卷不应改变成绩: %.2f -> %.2f", debrief.ScoreEarned, debriefAgain.ScoreEarned)
	}

	resumedExam, err := h.ResumeActivity(activity.ID)
	if err != nil {
		t.Fatalf("ResumeActivity(exam): %v", err)
	}
	if resumedExam.ActivityID != activity.ID || len(resumedExam.Items) != len(items) || resumedExam.ResumeState == "" {
		t.Fatalf("整卷恢复结果不完整: %+v", resumedExam)
	}

	failedItems := []memory.ActivityItem{items[1], items[2]}
	priorScore := debrief.ScoreEarned
	for index, failedItem := range failedItems {
		attempts, err := h.ListAttemptsByItem(failedItem.ID)
		if err != nil || len(attempts) == 0 {
			t.Fatalf("读取失分题作答失败: err=%v attempts=%d", err, len(attempts))
		}
		reason := "我的回答语义等价，应该改判"
		if index == 1 {
			reason = "题目有误，条件不足，要求复核"
		}
		appeal, err := h.FileAppeal(ctx, pedagogy.FileAppealRequest{
			ActivityID: activity.ID, ItemID: failedItem.ID, AttemptID: attempts[len(attempts)-1].ID,
			StudentReason: reason, ReviewOldAnswer: true,
		})
		if err != nil {
			t.Fatalf("FileAppeal(%d): %v", index, err)
		}
		commit, err := h.ResolveAppeal(ctx, pedagogy.ResolveAppealRequest{
			AppealID: appeal.ID, IndependentReview: true,
		})
		if err != nil {
			t.Fatalf("ResolveAppeal(%d): %v", index, err)
		}
		if index == 0 {
			if commit.Appeal.Status != memory.AppealOverturned ||
				commit.Appeal.NewScore <= commit.Appeal.PriorScore ||
				commit.Evidence == nil || !commit.Evidence.Passed {
				t.Fatalf("语义申诉未改判: %+v", commit)
			}
		} else {
			if commit.Appeal.Status != memory.AppealItemVoided ||
				commit.Item.ItemStatus != memory.ItemVoided || commit.Appeal.NewScore != 0 {
				t.Fatalf("题目有误申诉未作废: %+v", commit)
			}
		}
	}
	afterAppeals, err := h.BuildExamDebrief(ctx, activity.ID)
	if err != nil {
		t.Fatalf("BuildExamDebrief(after appeals): %v", err)
	}
	if afterAppeals.ScoreEarned <= priorScore {
		t.Fatalf("申诉改判后整卷得分未提升: %.2f -> %.2f", priorScore, afterAppeals.ScoreEarned)
	}

	beforeTag, err := h.GetLearningTarget(targets[0].ID)
	if err != nil {
		t.Fatalf("GetLearningTarget: %v", err)
	}
	if err := h.SetPersonalTargetTag(targets[0].ID, memory.PersonalTagManualKnown, "个人标记"); err != nil {
		t.Fatalf("SetPersonalTargetTag: %v", err)
	}
	afterTag, err := h.GetLearningTarget(targets[0].ID)
	if err != nil {
		t.Fatalf("GetLearningTarget(after tag): %v", err)
	}
	if afterTag.PersonalTag != memory.PersonalTagManualKnown || afterTag.PersonalNote != "个人标记" {
		t.Fatalf("个人标记未保存: %+v", afterTag)
	}
	if afterTag.SemanticVersion != beforeTag.SemanticVersion {
		t.Fatalf("个人标记不应改变语义版本: %d -> %d", beforeTag.SemanticVersion, afterTag.SemanticVersion)
	}

	switchResult, err := h.SwitchTeachingMode(ctx, pedagogy.TeachingModeSwitchRequest{
		SessionID: session.ID, TargetID: targets[0].ID, Intent: "diagnostic",
	})
	if err != nil {
		t.Fatalf("SwitchTeachingMode: %v", err)
	}
	if switchResult.Mode != memory.ModeAssessment || switchResult.Message == "" {
		t.Fatalf("显式直接考切换不符: %+v", switchResult)
	}

	migration, err := h.MigrateSourceRevision(ctx, sourceID, "rules-v2.md", []byte(facadeTestMaterialV2), ingest.Options{}, knowledge.TargetExpandOptions{})
	if err != nil {
		t.Fatalf("MigrateSourceRevision: %v", err)
	}
	if migration.Source.Revision < 2 {
		t.Fatalf("修订后资料版本未递增: %+v", migration.Source)
	}
	if len(migration.Targets) < 2 || len(migration.ChangedTargets) == 0 || len(migration.ChangedTargetIDs) == 0 {
		t.Fatalf("资料修订未迁移目标语义版本: %+v", migration)
	}
	changed := false
	for _, target := range migration.ChangedTargets {
		if target.SemanticVersion > 1 {
			changed = true
			break
		}
	}
	if !changed {
		t.Fatalf("变更目标未提升语义版本: %+v", migration.ChangedTargets)
	}
}
