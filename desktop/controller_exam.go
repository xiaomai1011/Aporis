package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
)

const desktopExamItemIndexMarker = "aporis_exam_item_index="

func isExamActivity(activity memory.Activity) bool {
	return activity.Kind == memory.ActivityComprehensiveExam ||
		activity.Kind == memory.ActivityFocusedExam ||
		activity.Kind == memory.ActivityMockExam
}

func encodeExamItemIndexNote(existing string, index int) string {
	lines := make([]string, 0, 3)
	for _, line := range strings.Split(strings.ReplaceAll(existing, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, desktopExamItemIndexMarker) {
			continue
		}
		lines = append(lines, line)
	}
	lines = append(lines, desktopExamItemIndexMarker+strconv.Itoa(index))
	return strings.Join(lines, "\n")
}

func decodeExamItemIndexNote(note string) (int, bool) {
	for _, line := range strings.Split(strings.ReplaceAll(note, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, desktopExamItemIndexMarker) {
			continue
		}
		index, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(trimmed, desktopExamItemIndexMarker)))
		if err == nil {
			return index, true
		}
	}
	return 0, false
}

func persistedExamItemIndex(activity memory.Activity, itemCount int) (int, bool) {
	index, ok := decodeExamItemIndexNote(activity.ResumeNote)
	if !ok || index < 0 || index >= itemCount {
		return 0, false
	}
	return index, true
}

func (s *AppState) persistExamItemIndexInternal(index int) error {
	if s.ActiveActivity == nil || s.harness == nil {
		return fmt.Errorf("当前没有可保存题位的整卷")
	}
	toStore := *s.ActiveActivity
	toStore.CurrentItemIndex = index
	if index == 0 {
		toStore.CurrentItemIndex = -1
	}
	toStore.ResumeNote = encodeExamItemIndexNote(toStore.ResumeNote, index)
	if err := s.harness.Store().UpdateActivityState(memory.Activity{
		ID:               toStore.ID,
		CurrentItemIndex: toStore.CurrentItemIndex,
		ResumeNote:       toStore.ResumeNote,
	}); err != nil {
		return err
	}
	updated, err := s.harness.GetActivity(toStore.ID)
	if err != nil {
		return err
	}
	updated.CurrentItemIndex = index
	s.ActiveActivity = &updated
	return nil
}

func (s *AppState) selectedExamTargetIDsInternal() []string {
	if len(s.ExamSelectedTargetIDs) == 0 {
		return nil
	}
	available := make(map[string]bool, len(s.Targets))
	for _, target := range s.Targets {
		available[target.ID] = true
	}
	targetIDs := make([]string, 0, len(s.ExamSelectedTargetIDs))
	for targetID, selected := range s.ExamSelectedTargetIDs {
		targetID = strings.TrimSpace(targetID)
		if !selected || targetID == "" || (len(available) > 0 && !available[targetID]) {
			continue
		}
		targetIDs = append(targetIDs, targetID)
	}
	sort.Strings(targetIDs)
	return targetIDs
}

// ToggleExamTargetSelection 切换速查页中的一个组卷目标。
func (s *AppState) ToggleExamTargetSelection(targetID string) {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		s.ErrorBanner = "目标 ID 不能为空"
		return
	}
	if s.ExamSelectedTargetIDs == nil {
		s.ExamSelectedTargetIDs = map[string]bool{}
	}
	if s.ExamSelectedTargetIDs[targetID] {
		delete(s.ExamSelectedTargetIDs, targetID)
	} else {
		s.ExamSelectedTargetIDs[targetID] = true
	}
	s.ErrorBanner = ""
}

