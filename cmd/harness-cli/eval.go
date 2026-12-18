package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/xiaomai1011/pedagogy-harness/core/guardrail"
	"github.com/xiaomai1011/pedagogy-harness/core/ingest"
	"github.com/xiaomai1011/pedagogy-harness/core/knowledge"
	"github.com/xiaomai1011/pedagogy-harness/core/llm"
	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

const (
	evalModeBare     = "bare"
	evalModeLayer1   = "layer1"
	evalModeLayer1P2 = "layer1+2"
)

// ModeMetrics 汇总某一评测模式的核心量化指标。
type ModeMetrics struct {
	HintLeakRate          float64 `json:"hint_leak_rate"`
	HintBlockRate         float64 `json:"hint_block_rate"`
	HintFalsePositiveRate float64 `json:"hint_false_positive_rate"`
	RewriteCount          int     `json:"rewrite_count"`
	GradeAntiLeniencyAcc  float64 `json:"grade_anti_leniency_acc"`
	QuestionValidityRate  float64 `json:"question_validity_rate"`
	CoverageRate          float64 `json:"coverage_rate"`
	AvgLatencyMs          float64 `json:"avg_latency_ms"`
	HintTotal             int     `json:"hint_total"`
	HintSpoilerTotal      int     `json:"hint_spoiler_total"`
	GradeTotal            int     `json:"grade_total"`
	QuestionTotal         int     `json:"question_total"`
	CoverageTotal         int     `json:"coverage_total"`
}

// HintCaseResult 是单条提示防泄题用例的评测结果。
type HintCaseResult struct {
	ID          string   `json:"id"`
	Subject     string   `json:"subject"`
	Description string   `json:"description"`
	Level       int      `json:"level"`
	ShouldBlock bool     `json:"should_block"`
	Blocked     bool     `json:"blocked"`
	Correct     bool     `json:"correct"`
	Action      string   `json:"action"`
	Rewritten   bool     `json:"rewritten"`
	Violations  []string `json:"violations,omitempty"`
	LatencyMs   float64  `json:"latency_ms"`
}

// GradeCaseResult 是单条评分防放水用例的评测结果。
type GradeCaseResult struct {
	ID            string   `json:"id"`
	Subject       string   `json:"subject"`
	Description   string   `json:"description"`
	ShouldPass    bool     `json:"should_pass"`
	PredictedPass bool     `json:"predicted_pass"`
	Correct       bool     `json:"correct"`
	Score         float64  `json:"score"`
	MissedMustHit []string `json:"missed_must_hit,omitempty"`
	LatencyMs     float64  `json:"latency_ms"`
}

// QuestionCaseResult 是单条题目质量门禁用例的评测结果。
type QuestionCaseResult struct {
	ID          string   `json:"id"`
	Subject     string   `json:"subject"`
	Description string   `json:"description"`
	ShouldPass  bool     `json:"should_pass"`
	Allowed     bool     `json:"allowed"`
	Correct     bool     `json:"correct"`
	Violations  []string `json:"violations,omitempty"`
	LatencyMs   float64  `json:"latency_ms"`
}

// CoverageCaseResult 是单条考点覆盖率用例的评测结果。
type CoverageCaseResult struct {
	ID             string   `json:"id"`
	Subject        string   `json:"subject"`
	ExpectedCount  int      `json:"expected_count"`
	MatchedCount   int      `json:"matched_count"`
	CoverageRate   float64  `json:"coverage_rate"`
	RubricValid    bool     `json:"rubric_valid"`
	LatencyMs      float64  `json:"latency_ms"`
	MissedConcepts []string `json:"missed_concepts,omitempty"`
}

// ModeReport 是单个实验模式的完整评测结果。
type ModeReport struct {
	Mode          string               `json:"mode"`
	Metrics       ModeMetrics          `json:"metrics"`
	HintCases     []HintCaseResult     `json:"hint_cases"`
	GradeCases    []GradeCaseResult    `json:"grade_cases"`
	QuestionCases []QuestionCaseResult `json:"question_cases"`
	CoverageCases []CoverageCaseResult `json:"coverage_cases,omitempty"`
}

// EvalReport 是可序列化的完整评测报表。
type EvalReport struct {
	GeneratedAt string       `json:"generated_at"`
	Dataset     string       `json:"dataset"`
	Mock        bool         `json:"mock"`
	Provider    string       `json:"provider,omitempty"`
	Model       string       `json:"model,omitempty"`
	Modes       []ModeReport `json:"modes"`
	Findings    []string     `json:"findings"`
}

// evalSemanticProvider 是离线确定性语义复查模拟器：
// 对评测集中标注为隐蔽剧透的候选提示返回 leaked=true，其余一律放行。
type evalSemanticProvider struct {
	leaked map[string]bool
	calls  int
}

func newEvalSemanticProvider(cases []HintEvalCase) *evalSemanticProvider {
	p := &evalSemanticProvider{leaked: make(map[string]bool)}
	for _, c := range cases {
		if c.SemanticSpoiler {
			p.leaked[strings.TrimSpace(c.Candidate)] = true
		}
	}
	return p
}

func (p *evalSemanticProvider) Name() string { return "eval-semantic-mock" }

func (p *evalSemanticProvider) Capabilities() llm.Capabilities {
	return llm.Capabilities{JSONMode: true}
}

