package pedagogy

import (
	hctx "github.com/xiaomai1011/pedagogy-harness/core/context"
	"github.com/xiaomai1011/pedagogy-harness/core/guardrail"
	"github.com/xiaomai1011/pedagogy-harness/core/llm"
	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

// TutorConfig 配置教学编排器。
type TutorConfig struct {
	Provider        llm.Provider
	Store           *memory.Store
	Assembler       *hctx.Assembler
	Guard           *guardrail.Guard
	AgentSpec       string
	StyleDirectives string
	NotesDir        string
	Budget          hctx.Budget
	PassThreshold   float64
}

// StepTrace 汇总单步教学动作的执行轨迹，供「Harness 透视」消费。
type StepTrace struct {
	Action           string
	Plugins          []string
	ContextSections  []hctx.SectionReport
	SelectedChunkIDs []string
	Guard            *guardrail.GuardTrace
	Verdict          *guardrail.GradeVerdict
	LatencyMs        int64
}

// AskQuestionRequest 是生成考察题的请求。
type AskQuestionRequest struct {
	SessionID string
	KPID      string
	OnChunk   llm.StreamCallback
}

// AskQuestionResult 是生成考察题的结果。
type AskQuestionResult struct {
	Question string
	Trace    StepTrace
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
}

// AnswerResult 是客观评分与状态更新结果。
type AnswerResult struct {
	Verdict       guardrail.GradeVerdict
	Outcome       MasteryOutcome
	WeaknessID    string
	ResolvedCount int64
	SyncedDocs    []string
	Trace         StepTrace
}

// GiveUpResult 是放弃作答后的参考解析结果。
type GiveUpResult struct {
	Explanation string
	Outcome     MasteryOutcome
	WeaknessID  string
	SyncedDocs  []string
	Trace       StepTrace
}

// FreeAskRequest 是原文选区自由追问请求。
type FreeAskRequest struct {
	SessionID string
	SourceID  string
	Excerpt   string
	Question  string
	History   []hctx.Turn
}

// FreeAskResult 是自由追问结果。
type FreeAskResult struct {
	Reply  string
	Action guardrail.Action
	Trace  StepTrace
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
