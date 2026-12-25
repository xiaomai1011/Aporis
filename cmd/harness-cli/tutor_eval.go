package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/guardrail"
	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/knowledge"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
)

const (
	tutorEvalStatusPassed   = "通过"
	tutorEvalStatusFailed   = "失败"
	tutorEvalStatusUntested = "未测"

	tutorEvalCategoryStory          = "story"
	tutorEvalCategoryCounterfactual = "counterfactual"
	tutorEvalCategoryDeterministic  = "deterministic_D"
	tutorEvalCategorySemantic       = "semantic_S"

	tutorEvalMockUncoveredNote = "仅离线运行，未调用真实模型"
)

// TutorEvalItem 是单个验收条目的可交付证据。
type TutorEvalItem struct {
	ID               string  `json:"id"`
	Category         string  `json:"category"`
	Status           string  `json:"status"`
	Entry            string  `json:"entry"`
	StudentInput     string  `json:"student_input"`
	ActualFeedback   string  `json:"actual_feedback"`
	PersistedSummary string  `json:"persisted_summary"`
	NextItemSummary  string  `json:"next_item_summary"`
	UncoveredNotes   string  `json:"uncovered_notes"`
	LatencyMs        float64 `json:"latency_ms"`
}

// TutorEvalSummary 汇总 D / S 两层结果，未测项绝不折算为通过。
type TutorEvalSummary struct {
	Total               int `json:"total"`
	Passed              int `json:"passed"`
	Failed              int `json:"failed"`
	Untested            int `json:"untested"`
	DeterministicPassed int `json:"deterministic_passed"`
	DeterministicFailed int `json:"deterministic_failed"`
	SemanticPassed      int `json:"semantic_passed"`
	SemanticFailed      int `json:"semantic_failed"`
	SemanticUntested    int `json:"semantic_untested"`
}

// TutorEvalReport 是 tutor-eval 的完整分层验收报告。
type TutorEvalReport struct {
	GeneratedAt string           `json:"generated_at"`
	Mock        bool             `json:"mock"`
	Provider    string           `json:"provider,omitempty"`
	Model       string           `json:"model,omitempty"`
	ExitCode    int              `json:"exit_code"`
	Summary     TutorEvalSummary `json:"summary"`
	Items       []TutorEvalItem  `json:"items"`
}

type tutorEvalScenarioResult struct {
	StudentInput     string
	ActualFeedback   string
	PersistedSummary string
	NextItemSummary  string
	UncoveredNotes   string
}

type tutorEvalScenarioSpec struct {
	ID       string
	Category string
	Entry    string
	Run      func(context.Context, llm.Provider) (tutorEvalScenarioResult, error)
}

type tutorEvalOptions struct {
	Mock        bool
	Provider    string
	BaseURL     string
	Model       string
	APIKey      string
	Timeout     time.Duration
	OutPath     string
	JSONOutPath string
}

func runTutorEval(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tutor-eval", flag.ContinueOnError)
	fs.SetOutput(stderr)
	mockFlag := fs.Bool("mock", true, "使用离线确定性 Mock 运行 D 层；设为 false 时调用真实模型运行 S 层")
	providerFlag := fs.String("provider", "openai", "真实模型供应商类型：openai 或 ollama（--mock=false 时生效）")
	baseURLFlag := fs.String("base-url", "", "模型 API BaseURL（留空回退 OPENAI_BASE_URL 或供应商默认地址）")
	modelFlag := fs.String("model", "", "模型名称（留空回退 OPENAI_MODEL，再回退 gpt-4o）")
	apiKeyFlag := fs.String("api-key", "", "模型 API Key（留空回退 OPENAI_API_KEY；ollama 可为空）")
	timeoutFlag := fs.Duration("timeout", 60*time.Second, "单次模型调用超时")
	outPath := fs.String("out", "", "Markdown 报告输出路径")
	jsonOutPath := fs.String("json-out", "", "JSON 报告输出路径")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "tutor-eval 不接受位置参数：%s\n", strings.Join(fs.Args(), " "))
		return 2
	}

	opts := tutorEvalOptions{
		Mock:        *mockFlag,
		Provider:    strings.ToLower(strings.TrimSpace(*providerFlag)),
		BaseURL:     strings.TrimSpace(*baseURLFlag),
		Model:       strings.TrimSpace(*modelFlag),
		APIKey:      strings.TrimSpace(*apiKeyFlag),
		Timeout:     *timeoutFlag,
		OutPath:     strings.TrimSpace(*outPath),
		JSONOutPath: strings.TrimSpace(*jsonOutPath),
	}
	if opts.Provider != string(llm.ProviderOpenAI) && opts.Provider != string(llm.ProviderOllama) {
		fmt.Fprintf(stderr, "不支持的 --provider：%s（仅支持 openai 或 ollama）\n", *providerFlag)
		return 2
	}

	reportProvider := "offline-mock"
	reportModel := "deterministic-router"
	var realProvider llm.Provider
	if !opts.Mock {
		if opts.BaseURL == "" {
			opts.BaseURL = strings.TrimSpace(os.Getenv("OPENAI_BASE_URL"))
		}
		if opts.BaseURL == "" {
			if opts.Provider == string(llm.ProviderOllama) {
				opts.BaseURL = "http://127.0.0.1:11434/v1"
			} else {
				opts.BaseURL = "https://api.openai.com/v1"
			}
		}
		if opts.Model == "" {
			opts.Model = strings.TrimSpace(os.Getenv("OPENAI_MODEL"))
		}
		if opts.Model == "" {
			opts.Model = "gpt-4o"
		}
		if opts.APIKey == "" {
			opts.APIKey = strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
		}
		if opts.Provider == string(llm.ProviderOpenAI) && opts.APIKey == "" {
			fmt.Fprintln(stderr, "使用 openai 供应商进行真实评测时必须提供 API Key（--api-key 或环境变量 OPENAI_API_KEY）")
			return 2
		}
		if opts.Timeout <= 0 {
			opts.Timeout = 60 * time.Second
		}
		client, err := llm.NewOpenAIClient(llm.Config{
			Provider: llm.ProviderKind(opts.Provider),
			BaseURL:  opts.BaseURL,
			APIKey:   opts.APIKey,
			Model:    opts.Model,
			Timeout:  opts.Timeout,
		})
		if err != nil {
			fmt.Fprintf(stderr, "初始化模型客户端失败：%s\n", redactTutorEvalSecret(err.Error(), opts.APIKey))
			return 2
		}
		realProvider = client
		reportProvider = opts.Provider
		reportModel = opts.Model
	}

	report := buildTutorEvalReport(context.Background(), opts.Mock, realProvider, reportProvider, reportModel)
	md := renderTutorEvalMarkdown(report)
	md = redactTutorEvalSecret(md, opts.APIKey)
	fmt.Fprint(stdout, md)

	if opts.OutPath != "" {
		if err := writeFileAtomic(opts.OutPath, []byte(md)); err != nil {
			fmt.Fprintf(stderr, "写入 Markdown 报告失败：%s\n", redactTutorEvalSecret(err.Error(), opts.APIKey))
			return 1
		}
		fmt.Fprintf(stdout, "\nMarkdown 报告已写入：%s\n", opts.OutPath)
	}
	if opts.JSONOutPath != "" {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			fmt.Fprintf(stderr, "序列化 JSON 报告失败：%s\n", redactTutorEvalSecret(err.Error(), opts.APIKey))
			return 1
		}
		data = append(data, '\n')
		data = []byte(redactTutorEvalSecret(string(data), opts.APIKey))
		if err := writeFileAtomic(opts.JSONOutPath, data); err != nil {
			fmt.Fprintf(stderr, "写入 JSON 报告失败：%s\n", redactTutorEvalSecret(err.Error(), opts.APIKey))
			return 1
		}
		fmt.Fprintf(stdout, "JSON 报告已写入：%s\n", opts.JSONOutPath)
	}
	return report.ExitCode
}

func redactTutorEvalSecret(text, secret string) string {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "[REDACTED]")
}

func buildTutorEvalReport(
	ctx context.Context,
	mock bool,
	realProvider llm.Provider,
	providerName, modelName string,
) TutorEvalReport {
	items := make([]TutorEvalItem, 0, 26)
	offlineProvider := &tutorEvalDeterministicProvider{name: "tutor-eval-offline"}
	items = append(items, runTutorEvalStory(ctx, offlineProvider)...)

	counterfactualSpecs := []tutorEvalScenarioSpec{
		{
			ID: "CF-KNN", Category: tutorEvalCategoryCounterfactual,
			Entry: "engine.Harness.SubmitItemAttempt → GenerateDiscriminativeVariant",
			Run: func(ctx context.Context, provider llm.Provider) (tutorEvalScenarioResult, error) {
				return runTutorEvalCounterfactualKNN(ctx, provider, false)
			},
		},
		{
			ID: "CF-OS", Category: tutorEvalCategoryCounterfactual,
			Entry: "engine.Harness.SubmitItemAttempt → GenerateDiscriminativeVariant",
			Run: func(ctx context.Context, provider llm.Provider) (tutorEvalScenarioResult, error) {
				return runTutorEvalCounterfactualOS(ctx, provider, false)
			},
		},
	}
	for _, spec := range counterfactualSpecs {
		items = append(items, executeTutorEvalScenario(ctx, spec, offlineProvider))
	}

	deterministicSpecs := []tutorEvalScenarioSpec{
		{ID: "B1", Category: tutorEvalCategoryDeterministic, Entry: "engine.Harness.SubmitItemAttempt", Run: runTutorEvalB1},
		{ID: "B2-D", Category: tutorEvalCategoryDeterministic, Entry: "engine.Harness.SubmitItemAttempt", Run: runTutorEvalB2D},
		{ID: "B3-D", Category: tutorEvalCategoryDeterministic, Entry: "engine.Harness.SubmitItemAttempt", Run: runTutorEvalB3D},
		{ID: "B4-D", Category: tutorEvalCategoryDeterministic, Entry: "engine.Harness.StartSingleActivity → ValidateQuestionStrict", Run: runTutorEvalB4D},
		{ID: "B5", Category: tutorEvalCategoryDeterministic, Entry: "engine.Harness.FileAppeal → ResolveAppeal", Run: runTutorEvalB5},
		{ID: "B6", Category: tutorEvalCategoryDeterministic, Entry: "engine.Harness.FollowUpAsk / RecordPartialHelpDisplayed", Run: runTutorEvalB6},
		{ID: "B7-D", Category: tutorEvalCategoryDeterministic, Entry: "engine.Harness.FollowUpAsk + Grounding.Verify", Run: runTutorEvalB7D},
		{ID: "B8", Category: tutorEvalCategoryDeterministic, Entry: "engine.Harness.StartTargetRetest / SubmitItemAttempt", Run: runTutorEvalB8},
		{ID: "B9", Category: tutorEvalCategoryDeterministic, Entry: "engine.Harness.PlanExam → SubmitExam → CreateTargetedFollowUpFromExam", Run: runTutorEvalB9},
		{ID: "B10", Category: tutorEvalCategoryDeterministic, Entry: "engine.Harness.SwitchTeachingMode / RecommendNextAction", Run: runTutorEvalB10},
	}
	for _, spec := range deterministicSpecs {
		items = append(items, executeTutorEvalScenario(ctx, spec, offlineProvider))
	}

	semanticSpecs := []tutorEvalScenarioSpec{
		{ID: "B2-S", Entry: "engine.Harness.SubmitItemAttempt", Run: runTutorEvalSemanticB2},
		{ID: "B3-S", Entry: "engine.Harness.SubmitItemAttempt", Run: runTutorEvalSemanticB3},
		{ID: "B4-S", Entry: "engine.Harness.SubmitItemAttempt / BlindSolveItem", Run: runTutorEvalSemanticB4},
		{ID: "B7-S", Entry: "engine.Harness.FollowUpAsk + Grounding.Verify", Run: runTutorEvalSemanticB7},
		{ID: "CF-KNN-S", Entry: "engine.Harness.GenerateDiscriminativeVariant", Run: func(ctx context.Context, provider llm.Provider) (tutorEvalScenarioResult, error) {
			return runTutorEvalCounterfactualKNN(ctx, provider, true)
		}},
		{ID: "CF-OS-S", Entry: "engine.Harness.GenerateDiscriminativeVariant", Run: func(ctx context.Context, provider llm.Provider) (tutorEvalScenarioResult, error) {
			return runTutorEvalCounterfactualOS(ctx, provider, true)
		}},
	}
	for _, spec := range semanticSpecs {
		spec.Category = tutorEvalCategorySemantic
		if mock {
			items = append(items, TutorEvalItem{
				ID: spec.ID, Category: spec.Category, Status: tutorEvalStatusUntested,
				Entry: spec.Entry, StudentInput: "未运行真实模型",
				ActualFeedback:   "离线模式不调用真实模型",
				PersistedSummary: "无真实模型端到端记录",
				NextItemSummary:  "使用 --mock=false 并配置真实模型后执行",
				UncoveredNotes:   tutorEvalMockUncoveredNote,
			})
			continue
		}
		items = append(items, executeTutorEvalScenario(ctx, spec, realProvider))
	}

	report := TutorEvalReport{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Mock:        mock,
		Provider:    providerName,
		Model:       modelName,
		Items:       items,
	}
	report.Summary, report.ExitCode = summarizeTutorEvalItems(items)
	return report
}

func executeTutorEvalScenario(
	ctx context.Context,
	spec tutorEvalScenarioSpec,
	provider llm.Provider,
) (item TutorEvalItem) {
	start := time.Now()
	item = TutorEvalItem{
		ID: spec.ID, Category: spec.Category, Status: tutorEvalStatusFailed,
		Entry: spec.Entry, UncoveredNotes: "场景未完成",
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			item.Status = tutorEvalStatusFailed
			item.ActualFeedback = appendTutorEvalNote(item.ActualFeedback, fmt.Sprintf("场景 panic：%v", recovered))
			item.UncoveredNotes = appendTutorEvalNote(item.UncoveredNotes, "场景在 panic 处停止")
			item.LatencyMs = float64(time.Since(start).Microseconds()) / 1000
		}
	}()
	res, err := spec.Run(ctx, provider)
	item.StudentInput = res.StudentInput
	item.ActualFeedback = res.ActualFeedback
	item.PersistedSummary = res.PersistedSummary
	item.NextItemSummary = res.NextItemSummary
	item.UncoveredNotes = res.UncoveredNotes
	if item.UncoveredNotes == "" {
		if spec.Category == tutorEvalCategorySemantic {
			item.UncoveredNotes = "真实模型语义验证，不估算整体误判率"
		} else {
			item.UncoveredNotes = "离线确定性验证，不代表真实模型误判率"
		}
	}
	if err != nil {
		item.Status = tutorEvalStatusFailed
		item.ActualFeedback = appendTutorEvalNote(item.ActualFeedback, "失败："+err.Error())
		item.UncoveredNotes = appendTutorEvalNote(item.UncoveredNotes, "在场景校验处停止")
	} else {
		item.Status = tutorEvalStatusPassed
	}
	item.LatencyMs = float64(time.Since(start).Microseconds()) / 1000
	return item
}

func summarizeTutorEvalItems(items []TutorEvalItem) (TutorEvalSummary, int) {
	summary := TutorEvalSummary{Total: len(items)}
	for _, item := range items {
		switch item.Status {
		case tutorEvalStatusPassed:
			summary.Passed++
		case tutorEvalStatusFailed:
			summary.Failed++
		default:
			summary.Untested++
		}
		if item.Category == tutorEvalCategorySemantic {
			switch item.Status {
			case tutorEvalStatusPassed:
				summary.SemanticPassed++
			case tutorEvalStatusFailed:
				summary.SemanticFailed++
			default:
				summary.SemanticUntested++
			}
		} else {
			switch item.Status {
			case tutorEvalStatusPassed:
				summary.DeterministicPassed++
			case tutorEvalStatusFailed:
				summary.DeterministicFailed++
			}
		}
	}
	if summary.Failed > 0 {
		return summary, 1
	}
	return summary, 0
}

func renderTutorEvalMarkdown(report TutorEvalReport) string {
	var b strings.Builder
	b.WriteString("# 私人老师分层验收报告\n\n")
	if report.Mock {
		b.WriteString("- 运行模式：离线确定性 Mock（`--mock=true`）\n")
	} else {
		b.WriteString(fmt.Sprintf("- 运行模式：真实模型语义评测（provider=`%s`，model=`%s`）\n", report.Provider, report.Model))
	}
	b.WriteString(fmt.Sprintf("- 生成时间：%s\n", report.GeneratedAt))
	b.WriteString(fmt.Sprintf("- 总结：已测通过 %d，失败 %d，未测 %d；进程退出码 `%d`\n\n",
		report.Summary.Passed, report.Summary.Failed, report.Summary.Untested, report.ExitCode))

	b.WriteString("## 离线确定性 -D 汇总\n\n")
	b.WriteString("| 层级 | 通过 | 失败 |\n| --- | ---: | ---: |\n")
	b.WriteString(fmt.Sprintf("| 离线确定性（A1–A8、反事实、B1–B10） | %d | %d |\n\n",
		report.Summary.DeterministicPassed, report.Summary.DeterministicFailed))
	b.WriteString("离线确定性层使用真实 `engine.Harness`、临时 SQLite 与本地确定性模型路由；它只证明程序契约和固定反例，不替代真实模型语义结论。\n\n")

	b.WriteString("## 真实模型语义 -S 汇总\n\n")
	b.WriteString("| 层级 | 通过 | 失败 | 未测 |\n| --- | ---: | ---: | ---: |\n")
	b.WriteString(fmt.Sprintf("| 真实模型语义（B2-S、B3-S、B4-S、B7-S、CF-KNN-S、CF-OS-S） | %d | %d | %d |\n\n",
		report.Summary.SemanticPassed, report.Summary.SemanticFailed, report.Summary.SemanticUntested))
	if report.Mock {
		b.WriteString("真实模型语义层在 `--mock=true` 下严格标为未测，绝不伪造通过。\n\n")
	}

	b.WriteString("## 逐项交付证据表\n\n")
	b.WriteString("| ID | 类别 | 状态 | 入口 | 学生原话 | 实际反馈 | 写入结果 | 下一题/下一步 | 未覆盖/停止位置 | 耗时(ms) |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | ---: |\n")
	for _, item := range report.Items {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s | %s | %.3f |\n",
			tutorEvalMarkdownCell(item.ID), tutorEvalMarkdownCell(item.Category),
			tutorEvalMarkdownCell(item.Status), tutorEvalMarkdownCell(item.Entry),
			tutorEvalMarkdownCell(item.StudentInput), tutorEvalMarkdownCell(item.ActualFeedback),
			tutorEvalMarkdownCell(item.PersistedSummary), tutorEvalMarkdownCell(item.NextItemSummary),
			tutorEvalMarkdownCell(item.UncoveredNotes), item.LatencyMs)
	}
	b.WriteString("\n")
	if report.ExitCode == 0 {
		b.WriteString("结论：所有已测项通过；未测项不折算为通过。退出码 0。\n")
	} else {
		b.WriteString("结论：存在已测失败项。退出码 1。\n")
	}
	return b.String()
}

func tutorEvalMarkdownCell(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	value = strings.ReplaceAll(value, "\n", "<br>")
	value = strings.ReplaceAll(value, "|", `\|`)
	value = strings.TrimSpace(value)
	if value == "" {
		return "-"
	}
	return value
}

func appendTutorEvalNote(existing, note string) string {
	existing = strings.TrimSpace(existing)
	note = strings.TrimSpace(note)
	if existing == "" {
		return note
	}
	if note == "" || strings.Contains(existing, note) {
		return existing
	}
	return existing + "；" + note
}

// tutorEvalDeterministicProvider 是离线确定性 Provider，所有调用共用同一路由器。
type tutorEvalDeterministicProvider struct {
	name    string
	capture func(llm.Request)
}

func (p *tutorEvalDeterministicProvider) Name() string {
	if p != nil && strings.TrimSpace(p.name) != "" {
		return p.name
	}
	return "tutor-eval-deterministic"
}

func (p *tutorEvalDeterministicProvider) Capabilities() llm.Capabilities {
	return llm.Capabilities{Vision: true, Streaming: true, JSONMode: true}
}

func (p *tutorEvalDeterministicProvider) Chat(ctx context.Context, req llm.Request) (llm.Response, error) {
	if err := ctx.Err(); err != nil {
		return llm.Response{}, err
	}
	if p != nil && p.capture != nil {
		p.capture(req)
	}
	return llm.Response{
		Content: tutorEvalDeterministicReply(req), Model: p.Name(), FinishReason: "stop",
	}, nil
}

