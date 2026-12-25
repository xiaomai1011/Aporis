package main

import (
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/memory"
)

func TestCourseNameConfigAndConservativeInference(t *testing.T) {
	cfg := DefaultAppConfig(t.TempDir())
	cfg.CourseNames = map[string]string{
		"override": "线性代数",
		"alone":    "",
		"trimmed":  "  机器学习  ",
	}
	st := &AppState{Cfg: cfg}
	if got := st.courseName(memory.Source{ID: "override", Title: "随便一份.pdf"}); got != "线性代数" {
		t.Fatalf("配置课程名优先失败: %q", got)
	}
	if got := st.courseName(memory.Source{ID: "alone", Title: "2.1.1-01 机器学习（一）.pdf"}); got != "" {
		t.Fatalf("明确空串应保持独立: %q", got)
	}
	if got := st.courseName(memory.Source{ID: "trimmed", Title: "2.1.1-01 机器学习（一）.pdf"}); got != "机器学习" {
		t.Fatalf("配置课程名未去空白: %q", got)
	}
	fresh := &AppState{Cfg: DefaultAppConfig(t.TempDir())}
	cases := []struct {
		src  memory.Source
		want string
	}{
		{memory.Source{Title: "2.1.1-01 机器学习（一）.pdf"}, "机器学习"},
		{memory.Source{Title: "2.1.2-01 机器学习（二）.pdf"}, "机器学习"},
		{memory.Source{Title: "机器学习（三）"}, "机器学习"},
		{memory.Source{OriginPath: `C:\slides\2.1.3-01 机器学习（四）.pdf`}, "机器学习"},
		{memory.Source{Title: "机器学习.pdf"}, ""},
		{memory.Source{Title: "第一讲 机器学习.pdf"}, ""},
		{memory.Source{Title: "课程笔记.md"}, ""},
		{memory.Source{Title: "计算机网络-第一章.pdf"}, "计算机网络"},
	}
	for _, tc := range cases {
		if got := fresh.courseName(tc.src); got != tc.want {
			t.Fatalf("课程名推断 %q = %q, want %q", tc.src.Title+tc.src.OriginPath, got, tc.want)
		}
	}
}

func importCourseTestMaterial(t *testing.T, st *AppState, name, body string) memory.Source {
	t.Helper()
	st.EnableWebSearch = false
	st.importBytesAsync(name, []byte(body), "正在导入…")
	settle(st)
	if st.ErrorBanner != "" {
		t.Fatalf("导入 %s 失败: %s", name, st.ErrorBanner)
	}
	src, ok := st.SelectedSource()
	if !ok {
		t.Fatalf("导入后没有选中资料: %s", name)
	}
	return src
}

func latestStudySessionFor(t *testing.T, st *AppState, sourceID string) memory.Session {
	t.Helper()
	sessions, err := st.harness.ListSessions("")
	if err != nil {
		t.Fatal(err)
	}
	for _, sess := range sessions {
		if sess.SourceID == sourceID && sess.Mode == memory.SessionStudy {
			return sess
		}
	}
	t.Fatalf("未找到资料 %s 的学习会话", sourceID)
	return memory.Session{}
}

func firstActiveTarget(t *testing.T, st *AppState, sourceID string) memory.LearningTarget {
	t.Helper()
	targets, err := st.harness.ListLearningTargets(memory.TargetFilter{SourceID: sourceID})
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		if target.Status == memory.TargetActive && target.MergedIntoID == "" {
			return target
		}
	}
	t.Fatalf("资料 %s 没有可用学习目标: %+v", sourceID, targets)
	return memory.LearningTarget{}
}

