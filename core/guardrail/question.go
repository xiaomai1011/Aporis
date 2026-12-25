package guardrail

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// QuestionItemSpec 是题目质量护栏消费的轻量评分键视图，
// 独立于 pedagogy 包以避免循环依赖。
type QuestionItemSpec struct {
	Seq      int
	Ask      string
	Expected string
	MustHit  bool
}

// QuestionCheckInput 是待质检题目与覆盖清单。
type QuestionCheckInput struct {
	Question     string
	QuestionType string
	CheckItems   []QuestionItemSpec
}

// StrictQuestionInput 是新计分题发布路径的严格输入。
// 同时支持直接填写题目字段或通过嵌入的 QuestionCheckInput 传入。
type StrictQuestionInput struct {
	QuestionCheckInput

	Question     string
	QuestionType string
	CheckItems   []QuestionItemSpec

	MaxScore                      float64
	DeclaredFields                []DeclaredField
	SourceTables                  []StructuredTable
	MultiSolutionFlag             bool
	InsufficientConditionFlag     bool
	RequireExplicitZeroViolations bool
}

// ExamItemCheckInput 描述整卷中的一道题及其公开文本和隐藏评分项。
type ExamItemCheckInput struct {
	Seq            int
	ID             string
	Question       string
	Stem           string
	Hint           string
	Hints          []string
	PresetAnalysis string
	PreAnalysis    string
	Analysis       string
	Explanation    string
	CheckItems     []QuestionItemSpec
}

// ExamCheckIssue 描述整卷重复题干或跨题泄题问题。
type ExamCheckIssue struct {
	Type         string
	Kind         string
	Rule         string
	FirstIndex   int
	SecondIndex  int
	SourceIndex  int
	TargetIndex  int
	ItemIndex    int
	RelatedIndex int
	Similarity   float64
	Expected     string
	Detail       string
	Message      string
}

// metaLeakPhrases 是模型容易塞进题干的 AI 自身规范/公文模板串台词。
var metaLeakPhrases = []string{
	"标注原文出处", "标注页码", "页码/段落", "待核实", "作答要求", "【简答题】", "【考察题】",
}

// clozeSlotPattern 同时识别全角/半角空白槽位：
// 「（ ？ ）」「（ ？ ，学院名称）」「( ? )」。
var clozeSlotPattern = regexp.MustCompile(`（\s*[？?][^）]{0,16}）|\(\s*[？?][^)]{0,16}\)`)

// leadingSeqPattern 匹配句首序号，如「1.」「2、」「①」「（1）」。
var leadingSeqPattern = regexp.MustCompile(`^(?:\s*(?:\d+\s*[.、)）]|[①-⑳]|[（(]\s*\d+\s*[）)]))+`)

const (
	clozePlaceholder    = "\x00"
	clozeMaxAnswerRunes = 16
	clozeMinContext     = 6
	questionMaxItems    = 4
)

func stripWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// hasRawUnderscores 检测非代码区域（忽略 ``` / ~~~ 围栏与行内反引号）中的连续 3+ ASCII 下划线。
func hasRawUnderscores(s string) bool {
	if !strings.Contains(s, "___") {
		return false
	}
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	inFence := false
	var fenceChar byte
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if inFence {
			if len(trimmed) >= 3 && trimmed[0] == fenceChar && trimmed[1] == fenceChar && trimmed[2] == fenceChar {
				inFence = false
				fenceChar = 0
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = true
			fenceChar = trimmed[0]
			continue
		}
		if lineHasRawUnderscores(line) {
			return true
		}
	}
	return false
}

func lineHasRawUnderscores(line string) bool {
	runes := []rune(line)
	codeTicks := 0
	i := 0
	for i < len(runes) {
		r := runes[i]
		if r == '`' {
			j := i
			for j < len(runes) && runes[j] == '`' {
				j++
			}
			runLen := j - i
			if codeTicks == 0 {
				codeTicks = runLen
			} else if runLen == codeTicks {
				codeTicks = 0
			}
			i = j
			continue
		}
		if r == '_' && codeTicks == 0 {
			j := i
			for j < len(runes) && runes[j] == '_' {
				j++
			}
			if j-i >= 3 {
				return true
			}
			i = j
			continue
		}
		i++
	}
	return false
}

