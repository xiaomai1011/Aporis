package pedagogy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	hctx "github.com/xiaomai1011/Aporis/core/context"
	"github.com/xiaomai1011/Aporis/core/guardrail"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

// RecommendRequest 是证据驱动长期推荐请求。
type RecommendRequest struct {
	SessionID          string
	SourceID           string
	Subject            string
	TargetIDs          []string
	ExplicitIntent     string
	MaxAlternatives    int
	RetentionAfterDays int
}

// RecommendationAlternative 是可切换的替代学习路径。
type RecommendationAlternative struct {
	Action      string
	TargetID    string
	TargetTitle string
	Mode        memory.TeachingMode
	Reason      string
}

// Recommendation 回答“现在最值得做什么”以及“为什么现在给我这道题”。
type Recommendation struct {
	Action                     string
	RecommendedAction          string
	PrimaryAction              string
	NextAction                 string
	Mode                       memory.TeachingMode
	ActivityKind               memory.ActivityKind
	TargetID                   string
	TargetIDs                  []string
	TargetTitle                string
	WeaknessID                 string
	HypothesisID               string
	AttemptID                  string
	EvidenceIDs                []string
	WhyNow                     string
	Reason                     string
	LastPerformanceSummary     string
	LastIndependentPassAt      *time.Time
	DaysSinceIndependentPass   int
	RetentionCheck             bool
	TimeElapseDoesNotMeanWrong bool
	ExplicitIntent             string
	TargetSemanticVersion      int
	RetestBindingToken         string
	Alternatives               []RecommendationAlternative
}

type recommendationMetric struct {
	Group         int
	Score         int
	Target        memory.LearningTarget
	Action        string
	ActivityKind  memory.ActivityKind
	Mode          memory.TeachingMode
	WeaknessID    string
	HypothesisID  string
	AttemptID     string
	EvidenceIDs   []string
	WhyNow        string
	LastSummary   string
	LastPassAt    *time.Time
	DaysSincePass int
	Retention     bool
	BindingToken  string
}

// RecommendNextAction 按学生显式意图或具体证据返回一个主动作与可选路径。
func (t *Tutor) RecommendNextAction(ctx context.Context, req RecommendRequest) (Recommendation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	now := t.now()
	intent := normalizeExplicitIntent(req.ExplicitIntent)
	if req.ExplicitIntent != "" && intent == "" {
		return Recommendation{}, fmt.Errorf("未知的显式学习意图: %q", req.ExplicitIntent)
	}
	if intent == "stop" {
		return Recommendation{
			Action: "stop", RecommendedAction: "stop", PrimaryAction: "stop", NextAction: "stop",
			ExplicitIntent:             req.ExplicitIntent,
			WhyNow:                     "你明确表示今天先停在这里；系统不会因停止、跳过或时间经过而扣分或自动判错。",
			Reason:                     "尊重学生的显式停止意图。",
			TimeElapseDoesNotMeanWrong: true,
		}, nil
	}
	targets, err := t.recommendationTargets(req)
	if err != nil {
		return Recommendation{}, err
	}
	appealedTargets, err := t.pendingAppealTargets()
	if err != nil {
		return Recommendation{}, err
	}
	retentionDays := req.RetentionAfterDays
	if retentionDays <= 0 {
		retentionDays = 3
	}
	metrics := make([]recommendationMetric, 0, len(targets))
	for _, target := range targets {
		if appealedTargets[target.ID] {
			continue
		}
		metric, metricErr := t.evaluateRecommendationTarget(target, now, retentionDays)
		if metricErr != nil {
			return Recommendation{}, metricErr
		}
		if metric.Group > 0 {
			metrics = append(metrics, metric)
		}
	}
	sort.SliceStable(metrics, func(i, j int) bool {
		if metrics[i].Group != metrics[j].Group {
			return metrics[i].Group < metrics[j].Group
		}
		if metrics[i].Score != metrics[j].Score {
			return metrics[i].Score > metrics[j].Score
		}
		return metrics[i].Target.ID < metrics[j].Target.ID
	})

	if intent == "skip" {
		rec := Recommendation{
			Action: "skip", RecommendedAction: "skip", PrimaryAction: "skip", NextAction: "skip",
			ExplicitIntent:             req.ExplicitIntent,
			WhyNow:                     "你明确要求跳过当前建议；不会记为答错，也不会写入错因假设。",
			Reason:                     "尊重显式跳过意图。",
			TimeElapseDoesNotMeanWrong: true,
		}
		if len(metrics) > 0 {
			rec.Alternatives = recommendationAlternatives(metrics, "", req.MaxAlternatives)
		}
		return rec, nil
	}
	if len(metrics) == 0 {
		rec := Recommendation{
			Action: "diagnostic", RecommendedAction: "diagnostic", PrimaryAction: "diagnostic", NextAction: "diagnostic",
			Mode: memory.ModeAssessment, ActivityKind: memory.ActivitySingleDiagnostic,
			ExplicitIntent: req.ExplicitIntent,
			WhyNow:         "当前范围没有可推荐的历史证据；先做一道范围代表题摸底，不把空白历史当成薄弱。",
			Reason:         "空历史降级为诊断。",
			Alternatives: []RecommendationAlternative{{
				Action: "explain", Mode: memory.ModeExplain, Reason: "若不想先测，可直接选一个目标听讲。",
			}, {
				Action: "skip", Reason: "可以暂时跳过，不记错。",
			}},
			TimeElapseDoesNotMeanWrong: true,
		}
		if len(targets) > 0 {
			chosen := targets[0]
			for _, target := range targets {
				if !appealedTargets[target.ID] {
					chosen = target
					break
				}
			}
			rec.TargetID = chosen.ID
			rec.TargetIDs = []string{chosen.ID}
			rec.TargetTitle = firstNonEmpty(chosen.Title, chosen.ActionGoal)
			rec.TargetSemanticVersion = firstPositiveInt(chosen.SemanticVersion, 1)
		}
		if intent == "explain" {
			rec.Action, rec.RecommendedAction, rec.PrimaryAction, rec.NextAction = "explain", "explain", "explain", "explain"
			rec.Mode = memory.ModeExplain
			rec.ActivityKind = ""
			rec.Reason = "尊重学生的显式讲懂意图。"
			if rec.TargetTitle != "" {
				rec.WhyNow = fmt.Sprintf("当前范围没有可推荐的历史证据；你明确要求先讲懂「%s」，所以直接把讲解放在当前动作，不把空白历史当作薄弱。", rec.TargetTitle)
			} else {
				rec.WhyNow = "当前范围没有可推荐的历史证据；你明确要求先讲懂，所以直接把讲解放在当前动作，不把空白历史当作薄弱。"
			}
			rec.Alternatives = []RecommendationAlternative{{
				Action: "diagnostic", TargetID: rec.TargetID, TargetTitle: rec.TargetTitle,
				Mode: memory.ModeAssessment, Reason: "讲完后若想直接检验，可以立刻切到摸底。",
			}, {
				Action: "skip", Reason: "可以暂时跳过，不记错。",
			}}
		}
		return rec, nil
	}
	primary := metrics[0]
	if intent == "explain" {
		primary.Action = "explain"
		primary.Mode = memory.ModeExplain
		primary.ActivityKind = ""
		primary.WhyNow += " 你明确要求先讲懂，所以把讲解放在当前动作。"
	} else if intent == "diagnostic" {
		primary.Action = "diagnostic"
		primary.Mode = memory.ModeAssessment
		primary.ActivityKind = memory.ActivitySingleDiagnostic
		primary.WhyNow += " 你明确要求直接考，因此跳过讲解先摸底。"
	}
	rec := recommendationFromMetric(primary, req.ExplicitIntent)
	rec.Alternatives = recommendationAlternatives(metrics, primary.Target.ID, req.MaxAlternatives)
	return rec, nil
}

