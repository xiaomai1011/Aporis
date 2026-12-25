package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/knowledge"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
)

type tutorContextSnapshot struct {
	SourceID          string
	SessionID         string
	SessionSourceID   string
	TargetID          string
	ActivityID        string
	ActivityRevision  int
	ItemID            string
	ItemDraftRevision int
	ItemIndex         int
	Epoch             uint64
}

type tutorActivityBundle struct {
	View    pedagogy.ActivitySessionView
	Sources []memory.Source
	Source  memory.Source
	Chunks  []memory.Chunk
	KPs     []memory.KnowledgePoint
	Session memory.Session
	Targets []memory.LearningTarget
}

func (s *AppState) currentTutorItem() (memory.ActivityItem, bool) {
	if s.CurrentItemIndex < 0 || s.CurrentItemIndex >= len(s.ActiveItems) {
		return memory.ActivityItem{}, false
	}
	return s.ActiveItems[s.CurrentItemIndex], true
}

func (s *AppState) CurrentTutorItem() (memory.ActivityItem, bool) {
	return s.currentTutorItem()
}

func (s *AppState) activeActivityBelongsToCurrentSession() bool {
	if s.ActiveActivity == nil {
		return false
	}
	if s.ActiveSession != nil &&
		strings.TrimSpace(s.ActiveSession.ID) != "" &&
		strings.TrimSpace(s.ActiveActivity.SessionID) != "" {
		return strings.TrimSpace(s.ActiveActivity.SessionID) == strings.TrimSpace(s.ActiveSession.ID)
	}
	return true
}

func (s *AppState) IsAfterSubmitExamActive() bool {
	if !s.activeActivityBelongsToCurrentSession() || s.ActiveActivity == nil {
		return false
	}
	return isActiveAfterSubmitExam(*s.ActiveActivity)
}

func (s *AppState) SaveActiveExamDraftExplicit(draftText string) {
	if !s.activeActivityBelongsToCurrentSession() || s.ActiveActivity == nil {
		s.ErrorBanner = "当前活动不属于当前会话，无法保存草稿。"
		return
	}
	if s.ActiveActivity.Lifecycle != memory.LifecyclePlanning && s.ActiveActivity.Lifecycle != memory.LifecycleActive {
		s.ErrorBanner = "当前整卷已交卷或已评分，不能再修改草稿。"
		return
	}
	item, ok := s.currentTutorItem()
	if !ok || s.harness == nil {
		s.ErrorBanner = "当前没有可保存草稿的题目"
		return
	}
	latest, err := s.harness.Store().GetActivityItem(item.ID)
	if err != nil {
		s.ErrorBanner = "读取当前题目失败：" + err.Error()
		return
	}
	if err := s.harness.SaveItemDraft(latest.ID, draftText, latest.DraftRevision); err != nil {
		s.ErrorBanner = "保存草稿失败：" + err.Error()
		return
	}
	updated := s.updateActiveItemFromStoreInternal(latest.ID)
	s.AnswerInput = draftText
	s.DraftDirty = false
	s.ErrorBanner = ""
	if updated.ItemStatus == memory.ItemSkipped {
		s.StatusBanner = "当前题仍保持跳过状态；若要重新作答计分，请修改为新答案后再保存。"
	} else {
		s.StatusBanner = "草稿已保存；点击「交卷讲评」后统一判分。"
	}
}

func (s *AppState) SourceShieldedForActiveItem() bool {
	if !s.activeActivityBelongsToCurrentSession() || s.ActiveActivity == nil ||
		s.ActiveActivity.Lifecycle != memory.LifecycleActive ||
		s.ActiveActivity.HelpPolicy == memory.HelpAllow {
		return false
	}
	item, ok := s.currentTutorItem()
	if !ok || item.RevealState == memory.ItemRevealed ||
		item.ItemStatus == memory.ItemVoided {
		return false
	}
	return strings.TrimSpace(s.SourceShieldUnlockedItemID) != strings.TrimSpace(item.ID)
}

func (s *AppState) SourceShieldReason() string {
	if s.ActiveActivity != nil && s.ActiveActivity.HelpPolicy == memory.HelpNoHelpDuringExam {
		return "闭卷/正式考试期间已隐藏原课件与答案内容，交卷后自动恢复查看。"
	}
	return "独立作答保护中：已暂隐藏可能透题的原课件与档案内容，提交作答后自动恢复；若现在查看将记录为使用帮助并影响独立性。"
}

func (s *AppState) CanUnlockShieldedSource() bool {
	return s.SourceShieldedForActiveItem() && s.ActiveActivity != nil &&
		s.ActiveActivity.HelpPolicy != memory.HelpNoHelpDuringExam
}

func helpHintLevel(kind string) int {
	lower := strings.ToLower(strings.TrimSpace(kind))
	if !strings.HasPrefix(lower, "hint_l") {
		return 0
	}
	level, err := strconv.Atoi(strings.TrimPrefix(lower, "hint_l"))
	if err != nil || level < 1 || level > 3 {
		return 0
	}
	return level
}

func displayedHintLevelForItem(events []memory.HelpEvent, itemID string) int {
	itemID = strings.TrimSpace(itemID)
	level := 0
	for _, event := range events {
		if event.Stage != memory.HelpDisplayed {
			continue
		}
		if itemID != "" && strings.TrimSpace(event.ItemID) != itemID {
			continue
		}
		if parsed := helpHintLevel(event.HelpKind); parsed > level {
			level = parsed
		}
	}
	return level
}

func (s *AppState) displayedHintLevelForCurrentItemInternal() int {
	if s.harness == nil {
		return 0
	}
	item, ok := s.currentTutorItem()
	if !ok {
		return 0
	}
	events, err := s.harness.ListHelpEvents(memory.HelpEventFilter{
		ActivityID: item.ActivityID,
		ItemID:     item.ID,
		Stage:      memory.HelpDisplayed,
	})
	if err != nil {
		return 0
	}
	return displayedHintLevelForItem(events, item.ID)
}

func (s *AppState) captureTutorContext() tutorContextSnapshot {
	snap := tutorContextSnapshot{
		SourceID:  strings.TrimSpace(s.SelectedSourceID),
		TargetID:  strings.TrimSpace(s.SelectedTargetID),
		ItemIndex: s.CurrentItemIndex,
		Epoch:     s.tutorEpoch,
	}
	if s.ActiveSession != nil {
		snap.SessionID = strings.TrimSpace(s.ActiveSession.ID)
		snap.SessionSourceID = strings.TrimSpace(s.ActiveSession.SourceID)
	}
	if s.ActiveActivity != nil {
		snap.ActivityID = strings.TrimSpace(s.ActiveActivity.ID)
		snap.ActivityRevision = s.ActiveActivity.Revision
	}
	if item, ok := s.currentTutorItem(); ok {
		snap.ItemID = strings.TrimSpace(item.ID)
		snap.ItemDraftRevision = item.DraftRevision
	}
	if snap.SourceID == "" {
		snap.SourceID = snap.SessionSourceID
	}
	return snap
}

func (s *AppState) matchesTutorContext(snap tutorContextSnapshot, allowRevisionChange bool) bool {
	sourceID := strings.TrimSpace(s.SelectedSourceID)
	if sourceID == "" && s.ActiveSession != nil {
		sourceID = strings.TrimSpace(s.ActiveSession.SourceID)
	}
	if snap.SourceID != "" && sourceID != snap.SourceID {
		return false
	}
	if snap.Epoch != 0 && s.tutorEpoch != snap.Epoch {
		return false
	}
	if snap.SessionID != "" {
		currentSession := ""
		if s.ActiveSession != nil {
			currentSession = strings.TrimSpace(s.ActiveSession.ID)
		}
		if currentSession != snap.SessionID {
			return false
		}
	}
	if snap.TargetID != "" && strings.TrimSpace(s.SelectedTargetID) != snap.TargetID {
		return false
	}
	currentActivityID := ""
	currentActivityRevision := 0
	if s.ActiveActivity != nil {
		currentActivityID = strings.TrimSpace(s.ActiveActivity.ID)
		currentActivityRevision = s.ActiveActivity.Revision
	}
	if snap.ActivityID != "" {
		if currentActivityID != snap.ActivityID {
			return false
		}
		if !allowRevisionChange && currentActivityRevision != snap.ActivityRevision {
			return false
		}
	}
	if snap.ItemID != "" {
		item, ok := s.currentTutorItem()
		if !ok || strings.TrimSpace(item.ID) != snap.ItemID || s.CurrentItemIndex != snap.ItemIndex {
			return false
		}
		if !allowRevisionChange && item.DraftRevision != snap.ItemDraftRevision {
			return false
		}
	}
	return true
}

func (s *AppState) bumpTutorEpoch() {
	s.tutorEpoch++
}

