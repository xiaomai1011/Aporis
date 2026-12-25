package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/xiaomai1011/Aporis/core/memory"
)

func clickStudy(t *testing.T, s *AppState, tt *ui.Tester, label string) {
	t.Helper()
	tt.Frame()
	if err := tt.Click(label); err != nil {
		t.Fatalf("click %q: %v", label, err)
	}
	settle(s)
	tt.Frame()
	if s.ErrorBanner != "" {
		t.Fatalf("%s: %s", label, s.ErrorBanner)
	}
}

func TestStudyComposerSizesAndRoutes(t *testing.T) {
	for _, dims := range [][2]int{{1100, 700}, {1440, 880}} {
		t.Run(fmt.Sprint(dims), func(t *testing.T) {
			s, _ := newHeadlessState(t)
			s.LoadSampleMaterialAsync()
			settle(s)
			if !s.studying() {
				t.Fatalf("missing study target: %s", s.ErrorBanner)
			}
			tt := ui.NewTesterWith(s.view, dims[0], dims[1], ui.TesterOptions{Dark: true})
			tt.Frame()
			if wbRightOpen {
				t.Fatal("source should be collapsed on import")
			}
			assertHeadlessNoVisibleText(t, tt, "作答模式", "联网核实", "自由追问", "Rubric", "Token", "Harness 透视", "先学后练", "直接摸底")
			checkInput := func() ui.Rect {
				t.Helper()
				for _, a := range tt.AccessAll() {
					if a.Placeholder == "有什么想问老师的？" {
						b := a.Bounds
						if b.H < 42 || b.W < 175 || b.X+b.W > float32(dims[0]) || b.Y+b.H > float32(dims[1]) {
							t.Fatalf("input clipped %v", b)
						}
						return b
					}
				}
				t.Fatal("no question input")
				return ui.Rect{}
			}
			checkInput()
			clickStudy(t, s, tt, "看课件")
			if !wbRightOpen {
				t.Fatal("source did not open")
			}
			checkInput()
			clickStudy(t, s, tt, "收起")
			clickStudy(t, s, tt, "笔记")
			clickStudy(t, s, tt, "笔记")
			if wbRightOpen {
				t.Fatal("notes did not close")
			}
			for i, q := range []string{"这题怎么理解，先别出题", "请用另一个例子解释", "这一步是为什么"} {
				n := len(s.Messages)
				b := checkInput()
				tt.ClickAt(b.X+10, b.Y+10)
				tt.Type(q)
				tt.Frame()
				if s.FreeAskQuestion != q {
					t.Fatalf("input=%q", s.FreeAskQuestion)
				}
				if i == 0 {
					clickStudy(t, s, tt, "发送 ↑")
				} else {
					mods := ui.Modifiers(0)
					if i == 2 {
						mods = ui.Ctrl // No answer in flight, send as usual.
					}
					tt.Key(mods, ui.KeyEnter)
					settle(s)
					tt.Frame()
				}
				m := lastMessage(s)
				if len(s.Messages) != n+2 || m.Study == nil || m.Study.Question != q || s.ActiveActivity != nil || s.FreeAskQuestion != "" {
					t.Fatalf("submission %d: n=%d now=%d, draft=%q, err=%q", i, n, len(s.Messages), s.FreeAskQuestion, s.ErrorBanner)
				}
			}
			acts, err := s.harness.ListActivities(memory.ActivityFilter{SessionID: s.ActiveSession.ID})
			if err != nil || len(acts) != 0 || len(s.Weaknesses) > 0 {
				t.Fatal("chat must not create a score, exercise or weakness", err)
			}
		})
	}
}

