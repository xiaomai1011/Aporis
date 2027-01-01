package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// ProviderKind 标识模型服务类型。
type ProviderKind string

const (
	ProviderOpenAI ProviderKind = "openai"
	ProviderOllama ProviderKind = "ollama"
	ProviderCustom ProviderKind = "custom"
)

const (
	defaultOpenAIBaseURL = "https://api.openai.com/v1"
	defaultOllamaBaseURL = "http://127.0.0.1:11434/v1"
	defaultTimeout       = 90 * time.Second
	maxSSELineSize       = 1 << 20
)

// Config 是 OpenAI 兼容客户端的配置。
type Config struct {
	Provider       ProviderKind
	BaseURL        string
	APIKey         string
	Model          string
	SupportsVision *bool
	Timeout        time.Duration
	ExtraHeaders   map[string]string
	HTTPClient     *http.Client
}

// OpenAIClient 适配 OpenAI 兼容 API（含 Ollama /v1 接口）。
type OpenAIClient struct {
	provider       ProviderKind
	endpoint       string
	modelsEndpoint string
	apiKey         string
	model          string
	vision         *bool
	extra          map[string]string
	httpClient     *http.Client
}

// InferVisionSupport 根据常见多模态模型名称启发式推断是否支持图像输入。
func InferVisionSupport(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return false
	}
	patterns := []string{
		"gpt-4o", "gpt-4.1", "gpt-4-turbo", "gpt-4-vision", "gpt-5",
		"chatgpt-4o", "o1", "o3", "o4",
		"gemini", "claude",
		"vision", "-vl", "vl-", "llava", "pixtral", "internvl",
		"minicpm-v", "moondream", "glm-4v", "glm-4.1v", "cogvlm",
		"multimodal", "gemma-3", "gemma3", "grok-4", "phi-4",
	}
	for _, p := range patterns {
		if strings.Contains(m, p) {
			return true
		}
	}
	return false
}

// NewOpenAIClient 创建 OpenAI 兼容客户端。
func NewOpenAIClient(cfg Config) (*OpenAIClient, error) {
	provider := cfg.Provider
	if provider == "" {
		provider = ProviderOpenAI
	}
	base := strings.TrimSpace(cfg.BaseURL)
	switch provider {
	case ProviderOpenAI:
		if base == "" {
			base = defaultOpenAIBaseURL
		}
	case ProviderOllama:
		if base == "" {
			base = defaultOllamaBaseURL
		}
	}
	if base == "" {
		return nil, ErrMissingBaseURL
	}
	base = strings.TrimRight(base, "/")
	endpoint := base
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}
	modelsEndpoint := base
	if strings.HasSuffix(modelsEndpoint, "/chat/completions") {
		modelsEndpoint = strings.TrimSuffix(modelsEndpoint, "/chat/completions")
	}
	if !strings.HasSuffix(modelsEndpoint, "/models") {
		modelsEndpoint += "/models"
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	client := cfg.HTTPClient
	if client != nil {
		copied := *client
		if copied.Timeout == 0 {
			copied.Timeout = timeout
		}
		client = &copied
	} else {
		client = &http.Client{Timeout: timeout}
	}

	var vision *bool
	if cfg.SupportsVision != nil {
		v := *cfg.SupportsVision
		vision = &v
	}
	extra := make(map[string]string, len(cfg.ExtraHeaders))
	for k, v := range cfg.ExtraHeaders {
		extra[k] = v
	}
	return &OpenAIClient{
		provider:       provider,
		endpoint:       endpoint,
		modelsEndpoint: modelsEndpoint,
		apiKey:         strings.TrimSpace(cfg.APIKey),
		model:          strings.TrimSpace(cfg.Model),
		vision:         vision,
		extra:          extra,
		httpClient:     client,
	}, nil
}

func (c *OpenAIClient) Name() string { return string(c.provider) }

// FetchModels 根据配置拉取 OpenAI 兼容模型列表（同时兼容 Ollama 的 models 字段）。
func FetchModels(ctx context.Context, cfg Config) ([]string, error) {
	c, err := NewOpenAIClient(cfg)
	if err != nil {
		return nil, err
	}
	return c.ListModels(ctx)
}