// SelectExamTargetsForCard 将速查卡对应的学习目标勾选进组卷范围。
func (s *AppState) SelectExamTargetsForCard(card memory.QuickRefCard) {
	card.KPID = strings.TrimSpace(card.KPID)
	if card.KPID == "" {
		s.ErrorBanner = "速查卡缺少知识点 ID，无法选择组卷目标"
		return
	}
	s.RefreshTargetsInternal()
	matches := make([]memory.LearningTarget, 0)
	collect := func(targets []memory.LearningTarget) {
		for _, target := range targets {
			if target.KPID != card.KPID {
				continue
			}
			if trimmed := strings.TrimSpace(card.SourceID); trimmed != "" && target.SourceID != trimmed {
				continue
			}
			if target.Status == memory.TargetArchived || target.Status == memory.TargetMerged {
				continue
			}
			matches = append(matches, target)
		}
	}
	collect(s.Targets)
	if len(matches) == 0 && s.harness != nil {
		if targets, err := s.harness.ListLearningTargets(memory.TargetFilter{
			KPID: card.KPID, SourceID: card.SourceID,
		}); err == nil {
			collect(currentTutorTargets(targets))
		}
	}
	if len(matches) == 0 {
		s.ErrorBanner = "该速查卡还没有可组卷的学习目标"
		return
	}
	if s.ExamSelectedTargetIDs == nil {
		s.ExamSelectedTargetIDs = map[string]bool{}
	}
	for _, target := range matches {
		s.ExamSelectedTargetIDs[target.ID] = true
	}
	s.ErrorBanner = ""
	s.StatusBanner = fmt.Sprintf("已勾选 %d 个目标用于组卷。", len(matches))
}

func (s *AppState) examSelectionSourceIDs(targetIDs []string) []string {
	seen := map[string]bool{}
	var sourceIDs []string
	for _, target := range s.Targets {
		for _, targetID := range targetIDs {
			if target.ID != targetID {
				continue
			}
			if sourceID := strings.TrimSpace(target.SourceID); sourceID != "" && !seen[sourceID] {
				seen[sourceID] = true
				sourceIDs = append(sourceIDs, sourceID)
			}
		}
	}
	if len(sourceIDs) == 0 {
		if sourceID := strings.TrimSpace(s.SelectedSourceID); sourceID != "" {
			sourceIDs = append(sourceIDs, sourceID)
		}
	}
	sort.Strings(sourceIDs)
	return sourceIDs
}