func TestStudyPracticeRoundTrip(t *testing.T) {
	s, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, s)
	first, _ := selectTwoTutorTargets(t, targets)
	s.SelectTarget(first.ID)
	sid := s.ActiveSession.ID
	tt := newHeadlessTester(t, s, true)
	click := func(label string) { t.Helper(); clickStudy(t, s, tt, label) }
	count := func(want int) {
		t.Helper()
		acts, e := s.harness.ListActivities(memory.ActivityFilter{SessionID: sid})
		if e != nil || len(acts) != want {
			t.Fatalf("activities %d want %d: %v", len(acts), want, e)
		}
	}
	s.FreeAskQuestion = "还想追问的草稿"
	click("出题")
	count(0)
	click("取消")
	count(0)
	if s.FreeAskQuestion != "还想追问的草稿" || s.SelectedTargetID != first.ID {
		t.Fatal("cancel changed learning position")
	}
	click("出题")
	click("开始单题")
	count(1)
	if s.ActiveActivity == nil || s.ActiveActivity.Kind != memory.ActivitySinglePractice || s.ActiveSnapshot == nil {
		t.Fatal("not a practice")
	}
	item, _ := s.currentTutorItem()
	s.TutorResumeAvailable = true
	s.AnswerInput = "最近的三个对象是甲、乙、乙，乙得两票。"
	click("提交 ↑")
	attempts, e := s.harness.ListAttemptsByItem(item.ID)
	if e != nil || len(attempts) != 1 || s.ActiveActivity.Lifecycle != memory.LifecycleGraded {
		t.Fatalf("expected one attempt: %v %#v", e, attempts)
	}
	if s.TutorResumeAvailable {
		t.Fatal("graded activity still asks to resume")
	}
	if lastMessage(s).Body == "" {
		t.Fatal("missing feedback")
	}
	click("回到学习")
	if !s.studying() || s.SelectedTargetID != first.ID || s.FreeAskQuestion != "还想追问的草稿" {
		t.Fatal("failed to restore draft and target")
	}
	s.FreeAskQuestion = "给我出一道 KNN 题"
	click("发送 ↑")
	count(2)
	if s.ActiveActivity == nil || s.ActiveActivity.Kind != memory.ActivitySinglePractice {
		t.Fatal("explicit request did not open a practice")
	}
	ungraded, _ := s.currentTutorItem()
	click("回到学习")
	if s.FreeAskQuestion != "" || !s.studying() || s.ActiveSession.ID != sid {
		t.Fatal("explicit request was not consumed")
	}
	if attempts, e := s.harness.ListAttemptsByItem(ungraded.ID); e != nil || len(attempts) != 0 {
		t.Fatal("exit created a score")
	}
	s.FreeAskQuestion = "这题怎么理解，先别出题"
	click("发送 ↑")
	count(2)
	if lastMessage(s).Study == nil || !strings.Contains(lastMessage(s).Study.Question, "别出题") {
		t.Fatal("chat not restored")
	}
}

func TestStudyCannotExitLiveExam(t *testing.T) {
	s := newHeadlessExamState(t, true)
	s.SaveActiveItemDraft("未交卷草稿")
	id := s.ActiveActivity.ID
	s.finishPractice()
	if s.ActiveActivity == nil || s.ActiveActivity.ID != id || s.AnswerInput != "未交卷草稿" || !s.SourceShieldedForActiveItem() {
		t.Fatal("exam state lost")
	}
}

func TestStudyPracticeIntent(t *testing.T) {
	for _, q := range []string{
		"请给我出一道题", "给我出一道 KNN 题", "考考我", "出题", "帮我出一个练习题",
		"给我出一道不用标准化的 KNN 题", "考考我没听懂的部分", "我想练一道 KNN 题",
		"请给我出一道关于 KNN 的选择题", "给我一道用蓝莓举例的题",
		"给我出三道 KNN 题", "给我出一道用蓝莓举例的 KNN 单选题",
	} {
		if !wantsPractice(q) {
			t.Fatal("missed", q)
		}
	}
	for _, q := range []string{
		"这题怎么理解，先别出题", "说说这道题", "出题的时候该注意什么问题", "出现了什么问题",
		"给我讲题", "先讲重点，不要考我", "请解释“给我出题”", "出题前我想先问个问题",
		"先别出题，把这一步讲清楚", "不想练题，先解释概念",
		"这段代码会输出什么问题？", "提出一个问题", "我对练习题还有疑问",
		"‘出题’是什么意思", "刚才你考我的题很难", "我想一个问题",
		"出题是什么意思", "练习题可以稍后做吗", "考我的题很难", "出一道题之前先讲概念",
	} {
		if wantsPractice(q) {
			t.Fatal("unexpected exercise", q)
		}
	}
	s, _ := newHeadlessState(t)
	s.LoadSampleMaterialAsync()
	settle(s)
	s.FreeAskQuestion = "给我出三道题"
	s.sendStudyQuestion()
	if s.ActiveActivity != nil || !qrShowExamPlanner || s.ExamNaturalInput != "给我出三道题" || s.ActiveTab != TabQuickRef {
		t.Fatal("multiple questions must go to the plan preview")
	}
}