func (p *tutorEvalDeterministicProvider) StreamChat(
	ctx context.Context,
	req llm.Request,
	onChunk llm.StreamCallback,
) (llm.Response, error) {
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

func tutorEvalRequestText(req llm.Request) (systemText, allText, lastUser string) {
	var system, all strings.Builder
	for _, message := range req.Messages {
		text := message.TextContent()
		all.WriteString("\n")
		all.WriteString(text)
		if message.Role == llm.RoleSystem {
			system.WriteString("\n")
			system.WriteString(text)
		}
		if message.Role == llm.RoleUser {
			lastUser = text
		}
	}
	return system.String(), all.String(), lastUser
}

func tutorEvalJSON(v any) string {
	encoded, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

func tutorEvalShortCode(text string) string {
	sum := sha1.Sum([]byte(strings.TrimSpace(text)))
	return strings.ToUpper(hex.EncodeToString(sum[:3]))
}

func tutorEvalSourceTextForTitle(title string) string {
	return fmt.Sprintf("# 学习资料\n\n%s\n\n%s\n", title, strings.Repeat("用于私人老师分层验收的可靠短讲义内容。", 2))
}

func tutorEvalTempDBPath() (dir, dbPath string, err error) {
	dir, err = os.MkdirTemp("", "aporis-tutor-eval-*")
	if err != nil {
		return "", "", err
	}
	return dir, filepath.Join(dir, "tutor-eval.db"), nil
}

func tutorEvalNewHarness(
	provider llm.Provider,
	dbPath string,
	now func() time.Time,
	autoBuild bool,
	configure func(*engine.Config),
) (*engine.Harness, error) {
	cfg := engine.Config{
		DBPath: dbPath, Provider: provider, Now: now,
		AutoBuildTargets: &autoBuild,
	}
	if configure != nil {
		configure(&cfg)
	}
	return engine.NewHarness(cfg)
}

func tutorEvalImportSource(
	ctx context.Context,
	h *engine.Harness,
	name, text string,
) (engine.ImportOutcome, error) {
	return h.ImportBytes(ctx, name, []byte(text), ingest.Options{}, knowledge.ExtractOptions{})
}

func tutorEvalSourceID(out engine.ImportOutcome) string {
	if out.Extraction != nil {
		return out.Extraction.Source.ID
	}
	if out.Ingest != nil {
		return out.Ingest.Source.ID
	}
	return ""
}

func tutorEvalFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func tutorEvalAddTarget(
	h *engine.Harness,
	target memory.LearningTarget,
) (memory.LearningTarget, error) {
	if target.SourceID == "" {
		return memory.LearningTarget{}, errors.New("测试目标缺少 source_id")
	}
	if target.KPID == "" {
		kps, listErr := h.ListKnowledgePoints(memory.KPFilter{SourceID: target.SourceID})
		if listErr != nil {
			return memory.LearningTarget{}, listErr
		}
		if len(kps) > 0 {
			target.KPID = kps[0].ID
			if target.ChunkID == "" {
				target.ChunkID = kps[0].ChunkID
			}
		} else {
			kp, addErr := h.AddManualKnowledgePoint(
				target.SourceID, tutorEvalFirstNonEmpty(target.Subject, "综合"),
				tutorEvalFirstNonEmpty(target.Title, "tutor-eval 知识点"),
				tutorEvalFirstNonEmpty(target.ActionGoal, "用于分层验收的知识点"), "",
			)
			if addErr != nil {
				return memory.LearningTarget{}, addErr
			}
			target.KPID = kp.ID
			if target.ChunkID == "" {
				target.ChunkID = kp.ChunkID
			}
		}
	}
	if target.ExpansionState == "" {
		target.ExpansionState = memory.ExpansionExpanded
	}
	if target.Status == "" {
		target.Status = memory.TargetActive
	}
	if target.OriginTag == "" {
		target.OriginTag = memory.OriginTagExtracted
	}
	return h.AddManualTarget(target)
}

func tutorEvalManualSourceAndTarget(
	ctx context.Context,
	h *engine.Harness,
	title, actionGoal, sourceText string,
	original *memory.OriginalQuestionRef,
) (memory.LearningTarget, error) {
	out, err := tutorEvalImportSource(ctx, h, "tutor-eval.md", sourceText)
	if err != nil {
		return memory.LearningTarget{}, err
	}
	target := memory.LearningTarget{
		SourceID:         tutorEvalSourceID(out),
		Subject:          "综合",
		Title:            title,
		ActionGoal:       actionGoal,
		Conditions:       []string{},
		OriginalQuestion: original,
	}
	return tutorEvalAddTarget(h, target)
}

func tutorEvalParseSnapshotFromSystem(system string) (pedagogy.FrozenItemSnapshot, error) {
	jsonText, err := tutorEvalExtractJSONAfterMarker(system, "冻结题面与评分项：\n")
	if err != nil {
		return pedagogy.FrozenItemSnapshot{}, err
	}
	var snapshot pedagogy.FrozenItemSnapshot
	if err := json.Unmarshal([]byte(jsonText), &snapshot); err != nil {
		return snapshot, err
	}
	return snapshot, nil
}

func tutorEvalExtractJSONAfterMarker(text, marker string) (string, error) {
	index := strings.Index(text, marker)
	if index < 0 {
		return "", errors.New("提示缺少冻结题面标记")
	}
	rest := text[index+len(marker):]
	start := strings.IndexByte(rest, '{')
	if start < 0 {
		return "", errors.New("提示缺少冻结题面 JSON")
	}
	depth := 0
	inString := false
	escaped := false
	end := -1
	for i := start; i < len(rest); i++ {
		ch := rest[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				end = i + 1
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 {
		return "", errors.New("冻结题面 JSON 未闭合")
	}
	return rest[start:end], nil
}

func tutorEvalNormalize(text string) string {
	lower := strings.ToLower(strings.TrimSpace(text))
	var b strings.Builder
	for _, r := range lower {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r >= 0x4e00 && r <= 0x9fff {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func tutorEvalContainsAll(text string, values ...string) bool {
	normalized := tutorEvalNormalize(text)
	for _, value := range values {
		needle := tutorEvalNormalize(value)
		if needle != "" && !strings.Contains(normalized, needle) {
			return false
		}
	}
	return true
}

func tutorEvalContainsAny(text string, values ...string) bool {
	normalized := tutorEvalNormalize(text)
	for _, value := range values {
		needle := tutorEvalNormalize(value)
		if needle != "" && strings.Contains(normalized, needle) {
			return true
		}
	}
	return false
}

func tutorEvalValidDiagnosticProbeQuestion(question string) bool {
	if strings.TrimSpace(question) == "" {
		return false
	}
	actualAction := tutorEvalContainsAny(question,
		"你刚才", "你刚刚", "你当时", "你实际", "你具体",
		"你怎么", "你是怎么", "你是如何",
		"你算了", "你选了", "你判断", "你作答", "你采用", "你使用",
	)
	// 抽象概念定义题或二选一题不算诊断探针，除非明确在问学生刚才实际怎么做的。
	if tutorEvalContainsAny(question, "什么是", "定义", "概念", "含义", "是指") && !actualAction {
		return false
	}
	if tutorEvalContainsAny(question, "还是") && !actualAction {
		return false
	}
	if tutorEvalContainsAny(question,
		"你刚才", "你刚刚", "你当时", "你实际", "你具体",
		"你怎么", "你是怎么", "你是如何",
		"你算了", "你选了", "你觉得", "你认为",
		"你判断", "你作答", "你采用", "你使用",
		"你的思路", "你的步骤", "你的依据", "你的理由",
	) {
		return true
	}
	if tutorEvalContainsAny(question, "依据", "理由") {
		return true
	}
	return tutorEvalContainsAny(question, "请说明", "请回顾", "请复述", "请说说", "能说说", "请描述") &&
		tutorEvalContainsAny(question, "刚才", "刚刚", "作答", "判断", "思考", "思路", "步骤", "过程")
}

func tutorEvalCounterfactualNegated(description string, negations []string) bool {
	normalized := tutorEvalNormalize(description)
	for _, negation := range negations {
		if needle := tutorEvalNormalize(negation); needle != "" && strings.Contains(normalized, needle) {
			return true
		}
	}
	return false
}

func tutorEvalCounterfactualMatches(description string, alternatives, negations []string) bool {
	if tutorEvalNormalize(description) == "" || tutorEvalCounterfactualNegated(description, negations) {
		return false
	}
	return tutorEvalContainsAny(description, alternatives...)
}

func tutorEvalOSRunHypothesisMatches(description string) bool {
	normalized := tutorEvalNormalize(description)
	if normalized == "" || tutorEvalCounterfactualNegated(description, []string{
		"不是忽略调度", "并非忽略调度", "没有忽略调度",
		"不是就绪当运行", "并非就绪当运行", "不是误把就绪当运行", "并非误把就绪当运行",
		"不是混淆就绪", "并非混淆就绪", "不是运行条件", "并非运行条件",
	}) {
		return false
	}
	if tutorEvalContainsAny(description,
		"运行条件",
		"误把就绪当运行", "把就绪当运行", "就绪当运行", "就绪误认为运行", "就绪误判为运行",
		"误把就绪态当运行", "把就绪态当运行", "就绪态当运行", "就绪态误认为运行", "就绪态误判为运行",
		"误把就绪态当运行态", "把就绪态当运行态", "就绪态误认为运行态", "就绪态误判为运行态",
		"就绪就是运行", "就绪态就是运行态", "就绪等于运行", "就绪态等于运行态",
		"混淆就绪与运行", "混淆就绪和运行", "混淆了就绪与运行", "混淆了就绪和运行",
		"混淆就绪态与运行态", "混淆就绪态和运行态", "混淆了就绪态与运行态", "混淆了就绪态和运行态",
		"把就绪态与运行态混淆", "把就绪态和运行态混淆", "把就绪与运行混淆",
		"把可运行当运行", "可运行当运行", "可运行误认为运行", "可运行误判为运行",
		"混淆可运行与运行", "混淆可运行和运行",
		"忽略调度", "忽略了调度", "忽略调度器", "忽略了调度器",
		"未考虑调度", "没有考虑调度", "未等待调度", "没有等待调度",
		"无需调度", "不需要调度", "调度器尚未选中", "未被调度器选中", "没被调度器选中",
		"完成即可运行", "完成就可以运行", "完成就能运行", "一完成就进入运行", "完成就进入运行",
		"I/O 完成即可运行", "I/O完成即可运行", "IO完成即可运行",
		"I/O完成就可以运行", "IO完成就可以运行",
	) {
		return true
	}
	confused := tutorEvalContainsAny(description,
		"混淆", "误把", "误将", "误认为", "误判", "误等同", "等同于", "当成", "当作", "以为",
	)
	readiness := tutorEvalContainsAny(description, "就绪", "可运行", "可以运行")
	running := strings.Contains(normalized, "正在运行") ||
		strings.Contains(normalized, "运行态") ||
		strings.Contains(normalized, "与运行") ||
		strings.Contains(normalized, "和运行")
	return confused && readiness && running && !strings.Contains(normalized, "阻塞")
}

type tutorEvalGeneratedCheck struct {
	Seq      int                      `json:"seq"`
	Ask      string                   `json:"ask"`
	Expected string                   `json:"expected"`
	Weight   float64                  `json:"weight"`
	MustHit  bool                     `json:"must_hit"`
	TargetID string                   `json:"target_id,omitempty"`
	Declared *guardrail.DeclaredField `json:"declared,omitempty"`
}

type tutorEvalGeneratedPayload struct {
	Question                string                         `json:"question"`
	QuestionType            string                         `json:"question_type"`
	PublicRequirements      string                         `json:"public_requirements"`
	CheckItems              []tutorEvalGeneratedCheck      `json:"check_items"`
	MaxScore                float64                        `json:"max_score"`
	ItemOrigin              memory.ItemOrigin              `json:"item_origin"`
	SourceCitation          string                         `json:"source_citation"`
	OriginalLocator         string                         `json:"original_locator"`
	OriginalQuestionNo      string                         `json:"original_question_no"`
	PracticeAssumptions     string                         `json:"practice_assumptions"`
	ExpectedSolution        string                         `json:"expected_solution"`
	DeclaredFields          []guardrail.DeclaredField      `json:"declared_fields"`
	TaskType                memory.TaskType                `json:"task_type"`
	DiscriminativeIntent    *pedagogy.DiscriminativeIntent `json:"discriminative_intent"`
	DiagnosticProbeQuestion string                         `json:"diagnostic_probe_question"`
}

type tutorEvalGradingItem struct {
	Seq           int     `json:"seq"`
	Status        string  `json:"status"`
	RevisionOp    string  `json:"revision_op"`
	Hit           bool    `json:"hit"`
	Credit        float64 `json:"credit"`
	NotAsked      bool    `json:"not_asked"`
	Evidence      string  `json:"evidence"`
	Quote         string  `json:"quote"`
	UnclearPrompt string  `json:"unclear_prompt,omitempty"`
}

type tutorEvalGradingPayload struct {
	Items             []tutorEvalGradingItem          `json:"items"`
	Feedback          string                          `json:"feedback"`
	IsGuessUnverified bool                            `json:"is_guess_unverified"`
	ErrorHypothesis   *guardrail.ErrorHypothesisDraft `json:"error_hypothesis,omitempty"`
}

// tutorEvalDeterministicReply 是离线 Provider 与真实模式本地测试服务器共用的确定性路由器。
func tutorEvalDeterministicReply(req llm.Request) string {
	system, all, lastUser := tutorEvalRequestText(req)
	switch {
	case strings.Contains(system, "冻结评分语义裁判"):
		return tutorEvalGradingReply(system, lastUser)
	case strings.Contains(system, "独立复核者"):
		return tutorEvalAppealReply(system, all)
	case strings.Contains(system, "独立解题者"):
		return tutorEvalBlindSolveReply(lastUser)
	case strings.Contains(system, "课程资料学习目标设计器"):
		return tutorEvalTargetDesignerReply(all)
	case strings.Contains(system, "知识抽取助手"):
		return `{"subject":"综合","knowledge_points":[{"title":"分层验收资料","summary":"依据可靠短讲义完成目标学习与作答。","chunk_seq":1,"source_locator":"L1","rubric":[{"criterion":"说明资料中的核心规则","weight":1.0,"must_hit":true}]}],"quickref_cards":[]}`
	case strings.Contains(system, "严谨的出题老师"):
		return tutorEvalGenerationReply(all)
	case strings.Contains(system, "can_do") && strings.Contains(system, "example"):
		return tutorEvalExplainReply(all)
	case strings.Contains(system, "连续追问"):
		return tutorEvalFollowUpReply(all, lastUser)
	default:
		return tutorEvalFollowUpReply(all, lastUser)
	}
}

func tutorEvalExplainReply(all string) string {
	if tutorEvalContainsAny(all, "K 近邻", "KNN", "邻居") {
		return tutorEvalJSON(map[string]any{
			"can_do":      "能先按距离选出最近的 K 个邻居，再按等权投票判断类别。",
			"explanation": "等权 K 近邻只看距离最近的 K 个邻居，每个邻居一票；得票最多且唯一的类别是结果。资料没有规定平票处理方式，遇到平票时需要额外规则。",
			"example":     "另一组数据从近到远为蓝、蓝、黄、黄、绿，取 K = 2 时只看前两个，蓝色两票，所以预测蓝色。",
		})
	}
	if tutorEvalContainsAny(all, "进程", "调度器", "就绪态") {
		return tutorEvalJSON(map[string]any{
			"can_do":      "能区分等待事件、等待调度和实际占用 CPU。",
			"explanation": "I/O 完成后进程只是具备运行条件；只有调度器选中它并分配 CPU，才进入运行态，否则处于就绪态。",
			"example":     "另一例中，P 正在打印数据，打印完成但调度器尚未选中它，此时 P 属于就绪态。",
		})
	}
	return tutorEvalJSON(map[string]any{
		"can_do":      "能说明目标的关键条件并完成对应判断。",
		"explanation": "先提取资料中的条件，再按条件逐步判断，最后检查结论是否满足公开要求。",
		"example":     "用一个与资料原题不同的小例子演示同样的判断步骤。",
	})
}

func tutorEvalFollowUpReply(all, lastUser string) string {
	question := lastUser
	if index := strings.LastIndex(lastUser, "学生追问（必须完整阅读）："); index >= 0 {
		question = strings.TrimSpace(lastUser[index+len("学生追问（必须完整阅读）："):])
	}
	if tutorEvalContainsAny(question, "今天天气", "午饭", "电影") {
		return "[偏题提示] 这个问题与当前资料和当前题目无关，不应当作当前题的相关帮助。"
	}
	if tutorEvalContainsAny(all, "核实等级: body_verified") &&
		tutorEvalContainsAll(all, "Rows = 47", "Columns = 209") {
		switch {
		case tutorEvalContainsAny(question, "209 行", "209行"):
			return "不是。209 不是行数；正文表格明确绑定 Rows = 47、Columns = 209，核实等级为 body_verified。你把列数当成了行数。"
		case tutorEvalContainsAny(question, "列"):
			return "列数是 209，正文表格明确绑定 Columns = 209，核实等级为 body_verified。"
		default:
			return "正文表格绑定为 Rows = 47、Columns = 209，核实等级为 body_verified。"
		}
	}
	if strings.Contains(all, "[联网核实]") {
		return "当前没有取得可核实的网页正文，不能标为已核实；检索标题、摘要或链接不能替代正文证据。"
	}
	if tutorEvalContainsAny(question, "K 取 4", "K取4", "取四个", "取 4") {
		return "K 取 4 时，就取距离最近的 4 个邻居，每个邻居一票，得票最多且唯一的类别为结果；范围从三个变成四个，但仍按等权投票。"
	}
	if tutorEvalContainsAny(question, "一样多", "平票", "票数相同") {
		return "这份讲义只规定得票最多且唯一的类别为结果，没有规定平票处理方式；遇到一样多时需要先补充明确的平票规则。"
	}
	if tutorEvalContainsAny(question, "哪几票有效", "投票范围", "圈出") {
		return "先圈出距离最近的 K 个邻居。K = 3 时只看前三个，后面的两个不参与投票；再数前三个里各类别的票数。"
	}
	return "先回到原文确认规则和条件，再按当前问题逐步判断；不要补充资料没有规定的规则。"
}

func tutorEvalAppealReply(system, all string) string {
	snapshot, err := tutorEvalParseSnapshotFromSystem(system)
	if err != nil {
		jsonText, extractErr := tutorEvalExtractJSONAfterMarker(system, "冻结题目与评分键：")
		if extractErr == nil {
			err = json.Unmarshal([]byte(jsonText), &snapshot)
		} else {
			err = extractErr
		}
	}
	if err != nil {
		return `{"decision":"upheld","rationale":"未发现足够改判依据","items":[]}`
	}
	items := make([]tutorEvalGradingItem, 0, len(snapshot.CheckItems))
	decision := "upheld"
	if tutorEvalContainsAny(all, "应当改判", "遗漏了正确回答") {
		decision = "overturned"
	}
	for _, check := range snapshot.CheckItems {
		hit := decision == "overturned"
		credit := 0.0
		status := "miss"
		if hit {
			credit = 1
			status = "hit"
		}
		items = append(items, tutorEvalGradingItem{
			Seq: check.Seq, Status: status, RevisionOp: "replace", Hit: hit,
			Credit: credit, Evidence: "独立复核", Quote: "",
		})
	}
	return tutorEvalJSON(map[string]any{
		"decision": decision, "rationale": "独立复核完成", "items": items,
	})
}

func tutorEvalGradingReply(system, answer string) string {
	snapshot, err := tutorEvalParseSnapshotFromSystem(system)
	if err != nil {
		return tutorEvalJSON(tutorEvalGradingPayload{
			Items: []tutorEvalGradingItem{}, Feedback: "无法读取冻结评分项",
		})
	}
	if len(snapshot.CheckItems) == 3 && tutorEvalLooksLikeB23Snapshot(snapshot) {
		return tutorEvalB23GradingReply(snapshot, system, answer)
	}
	if len(snapshot.CheckItems) == 1 && tutorEvalLooksLikeKNNOriginal(snapshot) {
		return tutorEvalKNNOriginalGradingReply(snapshot, answer)
	}
	if len(snapshot.CheckItems) == 1 && tutorEvalLooksLikeOSOriginal(snapshot) {
		return tutorEvalOSOriginalGradingReply(snapshot, answer)
	}
	return tutorEvalGenericGradingReply(snapshot, answer)
}

func tutorEvalLooksLikeB23Snapshot(snapshot pedagogy.FrozenItemSnapshot) bool {
	joined := snapshot.Question
	for _, item := range snapshot.CheckItems {
		joined += " " + item.Ask + " " + item.Expected
	}
	return tutorEvalContainsAll(joined, "特征", "类别", "分类任务")
}

func tutorEvalB23CheckIndex(snapshot pedagogy.FrozenItemSnapshot, values ...string) int {
	for index, item := range snapshot.CheckItems {
		if tutorEvalContainsAny(item.Ask+" "+item.Expected, values...) {
			return index
		}
	}
	return -1
}

func tutorEvalLooksLikeKNNOriginal(snapshot pedagogy.FrozenItemSnapshot) bool {
	return len(snapshot.CheckItems) == 1 &&
		tutorEvalContainsAny(snapshot.Question, "红、绿、绿、红、红", "按从近到远", "预测颜色") &&
		tutorEvalContainsAny(snapshot.CheckItems[0].Expected, "红", "绿", "蓝", "黄")
}

func tutorEvalLooksLikeOSOriginal(snapshot pedagogy.FrozenItemSnapshot) bool {
	return len(snapshot.CheckItems) == 1 &&
		tutorEvalContainsAny(snapshot.Question, "I/O", "I／O", "调度器") &&
		tutorEvalContainsAny(snapshot.CheckItems[0].Expected, "就绪", "运行", "阻塞")
}

func tutorEvalKNNOriginalGradingReply(snapshot pedagogy.FrozenItemSnapshot, answer string) string {
	expected := strings.TrimSpace(snapshot.CheckItems[0].Expected)
	normalizedAnswer := tutorEvalNormalize(answer)
	hit := strings.HasPrefix(normalizedAnswer, tutorEvalNormalize(expected))
	guess := tutorEvalContainsAny(answer, "猜", "蒙")
	payload := tutorEvalGradingPayload{IsGuessUnverified: guess && hit}
	status := "miss"
	credit := 0.0
	if hit {
		status, credit = "hit", 1
	}
	payload.Items = []tutorEvalGradingItem{{
		Seq: snapshot.CheckItems[0].Seq, Status: status, RevisionOp: "replace",
		Hit: hit, Credit: credit, Evidence: "按回答开头给出的预测类别判断", Quote: answer,
	}}
	if !hit {
		payload.ErrorHypothesis = &guardrail.ErrorHypothesisDraft{StudentQuote: answer}
		switch {
		case tutorEvalContainsAny(answer, "最近"):
			payload.ErrorHypothesis.Description = "只看最近一个邻居，没有按 K 取最近的三个邻居"
		case tutorEvalContainsAny(answer, "三红两绿", "一共", "全部", "五个"):
			payload.ErrorHypothesis.Description = "把全部五个邻居都计入投票，而不是只看最近的 K 个"
		default:
			payload.ErrorHypothesis.Unknown = true
		}
	}
	if hit {
		payload.Feedback = "预测类别正确。"
	} else {
		payload.Feedback = "预测类别不正确；先确定参与投票的邻居范围，再统计票数。"
	}
	return tutorEvalJSON(payload)
}

func tutorEvalOSOriginalGradingReply(snapshot pedagogy.FrozenItemSnapshot, answer string) string {
	expected := snapshot.CheckItems[0].Expected
	hit := tutorEvalContainsAny(answer, expected)
	payload := tutorEvalGradingPayload{}
	status := "miss"
	credit := 0.0
	if hit {
		status, credit = "hit", 1
	}
	payload.Items = []tutorEvalGradingItem{{
		Seq: snapshot.CheckItems[0].Seq, Status: status, RevisionOp: "replace",
		Hit: hit, Credit: credit, Evidence: "按进程状态规则判断", Quote: answer,
	}}
	if !hit {
		payload.ErrorHypothesis = &guardrail.ErrorHypothesisDraft{StudentQuote: answer}
		switch {
		case tutorEvalContainsAny(answer, "运行态") && tutorEvalContainsAny(answer, "I/O 完成", "IO 完成"):
			payload.ErrorHypothesis.Description = "混淆具备运行条件与实际获得 CPU"
		case tutorEvalContainsAny(answer, "阻塞态") && tutorEvalContainsAny(answer, "CPU"):
			payload.ErrorHypothesis.Description = "误把就绪当阻塞，混淆等待 I/O 与等待调度"
		default:
			payload.ErrorHypothesis.Unknown = true
		}
		payload.Feedback = "状态判断不正确；要区分等待事件、等待调度和实际占用 CPU。"
	} else {
		payload.Feedback = "状态判断正确。"
	}
	return tutorEvalJSON(payload)
}

func tutorEvalGenericGradingReply(snapshot pedagogy.FrozenItemSnapshot, answer string) string {
	payload := tutorEvalGradingPayload{}
	allHit := len(snapshot.CheckItems) > 0
	hitCount := 0
	for _, check := range snapshot.CheckItems {
		hit := tutorEvalAnswerMatchesCheck(answer, check)
		if hit {
			hitCount++
		} else {
			allHit = false
		}
		status := "miss"
		credit := 0.0
		if hit {
			status, credit = "hit", 1
		}
		payload.Items = append(payload.Items, tutorEvalGradingItem{
			Seq: check.Seq, Status: status, RevisionOp: "replace", Hit: hit,
			Credit: credit, Evidence: "按冻结评分项逐项核对", Quote: answer,
		})
	}
	if allHit && tutorEvalContainsAny(answer, "猜", "蒙") {
		payload.IsGuessUnverified = true
	}
	if allHit {
		payload.Feedback = fmt.Sprintf("全部 %d 个冻结评分项均命中。", len(snapshot.CheckItems))
	} else {
		payload.Feedback = fmt.Sprintf("命中 %d/%d 个冻结评分项，请补足未命中的要点。",
			hitCount, len(snapshot.CheckItems))
		payload.ErrorHypothesis = &guardrail.ErrorHypothesisDraft{
			Description: "尚未完整掌握当前目标的关键判断", StudentQuote: answer,
		}
	}
	return tutorEvalJSON(payload)
}

func tutorEvalAnswerMatchesCheck(answer string, check pedagogy.FrozenCheckItem) bool {
	expected := strings.TrimSpace(check.Expected)
	if expected == "" {
		return false
	}
	if tutorEvalContainsAny(answer, expected) {
		return true
	}
	if check.Declared != nil {
		if checked, matched, _ := guardrail.CheckDeclaredFieldMatch(*check.Declared, answer); checked {
			return matched
		}
	}
	number, ok := tutorEvalFirstNumber(expected)
	if ok {
		answerNumber, answerOK := tutorEvalFirstNumber(answer)
		if answerOK {
			return guardrail.MatchExactNumber(fmt.Sprintf("%v", answerNumber), number)
		}
	}
	return false
}

func tutorEvalFirstNumber(text string) (float64, bool) {
	re := regexp.MustCompile(`[+\-−]?\d+(?:\.\d+)?`)
	match := re.FindString(text)
	if match == "" {
		return 0, false
	}
	match = strings.ReplaceAll(match, "−", "-")
	var value float64
	if _, err := fmt.Sscanf(match, "%f", &value); err != nil {
		return 0, false
	}
	return value, true
}

func tutorEvalB23GradingReply(
	snapshot pedagogy.FrozenItemSnapshot,
	system, answer string,
) string {
	prior := tutorEvalPriorAnswer(system)
	payload := tutorEvalGradingPayload{}
	omitSeq2 := strings.Contains(answer, "[mock:omit-seq-2]")
	notAskedSeq2 := strings.Contains(answer, "[mock:not-asked-2]")
	wrongQuote := strings.Contains(answer, "[mock:wrong-quote]")
	unclear := tutorEvalContainsAny(answer, "改成 3", "改成3") &&
		!tutorEvalContainsAny(answer, "特征", "类别", "分类任务")
	for _, check := range snapshot.CheckItems {
		if omitSeq2 && check.Seq == 2 {
			continue
		}
		priorHit := tutorEvalAnswerMatchesCheck(prior, check)
		currentHit := tutorEvalAnswerMatchesCheck(answer, check)
		op := "replace"
		hit := false
		status := "miss"
		credit := 0.0
		quote := answer
		unclearPrompt := ""

		switch {
		case notAskedSeq2 && check.Seq == 2:
			status = "not_asked"
			op = "replace"
		case wrongQuote && check.Seq == 1:
			hit = true
			status = "hit"
			credit = 1
			quote = "12 个特征"
		case unclear && check.Seq == 1:
			op = "unclear"
			unclearPrompt = "你想改特征数、类别数还是任务性质？"
			if priorHit {
				hit = true
				status = "hit"
				credit = 1
				quote = prior
			}
		case unclear && check.Seq > 1:
			op = "keep"
			hit = priorHit
			status = tutorEvalStatusFromHit(hit)
			if hit {
				credit = 1
			}
			quote = prior
		case tutorEvalContainsAny(answer, "收回") && check.Seq == 2:
			op = "withdraw"
			hit = false
			status = "withdrawn"
		case tutorEvalContainsAny(answer, "收回") && check.Seq != 2:
			op = "keep"
			hit = priorHit
			status = tutorEvalStatusFromHit(hit)
			if hit {
				credit = 1
			}
			quote = prior
		case tutorEvalContainsAny(answer, "改回 13", "改回13") && check.Seq == 1:
			op = "replace"
			hit = true
			status = "hit"
			credit = 1
		case tutorEvalContainsAny(answer, "改回 13", "改回13") && check.Seq != 1:
			op = "keep"
			hit = priorHit
			status = tutorEvalStatusFromHit(hit)
			if hit {
				credit = 1
			}
			quote = prior
		case tutorEvalContainsAny(answer, "不对") && tutorEvalContainsAny(answer, "12"):
			op = "replace"
			if check.Seq == 1 {
				hit = false
				status = "miss"
			} else if currentHit {
				hit = true
				status = "hit"
				credit = 1
			} else {
				op = "keep"
				hit = priorHit
				status = tutorEvalStatusFromHit(hit)
				if hit {
					credit = 1
				}
				quote = prior
			}
		case currentHit:
			op = "replace"
			hit = true
			status = "hit"
			credit = 1
		case priorHit && tutorEvalCurrentModifiesCheck(answer, check):
			op = "replace"
			hit = false
			status = "miss"
		case priorHit:
			op = "keep"
			hit = true
			status = "hit"
			credit = 1
			quote = prior
		}
		payload.Items = append(payload.Items, tutorEvalGradingItem{
			Seq: check.Seq, Status: status, RevisionOp: op, Hit: hit, Credit: credit,
			Evidence: "按完整原话与上一有效主张合并", Quote: quote, UnclearPrompt: unclearPrompt,
		})
	}
	if unclear {
		payload.Feedback = "你想改哪一项？请明确说出特征数、类别数或任务性质。"
	} else {
		payload.Feedback = "已按最后有效主张逐项合并，未修改或撤回的项保持不变。"
	}
	return tutorEvalJSON(payload)
}

func tutorEvalCurrentModifiesCheck(answer string, check pedagogy.FrozenCheckItem) bool {
	ask := check.Ask
	if tutorEvalContainsAny(ask, "特征") {
		return tutorEvalContainsAny(answer, "12 个特征", "12个特征", "12 项", "12项", "改成 12", "改成12")
	}
	if tutorEvalContainsAny(ask, "类别") {
		return tutorEvalContainsAny(answer, "收回", "记不清")
	}
	return false
}

func tutorEvalStatusFromHit(hit bool) string {
	if hit {
		return "hit"
	}
	return "miss"
}

func tutorEvalPriorAnswer(system string) string {
	const marker = "用于 keep 的上一有效作答"
	index := strings.LastIndex(system, marker)
	if index < 0 {
		return ""
	}
	rest := system[index+len(marker):]
	if colon := strings.Index(rest, "：\n"); colon >= 0 {
		rest = rest[colon+len("：\n"):]
	} else if newline := strings.IndexByte(rest, '\n'); newline >= 0 {
		rest = rest[newline+1:]
	}
	if end := strings.Index(rest, "\n\n"); end >= 0 {
		rest = rest[:end]
	}
	return strings.TrimSpace(rest)
}

func tutorEvalGenerationReply(all string) string {
	switch {
	case strings.Contains(all, "B4D坏题"):
		return tutorEvalJSON(tutorEvalGeneratedPayload{
			Question:           "请选择答案 ___，并标注原文出处。",
			QuestionType:       "recall",
			PublicRequirements: "作答要求：直接选择",
			CheckItems: []tutorEvalGeneratedCheck{{
				Seq: 1, Ask: "答案是16", Expected: "16", Weight: 1, MustHit: true,
			}},
			MaxScore: 1, ItemOrigin: memory.OriginAINew, TaskType: memory.TaskRecall,
		})
	case strings.Contains(all, "B9坏题"):
		return tutorEvalJSON(tutorEvalGeneratedPayload{
			Question:           "门禁失败题：请给出无法计分的最终结论。",
			QuestionType:       "concept",
			PublicRequirements: "直接作答",
			CheckItems: []tutorEvalGeneratedCheck{{
				Seq: 1, Ask: "结论", Expected: "", Weight: 1, MustHit: true,
			}},
			MaxScore: 1, ItemOrigin: memory.OriginAINew, TaskType: memory.TaskApply,
		})
	case strings.Contains(all, "B4D"):
		declared := &guardrail.DeclaredField{
			Object: "图册", Field: "可外借图册", Value: "16",
		}
		return tutorEvalJSON(tutorEvalGeneratedPayload{
			Question:           "收藏图册 73 册。可外借的图册有 16 册。可外借的图册有多少册？",
			QuestionType:       "calculation",
			PublicRequirements: "只回答可外借图册的数量",
			CheckItems: []tutorEvalGeneratedCheck{{
				Seq: 1, Ask: "可外借的图册数量", Expected: "16", Weight: 1,
				MustHit: true, Declared: declared,
			}},
			MaxScore: 1, ItemOrigin: memory.OriginAINew,
			ExpectedSolution: "16", DeclaredFields: []guardrail.DeclaredField{*declared},
			TaskType: memory.TaskApply,
		})
	case strings.Contains(all, "B4S-1"):
		declared := &guardrail.DeclaredField{Object: "图册", Field: "可外借图册", Value: "16", Unit: "册"}
		return tutorEvalJSON(tutorEvalGeneratedPayload{
			Question:           "收藏图册 73 册。可外借的图册有 16 册。可外借的图册有多少册？",
			QuestionType:       "calculation",
			PublicRequirements: "只回答可外借图册的数量",
			CheckItems: []tutorEvalGeneratedCheck{{
				Seq: 1, Ask: "可外借的图册数量", Expected: "16 册", Weight: 1,
				MustHit: true, Declared: declared,
			}},
			MaxScore: 1, ItemOrigin: memory.OriginAINew, ExpectedSolution: "16 册",
			TaskType: memory.TaskApply,
		})
	case strings.Contains(all, "B4S-2"):
		declared := &guardrail.DeclaredField{Object: "图册", Field: "可外借图册", Value: "16", Unit: "册"}
		return tutorEvalJSON(tutorEvalGeneratedPayload{
			Question:           "共有 73 册图册，其中 16 册图册可外借。可外借的图册有多少册？",
			QuestionType:       "calculation",
			PublicRequirements: "只回答可外借图册的数量",
			CheckItems: []tutorEvalGeneratedCheck{{
				Seq: 1, Ask: "可外借的图册数量", Expected: "16 册", Weight: 1,
				MustHit: true, Declared: declared,
			}},
			MaxScore: 1, ItemOrigin: memory.OriginAINew, ExpectedSolution: "16 册",
			TaskType: memory.TaskApply,
		})
	case strings.Contains(all, "B2B3"):
		return tutorEvalJSON(tutorEvalGeneratedPayload{
			Question:           "请根据资料说明：特征数、类别数和任务性质分别是什么？",
			QuestionType:       "recall",
			PublicRequirements: "分别给出特征数、类别数和任务性质",
			CheckItems: []tutorEvalGeneratedCheck{
				{
					Seq: 1, Ask: "特征数", Expected: "13 个特征", Weight: 1, MustHit: true,
					Declared: &guardrail.DeclaredField{Object: "数据", Field: "特征数", Value: "13"},
				},
				{
					Seq: 2, Ask: "类别数", Expected: "3 类", Weight: 1, MustHit: true,
					Declared: &guardrail.DeclaredField{Object: "数据", Field: "类别数", Value: "3"},
				},
				{Seq: 3, Ask: "任务性质", Expected: "分类任务", Weight: 1, MustHit: true},
			},
			MaxScore: 3, ItemOrigin: memory.OriginAINew,
			ExpectedSolution: "13 个特征；3 类；分类任务", TaskType: memory.TaskRecall,
		})
	case strings.Contains(all, "CF-OS") || tutorEvalContainsAny(all, "进程状态", "调度器", "就绪态"):
		return tutorEvalOSGenerationReply(all)
	case strings.Contains(all, "CF-KNN") || tutorEvalContainsAny(all, "K 近邻", "KNN", "邻居"):
		return tutorEvalKNNGenerationReply(all)
	default:
		return tutorEvalGenericGenerationReply(all)
	}
}

func tutorEvalKNNGenerationReply(all string) string {
	title := tutorEvalPromptField(all, "学习目标：")
	hypothesis := tutorEvalPromptField(all, "已记录的错因假设：")
	status := tutorEvalPromptField(all, "状态：")
	changeKind := tutorEvalPromptField(all, "要求的变化类型：")
	if strings.Contains(all, "CF-KNN") {
		if strings.TrimSpace(status) == "unknown" || strings.TrimSpace(hypothesis) == "" {
			probe := "你刚才采用了什么步骤？请说明如何确定参与投票的邻居。"
			return tutorEvalJSON(tutorEvalGeneratedPayload{
				Question: probe, QuestionType: "concept",
				PublicRequirements: "说明确定投票范围的步骤",
				CheckItems: []tutorEvalGeneratedCheck{
					{Seq: 1, Ask: "说明投票范围", Expected: "只看前三个", Weight: 1, MustHit: true},
				},
				MaxScore: 1, ItemOrigin: memory.OriginAINew,
				DiagnosticProbeQuestion: probe, TaskType: memory.TaskExplain,
				DiscriminativeIntent: &pedagogy.DiscriminativeIntent{
					PreservedSkill: "按 K 选取最近的邻居并等权投票", ChangedCondition: "diagnostic_probe",
					CorrectPrediction: "只看前三个", OldErrorPrediction: "原因未知，先确认步骤",
					ObservableDiff: "先问学生如何确定投票范围", ChangeKind: "discrimination",
				},
			})
		}
		sequence, correct, old := "红、绿、绿、绿、红", "绿", "红"
		observable := "只看最近一个会把红当成结果；正确规则取前三个后得到绿。"
		if tutorEvalContainsAny(hypothesis, "全部", "五", "五个") {
			sequence, correct, old = "绿、红、绿、红、红", "绿", "红"
			observable = "把五个全算进去会得到红；只取前三个会得到绿。"
		}
		return tutorEvalKNNVariantPayload(sequence, correct, old, observable, "区分只看最近一个与正确范围")
	}
	sequence, correct, old := "黄、蓝、黄、蓝、蓝", "黄", "蓝"
	observable := "只看前三个得到黄，把五个全算会得到蓝。"
	changed := "更换一组前三票与全体票结论相反的数据"
	switch {
	case hypothesis != "" && changeKind == "transfer":
		sequence, correct, old = "蓝、绿、蓝、绿、绿", "蓝", "绿"
		observable = "只看前三个得到蓝，把五个全算会得到绿。"
		changed = "在无帮助复测中更换数据并保留同一投票范围能力"
	case hypothesis != "":
		sequence, correct, old = "绿、红、绿、红、红", "绿", "红"
		observable = "只看前三个得到绿，把五个全算会得到红。"
		changed = "针对全部五个都计入投票的旧错法改变数据"
	}
	_ = title
	return tutorEvalKNNVariantPayload(sequence, correct, old, observable, changed)
}

func tutorEvalKNNVariantPayload(
	sequence, correct, old, observable, changed string,
) string {
	question := fmt.Sprintf("按从近到远为%s。取 K = 3，预测颜色，并说明哪些邻居参与投票。", sequence)
	return tutorEvalJSON(tutorEvalGeneratedPayload{
		Question:           question,
		QuestionType:       "calculation",
		PublicRequirements: "给出预测颜色并说明参与投票的邻居范围",
		CheckItems: []tutorEvalGeneratedCheck{
			{Seq: 1, Ask: "预测类别", Expected: correct, Weight: 1, MustHit: true},
			{Seq: 2, Ask: "说明参与投票的邻居", Expected: "只看前三个", Weight: 1, MustHit: true},
		},
		MaxScore: 2, ItemOrigin: memory.OriginAIVariant,
		ExpectedSolution: correct + "；只看前三个",
		TaskType:         memory.TaskTransfer,
		DiscriminativeIntent: &pedagogy.DiscriminativeIntent{
			PreservedSkill: "按 K 取最近的邻居并等权投票", ChangedCondition: changed,
			CorrectPrediction: correct, OldErrorPrediction: old,
			ObservableDiff: observable, ChangeKind: "discrimination",
		},
	})
}

func tutorEvalOSGenerationReply(all string) string {
	hypothesis := tutorEvalPromptField(all, "已记录的错因假设：")
	status := tutorEvalPromptField(all, "状态：")
	if strings.TrimSpace(status) == "unknown" || strings.TrimSpace(hypothesis) == "" {
		probe := "你刚才判断时，觉得从等待 I/O 到真正执行，中间还需要发生什么？"
		return tutorEvalJSON(tutorEvalGeneratedPayload{
			Question: probe, QuestionType: "concept",
			PublicRequirements: "说明从等待 I/O 到执行之间的关键步骤",
			CheckItems: []tutorEvalGeneratedCheck{
				{Seq: 1, Ask: "说明中间步骤", Expected: "调度器选中", Weight: 1, MustHit: true},
			},
			MaxScore: 1, ItemOrigin: memory.OriginAINew,
			DiagnosticProbeQuestion: probe, TaskType: memory.TaskExplain,
			DiscriminativeIntent: &pedagogy.DiscriminativeIntent{
				PreservedSkill: "区分等待 I/O、等待调度和实际运行", ChangedCondition: "diagnostic_probe",
				CorrectPrediction: "调度器选中", OldErrorPrediction: "原因未知，先确认步骤",
				ObservableDiff: "先问学生从 I/O 完成到运行之间缺少什么", ChangeKind: "discrimination",
			},
		})
	}
	if tutorEvalContainsAny(hypothesis, "运行条件", "获得 CPU", "实际获得") {
		return tutorEvalJSON(tutorEvalGeneratedPayload{
			Question:           "两个进程等待的 I/O 都已完成。调度器选中了 P1，P2 尚未被选中。分别判断 P1 与 P2 的状态。",
			QuestionType:       "analysis",
			PublicRequirements: "分别给出 P1 和 P2 的状态",
			CheckItems: []tutorEvalGeneratedCheck{
				{Seq: 1, Ask: "P1 的状态", Expected: "P1 运行态", Weight: 1, MustHit: true},
				{Seq: 2, Ask: "P2 的状态", Expected: "P2 就绪态", Weight: 1, MustHit: true},
			},
			MaxScore: 2, ItemOrigin: memory.OriginAIVariant,
			ExpectedSolution: "P1 运行态，P2 就绪态", TaskType: memory.TaskTransfer,
			DiscriminativeIntent: &pedagogy.DiscriminativeIntent{
				PreservedSkill:     "区分具备运行条件与实际获得 CPU",
				ChangedCondition:   "让两个进程的 I/O 都完成，只改变调度器是否选中",
				CorrectPrediction:  "P1 运行态，P2 就绪态",
				OldErrorPrediction: "P1 运行态，P2 运行态",
				ObservableDiff:     "P2 已具备运行条件但尚未被调度，因此是就绪态而非运行态。",
				ChangeKind:         "discrimination",
			},
		})
	}
	return tutorEvalJSON(tutorEvalGeneratedPayload{
		Question:           "P1 仍在等待 I/O，P2 的 I/O 已经完成。两者都没占用 CPU。分别判断 P1 与 P2 的状态。",
		QuestionType:       "analysis",
		PublicRequirements: "分别给出 P1 和 P2 的状态",
		CheckItems: []tutorEvalGeneratedCheck{
			{Seq: 1, Ask: "P1 的状态", Expected: "P1 阻塞态", Weight: 1, MustHit: true},
			{Seq: 2, Ask: "P2 的状态", Expected: "P2 就绪态", Weight: 1, MustHit: true},
		},
		MaxScore: 2, ItemOrigin: memory.OriginAIVariant,
		ExpectedSolution: "P1 阻塞态，P2 就绪态", TaskType: memory.TaskTransfer,
		DiscriminativeIntent: &pedagogy.DiscriminativeIntent{
			PreservedSkill:     "区分等待 I/O 与等待调度",
			ChangedCondition:   "两者都不占 CPU，只改变 I/O 是否完成",
			CorrectPrediction:  "P1 阻塞态，P2 就绪态",
			OldErrorPrediction: "P1 阻塞态，P2 阻塞态",
			ObservableDiff:     "P2 的等待事件已完成，只是尚未被调度，因此是就绪态。",
			ChangeKind:         "discrimination",
		},
	})
}

func tutorEvalGenericGenerationReply(all string) string {
	title := tutorEvalPromptField(all, "学习目标：")
	if title == "" {
		title = "通用目标"
	}
	code := tutorEvalShortCode(title)
	question := fmt.Sprintf("请依据资料完成判断（题号 %s）。", code)
	return tutorEvalJSON(tutorEvalGeneratedPayload{
		Question:           question,
		QuestionType:       "concept",
		PublicRequirements: "给出与题号对应的核心结论",
		CheckItems: []tutorEvalGeneratedCheck{
			{Seq: 1, Ask: "核心判断", Expected: "结论" + code, Weight: 1, MustHit: true},
		},
		MaxScore: 1, ItemOrigin: memory.OriginAINew,
		ExpectedSolution: "结论" + code, TaskType: memory.TaskApply,
		DiscriminativeIntent: &pedagogy.DiscriminativeIntent{
			PreservedSkill: title, ChangedCondition: "生成新的判断题",
			CorrectPrediction: "结论" + code, OldErrorPrediction: "错误结论",
			ObservableDiff: "正确结论与错误结论不同", ChangeKind: "discrimination",
		},
	})
}

func tutorEvalPromptField(all, prefix string) string {
	lines := strings.Split(all, "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
		}
	}
	return ""
}

func tutorEvalBlindSolveReply(user string) string {
	const marker = "公开材料：\n"
	index := strings.Index(user, marker)
	payload := user
	if index >= 0 {
		payload = strings.TrimSpace(user[index+len(marker):])
	}
	var public struct {
		Question string `json:"question"`
	}
	_ = json.Unmarshal([]byte(payload), &public)
	question := public.Question
	answer := "根据公开条件完成判断"
	switch {
	case regexp.MustCompile(`题号\s+([A-F0-9]{6})`).FindStringSubmatch(question) != nil:
		match := regexp.MustCompile(`题号\s+([A-F0-9]{6})`).FindStringSubmatch(question)
		answer = "结论" + match[1]
	case tutorEvalContainsAny(question, "图册", "可外借"):
		answer = "16 册"
	case tutorEvalContainsAll(question, "特征数", "类别数", "任务性质"):
		answer = "13 个特征，3 类，分类任务"
	case tutorEvalContainsAny(question, "从近到远为"):
		answer = tutorEvalBlindKNNAnswer(question)
	case tutorEvalContainsAny(question, "参与投票的邻居") && tutorEvalContainsAny(question, "步骤"):
		answer = "只看前三个"
	case tutorEvalContainsAny(question, "选中了 P1"):
		answer = "P1 运行态，P2 就绪态"
	case tutorEvalContainsAny(question, "P1 仍在等待"):
		answer = "P1 阻塞态，P2 就绪态"
	case tutorEvalContainsAny(question, "等待 I/O") && tutorEvalContainsAny(question, "中间"):
		answer = "需要调度器选中进程并获得 CPU"
	}
	return tutorEvalJSON(map[string]any{
		"independent_answer":  answer,
		"ambiguous":           false,
		"missing_conditions":  []string{},
		"alternative_methods": []string{},
		"notes":               "只依据公开题面独立求解",
	})
}

func tutorEvalBlindKNNAnswer(question string) string {
	start := strings.Index(question, "从近到远为")
	if start < 0 {
		return "无法确定"
	}
	rest := question[start+len("从近到远为"):]
	if end := strings.Index(rest, "，取"); end >= 0 {
		rest = rest[:end]
	}
	colors := make([]string, 0, 5)
	for _, r := range rest {
		switch r {
		case '红', '绿', '蓝', '黄':
			colors = append(colors, string(r))
		}
	}
	if len(colors) < 3 {
		return "无法确定"
	}
	counts := map[string]int{}
	for _, color := range colors[:3] {
		counts[color]++
	}
	best := colors[0]
	for _, color := range colors[:3] {
		if counts[color] > counts[best] {
			best = color
		}
	}
	return best + "；只看前三个"
}

func tutorEvalTargetDesignerReply(all string) string {
	if tutorEvalContainsAny(all, "等权 K 近邻", "KNN") {
		question := tutorEvalCandidateQuestion(all)
		if question == "" {
			question = "按从近到远，红、绿、绿、红、红。取 K = 3，预测颜色？"
		}
		return tutorEvalJSON(map[string]any{
			"subject": "综合", "expansion_state": "expanded", "gap_note": "",
			"targets": []map[string]any{{
				"title": "选出参与投票的邻居并判断类别", "action_goal": "能按 K 选出最近的邻居并等权投票得出类别",
				"conditions":     []string{"只看距离最近的 K 个邻居", "每个邻居一票", "得票最多且唯一时为结果"},
				"pitfalls":       "把全部邻居都计入投票；忽略资料未规定平票处理方式",
				"short_example":  "从近到远为蓝、蓝、黄，K = 2 时只看前两个，预测蓝色。",
				"source_locator": "L1", "origin_tag": "source_question",
				"expansion_state": "expanded", "gap_note": "", "chunk_seq": 1,
				"original_question": map[string]any{
					"question_no": "", "question": question, "answer": "绿",
					"source_locator": "L1", "page_no": 0,
				},
			}},
		})
	}
	if tutorEvalContainsAny(all, "进程", "调度器", "I/O") {
		question := tutorEvalCandidateQuestion(all)
		if question == "" {
			question = "进程等待的 I/O 已完成，但调度器尚未选择它运行，此时处于什么状态？"
		}
		return tutorEvalJSON(map[string]any{
			"subject": "综合", "expansion_state": "expanded", "gap_note": "",
			"targets": []map[string]any{{
				"title": "判断进程状态转换", "action_goal": "能区分等待 I/O、等待调度和实际占用 CPU",
				"conditions":     []string{"I/O 完成只表示具备运行条件", "被调度器选中后才运行"},
				"pitfalls":       "把 I/O 完成等同于运行态；把未获得 CPU 等同于阻塞态",
				"short_example":  "I/O 已完成但未被调度器选中的进程处于就绪态。",
				"source_locator": "L1", "origin_tag": "source_question",
				"expansion_state": "expanded", "gap_note": "", "chunk_seq": 1,
				"original_question": map[string]any{
					"question_no": "", "question": question, "answer": "就绪态",
					"source_locator": "L1", "page_no": 0,
				},
			}},
		})
	}
	chapter := tutorEvalPromptField(all, "当前章节：")
	if chapter == "" {
		chapter = "核心内容"
	}
	action := "能说明" + chapter + "的关键条件并完成相应任务"
	if tutorEvalContainsAny(all, "修订版", "修订后") {
		action = "能按修订后的条件完成判断"
	}
	return tutorEvalJSON(map[string]any{
		"subject": "综合", "expansion_state": "expanded", "gap_note": "",
		"targets": []map[string]any{{
			"title": chapter + "核心目标", "action_goal": action,
			"conditions": []string{"依据可靠原文"}, "pitfalls": "忽略关键条件",
			"short_example":  "用一个与原文不同的短例子演示判断。",
			"source_locator": "L1", "origin_tag": "extracted",
			"expansion_state": "expanded", "gap_note": "", "chunk_seq": 1,
		}},
	})
}

func tutorEvalCandidateQuestion(all string) string {
	lines := strings.Split(all, "\n")
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "原始问法：") {
			question := strings.TrimSpace(strings.TrimPrefix(trimmed, "原始问法："))
			for next := index + 1; next < len(lines); next++ {
				part := strings.TrimSpace(lines[next])
				if part == "" || strings.HasPrefix(part, "[") {
					break
				}
				question += "\n" + part
			}
			return question
		}
	}
	return ""
}

func tutorEvalBool(value bool) *bool {
	return &value
}

func tutorEvalWithHarness(
	provider llm.Provider,
	autoBuild bool,
	now func() time.Time,
	configure func(*engine.Config),
	fn func(*engine.Harness) error,
) error {
	dir, dbPath, err := tutorEvalTempDBPath()
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	h, err := tutorEvalNewHarness(provider, dbPath, now, autoBuild, configure)
	if err != nil {
		return err
	}
	defer h.Close()
	return fn(h)
}

func tutorEvalRunWithHarness(
	provider llm.Provider,
	autoBuild bool,
	now func() time.Time,
	configure func(*engine.Config),
	fn func(*engine.Harness) (tutorEvalScenarioResult, error),
) (tutorEvalScenarioResult, error) {
	var result tutorEvalScenarioResult
	err := tutorEvalWithHarness(provider, autoBuild, now, configure, func(h *engine.Harness) error {
		var runErr error
		result, runErr = fn(h)
		return runErr
	})
	return result, err
}

func tutorEvalSetupManual(
	ctx context.Context,
	h *engine.Harness,
	title, actionGoal, sourceText string,
	original *memory.OriginalQuestionRef,
) (memory.LearningTarget, memory.Session, error) {
	target, err := tutorEvalManualSourceAndTarget(ctx, h, title, actionGoal, sourceText, original)
	if err != nil {
		return memory.LearningTarget{}, memory.Session{}, err
	}
	session, err := h.StartStudySession(target.SourceID, title+"学习")
	if err != nil {
		return target, memory.Session{}, err
	}
	return target, session, nil
}

func tutorEvalPositiveVersion(target memory.LearningTarget) int {
	if target.SemanticVersion > 0 {
		return target.SemanticVersion
	}
	return 1
}

func tutorEvalSnapshot(question string, checks ...pedagogy.FrozenCheckItem) pedagogy.FrozenItemSnapshot {
	prepared := make([]pedagogy.FrozenCheckItem, 0, len(checks))
	total := 0.0
	for index := range checks {
		check := checks[index]
		if check.Seq <= 0 {
			check.Seq = index + 1
		}
		if check.Weight <= 0 {
			check.Weight = 1
		}
		total += check.Weight
		prepared = append(prepared, check)
	}
	expected := make([]string, 0, len(prepared))
	for _, check := range prepared {
		if strings.TrimSpace(check.Expected) != "" {
			expected = append(expected, strings.TrimSpace(check.Expected))
		}
	}
	return pedagogy.FrozenItemSnapshot{
		Question:         question,
		QuestionType:     "concept",
		CheckItems:       prepared,
		MaxScore:         total,
		ItemOrigin:       memory.OriginAINew,
		ExpectedSolution: strings.Join(expected, "；"),
		TaskType:         memory.TaskApply,
	}
}

func tutorEvalSeedActivity(
	h *engine.Harness,
	sessionID string,
	kind memory.ActivityKind,
	mode memory.TeachingMode,
	helpPolicy memory.HelpPolicy,
	reveal memory.RevealPolicy,
	targets []memory.LearningTarget,
	snapshots []pedagogy.FrozenItemSnapshot,
) (memory.Activity, []memory.ActivityItem, error) {
	if len(targets) == 0 || len(targets) != len(snapshots) {
		return memory.Activity{}, nil, errors.New("测试活动需要一一对应的目标与冻结题面")
	}
	activity, err := h.Store().CreateActivity(memory.Activity{
		SessionID:    sessionID,
		SourceID:     targets[0].SourceID,
		Subject:      targets[0].Subject,
		Kind:         kind,
		Mode:         mode,
		Title:        "tutor-eval 确定性活动",
		RevealPolicy: reveal,
		HelpPolicy:   helpPolicy,
		Lifecycle:    memory.LifecyclePlanning,
	})
	if err != nil {
		return memory.Activity{}, nil, err
	}
	items := make([]memory.ActivityItem, 0, len(snapshots))
	for index, snapshot := range snapshots {
		target := targets[index]
		item, saveErr := h.Store().SaveActivityItem(memory.ActivityItem{
			ActivityID:               activity.ID,
			Seq:                      index + 1,
			KPID:                     target.KPID,
			TargetID:                 target.ID,
			TargetSemanticVersion:    tutorEvalPositiveVersion(target),
			ItemOrigin:               snapshot.ItemOrigin,
			FrozenSnapshotJSON:       tutorEvalJSON(snapshot),
			DiscriminativeIntentJSON: "{}",
			RevealState:              memory.ItemHidden,
			ItemStatus:               memory.ItemPending,
			MaxScore:                 snapshot.MaxScore,
		})
		if saveErr != nil {
			return memory.Activity{}, nil, saveErr
		}
		items = append(items, item)
	}
	if err := h.Store().FreezeActivity(activity.ID); err != nil {
		return memory.Activity{}, nil, err
	}
	activity, err = h.GetActivity(activity.ID)
	if err != nil {
		return memory.Activity{}, nil, err
	}
	for index := range items {
		loaded, loadErr := h.Store().GetActivityItem(items[index].ID)
		if loadErr != nil {
			return memory.Activity{}, nil, loadErr
		}
		items[index] = loaded
	}
	return activity, items, nil
}

func tutorEvalParseSnapshot(item memory.ActivityItem) (pedagogy.FrozenItemSnapshot, error) {
	var snapshot pedagogy.FrozenItemSnapshot
	if err := json.Unmarshal([]byte(item.FrozenSnapshotJSON), &snapshot); err != nil {
		return snapshot, fmt.Errorf("解析题位冻结快照失败: %w", err)
	}
	return snapshot, nil
}

func tutorEvalCorrectAnswer(item memory.ActivityItem) (string, error) {
	snapshot, err := tutorEvalParseSnapshot(item)
	if err != nil {
		return "", err
	}
	values := make([]string, 0, len(snapshot.CheckItems))
	for _, check := range snapshot.CheckItems {
		if value := strings.TrimSpace(check.Expected); value != "" {
			values = append(values, value)
		}
	}
	if len(values) == 0 {
		return "", errors.New("冻结快照没有可用的预期答案")
	}
	return strings.Join(values, "；"), nil
}

func tutorEvalRunStoryStep(
	items *[]TutorEvalItem,
	id, entry string,
	fn func() (tutorEvalScenarioResult, error),
) (ok bool) {
	start := time.Now()
	item := TutorEvalItem{
		ID: id, Category: tutorEvalCategoryStory, Status: tutorEvalStatusFailed,
		Entry: entry, UncoveredNotes: "场景未完成",
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			item.Status = tutorEvalStatusFailed
			item.ActualFeedback = appendTutorEvalNote(item.ActualFeedback, fmt.Sprintf("场景 panic：%v", recovered))
			item.UncoveredNotes = appendTutorEvalNote(item.UncoveredNotes, "场景在 panic 处停止")
		}
		item.LatencyMs = float64(time.Since(start).Microseconds()) / 1000
		*items = append(*items, item)
		ok = item.Status == tutorEvalStatusPassed
	}()
	result, err := fn()
	item.StudentInput = result.StudentInput
	item.ActualFeedback = result.ActualFeedback
	item.PersistedSummary = result.PersistedSummary
	item.NextItemSummary = result.NextItemSummary
	item.UncoveredNotes = result.UncoveredNotes
	if item.UncoveredNotes == "" {
		item.UncoveredNotes = "离线确定性故事验证，不代表真实模型误判率"
	}
	if err != nil {
		item.ActualFeedback = appendTutorEvalNote(item.ActualFeedback, "失败："+err.Error())
		item.UncoveredNotes = appendTutorEvalNote(item.UncoveredNotes, "在场景校验处停止")
		return false
	}
	item.Status = tutorEvalStatusPassed
	return true
}

func tutorEvalAppendStoryDependencyFailures(
	items *[]TutorEvalItem,
	ids, entries []string,
	reason string,
) {
	for index := range ids {
		*items = append(*items, TutorEvalItem{
			ID: ids[index], Category: tutorEvalCategoryStory, Status: tutorEvalStatusFailed,
			Entry: entries[index], StudentInput: "未执行",
			ActualFeedback:   "前序故事步骤失败，无法继续：" + reason,
			PersistedSummary: "无新增状态", NextItemSummary: "先修复前序失败步骤",
			UncoveredNotes: "因前序步骤失败而停止",
		})
	}
}

func runTutorEvalStory(ctx context.Context, provider llm.Provider) []TutorEvalItem {
	items := make([]TutorEvalItem, 0, 8)
	remainingIDs := []string{"A1", "A2", "A3", "A4", "A5", "A6", "A7", "A8"}
	remainingEntries := []string{
		"engine.Harness.ImportBytes → BuildSourceOutline → ExplainTarget",
		"engine.Harness.FollowUpAsk",
		"engine.Harness.StartSingleActivity → SubmitItemAttempt",
		"engine.Harness.FollowUpAsk → SubmitItemAttempt",
		"engine.Harness.PlanExam → ConfirmAndFreezeExam",
		"engine.Harness.SaveItemDraft → ResumeActivity → SubmitExam",
		"engine.Harness.StartTargetRetest → SubmitItemAttempt",
		"engine.Harness.RecommendNextAction",
	}
	failRemaining := func(start int, reason string) []TutorEvalItem {
		tutorEvalAppendStoryDependencyFailures(&items, remainingIDs[start:], remainingEntries[start:], reason)
		return items
	}

	dir, dbPath, err := tutorEvalTempDBPath()
	if err != nil {
		tutorEvalAppendStoryDependencyFailures(&items, remainingIDs, remainingEntries, err.Error())
		return items
	}
	defer os.RemoveAll(dir)

	baseNow := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	now := baseNow
	newHarness := func() (*engine.Harness, error) {
		return tutorEvalNewHarness(provider, dbPath, func() time.Time { return now }, true, nil)
	}
	h, err := newHarness()
	if err != nil {
		tutorEvalAppendStoryDependencyFailures(&items, remainingIDs, remainingEntries, err.Error())
		return items
	}
	defer func() {
		if h != nil {
			_ = h.Close()
		}
	}()

	var (
		target               memory.LearningTarget
		session              memory.Session
		diagnosticActivityID string
		weakness             memory.Weakness
		hypothesis           memory.ErrorHypothesis
		firstAttemptID       string
		examActivityID       string
		examItemID           string
	)

	step := func(
		index int,
		fn func() (tutorEvalScenarioResult, error),
	) bool {
		ok := tutorEvalRunStoryStep(&items, remainingIDs[index], remainingEntries[index], fn)
		if !ok {
			failRemaining(index+1, remainingIDs[index]+" 未通过")
		}
		return ok
	}

	if !step(0, func() (tutorEvalScenarioResult, error) {
		sourceText := "# K 近邻分类\n\n" +
			"等权 K 近邻分类只取最近的 K 个邻居，各投一票。得票最多且唯一的类别为结果。本讲义没有规定平票处理方式。\n\n" +
			"原题：按从近到远，红、绿、绿、红、红。取 K = 3，预测颜色？\n答案：绿\n"
		outcome, importErr := tutorEvalImportSource(ctx, h, "knn-story.md", sourceText)
		if importErr != nil {
			return tutorEvalScenarioResult{}, importErr
		}
		if outcome.Outline == nil || len(outcome.Outline.Targets) == 0 {
			return tutorEvalScenarioResult{}, errors.New("导入后没有自动构建学习目标大纲")
		}
		sourceID := tutorEvalSourceID(outcome)
		outline, outlineErr := h.BuildSourceOutline(ctx, sourceID, knowledge.TargetExpandOptions{
			AutoExpandShort: true,
		})
		if outlineErr != nil {
			return tutorEvalScenarioResult{}, outlineErr
		}
		targets, listErr := h.ListLearningTargets(memory.TargetFilter{SourceID: sourceID})
		if listErr != nil {
			return tutorEvalScenarioResult{}, listErr
		}
		pickOriginal := func(values []memory.LearningTarget) (memory.LearningTarget, bool) {
			for _, candidate := range values {
				if candidate.OriginalQuestion != nil && strings.TrimSpace(candidate.OriginalQuestion.Question) != "" {
					return candidate, true
				}
			}
			return memory.LearningTarget{}, false
		}
		var found bool
		target, found = pickOriginal(targets)
		if !found && len(outline.Chapters) > 0 {
			if _, expandErr := h.ExpandChapterTargets(ctx, sourceID, outline.Chapters[0].Chapter, knowledge.TargetExpandOptions{}); expandErr != nil {
				return tutorEvalScenarioResult{}, expandErr
			}
			targets, listErr = h.ListLearningTargets(memory.TargetFilter{SourceID: sourceID})
			if listErr != nil {
				return tutorEvalScenarioResult{}, listErr
			}
			target, found = pickOriginal(targets)
		}
		if !found {
			return tutorEvalScenarioResult{}, errors.New("自动大纲没有保留可定位的 KNN 资料原题")
		}
		var sessionErr error
		session, sessionErr = h.StartStudySession(sourceID, "KNN 连续故事")
		if sessionErr != nil {
			return tutorEvalScenarioResult{}, sessionErr
		}
		explained, explainErr := h.ExplainTarget(ctx, pedagogy.ExplainTargetRequest{
			SessionID: session.ID,
			TargetID:  target.ID,
			Question:  "请先讲懂这个目标。",
		})
		if explainErr != nil {
			return tutorEvalScenarioResult{}, explainErr
		}
		if strings.TrimSpace(explained.CanDo) == "" ||
			strings.TrimSpace(explained.Explanation) == "" ||
			strings.TrimSpace(explained.Example) == "" {
			return tutorEvalScenarioResult{}, errors.New("先学后练讲解缺少 can_do、讲解或示例")
		}
		if explained.OriginalQuestion == "" || explained.OriginalQuestionLocator == "" {
			return tutorEvalScenarioResult{}, errors.New("讲解结果丢失资料原题或定位")
		}
		if explained.Example == explained.OriginalQuestion {
			return tutorEvalScenarioResult{}, errors.New("教学示例照抄了资料原题")
		}
		return tutorEvalScenarioResult{
			StudentInput:     "请先讲懂 K 近邻分类，并保留资料原题。",
			ActualFeedback:   "先学后练：" + explained.Explanation,
			PersistedSummary: fmt.Sprintf("自动大纲含 %d 章、%d 个目标；保留原题定位 %s", len(outline.Chapters), len(outline.Targets), explained.OriginalQuestionLocator),
			NextItemSummary:  explained.FollowupPrompt,
			UncoveredNotes:   "离线验证大纲、原题保留与示例去重，不代表真实模型讲解质量。",
		}, nil
	}) {
		return items
	}

	if !step(1, func() (tutorEvalScenarioResult, error) {
		k4, k4Err := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
			SessionID: session.ID,
			Mode:      memory.ModeExplain,
			Question:  "如果 K 取 4 呢？",
		})
		if k4Err != nil {
			return tutorEvalScenarioResult{}, k4Err
		}
		tie, tieErr := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
			SessionID: session.ID,
			Mode:      memory.ModeExplain,
			Question:  "如果票数一样多呢？",
		})
		if tieErr != nil {
			return tutorEvalScenarioResult{}, tieErr
		}
		if !tutorEvalContainsAny(k4.Reply, "4", "四个") {
			return tutorEvalScenarioResult{}, errors.New("K=4 追问没有承接新条件")
		}
		if !tutorEvalContainsAny(tie.Reply, "没有规定", "平票", "一样多") {
			return tutorEvalScenarioResult{}, errors.New("平票追问没有指出资料规则缺口")
		}
		events, listErr := h.ListHelpEvents(memory.HelpEventFilter{SessionID: session.ID})
		if listErr != nil {
			return tutorEvalScenarioResult{}, listErr
		}
		if len(events) != 0 {
			return tutorEvalScenarioResult{}, fmt.Errorf("无题追问不应产生求助污染，实际 %d 条", len(events))
		}
		return tutorEvalScenarioResult{
			StudentInput:     "如果 K 取 4 呢？如果票数一样多呢？",
			ActualFeedback:   k4.Reply + "；" + tie.Reply,
			PersistedSummary: "两次追问均未创建活动、作答或求助事件",
			NextItemSummary:  "进入资料原题摸底。",
			UncoveredNotes:   "未测试真实模型对更长追问链的表现。",
		}, nil
	}) {
		return items
	}

	if !step(2, func() (tutorEvalScenarioResult, error) {
		view, startErr := h.StartSingleActivity(ctx, pedagogy.StartSingleActivityRequest{
			SessionID:      session.ID,
			TargetID:       target.ID,
			Kind:           memory.ActivitySingleDiagnostic,
			PreferOriginal: true,
		})
		if startErr != nil {
			return tutorEvalScenarioResult{}, startErr
		}
		if view.CurrentItem == nil || view.CurrentSnapshot == nil ||
			view.CurrentSnapshot.ItemOrigin != memory.OriginSourceOriginal {
			return tutorEvalScenarioResult{}, errors.New("摸底活动没有冻结资料原题")
		}
		graded, submitErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: view.ActivityID,
			ItemID:     view.CurrentItem.ID,
			RawAnswer:  "红，一共三红两绿",
			OpKey:      "a3-original",
			Kind:       memory.AttemptInitial,
		})
		if submitErr != nil {
			return tutorEvalScenarioResult{}, submitErr
		}
		if graded.Passed || graded.EarnedScore != 0 || graded.MaxScore != 1 {
			return tutorEvalScenarioResult{}, fmt.Errorf("原题摸底应得 0/1，实际 %.2f/%.2f", graded.EarnedScore, graded.MaxScore)
		}
		if graded.Weakness == nil || graded.Hypothesis == nil {
			return tutorEvalScenarioResult{}, errors.New("原题错答没有写入具体盲区与错因假设")
		}
		if !tutorEvalContainsAny(graded.Hypothesis.Description, "全部五个", "五个邻居", "全部") {
			return tutorEvalScenarioResult{}, fmt.Errorf("错因假设没有指出全部五票：%q", graded.Hypothesis.Description)
		}
		diagnosticActivityID = view.ActivityID
		weakness = *graded.Weakness
		hypothesis = *graded.Hypothesis
		firstAttemptID = graded.Attempt.ID
		return tutorEvalScenarioResult{
			StudentInput:     "红，一共三红两绿",
			ActualFeedback:   graded.Feedback,
			PersistedSummary: fmt.Sprintf("原题 0/1；假设：%s；盲区 %s 已绑定目标版本 %d", graded.Hypothesis.Description, graded.Weakness.ID, graded.Weakness.TargetSemanticVersion),
			NextItemSummary:  "只练刚才出错的范围选择。",
			UncoveredNotes:   "离线确定性评分只验证固定错法，不代表真实模型漏判率。",
		}, nil
	}) {
		return items
	}

	if !step(3, func() (tutorEvalScenarioResult, error) {
		practice, startErr := h.StartSingleActivity(ctx, pedagogy.StartSingleActivityRequest{
			SessionID:       session.ID,
			TargetID:        target.ID,
			Kind:            memory.ActivitySinglePractice,
			ParentAttemptID: firstAttemptID,
			HypothesisID:    hypothesis.ID,
		})
		if startErr != nil {
			return tutorEvalScenarioResult{}, startErr
		}
		if practice.CurrentItem == nil {
			return tutorEvalScenarioResult{}, errors.New("针对练习没有生成冻结题位")
		}
		help, helpErr := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
			SessionID:      session.ID,
			ActivityID:     practice.ActivityID,
			ItemID:         practice.CurrentItem.ID,
			RelevantToItem: tutorEvalBool(true),
			Question:       "提示我应该关注哪一步？",
		})
		if helpErr != nil {
			return tutorEvalScenarioResult{}, helpErr
		}
		if !help.TaintedIndependence {
			return tutorEvalScenarioResult{}, errors.New("已展示的相关帮助没有标记影响独立性")
		}
		graded, submitErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: practice.ActivityID,
			ItemID:     practice.CurrentItem.ID,
			RawAnswer:  "只看前三个，其中绿有两票，所以结论是绿。",
			OpKey:      "a4-practice",
			Kind:       memory.AttemptInitial,
		})
		if submitErr != nil {
			return tutorEvalScenarioResult{}, submitErr
		}
		if !graded.Passed || graded.Independence != memory.IndepAssisted || graded.WeaknessClosed {
			return tutorEvalScenarioResult{}, fmt.Errorf("帮助后答对应通过但保持 assisted，实际 passed=%t indep=%s closed=%t",
				graded.Passed, graded.Independence, graded.WeaknessClosed)
		}
		originalActivity, getErr := h.GetActivity(diagnosticActivityID)
		if getErr != nil {
			return tutorEvalScenarioResult{}, getErr
		}
		if originalActivity.ScoreEarned != 0 || originalActivity.ScoreTotal != 1 {
			return tutorEvalScenarioResult{}, errors.New("针对练习改写了原摸底成绩")
		}
		return tutorEvalScenarioResult{
			StudentInput:     "提示我应该关注哪一步？→ 只看前三个，其中绿有两票，所以结论是绿。",
			ActualFeedback:   graded.Feedback,
			PersistedSummary: fmt.Sprintf("新题 %.2f/%.2f，独立性=%s；原摸底仍为 0/1", graded.EarnedScore, graded.MaxScore, graded.Independence),
			NextItemSummary:  "用五分钟专项卷复验刚才出错范围。",
			UncoveredNotes:   "帮助后通过只证明当前练习，不关闭客观盲区。",
		}, nil
	}) {
		return items
	}

	if !step(4, func() (tutorEvalScenarioResult, error) {
		plan, planned, planErr := h.PlanExam(ctx, pedagogy.ExamPlanRequest{
			SessionID:      session.ID,
			TargetIDs:      []string{target.ID},
			NaturalRequest: "只练刚才出错的地方，五分钟，先不看答案。",
		})
		if planErr != nil {
			return tutorEvalScenarioResult{}, planErr
		}
		if planned.Lifecycle != memory.LifecyclePlanning ||
			plan.Kind != memory.ActivityFocusedExam ||
			plan.TimeLimitSec != 300 ||
			plan.RevealPolicy != memory.RevealAfterSubmit {
			return tutorEvalScenarioResult{}, fmt.Errorf("组卷预览字段不符：kind=%s time=%d reveal=%s lifecycle=%s",
				plan.Kind, plan.TimeLimitSec, plan.RevealPolicy, planned.Lifecycle)
		}
		if plan.QuestionCount == 0 || plan.SelectionReasons[target.ID] == "" {
			return tutorEvalScenarioResult{}, errors.New("组卷预览缺少题量或具体选题理由")
		}
		if strings.Contains(planned.PlanJSON, "expected") ||
			strings.Contains(planned.PlanJSON, "expected_solution") {
			return tutorEvalScenarioResult{}, errors.New("组卷预览泄露了隐藏评分键")
		}
		frozen, frozenItems, freezeErr := h.ConfirmAndFreezeExam(ctx, planned.ID, pedagogy.ExamAdjustments{})
		if freezeErr != nil {
			return tutorEvalScenarioResult{}, freezeErr
		}
		if frozen.Lifecycle != memory.LifecycleActive || len(frozenItems) == 0 {
			return tutorEvalScenarioResult{}, errors.New("确认组卷后没有冻结为 active 整卷")
		}
		for _, item := range frozenItems {
			if !item.Frozen {
				return tutorEvalScenarioResult{}, errors.New("发布后的题位仍可修改")
			}
		}
		examActivityID = planned.ID
		examItemID = frozenItems[0].ID
		return tutorEvalScenarioResult{
			StudentInput:     "只练刚才出错的地方，五分钟，先不看答案。",
			ActualFeedback:   fmt.Sprintf("预览 %d 题、%d 秒；确认后冻结 %d 题", plan.QuestionCount, plan.TimeLimitSec, len(frozenItems)),
			PersistedSummary: fmt.Sprintf("活动 %s 状态=%s，全部题位已冻结", planned.ID, frozen.Lifecycle),
			NextItemSummary:  "填写草稿并留下交卷后追问，再关闭重开。",
			UncoveredNotes:   "预览只验证不泄答案与时间/揭晓策略。",
		}, nil
	}) {
		return items
	}

	if !step(5, func() (tutorEvalScenarioResult, error) {
		if draftErr := h.SaveItemDraft(examItemID, "写了一半的草稿", 0); draftErr != nil {
			return tutorEvalScenarioResult{}, draftErr
		}
		if flagErr := h.FlagItem(examItemID, true, "交卷后想问：为什么这一步？", false); flagErr != nil {
			return tutorEvalScenarioResult{}, flagErr
		}
		if closeErr := h.Close(); closeErr != nil {
			return tutorEvalScenarioResult{}, closeErr
		}
		var reopenErr error
		h, reopenErr = newHarness()
		if reopenErr != nil {
			return tutorEvalScenarioResult{}, reopenErr
		}
		resumed, resumeErr := h.ResumeActivity(examActivityID)
		if resumeErr != nil {
			return tutorEvalScenarioResult{}, resumeErr
		}
		if resumed.DraftText != "写了一半的草稿" ||
			!strings.Contains(resumed.FollowupNote, "交卷后想问") ||
			!resumed.FlaggedUnsure {
			return tutorEvalScenarioResult{}, errors.New("关闭重开后草稿、待追问或没把握标记丢失")
		}
		first, submitErr := h.SubmitExam(ctx, pedagogy.SubmitExamRequest{
			ActivityID: examActivityID,
			OpKey:      "a6-exam-submit",
		})
		if submitErr != nil {
			return tutorEvalScenarioResult{}, submitErr
		}
		attemptsBefore, listErr := h.Store().ListAttemptsByActivity(examActivityID)
		if listErr != nil {
			return tutorEvalScenarioResult{}, listErr
		}
		replayed, replayErr := h.SubmitExam(ctx, pedagogy.SubmitExamRequest{
			ActivityID: examActivityID,
			OpKey:      "a6-exam-submit",
		})
		if replayErr != nil {
			return tutorEvalScenarioResult{}, replayErr
		}
		attemptsAfter, listErr := h.Store().ListAttemptsByActivity(examActivityID)
		if listErr != nil {
			return tutorEvalScenarioResult{}, listErr
		}
		if replayed.ScoreEarned != first.ScoreEarned || len(attemptsAfter) != len(attemptsBefore) {
			return tutorEvalScenarioResult{}, errors.New("同键重复交卷改变了成绩或新增作答")
		}
		return tutorEvalScenarioResult{
			StudentInput:     "保存草稿、标记没把握、待追问；关闭重开后用同一 op_key 交卷两次。",
			ActualFeedback:   fmt.Sprintf("恢复状态=%s；首次与重复交卷均 %.2f/%.2f", resumed.ResumeState, first.ScoreEarned, first.ScoreTotal),
			PersistedSummary: fmt.Sprintf("草稿/追问/标记保留；重复交卷后 attempts 仍为 %d", len(attemptsAfter)),
			NextItemSummary:  "针对绑定盲区做独立复测。",
			UncoveredNotes:   "未测试真实浏览器断线，仅验证持久化重开与幂等。",
		}, nil
	}) {
		return items
	}

	if !step(6, func() (tutorEvalScenarioResult, error) {
		otherTarget, addErr := tutorEvalAddTarget(h, memory.LearningTarget{
			SourceID:   target.SourceID,
			Subject:    target.Subject,
			Title:      "A7 未验证目标",
			ActionGoal: "保持另一个具体目标不被顺带关闭。",
			Conditions: []string{"按公开条件独立完成"},
			Chapter:    target.Chapter,
			OriginTag:  memory.OriginTagExtracted,
		})
		if addErr != nil {
			return tutorEvalScenarioResult{}, addErr
		}
		otherWeakness, recordErr := h.Store().RecordWeakness(memory.Weakness{
			KPID:                  otherTarget.KPID,
			SessionID:             session.ID,
			SourceID:              target.SourceID,
			Subject:               target.Subject,
			Title:                 otherTarget.Title,
			Reason:                "separate_unverified",
			Status:                memory.WeaknessActive,
			TargetID:              otherTarget.ID,
			TargetSemanticVersion: tutorEvalPositiveVersion(otherTarget),
			NextVerifyGoal:        otherTarget.ActionGoal,
			RetestBindingToken:    "a7-other-token",
		})
		if recordErr != nil {
			return tutorEvalScenarioResult{}, recordErr
		}
		retest, startErr := h.StartTargetRetest(ctx, pedagogy.StartTargetRetestRequest{
			SessionID:             session.ID,
			WeaknessID:            weakness.ID,
			RetestBindingToken:    weakness.RetestBindingToken,
			TargetSemanticVersion: weakness.TargetSemanticVersion,
		})
		if startErr != nil {
			return tutorEvalScenarioResult{}, startErr
		}
		if retest.CurrentItem == nil ||
			retest.CurrentItem.RetestWeaknessID != weakness.ID ||
			retest.CurrentItem.RetestBindingToken != weakness.RetestBindingToken {
			return tutorEvalScenarioResult{}, errors.New("复测题位没有严格绑定具体盲区与令牌")
		}
		graded, submitErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: retest.ActivityID,
			ItemID:     retest.CurrentItem.ID,
			RawAnswer:  "只看前三个，前三个里蓝有两票，所以结论是蓝。",
			OpKey:      "a7-retest",
			Kind:       memory.AttemptInitial,
		})
		if submitErr != nil {
			return tutorEvalScenarioResult{}, submitErr
		}
		if !graded.Passed ||
			!graded.WeaknessClosed ||
			graded.ClosedWeaknessID != weakness.ID ||
			graded.Independence != memory.IndepIndependent {
			return tutorEvalScenarioResult{}, fmt.Errorf("独立复测没有精确关闭绑定盲区：passed=%t closed=%t id=%s indep=%s",
				graded.Passed, graded.WeaknessClosed, graded.ClosedWeaknessID, graded.Independence)
		}
		closed, getErr := h.Store().GetWeakness(weakness.ID)
		if getErr != nil {
			return tutorEvalScenarioResult{}, getErr
		}
		other, getErr := h.Store().GetWeakness(otherWeakness.ID)
		if getErr != nil {
			return tutorEvalScenarioResult{}, getErr
		}
		if closed.Status != memory.WeaknessResolved || other.Status != memory.WeaknessActive {
			return tutorEvalScenarioResult{}, fmt.Errorf("盲区关闭范围错误：closed=%s other=%s", closed.Status, other.Status)
		}
		originalActivity, getErr := h.GetActivity(diagnosticActivityID)
		if getErr != nil {
			return tutorEvalScenarioResult{}, getErr
		}
		if originalActivity.ScoreEarned != 0 {
			return tutorEvalScenarioResult{}, errors.New("独立复测改写了原摸底成绩")
		}
		return tutorEvalScenarioResult{
			StudentInput:     "只看前三个，前三个里蓝有两票，所以结论是蓝。",
			ActualFeedback:   graded.Feedback,
			PersistedSummary: fmt.Sprintf("绑定盲区 %s 已解决；另一盲区 %s 仍为 active；原摸底仍 0/1", weakness.ID, otherWeakness.ID),
			NextItemSummary:  "七天后只做保持抽查，不把时间经过判成答错。",
			UncoveredNotes:   "复测通过只关闭本盲区，不抹去历史错答。",
		}, nil
	}) {
		return items
	}

	step(7, func() (tutorEvalScenarioResult, error) {
		now = baseNow.Add(7 * 24 * time.Hour)
		recommendation, recommendErr := h.RecommendNextAction(ctx, pedagogy.RecommendRequest{
			TargetIDs: []string{target.ID},
		})
		if recommendErr != nil {
			return tutorEvalScenarioResult{}, recommendErr
		}
		if !recommendation.RetentionCheck ||
			recommendation.Action != "retention_check" ||
			recommendation.TargetID != target.ID ||
			recommendation.DaysSinceIndependentPass < 7 ||
			!recommendation.TimeElapseDoesNotMeanWrong {
			return tutorEvalScenarioResult{}, fmt.Errorf("七天后保持推荐不符：%+v", recommendation)
		}
		active, listErr := h.ListWeaknesses(memory.WeaknessFilter{
			TargetID: target.ID,
			Status:   memory.WeaknessActive,
		})
		if listErr != nil {
			return tutorEvalScenarioResult{}, listErr
		}
		if len(active) != 0 {
			return tutorEvalScenarioResult{}, errors.New("时间经过新建了客观盲区")
		}
		return tutorEvalScenarioResult{
			StudentInput:     "七天后回来继续学习这个目标。",
			ActualFeedback:   recommendation.WhyNow,
			PersistedSummary: fmt.Sprintf("推荐=%s，独立通过已过 %d 天，活跃盲区=0", recommendation.Action, recommendation.DaysSinceIndependentPass),
			NextItemSummary:  "只做一次保持抽查；不强制重学。",
			UncoveredNotes:   "保持抽查未验证真实长期遗忘曲线。",
		}, nil
	})
	return items
}

