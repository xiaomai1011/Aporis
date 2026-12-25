package main

import (
	"context"
	"strings"

	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
)

func wantsPractice(question string) bool {
	_, ok := pedagogy.PlanPractice(question)
	return ok
}

// Enter never cancels an answer. An empty or ineligible interruption leaves
// both the current operation and the draft alone.
func (s *AppState) submitChat(interrupt bool) {
	if strings.TrimSpace(s.FreeAskQuestion) == "" {
		return
	}
	if s.Busy && (!interrupt || !s.interruptChat()) {
		return
	}
	wbChatScroll.Y = wbChatScroll.MaxY
	s.sendStudyQuestion()
}

// offlineLocalCodeOnly recognizes a pure local code run under an explicit
// offline instruction. Explanation requests or any outbound risk keep the
// existing draft-preserving offline guard instead.
func (s *AppState) offlineLocalCodeOnly(q string) (string, bool) {
	if s == nil || !s.studying() {
		return "", false
	}
	start := strings.Index(q, "```")
	if start < 0 {
		return "", false
	}
	rest := q[start+3:]
	end := strings.Index(rest, "```")
	if end < 0 {
		return "", false
	}
	outside := q[:start] + " " + rest[end+3:]
	lower := strings.ToLower(outside)
	for _, k := range []string{"不要解释", "不用解释", "无需解释", "别解释", "不要说明"} {
		if strings.Contains(lower, k) {
			lower = ""
			break
		}
	}
	if lower != "" {
		for _, k := range []string{"解释", "讲解", "说明", "为什么", "什么意思", "含义"} {
			if strings.Contains(lower, k) {
				return "", false
			}
		}
	}
	stripOffline := func(text string) string {
		text = offlineTurnRule.ReplaceAllString(text, " ")
		return offlineTurnBare.ReplaceAllString(text, " ")
	}
	cleaned := strings.ToLower(stripOffline(outside))
	for _, k := range []string{
		"联网", "上网", "网络", "外网", "互联网", "搜索", "搜一下", "查一下", "查证", "核实",
		"发送", "发出", "上传", "分享", "邮件", "远程", "请求", "调用", "接口", "api", "http",
		"internet", "web", "network", "online", "request", "upload", "send", "remote",
	} {
		if strings.Contains(cleaned, k) {
			return "", false
		}
	}
	// Route the student's original wording unchanged. The local code whitelist
	// only applies when the study path is active and a selected target will
	// enter the existing local-code FollowUpTutorAsync route directly.
	plan := pedagogy.PlanStudy(context.Background(), nil, q, false)
	if plan.Tool != "code" || strings.TrimSpace(plan.Code) == "" {
		return "", false
	}
	if query, unavailable := s.searchPlan(q); query != "" || unavailable {
		return "", false
	}
	target, ok := s.wbSelectedTarget()
	if !ok || target.SourceID != strings.TrimSpace(s.SelectedSourceID) {
		return "", false
	}
	if _, ok := s.currentTutorItem(); ok {
		return "", false
	}
	if s.PendingHelpConfirm || s.activeChat != nil {
		return "", false
	}
	return q, true
}

