package pedagogy

import (
	"context"
	"strings"

	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/llm"
)

// StudyPlan is the minimal legacy follow-up routing struct kept solely for
// backwards compatibility with legacy FollowUpAsk callers.
// All v2 capability routing lives in v2_agent.go & v2_tools.go with ZERO Chinese NL intent regexes.
type StudyPlan struct {
	Tool          string
	Query         string
	Code          string
	Unavailable   bool
	ModelSelected bool
}

const (
	studyPlanToolLesson    = "lesson"
	studyPlanToolCalculate = "calculate"
	studyPlanToolCode      = "code"
	studyPlanToolSearch    = "search"
	studyPlanToolReview    = "review"
	StudyPlanPractice      = "practice"
	StudyPlanPaper         = "paper"
)

// PlanStudy performs minimal deterministic local routing (fenced Starlark code
// or privacy-sanitized public search query) with ZERO Chinese NL intent regexes.
func PlanStudy(ctx context.Context, _ llm.Provider, question string, canSearch bool) StudyPlan {
	if ctx != nil && ctx.Err() != nil {
		return StudyPlan{Tool: studyPlanToolLesson}
	}
	raw := strings.TrimSpace(question)
	if raw == "" {
		return StudyPlan{Tool: studyPlanToolLesson}
	}
	if code, ok := extractSingleFencedCode(raw); ok {
		return StudyPlan{Tool: studyPlanToolCode, Code: code}
	}
	pq := grounding.AnalyzePublicQuery(raw)
	if pq.Requested && !pq.Refused && pq.Query != "" {
		if !canSearch {
			return StudyPlan{Tool: studyPlanToolLesson, Unavailable: true}
		}
		return StudyPlan{Tool: studyPlanToolSearch, Query: pq.Query}
	}
	return StudyPlan{Tool: studyPlanToolLesson}
}

func extractSingleFencedCode(raw string) (string, bool) {
	start := strings.Index(raw, "```")
	if start < 0 {
		return "", false
	}
	tail := raw[start+3:]
	end := strings.Index(tail, "```")
	if end < 0 || strings.Contains(tail[end+3:], "```") {
		return "", false
	}
	block := tail[:end]
	if nl := strings.IndexByte(block, '\n'); nl >= 0 {
		header := strings.ToLower(strings.TrimSpace(block[:nl]))
		if header == "" || header == "python" || header == "py" || header == "starlark" {
			block = block[nl+1:]
		}
	}
	code := strings.TrimSpace(block)
	if code == "" {
		return "", false
	}
	return code, true
}
