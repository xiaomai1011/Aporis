package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func floatPtr(v float64) *float64 { return &v }
func boolPtr(v bool) *bool        { return &v }

func newClient(t *testing.T, cfg Config) *OpenAIClient {
	t.Helper()
	c, err := NewOpenAIClient(cfg)
	if err != nil {
		t.Fatalf("NewOpenAIClient: %v", err)
	}
	return c
}

func TestContentPartsAndMessages(t *testing.T) {
	text := TextPart("你好")
	if text.Type != PartText || text.Text != "你好" {
		t.Fatalf("unexpected text part: %+v", text)
	}
	img := ImageBytesPart([]byte("hello"), "image/png")
	url, err := img.DataURL()
	if err != nil {
		t.Fatalf("DataURL: %v", err)
	}
	want := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("hello"))
	if url != want {
		t.Fatalf("DataURL = %q, want %q", url, want)
	}
	if got, err := ImageURLPart("https://example.com/a.png").DataURL(); err != nil || got != "https://example.com/a.png" {
		t.Fatalf("image URL DataURL = %q, %v", got, err)
	}
	if _, err := (ContentPart{Type: PartImage}).DataURL(); err == nil {
		t.Fatal("expected error for empty image data")
	}
	if _, err := ImageBytesPart([]byte("x"), "").DataURL(); err == nil {
		t.Fatal("expected error for empty MIME")
	}

	if !UserMultimodalMessage(text, img).HasImages() {
		t.Fatal("multimodal message should report images")
	}
	if UserMessage("纯文本").HasImages() {
		t.Fatal("plain text message should not report images")
	}
	m := UserMultimodalMessage(TextPart("第一段"), TextPart("第二段"), img)
	if got := m.TextContent(); got != "第一段\n第二段" {
		t.Fatalf("TextContent = %q", got)
	}
	if got := AssistantMessage("ok").TextContent(); got != "ok" {
		t.Fatalf("TextContent plain = %q", got)
	}
	req := Request{Messages: []Message{UserMessage("hi"), m}}
	if !req.HasImages() {
		t.Fatal("request should report images")
	}
}

func TestToolMessageConstructorsAndCapabilities(t *testing.T) {
	if RoleTool != "tool" {
		t.Fatalf("RoleTool = %q, want tool", RoleTool)
	}
	call := ToolCall{ID: "call_1", Name: "lookup", Arguments: `{"q":"x"}`}
	assistant := AssistantToolCallsMessage("thinking", []ToolCall{call})
	if assistant.Role != RoleAssistant || assistant.Content != "thinking" || len(assistant.ToolCalls) != 1 || assistant.ToolCalls[0] != call {
		t.Fatalf("unexpected assistant tool call message: %+v", assistant)
	}
	result := ToolResultMessage("call_1", "lookup", `{"ok":true}`)
	if result.Role != RoleTool || result.ToolCallID != "call_1" || result.Name != "lookup" || result.Content != `{"ok":true}` {
		t.Fatalf("unexpected tool result message: %+v", result)
	}
	c := newClient(t, Config{Provider: ProviderOpenAI, Model: "gpt-4o-mini"})
	if !c.Capabilities().Tools {
		t.Fatal("OpenAIClient should advertise tool calling support")
	}
}