// Button and keyboard calls share this dispatch, including all activity guards.
func (s *AppState) sendStudyQuestion() {
	q := strings.TrimSpace(s.FreeAskQuestion)
	if s.Busy || q == "" {
		return
	}
	if turnRequiresOffline(q) {
		localQ, ok := s.offlineLocalCodeOnly(q)
		if !ok {
			// Keep the draft and stop before navigation, practice or any model
			// call. This is a per-turn instruction, never a global setting.
			notice := "已按你的要求保持本轮离线：没有向模型或网络发送任何请求。原话仍保留在输入框，修改后可再发送。"
			s.ErrorBanner = ""
			s.StatusBanner = notice
			s.Messages = append(s.Messages, s.newMessage("system", "保持离线", notice, "未发送"))
			return
		}
		// Pure local code enters the existing local-code route directly; never
		// navigate, open practice, or fall back to an ordinary model answer.
		s.FollowUpTutorAsync(localQ, false, false)
		return
	}
	if s.studying() {
		s.practiceOpen = false
		navigated := false
		if nav, task, ok := splitCourseNavigation(q); ok && task != "" {
			if !s.navigateCourse(nav) {
				// Keep the full question untouched on the original material.
				return
			}
			navigated = true
			q = task
			s.FreeAskQuestion = q
		}
		if !navigated && (s.navigateCourse(q) || s.returnToQuestion(q)) {
			return
		}
		target := s.guideTarget(q)
		if plan, ok := pedagogy.PlanPractice(q); ok {
			if plan.Tool == pedagogy.StudyPlanPaper {
				s.ExamNaturalInput = q
				s.ExamSelectedTargetIDs = map[string]bool{}
				if target != "" {
					s.ExamSelectedTargetIDs[target] = true
				}
				s.FreeAskQuestion = ""
				qrShowExamPlanner = true
				s.switchTab(TabQuickRef)
				return
			}
			s.beginPractice(target, true)
			return
		}
		if target != "" && target != s.SelectedTargetID && s.FreeAskExcerpt == "" {
			s.SelectTarget(target)
		}
	}
	if s.ActiveActivity != nil || s.studying() {
		s.FollowUpTutorAsync(q, false, false)
	} else {
		s.FreeAskAsync()
	}
}

type practicePosition struct {
	activity, target, question, excerpt, request string
	page                                         int
}

func (s *AppState) beginPractice(target string, requested bool) {
	if !s.studying() || s.Busy {
		return
	}
	s.practiceOpen = false
	// The study draft is not an answer. Restore it only after that same
	// exercise exits. A typed request itself is consumed on success.
	pos := practicePosition{target: s.SelectedTargetID, question: s.FreeAskQuestion, excerpt: s.FreeAskExcerpt, page: s.PDFPage}
	if requested {
		pos.request = strings.TrimSpace(s.FreeAskQuestion)
		pos.question, pos.excerpt = "", ""
	}
	s.startPracticeForTarget(target, false, pos)
}

func (s *AppState) canFinishPractice() bool {
	a := s.ActiveActivity
	if a == nil || !s.activeActivityBelongsToCurrentSession() {
		return false
	}
	return a.Lifecycle == memory.LifecycleGraded || (a.Lifecycle == memory.LifecycleActive &&
		(a.Kind == memory.ActivitySinglePractice || a.Kind == memory.ActivitySingleDiagnostic) && a.RevealPolicy != memory.RevealAfterSubmit)
}

// Close just the selected activity. Never convert a cancelled question to
// an incorrect answer, and never release a live exam or pending grading.
func (s *AppState) finishPractice() {
	if s.Busy || !s.canFinishPractice() {
		return
	}
	id := s.ActiveActivity.ID
	if err := s.harness.Store().UpdateActivityState(memory.Activity{ID: id, Lifecycle: memory.LifecycleClosed}); err != nil {
		s.ErrorBanner = "未能结束练习：" + err.Error()
		return
	}
	pos := s.practiceReturn
	s.practiceReturn = practicePosition{}
	s.clearTutorActivityInternal(true)
	s.bumpTutorEpoch()
	s.LatestExamDebrief = nil
	s.TeachingMode = memory.ModeExplain
	s.CurrentHintLevel = 0
	s.FreeAskQuestion, s.FreeAskExcerpt = "", ""
	wbComposerMode = "auto"
	if pos.activity == id && tutorTargetExists(s.Targets, pos.target) {
		s.SelectTarget(pos.target)
		if s.PDFFileAvailable && pos.page > 0 && pos.page != s.PDFPage {
			s.JumpPDFPage(pos.page)
		}
		s.FreeAskQuestion, s.FreeAskExcerpt = pos.question, pos.excerpt
	} else {
		s.resumeStudy()
	}
	s.StatusBanner = ""
}
