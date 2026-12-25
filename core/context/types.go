package context

import (
	"unicode"
	"unicode/utf8"

	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

// 默认预算常量。
const DefaultMaxTotalTokens = 6000

// 上下文分区名称，供 SectionReport.Name 与桌面端「Harness 透视」消费。
const (
	SectionAgentSpec        = "agent_spec"
	SectionSystemDirectives = "system_directives"
	SectionSource           = "source"
	SectionWeakness         = "weakness"
	SectionHistory          = "history"
	SectionCurrentUser      = "current_user"
)

// TokenEstimator 估算文本占用的模型 token 数。
type TokenEstimator interface {
	Estimate(text string) int
}

// DefaultEstimator 是兼顾中英文的默认估算器：
// CJK 字符按 ceil(cjk*1.5) 计，其余字节按 ceil(other/4) 计，非空文本至少 1。
type DefaultEstimator struct{}

// Estimate 实现 TokenEstimator。
func (DefaultEstimator) Estimate(text string) int {
	if text == "" {
		return 0
	}
	cjk, other := 0, 0
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if isCJK(r) {
			cjk++
		} else {
			other += size
		}
		i += size
	}
	tokens := (cjk*3+1)/2 + (other+3)/4
	if tokens < 1 {
		tokens = 1
	}
	return tokens
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

// Budget 描述上下文总预算与各分区上限。
type Budget struct {
	MaxTotalTokens      int
	MaxTotalBytes       int
	AgentSpecMaxTokens  int
	DirectivesMaxTokens int
	SourceMaxTokens     int
	WeaknessMaxTokens   int
	HistoryMaxTokens    int
}

func (b Budget) normalized() Budget {
	if b.MaxTotalTokens <= 0 {
		b.MaxTotalTokens = DefaultMaxTotalTokens
	}
	if b.MaxTotalBytes < 0 {
		b.MaxTotalBytes = 0
	}
	t := b.MaxTotalTokens
	if b.AgentSpecMaxTokens <= 0 {
		b.AgentSpecMaxTokens = max(1, t*20/100)
	}
	if b.DirectivesMaxTokens <= 0 {
		b.DirectivesMaxTokens = max(1, t*15/100)
	}
	if b.SourceMaxTokens <= 0 {
		b.SourceMaxTokens = max(1, t*35/100)
	}
	if b.WeaknessMaxTokens <= 0 {
		b.WeaknessMaxTokens = max(1, t*10/100)
	}
	if b.HistoryMaxTokens <= 0 {
		b.HistoryMaxTokens = max(1, t*20/100)
	}
	return b
}

// Turn 表示一轮对话。
type Turn struct {
	Role    string
	Content string
	Parts   []llm.ContentPart
}

// AssembleInput 是上下文编排的输入。
type AssembleInput struct {
	AgentSpec         string
	SystemDirectives  string
	Query             string
	FocusChunkID      string
	Chunks            []memory.Chunk
	Image             *ingest.ImageAsset
	RelatedWeaknesses []memory.Weakness
	History           []Turn
	CurrentUserTurn   Turn
	// PreserveCurrentUser 为 true 时，当前学生原话优先于所有其他分区，永不截断。
	PreserveCurrentUser bool
	Budget              Budget
}

// SectionReport 描述单个分区的纳入/丢弃/截断统计。
type SectionReport struct {
	Name      string
	Included  int
	Dropped   int
	Truncated bool
	Tokens    int
	Bytes     int
}

// AssembledContext 是编排后的最终上下文。
type AssembledContext struct {
	Messages                 []llm.Message
	SelectedChunkIDs         []string
	SelectedWeaknessIDs      []string
	TotalTokens              int
	TotalBytes               int
	Sections                 []SectionReport
	CompressedHistorySummary string
}
