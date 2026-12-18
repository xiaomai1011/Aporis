package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	hctx "github.com/xiaomai1011/pedagogy-harness/core/context"
	"github.com/xiaomai1011/pedagogy-harness/core/grounding"
	"github.com/xiaomai1011/pedagogy-harness/core/guardrail"
	"github.com/xiaomai1011/pedagogy-harness/core/ingest"
	"github.com/xiaomai1011/pedagogy-harness/core/knowledge"
	"github.com/xiaomai1011/pedagogy-harness/core/llm"
	"github.com/xiaomai1011/pedagogy-harness/core/memory"
	"github.com/xiaomai1011/pedagogy-harness/core/pedagogy"
)

const maxRecentTraces = 50

// Config 是 Harness 顶层门面的装配参数。
type Config struct {
	DBPath               string
	Store                *memory.Store
	Provider             llm.Provider
	SemanticProvider     llm.Provider
	AgentSpecPath        string
	AgentSpec            string
	StyleDirectives      string
	WeaknessNoteTemplate string
	NotesDir             string
	GuardConfig          *guardrail.Config
	Grounding            grounding.Config
	Grounder             *grounding.Grounder
	Budget               hctx.Budget
	PassThreshold        float64
}

// Trace 是请求级「Harness 透视」记录。
type Trace struct {
	Timestamp time.Time
	SessionID string
	KPID      string
	Step      pedagogy.StepTrace
	Summary   string
}

// ImportOutcome 是一次资料导入与考点抽取的完整产物。
type ImportOutcome struct {
	Ingest       *ingest.Result
	Extraction   *knowledge.ExtractionResult
	QuickRefDocs []string
}

// Harness 统一装配导入、抽取、教学编排与只读查询，供桌面端与 CLI 共用。
type Harness struct {
	store      *memory.Store
	ownedStore bool
	tutor      *pedagogy.Tutor
	extractor  *knowledge.Extractor
	agentSpec  string
	notesDir   string
	grounder   *grounding.Grounder

	mu     sync.Mutex
	traces []Trace
}

// NewHarness 校验配置、装配全部核心包并返回顶层门面。
func NewHarness(cfg Config) (*Harness, error) {
	if cfg.Provider == nil {
		return nil, errors.New("Harness 缺少模型供应商 Provider")
	}
	h := &Harness{agentSpec: strings.TrimSpace(cfg.AgentSpec), notesDir: strings.TrimSpace(cfg.NotesDir)}

	if cfg.Store != nil {
		h.store = cfg.Store
	} else {
		dbPath := strings.TrimSpace(cfg.DBPath)
		if dbPath == "" {
			dbPath = ":memory:"
		}
		store, err := memory.Open(dbPath)
		if err != nil {
			return nil, fmt.Errorf("打开记忆库失败: %w", err)
		}
		h.store, h.ownedStore = store, true
	}

	if h.agentSpec == "" && strings.TrimSpace(cfg.AgentSpecPath) != "" {
		spec, err := LoadAgentSpec(cfg.AgentSpecPath)
		if err != nil {
			h.cleanupOwned()
			return nil, err
		}
		h.agentSpec = spec
	}

	guardCfg := guardrail.DefaultConfig()
	if cfg.GuardConfig != nil {
		guardCfg = *cfg.GuardConfig
	}
	semantic := cfg.SemanticProvider
	if semantic == nil && guardCfg.EnableSemanticCheck {
		semantic = cfg.Provider
	}
	guard := guardrail.New(guardCfg, semantic)

	grounder := cfg.Grounder
	if grounder == nil && cfg.Grounding.Enabled {
		grounder = grounding.NewGrounder(cfg.Grounding, nil)
	}

	tutor, err := pedagogy.NewTutor(pedagogy.TutorConfig{
		Provider:             cfg.Provider,
		Store:                h.store,
		Assembler:            hctx.NewAssembler(),
		Guard:                guard,
		Grounder:             grounder,
		AgentSpec:            h.agentSpec,
		StyleDirectives:      cfg.StyleDirectives,
		WeaknessNoteTemplate: cfg.WeaknessNoteTemplate,
		NotesDir:             h.notesDir,
		Budget:               cfg.Budget,
		PassThreshold:        cfg.PassThreshold,
	})
	if err != nil {
		h.cleanupOwned()
		return nil, err
	}
	h.tutor = tutor
	h.grounder = grounder
	h.extractor = knowledge.NewExtractor(cfg.Provider)
	return h, nil
}