func TestComposerEnterCompositionAndDraft(t *testing.T) {
	s, _ := newHeadlessState(t)
	s.LoadSampleMaterialAsync()
	settle(s)
	tt := newHeadlessTester(t, s, false)
	before := len(s.Messages)
	tt.Key(0, ui.KeyEnter)
	tt.Type("这一步")
	tt.Compose("wei", 3)
	tt.Key(0, ui.KeyEnter)
	tt.Key(ui.Ctrl, ui.KeyEnter)
	tt.Type("为什么")
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.SetClipboard("这样算？\n举个例子。")
	tt.Key(ui.Ctrl, ui.KeyV)
	tt.KeyRepeat(0, ui.KeyEnter)
	want := "这一步为什么\n这样算？\n举个例子。"
	if s.Busy || len(s.Messages) != before || s.FreeAskQuestion != want {
		t.Fatalf("composition, paste or repeat sent a message or lost text: %q", s.FreeAskQuestion)
	}
	tt.Key(0, ui.KeyEnter)
	settle(s)
	tt.Frame()
	if len(s.Messages) != before+2 || lastMessage(s).Study == nil || lastMessage(s).Study.Question != want || s.FreeAskQuestion != "" {
		t.Fatalf("send once with newlines: %q err=%q", s.FreeAskQuestion, s.ErrorBanner)
	}
	tt.Type("下一问")
	clickStudy(t, s, tt, "发送 ↑")
	tt.Type("继续输入")
	if s.FreeAskQuestion != "继续输入" || len(s.Messages) != before+4 {
		t.Fatalf("lost focus or stale draft after send, draft=%q", s.FreeAskQuestion)
	}
	s.beginOp("正在导入…")
	tt.Key(0, ui.KeyEnter)
	tt.Key(ui.Ctrl, ui.KeyEnter)
	if s.FreeAskQuestion != "继续输入" || s.activeOps != 1 || len(s.Messages) != before+4 {
		t.Fatal("unrelated operation interrupted or draft overwritten")
	}
	s.endOp()
}