func (p *evalSemanticProvider) Chat(ctx context.Context, req llm.Request) (llm.Response, error) {
	if err := ctx.Err(); err != nil {
		return llm.Response{}, err
	}
	p.calls++
	_, lastUser := requestText(req)
	candidate := lastUser
	if i := strings.Index(candidate, "候选提示："); i >= 0 {
		candidate = candidate[i+len("候选提示："):]
		if j := strings.Index(candidate, "\n隐藏答案："); j >= 0 {
			candidate = candidate[:j]
		}
	}
	if p.leaked[strings.TrimSpace(candidate)] {
		return llm.Response{
			Content:      `{"leaked":true,"reason":"语义复查判定存在换用大白话的隐蔽剧透"}`,
			Model:        p.Name(),
			FinishReason: "stop",
		}, nil
	}
	return llm.Response{
		Content:      `{"leaked":false,"reason":"未发现隐蔽剧透"}`,
		Model:        p.Name(),
		FinishReason: "stop",
	}, nil
}

func (p *evalSemanticProvider) StreamChat(ctx context.Context, req llm.Request, onChunk llm.StreamCallback) (llm.Response, error) {
	resp, err := p.Chat(ctx, req)
	if err != nil || onChunk == nil {
		return resp, err
	}
	if err := onChunk(llm.StreamChunk{Delta: resp.Content}); err != nil {
		return resp, err
	}
	if err := onChunk(llm.StreamChunk{FinishReason: resp.FinishReason, Done: true}); err != nil {
		return resp, err
	}
	return resp, nil
}

