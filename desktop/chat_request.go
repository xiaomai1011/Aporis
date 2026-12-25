package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/egoist/mygo/ui/markdown"
	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

// Only ordinary chat has a request token. Grading, exams, and help use the
// existing non-interruptible operation and display-commit paths.
type chatRequest struct {
	snap   tutorContextSnapshot
	study  *memory.StudyTurn
	cancel context.CancelFunc
	// Published by the worker, read by Close only after wg.Wait.
	finishStudy func()
}

func (s *AppState) launchChatOp(label string, req *chatRequest, worker func(*engine.Harness, context.Context)) {
	if req == nil {
		s.launchOp(label, worker)
		return
	}
	if s.harness == nil || s.activeChat != nil {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	req.cancel = cancel
	s.activeChat = req
	// The provider already streams progressively. Render each received
	// chunk immediately so the student can interrupt what they just read.
	s.StreamingMD = markdown.Options{Reveal: &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}}
	s.launchOp(label, func(h *engine.Harness, _ context.Context) { worker(h, ctx) })
}

// The UI thread owns both the request identity and the busy counter. Once
// detached, no queued chunk or completion can affect a newer request.
func (s *AppState) endChat() {
	s.activeChat.cancel()
	s.activeChat = nil
	s.StreamingText = ""
	s.StreamingMD = markdown.Options{}
	s.endOp()
}

// Queue text on the UI thread. The context can change after a provider
// callback returns but before the next frame processes this chunk.
func (s *AppState) studyStream(ctx context.Context, req *chatRequest) llm.StreamCallback {
	return func(chunk llm.StreamChunk) error {
		if delta := chunk.Delta; delta != "" && ctx.Err() == nil {
			s.postUI(func() {
				if s.chatMatchesContext(req) {
					s.StreamingText += delta
				}
			})
		}
		return ctx.Err()
	}
}

func (s *AppState) postChatFinish(req *chatRequest, fn func()) {
	if req == nil {
		s.postFinish(fn)
		return
	}
	finish := func() {
		if s.activeChat != req {
			return
		}
		current := s.chatMatchesContext(req)
		s.endChat()
		if current && fn != nil {
			fn()
		}
	}
	if req.study != nil {
		req.finishStudy = finish
	}
	s.postUI(finish)
}

func (s *AppState) chatMatchesContext(req *chatRequest) bool {
	if req == nil || s.activeChat != req || req.snap != s.captureTutorContext() {
		return false
	}
	if req.study == nil {
		return true
	}
	target, ok := s.wbSelectedTarget()
	return ok && s.studying() && target.SemanticVersion == req.study.Version
}

func (s *AppState) canInterruptChat() bool {
	return s.Busy && s.activeOps == 1 && !s.PendingHelpConfirm &&
		s.ActiveActivity == nil && s.ActiveLegacyKPID == "" && len(s.ActiveCheckItems) == 0 &&
		!s.PendingRetry && s.LatestExamDebrief == nil && s.chatMatchesContext(s.activeChat)
}

func (s *AppState) pendingStudyQuestion() string {
	if req := s.activeChat; req != nil && req.study != nil && s.chatMatchesContext(req) {
		return req.study.Question
	}
	return ""
}

// Preserve the student's words so "simpler please" still has an antecedent
// after reopening. No tutor reply, study_turn, note or grade is fabricated.
const studyInterruptedEvent = "study_interrupted"

func interruptedStudyMessage(turn memory.StudyTurn, at time.Time) ChatMessage {
	if at.IsZero() {
		at = time.Now()
	}
	return ChatMessage{
		Role: "user", Title: "连续追问", Body: turn.Question, Badge: "已打断",
		Timestamp: at.Local().Format("2006-01-02 15:04:05"), Study: &turn,
	}
}

func (s *AppState) interruptChat() bool {
	if !s.canInterruptChat() {
		return false
	}
	req := s.activeChat
	s.endChat()
	if req.study != nil {
		payload, _ := json.Marshal(req.study)
		ev, err := s.harness.Store().AppendEvent(memory.Event{
			SessionID: req.snap.SessionID, EventType: studyInterruptedEvent, PayloadJSON: string(payload),
		})
		if err != nil {
			s.StatusBanner = "上一个已打断的问题仅在本次打开期间保留。"
		}
		s.Messages = append(s.Messages, interruptedStudyMessage(*req.study, ev.CreatedAt))
	} else if n := len(s.Messages); n > 0 && s.Messages[n-1].Role == "user" {
		s.Messages[n-1].Badge = "已打断"
	}
	return true
}