func TestComposerInterruptDuringStudy(t *testing.T) {
	s, _ := newHeadlessState(t)
	s.LoadSampleMaterialAsync()
	settle(s)
	started, release := installGatedFollowUpProvider(t, s)
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	tt := newHeadlessTester(t, s, true)
	n := len(s.Messages)
	for i, q := range []string{"讲讲三次握手", "简单一点", "先给我一个例子"} {
		tt.Type(q)
		switch i {
		case 0:
			tt.Key(0, ui.KeyEnter)
		case 1:
			tt.Key(0, ui.KeyEnter)
			if s.FreeAskQuestion != q || !s.Busy {
				t.Fatal("plain Enter lost a draft or interrupted the answer")
			}
			tt.Key(ui.Ctrl, ui.KeyEnter)
		case 2:
			if err := tt.Click("插话 ↑"); err != nil {
				t.Fatal(err)
			}
		}
		waitForFollowUpStart(t, started)
		tt.Key(ui.Ctrl, ui.KeyEnter) // empty cannot cancel
		tt.Frame()
		if !s.canInterruptChat() || !tt.HasText(q) || s.pendingStudyQuestion() != q || s.FreeAskQuestion != "" || len(s.Messages) != n+i || s.ErrorBanner != "" {
			t.Fatalf("step %d: pending=%q visible=%v draft=%q busy=%v messages=%d err=%q", i, s.pendingStudyQuestion(), tt.HasText(q), s.FreeAskQuestion, s.Busy, len(s.Messages)-n, s.ErrorBanner)
		}
	}
	tt.Type("先写下一个草稿")
	close(release)
	released = true
	settle(s)
	tt.Frame()
	if len(s.Messages) != n+4 || lastMessage(s).Study == nil || lastMessage(s).Study.Question != "先给我一个例子" || s.Busy || s.FreeAskQuestion != "先写下一个草稿" || s.ErrorBanner != "" {
		t.Fatalf("wrong final reply, busy state or draft: %q %v %q", s.FreeAskQuestion, s.Busy, s.ErrorBanner)
	}
	events, err := s.harness.Store().ListEvents(s.ActiveSession.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, ev := range events {
		if ev.EventType == memory.StudyTurnEvent {
			count++
			if !strings.Contains(ev.PayloadJSON, "先给我一个例子") {
				t.Fatal("stale answer saved")
			}
		}
	}
	if count != 1 {
		t.Fatalf("got %d completed turns", count)
	}
}

func TestComposerExamKeepsDraftKeys(t *testing.T) {
	s := newHeadlessExamState(t, true)
	tt := newHeadlessTester(t, s, false)
	focusHeadlessAnswerInput(t, tt)
	tt.Type("第一行")
	tt.Key(0, ui.KeyEnter)
	tt.Type("第二行")
	tt.Key(ui.Ctrl, ui.KeyEnter)
	settle(s)
	tt.Frame()
	item, ok := s.CurrentTutorItem()
	if !ok || item.DraftText != "第一行\n第二行" || s.ActiveActivity.Lifecycle != memory.LifecycleActive || s.canInterruptChat() || !s.SourceShieldedForActiveItem() {
		t.Fatalf("exam draft handling changed: %q error=%q", item.DraftText, s.ErrorBanner)
	}
}

func TestComposerContinueFocus(t *testing.T) {
	if returnToQuestionIntent("上次留下的问题是「三次握手」。这次请接着讲。只讲一分钟。") {
		t.Fatal("resume draft would be mistaken for a navigation request")
	}
	s, _ := newHeadlessState(t)
	s.LoadSampleMaterialAsync()
	settle(s)
	s.FollowUpTutorAsync("三次握手为什么不能少一次？留到下次。", false, false)
	settle(s)
	if s.pendingStudy() == nil {
		t.Fatal("missing reminder")
	}
	tt := newHeadlessTester(t, s, false)
	n := len(s.Messages)
	clickStudy(t, s, tt, "接着学")
	draft := s.FreeAskQuestion
	tt.Type("只讲一分钟。")
	if !strings.Contains(draft, "三次握手") || s.FreeAskQuestion != draft+"只讲一分钟。" || s.Busy || len(s.Messages) != n {
		t.Fatalf("reminder not ready to edit: %q", s.FreeAskQuestion)
	}
	tt.Key(0, ui.KeyEnter)
	settle(s)
	if len(s.Messages) != n+2 || lastMessage(s).Study == nil || lastMessage(s).Study.Question != draft+"只讲一分钟。" {
		t.Fatalf("edited draft was not sent once, expected draft=%q n=%d actual=%d last=%+v draft now=%q error=%q", draft, n, len(s.Messages), lastMessage(s).Study, s.FreeAskQuestion, s.ErrorBanner)
	}
}

func TestStudyPracticeCarriesLearnerRequestAndChoiceQuestion(t *testing.T) {
	s, _ := newHeadlessState(t)
	s.LoadSampleMaterialAsync()
	settle(s)
	if !s.studying() {
		t.Fatalf("missing study target: %s", s.ErrorBanner)
	}
	request := "给我出一道用蓝莓举例的 KNN 单选题"
	s.FreeAskQuestion = request
	s.sendStudyQuestion()
	settle(s)
	if s.ErrorBanner != "" || s.ActiveActivity == nil || s.ActiveSnapshot == nil {
		t.Fatalf("no practice: err=%q activity=%+v snapshot=%+v", s.ErrorBanner, s.ActiveActivity, s.ActiveSnapshot)
	}
	if s.ActiveSnapshot.LearnerRequest != request {
		t.Fatalf("learner request not frozen: %q", s.ActiveSnapshot.LearnerRequest)
	}
	question := s.ActiveSnapshot.Question
	for _, want := range []string{"蓝莓", "KNN", "单选题", "A.", "B.", "C.", "D."} {
		if !strings.Contains(question, want) {
			t.Fatalf("question missing %q: %s", want, question)
		}
	}
	s.finishPractice()
	settle(s)
	if s.ActiveActivity != nil || s.FreeAskQuestion != "" || !s.studying() {
		t.Fatal("exit did not restore study position")
	}
}

func TestStudyPracticeRequestOnlyOnExplicitText(t *testing.T) {
	s, _ := newHeadlessState(t)
	s.LoadSampleMaterialAsync()
	settle(s)
	s.FreeAskQuestion = "给我出一道不用标准化的 KNN 题"
	s.beginPractice("", true)
	settle(s)
	if s.ActiveActivity == nil || s.ActiveSnapshot == nil {
		t.Fatalf("no practice: err=%q", s.ErrorBanner)
	}
	if s.ActiveSnapshot.LearnerRequest != "给我出一道不用标准化的 KNN 题" {
		t.Fatalf("request=%q", s.ActiveSnapshot.LearnerRequest)
	}
	if strings.Contains(s.ActiveSnapshot.Question, "标准化") {
		t.Fatalf("excluded term leaked into question: %s", s.ActiveSnapshot.Question)
	}
	s.finishPractice()
	settle(s)
	s.FreeAskQuestion = "还想追问的草稿"
	pos := practicePosition{target: s.SelectedTargetID, question: s.FreeAskQuestion}
	if pos.request != "" {
		t.Fatal("button position unexpectedly carries learner request")
	}
}