func (t *Tutor) recommendationTargets(req RecommendRequest) ([]memory.LearningTarget, error) {
	if len(req.TargetIDs) > 0 {
		targets := make([]memory.LearningTarget, 0, len(req.TargetIDs))
		for _, targetID := range uniqueNonEmptyStrings(req.TargetIDs) {
			target, err := t.cfg.Store.GetLearningTarget(targetID)
			if err != nil {
				return nil, err
			}
			targets = append(targets, target)
		}
		return targets, nil
	}
	targets, err := t.cfg.Store.ListLearningTargets(memory.TargetFilter{
		SourceID: strings.TrimSpace(req.SourceID),
		Subject:  strings.TrimSpace(req.Subject),
	})
	if err != nil {
		return nil, err
	}
	out := make([]memory.LearningTarget, 0, len(targets))
	for _, target := range targets {
		if target.Status == memory.TargetMerged || target.Status == memory.TargetArchived || target.Status == memory.TargetSkipped {
			continue
		}
		out = append(out, target)
	}
	if len(out) == 0 {
		weaknesses, weaknessErr := t.cfg.Store.ListWeaknesses(memory.WeaknessFilter{
			SessionID: strings.TrimSpace(req.SessionID),
			Subject:   strings.TrimSpace(req.Subject),
			Status:    memory.WeaknessActive,
		})
		if weaknessErr != nil {
			return nil, weaknessErr
		}
		seen := map[string]bool{}
		for _, weakness := range weaknesses {
			if weakness.TargetID == "" || seen[weakness.TargetID] {
				continue
			}
			target, targetErr := t.cfg.Store.GetLearningTarget(weakness.TargetID)
			if targetErr == nil {
				seen[target.ID] = true
				out = append(out, target)
			}
		}
	}
	return out, nil
}

func (t *Tutor) pendingAppealTargets() (map[string]bool, error) {
	out := map[string]bool{}
	for _, status := range []memory.AppealStatus{memory.AppealPending, memory.AppealFailedRetryable} {
		appeals, err := t.cfg.Store.ListGradeAppeals(memory.AppealFilter{Status: status})
		if err != nil {
			return nil, err
		}
		for _, appeal := range appeals {
			attempt, attemptErr := t.cfg.Store.GetAttempt(appeal.AttemptID)
			if attemptErr != nil {
				continue
			}
			item, itemErr := t.cfg.Store.GetActivityItem(attempt.ItemID)
			if itemErr != nil {
				continue
			}
			if item.TargetID != "" {
				out[item.TargetID] = true
			}
		}
	}
	return out, nil
}

