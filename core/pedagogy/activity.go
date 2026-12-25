package pedagogy

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	hctx "github.com/xiaomai1011/Aporis/core/context"
	"github.com/xiaomai1011/Aporis/core/guardrail"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

var (
	// ErrQuestionGateFailed 表示题目重写一次后仍未清零硬性质量问题。
	ErrQuestionGateFailed = errors.New("题目未通过零违规发布门禁")
	// ErrBlindSolveConflict 表示独立无答案盲解重写一次后仍冲突、含混或缺条件。
	ErrBlindSolveConflict = errors.New("独立盲解仍存在冲突、多解或缺失条件")
	// ErrGradingRetryable 表示系统失败或模型输出不完整，保留草稿与作答后可重试。
	ErrGradingRetryable = errors.New("评分尚未完成，可重试")
	// ErrExamNotSubmitted 表示整卷为交卷后揭晓，交卷前仅保存草稿，不提前判分。
	ErrExamNotSubmitted = errors.New("整卷为交卷后揭晓，交卷前仅保存草稿，不提前判分")
)

func isExamActivityKind(kind memory.ActivityKind) bool {
	switch kind {
	case memory.ActivityComprehensiveExam, memory.ActivityFocusedExam, memory.ActivityMockExam:
		return true
	default:
		return false
	}
}

// FrozenItemSnapshot 是发布后不可修改的题目与评分快照。
type FrozenItemSnapshot struct {
	Question            string                    `json:"question"`
	QuestionType        string                    `json:"question_type"`
	PublicRequirements  string                    `json:"public_requirements,omitempty"`
	CheckItems          []FrozenCheckItem         `json:"check_items"`
	MaxScore            float64                   `json:"max_score"`
	ItemOrigin          memory.ItemOrigin         `json:"item_origin"`
	SourceCitation      string                    `json:"source_citation,omitempty"`
	OriginalLocator     string                    `json:"original_locator,omitempty"`
	OriginalQuestionNo  string                    `json:"original_question_no,omitempty"`
	PracticeAssumptions string                    `json:"practice_assumptions,omitempty"`
	ExpectedSolution    string                    `json:"expected_solution,omitempty"`
	DeclaredFields      []guardrail.DeclaredField `json:"declared_fields,omitempty"`
	TaskType            memory.TaskType           `json:"task_type"`
	LearnerRequest      string                    `json:"learner_request,omitempty"`
	BlindSolveSummary   *BlindSolveResult         `json:"blind_solve_summary,omitempty"`
}

// FrozenCheckItem 是冻结快照中的单个原子评分项。
type FrozenCheckItem struct {
	Seq      int                      `json:"seq"`
	Ask      string                   `json:"ask"`
	Expected string                   `json:"expected"`
	Weight   float64                  `json:"weight"`
	MustHit  bool                     `json:"must_hit"`
	TargetID string                   `json:"target_id,omitempty"`
	Declared *guardrail.DeclaredField `json:"declared,omitempty"`
}

// DiscriminativeIntent 记录辨别力变题保留什么、改变什么以及两种方法如何被区分。
type DiscriminativeIntent struct {
	HypothesisID       string `json:"hypothesis_id,omitempty"`
	HypothesisDesc     string `json:"hypothesis_desc,omitempty"`
	PreservedSkill     string `json:"preserved_skill"`
	ChangedCondition   string `json:"changed_condition"`
	CorrectPrediction  string `json:"correct_prediction"`
	OldErrorPrediction string `json:"old_error_prediction"`
	ObservableDiff     string `json:"observable_diff"`
	ChangeKind         string `json:"change_kind"`
}

// BlindSolveResult 是只依据公开题面与必要原文得到的独立盲解结果。
type BlindSolveResult struct {
	Ran                bool     `json:"ran"`
	IndependentAnswer  string   `json:"independent_answer"`
	Agreed             bool     `json:"agreed"`
	Ambiguous          bool     `json:"ambiguous"`
	MissingConditions  []string `json:"missing_conditions,omitempty"`
	AlternativeMethods []string `json:"alternative_methods,omitempty"`
	Notes              string   `json:"notes,omitempty"`
}

// DiagnosticProbe 在错因未知时给出聚焦诊断问题，并允许跳过直接做辨别题。
type DiagnosticProbe struct {
	Question      string
	HypothesisID  string
	SkipAllowed   bool
	SkipRequested bool
}

// VariantRequest 请求生成资料原题之外的变题或新题。
type VariantRequest struct {
	SessionID             string
	TargetID              string
	KPID                  string
	SourceID              string
	ParentItemID          string
	ParentAttemptID       string
	HypothesisID          string
	Hypothesis            *memory.ErrorHypothesis
	SourceExcerpt         string
	QuestionType          string
	ChangeKind            string
	ItemOrigin            memory.ItemOrigin
	RequireBlindSolve     bool
	AllowSkipDiagnostic   bool
	SkipDiagnosticProbe   bool
	ExactOriginalQuestion string
	ExpectedSolutionHint  string
	LearnerRequest        string
}

// StartSingleActivityRequest 是单知识点诊断、练习和复测的统一请求。
type StartSingleActivityRequest struct {
	SessionID             string
	SourceID              string
	KPID                  string
	TargetID              string
	Kind                  memory.ActivityKind
	Mode                  memory.TeachingMode
	Title                 string
	PreferOriginal        bool
	ParentItemID          string
	ParentAttemptID       string
	HypothesisID          string
	QuestionType          string
	ChangeKind            string
	SourceExcerpt         string
	ExactOriginalQuestion string
	RequireBlindSolve     bool
	SkipDiagnosticProbe   bool
	RetestWeaknessID      string
	RetestBindingToken    string
	TargetSemanticVersion int
	RevealPolicy          memory.RevealPolicy
	HelpPolicy            memory.HelpPolicy
	TimeLimitSec          int
	LearnerRequest        string
}

// StartTargetRetestRequest 绑定具体盲区、语义版本与复测令牌。
type StartTargetRetestRequest struct {
	SessionID             string
	WeaknessID            string
	RetestWeaknessID      string
	RetestBindingToken    string
	TargetSemanticVersion int
	HypothesisID          string
	ParentAttemptID       string
	PreferOriginal        bool
	RequireBlindSolve     bool
	SkipDiagnosticProbe   bool
	SourceExcerpt         string
}

// ActivitySessionView 是可重开的单题或复测活动视图。
type ActivitySessionView struct {
	Activity                 memory.Activity
	ActivityID               string
	SessionID                string
	Items                    []memory.ActivityItem
	CurrentItem              *memory.ActivityItem
	CurrentItemIndex         int
	CurrentSnapshot          *FrozenItemSnapshot
	CurrentIntent            *DiscriminativeIntent
	DraftText                string
	FollowupNote             string
	FlaggedUnsure            bool
	HelpEvents               []memory.HelpEvent
	HasDisplayedHelp         bool
	CurrentAttempt           *memory.Attempt
	PendingAttempts          []memory.Attempt
	PendingResumeAttempts    []memory.Attempt
	ResumeState              string
	LastRecommendationReason string
	RecommendationReason     string
	DiagnosticProbeQuestion  string
	CanSkipDiagnostic        bool
	RetestBindingToken       string
	TargetSemanticVersion    int
}

type generatedSnapshotPayload struct {
	Question                string                    `json:"question"`
	QuestionType            string                    `json:"question_type"`
	PublicRequirements      string                    `json:"public_requirements"`
	CheckItems              []FrozenCheckItem         `json:"check_items"`
	MaxScore                float64                   `json:"max_score"`
	ItemOrigin              memory.ItemOrigin         `json:"item_origin"`
	SourceCitation          string                    `json:"source_citation"`
	OriginalLocator         string                    `json:"original_locator"`
	OriginalQuestionNo      string                    `json:"original_question_no"`
	PracticeAssumptions     string                    `json:"practice_assumptions"`
	ExpectedSolution        string                    `json:"expected_solution"`
	DeclaredFields          []guardrail.DeclaredField `json:"declared_fields"`
	TaskType                memory.TaskType           `json:"task_type"`
	DiscriminativeIntent    *DiscriminativeIntent     `json:"discriminative_intent"`
	DiagnosticProbeQuestion string                    `json:"diagnostic_probe_question"`
}

type snapshotGenerationSpec struct {
	Target                memory.LearningTarget
	Origin                memory.ItemOrigin
	Hypothesis            *memory.ErrorHypothesis
	SourceExcerpt         string
	QuestionType          string
	ChangeKind            string
	DiagnosticProbe       bool
	AllowSkipDiagnostic   bool
	ExactOriginalQuestion string
	ExpectedSolutionHint  string
	LearnerRequest        string
	RewriteIssue          string
}

// BlindSolveItem 只把公开题面与必要原文交给盲解模型，严格隐藏评分键、预期答案和错因信息。
func (t *Tutor) BlindSolveItem(ctx context.Context, snapshot FrozenItemSnapshot, sourceExcerpt string) (BlindSolveResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(snapshot.Question) == "" {
		return BlindSolveResult{}, errors.New("盲解题面为空")
	}
	public := struct {
		Question            string `json:"question"`
		QuestionType        string `json:"question_type"`
		PublicRequirements  string `json:"public_requirements,omitempty"`
		PracticeAssumptions string `json:"practice_assumptions,omitempty"`
		SourceExcerpt       string `json:"source_excerpt,omitempty"`
	}{
		Question:            snapshot.Question,
		QuestionType:        snapshot.QuestionType,
		PublicRequirements:  snapshot.PublicRequirements,
		PracticeAssumptions: snapshot.PracticeAssumptions,
		SourceExcerpt:       strings.TrimSpace(sourceExcerpt),
	}
	publicJSON, _ := json.Marshal(public)
	system := "你是一名独立解题者。只依据公开题面和提供的必要原文独立求解，不得猜测隐藏标准答案。" +
		"请检查题目条件是否充分、是否有多种合理解法或歧义。independent_answer 先直接给出最终答案，再简明说明依据。" +
		"只输出 JSON：{\"independent_answer\":\"独立答案\",\"ambiguous\":false,\"missing_conditions\":[],\"alternative_methods\":[],\"notes\":\"\"}。"
	messages := []llm.Message{
		llm.SystemMessage(system),
		llm.UserMessage("公开材料：\n" + string(publicJSON)),
	}
	raw, err := t.chat(ctx, messages, 0.1, true)
	if err != nil {
		return BlindSolveResult{}, fmt.Errorf("独立盲解调用失败: %w", err)
	}
	jsonText, err := extractFirstJSONObject(raw)
	if err != nil {
		return BlindSolveResult{}, fmt.Errorf("盲解输出不是合法 JSON: %w", err)
	}
	var payload blindSolvePayload
	if err := json.Unmarshal([]byte(jsonText), &payload); err != nil {
		return BlindSolveResult{}, fmt.Errorf("解析盲解输出失败: %w", err)
	}
	result := BlindSolveResult{
		Ran:                true,
		IndependentAnswer:  strings.TrimSpace(string(payload.IndependentAnswer)),
		Ambiguous:          bool(payload.Ambiguous),
		MissingConditions:  []string(payload.MissingConditions),
		AlternativeMethods: []string(payload.AlternativeMethods),
		Notes:              strings.TrimSpace(string(payload.Notes)),
	}
	if len(result.MissingConditions) > 0 {
		result.Ambiguous = true
	}
	if result.IndependentAnswer == "" {
		result.Ambiguous = true
		if result.Notes == "" {
			result.Notes = "盲解未返回独立答案"
		}
		return result, nil
	}

	expected := expectedAnswerForSnapshot(snapshot)
	if expected == "" {
		result.Agreed = false
		return result, nil
	}
	result.Agreed = t.blindSolveAgreed(ctx, snapshot, expected, result)
	return result, nil
}

func expectedAnswerForSnapshot(snapshot FrozenItemSnapshot) string {
	values := make([]string, 0, len(snapshot.CheckItems))
	for _, item := range snapshot.CheckItems {
		if value := strings.TrimSpace(item.Expected); value != "" {
			values = append(values, value)
		}
	}
	if len(values) > 0 {
		return strings.Join(values, "；")
	}
	return strings.TrimSpace(snapshot.ExpectedSolution)
}

// blindCheckOutcome 是有限客观校验对单个评分项的三态结论。
type blindCheckOutcome int

const (
	blindCheckMatched blindCheckOutcome = iota
	blindCheckRejected
	blindCheckOpen
)

// classifyBlindCheckItem 只用有限客观校验（声明字段、精确数值）与规范化文本包含
// 判断单个评分项；普通自然语言不做任何词典或启发式猜测，直接交还模型。
func classifyBlindCheckItem(expected string, declared *guardrail.DeclaredField, independent, normalizedIndependent string) blindCheckOutcome {
	if declared != nil {
		checked, matched, _ := guardrail.CheckDeclaredFieldMatch(*declared, independent)
		if checked && !matched {
			return blindCheckRejected
		}
		if checked && matched {
			return blindCheckMatched
		}
	}
	trimmedExpected := strings.TrimSpace(expected)
	if trimmedExpected == "" {
		return blindCheckMatched
	}
	if value, err := strconv.ParseFloat(trimmedExpected, 64); err == nil {
		if guardrail.MatchExactNumber(independent, value) {
			return blindCheckMatched
		}
		return blindCheckRejected
	}
	normalizedExpected := normalizeComparableText(trimmedExpected)
	if normalizedExpected != "" &&
		(normalizedIndependent == normalizedExpected || strings.Contains(normalizedIndependent, normalizedExpected)) {
		return blindCheckMatched
	}
	return blindCheckOpen
}