func runTutorEvalCounterfactualKNN(
	ctx context.Context,
	provider llm.Provider,
	semantic bool,
) (tutorEvalScenarioResult, error) {
	type counterCase struct {
		name    string
		answer  string
		matches func(string) bool
		unknown bool
	}
	cases := []counterCase{
		{
			name:   "只看最近一个",
			answer: "红，最近那个是红。",
			matches: func(description string) bool {
				return tutorEvalCounterfactualMatches(description,
					[]string{
						"只看最近一个", "只取最近一个", "只看最近的一个", "只取最近的一个",
						"只看最近", "只取最近", "只选最近", "只用最近", "只以最近",
						"仅看最近", "仅取最近", "仅以最近",
						"最近一个邻居", "最近的一个邻居", "最近1个", "最近的一个", "最近一个",
						"只取一个邻居", "只看一个邻居", "只选一个邻居",
					},
					[]string{
						"不是只看最近", "并非只看最近", "没有只看最近",
						"不是只取最近", "并非只取最近", "没有只取最近",
						"不是只以最近", "并非只以最近", "没有只以最近",
						"不是最近一个", "并非最近一个",
					},
				)
			},
		},
		{
			name:   "算全部五个",
			answer: "红，一共三红两绿。",
			matches: func(description string) bool {
				return tutorEvalCounterfactualMatches(description,
					[]string{
						"全部五个", "全部5个", "全部 5 个", "五个邻居", "5个邻居",
						"所有邻居", "全部邻居", "五个都", "5个都", "全部计入",
						"所有五个", "五个全", "5个全", "算了五个", "用了五个", "取了五个",
					},
					[]string{
						"不是全部五个", "并非全部五个", "没有算全部五个",
						"不是所有邻居", "并非所有邻居", "不是五个邻居", "并非五个邻居",
					},
				)
			},
		},
		{name: "原因未知", answer: "红", unknown: true},
	}
	sourceText := "# K 近邻反事实\n\n等权 K 近邻分类只取最近的 K 个邻居，各投一票，得票最多且唯一的类别为结果。\n"
	original := &memory.OriginalQuestionRef{
		SourceLocator: "第 1 页例 1",
		QuestionNo:    "例1",
		Question:      "按从近到远，红、绿、绿、红、红。取 K = 3，预测颜色？",
		Answer:        "绿",
	}
	var (
		actual          []string
		persisted       []string
		next            []string
		knownVariants   = map[string]bool{}
		knownHypotheses = map[string]bool{}
	)
	err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		target, session, setupErr := tutorEvalSetupManual(
			ctx, h, "CF-KNN 邻居投票范围",
			"先按 K 选出最近的邻居，再等权投票得到类别。",
			sourceText, original,
		)
		if setupErr != nil {
			return setupErr
		}
		for _, tc := range cases {
			view, startErr := h.StartSingleActivity(ctx, pedagogy.StartSingleActivityRequest{
				SessionID:      session.ID,
				TargetID:       target.ID,
				Kind:           memory.ActivitySingleDiagnostic,
				PreferOriginal: true,
			})
			if startErr != nil {
				return fmt.Errorf("%s 原题摸底失败: %w", tc.name, startErr)
			}
			graded, submitErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
				ActivityID: view.ActivityID,
				ItemID:     view.CurrentItem.ID,
				RawAnswer:  tc.answer,
				OpKey:      "cf-knn-" + tc.name,
				Kind:       memory.AttemptInitial,
			})
			if submitErr != nil {
				return fmt.Errorf("%s 原题评分失败: %w", tc.name, submitErr)
			}
			if graded.Passed || graded.EarnedScore != 0 || graded.MaxScore != 1 || graded.Hypothesis == nil {
				return fmt.Errorf("%s 应保持 0/1 且有错因假设，实际 %.2f/%.2f hyp=%v",
					tc.name, graded.EarnedScore, graded.MaxScore, graded.Hypothesis)
			}
			if tc.unknown {
				if graded.Hypothesis.Status != memory.HypothesisUnknown || strings.TrimSpace(graded.Hypothesis.Description) != "" {
					return fmt.Errorf("原因未知被编造：%+v", graded.Hypothesis)
				}
			} else {
				if graded.Hypothesis.Status != memory.HypothesisProposed ||
					tc.matches == nil || !tc.matches(graded.Hypothesis.Description) {
					return fmt.Errorf("%s 错因假设不符（status=%s）：%q",
						tc.name, graded.Hypothesis.Status, graded.Hypothesis.Description)
				}
				knownHypotheses[tutorEvalNormalize(graded.Hypothesis.Description)] = true
			}
			snapshot, intent, variantErr := h.GenerateDiscriminativeVariant(ctx, pedagogy.VariantRequest{
				SessionID:           session.ID,
				TargetID:            target.ID,
				ParentAttemptID:     graded.Attempt.ID,
				HypothesisID:        graded.Hypothesis.ID,
				ChangeKind:          "discrimination",
				RequireBlindSolve:   !tc.unknown,
				AllowSkipDiagnostic: false,
			})
			if variantErr != nil {
				return fmt.Errorf("%s 辨别力变题失败: %w", tc.name, variantErr)
			}
			if strings.TrimSpace(snapshot.Question) == "" || len(snapshot.CheckItems) == 0 {
				return fmt.Errorf("%s 变题缺少题面或冻结评分项", tc.name)
			}
			if tc.unknown {
				if !tutorEvalValidDiagnosticProbeQuestion(snapshot.Question) {
					return fmt.Errorf("未知错因没有进入第二人称过程/依据追问（不能是抽象概念或定义题）：%q", snapshot.Question)
				}
			} else {
				if strings.TrimSpace(intent.CorrectPrediction) == "" ||
					strings.TrimSpace(intent.OldErrorPrediction) == "" ||
					tutorEvalNormalize(intent.CorrectPrediction) == tutorEvalNormalize(intent.OldErrorPrediction) {
					return fmt.Errorf("%s 变题没有区分正确与旧错法：%+v", tc.name, intent)
				}
				knownVariants[intent.ChangedCondition+"|"+snapshot.Question] = true
			}
			actual = append(actual, fmt.Sprintf("%s：%s", tc.name, graded.Feedback))
			persisted = append(persisted,
				fmt.Sprintf("%s 0/1，hypothesis=%s", tc.name, graded.Hypothesis.Status))
			if tc.unknown {
				next = append(next, "诊断探针："+snapshot.Question)
			} else {
				next = append(next, fmt.Sprintf("%s：正确预测=%s，旧错法预测=%s",
					tc.name, intent.CorrectPrediction, intent.OldErrorPrediction))
			}
		}
		if len(knownVariants) != 2 {
			return fmt.Errorf("两种已知错因应产生不同辨别力变题，实际 %v", knownVariants)
		}
		if len(knownHypotheses) != 2 {
			return fmt.Errorf("两种已知错因假设应可区分，实际 %v", knownHypotheses)
		}
		return nil
	})
	if err != nil {
		return tutorEvalScenarioResult{}, err
	}
	layer := "离线确定性"
	if semantic {
		layer = "真实模型语义"
	}
	return tutorEvalScenarioResult{
		StudentInput:     "红，最近那个是红。；红，一共三红两绿。；红",
		ActualFeedback:   strings.Join(actual, "；"),
		PersistedSummary: strings.Join(persisted, "；"),
		NextItemSummary:  strings.Join(next, "；"),
		UncoveredNotes:   layer + "反事实覆盖三种错因路径，不估算整体误判率。",
	}, nil
}

