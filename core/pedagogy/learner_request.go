package pedagogy

import (
	"regexp"
	"strings"
	"unicode"
)

// 学生原始要求（LearnerRequest）在第一版只抽取可程序校验的硬条件：
// 题型、必须保留的情境/术语，以及明确要求排除的术语。其余要求仍通过
// 原始要求文本传递给模型，避免只针对某个样例写死词表。

const (
	learnerQuestionSingleChoice   = "single_choice"
	learnerQuestionMultipleChoice = "multiple_choice"
	learnerQuestionChoice         = "choice"
	learnerQuestionTrueFalse      = "true_false"
)

type learnerRequestConstraints struct {
	Raw            string
	QuestionType   string
	RequiredTerms  []string
	ForbiddenTerms []string
}

var (
	learnerScenarioPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?:用|以|拿|借助)\s*[“「『"']?([^，。！？?、,;；\s“”」』"']{1,24}?)[”」』"']?(?:来|作为|作)?(?:举例|为例|作例|造句|说明)`),
		regexp.MustCompile(`(?:结合|围绕|设定在|放在)\s*[“「『"']?([^，。！？?、,;；的\s“”」』"']{1,24})[”」』"']?\s*的?\s*(?:情境|场景|例子里|例子中)`),
	}
	learnerAboutPattern   = regexp.MustCompile(`关于\s*[“「『"']?([^，。！？?、,;；的\s“”」』"']{1,24})[”」』"']?`)
	learnerTopicPattern   = regexp.MustCompile(`(?:练|考|做|出)(?:一?[道个])\s*[“「『"']?([^\s，。！？?、,;；的“”」』"']{2,24})[”」』"']?\s*(?:的)?\s*(?:[单多]?选择题|判断题|填空题|简答题|计算题|题)`)
	learnerExcludePattern = regexp.MustCompile(`(?:避免|排除|跳过|不要|不用|不需要|无需|不必|别|不)\s*(?:再)?\s*(?:用|考|涉及|包含|包括|出现)?\s*([^，。！？?、,;；\s的题]{1,16})`)
	learnerASCIIToken     = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+#._-]{1,20}`)
	learnerOptionMarker   = regexp.MustCompile(`(?m)(?:^|[\s，,；;。])(?:[（(]\s*([A-FＡ-Ｆ])\s*[)）]|([A-FＡ-Ｆ])\s*[\.、．:：)）])`)
)

func parseLearnerRequest(raw string) learnerRequestConstraints {
	raw = strings.TrimSpace(raw)
	constraints := learnerRequestConstraints{Raw: raw}
	if raw == "" {
		return constraints
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.Contains(lower, "多选") || strings.Contains(lower, "多项选择") || strings.Contains(lower, "不定项"):
		constraints.QuestionType = learnerQuestionMultipleChoice
	case strings.Contains(lower, "单选") || strings.Contains(lower, "单项选择"):
		constraints.QuestionType = learnerQuestionSingleChoice
	case strings.Contains(lower, "选择题") || regexp.MustCompile(`选择[^，。！？?]{0,8}题`).MatchString(lower):
		constraints.QuestionType = learnerQuestionChoice
	case strings.Contains(lower, "判断题") || strings.Contains(lower, "判断对错"):
		constraints.QuestionType = learnerQuestionTrueFalse
	}

	required := make([]string, 0, 4)
	for _, pattern := range learnerScenarioPatterns {
		if m := pattern.FindStringSubmatch(raw); len(m) == 2 {
			if term := cleanLearnerTerm(m[1]); term != "" {
				required = append(required, term)
			}
		}
	}
	if m := learnerAboutPattern.FindStringSubmatch(raw); len(m) == 2 {
		if term := cleanLearnerTerm(m[1]); term != "" {
			required = append(required, term)
		}
	}
	if m := learnerTopicPattern.FindStringSubmatch(raw); len(m) == 2 {
		if term := cleanLearnerTerm(m[1]); term != "" {
			// 「关于……」已由 learnerAboutPattern 提取主题，这里去掉引导词，
			// 避免把“关于最短路径问题”截成“关于最短路径问”重复加入必含项。
			for _, prefix := range []string{"关于", "有关", "围绕"} {
				if strings.HasPrefix(term, prefix) {
					term = cleanLearnerTerm(strings.TrimPrefix(term, prefix))
					break
				}
			}
			if term != "" {
				required = append(required, term)
			}
		}
	}
	for _, token := range learnerASCIIToken.FindAllString(raw, -1) {
		if term := cleanLearnerTerm(token); term != "" {
			required = append(required, term)
		}
	}

	forbidden := make([]string, 0, 2)
	for _, m := range learnerExcludePattern.FindAllStringSubmatch(raw, -1) {
		if len(m) != 2 {
			continue
		}
		captured := cleanLearnerTerm(m[1])
		if captured == "" {
			continue
		}
		for _, part := range regexp.MustCompile(`[和与及/、]`).Split(captured, -1) {
			if term := cleanLearnerTerm(part); term != "" {
				forbidden = append(forbidden, term)
			}
		}
	}

	constraints.ForbiddenTerms = dedupLearnerTerms(forbidden)
	forbiddenSet := make(map[string]bool, len(constraints.ForbiddenTerms))
	for _, term := range constraints.ForbiddenTerms {
		forbiddenSet[normalizeLearnerMatch(term)] = true
	}
	filtered := make([]string, 0, len(required))
	for _, term := range required {
		norm := normalizeLearnerMatch(term)
		if norm == "" || forbiddenSet[norm] {
			continue
		}
		conflict := false
		for forbidden := range forbiddenSet {
			if forbidden != "" && (strings.Contains(norm, forbidden) || strings.Contains(forbidden, norm)) {
				conflict = true
				break
			}
		}
		if !conflict {
			filtered = append(filtered, term)
		}
	}
	constraints.RequiredTerms = dedupLearnerTerms(filtered)
	return constraints
}