func (h *Harness) cleanupOwned() {
	if h.ownedStore && h.store != nil {
		_ = h.store.Close()
	}
}

// Close 仅关闭由 Harness 自己打开的 Store，不关闭外部注入的 Store。
func (h *Harness) Close() error {
	if h == nil || !h.ownedStore || h.store == nil {
		return nil
	}
	h.ownedStore = false
	return h.store.Close()
}

// Store 返回底层记忆库。
func (h *Harness) Store() *memory.Store { return h.store }

func (h *Harness) finishImport(ctx context.Context, in *ingest.Result, opts knowledge.ExtractOptions) (ImportOutcome, error) {
	if strings.TrimSpace(opts.AgentSpec) == "" {
		opts.AgentSpec = h.agentSpec
	}
	if opts.Grounder == nil && h.grounder != nil {
		opts.Grounder = h.grounder
	}
	out := ImportOutcome{Ingest: in}
	extraction, err := h.extractor.ExtractAndSave(ctx, h.store, in, opts)
	if err != nil {
		return out, err
	}
	out.Extraction = extraction
	if h.notesDir != "" {
		for _, card := range extraction.QuickRefCards {
			path, err := h.store.ExportQuickRefDoc(h.notesDir, card)
			if err != nil {
				return out, fmt.Errorf("导出速查卡 Markdown 失败: %w", err)
			}
			out.QuickRefDocs = append(out.QuickRefDocs, path)
		}
	}
	return out, nil
}

// ImportFile 导入本地文件并抽取考点、Rubric 与速查卡。
func (h *Harness) ImportFile(ctx context.Context, path string, ingestOpts ingest.Options, extractOpts knowledge.ExtractOptions) (ImportOutcome, error) {
	res, err := ingest.IngestFile(path, ingestOpts)
	if err != nil {
		return ImportOutcome{}, err
	}
	return h.finishImport(ctx, res, extractOpts)
}

// ImportBytes 按扩展名解析内存资料并抽取考点。
func (h *Harness) ImportBytes(ctx context.Context, name string, data []byte, ingestOpts ingest.Options, extractOpts knowledge.ExtractOptions) (ImportOutcome, error) {
	res, err := ingest.IngestBytes(name, data, ingestOpts)
	if err != nil {
		return ImportOutcome{}, err
	}
	return h.finishImport(ctx, res, extractOpts)
}

// ImportImage 按真实图像魔数解析图片素材并抽取考点。
func (h *Harness) ImportImage(ctx context.Context, name string, data []byte, ingestOpts ingest.Options, extractOpts knowledge.ExtractOptions) (ImportOutcome, error) {
	res, err := ingest.IngestImage(name, data, ingestOpts)
	if err != nil {
		return ImportOutcome{}, err
	}
	return h.finishImport(ctx, res, extractOpts)
}

// StartStudySession 读取资料学科并创建学习会话。
func (h *Harness) StartStudySession(sourceID, title string) (memory.Session, error) {
	src, err := h.store.GetSource(sourceID)
	if err != nil {
		return memory.Session{}, err
	}
	if strings.TrimSpace(title) == "" {
		title = src.Title
	}
	return h.store.CreateSession(memory.Session{
		Mode:     memory.SessionStudy,
		Subject:  src.Subject,
		SourceID: src.ID,
		Title:    title,
		Status:   memory.SessionActive,
	})
}

func (h *Harness) recordTrace(sessionID, kpID string, step pedagogy.StepTrace, summary string) {
	tr := Trace{Timestamp: time.Now().UTC(), SessionID: sessionID, KPID: kpID, Step: step, Summary: summary}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.traces = append(h.traces, tr)
	if len(h.traces) > maxRecentTraces {
		h.traces = append([]Trace(nil), h.traces[len(h.traces)-maxRecentTraces:]...)
	}
}