func (t *Tutor) evaluateRecommendationTarget(target memory.LearningTarget, now time.Time, retentionDays int) (recommendationMetric, error) {
	metric := recommendationMetric{Target: target}
	weaknesses, err := t.cfg.Store.ListWeaknesses(memory.WeaknessFilter{
		TargetID: target.ID, Status: memory.WeaknessActive,
	})
	if err != nil {
		return metric, err
	}
	evidence, err := t.cfg.Store.ListTargetEvidence(memory.EvidenceFilter{
		TargetID: target.ID, TargetSemanticVersion: target.SemanticVersion, OnlyCurrent: true,
	})
	if err != nil {
		return metric, err
	}
	var failedCount, assistedCount int
	var lastIndependentPass *time.Time
	var latest *memory.TargetEvidence
	for index := range evidence {
		item := evidence[index]
		copyItem := item
		latest = &copyItem
		if !item.Passed {
			failedCount++
		}
		if item.Passed && item.Independence == memory.IndepIndependent {
			observed := item.ObservedAt
			if lastIndependentPass == nil || observed.After(*lastIndependentPass) {
				lastIndependentPass = &observed
			}
		}
		if item.Independence == memory.IndepAssisted ||
			item.Independence == memory.IndepRetry ||
			item.Independence == memory.IndepGuessUnverified {
			assistedCount++
		}
		metric.EvidenceIDs = append(metric.EvidenceIDs, item.ID)
	}
	metric.LastPassAt = lastIndependentPass
	if lastIndependentPass != nil {
		days := int(now.Sub(*lastIndependentPass).Hours() / 24)
		if days < 0 {
			days = 0
		}
		metric.DaysSincePass = days
	}
	if latest != nil {
		metric.LastSummary = fmt.Sprintf("最近一次%s，独立程度 %s，得分比例 %.0f%%（证据 %s）",
			passLabel(latest.Passed), latest.Independence, latest.ScoreRatio*100, latest.ID)
	}

	var chosenWeakness *memory.Weakness
	for index := range weaknesses {
		weakness := weaknesses[index]
		if weakness.PersonalArchived {
			continue
		}
		chosenWeakness = &weakness
		break
	}
	var hypothesis *memory.ErrorHypothesis
	if chosenWeakness != nil && chosenWeakness.HypothesisID != "" {
		if loaded, hypErr := t.cfg.Store.GetErrorHypothesis(chosenWeakness.HypothesisID); hypErr == nil {
			hypothesis = &loaded
		}
	}
	if chosenWeakness != nil {
		metric.WeaknessID = chosenWeakness.ID
		metric.BindingToken = chosenWeakness.RetestBindingToken
		metric.AttemptID = chosenWeakness.SourceAttemptID
		metric.EvidenceIDs = append([]string{chosenWeakness.ID}, metric.EvidenceIDs...)
	}
	confirmedOrRepeated := chosenWeakness != nil && (failedCount >= 2 ||
		(hypothesis != nil && hypothesis.Status == memory.HypothesisConfirmed))
	if confirmedOrRepeated {
		metric.Group = 1
		metric.Score = 100 + failedCount*5
		if hypothesis != nil {
			metric.HypothesisID = hypothesis.ID
			metric.EvidenceIDs = append(metric.EvidenceIDs, hypothesis.ID)
			metric.Score += 10
		}
		metric.Action = "practice"
		metric.ActivityKind = memory.ActivitySinglePractice
		metric.Mode = memory.ModePractice
		metric.WhyNow = fmt.Sprintf("「%s」有已确认或反复出现的卡点：%s。最相关证据：%s。",
			firstNonEmpty(target.Title, target.ActionGoal), firstNonEmpty(
				hypothesisDescription(hypothesis), "同类失分已出现 "+strconv.Itoa(failedCount)+" 次"), strings.Join(metric.EvidenceIDs, "、"))
		return metric, nil
	}
	if chosenWeakness != nil && (hypothesis == nil || hypothesis.Status == memory.HypothesisUnknown ||
		hypothesis.Status == memory.HypothesisProposed) {
		metric.Group = 1
		metric.Score = 70 + failedCount*3
		if hypothesis != nil {
			metric.HypothesisID = hypothesis.ID
			metric.EvidenceIDs = append(metric.EvidenceIDs, hypothesis.ID)
		}
		if hypothesis != nil && (hypothesis.Status == memory.HypothesisProposed || hypothesis.Description != "") {
			metric.Action = "practice"
			metric.ActivityKind = memory.ActivitySinglePractice
			metric.Mode = memory.ModePractice
			metric.WhyNow = fmt.Sprintf("「%s」有具体但尚未确认的错因假设「%s」（证据 %s），下一题应先做辨别力检验。",
				firstNonEmpty(target.Title, target.ActionGoal), hypothesis.Description, strings.Join(metric.EvidenceIDs, "、"))
		} else {
			metric.Action = "diagnostic"
			metric.ActivityKind = memory.ActivitySingleDiagnostic
			metric.Mode = memory.ModeAssessment
			metric.WhyNow = fmt.Sprintf("「%s」仍是活跃盲区，但原因未知（证据 %s）；先用一个聚焦诊断问题确认步骤，允许跳过诊断直接做题。",
				firstNonEmpty(target.Title, target.ActionGoal), strings.Join(metric.EvidenceIDs, "、"))
		}
		return metric, nil
	}
	if assistedCount > 0 && (latest == nil || latest.Independence != memory.IndepIndependent) {
		metric.Group = 2
		metric.Score = 60 + assistedCount*5
		metric.Action = "retest"
		metric.ActivityKind = memory.ActivityRetest
		metric.Mode = memory.ModeReview
		metric.WhyNow = fmt.Sprintf("「%s」曾通过，但依赖帮助、补答或猜测，尚无独立验证；%s。",
			firstNonEmpty(target.Title, target.ActionGoal), metric.LastSummary)
		return metric, nil
	}
	if len(evidence) == 0 {
		metric.Group = 3
		metric.Score = 30
		metric.Action = "diagnostic"
		metric.ActivityKind = memory.ActivitySingleDiagnostic
		metric.Mode = memory.ModeAssessment
		metric.WhyNow = fmt.Sprintf("「%s」在当前范围内尚未测过，先做一个短摸底；未测不等于不会。",
			firstNonEmpty(target.Title, target.ActionGoal))
		return metric, nil
	}
	if lastIndependentPass != nil && metric.DaysSincePass >= retentionDays && chosenWeakness == nil {
		metric.Group = 4
		metric.Score = metric.DaysSincePass
		metric.Action = "retention_check"
		metric.ActivityKind = memory.ActivitySinglePractice
		metric.Mode = memory.ModeReview
		metric.Retention = true
		metric.WhyNow = fmt.Sprintf("距「%s」上次独立通过已 %d 天（%s）。时间经过本身不代表变错；建议用新情境或隔时题抽查保持情况。",
			firstNonEmpty(target.Title, target.ActionGoal), metric.DaysSincePass, metric.EvidenceIDs[len(metric.EvidenceIDs)-1])
		return metric, nil
	}
	return metric, nil
}