func cleanLearnerTerm(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\"'“”‘’「」『』《》()（）[]【】,，。.;；:：!！?？")
	return strings.TrimSpace(s)
}

func normalizeLearnerMatch(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func dedupLearnerTerms(terms []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(terms))
	for _, term := range terms {
		norm := normalizeLearnerMatch(term)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, term)
	}
	return out
}

func countLearnerChoiceOptions(question string) int {
	seen := map[string]bool{}
	for _, m := range learnerOptionMarker.FindAllStringSubmatch(question, -1) {
		letter := ""
		for _, group := range m[1:] {
			if group != "" {
				letter = group
				break
			}
		}
		if letter != "" {
			seen[strings.ToUpper(letter)] = true
		}
	}
	return len(seen)
}

func learnerRequestIssues(raw string, snapshot FrozenItemSnapshot) []string {
	constraints := parseLearnerRequest(raw)
	if constraints.Raw == "" {
		return nil
	}
	issues := make([]string, 0, 2)
	question := normalizeLearnerMatch(snapshot.Question)
	for _, term := range constraints.RequiredTerms {
		norm := normalizeLearnerMatch(term)
		if norm != "" && !strings.Contains(question, norm) {
			issues = append(issues, "题面缺少学生要求保留的内容「"+term+"」")
		}
	}
	for _, term := range constraints.ForbiddenTerms {
		norm := normalizeLearnerMatch(term)
		if norm != "" && strings.Contains(question, norm) {
			issues = append(issues, "题面出现学生要求排除的内容「"+term+"」")
		}
	}
	switch constraints.QuestionType {
	case learnerQuestionSingleChoice, learnerQuestionMultipleChoice, learnerQuestionChoice:
		if constraints.QuestionType == learnerQuestionSingleChoice &&
			(strings.Contains(question, "多选") || strings.Contains(question, "多项选择") || strings.Contains(question, "不定项") || snapshot.QuestionType == learnerQuestionMultipleChoice) {
			issues = append(issues, "学生要求单选，题面却要求多选")
		}
		if countLearnerChoiceOptions(snapshot.Question) < 2 {
			issues = append(issues, "题面缺少学生要求的选项（至少 A、B 两项）")
		}
	case learnerQuestionTrueFalse:
		if !strings.Contains(snapshot.Question, "判断") && !strings.Contains(snapshot.Question, "对错") && !strings.Contains(snapshot.Question, "是否正确") {
			issues = append(issues, "题面缺少判断题的明确判断要求")
		}
	}
	return issues
}

func formatLearnerRequestIssues(issues []string) string {
	return strings.Join(issues, "；")
}