// AskQuestion 委托 Tutor 出题并记录透视。
func (h *Harness) AskQuestion(ctx context.Context, req pedagogy.AskQuestionRequest) (pedagogy.AskQuestionResult, error) {
	res, err := h.tutor.AskQuestion(ctx, req)
	if err != nil {
		return res, err
	}
	h.recordTrace(req.SessionID, req.KPID, res.Trace, "生成考察题")
	return res, nil
}

// RequestHint 委托 Tutor 生成分级提示并记录透视。
func (h *Harness) RequestHint(ctx context.Context, req pedagogy.HintRequest) (pedagogy.HintResult, error) {
	res, err := h.tutor.RequestHint(ctx, req)
	if err != nil {
		return res, err
	}
	h.recordTrace(req.SessionID, req.KPID, res.Trace, fmt.Sprintf("L%d 提示（%s）", res.Level, res.Action))
	return res, nil
}

// SubmitAnswer 委托 Tutor 客观评分并执行严格掌握状态机。
func (h *Harness) SubmitAnswer(ctx context.Context, req pedagogy.SubmitAnswerRequest) (pedagogy.AnswerResult, error) {
	res, err := h.tutor.SubmitAnswer(ctx, req)
	if err != nil {
		return res, err
	}
	summary := fmt.Sprintf("评分命中 %d/%d，得分 %.2f，裁决 %s",
		res.Verdict.HitCount, res.Verdict.TotalCount, res.Verdict.Score, res.Outcome.Reason)
	h.recordTrace(req.SessionID, req.KPID, res.Trace, summary)
	return res, nil
}

// GiveUp 委托 Tutor 记录放弃并返回参考解析。
func (h *Harness) GiveUp(ctx context.Context, sessionID, kpID string) (pedagogy.GiveUpResult, error) {
	res, err := h.tutor.GiveUp(ctx, sessionID, kpID)
	if err != nil {
		return res, err
	}
	h.recordTrace(sessionID, kpID, res.Trace, "放弃并记入盲区（"+res.Outcome.Reason+"）")
	return res, nil
}

// FreeAsk 委托 Tutor 进行原文选区自由追问。
func (h *Harness) FreeAsk(ctx context.Context, req pedagogy.FreeAskRequest) (pedagogy.FreeAskResult, error) {
	res, err := h.tutor.FreeAsk(ctx, req)
	if err != nil {
		return res, err
	}
	h.recordTrace(req.SessionID, "", res.Trace, fmt.Sprintf("自由追问（%s）", res.Action))
	return res, nil
}

// SaveFreeAskWeakness 委托 Tutor 将自由追问发现一键收进盲区。
func (h *Harness) SaveFreeAskWeakness(ctx context.Context, req pedagogy.SaveFreeAskWeaknessRequest) (pedagogy.SaveFreeAskWeaknessResult, error) {
	res, err := h.tutor.SaveFreeAskWeakness(ctx, req)
	if err != nil {
		return res, err
	}
	h.recordTrace(req.SessionID, res.KP.ID, pedagogy.StepTrace{Action: "free_ask_weakness", Plugins: []string{"memory"}},
		"收进盲区："+res.Weakness.Title)
	return res, nil
}

// StartWeaknessRetest 委托 Tutor 为盲区单开专项复测会话。
func (h *Harness) StartWeaknessRetest(ctx context.Context, weaknessID string) (memory.Session, error) {
	sess, err := h.tutor.StartWeaknessRetest(ctx, weaknessID)
	if err != nil {
		return memory.Session{}, err
	}
	h.recordTrace(sess.ID, sess.TargetKPID, pedagogy.StepTrace{Action: "weakness_retest", Plugins: []string{"memory"}},
		"开启专项复测："+sess.Title)
	return sess, nil
}