// blindSolveAgreed 按三层职责判定盲解是否与冻结标准一致：
// 第一/二层由 Go 做有限客观校验与规范化文本包含；
// 第三层仅在仍存在开放自然语言项时交给独立语义比对器，任何失败都 fail-closed。
func (t *Tutor) blindSolveAgreed(ctx context.Context, snapshot FrozenItemSnapshot, expected string, result BlindSolveResult) bool {
	independent := strings.TrimSpace(result.IndependentAnswer)
	if independent == "" || result.Ambiguous || len(result.MissingConditions) > 0 {
		return false
	}
	normalizedIndependent := normalizeComparableText(independent)

	hasOpen := false
	if len(snapshot.CheckItems) > 0 {
		for _, item := range snapshot.CheckItems {
			switch classifyBlindCheckItem(item.Expected, item.Declared, independent, normalizedIndependent) {
			case blindCheckRejected:
				return false
			case blindCheckOpen:
				hasOpen = true
			}
		}
	} else {
		switch classifyBlindCheckItem(expected, nil, independent, normalizedIndependent) {
		case blindCheckRejected:
			return false
		case blindCheckOpen:
			hasOpen = true
		}
	}
	if !hasOpen {
		return true
	}
	return t.compareBlindSolveSemantically(ctx, snapshot, expected, independent)
}

type blindSemanticVerdict struct {
	Agreed flexBool   `json:"agreed"`
	Reason flexString `json:"reason"`
}

// blindSemanticRoute 是 Provider 可选实现的「盲解语义比对器」路由能力声明。
type blindSemanticRoute interface {
	SupportsBlindSemanticCompare() bool
}

// providerSupportsBlindSemanticCompare 只对真实模型客户端（或显式声明支持该路由的
// Provider）发起第二轮语义比对；离线确定性 Mock 与测试替身视为未实现该路由，
// 按 fail-closed 直接返回 false，不产生额外模型调用。
func providerSupportsBlindSemanticCompare(provider llm.Provider) bool {
	if provider == nil {
		return false
	}
	if _, ok := provider.(*llm.OpenAIClient); ok {
		return true
	}
	if route, ok := provider.(blindSemanticRoute); ok {
		return route.SupportsBlindSemanticCompare()
	}
	return false
}

// compareBlindSolveSemantically 是盲解之后的独立第二步比对器：只有此时才把冻结标准答案
// 与已生成的独立答案一起交给模型判断语义等价；非 JSON、缺字段、调用错误一律 fail-closed。
func (t *Tutor) compareBlindSolveSemantically(ctx context.Context, snapshot FrozenItemSnapshot, expected, independent string) bool {
	if t == nil || !providerSupportsBlindSemanticCompare(t.cfg.Provider) {
		return false
	}
	request := struct {
		Question          string `json:"question,omitempty"`
		Expected          string `json:"expected"`
		IndependentAnswer string `json:"independent_answer"`
	}{
		Question:          strings.TrimSpace(snapshot.Question),
		Expected:          strings.TrimSpace(expected),
		IndependentAnswer: strings.TrimSpace(independent),
	}
	requestJSON, err := json.Marshal(request)
	if err != nil {
		return false
	}
	system := "你是一名盲解语义比对器。只判断 independent_answer 与冻结标准答案 expected 是否表达同一结论，不评价解题过程，也不改写答案。" +
		"数值必须完整相等（13 与 3 不等价）；同义表达或语序变化但结论一致算等价；相互矛盾、缺少关键结论或答非所问不算等价。" +
		"只输出 JSON：{\"agreed\":true,\"reason\":\"简短依据\"} 或 {\"agreed\":false,\"reason\":\"简短依据\"}。"
	messages := []llm.Message{
		llm.SystemMessage(system),
		llm.UserMessage(string(requestJSON)),
	}
	raw, err := t.chat(ctx, messages, 0.0, true)
	if err != nil {
		return false
	}
	jsonText, err := extractFirstJSONObject(raw)
	if err != nil {
		return false
	}
	var verdict blindSemanticVerdict
	if err := json.Unmarshal([]byte(jsonText), &verdict); err != nil {
		return false
	}
	return bool(verdict.Agreed)
}

// GenerateDiscriminativeVariant 生成能区分正确方法与旧错法的变题。
func (t *Tutor) GenerateDiscriminativeVariant(ctx context.Context, req VariantRequest) (FrozenItemSnapshot, DiscriminativeIntent, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	target, err := t.resolveLearningTarget(req.TargetID, req.KPID, req.SourceID, "")
	if err != nil {
		return FrozenItemSnapshot{}, DiscriminativeIntent{}, err
	}
	hypothesis, err := t.resolveVariantHypothesis(req)
	if err != nil {
		return FrozenItemSnapshot{}, DiscriminativeIntent{}, err
	}
	origin := req.ItemOrigin
	if origin == "" || origin == memory.OriginSourceOriginal {
		origin = memory.OriginAIVariant
	}
	if req.ExactOriginalQuestion != "" {
		origin = memory.OriginSourceOriginal
	}
	changeKind := normalizeChangeKind(req.ChangeKind)
	exactOriginal := strings.TrimSpace(req.ExactOriginalQuestion) != ""
	diagnostic := hypothesis != nil && hypothesis.Status == memory.HypothesisUnknown &&
		!req.AllowSkipDiagnostic && !req.SkipDiagnosticProbe && !exactOriginal
	requireDiscrimination := hypothesis != nil && !diagnostic && !exactOriginal &&
		hypothesis.Status != memory.HypothesisUnknown &&
		hypothesis.Status != memory.HypothesisRefuted &&
		hypothesis.Status != memory.HypothesisWithdrawn &&
		!req.AllowSkipDiagnostic && !req.SkipDiagnosticProbe
	skipOldPrediction := !requireDiscrimination
	excerpt := strings.TrimSpace(req.SourceExcerpt)
	if excerpt == "" {
		chunks, chunkErr := t.sourceChunks(target.SourceID)
		if chunkErr != nil {
			return FrozenItemSnapshot{}, DiscriminativeIntent{}, chunkErr
		}
		excerpt = sourceExcerptForTarget(chunks, target)
	}
	spec := snapshotGenerationSpec{
		Target:                target,
		Origin:                origin,
		Hypothesis:            hypothesis,
		SourceExcerpt:         excerpt,
		QuestionType:          req.QuestionType,
		ChangeKind:            changeKind,
		DiagnosticProbe:       diagnostic,
		AllowSkipDiagnostic:   skipOldPrediction,
		ExactOriginalQuestion: req.ExactOriginalQuestion,
		ExpectedSolutionHint:  req.ExpectedSolutionHint,
		LearnerRequest:        req.LearnerRequest,
	}
	snapshot, intent, err := t.prepareGeneratedCandidate(ctx, spec, origin, requireDiscrimination)
	if err != nil {
		return snapshot, intent, err
	}
	risk := req.RequireBlindSolve ||
		(!diagnostic && (snapshot.MaxScore >= 2 || changeKind == "transfer" ||
			changeKind == "boundary" || hypothesis != nil))
	if risk {
		blind, blindErr := t.BlindSolveItem(ctx, snapshot, excerpt)
		if blindErr != nil {
			return snapshot, intent, blindErr
		}
		snapshot.BlindSolveSummary = &blind
		if !blind.Agreed || blind.Ambiguous {
			spec.RewriteIssue = "独立盲解出现冲突、歧义或缺失条件：" + blindSolveIssue(blind) +
				"。请改写题目，只改变能消除该问题的条件，并保持辨别力意图。"
			rewritten, rewrittenIntent, rewriteErr := t.generateSnapshotCandidate(ctx, spec)
			if rewriteErr != nil {
				return snapshot, intent, rewriteErr
			}
			rewritten.ItemOrigin = origin
			if req.ExactOriginalQuestion != "" {
				rewritten.Question = req.ExactOriginalQuestion
			}
			rewrittenIntent = completeIntent(rewrittenIntent, target, hypothesis, changeKind)
			if violations := t.strictSnapshotViolations(rewritten); len(violations) > 0 {
				return snapshot, intent, fmt.Errorf("%w: 盲解重写后仍有硬性违规：%s",
					ErrBlindSolveConflict, formatGuardrailViolations(violations))
			}
			if issues := learnerRequestIssuesForTarget(spec.LearnerRequest, rewritten, target.Title); len(issues) > 0 {
				return snapshot, intent, fmt.Errorf("%w: 盲解重写后未满足学生要求：%s",
					ErrBlindSolveConflict, formatLearnerRequestIssues(issues))
			}
			if requireDiscrimination {
				if validationErr := validateIntentPredictions(rewrittenIntent, false); validationErr != nil {
					return snapshot, intent, fmt.Errorf("%w: %v", ErrBlindSolveConflict, validationErr)
				}
			}
			blind, blindErr = t.BlindSolveItem(ctx, rewritten, excerpt)
			if blindErr != nil {
				return snapshot, intent, blindErr
			}
			rewritten.BlindSolveSummary = &blind
			if !blind.Agreed || blind.Ambiguous {
				return snapshot, intent, fmt.Errorf("%w: %s", ErrBlindSolveConflict, blindSolveConflictIssue(rewritten, blind))
			}
			return rewritten, rewrittenIntent, nil
		}
	}
	return snapshot, intent, nil
}

// prepareGeneratedCandidate 最多重写一次，同时校验零硬违规与辨别力预测差异。
func (t *Tutor) prepareGeneratedCandidate(
	ctx context.Context,
	spec snapshotGenerationSpec,
	origin memory.ItemOrigin,
	requireDiscrimination bool,
) (FrozenItemSnapshot, DiscriminativeIntent, error) {
	for attempt := 0; attempt < 2; attempt++ {
		snapshot, intent, err := t.generateSnapshotCandidate(ctx, spec)
		if err != nil {
			return snapshot, intent, err
		}
		snapshot.ItemOrigin = origin
		if spec.ExactOriginalQuestion != "" {
			snapshot.Question = spec.ExactOriginalQuestion
		}
		intent = completeIntent(intent, spec.Target, spec.Hypothesis, spec.ChangeKind)
		violations := t.strictSnapshotViolations(snapshot)
		requestIssues := learnerRequestIssuesForTarget(spec.LearnerRequest, snapshot, spec.Target.Title)
		var intentErr error
		if requireDiscrimination {
			intentErr = validateIntentPredictions(intent, false)
		}
		if len(violations) == 0 && len(requestIssues) == 0 && intentErr == nil {
			return snapshot, intent, nil
		}
		if attempt == 0 {
			issues := make([]string, 0, 3)
			if len(violations) > 0 {
				issues = append(issues, "硬性质量违规必须全部清零："+formatGuardrailViolations(violations))
			}
			if len(requestIssues) > 0 {
				issues = append(issues, "必须满足学生原始要求："+formatLearnerRequestIssues(requestIssues))
			}
			if intentErr != nil {
				issues = append(issues, "辨别力意图无效："+intentErr.Error())
			}
			spec.RewriteIssue = strings.Join(issues, "；") +
				"。请一次性同时修正全部问题，只输出合法 JSON。"
			continue
		}
		if len(violations) > 0 {
			return snapshot, intent, fmt.Errorf("%w: %s", ErrQuestionGateFailed, formatGuardrailViolations(violations))
		}
		if len(requestIssues) > 0 {
			return snapshot, intent, fmt.Errorf("%w: 未满足学生原始要求：%s", ErrQuestionGateFailed, formatLearnerRequestIssues(requestIssues))
		}
		return snapshot, intent, intentErr
	}
	return FrozenItemSnapshot{}, DiscriminativeIntent{}, ErrQuestionGateFailed
}

func (t *Tutor) resolveVariantHypothesis(req VariantRequest) (*memory.ErrorHypothesis, error) {
	if req.Hypothesis != nil {
		copyHypothesis := *req.Hypothesis
		return &copyHypothesis, nil
	}
	if strings.TrimSpace(req.HypothesisID) != "" {
		hypothesis, err := t.cfg.Store.GetErrorHypothesis(strings.TrimSpace(req.HypothesisID))
		if err != nil {
			return nil, err
		}
		return &hypothesis, nil
	}
	if strings.TrimSpace(req.ParentAttemptID) != "" {
		hypotheses, err := t.cfg.Store.ListErrorHypotheses(memory.HypothesisFilter{
			SourceAttemptID: strings.TrimSpace(req.ParentAttemptID),
		})
		if err != nil {
			return nil, err
		}
		for i := len(hypotheses) - 1; i >= 0; i-- {
			if hypotheses[i].Status != memory.HypothesisRefuted && hypotheses[i].Status != memory.HypothesisWithdrawn {
				copyHypothesis := hypotheses[i]
				return &copyHypothesis, nil
			}
		}
	}
	return nil, nil
}

