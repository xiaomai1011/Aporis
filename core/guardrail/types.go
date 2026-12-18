package guardrail

import "github.com/xiaomai1011/pedagogy-harness/core/memory"

// Action 描述护栏执行后的最终处理动作。
type Action string

const (
	ActionPass      Action = "pass"
	ActionRewritten Action = "rewritten"
	ActionFallback  Action = "fallback"
)

// Config 是护栏系统的可配置参数。
type Config struct {
	PassThreshold       float64
	EnableLayer1        bool
	EnableSemanticCheck bool
	MaxRewrites         int
	OverlapLimits       map[int]float64
	MaxRunes            map[int]int
	// SemanticModel 为第二层语义复查使用的模型名；留空则由 Provider 复用其默认模型。
	SemanticModel string
}

// DefaultConfig 返回默认配置：第一层开启、第二层关闭、0 额外 LLM 开销。
func DefaultConfig() Config {
	return Config{
		PassThreshold:       0.80,
		EnableLayer1:        true,
		EnableSemanticCheck: false,
		MaxRewrites:         1,
		OverlapLimits: map[int]float64{
			0: 0.60,
			1: 0.35,
			2: 0.50,
			3: 0.65,
		},
		MaxRunes: map[int]int{
			0: 450,
			1: 120,
			2: 220,
			3: 320,
		},
	}
}

// Violation 表示一次护栏检查发现的违规项。
type Violation struct {
	Rule   string
	Layer  string
	Detail string
}

// CheckResult 是单次提示泄漏检查的结果。
type CheckResult struct {
	Allowed      bool
	Violations   []Violation
	OverlapRatio float64
	RuneCount    int
}

// HintCheckInput 是待检查提示/回答及其参照信息。
type HintCheckInput struct {
	Candidate     string
	HintLevel     int
	HiddenAnswer  string
	SourceExcerpt string
	SourceLocator string
	Keywords      []string
}

// GuardTrace 记录护栏执行过程，供透视与压测消费。
type GuardTrace struct {
	Layer1Checked     bool
	Layer2Enabled     bool
	Layer2Checked     bool
	RewriteAttempted  bool
	Action            Action
	InitialViolations []Violation
	FinalViolations   []Violation
	OverlapRatio      float64
	Warnings          []string
}

// EnforceOutcome 是完整执行管线的结果。
type EnforceOutcome struct {
	Content string
	Action  Action
	Trace   GuardTrace
}

// RubricItemResult 是单个评分细则条目的裁决结果。
type RubricItemResult struct {
	Seq       int
	Criterion string
	// Ask 是公开考察维度名（不含答案），用于逐项展示 ✅/◐/❌ 而不泄露隐藏参考答案。
	Ask      string
	Weight   float64
	MustHit  bool
	Hit      bool
	Credit   float64
	NotAsked bool
	Evidence string
}

// GradeVerdict 是 Go 代码拍板的评分裁决。
type GradeVerdict struct {
	Passed        bool
	Score         float64
	HitCount      int
	TotalCount    int
	MissedMustHit []string
	ItemResults   []RubricItemResult
	Feedback      string
	RawJSON       string
}

// 确保 memory.RubricItem 被引用。
var _ memory.RubricItem