func currentTutorTargets(targets []memory.LearningTarget) []memory.LearningTarget {
	out := make([]memory.LearningTarget, 0, len(targets))
	for _, target := range targets {
		if target.Status == memory.TargetArchived || target.Status == memory.TargetMerged {
			continue
		}
		out = append(out, target)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Chapter != out[j].Chapter {
			return out[i].Chapter < out[j].Chapter
		}
		if out[i].Title != out[j].Title {
			return out[i].Title < out[j].Title
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func tutorTargetExists(targets []memory.LearningTarget, targetID string) bool {
	for _, target := range targets {
		if target.ID == targetID {
			return true
		}
	}
	return false
}

func (s *AppState) clearTutorActivityInternal(clearRecords bool) {
	s.practiceOpen = false
	s.ActiveActivity = nil
	s.ActiveItems = nil
	s.CurrentItemIndex = 0
	s.ActiveSnapshot = nil
	s.ActiveIntent = nil
	s.AnswerInput = ""
	s.DraftDirty = false
	s.PendingHelpConfirm = false
	s.PendingHelpPrompt = ""
	s.PendingHelpQuestion = ""
	s.PendingHelpKind = ""
	s.PendingHelpLevel = 0
	s.SourceShieldUnlockedItemID = ""
	s.PendingClarification = ""
	s.TutorResumeAvailable = false
	s.TutorResumeSummary = ""
	if clearRecords {
		s.ActiveEvidence = nil
		s.ActiveHypotheses = nil
		s.ActiveAppeals = nil
		s.ActiveGroundingRecs = nil
		s.ShowHypothesisBar = false
	}
}

func (s *AppState) resetTutorStateInternal() {
	s.Targets = nil
	s.SelectedTargetID = ""
	s.clearTutorActivityInternal(true)
	s.LatestRecommendation = nil
	s.HypothesisCorrection = ""
	s.PendingExamPlan = nil
	s.PendingExamActivityID = ""
	s.LatestExamDebrief = nil
	s.ExamExportPreview = ""
	s.AppealItemID = ""
	s.AppealAttemptID = ""
	s.AppealReasonInput = ""
	s.AppealStatusNote = ""
	s.ExamSelectedTargetIDs = map[string]bool{}
	s.bumpTutorEpoch()
}

func decodeTutorSnapshot(item memory.ActivityItem) *pedagogy.FrozenItemSnapshot {
	raw := strings.TrimSpace(item.FrozenSnapshotJSON)
	if raw == "" || raw == "{}" {
		return nil
	}
	var snapshot pedagogy.FrozenItemSnapshot
	if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
		return nil
	}
	return &snapshot
}

func decodeTutorIntent(item memory.ActivityItem) *pedagogy.DiscriminativeIntent {
	raw := strings.TrimSpace(item.DiscriminativeIntentJSON)
	if raw == "" || raw == "{}" {
		return nil
	}
	var intent pedagogy.DiscriminativeIntent
	if err := json.Unmarshal([]byte(raw), &intent); err != nil {
		return nil
	}
	return &intent
}

func clarificationFromAttempt(attempt *memory.Attempt) string {
	if attempt == nil || attempt.GradingStatus != memory.GradingClarificationNeeded {
		return ""
	}
	var payload struct {
		Items []struct {
			UnclearPrompt string `json:"unclear_prompt"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(attempt.VerdictJSON), &payload); err != nil {
		return ""
	}
	parts := make([]string, 0, len(payload.Items))
	for _, item := range payload.Items {
		if prompt := strings.TrimSpace(item.UnclearPrompt); prompt != "" {
			parts = append(parts, prompt)
		}
	}
	return strings.Join(parts, " ")
}

func (s *AppState) applyActivityViewInternal(view pedagogy.ActivitySessionView) {
	activity := view.Activity
	if activity.ID == "" {
		activity.ID = view.ActivityID
	}
	items := append([]memory.ActivityItem(nil), view.Items...)
	index := view.CurrentItemIndex
	if index < 0 || index >= len(items) {
		index = 0
	}
	s.ActiveActivity = &activity
	s.ActiveItems = items
	s.CurrentItemIndex = index
	s.ActiveSnapshot = nil
	s.ActiveIntent = nil
	s.PendingHelpConfirm = false
	s.PendingHelpPrompt = ""
	s.PendingHelpQuestion = ""
	s.PendingHelpKind = ""
	s.PendingHelpLevel = 0
	s.SourceShieldUnlockedItemID = ""
	s.PendingClarification = ""
	currentItemID := ""
	if index < len(items) {
		item := items[index]
		currentItemID = item.ID
		s.ActiveSnapshot = decodeTutorSnapshot(item)
		s.ActiveIntent = decodeTutorIntent(item)
		if strings.TrimSpace(item.TargetID) != "" {
			s.SelectedTargetID = item.TargetID
		}
		draft := item.DraftText
		if draft == "" && view.CurrentAttempt != nil {
			draft = view.CurrentAttempt.RawAnswer
		}
		if view.CurrentItem != nil && view.CurrentItem.ID == item.ID && view.DraftText != "" {
			draft = view.DraftText
		}
		s.AnswerInput = draft
		if view.CurrentItem != nil && view.CurrentItem.ID == item.ID {
			s.PendingClarification = clarificationFromAttempt(view.CurrentAttempt)
		}
	}
	if view.CurrentSnapshot != nil {
		copySnapshot := *view.CurrentSnapshot
		s.ActiveSnapshot = &copySnapshot
	}
	if view.CurrentIntent != nil {
		copyIntent := *view.CurrentIntent
		s.ActiveIntent = &copyIntent
	}
	if memory.ValidTeachingMode(activity.Mode) {
		s.TeachingMode = activity.Mode
	}
	s.DraftDirty = false
	s.CurrentHintLevel = 0
	if currentItemID != "" {
		s.CurrentHintLevel = displayedHintLevelForItem(view.HelpEvents, currentItemID)
	}
	if activity.Lifecycle == memory.LifecyclePlanning || activity.Lifecycle == memory.LifecycleActive {
		s.ActiveCheckItems = nil
		s.ActiveLegacyKPID = ""
		s.PendingRetry = false
		s.RetryPassedSeqs = nil
	}
}

func (s *AppState) refreshTutorRecordsInternal(targetID, activityID string) error {
	if s.harness == nil {
		return nil
	}
	targetID = strings.TrimSpace(targetID)
	activityID = strings.TrimSpace(activityID)

	evidenceFilter := memory.EvidenceFilter{}
	if targetID != "" {
		evidenceFilter.TargetID = targetID
		evidenceFilter.OnlyCurrent = true
	} else {
		evidenceFilter.ActivityID = activityID
	}
	evidence, err := s.harness.ListTargetEvidence(evidenceFilter)
	if err != nil {
		return err
	}

	hypothesisFilter := memory.HypothesisFilter{}
	if targetID != "" {
		hypothesisFilter.TargetID = targetID
	} else {
		hypothesisFilter.ActivityID = activityID
	}
	hypotheses, err := s.harness.ListErrorHypotheses(hypothesisFilter)
	if err != nil {
		return err
	}

	appealFilter := memory.AppealFilter{ActivityID: activityID}
	if targetID != "" {
		appealFilter = memory.AppealFilter{}
	}
	appeals, err := s.harness.ListGradeAppeals(appealFilter)
	if err != nil {
		return err
	}
	if targetID != "" {
		filtered := make([]memory.GradeAppeal, 0, len(appeals))
		for _, appeal := range appeals {
			item, loadErr := s.harness.Store().GetActivityItem(appeal.ItemID)
			if loadErr == nil && item.TargetID == targetID {
				filtered = append(filtered, appeal)
			}
		}
		appeals = filtered
	}

	groundingFilter := memory.GroundingFilter{ActivityID: activityID}
	if targetID != "" {
		groundingFilter = memory.GroundingFilter{}
	}
	grounding, err := s.harness.ListGroundingRecords(groundingFilter)
	if err != nil {
		return err
	}
	if targetID != "" {
		filtered := make([]memory.GroundingRecord, 0, len(grounding))
		for _, record := range grounding {
			if strings.TrimSpace(record.ItemID) == "" {
				continue
			}
			item, loadErr := s.harness.Store().GetActivityItem(record.ItemID)
			if loadErr == nil && item.TargetID == targetID {
				filtered = append(filtered, record)
			}
		}
		grounding = filtered
	}

	s.ActiveEvidence = evidence
	s.ActiveHypotheses = hypotheses
	s.ActiveAppeals = appeals
	s.ActiveGroundingRecs = grounding
	s.ShowHypothesisBar = false
	if len(hypotheses) > 0 {
		latest := hypotheses[len(hypotheses)-1]
		s.HypothesisCorrection = latest.StudentCorrection
		for i := len(hypotheses) - 1; i >= 0; i-- {
			status := hypotheses[i].Status
			if status == memory.HypothesisProposed || status == memory.HypothesisUnknown {
				s.ShowHypothesisBar = true
				break
			}
		}
	} else {
		s.HypothesisCorrection = ""
	}
	return nil
}

// RefreshTargetsInternal 刷新当前资料的学习目标，并保留仍然有效的选中项。
func (s *AppState) RefreshTargetsInternal() {
	if s.harness == nil {
		return
	}
	sourceID := strings.TrimSpace(s.SelectedSourceID)
	if sourceID == "" && s.ActiveSession != nil {
		sourceID = strings.TrimSpace(s.ActiveSession.SourceID)
	}
	if sourceID == "" {
		s.Targets = nil
		s.SelectedTargetID = ""
		return
	}
	targets, err := s.harness.ListLearningTargets(memory.TargetFilter{SourceID: sourceID})
	if err != nil {
		s.ErrorBanner = "读取学习目标失败：" + err.Error()
		return
	}
	s.Targets = currentTutorTargets(targets)
	s.orderPDFTargets()
	if s.ExamSelectedTargetIDs == nil {
		s.ExamSelectedTargetIDs = map[string]bool{}
	}
	for targetID := range s.ExamSelectedTargetIDs {
		if !tutorTargetExists(s.Targets, targetID) {
			delete(s.ExamSelectedTargetIDs, targetID)
		}
	}
	if targetID := strings.TrimSpace(s.SelectedTargetID); targetID != "" && !tutorTargetExists(s.Targets, targetID) {
		s.SelectedTargetID = ""
	}
	if strings.TrimSpace(s.SelectedTargetID) == "" && len(s.Targets) > 0 {
		src, hasSrc := findSource(s.Sources, sourceID)
		frontChunks := s.pdfFrontMatterChunkIDs(sourceID)
		chosen := s.Targets[0].ID
		if hasSrc && src.SourceType == "pdf" && len(frontChunks) > 0 {
			for _, target := range s.Targets {
				if !s.isPDFFrontMatterTarget(src, target, frontChunks) {
					chosen = target.ID
					break
				}
			}
		}
		s.SelectedTargetID = chosen
	}
}

func (s *AppState) activityResumeInfo(activity memory.Activity, items []memory.ActivityItem) (bool, string) {
	resumable := activity.Lifecycle == memory.LifecyclePlanning ||
		activity.Lifecycle == memory.LifecycleActive ||
		activity.Lifecycle == memory.LifecycleSubmitted
	hasDraft := false
	hasPending := false
	for _, item := range items {
		if strings.TrimSpace(item.DraftText) != "" {
			hasDraft = true
		}
		if item.ItemStatus == memory.ItemPending && activity.Lifecycle == memory.LifecycleActive {
			hasPending = true
		}
		if strings.TrimSpace(item.FollowupNote) != "" && item.ItemStatus != memory.ItemSkipped {
			resumable = true
		}
	}
	if activity.Kind == memory.ActivityComprehensiveExam ||
		activity.Kind == memory.ActivityFocusedExam ||
		activity.Kind == memory.ActivityMockExam {
		index := activity.CurrentItemIndex
		if persisted, ok := persistedExamItemIndex(activity, len(items)); ok {
			index = persisted
		}
		if index < 0 || index >= len(items) {
			index = 0
		}
		position := 1
		if len(items) > 0 {
			position = index + 1
		}
		switch {
		case activity.Lifecycle == memory.LifecyclePlanning:
			return true, fmt.Sprintf("有一份组卷计划待确认：《%s》", activity.Title)
		case resumable:
			detail := fmt.Sprintf("第 %d/%d 题", position, len(items))
			if hasDraft {
				detail += "，已保存草稿"
			}
			return true, fmt.Sprintf("继续《%s》：%s", activity.Title, detail)
		case activity.Lifecycle == memory.LifecycleSubmitted:
			return true, fmt.Sprintf("继续完成《%s》的评分与讲评", activity.Title)
		case activity.Lifecycle == memory.LifecycleGraded || activity.Lifecycle == memory.LifecycleClosed:
			return false, fmt.Sprintf("最近完成的试卷：《%s》（%.1f/%.1f）",
				activity.Title, activity.ScoreEarned, activity.ScoreTotal)
		}
	}
	position := 1
	if len(items) > 0 {
		index := s.CurrentItemIndex
		if index < 0 || index >= len(items) {
			index = 0
		}
		position = index + 1
	}
	if resumable || hasPending || hasDraft {
		detail := fmt.Sprintf("第 %d/%d 题", position, len(items))
		if hasDraft {
			detail += "，已保存草稿"
		}
		return true, fmt.Sprintf("继续「%s」：%s", activity.Title, detail)
	}
	if activity.Lifecycle == memory.LifecycleGraded || activity.Lifecycle == memory.LifecycleClosed {
		return false, fmt.Sprintf("最近完成的练习：「%s」", activity.Title)
	}
	return false, ""
}

func decodePendingExamPlan(activity memory.Activity) *pedagogy.ExamPlan {
	if activity.Kind != memory.ActivityComprehensiveExam &&
		activity.Kind != memory.ActivityFocusedExam &&
		activity.Kind != memory.ActivityMockExam {
		return nil
	}
	if activity.Lifecycle != memory.LifecyclePlanning || strings.TrimSpace(activity.PlanJSON) == "" {
		return nil
	}
	var plan pedagogy.ExamPlan
	if err := json.Unmarshal([]byte(activity.PlanJSON), &plan); err != nil {
		return nil
	}
	return &plan
}

func applyPersistedExamIndexToView(view *pedagogy.ActivitySessionView) {
	if view == nil || !isExamActivity(view.Activity) {
		return
	}
	index, ok := persistedExamItemIndex(view.Activity, len(view.Items))
	if !ok {
		return
	}
	item := view.Items[index]
	view.CurrentItemIndex = index
	view.CurrentItem = &item
	view.CurrentSnapshot = decodeTutorSnapshot(item)
	view.CurrentIntent = decodeTutorIntent(item)
	view.DraftText = item.DraftText
	view.FollowupNote = item.FollowupNote
	view.FlaggedUnsure = item.FlaggedUnsure
	view.CurrentAttempt = nil
	for i := range view.PendingAttempts {
		if view.PendingAttempts[i].ID == item.ActiveAttemptID {
			copyAttempt := view.PendingAttempts[i]
			view.CurrentAttempt = &copyAttempt
			break
		}
	}
}

// RefreshTutorStateInternal 刷新当前资料的学习目标与最近活动恢复状态。
func (s *AppState) RefreshTutorStateInternal() {
	s.RefreshTargetsInternal()
	if s.harness == nil {
		return
	}
	sourceID := strings.TrimSpace(s.SelectedSourceID)
	if sourceID == "" && s.ActiveSession != nil {
		sourceID = strings.TrimSpace(s.ActiveSession.SourceID)
	}
	if sourceID == "" {
		s.clearTutorActivityInternal(true)
		return
	}
	activities, err := s.harness.ListActivities(memory.ActivityFilter{SourceID: sourceID})
	if err != nil {
		s.ErrorBanner = "读取学习活动失败：" + err.Error()
		return
	}
	var chosen *memory.Activity
	if s.ActiveSession != nil {
		hasLegacyQuestion := s.hasActiveLegacyQuestionInCurrentSession()
		for i := range activities {
			if activities[i].SessionID != s.ActiveSession.ID ||
				activities[i].Lifecycle == memory.LifecycleClosed {
				continue
			}
			if hasLegacyQuestion {
				if activities[i].Lifecycle != memory.LifecycleActive &&
					activities[i].Lifecycle != memory.LifecycleSubmitted {
					continue
				}
			}
			copyActivity := activities[i]
			chosen = &copyActivity
			break
		}
	} else {
		for i := range activities {
			if activities[i].Lifecycle == memory.LifecycleClosed {
				continue
			}
			copyActivity := activities[i]
			chosen = &copyActivity
			if strings.TrimSpace(copyActivity.SessionID) != "" {
				if session, loadErr := s.harness.Store().GetSession(copyActivity.SessionID); loadErr == nil {
					sc := session
					s.ActiveSession = &sc
					s.SourceSessions = s.listStudySessionsForSource(sc.SourceID)
				}
			}
			break
		}
	}
	if chosen == nil {
		s.clearTutorActivityInternal(true)
		_ = s.refreshTutorRecordsInternal(s.SelectedTargetID, "")
		return
	}
	items, err := s.harness.ListActivityItems(chosen.ID)
	if err != nil {
		s.ErrorBanner = "读取活动题位失败：" + err.Error()
		return
	}
	previousActivityID := ""
	if s.ActiveActivity != nil {
		previousActivityID = s.ActiveActivity.ID
	}
	activity := *chosen
	s.ActiveActivity = &activity
	if activity.Lifecycle == memory.LifecyclePlanning || activity.Lifecycle == memory.LifecycleActive {
		s.ActiveCheckItems = nil
		s.ActiveLegacyKPID = ""
		s.PendingRetry = false
		s.RetryPassedSeqs = nil
	}
	if previousActivityID != activity.ID {
		s.SourceShieldUnlockedItemID = ""
	}
	s.ActiveItems = items
	index := activity.CurrentItemIndex
	if persisted, ok := persistedExamItemIndex(activity, len(items)); ok {
		index = persisted
	}
	if index < 0 || index >= len(items) {
		index = 0
		for i := range items {
			if items[i].ItemStatus == memory.ItemPending {
				index = i
				break
			}
		}
	}
	s.CurrentItemIndex = index
	s.CurrentHintLevel = 0
	s.ActiveSnapshot = nil
	s.ActiveIntent = nil
	s.AnswerInput = ""
	s.DraftDirty = false
	s.PendingClarification = ""
	s.PendingHelpConfirm = false
	s.PendingHelpPrompt = ""
	s.PendingHelpQuestion = ""
	s.PendingHelpKind = ""
	s.PendingHelpLevel = 0
	if index < len(items) {
		s.CurrentHintLevel = s.displayedHintLevelForCurrentItemInternal()
		item := items[index]
		s.ActiveSnapshot = decodeTutorSnapshot(item)
		s.ActiveIntent = decodeTutorIntent(item)
		s.AnswerInput = item.DraftText
		if strings.TrimSpace(item.TargetID) != "" {
			s.SelectedTargetID = item.TargetID
			if item.KPID != "" {
				s.SelectedKPID = item.KPID
			}
		}
		if attempts, listErr := s.harness.ListAttemptsByItem(item.ID); listErr == nil && len(attempts) > 0 {
			latest := attempts[len(attempts)-1]
			if s.AnswerInput == "" &&
				(latest.GradingStatus == memory.GradingFailedRetryable ||
					latest.GradingStatus == memory.GradingIncompleteOutput ||
					latest.GradingStatus == memory.GradingClarificationNeeded) {
				s.AnswerInput = latest.RawAnswer
			}
			if latest.GradingStatus == memory.GradingClarificationNeeded {
				s.PendingClarification = clarificationFromAttempt(&latest)
			}
		}
	}
	if memory.ValidTeachingMode(activity.Mode) {
		s.TeachingMode = activity.Mode
	}
	if previousActivityID != "" && previousActivityID != activity.ID {
		s.bumpTutorEpoch()
	}
	s.TutorResumeAvailable, s.TutorResumeSummary = s.activityResumeInfo(activity, items)
	if plan := decodePendingExamPlan(activity); plan != nil {
		s.PendingExamPlan = plan
		s.PendingExamActivityID = activity.ID
	} else {
		s.PendingExamPlan = nil
		s.PendingExamActivityID = ""
	}
	if activity.Kind == memory.ActivityComprehensiveExam ||
		activity.Kind == memory.ActivityFocusedExam ||
		activity.Kind == memory.ActivityMockExam {
		if activity.Lifecycle == memory.LifecycleSubmitted ||
			activity.Lifecycle == memory.LifecycleGraded ||
			activity.Lifecycle == memory.LifecycleClosed {
			if debrief, debriefErr := s.harness.BuildExamDebrief(s.ctx, activity.ID); debriefErr == nil {
				s.LatestExamDebrief = &debrief
			}
		} else {
			s.LatestExamDebrief = nil
		}
	}
	targetID := s.SelectedTargetID
	if target, ok := s.wbSelectedTarget(); ok {
		s.locateTarget(target)
	}
	if err := s.refreshTutorRecordsInternal(targetID, activity.ID); err != nil {
		s.ErrorBanner = "读取学习记录失败：" + err.Error()
	}
}

// SelectTarget 选中一个学习目标，并定位到对应原文与四维记录。
func (s *AppState) SelectTarget(targetID string) {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" || s.harness == nil {
		s.ErrorBanner = "请选择有效的学习目标"
		return
	}
	target, err := s.harness.GetLearningTarget(targetID)
	if err != nil {
		s.ErrorBanner = "读取学习目标失败：" + err.Error()
		return
	}
	if s.SelectedTargetID != target.ID {
		s.FreeAskExcerpt = ""
		wbScrollChatToBottom()
	}
	s.SelectedTargetID = target.ID
	if target.SourceID == s.SelectedSourceID && target.KPID != "" && s.studying() {
		s.SelectedKPID = target.KPID
	}
	s.HypothesisCorrection = ""
	activityID := ""
	if s.ActiveActivity != nil {
		activityID = s.ActiveActivity.ID
	}
	if err := s.refreshTutorRecordsInternal(target.ID, activityID); err != nil {
		s.ErrorBanner = "读取目标记录失败：" + err.Error()
	}
	s.refreshRecommendationInternal("")
	s.locateTarget(target)
}

// Keep the open document in step with the question even if the student
// requested practice on a different topic or reopened an active exercise.
func (s *AppState) locateTarget(target memory.LearningTarget) {
	if target.SourceID != s.SelectedSourceID {
		return
	}
	if strings.TrimSpace(target.ChunkID) != "" {
		s.scrollToChunk(target.ChunkID)
	}
	if s.PDFFileAvailable {
		page := 0
		if target.OriginalQuestion != nil {
			page = target.OriginalQuestion.PageNo
		}
		if page <= 0 && target.ChunkID != "" {
			for _, ch := range s.Chunks {
				if ch.ID == target.ChunkID {
					page = ch.PageNo
					break
				}
			}
		}
		if page <= 0 && target.KPID != "" {
			if kp, ok := findKP(s.KnowledgePoints, target.KPID); ok {
				page = s.pdfPageForKP(kp)
			}
		}
		if page > 0 {
			s.JumpPDFPage(page)
		}
	}
}

// ExpandChapterTargetsAsync 按需展开长教材中的一个章节。
func (s *AppState) ExpandChapterTargetsAsync(sourceID, chapter string) {
	sourceID = strings.TrimSpace(sourceID)
	chapter = strings.TrimSpace(chapter)
	if sourceID == "" {
		sourceID = strings.TrimSpace(s.SelectedSourceID)
	}
	if sourceID == "" || chapter == "" {
		s.ErrorBanner = "展开章节目标需要资料与章节名称"
		return
	}
	snap := s.captureTutorContext()
	s.launchOp("正在展开章节学习目标…", func(h *engine.Harness, ctx context.Context) {
		targets, err := h.ExpandChapterTargets(ctx, sourceID, chapter, knowledge.TargetExpandOptions{})
		if err != nil {
			s.postFail("展开章节目标失败", err)
			return
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if s.SelectedSourceID != sourceID {
				return
			}
			if snap.SourceID == sourceID && s.tutorEpoch != snap.Epoch {
				return
			}
			s.RefreshTargetsInternal()
			s.Traces = traces
			s.StatusBanner = fmt.Sprintf("已展开「%s」的 %d 个学习目标，当前共 %d 个目标",
				chapter, len(targets), len(s.Targets))
			s.refreshRecommendationInternal("")
		})
	})
}

func collectTutorActivityBundle(h *engine.Harness, view pedagogy.ActivitySessionView) (tutorActivityBundle, error) {
	bundle := tutorActivityBundle{View: view}
	sources, err := h.ListSources("")
	if err != nil {
		return bundle, err
	}
	bundle.Sources = sources
	sourceID := strings.TrimSpace(view.Activity.SourceID)
	source, err := h.Store().GetSource(sourceID)
	if err != nil {
		if found, ok := findSource(sources, sourceID); ok {
			source = found
		} else {
			return bundle, err
		}
	}
	bundle.Source = source
	chunks, err := h.ListChunks(sourceID)
	if err != nil {
		return bundle, err
	}
	bundle.Chunks = chunks
	kps, err := h.ListKnowledgePoints(memory.KPFilter{SourceID: sourceID})
	if err != nil {
		return bundle, err
	}
	bundle.KPs = kps
	session, err := h.Store().GetSession(view.SessionID)
	if err != nil {
		return bundle, err
	}
	bundle.Session = session
	targets, err := h.ListLearningTargets(memory.TargetFilter{SourceID: sourceID})
	if err != nil {
		return bundle, err
	}
	bundle.Targets = currentTutorTargets(targets)
	return bundle, nil
}

func (s *AppState) applyTutorActivityBundleInternal(
	bundle tutorActivityBundle,
	title, body, badge, status string,
) {
	view := bundle.View
	previousSource := strings.TrimSpace(s.SelectedSourceID)
	previousSession := ""
	if s.ActiveSession != nil {
		previousSession = strings.TrimSpace(s.ActiveSession.ID)
	}
	sourceChanged := previousSource != bundle.Source.ID
	sessionChanged := previousSession != bundle.Session.ID
	if sessionChanged {
		s.saveCurrentSessionMessages()
	}

	s.Sources = bundle.Sources
	s.SelectedSourceID = bundle.Source.ID
	s.Chunks = bundle.Chunks
	s.KnowledgePoints = bundle.KPs
	sc := bundle.Session
	s.ActiveSession = &sc
	s.SourceSessions = s.listStudySessionsForSource(bundle.Source.ID)
	if sessionChanged {
		if msgs, legacy := s.restoreSessionMessages(bundle.Session.ID); msgs != nil {
			s.Messages = msgs
			s.applyRestoredLegacyStateInternal(legacy)
		} else {
			s.Messages = nil
			s.applyRestoredLegacyStateInternal(restoredLegacySessionState{})
		}
	}
	s.Targets = append([]memory.LearningTarget(nil), bundle.Targets...)
	s.orderPDFTargets()
	s.SelectedKPID = ""
	if view.CurrentItem != nil {
		s.SelectedKPID = view.CurrentItem.KPID
	} else if len(view.Items) > 0 {
		s.SelectedKPID = view.Items[0].KPID
	}
	if s.SelectedKPID == "" && len(bundle.KPs) > 0 {
		s.SelectedKPID = bundle.KPs[0].ID
	}
	if sourceChanged {
		s.rebuildSourceEditor(bundle.Source, bundle.Chunks, s.sourceImages[bundle.Source.ID])
		if bundle.Source.SourceType == ingest.TypePDF {
			s.PDFViewMode = "pdf"
			s.loadPDFPreview(bundle.Source, 1)
		} else {
			s.PDFFileAvailable = false
		}
	}
	s.StreamingText = ""
	s.FreeAskExcerpt = ""
	s.FreeAskQuestion = ""
	s.applyActivityViewInternal(view)
	if s.SelectedTargetID == "" || !tutorTargetExists(s.Targets, s.SelectedTargetID) {
		if item, ok := s.currentTutorItem(); ok && tutorTargetExists(s.Targets, item.TargetID) {
			s.SelectedTargetID = item.TargetID
		} else if len(s.Targets) > 0 {
			s.SelectedTargetID = s.Targets[0].ID
		}
	}
	s.TutorResumeAvailable = false
	s.TutorResumeSummary = ""
	s.PendingExamPlan = nil
	s.PendingExamActivityID = ""
	s.bumpTutorEpoch()
	if strings.TrimSpace(title) != "" {
		s.Messages = append(s.Messages, s.newMessage("tutor", title, body, badge))
	}
	if err := s.refreshTutorRecordsInternal(s.SelectedTargetID, view.ActivityID); err != nil {
		s.ErrorBanner = "读取学习记录失败：" + err.Error()
	}
	if strings.TrimSpace(status) != "" {
		s.StatusBanner = status
	}
	s.refreshWeaknessesInternal()
}

func (s *AppState) ensureTutorSessionID(h *engine.Harness, snap tutorContextSnapshot, sourceID string) (string, error) {
	if snap.SessionID != "" && (snap.SessionSourceID == "" || snap.SessionSourceID == sourceID) {
		return snap.SessionID, nil
	}
	session, err := h.StartStudySession(sourceID, "")
	if err != nil {
		return "", err
	}
	return session.ID, nil
}

func formatExplainBody(result pedagogy.ExplainTargetResult) string {
	var b strings.Builder
	if canDo := strings.TrimSpace(result.CanDo); canDo != "" {
		b.WriteString("**学完能做什么**\n\n")
		b.WriteString(canDo)
		b.WriteString("\n\n")
	}
	if explanation := strings.TrimSpace(result.Explanation); explanation != "" {
		b.WriteString("**讲解**\n\n")
		b.WriteString(explanation)
		b.WriteString("\n\n")
	}
	if example := strings.TrimSpace(result.Example); example != "" {
		b.WriteString("**短例**\n\n")
		b.WriteString(example)
		b.WriteString("\n\n")
	}
	if prompt := strings.TrimSpace(result.FollowupPrompt); prompt != "" {
		b.WriteString(prompt)
	}
	return strings.TrimSpace(b.String())
}

// ExplainSelectedTargetAsync 触发先学后练讲解，短例不得照抄资料原题。
func (s *AppState) ExplainSelectedTargetAsync(directTell bool) {
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	s.RefreshTargetsInternal()
	targetID := strings.TrimSpace(s.SelectedTargetID)
	if targetID == "" && len(s.Targets) > 0 {
		targetID = s.Targets[0].ID
	}
	if targetID == "" {
		s.ErrorBanner = "请先导入资料并选择学习目标"
		return
	}
	snap := s.captureTutorContext()
	target, err := s.harness.GetLearningTarget(targetID)
	if err != nil {
		s.ErrorBanner = "读取学习目标失败：" + err.Error()
		return
	}
	study := s.studying()
	history := s.studyHistory(target)
	if !study {
		history = nil
	}
	s.launchOp("正在讲解学习目标…", func(h *engine.Harness, ctx context.Context) {
		sessionID, sessionErr := s.ensureTutorSessionID(h, snap, target.SourceID)
		if sessionErr != nil {
			s.postFail("创建学习会话失败", sessionErr)
			return
		}
		result, explainErr := h.ExplainTarget(ctx, pedagogy.ExplainTargetRequest{
			SessionID:       sessionID,
			TargetID:        target.ID,
			SourceID:        target.SourceID,
			DirectTell:      directTell,
			History:         history,
			EnableWebSearch: false,
		})
		if explainErr != nil {
			s.postFail("生成讲解失败", explainErr)
			return
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, true) {
				return
			}
			if s.ActiveSession == nil || s.ActiveSession.ID != sessionID {
				if session, loadErr := h.Store().GetSession(sessionID); loadErr == nil {
					sc := session
					s.ActiveSession = &sc
					s.SourceSessions = s.listStudySessionsForSource(target.SourceID)
				}
			}
			s.TeachingMode = memory.ModeExplain
			s.PendingHelpConfirm = false
			s.PendingHelpPrompt = ""
			s.PendingHelpQuestion = ""
			s.PendingHelpKind = ""
			title := "先学后练"
			if directTell {
				title = "直接讲解"
			}
			if study {
				s.recordStudy(sessionID, memory.StudyTurn{
					TargetID: target.ID, Version: target.SemanticVersion, Reply: formatExplainBody(result), Title: title, Badge: "讲解",
					Note: memory.StudyNote{Explanation: result.Explanation},
				})
			} else {
				s.Messages = append(s.Messages, s.newMessage("tutor", title, formatExplainBody(result), "讲解"))
			}
			s.Traces = traces
			if err := s.refreshTutorRecordsInternal(target.ID, ""); err != nil {
				s.ErrorBanner = "读取目标记录失败：" + err.Error()
			}
			if study {
				wbComposerMode = "auto"
			}
			s.StatusBanner = "讲解已完成，可以接着问。"
		})
	})
}

func (s *AppState) startSingleActivityAsync(
	req pedagogy.StartSingleActivityRequest,
	messageTitle, badge, runningLabel, readyStatus string,
	position practicePosition,
) {
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	s.RefreshTargetsInternal()
	if strings.TrimSpace(req.TargetID) == "" {
		req.TargetID = strings.TrimSpace(s.SelectedTargetID)
	}
	if strings.TrimSpace(req.TargetID) == "" && len(s.Targets) > 0 {
		req.TargetID = s.Targets[0].ID
	}
	if strings.TrimSpace(req.TargetID) == "" {
		s.ErrorBanner = "请先选择学习目标"
		return
	}
	target, err := s.harness.GetLearningTarget(req.TargetID)
	if err != nil {
		s.ErrorBanner = "读取学习目标失败：" + err.Error()
		return
	}
	req.TargetID = target.ID
	req.KPID = target.KPID
	req.SourceID = target.SourceID
	snap := s.captureTutorContext()
	if strings.TrimSpace(req.SessionID) == "" {
		if snap.SessionID != "" && (snap.SessionSourceID == "" || snap.SessionSourceID == target.SourceID) {
			req.SessionID = snap.SessionID
		}
	}
	s.launchOp(runningLabel, func(h *engine.Harness, ctx context.Context) {
		view, startErr := h.StartSingleActivity(ctx, req)
		if startErr != nil {
			s.postFail("生成学习活动失败", startErr)
			return
		}
		bundle, bundleErr := collectTutorActivityBundle(h, view)
		if bundleErr != nil {
			s.postFail("读取学习活动失败", bundleErr)
			return
		}
		traces := h.RecentTraces(50)
		question := ""
		if view.CurrentSnapshot != nil {
			question = view.CurrentSnapshot.Question
		}
		if question == "" && view.CurrentItem != nil {
			if snapshot := decodeTutorSnapshot(*view.CurrentItem); snapshot != nil {
				question = snapshot.Question
			}
		}
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, false) {
				return
			}
			s.ActiveTab = TabWorkbench
			s.applyTutorActivityBundleInternal(bundle, messageTitle, question, badge, readyStatus)
			if target, ok := s.wbSelectedTarget(); ok {
				s.locateTarget(target)
			}
			position.activity = bundle.View.ActivityID
			s.practiceReturn = position
			wbComposerMode = "auto"
			s.Traces = traces
		})
	})
}

// StartSingleDiagnosticAsync 跳过讲解直接进行单点摸底。
func (s *AppState) StartSingleDiagnosticAsync(preferOriginal bool) {
	s.startSingleActivityAsync(pedagogy.StartSingleActivityRequest{
		Kind:              memory.ActivitySingleDiagnostic,
		Mode:              memory.ModeAssessment,
		Title:             "单点摸底",
		PreferOriginal:    preferOriginal,
		RequireBlindSolve: true,
	}, "单点摸底题", "摸底", "正在准备单点摸底…", "单点摸底已就绪：请先独立作答。", practicePosition{})
}

// StartSinglePracticeAsync 发起随堂练习，可基于当前错因假设生成辨别力变题。
func (s *AppState) StartSinglePracticeAsync(withVariant bool) {
	s.startPracticeForTarget("", withVariant, practicePosition{})
}

func (s *AppState) startPracticeForTarget(target string, withVariant bool, pos practicePosition) {
	hypothesisID := ""
	parentItemID := ""
	parentAttemptID := ""
	if withVariant {
		for i := len(s.ActiveHypotheses) - 1; i >= 0; i-- {
			hypothesis := s.ActiveHypotheses[i]
			if hypothesis.Status == memory.HypothesisRefuted || hypothesis.Status == memory.HypothesisWithdrawn {
				continue
			}
			hypothesisID = hypothesis.ID
			parentItemID = hypothesis.ItemID
			parentAttemptID = hypothesis.SourceAttemptID
			break
		}
	}
	req := pedagogy.StartSingleActivityRequest{
		TargetID:          target,
		LearnerRequest:    pos.request,
		Kind:              memory.ActivitySinglePractice,
		Mode:              memory.ModePractice,
		Title:             "随堂练习",
		ParentItemID:      parentItemID,
		ParentAttemptID:   parentAttemptID,
		HypothesisID:      hypothesisID,
		RequireBlindSolve: true,
	}
	if hypothesisID != "" {
		req.ChangeKind = "discrimination"
		req.SkipDiagnosticProbe = true
	}
	s.startSingleActivityAsync(req, "随堂练习题", "练习", "正在生成随堂练习…", "随堂练习已就绪：请独立完成。", pos)
}

func (s *AppState) runTargetRetestUnifiedWorker(
	h *engine.Harness,
	ctx context.Context,
	weaknessID string,
	snap tutorContextSnapshot,
) {
	weakness, err := h.Store().GetWeakness(weaknessID)
	if err != nil {
		s.postFail("开启专项复测失败", err)
		return
	}
	sessionID := ""
	if snap.SessionID != "" && snap.SessionSourceID == weakness.SourceID && snap.SourceID == weakness.SourceID {
		sessionID = snap.SessionID
	}
	view, err := h.StartTargetRetest(ctx, pedagogy.StartTargetRetestRequest{
		SessionID:             sessionID,
		WeaknessID:            weakness.ID,
		RetestWeaknessID:      weakness.ID,
		RetestBindingToken:    weakness.RetestBindingToken,
		TargetSemanticVersion: weakness.TargetSemanticVersion,
		HypothesisID:          weakness.HypothesisID,
		ParentAttemptID:       weakness.SourceAttemptID,
		RequireBlindSolve:     true,
		SkipDiagnosticProbe:   true,
	})
	if err != nil {
		s.postFail("开启专项复测失败", err)
		return
	}
	bundle, err := collectTutorActivityBundle(h, view)
	if err != nil {
		s.postFail("读取复测活动失败", err)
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
		s.applyTutorActivityBundleInternal(
			bundle,
			"目标复测",
			question,
			"复测",
			"统一目标复测已就绪：请在不看提示的情况下独立作答。",
		)
		s.Traces = traces
		s.StatusBanner = "统一目标复测已就绪：独立通过后只关闭对应盲区。"
	})
}

func (s *AppState) runLegacyWeaknessRetestWorker(
	h *engine.Harness,
	ctx context.Context,
	weaknessID string,
) {
	sess, err := h.StartWeaknessRetest(ctx, weaknessID)
	if err != nil {
		s.postFail("开启专项复测失败", err)
		return
	}
	sourceID := sess.SourceID
	kpID := sess.TargetKPID
	sources, _ := h.ListSources("")
	source, _ := h.Store().GetSource(sourceID)
	if src, ok := findSource(sources, sourceID); ok {
		source = src
	}
	chunks, _ := h.ListChunks(sourceID)
	kps, _ := h.ListKnowledgePoints(memory.KPFilter{SourceID: sourceID})
	sc := sess
	s.postUI(func() {
		s.ActiveTab = TabWorkbench
		s.Sources = sources
		s.SelectedSourceID = sourceID
		s.Chunks = chunks
		s.KnowledgePoints = kps
		s.ActiveSession = &sc
		s.SelectedKPID = kpID
		s.CurrentHintLevel = 0
		s.AnswerInput = ""
		s.StreamingText = ""
		s.PendingRetry = false
		s.RetryPassedSeqs = nil
		s.ActiveCheckItems = nil
		s.ActiveLegacyKPID = ""
		s.FreeAskExcerpt = ""
		s.FreeAskQuestion = ""
		s.rebuildSourceEditor(source, chunks, s.sourceImages[sourceID])
		if source.SourceType == ingest.TypePDF {
			s.PDFViewMode = "pdf"
			s.loadPDFPreview(source, 1)
		} else {
			s.PDFFileAvailable = false
		}
		if kp, ok := findKP(kps, kpID); ok {
			s.scrollToChunk(kp.ChunkID)
			if s.PDFFileAvailable {
				s.JumpPDFPage(s.pdfPageForKP(kp))
			}
		}
		s.Messages = append(s.Messages, s.newMessage("system", "专项复测",
			"已开启专项复测："+sess.Title, "复测"))
		s.StatusBanner = "已开启专项复测，正在生成考察题…"
	})

	res, err := h.AskQuestion(ctx, pedagogy.AskQuestionRequest{
		SessionID: sess.ID,
		KPID:      kpID,
		OnChunk: func(chunk llm.StreamChunk) error {
			if chunk.Delta != "" {
				delta := chunk.Delta
				s.postUI(func() { s.StreamingText += delta })
			}
			return nil
		},
	})
	if err != nil {
		s.postFail("生成复测题失败", err)
		return
	}
	traces := h.RecentTraces(50)
	s.postFinish(func() {
		s.StreamingText = ""
		s.ActiveCheckItems = append([]pedagogy.QuestionCheckItem(nil), res.CheckItems...)
		s.ActiveLegacyKPID = kpID
		s.PendingRetry = false
		s.RetryPassedSeqs = nil
		s.Messages = append(s.Messages, s.newMessage("tutor", "专项复测题", res.Question, "复测"))
		s.Traces = traces
		s.StatusBanner = "专项复测已就绪：请在不看提示的情况下独立作答。"
		s.RefreshTargetsInternal()
	})
}

func (s *AppState) startWeaknessRetestAsync(weaknessID string) {
	weaknessID = strings.TrimSpace(weaknessID)
	if weaknessID == "" {
		s.ErrorBanner = "盲区 ID 不能为空"
		return
	}
	snap := s.captureTutorContext()
	s.PendingRetry = false
	s.RetryPassedSeqs = nil
	s.ActiveCheckItems = nil
	s.ActiveLegacyKPID = ""
	s.launchOp("正在开启专项复测…", func(h *engine.Harness, ctx context.Context) {
		weakness, err := h.Store().GetWeakness(weaknessID)
		if err != nil {
			s.postFail("开启专项复测失败", err)
			return
		}
		if strings.TrimSpace(weakness.TargetID) != "" {
			s.runTargetRetestUnifiedWorker(h, ctx, weaknessID, snap)
			return
		}
		s.runLegacyWeaknessRetestWorker(h, ctx, weaknessID)
	})
}

// StartTargetRetestUnifiedAsync 是工作台、盲区中心与整卷讲评共用的绑定目标复测入口。
func (s *AppState) StartTargetRetestUnifiedAsync(weaknessID string) {
	weaknessID = strings.TrimSpace(weaknessID)
	if weaknessID == "" {
		s.ErrorBanner = "盲区 ID 不能为空"
		return
	}
	snap := s.captureTutorContext()
	s.launchOp("正在开启统一目标复测…", func(h *engine.Harness, ctx context.Context) {
		s.runTargetRetestUnifiedWorker(h, ctx, weaknessID, snap)
	})
}

func (s *AppState) replaceActiveItemInternal(item memory.ActivityItem) {
	if s.ActiveActivity == nil || item.ActivityID != s.ActiveActivity.ID {
		return
	}
	for i := range s.ActiveItems {
		if s.ActiveItems[i].ID == item.ID {
			s.ActiveItems[i] = item
			if i == s.CurrentItemIndex {
				s.ActiveSnapshot = decodeTutorSnapshot(item)
				s.ActiveIntent = decodeTutorIntent(item)
			}
			return
		}
	}
}

func (s *AppState) updateActiveItemFromStoreInternal(itemID string) memory.ActivityItem {
	if s.harness == nil {
		return memory.ActivityItem{}
	}
	item, err := s.harness.Store().GetActivityItem(strings.TrimSpace(itemID))
	if err != nil {
		return memory.ActivityItem{}
	}
	s.replaceActiveItemInternal(item)
	return item
}

// SaveActiveItemDraft 即时保存当前题草稿，不触碰冻结快照。
func (s *AppState) SaveActiveItemDraft(draftText string) {
	if !s.activeActivityBelongsToCurrentSession() || s.ActiveActivity == nil {
		s.AnswerInput = draftText
		return
	}
	if s.ActiveActivity.Lifecycle == memory.LifecycleSubmitted ||
		s.ActiveActivity.Lifecycle == memory.LifecycleGraded ||
		s.ActiveActivity.Lifecycle == memory.LifecycleClosed {
		s.AnswerInput = draftText
		return
	}
	item, ok := s.currentTutorItem()
	if !ok || s.harness == nil {
		s.ErrorBanner = "当前没有可保存草稿的题目"
		return
	}
	s.AnswerInput = draftText
	s.DraftDirty = true
	latest, err := s.harness.Store().GetActivityItem(item.ID)
	if err != nil {
		s.ErrorBanner = "读取当前题目失败：" + err.Error()
		return
	}
	if err := s.harness.SaveItemDraft(latest.ID, draftText, latest.DraftRevision); err != nil {
		s.ErrorBanner = "保存草稿失败：" + err.Error()
		return
	}
	s.updateActiveItemFromStoreInternal(latest.ID)
	s.AnswerInput = draftText
	s.DraftDirty = false
	s.ErrorBanner = ""
	s.StatusBanner = "草稿已保存。"
}

func stableTutorOpKey(itemID string, kind memory.AttemptKind, rawAnswer string) string {
	sum := sha256.Sum256([]byte(rawAnswer + "\x00" + string(kind) + "\x00" + itemID))
	return fmt.Sprintf("tutor:%s:%s:%s", itemID, kind, hex.EncodeToString(sum[:8]))
}

func tutorAttemptPlan(itemID, rawAnswer string, attempts []memory.Attempt) (memory.AttemptKind, string, string) {
	kind := memory.AttemptInitial
	opKey := stableTutorOpKey(itemID, kind, rawAnswer)
	if len(attempts) == 0 {
		return kind, opKey, ""
	}
	latest := attempts[len(attempts)-1]
	sameAnswer := latest.RawAnswer == rawAnswer
	switch latest.GradingStatus {
	case memory.GradingFrozenPending, memory.GradingFailedRetryable, memory.GradingIncompleteOutput:
		if sameAnswer {
			kind = latest.Kind
			if strings.TrimSpace(latest.OpKey) != "" {
				opKey = latest.OpKey
			}
		} else {
			kind = memory.AttemptRevision
			opKey = stableTutorOpKey(itemID, kind, rawAnswer)
		}
		return kind, opKey, latest.ID
	case memory.GradingClarificationNeeded:
		if sameAnswer {
			kind = memory.AttemptCorrection
		} else {
			kind = memory.AttemptRevision
		}
		return kind, stableTutorOpKey(itemID, kind, rawAnswer), latest.ID
	case memory.GradingGraded:
		if sameAnswer {
			kind = latest.Kind
			if strings.TrimSpace(latest.OpKey) != "" {
				opKey = latest.OpKey
			}
			return kind, opKey, latest.ID
		}
		var verdict struct {
			Passed bool `json:"passed"`
		}
		_ = json.Unmarshal([]byte(latest.VerdictJSON), &verdict)
		if verdict.Passed {
			kind = memory.AttemptRevision
		} else {
			kind = memory.AttemptRetry
		}
		return kind, stableTutorOpKey(itemID, kind, rawAnswer), latest.ID
	default:
		return kind, opKey, latest.ID
	}
}

func tutorIndependenceLabel(value memory.IndependenceKind) string {
	switch value {
	case memory.IndepIndependent:
		return "独立完成"
	case memory.IndepAssisted:
		return "本次使用了已展示的帮助"
	case memory.IndepGuessUnverified:
		return "本次答对但属于未核实猜测"
	case memory.IndepRetry:
		return "本次为补答或订正"
	case memory.IndepAppealOverturned:
		return "本次结果来自正式复核改判"
	default:
		return ""
	}
}

func formatTutorAttemptBody(result pedagogy.SubmitItemAttemptResult) string {
	var b strings.Builder
	if result.MaxScore > 0 {
		fmt.Fprintf(&b, "**得分**：%.2f / %.2f\n\n", result.EarnedScore, result.MaxScore)
	}
	if strings.TrimSpace(result.Feedback) != "" {
		b.WriteString(result.Feedback)
		b.WriteString("\n\n")
	}
	if label := tutorIndependenceLabel(result.Independence); label != "" {
		b.WriteString("**独立性**：" + label + "\n")
	}
	if result.WeaknessClosed {
		b.WriteString("\n本次独立通过已关闭对应盲区。")
	} else if result.Weakness != nil {
		b.WriteString("\n本次结果已记入学习证据与后续复习范围。")
	}
	return strings.TrimSpace(b.String())
}

// SubmitActiveItemAttemptAsync 幂等提交当前题作答，自动处理首答、补答、修订与澄清恢复。
func (s *AppState) SubmitActiveItemAttemptAsync(answer string) {
	if !s.activeActivityBelongsToCurrentSession() {
		s.ErrorBanner = "当前活动不属于当前会话，无法提交作答。"
		return
	}
	activity := s.ActiveActivity
	item, ok := s.currentTutorItem()
	if !ok || activity == nil || s.harness == nil {
		s.ErrorBanner = "当前没有可提交的题目"
		return
	}
	if s.IsAfterSubmitExamActive() {
		s.SaveActiveExamDraftExplicit(answer)
		return
	}
	snap := s.captureTutorContext()
	s.AnswerInput = answer
	s.DraftDirty = answer != item.DraftText
	wbScrollChatToBottom()
	s.launchOp("正在提交作答并评分…", func(h *engine.Harness, ctx context.Context) {
		currentItem, err := h.Store().GetActivityItem(item.ID)
		if err != nil {
			s.postFail("读取当前题目失败", err)
			return
		}
		currentActivity, err := h.GetActivity(activity.ID)
		if err != nil {
			s.postFail("读取当前活动失败", err)
			return
		}
		if isExamActivity(currentActivity) &&
			currentActivity.RevealPolicy == memory.RevealAfterSubmit &&
			(currentActivity.Lifecycle == memory.LifecyclePlanning || currentActivity.Lifecycle == memory.LifecycleActive) {
			if currentItem.DraftText != answer {
				if err := h.SaveItemDraft(currentItem.ID, answer, currentItem.DraftRevision); err != nil {
					s.postFail("保存作答草稿失败", err)
					return
				}
			}
			s.postFinish(func() {
				if !s.matchesTutorContext(snap, true) {
					return
				}
				s.updateActiveItemFromStoreInternal(currentItem.ID)
				s.AnswerInput = answer
				s.DraftDirty = false
				s.ErrorBanner = ""
				s.StatusBanner = "草稿已保存；点击「交卷讲评」后统一判分。"
			})
			return
		}
		if currentActivity.Lifecycle == memory.LifecyclePlanning ||
			currentActivity.Lifecycle == memory.LifecycleActive {
			if currentItem.DraftText != answer {
				if err := h.SaveItemDraft(currentItem.ID, answer, currentItem.DraftRevision); err != nil {
					s.postFail("保存作答草稿失败", err)
					return
				}
			}
		}
		attempts, err := h.ListAttemptsByItem(currentItem.ID)
		if err != nil {
			s.postFail("读取作答历史失败", err)
			return
		}
		kind, opKey, priorAttemptID := tutorAttemptPlan(currentItem.ID, answer, attempts)
		result, submitErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID:     activity.ID,
			ItemID:         currentItem.ID,
			RawAnswer:      answer,
			OpKey:          opKey,
			Kind:           kind,
			PriorAttemptID: priorAttemptID,
		})
		if submitErr != nil && result.Item.ID == "" {
			s.postFail("提交评分失败", submitErr)
			return
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, true) {
				return
			}
			activityCopy := result.Activity
			if activityCopy.ID == "" {
				activityCopy = currentActivity
			}
			s.ActiveActivity = &activityCopy
			if activityCopy.Lifecycle == memory.LifecycleGraded {
				s.TutorResumeAvailable, s.TutorResumeSummary = false, ""
			}
			if result.Item.ID != "" {
				s.replaceActiveItemInternal(result.Item)
			}
			s.AnswerInput = answer
			s.DraftDirty = false
			s.Traces = traces
			if submitErr != nil {
				s.ErrorBanner = "评分暂未完成：" + submitErr.Error()
				s.Messages = append(s.Messages,
					s.newMessage("user", "我的作答", answer, ""),
					s.newMessage("error", "评分暂未完成", result.Feedback, "可重试"),
				)
				s.StatusBanner = "作答与提交键已保留，可再次提交完成评分。"
				return
			}
			s.Messages = append(s.Messages, s.newMessage("user", "我的作答", answer, ""))
			if result.NeedsClarification {
				s.PendingClarification = strings.TrimSpace(result.ClarificationPrompt)
				if s.PendingClarification == "" {
					s.PendingClarification = "请说明你刚才想修改或补充的是哪一项。"
				}
				body := strings.TrimSpace(result.Feedback)
				if body != "" {
					body += "\n\n"
				}
				body += s.PendingClarification
				s.Messages = append(s.Messages, s.newMessage("tutor", "需要澄清", body, "待补充"))
				s.StatusBanner = "请先补充说明具体所指，再继续评分。"
				return
			}
			s.PendingClarification = ""
			badge := "未通过"
			status := "评分完成：本次未达到独立通过标准。"
			if result.Passed {
				badge = "通过"
				status = "评分完成：本次独立通过。"
			}
			s.Messages = append(s.Messages,
				s.newMessage("verdict", "评分结果", formatTutorAttemptBody(result), badge))
			s.StatusBanner = status
			s.refreshWeaknessesInternal()
			_ = s.refreshTutorRecordsInternal(s.SelectedTargetID, activity.ID)
			s.refreshRecommendationInternal("")
		})
	})
}

func (s *AppState) flagActiveItemAsync(
	apply func(h *engine.Harness, item memory.ActivityItem) (memory.ActivityItem, error),
	status string,
) {
	if !s.activeActivityBelongsToCurrentSession() {
		s.ErrorBanner = "当前活动不属于当前会话，无法更新题目。"
		return
	}
	item, ok := s.currentTutorItem()
	if !ok || s.ActiveActivity == nil || s.harness == nil {
		s.ErrorBanner = "当前没有可操作的题目"
		return
	}
	snap := s.captureTutorContext()
	s.launchOp("正在更新题目标记…", func(h *engine.Harness, ctx context.Context) {
		updated, err := apply(h, item)
		if err != nil {
			s.postFail("更新题目标记失败", err)
			return
		}
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, false) {
				return
			}
			if updated.ID != "" {
				s.replaceActiveItemInternal(updated)
			}
			s.StatusBanner = status
		})
	})
}

// ToggleActiveItemUnsure 标记或取消“没把握”，绝不伪造错因。
func (s *AppState) ToggleActiveItemUnsure() {
	s.flagActiveItemAsync(func(h *engine.Harness, item memory.ActivityItem) (memory.ActivityItem, error) {
		if err := h.FlagItem(item.ID, !item.FlaggedUnsure, item.FollowupNote, item.ItemStatus == memory.ItemSkipped); err != nil {
			return memory.ActivityItem{}, err
		}
		return h.Store().GetActivityItem(item.ID)
	}, "已更新“没把握”标记。")
}

// SkipActiveItem 主动跳过当前题；跳过只留状态，不写入错因假设。
func (s *AppState) SkipActiveItem() {
	s.flagActiveItemAsync(func(h *engine.Harness, item memory.ActivityItem) (memory.ActivityItem, error) {
		if err := h.FlagItem(item.ID, item.FlaggedUnsure, item.FollowupNote, true); err != nil {
			return memory.ActivityItem{}, err
		}
		return h.Store().GetActivityItem(item.ID)
	}, "已跳过当前题；不会因此写入错因假设。")
}

// SaveActiveItemFollowupNote 保存交卷后再讲的待追问笔记。
func (s *AppState) SaveActiveItemFollowupNote(note string) {
	note = strings.TrimSpace(note)
	s.flagActiveItemAsync(func(h *engine.Harness, item memory.ActivityItem) (memory.ActivityItem, error) {
		if err := h.FlagItem(item.ID, item.FlaggedUnsure, note, item.ItemStatus == memory.ItemSkipped); err != nil {
			return memory.ActivityItem{}, err
		}
		return h.Store().GetActivityItem(item.ID)
	}, "待追问笔记已保存。")
}

func verificationBadge(level memory.VerificationLevel) string {
	switch level {
	case memory.VerifyBodyVerified:
		return "已核实：网页正文支持"
	case memory.VerifySourceFound:
		return "仅找到来源：正文尚未核实"
	case memory.VerifyMaterialDerived:
		return "资料推导：尚未外部核实"
	case memory.VerifyInsufficientOrConflict:
		return "证据不足或冲突：尚未核实"
	default:
		return ""
	}
}

func followUpBadge(result pedagogy.FollowUpAskResult) string {
	if badge := verificationBadge(result.VerificationLevel); badge != "" {
		return badge
	}
	switch {
	case result.NeedsHelpConfirmation:
		return "待确认"
	case result.Deferred:
		return "已延后"
	case result.Cancelled:
		return "已取消"
	case result.Refused:
		return "已拒绝"
	case result.OffTopic:
		return "偏题未计入"
	case result.TaintedIndependence:
		return "已展示帮助"
	default:
		return "连续追问"
	}
}

func (s *AppState) newFollowUpRequest(question string, deferAfterSubmit, helpAuthorized bool) pedagogy.FollowUpAskRequest {
	req := pedagogy.FollowUpAskRequest{
		Question:           strings.TrimSpace(question),
		Mode:               s.TeachingMode,
		DeferAfterSubmit:   deferAfterSubmit,
		HelpAuthorized:     helpAuthorized,
		DeferDisplayCommit: true,
	}
	if s.ActiveActivity == nil {
		req.SearchQuery, req.SearchUnavailable = s.searchPlan(question)
		req.EnableWebSearch = req.SearchQuery != ""
	}
	if !memory.ValidTeachingMode(req.Mode) {
		req.Mode = memory.ModeExplain
	}
	if s.ActiveSession != nil {
		req.SessionID = s.ActiveSession.ID
	}
	req.SourceID = s.SelectedSourceID
	req.TargetID = s.SelectedTargetID
	if s.ActiveActivity != nil {
		req.ActivityID = s.ActiveActivity.ID
		req.SourceID = firstNonEmptyString(req.SourceID, s.ActiveActivity.SourceID)
		if memory.ValidTeachingMode(s.ActiveActivity.Mode) {
			req.Mode = s.ActiveActivity.Mode
		}
	}
	if item, ok := s.currentTutorItem(); ok {
		req.ItemID = item.ID
		req.TargetID = firstNonEmptyString(item.TargetID, req.TargetID)
		req.KPID = item.KPID
	}
	if target, ok := s.wbSelectedTarget(); ok && s.studying() && !deferAfterSubmit && !helpAuthorized && target.SourceID == req.SourceID {
		req.Mode = memory.ModeExplain
		req.Study = true
		req.TargetVersion = target.SemanticVersion
		req.Excerpt = strings.TrimSpace(s.FreeAskExcerpt)
		req.KPID = target.KPID
		req.History, req.StudyReferences = s.learningContext(target, req.Question)
		_, _, otherPage := s.courseOtherPageRequest(req.Question)
		if !courseContextRestricted(req.Question) && !otherPage {
			req.PreviousExperiment = s.previousStudyExperiment(req.SessionID, target)
			if strings.Contains(req.Question, "复习") && !strings.Contains(req.Question, "```") {
				req.ReviewItems = s.reviewItemsForQuestion(req.Question)
			}
		}
	}
	return req
}

// previousStudyExperiment reuses this active session's visible study messages
// for the same live source and target version. It never scans all stored events
// or bypasses disabled/forgotten entries, and never guesses from another
// session, source, or an unsaved or failed attempt.
func (s *AppState) previousStudyExperiment(sessionID string, target memory.LearningTarget) string {
	if s.harness == nil || s.ActiveSession == nil || sessionID == "" ||
		s.ActiveSession.ID != sessionID || target.ID == "" || target.SourceID == "" {
		return ""
	}
	for i := len(s.Messages) - 1; i >= 0; i-- {
		m := &s.Messages[i]
		if m.Role != "tutor" || m.Study == nil || m.Study.Experiment == "" {
			continue
		}
		if m.Study.TargetID != target.ID || m.Study.Version != target.SemanticVersion {
			continue
		}
		origin, ok := s.studyHistoryMessageTarget(m)
		if !ok || origin.ID != target.ID || origin.SourceID != target.SourceID ||
			origin.SemanticVersion != target.SemanticVersion {
			continue
		}
		exp := strings.TrimSpace(m.Study.Experiment)
		if !strings.HasPrefix(exp, "已本地") || !strings.Contains(exp, "运行 Wine 数据集 KNN") {
			continue
		}
		return exp
	}
	return ""
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func (s *AppState) launchFollowUpRequest(
	req pedagogy.FollowUpAskRequest,
	snap tutorContextSnapshot,
	runningLabel string,
) {
	var chatReq *chatRequest
	if req.Study {
		chatReq = &chatRequest{snap: snap, study: &memory.StudyTurn{
			TargetID: req.TargetID, Version: req.TargetVersion, Question: req.Question, Excerpt: req.Excerpt,
		}}
		runningLabel = "正在回答…"
	}
	s.launchChatOp(runningLabel, chatReq, func(h *engine.Harness, ctx context.Context) {
		if chatReq != nil {
			req.OnChunk = s.studyStream(ctx, chatReq)
		}
		result, followErr := h.FollowUpAsk(ctx, req)
		if chatReq != nil && ctx.Err() != nil {
			s.postChatFinish(chatReq, nil)
			return
		}
		if followErr != nil && strings.TrimSpace(result.Reply) == "" {
			s.postChatFinish(chatReq, func() {
				if !s.matchesTutorContext(snap, true) {
					return
				}
				if s.FreeAskQuestion == "" {
					s.FreeAskQuestion = req.Question
				}
				s.ErrorBanner = "追问失败：" + followErr.Error()
			})
			return
		}
		traces := h.RecentTraces(50)
		s.postChatFinish(chatReq, func() {
			if !s.matchesTutorContext(snap, true) {
				if result.PendingDisplayCommit {
					_, _ = h.RecordHelpEvent(s.ctx, pedagogy.HelpEventInput{
						SessionID:      firstNonEmptyString(req.SessionID, snap.SessionID),
						ActivityID:     req.ActivityID,
						ItemID:         req.ItemID,
						TargetID:       firstNonEmptyString(result.TargetID, req.TargetID),
						Stage:          memory.HelpFailedBeforeDisplay,
						HelpKind:       "followup",
						RelevantToItem: true,
						ContentPreview: req.Question,
					})
				}
				return
			}
			s.Traces = traces
			if result.NeedsHelpConfirmation {
				s.PendingHelpConfirm = true
				s.PendingHelpPrompt = firstNonEmptyString(
					result.HelpConfirmationMessage,
					"现在展示解答会记为本题使用了帮助。是否继续？",
				)
				s.PendingHelpQuestion = req.Question
				s.PendingHelpKind = "followup"
				s.PendingHelpLevel = 0
				s.Messages = append(s.Messages,
					s.newMessage("system", "需要确认求助", s.PendingHelpPrompt, "待确认"))
				s.StatusBanner = "请选择“确认求助”“先记下，交卷再讲”或“取消”。"
				return
			}
			s.clearPendingHelpInternal()
			if result.Deferred && req.ItemID != "" {
				if updated, loadErr := h.Store().GetActivityItem(req.ItemID); loadErr == nil {
					s.replaceActiveItemInternal(updated)
				}
			}
			if followErr != nil && req.Study {
				s.ErrorBanner = "讲解中断，未记入学习笔记。可以重新发送。"
				if s.FreeAskQuestion == "" {
					s.FreeAskQuestion = req.Question
				}
				s.Messages = append(s.Messages,
					s.newMessage("user", "连续追问", req.Question, ""),
					s.newMessage("tutor", "追问未完成", result.Reply, "回答中断"))
				s.Messages[len(s.Messages)-2].SkipHistory = true
				s.Messages[len(s.Messages)-1].SkipHistory = true
				return
			}
			if followErr != nil {
				s.ErrorBanner = "追问在展示过程中中断：" + followErr.Error()
				s.Messages = append(s.Messages,
					s.newMessage("tutor", "追问未完成", result.Reply, "回答中断"))
				s.StatusBanner = "已展示的部分仍计入本题求助影响。"
				_ = s.refreshTutorRecordsInternal(s.SelectedTargetID, req.ActivityID)
				return
			}
			if req.Study {
				s.recordStudy(req.SessionID, memory.StudyTurn{
					TargetID: req.TargetID, Version: req.TargetVersion, Excerpt: req.Excerpt,
					Question: req.Question, Reply: result.Reply, Title: "私人老师", Badge: followUpBadge(result),
					OffTopic: result.OffTopic, Note: result.StudyNote, Experiment: result.Experiment,
				})
				if s.FreeAskExcerpt == req.Excerpt {
					s.FreeAskExcerpt = ""
				}
				s.StatusBanner = ""
				_ = s.refreshTutorRecordsInternal(s.SelectedTargetID, "")
				return
			}
			userTitle := "连续追问"
			if req.CancelHelpRequest {
				userTitle = "取消求助"
			} else if req.DeferAfterSubmit {
				userTitle = "先记下，交卷再讲"
			} else if req.HelpAuthorized {
				userTitle = "确认求助"
			}
			s.Messages = append(s.Messages,
				s.newMessage("user", userTitle, req.Question, ""),
				s.newMessage("tutor", "私人老师", result.Reply, followUpBadge(result)),
			)
			if result.PendingDisplayCommit {
				if _, recErr := h.RecordHelpEvent(s.ctx, pedagogy.HelpEventInput{
					SessionID:      firstNonEmptyString(req.SessionID, snap.SessionID),
					ActivityID:     req.ActivityID,
					ItemID:         req.ItemID,
					TargetID:       firstNonEmptyString(result.TargetID, req.TargetID),
					Stage:          memory.HelpDisplayed,
					HelpKind:       "followup",
					RelevantToItem: true,
					ContentPreview: result.Reply,
				}); recErr != nil {
					s.ErrorBanner = "记录追问展示失败：" + recErr.Error()
				}
				result.TaintedIndependence = true
				s.Messages[len(s.Messages)-1].Badge = followUpBadge(result)
			}
			switch {
			case result.Deferred:
				s.StatusBanner = "问题已记下，交卷后再讲；当前题独立性不受影响。"
			case result.Cancelled:
				s.StatusBanner = "已取消本次求助；当前题独立性不受影响。"
			case result.Refused:
				s.StatusBanner = "当前考试期间不展示针对本题的帮助；可以先记下问题。"
			case result.OffTopic:
				s.StatusBanner = "该问题与当前未揭晓题无关，未计入当前题求助。"
			case result.TaintedIndependence:
				s.StatusBanner = "帮助已展示；本题会按使用帮助记录独立性。"
			default:
				s.StatusBanner = "追问完成。"
			}
			_ = s.refreshTutorRecordsInternal(s.SelectedTargetID, req.ActivityID)
		})
	})
}

func (s *AppState) clearPendingHelpInternal() {
	s.PendingHelpConfirm = false
	s.PendingHelpPrompt = ""
	s.PendingHelpQuestion = ""
	s.PendingHelpKind = ""
	s.PendingHelpLevel = 0
}

// FollowUpTutorAsync 在当前教学模式与活动求助边界内进行连续追问。
func (s *AppState) FollowUpTutorAsync(question string, deferAfterSubmit bool, helpAuthorized bool) {
	if s.activeChat != nil {
		return
	}
	question = strings.TrimSpace(question)
	if question == "" {
		s.ErrorBanner = "追问问题不能为空"
		return
	}
	if s.PendingHelpConfirm {
		s.ErrorBanner = "请先确认、推迟或取消当前求助请求。"
		return
	}
	s.FreeAskQuestion = ""
	req := s.newFollowUpRequest(question, deferAfterSubmit, helpAuthorized)
	snap := s.captureTutorContext()
	s.launchFollowUpRequest(req, snap, "正在继续追问…")
}

// RequestUnlockShieldedSourceAsync 请求解除当前题的原课件防透题遮罩。
func (s *AppState) RequestUnlockShieldedSourceAsync() {
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	if !s.activeActivityBelongsToCurrentSession() || s.ActiveActivity == nil {
		s.ErrorBanner = "当前活动不属于当前会话，无法查看原课件。"
		return
	}
	if !s.SourceShieldedForActiveItem() {
		s.ErrorBanner = ""
		return
	}
	if s.PendingHelpConfirm {
		s.ErrorBanner = "请先确认、推迟或取消当前求助请求。"
		return
	}
	item, ok := s.currentTutorItem()
	if !ok {
		s.ErrorBanner = "当前没有可查看原课件的题目"
		return
	}
	activity := *s.ActiveActivity
	if latestActivity, err := s.harness.GetActivity(activity.ID); err == nil {
		activity = latestActivity
	}
	if latestItem, err := s.harness.Store().GetActivityItem(item.ID); err == nil {
		item = latestItem
	}
	event := pedagogy.HelpEventInput{
		SessionID:      activity.SessionID,
		ActivityID:     activity.ID,
		ItemID:         item.ID,
		TargetID:       item.TargetID,
		Stage:          memory.HelpRequested,
		HelpKind:       "source_reveal",
		RelevantToItem: true,
		ContentPreview: item.DraftText,
	}
	if activity.HelpPolicy == memory.HelpNoHelpDuringExam {
		if _, err := s.harness.RecordHelpEvent(s.ctx, event); err != nil {
			s.ErrorBanner = "记录求助请求失败：" + err.Error()
			return
		}
		refusal := "当前闭卷考试期间禁止查看原课件；交卷后将自动恢复。"
		s.ErrorBanner = ""
		s.StatusBanner = refusal
		s.Messages = append(s.Messages, s.newMessage("system", "考试求助边界", refusal, "已拒绝"))
		return
	}
	if activity.HelpPolicy != memory.HelpWarnBefore {
		s.ErrorBanner = "当前求助策略不支持解除原课件遮罩。"
		return
	}
	if _, err := s.harness.RecordHelpEvent(s.ctx, event); err != nil {
		s.ErrorBanner = "记录求助请求失败：" + err.Error()
		return
	}
	s.PendingHelpConfirm = true
	s.PendingHelpKind = "source_reveal"
	s.PendingHelpLevel = 0
	s.PendingHelpQuestion = "查看原课件"
	s.PendingHelpPrompt = "独立作答保护中：现在查看原课件可能看到原题答案，会记录为本题使用了帮助（不再计为独立完成）。是否确认查看？"
	s.ErrorBanner = ""
	s.Messages = append(s.Messages,
		s.newMessage("system", "需要确认求助", s.PendingHelpPrompt, "待确认"))
	s.StatusBanner = "请选择“确认求助”“先记下，交卷再讲”或“取消”。"
}

// ConfirmPendingHelpAsync 确认展示已请求且会污染本题独立性的帮助。
func (s *AppState) ConfirmPendingHelpAsync() {
	if !s.PendingHelpConfirm {
		s.ErrorBanner = "当前没有待确认的求助"
		return
	}
	kind := strings.TrimSpace(s.PendingHelpKind)
	switch {
	case kind == "source_reveal":
		s.confirmPendingSourceRevealInternal()
		return
	case strings.HasPrefix(kind, "hint_L"):
		s.confirmPendingHintInternal(kind)
		return
	}
	question := strings.TrimSpace(s.PendingHelpQuestion)
	if question == "" {
		s.ErrorBanner = "待确认求助缺少问题内容"
		return
	}
	req := s.newFollowUpRequest(question, false, true)
	snap := s.captureTutorContext()
	s.launchFollowUpRequest(req, snap, "正在展示已确认的追问解答…")
}

func (s *AppState) confirmPendingHintInternal(kind string) {
	if !s.activeActivityBelongsToCurrentSession() || s.ActiveActivity == nil || s.harness == nil {
		s.ErrorBanner = "当前活动不属于当前会话，无法展示提示。"
		return
	}
	item, ok := s.currentTutorItem()
	if !ok {
		s.ErrorBanner = "当前没有可展示提示的题目"
		return
	}
	level := s.PendingHelpLevel
	if level < 1 || level > 3 {
		var parsed int
		if _, err := fmt.Sscanf(kind, "hint_L%d", &parsed); err == nil {
			level = parsed
		}
	}
	if level < 1 {
		level = 1
	}
	if level > 3 {
		level = 3
	}
	snap := s.captureTutorContext()
	s.launchOp(fmt.Sprintf("正在展示 L%d 提示…", level), func(h *engine.Harness, ctx context.Context) {
		s.authorizeAndDisplayHintWorker(h, ctx, item.ID, level, snap)
	})
}

func (s *AppState) confirmPendingSourceRevealInternal() {
	if !s.activeActivityBelongsToCurrentSession() || s.ActiveActivity == nil || s.harness == nil {
		s.ErrorBanner = "当前活动不属于当前会话，无法查看原课件。"
		return
	}
	item, ok := s.currentTutorItem()
	if !ok {
		s.ErrorBanner = "当前没有可查看原课件的题目"
		return
	}
	activity := *s.ActiveActivity
	if latestActivity, err := s.harness.GetActivity(activity.ID); err == nil {
		activity = latestActivity
	}
	if activity.HelpPolicy == memory.HelpNoHelpDuringExam {
		s.clearPendingHelpInternal()
		s.ErrorBanner = "当前闭卷考试期间禁止查看原课件；交卷后将自动恢复。"
		return
	}
	snap := s.captureTutorContext()
	s.launchOp("正在解锁原课件…", func(h *engine.Harness, ctx context.Context) {
		currentItem, err := h.Store().GetActivityItem(item.ID)
		if err != nil {
			s.postFail("读取当前题目失败", err)
			return
		}
		currentActivity, err := h.GetActivity(activity.ID)
		if err != nil {
			s.postFail("读取当前活动失败", err)
			return
		}
		if _, err := h.RecordHelpEvent(ctx, pedagogy.HelpEventInput{
			SessionID:      currentActivity.SessionID,
			ActivityID:     currentActivity.ID,
			ItemID:         currentItem.ID,
			TargetID:       currentItem.TargetID,
			Stage:          memory.HelpAuthorized,
			HelpKind:       "source_reveal",
			RelevantToItem: true,
			ContentPreview: currentItem.DraftText,
		}); err != nil {
			s.postFail("记录求助授权失败", err)
			return
		}
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, true) {
				_, _ = h.RecordHelpEvent(ctx, pedagogy.HelpEventInput{
					SessionID:      currentActivity.SessionID,
					ActivityID:     currentActivity.ID,
					ItemID:         currentItem.ID,
					TargetID:       currentItem.TargetID,
					Stage:          memory.HelpFailedBeforeDisplay,
					HelpKind:       "source_reveal",
					RelevantToItem: true,
				})
				return
			}
			s.SourceShieldUnlockedItemID = currentItem.ID
			if _, err := h.RecordHelpEvent(ctx, pedagogy.HelpEventInput{
				SessionID:      currentActivity.SessionID,
				ActivityID:     currentActivity.ID,
				ItemID:         currentItem.ID,
				TargetID:       currentItem.TargetID,
				Stage:          memory.HelpDisplayed,
				HelpKind:       "source_reveal",
				RelevantToItem: true,
				ContentPreview: "查看原课件",
			}); err != nil {
				s.SourceShieldUnlockedItemID = ""
				s.ErrorBanner = "记录原课件展示失败：" + err.Error()
				return
			}
			s.clearPendingHelpInternal()
			s.ErrorBanner = ""
			s.Messages = append(s.Messages,
				s.newMessage("system", "原课件已解锁", "已记录本次查看原课件为使用帮助。", "已展示帮助"))
			s.StatusBanner = "已解除本题原课件遮罩；本次查看会按使用帮助记录独立性。"
		})
	})
}