func recommendationFromMetric(metric recommendationMetric, explicitIntent string) Recommendation {
	rec := Recommendation{
		Action: metric.Action, RecommendedAction: metric.Action,
		PrimaryAction: metric.Action, NextAction: metric.Action,
		Mode: metric.Mode, ActivityKind: metric.ActivityKind,
		TargetID: metric.Target.ID, TargetIDs: []string{metric.Target.ID},
		TargetTitle: firstNonEmpty(metric.Target.Title, metric.Target.ActionGoal),
		WeaknessID:  metric.WeaknessID, HypothesisID: metric.HypothesisID,
		AttemptID: metric.AttemptID, EvidenceIDs: uniqueNonEmptyStrings(metric.EvidenceIDs),
		WhyNow: metric.WhyNow, Reason: metric.WhyNow,
		LastPerformanceSummary: metric.LastSummary, LastIndependentPassAt: metric.LastPassAt,
		DaysSinceIndependentPass: metric.DaysSincePass, RetentionCheck: metric.Retention,
		TimeElapseDoesNotMeanWrong: true, ExplicitIntent: explicitIntent,
		TargetSemanticVersion: firstPositiveInt(metric.Target.SemanticVersion, 1),
		RetestBindingToken:    metric.BindingToken,
	}
	return rec
}

func recommendationAlternatives(metrics []recommendationMetric, excludeTargetID string, max int) []RecommendationAlternative {
	if max <= 0 {
		max = 3
	}
	out := []RecommendationAlternative{}
	seen := map[string]bool{}
	add := func(action, targetID, title string, mode memory.TeachingMode, reason string) {
		if len(out) >= max || seen[action+"\x00"+targetID] {
			return
		}
		seen[action+"\x00"+targetID] = true
		out = append(out, RecommendationAlternative{
			Action: action, TargetID: targetID, TargetTitle: title, Mode: mode, Reason: reason,
		})
	}
	for _, metric := range metrics {
		if metric.Target.ID == excludeTargetID {
			continue
		}
		add(metric.Action, metric.Target.ID, firstNonEmpty(metric.Target.Title, metric.Target.ActionGoal), metric.Mode, metric.WhyNow)
	}
	if excludeTargetID != "" {
		for _, metric := range metrics {
			if metric.Target.ID != excludeTargetID {
				continue
			}
			title := firstNonEmpty(metric.Target.Title, metric.Target.ActionGoal)
			add("explain", metric.Target.ID, title, memory.ModeExplain, "如果不先做题，也可以把这一项目标讲透。")
			add("skip", "", "", "", "可以暂时跳过，不扣分、不记错。")
			break
		}
	}
	add("skip", "", "", "", "可以暂时跳过，不扣分、不记错。")
	return out
}

func normalizeExplicitIntent(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "explain", "讲懂", "只给我讲懂", "讲解":
		return "explain"
	case "diagnostic", "直接考", "现在直接考", "摸底", "诊断":
		return "diagnostic"
	case "skip", "跳过", "换题", "换一个":
		return "skip"
	case "stop", "停止", "今天不练了", "结束":
		return "stop"
	case "":
		return ""
	default:
		return ""
	}
}

func hypothesisDescription(hypothesis *memory.ErrorHypothesis) string {
	if hypothesis == nil {
		return ""
	}
	return firstNonEmpty(hypothesis.Description, hypothesis.StudentCorrection, hypothesis.StudentQuote)
}

func passLabel(passed bool) string {
	if passed {
		return "通过"
	}
	return "未通过"
}

// FileAppealRequest 区分复核旧答案与正式提交新答案。
type FileAppealRequest struct {
	ActivityID      string
	ItemID          string
	AttemptID       string
	DisputedSeqs    []int
	StudentReason   string
	AppealType      string
	ReviewOldAnswer bool
	SubmitNewAnswer bool
	NewAnswer       string
	RawAnswer       string
	OpKey           string
}