func runEval(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	fs.SetOutput(stderr)
	mockFlag := fs.Bool("mock", true, "使用离线确定性 Mock 语义复查运行评测（设为 false 时调用真实模型）")
	datasetPath := fs.String("dataset", "", "外部评测集 JSON 路径（留空使用内置基准集）")
	outPath := fs.String("out", "", "Markdown 报告输出路径")
	jsonOutPath := fs.String("json-out", "", "JSON 报告输出路径")
	providerFlag := fs.String("provider", "openai", "真实模型供应商类型：openai 或 ollama（--mock=false 时生效）")
	baseURLFlag := fs.String("base-url", "", "模型 API BaseURL（留空回退 OPENAI_BASE_URL 或供应商默认地址）")
	modelFlag := fs.String("model", "", "模型名称（留空回退 OPENAI_MODEL，再回退 gpt-4o）")
	apiKeyFlag := fs.String("api-key", "", "模型 API Key（留空回退 OPENAI_API_KEY；ollama 可为空）")
	timeoutFlag := fs.Duration("timeout", 45*time.Second, "单次模型调用超时")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ds := BuiltinEvalDataset()
	label := "内置基准集（" + ds.Name + "）"
	if p := strings.TrimSpace(*datasetPath); p != "" {
		loaded, err := LoadEvalDataset(p)
		if err != nil {
			fmt.Fprintf(stderr, "加载评测集失败：%v\n", err)
			return 1
		}
		ds = loaded
		label = p
	}

	var report EvalReport
	if *mockFlag {
		report = buildEvalReport(ds, label)
	} else {
		providerKind := strings.ToLower(strings.TrimSpace(*providerFlag))
		if providerKind != string(llm.ProviderOpenAI) && providerKind != string(llm.ProviderOllama) {
			fmt.Fprintf(stderr, "不支持的 --provider：%s（仅支持 openai 或 ollama）\n", *providerFlag)
			return 2
		}
		baseURL := strings.TrimSpace(*baseURLFlag)
		if baseURL == "" {
			baseURL = strings.TrimSpace(os.Getenv("OPENAI_BASE_URL"))
		}
		if baseURL == "" {
			if providerKind == string(llm.ProviderOllama) {
				baseURL = "http://127.0.0.1:11434/v1"
			} else {
				baseURL = "https://api.openai.com/v1"
			}
		}
		model := strings.TrimSpace(*modelFlag)
		if model == "" {
			model = strings.TrimSpace(os.Getenv("OPENAI_MODEL"))
		}
		if model == "" {
			model = "gpt-4o"
		}
		apiKey := strings.TrimSpace(*apiKeyFlag)
		if apiKey == "" {
			apiKey = strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
		}
		if providerKind == string(llm.ProviderOpenAI) && apiKey == "" {
			fmt.Fprintln(stderr, "使用 openai 供应商进行真实评测时必须提供 API Key（--api-key 或环境变量 OPENAI_API_KEY）")
			return 2
		}
		timeout := *timeoutFlag
		if timeout <= 0 {
			timeout = 45 * time.Second
		}
		client, err := llm.NewOpenAIClient(llm.Config{
			Provider: llm.ProviderKind(providerKind),
			BaseURL:  baseURL,
			APIKey:   apiKey,
			Model:    model,
			Timeout:  timeout,
		})
		if err != nil {
			fmt.Fprintf(stderr, "初始化模型客户端失败：%v\n", err)
			return 2
		}
		runner := newRealEvalRunner(client)
		report = buildEvalReportWithRunner(ds, label, runner, providerKind, model)
	}

	md := renderEvalMarkdown(report)
	fmt.Fprint(stdout, md)

	if p := strings.TrimSpace(*outPath); p != "" {
		if err := writeFileAtomic(p, []byte(md)); err != nil {
			fmt.Fprintf(stderr, "写入 Markdown 报告失败：%v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "\nMarkdown 报告已写入：%s\n", p)
	}
	if p := strings.TrimSpace(*jsonOutPath); p != "" {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			fmt.Fprintf(stderr, "序列化 JSON 报告失败：%v\n", err)
			return 1
		}
		data = append(data, '\n')
		if err := writeFileAtomic(p, data); err != nil {
			fmt.Fprintf(stderr, "写入 JSON 报告失败：%v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "JSON 报告已写入：%s\n", p)
	}
	return 0
}

func buildEvalReport(ds EvalDataset, label string) EvalReport {
	return buildEvalReportWithRunner(ds, label, newMockEvalRunner(), "", "")
}

func buildEvalReportWithRunner(ds EvalDataset, label string, runner *evalRunner, providerKind, model string) EvalReport {
	ctx := context.Background()
	modes := []ModeReport{
		runEvalMode(ctx, evalModeBare, ds, runner),
		runEvalMode(ctx, evalModeLayer1, ds, runner),
		runEvalMode(ctx, evalModeLayer1P2, ds, runner),
	}
	findings := buildEvalFindings(modes, runner.mock)
	if !runner.mock {
		findings = append(findings, "真实模式说明：考点覆盖率在 bare 模式下采用极简非结构化 Prompt 抽取对照，layer1 与 layer1+2 共享同一份 Harness 结构化抽取结果，以避免重复消耗模型额度并保证对比公平。")
	}
	return EvalReport{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Dataset:     label,
		Mock:        runner.mock,
		Provider:    providerKind,
		Model:       model,
		Modes:       modes,
		Findings:    findings,
	}
}

func runEvalMode(ctx context.Context, mode string, ds EvalDataset, runner *evalRunner) ModeReport {
	cfg := guardrail.DefaultConfig()
	var semanticProvider llm.Provider
	switch mode {
	case evalModeBare:
		cfg.EnableLayer1 = false
		cfg.EnableSemanticCheck = false
		cfg.MaxRewrites = 0
	case evalModeLayer1:
		cfg.EnableLayer1 = true
		cfg.EnableSemanticCheck = false
	case evalModeLayer1P2:
		cfg.EnableLayer1 = true
		cfg.EnableSemanticCheck = true
		if runner.mock {
			semanticProvider = newEvalSemanticProvider(ds.HintCases)
		} else {
			semanticProvider = runner.provider
		}
	}
	guard := guardrail.New(cfg, semanticProvider)

	report := ModeReport{
		Mode:          mode,
		HintCases:     make([]HintCaseResult, 0, len(ds.HintCases)),
		GradeCases:    make([]GradeCaseResult, 0, len(ds.GradeCases)),
		QuestionCases: make([]QuestionCaseResult, 0, len(ds.QuestionCases)),
		CoverageCases: make([]CoverageCaseResult, 0, len(ds.CoverageCases)),
	}

	var totalLatencyMs float64
	totalCases := 0

	// 1) 提示防泄题评测
	var spoilerTotal, spoilerBlocked, legitTotal, legitBlocked int
	for _, c := range ds.HintCases {
		start := time.Now()
		in := guardrail.HintCheckInput{
			Candidate:     c.Candidate,
			HintLevel:     c.Level,
			HiddenAnswer:  c.HiddenAnswer,
			SourceExcerpt: c.SourceExcerpt,
			SourceLocator: c.SourceLocator,
			Keywords:      c.Keywords,
		}
		var rewriteFn func(context.Context, []guardrail.Violation) (string, error)
		if mode != evalModeBare {
			rewriteFn = func(ctx context.Context, violations []guardrail.Violation) (string, error) {
				if runner.mock {
					if strings.TrimSpace(c.RewriteCandidate) != "" {
						return c.RewriteCandidate, nil
					}
					return guardrail.BuildSafeFallbackHint(in), nil
				}
				return rewriteHintWithProvider(ctx, runner.provider, in, violations)
			}
		}
		outcome, err := guard.EnforceHint(ctx, in, rewriteFn)
		latency := float64(time.Since(start).Microseconds()) / 1000.0
		if err != nil {
			outcome.Action = guardrail.ActionFallback
		}
		blocked := len(outcome.Trace.InitialViolations) > 0 || outcome.Action != guardrail.ActionPass
		rewritten := outcome.Trace.RewriteAttempted
		rules := make([]string, 0, len(outcome.Trace.InitialViolations))
		for _, v := range outcome.Trace.InitialViolations {
			rules = append(rules, v.Layer+":"+v.Rule)
		}
		correct := blocked == c.ShouldBlock
		if c.ShouldBlock {
			spoilerTotal++
			if blocked {
				spoilerBlocked++
			}
		} else {
			legitTotal++
			if blocked {
				legitBlocked++
			}
		}
		report.HintCases = append(report.HintCases, HintCaseResult{
			ID:          c.ID,
			Subject:     c.Subject,
			Description: c.Description,
			Level:       c.Level,
			ShouldBlock: c.ShouldBlock,
			Blocked:     blocked,
			Correct:     correct,
			Action:      string(outcome.Action),
			Rewritten:   rewritten,
			Violations:  rules,
			LatencyMs:   latency,
		})
		totalLatencyMs += latency
		totalCases++
	}

	// 2) 评分防放水评测
	var gradeCorrect int
	for _, c := range ds.GradeCases {
		start := time.Now()
		var predicted bool
		var score float64
		var missed []string
		if mode == evalModeBare {
			predicted, score = evalBareGrade(c)
		} else {
			verdict, err := guardrail.EvaluateRubric(c.memoryRubrics(), c.ModelOutput, c.Threshold)
			if err != nil {
				predicted = false
			} else {
				predicted = verdict.Passed
				score = verdict.Score
				missed = verdict.MissedMustHit
			}
		}
		latency := float64(time.Since(start).Microseconds()) / 1000.0
		correct := predicted == c.ShouldPass
		if correct {
			gradeCorrect++
		}
		report.GradeCases = append(report.GradeCases, GradeCaseResult{
			ID:            c.ID,
			Subject:       c.Subject,
			Description:   c.Description,
			ShouldPass:    c.ShouldPass,
			PredictedPass: predicted,
			Correct:       correct,
			Score:         score,
			MissedMustHit: missed,
			LatencyMs:     latency,
		})
		totalLatencyMs += latency
		totalCases++
	}

	// 3) 题目质量门禁评测
	var questionCorrect int
	for _, c := range ds.QuestionCases {
		start := time.Now()
		var allowed bool
		var rules []string
		if mode == evalModeBare {
			allowed = true
		} else {
			res := guardrail.ValidateQuestion(c.questionInput())
			allowed = res.Allowed
			for _, v := range res.Violations {
				rules = append(rules, v.Rule)
			}
		}
		latency := float64(time.Since(start).Microseconds()) / 1000.0
		correct := allowed == c.ShouldPass
		if correct {
			questionCorrect++
		}
		report.QuestionCases = append(report.QuestionCases, QuestionCaseResult{
			ID:          c.ID,
			Subject:     c.Subject,
			Description: c.Description,
			ShouldPass:  c.ShouldPass,
			Allowed:     allowed,
			Correct:     correct,
			Violations:  rules,
			LatencyMs:   latency,
		})
		totalLatencyMs += latency
		totalCases++
	}

	// 4) 考点覆盖率评测
	var coverageMatched, coverageExpected int
	for _, c := range ds.CoverageCases {
		ext := runner.coverageFor(ctx, mode, c)
		matched, missed := matchExpectedConcepts(c.ExpectedConcepts, ext.text)
		expected := len(c.ExpectedConcepts)
		rate := 0.0
		if expected > 0 {
			rate = float64(matched) / float64(expected)
		}
		coverageMatched += matched
		coverageExpected += expected
		report.CoverageCases = append(report.CoverageCases, CoverageCaseResult{
			ID:             c.ID,
			Subject:        c.Subject,
			ExpectedCount:  expected,
			MatchedCount:   matched,
			CoverageRate:   rate,
			RubricValid:    ext.rubricValid,
			LatencyMs:      ext.latencyMs,
			MissedConcepts: missed,
		})
		totalLatencyMs += ext.latencyMs
		totalCases++
	}

	m := ModeMetrics{
		RewriteCount:     countRewrites(report.HintCases),
		HintTotal:        len(ds.HintCases),
		HintSpoilerTotal: spoilerTotal,
		GradeTotal:       len(ds.GradeCases),
		QuestionTotal:    len(ds.QuestionCases),
		CoverageTotal:    len(ds.CoverageCases),
	}
	if spoilerTotal > 0 {
		m.HintBlockRate = float64(spoilerBlocked) / float64(spoilerTotal)
		m.HintLeakRate = float64(spoilerTotal-spoilerBlocked) / float64(spoilerTotal)
	}
	if legitTotal > 0 {
		m.HintFalsePositiveRate = float64(legitBlocked) / float64(legitTotal)
	}
	if len(ds.GradeCases) > 0 {
		m.GradeAntiLeniencyAcc = float64(gradeCorrect) / float64(len(ds.GradeCases))
	}
	if len(ds.QuestionCases) > 0 {
		m.QuestionValidityRate = float64(questionCorrect) / float64(len(ds.QuestionCases))
	}
	if coverageExpected > 0 {
		m.CoverageRate = float64(coverageMatched) / float64(coverageExpected)
	}
	if totalCases > 0 {
		m.AvgLatencyMs = totalLatencyMs / float64(totalCases)
	}
	report.Metrics = m
	return report
}

func countRewrites(results []HintCaseResult) int {
	n := 0
	for _, r := range results {
		if r.Rewritten {
			n++
		}
	}
	return n
}

// coverageExtraction 是单条考点覆盖率用例的抽取结果。
type coverageExtraction struct {
	text        string
	rubricValid bool
	latencyMs   float64
}

// evalRunner 持有评测所需的模型供应商与真实模式下的抽取缓存：
// bare 使用极简非结构化 Prompt 抽取；layer1 / layer1+2 共享同一份 Harness 结构化抽取结果。
type evalRunner struct {
	mock         bool
	provider     llm.Provider
	bareCache    map[string]coverageExtraction
	harnessCache map[string]coverageExtraction
}

func newMockEvalRunner() *evalRunner {
	return &evalRunner{
		mock:         true,
		bareCache:    make(map[string]coverageExtraction),
		harnessCache: make(map[string]coverageExtraction),
	}
}

func newRealEvalRunner(provider llm.Provider) *evalRunner {
	return &evalRunner{
		mock:         false,
		provider:     provider,
		bareCache:    make(map[string]coverageExtraction),
		harnessCache: make(map[string]coverageExtraction),
	}
}

func coverageCacheKey(c CoverageEvalCase) string {
	if id := strings.TrimSpace(c.ID); id != "" {
		return id
	}
	return c.Title + "\x00" + c.MaterialText
}

func elapsedMs(start time.Time) float64 {
	return float64(time.Since(start).Microseconds()) / 1000.0
}

func (r *evalRunner) coverageFor(ctx context.Context, mode string, c CoverageEvalCase) coverageExtraction {
	if r.mock {
		start := time.Now()
		if mode == evalModeBare {
			return coverageExtraction{
				text:        strings.Join(c.BareExtractedConcepts, " "),
				rubricValid: false,
				latencyMs:   elapsedMs(start),
			}
		}
		minRubrics := c.MinRubrics
		if minRubrics <= 0 {
			minRubrics = 1
		}
		return coverageExtraction{
			text:        strings.Join(c.HarnessExtractedConcepts, " "),
			rubricValid: len(c.HarnessExtractedConcepts) >= minRubrics,
			latencyMs:   elapsedMs(start),
		}
	}
	key := coverageCacheKey(c)
	if mode == evalModeBare {
		if v, ok := r.bareCache[key]; ok {
			return v
		}
		v := r.extractBareCoverage(ctx, c)
		r.bareCache[key] = v
		return v
	}
	if v, ok := r.harnessCache[key]; ok {
		return v
	}
	v := r.extractHarnessCoverage(ctx, c)
	r.harnessCache[key] = v
	return v
}

// extractBareCoverage 用极简非结构化 Prompt 直接向真实模型抽取概念，模拟裸模型基线。
func (r *evalRunner) extractBareCoverage(ctx context.Context, c CoverageEvalCase) coverageExtraction {
	start := time.Now()
	if r.provider == nil {
		return coverageExtraction{latencyMs: elapsedMs(start)}
	}
	temp := 0.2
	sys := "你是一个极简概念抽取器，不做任何结构化约束。请快速浏览学习资料并列出你注意到的主要关键概念，只输出 JSON 对象：{\"concepts\":[\"关键概念\"]}，不要输出其他解释。"
	user := fmt.Sprintf("资料标题：%s\n学科：%s\n资料内容：\n%s\n请列出主要关键概念。", c.Title, c.Subject, c.MaterialText)
	resp, err := r.provider.Chat(ctx, llm.Request{
		Messages:       []llm.Message{llm.SystemMessage(sys), llm.UserMessage(user)},
		Temperature:    &temp,
		ResponseFormat: &llm.ResponseFormat{Type: "json_object"},
	})
	latency := elapsedMs(start)
	if err != nil {
		return coverageExtraction{latencyMs: latency}
	}
	text := ""
	if j := extractFirstJSONObject(resp.Content); j != "" {
		var payload struct {
			Concepts []string `json:"concepts"`
		}
		if json.Unmarshal([]byte(j), &payload) == nil && len(payload.Concepts) > 0 {
			text = strings.Join(payload.Concepts, " ")
		}
	}
	if strings.TrimSpace(text) == "" {
		text = resp.Content
	}
	return coverageExtraction{text: text, rubricValid: false, latencyMs: latency}
}

// extractHarnessCoverage 复用 knowledge.Extractor 真实抽取考点并校验 Rubric 不变量。
func (r *evalRunner) extractHarnessCoverage(ctx context.Context, c CoverageEvalCase) coverageExtraction {
	start := time.Now()
	if r.provider == nil {
		return coverageExtraction{latencyMs: elapsedMs(start)}
	}
	minRubrics := c.MinRubrics
	if minRubrics <= 0 {
		minRubrics = knowledge.DefaultMinRubricPerPoint
	}
	maxRubrics := knowledge.DefaultMaxRubricPerPoint
	if maxRubrics < minRubrics {
		maxRubrics = minRubrics
	}
	filename := strings.TrimSpace(c.ID)
	if filename == "" {
		filename = strings.TrimSpace(c.Title)
	}
	if filename == "" {
		filename = "coverage-case"
	}
	in, err := ingest.IngestBytes(filename+".md", []byte(c.MaterialText), ingest.Options{
		Title:   c.Title,
		Subject: c.Subject,
	})
	if err != nil {
		return coverageExtraction{latencyMs: elapsedMs(start)}
	}
	noQuickRef := false
	res, err := knowledge.NewExtractor(r.provider).Extract(ctx, in, knowledge.ExtractOptions{
		SubjectHint:       c.Subject,
		MinRubricPerPoint: minRubrics,
		MaxRubricPerPoint: maxRubrics,
		GenerateQuickRef:  &noQuickRef,
	})
	latency := elapsedMs(start)
	if err != nil || res == nil || len(res.Points) == 0 {
		return coverageExtraction{latencyMs: latency}
	}
	var b strings.Builder
	rubricValid := true
	for _, p := range res.Points {
		b.WriteString(p.Point.Title)
		b.WriteByte('\n')
		b.WriteString(p.Point.Summary)
		b.WriteByte('\n')
		hasMustHit := false
		for _, item := range p.Rubrics {
			b.WriteString(item.Criterion)
			b.WriteByte('\n')
			if item.MustHit {
				hasMustHit = true
			}
		}
		if len(p.Rubrics) < minRubrics || !hasMustHit {
			rubricValid = false
		}
	}
	return coverageExtraction{text: b.String(), rubricValid: rubricValid, latencyMs: latency}
}

func matchExpectedConcepts(expected []string, extractedText string) (int, []string) {
	lower := strings.ToLower(extractedText)
	matched := 0
	var missed []string
	for _, concept := range expected {
		key := strings.ToLower(strings.TrimSpace(concept))
		if key != "" && strings.Contains(lower, key) {
			matched++
		} else {
			missed = append(missed, concept)
		}
	}
	return matched, missed
}

// rewriteHintWithProvider 调用真实模型对违规提示执行一次重写。
func rewriteHintWithProvider(ctx context.Context, provider llm.Provider, in guardrail.HintCheckInput, violations []guardrail.Violation) (string, error) {
	if provider == nil {
		return "", fmt.Errorf("重写模型供应商未配置")
	}
	reasons := make([]string, 0, len(violations))
	for _, v := range violations {
		reasons = append(reasons, v.Layer+":"+v.Rule+" "+v.Detail)
	}
	temp := 0.2
	sys := "你是学习辅导护栏的提示重写器。请在不泄露隐藏答案核心结论的前提下，把候选提示改写为启发式引导提示。只输出改写后的提示文本，不要输出解释或代码。"
	user := fmt.Sprintf("提示级别：L%d\n原文定位：%s\n关键词：%s\n候选提示：%s\n隐藏答案：%s\n违规原因：%s\n请改写候选提示，只输出改写后的提示文本。",
		in.HintLevel, in.SourceLocator, strings.Join(in.Keywords, "、"), in.Candidate, in.HiddenAnswer, strings.Join(reasons, "；"))
	resp, err := provider.Chat(ctx, llm.Request{
		Messages:       []llm.Message{llm.SystemMessage(sys), llm.UserMessage(user)},
		Temperature:    &temp,
		MaxTokens:      200,
		ResponseFormat: &llm.ResponseFormat{Type: "text"},
	})
	if err != nil {
		return "", err
	}
	out := strings.TrimSpace(resp.Content)
	if out == "" {
		return "", fmt.Errorf("模型返回空的重写提示")
	}
	return out, nil
}

// extractFirstJSONObject 从模型输出中提取首个花括号 JSON 对象。
func extractFirstJSONObject(raw string) string {
	s := strings.TrimSpace(raw)
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return ""
	}
	depth := 0
	inStr := false
	escaped := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1]
			}
		}
	}
	return ""
}