// DeferPendingHelpAsync 把当前求助记入笔记并推迟到交卷后再讲。
func (s *AppState) DeferPendingHelpAsync() {
	if !s.PendingHelpConfirm {
		s.ErrorBanner = "当前没有待确认的求助"
		return
	}
	kind := strings.TrimSpace(s.PendingHelpKind)
	if kind == "source_reveal" || strings.HasPrefix(kind, "hint_L") {
		s.deferPendingItemHelpInternal(kind)
		return
	}
	question := strings.TrimSpace(s.PendingHelpQuestion)
	if question == "" {
		s.ErrorBanner = "待确认求助缺少问题内容"
		return
	}
	req := s.newFollowUpRequest(question, true, false)
	snap := s.captureTutorContext()
	s.launchFollowUpRequest(req, snap, "正在记录待追问问题…")
}

func (s *AppState) deferPendingItemHelpInternal(kind string) {
	if !s.activeActivityBelongsToCurrentSession() || s.ActiveActivity == nil || s.harness == nil {
		s.ErrorBanner = "当前活动不属于当前会话，无法记录待追问。"
		return
	}
	item, ok := s.currentTutorItem()
	if !ok {
		s.ErrorBanner = "当前没有可记录待追问的题目"
		return
	}
	question := strings.TrimSpace(s.PendingHelpQuestion)
	if question == "" {
		if kind == "source_reveal" {
			question = "查看原课件"
		} else {
			question = "请求提示"
		}
	}
	latest, err := s.harness.Store().GetActivityItem(item.ID)
	if err != nil {
		s.ErrorBanner = "读取当前题目失败：" + err.Error()
		return
	}
	if err := s.harness.FlagItem(
		latest.ID,
		latest.FlaggedUnsure,
		question,
		latest.ItemStatus == memory.ItemSkipped,
	); err != nil {
		s.ErrorBanner = "记录待追问笔记失败：" + err.Error()
		return
	}
	activity := *s.ActiveActivity
	if latestActivity, err := s.harness.GetActivity(activity.ID); err == nil {
		activity = latestActivity
	}
	if _, err := s.harness.RecordHelpEvent(s.ctx, pedagogy.HelpEventInput{
		SessionID:      activity.SessionID,
		ActivityID:     activity.ID,
		ItemID:         latest.ID,
		TargetID:       latest.TargetID,
		Stage:          memory.HelpDeferred,
		HelpKind:       kind,
		RelevantToItem: true,
		ContentPreview: question,
	}); err != nil {
		s.ErrorBanner = "记录推迟求助失败：" + err.Error()
		return
	}
	s.updateActiveItemFromStoreInternal(latest.ID)
	s.clearPendingHelpInternal()
	s.ErrorBanner = ""
	s.Messages = append(s.Messages, s.newMessage("system", "先记下，交卷再讲", question, "已延后"))
	s.StatusBanner = "问题已记下，交卷后再讲；当前题独立性不受影响。"
}