// FileAppeal 创建 pending 申诉；若提交新答案，则先保留为独立 correction attempt。
func (t *Tutor) FileAppeal(ctx context.Context, req FileAppealRequest) (memory.GradeAppeal, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	reason := strings.TrimSpace(req.StudentReason)
	if reason == "" {
		return memory.GradeAppeal{}, errors.New("申诉必须保留学生理由")
	}
	itemID := strings.TrimSpace(req.ItemID)
	if itemID == "" {
		return memory.GradeAppeal{}, errors.New("申诉缺少 item_id")
	}
	item, err := t.cfg.Store.GetActivityItem(itemID)
	if err != nil {
		return memory.GradeAppeal{}, err
	}
	activityID := firstNonEmpty(req.ActivityID, item.ActivityID)
	if activityID != item.ActivityID {
		return memory.GradeAppeal{}, errors.New("申诉题目不属于指定活动")
	}
	activity, err := t.cfg.Store.GetActivity(activityID)
	if err != nil {
		return memory.GradeAppeal{}, err
	}
	if activity.Lifecycle == memory.LifecyclePlanning {
		return memory.GradeAppeal{}, errors.New("活动尚未确认冻结，不能发起正式申诉")
	}
	if !item.Frozen {
		return memory.GradeAppeal{}, errors.New("题位尚未冻结，不能发起正式申诉")
	}
	if item.ItemStatus == memory.ItemVoided || item.ItemStatus == memory.ItemUngradedDiscussion {
		return memory.GradeAppeal{}, errors.New("该题位不计分，不能发起计分申诉")
	}
	var snapshot FrozenItemSnapshot
	if err := json.Unmarshal([]byte(item.FrozenSnapshotJSON), &snapshot); err != nil {
		return memory.GradeAppeal{}, fmt.Errorf("解析冻结题面失败: %w", err)
	}
	newAnswer := strings.TrimSpace(firstNonEmpty(req.NewAnswer, req.RawAnswer))
	submitNew := req.SubmitNewAnswer ||
		strings.EqualFold(strings.TrimSpace(req.AppealType), "submit_new_answer") ||
		newAnswer != ""
	if submitNew && newAnswer == "" {
		return memory.GradeAppeal{}, errors.New("提交新答案的申诉缺少新答案")
	}
	seqs := req.DisputedSeqs
	if len(seqs) == 0 {
		seqs = snapshotSequenceNumbers(item)
	}
	validSeqs := make(map[int]bool, len(snapshot.CheckItems))
	for _, check := range snapshot.CheckItems {
		validSeqs[check.Seq] = true
	}
	for _, seq := range seqs {
		if !validSeqs[seq] {
			return memory.GradeAppeal{}, fmt.Errorf("申诉评分项 seq %d 不属于冻结题面", seq)
		}
	}

	var attempt memory.Attempt
	priorVerdict := ""
	priorScore := 0.0
	if submitNew {
		if item.ItemStatus == memory.ItemSkipped {
			return memory.GradeAppeal{}, errors.New("主动跳过的题位不能通过申诉补交新答案")
		}
		opKey := strings.TrimSpace(req.OpKey)
		if opKey == "" {
			opKey = "appeal-new-answer:" + item.ID + ":" + hashAttemptPayload(newAnswer, memory.AttemptCorrection, item.ID)[:16]
		}
		attempts, listErr := t.cfg.Store.ListAttemptsByItem(item.ID)
		if listErr != nil {
			return memory.GradeAppeal{}, listErr
		}
		helpLevel, helpErr := t.displayedHelpLevel(activityID, item.ID, 0)
		if helpErr != nil {
			return memory.GradeAppeal{}, helpErr
		}
		correction := memory.Attempt{
			ActivityID:           activityID,
			ItemID:               item.ID,
			RoundNo:              len(attempts) + 1,
			Kind:                 memory.AttemptCorrection,
			OpKey:                opKey,
			PayloadHash:          hashAttemptPayload(newAnswer, memory.AttemptCorrection, item.ID),
			RawAnswer:            newAnswer,
			EffectiveAnswer:      newAnswer,
			RevisionOpsJSON:      "[]",
			GradingStatus:        memory.GradingFrozenPending,
			ActiveGradingVersion: 1,
			VerdictJSON:          "{}",
			MaxScore:             firstPositiveFloat(snapshot.MaxScore, item.MaxScore),
			HelpDisplayedLevel:   helpLevel,
			CreatedAt:            t.now(),
		}
		saved, replayed, saveErr := t.cfg.Store.CreateOrGetAttemptIdempotent(correction)
		if saveErr != nil {
			return memory.GradeAppeal{}, saveErr
		}
		_ = replayed
		attempt = saved
		if prior, priorErr := t.appealAttempt(item, ""); priorErr == nil && prior.ID != attempt.ID {
			priorVerdict = prior.VerdictJSON
			priorScore = prior.EarnedScore
		}
	} else {
		oldAttempt, attemptErr := t.appealAttempt(item, req.AttemptID)
		if attemptErr != nil {
			return memory.GradeAppeal{}, attemptErr
		}
		if oldAttempt.GradingStatus != memory.GradingGraded {
			return memory.GradeAppeal{}, errors.New("只能对已完成评分的作答发起正式申诉")
		}
		attempt = oldAttempt
		priorVerdict = attempt.VerdictJSON
		priorScore = attempt.EarnedScore
	}

	existing, listErr := t.cfg.Store.ListGradeAppeals(memory.AppealFilter{ItemID: item.ID})
	if listErr == nil && attempt.ID != "" {
		var resolvedFallback *memory.GradeAppeal
		for index := range existing {
			appeal := existing[index]
			if appeal.AttemptID != attempt.ID {
				continue
			}
			if appeal.Status == memory.AppealPending || appeal.Status == memory.AppealFailedRetryable {
				return appeal, nil
			}
			copyAppeal := appeal
			resolvedFallback = &copyAppeal
		}
		if resolvedFallback != nil && strings.TrimSpace(resolvedFallback.StudentReason) == reason {
			return *resolvedFallback, nil
		}
	}
	disputedJSON, _ := json.Marshal(seqs)
	return t.cfg.Store.CreateGradeAppeal(memory.GradeAppeal{
		ActivityID:       activityID,
		ItemID:           item.ID,
		AttemptID:        attempt.ID,
		DisputedSeqs:     seqs,
		DisputedSeqsJSON: string(disputedJSON),
		StudentReason:    reason,
		Status:           memory.AppealPending,
		PriorVerdictJSON: firstNonEmpty(priorVerdict, "{}"),
		PriorScore:       priorScore,
		CreatedAt:        t.now(),
	})
}

func firstPositiveFloat(values ...float64) float64 {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 1
}

// ResolveAppealRequest 是独立复核的输入；模型失败会落为 failed_retryable。
type ResolveAppealRequest struct {
	AppealID          string
	IndependentReview bool
	Decision          string
	ReviewJSON        string
	Rationale         string
	NewIndependence   memory.IndependenceKind
	WeaknessClose     *memory.ConditionalWeaknessCloseSpec
	ItemVoidReason    string
	ResolvedAt        time.Time
}

type appealReviewPayload struct {
	Decision       string              `json:"decision"`
	Rationale      string              `json:"rationale"`
	Items          []storedVerdictItem `json:"items"`
	ItemVoidReason string              `json:"item_void_reason"`
}