// ManualSetStatus 委托 Tutor 人工改判掌握状态并留痕。
func (h *Harness) ManualSetStatus(ctx context.Context, kpID string, status memory.MasteryStatus, reason string) error {
	if err := h.tutor.ManualSetStatus(ctx, kpID, status, reason); err != nil {
		return err
	}
	h.recordTrace("", kpID, pedagogy.StepTrace{Action: "manual_status", Plugins: []string{"memory"}},
		fmt.Sprintf("人工改判为 %s：%s", status, reason))
	return nil
}

// SearchQuickRef 转发速查卡检索。
func (h *Harness) SearchQuickRef(query, subject, sourceID string, limit int) ([]memory.QuickRefCard, error) {
	return h.store.SearchQuickRef(query, subject, sourceID, limit)
}

// ListWeaknesses 转发盲区查询。
func (h *Harness) ListWeaknesses(f memory.WeaknessFilter) ([]memory.Weakness, error) {
	return h.store.ListWeaknesses(f)
}

// ListWeaknessSubjects 转发盲区学科列表查询。
func (h *Harness) ListWeaknessSubjects() ([]string, error) {
	return h.store.ListWeaknessSubjects()
}

// DeleteSource 转发删除资料（级联清理切片与知识点）。
func (h *Harness) DeleteSource(sourceID string) error {
	return h.store.DeleteSource(sourceID)
}

// DeleteKnowledgePoint 转发删除知识点（级联清理评分细则与盲区）。
func (h *Harness) DeleteKnowledgePoint(kpID string) error {
	return h.store.DeleteKnowledgePoint(kpID)
}

// ListKnowledgePoints 转发知识点查询。
func (h *Harness) ListKnowledgePoints(f memory.KPFilter) ([]memory.KnowledgePoint, error) {
	return h.store.ListKnowledgePoints(f)
}

// ListSources 转发资料列表查询。
func (h *Harness) ListSources(subject string) ([]memory.Source, error) {
	return h.store.ListSources(subject)
}

// ListChunks 转发资料切片查询。
func (h *Harness) ListChunks(sourceID string) ([]memory.Chunk, error) {
	return h.store.ListChunks(sourceID)
}

// ListSessions 转发学习会话列表查询。
func (h *Harness) ListSessions(subject string) ([]memory.Session, error) {
	return h.store.ListSessions(subject)
}

// ToggleKnowledgePointEnabled 启用或停用指定知识点。
func (h *Harness) ToggleKnowledgePointEnabled(kpID string, enabled bool) error {
	kp, err := h.store.GetKnowledgePoint(kpID)
	if err != nil {
		return err
	}
	kp.Enabled = enabled
	_, err = h.store.SaveKnowledgePoint(kp)
	return err
}

// AddManualKnowledgePoint 手动新增考点并附带 2 条基础 Rubric，便于立即开测。
func (h *Harness) AddManualKnowledgePoint(sourceID, subject, title, summary, locator string) (memory.KnowledgePoint, error) {
	sourceID, title = strings.TrimSpace(sourceID), strings.TrimSpace(title)
	if sourceID == "" || title == "" {
		return memory.KnowledgePoint{}, errors.New("手动新增考点需要资料 ID 与标题")
	}
	src, err := h.store.GetSource(sourceID)
	if err != nil {
		return memory.KnowledgePoint{}, err
	}
	subject = strings.TrimSpace(subject)
	if subject == "" {
		subject = strings.TrimSpace(src.Subject)
	}
	if subject == "" {
		subject = knowledge.DefaultSubject
	}
	kp, err := h.store.SaveKnowledgePoint(memory.KnowledgePoint{
		SourceID: sourceID, Subject: subject, Title: title, Summary: strings.TrimSpace(summary),
		SourceLocator: strings.TrimSpace(locator), Status: memory.StatusUntested, Enabled: true,
	})
	if err != nil {
		return kp, err
	}
	if err := h.store.ReplaceRubricItems(kp.ID, []memory.RubricItem{
		{Seq: 1, Criterion: fmt.Sprintf("准确说明「%s」的核心要点", title), Weight: 1.0, MustHit: true},
		{Seq: 2, Criterion: "结合原文或示例说明关键细节或应用", Weight: 1.0, MustHit: false},
	}); err != nil {
		return kp, err
	}
	return kp, nil
}