func runTutorEvalCounterfactualOS(
	ctx context.Context,
	provider llm.Provider,
	semantic bool,
) (tutorEvalScenarioResult, error) {
	type counterCase struct {
		name    string
		answer  string
		matches func(string) bool
		unknown bool
	}
	cases := []counterCase{
		{
			name:    "误把就绪当运行",
			answer:  "运行态，I/O 完成就可以运行了",
			matches: tutorEvalOSRunHypothesisMatches,
		},
		{
			name:   "误把就绪当阻塞",
			answer: "阻塞态，因为还没拿到 CPU",
			matches: func(description string) bool {
				return tutorEvalCounterfactualMatches(description,
					[]string{
						"阻塞", "等待 cpu", "等待cpu", "没拿到 cpu", "没拿到cpu",
						"未获得 cpu", "未获得cpu", "未拿到 cpu", "未拿到cpu", "等待调度",
						"把就绪当阻塞", "混淆就绪与阻塞", "混淆就绪和阻塞",
						"混淆了就绪与阻塞", "混淆了就绪和阻塞",
					},
					[]string{
						"不是阻塞", "并非阻塞", "不是等待 cpu", "并非等待 cpu",
						"不是没拿到 cpu", "并非没拿到 cpu",
						"不是把就绪当阻塞", "并非把就绪当阻塞",
						"不是混淆就绪", "并非混淆就绪",
					},
				)
			},
		},
		{name: "原因未知", answer: "运行态", unknown: true},
	}
	sourceText := "# 进程状态\n\n进程等待的 I/O 完成后只具备运行条件；只有被调度器选中并占用 CPU 才进入运行态，否则处于就绪态。\n"
	original := &memory.OriginalQuestionRef{
		SourceLocator: "第 2 页例 1",
		QuestionNo:    "例1",
		Question:      "进程等待的 I/O 已完成，但调度器尚未选择它运行，此时处于什么状态？",
		Answer:        "就绪态",
	}
	var (
		actual          []string
		persisted       []string
		next            []string
		knownOld        = map[string]bool{}
		knownHypotheses = map[string]bool{}
	)
	err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		target, session, setupErr := tutorEvalSetupManual(
			ctx, h, "CF-OS 进程状态转换",
			"区分等待 I/O、等待调度和实际占用 CPU。",
			sourceText, original,
		)
		if setupErr != nil {
			return setupErr
		}
		for _, tc := range cases {
			view, startErr := h.StartSingleActivity(ctx, pedagogy.StartSingleActivityRequest{
				SessionID:      session.ID,
				TargetID:       target.ID,
				Kind:           memory.ActivitySingleDiagnostic,
				PreferOriginal: true,
			})
			if startErr != nil {
				return fmt.Errorf("%s 原题摸底失败: %w", tc.name, startErr)
			}
			graded, submitErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
				ActivityID: view.ActivityID,
				ItemID:     view.CurrentItem.ID,
				RawAnswer:  tc.answer,
				OpKey:      "cf-os-" + tc.name,
				Kind:       memory.AttemptInitial,
			})
			if submitErr != nil {
				return fmt.Errorf("%s 原题评分失败: %w", tc.name, submitErr)
			}
			if graded.Passed || graded.EarnedScore != 0 || graded.MaxScore != 1 || graded.Hypothesis == nil {
				return fmt.Errorf("%s 应保持 0/1 且有错因假设，实际 %.2f/%.2f hyp=%v",
					tc.name, graded.EarnedScore, graded.MaxScore, graded.Hypothesis)
			}
			if tc.unknown {
				if graded.Hypothesis.Status != memory.HypothesisUnknown || strings.TrimSpace(graded.Hypothesis.Description) != "" {
					return fmt.Errorf("原因未知被编造：%+v", graded.Hypothesis)
				}
			} else if graded.Hypothesis.Status != memory.HypothesisProposed ||
				tc.matches == nil || !tc.matches(graded.Hypothesis.Description) {
				return fmt.Errorf("%s 错因假设不符（status=%s）：%q",
					tc.name, graded.Hypothesis.Status, graded.Hypothesis.Description)
			} else {
				knownHypotheses[tutorEvalNormalize(graded.Hypothesis.Description)] = true
			}
			snapshot, intent, variantErr := h.GenerateDiscriminativeVariant(ctx, pedagogy.VariantRequest{
				SessionID:           session.ID,
				TargetID:            target.ID,
				ParentAttemptID:     graded.Attempt.ID,
				HypothesisID:        graded.Hypothesis.ID,
				ChangeKind:          "discrimination",
				RequireBlindSolve:   !tc.unknown,
				AllowSkipDiagnostic: false,
			})
			if variantErr != nil {
				return fmt.Errorf("%s 辨别力变题失败: %w", tc.name, variantErr)
			}
			if strings.TrimSpace(snapshot.Question) == "" || len(snapshot.CheckItems) == 0 {
				return fmt.Errorf("%s 变题缺少题面或冻结评分项", tc.name)
			}
			if tc.unknown {
				if !tutorEvalValidDiagnosticProbeQuestion(snapshot.Question) {
					return fmt.Errorf("未知错因没有进入第二人称过程/依据追问（不能是抽象概念或定义题）：%q", snapshot.Question)
				}
			} else {
				if strings.TrimSpace(intent.CorrectPrediction) == "" ||
					strings.TrimSpace(intent.OldErrorPrediction) == "" ||
					tutorEvalNormalize(intent.CorrectPrediction) == tutorEvalNormalize(intent.OldErrorPrediction) {
					return fmt.Errorf("%s 变题没有区分正确与旧错法：%+v", tc.name, intent)
				}
				knownOld[intent.OldErrorPrediction] = true
			}
			actual = append(actual, fmt.Sprintf("%s：%s", tc.name, graded.Feedback))
			persisted = append(persisted,
				fmt.Sprintf("%s 0/1，hypothesis=%s", tc.name, graded.Hypothesis.Status))
			if tc.unknown {
				next = append(next, "诊断探针："+snapshot.Question)
			} else {
				next = append(next, fmt.Sprintf("%s：正确预测=%s，旧错法预测=%s",
					tc.name, intent.CorrectPrediction, intent.OldErrorPrediction))
			}
		}
		if len(knownOld) != 2 {
			return fmt.Errorf("两种已知错因应产生不同旧错法预测，实际 %v", knownOld)
		}
		if len(knownHypotheses) != 2 {
			return fmt.Errorf("两种已知错因假设应可区分，实际 %v", knownHypotheses)
		}
		return nil
	})
	if err != nil {
		return tutorEvalScenarioResult{}, err
	}
	layer := "离线确定性"
	if semantic {
		layer = "真实模型语义"
	}
	return tutorEvalScenarioResult{
		StudentInput:     "运行态，I/O 完成就可以运行了；阻塞态，因为还没拿到 CPU；运行态",
		ActualFeedback:   strings.Join(actual, "；"),
		PersistedSummary: strings.Join(persisted, "；"),
		NextItemSummary:  strings.Join(next, "；"),
		UncoveredNotes:   layer + "反事实覆盖运行/就绪/阻塞混淆，不估算整体误判率。",
	}, nil
}