// ValidateQuestion 执行纯 Go 确定性的题目质量检查（0 额外延迟）。
func ValidateQuestion(in QuestionCheckInput) CheckResult {
	res := CheckResult{RuneCount: utf8.RuneCountInString(in.Question)}
	add := func(rule, detail string) {
		res.Violations = append(res.Violations, Violation{Rule: rule, Layer: layer1, Detail: detail})
	}

	if strings.TrimSpace(in.Question) == "" {
		add("empty_question", "题干为空")
	}

	for _, phrase := range metaLeakPhrases {
		if strings.Contains(in.Question, phrase) {
			add("meta_leak", "题干包含 AI 规范/模板串台词: "+phrase)
			break
		}
	}

	if hasRawUnderscores(in.Question) {
		add("raw_underscores", "题干非代码区包含连续 3 个及以上 ASCII 下划线 ___，请改用「（ ？ ）」槽位")
	}

	// 仅当检测到至少 1 个空白槽位时，执行填空质量检测。
	slots := clozeSlotPattern.FindAllStringIndex(in.Question, -1)
	if len(slots) > 0 {
		if len(in.CheckItems) > 0 && len(slots) != len(in.CheckItems) {
			add("cloze_count_mismatch", fmt.Sprintf("空白槽位 %d 个与 check_items %d 条不一一对应", len(slots), len(in.CheckItems)))
		}

		placeholderText := clozeSlotPattern.ReplaceAllString(in.Question, clozePlaceholder)
		sentences := strings.FieldsFunc(placeholderText, func(r rune) bool {
			switch r {
			case '。', '！', '；', '\n', '!', ';':
				return true
			}
			return false
		})
		for _, sentence := range sentences {
			if !strings.Contains(sentence, clozePlaceholder) {
				continue
			}
			seg := leadingSeqPattern.ReplaceAllString(sentence, "")
			seg = strings.ReplaceAll(seg, clozePlaceholder, "")
			ctxRunes := 0
			for _, r := range seg {
				if unicode.IsLetter(r) || unicode.IsDigit(r) {
					ctxRunes++
				}
			}
			if ctxRunes < clozeMinContext {
				trimmed := strings.TrimSpace(sentence)
				if r := []rune(trimmed); len(r) > 30 {
					trimmed = string(r[:30]) + "…"
				}
				add("ambiguous_cloze", fmt.Sprintf("含槽位句子的有效上下文仅 %d 字（<%d），属于悬空整句挖空: %q", ctxRunes, clozeMinContext, trimmed))
				break
			}
		}

		if len(slots) == len(in.CheckItems) {
			for _, it := range in.CheckItems {
				exp := stripWhitespace(it.Expected)
				n := utf8.RuneCountInString(exp)
				if n > clozeMaxAnswerRunes {
					add("cloze_answer_too_long", fmt.Sprintf("第 %d 条参考答案去除空白后 %d 字（>%d），长句解释不能塞进填空槽，请改用直接问答题或收窄为短词", it.Seq, n, clozeMaxAnswerRunes))
					break
				}
			}
		}
	}

	for _, it := range in.CheckItems {
		exp := stripWhitespace(it.Expected)
		if utf8.RuneCountInString(exp) >= 3 && strings.Contains(it.Ask, exp) {
			add("ask_spoiler", fmt.Sprintf("第 %d 条公开维度名 ask 泄露了隐藏参考答案 %q", it.Seq, exp))
		}
	}

	if len(in.CheckItems) > questionMaxItems {
		add("too_many_items", fmt.Sprintf("check_items 共 %d 条，单题最多 %d 条原子考察项", len(in.CheckItems), questionMaxItems))
	}

	res.Allowed = len(res.Violations) == 0
	return res
}

func strictQuestionBase(in StrictQuestionInput) QuestionCheckInput {
	if strings.TrimSpace(in.Question) != "" ||
		strings.TrimSpace(in.QuestionType) != "" ||
		in.CheckItems != nil {
		return QuestionCheckInput{
			Question:     in.Question,
			QuestionType: in.QuestionType,
			CheckItems:   in.CheckItems,
		}
	}
	return in.QuestionCheckInput
}

// ValidateQuestionStrict 在全部现有规则之外执行零违规发布门槛与结构化字段核对。
func ValidateQuestionStrict(in StrictQuestionInput) CheckResult {
	base := strictQuestionBase(in)
	res := ValidateQuestion(base)
	add := func(rule, detail string) {
		res.Violations = append(res.Violations, Violation{Rule: rule, Layer: layer1, Detail: detail})
	}

	if len(base.CheckItems) == 0 {
		add("empty_check_items", "计分题必须至少包含一条 check_items")
	}
	if math.IsNaN(in.MaxScore) || in.MaxScore <= 0 {
		add("invalid_max_score", "计分题 MaxScore 必须大于 0")
	}
	seenSeq := make(map[int]bool, len(base.CheckItems))
	for index, item := range base.CheckItems {
		if strings.TrimSpace(item.Ask) == "" {
			add("invalid_check_item", fmt.Sprintf("第 %d 条 check_item 的 Ask 为空", index+1))
		}
		if strings.TrimSpace(item.Expected) == "" {
			add("invalid_check_item", fmt.Sprintf("第 %d 条 check_item 的 Expected 为空", index+1))
		}
		if seenSeq[item.Seq] {
			add("invalid_check_item", fmt.Sprintf("check_item 的 Seq %d 重复", item.Seq))
		}
		seenSeq[item.Seq] = true
	}
	if in.MultiSolutionFlag {
		add("multi_solution", "盲解或生成阶段已标记题目存在多解")
	}
	if in.InsufficientConditionFlag {
		add("insufficient_condition", "盲解或生成阶段已标记题目条件不足")
	}
	if len(in.DeclaredFields) > 0 && len(in.SourceTables) > 0 {
		tableCheck := ValidateDeclaredFieldsAgainstTables(in.DeclaredFields, in.SourceTables)
		res.Violations = append(res.Violations, tableCheck.Violations...)
	}

	res.Allowed = len(res.Violations) == 0
	return res
}