func (t *Tutor) generateSnapshotCandidate(ctx context.Context, spec snapshotGenerationSpec) (FrozenItemSnapshot, DiscriminativeIntent, error) {
	var system strings.Builder
	system.WriteString("你是一名严谨的出题老师。只能依据给定学习目标、必要原文和错因线索生成题面与冻结评分键。" +
		"教材事实、历史数据和原文定义不得编造；自编数字或情境必须明确写入 practice_assumptions。" +
		"必须遵守学生原始要求：题面保留指定情境、知识点、题型（选择题须写出 A/B/C/D 选项）与排除条件，不得遗漏或违背。" +
		"每个可独立回答的要求拆成独立 check_items，最多 4 条；公开问法不得泄露隐藏 expected。" +
		"check_items 必须简洁、原子、互不重复：只列题目真正要求的最终结论或关键条件，expected 只写简短可判定的答案，" +
		"不写推导过程、依据说明、同义复述或排除说明；题目只问一个最终结论时通常只生成 1 条。" +
		"常规题按每条 1 分计分：weight 填 1，max_score 等于各 check_item 权重之和。" +
		"只输出一个 JSON 对象，字段包括 question, question_type(recall|concept|calculation|analysis), " +
		"public_requirements, check_items[{seq,ask,expected,weight,must_hit,target_id,declared}], max_score, " +
		"item_origin, source_citation, original_locator, original_question_no, practice_assumptions, " +
		"expected_solution, declared_fields, task_type, discriminative_intent。")
	if spec.DiagnosticProbe {
		system.WriteString("本次学生错因未知，只生成一个聚焦诊断探针问题。严禁改出抽象概念选择题或定义题" +
			"（例如让学生选择或定义某个概念），也不要把猜测写成事实。" +
			"必须用第二人称直接向学生本人发问（如「你刚才……」「你是怎么得出……」「你刚才具体选/算/判断了哪些……」「你觉得中间还需要发生什么……」），" +
			"请学生说明刚刚作答时实际采用的步骤、范围或依据。" +
			"diagnostic_probe_question 与 question 必须填写完全相同的诊断探针问题。")
	} else if spec.AllowSkipDiagnostic {
		system.WriteString("本次学生选择跳过诊断，直接生成能检验目标能力的新情境题，不编造旧错法。")
	} else {
		system.WriteString("必须构造辨别力变题。discriminative_intent 必须包含 preserved_skill, changed_condition, " +
			"correct_prediction, old_error_prediction, observable_diff, change_kind(discrimination|numeric_fluency|transfer|boundary)。" +
			"正确方法与旧错法必须在可公开观察的最终答案、范围或理由上产生不同预测；两者预测相同则必须继续改条件。")
	}
	if spec.ExpectedSolutionHint != "" {
		system.WriteString("预期答案必须与给定预期答案一致。")
	}

	var user strings.Builder
	if req := strings.TrimSpace(spec.LearnerRequest); req != "" {
		fmt.Fprintf(&user, "学生原始要求（必须在题面中全部满足）：%s\n", req)
		constraints := parseLearnerRequest(req)
		if len(constraints.ScenarioTerms) > 0 {
			fmt.Fprintf(&user, "必含情境词（题面须自然包含）：%s\n", strings.Join(constraints.ScenarioTerms, "、"))
		}
		if len(constraints.ForbiddenTerms) > 0 {
			fmt.Fprintf(&user, "明确排除项（直接避开，不要在题干或选项中考查或提及）：%s\n", strings.Join(constraints.ForbiddenTerms, "、"))
		}
	}
	fmt.Fprintf(&user, "学习目标：%s\n行动目标：%s\n", spec.Target.Title, spec.Target.ActionGoal)
	if len(spec.Target.Conditions) > 0 {
		fmt.Fprintf(&user, "关键条件：%s\n", strings.Join(spec.Target.Conditions, "；"))
	}
	if spec.Target.Pitfalls != "" {
		fmt.Fprintf(&user, "易混点：%s\n", spec.Target.Pitfalls)
	}
	if spec.ExactOriginalQuestion != "" {
		fmt.Fprintf(&user, "资料原题（question 字段必须逐字保留）：%s\n", spec.ExactOriginalQuestion)
	}
	if spec.ExpectedSolutionHint != "" {
		fmt.Fprintf(&user, "已知预期答案：%s\n", spec.ExpectedSolutionHint)
	}
	if spec.Hypothesis != nil {
		fmt.Fprintf(&user, "已记录的错因假设：%s\n状态：%s\n学生自述：%s\n",
			spec.Hypothesis.Description, spec.Hypothesis.Status, spec.Hypothesis.StudentQuote)
		if spec.Hypothesis.StudentCorrection != "" {
			fmt.Fprintf(&user, "学生纠正：%s\n", spec.Hypothesis.StudentCorrection)
		}
	} else {
		user.WriteString("没有既有错因假设。\n")
	}
	fmt.Fprintf(&user, "要求的变化类型：%s\n", spec.ChangeKind)
	if spec.SourceExcerpt != "" {
		user.WriteString("\n必要原文：\n")
		user.WriteString(spec.SourceExcerpt)
		user.WriteString("\n")
	}
	if spec.Target.OriginalQuestion != nil {
		if locator := originalQuestionLocator(spec.Target); locator != "" {
			fmt.Fprintf(&user, "原题定位：%s\n", locator)
		}
	}
	if spec.RewriteIssue != "" {
		user.WriteString("\n上一次结果未满足要求，必须修正：\n")
		user.WriteString(spec.RewriteIssue)
	}
	raw, err := t.chat(ctx, []llm.Message{llm.SystemMessage(system.String()), llm.UserMessage(user.String())}, 0.15, true)
	if err != nil {
		return FrozenItemSnapshot{}, DiscriminativeIntent{}, fmt.Errorf("出题模型调用失败: %w", err)
	}
	snapshot, intent, err := parseGeneratedSnapshot(raw, spec.Target, spec)
	if err != nil {
		return snapshot, intent, err
	}
	return snapshot, intent, nil
}

func parseGeneratedSnapshot(raw string, target memory.LearningTarget, spec snapshotGenerationSpec) (FrozenItemSnapshot, DiscriminativeIntent, error) {
	jsonText, err := extractFirstJSONObject(raw)
	if err != nil {
		return FrozenItemSnapshot{}, DiscriminativeIntent{}, fmt.Errorf("出题输出不是合法 JSON: %w", err)
	}
	var payload generatedSnapshotPayload
	if err := json.Unmarshal([]byte(jsonText), &payload); err != nil {
		return FrozenItemSnapshot{}, DiscriminativeIntent{}, fmt.Errorf("解析出题 JSON 失败: %w", err)
	}
	snapshot := FrozenItemSnapshot{
		Question:            strings.TrimSpace(payload.Question),
		QuestionType:        normalizeSnapshotQuestionType(payload.QuestionType),
		PublicRequirements:  strings.TrimSpace(payload.PublicRequirements),
		CheckItems:          normalizeFrozenCheckItems(payload.CheckItems, target.ID),
		MaxScore:            payload.MaxScore,
		ItemOrigin:          payload.ItemOrigin,
		SourceCitation:      strings.TrimSpace(payload.SourceCitation),
		OriginalLocator:     strings.TrimSpace(payload.OriginalLocator),
		OriginalQuestionNo:  strings.TrimSpace(payload.OriginalQuestionNo),
		PracticeAssumptions: strings.TrimSpace(payload.PracticeAssumptions),
		ExpectedSolution:    strings.TrimSpace(payload.ExpectedSolution),
		DeclaredFields:      payload.DeclaredFields,
		TaskType:            payload.TaskType,
		LearnerRequest:      strings.TrimSpace(spec.LearnerRequest),
	}
	if spec.DiagnosticProbe && strings.TrimSpace(payload.DiagnosticProbeQuestion) != "" {
		snapshot.Question = strings.TrimSpace(payload.DiagnosticProbeQuestion)
	}
	if spec.ExactOriginalQuestion != "" {
		snapshot.Question = spec.ExactOriginalQuestion
	}
	if snapshot.ItemOrigin == "" || !memory.ValidItemOrigin(snapshot.ItemOrigin) {
		snapshot.ItemOrigin = spec.Origin
	}
	if !memory.ValidItemOrigin(snapshot.ItemOrigin) {
		snapshot.ItemOrigin = memory.OriginAINew
	}
	if snapshot.SourceCitation == "" {
		snapshot.SourceCitation = strings.TrimSpace(target.SourceLocator)
	}
	if target.OriginalQuestion != nil {
		if snapshot.OriginalLocator == "" {
			snapshot.OriginalLocator = originalQuestionLocator(target)
		}
		if snapshot.OriginalQuestionNo == "" {
			snapshot.OriginalQuestionNo = strings.TrimSpace(target.OriginalQuestion.QuestionNo)
		}
	}
	if snapshot.TaskType == "" || !memory.ValidTaskType(snapshot.TaskType) {
		snapshot.TaskType = defaultTaskType(spec.ChangeKind)
	}
	if snapshot.ExpectedSolution == "" {
		snapshot.ExpectedSolution = expectedAnswerForSnapshot(snapshot)
	}
	if len(snapshot.DeclaredFields) == 0 {
		for _, item := range snapshot.CheckItems {
			if item.Declared != nil {
				snapshot.DeclaredFields = append(snapshot.DeclaredFields, *item.Declared)
			}
		}
	}
	maxWeight := 0.0
	for _, item := range snapshot.CheckItems {
		maxWeight += item.Weight
	}
	if math.IsNaN(snapshot.MaxScore) || snapshot.MaxScore <= 0 {
		if maxWeight > 0 {
			snapshot.MaxScore = maxWeight
		} else {
			snapshot.MaxScore = 1
		}
	}

	intent := DiscriminativeIntent{}
	if payload.DiscriminativeIntent != nil {
		intent = *payload.DiscriminativeIntent
	}
	return snapshot, intent, nil
}

func normalizeFrozenCheckItems(items []FrozenCheckItem, targetID string) []FrozenCheckItem {
	out := make([]FrozenCheckItem, 0, len(items))
	for _, item := range items {
		ask := strings.TrimSpace(item.Ask)
		expected := strings.TrimSpace(item.Expected)
		if ask == "" && expected == "" {
			continue
		}
		if ask == "" {
			ask = "核心要点"
		}
		weight := item.Weight
		if weight <= 0 || math.IsNaN(weight) || math.IsInf(weight, 0) {
			weight = 1
		}
		target := strings.TrimSpace(item.TargetID)
		if target == "" {
			target = targetID
		}
		out = append(out, FrozenCheckItem{
			Seq:      len(out) + 1,
			Ask:      ask,
			Expected: expected,
			Weight:   weight,
			MustHit:  item.MustHit,
			TargetID: target,
			Declared: item.Declared,
		})
		if len(out) == 4 {
			break
		}
	}
	if len(out) > 0 {
		hasMustHit := false
		for _, item := range out {
			if item.MustHit {
				hasMustHit = true
				break
			}
		}
		if !hasMustHit {
			out[0].MustHit = true
		}
	}
	return out
}

func completeIntent(intent DiscriminativeIntent, target memory.LearningTarget, hypothesis *memory.ErrorHypothesis, changeKind string) DiscriminativeIntent {
	if intent.PreservedSkill == "" {
		intent.PreservedSkill = strings.TrimSpace(target.ActionGoal)
		if intent.PreservedSkill == "" {
			intent.PreservedSkill = target.Title
		}
	}
	if intent.ChangeKind == "" || !validChangeKind(intent.ChangeKind) {
		intent.ChangeKind = changeKind
	}
	if intent.HypothesisID == "" && hypothesis != nil {
		intent.HypothesisID = hypothesis.ID
	}
	if intent.HypothesisDesc == "" && hypothesis != nil {
		intent.HypothesisDesc = hypothesis.Description
	}
	return intent
}

func validateIntentPredictions(intent DiscriminativeIntent, skipOldPrediction bool) error {
	if skipOldPrediction {
		return nil
	}
	if strings.TrimSpace(intent.CorrectPrediction) == "" {
		return errors.New("辨别力意图缺少 correct_prediction")
	}
	if strings.TrimSpace(intent.OldErrorPrediction) == "" {
		return errors.New("辨别力意图缺少 old_error_prediction")
	}
	if normalizeComparableText(intent.CorrectPrediction) == normalizeComparableText(intent.OldErrorPrediction) {
		return errors.New("正确方法与旧错法的预测相同，无法辨别")
	}
	if strings.TrimSpace(intent.ObservableDiff) == "" {
		return errors.New("辨别力意图缺少可观察差异 observable_diff")
	}
	return nil
}

func normalizeChangeKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "numeric_fluency", "transfer", "boundary", "discrimination":
		return strings.ToLower(strings.TrimSpace(kind))
	default:
		return "discrimination"
	}
}

func validChangeKind(kind string) bool {
	switch strings.TrimSpace(kind) {
	case "discrimination", "numeric_fluency", "transfer", "boundary":
		return true
	default:
		return false
	}
}

func normalizeSnapshotQuestionType(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "recall", "concept", "calculation", "analysis":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return "concept"
	}
}

func defaultTaskType(changeKind string) memory.TaskType {
	switch normalizeChangeKind(changeKind) {
	case "transfer":
		return memory.TaskTransfer
	case "boundary":
		return memory.TaskApply
	case "numeric_fluency":
		return memory.TaskApply
	default:
		return memory.TaskApply
	}
}

func (t *Tutor) enforceStrictQuestionGate(ctx context.Context, spec snapshotGenerationSpec, snapshot FrozenItemSnapshot, intent DiscriminativeIntent) (FrozenItemSnapshot, DiscriminativeIntent, error) {
	violations := t.strictSnapshotViolations(snapshot)
	if len(violations) == 0 {
		return snapshot, intent, nil
	}
	spec.RewriteIssue = "以下硬性质量违规必须全部清零：" + formatGuardrailViolations(violations)
	rewritten, rewrittenIntent, err := t.generateSnapshotCandidate(ctx, spec)
	if err != nil {
		return snapshot, intent, fmt.Errorf("%w: %v", ErrQuestionGateFailed, err)
	}
	if spec.ExactOriginalQuestion != "" {
		rewritten.Question = spec.ExactOriginalQuestion
	}
	rewritten.ItemOrigin = snapshot.ItemOrigin
	rewrittenIntent = completeIntent(rewrittenIntent, spec.Target, spec.Hypothesis, spec.ChangeKind)
	remaining := t.strictSnapshotViolations(rewritten)
	if len(remaining) > 0 {
		return rewritten, rewrittenIntent, fmt.Errorf("%w: %s", ErrQuestionGateFailed, formatGuardrailViolations(remaining))
	}
	return rewritten, rewrittenIntent, nil
}

