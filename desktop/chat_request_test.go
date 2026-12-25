package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

type chatGateProvider struct {
	base    *interactiveMockProvider
	match   string
	failErr error
	once    sync.Once
	started chan struct{}
	release chan struct{}
}

func (p *chatGateProvider) Name() string { return p.base.Name() }

func (p *chatGateProvider) Capabilities() llm.Capabilities {
	return p.base.Capabilities()
}

func (p *chatGateProvider) wait(ctx context.Context, req llm.Request) error {
	if !strings.Contains(mockAllText(req), p.match) {
		return nil
	}
	blocked := false
	p.once.Do(func() { blocked = true })
	if !blocked {
		return nil
	}
	select {
	case p.started <- struct{}{}:
	default:
	}
	select {
	case <-p.release:
		return p.failErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *chatGateProvider) Chat(ctx context.Context, req llm.Request) (llm.Response, error) {
	if err := p.wait(ctx, req); err != nil {
		return llm.Response{}, err
	}
	return p.base.Chat(ctx, req)
}

func (p *chatGateProvider) StreamChat(
	ctx context.Context,
	req llm.Request,
	onChunk llm.StreamCallback,
) (llm.Response, error) {
	if err := p.wait(ctx, req); err != nil {
		return llm.Response{}, err
	}
	return p.base.StreamChat(ctx, req, onChunk)
}

func installChatGateProvider(t *testing.T, state *AppState, match string, failErr error) (chan struct{}, chan struct{}) {
	t.Helper()
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	provider := &chatGateProvider{
		base:    newInteractiveMockProvider(),
		match:   match,
		failErr: failErr,
		started: started,
		release: release,
	}
	cfg := state.buildHarnessConfig(provider)
	if state.harness != nil {
		_ = state.harness.Close()
	}
	h, err := engine.NewHarness(cfg)
	if err != nil {
		t.Fatalf("重建门控 Harness 失败: %v", err)
	}
	state.harness = h
	state.provider = provider
	return started, release
}

func waitChatGateStarted(t *testing.T, started <-chan struct{}) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("对话请求未进入模型阻塞点")
	}
}

func TestChatRequestStudyInterruptAndHistory(t *testing.T) {
	st, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, st)
	first := targets[len(targets)-1]
	st.SelectTarget(first.ID)
	sessionID := st.ActiveSession.ID
	started, release := installChatGateProvider(t, st, "先讲一个旧问题", nil)
	defer close(release)

	st.FreeAskQuestion = "先讲一个旧问题"
	st.sendStudyQuestion()
	waitChatGateStarted(t, started)
	if !st.canInterruptChat() || st.pendingStudyQuestion() != "先讲一个旧问题" {
		t.Fatalf("study request should be interruptible: can=%v pending=%q", st.canInterruptChat(), st.pendingStudyQuestion())
	}

	st.FreeAskQuestion = "简单一点"
	st.FreeAskExcerpt = "保留引用"
	if !st.interruptChat() {
		t.Fatal("interruptChat rejected active study request")
	}
	if st.Busy || st.activeOps != 0 || st.pendingStudyQuestion() != "" {
		t.Fatalf("interrupt did not settle cleanly: busy=%v ops=%d pending=%q", st.Busy, st.activeOps, st.pendingStudyQuestion())
	}
	if st.FreeAskQuestion != "简单一点" || st.FreeAskExcerpt != "保留引用" {
		t.Fatalf("interrupt altered draft/excerpt: %q %q", st.FreeAskQuestion, st.FreeAskExcerpt)
	}
	if st.canInterruptChat() {
		t.Fatal("interruptible after cancellation")
	}

	req := st.newFollowUpRequest("简单一点", false, false)
	if !req.Study || len(req.History) != 1 {
		t.Fatalf("interrupted question missing from study history: %+v", req.History)
	}
	last := req.History[len(req.History)-1]
	if last.Role != llm.RoleUser || last.Content != "先讲一个旧问题" {
		t.Fatalf("last history turn = %+v", last)
	}
	replacement := st.newFollowUpRequest("我把十三维叫葡萄架47号。标准化为什么有效，留到下次。", false, false)
	if len(replacement.History) != 0 {
		t.Fatal("interrupted task revived for a separate request", replacement.History)
	}
	msgs := len(st.Messages)
	oldMsg := &st.Messages[msgs-1]
	if oldMsg.Role != "user" || oldMsg.Body != "先讲一个旧问题" || oldMsg.Badge != "已打断" || oldMsg.StudyID != "" {
		t.Fatalf("interrupted user message = %+v", oldMsg)
	}
	restored, _ := st.loadSessionMessagesFromStore(sessionID)
	if len(restored) == 0 || restored[len(restored)-1].Body != oldMsg.Body || restored[len(restored)-1].Badge != "已打断" || restored[len(restored)-1].Role != "user" {
		t.Fatal("interrupted question not restored as student speech")
	}
	if len(st.studyHistory(targets[0])) != 0 {
		t.Fatal("interrupted statement leaked to another target")
	}
	if st.ActiveSession.ID != sessionID {
		t.Fatal("session changed on interrupt")
	}

	st.sendStudyQuestion()
	settle(st)
	if st.ErrorBanner != "" || st.Busy || st.activeOps != 0 {
		t.Fatalf("new study request failed: err=%q busy=%v ops=%d", st.ErrorBanner, st.Busy, st.activeOps)
	}
	lastReply := lastMessage(st)
	if lastReply.Role != "tutor" || lastReply.Study == nil || lastReply.Study.Question != "简单一点" {
		t.Fatalf("new study reply = %+v", lastReply)
	}
	for i := range st.Messages {
		m := &st.Messages[i]
		if m.Role == "tutor" && m.Study != nil && m.Study.Question == "先讲一个旧问题" {
			t.Fatal("interrupted study question wrote a study_turn")
		}
	}
}

