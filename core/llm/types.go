package llm

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// 消息角色常量。
const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

// ContentPartType 表示多模态消息片段类型。
type ContentPartType string

const (
	PartText  ContentPartType = "text"
	PartImage ContentPartType = "image"
)

// ContentPart 是消息中的一个内容片段，支持文本与图像。
type ContentPart struct {
	Type      ContentPartType
	Text      string
	ImageData []byte
	ImageMIME string
	ImageURL  string
}

// TextPart 构造文本片段。
func TextPart(text string) ContentPart {
	return ContentPart{Type: PartText, Text: text}
}

// ImageBytesPart 构造基于原始字节的图像片段。
func ImageBytesPart(data []byte, mime string) ContentPart {
	return ContentPart{Type: PartImage, ImageData: data, ImageMIME: mime}
}

// ImageURLPart 构造基于 URL 的图像片段。
func ImageURLPart(url string) ContentPart {
	return ContentPart{Type: PartImage, ImageURL: url}
}

// ToolDefinition 描述可提供给模型的函数工具。
type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ToolCall 表示模型发起的一次工具调用。
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // JSON string
}

// DataURL 返回图像可直接用于 OpenAI 兼容接口的 URL。
// 若已设置 ImageURL 则原样返回；否则将 ImageData 编码为 data:<mime>;base64,...。
func (p ContentPart) DataURL() (string, error) {
	if p.ImageURL != "" {
		return p.ImageURL, nil
	}
	if len(p.ImageData) == 0 {
		return "", errors.New("图像数据为空")
	}
	if strings.TrimSpace(p.ImageMIME) == "" {
		return "", errors.New("缺少图像 MIME 类型")
	}
	return "data:" + p.ImageMIME + ";base64," + base64.StdEncoding.EncodeToString(p.ImageData), nil
}

// Message 是发送给模型的一条消息。
type Message struct {
	Role       string
	Content    string
	Parts      []ContentPart
	ToolCalls  []ToolCall
	ToolCallID string
	Name       string
}

func SystemMessage(content string) Message    { return Message{Role: RoleSystem, Content: content} }
func UserMessage(content string) Message      { return Message{Role: RoleUser, Content: content} }
func AssistantMessage(content string) Message { return Message{Role: RoleAssistant, Content: content} }

// ToolResultMessage 构造工具执行结果消息。
func ToolResultMessage(toolCallID, name, content string) Message {
	return Message{Role: RoleTool, Content: content, ToolCallID: toolCallID, Name: name}
}

// AssistantToolCallsMessage 构造携带工具调用的助手消息。
func AssistantToolCallsMessage(content string, calls []ToolCall) Message {
	return Message{Role: RoleAssistant, Content: content, ToolCalls: calls}
}

// UserMultimodalMessage 构造包含文本/图像片段的多模态用户消息。
func UserMultimodalMessage(parts ...ContentPart) Message {
	return Message{Role: RoleUser, Parts: parts}
}

// HasImages 报告消息中是否包含图像片段。
func (m Message) HasImages() bool {
	for _, p := range m.Parts {
		if p.Type == PartImage {
			return true
		}
	}
	return false
}

// TextContent 返回消息的纯文本内容。
func (m Message) TextContent() string {
	if len(m.Parts) == 0 {
		return m.Content
	}
	texts := make([]string, 0, len(m.Parts))
	for _, p := range m.Parts {
		if p.Type == PartText && p.Text != "" {
			texts = append(texts, p.Text)
		}
	}
	if len(texts) == 0 {
		return m.Content
	}
	return strings.Join(texts, "\n")
}

// ResponseFormat 控制模型输出格式，Type 支持 "" / "text" / "json_object"。
type ResponseFormat struct {
	Type string `json:"type"`
}

// Usage 记录 token 消耗。
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Request 是一次模型调用请求。
type Request struct {
	Model          string
	Messages       []Message
	Temperature    *float64
	MaxTokens      int
	ResponseFormat *ResponseFormat
	Stop           []string
	Tools          []ToolDefinition
	ToolChoice     string
}

// HasImages 报告请求中是否包含图像输入。
func (r Request) HasImages() bool {
	for _, m := range r.Messages {
		if m.HasImages() {
			return true
		}
	}
	return false
}

// Response 是一次模型调用的完整结果。
type Response struct {
	Content      string
	Model        string
	FinishReason string
	Usage        Usage
	ToolCalls    []ToolCall
}

// StreamChunk 是流式响应中的增量片段。
type StreamChunk struct {
	Delta        string
	FinishReason string
	Usage        *Usage
	Done         bool
}

// StreamCallback 接收流式增量片段；返回非 nil 错误会立即终止流。
type StreamCallback func(StreamChunk) error

// Capabilities 描述模型供应商/模型的能力。
type Capabilities struct {
	Vision    bool
	Streaming bool
	JSONMode  bool
	Tools     bool
}

// Provider 统一隔离不同模型供应商的调用接口。
type Provider interface {
	Chat(ctx context.Context, req Request) (Response, error)
	StreamChat(ctx context.Context, req Request, onChunk StreamCallback) (Response, error)
	Capabilities() Capabilities
	Name() string
}

var (
	ErrVisionNotSupported = errors.New("当前配置的模型不支持图像/截图输入，请切换支持多模态的模型（如 Gemini / GPT-4o / Claude / Qwen-VL）")
	ErrEmptyMessages      = errors.New("消息列表不能为空")
	ErrMissingModel       = errors.New("缺少模型名称")
	ErrMissingBaseURL     = errors.New("缺少模型服务地址 BaseURL")
	ErrUnauthorized       = errors.New("模型服务鉴权失败（API Key 无效或无权限）")
	ErrRateLimited        = errors.New("模型服务请求过于频繁或额度不足（429）")
)

// APIError 表示模型服务返回的结构化错误。
type APIError struct {
	StatusCode int
	Code       string
	Message    string
	Provider   string
}

func (e APIError) Error() string {
	var b strings.Builder
	b.WriteString("模型 API 错误")
	if e.Provider != "" {
		b.WriteString(" [")
		b.WriteString(e.Provider)
		b.WriteString("]")
	}
	b.WriteString(" (HTTP ")
	b.WriteString(strconv.Itoa(e.StatusCode))
	if e.Code != "" {
		b.WriteString(", ")
		b.WriteString(e.Code)
	}
	b.WriteString(")")
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	return b.String()
}

// Unwrap 将常见 HTTP 状态与错误信息映射为哨兵错误，便于调用方使用 errors.Is。
func (e APIError) Unwrap() error {
	switch e.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrUnauthorized
	case http.StatusTooManyRequests:
		return ErrRateLimited
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		s := strings.ToLower(e.Message + " " + e.Code)
		if strings.Contains(s, "image_url") ||
			strings.Contains(s, "vision") ||
			strings.Contains(s, "multimodal") ||
			strings.Contains(s, "multi-modal") ||
			(strings.Contains(s, "image") && (strings.Contains(s, "not support") || strings.Contains(s, "unsupported") || strings.Contains(s, "does not support"))) {
			return ErrVisionNotSupported
		}
	}
	return nil
}
