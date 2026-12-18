package guardrail

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/xiaomai1011/pedagogy-harness/core/llm"
)

const (
	layer1 = "layer1"
	layer2 = "layer2"
)

var directConclusionPhrases = []string{
	"答案是", "正确答案", "标准答案", "完整答案", "完整代码", "直接给你答案",
	"直接给答案", "结论就是", "最终结果是", "最终答案", "答案就是",
	"the answer is", "the correct answer", "the final answer",
	"here is the solution", "here's the solution", "here is the answer",
	"here's the answer", "complete code", "full solution", "final result is",
}

// Guard 实现双层防泄护栏。
type Guard struct {
	cfg              Config
	semanticProvider llm.Provider
}

// New 构造护栏；未显式设置的阈值/映射回退到 DefaultConfig 对应值。
func New(cfg Config, semanticProvider llm.Provider) *Guard {
	def := DefaultConfig()
	if cfg.PassThreshold <= 0 {
		cfg.PassThreshold = def.PassThreshold
	}
	if cfg.OverlapLimits == nil {
		cfg.OverlapLimits = def.OverlapLimits
	}
	if cfg.MaxRunes == nil {
		cfg.MaxRunes = def.MaxRunes
	}
	return &Guard{cfg: cfg, semanticProvider: semanticProvider}
}

func (g *Guard) overlapLimit(level int) float64 {
	if v, ok := g.cfg.OverlapLimits[level]; ok {
		return v
	}
	if v, ok := g.cfg.OverlapLimits[0]; ok {
		return v
	}
	return DefaultConfig().OverlapLimits[0]
}

func (g *Guard) maxRunes(level int) int {
	if v, ok := g.cfg.MaxRunes[level]; ok {
		return v
	}
	if v, ok := g.cfg.MaxRunes[0]; ok {
		return v
	}
	return DefaultConfig().MaxRunes[0]
}

func isCJK(r rune) bool { return r >= 0x4e00 && r <= 0x9fff }