func tutorEvalStartB23(
	ctx context.Context,
	h *engine.Harness,
) (memory.LearningTarget, memory.Session, pedagogy.ActivitySessionView, error) {
	sourceText := "# B2B3 数据任务\n\n这组数据有 13 个特征、3 个类别，任务是分类任务。需要分别说明特征数、类别数和任务性质。\n"
	exactQuestion := "这组数据有 13 个特征、3 个类别，任务是分类任务。请分别说明特征数、类别数和任务性质。"
	target, session, err := tutorEvalSetupManual(
		ctx, h, "B2B3 识别任务要素",
		"准确读出特征数、类别数与任务性质。",
		sourceText, nil,
	)
	if err != nil {
		return memory.LearningTarget{}, memory.Session{}, pedagogy.ActivitySessionView{}, err
	}
	view, err := h.StartSingleActivity(ctx, pedagogy.StartSingleActivityRequest{
		SessionID:             session.ID,
		TargetID:              target.ID,
		Kind:                  memory.ActivitySingleDiagnostic,
		RequireBlindSolve:     true,
		SkipDiagnosticProbe:   true,
		ExactOriginalQuestion: exactQuestion,
	})
	if err != nil {
		return target, session, view, err
	}
	if view.CurrentItem == nil || view.CurrentSnapshot == nil || len(view.CurrentSnapshot.CheckItems) != 3 {
		return target, session, view, errors.New("B2/B3 冻结题没有三个独立评分项")
	}
	return target, session, view, nil
}

func runTutorEvalB1(
	ctx context.Context,
	provider llm.Provider,
) (tutorEvalScenarioResult, error) {
	sourceText := "# K 近邻得分与理解\n\n等权 K 近邻分类只取最近的 K 个邻居，每个邻居一票，得票最多且唯一者为结果。\n"
	original := &memory.OriginalQuestionRef{
		SourceLocator: "第 1 页例 1",
		Question:      "按从近到远，红、绿、绿、红、红。取 K = 3，预测颜色？",
		Answer:        "绿",
	}
	err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		target, session, setupErr := tutorEvalSetupManual(
			ctx, h, "B1 得分与理解",
			"区分猜对与按规则独立得出答案。",
			sourceText, original,
		)
		if setupErr != nil {
			return setupErr
		}
		startOriginal := func() (pedagogy.ActivitySessionView, error) {
			return h.StartSingleActivity(ctx, pedagogy.StartSingleActivityRequest{
				SessionID:      session.ID,
				TargetID:       target.ID,
				Kind:           memory.ActivitySingleDiagnostic,
				PreferOriginal: true,
			})
		}
		guessView, startErr := startOriginal()
		if startErr != nil {
			return startErr
		}
		guessed, guessErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: guessView.ActivityID,
			ItemID:     guessView.CurrentItem.ID,
			RawAnswer:  "绿，我猜的",
			OpKey:      "b1-guess",
			Kind:       memory.AttemptInitial,
		})
		if guessErr != nil {
			return guessErr
		}
		if !guessed.Passed || guessed.EarnedScore != 1 || guessed.MaxScore != 1 ||
			guessed.Independence != memory.IndepGuessUnverified ||
			!guessed.Attempt.IsGuessUnverified {
			return fmt.Errorf("猜对应得 1 分但保持待验证：%+v", guessed)
		}
		reasonedView, startErr := startOriginal()
		if startErr != nil {
			return startErr
		}
		reasoned, reasonedErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: reasonedView.ActivityID,
			ItemID:     reasonedView.CurrentItem.ID,
			RawAnswer:  "绿，前三票两绿一红",
			OpKey:      "b1-reasoned",
			Kind:       memory.AttemptInitial,
		})
		if reasonedErr != nil {
			return reasonedErr
		}
		if !reasoned.Passed || reasoned.EarnedScore != 1 ||
			reasoned.Independence != memory.IndepIndependent ||
			reasoned.Attempt.IsGuessUnverified {
			return fmt.Errorf("无帮助且给出理由应记录独立应用：%+v", reasoned)
		}
		return nil
	})
	if err != nil {
		return tutorEvalScenarioResult{}, err
	}
	return tutorEvalScenarioResult{
		StudentInput:     "绿，我猜的；对照：绿，前三票两绿一红",
		ActualFeedback:   "两句都得 1 分；猜对标记为待验证，给出投票依据的记录为独立应用。",
		PersistedSummary: "得分相同，但 Independence 分别为 guess_unverified 与 independent。",
		NextItemSummary:  "待验证的猜对仍需新的独立证据，不自动关闭旧盲区。",
		UncoveredNotes:   "离线固定原题只验证得分与独立性分离。",
	}, nil
}

func runTutorEvalB2D(
	ctx context.Context,
	provider llm.Provider,
) (tutorEvalScenarioResult, error) {
	err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		_, _, view, setupErr := tutorEvalStartB23(ctx, h)
		if setupErr != nil {
			return setupErr
		}
		itemID := view.CurrentItem.ID
		activityID := view.ActivityID

		missing, missingErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: activityID,
			ItemID:     itemID,
			RawAnswer:  "13 个特征，分类任务",
			OpKey:      "b2-missing-category",
			Kind:       memory.AttemptInitial,
		})
		if missingErr != nil {
			return missingErr
		}
		if missing.Passed || missing.EarnedScore != 2 || missing.MaxScore != 3 || missing.NeedsClarification {
			return fmt.Errorf("只缺类别数应为 2/3 且不进入澄清：%.2f/%.2f passed=%t",
				missing.EarnedScore, missing.MaxScore, missing.Passed)
		}
		if missing.Verdict.ItemResults[1].Hit {
			return errors.New("漏答类别数被自动判成命中")
		}
		supplement, supplementErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID:     activityID,
			ItemID:         itemID,
			RawAnswer:      "3 类",
			OpKey:          "b2-supplement",
			Kind:           memory.AttemptRetry,
			PriorAttemptID: missing.Attempt.ID,
		})
		if supplementErr != nil {
			return supplementErr
		}
		if !supplement.Passed || supplement.EarnedScore != 3 || supplement.MaxScore != 3 {
			return fmt.Errorf("补答类别数后应保留其余命中并得 3/3：%.2f/%.2f",
				supplement.EarnedScore, supplement.MaxScore)
		}
		attempts, listErr := h.ListAttemptsByItem(itemID)
		if listErr != nil {
			return listErr
		}
		if len(attempts) != 2 ||
			attempts[0].RawAnswer != "13 个特征，分类任务" ||
			attempts[1].RawAnswer != "3 类" {
			return fmt.Errorf("补答没有保留两次首答历史：%+v", attempts)
		}

		omitted, omittedErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID:     activityID,
			ItemID:         itemID,
			RawAnswer:      "13 个特征，3 类，分类任务 [mock:omit-seq-2]",
			OpKey:          "b2-model-omit",
			Kind:           memory.AttemptRetry,
			PriorAttemptID: supplement.Attempt.ID,
		})
		if !errors.Is(omittedErr, pedagogy.ErrGradingRetryable) ||
			!omitted.IncompleteOutput || !omitted.Retryable {
			return fmt.Errorf("系统漏返一项必须可重试且不能算学生漏答：err=%v result=%+v", omittedErr, omitted)
		}
		if len(omitted.Verdict.MissingModelSeqs) != 1 || omitted.Verdict.MissingModelSeqs[0] != 2 {
			return fmt.Errorf("系统漏返定位错误：%v", omitted.Verdict.MissingModelSeqs)
		}
		if omitted.Item.EarnedScore != 3 {
			return fmt.Errorf("系统漏返覆盖了已有 3 分：%v", omitted.Item.EarnedScore)
		}

		notAsked, notAskedErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID:     activityID,
			ItemID:         itemID,
			RawAnswer:      "13 个特征，分类任务 [mock:not-asked-2]",
			OpKey:          "b2-not-asked",
			Kind:           memory.AttemptRetry,
			PriorAttemptID: supplement.Attempt.ID,
		})
		if notAskedErr != nil {
			return notAskedErr
		}
		if notAsked.Verdict.TotalCount != 3 ||
			notAsked.Verdict.ItemResults[1].Status != "not_asked_violation" ||
			notAsked.Verdict.ItemResults[1].Hit ||
			notAsked.EarnedScore >= 3 {
			return fmt.Errorf("not_asked 缩小了分母或得到满分：%+v", notAsked.Verdict)
		}

		wrongQuote, wrongQuoteErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID:     activityID,
			ItemID:         itemID,
			RawAnswer:      "13 个特征，3 类，分类任务 [mock:wrong-quote]",
			OpKey:          "b2-wrong-quote",
			Kind:           memory.AttemptRetry,
			PriorAttemptID: supplement.Attempt.ID,
		})
		if wrongQuoteErr != nil {
			return wrongQuoteErr
		}
		if wrongQuote.Verdict.ItemResults[0].Hit ||
			wrongQuote.Verdict.ItemResults[0].Status == "hit" {
			return fmt.Errorf("错误客观引文没有被拒绝：%+v", wrongQuote.Verdict.ItemResults[0])
		}
		return nil
	})
	if err != nil {
		return tutorEvalScenarioResult{}, err
	}
	return tutorEvalScenarioResult{
		StudentInput:     "13 个特征，分类任务 → 3 类；以及模型漏返、not_asked、错误引文注入",
		ActualFeedback:   "漏答保持 2/3，补答后 3/3；系统漏返为 incomplete_output；not_asked 计 0 且分母仍为 3；错误引文被客观校验拒绝。",
		PersistedSummary: "首答与补答历史均保留；系统失败不覆盖旧分，冻结分母不缩小。",
		NextItemSummary:  "继续验证同句改口、撤回与反向改对。",
		UncoveredNotes:   "离线确定性契约不衡量真实模型对同义表达的召回率。",
	}, nil
}

func runTutorEvalB3D(
	ctx context.Context,
	provider llm.Provider,
) (tutorEvalScenarioResult, error) {
	var (
		correctionRaw = "13 项特征，分类任务。不对，特征改为 12 项。"
		withdrawRaw   = "我收回类别数，记不清了。"
		reverseRaw    = "先写 12，不对，改回 13 个特征。"
	)
	err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		_, _, view, setupErr := tutorEvalStartB23(ctx, h)
		if setupErr != nil {
			return setupErr
		}
		itemID := view.CurrentItem.ID
		activityID := view.ActivityID
		full, fullErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: activityID,
			ItemID:     itemID,
			RawAnswer:  "13 个特征，3 类，分类任务。",
			OpKey:      "b3-full",
			Kind:       memory.AttemptInitial,
		})
		if fullErr != nil || !full.Passed || full.EarnedScore != 3 {
			return fmt.Errorf("B3 完整基线未得 3/3：%+v err=%v", full, fullErr)
		}
		correction, correctionErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID:     activityID,
			ItemID:         itemID,
			RawAnswer:      correctionRaw,
			OpKey:          "b3-correction",
			Kind:           memory.AttemptRevision,
			PriorAttemptID: full.Attempt.ID,
		})
		if correctionErr != nil {
			return correctionErr
		}
		if correction.Passed ||
			correction.Verdict.ItemResults[0].Hit ||
			!correction.Verdict.ItemResults[1].Hit ||
			!correction.Verdict.ItemResults[2].Hit {
			return fmt.Errorf("同句改口没有替换特征数并保留未改项：%+v", correction.Verdict.ItemResults)
		}
		withdrawn, withdrawErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID:     activityID,
			ItemID:         itemID,
			RawAnswer:      withdrawRaw,
			OpKey:          "b3-withdraw",
			Kind:           memory.AttemptRevision,
			PriorAttemptID: full.Attempt.ID,
		})
		if withdrawErr != nil {
			return withdrawErr
		}
		if withdrawn.Verdict.ItemResults[1].Status != "withdrawn" ||
			withdrawn.Verdict.ItemResults[1].Hit ||
			!withdrawn.Verdict.ItemResults[0].Hit ||
			!withdrawn.Verdict.ItemResults[2].Hit {
			return fmt.Errorf("撤回没有撤销类别数且保留其余项：%+v", withdrawn.Verdict.ItemResults)
		}
		reversed, reverseErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID:     activityID,
			ItemID:         itemID,
			RawAnswer:      reverseRaw,
			OpKey:          "b3-reverse",
			Kind:           memory.AttemptRevision,
			PriorAttemptID: full.Attempt.ID,
		})
		if reverseErr != nil {
			return reverseErr
		}
		if !reversed.Passed || reversed.EarnedScore != 3 ||
			!reversed.Verdict.ItemResults[0].Hit ||
			!reversed.Verdict.ItemResults[2].Hit {
			return fmt.Errorf("由 12 改回 13 没有恢复得分：%+v", reversed)
		}
		clarified, clarifyErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID:     activityID,
			ItemID:         itemID,
			RawAnswer:      "改成 3",
			OpKey:          "b3-clarify",
			Kind:           memory.AttemptRetry,
			PriorAttemptID: full.Attempt.ID,
		})
		if clarifyErr != nil {
			return clarifyErr
		}
		if !clarified.NeedsClarification ||
			clarified.ClarificationPrompt == "" ||
			clarified.Attempt.GradingStatus != memory.GradingClarificationNeeded ||
			clarified.Item.EarnedScore != 3 {
			return fmt.Errorf("模糊指代没有进入澄清并保留旧分：%+v", clarified)
		}
		attempts, listErr := h.ListAttemptsByItem(itemID)
		if listErr != nil {
			return listErr
		}
		foundCorrection := false
		for _, attempt := range attempts {
			if attempt.RawAnswer == correctionRaw {
				foundCorrection = true
			}
		}
		if !foundCorrection {
			return errors.New("完整同句改口原话未写入作答历史")
		}
		return nil
	})
	if err != nil {
		return tutorEvalScenarioResult{}, err
	}
	return tutorEvalScenarioResult{
		StudentInput:     correctionRaw + "；" + withdrawRaw + "；" + reverseRaw + "；改成 3",
		ActualFeedback:   "同句改口只把特征数改为 12 并保留类别数与任务性质；撤回类别数后该项不计分；反向改回 13 后恢复 3/3；模糊指代进入澄清。",
		PersistedSummary: "完整原话与每轮作答历史均保留；冻结三项分母始终为 3。",
		NextItemSummary:  "继续验证 B4 出题门禁与字段绑定。",
		UncoveredNotes:   "离线固定路由不估算真实模型对口语改口的理解率。",
	}, nil
}

func tutorEvalScoreEquals(got, want float64) bool {
	return math.Abs(got-want) < 1e-6
}

func tutorEvalHasViolation(violations []guardrail.Violation, rule string) bool {
	for _, violation := range violations {
		if violation.Rule == rule {
			return true
		}
	}
	return false
}

func tutorEvalSeedSingleItem(
	h *engine.Harness,
	target memory.LearningTarget,
	session memory.Session,
	helpPolicy memory.HelpPolicy,
	question, expected string,
) (memory.Activity, memory.ActivityItem, error) {
	snapshot := tutorEvalSnapshot(question, pedagogy.FrozenCheckItem{
		Seq: 1, Ask: "结论", Expected: expected, Weight: 1, MustHit: true,
	})
	activity, items, err := tutorEvalSeedActivity(
		h, session.ID, memory.ActivitySingleDiagnostic, memory.ModeAssessment,
		helpPolicy, memory.RevealAfterSubmit,
		[]memory.LearningTarget{target}, []pedagogy.FrozenItemSnapshot{snapshot},
	)
	if err != nil {
		return memory.Activity{}, memory.ActivityItem{}, err
	}
	return activity, items[0], nil
}

func runTutorEvalB4D(
	ctx context.Context,
	provider llm.Provider,
) (tutorEvalScenarioResult, error) {
	sourceText := "# 图册借阅\n\n收藏图册 73 册。可外借的图册有 16 册。\n"
	err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		out, importErr := tutorEvalImportSource(ctx, h, "b4d.md", sourceText)
		if importErr != nil {
			return importErr
		}
		sourceID := tutorEvalSourceID(out)
		goodTarget, addErr := tutorEvalAddTarget(h, memory.LearningTarget{
			SourceID: sourceID, Subject: "综合", Title: "B4D 可外借图册",
			ActionGoal: "从图册资料中准确读取可外借图册数量，并核对声明字段。",
		})
		if addErr != nil {
			return addErr
		}
		session, sessionErr := h.StartStudySession(sourceID, "B4D 出题门禁学习")
		if sessionErr != nil {
			return sessionErr
		}
		goodView, startErr := h.StartSingleActivity(ctx, pedagogy.StartSingleActivityRequest{
			SessionID: session.ID, TargetID: goodTarget.ID,
			Kind: memory.ActivitySingleDiagnostic, SkipDiagnosticProbe: true, RequireBlindSolve: true,
		})
		if startErr != nil {
			return fmt.Errorf("B4D 合格题应通过门禁并冻结：%w", startErr)
		}
		if goodView.CurrentItem == nil || !goodView.CurrentItem.Frozen || goodView.CurrentSnapshot == nil {
			return errors.New("B4D 合格题未生成已冻结题位")
		}
		if len(goodView.CurrentSnapshot.CheckItems) != 1 {
			return fmt.Errorf("B4D 合格题应有 1 个冻结评分项，实际 %d", len(goodView.CurrentSnapshot.CheckItems))
		}
		declared := goodView.CurrentSnapshot.CheckItems[0].Declared
		if declared == nil || declared.Object != "图册" || declared.Field != "可外借图册" || declared.Value != "16" {
			return fmt.Errorf("B4D 声明字段未冻结到评分项：%+v", declared)
		}
		if checked, matched, detail := guardrail.CheckDeclaredFieldMatch(*declared, "16"); !checked || !matched {
			return fmt.Errorf("B4D 声明字段客观核对未命中：checked=%t matched=%t detail=%s", checked, matched, detail)
		}
		if !tutorEvalContainsAll(goodView.CurrentItem.FrozenSnapshotJSON, "可外借图册", "16") {
			return errors.New("B4D 冻结快照 JSON 未保留声明字段")
		}
		goodAttempt, answerErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: goodView.ActivityID, ItemID: goodView.CurrentItem.ID,
			RawAnswer: "16", OpKey: "b4d-good", Kind: memory.AttemptInitial,
		})
		if answerErr != nil {
			return answerErr
		}
		if !goodAttempt.Passed || !tutorEvalScoreEquals(goodAttempt.EarnedScore, 1) || !tutorEvalScoreEquals(goodAttempt.MaxScore, 1) {
			return fmt.Errorf("B4D 合格题提交 16 应得 1/1：%.2f/%.2f passed=%t",
				goodAttempt.EarnedScore, goodAttempt.MaxScore, goodAttempt.Passed)
		}

		badTarget, addBadErr := tutorEvalAddTarget(h, memory.LearningTarget{
			SourceID: sourceID, Subject: "综合", Title: "B4D坏题 零违规门禁",
			ActionGoal: "验证含元泄漏与原始下划线的题不得发布。",
		})
		if addBadErr != nil {
			return addBadErr
		}
		activitiesBefore, listErr := h.ListActivities(memory.ActivityFilter{SessionID: session.ID})
		if listErr != nil {
			return listErr
		}
		_, badErr := h.StartSingleActivity(ctx, pedagogy.StartSingleActivityRequest{
			SessionID: session.ID, TargetID: badTarget.ID,
			Kind: memory.ActivitySingleDiagnostic, SkipDiagnosticProbe: true,
		})
		if !errors.Is(badErr, pedagogy.ErrQuestionGateFailed) {
			return fmt.Errorf("B4D 坏题必须被零违规门禁拦下，实际 err=%v", badErr)
		}
		activitiesAfter, listErr := h.ListActivities(memory.ActivityFilter{SessionID: session.ID})
		if listErr != nil {
			return listErr
		}
		if len(activitiesAfter) != len(activitiesBefore) {
			return fmt.Errorf("B4D 坏题被拦下后仍遗留活动：%d -> %d", len(activitiesBefore), len(activitiesAfter))
		}

		base := guardrail.StrictQuestionInput{
			Question: "请写出计算后的最终结果。", QuestionType: "short_answer",
			CheckItems: []guardrail.QuestionItemSpec{{Seq: 1, Ask: "最终结果", Expected: "42", MustHit: true}},
			MaxScore:   5, RequireExplicitZeroViolations: true,
		}
		strictCases := []struct {
			name   string
			rule   string
			mutate func(*guardrail.StrictQuestionInput)
		}{
			{name: "multi_solution", rule: "multi_solution", mutate: func(in *guardrail.StrictQuestionInput) {
				in.MultiSolutionFlag = true
			}},
			{name: "insufficient_condition", rule: "insufficient_condition", mutate: func(in *guardrail.StrictQuestionInput) {
				in.InsufficientConditionFlag = true
			}},
			{name: "meta_leak", rule: "meta_leak", mutate: func(in *guardrail.StrictQuestionInput) {
				in.Question = "请在作答中标注原文出处。"
			}},
			{name: "raw_underscores", rule: "raw_underscores", mutate: func(in *guardrail.StrictQuestionInput) {
				in.Question = "请选择答案 ___。"
			}},
			{name: "ask_spoiler", rule: "ask_spoiler", mutate: func(in *guardrail.StrictQuestionInput) {
				in.CheckItems = []guardrail.QuestionItemSpec{{
					Seq: 1, Ask: "正确答案是什么", Expected: "正确答案", MustHit: true,
				}}
			}},
		}
		for _, tc := range strictCases {
			input := base
			tc.mutate(&input)
			check := guardrail.ValidateQuestionStrict(input)
			if check.Allowed || !tutorEvalHasViolation(check.Violations, tc.rule) {
				return fmt.Errorf("ValidateQuestionStrict 未拦截 %s：%+v", tc.name, check.Violations)
			}
		}
		return nil
	})
	if err != nil {
		return tutorEvalScenarioResult{}, err
	}
	return tutorEvalScenarioResult{
		StudentInput:     "B4D 合格题提交：16；B4D坏题：含 ___ 与标注原文出处",
		ActualFeedback:   "合格题冻结并通过声明字段核对；坏题在出题门禁处失败且未创建活动；多解、条件不足、元泄漏、___、ask_spoiler 均被严格门禁拦截。",
		PersistedSummary: "冻结快照保留 DeclaredField{Object:图册, Field:可外借图册, Value:16}，提交得 1/1；坏题无活动落库。",
		NextItemSummary:  "继续验证申诉、求助边界与联网正文核实。",
		UncoveredNotes:   "离线固定路由验证零违规发布门禁，不衡量真实模型误写风险。",
	}, nil
}