// ListModels 发送 GET <base>/models 并返回去重、按字典序排序后的模型 ID 列表。
func (c *OpenAIClient) ListModels(ctx context.Context) ([]string, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.modelsEndpoint, nil)
	if err != nil {
		return nil, err
	}
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	for k, v := range c.extra {
		httpReq.Header.Set(k, v)
	}
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("请求模型列表失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, c.apiErrorFromBody(resp.StatusCode, raw)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("读取模型列表失败: %w", err)
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("解析模型列表失败: %w", err)
	}
	seen := make(map[string]struct{}, len(payload.Data)+len(payload.Models))
	out := make([]string, 0, len(payload.Data)+len(payload.Models))
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, m := range payload.Data {
		add(m.ID)
	}
	for _, m := range payload.Models {
		add(m.Name)
	}
	sort.Strings(out)
	return out, nil
}

func (c *OpenAIClient) visionEnabled(model string) bool {
	if c.vision != nil {
		return *c.vision
	}
	return InferVisionSupport(model)
}

func (c *OpenAIClient) Capabilities() Capabilities {
	return Capabilities{
		Vision:    c.visionEnabled(c.model),
		Streaming: true,
		JSONMode:  true,
		Tools:     true,
	}
}

func (c *OpenAIClient) validate(req Request) (string, error) {
	if len(req.Messages) == 0 {
		return "", ErrEmptyMessages
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = c.model
	}
	if model == "" {
		return "", ErrMissingModel
	}
	if req.HasImages() && !c.visionEnabled(model) {
		return "", ErrVisionNotSupported
	}
	return model, nil
}

// Chat 发送非流式请求。
func (c *OpenAIClient) Chat(ctx context.Context, req Request) (Response, error) {
	model, err := c.validate(req)
	if err != nil {
		return Response{}, err
	}
	body, err := c.buildPayload(req, model, false)
	if err != nil {
		return Response{}, err
	}
	resp, err := c.do(ctx, body, false)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Response{}, c.readAPIError(resp)
	}
	return c.decodeResponse(resp.Body)
}

// StreamChat 发送流式请求；上游忽略 stream:true 时自动降级解析完整 JSON。
func (c *OpenAIClient) StreamChat(ctx context.Context, req Request, onChunk StreamCallback) (Response, error) {
	if onChunk == nil {
		onChunk = func(StreamChunk) error { return nil }
	}
	model, err := c.validate(req)
	if err != nil {
		return Response{}, err
	}
	body, err := c.buildPayload(req, model, true)
	if err != nil {
		return Response{}, err
	}
	resp, err := c.do(ctx, body, true)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Response{}, c.readAPIError(resp)
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		return c.readSSE(ctx, resp.Body, onChunk)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		if ctx.Err() != nil {
			return Response{}, ctx.Err()
		}
		return Response{}, fmt.Errorf("读取模型响应失败: %w", err)
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.HasPrefix(trimmed, []byte("data:")) {
		return c.readSSE(ctx, bytes.NewReader(raw), onChunk)
	}
	if bytes.HasPrefix(trimmed, []byte("{")) {
		return c.fallbackJSON(trimmed, onChunk)
	}
	return Response{}, fmt.Errorf("无法解析模型响应（Content-Type=%q）", ct)
}