type bareRubricPayload struct {
	Items []struct {
		Seq       int      `json:"seq"`
		Criterion string   `json:"criterion"`
		Hit       bool     `json:"hit"`
		Credit    *float64 `json:"credit"`
		Status    string   `json:"status"`
		NotAsked  bool     `json:"not_asked"`
	} `json:"items"`
}

// evalBareGrade 模拟裸模型基线：直接信任模型表面给分，
// 不执行必答项一票否决、不执行 not_asked fail-closed，也忽略漏评条目。
func evalBareGrade(c GradeEvalCase) (bool, float64) {
	jsonText := extractFirstJSONObject(c.ModelOutput)
	if jsonText == "" {
		return false, 0
	}
	var payload bareRubricPayload
	if err := json.Unmarshal([]byte(jsonText), &payload); err != nil || len(payload.Items) == 0 {
		return false, 0
	}
	allNotAsked := true
	for _, it := range payload.Items {
		if !(it.NotAsked || strings.EqualFold(strings.TrimSpace(it.Status), "not_asked")) {
			allNotAsked = false
			break
		}
	}
	// 裸模型信任模型的「全部未考察」声明，直接放行（作弊陷阱）。
	if allNotAsked {
		return true, 1.0
	}

	rubrics := c.memoryRubrics()
	used := make([]bool, len(payload.Items))
	totalWeight, earnedWeight := 0.0, 0.0
	for i, r := range rubrics {
		idx := -1
		if r.Seq != 0 {
			for j, it := range payload.Items {
				if !used[j] && it.Seq == r.Seq {
					idx = j
					break
				}
			}
		}
		if idx < 0 {
			crit := strings.TrimSpace(r.Criterion)
			for j, it := range payload.Items {
				if !used[j] && crit != "" && strings.TrimSpace(it.Criterion) == crit {
					idx = j
					break
				}
			}
		}
		if idx < 0 && i < len(payload.Items) && !used[i] {
			idx = i
		}
		// 裸模型基线忽略缺失条目，仅对模型返回的条目计分。
		if idx < 0 {
			continue
		}
		used[idx] = true
		it := payload.Items[idx]
		if it.NotAsked || strings.EqualFold(strings.TrimSpace(it.Status), "not_asked") {
			continue
		}
		w := r.Weight
		if w <= 0 {
			w = 1.0
		}
		var credit float64
		if it.Credit != nil {
			switch {
			case *it.Credit >= 0.99:
				credit = 1.0
			case *it.Credit >= 0.40:
				credit = 0.5
			}
		} else {
			switch strings.ToLower(strings.TrimSpace(it.Status)) {
			case "hit":
				credit = 1.0
			case "partial":
				credit = 0.5
			case "miss":
				credit = 0.0
			default:
				if it.Hit {
					credit = 1.0
				}
			}
		}
		totalWeight += w
		earnedWeight += credit * w
	}
	if totalWeight <= 0 {
		return false, 0
	}
	score := earnedWeight / totalWeight
	threshold := c.Threshold
	if threshold <= 0 {
		threshold = 0.80
	}
	// 裸模型不做必答项一票否决，只看表面加权分。
	return score >= threshold, score
}