func examNaturalHasAny(text string, needles ...string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	for _, needle := range needles {
		if needle != "" && strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func examNaturalHasDurationCue(text string) bool {
	return examNaturalDurationCuePattern.MatchString(strings.TrimSpace(text))
}

var examNaturalDurationCuePattern = regexp.MustCompile(
	`(?i)(?:半小时|半个小时|小时|分钟|分|(?:^|[^A-Za-z])(?:hours?|hrs?|minutes?|mins?|h)(?:$|[^A-Za-z]))`,
)

func examNaturalHasKindCue(text string) bool {
	return examNaturalHasAny(text,
		"模拟", "mock", "正式考试", "专项", "盲区", "只练", "弄混", "错因", "错题")
}

func examNaturalHasHelpCue(text string) bool {
	return examNaturalHasAny(text,
		"不许提示", "不提示", "独立完成", "闭卷", "开卷", "可以提示", "允许求助")
}

// PlanExamFromQuickRefAsync 根据勾选目标或自然语言生成组卷计划预览。
func (s *AppState) PlanExamFromQuickRefAsync() {
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	s.RefreshTargetsInternal()
	targetIDs := s.selectedExamTargetIDsInternal()
	natural := strings.TrimSpace(s.ExamNaturalInput)
	if len(targetIDs) == 0 && natural == "" {
		s.ErrorBanner = "请先勾选组卷目标，或输入范围与时间要求"
		return
	}
	sourceIDs := s.examSelectionSourceIDs(targetIDs)
	if len(targetIDs) == 0 && len(sourceIDs) == 0 {
		sourceIDs = nil
	}
	kind := s.ExamKindInput
	if kind != memory.ActivityComprehensiveExam &&
		kind != memory.ActivityFocusedExam &&
		kind != memory.ActivityMockExam {
		kind = memory.ActivityComprehensiveExam
	}
	if kind == memory.ActivityComprehensiveExam && examNaturalHasKindCue(natural) {
		kind = ""
	}
	helpPolicy := s.ExamHelpPolicyInput
	if !memory.ValidHelpPolicy(helpPolicy) {
		helpPolicy = memory.HelpWarnBefore
	}
	if helpPolicy == memory.HelpWarnBefore && examNaturalHasHelpCue(natural) {
		helpPolicy = ""
	}
	timeLimitSec := 0
	if s.ExamTimeMinutes > 0 {
		timeLimitSec = s.ExamTimeMinutes * 60
	}
	if s.ExamTimeMinutes == 20 && examNaturalHasDurationCue(natural) {
		timeLimitSec = 0
	}
	subject := ""
	if s.ActiveSession != nil && strings.TrimSpace(s.ActiveSession.Subject) != "" {
		subject = strings.TrimSpace(s.ActiveSession.Subject)
	}
	snap := s.captureTutorContext()
	s.launchOp("正在生成组卷计划…", func(h *engine.Harness, ctx context.Context) {
		sessionID := ""
		sourceID := firstNonEmptyString(sourceIDs...)
		if sourceID != "" {
			var sessionErr error
			sessionID, sessionErr = s.ensureTutorSessionID(h, snap, sourceID)
			if sessionErr != nil {
				s.postFail("创建组卷会话失败", sessionErr)
				return
			}
		}
		plan, activity, planErr := h.PlanExam(ctx, pedagogy.ExamPlanRequest{
			SessionID:         sessionID,
			Subject:           subject,
			NaturalRequest:    natural,
			TargetIDs:         targetIDs,
			SourceIDs:         sourceIDs,
			Kind:              kind,
			TimeLimitSec:      timeLimitSec,
			HelpPolicy:        helpPolicy,
			RevealPolicy:      memory.RevealAfterSubmit,
			RequireBlindSolve: true,
		})
		if planErr != nil {
			s.postFail("生成组卷计划失败", planErr)
			return
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, false) {
				return
			}
			planCopy := plan
			s.PendingExamPlan = &planCopy
			s.PendingExamActivityID = activity.ID
			s.LatestExamDebrief = nil
			s.Traces = traces
			s.RefreshTargetsInternal()
			s.StatusBanner = fmt.Sprintf("组卷计划已生成：%d 题，预计 %d 分钟；确认后才会冻结开考。",
				plan.PlannedQuestionCount, plan.EstimatedMinutes)
		})
	})
}

// ConfirmAndFreezeExamAsync 确认计划并冻结整卷题位，随后进入整卷答题。
func (s *AppState) ConfirmAndFreezeExamAsync(maxItems int) {
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	activityID := strings.TrimSpace(s.PendingExamActivityID)
	if activityID == "" && s.PendingExamPlan != nil {
		activityID = strings.TrimSpace(s.PendingExamPlan.ActivityID)
	}
	if activityID == "" {
		s.ErrorBanner = "当前没有待确认的组卷计划"
		return
	}
	adjustments := pedagogy.ExamAdjustments{RequireBlindSolve: true}
	if maxItems > 0 {
		adjustments.QuestionCount = maxItems
	}
	snap := s.captureTutorContext()
	s.launchOp("正在冻结整卷…", func(h *engine.Harness, ctx context.Context) {
		activity, _, freezeErr := h.ConfirmAndFreezeExam(ctx, activityID, adjustments)
		if freezeErr != nil {
			s.postFail("冻结整卷失败", freezeErr)
			return
		}
		view, resumeErr := h.ResumeActivity(activity.ID)
		if resumeErr != nil {
			s.postFail("读取已冻结整卷失败", resumeErr)
			return
		}
		bundle, bundleErr := collectTutorActivityBundle(h, view)
		if bundleErr != nil {
			s.postFail("读取整卷工作台数据失败", bundleErr)
			return
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, false) {
				return
			}
			s.ActiveTab = TabWorkbench
			s.PendingExamPlan = nil
			s.PendingExamActivityID = ""
			s.LatestExamDebrief = nil
			s.ExamExportPreview = ""
			s.applyTutorActivityBundleInternal(
				bundle,
				"整卷已冻结",
				fmt.Sprintf("《%s》共 %d 题，已进入考试答题状态；交卷前仍可保存草稿、跳题和标记待追问。",
					activity.Title, len(bundle.View.Items)),
				"考试",
				"整卷已冻结：请独立完成，交卷后再查看讲评。",
			)
			s.TeachingMode = memory.ModeAssessment
			s.Traces = traces
		})
	})
}