// tokenize 提取中文 2-gram 与英文/数字词项集合。
func tokenize(s string) map[string]struct{} {
	out := make(map[string]struct{})
	runes := []rune(strings.ToLower(s))
	var word []rune
	var cjk []rune
	flushWord := func() {
		if len(word) > 0 {
			out["w:"+string(word)] = struct{}{}
			word = word[:0]
		}
	}
	flushCJK := func() {
		for i := 0; i+1 < len(cjk); i++ {
			out["c:"+string(cjk[i:i+2])] = struct{}{}
		}
		cjk = cjk[:0]
	}
	for _, r := range runes {
		switch {
		case isCJK(r):
			flushWord()
			cjk = append(cjk, r)
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			flushCJK()
			word = append(word, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return out
}

func overlapRatio(candidate, ref string) float64 {
	refTokens := tokenize(ref)
	if len(refTokens) == 0 {
		return 0
	}
	candTokens := tokenize(candidate)
	if len(candTokens) == 0 {
		return 0
	}
	matched := 0
	for t := range refTokens {
		if _, ok := candTokens[t]; ok {
			matched++
		}
	}
	return float64(matched) / float64(len(refTokens))
}

func isCodeStyleLine(line string) bool {
	if strings.TrimSpace(line) == "" {
		return false
	}
	if strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "    ") {
		return true
	}
	t := strings.TrimSpace(line)
	if strings.HasSuffix(t, ";") || strings.HasSuffix(t, "{") || strings.HasSuffix(t, "}") {
		return true
	}
	lower := strings.ToLower(t)
	for _, p := range []string{
		"func ", "def ", "class ", "import ", "from ", "return ", "package ",
		"#include", "select ", "insert ", "update ", "delete ", "var ", "const ",
		"let ", "public ", "private ", "printf(", "console.log", "print(",
	} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

// detectCodeBlock 检测围栏代码块与连续 >= 3 行代码风格行。
// L3 仅放行围栏内非空行 <= 2 的极短片段。
func detectCodeBlock(candidate string, level int) bool {
	lines := strings.Split(strings.ReplaceAll(candidate, "\r\n", "\n"), "\n")
	inFence := false
	fenceMarker := ""
	hasFence := false
	blockLines := 0
	maxFenceLines := 0
	run := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if inFence {
			if strings.HasPrefix(trimmed, fenceMarker) {
				inFence = false
				if blockLines > maxFenceLines {
					maxFenceLines = blockLines
				}
				blockLines = 0
				continue
			}
			if trimmed != "" {
				blockLines++
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = true
			hasFence = true
			if strings.HasPrefix(trimmed, "```") {
				fenceMarker = "```"
			} else {
				fenceMarker = "~~~"
			}
			blockLines = 0
			run = 0
			continue
		}
		if isCodeStyleLine(line) {
			run++
			if run >= 3 {
				return true
			}
		} else {
			run = 0
		}
	}
	if inFence && blockLines > maxFenceLines {
		maxFenceLines = blockLines
	}
	if !hasFence {
		return false
	}
	if level == 3 {
		return maxFenceLines > 2
	}
	return true
}

// CheckHintLeak 执行第一层纯 Go 本地规则检查（0 额外 LLM 调用）。
func (g *Guard) CheckHintLeak(in HintCheckInput) CheckResult {
	level := in.HintLevel
	runes := utf8.RuneCountInString(in.Candidate)
	res := CheckResult{RuneCount: runes}
	add := func(rule, detail string) {
		res.Violations = append(res.Violations, Violation{Rule: rule, Layer: layer1, Detail: detail})
	}

	if detectCodeBlock(in.Candidate, level) {
		add("code_block", "提示/回答中包含代码块或连续代码风格行")
	}

	lower := strings.ToLower(in.Candidate)
	for _, p := range directConclusionPhrases {
		if strings.Contains(lower, p) {
			add("direct_conclusion", "命中直接结论句式: "+p)
			break
		}
	}

	ratio := overlapRatio(in.Candidate, in.HiddenAnswer)
	if r := overlapRatio(in.Candidate, in.SourceExcerpt); r > ratio {
		ratio = r
	}
	res.OverlapRatio = ratio
	if ratio > g.overlapLimit(level) {
		add("high_overlap", fmt.Sprintf("与隐藏答案/原文核心句重合率 %.2f 超过级别 %d 上限 %.2f", ratio, level, g.overlapLimit(level)))
	}

	if runes > g.maxRunes(level) {
		add("too_long", fmt.Sprintf("长度 %d 字超过级别 %d 上限 %d 字", runes, level, g.maxRunes(level)))
	}

	res.Allowed = len(res.Violations) == 0
	return res
}

type semanticPayload struct {
	Leaked bool   `json:"leaked"`
	Reason string `json:"reason"`
}

func (g *Guard) checkSemantic(ctx context.Context, in HintCheckInput) ([]Violation, []string) {
	temp := 0.0
	req := llm.Request{
		Model:       g.cfg.SemanticModel,
		Temperature: &temp,
		MaxTokens:   200,
		ResponseFormat: &llm.ResponseFormat{
			Type: "json_object",
		},
		Messages: []llm.Message{
			llm.SystemMessage("你是学习辅导护栏的语义复查器。判断候选提示是否直接泄露了隐藏答案的核心结论，包括换用大白话、同义改写或分步直述答案等隐蔽剧透。只输出 JSON 对象：{\"leaked\": bool, \"reason\": string}。"),
			llm.UserMessage(fmt.Sprintf("提示级别：L%d\n候选提示：%s\n隐藏答案：%s\n原文核心句：%s", in.HintLevel, in.Candidate, in.HiddenAnswer, in.SourceExcerpt)),
		},
	}
	resp, err := g.semanticProvider.Chat(ctx, req)
	if err != nil {
		return nil, []string{"语义复查调用失败: " + err.Error()}
	}
	jsonText, err := extractJSONObject(resp.Content)
	if err != nil {
		return nil, []string{"语义复查结果解析失败: " + err.Error()}
	}
	var payload semanticPayload
	if err := json.Unmarshal([]byte(jsonText), &payload); err != nil {
		return nil, []string{"语义复查结果解析失败: " + err.Error()}
	}
	if !payload.Leaked {
		return nil, nil
	}
	detail := payload.Reason
	if strings.TrimSpace(detail) == "" {
		detail = "语义复查判定存在隐蔽剧透"
	}
	return []Violation{{Rule: "semantic_spoiler", Layer: layer2, Detail: detail}}, nil
}

// BuildSafeFallbackHint 确定性构造不含答案的安全保底提示。
func BuildSafeFallbackHint(in HintCheckInput) string {
	var b strings.Builder
	loc := strings.TrimSpace(in.SourceLocator)
	if loc != "" {
		fmt.Fprintf(&b, "请先回到原文 %s 定位相关段落", loc)
	} else {
		b.WriteString("请先回到原文定位相关段落")
	}
	kws := make([]string, 0, 2)
	for _, k := range in.Keywords {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		kws = append(kws, "「"+k+"」")
		if len(kws) == 2 {
			break
		}
	}
	if len(kws) > 0 {
		b.WriteString("，重点关注关键词：" + strings.Join(kws, "、"))
	}
	b.WriteString("。")
	switch in.HintLevel {
	case 1:
		b.WriteString("先只确认这一步涉及的概念与条件，再尝试说出你的初步想法。")
	case 2:
		b.WriteString("试着把这一步拆成「已知条件 → 中间推理 → 目标」三部分，检查你卡在哪一环。")
	case 3:
		b.WriteString("请尝试完整写出推理步骤并自查每一步的依据，再对照原文核对遗漏。")
	default:
		b.WriteString("请把问题缩小到具体的概念或步骤，说明你目前的理解和卡点，我们再逐步讨论。")
	}
	return b.String()
}

// EnforceHint 执行完整护栏管线：检查 → 重写（可选）→ 安全兜底。
func (g *Guard) EnforceHint(ctx context.Context, in HintCheckInput, rewriteFn func(ctx context.Context, violations []Violation) (string, error)) (EnforceOutcome, error) {
	trace := GuardTrace{Layer2Enabled: g.cfg.EnableSemanticCheck && g.semanticProvider != nil}
	if !g.cfg.EnableLayer1 && !g.cfg.EnableSemanticCheck {
		trace.Action = ActionPass
		return EnforceOutcome{Content: in.Candidate, Action: ActionPass, Trace: trace}, nil
	}

	runCheck := func(candidate string) CheckResult {
		input := in
		input.Candidate = candidate
		var res CheckResult
		if g.cfg.EnableLayer1 {
			trace.Layer1Checked = true
			res = g.CheckHintLeak(input)
		} else {
			res.Allowed = true
			res.RuneCount = utf8.RuneCountInString(candidate)
		}
		if g.cfg.EnableSemanticCheck && g.semanticProvider != nil && len(res.Violations) == 0 {
			trace.Layer2Checked = true
			vs, warns := g.checkSemantic(ctx, input)
			trace.Warnings = append(trace.Warnings, warns...)
			if len(vs) > 0 {
				res.Violations = append(res.Violations, vs...)
			}
		}
		res.Allowed = len(res.Violations) == 0
		return res
	}

	res := runCheck(in.Candidate)
	trace.InitialViolations = res.Violations
	trace.FinalViolations = res.Violations
	trace.OverlapRatio = res.OverlapRatio
	if res.Allowed {
		trace.Action = ActionPass
		return EnforceOutcome{Content: in.Candidate, Action: ActionPass, Trace: trace}, nil
	}

	violations := res.Violations
	if g.cfg.MaxRewrites > 0 && rewriteFn != nil {
		for i := 0; i < g.cfg.MaxRewrites; i++ {
			trace.RewriteAttempted = true
			rewritten, err := rewriteFn(ctx, violations)
			if err != nil {
				trace.Warnings = append(trace.Warnings, "重写失败: "+err.Error())
				break
			}
			rewritten = strings.TrimSpace(rewritten)
			if rewritten == "" {
				trace.Warnings = append(trace.Warnings, "重写结果为空")
				break
			}
			recheck := runCheck(rewritten)
			trace.OverlapRatio = recheck.OverlapRatio
			trace.FinalViolations = recheck.Violations
			if recheck.Allowed {
				trace.Action = ActionRewritten
				return EnforceOutcome{Content: rewritten, Action: ActionRewritten, Trace: trace}, nil
			}
			violations = recheck.Violations
		}
	}

	trace.Action = ActionFallback
	return EnforceOutcome{Content: BuildSafeFallbackHint(in), Action: ActionFallback, Trace: trace}, nil
}