func (t *Tutor) strictSnapshotViolations(snapshot FrozenItemSnapshot) []guardrail.Violation {
	items := make([]guardrail.QuestionItemSpec, 0, len(snapshot.CheckItems))
	for _, item := range snapshot.CheckItems {
		items = append(items, guardrail.QuestionItemSpec{
			Seq: item.Seq, Ask: item.Ask, Expected: item.Expected, MustHit: item.MustHit,
		})
	}
	result := guardrail.ValidateQuestionStrict(guardrail.StrictQuestionInput{
		Question:                      snapshot.Question,
		QuestionType:                  snapshot.QuestionType,
		CheckItems:                    items,
		MaxScore:                      snapshot.MaxScore,
		DeclaredFields:                snapshot.DeclaredFields,
		RequireExplicitZeroViolations: true,
	})
	return result.Violations
}

func formatGuardrailViolations(violations []guardrail.Violation) string {
	parts := make([]string, 0, len(violations))
	for _, violation := range violations {
		parts = append(parts, "["+violation.Rule+"] "+violation.Detail)
	}
	return strings.Join(parts, "；")
}

func blindSolveIssue(blind BlindSolveResult) string {
	parts := []string{}
	if blind.IndependentAnswer != "" {
		parts = append(parts, "独立答案为「"+blind.IndependentAnswer+"」")
	}
	if blind.Ambiguous {
		parts = append(parts, "存在歧义或条件不足")
	}
	if len(blind.MissingConditions) > 0 {
		parts = append(parts, "缺少条件："+strings.Join(blind.MissingConditions, "、"))
	}
	if !blind.Agreed && !blind.Ambiguous {
		parts = append(parts, "与预期答案不一致")
	}
	if blind.Notes != "" {
		parts = append(parts, blind.Notes)
	}
	if len(parts) == 0 {
		return "未知冲突"
	}
	return strings.Join(parts, "；")
}

func blindSolveConflictIssue(snapshot FrozenItemSnapshot, blind BlindSolveResult) string {
	issue := blindSolveIssue(blind)
	if !blind.Agreed && !blind.Ambiguous {
		if expected := strings.TrimSpace(expectedAnswerForSnapshot(snapshot)); expected != "" {
			issue += "；期望答案：" + expected
		}
	}
	return issue
}

func strictSnapshotSpecs(snapshot FrozenItemSnapshot) []guardrail.FrozenItemSpec {
	specs := make([]guardrail.FrozenItemSpec, 0, len(snapshot.CheckItems))
	for _, item := range snapshot.CheckItems {
		weight := item.Weight
		if weight <= 0 || math.IsNaN(weight) || math.IsInf(weight, 0) {
			weight = 1
		}
		specs = append(specs, guardrail.FrozenItemSpec{
			Seq:      item.Seq,
			Ask:      item.Ask,
			Expected: item.Expected,
			Weight:   weight,
			MustHit:  item.MustHit,
			TargetID: item.TargetID,
			Declared: item.Declared,
		})
	}
	return specs
}

func (t *Tutor) buildOriginalSnapshot(target memory.LearningTarget, preferOriginal bool) (FrozenItemSnapshot, bool, error) {
	if target.OriginalQuestion == nil {
		return FrozenItemSnapshot{}, false, errors.New("目标没有可定位的资料原题")
	}
	question := originalQuestionText(target)
	if question == "" {
		return FrozenItemSnapshot{}, false, errors.New("资料原题缺少原问法")
	}
	answer := strings.TrimSpace(target.OriginalQuestion.Answer)
	if answer == "" {
		snapshot, _, err := t.generateSnapshotCandidate(context.Background(), snapshotGenerationSpec{
			Target:                target,
			Origin:                memory.OriginSourceOriginal,
			QuestionType:          "concept",
			ExactOriginalQuestion: question,
			SourceExcerpt:         target.ShortExample,
		})
		if err != nil {
			return snapshot, false, err
		}
		snapshot.Question = question
		snapshot.ItemOrigin = memory.OriginSourceOriginal
		snapshot.OriginalLocator = originalQuestionLocator(target)
		snapshot.OriginalQuestionNo = strings.TrimSpace(target.OriginalQuestion.QuestionNo)
		snapshot.BlindSolveSummary = nil
		return snapshot, len(t.strictSnapshotViolations(snapshot)) == 0, nil
	}
	questionType := "recall"
	if len([]rune(normalizeComparableText(answer))) > 16 {
		questionType = "concept"
	}
	ask := strings.TrimSpace(target.Title)
	if ask == "" {
		ask = "核心答案"
	}
	locator := originalQuestionLocator(target)
	snapshot := FrozenItemSnapshot{
		Question:           question,
		QuestionType:       questionType,
		PublicRequirements: strings.TrimSpace(target.ActionGoal),
		CheckItems: []FrozenCheckItem{{
			Seq: 1, Ask: ask, Expected: answer, Weight: 1, MustHit: true, TargetID: target.ID,
		}},
		MaxScore:           1,
		ItemOrigin:         memory.OriginSourceOriginal,
		SourceCitation:     strings.TrimSpace(target.SourceLocator),
		OriginalLocator:    locator,
		OriginalQuestionNo: strings.TrimSpace(target.OriginalQuestion.QuestionNo),
		ExpectedSolution:   answer,
		TaskType:           memory.TaskRecall,
	}
	if target.OriginalQuestion.Stem != "" {
		snapshot.PracticeAssumptions = ""
	}
	return snapshot, len(t.strictSnapshotViolations(snapshot)) == 0, nil
}

// StartSingleActivity 统一启动单点诊断、练习或复测。
func (t *Tutor) StartSingleActivity(ctx context.Context, req StartSingleActivityRequest) (ActivitySessionView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	kind := req.Kind
	if kind == "" {
		kind = memory.ActivitySinglePractice
	}
	if kind == memory.ActivityRetest {
		return t.StartTargetRetest(ctx, StartTargetRetestRequest{
			SessionID:             req.SessionID,
			WeaknessID:            req.RetestWeaknessID,
			RetestBindingToken:    req.RetestBindingToken,
			TargetSemanticVersion: req.TargetSemanticVersion,
			HypothesisID:          req.HypothesisID,
			ParentAttemptID:       req.ParentAttemptID,
			PreferOriginal:        req.PreferOriginal,
			RequireBlindSolve:     req.RequireBlindSolve,
			SkipDiagnosticProbe:   req.SkipDiagnosticProbe,
			SourceExcerpt:         req.SourceExcerpt,
		})
	}
	if !memory.ValidActivityKind(kind) || (kind != memory.ActivitySinglePractice && kind != memory.ActivitySingleDiagnostic) {
		return ActivitySessionView{}, fmt.Errorf("StartSingleActivity 不支持活动类型 %q", kind)
	}
	return t.startSingleActivityCore(ctx, req, kind)
}

func (t *Tutor) startSingleActivityCore(ctx context.Context, req StartSingleActivityRequest, kind memory.ActivityKind) (ActivitySessionView, error) {
	target, err := t.resolveLearningTarget(req.TargetID, req.KPID, req.SourceID, "")
	if err != nil {
		return ActivitySessionView{}, err
	}
	session, err := t.ensurePedagogySession(req.SessionID, target)
	if err != nil {
		return ActivitySessionView{}, err
	}
	var snapshot FrozenItemSnapshot
	intent := DiscriminativeIntent{}
	ungraded := false
	diagnosticProbe := false

	switch {
	case kind == memory.ActivitySingleDiagnostic && req.PreferOriginal && target.OriginalQuestion != nil:
		valid, validGate, originalErr := t.buildOriginalSnapshot(target, true)
		if originalErr != nil {
			return ActivitySessionView{}, originalErr
		}
		snapshot, ungraded = valid, !validGate
		intent = DiscriminativeIntent{
			PreservedSkill:   target.ActionGoal,
			ChangedCondition: "original_question",
			ChangeKind:       "transfer",
		}
	default:
		origin := memory.OriginAINew
		if strings.TrimSpace(req.ParentItemID) != "" || strings.TrimSpace(req.ParentAttemptID) != "" {
			origin = memory.OriginAIVariant
		}
		snapshot, intent, err = t.GenerateDiscriminativeVariant(ctx, VariantRequest{
			SessionID:             session.ID,
			TargetID:              target.ID,
			KPID:                  target.KPID,
			SourceID:              target.SourceID,
			ParentItemID:          req.ParentItemID,
			ParentAttemptID:       req.ParentAttemptID,
			HypothesisID:          req.HypothesisID,
			SourceExcerpt:         req.SourceExcerpt,
			QuestionType:          req.QuestionType,
			ChangeKind:            req.ChangeKind,
			ExactOriginalQuestion: req.ExactOriginalQuestion,
			LearnerRequest:        req.LearnerRequest,
			ItemOrigin:            origin,
			RequireBlindSolve:     req.RequireBlindSolve,
			SkipDiagnosticProbe:   req.SkipDiagnosticProbe,
			AllowSkipDiagnostic:   req.SkipDiagnosticProbe,
		})
		if err != nil {
			return ActivitySessionView{}, err
		}
		hypothesisID := strings.TrimSpace(req.HypothesisID)
		if hypothesisID == "" {
			hypothesisID = strings.TrimSpace(intent.HypothesisID)
		}
		if hypothesisID != "" && !req.SkipDiagnosticProbe {
			if hypothesis, hypErr := t.cfg.Store.GetErrorHypothesis(hypothesisID); hypErr == nil &&
				hypothesis.Status == memory.HypothesisUnknown {
				diagnosticProbe = true
			}
		}
	}

	mode := req.Mode
	if !memory.ValidTeachingMode(mode) {
		if kind == memory.ActivitySingleDiagnostic {
			mode = memory.ModeAssessment
		} else {
			mode = memory.ModePractice
		}
	}
	reveal := req.RevealPolicy
	if reveal == "" {
		if kind == memory.ActivitySinglePractice {
			reveal = memory.RevealImmediate
		} else {
			reveal = memory.RevealAfterSubmit
		}
	}
	helpPolicy := req.HelpPolicy
	if helpPolicy == "" {
		if kind == memory.ActivitySinglePractice {
			helpPolicy = memory.HelpAllow
		} else {
			helpPolicy = memory.HelpWarnBefore
		}
	}
	if !memory.ValidRevealPolicy(reveal) || !memory.ValidHelpPolicy(helpPolicy) {
		return ActivitySessionView{}, errors.New("非法揭晓或求助策略")
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		if target.Title != "" {
			title = target.Title
		} else {
			title = target.ActionGoal
		}
	}
	reason := "围绕当前学习目标进行单点操作。"
	switch kind {
	case memory.ActivitySingleDiagnostic:
		reason = "直接摸底可避免讲解泄露，并检验当前真实表现。"
	case memory.ActivityRetest:
		reason = "通过新的独立题验证指定盲区是否已能自己完成。"
	}
	scopeJSON, _ := json.Marshal(map[string]any{
		"target_id":               target.ID,
		"kp_id":                   target.KPID,
		"source_id":               target.SourceID,
		"parent_item_id":          req.ParentItemID,
		"parent_attempt_id":       req.ParentAttemptID,
		"hypothesis_id":           req.HypothesisID,
		"retest_weakness_id":      req.RetestWeaknessID,
		"retest_binding_token":    req.RetestBindingToken,
		"target_semantic_version": target.SemanticVersion,
	})
	planJSON, _ := json.Marshal(map[string]any{
		"kind": kind, "question_count": 1, "time_limit_sec": req.TimeLimitSec,
		"ungraded_discussion": ungraded,
	})
	activity, err := t.cfg.Store.CreateActivity(memory.Activity{
		SessionID:            session.ID,
		SourceID:             target.SourceID,
		Subject:              target.Subject,
		Kind:                 kind,
		Mode:                 mode,
		Title:                title,
		ScopeJSON:            string(scopeJSON),
		PlanJSON:             string(planJSON),
		RevealPolicy:         reveal,
		HelpPolicy:           helpPolicy,
		Lifecycle:            memory.LifecyclePlanning,
		TimeLimitSec:         req.TimeLimitSec,
		ResumeNote:           strings.TrimSpace(req.SourceExcerpt),
		RecommendationReason: reason,
	})
	if err != nil {
		return ActivitySessionView{}, err
	}
	if issues := learnerRequestIssuesForTarget(req.LearnerRequest, snapshot, target.Title); len(issues) > 0 {
		return ActivitySessionView{}, fmt.Errorf("%w: 未满足学生原始要求：%s", ErrQuestionGateFailed, formatLearnerRequestIssues(issues))
	}
	snapshot.LearnerRequest = strings.TrimSpace(req.LearnerRequest)
	snapshotJSON, _ := json.Marshal(snapshot)
	intentJSON, _ := json.Marshal(intent)
	status := memory.ItemPending
	if ungraded {
		status = memory.ItemUngradedDiscussion
	}
	version := target.SemanticVersion
	if version <= 0 {
		version = 1
	}
	item, err := t.cfg.Store.SaveActivityItem(memory.ActivityItem{
		ActivityID:               activity.ID,
		Seq:                      1,
		KPID:                     target.KPID,
		TargetID:                 target.ID,
		TargetSemanticVersion:    version,
		ItemOrigin:               snapshot.ItemOrigin,
		ParentItemID:             req.ParentItemID,
		ParentAttemptID:          req.ParentAttemptID,
		RetestWeaknessID:         req.RetestWeaknessID,
		RetestBindingToken:       req.RetestBindingToken,
		FrozenSnapshotJSON:       string(snapshotJSON),
		DiscriminativeIntentJSON: string(intentJSON),
		RevealState:              memory.ItemHidden,
		ItemStatus:               status,
		MaxScore:                 snapshot.MaxScore,
	})
	if err != nil {
		return ActivitySessionView{}, err
	}
	if err := t.cfg.Store.FreezeActivity(activity.ID); err != nil {
		return ActivitySessionView{}, err
	}
	view, err := t.ResumeActivity(activity.ID)
	if err != nil {
		return ActivitySessionView{}, err
	}
	if diagnosticProbe {
		view.DiagnosticProbeQuestion = snapshot.Question
		view.CanSkipDiagnostic = true
	}
	_ = item
	return view, nil
}