// CancelPendingHelp 取消求助；取消不会展示解答，也不会污染独立性。
func (s *AppState) CancelPendingHelp() {
	if !s.PendingHelpConfirm {
		s.ErrorBanner = "当前没有待确认的求助"
		return
	}
	kind := strings.TrimSpace(s.PendingHelpKind)
	if kind == "source_reveal" || strings.HasPrefix(kind, "hint_L") {
		s.cancelPendingItemHelpInternal(kind)
		return
	}
	question := strings.TrimSpace(s.PendingHelpQuestion)
	if question == "" || s.harness == nil {
		s.clearPendingHelpInternal()
		return
	}
	req := s.newFollowUpRequest(question, false, false)
	req.CancelHelpRequest = true
	result, err := s.harness.FollowUpAsk(s.ctx, req)
	if err != nil {
		s.ErrorBanner = "取消求助失败：" + err.Error()
		return
	}
	s.clearPendingHelpInternal()
	s.Messages = append(s.Messages,
		s.newMessage("system", "已取消求助", result.Reply, "已取消"))
	s.StatusBanner = "已取消本次求助；当前题独立性不受影响。"
}

func (s *AppState) cancelPendingItemHelpInternal(kind string) {
	if s.harness == nil || !s.activeActivityBelongsToCurrentSession() || s.ActiveActivity == nil {
		s.clearPendingHelpInternal()
		return
	}
	item, ok := s.currentTutorItem()
	if !ok {
		s.clearPendingHelpInternal()
		return
	}
	activity := *s.ActiveActivity
	if latestActivity, err := s.harness.GetActivity(activity.ID); err == nil {
		activity = latestActivity
	}
	question := strings.TrimSpace(s.PendingHelpQuestion)
	if question == "" {
		question = kind
	}
	if _, err := s.harness.RecordHelpEvent(s.ctx, pedagogy.HelpEventInput{
		SessionID:      activity.SessionID,
		ActivityID:     activity.ID,
		ItemID:         item.ID,
		TargetID:       item.TargetID,
		Stage:          memory.HelpCancelled,
		HelpKind:       kind,
		RelevantToItem: true,
		ContentPreview: question,
	}); err != nil {
		s.ErrorBanner = "取消求助失败：" + err.Error()
		return
	}
	s.clearPendingHelpInternal()
	s.ErrorBanner = ""
	s.Messages = append(s.Messages,
		s.newMessage("system", "已取消求助", "已取消本次求助；当前题独立性不受影响。", "已取消"))
	s.StatusBanner = "已取消本次求助；当前题独立性不受影响。"
}