// SelectExamItem 保存当前题草稿后切换到指定题位。
func (s *AppState) SelectExamItem(index int) {
	if s.ActiveActivity == nil || !isExamActivity(*s.ActiveActivity) {
		s.ErrorBanner = "当前没有可切换题位的整卷"
		return
	}
	if index < 0 || index >= len(s.ActiveItems) {
		s.ErrorBanner = "题位序号超出范围"
		return
	}
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	if current, ok := s.currentTutorItem(); ok &&
		(s.ActiveActivity.Lifecycle == memory.LifecyclePlanning ||
			s.ActiveActivity.Lifecycle == memory.LifecycleActive) &&
		current.DraftText != s.AnswerInput {
		if err := s.harness.SaveItemDraft(current.ID, s.AnswerInput, current.DraftRevision); err != nil {
			s.ErrorBanner = "切换题位前保存草稿失败：" + err.Error()
			return
		}
		s.updateActiveItemFromStoreInternal(current.ID)
	}
	if err := s.persistExamItemIndexInternal(index); err != nil {
		s.ErrorBanner = "保存题位失败：" + err.Error()
		return
	}
	item := s.ActiveItems[index]
	s.CurrentItemIndex = index
	s.CurrentHintLevel = s.displayedHintLevelForCurrentItemInternal()
	s.ActiveSnapshot = decodeTutorSnapshot(item)
	s.ActiveIntent = decodeTutorIntent(item)
	s.AnswerInput = item.DraftText
	if strings.TrimSpace(item.TargetID) != "" {
		s.SelectedTargetID = item.TargetID
	}
	if strings.TrimSpace(item.KPID) != "" {
		s.SelectedKPID = item.KPID
	}
	_ = s.refreshTutorRecordsInternal(s.SelectedTargetID, s.ActiveActivity.ID)
	s.DraftDirty = false
	s.PendingClarification = ""
	s.PendingHelpConfirm = false
	s.PendingHelpPrompt = ""
	s.PendingHelpQuestion = ""
	s.PendingHelpKind = ""
	s.PendingHelpLevel = 0
	s.SourceShieldUnlockedItemID = ""
	s.ErrorBanner = ""
	s.StatusBanner = fmt.Sprintf("已切换到第 %d/%d 题。", index+1, len(s.ActiveItems))
}

