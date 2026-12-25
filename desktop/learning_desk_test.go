package main

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/xiaomai1011/Aporis/core/memory"
)

func TestNotebookReviewCorrectionsReopenAndForget(t *testing.T) {
	resetDesktopUIState(t)
	dir := t.TempDir()
	cfg := DefaultAppConfig(dir)
	cfg.WebSearchEnabled = false
	cfg.WebSearchProvider = "off"
	if err := SaveAppConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	open := func() *AppState {
		s, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
		if err != nil {
			t.Fatal(err)
		}
		settle(s)
		return s
	}
	s := open()
	targets := importAndExpandTutorTargets(t, s)
	target := targets[len(targets)-1]
	s.SelectTarget(target.ID)
	sid := s.ActiveSession.ID
	original := "我把最近邻想成邮筒937。"
	s.recordStudy(sid, memory.StudyTurn{Title: "私人老师", Question: original, Reply: "这是你举的例子。", TargetID: target.ID, Version: target.SemanticVersion})
	id := lastMessage(s).StudyID
	s.toggleStudyReview(id)
	s.switchTab(tabReview)
	if len(s.desk.entries) != 1 || s.desk.entries[0].Later != original {
		t.Fatalf("missing manual reminder: %+v", s.desk.entries)
	}
	s.deskOpen(s.desk.entries[0], true, false)
	if s.Busy || !strings.Contains(s.FreeAskQuestion, strings.TrimSuffix(original, "。")) || s.ActiveTab != TabWorkbench {
		t.Fatal("draft not editable", s.FreeAskQuestion, s.ErrorBanner)
	}
	s.FreeAskQuestion = ""
	s.switchTab(tabLibrary)
	s.desk.course, s.desk.prefs = "数据分析", "先讲直觉，再列公式"
	s.saveDeskPreferences()
	correction := "现在用地铁站代替邮筒。"
	if !s.editDeskEntry(id, "correct", correction) || !s.editDeskEntry(id, "resolve", "") || s.pendingStudy() != nil {
		t.Fatal("edit did not apply", s.ErrorBanner)
	}
	if !s.editDeskEntry(id, "reopen", "") || s.pendingStudy() == nil || !s.editDeskEntry(id, "disable", "") || s.pendingStudy() != nil {
		t.Fatal("disabled reminder", s.ErrorBanner)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer s.Close()
	s.SelectSession(sid)
	s.SelectTarget(target.ID)
	history := func() string {
		req := s.newFollowUpRequest("继续", false, false)
		return historyText(req.History) + historyText(req.StudyReferences)
	}
	if s.Cfg.CourseNames[target.SourceID] != "数据分析" || !strings.Contains(history(), "先讲直觉") || strings.Contains(history(), "邮筒") || s.pendingStudy() != nil {
		t.Fatal("reopen scope or disabled item", history())
	}
	s.switchTab(tabLibrary)
	if !s.editDeskEntry(id, "enable", "") || !strings.Contains(history(), correction) || !strings.Contains(history(), original) {
		t.Fatal("correction not distinguished", history())
	}
	if !s.editDeskEntry(id, "forget", "") || len(s.desk.entries) > 0 || strings.Contains(history(), "邮筒") || s.pendingStudy() != nil {
		t.Fatal("forgotten entry leaked", history())
	}
	if lastMessage(s).Study == nil || lastMessage(s).Study.Question != original {
		t.Fatal("original conversation changed")
	}
	s.ActiveActivity = &memory.Activity{HelpPolicy: memory.HelpNoHelpDuringExam}
	h, refs := s.learningContext(target, "")
	if s.editDeskEntry(id, "enable", "") || len(h)+len(refs) != 0 {
		t.Fatal("exam guard bypass")
	}
}

func TestDeskButtonsAndLocalExperiment(t *testing.T) {
	s := openArchiveTestState(t, t.TempDir())
	targets := importAndExpandTutorTargets(t, s)
	target := targets[len(targets)-1]
	s.SelectTarget(target.ID)
	s.startGuideDraft()
	if !strings.Contains(s.FreeAskQuestion, target.Title) || s.Busy {
		t.Fatal("guide should only prepare input")
	}
	s.FreeAskQuestion = "跑个 KNN 标准化对比实验"
	s.submitChat(false)
	settle(s)
	m := lastMessage(s)
	if m.Study == nil || !strings.Contains(m.Body, "3.441") || !strings.Contains(m.Body, "1.012") {
		t.Fatalf("missing measured distances: %s %s", m.Body, s.ErrorBanner)
	}
	s.switchTab(tabLibrary)
	tt := ui.NewTesterWith(s.view, 1100, 700, ui.TesterOptions{Dark: true})
	tt.Frame()
	if tt.Click("展开") != nil {
		t.Fatal("expand not visible")
	}
	tt.Frame()
	if tt.Click("忘记") != nil {
		t.Fatal("edit controls missing")
	}
	tt.Frame()
	if len(s.desk.entries) != 1 || tt.Click("取消") != nil {
		t.Fatal("forget should ask for confirmation")
	}
	tt.Frame()
	if tt.Click("留到下次") != nil {
		t.Fatal("manual review not available")
	}
	tt.Frame()
	s.switchTab(tabReview)
	tt.Frame()
	if tt.Click("接着学") != nil || s.ActiveTab != TabWorkbench || s.Busy || !strings.Contains(s.FreeAskQuestion, "标准化") {
		t.Fatal("review navigation", s.FreeAskQuestion, s.ErrorBanner)
	}
}