// ResolveAppeal 调用独立复核并用单事务同步成绩、证据、盲区和分母变化。
func (t *Tutor) ResolveAppeal(ctx context.Context, req ResolveAppealRequest) (memory.AppealCommitResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	appeal, err := t.cfg.Store.GetGradeAppeal(strings.TrimSpace(req.AppealID))
	if err != nil {
		return memory.AppealCommitResult{}, err
	}
	if appeal.Status == memory.AppealUpheld || appeal.Status == memory.AppealOverturned ||
		appeal.Status == memory.AppealItemVoided {
		return t.loadAppealCommitResult(appeal)
	}
	attempt, err := t.cfg.Store.GetAttempt(appeal.AttemptID)
	if err != nil {
		return memory.AppealCommitResult{}, err
	}
	item, err := t.cfg.Store.GetActivityItem(appeal.ItemID)
	if err != nil {
		return memory.AppealCommitResult{}, err
	}
	activity, err := t.cfg.Store.GetActivity(appeal.ActivityID)
	if err != nil {
		return memory.AppealCommitResult{}, err
	}
	var snapshot FrozenItemSnapshot
	if err := json.Unmarshal([]byte(item.FrozenSnapshotJSON), &snapshot); err != nil {
		return memory.AppealCommitResult{}, err
	}

	review := appealReviewPayload{Decision: strings.ToLower(strings.TrimSpace(req.Decision)), Rationale: req.Rationale}
	var reviewErr error
	if review.Decision == "" {
		rawJSON := strings.TrimSpace(req.ReviewJSON)
		if rawJSON == "" {
			rawJSON, reviewErr = t.independentAppealReview(ctx, appeal, attempt, item, snapshot)
		}
		if reviewErr == nil {
			jsonText := rawJSON
			if extracted, extractErr := extractFirstJSONObject(rawJSON); extractErr == nil {
				jsonText = extracted
			}
			if err := json.Unmarshal([]byte(jsonText), &review); err != nil {
				reviewErr = err
			}
		}
	} else if strings.TrimSpace(req.ReviewJSON) != "" {
		if err := json.Unmarshal([]byte(req.ReviewJSON), &review); err != nil {
			reviewErr = err
		}
	}
	if reviewErr != nil {
		return t.failAppealResolution(ctx, appeal, "独立复核失败，尚未作出裁决："+reviewErr.Error(), reviewErr)
	}
	review.Decision = strings.ToLower(strings.TrimSpace(review.Decision))
	switch review.Decision {
	case "upheld", "overturned", "item_voided", "voided":
		if review.Decision == "voided" {
			review.Decision = "item_voided"
		}
	default:
		return t.failAppealResolution(ctx, appeal, "独立复核输出缺少合法裁决", errors.New("invalid appeal decision"))
	}
	rationale := firstNonEmpty(req.Rationale, review.Rationale, "独立复核完成")

	switch review.Decision {
	case "upheld":
		priorVerdict := firstNonEmpty(appeal.PriorVerdictJSON, attempt.VerdictJSON)
		priorScore := appeal.PriorScore
		commit, commitErr := t.cfg.Store.CommitAppealResolutionTx(memory.AppealCommitInput{
			AppealID: appeal.ID, Status: memory.AppealUpheld,
			ReviewerRationale: rationale, PriorVerdictJSON: priorVerdict,
			PriorScore: priorScore, NewScore: priorScore,
			ResolvedAt: appealResolvedAt(req.ResolvedAt, t.now()),
		})
		if commitErr == nil {
			_, _ = t.syncSessionDoc(activity.SessionID)
		}
		return commit, commitErr
	case "item_voided":
		reason := firstNonEmpty(req.ItemVoidReason, review.ItemVoidReason, rationale)
		priorVerdict := firstNonEmpty(appeal.PriorVerdictJSON, attempt.VerdictJSON)
		commit, commitErr := t.cfg.Store.CommitAppealResolutionTx(memory.AppealCommitInput{
			AppealID: appeal.ID, Status: memory.AppealItemVoided,
			ReviewerRationale: rationale, PriorVerdictJSON: priorVerdict,
			PriorScore: appeal.PriorScore, NewScore: 0,
			ItemVoidReason: reason, ResolvedAt: appealResolvedAt(req.ResolvedAt, t.now()),
		})
		if commitErr == nil {
			_, _ = t.syncSessionDoc(activity.SessionID)
		}
		return commit, commitErr
	case "overturned":
		itemsJSON, marshalErr := json.Marshal(map[string]any{"items": review.Items})
		if marshalErr != nil {
			return t.failAppealResolution(ctx, appeal, "独立复核结果编码失败", marshalErr)
		}
		graded, gradeErr := guardrail.EvaluateFrozenGrading(strictSnapshotSpecs(snapshot), string(itemsJSON), nil, t.cfg.PassThreshold)
		if gradeErr != nil || graded.Status != guardrail.FrozenGradingGraded {
			if gradeErr == nil {
				gradeErr = errors.New("独立复核未返回全部争议项的完整结果")
			}
			return t.failAppealResolution(ctx, appeal, "独立复核输出不完整，尚不能改判", gradeErr)
		}
		newScore := graded.Score * snapshot.MaxScore
		if snapshot.MaxScore <= 0 {
			newScore = graded.EarnedPoints
		}
		newVerdict := canonicalVerdictJSON(graded)
		newIndependence := req.NewIndependence
		if newIndependence == "" {
			newIndependence = memory.IndepAppealOverturned
		}
		closedSpec := req.WeaknessClose
		if closedSpec == nil && graded.Passed {
			closedSpec = t.appealWeaknessClose(item, activity, attempt, graded)
		}
		priorVerdict := firstNonEmpty(appeal.PriorVerdictJSON, attempt.VerdictJSON)
		priorScore := appeal.PriorScore
		if priorScore == 0 {
			priorScore = attempt.EarnedScore
		}
		commit, commitErr := t.cfg.Store.CommitAppealResolutionTx(memory.AppealCommitInput{
			AppealID: appeal.ID, Status: memory.AppealOverturned,
			ReviewerRationale: rationale, PriorVerdictJSON: priorVerdict,
			NewVerdictJSON: newVerdict, PriorScore: priorScore, NewScore: newScore,
			Passed: graded.Passed, TaskType: snapshot.TaskType, NewIndependence: newIndependence,
			QuoteSnippet: attempt.RawAnswer, WeaknessClose: closedSpec,
			ResolvedSessionID: activity.SessionID, ResolvedAt: appealResolvedAt(req.ResolvedAt, t.now()),
		})
		if commitErr == nil {
			_, _ = t.syncSessionDoc(activity.SessionID)
		}
		return commit, commitErr
	}
	return memory.AppealCommitResult{}, errors.New("不可达的申诉裁决")
}