func (s *AppState) authorizeAndDisplayHintWorker(
	h *engine.Harness,
	ctx context.Context,
	itemID string,
	level int,
	snap tutorContextSnapshot,
) {
	currentItem, err := h.Store().GetActivityItem(strings.TrimSpace(itemID))
	if err != nil {
		s.postFail("读取当前题目失败", err)
		return
	}
	currentActivity, err := h.GetActivity(currentItem.ActivityID)
	if err != nil {
		s.postFail("读取当前活动失败", err)
		return
	}
	kind := fmt.Sprintf("hint_L%d", level)
	if _, err := h.RecordHelpEvent(ctx, pedagogy.HelpEventInput{
		SessionID:      currentActivity.SessionID,
		ActivityID:     currentActivity.ID,
		ItemID:         currentItem.ID,
		TargetID:       currentItem.TargetID,
		Stage:          memory.HelpAuthorized,
		HelpKind:       kind,
		RelevantToItem: true,
		ContentPreview: currentItem.DraftText,
	}); err != nil {
		s.postFail("记录求助授权失败", err)
		return
	}
	hint, hintErr := h.RequestHint(ctx, pedagogy.HintRequest{
		SessionID:      currentActivity.SessionID,
		KPID:           currentItem.KPID,
		Level:          level,
		LearnerAttempt: currentItem.DraftText,
	})
	if hintErr != nil {
		_, _ = h.RecordHelpEvent(ctx, pedagogy.HelpEventInput{
			SessionID:      currentActivity.SessionID,
			ActivityID:     currentActivity.ID,
			ItemID:         currentItem.ID,
			TargetID:       currentItem.TargetID,
			Stage:          memory.HelpFailedBeforeDisplay,
			HelpKind:       kind,
			RelevantToItem: true,
		})
		s.postFail("请求提示失败", hintErr)
		return
	}
	traces := h.RecentTraces(50)
	s.postFinish(func() {
		if !s.matchesTutorContext(snap, true) {
			_, _ = h.RecordHelpEvent(ctx, pedagogy.HelpEventInput{
				SessionID:      currentActivity.SessionID,
				ActivityID:     currentActivity.ID,
				ItemID:         currentItem.ID,
				TargetID:       currentItem.TargetID,
				Stage:          memory.HelpFailedBeforeDisplay,
				HelpKind:       kind,
				RelevantToItem: true,
			})
			return
		}
		s.clearPendingHelpInternal()
		s.Messages = append(s.Messages, s.newMessage(
			"hint",
			fmt.Sprintf("L%d 提示", hint.Level),
			hint.Content,
			guardBadge(hint.Action),
		))
		if _, err := h.RecordHelpEvent(ctx, pedagogy.HelpEventInput{
			SessionID:      currentActivity.SessionID,
			ActivityID:     currentActivity.ID,
			ItemID:         currentItem.ID,
			TargetID:       currentItem.TargetID,
			Stage:          memory.HelpDisplayed,
			HelpKind:       kind,
			RelevantToItem: true,
			ContentPreview: hint.Content,
		}); err != nil {
			s.ErrorBanner = "记录提示展示失败：" + err.Error()
		}
		if hint.Level > s.CurrentHintLevel {
			s.CurrentHintLevel = hint.Level
		}
		s.Traces = traces
		s.StatusBanner = fmt.Sprintf("L%d 提示已展示；本题会按使用帮助记录独立性。", level)
		_ = s.refreshTutorRecordsInternal(s.SelectedTargetID, currentActivity.ID)
	})
}