func TestChatSuccessAndHeaders(t *testing.T) {
	var gotPath, gotAuth, gotContentType string
	var gotBody map[string]any
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"gpt-4o-mini","choices":[{"message":{"role":"assistant","content":"你好，世界"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`)
	}))
	defer srv.Close()

	c := newClient(t, Config{
		Provider: ProviderOpenAI,
		BaseURL:  srv.URL + "/v1/",
		APIKey:   "sk-test",
		Model:    "gpt-4o-mini",
	})
	resp, err := c.Chat(context.Background(), Request{
		Messages: []Message{SystemMessage("你是助教"), UserMessage("你好")},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	<-done
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotAuth != "Bearer sk-test" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if gotContentType != "application/json" {
		t.Fatalf("Content-Type = %q", gotContentType)
	}
	if gotBody["model"] != "gpt-4o-mini" {
		t.Fatalf("model in body = %v", gotBody["model"])
	}
	if _, ok := gotBody["temperature"]; ok {
		t.Fatalf("temperature should be omitted when nil, body=%v", gotBody)
	}
	if _, ok := gotBody["stream"]; ok {
		t.Fatalf("stream should be omitted for non-stream request, body=%v", gotBody)
	}
	if resp.Content != "你好，世界" || resp.Model != "gpt-4o-mini" || resp.FinishReason != "stop" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if resp.Usage.TotalTokens != 7 || resp.Usage.PromptTokens != 3 || resp.Usage.CompletionTokens != 4 {
		t.Fatalf("unexpected usage: %+v", resp.Usage)
	}
}

func TestChatTemperatureZeroAndJSONMode(t *testing.T) {
	var rawBody []byte
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		rawBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"{\"ok\":true}"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "gpt-4o-mini"})
	_, err := c.Chat(context.Background(), Request{
		Messages:       []Message{UserMessage("输出 JSON")},
		Temperature:    floatPtr(0),
		MaxTokens:      128,
		ResponseFormat: &ResponseFormat{Type: "json_object"},
		Stop:           []string{"END"},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	<-done
	s := string(rawBody)
	if !strings.Contains(s, `"temperature":0`) {
		t.Fatalf("temperature 0 not serialized as 0: %s", s)
	}
	if !strings.Contains(s, `"response_format":{"type":"json_object"}`) {
		t.Fatalf("response_format missing: %s", s)
	}
	if !strings.Contains(s, `"max_tokens":128`) || !strings.Contains(s, `"stop":["END"]`) {
		t.Fatalf("max_tokens/stop missing: %s", s)
	}
}

func TestChatToolCallingRoundTrip(t *testing.T) {
	var rawRequest []byte
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		rawRequest, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"gpt-4o-mini","choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_weather_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":20,"completion_tokens":8,"total_tokens":28}}`)
	}))
	defer srv.Close()

	c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL + "/v1", APIKey: "k", Model: "gpt-4o-mini"})
	tools := []ToolDefinition{{
		Name:        "get_weather",
		Description: "Get current weather",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"city": map[string]any{"type": "string"},
			},
			"required": []string{"city"},
		},
	}}
	wantCall := ToolCall{ID: "call_weather_1", Name: "get_weather", Arguments: `{"city":"Paris"}`}
	resp, err := c.Chat(context.Background(), Request{
		Messages: []Message{
			UserMessage("What is the weather in Paris?"),
			AssistantToolCallsMessage("", []ToolCall{wantCall}),
			ToolResultMessage("call_weather_1", "get_weather", `{"temperature_c":21}`),
		},
		Tools:      tools,
		ToolChoice: "auto",
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	<-done

	var body struct {
		Tools []struct {
			Type     string `json:"type"`
			Function struct {
				Name        string         `json:"name"`
				Description string         `json:"description"`
				Parameters  map[string]any `json:"parameters"`
			} `json:"function"`
		} `json:"tools"`
		ToolChoice string `json:"tool_choice"`
		Messages   []struct {
			Role      string `json:"role"`
			Content   string `json:"content"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
			ToolCallID string `json:"tool_call_id"`
			Name       string `json:"name"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(rawRequest, &body); err != nil {
		t.Fatalf("decode request: %v\n%s", err, rawRequest)
	}
	if len(body.Tools) != 1 || body.Tools[0].Type != "function" || body.Tools[0].Function.Name != "get_weather" ||
		body.Tools[0].Function.Description != "Get current weather" || body.Tools[0].Function.Parameters["type"] != "object" {
		t.Fatalf("unexpected tools payload: %+v", body.Tools)
	}
	if body.ToolChoice != "auto" {
		t.Fatalf("tool_choice = %q, want auto", body.ToolChoice)
	}
	if len(body.Messages) != 3 {
		t.Fatalf("messages len = %d, want 3: %s", len(body.Messages), rawRequest)
	}
	if body.Messages[0].Role != RoleUser || body.Messages[0].Content != "What is the weather in Paris?" {
		t.Fatalf("unexpected user message: %+v", body.Messages[0])
	}
	assistant := body.Messages[1]
	if assistant.Role != RoleAssistant || len(assistant.ToolCalls) != 1 {
		t.Fatalf("unexpected assistant message: %+v", assistant)
	}
	gotCall := assistant.ToolCalls[0]
	if gotCall.ID != wantCall.ID || gotCall.Type != "function" || gotCall.Function.Name != wantCall.Name || gotCall.Function.Arguments != wantCall.Arguments {
		t.Fatalf("unexpected assistant tool call: %+v", gotCall)
	}
	toolResult := body.Messages[2]
	if toolResult.Role != RoleTool || toolResult.Content != `{"temperature_c":21}` || toolResult.ToolCallID != wantCall.ID || toolResult.Name != wantCall.Name {
		t.Fatalf("unexpected tool result message: %+v", toolResult)
	}

	var rawBody struct {
		Messages []map[string]json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal(rawRequest, &rawBody); err != nil {
		t.Fatalf("decode raw messages: %v", err)
	}
	if _, ok := rawBody.Messages[0]["tool_calls"]; ok {
		t.Fatalf("user message must omit tool_calls: %s", rawRequest)
	}
	if _, ok := rawBody.Messages[1]["tool_call_id"]; ok {
		t.Fatalf("assistant message must omit tool_call_id: %s", rawRequest)
	}
	if _, ok := rawBody.Messages[1]["name"]; ok {
		t.Fatalf("assistant message must omit name: %s", rawRequest)
	}
	if _, ok := rawBody.Messages[2]["tool_calls"]; ok {
		t.Fatalf("tool result message must omit tool_calls: %s", rawRequest)
	}

	if resp.FinishReason != "tool_calls" || resp.Usage.TotalTokens != 28 {
		t.Fatalf("unexpected response metadata: %+v", resp)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0] != wantCall {
		t.Fatalf("unexpected decoded tool calls: %+v", resp.ToolCalls)
	}

	raw, err := c.buildPayload(Request{
		Messages: []Message{UserMessage("hi")},
		Tools:    []ToolDefinition{{Name: "ping", Description: "Ping", Parameters: map[string]any{"type": "object"}}},
	}, "gpt-4o-mini", false)
	if err != nil {
		t.Fatalf("buildPayload: %v", err)
	}
	var payloadFields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payloadFields); err != nil {
		t.Fatalf("decode payload fields: %v", err)
	}
	if _, ok := payloadFields["tool_choice"]; ok {
		t.Fatalf("empty tool_choice should be omitted: %s", raw)
	}
}

func TestNoToolsRequestOmitsToolsFields(t *testing.T) {
	var rawBodies [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rawBodies = append(rawBodies, raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL + "/v1", APIKey: "k", Model: "gpt-4o-mini"})
	if _, err := c.Chat(context.Background(), Request{Messages: []Message{SystemMessage("sys"), UserMessage("hi")}}); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if _, err := c.StreamChat(context.Background(), Request{
		Messages:   []Message{UserMessage("hi")},
		ToolChoice: "auto",
	}, nil); err != nil {
		t.Fatalf("StreamChat: %v", err)
	}
	want := []string{
		`{"model":"gpt-4o-mini","messages":[{"role":"system","content":"sys"},{"role":"user","content":"hi"}]}`,
		`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}],"stream":true}`,
	}
	if len(rawBodies) != len(want) {
		t.Fatalf("requests = %d, want %d", len(rawBodies), len(want))
	}
	for i, raw := range rawBodies {
		if string(raw) != want[i] {
			t.Fatalf("request %d body = %s, want %s", i, raw, want[i])
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatalf("decode request %d: %v", i, err)
		}
		if _, ok := fields["tools"]; ok {
			t.Fatalf("request %d must omit tools: %s", i, raw)
		}
		if _, ok := fields["tool_choice"]; ok {
			t.Fatalf("request %d must omit tool_choice: %s", i, raw)
		}
	}
}

func TestOllamaNoAPIKeyAndBaseURLHandling(t *testing.T) {
	var gotAuth, gotTrace string
	var sawRequest bool
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		sawRequest = true
		gotAuth = r.Header.Get("Authorization")
		gotTrace = r.Header.Get("X-Trace")
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"llama3.2","choices":[{"message":{"content":"本地回答"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	c := newClient(t, Config{Provider: ProviderOllama, BaseURL: srv.URL + "/v1", Model: "llama3.2", ExtraHeaders: map[string]string{"X-Trace": "t1"}})
	resp, err := c.Chat(context.Background(), Request{Messages: []Message{UserMessage("hi")}})
	if err != nil || resp.Content != "本地回答" {
		t.Fatalf("Ollama Chat: %+v, %v", resp, err)
	}
	<-done
	if !sawRequest {
		t.Fatal("server not called")
	}
	if gotAuth != "" {
		t.Fatalf("Ollama without APIKey must not send Authorization, got %q", gotAuth)
	}
	if gotTrace != "t1" {
		t.Fatalf("ExtraHeaders not applied, X-Trace=%q", gotTrace)
	}

	if c := newClient(t, Config{Provider: ProviderOllama, Model: "llama3.2"}); c.endpoint != "http://127.0.0.1:11434/v1/chat/completions" {
		t.Fatalf("default ollama endpoint = %q", c.endpoint)
	}
	if c := newClient(t, Config{Provider: ProviderOpenAI, Model: "gpt-4o-mini"}); c.endpoint != "https://api.openai.com/v1/chat/completions" {
		t.Fatalf("default openai endpoint = %q", c.endpoint)
	}
	if c := newClient(t, Config{Provider: ProviderCustom, BaseURL: "http://localhost:8080/v1/chat/completions/", Model: "m"}); c.endpoint != "http://localhost:8080/v1/chat/completions" {
		t.Fatalf("chat/completions suffix should not be duplicated: %q", c.endpoint)
	}
	if _, err := NewOpenAIClient(Config{Provider: ProviderCustom, Model: "m"}); !errors.Is(err, ErrMissingBaseURL) {
		t.Fatalf("expected ErrMissingBaseURL, got %v", err)
	}
	if c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL + "/v1", Model: "m"}); c.Name() != "openai" || !c.Capabilities().Streaming || !c.Capabilities().JSONMode {
		t.Fatalf("unexpected client metadata: %+v", c.Capabilities())
	}
}

func TestMultimodalSerializationAndVisionInference(t *testing.T) {
	var contentRaw json.RawMessage
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		var body struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("decode: %v", err)
		}
		if len(body.Messages) > 0 {
			contentRaw = body.Messages[0].Content
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"看到了"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	// 默认按模型名推断支持视觉。
	c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "gpt-4o"})
	if !c.Capabilities().Vision {
		t.Fatal("gpt-4o should infer vision support")
	}
	if newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL, Model: "gpt-3.5-turbo"}).Capabilities().Vision {
		t.Fatal("gpt-3.5-turbo should not infer vision support")
	}
	if newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL, Model: "gpt-4o", SupportsVision: boolPtr(false)}).Capabilities().Vision {
		t.Fatal("explicit SupportsVision=false must override inference")
	}
	if !newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL, Model: "custom-model", SupportsVision: boolPtr(true)}).Capabilities().Vision {
		t.Fatal("explicit SupportsVision=true must override inference")
	}

	_, err := c.Chat(context.Background(), Request{
		Messages: []Message{UserMultimodalMessage(
			TextPart("请看这张截图"),
			ImageBytesPart([]byte("png-bytes"), "image/png"),
			ImageURLPart("https://example.com/x.jpg"),
		)},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	<-done
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(contentRaw, &parts); err != nil {
		t.Fatalf("content should be array: %s (%v)", string(contentRaw), err)
	}
	if len(parts) != 3 {
		t.Fatalf("parts len = %d: %s", len(parts), string(contentRaw))
	}
	if parts[0].Type != "text" || parts[0].Text != "请看这张截图" {
		t.Fatalf("unexpected text part: %+v", parts[0])
	}
	wantURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("png-bytes"))
	if parts[1].Type != "image_url" || parts[1].ImageURL.URL != wantURL {
		t.Fatalf("unexpected image part: %+v, want %s", parts[1], wantURL)
	}
	if parts[2].Type != "image_url" || parts[2].ImageURL.URL != "https://example.com/x.jpg" {
		t.Fatalf("unexpected image URL part: %+v", parts[2])
	}
}

