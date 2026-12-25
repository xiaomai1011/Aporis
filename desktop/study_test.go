package main

import (
	"strings"
	"testing"

	hctx "github.com/xiaomai1011/Aporis/core/context"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

func TestStudyResumeScopeAndReview(t *testing.T) {
	resetDesktopUIState(t)
	dir := t.TempDir()
	cfg := DefaultAppConfig(dir)
	cfg.WebSearchEnabled = false
	cfg.WebSearchProvider = "off"
	if err := SaveAppConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	open := func() *AppState {
		st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		settle(st)
		return st
	}
	st := open()
	targets := importAndExpandTutorTargets(t, st)
	first, other := targets[len(targets)-1], targets[0]
	st.SelectTarget(first.ID)
	session := st.ActiveSession.ID
	st.ExplainSelectedTargetAsync(true)
	settle(st)
	if st.ErrorBanner != "" || lastMessage(st).Study == nil || lastMessage(st).Study.Question != "" {
		t.Fatal("missing standalone explanation", st.ErrorBanner)
	}
	st.FreeAskExcerpt = "等权规则"
	st.FollowUpTutorAsync("我选前三个。", false, false)
	settle(st)
	if st.ErrorBanner != "" || lastMessage(st).Study == nil || lastMessage(st).Study.Excerpt != "等权规则" {
		t.Fatal(st.ErrorBanner, lastMessage(st))
	}
	req := st.newFollowUpRequest("再讲一次", false, false)
	if !req.Study || len(req.History) != 3 || req.History[0].Role != llm.RoleAssistant || req.History[1].Role != llm.RoleUser || req.History[2].Role != llm.RoleAssistant || !strings.Contains(req.History[1].Content, "我选前三个。") || strings.Contains(req.History[1].Content, "再讲一次") {
		t.Fatal(req)
	}
	id := lastMessage(st).StudyID
	st.toggleStudyReview(id)
	if st.pendingStudy() == nil {
		t.Fatal("manual review missing")
	}
	st.SelectTarget(other.ID)
	if st.pendingStudy() == nil || st.pendingStudy().Study.TargetID != first.ID || len(st.newFollowUpRequest("另一个", false, false).History) != 0 {
		t.Fatal("pending reminder should be found across points without leaking history")
	}
	st.SelectTarget(first.ID)
	st.StartNewSourceSession(st.SelectedSourceID)
	if st.pendingStudy() != nil || len(st.studyHistory(first)) > 0 {
		t.Fatal("history leaked across sessions")
	}
	st.SelectSession(session)
	if st.pendingStudy() == nil {
		t.Fatal("missing review after switching sessions")
	}
	st.FollowUpTutorAsync("为什么？", false, false)
	settle(st)
	if st.ErrorBanner != "" {
		t.Fatal(st.ErrorBanner)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	if st.ActiveSession.ID != session || st.SelectedTargetID != first.ID || len(st.studyHistory(first)) != 5 || st.pendingStudy() == nil {
		t.Fatalf("wrong lesson after restart: %q %q %d", st.ActiveSession.ID, st.SelectedTargetID, len(st.studyHistory(first)))
	}
	tt := newHeadlessTester(t, st, true)
	if err := tt.Click("笔记"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	assertHeadlessFrame(t, tt, "学习笔记", "不再提醒", "接着学")
	if err := tt.Click("看课件"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !wbRightOpen || wbRightTab != "source" {
		t.Fatal("source did not replace open notes")
	}
	if err := tt.Click("笔记"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("不再提醒"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if st.pendingStudy() != nil {
		t.Fatal("dismissed note still pending")
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	if st.pendingStudy() != nil || len(st.studyHistory(first)) != 5 {
		t.Fatal("review state lost or original events overwritten")
	}
	st.toggleStudyReview(id)
	if st.pendingStudy() == nil {
		t.Fatal("could not restore reminder")
	}
	st.ActiveActivity = &memory.Activity{Lifecycle: memory.LifecycleActive}
	if req := st.newFollowUpRequest("考试", false, false); req.Study || len(req.History) != 0 || st.pendingStudy() != nil {
		t.Fatal("notes leaked into exercise")
	}
}

func TestStudyCrossPointReturnResumeAndVersion(t *testing.T) {
	resetDesktopUIState(t)
	dir := t.TempDir()
	cfg := DefaultAppConfig(dir)
	cfg.WebSearchEnabled = false
	cfg.WebSearchProvider = "off"
	if err := SaveAppConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	open := func() *AppState {
		st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		settle(st)
		return st
	}
	st := open()
	targets := importAndExpandTutorTargets(t, st)
	first, other := targets[len(targets)-1], targets[0]
	if first.ID == other.ID {
		t.Fatal("need two different targets")
	}
	st.SelectTarget(first.ID)
	session := st.ActiveSession.ID
	st.ExplainSelectedTargetAsync(true)
	settle(st)
	st.FollowUpTutorAsync("为什么算距离前要标准化，留到下次。", false, false)
	settle(st)
	pending := st.pendingStudy()
	if pending == nil || !strings.Contains(st.studyReminder(pending), "标准化") {
		t.Fatalf("explicit later question missing: %+v", pending)
	}

	// Switch to another knowledge point and ask there. History stays isolated
	// while the pending question remains recoverable in the same session.
	st.SelectTarget(other.ID)
	st.FollowUpTutorAsync("这个二维图是怎么来的？", false, false)
	settle(st)
	if st.ErrorBanner != "" {
		t.Fatal(st.ErrorBanner)
	}
	if st.pendingStudy() == nil || st.pendingStudy().Study.TargetID != first.ID {
		t.Fatal("pending question lost after switching points")
	}
	if len(st.studyHistory(other)) == 0 || strings.Contains(historyText(st.studyHistory(other)), "标准化") {
		t.Fatal("history leaked across knowledge points")
	}
	firstVisible := false
	for i := range st.Messages {
		if st.Messages[i].Study != nil && st.Messages[i].Study.TargetID == first.ID {
			firstVisible = st.studyVisible(&st.Messages[i])
		}
	}
	if !firstVisible {
		t.Fatal("other valid point in the same session should stay browsable")
	}

	// Explicit return only moves position and fills an editable draft.
	st.FreeAskQuestion = "保留当前输入"
	before := len(st.Messages)
	if st.returnToQuestion("不要回到刚才留下的问题") {
		t.Fatal("negative request must not trigger")
	}
	if st.SelectedTargetID != other.ID || st.FreeAskQuestion != "保留当前输入" {
		t.Fatal("negative request changed position or draft")
	}
	if !st.returnToQuestion("回到刚才留下的问题") {
		t.Fatal("explicit return request was not handled")
	}
	if st.SelectedTargetID != first.ID || st.Busy || len(st.Messages) != before {
		t.Fatal("return switched wrong target, sent a message, or started a request")
	}
	if !strings.Contains(st.FreeAskQuestion, "标准化") || !strings.Contains(st.FreeAskQuestion, "上次留下的问题是") {
		t.Fatalf("editable draft missing specific question: %q", st.FreeAskQuestion)
	}

	// Extra conditions in a return request stay in the editable draft and are
	// never sent on the student's behalf.
	st.FreeAskQuestion = "继续上次的问题，这次请用 Python 演示"
	st.sendStudyQuestion()
	if st.Busy || len(st.Messages) != before || !strings.Contains(st.FreeAskQuestion, "标准化") || !strings.Contains(st.FreeAskQuestion, "Python") {
		t.Fatalf("return request lost new condition or sent a message: busy=%t messages=%d draft=%q", st.Busy, len(st.Messages), st.FreeAskQuestion)
	}

	// 接着学 uses resumeReminder to switch back and reuse continueQuestion.
	st.SelectTarget(other.ID)
	st.FreeAskQuestion = ""
	if st.resumeReminder(pending); st.SelectedTargetID != first.ID || !strings.Contains(st.FreeAskQuestion, "标准化") || len(st.Messages) != before {
		t.Fatal("resumeReminder did not switch back with an editable draft")
	}

	// An active exercise keeps its draft and blocks study return helpers.
	st.ActiveActivity = &memory.Activity{Lifecycle: memory.LifecycleActive, SessionID: session}
	st.AnswerInput = "活动草稿"
	st.FreeAskQuestion = "保留草稿"
	if st.pendingStudy() != nil || st.returnToQuestion("回到刚才留下的问题") || st.FreeAskQuestion != "保留草稿" || st.AnswerInput != "活动草稿" {
		t.Fatal("active activity draft or study boundary was touched")
	}
	st.resumeReminder(pending)
	if st.FreeAskQuestion != "保留草稿" || st.AnswerInput != "活动草稿" {
		t.Fatal("resumeReminder touched an active activity")
	}
	st.ActiveActivity = nil
	st.AnswerInput = ""
	st.FreeAskQuestion = ""

	// Restart reopens at the pending target even though a newer message exists
	// on another knowledge point.
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	if st.ActiveSession.ID != session || st.SelectedTargetID != first.ID || st.pendingStudy() == nil {
		t.Fatalf("restart did not prioritize pending question: %q %q", st.ActiveSession.ID, st.SelectedTargetID)
	}
	if len(st.Messages) == 0 || st.Messages[len(st.Messages)-1].Study == nil || st.Messages[len(st.Messages)-1].Study.TargetID != other.ID {
		t.Fatal("test setup expects newer message on the other point")
	}

	// Updating the target bumps its semantic version; stale messages must not
	// remain visible, pending, usable for return, or leak into history.
	stale := st.pendingStudy()
	if stale == nil {
		t.Fatal("missing pending after restart")
	}
	updated := first
	updated.Title = first.Title + "（新版）"
	if _, err := st.harness.Store().UpdateLearningTargetContent(updated); err != nil {
		t.Fatal(err)
	}
	st.RefreshTargetsInternal()
	if st.pendingStudy() != nil || len(st.studyHistory(first)) != 0 {
		t.Fatal("stale semantic version still produced pending or history")
	}
	for i := range st.Messages {
		m := &st.Messages[i]
		if m.Study != nil && m.Study.TargetID == first.ID && st.studyVisible(m) {
			t.Fatal("stale semantic version message remained visible")
		}
	}
	st.FreeAskQuestion = "保留草稿"
	if st.returnToQuestion("回到刚才留下的问题") || st.FreeAskQuestion != "保留草稿" {
		t.Fatal("stale pending question was returned")
	}
	st.resumeReminder(stale)
	if st.FreeAskQuestion != "保留草稿" {
		t.Fatal("stale reminder overwrote draft")
	}
}

func historyText(history []hctx.Turn) string {
	var b strings.Builder
	for _, turn := range history {
		b.WriteString(turn.Content)
		b.WriteByte('\n')
	}
	return b.String()
}

func TestStudyHistoryForQuestionCrossPointRelevance(t *testing.T) {
	resetDesktopUIState(t)
	dir := t.TempDir()
	cfg := DefaultAppConfig(dir)
	cfg.WebSearchEnabled = false
	cfg.WebSearchProvider = "off"
	if err := SaveAppConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	settle(st)
	targets := importAndExpandTutorTargets(t, st)
	first, other := targets[len(targets)-1], targets[0]
	if first.ID == other.ID {
		t.Fatal("need two different targets")
	}
	st.SelectTarget(first.ID)
	sessionID := st.ActiveSession.ID
	st.recordStudy(sessionID, memory.StudyTurn{
		TargetID: first.ID, Version: first.SemanticVersion,
		Question: "我把十三维叫蓝莓塔88号。标准化为什么有效，留到下次。",
		Reply:    "先记下这个叫法。", Title: "私人老师",
		Note: memory.StudyNote{Later: "标准化为什么有效，留到下次。"},
	})
	st.recordStudy(sessionID, memory.StudyTurn{
		TargetID: first.ID, Version: first.SemanticVersion,
		Question: "隐藏答案KEY是否混入", Reply: "不应进入历史", Title: "私人老师", OffTopic: true,
	})
	st.recordStudy(sessionID, memory.StudyTurn{
		TargetID: other.ID, Version: other.SemanticVersion,
		Question: "这个二维图是怎么来的？", Reply: "二维图来自投影。", Title: "私人老师",
	})

	// An unrelated question at another point keeps only its own recent pair.
	unrelated := st.studyHistoryForQuestion(other, "这个二维图是怎么来的？")
	if len(unrelated) == 0 || strings.Contains(historyText(unrelated), "蓝莓塔88号") || strings.Contains(historyText(unrelated), "隐藏答案KEY") {
		t.Fatalf("unrelated question pulled cross-point history: %+v", unrelated)
	}

	if got := historyText(st.studyHistoryForQuestion(other, "请再举一个新例子说明标准化")); strings.Contains(got, "蓝莓塔88号") {
		t.Fatal("generic example pulled an unrelated reminder")
	}

	// A reference to the learner's earlier wording brings a small, labelled
	// cross-point excerpt with provenance and never an off-topic hidden turn.
	cued := st.studyHistoryForQuestion(other, "沿用我刚才的叫法再讲一下这个二维图")
	text := historyText(cued)
	if !strings.Contains(text, "蓝莓塔88号") {
		t.Fatalf("referenced student wording missing: %+v", cued)
	}
	if strings.Contains(text, "隐藏答案KEY") {
		t.Fatal("off-topic hidden turn leaked into history")
	}
	if !strings.Contains(text, first.Title) || (first.SourceLocator != "" && !strings.Contains(text, first.SourceLocator)) {
		t.Fatalf("cross-point provenance missing: %+v", cued)
	}
	crossUsers := 0
	for _, turn := range cued {
		if turn.Role == llm.RoleUser && strings.Contains(turn.Content, "蓝莓塔88号") {
			crossUsers++
		}
	}
	if crossUsers != 1 {
		t.Fatalf("student wording should appear once as a user turn, got %d in %+v", crossUsers, cued)
	}

	st.recordStudy(sessionID, memory.StudyTurn{
		TargetID: other.ID, Version: other.SemanticVersion,
		Question: "请给二维图一个比喻", Reply: "临时例子，假设用风筝318表示这个投影。", Title: "私人老师",
	})
	back := st.studyHistoryForQuestion(first, "请跟刚才的投影例子对照一下。")
	backText := historyText(back)
	if !strings.Contains(backText, "蓝莓塔88号") || !strings.Contains(backText, "风筝318") {
		t.Fatalf("return to first point lost own wording or prior analogy: %+v", back)
	}
	if !strings.Contains(backText, other.Title) || (other.SourceLocator != "" && !strings.Contains(backText, other.SourceLocator)) {
		t.Fatalf("analogy provenance missing: %+v", back)
	}
	if len(back) > maxContextHistoryTurns+maxStudyCrossMessages {
		t.Fatalf("history is not bounded: %d", len(back))
	}

	// A new session cannot see the previous session's wording or analogy.
	st.StartNewSourceSession(st.SelectedSourceID)
	if got := st.studyHistoryForQuestion(first, "沿用刚才的叫法和投影例子"); len(got) != 0 {
		t.Fatalf("new session leaked previous history: %+v", got)
	}
}

func TestStudyHistoryForQuestionStaleVersionExcluded(t *testing.T) {
	resetDesktopUIState(t)
	dir := t.TempDir()
	cfg := DefaultAppConfig(dir)
	cfg.WebSearchEnabled = false
	cfg.WebSearchProvider = "off"
	if err := SaveAppConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	settle(st)
	targets := importAndExpandTutorTargets(t, st)
	first, other := targets[len(targets)-1], targets[0]
	if first.ID == other.ID {
		t.Fatal("need two different targets")
	}
	st.SelectTarget(first.ID)
	sessionID := st.ActiveSession.ID
	st.recordStudy(sessionID, memory.StudyTurn{
		TargetID: first.ID, Version: first.SemanticVersion,
		Question: "我把十三维叫蓝莓塔88号。标准化为什么有效，留到下次。",
		Reply:    "先记下这个叫法。", Title: "私人老师",
	})
	st.recordStudy(sessionID, memory.StudyTurn{
		TargetID: other.ID, Version: other.SemanticVersion,
		Question: "这个二维图是怎么来的？", Reply: "二维图来自投影。", Title: "私人老师",
	})
	if got := historyText(st.studyHistoryForQuestion(other, "沿用我刚才的叫法")); !strings.Contains(got, "蓝莓塔88号") {
		t.Fatal("fresh cross-point wording missing before version change")
	}
	updated := first
	updated.Title = first.Title + "（新版）"
	if _, err := st.harness.Store().UpdateLearningTargetContent(updated); err != nil {
		t.Fatal(err)
	}
	st.RefreshTargetsInternal()
	if got := historyText(st.studyHistoryForQuestion(other, "沿用我刚才的叫法")); strings.Contains(got, "蓝莓塔88号") {
		t.Fatalf("stale target version leaked into cross-point history: %s", got)
	}
	if got := historyText(st.studyHistoryForQuestion(first, "继续讲")); strings.Contains(got, "蓝莓塔88号") {
		t.Fatalf("stale current target history remained visible: %s", got)
	}
}