func (t *Tutor) independentAppealReview(ctx context.Context, appeal memory.GradeAppeal, attempt memory.Attempt, item memory.ActivityItem, snapshot FrozenItemSnapshot) (string, error) {
	system := "你是独立复核者，与初次评分独立的复核者，只依据冻结题面、冻结评分项、完整学生原话和学生申诉理由重新判断。" +
		"不得修改或删除冻结评分项，不得输出 not_asked；语义等价优先，正确处理改口和撤回。" +
		"如果题目自身有误导致多解、条件不足或评分键错误，选择 item_voided 并说明。只输出 JSON：" +
		"{\"decision\":\"upheld|overturned|item_voided\",\"rationale\":\"依据\",\"items\":[{\"seq\":1,\"status\":\"hit|partial|miss|withdrawn\",\"revision_op\":\"replace\",\"hit\":true,\"credit\":1,\"not_asked\":false,\"evidence\":\"依据\",\"quote\":\"原话\"}],\"item_void_reason\":\"\"}。"
	directives := fmt.Sprintf("%s\n\n冻结题目与评分键：\n%s\n\n争议项：%v\n\n学生申诉理由：\n%s\n\n该题此前作答：\n%s",
		system, compactJSON(snapshot), appeal.DisputedSeqs, appeal.StudentReason, attempt.EffectiveAnswer)
	assembled, assembleErr := t.assemble(hctx.AssembleInput{
		SystemDirectives:    directives,
		Query:               "申诉独立复核",
		CurrentUserTurn:     hctx.Turn{Role: llm.RoleUser, Content: attempt.RawAnswer},
		PreserveCurrentUser: true,
	})
	if assembleErr != nil {
		return "", assembleErr
	}
	messages := append([]llm.Message(nil), assembled.Messages...)
	snapshotJSON := compactJSON(snapshot)
	var systemText strings.Builder
	for _, message := range messages {
		if message.Role == llm.RoleSystem {
			systemText.WriteString(message.TextContent())
			systemText.WriteString("\n")
		}
	}
	if !strings.Contains(systemText.String(), "独立复核者") ||
		!strings.Contains(systemText.String(), snapshotJSON) ||
		!strings.Contains(systemText.String(), appeal.StudentReason) {
		essential := fmt.Sprintf("%s\n\n冻结题目与评分键：\n%s\n\n争议项：%v\n\n学生申诉理由：\n%s",
			system, snapshotJSON, appeal.DisputedSeqs, appeal.StudentReason)
		messages = append([]llm.Message{llm.SystemMessage(essential)}, messages...)
	}
	if len(messages) == 0 || messages[len(messages)-1].Role != llm.RoleUser ||
		messages[len(messages)-1].TextContent() != attempt.RawAnswer {
		messages = append(messages, llm.UserMessage(attempt.RawAnswer))
	}
	return t.chat(ctx, messages, 0.0, true)
}

func (t *Tutor) failAppealResolution(ctx context.Context, appeal memory.GradeAppeal, rationale string, cause error) (memory.AppealCommitResult, error) {
	commit, err := t.cfg.Store.CommitAppealResolutionTx(memory.AppealCommitInput{
		AppealID: appeal.ID, Status: memory.AppealFailedRetryable,
		ReviewerRationale: rationale, PriorScore: appeal.PriorScore, NewScore: appeal.PriorScore,
	})
	if err != nil {
		return memory.AppealCommitResult{}, err
	}
	return commit, fmt.Errorf("%w: %v", ErrGradingRetryable, cause)
}

func (t *Tutor) appealWeaknessClose(item memory.ActivityItem, activity memory.Activity, attempt memory.Attempt, graded guardrail.FrozenGradeResult) *memory.ConditionalWeaknessCloseSpec {
	if !graded.Passed || item.RetestWeaknessID == "" || strings.TrimSpace(item.RetestBindingToken) == "" {
		return nil
	}
	if attempt.Kind != memory.AttemptInitial || attempt.IsGuessUnverified {
		return nil
	}
	weakness, err := t.cfg.Store.GetWeakness(item.RetestWeaknessID)
	if err != nil || weakness.Status != memory.WeaknessActive || weakness.TargetID != item.TargetID {
		return nil
	}
	if strings.TrimSpace(weakness.RetestBindingToken) == "" ||
		weakness.RetestBindingToken != item.RetestBindingToken {
		return nil
	}
	if weakness.TargetSemanticVersion <= 0 || weakness.TargetSemanticVersion != item.TargetSemanticVersion {
		return nil
	}
	tainted, helpLevel, helpErr := t.cfg.Store.HasTaintingHelp(activity.ID, item.ID)
	if helpErr != nil || tainted || helpLevel > 0 || attempt.HelpDisplayedLevel > 0 {
		return nil
	}
	return &memory.ConditionalWeaknessCloseSpec{
		WeaknessID: weakness.ID, TargetID: item.TargetID,
		TargetSemanticVersion: item.TargetSemanticVersion,
		RetestBindingToken:    item.RetestBindingToken,
		ItemCoversTarget:      true, Independent: true, Passed: true,
		ResolvedSessionID: activity.SessionID,
	}
}

