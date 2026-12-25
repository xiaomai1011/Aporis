package main

import (
	"context"
	"github.com/egoist/mygo/ui"
	"github.com/xiaomai1011/Aporis/core/experiment"
	"github.com/xiaomai1011/Aporis/core/memory"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if experiment.Worker() {
		return
	}
	os.Exit(m.Run())
}

func TestIsolatedStudyExecution(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("The desktop worker requires a Windows job")
	}
	const sample = "xs = [3, 4]\nprint(sqrt(sum([x*x for x in xs])))"
	if out, err := experiment.Run(context.Background(), sample); err != nil || !strings.HasPrefix(out, "5") {
		t.Fatal("worker", out, err)
	}
	if out, err := experiment.Run(context.Background(), "import pandas"); err == nil || out != "" {
		t.Fatal("unauthorized module", out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := experiment.Run(ctx, sample); err == nil {
		t.Fatal("cancellation ignored")
	}
	s := openArchiveTestState(t, t.TempDir())
	targets := importAndExpandTutorTargets(t, s)
	s.SelectTarget(targets[len(targets)-1].ID)
	s.FreeAskQuestion = "运行这段代码\n```python\n" + sample + "\n```"
	s.submitChat(false)
	settle(s)
	m := lastMessage(s)
	if m.Study == nil || !strings.Contains(m.Body, "Starlark") || !strings.Contains(m.Body, "\n5") {
		t.Fatal(m.Body, s.ErrorBanner)
	}
	s.switchTab(TabPlugins)
	tt := ui.NewTesterWith(s.view, 1100, 700, ui.TesterOptions{Dark: true})
	tt.Frame()
	if err := tt.Click("Wine 分类对比"); err != nil || s.Busy || !strings.Contains(s.FreeAskQuestion, "Wine") {
		t.Fatal(err, s.FreeAskQuestion)
	}

	s.submitChat(false)
	settle(s)
	if body := lastMessage(s).Body; !strings.Contains(body, "41/54") || !strings.Contains(body, "52/54") {
		t.Fatal("wine", body)
	}
	tt.Frame()
	if err := tt.Click("查看实验记录"); err != nil {
		t.Fatal(err)
	}
	msgs, _ := s.loadSessionMessagesFromStore(s.ActiveSession.ID)
	if !strings.Contains(msgs[len(msgs)-1].Study.Experiment, "训练 124 个") {
		t.Fatal("lost experiment metadata")
	}
	if _, refs := s.learningContext(targets[len(targets)-1], "上次的随机种子是什么"); !strings.Contains(historyText(refs), "随机种子 42") {
		t.Fatal("metadata absent", refs)
	}
}

func TestCourseMemoryReviewAndIsolation(t *testing.T) {
	s := openArchiveTestState(t, t.TempDir())
	src := importCourseTestMaterial(t, s, "机器学习（一）.md", "# KNN 分类\n\n邻居投票取决于样本间距离，标准化可以改变距离。")
	a := firstActiveTarget(t, s, src.ID)
	s.SelectTarget(a.ID)
	session := s.ActiveSession.ID
	s.recordStudy(session, memory.StudyTurn{TargetID: a.ID, Version: a.SemanticVersion, Question: "我的 KNN 例子是红茶壶371。", Reply: "这是用来记住投票的比喻。", Note: memory.StudyNote{Later: "KNN 邻居平票该怎么办？"}})
	id := lastMessage(s).StudyID
	s.switchTab(tabReview)
	tt := ui.NewTesterWith(s.view, 1100, 700, ui.TesterOptions{Dark: false})
	tt.Frame()
	if err := tt.Click("明天再看"); err != nil || !s.reviewDeferred(id) || s.pendingStudy() != nil {
		t.Fatal("snooze", err, s.ErrorBanner)
	}
	if err := tt.Click("已延后"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("恢复到今天"); err != nil || s.reviewDeferred(id) || s.pendingStudy() == nil {
		t.Fatal("restore", err)
	}
	s.switchTab(TabWorkbench)
	s.FreeAskQuestion = "帮我生成一份 KNN 复习计划"
	s.submitChat(false)
	settle(s)
	if !strings.Contains(lastMessage(s).Body, "平票") {
		t.Fatal("plan missing pending note", lastMessage(s).Body)
	}
	s.StartNewSourceSession(src.ID)
	settle(s)
	s.SelectTarget(a.ID)
	recall := func(q string) string {
		r := s.newFollowUpRequest(q, false, false)
		return historyText(r.StudyReferences)
	}
	q := "之前在这门课我的 KNN 例子"
	if v := recall("讲讲 KNN"); strings.Contains(v, "红茶壶") {
		t.Fatal("fresh session", v)
	}
	if v := recall(q); !strings.Contains(v, "红茶壶371") {
		t.Fatal("missing", v)
	}
	s.switchTab(tabLibrary)
	if !s.editDeskEntry(id, "correct", "用蓝色水壶538更准确。") {
		t.Fatal(s.ErrorBanner)
	}
	settle(s)
	if v := recall(q); !strings.Contains(v, "蓝色水壶538") {
		t.Fatal("correction", v)
	}
	if !s.editDeskEntry(id, "disable", "") {
		t.Fatal(s.ErrorBanner)
	}
	settle(s)
	if v := recall(q); strings.Contains(v, "红茶壶") {
		t.Fatal("disabled", v)
	}
	if !s.editDeskEntry(id, "enable", "") || !s.editDeskEntry(id, "forget", "") {
		t.Fatal(s.ErrorBanner)
	}
	settle(s)
	if v := recall(q); strings.Contains(v, "水壶") || strings.Contains(v, "红茶壶") {
		t.Fatal("forgotten", v)
	}
}