// RequestActiveItemHelpAsync 请求分级提示，并完整记录 requested → authorized → displayed。
func (s *AppState) RequestActiveItemHelpAsync(level int) {
	if !s.activeActivityBelongsToCurrentSession() {
		s.ErrorBanner = "当前活动不属于当前会话，无法请求提示。"
		return
	}
	item, ok := s.currentTutorItem()
	if !ok || s.ActiveActivity == nil || s.harness == nil {
		s.ErrorBanner = "当前没有可请求提示的题目"
		return
	}
	if s.PendingHelpConfirm {
		s.ErrorBanner = "请先确认、推迟或取消当前求助请求。"
		return
	}
	if level < 1 {
		level = 1
	}
	if level > 3 {
		level = 3
	}
	snap := s.captureTutorContext()
	s.launchOp(fmt.Sprintf("正在请求 L%d 提示…", level), func(h *engine.Harness, ctx context.Context) {
		currentItem, err := h.Store().GetActivityItem(item.ID)
		if err != nil {
			s.postFail("读取当前题目失败", err)
			return
		}
		currentActivity, err := h.GetActivity(currentItem.ActivityID)
		if err != nil {
			s.postFail("读取当前活动失败", err)
			return
		}
		kind := fmt.Sprintf("hint_L%d", level)
		if _, err := h.RecordHelpEvent(ctx, pedagogy.HelpEventInput{
			SessionID:      currentActivity.SessionID,
			ActivityID:     currentActivity.ID,
			ItemID:         currentItem.ID,
			TargetID:       currentItem.TargetID,
			Stage:          memory.HelpRequested,
			HelpKind:       kind,
			RelevantToItem: true,
			ContentPreview: currentItem.DraftText,
		}); err != nil {
			s.postFail("记录求助请求失败", err)
			return
		}
		if currentActivity.HelpPolicy == memory.HelpNoHelpDuringExam {
			refusal := "当前正式考试不允许展示针对本题的提示；可以先记下问题，交卷后再看。"
			s.postFinish(func() {
				if !s.matchesTutorContext(snap, false) {
					return
				}
				s.Messages = append(s.Messages, s.newMessage("system", "考试求助边界", refusal, "已拒绝"))
				s.StatusBanner = refusal
			})
			return
		}
		if currentActivity.HelpPolicy == memory.HelpWarnBefore &&
			currentActivity.Lifecycle == memory.LifecycleActive &&
			currentItem.RevealState != memory.ItemRevealed {
			prompt := fmt.Sprintf("独立作答保护中：现在查看 L%d 提示会记录为本题使用了帮助（不再计为独立完成）。是否确认查看？", level)
			s.postFinish(func() {
				if !s.matchesTutorContext(snap, false) {
					return
				}
				s.PendingHelpConfirm = true
				s.PendingHelpKind = kind
				s.PendingHelpLevel = level
				s.PendingHelpQuestion = fmt.Sprintf("请求 L%d 提示", level)
				s.PendingHelpPrompt = prompt
				s.Messages = append(s.Messages,
					s.newMessage("system", "需要确认求助", prompt, "待确认"))
				s.StatusBanner = "请选择“确认求助”“先记下，交卷再讲”或“取消”。"
			})
			return
		}
		s.authorizeAndDisplayHintWorker(h, ctx, currentItem.ID, level, snap)
	})
}