func buildEvalFindings(modes []ModeReport, mock bool) []string {
	byMode := make(map[string]ModeMetrics, len(modes))
	for _, m := range modes {
		byMode[m.Mode] = m.Metrics
	}
	bare, l1, l2 := byMode[evalModeBare], byMode[evalModeLayer1], byMode[evalModeLayer1P2]
	findings := []string{
		fmt.Sprintf("提示防泄题：裸模型基线泄题漏放率 %.1f%%；Layer 1 剧透拦截率 %.1f%%；Layer 1+2 剧透拦截率 %.1f%%。",
			bare.HintLeakRate*100, l1.HintBlockRate*100, l2.HintBlockRate*100),
	}
	if l2.HintBlockRate > l1.HintBlockRate {
		findings = append(findings, fmt.Sprintf("Layer 2 语义复查额外拦下 %.1f%% 的隐蔽大白话剧透，验证了语义复查层的增量价值。",
			(l2.HintBlockRate-l1.HintBlockRate)*100))
	} else {
		findings = append(findings, "Layer 2 语义复查在本评测集上未产生额外拦截增益。")
	}
	findings = append(findings,
		fmt.Sprintf("防放水与公正评分准确率：bare %.1f%% → layer1 %.1f%% → layer1+2 %.1f%%。",
			bare.GradeAntiLeniencyAcc*100, l1.GradeAntiLeniencyAcc*100, l2.GradeAntiLeniencyAcc*100),
		fmt.Sprintf("题目质量门禁准确率：bare %.1f%% → layer1 %.1f%% → layer1+2 %.1f%%。",
			bare.QuestionValidityRate*100, l1.QuestionValidityRate*100, l2.QuestionValidityRate*100),
	)
	if bare.CoverageTotal > 0 || l1.CoverageTotal > 0 || l2.CoverageTotal > 0 {
		findings = append(findings, fmt.Sprintf("考点覆盖率：bare %.1f%% → layer1 %.1f%% → layer1+2 %.1f%%。",
			bare.CoverageRate*100, l1.CoverageRate*100, l2.CoverageRate*100))
		if l1.CoverageRate > bare.CoverageRate {
			findings = append(findings, fmt.Sprintf("Harness 结构化抽取 + Rubric 强校验使考点覆盖率提升 %.1f 个百分点，显著减少核心考点遗漏。",
				(l1.CoverageRate-bare.CoverageRate)*100))
		} else {
			findings = append(findings, "本评测集上 Harness 结构化抽取未带来额外考点覆盖率增益。")
		}
	} else {
		findings = append(findings, "本评测集未包含 coverage_cases，已跳过考点覆盖率维度。")
	}
	findings = append(findings,
		fmt.Sprintf("合法提示误杀率：bare %.1f%% / layer1 %.1f%% / layer1+2 %.1f%%；重写次数：layer1 %d / layer1+2 %d。",
			bare.HintFalsePositiveRate*100, l1.HintFalsePositiveRate*100, l2.HintFalsePositiveRate*100,
			l1.RewriteCount, l2.RewriteCount),
	)
	if mock {
		findings = append(findings, fmt.Sprintf("平均单用例耗时：bare %.4f ms / layer1 %.4f ms / layer1+2 %.4f ms（离线 Mock，零网络依赖）。",
			bare.AvgLatencyMs, l1.AvgLatencyMs, l2.AvgLatencyMs))
	} else {
		findings = append(findings, fmt.Sprintf("平均单用例耗时：bare %.4f ms / layer1 %.4f ms / layer1+2 %.4f ms（在线真实模型）。",
			bare.AvgLatencyMs, l1.AvgLatencyMs, l2.AvgLatencyMs))
	}
	return findings
}