func TestVisionRejectedLocally(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"should not happen"}}]}`)
	}))
	defer srv.Close()

	c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "gpt-3.5-turbo"})
	req := Request{Messages: []Message{UserMultimodalMessage(TextPart("看图"), ImageBytesPart([]byte("x"), "image/png"))}}
	if _, err := c.Chat(context.Background(), req); !errors.Is(err, ErrVisionNotSupported) {
		t.Fatalf("Chat expected ErrVisionNotSupported, got %v", err)
	}
	if _, err := c.StreamChat(context.Background(), req, func(StreamChunk) error { return nil }); !errors.Is(err, ErrVisionNotSupported) {
		t.Fatalf("StreamChat expected ErrVisionNotSupported, got %v", err)
	}
	if n := atomic.LoadInt32(&hits); n != 0 {
		t.Fatalf("vision rejection must not hit network, hits=%d", n)
	}
}

func TestRequestValidation(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"model":%q,"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`, body["model"])
	}))
	defer srv.Close()

	c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL, Model: ""})
	if _, err := c.Chat(context.Background(), Request{}); !errors.Is(err, ErrEmptyMessages) {
		t.Fatalf("expected ErrEmptyMessages, got %v", err)
	}
	if _, err := c.Chat(context.Background(), Request{Messages: []Message{UserMessage("hi")}}); !errors.Is(err, ErrMissingModel) {
		t.Fatalf("expected ErrMissingModel, got %v", err)
	}
	if n := atomic.LoadInt32(&hits); n != 0 {
		t.Fatalf("validation errors must not hit network, hits=%d", n)
	}
	resp, err := c.Chat(context.Background(), Request{Model: "req-model", Messages: []Message{UserMessage("hi")}})
	if err != nil || resp.Model != "req-model" {
		t.Fatalf("request model override: %+v, %v", resp, err)
	}
}

