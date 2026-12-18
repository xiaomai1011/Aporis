package guardrail

import (
	"fmt"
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