func (s *AppState) applyExamGradingStateInternal(
	activity memory.Activity,
	items []memory.ActivityItem,
	debrief pedagogy.ExamDebrief,
	gradingErr error,
) {
	if activity.ID == "" {
		activity = debrief.Activity
	}
	if activity.ID == "" {
		return
	}
	s.ActiveActivity = &activity
	if len(items) > 0 {
		s.ActiveItems = items
	}
	index := activity.CurrentItemIndex
	if persisted, ok := persistedExamItemIndex(activity, len(s.ActiveItems)); ok {
		index = persisted
	}
	if index < 0 || index >= len(s.ActiveItems) {
		index = 0
	}
	if activity.CurrentItemIndex > 0 && activity.CurrentItemIndex < len(s.ActiveItems) &&
		len(s.ActiveItems) > 0 && index == 0 {
		index = activity.CurrentItemIndex
	}
	s.CurrentItemIndex = index
	if index >= 0 && index < len(s.ActiveItems) {
		item := s.ActiveItems[index]
		s.ActiveSnapshot = decodeTutorSnapshot(item)
		s.ActiveIntent = decodeTutorIntent(item)
		s.AnswerInput = item.DraftText
	}
	debriefCopy := debrief
	s.LatestExamDebrief = &debriefCopy
	s.DraftDirty = false
	s.PendingHelpConfirm = false
	s.PendingHelpPrompt = ""
	s.PendingHelpQuestion = ""
	s.PendingHelpKind = ""
	s.PendingClarification = ""
	s.TutorResumeAvailable = !debrief.FullyGraded
	if debrief.FullyGraded {
		s.TutorResumeSummary = ""
	} else {
		s.TutorResumeSummary = fmt.Sprintf("继续完成《%s》的评分与讲评", activity.Title)
	}
	body := fmt.Sprintf("《%s》得分 %.2f / %.2f。", activity.Title, debrief.ScoreEarned, debrief.ScoreTotal)
	if strings.TrimSpace(debrief.HelpImpactSummary) != "" {
		body += "\n\n" + debrief.HelpImpactSummary
	}
	if strings.TrimSpace(debrief.TopBottleneck) != "" {
		body += "\n\n" + debrief.TopBottleneck
	}
	if gradingErr != nil {
		s.ErrorBanner = "部分题目评分暂未完成，可继续恢复批改。"
		s.StatusBanner = "交卷与作答已冻结，仍有题位待完成评分。"
		s.Messages = append(s.Messages, s.newMessage("system", "交卷已冻结", body, "待恢复评分"))
		return
	}
	s.ErrorBanner = ""
	s.TeachingMode = memory.ModeReview
	s.StatusBanner = "交卷与讲评已完成。"
	s.Messages = append(s.Messages, s.newMessage("verdict", "整卷讲评", body, "已批改"))
	s.refreshWeaknessesInternal()
	_ = s.refreshTutorRecordsInternal(s.SelectedTargetID, activity.ID)
	s.refreshRecommendationInternal("")
}

func (s *AppState) examGradingSnapshotInternal(activityID string) (memory.Activity, []memory.ActivityItem, error) {
	if s.harness == nil {
		return memory.Activity{}, nil, fmt.Errorf("Harness 尚未初始化")
	}
	activity, err := s.harness.GetActivity(activityID)
	if err != nil {
		return memory.Activity{}, nil, err
	}
	items, err := s.harness.ListActivityItems(activityID)
	if err != nil {
		return activity, nil, err
	}
	return activity, items, nil
}

// SubmitActiveExamAsync 冻结整卷并逐题批改，保留部分成功的讲评结果。
func (s *AppState) SubmitActiveExamAsync() {
	if s.ActiveActivity == nil || !isExamActivity(*s.ActiveActivity) {
		s.ErrorBanner = "当前没有可交卷的整卷"
		return
	}
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	activity := *s.ActiveActivity
	snap := s.captureTutorContext()
	currentItem, hasCurrent := s.currentTutorItem()
	currentDraft := s.AnswerInput
	s.launchOp("正在交卷并批改…", func(h *engine.Harness, ctx context.Context) {
		items, listErr := h.ListActivityItems(activity.ID)
		if listErr != nil {
			s.postFail("读取整卷题位失败", listErr)
			return
		}
		drafts := make(map[string]string, len(items))
		for _, item := range items {
			drafts[item.ID] = item.DraftText
		}
		if hasCurrent {
			refreshed, itemErr := h.Store().GetActivityItem(currentItem.ID)
			if itemErr != nil {
				s.postFail("读取当前题位失败", itemErr)
				return
			}
			if activity.Lifecycle == memory.LifecyclePlanning || activity.Lifecycle == memory.LifecycleActive {
				if refreshed.DraftText != currentDraft {
					if saveErr := h.SaveItemDraft(refreshed.ID, currentDraft, refreshed.DraftRevision); saveErr != nil {
						s.postFail("交卷前保存草稿失败", saveErr)
						return
					}
				}
			}
			drafts[currentItem.ID] = currentDraft
		}
		debrief, submitErr := h.SubmitExam(ctx, pedagogy.SubmitExamRequest{
			ActivityID: activity.ID,
			OpKey:      "desktop-exam:" + activity.ID + ":submit",
			Drafts:     drafts,
		})
		if submitErr != nil && debrief.ActivityID == "" && debrief.Activity.ID == "" {
			s.postFail("交卷失败", submitErr)
			return
		}
		loadedActivity, loadedItems, loadErr := s.examGradingSnapshotInternal(activity.ID)
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, true) {
				return
			}
			if loadErr != nil {
				loadedActivity = activity
			}
			s.applyExamGradingStateInternal(loadedActivity, loadedItems, debrief, submitErr)
			s.Traces = traces
		})
	})
}