func TestUpstreamErrorMapping(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		wantSent error
		wantCode string
		wantMsg  string
	}{
		{
			name:     "400 vision unsupported",
			status:   http.StatusBadRequest,
			body:     `{"error":{"message":"Invalid content type. image_url is only supported by certain models.","type":"invalid_request_error","code":"invalid_value"}}`,
			wantSent: ErrVisionNotSupported,
			wantCode: "invalid_value",
			wantMsg:  "image_url",
		},
		{
			name:     "422 multimodal unsupported",
			status:   http.StatusUnprocessableEntity,
			body:     `{"error":{"message":"This model does not support multimodal vision input"}}`,
			wantSent: ErrVisionNotSupported,
			wantMsg:  "multimodal",
		},
		{
			name:     "401 unauthorized",
			status:   http.StatusUnauthorized,
			body:     `{"error":{"message":"Incorrect API key provided","type":"invalid_request_error","code":"invalid_api_key"}}`,
			wantSent: ErrUnauthorized,
			wantCode: "invalid_api_key",
			wantMsg:  "Incorrect API key",
		},
		{
			name:     "403 forbidden",
			status:   http.StatusForbidden,
			body:     `{"error":{"message":"forbidden"}}`,
			wantSent: ErrUnauthorized,
		},
		{
			name:     "429 rate limited",
			status:   http.StatusTooManyRequests,
			body:     `{"error":{"message":"Rate limit reached","code":"rate_limit_exceeded"}}`,
			wantSent: ErrRateLimited,
			wantCode: "rate_limit_exceeded",
		},
		{
			name:    "ollama string error",
			status:  http.StatusNotFound,
			body:    `{"error":"model \"foo\" not found"}`,
			wantMsg: "not found",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "gpt-4o"})
			_, err := c.Chat(context.Background(), Request{Messages: []Message{UserMessage("hi")}})
			if err == nil {
				t.Fatal("expected error")
			}
			if tc.wantSent != nil && !errors.Is(err, tc.wantSent) {
				t.Fatalf("errors.Is(%v, %v) = false", err, tc.wantSent)
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("expected *APIError, got %T: %v", err, err)
			}
			if apiErr.StatusCode != tc.status || apiErr.Provider != "openai" {
				t.Fatalf("unexpected APIError: %+v", apiErr)
			}
			if tc.wantCode != "" && apiErr.Code != tc.wantCode {
				t.Fatalf("code = %q, want %q", apiErr.Code, tc.wantCode)
			}
			if tc.wantMsg != "" && !strings.Contains(apiErr.Message, tc.wantMsg) {
				t.Fatalf("message = %q, want contains %q", apiErr.Message, tc.wantMsg)
			}
			if !strings.Contains(err.Error(), "模型 API 错误") {
				t.Fatalf("Error() should be descriptive: %v", err)
			}
		})
	}
}