func TestCourseCrossMaterialHistoryNavigationAndReturn(t *testing.T) {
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

	first := importCourseTestMaterial(t, st, "2.1.1-01 机器学习（一）.md", `# 第1章

梯度下降通过反复下山来寻找损失函数的最低点，学习率控制每一步的幅度。

# 第2章

学习率过大可能让参数更新来回震荡，过小则收敛很慢。
`)
	firstSession := latestStudySessionFor(t, st, first.ID)
	firstTarget := firstActiveTarget(t, st, first.ID)
	store := st.harness.Store()
	validEv, err := store.AppendStudyTurn(firstSession.ID, memory.StudyTurn{
		TargetID: firstTarget.ID, Version: firstTarget.SemanticVersion,
		Question: "我说过用下山找路来比喻梯度下降。",
		Excerpt:  "梯度下降通过反复下山来寻找损失函数的最低点。",
		Reply:    "对，你举的下山例子说明沿最陡方向走一步。",
		Title:    "私人老师",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EditNotebook(validEv.ID, "correct", "梯度下降是沿负梯度方向迭代更新参数。"); err != nil {
		t.Fatal(err)
	}
	disabledEv, err := store.AppendStudyTurn(firstSession.ID, memory.StudyTurn{
		TargetID: firstTarget.ID, Version: firstTarget.SemanticVersion,
		Question: "学习率过大为什么会震荡？", Reply: "DISABLED_SHOULD_NOT_APPEAR", Title: "私人老师",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EditNotebook(disabledEv.ID, "disable", ""); err != nil {
		t.Fatal(err)
	}
	forgottenEv, err := store.AppendStudyTurn(firstSession.ID, memory.StudyTurn{
		TargetID: firstTarget.ID, Version: firstTarget.SemanticVersion,
		Question: "学习率可以设为零吗？", Reply: "FORGOTTEN_SHOULD_NOT_APPEAR", Title: "私人老师",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EditNotebook(forgottenEv.ID, "forget", ""); err != nil {
		t.Fatal(err)
	}
	// Hidden assessment content, off-topic turns and stale versions must never leak.
	if _, err := store.AppendStudyTurn(firstSession.ID, memory.StudyTurn{
		TargetID: firstTarget.ID, Version: firstTarget.SemanticVersion,
		Question: "隐藏考试作答", Reply: "SECRET_ANSWER_SHOULD_NOT_APPEAR", Title: "考察题", Badge: "考察题",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendStudyTurn(firstSession.ID, memory.StudyTurn{
		TargetID: firstTarget.ID, Version: firstTarget.SemanticVersion,
		Question: "今天天气怎样", Reply: "OFFTOPIC_SHOULD_NOT_APPEAR", Title: "私人老师", OffTopic: true,
	}); err != nil {
		t.Fatal(err)
	}
	oldTarget, err := store.SaveLearningTarget(memory.LearningTarget{
		ID: "old-version-course-target", KPID: firstTarget.KPID, SourceID: first.ID, ChunkID: firstTarget.ChunkID,
		Title: "旧版目标", ActionGoal: "旧版", SemanticVersion: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendStudyTurn(firstSession.ID, memory.StudyTurn{
		TargetID: oldTarget.ID, Version: oldTarget.SemanticVersion,
		Question: "旧版本原话", Reply: "OLD_VERSION_SHOULD_NOT_APPEAR", Title: "私人老师",
	}); err != nil {
		t.Fatal(err)
	}
	oldTarget.ActionGoal = "新版目标"
	if _, err := store.UpdateLearningTargetContent(oldTarget); err != nil {
		t.Fatal(err)
	}

	second := importCourseTestMaterial(t, st, "2.1.2-01 机器学习（二）.md", `# 第1章

正则化通过限制模型复杂度来减少过拟合。

# 第2章

交叉验证把数据分成多份轮流验证。
`)
	if !courseSameName(st.courseName(first), st.courseName(second)) || st.courseName(second) != "机器学习" {
		t.Fatalf("同课程识别失败: %q / %q", st.courseName(first), st.courseName(second))
	}
	secondSession := latestStudySessionFor(t, st, second.ID)
	secondTarget := firstActiveTarget(t, st, second.ID)
	if _, err := store.AppendStudyTurn(secondSession.ID, memory.StudyTurn{
		TargetID: secondTarget.ID, Version: secondTarget.SemanticVersion,
		Question: "正则化为什么能减少过拟合？", Reply: "它限制参数规模，让模型更平稳。", Title: "私人老师",
	}); err != nil {
		t.Fatal(err)
	}
	st.SelectTarget(secondTarget.ID)
	st.SelectSession(secondSession.ID)
	if st.SelectedSourceID != second.ID {
		t.Fatalf("当前资料应为第二份: %q", st.SelectedSourceID)
	}

	// Ordinary questions never mix another material.
	if got := st.courseHistory("正则化为什么能减少过拟合？"); len(got) != 0 {
		t.Fatalf("普通问题不应混入跨资料历史: %+v", got)
	}

	history := st.courseHistory("对照机器学习（一）里我说的例子")
	if len(history) == 0 || len(history) > 4 {
		t.Fatalf("应返回 1-2 对跨资料原话，实际 %d 条: %+v", len(history), history)
	}
	joined := historyText(history)
	for _, want := range []string{"机器学习（一）", "第", "页", "下山找路", "下山例子", "梯度下降通过反复下山", "用户更正", "优先", "沿负梯度方向"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("跨资料历史缺少 %q: %s", want, joined)
		}
	}
	for _, bad := range []string{"SECRET_ANSWER", "OFFTOPIC_SHOULD", "OLD_VERSION_SHOULD", "DISABLED_SHOULD", "FORGOTTEN_SHOULD"} {
		if strings.Contains(joined, bad) {
			t.Fatalf("跨资料历史泄漏 %q: %s", bad, joined)
		}
	}

	// A fresh conversation must not pull previous study sessions.
	st.StartNewSourceSession(second.ID)
	settle(st)
	if got := st.courseHistory("对照机器学习（一）里我说的例子"); len(got) != 0 {
		t.Fatalf("新对话不应自动混入跨资料历史: %+v", got)
	}
	st.SelectSession(secondSession.ID)

	// Pure navigation switches source without sending a message and remembers location.
	if _, ok := findKP(st.KnowledgePoints, st.SelectedKPID); !ok && len(st.KnowledgePoints) > 0 {
		st.SelectedKPID = st.KnowledgePoints[0].ID
	}
	kpID := st.SelectedKPID
	st.PDFPage = 5
	st.PDFViewMode = "text"
	st.AnswerInput = "切换前的草稿"
	msgCount := len(st.Messages)
	if !st.navigateCourse("切到机器学习（一）") {
		t.Fatal("明确切到同课程资料失败")
	}
	if st.SelectedSourceID != first.ID {
		t.Fatalf("未切到第一份资料: %q", st.SelectedSourceID)
	}
	if len(st.Messages) < msgCount && st.ActiveSession == nil {
		t.Fatal("导航不应破坏当前会话")
	}
	if st.navigateCourse("解释一下机器学习（一）里的梯度下降") {
		t.Fatal("含实质问题的句子不应被当作纯导航")
	}
	if !st.canReturnCourse() {
		t.Fatal("切源后应可返回")
	}
	if !st.returnCourseSource() {
		t.Fatal("返回上一份资料失败")
	}
	if st.SelectedSourceID != second.ID || st.ActiveSession == nil || st.ActiveSession.ID != secondSession.ID ||
		st.SelectedKPID != kpID || st.PDFPage != 5 || st.PDFViewMode != "text" || st.AnswerInput != "切换前的草稿" {
		t.Fatalf("返回位置恢复不完整: source=%q session=%v kp=%q page=%d mode=%q draft=%q",
			st.SelectedSourceID, st.ActiveSession, st.SelectedKPID, st.PDFPage, st.PDFViewMode, st.AnswerInput)
	}
	if st.canReturnCourse() {
		t.Fatal("返回后不应继续提示返回")
	}
	if !st.navigateCourse("回到上一份课件") || st.SelectedSourceID != first.ID || !st.returnCourseSource() || st.SelectedSourceID != second.ID {
		t.Fatal("回到上一份课件应定位到同课程前一份并可返回")
	}

	// Pure navigation wording never remains as a draft; real drafts survive.
	st.AnswerInput = "保留草稿"
	st.FreeAskQuestion = "切到机器学习（一）"
	st.FreeAskExcerpt = "导航残留"
	if !st.navigateCourse(st.FreeAskQuestion) {
		t.Fatal("纯导航切换失败")
	}
	if st.FreeAskQuestion != "" || st.FreeAskExcerpt != "" {
		t.Fatalf("纯导航文字不应变成草稿: q=%q excerpt=%q", st.FreeAskQuestion, st.FreeAskExcerpt)
	}
	if !st.returnCourseSource() || st.AnswerInput != "保留草稿" || st.FreeAskQuestion != "" || st.FreeAskExcerpt != "" {
		t.Fatalf("返回后草稿状态不对: input=%q q=%q excerpt=%q", st.AnswerInput, st.FreeAskQuestion, st.FreeAskExcerpt)
	}
	// A failed navigation keeps the typed text.
	st.FreeAskQuestion = "切到机器学习（九）"
	st.FreeAskExcerpt = "失败前摘录"
	if st.navigateCourse(st.FreeAskQuestion) {
		t.Fatal("不存在的同课程资料不应切换成功")
	}
	if st.FreeAskQuestion != "切到机器学习（九）" || st.FreeAskExcerpt != "失败前摘录" {
		t.Fatalf("导航失败不应丢输入: q=%q excerpt=%q", st.FreeAskQuestion, st.FreeAskExcerpt)
	}

	// Direct switch stores and restores TargetID, draft, free question and excerpt.
	if st.SelectedTargetID != secondTarget.ID {
		st.SelectTarget(secondTarget.ID)
	}
	st.AnswerInput = "普通输入草稿"
	st.FreeAskQuestion = "我想问正则化"
	st.FreeAskExcerpt = "保存的摘录"
	if !st.openCourseSource(first.ID) {
		t.Fatal("直接切换同课程资料失败")
	}
	if st.FreeAskQuestion != "" || st.FreeAskExcerpt != "" {
		t.Fatalf("切换后旧资料输入不应带到新材料: q=%q excerpt=%q", st.FreeAskQuestion, st.FreeAskExcerpt)
	}
	if !st.returnCourseSource() {
		t.Fatal("直接切换后返回失败")
	}
	if st.SelectedTargetID != secondTarget.ID || st.AnswerInput != "普通输入草稿" ||
		st.FreeAskQuestion != "我想问正则化" || st.FreeAskExcerpt != "保存的摘录" {
		t.Fatalf("返回未还原目标或输入: target=%q input=%q q=%q excerpt=%q",
			st.SelectedTargetID, st.AnswerInput, st.FreeAskQuestion, st.FreeAskExcerpt)
	}

	// Same-course switch first question can explicitly reference the previous material.
	third := importCourseTestMaterial(t, st, "2.1.3-01 机器学习（三）.md", `# 第1章

集成学习把多个弱模型组合起来。
`)
	if third.ID == "" {
		t.Fatal("导入第三份资料失败")
	}
	st.SelectSession(secondSession.ID)
	if !st.navigateCourse("切到机器学习（三）") || st.SelectedSourceID != third.ID {
		t.Fatalf("未切到第三份资料: %q", st.SelectedSourceID)
	}
	if got := st.courseHistory("对照机器学习（二）里我说的正则化"); len(got) == 0 {
		t.Fatal("同课切换后第一问应能明确引用上一份资料")
	}
	// Active practice also protects the conversation from cross-material history/navigation.
	st.ActiveActivity = &memory.Activity{Kind: memory.ActivitySinglePractice}
	if st.navigateCourse("切到机器学习（一）") || len(st.courseHistory("对照机器学习（二）里我说的正则化")) != 0 {
		t.Fatal("练习期间不得跨资料导航或混入普通问答历史")
	}
	st.ActiveActivity = nil

	// A genuinely fresh conversation must not auto-link previous materials even right after switching.
	st.StartNewSourceSession(third.ID)
	settle(st)
	if got := st.courseHistory("对照机器学习（二）里我说的正则化"); len(got) != 0 {
		t.Fatalf("独立新会话不应自动串历史: %+v", got)
	}

	// Closed-book exams block cross-material history and navigation.
	st.ActiveActivity = &memory.Activity{Kind: memory.ActivityComprehensiveExam, HelpPolicy: memory.HelpNoHelpDuringExam}
	if st.navigateCourse("切到机器学习（一）") || st.openCourseSource(first.ID) || st.canReturnCourse() ||
		len(st.courseHistory("对照机器学习（一）里我说的例子")) != 0 {
		t.Fatal("闭卷考试期间不得跨资料导航或混入历史")
	}
	st.ActiveActivity = nil
}