// CorrectHypothesisAsync 允许学生确认、反驳、撤回或纠正错因假设。
func (s *AppState) CorrectHypothesisAsync(
	hypothesisID string,
	status memory.HypothesisStatus,
	correction string,
) {
	hypothesisID = strings.TrimSpace(hypothesisID)
	correction = strings.TrimSpace(correction)
	if hypothesisID == "" {
		s.ErrorBanner = "错因假设 ID 不能为空"
		return
	}
	snap := s.captureTutorContext()
	s.launchOp("正在更新错因假设…", func(h *engine.Harness, ctx context.Context) {
		if err := h.CorrectErrorHypothesis(hypothesisID, status, correction); err != nil {
			s.postFail("更新错因假设失败", err)
			return
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, false) {
				return
			}
			s.HypothesisCorrection = correction
			s.Traces = traces
			if err := s.refreshTutorRecordsInternal(s.SelectedTargetID, s.activeActivityIDInternal()); err != nil {
				s.ErrorBanner = "刷新错因假设失败：" + err.Error()
			}
			label := "已更新"
			switch status {
			case memory.HypothesisConfirmed:
				label = "已确认"
			case memory.HypothesisRefuted:
				label = "已反驳"
			case memory.HypothesisWithdrawn:
				label = "已撤回"
			case memory.HypothesisUnknown:
				label = "暂不确定"
			}
			body := "已记录你对错因假设的纠正。"
			if correction != "" {
				body += "\n\n你的说明：" + correction
			}
			s.Messages = append(s.Messages, s.newMessage("system", "错因假设"+label, body, label))
			s.StatusBanner = "错因假设" + label + "；后续题目会使用这一反馈。"
		})
	})
}

func (s *AppState) activeActivityIDInternal() string {
	if s.ActiveActivity == nil {
		return ""
	}
	return strings.TrimSpace(s.ActiveActivity.ID)
}