func (c *OpenAIClient) do(ctx context.Context, body []byte, stream bool) (*http.Response, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	}
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	for k, v := range c.extra {
		httpReq.Header.Set(k, v)
	}
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("请求模型服务失败: %w", err)
	}
	return resp, nil
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    any            `json:"content"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	Name       string         `json:"name,omitempty"`
}

type wireToolFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type wireTool struct {
	Type     string           `json:"type"`
	Function wireToolFunction `json:"function"`
}

type wireToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireToolCall struct {
	Index    int                  `json:"index,omitempty"`
	ID       string               `json:"id,omitempty"`
	Type     string               `json:"type,omitempty"`
	Function wireToolCallFunction `json:"function"`
}

type chatPayload struct {
	Model          string          `json:"model"`
	Messages       []wireMessage   `json:"messages"`
	Temperature    *float64        `json:"temperature,omitempty"`
	MaxTokens      int             `json:"max_tokens,omitempty"`
	ResponseFormat *ResponseFormat `json:"response_format,omitempty"`
	Stop           []string        `json:"stop,omitempty"`
	Stream         bool            `json:"stream,omitempty"`
	Tools          []wireTool      `json:"tools,omitempty"`
	ToolChoice     string          `json:"tool_choice,omitempty"`
}

func (c *OpenAIClient) buildPayload(req Request, model string, stream bool) ([]byte, error) {
	msgs := make([]wireMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		content, err := encodeContent(m)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, wireMessage{
			Role:       m.Role,
			Content:    content,
			ToolCalls:  encodeToolCalls(m.ToolCalls),
			ToolCallID: m.ToolCallID,
			Name:       m.Name,
		})
	}
	payload := chatPayload{
		Model:       model,
		Messages:    msgs,
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
		Stop:        req.Stop,
		Stream:      stream,
	}
	if req.ResponseFormat != nil && req.ResponseFormat.Type != "" {
		payload.ResponseFormat = req.ResponseFormat
	}
	if len(req.Tools) > 0 {
		tools := make([]wireTool, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, wireTool{
				Type: "function",
				Function: wireToolFunction{
					Name:        t.Name,
					Description: t.Description,
					Parameters:  t.Parameters,
				},
			})
		}
		payload.Tools = tools
		if req.ToolChoice != "" {
			payload.ToolChoice = req.ToolChoice
		}
	}
	return json.Marshal(payload)
}

func encodeToolCalls(calls []ToolCall) []wireToolCall {
	if len(calls) == 0 {
		return nil
	}
	out := make([]wireToolCall, 0, len(calls))
	for _, call := range calls {
		out = append(out, wireToolCall{
			ID:   call.ID,
			Type: "function",
			Function: wireToolCallFunction{
				Name:      call.Name,
				Arguments: call.Arguments,
			},
		})
	}
	return out
}

func decodeToolCalls(calls []wireToolCall) []ToolCall {
	if len(calls) == 0 {
		return nil
	}
	out := make([]ToolCall, 0, len(calls))
	for _, call := range calls {
		out = append(out, ToolCall{
			ID:        call.ID,
			Name:      call.Function.Name,
			Arguments: call.Function.Arguments,
		})
	}
	return out
}

func encodeContent(m Message) (any, error) {
	if !m.HasImages() {
		return m.TextContent(), nil
	}
	parts := make([]any, 0, len(m.Parts)+1)
	if m.Content != "" {
		parts = append(parts, map[string]any{"type": "text", "text": m.Content})
	}
	for _, p := range m.Parts {
		switch p.Type {
		case PartText:
			if p.Text != "" {
				parts = append(parts, map[string]any{"type": "text", "text": p.Text})
			}
		case PartImage:
			url, err := p.DataURL()
			if err != nil {
				return nil, err
			}
			parts = append(parts, map[string]any{
				"type":      "image_url",
				"image_url": map[string]string{"url": url},
			})
		}
	}
	return parts, nil
}

type wireChoice struct {
	Message struct {
		Content   string         `json:"content"`
		ToolCalls []wireToolCall `json:"tool_calls"`
	} `json:"message"`
	Delta struct {
		Content   string         `json:"content"`
		ToolCalls []wireToolCall `json:"tool_calls"`
	} `json:"delta"`
	FinishReason string `json:"finish_reason"`
}

type wireResponse struct {
	Model   string          `json:"model"`
	Choices []wireChoice    `json:"choices"`
	Usage   Usage           `json:"usage"`
	Error   json.RawMessage `json:"error"`
}

type wireStreamResponse struct {
	Model   string          `json:"model"`
	Choices []wireChoice    `json:"choices"`
	Usage   *Usage          `json:"usage"`
	Error   json.RawMessage `json:"error"`
}

func (c *OpenAIClient) decodeResponse(r io.Reader) (Response, error) {
	var wr wireResponse
	if err := json.NewDecoder(r).Decode(&wr); err != nil {
		return Response{}, fmt.Errorf("解析模型响应失败: %w", err)
	}
	if hasError(wr.Error) {
		return Response{}, c.apiErrorFromBody(http.StatusOK, []byte(`{"error":`+string(wr.Error)+`}`))
	}
	out := Response{Model: wr.Model, Usage: wr.Usage}
	if len(wr.Choices) > 0 {
		out.Content = wr.Choices[0].Message.Content
		out.FinishReason = wr.Choices[0].FinishReason
		out.ToolCalls = decodeToolCalls(wr.Choices[0].Message.ToolCalls)
	}
	return out, nil
}

func (c *OpenAIClient) fallbackJSON(raw []byte, onChunk StreamCallback) (Response, error) {
	out, err := c.decodeResponse(bytes.NewReader(raw))
	if err != nil {
		return Response{}, err
	}
	u := out.Usage
	if err := onChunk(StreamChunk{Delta: out.Content, FinishReason: out.FinishReason, Usage: &u, Done: true}); err != nil {
		return out, err
	}
	return out, nil
}

func (c *OpenAIClient) readSSE(ctx context.Context, r io.Reader, onChunk StreamCallback) (Response, error) {
	var out Response
	var content strings.Builder
	toolCallsByIndex := make(map[int]*ToolCall)
	collectToolCalls := func() []ToolCall {
		if len(toolCallsByIndex) == 0 {
			return nil
		}
		indices := make([]int, 0, len(toolCallsByIndex))
		for idx := range toolCallsByIndex {
			indices = append(indices, idx)
		}
		sort.Ints(indices)
		calls := make([]ToolCall, 0, len(indices))
		for _, idx := range indices {
			calls = append(calls, *toolCallsByIndex[idx])
		}
		return calls
	}
	setPartial := func() {
		out.Content = content.String()
		out.ToolCalls = collectToolCalls()
	}
	done := false
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), maxSSELineSize)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			setPartial()
			return out, err
		}
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" || strings.HasPrefix(line, ":") || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			chunk := StreamChunk{FinishReason: out.FinishReason, Done: true}
			if out.Usage != (Usage{}) {
				u := out.Usage
				chunk.Usage = &u
			}
			if err := onChunk(chunk); err != nil {
				setPartial()
				return out, err
			}
			done = true
			break
		}
		var sr wireStreamResponse
		if err := json.Unmarshal([]byte(data), &sr); err != nil {
			setPartial()
			return out, fmt.Errorf("解析流式响应失败: %w", err)
		}
		if hasError(sr.Error) {
			setPartial()
			return out, c.apiErrorFromBody(http.StatusOK, []byte(data))
		}
		if sr.Model != "" {
			out.Model = sr.Model
		}
		if sr.Usage != nil {
			out.Usage = *sr.Usage
		}
		var delta, finish string
		if len(sr.Choices) > 0 {
			delta = sr.Choices[0].Delta.Content
			finish = sr.Choices[0].FinishReason
			for _, tc := range sr.Choices[0].Delta.ToolCalls {
				call := toolCallsByIndex[tc.Index]
				if call == nil {
					call = &ToolCall{}
					toolCallsByIndex[tc.Index] = call
				}
				call.ID += tc.ID
				call.Name += tc.Function.Name
				call.Arguments += tc.Function.Arguments
			}
		}
		if delta != "" {
			content.WriteString(delta)
		}
		if finish != "" {
			out.FinishReason = finish
		}
		if delta == "" && finish == "" && sr.Usage == nil {
			continue
		}
		if err := onChunk(StreamChunk{Delta: delta, FinishReason: finish, Usage: sr.Usage}); err != nil {
			setPartial()
			return out, err
		}
	}
	if err := scanner.Err(); err != nil {
		setPartial()
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, fmt.Errorf("读取流式响应失败: %w", err)
	}
	setPartial()
	if !done {
		if err := ctx.Err(); err != nil {
			return out, err
		}
	}
	return out, nil
}

func (c *OpenAIClient) readAPIError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return c.apiErrorFromBody(resp.StatusCode, raw)
}

func (c *OpenAIClient) apiErrorFromBody(status int, raw []byte) *APIError {
	e := &APIError{StatusCode: status, Provider: string(c.provider)}
	var env struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &env) == nil && hasError(env.Error) {
		var detail struct {
			Message string `json:"message"`
			Code    any    `json:"code"`
			Type    string `json:"type"`
		}
		if json.Unmarshal(env.Error, &detail) == nil && (detail.Message != "" || detail.Type != "" || detail.Code != nil) {
			e.Message = detail.Message
			if detail.Code != nil {
				e.Code = fmt.Sprint(detail.Code)
			}
			if e.Code == "" {
				e.Code = detail.Type
			}
		} else {
			var s string
			if json.Unmarshal(env.Error, &s) == nil {
				e.Message = s
			}
		}
	}
	if e.Message == "" {
		e.Message = strings.TrimSpace(string(raw))
	}
	return e
}

func hasError(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null"
}

var _ Provider = (*OpenAIClient)(nil)