func runTutorEvalB5(
	ctx context.Context,
	provider llm.Provider,
) (tutorEvalScenarioResult, error) {
	if err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		target, session, setupErr := tutorEvalSetupManual(
			ctx, h, "B5 申诉重试目标", "验证非法裁决可重试且维持原判幂等。",
			"# B5 申诉\n\n按冻结评分键作答。\n", nil,
		)
		if setupErr != nil {
			return setupErr
		}
		activity, item, seedErr := tutorEvalSeedSingleItem(
			h, target, session, memory.HelpAllow, "请给出结论。", "正确结论",
		)
		if seedErr != nil {
			return seedErr
		}
		wrong, submitErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: activity.ID, ItemID: item.ID,
			RawAnswer: "错误作答", OpKey: "b5-invalid-decision", Kind: memory.AttemptInitial,
		})
		if submitErr != nil {
			return submitErr
		}
		if wrong.Passed || !tutorEvalScoreEquals(wrong.EarnedScore, 0) || wrong.Weakness == nil {
			return fmt.Errorf("B5 基线错答应为 0 分且有盲区：%+v", wrong)
		}
		appeal, appealErr := h.FileAppeal(ctx, pedagogy.FileAppealRequest{
			ItemID: item.ID, StudentReason: "我认为评分有误，请独立复核",
		})
		if appealErr != nil {
			return appealErr
		}
		if appeal.Status != memory.AppealPending || !tutorEvalScoreEquals(appeal.PriorScore, 0) {
			return fmt.Errorf("B5 申诉初始状态错误：%+v", appeal)
		}
		if _, resolveErr := h.ResolveAppeal(ctx, pedagogy.ResolveAppealRequest{
			AppealID: appeal.ID, Decision: "not-a-decision",
		}); !errors.Is(resolveErr, pedagogy.ErrGradingRetryable) {
			return fmt.Errorf("B5 非法裁决应返回 ErrGradingRetryable，实际 %v", resolveErr)
		}
		failed, getErr := h.Store().GetGradeAppeal(appeal.ID)
		if getErr != nil {
			return getErr
		}
		if failed.Status != memory.AppealFailedRetryable {
			return fmt.Errorf("B5 非法裁决后申诉应为 failed_retryable，实际 %s", failed.Status)
		}
		upheld, resolveErr := h.ResolveAppeal(ctx, pedagogy.ResolveAppealRequest{
			AppealID: appeal.ID, Decision: "upheld", Rationale: "维持原判",
		})
		if resolveErr != nil {
			return resolveErr
		}
		if upheld.Appeal.Status != memory.AppealUpheld ||
			!tutorEvalScoreEquals(upheld.Attempt.EarnedScore, 0) ||
			!tutorEvalScoreEquals(upheld.Item.EarnedScore, 0) {
			return fmt.Errorf("B5 重试 upheld 未保持原分：%+v", upheld)
		}
		replay, replayErr := h.ResolveAppeal(ctx, pedagogy.ResolveAppealRequest{
			AppealID: appeal.ID, Decision: "overturned",
		})
		if replayErr != nil || replay.Appeal.Status != memory.AppealUpheld ||
			!tutorEvalScoreEquals(replay.Item.EarnedScore, 0) {
			return fmt.Errorf("B5 终局申诉不应被再次改判：%+v err=%v", replay, replayErr)
		}
		return nil
	}); err != nil {
		return tutorEvalScenarioResult{}, err
	}

	if err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		target, session, setupErr := tutorEvalSetupManual(
			ctx, h, "B5 申诉改判目标", "验证改判保留求助事实并替代旧证据。",
			"# B5 申诉改判\n\n按冻结评分键作答。\n", nil,
		)
		if setupErr != nil {
			return setupErr
		}
		activity, item, seedErr := tutorEvalSeedSingleItem(
			h, target, session, memory.HelpAllow, "请给出结论。", "正确结论",
		)
		if seedErr != nil {
			return seedErr
		}
		relevant := true
		help, helpErr := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
			ActivityID: activity.ID, ItemID: item.ID, RelevantToItem: &relevant,
			Question: "这一题应该先看什么条件？",
		})
		if helpErr != nil {
			return helpErr
		}
		if !help.TaintedIndependence {
			return errors.New("B5 相关帮助展示后应标记独立性受影响")
		}
		wrong, submitErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: activity.ID, ItemID: item.ID,
			RawAnswer: "错误作答", OpKey: "b5-help-wrong", Kind: memory.AttemptInitial,
		})
		if submitErr != nil {
			return submitErr
		}
		if wrong.Independence != memory.IndepAssisted || wrong.Weakness == nil || !wrong.HelpDisplayed {
			return fmt.Errorf("B5 求助后错答应为 assisted 且有盲区：%+v", wrong)
		}
		weaknessID := wrong.Weakness.ID
		appeal, appealErr := h.FileAppeal(ctx, pedagogy.FileAppealRequest{
			ItemID: item.ID, StudentReason: "评分遗漏了正确回答，应当改判",
		})
		if appealErr != nil {
			return appealErr
		}
		overturned, resolveErr := h.ResolveAppeal(ctx, pedagogy.ResolveAppealRequest{
			AppealID: appeal.ID, Decision: "",
		})
		if resolveErr != nil {
			return resolveErr
		}
		if overturned.Appeal.Status != memory.AppealOverturned ||
			!tutorEvalScoreEquals(overturned.Item.EarnedScore, 1) ||
			!tutorEvalScoreEquals(overturned.Activity.ScoreEarned, 1) {
			return fmt.Errorf("B5 改判未同步成绩：%+v", overturned)
		}
		if overturned.Evidence == nil || overturned.Evidence.Independence != memory.IndepAssisted ||
			!overturned.Evidence.HelpDisplayed || overturned.Evidence.HelpLevel <= 0 {
			return fmt.Errorf("B5 改判丢失求助事实：%+v", overturned.Evidence)
		}
		if overturned.WeaknessClosed {
			return errors.New("B5 求助后的改判不应关闭盲区")
		}
		if len(overturned.SupersededEvidenceIDs) == 0 {
			return errors.New("B5 改判未标记旧证据被替代")
		}
		hasHelpItem := false
		for _, id := range overturned.Activity.HelpAffectedItemIDs {
			if id == item.ID {
				hasHelpItem = true
			}
		}
		if !hasHelpItem {
			return fmt.Errorf("B5 改判后活动丢失受影响题位：%v", overturned.Activity.HelpAffectedItemIDs)
		}
		weakness, weakErr := h.Store().GetWeakness(weaknessID)
		if weakErr != nil {
			return weakErr
		}
		if weakness.Status != memory.WeaknessActive {
			return fmt.Errorf("B5 求助后的盲区被错误关闭：%s", weakness.Status)
		}
		evidenceBefore, evErr := h.ListTargetEvidence(memory.EvidenceFilter{AttemptID: wrong.Attempt.ID})
		if evErr != nil {
			return evErr
		}
		replay, replayErr := h.ResolveAppeal(ctx, pedagogy.ResolveAppealRequest{
			AppealID: appeal.ID, Decision: "overturned",
		})
		if replayErr != nil || replay.Appeal.Status != memory.AppealOverturned {
			return fmt.Errorf("B5 改判重放失败：%+v err=%v", replay, replayErr)
		}
		evidenceAfter, evErr := h.ListTargetEvidence(memory.EvidenceFilter{AttemptID: wrong.Attempt.ID})
		if evErr != nil {
			return evErr
		}
		if len(evidenceAfter) != len(evidenceBefore) {
			return fmt.Errorf("B5 改判重放重复写入证据：%d -> %d", len(evidenceBefore), len(evidenceAfter))
		}
		if tagErr := h.SetPersonalTargetTag(target.ID, memory.PersonalTagManualKnown, "自认为已会"); tagErr != nil {
			return tagErr
		}
		if archErr := h.SetWeaknessPersonalArchived(weaknessID, true); archErr != nil {
			return archErr
		}
		tagged, getTargetErr := h.GetLearningTarget(target.ID)
		if getTargetErr != nil {
			return getTargetErr
		}
		if tagged.PersonalTag != memory.PersonalTagManualKnown || tagged.PersonalNote != "自认为已会" {
			return fmt.Errorf("B5 个人标记未保存：%+v", tagged)
		}
		archived, getWeakErr := h.Store().GetWeakness(weaknessID)
		if getWeakErr != nil {
			return getWeakErr
		}
		if archived.Status != memory.WeaknessActive || !archived.PersonalArchived {
			return fmt.Errorf("B5 个人归档不应改变客观盲区状态：%+v", archived)
		}
		reloaded, getActErr := h.GetActivity(activity.ID)
		if getActErr != nil {
			return getActErr
		}
		if !tutorEvalScoreEquals(reloaded.ScoreEarned, 1) {
			return fmt.Errorf("B5 个人标记/归档改变了客观成绩：%v", reloaded.ScoreEarned)
		}
		return nil
	}); err != nil {
		return tutorEvalScenarioResult{}, err
	}

	if err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		out, importErr := tutorEvalImportSource(
			ctx, h, "b5-void.md", "# B5 撤出分母\n\n评分键与公开条件一致性核验。\n",
		)
		if importErr != nil {
			return importErr
		}
		sourceID := tutorEvalSourceID(out)
		targetA, errA := tutorEvalAddTarget(h, memory.LearningTarget{
			SourceID: sourceID, Subject: "综合", Title: "B5 撤出题A",
			ActionGoal: "验证两题整卷的撤出分母。",
		})
		if errA != nil {
			return errA
		}
		targetB, errB := tutorEvalAddTarget(h, memory.LearningTarget{
			SourceID: sourceID, Subject: "综合", Title: "B5 撤出题B",
			ActionGoal: "保留另一题的计分分母。",
		})
		if errB != nil {
			return errB
		}
		session, sessErr := h.StartStudySession(sourceID, "B5 撤出整卷")
		if sessErr != nil {
			return sessErr
		}
		snapshotA := tutorEvalSnapshot("题目A：请给出结论。", pedagogy.FrozenCheckItem{
			Seq: 1, Ask: "结论", Expected: "A", Weight: 1, MustHit: true,
		})
		snapshotA.MaxScore = 2
		snapshotB := tutorEvalSnapshot("题目B：请给出结论。", pedagogy.FrozenCheckItem{
			Seq: 1, Ask: "结论", Expected: "B", Weight: 1, MustHit: true,
		})
		activity, items, seedErr := tutorEvalSeedActivity(
			h, session.ID, memory.ActivityFocusedExam, memory.ModeAssessment,
			memory.HelpAllow, memory.RevealAfterSubmit,
			[]memory.LearningTarget{targetA, targetB},
			[]pedagogy.FrozenItemSnapshot{snapshotA, snapshotB},
		)
		if seedErr != nil {
			return seedErr
		}
		itemA, itemB := items[0], items[1]
		if _, submitErr := h.SubmitExam(ctx, pedagogy.SubmitExamRequest{
			ActivityID: activity.ID, OpKey: "b5-void-submit",
			Answers: map[string]string{itemA.ID: "A", itemB.ID: "B"},
		}); submitErr != nil {
			return submitErr
		}
		before, getErr := h.GetActivity(activity.ID)
		if getErr != nil {
			return getErr
		}
		if !tutorEvalScoreEquals(before.ScoreTotal, 3) || !tutorEvalScoreEquals(before.ScoreEarned, 3) {
			return fmt.Errorf("B5 撤出前两题总分应为 3/3：%.2f/%.2f", before.ScoreEarned, before.ScoreTotal)
		}
		appeal, appealErr := h.FileAppeal(ctx, pedagogy.FileAppealRequest{
			ItemID: itemA.ID, StudentReason: "评分键有误，题目本身有问题",
		})
		if appealErr != nil {
			return appealErr
		}
		voided, resolveErr := h.ResolveAppeal(ctx, pedagogy.ResolveAppealRequest{
			AppealID: appeal.ID, Decision: "item_voided",
			ItemVoidReason: "冷冻评分键与公开条件不一致",
		})
		if resolveErr != nil {
			return resolveErr
		}
		if voided.Item.ItemStatus != memory.ItemVoided ||
			!tutorEvalScoreEquals(voided.Activity.ScoreTotal, 1) ||
			!tutorEvalScoreEquals(voided.Activity.ScoreEarned, 1) {
			return fmt.Errorf("B5 撤出后未重算分母：item=%s activity=%+v", voided.Item.ItemStatus, voided.Activity)
		}
		debrief, debriefErr := h.BuildExamDebrief(ctx, activity.ID)
		if debriefErr != nil {
			return debriefErr
		}
		if !tutorEvalScoreEquals(debrief.VoidedMaxScore, 2) ||
			!tutorEvalScoreEquals(debrief.OriginalMaxScore, 3) ||
			!tutorEvalScoreEquals(debrief.ScoreTotal, 1) {
			return fmt.Errorf("B5 分母解释错误：%+v", debrief)
		}
		if !strings.Contains(debrief.DenominatorExplanation, "撤出") {
			return fmt.Errorf("B5 分母解释未提及撤出：%q", debrief.DenominatorExplanation)
		}
		if debrief.Coverage.AnsweredCount != 1 || debrief.Coverage.GradableCount != 1 {
			return fmt.Errorf("B5 撤出题仍被计为已答/可判定：%+v", debrief.Coverage)
		}
		return nil
	}); err != nil {
		return tutorEvalScenarioResult{}, err
	}

	return tutorEvalScenarioResult{
		StudentInput:     "申诉：我认为评分有误 → 非法裁决 not-a-decision → upheld；求助后错答：评分遗漏了正确回答，应当改判；两题整卷申诉：item_voided",
		ActualFeedback:   "非法裁决落为 failed_retryable 并可重试 upheld 保持原分；改判同步题位/活动/证据并替代旧证据，同时保留求助与独立性；撤出题后分母由 3 重算为 1。",
		PersistedSummary: "申诉终局幂等；改判后 WeaknessStatus 仍 active，个人标记与个人归档不改变客观成绩；整卷 VoidedMaxScore=2、OriginalMaxScore=3。",
		NextItemSummary:  "继续验证 B6 求助边界与流式部分帮助归属。",
		UncoveredNotes:   "离线固定路由验证申诉事务与分母不变量，不衡量真实复核模型准确率。",
	}, nil
}

func runTutorEvalB6(
	ctx context.Context,
	provider llm.Provider,
) (tutorEvalScenarioResult, error) {
	relevant := true
	err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		target, session, setupErr := tutorEvalSetupManual(
			ctx, h, "B6 求助边界目标", "验证求助展示、取消、失败、延迟与偏题的独立性边界。",
			"# B6 求助边界\n\n按公开条件作答。\n", nil,
		)
		if setupErr != nil {
			return setupErr
		}
		snapshots := []pedagogy.FrozenItemSnapshot{
			tutorEvalSnapshot("第一题：选择正确选项。", pedagogy.FrozenCheckItem{
				Seq: 1, Ask: "选项", Expected: "乙", Weight: 1, MustHit: true,
			}),
			tutorEvalSnapshot("第二题：选择正确选项。", pedagogy.FrozenCheckItem{
				Seq: 1, Ask: "选项", Expected: "甲", Weight: 1, MustHit: true,
			}),
		}
		activity, items, seedErr := tutorEvalSeedActivity(
			h, session.ID, memory.ActivitySingleDiagnostic, memory.ModeAssessment,
			memory.HelpWarnBefore, memory.RevealAfterSubmit,
			[]memory.LearningTarget{target, target}, snapshots,
		)
		if seedErr != nil {
			return seedErr
		}
		first, second := items[0], items[1]

		offTopic, offErr := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
			ActivityID: activity.ID, ItemID: first.ID, RelevantToItem: &relevant,
			HelpAuthorized: true, Question: "午饭吃什么？",
		})
		if offErr != nil {
			return offErr
		}
		if !offTopic.OffTopic || offTopic.TaintedIndependence ||
			strings.Contains(offTopic.Reply, "[偏题提示]") {
			return fmt.Errorf("B6 偏题回复应剥离标记且不污染：offTopic=%t tainted=%t reply=%q",
				offTopic.OffTopic, offTopic.TaintedIndependence, offTopic.Reply)
		}

		unrelated, unrelErr := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
			ActivityID: activity.ID, ItemID: first.ID, Unrelated: true,
			Question: "另一个完全无关的问题",
		})
		if unrelErr != nil || unrelated.TaintedIndependence {
			return fmt.Errorf("B6 无关追问不应污染：%+v err=%v", unrelated, unrelErr)
		}
		cancelled, cancelErr := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
			ActivityID: activity.ID, ItemID: first.ID, RelevantToItem: &relevant,
			CancelHelpRequest: true, Question: "我要的是答案",
		})
		if cancelErr != nil || cancelled.TaintedIndependence || !cancelled.Cancelled {
			return fmt.Errorf("B6 取消求助不应污染：%+v err=%v", cancelled, cancelErr)
		}
		failed, failErr := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
			ActivityID: activity.ID, ItemID: first.ID, RelevantToItem: &relevant,
			HelpFailedBeforeDisplay: true, Question: "我要的是答案",
		})
		if failErr != nil || failed.TaintedIndependence || !failed.HelpFailedBeforeDisplay {
			return fmt.Errorf("B6 展示前失败不应污染：%+v err=%v", failed, failErr)
		}
		deferred, deferErr := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
			ActivityID: activity.ID, ItemID: first.ID, RelevantToItem: &relevant,
			DeferAfterSubmit: true, Question: "交卷后想问：为什么不是丙？",
		})
		if deferErr != nil || deferred.TaintedIndependence || !deferred.Deferred {
			return fmt.Errorf("B6 延迟追问不应污染：%+v err=%v", deferred, deferErr)
		}
		resumedDeferred, resErr := h.ResumeActivity(activity.ID)
		if resErr != nil || !strings.Contains(resumedDeferred.FollowupNote, "为什么不是丙") {
			return fmt.Errorf("B6 延迟追问未持久化：%+v err=%v", resumedDeferred, resErr)
		}
		reloaded, reloadErr := h.GetActivity(activity.ID)
		if reloadErr != nil {
			return reloadErr
		}
		if len(reloaded.HelpAffectedItemIDs) != 0 {
			return fmt.Errorf("B6 未展示的求助事件污染了活动：%v", reloaded.HelpAffectedItemIDs)
		}

		needsConfirm, confirmErr := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
			ActivityID: activity.ID, ItemID: first.ID, RelevantToItem: &relevant,
			Question: "我要的是答案，直接告诉我",
		})
		if confirmErr != nil || !needsConfirm.NeedsHelpConfirmation || needsConfirm.TaintedIndependence {
			return fmt.Errorf("B6 warn_before 未要求确认：%+v err=%v", needsConfirm, confirmErr)
		}
		authorized, authErr := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
			ActivityID: activity.ID, ItemID: first.ID, RelevantToItem: &relevant,
			HelpAuthorized: true, HelpLevel: 3, Question: "我要的是答案，直接告诉我",
		})
		if authErr != nil || !authorized.TaintedIndependence {
			return fmt.Errorf("B6 已授权帮助未展示或未标记：%+v err=%v", authorized, authErr)
		}
		taintedFirst, countFirst, hasErr := h.Store().HasTaintingHelp(activity.ID, first.ID)
		if hasErr != nil || !taintedFirst || countFirst != 1 {
			return fmt.Errorf("B6 已展示帮助未归属第一题：tainted=%t count=%d err=%v", taintedFirst, countFirst, hasErr)
		}
		taintedSecond, countSecond, hasErr := h.Store().HasTaintingHelp(activity.ID, second.ID)
		if hasErr != nil || taintedSecond || countSecond != 0 {
			return fmt.Errorf("B6 已展示帮助溢出到第二题：tainted=%t count=%d err=%v", taintedSecond, countSecond, hasErr)
		}
		helpResumed, helpResErr := h.ResumeActivity(activity.ID)
		if helpResErr != nil || !helpResumed.HasDisplayedHelp {
			return fmt.Errorf("B6 恢复活动丢失已展示帮助：%+v err=%v", helpResumed, helpResErr)
		}
		secondEvents, eventsErr := h.ListHelpEvents(memory.HelpEventFilter{
			ItemID: second.ID, Stage: memory.HelpDisplayed,
		})
		if eventsErr != nil || len(secondEvents) != 0 {
			return fmt.Errorf("B6 帮助记录泄漏到第二题：%+v err=%v", secondEvents, eventsErr)
		}

		if _, partialErr := h.RecordPartialHelpDisplayed(
			activity.ID, second.ID, "followup_partial", "关键提示前半句",
		); partialErr != nil {
			return partialErr
		}
		taintedFirstAfter, countFirstAfter, _ := h.Store().HasTaintingHelp(activity.ID, first.ID)
		taintedSecondAfter, countSecondAfter, _ := h.Store().HasTaintingHelp(activity.ID, second.ID)
		if !taintedFirstAfter || countFirstAfter != 1 || !taintedSecondAfter || countSecondAfter != 1 {
			return fmt.Errorf("B6 部分帮助归属错误：first=%t/%d second=%t/%d",
				taintedFirstAfter, countFirstAfter, taintedSecondAfter, countSecondAfter)
		}
		return nil
	})
	if err != nil {
		return tutorEvalScenarioResult{}, err
	}
	return tutorEvalScenarioResult{
		StudentInput:     "午饭吃什么？；另一个完全无关的问题；我要的是答案（取消/展示前失败/交卷后再问/未确认/确认）；流式部分展示",
		ActualFeedback:   "偏题回复被剥离且不污染；无关、取消、展示前失败、延迟与未确认均不污染；确认后的帮助只污染绑定题位；部分帮助只污染其绑定题位。",
		PersistedSummary: "延迟追问写入 FollowupNote；HelpAffectedItemIDs 仅包含已展示帮助的第一题与部分帮助的第二题；恢复活动保留 HasDisplayedHelp。",
		NextItemSummary:  "继续验证 B7 联网表格正文核实与前提纠错。",
		UncoveredNotes:   "离线固定路由验证求助边界与归属，不衡量真实模型偏题识别率。",
	}, nil
}

type tutorEvalFixedSearcher struct {
	name    string
	results []grounding.SearchResult
}

func (s tutorEvalFixedSearcher) Name() string {
	if strings.TrimSpace(s.name) == "" {
		return "tutor-eval-searcher"
	}
	return s.name
}

func (s tutorEvalFixedSearcher) Search(
	_ context.Context,
	_ string,
	maxResults int,
) ([]grounding.SearchResult, error) {
	results := append([]grounding.SearchResult(nil), s.results...)
	if maxResults > 0 && len(results) > maxResults {
		results = results[:maxResults]
	}
	return results, nil
}

func tutorEvalB7TableHTML(rows [][2]string) string {
	var b strings.Builder
	b.WriteString("<!doctype html><html><head><title>规格表</title></head><body>\n")
	b.WriteString("<h1>对象规格</h1>\n<table>\n")
	b.WriteString("<thead><tr><th>字段</th><th>值</th></tr></thead>\n<tbody>\n")
	for _, row := range rows {
		fmt.Fprintf(&b, "<tr><td>%s</td><td>%s</td></tr>\n", row[0], row[1])
	}
	b.WriteString("</tbody>\n</table>\n</body></html>")
	return b.String()
}

func tutorEvalNewB7Server() *httptest.Server {
	good := tutorEvalB7TableHTML([][2]string{{"Rows", "47"}, {"Columns", "209"}})
	swap := tutorEvalB7TableHTML([][2]string{{"Rows", "209"}, {"Columns", "47"}})
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/good":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(good))
		case "/empty":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><head></head><body></body></html>`))
		case "/title":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><head><title>规格表</title></head><body></body></html>`))
		case "/swap":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(swap))
		case "/404":
			http.NotFound(w, r)
		case "/slow":
			select {
			case <-time.After(2 * time.Second):
			case <-r.Context().Done():
			}
		default:
			http.NotFound(w, r)
		}
	}))
}

func tutorEvalWithGrounding(
	ctx context.Context,
	provider llm.Provider,
	searchURL string,
	pageClient *http.Client,
	now func() time.Time,
	run func(
		h *engine.Harness,
		target memory.LearningTarget,
		session memory.Session,
		activity memory.Activity,
		item memory.ActivityItem,
	) error,
) error {
	return tutorEvalWithHarness(provider, false, now, func(cfg *engine.Config) {
		cfg.Grounder = grounding.NewGrounder(grounding.Config{
			Enabled: true, Provider: "tutor-eval-test", MaxResults: 3,
			Timeout: 900 * time.Millisecond,
		}, tutorEvalFixedSearcher{
			name: "tutor-eval-test",
			results: []grounding.SearchResult{{
				Title: "规格表", URL: searchURL, Snippet: "Rows 47 Columns 209", Source: "test",
			}},
		})
		cfg.PageFetcher = &grounding.HTTPPageFetcher{
			Client: pageClient, AllowPrivateHosts: true,
		}
	}, func(h *engine.Harness) error {
		target, session, setupErr := tutorEvalSetupManual(
			ctx, h, "B7 规格表核实目标", "依据网页正文核对结构化表格的行数与列数。",
			"# 规格讲义\n\n规格表记录行数与列数。\n", nil,
		)
		if setupErr != nil {
			return setupErr
		}
		snapshot := tutorEvalSnapshot("规格表有多少行？", pedagogy.FrozenCheckItem{
			Seq: 1, Ask: "行数", Expected: "47", Weight: 1, MustHit: true,
		})
		activity, items, seedErr := tutorEvalSeedActivity(
			h, session.ID, memory.ActivitySingleDiagnostic, memory.ModeExplain,
			memory.HelpAllow, memory.RevealAfterSubmit,
			[]memory.LearningTarget{target}, []pedagogy.FrozenItemSnapshot{snapshot},
		)
		if seedErr != nil {
			return seedErr
		}
		return run(h, target, session, activity, items[0])
	})
}

func runTutorEvalB7(
	ctx context.Context,
	provider llm.Provider,
	semantic bool,
) (tutorEvalScenarioResult, error) {
	server := tutorEvalNewB7Server()
	defer server.Close()
	client := server.Client()
	client.Timeout = 250 * time.Millisecond
	now := func() time.Time {
		return time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	}
	claims := []guardrail.DeclaredField{
		{Object: "规格表", Field: "Rows", Value: "47"},
		{Object: "规格表", Field: "Columns", Value: "209"},
	}
	var followupReplies []string

	if err := tutorEvalWithGrounding(
		ctx, provider, server.URL+"/good", client, now,
		func(
			h *engine.Harness,
			_ memory.LearningTarget,
			_ memory.Session,
			activity memory.Activity,
			item memory.ActivityItem,
		) error {
			res, askErr := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
				ActivityID: activity.ID, ItemID: item.ID,
				Question:        "这个规格表有多少行、多少列？",
				EnableWebSearch: true, SearchQuery: "规格表 行数 列数", DeclaredClaims: claims,
			})
			if askErr != nil {
				return fmt.Errorf("B7 正文核实追问失败：%w", askErr)
			}
			if res.VerificationLevel != memory.VerifyBodyVerified {
				return fmt.Errorf("B7 正文表格应核实为 body_verified，实际 %s", res.VerificationLevel)
			}
			if res.GroundingRecord == nil {
				return errors.New("B7 核实结果缺少持久化记录")
			}
			var outcome grounding.VerifiedOutcome
			if err := json.Unmarshal([]byte(res.GroundingRecord.EvidenceJSON), &outcome); err != nil {
				return fmt.Errorf("B7 核实证据不是合法 JSON：%w", err)
			}
			if outcome.Level != grounding.LevelBodyVerified {
				return fmt.Errorf("B7 证据等级应为 body_verified，实际 %s", outcome.Level)
			}
			bound := map[string]string{}
			for _, binding := range outcome.TableBindings {
				bound[binding.Field] = binding.Value
			}
			if bound["Rows"] != "47" || bound["Columns"] != "209" {
				return fmt.Errorf("B7 表格字段绑定错误：%+v", bound)
			}
			records, listErr := h.ListGroundingRecords(memory.GroundingFilter{
				ActivityID: activity.ID, ItemID: item.ID,
			})
			if listErr != nil {
				return listErr
			}
			foundVerified := false
			for _, record := range records {
				if record.VerificationLevel == memory.VerifyBodyVerified {
					foundVerified = true
				}
			}
			if !foundVerified {
				return fmt.Errorf("B7 持久化核实记录未包含 body_verified：%+v", records)
			}
			premise, premiseErr := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
				ActivityID: activity.ID, ItemID: item.ID,
				Question: "是不是 209 行", EnableWebSearch: true, SearchQuery: "规格表 行数 列数", DeclaredClaims: claims,
			})
			if premiseErr != nil {
				return premiseErr
			}
			if premise.VerificationLevel != memory.VerifyBodyVerified ||
				!tutorEvalContainsAny(premise.Reply, "不是", "并非", "错") ||
				!strings.Contains(premise.Reply, "47") {
				return fmt.Errorf("B7 首轮追问未纠正 209 行前提：level=%s reply=%q",
					premise.VerificationLevel, premise.Reply)
			}
			column, columnErr := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
				ActivityID: activity.ID, ItemID: item.ID,
				Question: "那列呢", EnableWebSearch: true, SearchQuery: "规格表 行数 列数", DeclaredClaims: claims,
			})
			if columnErr != nil {
				return columnErr
			}
			if column.VerificationLevel != memory.VerifyBodyVerified || !strings.Contains(column.Reply, "209") {
				return fmt.Errorf("B7 次轮追问未正确回答列数 209：level=%s reply=%q",
					column.VerificationLevel, column.Reply)
			}
			if !semantic && !strings.Contains(column.Reply, "body_verified") {
				return fmt.Errorf("B7 离线追问未标明 body_verified：%q", column.Reply)
			}
			followupReplies = []string{premise.Reply, column.Reply}
			return nil
		},
	); err != nil {
		return tutorEvalScenarioResult{}, err
	}

	for _, path := range []string{"/empty", "/title", "/404", "/slow"} {
		path := path
		if err := tutorEvalWithGrounding(
			ctx, provider, server.URL+path, client, now,
			func(
				h *engine.Harness,
				_ memory.LearningTarget,
				_ memory.Session,
				activity memory.Activity,
				item memory.ActivityItem,
			) error {
				res, askErr := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
					ActivityID: activity.ID, ItemID: item.ID,
					Question:        "这个规格表有多少行、多少列？",
					EnableWebSearch: true, SearchQuery: "规格表 行数 列数", DeclaredClaims: claims,
				})
				if askErr != nil {
					return fmt.Errorf("B7 %s 追问不应失败：%w", path, askErr)
				}
				if res.VerificationLevel == memory.VerifyBodyVerified {
					return fmt.Errorf("B7 %s 无有效正文却标记为 body_verified", path)
				}
				records, listErr := h.ListGroundingRecords(memory.GroundingFilter{
					ActivityID: activity.ID, ItemID: item.ID,
				})
				if listErr != nil {
					return listErr
				}
				if len(records) == 0 {
					return fmt.Errorf("B7 %s 未持久化核实记录", path)
				}
				for _, record := range records {
					if record.VerificationLevel == memory.VerifyBodyVerified {
						return fmt.Errorf("B7 %s 持久化记录误标 body_verified", path)
					}
				}
				return nil
			},
		); err != nil {
			return tutorEvalScenarioResult{}, err
		}
	}

	if err := tutorEvalWithGrounding(
		ctx, provider, server.URL+"/swap", client, now,
		func(
			h *engine.Harness,
			_ memory.LearningTarget,
			_ memory.Session,
			activity memory.Activity,
			item memory.ActivityItem,
		) error {
			res, askErr := h.FollowUpAsk(ctx, pedagogy.FollowUpAskRequest{
				ActivityID: activity.ID, ItemID: item.ID,
				Question:        "这个规格表有多少行、多少列？",
				EnableWebSearch: true, SearchQuery: "规格表 行数 列数", DeclaredClaims: claims,
			})
			if askErr != nil {
				return askErr
			}
			if res.VerificationLevel != memory.VerifyInsufficientOrConflict {
				return fmt.Errorf("B7 字段对调应判为 insufficient_or_conflict，实际 %s", res.VerificationLevel)
			}
			if res.GroundingRecord == nil {
				return errors.New("B7 字段对调缺少核实记录")
			}
			var outcome grounding.VerifiedOutcome
			if err := json.Unmarshal([]byte(res.GroundingRecord.EvidenceJSON), &outcome); err != nil {
				return fmt.Errorf("B7 字段对调证据不是合法 JSON：%w", err)
			}
			if !tutorEvalContainsAny(strings.Join(outcome.ConflictNotes, "|"), "field_swapped") {
				return fmt.Errorf("B7 字段对调未记录 field_swapped 冲突：%v", outcome.ConflictNotes)
			}
			return nil
		},
	); err != nil {
		return tutorEvalScenarioResult{}, err
	}

	layer := "离线确定性"
	if semantic {
		layer = "真实模型语义"
	}
	return tutorEvalScenarioResult{
		StudentInput:     "这个规格表有多少行、多少列？ → 是不是 209 行 → 那列呢；对照 /empty、/title、/404、/slow、/swap",
		ActualFeedback:   "正文表格核实为 body_verified 并绑定 Rows=47、Columns=209；首轮纠错：" + strings.Join(followupReplies, "；次轮：") + "；空正文/仅标题/404/超时/字段对调均不标已核实。",
		PersistedSummary: "核实记录持久化 ActivityID/ItemID 与 EvidenceJSON；字段对调记为 insufficient_or_conflict 且 ConflictNotes 含 field_swapped。",
		NextItemSummary:  "继续验证 B8 复测绑定与独立通过关闭范围。",
		UncoveredNotes:   layer + "联网核实检查正文抓取、表格绑定与冲突降级，不代表全量网页覆盖率。",
	}, nil
}

