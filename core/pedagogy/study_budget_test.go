package pedagogy

import (
	"context"
	"errors"
	"strings"
	"testing"

	hctx "github.com/xiaomai1011/Aporis/core/context"
	"github.com/xiaomai1011/Aporis/core/llm"
)

func TestStudyContextWindowErrorAndWindowParse(t *testing.T) {
	err := llm.APIError{
		StatusCode: 400,
		Code:       "context_length_exceeded",
		Message:    "This model's maximum context length is 8192 tokens. However, you requested 9000 tokens.",
	}
	if !isStudyContextWindowError(err) {
		t.Fatal("expected context window error")
	}
	if got := studyContextWindowLimit(err); got != 8192 {
		t.Fatalf("window=%d want 8192", got)
	}
	plain := errors.New("prompt is too long: 250000 tokens > 200000 maximum")
	if !isStudyContextWindowError(plain) || studyContextWindowLimit(plain) != 200000 {
		t.Fatalf("plain parse failed: %d", studyContextWindowLimit(plain))
	}
	if isStudyContextWindowError(llm.APIError{StatusCode: 429, Message: "maximum context length is 8192 tokens"}) {
		t.Fatal("rate limit must not be retried")
	}
	if isStudyContextWindowError(errors.New("connection reset")) {
		t.Fatal("ordinary error must not be retried")
	}
}

func TestStudyRetryGuards(t *testing.T) {
	ctx := context.Background()
	req := FollowUpAskRequest{Study: true, Question: "再讲讲"}
	win := llm.APIError{StatusCode: 400, Code: "context_length_exceeded", Message: "maximum context length is 2048 tokens"}
	if !studyRetryAllowed(ctx, req, win, 0) {
		t.Fatal("expected retry allowed")
	}
	if studyRetryAllowed(ctx, req, win, 3) {
		t.Fatal("retry after visible delta")
	}
	if studyRetryAllowed(ctx, req, errors.New("plain failure"), 0) {
		t.Fatal("ordinary error retried")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if studyRetryAllowed(cancelled, req, win, 0) {
		t.Fatal("cancelled context retried")
	}
	exam := req
	exam.Mode = "assessment"
	exam.ActivityID = "act-1"
	if studyRetryAllowed(ctx, exam, win, 0) {
		t.Fatal("exam help retried")
	}
}

func TestStudyFollowUpRetriesOnceAfterContextWindow(t *testing.T) {
	calls := 0
	provider := &ptProvider{stream: func(req llm.Request, onChunk llm.StreamCallback) (llm.Response, error) {
		calls++
		if calls == 1 {
			return llm.Response{}, llm.APIError{StatusCode: 400, Code: "context_length_exceeded", Message: "maximum context length is 1400 tokens"}
		}
		raw := "第二次回答完整呈现。\n" + studyNoteMarker + `{"later":"下次再讲"}`
		if onChunk != nil {
			if err := onChunk(llm.StreamChunk{Delta: raw}); err != nil {
				return llm.Response{}, err
			}
		}
		return llm.Response{Content: raw, FinishReason: "stop"}, nil
	}}
	f := newPTFixture(t, "焦点材料：勾股定理 a^2+b^2=c^2。", provider, func(cfg *TutorConfig) {
		cfg.Budget.MaxTotalTokens = 6000
	})
	target := f.addTarget("勾股定理", "会用勾股定理", "", nil)
	hist := make([]hctx.Turn, 0, 16)
	for i := 0; i < 8; i++ {
		hist = append(hist, hctx.Turn{Role: llm.RoleUser, Content: "很早以前的问题：请解释这个知识点的一段比较长的历史内容。"},
			hctx.Turn{Role: llm.RoleAssistant, Content: "很早以前的回答：这是一段比较长的历史回答内容，用于占用上下文窗口。"})
	}
	var chunks []string
	res, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		Study: true, TargetID: target.ID, SessionID: f.session.ID,
		Question: "我这轮完整的问题是：为什么平方要加在两条直角边上？",
		History:  hist, OnChunk: func(c llm.StreamChunk) error {
			if c.Delta != "" {
				chunks = append(chunks, c.Delta)
			}
			return nil
		},
	})
	if err != nil {
		est := hctx.DefaultEstimator{}
		debug := 0
		for _, m := range provider.Calls()[0].Messages {
			debug += est.Estimate(m.TextContent())
		}
		t.Fatalf("err=%v calls=%d msgs=%d est=%d", err, len(provider.Calls()), len(provider.Calls()[0].Messages), debug)
	}
	if calls != 2 || res.Reply != "第二次回答完整呈现。" {
		t.Fatalf("calls=%d reply=%q note=%+v", calls, res.Reply, res.StudyNote)
	}
	reqs := provider.Calls()
	if len(reqs) != 2 {
		t.Fatalf("provider calls=%d", len(reqs))
	}
	firstText, secondText := msgText(reqs[0]), msgText(reqs[1])
	for _, must := range []string{studyStyle, studyNotePrompt, target.Title, "为什么平方要加在两条直角边上？", "焦点材料：勾股定理 a^2+b^2=c^2。"} {
		if !strings.Contains(secondText, must) {
			t.Fatalf("retry lost %q", must)
		}
	}
	if len(reqs[0].Messages) <= len(reqs[1].Messages) {
		t.Fatalf("history was not reduced: first=%d second=%d", len(reqs[0].Messages), len(reqs[1].Messages))
	}
	if strings.TrimSpace(strings.Join(chunks, "")) != "第二次回答完整呈现。" {
		t.Fatalf("chunks=%q", strings.Join(chunks, ""))
	}
	_ = firstText
}

func msgText(req llm.Request) string {
	var b strings.Builder
	for _, m := range req.Messages {
		b.WriteString(m.TextContent())
		b.WriteString("\n")
	}
	return b.String()
}