// ResumeActiveExamGradingAsync 恢复待重试或未完成题位的评分，不重复创建提交。
func (s *AppState) ResumeActiveExamGradingAsync() {
	if s.ActiveActivity == nil || !isExamActivity(*s.ActiveActivity) {
		s.ErrorBanner = "当前没有可恢复评分的整卷"
		return
	}
	activity := *s.ActiveActivity
	if activity.Lifecycle == memory.LifecyclePlanning || activity.Lifecycle == memory.LifecycleActive {
		s.ErrorBanner = "整卷尚未交卷，无需恢复评分"
		return
	}
	snap := s.captureTutorContext()
	s.launchOp("正在继续未完成的整卷评分…", func(h *engine.Harness, ctx context.Context) {
		debrief, resumeErr := h.ResumeExamGrading(ctx, activity.ID)
		if resumeErr != nil && debrief.ActivityID == "" && debrief.Activity.ID == "" {
			s.postFail("恢复整卷评分失败", resumeErr)
			return
		}
		loadedActivity, loadedItems, loadErr := s.examGradingSnapshotInternal(activity.ID)
		if loadErr != nil && debrief.Activity.ID != "" {
			loadedActivity = debrief.Activity
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, true) {
				return
			}
			if loadErr != nil && loadedActivity.ID == "" {
				s.ErrorBanner = "恢复评分完成，但读取整卷状态失败：" + loadErr.Error()
				return
			}
			s.applyExamGradingStateInternal(loadedActivity, loadedItems, debrief, resumeErr)
			s.Traces = traces
		})
	})
}

func failedExamItemSelection(debrief pedagogy.ExamDebrief) (itemIDs, targetIDs []string) {
	if strings.TrimSpace(debrief.TopBottleneckItemID) != "" || strings.TrimSpace(debrief.TopBottleneckTargetID) != "" {
		if itemID := strings.TrimSpace(debrief.TopBottleneckItemID); itemID != "" {
			itemIDs = append(itemIDs, itemID)
		}
		if targetID := strings.TrimSpace(debrief.TopBottleneckTargetID); targetID != "" {
			targetIDs = append(targetIDs, targetID)
		}
		return itemIDs, targetIDs
	}
	for _, item := range debrief.Items {
		if item.Status == memory.ItemVoided || item.Status == memory.ItemSkipped {
			continue
		}
		if item.EarnedScore < item.MaxScore || item.PendingRetry || item.PendingReview ||
			(item.Independence != "" && item.Independence != memory.IndepIndependent) {
			itemIDs = append(itemIDs, item.ItemID)
			if strings.TrimSpace(item.TargetID) != "" {
				targetIDs = append(targetIDs, item.TargetID)
			}
			break
		}
	}
	return itemIDs, targetIDs
}