func TestChatRequestFreeAskInterruptDraftAndError(t *testing.T) {
	st, _ := newHeadlessState(t)
	started, release := installChatGateProvider(t, st, "旧的无资料问题", nil)
	defer close(release)

	st.FreeAskQuestion = "旧的无资料问题"
	st.FreeAskAsync()
	waitChatGateStarted(t, started)
	if !st.canInterruptChat() || st.pendingStudyQuestion() != "" {
		t.Fatalf("free ask should be interruptible without material: can=%v pending=%q", st.canInterruptChat(), st.pendingStudyQuestion())
	}
	st.FreeAskQuestion = "下一问草稿"
	st.FreeAskExcerpt = "保留引用"
	if !st.interruptChat() {
		t.Fatal("interruptChat rejected active free ask")
	}
	if st.FreeAskQuestion != "下一问草稿" || st.FreeAskExcerpt != "保留引用" {
		t.Fatalf("interrupt altered free ask draft: %q %q", st.FreeAskQuestion, st.FreeAskExcerpt)
	}
	if st.Busy || st.activeOps != 0 || st.StreamingText != "" || st.canInterruptChat() {
		t.Fatalf("free ask interrupt not settled: busy=%v ops=%d stream=%q", st.Busy, st.activeOps, st.StreamingText)
	}
	countOldUser := 0
	for i := range st.Messages {
		m := &st.Messages[i]
		if m.Role == "user" && m.Body == "旧的无资料问题" {
			countOldUser++
		}
	}
	if countOldUser != 1 {
		t.Fatalf("interrupted free ask user message count = %d", countOldUser)
	}
	messagesBefore := len(st.Messages)
	settle(st)
	if len(st.Messages) != messagesBefore || st.ErrorBanner != "" {
		t.Fatalf("late cancelled result polluted state: msgs=%d err=%q", len(st.Messages)-messagesBefore, st.ErrorBanner)
	}

	// A completed reply must not erase the next question already typed.
	st.FreeAskQuestion = "普通完成问题"
	st.FreeAskAsync()
	st.FreeAskQuestion = "已输入的下一问"
	settle(st)
	if st.FreeAskQuestion != "已输入的下一问" || st.ErrorBanner != "" {
		t.Fatalf("completion erased next draft: %q err=%q", st.FreeAskQuestion, st.ErrorBanner)
	}

	// Failure keeps a retryable draft when the user has not typed another one.
	_, failRelease := installChatGateProvider(t, st, "会失败的自由问题", errors.New("模型不可用"))
	close(failRelease)
	st.FreeAskQuestion = "会失败的自由问题"
	st.FreeAskExcerpt = ""
	st.FreeAskAsync()
	settle(st)
	if st.FreeAskQuestion != "会失败的自由问题" || !strings.Contains(st.ErrorBanner, "模型不可用") {
		t.Fatalf("failed free ask lost retry draft: draft=%q err=%q", st.FreeAskQuestion, st.ErrorBanner)
	}
	if st.Busy || st.activeOps != 0 {
		t.Fatalf("failed free ask left busy state: busy=%v ops=%d", st.Busy, st.activeOps)
	}
}