func TestSSEStreamingChineseAndUsage(t *testing.T) {
	var gotStream bool
	var gotAccept string
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotStream, _ = body["stream"].(bool)
		gotAccept = r.Header.Get("Accept")
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		flusher, _ := w.(http.Flusher)
		lines := []string{
			": keep-alive comment",
			"",
			`data: {"model":"gpt-4o","choices":[{"delta":{"role":"assistant"},"finish_reason":null}]}`,
			"",
			`data: {"model":"gpt-4o","choices":[{"delta":{"content":"你"},"finish_reason":null}]}`,
			"",
			`data: {"choices":[{"delta":{"content":"好"},"finish_reason":null}]}`,
			`data: {"choices":[{"delta":{"content":"，世界"},"finish_reason":null}]}`,
			"",
			`data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
			"",
			"data: [DONE]",
			"",
		}
		for _, line := range lines {
			_, _ = io.WriteString(w, line+"\n")
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "gpt-4o"})
	var deltas []string
	var finishReason string
	var usage *Usage
	var doneSeen bool
	resp, err := c.StreamChat(context.Background(), Request{Messages: []Message{UserMessage("打个招呼")}}, func(ch StreamChunk) error {
		if ch.Delta != "" {
			deltas = append(deltas, ch.Delta)
		}
		if ch.FinishReason != "" {
			finishReason = ch.FinishReason
		}
		if ch.Usage != nil {
			u := *ch.Usage
			usage = &u
		}
		if ch.Done {
			doneSeen = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("StreamChat: %v", err)
	}
	<-done
	if !gotStream || !strings.Contains(gotAccept, "text/event-stream") {
		t.Fatalf("stream flag=%v accept=%q", gotStream, gotAccept)
	}
	if strings.Join(deltas, "") != "你好，世界" {
		t.Fatalf("deltas = %v", deltas)
	}
	if resp.Content != "你好，世界" || resp.Model != "gpt-4o" || resp.FinishReason != "stop" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if resp.Usage.TotalTokens != 15 || usage == nil || usage.TotalTokens != 15 {
		t.Fatalf("unexpected usage: resp=%+v chunk=%+v", resp.Usage, usage)
	}
	if finishReason != "stop" || !doneSeen {
		t.Fatalf("finish=%q done=%v", finishReason, doneSeen)
	}
}

func TestSSEToolCallsAccumulation(t *testing.T) {
	chunks := []map[string]any{
		{
			"model": "gpt-4o",
			"choices": []map[string]any{{
				"delta": map[string]any{
					"role": "assistant",
					"tool_calls": []map[string]any{{
						"index": 0,
						"id":    "call_",
						"type":  "function",
						"function": map[string]any{
							"name":      "get_",
							"arguments": `{"city":`,
						},
					}},
				},
				"finish_reason": nil,
			}},
		},
		{
			"choices": []map[string]any{{
				"delta": map[string]any{
					"tool_calls": []map[string]any{{
						"index": 1,
						"id":    "call_2",
						"type":  "function",
						"function": map[string]any{
							"name":      "lookup",
							"arguments": `{"q":`,
						},
					}},
				},
				"finish_reason": nil,
			}},
		},
		{
			"choices": []map[string]any{{
				"delta": map[string]any{
					"tool_calls": []map[string]any{{
						"index": 0,
						"id":    "1",
						"function": map[string]any{
							"name":      "weather",
							"arguments": `"Paris"}`,
						},
					}},
				},
				"finish_reason": nil,
			}},
		},
		{
			"choices": []map[string]any{{
				"delta": map[string]any{
					"tool_calls": []map[string]any{{
						"index": 1,
						"function": map[string]any{
							"arguments": `"x"}`,
						},
					}},
				},
				"finish_reason": nil,
			}},
		},
		{
			"choices": []map[string]any{{
				"delta":         map[string]any{},
				"finish_reason": "tool_calls",
			}},
			"usage": map[string]any{
				"prompt_tokens":     10,
				"completion_tokens": 6,
				"total_tokens":      16,
			},
		},
	}
	var sse strings.Builder
	for _, chunk := range chunks {
		raw, err := json.Marshal(chunk)
		if err != nil {
			t.Fatalf("marshal chunk: %v", err)
		}
		sse.WriteString("data: ")
		sse.Write(raw)
		sse.WriteString("\n\n")
	}
	sse.WriteString("data: [DONE]\n\n")

	var gotBody struct {
		Stream     bool   `json:"stream"`
		ToolChoice string `json:"tool_choice"`
		Tools      []struct {
			Type     string `json:"type"`
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sse.String())
	}))
	defer srv.Close()

	c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL + "/v1", APIKey: "k", Model: "gpt-4o"})
	var finishReason string
	var doneSeen bool
	resp, err := c.StreamChat(context.Background(), Request{
		Messages: []Message{UserMessage("weather and lookup")},
		Tools: []ToolDefinition{{
			Name:        "get_weather",
			Description: "Get current weather",
			Parameters:  map[string]any{"type": "object"},
		}},
		ToolChoice: "required",
	}, func(ch StreamChunk) error {
		if ch.FinishReason != "" {
			finishReason = ch.FinishReason
		}
		if ch.Done {
			doneSeen = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("StreamChat: %v", err)
	}
	<-done

	if !gotBody.Stream || gotBody.ToolChoice != "required" || len(gotBody.Tools) != 1 || gotBody.Tools[0].Type != "function" || gotBody.Tools[0].Function.Name != "get_weather" {
		t.Fatalf("unexpected streaming tool request: %+v", gotBody)
	}
	wantCalls := []ToolCall{
		{ID: "call_1", Name: "get_weather", Arguments: `{"city":"Paris"}`},
		{ID: "call_2", Name: "lookup", Arguments: `{"q":"x"}`},
	}
	if len(resp.ToolCalls) != len(wantCalls) {
		t.Fatalf("tool calls len = %d, want %d: %+v", len(resp.ToolCalls), len(wantCalls), resp.ToolCalls)
	}
	for i, want := range wantCalls {
		if resp.ToolCalls[i] != want {
			t.Fatalf("tool call %d = %+v, want %+v", i, resp.ToolCalls[i], want)
		}
	}
	if resp.FinishReason != "tool_calls" || finishReason != "tool_calls" || !doneSeen || resp.Usage.TotalTokens != 16 {
		t.Fatalf("unexpected streaming metadata: resp=%+v finish=%q done=%v", resp, finishReason, doneSeen)
	}
}

func TestSSELongLine(t *testing.T) {
	long := strings.Repeat("长", 50000) // ~150KB UTF-8, exceeds default 64KB scanner buffer
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{"delta": map[string]string{"content": long}}},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
	}))
	defer srv.Close()

	c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "gpt-4o"})
	resp, err := c.StreamChat(context.Background(), Request{Messages: []Message{UserMessage("hi")}}, func(StreamChunk) error { return nil })
	if err != nil {
		t.Fatalf("StreamChat long line: %v", err)
	}
	if resp.Content != long {
		t.Fatalf("long content mismatch: len=%d want=%d", len(resp.Content), len(long))
	}
}

func TestSSECallbackErrorStopsImmediately(t *testing.T) {
	stopErr := errors.New("stop now")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, s := range []string{"一", "二", "三"} {
			chunk, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"delta": map[string]string{"content": s}}}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "gpt-4o"})
	callbacks := 0
	resp, err := c.StreamChat(context.Background(), Request{Messages: []Message{UserMessage("hi")}}, func(ch StreamChunk) error {
		callbacks++
		return stopErr
	})
	if !errors.Is(err, stopErr) {
		t.Fatalf("expected callback error, got %v", err)
	}
	if callbacks != 1 {
		t.Fatalf("callback should stop immediately, callbacks=%d", callbacks)
	}
	if resp.Content != "一" {
		t.Fatalf("partial content = %q", resp.Content)
	}
}

func TestSSEContextCanceled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		for _, s := range []string{"甲", "乙", "丙"} {
			chunk, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"delta": map[string]string{"content": s}}}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "gpt-4o"})
	_, err := c.StreamChat(ctx, Request{Messages: []Message{UserMessage("hi")}}, func(ch StreamChunk) error {
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestStreamJSONFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"gpt-4o","choices":[{"message":{"role":"assistant","content":"完整回答"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`)
	}))
	defer srv.Close()

	c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "gpt-4o"})
	var chunks []StreamChunk
	resp, err := c.StreamChat(context.Background(), Request{Messages: []Message{UserMessage("hi")}}, func(ch StreamChunk) error {
		chunks = append(chunks, ch)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamChat fallback: %v", err)
	}
	if len(chunks) != 1 {
		t.Fatalf("expected one callback, got %d", len(chunks))
	}
	if chunks[0].Delta != "完整回答" || !chunks[0].Done || chunks[0].FinishReason != "stop" || chunks[0].Usage == nil || chunks[0].Usage.TotalTokens != 5 {
		t.Fatalf("unexpected fallback chunk: %+v", chunks[0])
	}
	if resp.Content != "完整回答" || resp.Usage.TotalTokens != 5 {
		t.Fatalf("unexpected fallback response: %+v", resp)
	}
}

func TestStreamErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"slow down"}}`)
	}))
	defer srv.Close()

	c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "gpt-4o"})
	_, err := c.StreamChat(context.Background(), Request{Messages: []Message{UserMessage("hi")}}, nil)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited, got %v", err)
	}
}

func TestMockProviderQueueAndReset(t *testing.T) {
	p := &MockProvider{
		Caps: Capabilities{Vision: true, Streaming: true},
		Replies: []MockReply{
			{Content: "第一答", FinishReason: "stop", Usage: Usage{TotalTokens: 1}},
			{Content: "第二答"},
			{Err: errors.New("boom")},
		},
	}
	if p.Name() != "mock" {
		t.Fatalf("Name = %q", p.Name())
	}
	r1, err := p.Chat(context.Background(), Request{Model: "m", Messages: []Message{UserMessage("1")}})
	if err != nil || r1.Content != "第一答" || r1.Usage.TotalTokens != 1 || r1.Model != "m" {
		t.Fatalf("first reply: %+v, %v", r1, err)
	}
	r2, err := p.Chat(context.Background(), Request{Model: "m", Messages: []Message{UserMessage("2")}})
	if err != nil || r2.Content != "第二答" || r2.FinishReason != "stop" {
		t.Fatalf("second reply: %+v, %v", r2, err)
	}
	if _, err := p.Chat(context.Background(), Request{Model: "m", Messages: []Message{UserMessage("3")}}); err == nil || err.Error() != "boom" {
		t.Fatalf("expected boom, got %v", err)
	}
	if calls := p.Calls(); len(calls) != 3 || calls[0].Messages[0].Content != "1" {
		t.Fatalf("unexpected calls: %+v", calls)
	}
	p.Reset()
	if len(p.Calls()) != 0 {
		t.Fatalf("Reset should clear calls: %+v", p.Calls())
	}
	r, err := p.Chat(context.Background(), Request{Messages: []Message{UserMessage("again")}})
	if err != nil || r.Content != "第一答" {
		t.Fatalf("Reset should rewind queue: %+v, %v", r, err)
	}

	h := &MockProvider{Handler: func(ctx context.Context, req Request) (Response, error) {
		return Response{Content: "来自 handler:" + req.Messages[0].TextContent()}, nil
	}}
	hr, err := h.Chat(context.Background(), Request{Model: "x", Messages: []Message{UserMessage("你好")}})
	if err != nil || hr.Content != "来自 handler:你好" || hr.Model != "x" || hr.FinishReason != "stop" {
		t.Fatalf("handler response: %+v, %v", hr, err)
	}
}

func TestMockProviderToolCalls(t *testing.T) {
	want := []ToolCall{
		{ID: "call_1", Name: "get_weather", Arguments: `{"city":"Paris"}`},
		{ID: "call_2", Name: "lookup", Arguments: `{"q":"x"}`},
	}
	p := &MockProvider{
		Caps: Capabilities{Streaming: true, Tools: true},
		Replies: []MockReply{
			{
				Content:      "calling tools",
				FinishReason: "tool_calls",
				ToolCalls:    want,
				Usage:        Usage{TotalTokens: 12},
			},
			{
				Content:      "streaming tools",
				FinishReason: "tool_calls",
				ToolCalls:    want,
			},
		},
	}
	if !p.Capabilities().Tools {
		t.Fatal("MockProvider should expose configured Tools capability")
	}
	resp, err := p.Chat(context.Background(), Request{Model: "m", Messages: []Message{UserMessage("hi")}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "calling tools" || resp.FinishReason != "tool_calls" || len(resp.ToolCalls) != len(want) {
		t.Fatalf("unexpected response: %+v", resp)
	}
	for i := range want {
		if resp.ToolCalls[i] != want[i] {
			t.Fatalf("tool call %d = %+v, want %+v", i, resp.ToolCalls[i], want[i])
		}
	}
	streamResp, err := p.StreamChat(context.Background(), Request{Model: "m", Messages: []Message{UserMessage("again")}}, func(StreamChunk) error { return nil })
	if err != nil {
		t.Fatalf("StreamChat: %v", err)
	}
	if len(streamResp.ToolCalls) != len(want) {
		t.Fatalf("stream response ToolCalls = %+v, want %+v", streamResp.ToolCalls, want)
	}
	for i := range want {
		if streamResp.ToolCalls[i] != want[i] {
			t.Fatalf("stream tool call %d = %+v, want %+v", i, streamResp.ToolCalls[i], want[i])
		}
	}
}

func TestMockProviderCapabilitiesAndContext(t *testing.T) {
	p := &MockProvider{Caps: Capabilities{Vision: false}, Replies: []MockReply{{Content: "x"}}}
	imgReq := Request{Messages: []Message{UserMultimodalMessage(TextPart("看图"), ImageBytesPart([]byte("x"), "image/png"))}}
	if _, err := p.Chat(context.Background(), imgReq); !errors.Is(err, ErrVisionNotSupported) {
		t.Fatalf("expected ErrVisionNotSupported, got %v", err)
	}
	if _, err := p.StreamChat(context.Background(), imgReq, nil); !errors.Is(err, ErrVisionNotSupported) {
		t.Fatalf("StreamChat expected ErrVisionNotSupported, got %v", err)
	}
	if len(p.Calls()) != 2 {
		t.Fatalf("calls should still be recorded: %d", len(p.Calls()))
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Chat(ctx, Request{Messages: []Message{UserMessage("hi")}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestMockProviderStreamRuneChunking(t *testing.T) {
	content := "你好，世界！abc🙂"
	p := &MockProvider{
		Caps:    Capabilities{Vision: true, Streaming: true},
		Replies: []MockReply{{Content: content, FinishReason: "stop", Usage: Usage{TotalTokens: 9}}},
	}
	var deltas []string
	var done bool
	var gotUsage *Usage
	resp, err := p.StreamChat(context.Background(), Request{Model: "m", Messages: []Message{UserMessage("hi")}}, func(ch StreamChunk) error {
		if ch.Delta != "" {
			if !utf8.ValidString(ch.Delta) {
				t.Errorf("invalid UTF-8 delta: %q", ch.Delta)
			}
			if utf8.RuneCountInString(ch.Delta) != 1 {
				t.Errorf("delta should be one rune: %q", ch.Delta)
			}
			deltas = append(deltas, ch.Delta)
		}
		if ch.Usage != nil {
			u := *ch.Usage
			gotUsage = &u
		}
		if ch.Done {
			done = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("StreamChat: %v", err)
	}
	if strings.Join(deltas, "") != content || resp.Content != content {
		t.Fatalf("content mismatch: joined=%q resp=%q", strings.Join(deltas, ""), resp.Content)
	}
	if len(deltas) != utf8.RuneCountInString(content) {
		t.Fatalf("expected one chunk per rune, got %d", len(deltas))
	}
	if !done || gotUsage == nil || gotUsage.TotalTokens != 9 {
		t.Fatalf("done=%v usage=%+v", done, gotUsage)
	}

	stopErr := errors.New("stop")
	p.Reset()
	p.Replies = []MockReply{{Content: "中文"}}
	partial, err := p.StreamChat(context.Background(), Request{Messages: []Message{UserMessage("hi")}}, func(StreamChunk) error { return stopErr })
	if !errors.Is(err, stopErr) || partial.Content != "中" {
		t.Fatalf("callback stop: partial=%q err=%v", partial.Content, err)
	}
}

func TestMockProviderConcurrentCalls(t *testing.T) {
	const n = 50
	replies := make([]MockReply, n)
	for i := range replies {
		replies[i] = MockReply{Content: fmt.Sprintf("r%d", i)}
	}
	p := &MockProvider{Replies: replies}
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			resp, err := p.Chat(context.Background(), Request{Model: "m", Messages: []Message{UserMessage(fmt.Sprintf("q%d", i))}})
			if err != nil || resp.Content == "" {
				errs <- fmt.Errorf("call %d: %+v, %v", i, resp, err)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := len(p.Calls()); got != n {
		t.Fatalf("calls = %d, want %d", got, n)
	}
}

func TestInferVisionSupport(t *testing.T) {
	yes := []string{"gpt-4o", "gpt-4o-mini", "gpt-4.1", "gpt-4-turbo", "gpt-5", "gemini-2.5-pro", "claude-sonnet-4", "qwen2.5-vl-72b", "qwen-vl-max", "llava:13b", "glm-4v", "minicpm-v", "custom-vision"}
	no := []string{"", "gpt-3.5-turbo", "gpt-4", "llama3.2", "qwen2.5:14b", "deepseek-chat", "mistral"}
	for _, m := range yes {
		if !InferVisionSupport(m) {
			t.Errorf("InferVisionSupport(%q) = false, want true", m)
		}
	}
	for _, m := range no {
		if InferVisionSupport(m) {
			t.Errorf("InferVisionSupport(%q) = true, want false", m)
		}
	}
}

func TestListModelsNormalizesAndDeduplicates(t *testing.T) {
	var gotPath, gotAuth, gotTrace, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		gotAuth = r.Header.Get("Authorization")
		gotTrace = r.Header.Get("X-Trace")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"zeta"},{"id":"alpha"},{"id":"alpha"},{"id":""},{"id":"  beta  "}]}`)
	}))
	defer srv.Close()

	c := newClient(t, Config{
		Provider:     ProviderOpenAI,
		BaseURL:      srv.URL + "/v1/",
		APIKey:       "sk-models",
		ExtraHeaders: map[string]string{"X-Trace": "m1"},
	})
	models, err := c.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/v1/models" {
		t.Fatalf("request = %s %s", gotMethod, gotPath)
	}
	if gotAuth != "Bearer sk-models" || gotTrace != "m1" {
		t.Fatalf("headers: auth=%q trace=%q", gotAuth, gotTrace)
	}
	want := []string{"alpha", "beta", "zeta"}
	if strings.Join(models, ",") != strings.Join(want, ",") {
		t.Fatalf("models = %v, want %v", models, want)
	}

	// FetchModels 复用同样的解析逻辑。
	got, err := FetchModels(context.Background(), Config{
		Provider: ProviderOpenAI,
		BaseURL:  srv.URL + "/v1/",
		APIKey:   "sk-models",
	})
	if err != nil || strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("FetchModels = %v, %v", got, err)
	}
}

