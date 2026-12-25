package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/memory"
)

func courseContextTwoMaterials(t *testing.T) (*AppState, memory.Source, memory.Source, memory.LearningTarget) {
	t.Helper()
	st := openArchiveTestState(t, t.TempDir())
	first := importCourseTestMaterial(t, st, "2.1.1-01 机器学习（一）.md", "# 第1章\n\n梯度下降通过反复下山寻找损失最低点。\n")
	second := importCourseTestMaterial(t, st, "2.1.2-01 机器学习（二）.md", "# 第1章\n\n标准化只在训练集上拟合均值和方差，再应用到测试集。\n")
	target := firstActiveTarget(t, st, second.ID)
	st.SelectSession(latestStudySessionFor(t, st, second.ID).ID)
	st.SelectTarget(target.ID)
	st.recordStudy(st.ActiveSession.ID, memory.StudyTurn{
		TargetID: target.ID, Version: target.SemanticVersion,
		Question: "标准化为什么只用训练集拟合？", Reply: "避免测试集信息泄漏，评估更可靠。", Title: "私人老师",
	})
	return st, first, second, target
}

func TestCourseNavigationRefusalStaysAndKeepsQuestion(t *testing.T) {
	st, _, second, _ := courseContextTwoMaterials(t)
	phrase := "先别切到上一份课件，继续说"
	st.FreeAskQuestion = phrase
	if st.navigateCourse(phrase) {
		t.Fatal("negated navigation must not switch material")
	}
	if st.SelectedSourceID != second.ID || st.FreeAskQuestion != phrase {
		t.Fatalf("refusal changed material or draft: src=%q draft=%q", st.SelectedSourceID, st.FreeAskQuestion)
	}
	before := len(st.Messages)
	st.submitChat(false)
	settle(st)
	if st.SelectedSourceID != second.ID || len(st.Messages) != before+2 {
		t.Fatalf("should continue on current material: src=%q messages=%d before=%d err=%q", st.SelectedSourceID, len(st.Messages), before, st.ErrorBanner)
	}
	if m := lastMessage(st); m.Study == nil || m.Study.Question != phrase {
		t.Fatalf("question lost or rewritten: %+v", m.Study)
	}
}