func (t *Tutor) ensurePedagogySession(sessionID string, target memory.LearningTarget) (memory.Session, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID != "" {
		session, err := t.cfg.Store.GetSession(sessionID)
		if err == nil {
			return session, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return memory.Session{}, err
		}
	}
	title := strings.TrimSpace(target.Subject)
	if title == "" {
		title = "私人老师"
	}
	return t.cfg.Store.CreateSession(memory.Session{
		ID:         sessionID,
		Subject:    target.Subject,
		SourceID:   target.SourceID,
		TargetKPID: target.KPID,
		Title:      title + "学习",
		Mode:       memory.SessionStudy,
	})
}

// StartTargetRetest 是工作台、盲区中心与整卷讲评共用的严格绑定复测入口。
func (t *Tutor) StartTargetRetest(ctx context.Context, req StartTargetRetestRequest) (ActivitySessionView, error) {
	weaknessID := strings.TrimSpace(req.WeaknessID)
	if weaknessID == "" {
		weaknessID = strings.TrimSpace(req.RetestWeaknessID)
	}
	if weaknessID == "" {
		return ActivitySessionView{}, errors.New("复测缺少 weakness_id")
	}
	requestedToken := strings.TrimSpace(req.RetestBindingToken)
	if requestedToken == "" {
		return ActivitySessionView{}, errors.New("复测缺少 retest_binding_token")
	}
	if req.TargetSemanticVersion <= 0 {
		return ActivitySessionView{}, errors.New("复测缺少 target_semantic_version")
	}
	weakness, err := t.cfg.Store.GetWeakness(weaknessID)
	if err != nil {
		return ActivitySessionView{}, err
	}
	if weakness.Status != memory.WeaknessActive {
		return ActivitySessionView{}, errors.New("该盲区已关闭，不能再创建绑定复测")
	}
	if strings.TrimSpace(weakness.TargetID) == "" {
		return ActivitySessionView{}, errors.New("盲区未绑定具体目标，不能生成条件复测")
	}
	storedToken := strings.TrimSpace(weakness.RetestBindingToken)
	if storedToken == "" || storedToken != requestedToken {
		return ActivitySessionView{}, fmt.Errorf("%w: 复测绑定令牌不匹配", memory.ErrWeaknessClosurePrecondition)
	}
	target, err := t.cfg.Store.GetLearningTarget(weakness.TargetID)
	if err != nil {
		return ActivitySessionView{}, err
	}
	version := target.SemanticVersion
	if version <= 0 {
		version = 1
	}
	if weakness.TargetSemanticVersion <= 0 || weakness.TargetSemanticVersion != version {
		return ActivitySessionView{}, fmt.Errorf("%w: 盲区绑定版本与当前目标语义版本不一致", memory.ErrWeaknessClosurePrecondition)
	}
	if req.TargetSemanticVersion != version {
		return ActivitySessionView{}, fmt.Errorf("%w: 复测目标语义版本已过期，需要重新确认", memory.ErrWeaknessClosurePrecondition)
	}
	token := storedToken
	hypothesisID := strings.TrimSpace(req.HypothesisID)
	if hypothesisID == "" {
		hypothesisID = strings.TrimSpace(weakness.HypothesisID)
	}
	parentAttemptID := strings.TrimSpace(req.ParentAttemptID)
	if parentAttemptID == "" {
		parentAttemptID = strings.TrimSpace(weakness.SourceAttemptID)
	}
	sourceExcerpt := strings.TrimSpace(req.SourceExcerpt)
	if sourceExcerpt == "" {
		chunks, chunkErr := t.sourceChunks(target.SourceID)
		if chunkErr != nil {
			return ActivitySessionView{}, chunkErr
		}
		sourceExcerpt = sourceExcerptForTarget(chunks, target)
	}
	view, err := t.startSingleActivityCore(ctx, StartSingleActivityRequest{
		SessionID:             req.SessionID,
		SourceID:              target.SourceID,
		KPID:                  target.KPID,
		TargetID:              target.ID,
		Kind:                  memory.ActivityRetest,
		Mode:                  memory.ModeReview,
		Title:                 "盲区复测：" + target.Title,
		PreferOriginal:        req.PreferOriginal,
		ParentAttemptID:       parentAttemptID,
		HypothesisID:          hypothesisID,
		ChangeKind:            "transfer",
		SourceExcerpt:         sourceExcerpt,
		RequireBlindSolve:     true,
		SkipDiagnosticProbe:   req.SkipDiagnosticProbe,
		RetestWeaknessID:      weakness.ID,
		RetestBindingToken:    token,
		TargetSemanticVersion: version,
		RevealPolicy:          memory.RevealAfterSubmit,
		HelpPolicy:            memory.HelpWarnBefore,
	}, memory.ActivityRetest)
	if err != nil {
		return ActivitySessionView{}, err
	}
	view.RetestBindingToken = token
	view.TargetSemanticVersion = version
	return view, nil
}

// SaveItemDraft 只更新草稿与草稿版本，不触碰冻结题面或评分快照。
func (t *Tutor) SaveItemDraft(itemID, draftText string, expectedRev int) error {
	item, err := t.cfg.Store.GetActivityItem(strings.TrimSpace(itemID))
	if err != nil {
		return err
	}
	if err := t.ensureDraftEditable(item.ActivityID); err != nil {
		return err
	}
	if err := t.cfg.Store.UpdateActivityItemDraft(item.ID, draftText, expectedRev); err != nil {
		return err
	}
	if item.ItemStatus == memory.ItemSkipped &&
		strings.TrimSpace(draftText) != "" &&
		strings.TrimSpace(draftText) != strings.TrimSpace(item.DraftText) {
		return t.cfg.Store.UpdateActivityItemFlags(
			item.ID,
			item.FlaggedUnsure,
			item.FollowupNote,
			memory.ItemPending,
			item.RevealState,
		)
	}
	return nil
}

func (t *Tutor) ensureDraftEditable(activityID string) error {
	activity, err := t.cfg.Store.GetActivity(strings.TrimSpace(activityID))
	if err != nil {
		return err
	}
	switch activity.Lifecycle {
	case memory.LifecycleSubmitted, memory.LifecycleGraded, memory.LifecycleClosed:
		return errors.New("活动已交卷或已评分，不能再修改草稿、标记或跳过状态")
	}
	return nil
}

// FlagItem 标记没把握、追记待追问问题或主动跳过；跳过不伪造错因假设。
func (t *Tutor) FlagItem(itemID string, flaggedUnsure bool, followupNote string, skip bool) error {
	item, err := t.cfg.Store.GetActivityItem(strings.TrimSpace(itemID))
	if err != nil {
		return err
	}
	if err := t.ensureDraftEditable(item.ActivityID); err != nil {
		return err
	}
	status := item.ItemStatus
	if skip {
		status = memory.ItemSkipped
	} else if item.ItemStatus == memory.ItemSkipped {
		status = memory.ItemPending
	}
	note := strings.TrimSpace(followupNote)
	if note == "" {
		note = item.FollowupNote
	} else if strings.TrimSpace(item.FollowupNote) != "" && !strings.Contains(item.FollowupNote, note) {
		note = strings.TrimSpace(item.FollowupNote) + "\n" + note
	}
	return t.cfg.Store.UpdateActivityItemFlags(item.ID, flaggedUnsure, note, status, item.RevealState)
}

// ResumeActivity 完整恢复活动、草稿、待追问、求助、待重试作答及上次推荐理由。
func (t *Tutor) ResumeActivity(sessionIDOrActivityID string) (ActivitySessionView, error) {
	key := strings.TrimSpace(sessionIDOrActivityID)
	if key == "" {
		return ActivitySessionView{}, errors.New("恢复活动缺少 session_id 或 activity_id")
	}
	activity, err := t.cfg.Store.GetActivity(key)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return ActivitySessionView{}, err
		}
		activities, listErr := t.cfg.Store.ListActivities(memory.ActivityFilter{SessionID: key})
		if listErr != nil {
			return ActivitySessionView{}, listErr
		}
		if len(activities) == 0 {
			return ActivitySessionView{}, errors.New("该会话没有可恢复的活动")
		}
		activity = chooseResumeActivity(activities)
	}
	return t.buildActivitySessionView(activity)
}

func chooseResumeActivity(activities []memory.Activity) memory.Activity {
	for _, lifecycle := range []memory.ActivityLifecycle{
		memory.LifecycleActive,
		memory.LifecyclePlanning,
		memory.LifecycleSubmitted,
		memory.LifecycleGraded,
		memory.LifecycleClosed,
	} {
		for _, activity := range activities {
			if activity.Lifecycle == lifecycle {
				return activity
			}
		}
	}
	return activities[0]
}

func (t *Tutor) buildActivitySessionView(activity memory.Activity) (ActivitySessionView, error) {
	items, err := t.cfg.Store.ListActivityItems(activity.ID)
	if err != nil {
		return ActivitySessionView{}, err
	}
	helpEvents, err := t.cfg.Store.ListHelpEvents(memory.HelpEventFilter{ActivityID: activity.ID})
	if err != nil {
		return ActivitySessionView{}, err
	}
	allAttempts, err := t.cfg.Store.ListAttemptsByActivity(activity.ID)
	if err != nil {
		return ActivitySessionView{}, err
	}
	index := activity.CurrentItemIndex
	if index < 0 || index >= len(items) {
		index = 0
		for i := range items {
			if items[i].ItemStatus == memory.ItemPending {
				index = i
				break
			}
		}
	}
	view := ActivitySessionView{
		Activity:                 activity,
		ActivityID:               activity.ID,
		SessionID:                activity.SessionID,
		Items:                    items,
		CurrentItemIndex:         index,
		HelpEvents:               helpEvents,
		HasDisplayedHelp:         len(activity.HelpAffectedItemIDs) > 0,
		LastRecommendationReason: activity.RecommendationReason,
		RecommendationReason:     activity.RecommendationReason,
		ResumeState:              string(activity.Lifecycle),
	}
	for i := range helpEvents {
		if helpEvents[i].Stage == memory.HelpDisplayed && helpEvents[i].RelevantToItem && helpEvents[i].TaintsIndependence {
			view.HasDisplayedHelp = true
			break
		}
	}
	targetAttemptID := ""
	if len(items) > 0 {
		item := items[index]
		view.CurrentItem = &item
		view.DraftText = item.DraftText
		view.FollowupNote = item.FollowupNote
		view.FlaggedUnsure = item.FlaggedUnsure
		targetAttemptID = item.ActiveAttemptID
		var snapshot FrozenItemSnapshot
		if err := json.Unmarshal([]byte(item.FrozenSnapshotJSON), &snapshot); err == nil &&
			strings.TrimSpace(item.FrozenSnapshotJSON) != "" && item.FrozenSnapshotJSON != "{}" {
			view.CurrentSnapshot = &snapshot
		}
		var intent DiscriminativeIntent
		if err := json.Unmarshal([]byte(item.DiscriminativeIntentJSON), &intent); err == nil &&
			strings.TrimSpace(item.DiscriminativeIntentJSON) != "" && item.DiscriminativeIntentJSON != "{}" {
			view.CurrentIntent = &intent
		}
	}
	for i := range allAttempts {
		attempt := allAttempts[i]
		switch attempt.GradingStatus {
		case memory.GradingFrozenPending, memory.GradingFailedRetryable,
			memory.GradingIncompleteOutput, memory.GradingClarificationNeeded:
			view.PendingAttempts = append(view.PendingAttempts, attempt)
			view.PendingResumeAttempts = append(view.PendingResumeAttempts, attempt)
		}
		if targetAttemptID != "" && attempt.ID == targetAttemptID {
			copyAttempt := attempt
			view.CurrentAttempt = &copyAttempt
		}
	}
	if len(view.PendingAttempts) > 0 {
		switch view.PendingAttempts[len(view.PendingAttempts)-1].GradingStatus {
		case memory.GradingFailedRetryable:
			view.ResumeState = "failed_retryable"
		case memory.GradingIncompleteOutput:
			view.ResumeState = "incomplete_output"
		case memory.GradingClarificationNeeded:
			view.ResumeState = "clarification_needed"
		default:
			view.ResumeState = "frozen_pending"
		}
	}
	if view.CurrentItem != nil {
		view.RetestBindingToken = view.CurrentItem.RetestBindingToken
		view.TargetSemanticVersion = view.CurrentItem.TargetSemanticVersion
	}
	if strings.TrimSpace(view.FollowupNote) != "" && view.ResumeState == string(activity.Lifecycle) {
		view.ResumeState = "followup_pending"
	}
	return view, nil
}