func TestListModelsOllamaNoAPIKey(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"models":[{"name":"qwen2.5:7b"},{"name":"llama3.2"}]}`)
	}))
	defer srv.Close()

	models, err := FetchModels(context.Background(), Config{
		Provider: ProviderOllama,
		BaseURL:  srv.URL + "/v1",
	})
	if err != nil {
		t.Fatalf("FetchModels ollama: %v", err)
	}
	if gotPath != "/v1/models" || gotAuth != "" {
		t.Fatalf("path=%q auth=%q", gotPath, gotAuth)
	}
	if strings.Join(models, ",") != "llama3.2,qwen2.5:7b" {
		t.Fatalf("models = %v", models)
	}
}

func TestListModelsUnauthorizedMapping(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"Invalid API key","code":"invalid_api_key"}}`)
	}))
	defer srv.Close()

	c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL + "/v1", APIKey: "bad"})
	_, err := c.ListModels(context.Background())
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected *APIError 401, got %v", err)
	}
}

func TestListModelsEndpointNormalization(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"m1"}]}`)
	}))
	defer srv.Close()

	for _, base := range []string{
		srv.URL + "/v1",
		srv.URL + "/v1/",
		srv.URL + "/v1/chat/completions",
		srv.URL + "/v1/models",
	} {
		gotPath = ""
		c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: base, APIKey: "k"})
		models, err := c.ListModels(context.Background())
		if err != nil {
			t.Fatalf("base=%q: %v", base, err)
		}
		if gotPath != "/v1/models" {
			t.Fatalf("base=%q path=%q, want /v1/models", base, gotPath)
		}
		if len(models) != 1 || models[0] != "m1" {
			t.Fatalf("base=%q models=%v", base, models)
		}
	}
}

func TestListModelsRespectsContextCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[]}`)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := newClient(t, Config{Provider: ProviderOpenAI, BaseURL: srv.URL + "/v1", APIKey: "k"})
	if _, err := c.ListModels(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