func (t *Tutor) appealAttempt(item memory.ActivityItem, attemptID string) (memory.Attempt, error) {
	if strings.TrimSpace(attemptID) != "" {
		attempt, err := t.cfg.Store.GetAttempt(strings.TrimSpace(attemptID))
		if err != nil {
			return attempt, err
		}
		if attempt.ItemID != item.ID {
			return attempt, errors.New("申诉 attempt_id 不属于当前题目")
		}
		return attempt, nil
	}
	if item.ActiveAttemptID != "" {
		attempt, err := t.cfg.Store.GetAttempt(item.ActiveAttemptID)
		if err == nil {
			return attempt, nil
		}
	}
	attempts, err := t.cfg.Store.ListAttemptsByItem(item.ID)
	if err != nil {
		return memory.Attempt{}, err
	}
	for index := len(attempts) - 1; index >= 0; index-- {
		if attempts[index].GradingStatus == memory.GradingGraded {
			return attempts[index], nil
		}
	}
	return memory.Attempt{}, errors.New("当前题目没有可申诉的评分作答")
}

func snapshotSequenceNumbers(item memory.ActivityItem) []int {
	var snapshot FrozenItemSnapshot
	if err := json.Unmarshal([]byte(item.FrozenSnapshotJSON), &snapshot); err != nil {
		return nil
	}
	seqs := make([]int, 0, len(snapshot.CheckItems))
	for _, check := range snapshot.CheckItems {
		seqs = append(seqs, check.Seq)
	}
	return seqs
}

func appealResolvedAt(requested, now time.Time) time.Time {
	if !requested.IsZero() {
		return requested
	}
	return now
}

func (t *Tutor) loadAppealCommitResult(appeal memory.GradeAppeal) (memory.AppealCommitResult, error) {
	attempt, err := t.cfg.Store.GetAttempt(appeal.AttemptID)
	if err != nil {
		return memory.AppealCommitResult{}, err
	}
	item, err := t.cfg.Store.GetActivityItem(appeal.ItemID)
	if err != nil {
		return memory.AppealCommitResult{}, err
	}
	activity, err := t.cfg.Store.GetActivity(appeal.ActivityID)
	if err != nil {
		return memory.AppealCommitResult{}, err
	}
	result := memory.AppealCommitResult{Appeal: appeal, Attempt: attempt, Item: item, Activity: activity}
	if evidence, evidenceErr := t.cfg.Store.ListTargetEvidence(memory.EvidenceFilter{AttemptID: attempt.ID}); evidenceErr == nil && len(evidence) > 0 {
		copyEvidence := evidence[len(evidence)-1]
		result.Evidence = &copyEvidence
	}
	return result, nil
}

// SetPersonalTargetTag 只保存个人标签，不改写客观成绩、证据或盲区状态。
func (t *Tutor) SetPersonalTargetTag(targetID string, tag memory.PersonalTag, note string) error {
	if !memory.ValidPersonalTag(tag) {
		return fmt.Errorf("非法个人目标标签: %q", tag)
	}
	return t.cfg.Store.SetPersonalTargetTag(strings.TrimSpace(targetID), tag, note)
}

// SetWeaknessPersonalArchived 只保存个人归档，不关闭客观盲区或修改历史成绩。
func (t *Tutor) SetWeaknessPersonalArchived(weaknessID string, archived bool) error {
	return t.cfg.Store.SetWeaknessPersonalArchived(strings.TrimSpace(weaknessID), archived)
}

// TeachingModeSwitchRequest 是学习自主权切换请求。
type TeachingModeSwitchRequest struct {
	SessionID  string
	ActivityID string
	TargetID   string
	Subject    string
	Intent     string
}

// TeachingModeSwitchResult 返回切换后的模式与推荐，不写任何扣分记录。
type TeachingModeSwitchResult struct {
	Mode           memory.TeachingMode
	Intent         string
	Message        string
	Recommendation Recommendation
}

// SwitchTeachingMode 在讲懂、直接考、跳过、停止之间随时切换，无额外扣分。
func (t *Tutor) SwitchTeachingMode(ctx context.Context, req TeachingModeSwitchRequest) (TeachingModeSwitchResult, error) {
	intent := normalizeExplicitIntent(req.Intent)
	if intent == "" {
		return TeachingModeSwitchResult{}, errors.New("切换意图必须是 explain、diagnostic、skip 或 stop")
	}
	rec, err := t.RecommendNextAction(ctx, RecommendRequest{
		SessionID: req.SessionID, TargetIDs: nonEmptySlice(req.TargetID),
		Subject: req.Subject, ExplicitIntent: intent,
	})
	if err != nil {
		return TeachingModeSwitchResult{}, err
	}
	mode := rec.Mode
	if mode == "" || !memory.ValidTeachingMode(mode) {
		if intent == "explain" {
			mode = memory.ModeExplain
		} else {
			mode = memory.ModeAssessment
		}
	}
	if req.ActivityID != "" {
		activity, loadErr := t.cfg.Store.GetActivity(req.ActivityID)
		if loadErr != nil {
			return TeachingModeSwitchResult{}, loadErr
		}
		if intent == "explain" || intent == "diagnostic" {
			if err := t.cfg.Store.UpdateActivityState(memory.Activity{ID: activity.ID, Mode: mode}); err != nil {
				return TeachingModeSwitchResult{}, err
			}
		}
	}
	message := map[string]string{
		"explain":    "已切到讲懂模式；讲解后可保留一次独立检验机会。",
		"diagnostic": "已切到直接考模式；不会预先泄露答案。",
		"skip":       "已跳过当前建议；不扣分、不写入错因假设。",
		"stop":       "已停止本轮学习；进度已保留。",
	}[intent]
	return TeachingModeSwitchResult{Mode: mode, Intent: intent, Message: message, Recommendation: rec}, nil
}

// SwitchMode 是 SwitchTeachingMode 的简洁别名。
func (t *Tutor) SwitchMode(ctx context.Context, req TeachingModeSwitchRequest) (TeachingModeSwitchResult, error) {
	return t.SwitchTeachingMode(ctx, req)
}

func nonEmptySlice(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return []string{strings.TrimSpace(value)}
}
