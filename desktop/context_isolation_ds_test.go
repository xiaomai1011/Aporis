package main

import (
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/memory"
)

func TestContextIsolationExperimentReusesVisibleMessagesAndRespectsExclusions(t *testing.T) {
	st := openArchiveTestState(t, t.TempDir())
	targets := importAndExpandTutorTargets(t, st)
	target, other := targets[len(targets)-1], targets[0]
	if target.ID == other.ID {
		t.Fatal("need two different targets")
	}
	st.SelectTarget(target.ID)
	sessionID := st.ActiveSession.ID
	st.recordStudy(sessionID, memory.StudyTurn{
		TargetID: target.ID, Version: target.SemanticVersion,
		Question: "跑个 KNN 标准化对比实验", Reply: "已完成本地实验。", Title: "私人老师",
		Experiment: "已本地运行 Wine 数据集 KNN 实验：训练 124 个，测试 12 个。",
	})
	experimentID := lastMessage(st).StudyID
	req := st.newFollowUpRequest("上次的实验结果是什么", false, false)
	if !req.Study || !strings.Contains(req.PreviousExperiment, "训练 124 个") {
		t.Fatalf("same session/version experiment missing: %+v", req.PreviousExperiment)
	}

	// Another target in the same session must not see this experiment.
	st.SelectTarget(other.ID)
	if got := st.newFollowUpRequest("上次的实验结果是什么", false, false).PreviousExperiment; strings.Contains(got, "训练 124 个") {
		t.Fatalf("experiment leaked to another target: %q", got)
	}
	st.SelectTarget(target.ID)

	if !st.editDeskEntry(experimentID, "disable", "") {
		t.Fatal(st.ErrorBanner)
	}
	if got := st.newFollowUpRequest("上次的实验结果是什么", false, false).PreviousExperiment; strings.Contains(got, "训练 124 个") {
		t.Fatalf("disabled experiment leaked: %q", got)
	}
	if !st.editDeskEntry(experimentID, "enable", "") {
		t.Fatal(st.ErrorBanner)
	}
	if got := st.newFollowUpRequest("上次的实验结果是什么", false, false).PreviousExperiment; !strings.Contains(got, "训练 124 个") {
		t.Fatalf("re-enabled experiment missing: %q", got)
	}
	if !st.editDeskEntry(experimentID, "forget", "") {
		t.Fatal(st.ErrorBanner)
	}
	if got := st.newFollowUpRequest("上次的实验结果是什么", false, false).PreviousExperiment; strings.Contains(got, "训练 124 个") {
		t.Fatalf("forgotten experiment leaked: %q", got)
	}
}

func TestContextIsolationReviewItemsRespectsExclusionsAndRestrictions(t *testing.T) {
	st := openArchiveTestState(t, t.TempDir())
	targets := importAndExpandTutorTargets(t, st)
	target := targets[len(targets)-1]
	st.SelectTarget(target.ID)
	st.recordStudy(st.ActiveSession.ID, memory.StudyTurn{
		TargetID: target.ID, Version: target.SemanticVersion,
		Question: "待办测试问题", Reply: "先记下。", Title: "私人老师",
		Note: memory.StudyNote{Later: "待复习标记OMEGA"},
	})
	reviewID := lastMessage(st).StudyID
	if got := st.newFollowUpRequest("帮我复习待办", false, false).ReviewItems; !strings.Contains(got, "OMEGA") {
		t.Fatalf("review item missing: %q", got)
	}
	if got := st.newFollowUpRequest("只用本页帮我复习待办", false, false).ReviewItems; strings.Contains(got, "OMEGA") {
		t.Fatalf("restricted review request leaked history: %q", got)
	}
	if !st.editDeskEntry(reviewID, "disable", "") {
		t.Fatal(st.ErrorBanner)
	}
	if got := st.newFollowUpRequest("帮我复习待办", false, false).ReviewItems; strings.Contains(got, "OMEGA") {
		t.Fatalf("disabled review item leaked: %q", got)
	}
	if !st.editDeskEntry(reviewID, "enable", "") {
		t.Fatal(st.ErrorBanner)
	}
	if got := st.newFollowUpRequest("帮我复习待办", false, false).ReviewItems; !strings.Contains(got, "OMEGA") {
		t.Fatalf("re-enabled review item missing: %q", got)
	}
	if !st.editDeskEntry(reviewID, "forget", "") {
		t.Fatal(st.ErrorBanner)
	}
	if got := st.newFollowUpRequest("帮我复习待办", false, false).ReviewItems; strings.Contains(got, "OMEGA") {
		t.Fatalf("forgotten review item leaked: %q", got)
	}
}

func TestContextIsolationRestrictedQuestionDropsPreviousCrossLessonTurn(t *testing.T) {
	st, _, second, target := courseContextTwoMaterials(t)
	_ = second
	st.recordStudy(st.ActiveSession.ID, memory.StudyTurn{
		TargetID: target.ID, Version: target.SemanticVersion,
		Question: "当前页测试集为什么要留出验证集", Reply: "当前页正常内容MARK_CURRENT。", Title: "私人老师",
	})
	st.recordStudy(st.ActiveSession.ID, memory.StudyTurn{
		TargetID: target.ID, Version: target.SemanticVersion,
		Question: "对照机器学习（一）里我说的例子，玻璃风铃872是什么？",
		Reply:    "玻璃风铃872是你在机器学习（一）里用的比喻。", Title: "私人老师",
	})

	unrestricted := st.newFollowUpRequest("继续解释测试集", false, false)
	unrestrictedText := historyText(unrestricted.History) + historyText(unrestricted.StudyReferences)
	if !strings.Contains(unrestrictedText, "玻璃风铃872") || !strings.Contains(unrestrictedText, "MARK_CURRENT") {
		t.Fatalf("unrestricted recent history unexpectedly missing: %s", unrestrictedText)
	}

	// Unrestricted contrast: no ban and ordinary continuation keep same-page chat.
	for _, q := range []string{"解释测试集", "继续解释测试集"} {
		noBan := st.newFollowUpRequest(q, false, false)
		if got := historyText(noBan.History) + historyText(noBan.StudyReferences); !strings.Contains(got, "MARK_CURRENT") {
			t.Fatalf("unrestricted question %q dropped clean same-page turn: %s", q, got)
		}
	}
	// Narrow cross-material bans still keep clean same-page dialogue.
	for _, q := range []string{"不要参考机器学习（一），解释测试集", "只用本页解释测试集"} {
		req := st.newFollowUpRequest(q, false, false)
		combined := historyText(req.History) + historyText(req.StudyReferences)
		for _, bad := range []string{"玻璃风铃872", "机器学习（一）", "对照机器学习"} {
			if strings.Contains(combined, bad) {
				t.Fatalf("restricted question %q leaked %q: %s", q, bad, combined)
			}
		}
		if !strings.Contains(combined, "MARK_CURRENT") {
			t.Fatalf("question %q dropped clean same-page turn: %s", q, combined)
		}
	}
	// Explicit history bans and original-text-only requests drop all prior chat,
	// including clean same-page turns.
	for _, q := range []string{
		"不要引用历史，解释测试集",
		"只用本页原文解释测试集",
		"不要参考旧对话，解释测试集",
	} {
		req := st.newFollowUpRequest(q, false, false)
		combined := historyText(req.History) + historyText(req.StudyReferences)
		for _, bad := range []string{"玻璃风铃872", "机器学习（一）", "对照机器学习", "MARK_CURRENT"} {
			if strings.Contains(combined, bad) {
				t.Fatalf("strict question %q leaked %q: %s", q, bad, combined)
			}
		}
	}
}