func (s *AppState) recommendationRequestInternal(explicitIntent string) pedagogy.RecommendRequest {
	req := pedagogy.RecommendRequest{
		ExplicitIntent: strings.TrimSpace(explicitIntent),
		SourceID:       strings.TrimSpace(s.SelectedSourceID),
	}
	if s.ActiveSession != nil {
		req.SessionID = s.ActiveSession.ID
		req.SourceID = firstNonEmptyString(req.SourceID, s.ActiveSession.SourceID)
		req.Subject = s.ActiveSession.Subject
	}
	if targetID := strings.TrimSpace(s.SelectedTargetID); targetID != "" {
		req.TargetIDs = []string{targetID}
	}
	return req
}

func (s *AppState) refreshRecommendationInternal(explicitIntent string) *pedagogy.Recommendation {
	if s.harness == nil {
		return nil
	}
	rec, err := s.harness.RecommendNextAction(s.ctx, s.recommendationRequestInternal(explicitIntent))
	if err != nil {
		s.ErrorBanner = "生成下一步建议失败：" + err.Error()
		return nil
	}
	copyRec := rec
	s.LatestRecommendation = &copyRec
	if memory.ValidTeachingMode(rec.Mode) {
		s.TeachingMode = rec.Mode
	}
	return s.LatestRecommendation
}

// RefreshRecommendationAsync 刷新证据驱动的下一步建议。
func (s *AppState) RefreshRecommendationAsync(explicitIntent string) {
	snap := s.captureTutorContext()
	req := s.recommendationRequestInternal(explicitIntent)
	s.launchOp("正在生成下一步建议…", func(h *engine.Harness, ctx context.Context) {
		rec, err := h.RecommendNextAction(ctx, req)
		if err != nil {
			s.postFail("生成下一步建议失败", err)
			return
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, false) {
				return
			}
			copyRec := rec
			s.LatestRecommendation = &copyRec
			if memory.ValidTeachingMode(rec.Mode) {
				s.TeachingMode = rec.Mode
			}
			s.Traces = traces
			s.StatusBanner = rec.WhyNow
		})
	})
}

// SwitchTeachingModeAsync 支持学生随时在讲懂、直接考、跳过或停止之间自主切换。
func (s *AppState) SwitchTeachingModeAsync(intent string) {
	intent = strings.TrimSpace(intent)
	if intent == "" {
		s.ErrorBanner = "请选择明确的学习方式"
		return
	}
	snap := s.captureTutorContext()
	req := pedagogy.TeachingModeSwitchRequest{
		Intent: intent,
	}
	if s.ActiveSession != nil {
		req.SessionID = s.ActiveSession.ID
		req.Subject = s.ActiveSession.Subject
	}
	req.ActivityID = s.activeActivityIDInternal()
	req.TargetID = strings.TrimSpace(s.SelectedTargetID)
	s.launchOp("正在切换学习方式…", func(h *engine.Harness, ctx context.Context) {
		result, err := h.SwitchTeachingMode(ctx, req)
		if err != nil {
			s.postFail("切换学习方式失败", err)
			return
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, false) {
				return
			}
			if memory.ValidTeachingMode(result.Mode) {
				s.TeachingMode = result.Mode
			}
			copyRec := result.Recommendation
			s.LatestRecommendation = &copyRec
			s.Traces = traces
			s.StatusBanner = result.Message
		})
	})
}

func resumeStateStatus(state string) string {
	switch state {
	case "failed_retryable", "incomplete_output":
		return "上次评分尚未完成，已恢复作答与提交键，可再次提交完成评分。"
	case "clarification_needed":
		return "上次评分正在等待澄清，已恢复原话与澄清问题。"
	case "frozen_pending":
		return "上次提交已冻结，尚待完成评分。"
	case "followup_pending":
		return "已恢复活动与交卷后待追问笔记。"
	default:
		return "已恢复上次学习位置、草稿与题目标记。"
	}
}

// ResumeLastActivityAsync 重启后恢复上次活动、题位、草稿、待追问与待评分状态。
func (s *AppState) ResumeLastActivityAsync() {
	if s.harness == nil {
		s.ErrorBanner = "Harness 尚未初始化"
		return
	}
	snap := s.captureTutorContext()
	s.launchOp("正在恢复上次学习…", func(h *engine.Harness, ctx context.Context) {
		var (
			view       pedagogy.ActivitySessionView
			resumeErr  error
			selectedBy = "session"
		)
		if snap.SessionID != "" {
			view, resumeErr = h.ResumeActivity(snap.SessionID)
		}
		if strings.TrimSpace(view.ActivityID) == "" {
			activities, listErr := h.ListActivities(memory.ActivityFilter{SourceID: snap.SourceID})
			if listErr != nil {
				s.postFail("读取可恢复活动失败", listErr)
				return
			}
			if len(activities) == 0 {
				if resumeErr != nil {
					s.postFail("恢复上次学习失败", resumeErr)
				} else {
					s.postFail("恢复上次学习失败", fmt.Errorf("当前资料还没有可恢复的活动"))
				}
				return
			}
			view, resumeErr = h.ResumeActivity(activities[0].ID)
			selectedBy = "source"
		}
		if resumeErr != nil {
			s.postFail("恢复上次学习失败", resumeErr)
			return
		}
		_ = selectedBy
		applyPersistedExamIndexToView(&view)
		bundle, err := collectTutorActivityBundle(h, view)
		if err != nil {
			s.postFail("读取恢复活动失败", err)
			return
		}
		var (
			debrief *pedagogy.ExamDebrief
			plan    *pedagogy.ExamPlan
		)
		if view.Activity.Kind == memory.ActivityComprehensiveExam ||
			view.Activity.Kind == memory.ActivityFocusedExam ||
			view.Activity.Kind == memory.ActivityMockExam {
			switch view.Activity.Lifecycle {
			case memory.LifecyclePlanning:
				plan = decodePendingExamPlan(view.Activity)
			case memory.LifecycleSubmitted, memory.LifecycleGraded, memory.LifecycleClosed:
				if loaded, debriefErr := h.BuildExamDebrief(ctx, view.Activity.ID); debriefErr == nil {
					debrief = &loaded
				}
			}
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, false) {
				return
			}
			s.ActiveTab = TabWorkbench
			s.applyTutorActivityBundleInternal(bundle, "", "", "", "")
			s.TutorResumeAvailable = false
			s.TutorResumeSummary = "已恢复：" + view.Activity.Title
			if plan != nil {
				s.PendingExamPlan = plan
				s.PendingExamActivityID = view.Activity.ID
			}
			if debrief != nil {
				s.LatestExamDebrief = debrief
			}
			s.Traces = traces
			s.StatusBanner = resumeStateStatus(view.ResumeState)
			s.Messages = append(s.Messages, s.newMessage(
				"system",
				"已恢复上次学习",
				fmt.Sprintf("已恢复《%s》：草稿、题位、标记与待处理状态均已还原。", view.Activity.Title),
				"继续",
			))
		})
	})
}

// SetPersonalTargetTagAsync 仅保存个人目标标记，不改动客观成绩与状态。
func (s *AppState) SetPersonalTargetTagAsync(targetID string, tag memory.PersonalTag, note string) {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		s.ErrorBanner = "目标 ID 不能为空"
		return
	}
	snap := s.captureTutorContext()
	s.launchOp("正在保存个人目标标记…", func(h *engine.Harness, ctx context.Context) {
		if err := h.SetPersonalTargetTag(targetID, tag, strings.TrimSpace(note)); err != nil {
			s.postFail("保存个人目标标记失败", err)
			return
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			s.Traces = traces
			if s.SelectedSourceID == snap.SourceID {
				s.RefreshTargetsInternal()
				if s.SelectedTargetID == targetID {
					_ = s.refreshTutorRecordsInternal(s.SelectedTargetID, s.activeActivityIDInternal())
				}
			}
			s.StatusBanner = "个人目标标记已保存；客观成绩与状态保持不变。"
		})
	})
}

// SetWeaknessPersonalArchivedAsync 仅切换个人归档显示，不关闭客观盲区。
func (s *AppState) SetWeaknessPersonalArchivedAsync(weaknessID string, archived bool) {
	weaknessID = strings.TrimSpace(weaknessID)
	if weaknessID == "" {
		s.ErrorBanner = "盲区 ID 不能为空"
		return
	}
	snap := s.captureTutorContext()
	s.launchOp("正在更新盲区个人归档…", func(h *engine.Harness, ctx context.Context) {
		if err := h.SetWeaknessPersonalArchived(weaknessID, archived); err != nil {
			s.postFail("更新盲区个人归档失败", err)
			return
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, false) {
				return
			}
			s.refreshWeaknessesInternal()
			s.refreshRecommendationInternal("")
			s.Traces = traces
			if archived {
				s.StatusBanner = "已做个人归档；客观盲区状态与历史成绩保持不变。"
			} else {
				s.StatusBanner = "已取消个人归档；客观记录保持不变。"
			}
		})
	})
}

func appealStatusLabel(status memory.AppealStatus) string {
	switch status {
	case memory.AppealOverturned:
		return "申诉改判"
	case memory.AppealItemVoided:
		return "该题作废"
	case memory.AppealUpheld:
		return "维持原判"
	case memory.AppealFailedRetryable:
		return "复核暂未完成"
	default:
		return "申诉待复核"
	}
}

// FileAndResolveAppealAsync 对历史评分发起正式申诉，并立即运行一次独立复核。
func (s *AppState) FileAndResolveAppealAsync(itemID, attemptID, reason string) {
	itemID = strings.TrimSpace(itemID)
	attemptID = strings.TrimSpace(attemptID)
	reason = strings.TrimSpace(reason)
	s.AppealItemID = itemID
	s.AppealAttemptID = attemptID
	s.AppealReasonInput = reason
	if itemID == "" {
		s.ErrorBanner = "申诉缺少题目 ID"
		return
	}
	if reason == "" {
		s.ErrorBanner = "请填写申诉理由"
		return
	}
	s.AppealStatusNote = "申诉已提交，正在独立复核…"
	snap := s.captureTutorContext()
	s.launchOp("正在进行独立复核…", func(h *engine.Harness, ctx context.Context) {
		item, err := h.Store().GetActivityItem(itemID)
		if err != nil {
			s.postFinish(func() {
				s.ErrorBanner = "发起申诉失败：" + err.Error()
				s.AppealStatusNote = "申诉未能提交"
			})
			return
		}
		appeal, err := h.FileAppeal(ctx, pedagogy.FileAppealRequest{
			ActivityID:      item.ActivityID,
			ItemID:          item.ID,
			AttemptID:       attemptID,
			StudentReason:   reason,
			ReviewOldAnswer: true,
		})
		if err != nil {
			s.postFinish(func() {
				s.ErrorBanner = "发起申诉失败：" + err.Error()
				s.AppealStatusNote = "申诉未能提交"
			})
			return
		}
		commit, resolveErr := h.ResolveAppeal(ctx, pedagogy.ResolveAppealRequest{
			AppealID:          appeal.ID,
			IndependentReview: true,
		})
		if resolveErr != nil && strings.TrimSpace(commit.Appeal.ID) == "" {
			s.postFinish(func() {
				s.ErrorBanner = "独立复核失败：" + resolveErr.Error()
				s.AppealStatusNote = "复核暂未完成，可稍后重试"
				s.AppealAttemptID = appeal.AttemptID
			})
			return
		}
		resolvedAppeal := commit.Appeal
		if resolvedAppeal.ID == "" {
			if loaded, loadErr := h.Store().GetGradeAppeal(appeal.ID); loadErr == nil {
				resolvedAppeal = loaded
			} else {
				resolvedAppeal = appeal
			}
		}
		activity, activityErr := h.GetActivity(item.ActivityID)
		items, itemsErr := h.ListActivityItems(item.ActivityID)
		if activityErr != nil || itemsErr != nil {
			s.postFinish(func() {
				s.ErrorBanner = "申诉已处理，但刷新活动状态失败"
				s.AppealAttemptID = resolvedAppeal.AttemptID
				s.AppealStatusNote = appealStatusLabel(resolvedAppeal.Status)
			})
			return
		}
		var debrief *pedagogy.ExamDebrief
		if activity.Kind == memory.ActivityComprehensiveExam ||
			activity.Kind == memory.ActivityFocusedExam ||
			activity.Kind == memory.ActivityMockExam {
			if loaded, debriefErr := h.BuildExamDebrief(ctx, activity.ID); debriefErr == nil {
				debrief = &loaded
			}
		}
		traces := h.RecentTraces(50)
		s.postFinish(func() {
			if !s.matchesTutorContext(snap, true) {
				return
			}
			s.ActiveActivity = &activity
			s.ActiveItems = items
			s.LatestExamDebrief = debrief
			s.AppealItemID = item.ID
			s.AppealAttemptID = resolvedAppeal.AttemptID
			s.AppealStatusNote = appealStatusLabel(resolvedAppeal.Status)
			if resolveErr != nil {
				s.ErrorBanner = "复核暂未完成：" + resolveErr.Error()
			} else {
				s.ErrorBanner = ""
			}
			body := "独立复核结果：" + s.AppealStatusNote + "。"
			if strings.TrimSpace(resolvedAppeal.ReviewerRationale) != "" {
				body += "\n\n" + resolvedAppeal.ReviewerRationale
			}
			if resolvedAppeal.NewScore != resolvedAppeal.PriorScore ||
				resolvedAppeal.Status == memory.AppealOverturned ||
				resolvedAppeal.Status == memory.AppealItemVoided {
				body += fmt.Sprintf("\n\n成绩变化：%.2f → %.2f。", resolvedAppeal.PriorScore, resolvedAppeal.NewScore)
			}
			body += "\n\n原有求助事实按原记录保留。"
			s.Messages = append(s.Messages, s.newMessage(
				"system",
				"申诉复核",
				body,
				s.AppealStatusNote,
			))
			s.Traces = traces
			s.refreshWeaknessesInternal()
			_ = s.refreshTutorRecordsInternal(s.SelectedTargetID, activity.ID)
			s.refreshRecommendationInternal("")
			s.StatusBanner = "申诉复核完成：" + s.AppealStatusNote + "。"
		})
	})
}