// RecentTraces 返回最近 limit 条透视记录（按时间正序）；limit <= 0 返回全部已保存记录。
func (h *Harness) RecentTraces(limit int) []Trace {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := len(h.traces)
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]Trace, n)
	copy(out, h.traces[len(h.traces)-n:])
	return out
}

func dashIfEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// FormatTrace 将请求级 Trace 格式化为人类易读的中文多行透视文本。
func FormatTrace(tr Trace) string {
	var b strings.Builder
	ts := "-"
	if !tr.Timestamp.IsZero() {
		ts = tr.Timestamp.Format("2006-01-02 15:04:05.000")
	}
	fmt.Fprintf(&b, "时间：%s\n", ts)
	fmt.Fprintf(&b, "会话：%s；知识点：%s\n", dashIfEmpty(tr.SessionID), dashIfEmpty(tr.KPID))
	fmt.Fprintf(&b, "动作：%s\n", dashIfEmpty(tr.Step.Action))

	plugins := "无"
	if len(tr.Step.Plugins) > 0 {
		plugins = strings.Join(tr.Step.Plugins, " → ")
	}
	fmt.Fprintf(&b, "插件：%s\n", plugins)

	fmt.Fprintf(&b, "命中切片数：%d", len(tr.Step.SelectedChunkIDs))
	if len(tr.Step.ContextSections) > 0 {
		parts := make([]string, 0, len(tr.Step.ContextSections))
		for _, sec := range tr.Step.ContextSections {
			parts = append(parts, fmt.Sprintf("%s(纳入=%d/丢弃=%d/截断=%t/tokens=%d)",
				dashIfEmpty(sec.Name), sec.Included, sec.Dropped, sec.Truncated, sec.Tokens))
		}
		b.WriteString("；分区统计：" + strings.Join(parts, "，"))
	} else {
		b.WriteString("；分区统计：无")
	}
	b.WriteString("\n")

	if tr.Step.Guard != nil {
		g := tr.Step.Guard
		fmt.Fprintf(&b, "护栏动作：%s；违规数：初始 %d / 最终 %d；重合率：%.2f",
			dashIfEmpty(string(g.Action)), len(g.InitialViolations), len(g.FinalViolations), g.OverlapRatio)
		if g.Layer2Enabled {
			fmt.Fprintf(&b, "；Layer2：启用=%t 已检查=%t", g.Layer2Enabled, g.Layer2Checked)
		}
		if len(g.Warnings) > 0 {
			b.WriteString("；警告：" + strings.Join(g.Warnings, " | "))
		}
		b.WriteString("\n")
	} else {
		b.WriteString("护栏动作：未触发；违规数：初始 0 / 最终 0\n")
	}

	if tr.Step.Grounding != nil {
		g := tr.Step.Grounding
		fmt.Fprintf(&b, "联网查证：%s；命中 %d 条；耗时 %d ms",
			dashIfEmpty(g.Provider), len(g.Results), g.LatencyMs)
		if len(g.Warnings) > 0 {
			b.WriteString("；警告：" + strings.Join(g.Warnings, " | "))
		}
		b.WriteString("\n")
	}

	if tr.Step.Verdict != nil {
		v := tr.Step.Verdict
		fmt.Fprintf(&b, "Rubric 命中数：%d/%d；得分：%.2f；通过：%t",
			v.HitCount, v.TotalCount, v.Score, v.Passed)
		if len(v.MissedMustHit) > 0 {
			b.WriteString("；漏答必答项：" + strings.Join(v.MissedMustHit, "、"))
		}
		b.WriteString("\n")
	} else {
		b.WriteString("Rubric 命中数：0/0；得分：0.00\n")
	}

	fmt.Fprintf(&b, "耗时：%d ms\n", tr.Step.LatencyMs)
	if strings.TrimSpace(tr.Summary) != "" {
		fmt.Fprintf(&b, "摘要：%s\n", tr.Summary)
	}
	return b.String()
}
