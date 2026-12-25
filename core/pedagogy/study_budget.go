package pedagogy

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	hctx "github.com/xiaomai1011/Aporis/core/context"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

var studyWindowPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)>\s*(\d{3,9})\s*(?:tokens?\s*)?(?:maximum|max|limit)`),
	regexp.MustCompile(`(?i)(?:maximum|max)[^0-9]{0,32}?(\d{3,9})\s*tokens?`),
	regexp.MustCompile(`(?i)(?:context|input|prompt)[^0-9]{0,30}?(?:window|length|limit|maximum|max)[^0-9]{0,24}?(\d{3,9})`),
	regexp.MustCompile(`(?i)(?:context|input|prompt)[^0-9]{0,30}?(\d{3,9})\s*tokens?`),
	regexp.MustCompile(`(?i)(?:limit|allowed|window)[^0-9]{0,24}?(\d{3,9})`),
	regexp.MustCompile(`(?i)(\d{3,9})\s*tokens?\s*(?:maximum|max|limit|allowed|window)`),
}

func studyAPIError(err error) (llm.APIError, bool) {
	var value llm.APIError
	if errors.As(err, &value) {
		return value, true
	}
	var ptr *llm.APIError
	if errors.As(err, &ptr) && ptr != nil {
		return *ptr, true
	}
	return llm.APIError{}, false
}

func studyRateLimited(err error, api llm.APIError, text string) bool {
	if errors.Is(err, llm.ErrRateLimited) || api.StatusCode == 429 {
		return true
	}
	for _, p := range []string{"rate limit", "rate_limit", "too many requests", "quota", "额度不足", "请求过于频繁"} {
		if strings.Contains(text, p) {
			return true
		}
	}
	return false
}

func studyContextWindowText(text string) bool {
	for _, p := range []string{
		"context_length_exceeded", "context length", "context_length", "context window",
		"maximum context", "max context", "prompt is too long", "input is too long",
		"input too long", "too many tokens", "token limit", "tokens exceed",
		"exceeds the maximum", "exceeds maximum", "reduce the length of the messages",
		"上下文长度", "上下文窗口", "超出上下文", "上下文超出", "输入过长",
	} {
		if strings.Contains(text, p) {
			return true
		}
	}
	return false
}

func isStudyContextWindowError(err error) bool {
	if err == nil {
		return false
	}
	api, isAPI := studyAPIError(err)
	text := strings.ToLower(err.Error())
	if isAPI {
		if api.StatusCode == 429 {
			return false
		}
		if api.StatusCode != 400 && api.StatusCode != 413 && api.StatusCode != 422 {
			return false
		}
		text = strings.ToLower(api.Code + " " + api.Message)
	}
	if studyRateLimited(err, api, text) {
		return false
	}
	return studyContextWindowText(text)
}

func studyContextWindowLimit(err error) int {
	if err == nil {
		return 0
	}
	text := err.Error()
	if api, ok := studyAPIError(err); ok {
		text = api.Code + " " + api.Message
	}
	best := 0
	for _, re := range studyWindowPatterns {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			if len(m) < 2 {
				continue
			}
			n, convErr := strconv.Atoi(m[1])
			if convErr != nil || n < 64 {
				continue
			}
			if best == 0 || n < best {
				best = n
			}
		}
	}
	return best
}

func studyRetryAllowed(ctx context.Context, req FollowUpAskRequest, err error, streamedChars int) bool {
	if err == nil || ctx == nil || ctx.Err() != nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if streamedChars > 0 {
		return false
	}
	// Exam help (assessment/activity-bound turns) never retries.
	if req.ActivityID != "" || req.ItemID != "" || req.Mode == memory.ModeAssessment {
		return false
	}
	return isStudyContextWindowError(err)
}

func studyChunkHeader(ch memory.Chunk) string {
	heading := strings.TrimSpace(ch.Heading)
	if heading == "" {
		heading = "未命名片段"
	}
	header := "[出处: " + heading
	var loc []string
	if ch.PageNo > 0 {
		loc = append(loc, fmt.Sprintf("第%d页", ch.PageNo))
	}
	if ch.StartLine > 0 || ch.EndLine > 0 {
		loc = append(loc, fmt.Sprintf("L%d-L%d", ch.StartLine, ch.EndLine))
	}
	if len(loc) > 0 {
		header += " | " + strings.Join(loc, " / ")
	}
	return header + "]"
}

func studySectionTokens(ac hctx.AssembledContext, name string) int {
	for _, s := range ac.Sections {
		if s.Name == name {
			return s.Tokens
		}
	}
	return 0
}

// prepareStudyRetry reassembles the study request once with a smaller budget
// after an upstream context-window rejection. It always keeps the full tutor
// directives, the complete current student turn, and the focus chunk, and
// shrinks history (as far as the reported window allows) instead.
func (t *Tutor) prepareStudyRetry(ctx context.Context, req FollowUpAskRequest, base hctx.AssembleInput, first hctx.AssembledContext, genErr error, streamedChars int) (hctx.AssembleInput, bool) {
	if !studyRetryAllowed(ctx, req, genErr, streamedChars) {
		return base, false
	}
	est := hctx.DefaultEstimator{}
	agentTok := est.Estimate(t.cfg.AgentSpec)
	sysTok := est.Estimate(base.SystemDirectives)
	userTok := est.Estimate(base.CurrentUserTurn.Content)

	focusFound := false
	focusTok := 0
	for _, ch := range base.Chunks {
		if base.FocusChunkID != "" && ch.ID == base.FocusChunkID {
			headerLine := studyChunkHeader(ch) + "\n"
			// Rounding in the estimator is per call, so account for the
			// header and body separately to keep the whole focus chunk.
			focusTok = est.Estimate(headerLine) + est.Estimate(ch.Content) + 2
			focusFound = true
			break
		}
	}
	firstHistory := studySectionTokens(first, hctx.SectionHistory)
	firstSource := studySectionTokens(first, hctx.SectionSource)

	sepTok := max(1, est.Estimate("\n\n"))
	fixed := agentTok + sysTok + userTok + 5*sepTok
	sourceCap := 0
	if focusFound {
		sourceCap = max(1, focusTok)
		fixed += sourceCap
	} else {
		sourceCap = max(1, firstSource)
		fixed += sourceCap
	}

	limit := studyContextWindowLimit(genErr)
	historyAlloc := 1
	targetTotal := fixed + 1
	usableLimit := limit > 0 && first.TotalTokens > limit
	if usableLimit {
		margin := limit / 20
		if margin < 16 {
			margin = 16
		}
		if margin > 512 {
			margin = 512
		}
		target := limit - margin
		if target < fixed {
			target = fixed
		}
		if target > limit {
			target = limit
		}
		if fixed > limit {
			// The mandatory parts already exceed the reported window. Keep
			// them complete anyway and drop reducible history/source context
			// for the single allowed retry.
			target = fixed
		}
		targetTotal = target
		historyAlloc = targetTotal - fixed
		if historyAlloc < 1 {
			historyAlloc = 1
		}
	}
	if firstHistory > 0 && historyAlloc > firstHistory {
		historyAlloc = firstHistory
	}

	sourceShrunk := false
	if focusFound {
		sourceShrunk = len(first.SelectedChunkIDs) > 1 || firstSource > sourceCap+sepTok
	}
	historyShrunk := firstHistory > historyAlloc
	if !sourceShrunk && !historyShrunk {
		return base, false
	}

	budget := hctx.Budget{
		MaxTotalTokens:      targetTotal,
		MaxTotalBytes:       t.cfg.Budget.MaxTotalBytes,
		AgentSpecMaxTokens:  max(1, agentTok),
		DirectivesMaxTokens: max(1, sysTok),
		SourceMaxTokens:     sourceCap,
		WeaknessMaxTokens:   1,
		HistoryMaxTokens:    historyAlloc,
	}
	base.Budget = budget
	return base, true
}