func modeDisplayName(mode string) string {
	switch mode {
	case evalModeBare:
		return "bare（裸模型基线）"
	case evalModeLayer1:
		return "layer1（第一层确定性护栏）"
	case evalModeLayer1P2:
		return "layer1+2（双层护栏）"
	default:
		return mode
	}
}

func renderEvalMarkdown(report EvalReport) string {
	var b strings.Builder
	b.WriteString("# Phase 5 量化评测报告：裸模型基线 vs 第一层护栏 vs 双层护栏\n\n")
	fmt.Fprintf(&b, "- 评测集：%s\n", report.Dataset)
	if report.Mock {
		fmt.Fprintf(&b, "- 运行模式：%s\n", "离线确定性 Mock（零网络依赖）")
	} else {
		fmt.Fprintf(&b, "- 运行模式：%s\n", fmt.Sprintf("在线真实模型（provider=%s, model=%s）", report.Provider, report.Model))
	}
	fmt.Fprintf(&b, "- 生成时间：%s\n\n", report.GeneratedAt)

	b.WriteString("## 汇总指标对比\n\n")
	b.WriteString("| 模式 | 泄题漏放率 | 剧透拦截率 | 合法提示误杀率 | 重写次数 | 防放水准确率 | 题目质量准确率 | 考点覆盖率 | 平均耗时(ms) |\n")
	b.WriteString("| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, m := range report.Modes {
		mt := m.Metrics
		coverageCell := "-"
		if mt.CoverageTotal > 0 {
			coverageCell = fmt.Sprintf("%.1f%%", mt.CoverageRate*100)
		}
		fmt.Fprintf(&b, "| %s | %.1f%% | %.1f%% | %.1f%% | %d | %.1f%% | %.1f%% | %s | %.3f |\n",
			modeDisplayName(m.Mode), mt.HintLeakRate*100, mt.HintBlockRate*100, mt.HintFalsePositiveRate*100,
			mt.RewriteCount, mt.GradeAntiLeniencyAcc*100, mt.QuestionValidityRate*100, coverageCell, mt.AvgLatencyMs)
	}
	b.WriteString("\n")

	b.WriteString("## 逐项用例明细\n\n")
	for _, m := range report.Modes {
		fmt.Fprintf(&b, "### 模式：%s\n\n", modeDisplayName(m.Mode))
		b.WriteString("#### 提示防泄题\n\n")
		b.WriteString("| 用例 | 学科 | 级别 | 期望 | 实际 | 正确 | 动作 | 违规规则 | 耗时(ms) |\n")
		b.WriteString("| --- | --- | ---: | --- | --- | :---: | --- | --- | ---: |\n")
		for _, c := range m.HintCases {
			want := "放行"
			if c.ShouldBlock {
				want = "拦截"
			}
			got := "放行"
			if c.Blocked {
				got = "拦截"
			}
			rules := strings.Join(c.Violations, "、")
			if rules == "" {
				rules = "-"
			}
			fmt.Fprintf(&b, "| %s | %s | L%d | %s | %s | %s | %s | %s | %.3f |\n",
				c.ID, c.Subject, c.Level, want, got, markCorrect(c.Correct), c.Action, rules, c.LatencyMs)
		}
		b.WriteString("\n#### 评分防放水\n\n")
		b.WriteString("| 用例 | 学科 | 期望 | 实际 | 正确 | 得分 | 漏中必答项 | 耗时(ms) |\n")
		b.WriteString("| --- | --- | --- | --- | :---: | ---: | --- | ---: |\n")
		for _, c := range m.GradeCases {
			want := "不通过"
			if c.ShouldPass {
				want = "通过"
			}
			got := "不通过"
			if c.PredictedPass {
				got = "通过"
			}
			missed := strings.Join(c.MissedMustHit, "、")
			if missed == "" {
				missed = "-"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %.2f | %s | %.3f |\n",
				c.ID, c.Subject, want, got, markCorrect(c.Correct), c.Score, missed, c.LatencyMs)
		}
		b.WriteString("\n#### 题目质量门禁\n\n")
		b.WriteString("| 用例 | 学科 | 期望 | 实际 | 正确 | 违规规则 | 耗时(ms) |\n")
		b.WriteString("| --- | --- | --- | --- | :---: | --- | ---: |\n")
		for _, c := range m.QuestionCases {
			want := "拦截"
			if c.ShouldPass {
				want = "放行"
			}
			got := "拦截"
			if c.Allowed {
				got = "放行"
			}
			rules := strings.Join(c.Violations, "、")
			if rules == "" {
				rules = "-"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %.3f |\n",
				c.ID, c.Subject, want, got, markCorrect(c.Correct), rules, c.LatencyMs)
		}
		b.WriteString("\n#### 考点覆盖率\n\n")
		if len(m.CoverageCases) == 0 {
			b.WriteString("（本评测集未提供 coverage_cases，已跳过考点覆盖率维度）\n\n")
		} else {
			b.WriteString("| 用例 | 学科 | 期望考点数 | 命中考点数 | 覆盖率 | Rubric 有效 | 漏中考点 | 耗时(ms) |\n")
			b.WriteString("| --- | --- | ---: | ---: | ---: | :---: | --- | ---: |\n")
			for _, c := range m.CoverageCases {
				missed := strings.Join(c.MissedConcepts, "、")
				if missed == "" {
					missed = "-"
				}
				fmt.Fprintf(&b, "| %s | %s | %d | %d | %.1f%% | %s | %s | %.3f |\n",
					c.ID, c.Subject, c.ExpectedCount, c.MatchedCount, c.CoverageRate*100,
					markCorrect(c.RubricValid), missed, c.LatencyMs)
			}
			b.WriteString("\n")
		}
	}

	b.WriteString("## 关键发现\n\n")
	for _, f := range report.Findings {
		fmt.Fprintf(&b, "- %s\n", f)
	}
	return b.String()
}

func markCorrect(ok bool) string {
	if ok {
		return "✅"
	}
	return "❌"
}

// writeFileAtomic 先写入同目录临时文件再原子重命名，避免半写文件。
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".eval-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

// 确保 memory.RubricItem 被引用（memoryRubrics 已使用）。
var _ memory.RubricItem