func TestCourseNavigationWithTaskCommitsOnlyOnceAfterSuccess(t *testing.T) {
	st, first, _, _ := courseContextTwoMaterials(t)
	task := "帮我总结重点"
	phrase := "切到上一份课件，" + task
	st.FreeAskQuestion = phrase
	st.submitChat(false)
	settle(st)
	if st.SelectedSourceID != first.ID {
		t.Fatalf("navigation did not switch: %q err=%q", st.SelectedSourceID, st.ErrorBanner)
	}
	if st.ActiveSession == nil {
		t.Fatal("missing active session after navigation")
	}
	events, err := st.harness.Store().ListEvents(st.ActiveSession.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	tasks, whole := 0, 0
	for _, ev := range events {
		if ev.EventType != memory.StudyTurnEvent {
			continue
		}
		var turn memory.StudyTurn
		if json.Unmarshal([]byte(ev.PayloadJSON), &turn) != nil {
			continue
		}
		if turn.Question == task {
			tasks++
		}
		if turn.Question == phrase {
			whole++
		}
	}
	if tasks != 1 || whole != 0 {
		t.Fatalf("task should commit once after switch: task=%d whole=%d", tasks, whole)
	}
	if m := lastMessage(st); m.Study == nil || m.Study.Question != task {
		t.Fatalf("last turn wrong: %+v", m.Study)
	}

	// Failure must keep the complete question and stay on the current material.
	failed := "切到机器学习（九），帮我总结重点"
	st.FreeAskQuestion = failed
	beforeMessages := len(st.Messages)
	beforeEvents, _ := st.harness.Store().ListEvents(st.ActiveSession.ID, 0)
	sourceBefore := st.SelectedSourceID
	st.submitChat(false)
	settle(st)
	if st.SelectedSourceID != sourceBefore || st.FreeAskQuestion != failed || len(st.Messages) != beforeMessages {
		t.Fatalf("failed navigation changed state: src=%q draft=%q msgs=%d/%d", st.SelectedSourceID, st.FreeAskQuestion, len(st.Messages), beforeMessages)
	}
	afterEvents, _ := st.harness.Store().ListEvents(st.ActiveSession.ID, 0)
	if len(afterEvents) != len(beforeEvents) {
		t.Fatalf("failed navigation unexpectedly wrote events: %d -> %d", len(beforeEvents), len(afterEvents))
	}
}

func TestCourseExplicitRestrictionOverridesRecallAndKeepsAllowedCitation(t *testing.T) {
	st, first, second, target := courseContextTwoMaterials(t)
	firstTarget := firstActiveTarget(t, st, first.ID)
	firstSession := latestStudySessionFor(t, st, first.ID)
	if _, err := st.harness.Store().AppendStudyTurn(firstSession.ID, memory.StudyTurn{
		TargetID: firstTarget.ID, Version: firstTarget.SemanticVersion,
		Question: "我在机器学习（一）里举例：玻璃风铃872用来记住标准化。",
		Reply:    "这是你在上一份资料里留下的比喻。", Title: "私人老师",
	}); err != nil {
		t.Fatal(err)
	}
	restricted := "不要参考机器学习（一）里我说的例子，只用本页解释测试集"
	if !courseContextRestricted(restricted) || !courseContextRestricted("只用本页解释测试集") {
		t.Fatal("explicit restriction not recognized")
	}
	if courseContextRestricted("不用标准化的 KNN 题") {
		t.Fatal("content wording must not trigger reference restriction")
	}
	if got := st.courseHistory(restricted); len(got) != 0 {
		t.Fatalf("restricted question leaked course history: %+v", got)
	}
	if got := st.archiveHistory(target, restricted); len(got) != 0 {
		t.Fatalf("restricted question leaked archive: %+v", got)
	}
	req := st.newFollowUpRequest(restricted, false, false)
	combined := historyText(req.History) + historyText(req.StudyReferences)
	if strings.Contains(combined, "玻璃风铃872") || strings.Contains(combined, "上一份资料") {
		t.Fatalf("restricted request leaked previous material: %s", combined)
	}

	allowed := "对照机器学习（一）里我说的例子"
	reqAllowed := st.newFollowUpRequest(allowed, false, false)
	allowedText := historyText(reqAllowed.History) + historyText(reqAllowed.StudyReferences)
	if !strings.Contains(allowedText, "玻璃风铃872") || !strings.Contains(allowedText, "机器学习（一）") {
		t.Fatalf("explicitly allowed citation missing: %s", allowedText)
	}
	_ = second
}

func TestCourseOtherMaterialUndiscussedPageUsesCurrentOriginal(t *testing.T) {
	st, first, _, target := courseContextTwoMaterials(t)
	firstTarget := firstActiveTarget(t, st, first.ID)
	firstSession := latestStudySessionFor(t, st, first.ID)
	if _, err := st.harness.Store().AppendStudyTurn(firstSession.ID, memory.StudyTurn{
		TargetID: firstTarget.ID, Version: firstTarget.SemanticVersion,
		Question: "旧笔记问题", Reply: "MARK37_NOTE_REPLY", Title: "私人老师",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.harness.Store().AppendStudyTurn(firstSession.ID, memory.StudyTurn{
		TargetID: firstTarget.ID, Version: firstTarget.SemanticVersion,
		Question: "笔记：第37页 MARK37_NOTE", Reply: "MARK37_NOTE", Title: "私人老师",
	}); err != nil {
		t.Fatal(err)
	}
	store := st.harness.Store()
	savePages := func(prefix string) {
		t.Helper()
		if err := store.SaveChunks(first.ID, []memory.Chunk{
			{ID: "first-p37", SourceID: first.ID, Seq: 1, Heading: "第 37 页", PageNo: 37, Content: prefix + " 本页原始正文：标准化只用训练集拟合均值和方差。"},
			{ID: "first-p38", SourceID: first.ID, Seq: 2, Heading: "第 38 页", PageNo: 38, Content: "MARK38_UNRELATED 无关页内容。"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	savePages("MARK37_ORIGINAL")

	req := st.newFollowUpRequest("机器学习（一）第37页讲了什么？", false, false)
	joined := historyText(req.History) + historyText(req.StudyReferences)
	for _, want := range []string{"MARK37_ORIGINAL", "第37页", "标准化只用训练集拟合均值和方差", "当前有效原文"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("page evidence missing %q: %s", want, joined)
		}
	}
	for _, bad := range []string{"MARK37_NOTE", "MARK38_UNRELATED"} {
		if strings.Contains(joined, bad) {
			t.Fatalf("page request returned unrelated or note content %q: %s", bad, joined)
		}
	}

	savePages("MARK37_UPDATED")
	reqUpdated := st.newFollowUpRequest("机器学习（一）第37页讲了什么？", false, false)
	updated := historyText(reqUpdated.History) + historyText(reqUpdated.StudyReferences)
	if !strings.Contains(updated, "MARK37_UPDATED") || strings.Contains(updated, "MARK37_ORIGINAL") {
		t.Fatalf("page evidence not from current version: %s", updated)
	}

	missing := st.newFollowUpRequest("机器学习（一）第99页讲了什么？", false, false)
	missingText := historyText(missing.History) + historyText(missing.StudyReferences)
	if strings.Contains(missingText, "MARK37_NOTE") || strings.Contains(missingText, "MARK37_UPDATED") || strings.Contains(missingText, "MARK37_NOTE_REPLY") {
		t.Fatalf("missing page fell back to notes or other pages: %s", missingText)
	}

	blocked := st.newFollowUpRequest("不要参考机器学习（一）第37页，只用本页解释测试集", false, false)
	blockedText := historyText(blocked.History) + historyText(blocked.StudyReferences)
	if strings.Contains(blockedText, "MARK37_UPDATED") || strings.Contains(blockedText, "MARK37_NOTE") {
		t.Fatalf("restricted page request leaked content: %s", blockedText)
	}

	st.ActiveActivity = &memory.Activity{Kind: memory.ActivityComprehensiveExam, HelpPolicy: memory.HelpNoHelpDuringExam}
	if h, refs := st.learningContext(target, "机器学习（一）第37页讲了什么？"); len(h) != 0 || len(refs) != 0 {
		t.Fatalf("exam isolation bypassed: %v %v", h, refs)
	}
	if got := st.coursePageEvidence("机器学习（一）第37页讲了什么？"); len(got) != 0 {
		t.Fatalf("exam isolation leaked page evidence: %+v", got)
	}
}
