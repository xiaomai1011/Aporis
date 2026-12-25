package pedagogy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/xiaomai1011/Aporis/core/guardrail"
	"github.com/xiaomai1011/Aporis/core/memory"
)

var (
	examHalfHourPlusPattern  = regexp.MustCompile(`(\d+(?:\.\d+)?|[一二三四五六七八九十百两]+)\s*(?:个半小时|小时半)`)
	examDurationPattern      = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?|[一二三四五六七八九十百两]+)\s*(?:个)?\s*(小时|分钟|分|minutes|minute|mins|min|hours|hour|hrs|hr|h)(?:$|[^a-zA-Z])`)
	examQuestionPattern      = regexp.MustCompile(`(\d+|[一二两三四五六七八九十百]+)\s*(?:道题?|题)`)
	examChapterRangePattern  = regexp.MustCompile(`第?\s*([一二三四五六七八九十百两\d]+)\s*(?:到|至|-|—|~|～)\s*第?\s*([一二三四五六七八九十百两\d]+)\s*章`)
	examChapterSinglePattern = regexp.MustCompile(`第?\s*([一二三四五六七八九十百两\d]+)\s*章`)
)

// ExamPlanRequest 描述从知识点库或自然语言创建整卷预览的输入。
type ExamPlanRequest struct {
	SessionID         string
	Title             string
	Subject           string
	NaturalRequest    string
	TargetIDs         []string
	SourceIDs         []string
	Chapters          []string
	Kind              memory.ActivityKind
	TimeLimitSec      int
	RevealPolicy      memory.RevealPolicy
	HelpPolicy        memory.HelpPolicy
	MaxQuestions      int
	QuestionCount     int
	RequireBlindSolve bool
}

// ExamSelectionReason 记录某个目标为什么被排进计划。
type ExamSelectionReason struct {
	TargetID    string
	TargetTitle string
	Reason      string
	EvidenceIDs []string
	Priority    int
}

// ExamPlannedItem 是组卷预览中的单个计划题位，不含答案。
type ExamPlannedItem struct {
	Seq         int
	TargetID    string
	TargetTitle string
	ItemOrigin  memory.ItemOrigin
	MaxScore    float64
	Reason      string
	ChangeKind  string
}

// ExamPlan 是冻结前可调整的覆盖、时长、题量与选题理由预览。
type ExamPlan struct {
	ActivityID             string
	SessionID              string
	Title                  string
	Subject                string
	Kind                   memory.ActivityKind
	Mode                   memory.TeachingMode
	TargetIDs              []string
	CoveredTargetIDs       []string
	UncoveredTargetIDs     []string
	UnreliableSegments     []string
	MaterialGaps           []string
	SelectionReasons       map[string]string
	SelectionDetails       []ExamSelectionReason
	PlannedItems           []ExamPlannedItem
	QuestionCount          int
	PlannedQuestionCount   int
	TotalScore             float64
	EstimatedMinutes       int
	EstimatedSeconds       int
	TimeLimitSec           int
	RevealPolicy           memory.RevealPolicy
	HelpPolicy             memory.HelpPolicy
	EmptyHistoryFallback   string
	InsufficientMaterial   bool
	ShrinkSuggestions      []string
	SuggestedQuestionCount int
	RequireBlindSolve      bool
	ScopeJSON              string
}

// ExamAdjustments 允许冻结前缩卷、换目标或删去目标。
type ExamAdjustments struct {
	QuestionCount      int
	ShrinkTo           int
	TargetIDs          []string
	RemoveTargetIDs    []string
	ReplacementTargets map[string]string
	ReplaceTargetIDs   map[string]string
	RequireBlindSolve  bool
}

// ExamTargetReplacement 是单个目标替换项。
type ExamTargetReplacement struct {
	FromTargetID string
	ToTargetID   string
}

// ExamAnswerInput 是交卷请求中的单题答案。
type ExamAnswerInput struct {
	ItemID    string
	RawAnswer string
	Answer    string
}

// SubmitExamRequest 先幂等冻结整卷答案，再逐题批改。
type SubmitExamRequest struct {
	ActivityID  string
	OpKey       string
	Answers     map[string]string
	Drafts      map[string]string
	ItemAnswers []ExamAnswerInput
}

// ExamCoverageStats 分离计划、实答、可判定、未测、跳过与不可靠数据。
type ExamCoverageStats struct {
	PlannedCount       int
	AnsweredCount      int
	GradableCount      int
	UntestedCount      int
	SkippedCount       int
	UnansweredCount    int
	UnreliableCount    int
	PlannedTargetIDs   []string
	AnsweredTargetIDs  []string
	GradableTargetIDs  []string
	UntestedTargetIDs  []string
	SkippedItemIDs     []string
	UnansweredItemIDs  []string
	UnreliableSegments []string
}

// ExamDebriefItem 是交卷讲评中的单题详情。
type ExamDebriefItem struct {
	Seq              int
	ItemID           string
	TargetID         string
	TargetTitle      string
	Question         string
	QuestionType     string
	ItemOrigin       memory.ItemOrigin
	Status           memory.ItemStatus
	MaxScore         float64
	EarnedScore      float64
	RawAnswer        string
	DraftAnswer      string
	EffectiveAnswer  string
	FollowupNote     string
	FlaggedUnsure    bool
	CheckItems       []FrozenCheckItem
	ItemResults      []guardrail.FrozenItemVerdict
	Feedback         string
	Analysis         string
	ExpectedSolution string
	SourceCitation   string
	OriginalLocator  string
	HelpDisplayed    bool
	HelpLevel        int
	Independence     memory.IndependenceKind
	Hypothesis       *memory.ErrorHypothesis
	AppealAvailable  bool
	PendingReview    bool
	PendingRetry     bool
}

// ExamDebrief 是原卷成绩、求助范围、覆盖与下一步动作的统一讲评。
type ExamDebrief struct {
	ActivityID              string
	Activity                memory.Activity
	ScoreEarned             float64
	ScoreTotal              float64
	ScorePercent            float64
	OriginalMaxScore        float64
	VoidedMaxScore          float64
	DenominatorExplanation  string
	HelpAffectedItemIDs     []string
	Helped                  bool
	IndependentExam         bool
	HelpImpactSummary       string
	PendingReviewItemIDs    []string
	PendingRetryItemIDs     []string
	PendingClarificationIDs []string
	FailedItemIDs           []string
	TopBottleneck           string
	TopBottleneckItemID     string
	TopBottleneckTargetID   string
	PrimaryNextAction       string
	PrimaryNextActionType   string
	Coverage                ExamCoverageStats
	Items                   []ExamDebriefItem
	FullyGraded             bool
	PendingRetry            bool
}

type examCandidate struct {
	TargetID    string
	TargetTitle string
	Target      memory.LearningTarget
	Snapshot    FrozenItemSnapshot
	Intent      DiscriminativeIntent
	Origin      memory.ItemOrigin
	MaxScore    float64
	Reason      string
	ChangeKind  string
}

// PlanExam 解析范围、懒展开粗章节并保存 planning 活动，全过程不泄露答案。
func (t *Tutor) PlanExam(ctx context.Context, req ExamPlanRequest) (ExamPlan, memory.Activity, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	naturalKind, naturalTime, naturalHelp, naturalReveal, naturalQuestions, naturalChapters := parseExamNaturalRequest(req.NaturalRequest)
	chapters := append([]string(nil), req.Chapters...)
	chapters = append(chapters, naturalChapters...)
	chapters = uniqueNonEmptyStrings(chapters)
	kind := req.Kind
	if kind == "" {
		kind = naturalKind
	}
	if kind == "" {
		kind = memory.ActivityComprehensiveExam
	}
	if !memory.ValidActivityKind(kind) || (kind != memory.ActivityComprehensiveExam &&
		kind != memory.ActivityFocusedExam && kind != memory.ActivityMockExam) {
		return ExamPlan{}, memory.Activity{}, fmt.Errorf("非法整卷类型: %q", kind)
	}
	timeLimit := req.TimeLimitSec
	if timeLimit <= 0 {
		timeLimit = naturalTime
	}
	if timeLimit <= 0 {
		timeLimit = 1800
	}
	reveal := req.RevealPolicy
	if reveal == "" {
		reveal = naturalReveal
	}
	if reveal == "" {
		reveal = memory.RevealAfterSubmit
	}
	helpPolicy := req.HelpPolicy
	if helpPolicy == "" {
		helpPolicy = naturalHelp
	}
	if helpPolicy == "" {
		if kind == memory.ActivityMockExam {
			helpPolicy = memory.HelpNoHelpDuringExam
		} else {
			helpPolicy = memory.HelpWarnBefore
		}
	}
	if kind == memory.ActivityMockExam && req.HelpPolicy == "" && strings.TrimSpace(req.NaturalRequest) == "" {
		helpPolicy = memory.HelpNoHelpDuringExam
	}
	if !memory.ValidRevealPolicy(reveal) || !memory.ValidHelpPolicy(helpPolicy) {
		return ExamPlan{}, memory.Activity{}, errors.New("非法揭晓或求助策略")
	}

	targets, unreliable, expandErr := t.resolveExamScopeTargets(ctx, req.Subject, req.SourceIDs, chapters, req.TargetIDs)
	if expandErr != nil {
		return ExamPlan{}, memory.Activity{}, expandErr
	}
	activeTargets := make([]memory.LearningTarget, 0, len(targets))
	for _, target := range targets {
		if target.Status == memory.TargetMerged || target.Status == memory.TargetArchived || target.Status == memory.TargetSkipped {
			continue
		}
		activeTargets = append(activeTargets, target)
	}
	details, reasons, hasAnyHistory, err := t.rankExamTargets(activeTargets)
	if err != nil {
		return ExamPlan{}, memory.Activity{}, err
	}
	historyByTarget := make(map[string][]memory.TargetEvidence)
	for _, detail := range details {
		if len(detail.EvidenceIDs) == 0 {
			continue
		}
		evidence, evidenceErr := t.cfg.Store.ListTargetEvidence(memory.EvidenceFilter{TargetID: detail.TargetID, OnlyCurrent: true})
		if evidenceErr == nil {
			historyByTarget[detail.TargetID] = evidence
		}
	}
	maxQuestions := req.MaxQuestions
	if maxQuestions <= 0 {
		maxQuestions = req.QuestionCount
	}
	if maxQuestions <= 0 {
		maxQuestions = naturalQuestions
	}
	timeCapped := timeLimit / 120
	if timeCapped < 1 {
		timeCapped = 1
	}
	questionCount := len(details)
	if questionCount == 0 {
		questionCount = 0
	}
	if questionCount > timeCapped {
		questionCount = timeCapped
	}
	if maxQuestions > 0 && questionCount > maxQuestions {
		questionCount = maxQuestions
	}
	if questionCount > len(details) {
		questionCount = len(details)
	}

	plannedTargets := details
	if questionCount < len(details) {
		plannedTargets = details[:questionCount]
	}
	covered := make([]string, 0, len(plannedTargets))
	plannedItems := make([]ExamPlannedItem, 0, len(plannedTargets))
	for index, detail := range plannedTargets {
		target, targetErr := t.cfg.Store.GetLearningTarget(detail.TargetID)
		if targetErr != nil {
			return ExamPlan{}, memory.Activity{}, targetErr
		}
		covered = append(covered, detail.TargetID)
		maxScore := 1.0
		if kind == memory.ActivityMockExam && index%4 == 3 {
			maxScore = 2
		}
		origin := memory.OriginAINew
		if target.OriginalQuestion != nil && len(plannedTargets) > 0 && index == 0 && kind != memory.ActivityFocusedExam {
			origin = memory.OriginSourceOriginal
		} else if detail.Priority >= 4 || target.OriginalQuestion != nil {
			origin = memory.OriginAIVariant
		}
		plannedItems = append(plannedItems, ExamPlannedItem{
			Seq: index + 1, TargetID: detail.TargetID, TargetTitle: detail.TargetTitle,
			ItemOrigin: origin, MaxScore: maxScore, Reason: detail.Reason, ChangeKind: plannedChangeKind(detail.Priority),
		})
	}
	coveredSet := make(map[string]bool, len(covered))
	for _, targetID := range covered {
		coveredSet[targetID] = true
	}
	uncovered := make([]string, 0)
	targetIDs := make([]string, 0, len(activeTargets))
	for _, target := range activeTargets {
		targetIDs = append(targetIDs, target.ID)
		if !coveredSet[target.ID] {
			uncovered = append(uncovered, target.ID)
		}
	}
	totalScore := 0.0
	for _, item := range plannedItems {
		totalScore += item.MaxScore
	}
	estimatedSeconds := len(plannedItems) * 120
	plan := ExamPlan{
		SessionID: req.SessionID, Title: strings.TrimSpace(req.Title),
		Subject: req.Subject, Kind: kind, Mode: memory.ModeAssessment,
		TargetIDs: targetIDs, CoveredTargetIDs: covered, UncoveredTargetIDs: uncovered,
		UnreliableSegments: unreliable, SelectionReasons: reasons, SelectionDetails: details,
		PlannedItems: plannedItems, QuestionCount: len(plannedItems), PlannedQuestionCount: len(plannedItems),
		TotalScore: totalScore, EstimatedSeconds: estimatedSeconds, EstimatedMinutes: (estimatedSeconds + 59) / 60,
		TimeLimitSec: timeLimit, RevealPolicy: reveal, HelpPolicy: helpPolicy,
		RequireBlindSolve: req.RequireBlindSolve, SuggestedQuestionCount: len(plannedItems),
	}
	if plan.Title == "" {
		plan.Title = examKindTitle(kind)
	}
	if !hasAnyHistory {
		plan.EmptyHistoryFallback = "尚无历史记录，先用范围代表题摸底；不把一次结果外推到整章。"
	}
	for _, target := range activeTargets {
		if target.ExpansionState == memory.ExpansionUnreliable || strings.TrimSpace(target.GapNote) != "" {
			plan.MaterialGaps = append(plan.MaterialGaps, target.ID+"："+firstNonEmpty(target.GapNote, "目标展开不可靠"))
		}
	}
	for _, segment := range unreliable {
		plan.MaterialGaps = append(plan.MaterialGaps, "不可靠片段："+segment)
	}
	plan.MaterialGaps = uniqueNonEmptyStrings(plan.MaterialGaps)
	if len(activeTargets) == 0 {
		plan.InsufficientMaterial = true
		plan.ShrinkSuggestions = append(plan.ShrinkSuggestions, "当前范围没有可靠可测目标，请补充资料或放宽范围。")
	}
	if len(uncovered) > 0 {
		plan.ShrinkSuggestions = append(plan.ShrinkSuggestions, fmt.Sprintf(
			"当前时间预算只能安排 %d 题，仍有 %d 个目标未覆盖；可延长时间、缩范围或明确的缩卷预览。",
			len(plannedItems), len(uncovered)))
	}
	if plan.EstimatedSeconds > timeLimit && len(plannedItems) > 0 {
		plan.ShrinkSuggestions = append(plan.ShrinkSuggestions, "预计时长超出预算，建议继续缩卷或调整时间。")
	}
	scopeJSON := compactJSON(map[string]any{
		"target_ids": targetIDs, "source_ids": req.SourceIDs, "chapters": chapters,
		"subject": req.Subject, "natural_request": req.NaturalRequest,
	})
	plan.ScopeJSON = scopeJSON
	planJSON := compactJSON(plan)
	activity, err := t.cfg.Store.CreateActivity(memory.Activity{
		SessionID: req.SessionID, SourceID: firstNonEmpty(firstString(req.SourceIDs), firstTargetSource(activeTargets)),
		Subject: req.Subject, Kind: kind, Mode: memory.ModeAssessment, Title: plan.Title,
		ScopeJSON: scopeJSON, PlanJSON: planJSON, RevealPolicy: reveal, HelpPolicy: helpPolicy,
		Lifecycle: memory.LifecyclePlanning, TimeLimitSec: timeLimit,
		RecommendationReason: examPlanReason(plan),
	})
	if err != nil {
		return ExamPlan{}, memory.Activity{}, err
	}
	plan.ActivityID = activity.ID
	planJSON = compactJSON(plan)
	if err := t.cfg.Store.UpdateActivityState(memory.Activity{ID: activity.ID, PlanJSON: planJSON}); err != nil {
		return ExamPlan{}, memory.Activity{}, err
	}
	activity, err = t.cfg.Store.GetActivity(activity.ID)
	if err != nil {
		return ExamPlan{}, memory.Activity{}, err
	}
	return plan, activity, nil
}

func (t *Tutor) resolveExamScopeTargets(ctx context.Context, subject string, sourceIDs, chapters, targetIDs []string) ([]memory.LearningTarget, []string, error) {
	targetIDs = uniqueNonEmptyStrings(targetIDs)
	sourceIDs = uniqueNonEmptyStrings(sourceIDs)
	chapters = uniqueNonEmptyStrings(chapters)
	var all []memory.LearningTarget
	if len(targetIDs) > 0 {
		all = make([]memory.LearningTarget, 0, len(targetIDs))
		for _, targetID := range targetIDs {
			target, err := t.cfg.Store.GetLearningTarget(targetID)
			if err != nil {
				return nil, nil, err
			}
			all = append(all, target)
		}
	} else {
		var err error
		all, err = t.cfg.Store.ListLearningTargets(memory.TargetFilter{Subject: strings.TrimSpace(subject)})
		if err != nil {
			return nil, nil, err
		}
		if len(sourceIDs) > 0 {
			sourceSet := make(map[string]bool, len(sourceIDs))
			for _, sourceID := range sourceIDs {
				sourceSet[sourceID] = true
			}
			filtered := make([]memory.LearningTarget, 0, len(all))
			for _, target := range all {
				if sourceSet[target.SourceID] {
					filtered = append(filtered, target)
				}
			}
			all = filtered
		}
		if len(chapters) > 0 {
			filtered := make([]memory.LearningTarget, 0, len(all))
			for _, target := range all {
				if examChapterMatches(chapters, target.Chapter) {
					filtered = append(filtered, target)
				}
			}
			all = filtered
		}
	}
	unreliable := []string{}
	expandedPlaceholders := map[string]bool{}
	reusedExpandedIDs := map[string]bool{}
	if t.cfg.TargetExpander != nil {
		type chapterKey struct {
			sourceID string
			chapter  string
		}
		toExpand := map[chapterKey][]string{}
		for _, target := range all {
			if target.ExpansionState == memory.ExpansionCoarse && target.SourceID != "" && strings.TrimSpace(target.Chapter) != "" {
				key := chapterKey{sourceID: target.SourceID, chapter: target.Chapter}
				toExpand[key] = append(toExpand[key], target.ID)
			}
		}
		keys := make([]chapterKey, 0, len(toExpand))
		for key := range toExpand {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].sourceID != keys[j].sourceID {
				return keys[i].sourceID < keys[j].sourceID
			}
			return keys[i].chapter < keys[j].chapter
		})
		for _, key := range keys {
			if ctx.Err() != nil {
				return nil, unreliable, ctx.Err()
			}
			expanded, expandErr := t.cfg.TargetExpander.ExpandChapterTargets(ctx, key.sourceID, key.chapter)
			if expandErr != nil {
				unreliable = append(unreliable, fmt.Sprintf("%s / %s：%v", key.sourceID, key.chapter, expandErr))
				continue
			}
			for _, target := range expanded {
				if target.ID != "" &&
					target.Status != memory.TargetArchived &&
					target.Status != memory.TargetMerged &&
					target.ExpansionState != memory.ExpansionCoarse {
					reusedExpandedIDs[target.ID] = true
				}
			}
			for _, placeholderID := range toExpand[key] {
				if !reusedExpandedIDs[placeholderID] {
					expandedPlaceholders[placeholderID] = true
				}
			}
			usableExpanded := 0
			for _, target := range expanded {
				target.SourceID = firstNonEmpty(target.SourceID, key.sourceID)
				target.Chapter = firstNonEmpty(target.Chapter, key.chapter)
				if target.ExpansionState == "" || target.ExpansionState == memory.ExpansionCoarse {
					target.ExpansionState = memory.ExpansionExpanded
				}
				saved, saveErr := t.cfg.Store.SaveLearningTarget(target)
				if saveErr != nil {
					return nil, unreliable, saveErr
				}
				all = append(all, saved)
				usableExpanded++
			}
			if usableExpanded == 0 {
				unreliable = append(unreliable, fmt.Sprintf("%s / %s：章节展开未产生可用目标", key.sourceID, key.chapter))
			}
		}
	}
	deduped := make([]memory.LearningTarget, 0, len(all))
	indexByID := make(map[string]int, len(all))
	for _, target := range all {
		if target.ID == "" {
			continue
		}
		if index, ok := indexByID[target.ID]; ok {
			deduped[index] = target
			continue
		}
		indexByID[target.ID] = len(deduped)
		deduped = append(deduped, target)
	}
	seen := map[string]bool{}
	out := make([]memory.LearningTarget, 0, len(deduped))
	for _, target := range deduped {
		if seen[target.ID] || expandedPlaceholders[target.ID] {
			continue
		}
		if len(targetIDs) == 0 && len(chapters) > 0 && !examChapterMatches(chapters, target.Chapter) {
			continue
		}
		if len(targetIDs) == 0 && len(sourceIDs) > 0 && !containsExact(sourceIDs, target.SourceID) {
			continue
		}
		seen[target.ID] = true
		if target.ExpansionState == memory.ExpansionUnreliable {
			unreliable = append(unreliable, target.ID+"："+firstNonEmpty(target.GapNote, "目标展开不可靠"))
			continue
		}
		out = append(out, target)
	}
	return out, uniqueNonEmptyStrings(unreliable), nil
}

func examChapterMatches(requested []string, targetChapter string) bool {
	target := strings.TrimSpace(targetChapter)
	if target == "" {
		return false
	}
	targetNumber, hasTargetNumber := examChapterNumber(target)
	for _, raw := range requested {
		chapter := strings.TrimSpace(raw)
		if chapter == "" {
			continue
		}
		if strings.EqualFold(chapter, target) {
			return true
		}
		if !hasTargetNumber {
			continue
		}
		if number, ok := examChapterNumber(chapter); ok && number == targetNumber {
			return true
		}
	}
	return false
}

func examChapterNumber(chapter string) (int, bool) {
	match := examChapterSinglePattern.FindStringSubmatch(chapter)
	if len(match) < 2 {
		return 0, false
	}
	return parseGenericChineseNumber(match[1])
}

func (t *Tutor) rankExamTargets(targets []memory.LearningTarget) ([]ExamSelectionReason, map[string]string, bool, error) {
	details := make([]ExamSelectionReason, 0, len(targets))
	reasons := make(map[string]string, len(targets))
	hasAnyHistory := false
	for _, target := range targets {
		priority := 1
		var evidenceIDs []string
		reasonParts := []string{"范围内尚无历史记录，适合用来摸底"}
		weaknesses, err := t.cfg.Store.ListWeaknesses(memory.WeaknessFilter{
			TargetID: target.ID, Status: memory.WeaknessActive,
		})
		if err != nil {
			return nil, nil, false, err
		}
		for _, weakness := range weaknesses {
			if weakness.PersonalArchived {
				continue
			}
			hasAnyHistory = true
			evidenceIDs = append(evidenceIDs, weakness.ID)
			priority += 5
			if weakness.HypothesisID != "" {
				if hypothesis, hypErr := t.cfg.Store.GetErrorHypothesis(weakness.HypothesisID); hypErr == nil {
					if hypothesis.Status == memory.HypothesisConfirmed {
						priority += 3
						reasonParts = []string{"有已确认错因「" + firstNonEmpty(hypothesis.Description, "待验证步骤") + "」"}
						evidenceIDs = append(evidenceIDs, hypothesis.ID)
					} else if hypothesis.Status != memory.HypothesisUnknown &&
						hypothesis.Status != memory.HypothesisRefuted &&
						hypothesis.Status != memory.HypothesisWithdrawn {
						priority += 2
						reasonParts = []string{"有具体错因假设「" + hypothesis.Description + "」待辨别"}
						evidenceIDs = append(evidenceIDs, hypothesis.ID)
					}
				}
			}
			if len(reasonParts) == 1 && strings.HasPrefix(reasonParts[0], "范围内尚无") {
				reasonParts = []string{"存在活跃盲区 " + weakness.ID + "，需要新题独立验证"}
			}
		}
		evidence, err := t.cfg.Store.ListTargetEvidence(memory.EvidenceFilter{TargetID: target.ID, OnlyCurrent: true})
		if err != nil {
			return nil, nil, false, err
		}
		if len(evidence) > 0 {
			hasAnyHistory = true
			latest := evidence[len(evidence)-1]
			evidenceIDs = append(evidenceIDs, latest.ID)
			if !latest.Passed {
				priority += 4
				reasonParts = []string{"最近一次作答未通过（证据 " + latest.ID + "）"}
			} else if latest.Independence == memory.IndepIndependent {
				priority += 1
				reasonParts = []string{"上次独立通过（证据 " + latest.ID + "），本次用于保持或迁移检查"}
			} else {
				priority += 4
				reasonParts = []string{"上次通过依赖帮助、补答或猜测（证据 " + latest.ID + "），仍需独立验证"}
			}
		}
		detail := ExamSelectionReason{
			TargetID: target.ID, TargetTitle: target.Title,
			Reason:      strings.Join(uniqueNonEmptyStrings(reasonParts), "；"),
			EvidenceIDs: uniqueNonEmptyStrings(evidenceIDs), Priority: priority,
		}
		details = append(details, detail)
		reasons[target.ID] = detail.Reason
	}
	sort.SliceStable(details, func(i, j int) bool {
		if details[i].Priority != details[j].Priority {
			return details[i].Priority > details[j].Priority
		}
		return details[i].TargetID < details[j].TargetID
	})
	return details, reasons, hasAnyHistory, nil
}

// ConfirmAndFreezeExam 逐题过零违规门禁、高风险盲解和整卷查重后一次冻结发布。
func (t *Tutor) ConfirmAndFreezeExam(ctx context.Context, activityID string, adjustments ExamAdjustments) (memory.Activity, []memory.ActivityItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	activity, err := t.cfg.Store.GetActivity(activityID)
	if err != nil {
		return activity, nil, err
	}
	if activity.Lifecycle != memory.LifecyclePlanning {
		items, listErr := t.cfg.Store.ListActivityItems(activityID)
		return activity, items, listErr
	}
	var plan ExamPlan
	if err := json.Unmarshal([]byte(activity.PlanJSON), &plan); err != nil {
		return activity, nil, fmt.Errorf("解析整卷计划失败: %w", err)
	}
	targetIDs := append([]string(nil), plan.CoveredTargetIDs...)
	if len(adjustments.TargetIDs) > 0 {
		targetIDs = uniqueNonEmptyStrings(adjustments.TargetIDs)
	}
	replacements := make(map[string]string)
	for key, value := range adjustments.ReplacementTargets {
		replacements[key] = value
	}
	for key, value := range adjustments.ReplaceTargetIDs {
		replacements[key] = value
	}
	removeSet := map[string]bool{}
	for _, targetID := range adjustments.RemoveTargetIDs {
		removeSet[targetID] = true
	}
	resolvedTargetIDs := make([]string, 0, len(targetIDs))
	for _, targetID := range targetIDs {
		if replacement := replacements[targetID]; replacement != "" {
			targetID = replacement
		}
		if removeSet[targetID] {
			continue
		}
		resolvedTargetIDs = append(resolvedTargetIDs, targetID)
	}
	limit := len(resolvedTargetIDs)
	if adjustments.QuestionCount > 0 && adjustments.QuestionCount < limit {
		limit = adjustments.QuestionCount
	}
	if adjustments.ShrinkTo > 0 && adjustments.ShrinkTo < limit {
		limit = adjustments.ShrinkTo
	}
	if limit < len(resolvedTargetIDs) {
		resolvedTargetIDs = resolvedTargetIDs[:limit]
	}
	candidates := make([]examCandidate, 0, len(resolvedTargetIDs))
	covered := map[string]bool{}
	for index, targetID := range resolvedTargetIDs {
		target, targetErr := t.cfg.Store.GetLearningTarget(targetID)
		if targetErr != nil || covered[targetID] || target.ExpansionState == memory.ExpansionUnreliable {
			continue
		}
		plannedOrigin, maxScore, changeKind, reason := t.chooseExamItemShape(activity.Kind, target, plan, index)
		spec := snapshotGenerationSpec{
			Target: target, Origin: plannedOrigin, ChangeKind: changeKind,
			AllowSkipDiagnostic: true,
		}
		chunks, chunkErr := t.sourceChunks(target.SourceID)
		if chunkErr != nil {
			return activity, nil, chunkErr
		}
		spec.SourceExcerpt = sourceExcerptForTarget(chunks, target)
		var snapshot FrozenItemSnapshot
		var intent DiscriminativeIntent
		var gateErr error
		useOriginal := plannedOrigin == memory.OriginSourceOriginal
		if useOriginal {
			var validGate bool
			snapshot, validGate, gateErr = t.buildOriginalSnapshot(target, true)
			intent = DiscriminativeIntent{
				PreservedSkill: target.ActionGoal, ChangedCondition: "original_question", ChangeKind: changeKind,
			}
			if gateErr == nil && !validGate {
				gateErr = ErrQuestionGateFailed
			}
			if gateErr != nil {
				plannedOrigin = memory.OriginAIVariant
				spec.Origin = memory.OriginAIVariant
				useOriginal = false
			}
		}
		if !useOriginal {
			snapshot, intent, gateErr = t.generateSnapshotCandidate(ctx, spec)
			if gateErr == nil {
				snapshot.ItemOrigin = plannedOrigin
				intent = completeIntent(intent, target, nil, changeKind)
				snapshot, intent, gateErr = t.enforceStrictQuestionGate(ctx, spec, snapshot, intent)
			}
		}
		if gateErr != nil {
			continue
		}
		if snapshot.MaxScore <= 0 {
			snapshot.MaxScore = maxScore
		}
		if maxScore > snapshot.MaxScore {
			snapshot.MaxScore = maxScore
		}
		risk := activity.Kind == memory.ActivityMockExam || snapshot.MaxScore >= 2 ||
			changeKind == "transfer" || changeKind == "boundary" || adjustments.RequireBlindSolve || plan.RequireBlindSolve
		if risk {
			blind, blindErr := t.BlindSolveItem(ctx, snapshot, spec.SourceExcerpt)
			if blindErr != nil {
				return activity, nil, blindErr
			}
			snapshot.BlindSolveSummary = &blind
			if !blind.Agreed || blind.Ambiguous {
				if plannedOrigin == memory.OriginSourceOriginal {
					plannedOrigin = memory.OriginAIVariant
					spec.Origin = memory.OriginAIVariant
				}
				spec.RewriteIssue = "整卷高风险题独立盲解失败：" + blindSolveConflictIssue(snapshot, blind) +
					"。请只修正相关条件，保持对同一目标的覆盖，确保题面自足、规则条件完整，并只输出合法 JSON。"
				rewritten, rewrittenIntent, rewriteErr := t.generateSnapshotCandidate(ctx, spec)
				if rewriteErr == nil {
					rewritten.ItemOrigin = plannedOrigin
					rewrittenIntent = completeIntent(rewrittenIntent, target, nil, changeKind)
					rewritten, rewrittenIntent, rewriteErr = t.enforceStrictQuestionGate(ctx, spec, rewritten, rewrittenIntent)
					if rewriteErr == nil {
						rewritten.ItemOrigin = plannedOrigin
					}
				}
				if rewriteErr == nil {
					blind, blindErr = t.BlindSolveItem(ctx, rewritten, spec.SourceExcerpt)
					if blindErr == nil && blind.Agreed && !blind.Ambiguous {
						rewritten.BlindSolveSummary = &blind
						snapshot, intent = rewritten, rewrittenIntent
						blindErr = nil
					} else if blindErr == nil {
						blindErr = ErrBlindSolveConflict
					}
				}
				if rewriteErr != nil {
					blindErr = rewriteErr
				}
				if blindErr != nil {
					continue
				}
			}
		}
		if snapshot.MaxScore > 0 && snapshot.MaxScore < maxScore {
			snapshot.MaxScore = maxScore
		}
		candidates = append(candidates, examCandidate{
			TargetID: target.ID, TargetTitle: target.Title, Target: target,
			Snapshot: snapshot, Intent: intent, Origin: plannedOrigin,
			MaxScore: snapshot.MaxScore, Reason: reason, ChangeKind: changeKind,
		})
		covered[targetID] = true
	}

	candidates = filterExamGuardedCandidates(candidates)
	if len(candidates) == 0 {
		return activity, nil, errors.New("没有题目通过零违规、盲解与整卷防泄题门禁，不能发布")
	}

	items := make([]memory.ActivityItem, 0, len(candidates))
	for index, candidate := range candidates {
		snapshotJSON := compactJSON(candidate.Snapshot)
		intentJSON := compactJSON(candidate.Intent)
		item, saveErr := t.cfg.Store.SaveActivityItem(memory.ActivityItem{
			ActivityID: activity.ID, Seq: index + 1, KPID: candidate.Target.KPID,
			TargetID:              candidate.TargetID,
			TargetSemanticVersion: firstPositiveInt(candidate.Target.SemanticVersion, 1),
			ItemOrigin:            candidate.Origin, FrozenSnapshotJSON: snapshotJSON,
			DiscriminativeIntentJSON: intentJSON, RevealState: memory.ItemHidden,
			ItemStatus: memory.ItemPending, MaxScore: candidate.MaxScore,
		})
		if saveErr != nil {
			return activity, nil, saveErr
		}
		items = append(items, item)
	}
	plan.PlannedItems = plan.PlannedItems[:0]
	plan.CoveredTargetIDs = make([]string, 0, len(candidates))
	coveredSet := map[string]bool{}
	plan.TotalScore = 0
	for index, candidate := range candidates {
		plan.CoveredTargetIDs = append(plan.CoveredTargetIDs, candidate.TargetID)
		coveredSet[candidate.TargetID] = true
		plan.TotalScore += candidate.MaxScore
		plan.PlannedItems = append(plan.PlannedItems, ExamPlannedItem{
			Seq: index + 1, TargetID: candidate.TargetID, TargetTitle: candidate.TargetTitle,
			ItemOrigin: candidate.Origin, MaxScore: candidate.MaxScore, Reason: candidate.Reason,
			ChangeKind: candidate.ChangeKind,
		})
	}
	plan.QuestionCount = len(candidates)
	plan.PlannedQuestionCount = len(candidates)
	plan.CoveredTargetIDs = uniqueNonEmptyStrings(plan.CoveredTargetIDs)
	plan.UncoveredTargetIDs = nil
	for _, targetID := range plan.TargetIDs {
		if !coveredSet[targetID] {
			plan.UncoveredTargetIDs = append(plan.UncoveredTargetIDs, targetID)
		}
	}
	planJSON := compactJSON(plan)
	if err := t.cfg.Store.UpdateActivityState(memory.Activity{ID: activity.ID, PlanJSON: planJSON}); err != nil {
		return activity, nil, err
	}
	if err := t.cfg.Store.FreezeActivity(activity.ID); err != nil {
		return activity, nil, err
	}
	activity, err = t.cfg.Store.GetActivity(activity.ID)
	if err != nil {
		return activity, nil, err
	}
	items, err = t.cfg.Store.ListActivityItems(activity.ID)
	if err != nil {
		return activity, nil, err
	}
	return activity, items, nil
}

func (t *Tutor) chooseExamItemShape(kind memory.ActivityKind, target memory.LearningTarget, plan ExamPlan, index int) (memory.ItemOrigin, float64, string, string) {
	origin := memory.OriginAINew
	changeKind := "transfer"
	maxScore := 1.0
	if kind == memory.ActivityMockExam {
		changeKind = "boundary"
		if index%4 == 3 {
			maxScore = 2
		}
	} else if kind == memory.ActivityComprehensiveExam {
		changeKind = "transfer"
	} else {
		changeKind = "discrimination"
	}
	if target.OriginalQuestion != nil {
		if index == 0 && kind != memory.ActivityFocusedExam {
			origin = memory.OriginSourceOriginal
		} else {
			origin = memory.OriginAIVariant
		}
	}
	reason := plan.SelectionReasons[target.ID]
	if strings.TrimSpace(reason) == "" {
		reason = "在计划范围内补充覆盖。"
	}
	return origin, maxScore, changeKind, reason
}

func examGuardItem(snapshot FrozenItemSnapshot) guardrail.ExamItemCheckInput {
	checks := make([]guardrail.QuestionItemSpec, 0, len(snapshot.CheckItems))
	for _, check := range snapshot.CheckItems {
		checks = append(checks, guardrail.QuestionItemSpec{
			Seq: check.Seq, Ask: check.Ask, Expected: check.Expected, MustHit: check.MustHit,
		})
	}
	publicContext := strings.TrimSpace(snapshot.PublicRequirements)
	if assumptions := strings.TrimSpace(snapshot.PracticeAssumptions); assumptions != "" {
		if publicContext != "" {
			publicContext += "\n"
		}
		publicContext += assumptions
	}
	return guardrail.ExamItemCheckInput{
		Question: snapshot.Question, Stem: snapshot.Question,
		Analysis: publicContext, CheckItems: checks,
	}
}

func examGuardItems(candidates []examCandidate) []guardrail.ExamItemCheckInput {
	items := make([]guardrail.ExamItemCheckInput, 0, len(candidates))
	for index, candidate := range candidates {
		item := examGuardItem(candidate.Snapshot)
		item.Seq = index + 1
		items = append(items, item)
	}
	return items
}

// examGuardKeepIndices 返回通过查重与跨题防泄题的当前题位下标。
// 重复题保留首次出现；跨题泄题时丢弃泄露来源题，保留被泄露的受害题。
func examGuardKeepIndices(inputs []guardrail.ExamItemCheckInput) []int {
	keep := make([]int, len(inputs))
	for index := range keep {
		keep[index] = index
	}
	for round := 0; round < 2; round++ {
		current := make([]guardrail.ExamItemCheckInput, 0, len(keep))
		for _, originalIndex := range keep {
			current = append(current, inputs[originalIndex])
		}
		issues := examCheckIssues(current)
		if len(issues) == 0 {
			return keep
		}
		drop := map[int]bool{}
		for _, issue := range issues {
			index := issue.SecondIndex
			if issue.Kind == "cross_item_spoiler" || issue.Type == "cross_item_spoiler" {
				index = issue.SourceIndex
				if index < 0 || index >= len(current) {
					index = issue.FirstIndex
				}
			} else if index < 0 || index >= len(current) {
				index = issue.TargetIndex
			}
			if index >= 0 && index < len(current) {
				drop[index] = true
			}
		}
		if len(drop) == 0 {
			return nil
		}
		next := make([]int, 0, len(keep)-len(drop))
		for currentIndex, originalIndex := range keep {
			if !drop[currentIndex] {
				next = append(next, originalIndex)
			}
		}
		keep = next
	}
	current := make([]guardrail.ExamItemCheckInput, 0, len(keep))
	for _, originalIndex := range keep {
		current = append(current, inputs[originalIndex])
	}
	if len(examCheckIssues(current)) > 0 {
		return nil
	}
	return keep
}

// examCheckIssues 同时检查前题向后题与后题向前题的跨题泄题。
func examCheckIssues(inputs []guardrail.ExamItemCheckInput) []guardrail.ExamCheckIssue {
	issues := guardrail.CheckExamDuplicatesAndSpoilers(inputs)
	if len(inputs) <= 1 {
		return issues
	}
	n := len(inputs)
	reversed := make([]guardrail.ExamItemCheckInput, n)
	for index := range inputs {
		reversed[n-1-index] = inputs[index]
	}
	for _, issue := range guardrail.CheckExamDuplicatesAndSpoilers(reversed) {
		if issue.Kind != "cross_item_spoiler" && issue.Type != "cross_item_spoiler" {
			continue
		}
		issue.FirstIndex = n - 1 - issue.FirstIndex
		issue.SecondIndex = n - 1 - issue.SecondIndex
		issue.SourceIndex = n - 1 - issue.SourceIndex
		issue.TargetIndex = n - 1 - issue.TargetIndex
		issue.ItemIndex = n - 1 - issue.ItemIndex
		issue.RelatedIndex = n - 1 - issue.RelatedIndex
		issues = append(issues, issue)
	}
	return issues
}

func filterExamGuardedCandidates(candidates []examCandidate) []examCandidate {
	keep := examGuardKeepIndices(examGuardItems(candidates))
	if len(keep) == 0 {
		return nil
	}
	filtered := make([]examCandidate, 0, len(keep))
	for _, index := range keep {
		filtered = append(filtered, candidates[index])
	}
	return filtered
}

func TargetIDForGuard(targetID string) string { return targetID }

// SubmitExam 先幂等冻结整卷，再逐题评分；模型失败只保留可重试题位。
func (t *Tutor) SubmitExam(ctx context.Context, req SubmitExamRequest) (ExamDebrief, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	activity, err := t.cfg.Store.GetActivity(strings.TrimSpace(req.ActivityID))
	if err != nil {
		return ExamDebrief{}, err
	}
	if activity.Lifecycle == memory.LifecyclePlanning {
		return ExamDebrief{}, errors.New("整卷尚未确认冻结，不能交卷")
	}
	items, err := t.cfg.Store.ListActivityItems(activity.ID)
	if err != nil {
		return ExamDebrief{}, err
	}
	answers := make(map[string]string)
	for itemID, answer := range req.Answers {
		answers[itemID] = answer
	}
	for itemID, answer := range req.Drafts {
		answers[itemID] = answer
	}
	for _, input := range req.ItemAnswers {
		answer := input.RawAnswer
		if answer == "" {
			answer = input.Answer
		}
		answers[input.ItemID] = answer
	}
	terminal := activity.Lifecycle == memory.LifecycleSubmitted ||
		activity.Lifecycle == memory.LifecycleGraded ||
		activity.Lifecycle == memory.LifecycleClosed
	if !terminal {
		for index := range items {
			answer, explicit := answers[items[index].ID]
			if !explicit {
				continue
			}
			if items[index].DraftText != answer {
				prevDraft := items[index].DraftText
				if err := t.cfg.Store.UpdateActivityItemDraft(items[index].ID, answer, items[index].DraftRevision); err != nil {
					return ExamDebrief{}, err
				}
				items[index].DraftText = answer
				items[index].DraftRevision++
				if items[index].ItemStatus == memory.ItemSkipped &&
					strings.TrimSpace(answer) != "" &&
					strings.TrimSpace(answer) != strings.TrimSpace(prevDraft) {
					if err := t.cfg.Store.UpdateActivityItemFlags(
						items[index].ID,
						items[index].FlaggedUnsure,
						items[index].FollowupNote,
						memory.ItemPending,
						items[index].RevealState,
					); err != nil {
						return ExamDebrief{}, err
					}
					items[index].ItemStatus = memory.ItemPending
				}
			}
		}
	}
	payloadParts := make([]string, 0, len(items))
	for _, item := range items {
		draft := item.DraftText
		if terminal {
			if answer, explicit := answers[item.ID]; explicit {
				draft = answer
			}
		}
		payloadParts = append(payloadParts, item.ID+"\x00"+draft)
	}
	sort.Strings(payloadParts)
	sum := sha256.Sum256([]byte(strings.Join(payloadParts, "\x01")))
	payloadHash := hex.EncodeToString(sum[:])
	opKey := strings.TrimSpace(req.OpKey)
	if opKey == "" {
		if activity.SubmitOpKey != "" {
			opKey = activity.SubmitOpKey
		} else {
			opKey = "exam:" + activity.ID + ":submit"
		}
	}
	if _, _, err := t.cfg.Store.MarkActivitySubmittedIdempotent(activity.ID, opKey, payloadHash); err != nil {
		return ExamDebrief{}, err
	}
	return t.gradeExamActivity(ctx, activity.ID)
}

// ResumeExamGrading 只继续批改待重试或尚未产生有效评分的题位，绝不重复创建 Attempt。
func (t *Tutor) ResumeExamGrading(ctx context.Context, activityID string) (ExamDebrief, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	activity, err := t.cfg.Store.GetActivity(strings.TrimSpace(activityID))
	if err != nil {
		return ExamDebrief{}, err
	}
	if activity.Lifecycle == memory.LifecyclePlanning || activity.Lifecycle == memory.LifecycleActive {
		return ExamDebrief{}, errors.New("整卷尚未交卷，不能继续评分")
	}
	return t.gradeExamActivity(ctx, activity.ID)
}

func (t *Tutor) gradeExamActivity(ctx context.Context, activityID string) (ExamDebrief, error) {
	activity, err := t.cfg.Store.GetActivity(activityID)
	if err != nil {
		return ExamDebrief{}, err
	}
	if activity.Lifecycle == memory.LifecyclePlanning {
		return ExamDebrief{}, errors.New("整卷尚未确认冻结，不能交卷")
	}
	items, err := t.cfg.Store.ListActivityItems(activityID)
	if err != nil {
		return ExamDebrief{}, err
	}
	var retryableIDs []string
	for _, item := range items {
		if item.ItemStatus == memory.ItemVoided || item.ItemStatus == memory.ItemUngradedDiscussion ||
			item.ItemStatus == memory.ItemSkipped {
			continue
		}
		attempts, listErr := t.cfg.Store.ListAttemptsByItem(item.ID)
		if listErr != nil {
			return ExamDebrief{}, listErr
		}
		var latest *memory.Attempt
		for index := range attempts {
			copyAttempt := attempts[index]
			latest = &copyAttempt
		}
		request := SubmitItemAttemptRequest{ActivityID: activityID, ItemID: item.ID}
		if latest != nil {
			switch latest.GradingStatus {
			case memory.GradingGraded:
				if strings.TrimSpace(item.DraftText) == "" || item.DraftText == latest.RawAnswer {
					continue
				}
				request.RawAnswer = item.DraftText
				request.Kind = memory.AttemptRevision
				request.PriorAttemptID = latest.ID
				request.OpKey = fmt.Sprintf("exam-item:%s:revision:%s", item.ID,
					hashAttemptPayload(item.DraftText, memory.AttemptRevision, item.ID)[:16])
			case memory.GradingClarificationNeeded:
				continue
			case memory.GradingFrozenPending, memory.GradingFailedRetryable, memory.GradingIncompleteOutput:
				request.RawAnswer = latest.RawAnswer
				request.OpKey = latest.OpKey
				request.Kind = latest.Kind
			default:
				continue
			}
		} else {
			if strings.TrimSpace(item.DraftText) == "" {
				continue
			}
			request.RawAnswer = item.DraftText
			request.Kind = memory.AttemptInitial
			request.OpKey = fmt.Sprintf("exam-item:%s:%s", item.ID, hashAttemptPayload(item.DraftText, memory.AttemptInitial, item.ID)[:16])
		}
		_, submitErr := t.SubmitItemAttempt(ctx, request)
		if submitErr != nil {
			if errors.Is(submitErr, ErrGradingRetryable) {
				retryableIDs = append(retryableIDs, item.ID)
				continue
			}
			return ExamDebrief{}, submitErr
		}
	}

	debrief, err := t.BuildExamDebrief(ctx, activityID)
	if err != nil {
		return ExamDebrief{}, err
	}
	debrief.FailedItemIDs = append([]string(nil), retryableIDs...)
	blocking := len(debrief.PendingRetryItemIDs) + len(debrief.PendingClarificationIDs)
	if blocking == 0 {
		if activity.Lifecycle != memory.LifecycleGraded && activity.Lifecycle != memory.LifecycleClosed {
			if err := t.cfg.Store.UpdateActivityState(memory.Activity{ID: activityID, Lifecycle: memory.LifecycleGraded}); err != nil {
				return ExamDebrief{}, err
			}
		}
		currentItems, listErr := t.cfg.Store.ListActivityItems(activityID)
		if listErr != nil {
			return ExamDebrief{}, listErr
		}
		for _, item := range currentItems {
			if item.RevealState != memory.ItemRevealed &&
				(item.ItemStatus == memory.ItemSkipped || item.ItemStatus == memory.ItemPending) {
				_ = t.cfg.Store.UpdateActivityItemFlags(item.ID, item.FlaggedUnsure, item.FollowupNote, item.ItemStatus, memory.ItemRevealed)
			}
		}
		debrief, err = t.BuildExamDebrief(ctx, activityID)
		if err != nil {
			return ExamDebrief{}, err
		}
		debrief.FailedItemIDs = append([]string(nil), retryableIDs...)
	}
	if len(debrief.PendingRetryItemIDs) > 0 {
		return debrief, fmt.Errorf("%w: 仍有 %d 道题待重试", ErrGradingRetryable, len(debrief.PendingRetryItemIDs))
	}
	return debrief, nil
}

// BuildExamDebrief 只读汇总原卷成绩、求助、覆盖、瓶颈与下一步。
func (t *Tutor) BuildExamDebrief(ctx context.Context, activityID string) (ExamDebrief, error) {
	activity, err := t.cfg.Store.GetActivity(strings.TrimSpace(activityID))
	if err != nil {
		return ExamDebrief{}, err
	}
	items, err := t.cfg.Store.ListActivityItems(activity.ID)
	if err != nil {
		return ExamDebrief{}, err
	}
	attempts, err := t.cfg.Store.ListAttemptsByActivity(activity.ID)
	if err != nil {
		return ExamDebrief{}, err
	}
	attemptsByItem := map[string][]memory.Attempt{}
	for _, attempt := range attempts {
		attemptsByItem[attempt.ItemID] = append(attemptsByItem[attempt.ItemID], attempt)
	}
	appeals, err := t.cfg.Store.ListGradeAppeals(memory.AppealFilter{ActivityID: activity.ID})
	if err != nil {
		return ExamDebrief{}, err
	}
	pendingAppeal := map[string]bool{}
	for _, appeal := range appeals {
		if appeal.Status == memory.AppealPending || appeal.Status == memory.AppealFailedRetryable {
			pendingAppeal[appeal.ItemID] = true
		}
	}
	var plan ExamPlan
	_ = json.Unmarshal([]byte(activity.PlanJSON), &plan)
	helpSet := map[string]bool{}
	for _, itemID := range activity.HelpAffectedItemIDs {
		helpSet[itemID] = true
	}
	helpEvents, err := t.cfg.Store.ListHelpEvents(memory.HelpEventFilter{ActivityID: activity.ID, Stage: memory.HelpDisplayed})
	helpLevelByItem := map[string]int{}
	for itemID := range helpSet {
		helpLevelByItem[itemID] = 1
	}
	if err == nil {
		for _, event := range helpEvents {
			if event.RelevantToItem && event.TaintsIndependence {
				helpSet[event.ItemID] = true
				level := helpLevelFromKind(event.HelpKind)
				if level <= 0 {
					level = 1
				}
				if level > helpLevelByItem[event.ItemID] {
					helpLevelByItem[event.ItemID] = level
				}
			}
		}
	}
	for _, attempt := range attempts {
		if attempt.HelpDisplayedLevel > 0 {
			helpSet[attempt.ItemID] = true
		}
		if attempt.HelpDisplayedLevel > helpLevelByItem[attempt.ItemID] {
			helpLevelByItem[attempt.ItemID] = attempt.HelpDisplayedLevel
		}
	}

	debrief := ExamDebrief{
		ActivityID: activity.ID, Activity: activity,
		ScoreEarned: activity.ScoreEarned, ScoreTotal: activity.ScoreTotal,
		HelpAffectedItemIDs: sortedKeys(helpSet), Helped: len(helpSet) > 0,
		IndependentExam: len(helpSet) == 0,
		Coverage: ExamCoverageStats{
			PlannedCount: len(plan.PlannedItems), PlannedTargetIDs: append([]string(nil), plan.CoveredTargetIDs...),
			UnreliableSegments: append([]string(nil), plan.UnreliableSegments...),
		},
	}
	if debrief.Coverage.PlannedCount == 0 {
		debrief.Coverage.PlannedCount = len(items)
	}
	debrief.Coverage.UnreliableCount = len(plan.UnreliableSegments)
	if debrief.ScoreTotal > 0 {
		debrief.ScorePercent = debrief.ScoreEarned / debrief.ScoreTotal
	}
	if debrief.Helped {
		debrief.HelpImpactSummary = fmt.Sprintf("本卷有 %d 道题实际展示过相关帮助；这些题不是独立表现，不能与独立模拟卷直接横比。",
			len(debrief.HelpAffectedItemIDs))
	} else {
		debrief.HelpImpactSummary = "本卷未实际展示相关帮助，可视为独立完成。"
	}

	answeredTargetSet := map[string]bool{}
	gradableTargetSet := map[string]bool{}
	var bottleneckScore = math.Inf(1)
	var bottleneckItem *ExamDebriefItem
	for _, item := range items {
		snapshot := FrozenItemSnapshot{}
		_ = json.Unmarshal([]byte(item.FrozenSnapshotJSON), &snapshot)
		var latest *memory.Attempt
		var latestGraded *memory.Attempt
		for index := range attemptsByItem[item.ID] {
			attempt := attemptsByItem[item.ID][index]
			copyAttempt := attempt
			latest = &copyAttempt
			if attempt.GradingStatus == memory.GradingGraded {
				copyGraded := attempt
				latestGraded = &copyGraded
			}
		}
		pendingRetry := false
		pendingClarification := false
		if item.ItemStatus != memory.ItemSkipped {
			if latest != nil {
				switch latest.GradingStatus {
				case memory.GradingFrozenPending, memory.GradingFailedRetryable, memory.GradingIncompleteOutput:
					pendingRetry = true
				case memory.GradingClarificationNeeded:
					pendingClarification = true
				}
			} else if strings.TrimSpace(item.DraftText) != "" {
				pendingRetry = true
			}
		}
		detail := ExamDebriefItem{
			Seq: item.Seq, ItemID: item.ID, TargetID: item.TargetID,
			TargetTitle: snapshot.Question, Question: snapshot.Question,
			QuestionType: snapshot.QuestionType, ItemOrigin: item.ItemOrigin,
			Status: item.ItemStatus, MaxScore: item.MaxScore, EarnedScore: item.EarnedScore,
			DraftAnswer: item.DraftText, FollowupNote: item.FollowupNote, FlaggedUnsure: item.FlaggedUnsure,
			CheckItems:       snapshot.CheckItems,
			ExpectedSolution: snapshot.ExpectedSolution, SourceCitation: snapshot.SourceCitation,
			OriginalLocator: snapshot.OriginalLocator, HelpDisplayed: helpSet[item.ID],
			HelpLevel:       helpLevelByItem[item.ID],
			PendingReview:   pendingAppeal[item.ID],
			AppealAvailable: latestGraded != nil,
			PendingRetry:    pendingRetry || pendingClarification,
		}
		if item.TargetID != "" {
			if target, targetErr := t.cfg.Store.GetLearningTarget(item.TargetID); targetErr == nil {
				detail.TargetTitle = target.Title
			}
		}
		if latest != nil {
			detail.RawAnswer = latest.RawAnswer
			detail.EffectiveAnswer = latest.EffectiveAnswer
		}
		if latestGraded != nil {
			if graded, gradeErr := guardrail.EvaluateFrozenGrading(strictSnapshotSpecs(snapshot), latestGraded.VerdictJSON, nil, t.cfg.PassThreshold); gradeErr == nil {
				detail.ItemResults = graded.ItemResults
				detail.Feedback = graded.Feedback
			}
			if evidenceList, evidenceErr := t.cfg.Store.ListTargetEvidence(memory.EvidenceFilter{AttemptID: latestGraded.ID}); evidenceErr == nil && len(evidenceList) > 0 {
				detail.Independence = evidenceList[len(evidenceList)-1].Independence
			}
			if hypotheses, hypErr := t.cfg.Store.ListErrorHypotheses(memory.HypothesisFilter{SourceAttemptID: latestGraded.ID}); hypErr == nil && len(hypotheses) > 0 {
				copyHypothesis := hypotheses[len(hypotheses)-1]
				detail.Hypothesis = &copyHypothesis
			}
		}
		detail.Analysis = strings.TrimSpace(snapshot.ExpectedSolution)
		if detail.Feedback != "" {
			if detail.Analysis != "" {
				detail.Analysis += "\n"
			}
			detail.Analysis += detail.Feedback
		}
		debrief.Items = append(debrief.Items, detail)

		if item.ItemStatus == memory.ItemVoided {
			debrief.VoidedMaxScore += item.MaxScore
			continue
		}
		if item.ItemStatus == memory.ItemUngradedDiscussion {
			continue
		}
		if pendingAppeal[item.ID] {
			debrief.PendingReviewItemIDs = append(debrief.PendingReviewItemIDs, item.ID)
		}
		if item.ItemStatus == memory.ItemSkipped {
			debrief.Coverage.SkippedCount++
			debrief.Coverage.SkippedItemIDs = append(debrief.Coverage.SkippedItemIDs, item.ID)
		} else {
			answered := latest != nil || strings.TrimSpace(item.DraftText) != ""
			if answered {
				debrief.Coverage.AnsweredCount++
				answeredTargetSet[item.TargetID] = true
			} else {
				debrief.Coverage.UnansweredCount++
				debrief.Coverage.UnansweredItemIDs = append(debrief.Coverage.UnansweredItemIDs, item.ID)
			}
			if latestGraded != nil && !pendingRetry && !pendingClarification {
				debrief.Coverage.GradableCount++
				gradableTargetSet[item.TargetID] = true
			}
		}
		if pendingRetry {
			debrief.PendingRetryItemIDs = append(debrief.PendingRetryItemIDs, item.ID)
		}
		if pendingClarification {
			debrief.PendingClarificationIDs = append(debrief.PendingClarificationIDs, item.ID)
		}
		if latestGraded != nil {
			ratio := 1.0
			if item.MaxScore > 0 {
				ratio = item.EarnedScore / item.MaxScore
			}
			isFailure := ratio < t.cfg.PassThreshold || (detail.Independence != memory.IndepIndependent)
			if isFailure && ratio < bottleneckScore {
				bottleneckScore = ratio
				copyDetail := debrief.Items[len(debrief.Items)-1]
				bottleneckItem = &copyDetail
			}
		}
	}
	debrief.OriginalMaxScore = debrief.ScoreTotal + debrief.VoidedMaxScore
	if debrief.VoidedMaxScore > 0 {
		debrief.DenominatorExplanation = fmt.Sprintf("有 %.2f 分题目因题面错误被撤出计分，当前分母 %.2f 已不含撤出题；原卷最高分为 %.2f。",
			debrief.VoidedMaxScore, debrief.ScoreTotal, debrief.OriginalMaxScore)
	} else {
		debrief.DenominatorExplanation = fmt.Sprintf("当前计分分母为 %.2f；跳过题仍计 0 分，撤出题才从分母移除。", debrief.ScoreTotal)
	}
	debrief.Coverage.AnsweredTargetIDs = sortedKeys(answeredTargetSet)
	debrief.Coverage.GradableTargetIDs = sortedKeys(gradableTargetSet)
	scopeTargetIDs := append([]string(nil), plan.TargetIDs...)
	if len(scopeTargetIDs) == 0 {
		scopeTargetIDs = append(scopeTargetIDs, plan.CoveredTargetIDs...)
	}
	if len(scopeTargetIDs) == 0 {
		for _, item := range items {
			if item.TargetID != "" {
				scopeTargetIDs = append(scopeTargetIDs, item.TargetID)
			}
		}
	}
	scopeTargetIDs = uniqueNonEmptyStrings(scopeTargetIDs)
	for _, targetID := range scopeTargetIDs {
		if !answeredTargetSet[targetID] {
			debrief.Coverage.UntestedTargetIDs = append(debrief.Coverage.UntestedTargetIDs, targetID)
		}
	}
	debrief.Coverage.UntestedCount = len(debrief.Coverage.UntestedTargetIDs)

	if bottleneckItem != nil {
		label := firstNonEmpty(bottleneckItem.TargetTitle, bottleneckItem.TargetID, "本题")
		if bottleneckItem.Hypothesis != nil && strings.TrimSpace(bottleneckItem.Hypothesis.Description) != "" {
			debrief.TopBottleneck = fmt.Sprintf("最值得先处理的是「%s」：%s（证据 %s）。",
				label, bottleneckItem.Hypothesis.Description, bottleneckItem.Hypothesis.ID)
		} else if bottleneckItem.Independence != memory.IndepIndependent && bottleneckItem.Independence != "" {
			debrief.TopBottleneck = fmt.Sprintf("「%s」本次通过并不独立（%s），缺一次无帮助的新题验证。", label, bottleneckItem.Independence)
		} else {
			debrief.TopBottleneck = fmt.Sprintf("「%s」本卷仅得 %.2f/%.2f，需要先补这一个具体目标。",
				label, bottleneckItem.EarnedScore, bottleneckItem.MaxScore)
		}
		debrief.TopBottleneckItemID = bottleneckItem.ItemID
		debrief.TopBottleneckTargetID = bottleneckItem.TargetID
		debrief.PrimaryNextAction = fmt.Sprintf("针对「%s」做 1 道辨别力变题。", label)
		debrief.PrimaryNextActionType = "targeted_variant"
	} else if len(debrief.Coverage.SkippedItemIDs)+len(debrief.Coverage.UnansweredItemIDs) > 0 {
		debrief.TopBottleneck = "本卷仍有未作答或主动跳过的题位，不能把未测当成已会或已错。"
		debrief.PrimaryNextAction = "先补测一个未完成题位，再决定是否需要讲解。"
		debrief.PrimaryNextActionType = "retest_untested"
	} else if len(debrief.Coverage.UntestedTargetIDs) > 0 {
		debrief.TopBottleneck = "计划范围里有目标没有在本卷中被实际验证。"
		debrief.PrimaryNextAction = "针对未测目标做一次短摸底。"
		debrief.PrimaryNextActionType = "diagnostic_untested"
	} else {
		debrief.TopBottleneck = "本轮没有失分点；下一步只需用新情境检查保持情况。"
		debrief.PrimaryNextAction = "隔一段时间做一次独立保持复测。"
		debrief.PrimaryNextActionType = "retention_check"
	}
	debrief.PendingRetry = len(debrief.PendingRetryItemIDs) > 0 || len(debrief.PendingClarificationIDs) > 0
	debrief.FullyGraded = !debrief.PendingRetry &&
		(activity.Lifecycle == memory.LifecycleGraded || activity.Lifecycle == memory.LifecycleClosed)
	return debrief, nil
}

// ExamFollowUpOptions 选择原卷失分项并保留父题、父作答与错因追溯。
type ExamFollowUpOptions struct {
	SessionID           string
	Title               string
	ItemIDs             []string
	TargetIDs           []string
	MaxItems            int
	AllowSkipDiagnostic bool
	RequireBlindSolve   bool
}

// TargetedFollowUpOptions 是 ExamFollowUpOptions 的语义别名。
type TargetedFollowUpOptions = ExamFollowUpOptions

// CreateTargetedFollowUpFromExam 只创建新活动，绝不改写原卷成绩。
func (t *Tutor) CreateTargetedFollowUpFromExam(ctx context.Context, examActivityID string, opts ExamFollowUpOptions) (ActivitySessionView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	exam, err := t.cfg.Store.GetActivity(strings.TrimSpace(examActivityID))
	if err != nil {
		return ActivitySessionView{}, err
	}
	items, err := t.cfg.Store.ListActivityItems(exam.ID)
	if err != nil {
		return ActivitySessionView{}, err
	}
	attempts, err := t.cfg.Store.ListAttemptsByActivity(exam.ID)
	if err != nil {
		return ActivitySessionView{}, err
	}
	latestAttempt := map[string]memory.Attempt{}
	for _, attempt := range attempts {
		if attempt.GradingStatus == memory.GradingGraded {
			latestAttempt[attempt.ItemID] = attempt
		}
	}
	itemSet := map[string]bool{}
	for _, itemID := range opts.ItemIDs {
		itemSet[itemID] = true
	}
	targetSet := map[string]bool{}
	for _, targetID := range opts.TargetIDs {
		targetSet[targetID] = true
	}
	selected := make([]memory.ActivityItem, 0)
	for _, item := range items {
		if item.ItemStatus == memory.ItemVoided || item.ItemStatus == memory.ItemUngradedDiscussion {
			continue
		}
		if len(itemSet) > 0 && !itemSet[item.ID] {
			continue
		}
		if len(targetSet) > 0 && !targetSet[item.TargetID] {
			continue
		}
		if len(itemSet) == 0 && len(targetSet) == 0 {
			attempt, ok := latestAttempt[item.ID]
			if !ok || attempt.EarnedScore >= item.MaxScore {
				continue
			}
		}
		selected = append(selected, item)
	}
	if len(selected) == 0 {
		return ActivitySessionView{}, errors.New("原卷没有可生成针对性变题的失分题位")
	}
	maxItems := opts.MaxItems
	if maxItems <= 0 {
		maxItems = len(selected)
	}
	if maxItems > len(selected) {
		maxItems = len(selected)
	}
	selected = selected[:maxItems]
	sessionID := firstNonEmpty(opts.SessionID, exam.SessionID)
	title := firstNonEmpty(opts.Title, "针对原卷失分的变题")
	type followUpCandidate struct {
		parent        memory.ActivityItem
		parentAttempt memory.Attempt
		target        memory.LearningTarget
		snapshot      FrozenItemSnapshot
		intent        DiscriminativeIntent
	}
	candidates := make([]followUpCandidate, 0, len(selected))
	for _, parent := range selected {
		target, targetErr := t.cfg.Store.GetLearningTarget(parent.TargetID)
		if targetErr != nil {
			continue
		}
		parentAttempt := latestAttempt[parent.ID]
		hypothesisID := ""
		if hypotheses, hypErr := t.cfg.Store.ListErrorHypotheses(memory.HypothesisFilter{SourceAttemptID: parentAttempt.ID}); hypErr == nil && len(hypotheses) > 0 {
			for i := len(hypotheses) - 1; i >= 0; i-- {
				if hypotheses[i].Status != memory.HypothesisRefuted && hypotheses[i].Status != memory.HypothesisWithdrawn {
					hypothesisID = hypotheses[i].ID
					break
				}
			}
		}
		chunks, _ := t.sourceChunks(target.SourceID)
		snapshot, intent, genErr := t.GenerateDiscriminativeVariant(ctx, VariantRequest{
			SessionID: sessionID, TargetID: target.ID, KPID: target.KPID, SourceID: target.SourceID,
			ParentItemID: parent.ID, ParentAttemptID: parentAttempt.ID, HypothesisID: hypothesisID,
			SourceExcerpt: sourceExcerptForTarget(chunks, target), ChangeKind: "discrimination",
			ItemOrigin: memory.OriginAIVariant, AllowSkipDiagnostic: opts.AllowSkipDiagnostic,
			SkipDiagnosticProbe: opts.AllowSkipDiagnostic,
			RequireBlindSolve:   true,
		})
		if genErr != nil {
			continue
		}
		candidates = append(candidates, followUpCandidate{
			parent: parent, parentAttempt: parentAttempt, target: target,
			snapshot: snapshot, intent: intent,
		})
	}
	if len(candidates) == 0 {
		return ActivitySessionView{}, errors.New("失分变题均未通过发布门禁")
	}
	guardInputs := make([]guardrail.ExamItemCheckInput, 0, len(candidates))
	for index, candidate := range candidates {
		item := examGuardItem(candidate.snapshot)
		item.Seq = index + 1
		guardInputs = append(guardInputs, item)
	}
	keep := examGuardKeepIndices(guardInputs)
	if len(keep) == 0 {
		return ActivitySessionView{}, errors.New("失分变题未通过整卷查重与跨题防泄题门禁")
	}
	filteredCandidates := make([]followUpCandidate, 0, len(keep))
	for _, index := range keep {
		filteredCandidates = append(filteredCandidates, candidates[index])
	}
	candidates = filteredCandidates
	activity, err := t.cfg.Store.CreateActivity(memory.Activity{
		SessionID: sessionID, SourceID: exam.SourceID, Subject: exam.Subject,
		Kind: memory.ActivityFocusedExam, Mode: memory.ModePractice, Title: title,
		ScopeJSON:    compactJSON(map[string]any{"parent_exam_activity_id": exam.ID}),
		PlanJSON:     compactJSON(map[string]any{"max_items": maxItems, "parent_exam_activity_id": exam.ID}),
		RevealPolicy: memory.RevealImmediate, HelpPolicy: memory.HelpAllow,
		Lifecycle:            memory.LifecyclePlanning,
		RecommendationReason: "沿用原卷范围，只针对可追溯的失分目标与错因假设生成辨别力变题；原卷成绩保持不变。",
	})
	if err != nil {
		return ActivitySessionView{}, err
	}
	for index, candidate := range candidates {
		if _, saveErr := t.cfg.Store.SaveActivityItem(memory.ActivityItem{
			ActivityID: activity.ID, Seq: index + 1, KPID: candidate.target.KPID,
			TargetID:              candidate.target.ID,
			TargetSemanticVersion: firstPositiveInt(candidate.target.SemanticVersion, 1),
			ItemOrigin:            memory.OriginAIVariant, ParentItemID: candidate.parent.ID,
			ParentAttemptID:          candidate.parentAttempt.ID,
			FrozenSnapshotJSON:       compactJSON(candidate.snapshot),
			DiscriminativeIntentJSON: compactJSON(candidate.intent),
			RevealState:              memory.ItemHidden, ItemStatus: memory.ItemPending, MaxScore: candidate.snapshot.MaxScore,
		}); saveErr != nil {
			return ActivitySessionView{}, saveErr
		}
	}
	if err := t.cfg.Store.FreezeActivity(activity.ID); err != nil {
		return ActivitySessionView{}, err
	}
	return t.ResumeActivity(activity.ID)
}

// ExportExamMarkdown 导出空白卷或带解析版，全程只读，不记录学习结果。
func (t *Tutor) ExportExamMarkdown(activityID string, includeAnswers bool) (string, error) {
	activity, err := t.cfg.Store.GetActivity(strings.TrimSpace(activityID))
	if err != nil {
		return "", err
	}
	items, err := t.cfg.Store.ListActivityItems(activity.ID)
	if err != nil {
		return "", err
	}
	var attemptsByItem map[string][]memory.Attempt
	if includeAnswers {
		attempts, err := t.cfg.Store.ListAttemptsByActivity(activity.ID)
		if err != nil {
			return "", err
		}
		attemptsByItem = map[string][]memory.Attempt{}
		for _, attempt := range attempts {
			attemptsByItem[attempt.ItemID] = append(attemptsByItem[attempt.ItemID], attempt)
		}
	}
	var b strings.Builder
	title := firstNonEmpty(activity.Title, examKindTitle(activity.Kind))
	fmt.Fprintf(&b, "# %s\n\n", title)
	if includeAnswers {
		fmt.Fprintf(&b, "- 类型：%s\n- 计分：%.2f / %.2f\n- 揭晓策略：%s\n- 求助策略：%s\n\n",
			activity.Kind, activity.ScoreEarned, activity.ScoreTotal, activity.RevealPolicy, activity.HelpPolicy)
	} else {
		fmt.Fprintf(&b, "- 时间限制：%d 分钟\n- 揭晓策略：%s\n- 求助策略：%s\n\n",
			(activity.TimeLimitSec+59)/60, activity.RevealPolicy, activity.HelpPolicy)
	}
	for _, item := range items {
		if item.ItemStatus == memory.ItemVoided {
			continue
		}
		var snapshot FrozenItemSnapshot
		_ = json.Unmarshal([]byte(item.FrozenSnapshotJSON), &snapshot)
		fmt.Fprintf(&b, "## %d. %s题（%.2f 分）\n\n", item.Seq, originLabel(item.ItemOrigin), item.MaxScore)
		b.WriteString(snapshot.Question)
		b.WriteString("\n\n")
		if strings.TrimSpace(snapshot.PublicRequirements) != "" {
			b.WriteString("公开要求：" + snapshot.PublicRequirements + "\n\n")
		}
		if strings.TrimSpace(snapshot.PracticeAssumptions) != "" {
			b.WriteString("练习设定：" + snapshot.PracticeAssumptions + "\n\n")
		}
		if !includeAnswers {
			continue
		}
		var latest *memory.Attempt
		for index := range attemptsByItem[item.ID] {
			attempt := attemptsByItem[item.ID][index]
			copyAttempt := attempt
			latest = &copyAttempt
		}
		if latest != nil {
			b.WriteString("**学生原答**\n\n" + latest.RawAnswer + "\n\n")
			if graded, gradeErr := guardrail.EvaluateFrozenGrading(strictSnapshotSpecs(snapshot), latest.VerdictJSON, nil, t.cfg.PassThreshold); gradeErr == nil {
				fmt.Fprintf(&b, "**得分**：%.2f / %.2f\n\n", item.EarnedScore, item.MaxScore)
				if graded.Feedback != "" {
					b.WriteString("**反馈**：" + graded.Feedback + "\n\n")
				}
				b.WriteString("**分项**\n\n")
				for _, result := range graded.ItemResults {
					fmt.Fprintf(&b, "- %s：%s（%s）\n", result.Ask, result.Status, result.Evidence)
				}
				b.WriteString("\n")
			}
		}
		if strings.TrimSpace(snapshot.ExpectedSolution) != "" {
			b.WriteString("**解析**\n\n" + snapshot.ExpectedSolution + "\n\n")
		}
		if len(snapshot.CheckItems) > 0 {
			b.WriteString("**评分键**\n\n")
			for _, check := range snapshot.CheckItems {
				fmt.Fprintf(&b, "- %s：%s\n", check.Ask, check.Expected)
			}
			b.WriteString("\n")
		}
		if strings.TrimSpace(snapshot.SourceCitation) != "" || strings.TrimSpace(snapshot.OriginalLocator) != "" {
			fmt.Fprintf(&b, "\n**出处**：%s %s\n\n", snapshot.SourceCitation, snapshot.OriginalLocator)
		}
	}
	return strings.TrimSpace(b.String()) + "\n", nil
}

func parseExamNaturalRequest(text string) (memory.ActivityKind, int, memory.HelpPolicy, memory.RevealPolicy, int, []string) {
	trimmed := strings.TrimSpace(text)
	kind := memory.ActivityComprehensiveExam
	if containsAny(trimmed, "模拟", "mock", "正式考试") {
		kind = memory.ActivityMockExam
	} else if containsAny(trimmed, "专项", "盲区", "只练", "弄混", "错因", "错题") {
		kind = memory.ActivityFocusedExam
	}
	timeLimit := 0
	if match := examHalfHourPlusPattern.FindStringSubmatch(trimmed); len(match) >= 2 {
		timeLimit = int((examDurationValue(match[1]) + 0.5) * 3600)
	} else if containsAny(trimmed, "半小时", "半个小时") {
		timeLimit = 1800
	} else if match := examDurationPattern.FindStringSubmatch(trimmed); len(match) >= 3 {
		value := examDurationValue(match[1])
		unit := strings.ToLower(match[2])
		if unit == "小时" || strings.HasPrefix(unit, "h") {
			timeLimit = int(value * 3600)
		} else {
			timeLimit = int(value * 60)
		}
	}
	helpPolicy := memory.HelpWarnBefore
	if kind == memory.ActivityMockExam || containsAny(trimmed, "不许提示", "不提示", "独立完成", "闭卷") {
		helpPolicy = memory.HelpNoHelpDuringExam
	}
	if containsAny(trimmed, "开卷", "可以提示", "允许求助") {
		helpPolicy = memory.HelpAllow
	}
	reveal := memory.RevealAfterSubmit
	if containsAny(trimmed, "立刻讲", "马上讲评", "立即揭晓") {
		reveal = memory.RevealImmediate
	}
	questions := 0
	if match := examQuestionPattern.FindStringSubmatch(trimmed); len(match) >= 2 {
		if value, ok := parseGenericChineseNumber(match[1]); ok {
			questions = value
		}
	}
	var chapters []string
	covered := map[string]bool{}
	for _, match := range examChapterRangePattern.FindAllStringSubmatch(trimmed, -1) {
		start, startOK := parseGenericChineseNumber(match[1])
		end, endOK := parseGenericChineseNumber(match[2])
		if !startOK || !endOK || end < start || end-start > 30 {
			continue
		}
		for number := start; number <= end; number++ {
			chapter := "第" + strconv.Itoa(number) + "章"
			if !covered[chapter] {
				covered[chapter] = true
				chapters = append(chapters, chapter)
			}
		}
	}
	for _, match := range examChapterSinglePattern.FindAllStringSubmatch(trimmed, -1) {
		if number, ok := parseGenericChineseNumber(match[1]); ok {
			chapter := "第" + strconv.Itoa(number) + "章"
			if !covered[chapter] {
				covered[chapter] = true
				chapters = append(chapters, chapter)
			}
		}
	}
	return kind, timeLimit, helpPolicy, reveal, questions, chapters
}

func examDurationValue(raw string) float64 {
	if value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil {
		return value
	}
	if number, ok := parseGenericChineseNumber(raw); ok {
		return float64(number)
	}
	return 0
}

func parseGenericChineseNumber(raw string) (int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	if value, err := strconv.Atoi(raw); err == nil {
		return value, true
	}
	digits := map[rune]int{'零': 0, '〇': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}
	total, current := 0, 0
	for _, r := range raw {
		if digit, ok := digits[r]; ok {
			current = digit
			continue
		}
		if r == '十' {
			if current == 0 {
				current = 1
			}
			total += current * 10
			current = 0
			continue
		}
		if r == '百' {
			if current == 0 {
				current = 1
			}
			total += current * 100
			current = 0
			continue
		}
		return 0, false
	}
	return total + current, total+current > 0
}

func plannedChangeKind(priority int) string {
	if priority >= 7 {
		return "discrimination"
	}
	return "transfer"
}

func examKindTitle(kind memory.ActivityKind) string {
	switch kind {
	case memory.ActivityMockExam:
		return "正式模拟卷"
	case memory.ActivityFocusedExam:
		return "专项复习卷"
	default:
		return "综合复习卷"
	}
}

func examPlanReason(plan ExamPlan) string {
	if plan.EmptyHistoryFallback != "" {
		return plan.EmptyHistoryFallback
	}
	return fmt.Sprintf("按当前范围与 %d 分钟预算计划 %d 题，优先覆盖具体盲区与缺少独立验证的目标；预览不展示答案。",
		(plan.TimeLimitSec+59)/60, plan.QuestionCount)
}

func uniqueNonEmptyStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key, include := range set {
		if include {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

func firstString(values []string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func firstTargetSource(targets []memory.LearningTarget) string {
	for _, target := range targets {
		if strings.TrimSpace(target.SourceID) != "" {
			return target.SourceID
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func firstPositiveInt(values ...int) int {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

func containsFold(values []string, wanted string) bool {
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), strings.TrimSpace(wanted)) {
			return true
		}
	}
	return false
}

func containsExact(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func containsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

func originLabel(origin memory.ItemOrigin) string {
	switch origin {
	case memory.OriginSourceOriginal:
		return "资料原题"
	case memory.OriginAIVariant:
		return "AI 变题"
	default:
		return "AI 新题"
	}
}