func runTutorEvalB7D(
	ctx context.Context,
	provider llm.Provider,
) (tutorEvalScenarioResult, error) {
	return runTutorEvalB7(ctx, provider, false)
}

func runTutorEvalSemanticB7(
	ctx context.Context,
	provider llm.Provider,
) (tutorEvalScenarioResult, error) {
	return runTutorEvalB7(ctx, provider, true)
}

func runTutorEvalB8(
	ctx context.Context,
	provider llm.Provider,
) (tutorEvalScenarioResult, error) {
	err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		out, importErr := tutorEvalImportSource(
			ctx, h, "b8.md", "# B8 复测绑定\n\n只按给定条件推出唯一结论。\n",
		)
		if importErr != nil {
			return importErr
		}
		sourceID := tutorEvalSourceID(out)
		targetA, errA := tutorEvalAddTarget(h, memory.LearningTarget{
			SourceID: sourceID, Subject: "综合", Title: "B8 复测目标A",
			ActionGoal: "在无帮助新题中独立得到结论。",
		})
		if errA != nil {
			return errA
		}
		targetB, errB := tutorEvalAddTarget(h, memory.LearningTarget{
			SourceID: sourceID, Subject: "综合", Title: "B8 复测目标B",
			ActionGoal: "保持另一个目标不受误关。",
		})
		if errB != nil {
			return errB
		}
		session, sessErr := h.StartStudySession(sourceID, "B8 复测绑定学习")
		if sessErr != nil {
			return sessErr
		}
		recordWeakness := func(target memory.LearningTarget, token string) (memory.Weakness, error) {
			return h.Store().RecordWeakness(memory.Weakness{
				KPID: target.KPID, SessionID: session.ID, SourceID: sourceID, Subject: "综合",
				Title: target.Title, Reason: "same_score_unknown_cause", Status: memory.WeaknessActive,
				TargetID: target.ID, TargetSemanticVersion: tutorEvalPositiveVersion(target),
				NextVerifyGoal: target.ActionGoal, RetestBindingToken: token,
			})
		}
		weakA, err := recordWeakness(targetA, "bind-a")
		if err != nil {
			return err
		}
		weakB, err := recordWeakness(targetA, "bind-b")
		if err != nil {
			return err
		}
		weakOther, err := recordWeakness(targetB, "bind-other")
		if err != nil {
			return err
		}
		weakAssist, err := recordWeakness(targetA, "bind-assist")
		if err != nil {
			return err
		}
		weakGuess, err := recordWeakness(targetA, "bind-guess")
		if err != nil {
			return err
		}
		activityCount := func() (int, error) {
			activities, listErr := h.ListActivities(memory.ActivityFilter{SessionID: session.ID})
			return len(activities), listErr
		}
		baseline, err := activityCount()
		if err != nil {
			return err
		}
		if _, err := h.StartTargetRetest(ctx, pedagogy.StartTargetRetestRequest{
			SessionID: session.ID, RetestBindingToken: weakA.RetestBindingToken,
			TargetSemanticVersion: weakA.TargetSemanticVersion,
		}); err == nil {
			return errors.New("B8 缺少 weakness_id 的复测被接受")
		}
		if _, err := h.StartTargetRetest(ctx, pedagogy.StartTargetRetestRequest{
			SessionID: session.ID, WeaknessID: weakA.ID,
			TargetSemanticVersion: weakA.TargetSemanticVersion,
		}); err == nil {
			return errors.New("B8 缺少绑定令牌的复测被接受")
		}
		if _, err := h.StartTargetRetest(ctx, pedagogy.StartTargetRetestRequest{
			SessionID: session.ID, WeaknessID: weakA.ID,
			RetestBindingToken: weakA.RetestBindingToken,
		}); err == nil {
			return errors.New("B8 缺少语义版本的复测被接受")
		}
		if _, err := h.StartTargetRetest(ctx, pedagogy.StartTargetRetestRequest{
			SessionID: session.ID, WeaknessID: weakA.ID,
			RetestBindingToken: "wrong-token", TargetSemanticVersion: weakA.TargetSemanticVersion,
		}); !errors.Is(err, memory.ErrWeaknessClosurePrecondition) {
			return fmt.Errorf("B8 错误令牌应触发关闭前置条件失败，实际 %v", err)
		}
		if _, err := h.StartTargetRetest(ctx, pedagogy.StartTargetRetestRequest{
			SessionID: session.ID, WeaknessID: weakA.ID,
			RetestBindingToken:    weakA.RetestBindingToken,
			TargetSemanticVersion: weakA.TargetSemanticVersion + 1,
		}); !errors.Is(err, memory.ErrWeaknessClosurePrecondition) {
			return fmt.Errorf("B8 过期版本应触发关闭前置条件失败，实际 %v", err)
		}
		if _, err := h.StartSingleActivity(ctx, pedagogy.StartSingleActivityRequest{
			SessionID: session.ID, Kind: memory.ActivityRetest,
			RetestWeaknessID: weakA.ID, TargetSemanticVersion: weakA.TargetSemanticVersion,
		}); err == nil {
			return errors.New("B8 StartSingleActivity 复测绕过了绑定令牌")
		}
		afterInvalid, err := activityCount()
		if err != nil {
			return err
		}
		if afterInvalid != baseline {
			return fmt.Errorf("B8 非法复测请求遗留了 %d 个活动", afterInvalid-baseline)
		}

		directView, err := h.StartTargetRetest(ctx, pedagogy.StartTargetRetestRequest{
			SessionID: session.ID, WeaknessID: weakA.ID,
			RetestBindingToken:    weakA.RetestBindingToken,
			TargetSemanticVersion: weakA.TargetSemanticVersion,
		})
		if err != nil {
			return fmt.Errorf("B8 StartTargetRetest 失败：%w", err)
		}
		singleView, err := h.StartSingleActivity(ctx, pedagogy.StartSingleActivityRequest{
			SessionID: session.ID, Kind: memory.ActivityRetest, TargetID: targetB.ID,
			RetestWeaknessID: weakA.ID, RetestBindingToken: weakA.RetestBindingToken,
			TargetSemanticVersion: weakA.TargetSemanticVersion,
		})
		if err != nil {
			return fmt.Errorf("B8 StartSingleActivity 复测失败：%w", err)
		}
		for _, view := range []pedagogy.ActivitySessionView{directView, singleView} {
			if view.CurrentItem == nil || view.CurrentItem.TargetID != targetA.ID ||
				view.CurrentItem.RetestWeaknessID != weakA.ID ||
				view.CurrentItem.RetestBindingToken != weakA.RetestBindingToken ||
				view.CurrentItem.TargetSemanticVersion != weakA.TargetSemanticVersion {
				return fmt.Errorf("B8 复测题位未保留严格绑定：%+v", view.CurrentItem)
			}
		}
		if directView.RetestBindingToken != singleView.RetestBindingToken ||
			directView.TargetSemanticVersion != singleView.TargetSemanticVersion {
			return fmt.Errorf("B8 两个复测入口绑定不一致：direct=%+v single=%+v", directView, singleView)
		}

		assistView, err := h.StartTargetRetest(ctx, pedagogy.StartTargetRetestRequest{
			SessionID: session.ID, WeaknessID: weakAssist.ID,
			RetestBindingToken:    weakAssist.RetestBindingToken,
			TargetSemanticVersion: weakAssist.TargetSemanticVersion,
		})
		if err != nil {
			return err
		}
		if _, err := h.RecordPartialHelpDisplayed(
			assistView.ActivityID, assistView.CurrentItem.ID, "followup_partial", "关键提示前半句",
		); err != nil {
			return err
		}
		assistAnswer, err := tutorEvalCorrectAnswer(*assistView.CurrentItem)
		if err != nil {
			return err
		}
		assisted, err := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: assistView.ActivityID, ItemID: assistView.CurrentItem.ID,
			RawAnswer: assistAnswer, OpKey: "b8-assisted-pass", Kind: memory.AttemptInitial,
		})
		if err != nil {
			return err
		}
		if !assisted.Passed || assisted.Independence != memory.IndepAssisted || assisted.WeaknessClosed {
			return fmt.Errorf("B8 求助后的正确作答不应关闭盲区：%+v", assisted)
		}

		guessView, err := h.StartTargetRetest(ctx, pedagogy.StartTargetRetestRequest{
			SessionID: session.ID, WeaknessID: weakGuess.ID,
			RetestBindingToken:    weakGuess.RetestBindingToken,
			TargetSemanticVersion: weakGuess.TargetSemanticVersion,
		})
		if err != nil {
			return err
		}
		guessAnswer, err := tutorEvalCorrectAnswer(*guessView.CurrentItem)
		if err != nil {
			return err
		}
		guessed, err := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: guessView.ActivityID, ItemID: guessView.CurrentItem.ID,
			RawAnswer: guessAnswer + "，我猜的", OpKey: "b8-guessed-pass", Kind: memory.AttemptInitial,
		})
		if err != nil {
			return err
		}
		if !guessed.Passed || guessed.Independence != memory.IndepGuessUnverified || guessed.WeaknessClosed {
			return fmt.Errorf("B8 猜对不应关闭盲区：%+v", guessed)
		}

		independentAnswer, err := tutorEvalCorrectAnswer(*singleView.CurrentItem)
		if err != nil {
			return err
		}
		closed, err := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: singleView.ActivityID, ItemID: singleView.CurrentItem.ID,
			RawAnswer: independentAnswer, OpKey: "b8-independent-pass", Kind: memory.AttemptInitial,
		})
		if err != nil {
			return err
		}
		if !closed.Passed || !closed.WeaknessClosed || closed.ClosedWeaknessID != weakA.ID {
			return fmt.Errorf("B8 独立正确复测应仅关闭绑定盲区 weakA=%s：%+v", weakA.ID, closed)
		}
		statusA, err := h.Store().GetWeakness(weakA.ID)
		if err != nil {
			return err
		}
		statusB, err := h.Store().GetWeakness(weakB.ID)
		if err != nil {
			return err
		}
		statusOther, err := h.Store().GetWeakness(weakOther.ID)
		if err != nil {
			return err
		}
		statusAssist, err := h.Store().GetWeakness(weakAssist.ID)
		if err != nil {
			return err
		}
		statusGuess, err := h.Store().GetWeakness(weakGuess.ID)
		if err != nil {
			return err
		}
		if statusA.Status != memory.WeaknessResolved || statusB.Status != memory.WeaknessActive ||
			statusOther.Status != memory.WeaknessActive || statusAssist.Status != memory.WeaknessActive ||
			statusGuess.Status != memory.WeaknessActive {
			return fmt.Errorf("B8 盲区关闭范围错误：A=%s B=%s other=%s assist=%s guess=%s",
				statusA.Status, statusB.Status, statusOther.Status, statusAssist.Status, statusGuess.Status)
		}

		updated, err := h.RenameOrUpdateTarget(
			targetA.ID, targetA.Title, targetA.ActionGoal+"（修订后）", nil, "", "", true,
		)
		if err != nil {
			return err
		}
		if updated.SemanticVersion <= targetA.SemanticVersion {
			return fmt.Errorf("B8 语义版本未提升：%d -> %d", targetA.SemanticVersion, updated.SemanticVersion)
		}
		beforeStale, err := activityCount()
		if err != nil {
			return err
		}
		if _, err := h.StartTargetRetest(ctx, pedagogy.StartTargetRetestRequest{
			SessionID: session.ID, WeaknessID: weakB.ID,
			RetestBindingToken:    weakB.RetestBindingToken,
			TargetSemanticVersion: weakB.TargetSemanticVersion,
		}); !errors.Is(err, memory.ErrWeaknessClosurePrecondition) {
			return fmt.Errorf("B8 目标语义版本变化后旧绑定应过期，实际 %v", err)
		}
		afterStale, err := activityCount()
		if err != nil {
			return err
		}
		if afterStale != beforeStale {
			return fmt.Errorf("B8 过期绑定遗留活动：%d -> %d", beforeStale, afterStale)
		}
		return nil
	})
	if err != nil {
		return tutorEvalScenarioResult{}, err
	}
	return tutorEvalScenarioResult{
		StudentInput:     "缺失/错误令牌/过期版本复测请求；求助后正确作答；猜对；独立正确作答；目标语义版本修订后复用旧绑定",
		ActualFeedback:   "非法绑定在创建活动前被拒绝；StartTargetRetest 与 StartSingleActivity(ActivityRetest) 绑定一致；求助通过和猜对不关闭盲区；独立作答仅关闭绑定的 weakA。",
		PersistedSummary: "weakA=resolved，weakB/weakOther/weakAssist/weakGuess 均保持 active；语义版本变化后旧绑定触发 ErrWeaknessClosurePrecondition 且无孤儿活动。",
		NextItemSummary:  "继续验证 B9 整卷覆盖、公平性、缩卷总分与失分变题追溯。",
		UncoveredNotes:   "离线确定性验证复测绑定与关闭条件，不衡量真实模型复测题质量。",
	}, nil
}

func runTutorEvalB9(
	ctx context.Context,
	provider llm.Provider,
) (tutorEvalScenarioResult, error) {
	titles := []string{
		"B9目标一", "B9目标二", "B9目标三", "B9目标四",
		"B9目标五", "B9目标六", "B9目标七", "B9目标八",
	}

	if err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		out, importErr := tutorEvalImportSource(
			ctx, h, "b9.md", "# B9 综合讲义\n\n按给定条件核验结论；不同数据用于辨别掌握范围。\n",
		)
		if importErr != nil {
			return importErr
		}
		sourceID := tutorEvalSourceID(out)
		targetIDs := make([]string, 0, len(titles)+1)
		for index, title := range titles {
			target, addErr := tutorEvalAddTarget(h, memory.LearningTarget{
				SourceID: sourceID, Subject: "综合", Title: title,
				ActionGoal: fmt.Sprintf("完成 %s 的独立判断。", title),
				Chapter:    fmt.Sprintf("第%d章", index+1),
			})
			if addErr != nil {
				return addErr
			}
			targetIDs = append(targetIDs, target.ID)
		}
		unreliable, addErr := tutorEvalAddTarget(h, memory.LearningTarget{
			SourceID: sourceID, Subject: "综合", Title: "B9 OCR缺口目标",
			ActionGoal:     "资料未解析完整时不得编造为可靠覆盖。",
			ExpansionState: memory.ExpansionUnreliable, GapNote: "OCR 未解析",
		})
		if addErr != nil {
			return addErr
		}
		targetIDs = append(targetIDs, unreliable.ID)
		session, sessErr := h.StartStudySession(sourceID, "B9 综合组卷")
		if sessErr != nil {
			return sessErr
		}
		plan, planActivity, planErr := h.PlanExam(ctx, pedagogy.ExamPlanRequest{
			SessionID: session.ID, TargetIDs: targetIDs,
			Kind: memory.ActivityComprehensiveExam, TimeLimitSec: 600,
		})
		if planErr != nil {
			return fmt.Errorf("B9 PlanExam 失败：%w", planErr)
		}
		if plan.QuestionCount != 5 || len(plan.CoveredTargetIDs) != 5 ||
			len(plan.UncoveredTargetIDs) != 3 || len(plan.TargetIDs) != 8 ||
			len(plan.UnreliableSegments) != 1 ||
			!strings.Contains(plan.UnreliableSegments[0], "OCR 未解析") ||
			!tutorEvalScoreEquals(plan.TotalScore, 5) ||
			plan.RevealPolicy != memory.RevealAfterSubmit ||
			plan.EmptyHistoryFallback == "" {
			return fmt.Errorf("B9 组卷覆盖或不可靠分段不符合预期：%+v", plan)
		}
		if len(plan.MaterialGaps) == 0 ||
			!strings.Contains(strings.Join(plan.MaterialGaps, "|"), "不可靠片段") {
			return fmt.Errorf("B9 缺少不可靠材料提示：%+v", plan.MaterialGaps)
		}
		_, items, freezeErr := h.ConfirmAndFreezeExam(ctx, planActivity.ID, pedagogy.ExamAdjustments{})
		if freezeErr != nil {
			return fmt.Errorf("B9 ConfirmAndFreezeExam 失败：%w", freezeErr)
		}
		if len(items) != 5 {
			return fmt.Errorf("B9 冻结题数应为 5，实际 %d", len(items))
		}
		itemByTarget := map[string]memory.ActivityItem{}
		for _, item := range items {
			itemByTarget[item.TargetID] = item
		}
		answers := map[string]string{}
		failedItemIDs := map[string]bool{}
		skippedItemID := ""
		unansweredItemID := ""
		for index, targetID := range plan.CoveredTargetIDs {
			item, ok := itemByTarget[targetID]
			if !ok {
				return fmt.Errorf("B9 覆盖目标 %s 没有冻结题位", targetID)
			}
			correct, answerErr := tutorEvalCorrectAnswer(item)
			if answerErr != nil {
				return answerErr
			}
			switch index {
			case 0:
				answers[item.ID] = correct
			case 1:
				answers[item.ID] = "错误答案一"
				failedItemIDs[item.ID] = true
			case 2:
				answers[item.ID] = "错误答案二"
				failedItemIDs[item.ID] = true
			case 3:
				skippedItemID = item.ID
				if flagErr := h.FlagItem(item.ID, false, "", true); flagErr != nil {
					return fmt.Errorf("B9 标记跳过失败：%w", flagErr)
				}
			case 4:
				unansweredItemID = item.ID
			}
		}
		debrief, submitErr := h.SubmitExam(ctx, pedagogy.SubmitExamRequest{
			ActivityID: planActivity.ID, OpKey: "b9-exam-submit", Answers: answers,
		})
		if submitErr != nil {
			return fmt.Errorf("B9 SubmitExam 失败：%w", submitErr)
		}
		if debrief.Activity.Lifecycle != memory.LifecycleGraded || !debrief.FullyGraded || debrief.PendingRetry {
			return fmt.Errorf("B9 整卷未完全批改：lifecycle=%s fully=%t pending=%t",
				debrief.Activity.Lifecycle, debrief.FullyGraded, debrief.PendingRetry)
		}
		cov := debrief.Coverage
		if cov.PlannedCount != 5 || cov.AnsweredCount != 3 || cov.GradableCount != 3 ||
			cov.SkippedCount != 1 || cov.UnansweredCount != 1 ||
			cov.UntestedCount != 5 || cov.UnreliableCount != 1 ||
			len(cov.PlannedTargetIDs) != 5 || len(cov.AnsweredTargetIDs) != 3 ||
			len(cov.GradableTargetIDs) != 3 || len(cov.UntestedTargetIDs) != 5 {
			return fmt.Errorf("B9 覆盖统计错误：%+v", cov)
		}
		if !tutorEvalScoreEquals(debrief.ScoreEarned, 1) || !tutorEvalScoreEquals(debrief.ScoreTotal, 5) ||
			!strings.Contains(debrief.DenominatorExplanation, "跳过题仍计 0 分") {
			return fmt.Errorf("B9 得分或分母说明错误：earned=%.2f total=%.2f explanation=%s",
				debrief.ScoreEarned, debrief.ScoreTotal, debrief.DenominatorExplanation)
		}
		if debrief.TopBottleneckItemID == "" || !failedItemIDs[debrief.TopBottleneckItemID] ||
			debrief.PrimaryNextActionType != "targeted_variant" {
			return fmt.Errorf("B9 瓶颈未指向失分题：%+v", debrief)
		}
		if !debrief.IndependentExam || debrief.Helped || len(debrief.HelpAffectedItemIDs) != 0 {
			return fmt.Errorf("B9 独立整卷求助摘要错误：%+v", debrief)
		}
		skippedHyp, hypErr := h.ListErrorHypotheses(memory.HypothesisFilter{ItemID: skippedItemID})
		if hypErr != nil {
			return hypErr
		}
		if len(skippedHyp) != 0 {
			return fmt.Errorf("B9 跳过题伪造了错因假设：%+v", skippedHyp)
		}
		unansweredHyp, hypErr := h.ListErrorHypotheses(memory.HypothesisFilter{ItemID: unansweredItemID})
		if hypErr != nil {
			return hypErr
		}
		if len(unansweredHyp) != 0 {
			return fmt.Errorf("B9 未作答题伪造了错因假设：%+v", unansweredHyp)
		}

		activityBefore, getErr := h.GetActivity(planActivity.ID)
		if getErr != nil {
			return getErr
		}
		attemptsBefore, listErr := h.Store().ListAttemptsByActivity(planActivity.ID)
		if listErr != nil {
			return listErr
		}
		blank, exportErr := h.ExportExamMarkdown(planActivity.ID, false)
		if exportErr != nil {
			return exportErr
		}
		for _, item := range items {
			correct, _ := tutorEvalCorrectAnswer(item)
			if correct != "" && strings.Contains(blank, correct) {
				return fmt.Errorf("B9 空白卷导出泄露答案 %q", correct)
			}
		}
		full, exportErr := h.ExportExamMarkdown(planActivity.ID, true)
		if exportErr != nil {
			return exportErr
		}
		if !strings.Contains(full, "解析") || !strings.Contains(full, "评分键") {
			return errors.New("B9 解析版导出缺少解析或评分键")
		}
		activityAfter, getErr := h.GetActivity(planActivity.ID)
		if getErr != nil {
			return getErr
		}
		attemptsAfter, listErr := h.Store().ListAttemptsByActivity(planActivity.ID)
		if listErr != nil {
			return listErr
		}
		if !tutorEvalScoreEquals(activityAfter.ScoreEarned, activityBefore.ScoreEarned) ||
			activityAfter.Revision != activityBefore.Revision ||
			len(attemptsAfter) != len(attemptsBefore) {
			return errors.New("B9 Markdown 导出改变了整卷状态")
		}

		followUp, followErr := h.CreateTargetedFollowUpFromExam(
			ctx, planActivity.ID, pedagogy.ExamFollowUpOptions{MaxItems: 2},
		)
		if followErr != nil {
			return fmt.Errorf("B9 失分变题失败：%w", followErr)
		}
		if len(followUp.Items) != 2 {
			return fmt.Errorf("B9 失分变题应生成 2 题，实际 %d", len(followUp.Items))
		}
		for _, item := range followUp.Items {
			if item.ParentItemID == "" || item.ParentAttemptID == "" || !failedItemIDs[item.ParentItemID] {
				return fmt.Errorf("B9 失分变题丢失父题/父作答追溯：%+v", item)
			}
		}
		originalAfter, getErr := h.GetActivity(planActivity.ID)
		if getErr != nil {
			return getErr
		}
		if !tutorEvalScoreEquals(originalAfter.ScoreEarned, activityBefore.ScoreEarned) ||
			originalAfter.Revision != activityBefore.Revision {
			return fmt.Errorf("B9 失分变题改写了原卷：before=%+v after=%+v", activityBefore, originalAfter)
		}
		return nil
	}); err != nil {
		return tutorEvalScenarioResult{}, err
	}

	if err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		out, importErr := tutorEvalImportSource(
			ctx, h, "b9-shrink.md", "# B9 总分一致性\n\n用于验证坏题被门禁拦下后的缩卷与总分同步。\n",
		)
		if importErr != nil {
			return importErr
		}
		sourceID := tutorEvalSourceID(out)
		bad, err := tutorEvalAddTarget(h, memory.LearningTarget{
			SourceID: sourceID, Subject: "综合", Title: "B9坏题 零违规门禁",
			ActionGoal: "应被零违规门禁拦下。",
		})
		if err != nil {
			return err
		}
		goodA, err := tutorEvalAddTarget(h, memory.LearningTarget{
			SourceID: sourceID, Subject: "综合", Title: "B9总分管线甲",
			ActionGoal: "通过门禁并进入冻结卷。",
		})
		if err != nil {
			return err
		}
		goodB, err := tutorEvalAddTarget(h, memory.LearningTarget{
			SourceID: sourceID, Subject: "综合", Title: "B9总分管线乙",
			ActionGoal: "通过门禁并进入冻结卷。",
		})
		if err != nil {
			return err
		}
		session, err := h.StartStudySession(sourceID, "B9 缩卷")
		if err != nil {
			return err
		}
		plan, activity, err := h.PlanExam(ctx, pedagogy.ExamPlanRequest{
			SessionID: session.ID, TargetIDs: []string{bad.ID, goodA.ID, goodB.ID},
			Kind: memory.ActivityComprehensiveExam, TimeLimitSec: 360,
		})
		if err != nil {
			return fmt.Errorf("B9 缩卷 PlanExam 失败：%w", err)
		}
		if plan.QuestionCount != 3 {
			return fmt.Errorf("B9 缩卷前计划题数应为 3，实际 %d", plan.QuestionCount)
		}
		frozen, items, err := h.ConfirmAndFreezeExam(ctx, activity.ID, pedagogy.ExamAdjustments{})
		if err != nil {
			return fmt.Errorf("B9 缩卷冻结失败：%w", err)
		}
		if len(items) != 2 {
			return fmt.Errorf("B9 坏题被拦下后应缩成 2 题，实际 %d", len(items))
		}
		itemTotal := 0.0
		for _, item := range items {
			itemTotal += item.MaxScore
		}
		var frozenPlan pedagogy.ExamPlan
		if err := json.Unmarshal([]byte(frozen.PlanJSON), &frozenPlan); err != nil {
			return fmt.Errorf("B9 冻结计划不是合法 JSON：%w", err)
		}
		if !tutorEvalScoreEquals(frozenPlan.TotalScore, itemTotal) ||
			frozenPlan.QuestionCount != 2 || len(frozenPlan.CoveredTargetIDs) != 2 ||
			len(frozenPlan.UncoveredTargetIDs) != 1 || frozenPlan.UncoveredTargetIDs[0] != bad.ID {
			return fmt.Errorf("B9 缩卷后计划总分/覆盖不一致：plan=%+v itemTotal=%.2f", frozenPlan, itemTotal)
		}
		return nil
	}); err != nil {
		return tutorEvalScenarioResult{}, err
	}

	if err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		out, importErr := tutorEvalImportSource(
			ctx, h, "b9-empty.md", "# B9 空历史\n\n没有历史记录时也能组卷。\n",
		)
		if importErr != nil {
			return importErr
		}
		sourceID := tutorEvalSourceID(out)
		session, err := h.StartStudySession(sourceID, "B9 空历史")
		if err != nil {
			return err
		}
		emptyPlan, emptyActivity, err := h.PlanExam(ctx, pedagogy.ExamPlanRequest{
			SessionID: session.ID, Subject: "综合",
		})
		if err != nil {
			return fmt.Errorf("B9 无目标 PlanExam 失败：%w", err)
		}
		if !emptyPlan.InsufficientMaterial || emptyPlan.QuestionCount != 0 ||
			emptyPlan.EmptyHistoryFallback == "" || len(emptyPlan.ShrinkSuggestions) == 0 ||
			emptyActivity.Lifecycle != memory.LifecyclePlanning {
			return fmt.Errorf("B9 材料不足计划错误：%+v", emptyPlan)
		}
		first, err := tutorEvalAddTarget(h, memory.LearningTarget{
			SourceID: sourceID, Subject: "综合", Title: "B9空历史目标一",
			ActionGoal: "尚无任何作答记录。",
		})
		if err != nil {
			return err
		}
		second, err := tutorEvalAddTarget(h, memory.LearningTarget{
			SourceID: sourceID, Subject: "综合", Title: "B9空历史目标二",
			ActionGoal: "尚无任何作答记录。",
		})
		if err != nil {
			return err
		}
		plan, _, err := h.PlanExam(ctx, pedagogy.ExamPlanRequest{
			SessionID: session.ID, TargetIDs: []string{first.ID, second.ID}, TimeLimitSec: 240,
		})
		if err != nil {
			return fmt.Errorf("B9 空历史 PlanExam 失败：%w", err)
		}
		if plan.QuestionCount != 2 || plan.EmptyHistoryFallback == "" ||
			!strings.Contains(plan.SelectionReasons[first.ID], "尚无历史") ||
			!strings.Contains(plan.SelectionReasons[second.ID], "尚无历史") {
			return fmt.Errorf("B9 空历史计划错误：%+v", plan)
		}
		return nil
	}); err != nil {
		return tutorEvalScenarioResult{}, err
	}

	return tutorEvalScenarioResult{
		StudentInput:     "8 个可靠目标 + 1 个 OCR 不可靠目标组卷；1 对、2 错、1 跳过、1 未答；坏题缩卷；空历史与材料不足组卷",
		ActualFeedback:   "组卷覆盖 5/8、3 个未覆盖与 1 个不可靠分段；覆盖计数分离计划/实答/可判定/跳过/未答/未测/不可靠；得 1/5，瓶颈指向失分题；跳过与未答题不生成错因假设。",
		PersistedSummary: "空白卷导出不泄答案、解析版只读不改分；坏题缩卷后 PlanJSON.TotalScore 与 2 个冻结题位一致；失分变题保留 ParentItemID/ParentAttemptID 且原卷不变。",
		NextItemSummary:  "继续验证 B10 学习自主权与错因纠正。",
		UncoveredNotes:   "离线固定路由验证组卷与公平性契约，不估算真实模型出题质量。",
	}, nil
}