// CorrectErrorHypothesis 允许学生反驳、撤回或纠正老师的错因推测。
func (t *Tutor) CorrectErrorHypothesis(hypothesisID string, status memory.HypothesisStatus, studentCorrection string) error {
	hypothesisID = strings.TrimSpace(hypothesisID)
	if hypothesisID == "" {
		return errors.New("纠正错因假设缺少 hypothesis_id")
	}
	if status == "" {
		status = memory.HypothesisRefuted
	}
	if !memory.ValidHypothesisStatus(status) {
		return fmt.Errorf("非法错因假设状态: %q", status)
	}
	if status == memory.HypothesisRefuted || status == memory.HypothesisWithdrawn {
		if strings.TrimSpace(studentCorrection) == "" {
			return errors.New("反驳或撤回错因假设时必须保留学生原话")
		}
	}
	return t.cfg.Store.UpdateErrorHypothesisStatus(hypothesisID, status, strings.TrimSpace(studentCorrection), "student")
}

func hashAttemptPayload(rawAnswer string, kind memory.AttemptKind, itemID string) string {
	sum := sha256.Sum256([]byte(rawAnswer + string(kind) + itemID))
	return hex.EncodeToString(sum[:])
}

func sortedStrings(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

func compactJSON(v any) string {
	encoded, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

// SubmitItemAttemptRequest 提交冻结题面的首答、补答、修订或澄清。
type SubmitItemAttemptRequest struct {
	ActivityID     string
	ItemID         string
	RawAnswer      string
	Answer         string
	OpKey          string
	Kind           memory.AttemptKind
	AttemptKind    memory.AttemptKind
	PriorAttemptID string
	IsRetry        bool
}

// SubmitItemAttemptResult 返回冻结评分、独立程度、错因与盲区更新结果。
type SubmitItemAttemptResult struct {
	Attempt             memory.Attempt
	Item                memory.ActivityItem
	Activity            memory.Activity
	Verdict             guardrail.FrozenGradeResult
	Grade               guardrail.FrozenGradeResult
	FrozenGrade         guardrail.FrozenGradeResult
	EarnedScore         float64
	MaxScore            float64
	Score               float64
	Passed              bool
	Feedback            string
	ClarificationPrompt string
	NeedsClarification  bool
	IncompleteOutput    bool
	Retryable           bool
	Replayed            bool
	Independence        memory.IndependenceKind
	HelpDisplayed       bool
	HelpLevel           int
	TaintedIndependence bool
	Weakness            *memory.Weakness
	Hypothesis          *memory.ErrorHypothesis
	WeaknessClosed      bool
	ClosedWeaknessID    string
	SyncedDocs          []string
	SyncWarning         string
}

type storedVerdictItem struct {
	Seq           int      `json:"seq"`
	Status        string   `json:"status"`
	RevisionOp    string   `json:"revision_op"`
	Hit           bool     `json:"hit"`
	Credit        *float64 `json:"credit"`
	NotAsked      bool     `json:"not_asked"`
	Evidence      string   `json:"evidence"`
	Quote         string   `json:"quote"`
	UnclearPrompt string   `json:"unclear_prompt,omitempty"`
}

type storedVerdictPayload struct {
	Items             []storedVerdictItem             `json:"items"`
	Feedback          string                          `json:"feedback"`
	IsGuessUnverified bool                            `json:"is_guess_unverified"`
	ErrorHypothesis   *guardrail.ErrorHypothesisDraft `json:"error_hypothesis,omitempty"`
	Passed            bool                            `json:"passed"`
}

// SubmitItemAttempt 先冻结提交键，再在数据库事务外调用模型，最后用单事务落盘评分闭环。
func (t *Tutor) SubmitItemAttempt(ctx context.Context, req SubmitItemAttemptRequest) (SubmitItemAttemptResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	itemID := strings.TrimSpace(req.ItemID)
	if itemID == "" {
		return SubmitItemAttemptResult{}, errors.New("提交作答缺少 item_id")
	}
	item, err := t.cfg.Store.GetActivityItem(itemID)
	if err != nil {
		return SubmitItemAttemptResult{}, err
	}
	activityID := strings.TrimSpace(req.ActivityID)
	if activityID == "" {
		activityID = item.ActivityID
	}
	if activityID != item.ActivityID {
		return SubmitItemAttemptResult{}, errors.New("题目不属于指定活动")
	}
	if !item.Frozen {
		return SubmitItemAttemptResult{}, errors.New("题位尚未冻结，不能提交计分作答")
	}
	if item.ItemStatus == memory.ItemVoided || item.ItemStatus == memory.ItemUngradedDiscussion {
		return SubmitItemAttemptResult{}, errors.New("该题位不计分，不能提交计分作答")
	}
	if item.ItemStatus == memory.ItemSkipped {
		return SubmitItemAttemptResult{}, errors.New("主动跳过的题位不能直接计分提交")
	}
	activity, err := t.cfg.Store.GetActivity(activityID)
	if err != nil {
		return SubmitItemAttemptResult{}, err
	}
	if isExamActivityKind(activity.Kind) && activity.RevealPolicy == memory.RevealAfterSubmit &&
		(activity.Lifecycle == memory.LifecyclePlanning || activity.Lifecycle == memory.LifecycleActive) {
		return SubmitItemAttemptResult{}, ErrExamNotSubmitted
	}
	var snapshot FrozenItemSnapshot
	if err := json.Unmarshal([]byte(item.FrozenSnapshotJSON), &snapshot); err != nil {
		return SubmitItemAttemptResult{}, fmt.Errorf("解析冻结题面快照失败: %w", err)
	}
	if len(snapshot.CheckItems) == 0 {
		return SubmitItemAttemptResult{}, errors.New("冻结题面缺少评分项")
	}
	rawAnswer := req.RawAnswer
	if rawAnswer == "" {
		rawAnswer = req.Answer
	}
	kind := req.Kind
	if kind == "" {
		kind = req.AttemptKind
	}

	attempts, err := t.cfg.Store.ListAttemptsByItem(itemID)
	if err != nil {
		return SubmitItemAttemptResult{}, err
	}
	opKey := strings.TrimSpace(req.OpKey)
	var existingByOp *memory.Attempt
	if opKey != "" {
		for i := range attempts {
			if attempts[i].OpKey == opKey {
				copyAttempt := attempts[i]
				existingByOp = &copyAttempt
				break
			}
		}
	}
	priorAttempt, err := t.selectPriorAttempt(itemID, attempts, req.PriorAttemptID, opKey)
	if err != nil {
		return SubmitItemAttemptResult{}, err
	}
	roundNo := len(attempts) + 1
	if existingByOp != nil {
		roundNo = existingByOp.RoundNo
		if kind == "" {
			kind = existingByOp.Kind
		}
	}
	if kind == "" {
		if priorAttempt != nil || len(attempts) > 0 || req.IsRetry {
			kind = memory.AttemptRetry
		} else {
			kind = memory.AttemptInitial
		}
	}
	if !memory.ValidAttemptKind(kind) {
		return SubmitItemAttemptResult{}, fmt.Errorf("非法作答轮次类型: %q", kind)
	}
	payloadHash := hashAttemptPayload(rawAnswer, kind, itemID)
	if opKey == "" {
		opKey = fmt.Sprintf("item:%s:round:%d", itemID, roundNo)
	}
	initialAttempt := memory.Attempt{
		ActivityID:           activityID,
		ItemID:               itemID,
		RoundNo:              roundNo,
		Kind:                 kind,
		OpKey:                opKey,
		PayloadHash:          payloadHash,
		RawAnswer:            rawAnswer,
		EffectiveAnswer:      rawAnswer,
		RevisionOpsJSON:      "[]",
		GradingStatus:        memory.GradingFrozenPending,
		ActiveGradingVersion: 1,
		VerdictJSON:          "{}",
		MaxScore:             snapshot.MaxScore,
		HelpDisplayedLevel:   itemHelpLevelPlaceholder(),
		CreatedAt:            t.now(),
	}
	attempt, replayed, err := t.cfg.Store.CreateOrGetAttemptIdempotent(initialAttempt)
	if err != nil {
		return SubmitItemAttemptResult{}, err
	}
	if replayed && attempt.GradingStatus == memory.GradingGraded {
		return t.buildReplayResult(item, activity, snapshot, attempt)
	}

	priorStates, err := priorStatesFromAttempt(snapshot, priorAttempt)
	if err != nil {
		return SubmitItemAttemptResult{}, err
	}
	version := attempt.ActiveGradingVersion
	if version <= 0 {
		version = 1
	}
	if replayed {
		version++
	}

	var graded guardrail.FrozenGradeResult
	evalErr := error(nil)
	if strings.TrimSpace(rawAnswer) == "" {
		graded = t.emptyAnswerGrade(snapshot, len(priorStates) > 0)
	} else {
		msgs := t.buildFrozenGradingMessages(snapshot, attempts, attempt, priorAttempt)
		rawModelOutput, modelErr := t.chat(ctx, msgs, 0.0, true)
		if modelErr != nil {
			return t.commitRetryableFailure(ctx, attempt, activity, item, snapshot, memory.GradingFailedRetryable, modelErr)
		}
		graded, evalErr = guardrail.EvaluateFrozenGrading(strictSnapshotSpecs(snapshot), rawModelOutput, priorStates, t.cfg.PassThreshold)
	}
	if evalErr != nil {
		attempt.GradingStatus = memory.GradingIncompleteOutput
		attempt.ActiveGradingVersion = version
		preserve := pendingPreserveState(item)
		commit, commitErr := t.cfg.Store.CommitAttemptGradingTx(memory.GradingCommitInput{
			AttemptID: attempt.ID, GradingStatus: memory.GradingIncompleteOutput,
			ActiveGradingVersion: version, VerdictJSON: "{}",
			EarnedScore: preserve.EarnedScore, Passed: false,
			ItemStatus: preserve.ItemStatus, RevealState: preserve.RevealState,
		})
		if commitErr != nil {
			return SubmitItemAttemptResult{}, commitErr
		}
		return SubmitItemAttemptResult{
			Attempt: commit.Attempt, Item: commit.Item, Activity: commit.Activity,
			IncompleteOutput: true, Retryable: true,
			Feedback: "评分模型输出不完整或无法解析，未把系统失败算作学生漏答，请重试。",
		}, fmt.Errorf("%w: %v", ErrGradingRetryable, evalErr)
	}

	if graded.Status == guardrail.FrozenGradingIncompleteOutput {
		preserve := pendingPreserveState(item)
		commit, commitErr := t.cfg.Store.CommitAttemptGradingTx(memory.GradingCommitInput{
			AttemptID: attempt.ID, GradingStatus: memory.GradingIncompleteOutput,
			ActiveGradingVersion: version, VerdictJSON: graded.RawJSON,
			EarnedScore: preserve.EarnedScore, Passed: false,
			ItemStatus: preserve.ItemStatus, RevealState: preserve.RevealState,
			IsGuessUnverified: graded.IsGuessUnverified,
		})
		if commitErr != nil {
			return SubmitItemAttemptResult{}, commitErr
		}
		return SubmitItemAttemptResult{
			Attempt: commit.Attempt, Item: commit.Item, Activity: commit.Activity,
			Verdict: graded, Grade: graded, FrozenGrade: graded,
			IncompleteOutput: true, Retryable: true,
			Feedback: "评分模型漏返了冻结评分项，系统没有把它判成学生漏答，也没有给满分。请重试。",
		}, fmt.Errorf("%w: 模型漏返 %v", ErrGradingRetryable, graded.MissingModelSeqs)
	}
	if graded.Status == guardrail.FrozenGradingClarificationNeeded {
		preserve := pendingPreserveState(item)
		commit, commitErr := t.cfg.Store.CommitAttemptGradingTx(memory.GradingCommitInput{
			AttemptID: attempt.ID, GradingStatus: memory.GradingClarificationNeeded,
			ActiveGradingVersion: version, VerdictJSON: graded.RawJSON,
			EarnedScore: preserve.EarnedScore, Passed: false,
			ItemStatus: preserve.ItemStatus, RevealState: preserve.RevealState,
		})
		if commitErr != nil {
			return SubmitItemAttemptResult{}, commitErr
		}
		return SubmitItemAttemptResult{
			Attempt: commit.Attempt, Item: commit.Item, Activity: commit.Activity,
			Verdict: graded, Grade: graded, FrozenGrade: graded,
			NeedsClarification: true, ClarificationPrompt: graded.ClarificationPrompt,
			Feedback: graded.Feedback,
		}, nil
	}

	return t.commitGradedAttempt(ctx, attempt, activity, item, snapshot, graded, version, priorAttempt)
}

func itemHelpLevelPlaceholder() int { return 0 }

type pendingItemPreserve struct {
	EarnedScore float64
	ItemStatus  memory.ItemStatus
	RevealState memory.RevealState
}

// pendingPreserveState 让未完成的补答/修订不抹掉题位此前已生效的有效得分与揭晓状态。
func pendingPreserveState(item memory.ActivityItem) pendingItemPreserve {
	if item.ItemStatus != memory.ItemAnswered && item.ActiveAttemptID == "" {
		return pendingItemPreserve{}
	}
	return pendingItemPreserve{
		EarnedScore: item.EarnedScore,
		ItemStatus:  item.ItemStatus,
		RevealState: item.RevealState,
	}
}

func (t *Tutor) selectPriorAttempt(itemID string, attempts []memory.Attempt, priorID, opKey string) (*memory.Attempt, error) {
	if strings.TrimSpace(priorID) != "" {
		prior, err := t.cfg.Store.GetAttempt(strings.TrimSpace(priorID))
		if err != nil {
			return nil, err
		}
		if prior.ItemID != itemID {
			return nil, errors.New("prior_attempt_id 不属于当前题目")
		}
		copyPrior := prior
		return &copyPrior, nil
	}
	var latest *memory.Attempt
	for i := range attempts {
		attempt := attempts[i]
		if opKey != "" && attempt.OpKey == opKey {
			continue
		}
		if attempt.GradingStatus != memory.GradingGraded {
			continue
		}
		copyAttempt := attempt
		latest = &copyAttempt
	}
	return latest, nil
}

func priorStatesFromAttempt(snapshot FrozenItemSnapshot, prior *memory.Attempt) (map[int]guardrail.PriorItemState, error) {
	if prior == nil || strings.TrimSpace(prior.VerdictJSON) == "" || prior.VerdictJSON == "{}" {
		return nil, nil
	}
	priorResult, err := guardrail.EvaluateFrozenGrading(strictSnapshotSpecs(snapshot), prior.VerdictJSON, nil, 0.8)
	if err != nil {
		return nil, nil
	}
	states := make(map[int]guardrail.PriorItemState, len(priorResult.ItemResults))
	for _, item := range priorResult.ItemResults {
		states[item.Seq] = guardrail.PriorItemState{
			Seq: item.Seq, Hit: item.Hit, Credit: item.Credit,
			Evidence: item.Evidence, Quote: item.Quote,
		}
	}
	return states, nil
}

const frozenGradingInstructions = "你是冻结评分语义裁判。只判断学生完整原话是否命中冻结评分项，不得修改、删除或缩小评分项与分母。" +
	"语义等价优先；同一概念的常见同义术语、口语转述、量词或表达顺序变化都算命中，不要求逐字复述评分项措辞；" +
	"但错数、不同概念或空泛表述不得命中。不扣题面未问的理由、页码或已知前提。" +
	"本轮 user 消息是学生最新作答。必须理解同句后半句修正/撤回以及跨轮补答、改口与撤回：" +
	"凡学生本轮新答、补答（包括补全上一轮漏答项）或修改的评分项，必须输出 revision_op=replace 并按本轮原话重新判定，" +
	"绝不可对本轮已新答、补答或改口的项输出 revision_op=keep；" +
	"仅当上一有效作答存在且某评分项在本轮完全未提及时，才输出 revision_op=keep 沿用上一有效作答，不要当成漏答；" +
	"明确撤回的项输出 revision_op=withdraw；指代不清的项输出 revision_op=unclear。" +
	"每个冻结项必须返回一个结果，绝不可输出 not_asked。正确猜中但无依据时设 is_guess_unverified=true；" +
	"错因假设只能依据学生本轮原话中在最终答案之外明确写出的理由、条件或推导步骤判断；" +
	"若学生只给出最终答案、选项、标签或数值，没有额外写出推理依据或过程，" +
	"或无法从原话直接看出具体错因，必须设 unknown=true、description=\"\" 且 student_quote=\"\"；" +
	"严禁仅仅因为学生答案与标准答案不同，就反推或编造“将A与B混淆”“把X误当成Y”之类错因；" +
	"只有当学生本轮原话在最终答案之外还明确写出了可复述的理由、依据或步骤片段时，才设 unknown=false，" +
	"在 description 中用一句话概括该错因，且 student_quote 必须摘录那段理由或步骤原话，不能只摘录最终答案词本身。" +
	"只输出 JSON：{\"items\":[{\"seq\":1,\"status\":\"hit|partial|miss|withdrawn\",\"revision_op\":\"keep|withdraw|replace|unclear\"," +
	"\"hit\":true,\"credit\":1,\"not_asked\":false,\"evidence\":\"依据\",\"quote\":\"学生原话\",\"unclear_prompt\":\"\"}]," +
	"\"feedback\":\"自然反馈\",\"is_guess_unverified\":false,\"error_hypothesis\":{\"description\":\"\",\"student_quote\":\"\",\"unknown\":true}}。"

func (t *Tutor) buildFrozenGradingMessages(snapshot FrozenItemSnapshot, attempts []memory.Attempt, current memory.Attempt, prior *memory.Attempt) []llm.Message {
	var system strings.Builder
	system.WriteString(frozenGradingInstructions)
	system.WriteString("\n\n冻结题面与评分项：\n")
	system.WriteString(compactJSON(snapshot))
	system.WriteString("\n\n历史作答：\n")
	for _, attempt := range attempts {
		if attempt.ID == current.ID {
			continue
		}
		if prior != nil && (attempt.RoundNo > prior.RoundNo ||
			(attempt.RoundNo == prior.RoundNo && attempt.ID != prior.ID)) {
			continue
		}
		fmt.Fprintf(&system, "- 第 %d 轮（%s，%s）：%s\n", attempt.RoundNo, attempt.Kind, attempt.GradingStatus, attempt.RawAnswer)
	}
	if prior != nil {
		fmt.Fprintf(&system, "\n用于 keep 的上一有效作答（第 %d 轮）：\n%s\n", prior.RoundNo, prior.RawAnswer)
	}
	system.WriteString("\n请逐项输出冻结 seq 的 revision_op 与 quote；若学生指代不清，输出 revision_op=unclear 与明确澄清问题。")
	if prior != nil {
		system.WriteString("注意：后续 user 消息是学生本轮最新作答；本轮新答、补答（即使上一轮漏答）或改口的项必须用 revision_op=replace，仅本轮完全未提及的项才用 revision_op=keep。")
	}

	directives := system.String()
	assembled, assembleErr := t.assemble(hctx.AssembleInput{
		SystemDirectives:    directives,
		Query:               "冻结评分",
		CurrentUserTurn:     hctx.Turn{Role: llm.RoleUser, Content: current.RawAnswer},
		PreserveCurrentUser: true,
	})
	if assembleErr != nil {
		return []llm.Message{llm.SystemMessage(directives), llm.UserMessage(current.RawAnswer)}
	}
	messages := append([]llm.Message(nil), assembled.Messages...)

	// 小预算下编排器会按优先级裁剪指令；冻结评分规范、评分项与上一有效作答必须完整保留。
	var systemText strings.Builder
	for _, message := range messages {
		if message.Role == llm.RoleSystem {
			systemText.WriteString(message.TextContent())
			systemText.WriteString("\n")
		}
	}
	if !strings.Contains(systemText.String(), directives) {
		messages = []llm.Message{llm.SystemMessage(directives)}
	}
	if len(messages) == 0 || messages[len(messages)-1].Role != llm.RoleUser ||
		messages[len(messages)-1].TextContent() != current.RawAnswer {
		messages = append(messages, llm.UserMessage(current.RawAnswer))
	}
	return messages
}

func (t *Tutor) emptyAnswerGrade(snapshot FrozenItemSnapshot, hasPrior bool) guardrail.FrozenGradeResult {
	payload := storedVerdictPayload{Feedback: "本轮没有有效作答。", Passed: false}
	for _, item := range snapshot.CheckItems {
		op := "withdraw"
		if !hasPrior {
			op = "replace"
		}
		credit := 0.0
		payload.Items = append(payload.Items, storedVerdictItem{
			Seq: item.Seq, Status: "miss", RevisionOp: op, Hit: false,
			Credit: &credit, NotAsked: false,
		})
	}
	raw := compactJSON(payload)
	result, err := guardrail.EvaluateFrozenGrading(strictSnapshotSpecs(snapshot), raw, nil, t.cfg.PassThreshold)
	if err != nil {
		return guardrail.FrozenGradeResult{Status: guardrail.FrozenGradingIncompleteOutput, RawJSON: raw}
	}
	return result
}

func (t *Tutor) commitRetryableFailure(
	ctx context.Context,
	attempt memory.Attempt,
	activity memory.Activity,
	item memory.ActivityItem,
	snapshot FrozenItemSnapshot,
	status memory.GradingStatus,
	cause error,
) (SubmitItemAttemptResult, error) {
	preserve := pendingPreserveState(item)
	commit, err := t.cfg.Store.CommitAttemptGradingTx(memory.GradingCommitInput{
		AttemptID: attempt.ID, GradingStatus: status, ActiveGradingVersion: attempt.ActiveGradingVersion,
		VerdictJSON: "{}", EarnedScore: preserve.EarnedScore, Passed: false,
		ItemStatus: preserve.ItemStatus, RevealState: preserve.RevealState,
	})
	if err != nil {
		return SubmitItemAttemptResult{}, err
	}
	return SubmitItemAttemptResult{
		Attempt: commit.Attempt, Item: commit.Item, Activity: commit.Activity,
		Retryable: true, IncompleteOutput: status == memory.GradingIncompleteOutput,
		Feedback: "模型调用失败；草稿、原答与提交键已保留，未写盲区也未扣分。请重试。",
	}, fmt.Errorf("%w: %v", ErrGradingRetryable, cause)
}

func (t *Tutor) commitGradedAttempt(
	ctx context.Context,
	attempt memory.Attempt,
	activity memory.Activity,
	item memory.ActivityItem,
	snapshot FrozenItemSnapshot,
	graded guardrail.FrozenGradeResult,
	version int,
	prior *memory.Attempt,
) (SubmitItemAttemptResult, error) {
	if graded.Hypothesis != nil && graded.Hypothesis.Unknown {
		cleanDraft := *graded.Hypothesis
		cleanDraft.Description = ""
		graded.Hypothesis = &cleanDraft
	}
	tainted, _, err := t.cfg.Store.HasTaintingHelp(activity.ID, item.ID)
	if err != nil {
		return SubmitItemAttemptResult{}, err
	}
	helpLevel, err := t.displayedHelpLevel(activity.ID, item.ID, attempt.HelpDisplayedLevel)
	if err != nil {
		return SubmitItemAttemptResult{}, err
	}
	independence := memory.IndepIndependent
	switch {
	case graded.IsGuessUnverified:
		independence = memory.IndepGuessUnverified
	case tainted || helpLevel > 0:
		independence = memory.IndepAssisted
	case attempt.Kind != memory.AttemptInitial || prior != nil:
		independence = memory.IndepRetry
	}

	scoreRatio := graded.Score
	if scoreRatio < 0 {
		scoreRatio = 0
	}
	if scoreRatio > 1 {
		scoreRatio = 1
	}
	earnedScore := scoreRatio * snapshot.MaxScore
	if snapshot.MaxScore <= 0 {
		earnedScore = graded.EarnedPoints
	}
	storedJSON := canonicalVerdictJSON(graded)
	hypothesis := errorHypothesisFromGrade(item, attempt.ID, graded, independence)

	var closeSpec *memory.ConditionalWeaknessCloseSpec
	if item.RetestWeaknessID != "" && graded.Passed && independence == memory.IndepIndependent &&
		!graded.IsGuessUnverified && !tainted && helpLevel == 0 && attempt.Kind == memory.AttemptInitial {
		if weakness, loadErr := t.cfg.Store.GetWeakness(item.RetestWeaknessID); loadErr == nil {
			tokenMatches := strings.TrimSpace(weakness.RetestBindingToken) != "" &&
				weakness.RetestBindingToken == item.RetestBindingToken
			versionMatches := weakness.TargetSemanticVersion > 0 &&
				weakness.TargetSemanticVersion == item.TargetSemanticVersion
			if weakness.Status == memory.WeaknessActive && weakness.TargetID == item.TargetID &&
				versionMatches && tokenMatches {
				closeSpec = &memory.ConditionalWeaknessCloseSpec{
					WeaknessID:            weakness.ID,
					TargetID:              item.TargetID,
					TargetSemanticVersion: item.TargetSemanticVersion,
					RetestBindingToken:    item.RetestBindingToken,
					ItemCoversTarget:      true,
					Independent:           true,
					Passed:                true,
					ResolvedSessionID:     activity.SessionID,
				}
			}
		}
	}

	var weaknessInput *memory.Weakness
	needsWeakness := !graded.Passed || independence != memory.IndepIndependent
	if needsWeakness && closeSpec == nil {
		if item.RetestWeaknessID != "" {
			weaknessInput = nil
		} else {
			weaknessInput, err = t.buildWeaknessForAttempt(item, activity, attempt, snapshot, graded, independence, hypothesis)
			if err != nil {
				return SubmitItemAttemptResult{}, err
			}
		}
	}

	var evidence *memory.TargetEvidence
	if item.TargetID != "" {
		evidence = &memory.TargetEvidence{
			TargetID:              item.TargetID,
			TargetSemanticVersion: item.TargetSemanticVersion,
			KPID:                  item.KPID,
			TaskType:              snapshot.TaskType,
			HelpDisplayed:         tainted || helpLevel > 0,
			HelpLevel:             helpLevel,
			Independence:          independence,
			Passed:                graded.Passed,
			ScoreRatio:            scoreRatio,
			QuoteSnippet:          attempt.RawAnswer,
			ObservedAt:            t.now(),
		}
	}
	commit, err := t.cfg.Store.CommitAttemptGradingTx(memory.GradingCommitInput{
		AttemptID:            attempt.ID,
		GradingStatus:        memory.GradingGraded,
		ActiveGradingVersion: version,
		VerdictJSON:          storedJSON,
		EarnedScore:          earnedScore,
		Passed:               graded.Passed,
		IsGuessUnverified:    graded.IsGuessUnverified,
		HelpDisplayedLevel:   helpLevel,
		TaskType:             snapshot.TaskType,
		Independence:         independence,
		QuoteSnippet:         attempt.RawAnswer,
		ObservedAt:           t.now(),
		Evidence:             evidence,
		Hypothesis:           hypothesis,
		ItemStatus:           memory.ItemAnswered,
		WeaknessClose:        closeSpec,
		Weakness:             weaknessInput,
		ResolvedSessionID:    activity.SessionID,
	})
	if err != nil {
		return SubmitItemAttemptResult{}, err
	}
	if !isExamActivityKind(activity.Kind) && commit.Activity.Lifecycle == memory.LifecycleActive {
		if err := t.cfg.Store.UpdateActivityState(memory.Activity{ID: activity.ID, Lifecycle: memory.LifecycleGraded}); err != nil {
			return SubmitItemAttemptResult{}, err
		}
		updated, loadErr := t.cfg.Store.GetActivity(activity.ID)
		if loadErr != nil {
			return SubmitItemAttemptResult{}, loadErr
		}
		commit.Activity = updated
	}

	result := SubmitItemAttemptResult{
		Attempt:             commit.Attempt,
		Item:                commit.Item,
		Activity:            commit.Activity,
		Verdict:             graded,
		Grade:               graded,
		FrozenGrade:         graded,
		EarnedScore:         earnedScore,
		MaxScore:            snapshot.MaxScore,
		Score:               scoreRatio,
		Passed:              graded.Passed,
		Feedback:            graded.Feedback,
		Independence:        independence,
		HelpDisplayed:       tainted || helpLevel > 0,
		HelpLevel:           helpLevel,
		TaintedIndependence: tainted || helpLevel > 0,
		Weakness:            commit.Weakness,
		Hypothesis:          commit.Hypothesis,
		WeaknessClosed:      commit.WeaknessClosed,
		ClosedWeaknessID:    commit.ClosedWeaknessID,
	}
	if doc, syncErr := t.syncSessionDoc(activity.SessionID); syncErr != nil {
		result.SyncWarning = "评分已提交，但同步盲区 Markdown 失败：" + syncErr.Error()
	} else if doc != "" {
		result.SyncedDocs = append(result.SyncedDocs, doc)
	}
	return result, nil
}

func canonicalVerdictJSON(graded guardrail.FrozenGradeResult) string {
	payload := storedVerdictPayload{
		Feedback:          graded.Feedback,
		IsGuessUnverified: graded.IsGuessUnverified,
		ErrorHypothesis:   graded.Hypothesis,
		Passed:            graded.Passed,
	}
	for _, item := range graded.ItemResults {
		credit := item.Credit
		payload.Items = append(payload.Items, storedVerdictItem{
			Seq: item.Seq, Status: item.Status, RevisionOp: item.RevisionOp,
			Hit: item.Hit, Credit: &credit, NotAsked: false,
			Evidence: item.Evidence, Quote: item.Quote, UnclearPrompt: item.UnclearPrompt,
		})
	}
	return compactJSON(payload)
}

func errorHypothesisFromGrade(item memory.ActivityItem, attemptID string, graded guardrail.FrozenGradeResult, independence memory.IndependenceKind) *memory.ErrorHypothesis {
	draft := graded.Hypothesis
	shouldStore := draft != nil || !graded.Passed || independence == memory.IndepGuessUnverified
	if !shouldStore {
		return nil
	}
	description := ""
	quote := ""
	status := memory.HypothesisUnknown
	if draft != nil {
		description = strings.TrimSpace(draft.Description)
		quote = strings.TrimSpace(draft.StudentQuote)
		if !draft.Unknown && (description != "" || quote != "") {
			status = memory.HypothesisProposed
		}
	}
	return &memory.ErrorHypothesis{
		TargetID:        item.TargetID,
		KPID:            item.KPID,
		SourceAttemptID: attemptID,
		ActivityID:      item.ActivityID,
		ItemID:          item.ID,
		Description:     description,
		StudentQuote:    quote,
		Status:          status,
	}
}

func (t *Tutor) displayedHelpLevel(activityID, itemID string, priorLevel int) (int, error) {
	level := priorLevel
	events, err := t.cfg.Store.ListHelpEvents(memory.HelpEventFilter{
		ActivityID: activityID,
		ItemID:     itemID,
		Stage:      memory.HelpDisplayed,
	})
	if err != nil {
		return level, err
	}
	for _, event := range events {
		if !event.RelevantToItem || !event.TaintsIndependence {
			continue
		}
		parsed := helpLevelFromKind(event.HelpKind)
		if parsed > level {
			level = parsed
		}
		if level == 0 {
			level = 1
		}
	}
	return level, nil
}

func helpLevelFromKind(kind string) int {
	lower := strings.ToLower(strings.TrimSpace(kind))
	for _, level := range []int{1, 2, 3} {
		if strings.Contains(lower, fmt.Sprintf("l%d", level)) {
			return level
		}
	}
	return 0
}

func (t *Tutor) buildWeaknessForAttempt(
	item memory.ActivityItem,
	activity memory.Activity,
	attempt memory.Attempt,
	snapshot FrozenItemSnapshot,
	graded guardrail.FrozenGradeResult,
	independence memory.IndependenceKind,
	hypothesis *memory.ErrorHypothesis,
) (*memory.Weakness, error) {
	target, err := t.cfg.Store.GetLearningTarget(item.TargetID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	kpID, err := t.resolveWeaknessKPID(item, activity, target)
	if err != nil {
		return nil, err
	}
	reason := "grading_not_passed"
	switch {
	case graded.IsGuessUnverified:
		reason = "guess_unverified"
	case !graded.Passed:
		reason = "grading_not_passed"
	case independence == memory.IndepAssisted:
		reason = "used_help"
	case independence == memory.IndepRetry:
		reason = "passed_on_retry"
	}
	weakness := memory.Weakness{
		KPID:                  kpID,
		SessionID:             activity.SessionID,
		SourceID:              activity.SourceID,
		Subject:               activity.Subject,
		Title:                 target.Title,
		Reason:                reason,
		Notes:                 graded.Feedback,
		HintLevelUsed:         attempt.HelpDisplayedLevel,
		Status:                memory.WeaknessActive,
		TargetID:              item.TargetID,
		TargetSemanticVersion: item.TargetSemanticVersion,
		SourceAttemptID:       attempt.ID,
		NextVerifyGoal:        target.ActionGoal,
		RetestBindingToken:    "wb:" + attempt.ID,
	}
	if strings.TrimSpace(weakness.Title) == "" {
		weakness.Title = strings.TrimSpace(target.ActionGoal)
	}
	if strings.TrimSpace(weakness.NextVerifyGoal) == "" {
		weakness.NextVerifyGoal = "在无帮助的新题中独立完成目标"
	}
	if hypothesis != nil {
		weakness.HypothesisID = hypothesis.ID
	}
	if existing, listErr := t.cfg.Store.ListWeaknesses(memory.WeaknessFilter{
		TargetID: item.TargetID,
		Status:   memory.WeaknessActive,
	}); listErr == nil {
		for _, candidate := range existing {
			if !candidate.PersonalArchived {
				weakness.ID = candidate.ID
				if weakness.RetestBindingToken == "" || candidate.RetestBindingToken != "" {
					if candidate.RetestBindingToken != "" {
						weakness.RetestBindingToken = candidate.RetestBindingToken
					}
				}
				break
			}
		}
	}
	return &weakness, nil
}

func (t *Tutor) resolveWeaknessKPID(item memory.ActivityItem, activity memory.Activity, target memory.LearningTarget) (string, error) {
	backfillTarget := func(kpID string) error {
		if kpID == "" || strings.TrimSpace(target.ID) == "" || strings.TrimSpace(target.KPID) != "" {
			return nil
		}
		target.KPID = kpID
		_, err := t.cfg.Store.UpdateLearningTargetMeta(target)
		return err
	}
	for _, candidate := range []string{strings.TrimSpace(item.KPID), strings.TrimSpace(target.KPID)} {
		if candidate == "" {
			continue
		}
		if kp, err := t.cfg.Store.GetKnowledgePoint(candidate); err == nil && strings.TrimSpace(kp.ID) != "" {
			if err := backfillTarget(candidate); err != nil {
				return "", err
			}
			return candidate, nil
		}
	}
	sourceID := firstNonEmpty(target.SourceID, activity.SourceID)
	targetTitle := strings.TrimSpace(firstNonEmpty(target.Title, target.ActionGoal))
	kps, err := t.cfg.Store.ListKnowledgePoints(memory.KPFilter{SourceID: sourceID})
	if err != nil {
		return "", err
	}
	for _, kp := range kps {
		chunkMatched := kp.ChunkID != "" && kp.ChunkID == target.ChunkID
		titleMatched := targetTitle != "" && strings.TrimSpace(kp.Title) == targetTitle
		if !chunkMatched && !titleMatched {
			continue
		}
		if err := backfillTarget(kp.ID); err != nil {
			return "", err
		}
		return kp.ID, nil
	}
	if sourceID == "" {
		return "", fmt.Errorf("无法为学习目标解析知识点：目标 %q 未提供来源", item.TargetID)
	}
	if _, err := t.cfg.Store.GetSource(sourceID); err != nil {
		return "", fmt.Errorf("无法为学习目标解析知识点：来源 %q 不可用: %w", sourceID, err)
	}
	kp, err := t.cfg.Store.SaveKnowledgePoint(memory.KnowledgePoint{
		SourceID:      sourceID,
		ChunkID:       target.ChunkID,
		Subject:       firstNonEmpty(target.Subject, activity.Subject),
		Title:         firstNonEmpty(target.Title, target.ActionGoal, "学习目标"),
		Summary:       target.ActionGoal,
		SourceLocator: target.SourceLocator,
		Status:        memory.StatusUntested,
		Enabled:       true,
	})
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(kp.ID) == "" {
		return "", errors.New("为学习目标创建知识点失败：返回空 ID")
	}
	if err := backfillTarget(kp.ID); err != nil {
		return "", err
	}
	return kp.ID, nil
}

func (t *Tutor) buildReplayResult(item memory.ActivityItem, activity memory.Activity, snapshot FrozenItemSnapshot, attempt memory.Attempt) (SubmitItemAttemptResult, error) {
	graded, err := guardrail.EvaluateFrozenGrading(strictSnapshotSpecs(snapshot), attempt.VerdictJSON, nil, t.cfg.PassThreshold)
	if err != nil {
		return SubmitItemAttemptResult{}, fmt.Errorf("重放已评分作答失败: %w", err)
	}
	var evidence *memory.TargetEvidence
	if evidenceList, listErr := t.cfg.Store.ListTargetEvidence(memory.EvidenceFilter{AttemptID: attempt.ID}); listErr == nil && len(evidenceList) > 0 {
		copyEvidence := evidenceList[len(evidenceList)-1]
		evidence = &copyEvidence
	}
	independence := memory.IndepIndependent
	if evidence != nil {
		independence = evidence.Independence
	}
	var weakness *memory.Weakness
	if weaknessList, listErr := t.cfg.Store.ListWeaknesses(memory.WeaknessFilter{SourceAttemptID: attempt.ID}); listErr == nil && len(weaknessList) > 0 {
		copyWeakness := weaknessList[0]
		weakness = &copyWeakness
	}
	var hypothesis *memory.ErrorHypothesis
	if hypotheses, listErr := t.cfg.Store.ListErrorHypotheses(memory.HypothesisFilter{SourceAttemptID: attempt.ID}); listErr == nil && len(hypotheses) > 0 {
		copyHypothesis := hypotheses[len(hypotheses)-1]
		hypothesis = &copyHypothesis
	}
	maxScore := snapshot.MaxScore
	if maxScore <= 0 {
		maxScore = item.MaxScore
	}
	result := SubmitItemAttemptResult{
		Attempt:             attempt,
		Item:                item,
		Activity:            activity,
		Verdict:             graded,
		Grade:               graded,
		FrozenGrade:         graded,
		EarnedScore:         attempt.EarnedScore,
		MaxScore:            maxScore,
		Score:               graded.Score,
		Passed:              graded.Passed,
		Feedback:            graded.Feedback,
		Replayed:            true,
		Independence:        independence,
		HelpDisplayed:       attempt.HelpDisplayedLevel > 0,
		HelpLevel:           attempt.HelpDisplayedLevel,
		TaintedIndependence: attempt.HelpDisplayedLevel > 0,
		Weakness:            weakness,
		Hypothesis:          hypothesis,
	}
	if item.RetestWeaknessID != "" && graded.Passed &&
		independence == memory.IndepIndependent && attempt.Kind == memory.AttemptInitial &&
		!graded.IsGuessUnverified && !result.HelpDisplayed {
		if closed, loadErr := t.cfg.Store.GetWeakness(item.RetestWeaknessID); loadErr == nil &&
			closed.Status == memory.WeaknessResolved && closed.TargetID == item.TargetID &&
			closed.TargetSemanticVersion > 0 && closed.TargetSemanticVersion == item.TargetSemanticVersion &&
			strings.TrimSpace(closed.RetestBindingToken) != "" &&
			closed.RetestBindingToken == item.RetestBindingToken {
			result.WeaknessClosed = true
			result.ClosedWeaknessID = closed.ID
		}
	}
	return result, nil
}