// StartTargetedFollowUpFromExamAsync 从讲评首屏瓶颈创建新的变题练习，原卷保持不动。
func (s *AppState) StartTargetedFollowUpFromExamAsync() {
	if s.ActiveActivity == nil || !isExamActivity(*s.ActiveActivity) {
		s.ErrorBanner = "当前没有可跟进的整卷讲评"
		return
	}
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	examActivity := *s.ActiveActivity
	var debrief pedagogy.ExamDebrief
	if s.LatestExamDebrief != nil && s.LatestExamDebrief.ActivityID == examActivity.ID {
		debrief = *s.LatestExamDebrief
	}
	snap := s.captureTutorContext()
	s.launchOp("正在生成针对失分的变题…", func(h *engine.Harness, ctx context.Context) {
		if debrief.ActivityID == "" {
			loaded, debriefErr := h.BuildExamDebrief(ctx, examActivity.ID)
			if debriefErr != nil {
				s.postFail("读取整卷讲评失败", debriefErr)
				return
			}
			debrief = loaded
		}
		itemIDs, targetIDs := failedExamItemSelection(debrief)
		if len(itemIDs) == 0 && len(targetIDs) == 0 {
			s.postFail("生成失分变题失败", fmt.Errorf("本卷讲评中没有可跟进的失分题位"))
			return
		}
		view, followErr := h.CreateTargetedFollowUpFromExam(ctx, examActivity.ID, pedagogy.ExamFollowUpOptions{
			SessionID:           examActivity.SessionID,
			Title:               "针对失分的变题",
			ItemIDs:             itemIDs,
			TargetIDs:           targetIDs,
			MaxItems:            1,
			AllowSkipDiagnostic: true,
			RequireBlindSolve:   true,
		})
		if followErr != nil {
			s.postFail("生成失分变题失败", followErr)
			return
		}
		bundle, bundleErr := collectTutorActivityBundle(h, view)
		if bundleErr != nil {
			s.postFail("读取失分变题失败", bundleErr)
			return
		}
		traces := h.RecentTraces(50)
		question := ""
		if view.CurrentSnapshot != nil {
			question = view.CurrentSnapshot.Question
		}
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, false) {
				return
			}
			s.ActiveTab = TabWorkbench
			s.LatestExamDebrief = nil
			s.applyTutorActivityBundleInternal(
				bundle,
				"针对失分的变题",
				question,
				"变题",
				"已从原卷瓶颈创建可追溯的变题练习；原卷成绩保持不变。",
			)
			s.TeachingMode = memory.ModePractice
			s.Traces = traces
		})
	})
}

// ExportActiveExamMarkdown 将当前整卷导出为空白卷或解析版 Markdown。
func (s *AppState) ExportActiveExamMarkdown(includeAnswers bool) {
	if s.ActiveActivity == nil || !isExamActivity(*s.ActiveActivity) {
		s.ErrorBanner = "当前没有可导出的整卷"
		return
	}
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	notesDir := strings.TrimSpace(s.Cfg.NotesDir)
	if notesDir == "" {
		s.ErrorBanner = "未配置本地笔记目录"
		return
	}
	activity := *s.ActiveActivity
	markdown, err := s.harness.ExportExamMarkdown(activity.ID, includeAnswers)
	if err != nil {
		s.ErrorBanner = "导出整卷失败：" + err.Error()
		return
	}
	exportDir := filepath.Join(notesDir, "exams")
	if err := os.MkdirAll(exportDir, 0o755); err != nil {
		s.ErrorBanner = "创建整卷导出目录失败：" + err.Error()
		return
	}
	suffix := "blank"
	if includeAnswers {
		suffix = "answers"
	}
	filename := activity.ID + "-" + suffix + ".md"
	outPath := filepath.Join(exportDir, filename)
	if err := os.WriteFile(outPath, []byte(markdown), 0o644); err != nil {
		s.ErrorBanner = "写入整卷 Markdown 失败：" + err.Error()
		return
	}
	s.ExamExportPreview = markdown
	s.Traces = s.harness.RecentTraces(50)
	s.ErrorBanner = ""
	s.StatusBanner = "已导出整卷：" + outPath
}