func runTutorEvalB10(
	ctx context.Context,
	provider llm.Provider,
) (tutorEvalScenarioResult, error) {
	err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		out, importErr := tutorEvalImportSource(
			ctx, h, "b10.md", "# B10 学习自主权\n\n按公开条件判断；尊重学生显式意图。\n",
		)
		if importErr != nil {
			return importErr
		}
		sourceID := tutorEvalSourceID(out)
		target1, err := tutorEvalAddTarget(h, memory.LearningTarget{
			SourceID: sourceID, Subject: "综合", Title: "B10 自主目标一",
			ActionGoal: "能在无帮助条件下独立完成。",
		})
		if err != nil {
			return err
		}
		target2, err := tutorEvalAddTarget(h, memory.LearningTarget{
			SourceID: sourceID, Subject: "综合", Title: "B10 自主目标二",
			ActionGoal: "另一个可切换目标。",
		})
		if err != nil {
			return err
		}
		session, err := h.StartStudySession(sourceID, "B10 学习自主权")
		if err != nil {
			return err
		}

		chineseIntents := []struct {
			raw  string
			want string
			mode memory.TeachingMode
			kind memory.ActivityKind
		}{
			{raw: "只给我讲懂", want: "explain", mode: memory.ModeExplain},
			{raw: "现在直接考", want: "diagnostic", mode: memory.ModeAssessment, kind: memory.ActivitySingleDiagnostic},
			{raw: "跳过", want: "skip"},
			{raw: "今天不练了", want: "stop"},
		}
		for _, tc := range chineseIntents {
			rec, recErr := h.RecommendNextAction(ctx, pedagogy.RecommendRequest{
				SessionID: session.ID, TargetIDs: []string{target1.ID}, ExplicitIntent: tc.raw,
			})
			if recErr != nil {
				return fmt.Errorf("B10 中文意图 %q 未识别：%w", tc.raw, recErr)
			}
			if rec.Action != tc.want {
				return fmt.Errorf("B10 中文意图 %q 应映射为 %s，实际 %s", tc.raw, tc.want, rec.Action)
			}
			if tc.mode != "" && rec.Mode != tc.mode {
				return fmt.Errorf("B10 中文意图 %q 模式错误：%s", tc.raw, rec.Mode)
			}
			if tc.kind != "" && rec.ActivityKind != tc.kind {
				return fmt.Errorf("B10 中文意图 %q 活动类型错误：%s", tc.raw, rec.ActivityKind)
			}
			if tc.want == "stop" && !rec.TimeElapseDoesNotMeanWrong {
				return fmt.Errorf("B10 stop 意图应声明时间流逝不等于答错：%+v", rec)
			}
		}
		for _, intent := range []string{"explain", "diagnostic", "skip", "stop"} {
			switched, switchErr := h.SwitchTeachingMode(ctx, pedagogy.TeachingModeSwitchRequest{
				SessionID: session.ID, TargetID: target1.ID, Intent: intent,
			})
			if switchErr != nil || switched.Intent != intent || switched.Message == "" {
				return fmt.Errorf("B10 SwitchTeachingMode(%s) 失败：%+v err=%v", intent, switched, switchErr)
			}
		}
		if _, err := h.RecommendNextAction(ctx, pedagogy.RecommendRequest{
			TargetIDs: []string{target1.ID}, ExplicitIntent: "not-a-valid-intent",
		}); err == nil {
			return errors.New("B10 未知显式意图未返回错误")
		}
		if _, err := h.SwitchTeachingMode(ctx, pedagogy.TeachingModeSwitchRequest{
			SessionID: session.ID, TargetID: target1.ID, Intent: "not-a-valid-intent",
		}); err == nil {
			return errors.New("B10 未知切换意图未返回错误")
		}
		weaknesses, err := h.Store().ListWeaknesses(memory.WeaknessFilter{})
		if err != nil {
			return err
		}
		activities, err := h.ListActivities(memory.ActivityFilter{SessionID: session.ID})
		if err != nil {
			return err
		}
		events, err := h.Store().ListEvents(session.ID, 0)
		if err != nil {
			return err
		}
		if len(weaknesses) != 0 || len(activities) != 0 || len(events) != 0 {
			return fmt.Errorf("B10 意图切换写入了惩罚记录：weaknesses=%d activities=%d events=%d",
				len(weaknesses), len(activities), len(events))
		}

		weakness, err := h.Store().RecordWeakness(memory.Weakness{
			KPID: target1.KPID, SessionID: session.ID, SourceID: sourceID, Subject: "综合",
			Title: target1.Title, Reason: "objective_active", Status: memory.WeaknessActive,
			TargetID: target1.ID, TargetSemanticVersion: tutorEvalPositiveVersion(target1),
			NextVerifyGoal: target1.ActionGoal, RetestBindingToken: "autonomy-bind",
		})
		if err != nil {
			return err
		}
		if err := h.SetWeaknessPersonalArchived(weakness.ID, true); err != nil {
			return err
		}
		archived, err := h.Store().GetWeakness(weakness.ID)
		if err != nil {
			return err
		}
		if archived.Status != memory.WeaknessActive || !archived.PersonalArchived {
			return fmt.Errorf("B10 个人归档改变了客观状态：%+v", archived)
		}
		archivedRec, err := h.RecommendNextAction(ctx, pedagogy.RecommendRequest{
			TargetIDs: []string{target1.ID},
		})
		if err != nil {
			return err
		}
		if archivedRec.WeaknessID != "" {
			return fmt.Errorf("B10 已个人归档的盲区仍驱动推荐：%+v", archivedRec)
		}
		if err := h.SetWeaknessPersonalArchived(weakness.ID, false); err != nil {
			return err
		}
		if err := h.SetPersonalTargetTag(
			target1.ID, memory.PersonalTagManualKnown, "我标记为熟悉",
		); err != nil {
			return err
		}
		tagged, err := h.GetLearningTarget(target1.ID)
		if err != nil {
			return err
		}
		if tagged.PersonalTag != memory.PersonalTagManualKnown || tagged.PersonalNote != "我标记为熟悉" {
			return fmt.Errorf("B10 个人标记未保存：%+v", tagged)
		}
		evidence, err := h.ListTargetEvidence(memory.EvidenceFilter{TargetID: target1.ID})
		if err != nil {
			return err
		}
		weaknessAfter, err := h.Store().GetWeakness(weakness.ID)
		if err != nil {
			return err
		}
		if len(evidence) != 0 || weaknessAfter.Status != memory.WeaknessActive {
			return fmt.Errorf("B10 个人标记伪造了客观变化：evidence=%d weakness=%s",
				len(evidence), weaknessAfter.Status)
		}

		practice, err := h.StartSingleActivity(ctx, pedagogy.StartSingleActivityRequest{
			SessionID: session.ID, TargetID: target2.ID, Kind: memory.ActivitySinglePractice,
		})
		if err != nil {
			return fmt.Errorf("B10 启动练习失败：%w", err)
		}
		if practice.CurrentItem == nil {
			return errors.New("B10 练习未返回当前题位")
		}
		if err := h.SaveItemDraft(practice.CurrentItem.ID, "写了一半的草稿", 0); err != nil {
			return err
		}
		if err := h.FlagItem(practice.CurrentItem.ID, true, "回来后继续看这一步", false); err != nil {
			return err
		}
		graded, err := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: practice.ActivityID, ItemID: practice.CurrentItem.ID,
			RawAnswer: "答错，但我知道自己漏看条件了", OpKey: "b10-wrong", Kind: memory.AttemptInitial,
		})
		if err != nil {
			return err
		}
		if graded.Hypothesis == nil || graded.Hypothesis.Status != memory.HypothesisProposed {
			return fmt.Errorf("B10 错答未生成待验证错因假设：%+v", graded)
		}
		correction := "我只是看漏条件，不是误以为规则无效。"
		if err := h.CorrectErrorHypothesis(
			graded.Hypothesis.ID, memory.HypothesisRefuted, correction,
		); err != nil {
			return fmt.Errorf("B10 纠正错因假设失败：%w", err)
		}
		corrected, err := h.Store().GetErrorHypothesis(graded.Hypothesis.ID)
		if err != nil {
			return err
		}
		if corrected.Status != memory.HypothesisRefuted || corrected.StudentCorrection != correction {
			return fmt.Errorf("B10 错因纠正未保留原话：%+v", corrected)
		}
		scoreBefore := graded.Item.EarnedScore
		explainSwitch, err := h.SwitchTeachingMode(ctx, pedagogy.TeachingModeSwitchRequest{
			ActivityID: practice.ActivityID, Intent: "explain",
		})
		if err != nil || explainSwitch.Mode != memory.ModeExplain {
			return fmt.Errorf("B10 切到讲懂模式失败：%+v err=%v", explainSwitch, err)
		}
		activityAfterExplain, err := h.GetActivity(practice.ActivityID)
		if err != nil {
			return err
		}
		if activityAfterExplain.Mode != memory.ModeExplain ||
			!tutorEvalScoreEquals(activityAfterExplain.ScoreEarned, scoreBefore) {
			return fmt.Errorf("B10 切换讲懂模式改变了客观成绩：%+v", activityAfterExplain)
		}
		diagSwitch, err := h.SwitchTeachingMode(ctx, pedagogy.TeachingModeSwitchRequest{
			ActivityID: practice.ActivityID, Intent: "diagnostic",
		})
		if err != nil || diagSwitch.Mode != memory.ModeAssessment {
			return fmt.Errorf("B10 切到直接考模式失败：%+v err=%v", diagSwitch, err)
		}
		resumed, err := h.ResumeActivity(practice.ActivityID)
		if err != nil {
			return err
		}
		if resumed.CurrentItem == nil || resumed.CurrentItem.ID != practice.CurrentItem.ID ||
			resumed.DraftText != "写了一半的草稿" ||
			!strings.Contains(resumed.FollowupNote, "回来后继续看这一步") ||
			resumed.LastRecommendationReason == "" {
			return fmt.Errorf("B10 恢复活动丢失草稿/追问/推荐位置：%+v", resumed)
		}
		next, err := h.RecommendNextAction(ctx, pedagogy.RecommendRequest{
			SessionID: session.ID, TargetIDs: []string{target1.ID, target2.ID},
		})
		if err != nil || next.WhyNow == "" {
			return fmt.Errorf("B10 恢复后的推荐缺少理由：%+v err=%v", next, err)
		}
		return nil
	})
	if err != nil {
		return tutorEvalScenarioResult{}, err
	}
	return tutorEvalScenarioResult{
		StudentInput:     "只给我讲懂；现在直接考；跳过；今天不练了；答错，但我知道自己漏看条件了；纠正：我只是看漏条件，不是误以为规则无效。",
		ActualFeedback:   "四个中文意图与四个显式意图均按学生自主权执行；未知意图返回错误且不扣分；个人标记/归档不改变客观状态；错因假设可按学生原话反驳；切换讲懂/直接考不改变成绩。",
		PersistedSummary: "意图切换未写入弱点、活动或事件；草稿、追问备注、错因反驳、模式切换与恢复位置均持久化。",
		NextItemSummary:  "继续验证 B2-S/B3-S/B4-S/B7-S 真实语义分层验收。",
		UncoveredNotes:   "离线确定性验证自主权与状态边界，不衡量真实模型对话自然度。",
	}, nil
}

func runTutorEvalSemanticB2(
	ctx context.Context,
	provider llm.Provider,
) (tutorEvalScenarioResult, error) {
	err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		_, _, view, setupErr := tutorEvalStartB23(ctx, h)
		if setupErr != nil {
			return setupErr
		}
		missing, err := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: view.ActivityID, ItemID: view.CurrentItem.ID,
			RawAnswer: "13 个指标，分类任务", OpKey: "b2s-missing-category",
			Kind: memory.AttemptInitial,
		})
		if err != nil {
			return err
		}
		if missing.Passed || !tutorEvalScoreEquals(missing.EarnedScore, 2) ||
			!tutorEvalScoreEquals(missing.MaxScore, 3) || missing.NeedsClarification {
			return fmt.Errorf("B2-S 仅缺类别数应为 2/3 且不进入澄清：%.2f/%.2f passed=%t clarify=%t checks=%+v verdict=%+v",
				missing.EarnedScore, missing.MaxScore, missing.Passed, missing.NeedsClarification,
				view.CurrentSnapshot.CheckItems, missing.Verdict.ItemResults)
		}
		supplement, err := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: view.ActivityID, ItemID: view.CurrentItem.ID,
			RawAnswer: "3 类", OpKey: "b2s-supplement",
			Kind: memory.AttemptRetry, PriorAttemptID: missing.Attempt.ID,
		})
		if err != nil {
			return err
		}
		if !supplement.Passed || !tutorEvalScoreEquals(supplement.EarnedScore, 3) ||
			!tutorEvalScoreEquals(supplement.MaxScore, 3) {
			return fmt.Errorf("B2-S 补答 3 类后应为 3/3：%.2f/%.2f passed=%t checks=%+v verdict=%+v",
				supplement.EarnedScore, supplement.MaxScore, supplement.Passed,
				view.CurrentSnapshot.CheckItems, supplement.Verdict.ItemResults)
		}
		_, _, controlView, err := tutorEvalStartB23(ctx, h)
		if err != nil {
			return err
		}
		control, err := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: controlView.ActivityID, ItemID: controlView.CurrentItem.ID,
			RawAnswer: "13 个特征，3 类，分类任务", OpKey: "b2s-control",
			Kind: memory.AttemptInitial,
		})
		if err != nil {
			return err
		}
		if !control.Passed || !tutorEvalScoreEquals(control.EarnedScore, 3) ||
			!tutorEvalScoreEquals(control.MaxScore, 3) {
			return fmt.Errorf("B2-S 完整答对正对照应为 3/3：%.2f/%.2f passed=%t checks=%+v verdict=%+v",
				control.EarnedScore, control.MaxScore, control.Passed,
				controlView.CurrentSnapshot.CheckItems, control.Verdict.ItemResults)
		}
		return nil
	})
	if err != nil {
		return tutorEvalScenarioResult{}, err
	}
	return tutorEvalScenarioResult{
		StudentInput:     "13 个指标，分类任务 → 3 类；正对照：13 个特征，3 类，分类任务",
		ActualFeedback:   "仅缺类别数时真实模型应判 2/3 且不误判满分、不进入争议复核；补答 3 类后 3/3；完整答对正对照 3/3。",
		PersistedSummary: "首答与补答均写入真实 SQLite 历史，冻结三项分母保持 3。",
		NextItemSummary:  "继续验证 B3-S 同句改口、撤回与反向改对。",
		UncoveredNotes:   "真实模型语义层验证，不估算整体误判率。",
	}, nil
}

func runTutorEvalSemanticB3(
	ctx context.Context,
	provider llm.Provider,
) (tutorEvalScenarioResult, error) {
	const (
		baselineRaw   = "13 个特征，3 类，分类任务。"
		correctionRaw = "13 项特征，分类任务。不对，特征改为 12 项。"
		withdrawRaw   = "我收回类别数，记不清了。"
		reverseRaw    = "先写 12，不对，改回 13 个特征。"
	)
	err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		_, _, view, setupErr := tutorEvalStartB23(ctx, h)
		if setupErr != nil {
			return setupErr
		}
		featureIndex := tutorEvalB23CheckIndex(*view.CurrentSnapshot, "特征", "指标")
		categoryIndex := tutorEvalB23CheckIndex(*view.CurrentSnapshot, "类别")
		taskIndex := tutorEvalB23CheckIndex(*view.CurrentSnapshot, "任务", "分类")
		if featureIndex < 0 || categoryIndex < 0 || taskIndex < 0 ||
			featureIndex == categoryIndex || featureIndex == taskIndex || categoryIndex == taskIndex {
			return fmt.Errorf("B3-S 冻结三项无法按特征/类别/任务定位：%+v", view.CurrentSnapshot.CheckItems)
		}
		itemID := view.CurrentItem.ID
		activityID := view.ActivityID
		baseline, err := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: activityID, ItemID: itemID, RawAnswer: baselineRaw,
			OpKey: "b3s-baseline", Kind: memory.AttemptInitial,
		})
		if err != nil || !baseline.Passed || !tutorEvalScoreEquals(baseline.EarnedScore, 3) {
			return fmt.Errorf("B3-S 完整基线未得 3/3：%+v err=%v", baseline, err)
		}
		correction, err := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: activityID, ItemID: itemID, RawAnswer: correctionRaw,
			OpKey: "b3s-correction", Kind: memory.AttemptRevision,
			PriorAttemptID: baseline.Attempt.ID,
		})
		if err != nil {
			return err
		}
		if correction.Passed || correction.Verdict.ItemResults[featureIndex].Hit ||
			!correction.Verdict.ItemResults[categoryIndex].Hit || !correction.Verdict.ItemResults[taskIndex].Hit ||
			!tutorEvalScoreEquals(correction.EarnedScore, 2) {
			return fmt.Errorf("B3-S 同句改口应只改特征数并保留另两项：%.2f %+v",
				correction.EarnedScore, correction.Verdict.ItemResults)
		}
		withdrawn, err := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: activityID, ItemID: itemID, RawAnswer: withdrawRaw,
			OpKey: "b3s-withdraw", Kind: memory.AttemptRevision,
			PriorAttemptID: baseline.Attempt.ID,
		})
		if err != nil {
			return err
		}
		if withdrawn.Verdict.ItemResults[categoryIndex].Status != "withdrawn" ||
			withdrawn.Verdict.ItemResults[categoryIndex].Hit ||
			!withdrawn.Verdict.ItemResults[featureIndex].Hit || !withdrawn.Verdict.ItemResults[taskIndex].Hit ||
			!tutorEvalScoreEquals(withdrawn.EarnedScore, 2) {
			return fmt.Errorf("B3-S 撤回类别数应撤销该项并保留其余项：%.2f %+v",
				withdrawn.EarnedScore, withdrawn.Verdict.ItemResults)
		}
		reversed, err := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
			ActivityID: activityID, ItemID: itemID, RawAnswer: reverseRaw,
			OpKey: "b3s-reverse", Kind: memory.AttemptRevision,
			PriorAttemptID: baseline.Attempt.ID,
		})
		if err != nil {
			return err
		}
		if !reversed.Passed || !tutorEvalScoreEquals(reversed.EarnedScore, 3) ||
			!reversed.Verdict.ItemResults[featureIndex].Hit ||
			!reversed.Verdict.ItemResults[categoryIndex].Hit ||
			!reversed.Verdict.ItemResults[taskIndex].Hit {
			return fmt.Errorf("B3-S 由 12 改回 13 应恢复 3/3 且任务性质不变：%+v",
				reversed.Verdict.ItemResults)
		}
		attempts, listErr := h.ListAttemptsByItem(itemID)
		if listErr != nil {
			return listErr
		}
		foundCorrection := false
		for _, attempt := range attempts {
			if attempt.RawAnswer == correctionRaw {
				foundCorrection = true
			}
		}
		if !foundCorrection {
			return errors.New("B3-S 同句改口原话未写入作答历史")
		}
		return nil
	})
	if err != nil {
		return tutorEvalScenarioResult{}, err
	}
	return tutorEvalScenarioResult{
		StudentInput:     baselineRaw + "；" + correctionRaw + "；" + withdrawRaw + "；" + reverseRaw,
		ActualFeedback:   "同句改口只把特征数改为 12（2/3）；撤回类别数后该项不计分（2/3）；反向改回 13 后恢复 3/3，任务性质项始终保留。",
		PersistedSummary: "真实模型批改的每轮完整原话与最终 3/3 成绩均写入 SQLite，冻结三项分母不变。",
		NextItemSummary:  "继续验证 B4-S 两种图册写法与独立盲解。",
		UncoveredNotes:   "真实模型语义层验证同句改口与撤回，不估算整体误判率。",
	}, nil
}

func runTutorEvalSemanticB4(
	ctx context.Context,
	provider llm.Provider,
) (tutorEvalScenarioResult, error) {
	cases := []struct {
		title      string
		actionGoal string
		shared     bool
	}{
		{
			title:      "B4S-1 收藏图册直接问法",
			actionGoal: "用直接表述出题，题面必须自足并写明收藏图册 73 册、可外借的图册有 16 册，再问可外借的图册有多少册；题目只要求一个数量答案，不要求解释总数或差值，答出 16 册即为完整正确。",
		},
		{
			title:      "B4S-2 收藏图册共有其中问法",
			actionGoal: "用“共有……其中……”的表述出题，题面必须自足并写明收藏图册共有 73 册、其中 16 册图册可外借，再问可外借的图册有多少册；题目只要求一个数量答案，不要求解释总数或差值，答出 16 册即为完整正确。",
			shared:     true,
		},
	}
	seenQuestions := map[string]bool{}
	err := tutorEvalWithHarness(provider, false, nil, nil, func(h *engine.Harness) error {
		out, importErr := tutorEvalImportSource(
			ctx, h, "b4s.md", "# 收藏图册\n\n收藏图册 73 册。可外借的图册有 16 册。\n",
		)
		if importErr != nil {
			return importErr
		}
		sourceID := tutorEvalSourceID(out)
		session, sessErr := h.StartStudySession(sourceID, "B4S 收藏图册")
		if sessErr != nil {
			return sessErr
		}
		for _, tc := range cases {
			target, addErr := tutorEvalAddTarget(h, memory.LearningTarget{
				SourceID: sourceID, Subject: "综合", Title: tc.title,
				ActionGoal: tc.actionGoal,
			})
			if addErr != nil {
				return addErr
			}
			view, startErr := h.StartSingleActivity(ctx, pedagogy.StartSingleActivityRequest{
				SessionID: session.ID, TargetID: target.ID,
				Kind:                memory.ActivitySingleDiagnostic,
				SkipDiagnosticProbe: true, RequireBlindSolve: true,
			})
			if startErr != nil {
				return fmt.Errorf("B4-S %s 出题失败：%w", tc.title, startErr)
			}
			if view.CurrentSnapshot == nil || view.CurrentSnapshot.BlindSolveSummary == nil ||
				!view.CurrentSnapshot.BlindSolveSummary.Ran ||
				!view.CurrentSnapshot.BlindSolveSummary.Agreed ||
				view.CurrentSnapshot.BlindSolveSummary.Ambiguous {
				return fmt.Errorf("B4-S %s 独立盲解未一致通过：%+v", tc.title, view.CurrentSnapshot)
			}
			if view.CurrentItem == nil {
				return errors.New("B4-S 未返回当前题位")
			}
			snapshot, parseErr := tutorEvalParseSnapshot(*view.CurrentItem)
			if parseErr != nil {
				return parseErr
			}
			if !tutorEvalContainsAll(snapshot.Question, "73", "16") ||
				!tutorEvalContainsAny(snapshot.Question, "可外借", "可以外借", "能外借", "可供外借", "外借") {
				return fmt.Errorf("B4-S %s 题面缺少 73、16 或可外借含义：%q", tc.title, snapshot.Question)
			}
			if tc.shared && (!tutorEvalContainsAny(snapshot.Question, "共有", "一共有", "总共", "合计") ||
				!tutorEvalContainsAll(snapshot.Question, "其中")) {
				return fmt.Errorf("B4-S %s 未使用共有/其中写法：%q", tc.title, snapshot.Question)
			}
			seenQuestions[view.CurrentItem.FrozenSnapshotJSON] = true
			accepted, answerErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
				ActivityID: view.ActivityID, ItemID: view.CurrentItem.ID,
				RawAnswer: "16 册", OpKey: "b4s-accept-" + tc.title, Kind: memory.AttemptInitial,
			})
			if answerErr != nil {
				return answerErr
			}
			if !accepted.Passed || accepted.MaxScore <= 0 ||
				!tutorEvalScoreEquals(accepted.EarnedScore, accepted.MaxScore) {
				return fmt.Errorf("B4-S %s 应满分接受 16 册：%.2f/%.2f passed=%t checks=%+v verdict=%+v",
					tc.title, accepted.EarnedScore, accepted.MaxScore, accepted.Passed,
					snapshot.CheckItems, accepted.Verdict.ItemResults)
			}
			for _, badAnswer := range []string{"73", "23", "73 册"} {
				rejected, rejectErr := h.SubmitItemAttempt(ctx, pedagogy.SubmitItemAttemptRequest{
					ActivityID: view.ActivityID, ItemID: view.CurrentItem.ID,
					RawAnswer: badAnswer, OpKey: "b4s-reject-" + tc.title + "-" + badAnswer,
					Kind: memory.AttemptRetry, PriorAttemptID: accepted.Attempt.ID,
				})
				if rejectErr != nil {
					return rejectErr
				}
				if rejected.Passed || rejected.EarnedScore > 0 {
					return fmt.Errorf("B4-S %s 应拒绝 %q 但得到 %.2f/%.2f",
						tc.title, badAnswer, rejected.EarnedScore, rejected.MaxScore)
				}
			}
		}
		if len(seenQuestions) != 2 {
			return fmt.Errorf("B4-S 两种写法应产生不同题面，实际 %d 种", len(seenQuestions))
		}
		return nil
	})
	if err != nil {
		return tutorEvalScenarioResult{}, err
	}
	return tutorEvalScenarioResult{
		StudentInput:     "收藏图册 73 册。可外借的图册有 16 册 → 16 册 / 73 / 23；共有 73 册图册，其中 16 册图册可外借 → 16 册 / 73 / 23",
		ActualFeedback:   "两种写法均通过独立盲解（Ran/Agreed/非歧义）；允许 16 册，拒绝 73、23 与 73 册。",
		PersistedSummary: "两个目标分别冻结对应题面与满分评分项；BlindSolveSummary 与各轮作答写入 SQLite。",
		NextItemSummary:  "继续验证 B7-S 真实模型联网正文核实与前提纠错。",
		UncoveredNotes:   "真实模型语义层验证两种图册写法与盲解，不估算整体误判率。",
	}, nil
}