func normalizeExamText(s string) string {
	s = leadingSeqPattern.ReplaceAllString(strings.TrimSpace(s), "")
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func examTokenSimilarity(first, second string) float64 {
	a := tokenize(normalizeExamText(first))
	b := tokenize(normalizeExamText(second))
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	intersection := 0
	for token := range a {
		if _, ok := b[token]; ok {
			intersection++
		}
	}
	union := len(a) + len(b) - intersection
	if union == 0 {
		return 0
	}
	return float64(intersection) / float64(union)
}

func examItemStem(item ExamItemCheckInput) string {
	if strings.TrimSpace(item.Question) != "" {
		return item.Question
	}
	return item.Stem
}

func examItemPublicContext(item ExamItemCheckInput) string {
	parts := []string{
		examItemStem(item),
		item.Hint,
		strings.Join(item.Hints, "\n"),
		item.PresetAnalysis,
		item.PreAnalysis,
		item.Analysis,
		item.Explanation,
	}
	return strings.Join(parts, "\n")
}

func examHiddenExpected(item ExamItemCheckInput) []string {
	values := make([]string, 0, len(item.CheckItems))
	for _, checkItem := range item.CheckItems {
		if value := strings.TrimSpace(checkItem.Expected); value != "" {
			values = append(values, value)
		}
	}
	return values
}

func isNontrivialExamExpected(expected string) bool {
	return utf8.RuneCountInString(normalizeExamText(expected)) >= 2
}

func examAllASCIIAlnum(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

func sourceContainsExpected(source, expected string) bool {
	normSource := normalizeExamText(source)
	normExpected := normalizeExamText(expected)
	if normExpected == "" || !strings.Contains(normSource, normExpected) {
		return false
	}
	if !examAllASCIIAlnum(normExpected) {
		return true
	}
	if len(tokenize(expected)) == 1 {
		_, ok := tokenize(source)["w:"+normExpected]
		return ok
	}
	return true
}

// CheckExamDuplicatesAndSpoilers 检查整卷重复题干与前题向后题泄露隐藏答案。
func CheckExamDuplicatesAndSpoilers(items []ExamItemCheckInput) []ExamCheckIssue {
	if len(items) < 2 {
		return nil
	}
	var issues []ExamCheckIssue
	for i := 0; i < len(items); i++ {
		first := examItemStem(items[i])
		normFirst := normalizeExamText(first)
		for j := i + 1; j < len(items); j++ {
			second := examItemStem(items[j])
			normSecond := normalizeExamText(second)
			similarity := examTokenSimilarity(first, second)
			if (normFirst != "" && normFirst == normSecond) || similarity >= 0.85 {
				detail := fmt.Sprintf("第 %d 题与第 %d 题题干重复或高度相似（重合率 %.2f）", i+1, j+1, similarity)
				issues = append(issues, ExamCheckIssue{
					Type:         "duplicate_question",
					Kind:         "duplicate_question",
					Rule:         "duplicate_question",
					FirstIndex:   i,
					SecondIndex:  j,
					SourceIndex:  i,
					TargetIndex:  j,
					ItemIndex:    i,
					RelatedIndex: j,
					Similarity:   similarity,
					Detail:       detail,
					Message:      detail,
				})
			}
		}
	}

	for i := 0; i < len(items); i++ {
		source := examItemPublicContext(items[i])
		for j := i + 1; j < len(items); j++ {
			bestRatio := 0.0
			leakedExpected := ""
			for _, expected := range examHiddenExpected(items[j]) {
				if !isNontrivialExamExpected(expected) {
					continue
				}
				ratio := overlapRatio(normalizeExamText(source), normalizeExamText(expected))
				if sourceContainsExpected(source, expected) || ratio >= 0.70 {
					if ratio >= bestRatio || leakedExpected == "" {
						bestRatio = ratio
						leakedExpected = expected
					}
				}
			}
			if leakedExpected == "" {
				continue
			}
			detail := fmt.Sprintf("第 %d 题的题干/提示/预置解析泄露了第 %d 题的隐藏答案 %q", i+1, j+1, leakedExpected)
			issues = append(issues, ExamCheckIssue{
				Type:         "cross_item_spoiler",
				Kind:         "cross_item_spoiler",
				Rule:         "cross_item_spoiler",
				FirstIndex:   i,
				SecondIndex:  j,
				SourceIndex:  i,
				TargetIndex:  j,
				ItemIndex:    i,
				RelatedIndex: j,
				Similarity:   bestRatio,
				Expected:     leakedExpected,
				Detail:       detail,
				Message:      detail,
			})
		}
	}
	return issues
}
