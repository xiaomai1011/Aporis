package pedagogy

import (
	"context"
	"time"

	hctx "github.com/xiaomai1011/Aporis/core/context"
	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/guardrail"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

// ChapterTargetExpander 按章节懒展开粗粒度学习目标。
// 使用接口而不是具体实现，避免 pedagogy 与知识抽取层形成循环依赖。
type ChapterTargetExpander interface {
	ExpandChapterTargets(ctx context.Context, sourceID, chapter string) ([]memory.LearningTarget, error)
}

// TutorConfig 配置教学编排器。
type TutorConfig struct {
	Provider             llm.Provider
	Store                *memory.Store
	Assembler            *hctx.Assembler
	Guard                *guardrail.Guard
	Grounder             *grounding.Grounder
	AgentSpec            string
	StyleDirectives      string
	HintStyleOnly        bool
	WeaknessNoteTemplate string
	NotesDir             string
	Budget               hctx.Budget
	PassThreshold        float64
	PageFetcher          grounding.PageFetcher
	Now                  func() time.Time
	TargetExpander       ChapterTargetExpander
}

// StepTrace 汇总单步教学动作的执行轨迹，供「Harness 透视」消费。
type StepTrace struct {
	Action           string
	Plugins          []string
	ContextSections  []hctx.SectionReport
	SelectedChunkIDs []string
	Guard            *guardrail.GuardTrace
	Grounding        *grounding.Outcome
	Verdict          *guardrail.GradeVerdict
	LatencyMs        int64
}

// AskQuestionRequest 是生成考察题的请求。
type AskQuestionRequest struct {
	SessionID string
	KPID      string
	OnChunk   llm.StreamCallback
}

// QuestionCheckItem 是出题时锁定的 1 对 1 原子评分键：
// Ask 为公开考察维度名（绝不含答案），Expected 为隐藏参考答案。
type QuestionCheckItem struct {
	Seq      int    `json:"seq"`
	Ask      string `json:"ask"`
	Expected string `json:"expected"`
	MustHit  bool   `json:"must_hit"`
}

// AskQuestionResult 是生成考察题的结果。
type AskQuestionResult struct {
	Question     string
	QuestionType string
	CheckItems   []QuestionCheckItem
	Trace        StepTrace
}

// HintRequest 是分级提示请求。
type HintRequest struct {
	SessionID      string
	KPID           string
	Level          int
	LearnerAttempt string
	History        []hctx.Turn
}

// HintResult 是分级提示结果。
type HintResult struct {
	Level   int
	Content string
	Action  guardrail.Action
	Trace   StepTrace
}

// SubmitAnswerRequest 是提交作答请求。
type SubmitAnswerRequest struct {
	SessionID     string
	KPID          string
	Answer        string
	HintLevelUsed int
	History       []hctx.Turn
	// CheckItems 为本轮考题锁定的原子评分键；为空时按会话最近一次 ask_question 事件解析。
	CheckItems []QuestionCheckItem
	// IsRetry 为 true 表示这是针对首轮 ❌ 项的补答。
	IsRetry bool
	// PassedSeqs 是首轮已命中、补答时由 Go 代码确定性保留的序号。
	PassedSeqs []int
}

// AnswerResult 是客观评分与状态更新结果。
type AnswerResult struct {
	Verdict       guardrail.GradeVerdict
	Outcome       MasteryOutcome
	WeaknessID    string
	ResolvedCount int64
	SyncedDocs    []string
	Trace         StepTrace
	CanRetry      bool
	IsRetry       bool
	PassedSeqs    []int
	MissedSeqs    []int
}

// GiveUpResult 是放弃作答后的参考解析结果。
type GiveUpResult struct {
	Explanation string
	Outcome     MasteryOutcome
	WeaknessID  string
	SyncedDocs  []string
	Trace       StepTrace
}

// FreeAskRequest 是自由追问请求；Excerpt 可选，缺省时基于当前资料切片与多轮历史自由对话。
type FreeAskRequest struct {
	SessionID         string
	SourceID          string
	Excerpt           string
	Question          string
	History           []hctx.Turn
	EnableWebSearch   bool
	SearchQuery       string // Public terms only. Never fall back to the student question.
	SearchUnavailable bool
	OnChunk           llm.StreamCallback
	// ActiveQuestion 是当前正在闯关的考题，仅用于防套标准答案的温和提醒。
	ActiveQuestion string
}

// FreeAskResult 是自由追问结果。
type FreeAskResult struct {
	Reply     string
	Action    guardrail.Action
	Citations []memory.Citation
	OffTopic  bool
	Trace     StepTrace
}

// SaveFreeAskWeaknessRequest 是将自由追问一键收进盲区的请求。
type SaveFreeAskWeaknessRequest struct {
	SessionID string
	SourceID  string
	Subject   string
	Title     string
	Excerpt   string
	Note      string
}

// SaveFreeAskWeaknessResult 是收进盲区后的结果。
type SaveFreeAskWeaknessResult struct {
	KP        memory.KnowledgePoint
	Weakness  memory.Weakness
	SyncedDoc string
}