// This provider deliberately ignores cancellation until the replacement
// request has started, then tries to deliver a late chunk and final response.
type lateChatProvider struct {
	*interactiveMockProvider
	started, replacement, late chan struct{}
	calls                      atomic.Int32
}

func (p *lateChatProvider) StreamChat(ctx context.Context, req llm.Request, onChunk llm.StreamCallback) (llm.Response, error) {
	p.calls.Add(1)
	if strings.Contains(mockAllText(req), "改成一句话") {
		close(p.replacement)
		select {
		case <-p.late:
		case <-ctx.Done():
			return llm.Response{}, ctx.Err()
		}
		return llm.Response{Content: "新回答"}, nil
	}
	_ = onChunk(llm.StreamChunk{Delta: "先前的片段"})
	close(p.started)
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		return llm.Response{}, errors.New("cancel not propagated")
	}
	select {
	case <-p.replacement:
	case <-time.After(3 * time.Second):
		return llm.Response{}, errors.New("replacement not started")
	}
	_ = onChunk(llm.StreamChunk{Delta: "迟到的片段"})
	close(p.late)
	return llm.Response{Content: "旧的完整回复"}, nil
}

func TestComposerFreeChatLateStream(t *testing.T) {
	s, _ := newHeadlessState(t)
	provider := &lateChatProvider{interactiveMockProvider: newInteractiveMockProvider(), started: make(chan struct{}), replacement: make(chan struct{}), late: make(chan struct{})}
	cfg := s.buildHarnessConfig(provider)
	_ = s.harness.Close()
	h, err := engine.NewHarness(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.harness, s.provider = h, provider
	tt := newHeadlessTester(t, s, false)
	tt.Type("说说什么是维度")
	tt.Key(0, ui.KeyEnter)
	waitChatGateStarted(t, provider.started)
	tt.Frame()
	if s.StreamingText != "先前的片段" {
		t.Fatalf("stream=%q", s.StreamingText)
	}
	tt.Type("改成一句话")
	tt.Key(ui.Ctrl, ui.KeyEnter)
	waitChatGateStarted(t, provider.late)
	settle(s)
	tt.Frame()
	if len(s.Messages) != 3 || s.Messages[0].Badge != "已打断" || lastMessage(s).Body != "新回答" || s.Busy || s.StreamingText != "" || s.ErrorBanner != "" || tt.HasText("迟到的片段") {
		t.Fatalf("unexpected end state count=%d reply=%q busy=%v stream=%q error=%q", len(s.Messages), lastMessage(s).Body, s.Busy, s.StreamingText, s.ErrorBanner)
	}
	events, err := s.harness.Store().ListEvents("", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if strings.Contains(e.PayloadJSON, "旧的完整回复") {
			t.Fatal("cancelled response reached storage")
		}
	}
}

func TestComposerStudyPartialThenInterrupt(t *testing.T) {
	s, _ := newHeadlessState(t)
	s.LoadSampleMaterialAsync()
	settle(s)
	provider := &lateChatProvider{interactiveMockProvider: newInteractiveMockProvider(), started: make(chan struct{}), replacement: make(chan struct{}), late: make(chan struct{})}
	cfg := s.buildHarnessConfig(provider)
	_ = s.harness.Close()
	h, err := engine.NewHarness(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.harness, s.provider = h, provider
	tt := newHeadlessTester(t, s, true)
	tt.Type("说说什么是维度")
	start := time.Now()
	tt.Key(0, ui.KeyEnter)
	waitChatGateStarted(t, provider.started)
	tt.Frame()
	tt.Frame()
	t.Log("first visible segment", time.Since(start))
	if s.StreamingText != "先前的片段" || !tt.HasText("先前的片段") || !s.canInterruptChat() {
		t.Fatal("no visible lesson", s.StreamingText, tt.Texts())
	}
	tt.Type("改成一句话")
	tt.Key(0, ui.KeyEnter)
	if s.FreeAskQuestion != "改成一句话" || provider.calls.Load() != 1 {
		t.Fatal("plain Enter interrupted")
	}
	tt.Key(ui.Ctrl, ui.KeyEnter)
	waitChatGateStarted(t, provider.late)
	settle(s)
	tt.Frame()
	t.Log("stream requests", provider.calls.Load())
	if provider.calls.Load() != 2 || s.Busy || s.StreamingText != "" || s.ErrorBanner != "" || lastMessage(s).Body != "新回答" || tt.HasText("迟到的片段") || tt.HasText("先前的片段") {
		t.Fatal(s.ErrorBanner, tt.Texts())
	}
	events, err := s.harness.Store().ListEvents(s.ActiveSession.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	complete, interrupted := 0, 0
	for _, ev := range events {
		if ev.EventType == memory.StudyTurnEvent {
			complete++
			if !strings.Contains(ev.PayloadJSON, "新回答") {
				t.Fatal(ev.PayloadJSON)
			}
		}
		if ev.EventType == studyInterruptedEvent {
			interrupted++
		}
		if strings.Contains(ev.PayloadJSON, "片段") || strings.Contains(ev.PayloadJSON, "旧的完整回复") {
			t.Fatal("partial or late response saved", ev.EventType)
		}
	}
	if complete != 1 || interrupted != 1 {
		t.Fatal(complete, interrupted)
	}
}

// Text arriving between completion and the next frame must survive both
// removing the status banner and inserting the new reminder.
func TestComposerTypingAsReminderAppears(t *testing.T) {
	s, _ := newHeadlessState(t)
	s.LoadSampleMaterialAsync()
	settle(s)
	s.StatusBanner = "新对话"
	tt := newHeadlessTester(t, s, true)
	target, ok := s.wbSelectedTarget()
	if !ok {
		t.Fatal("missing target")
	}
	s.recordStudy(s.ActiveSession.ID, memory.StudyTurn{
		TargetID: target.ID, Version: target.SemanticVersion, Question: "为什么，留到下次。", Reply: "记下了。",
		Note: memory.StudyNote{Later: "为什么，留到下次。"},
	})
	s.StatusBanner = ""
	tt.Type("现在讲另一个问题")
	if s.FreeAskQuestion != "现在讲另一个问题" {
		t.Fatal("lost first input", s.FreeAskQuestion)
	}
	tt.Key(0, ui.KeyEnter)
	settle(s)
	if lastMessage(s).Study == nil || lastMessage(s).Study.Question != "现在讲另一个问题" {
		t.Fatal("new question not delivered", s.ErrorBanner)
	}
}

// A hidden or minimized window may receive no frame between the worker
// finishing and the user closing it. Saving must not depend on a repaint.
func TestStudyCloseBeforeNextFrame(t *testing.T) {
	for _, interrupt := range []bool{false, true} {
		name := "complete"
		if interrupt {
			name = "interrupted"
		}
		t.Run(name, func(t *testing.T) {
			s, dir := newHeadlessState(t)
			s.LoadSampleMaterialAsync()
			settle(s)
			sid := s.ActiveSession.ID
			s.FreeAskQuestion = "出题前我想先问个问题"
			s.submitChat(false)
			s.wg.Wait() // deliberately no DrainPending
			if s.activeChat == nil || !s.Busy {
				t.Fatal("no pending completion")
			}
			if interrupt && !s.interruptChat() {
				t.Fatal("could not interrupt")
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s.DrainPending() // stale callbacks must not touch a closed store
			r, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			settle(r)
			events, err := r.harness.Store().ListEvents(sid, 0)
			if err != nil {
				t.Fatal(err)
			}
			complete, stopped := 0, 0
			for _, e := range events {
				if e.EventType == memory.StudyTurnEvent {
					complete++
				}
				if e.EventType == studyInterruptedEvent {
					stopped++
				}
			}
			if complete+stopped != 1 || (stopped == 1) != interrupt {
				t.Fatal("unexpected saved events", complete, stopped)
			}
		})
	}
}
