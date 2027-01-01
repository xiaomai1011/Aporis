package llm

import (
	"context"
	"errors"
	"strings"
	"sync"
)

// MockReply 是 MockProvider 预设的单次响应。
type MockReply struct {
	Content      string
	FinishReason string
	Usage        Usage
	ToolCalls    []ToolCall
	Err          error
}

// MockProvider 是可注入的测试用 Provider 实现。
type MockProvider struct {
	Caps    Capabilities
	Replies []MockReply
	Handler func(ctx context.Context, req Request) (Response, error)

	mu    sync.Mutex
	calls []Request
	idx   int
}

func (p *MockProvider) Name() string { return "mock" }

func (p *MockProvider) Capabilities() Capabilities { return p.Caps }

// Calls 返回已收到请求的副本。
func (p *MockProvider) Calls() []Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]Request, len(p.calls))
	copy(out, p.calls)
	return out
}

// Reset 清空调用记录并重置预设响应队列。
func (p *MockProvider) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = nil
	p.idx = 0
}

func (p *MockProvider) respond(ctx context.Context, req Request) (Response, error) {
	p.mu.Lock()
	p.calls = append(p.calls, req)
	handler := p.Handler
	var reply MockReply
	hasReply := false
	if handler == nil && p.idx < len(p.Replies) {
		reply = p.Replies[p.idx]
		p.idx++
		hasReply = true
	}
	p.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	if req.HasImages() && !p.Caps.Vision {
		return Response{}, ErrVisionNotSupported
	}
	if handler != nil {
		resp, err := handler(ctx, req)
		if err != nil {
			return Response{}, err
		}
		if resp.Model == "" {
			resp.Model = req.Model
		}
		if resp.FinishReason == "" {
			resp.FinishReason = "stop"
		}
		return resp, nil
	}
	if !hasReply {
		return Response{}, errors.New("mock: 没有可用的预设响应")
	}
	if reply.Err != nil {
		return Response{}, reply.Err
	}
	resp := Response{
		Content:      reply.Content,
		Model:        req.Model,
		FinishReason: reply.FinishReason,
		Usage:        reply.Usage,
		ToolCalls:    reply.ToolCalls,
	}
	if resp.FinishReason == "" {
		resp.FinishReason = "stop"
	}
	return resp, nil
}

func (p *MockProvider) Chat(ctx context.Context, req Request) (Response, error) {
	return p.respond(ctx, req)
}

func (p *MockProvider) StreamChat(ctx context.Context, req Request, onChunk StreamCallback) (Response, error) {
	resp, err := p.respond(ctx, req)
	if err != nil {
		return Response{}, err
	}
	if onChunk == nil {
		return resp, nil
	}
	var built strings.Builder
	for _, r := range []rune(resp.Content) {
		if err := ctx.Err(); err != nil {
			resp.Content = built.String()
			return resp, err
		}
		delta := string(r)
		built.WriteString(delta)
		if err := onChunk(StreamChunk{Delta: delta}); err != nil {
			resp.Content = built.String()
			return resp, err
		}
	}
	u := resp.Usage
	if err := onChunk(StreamChunk{FinishReason: resp.FinishReason, Usage: &u, Done: true}); err != nil {
		resp.Content = built.String()
		return resp, err
	}
	return resp, nil
}

var _ Provider = (*MockProvider)(nil)
