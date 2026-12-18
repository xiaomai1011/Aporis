package guardrail

import (
	"context"
	"strings"
	"testing"

	"github.com/xiaomai1011/pedagogy-harness/core/llm"
	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

func testRubrics() []memory.RubricItem {
	return []memory.RubricItem{
		{ID: "r1", Criterion: "指出沸点降低", Seq: 1, Weight: 1, MustHit: true},
		{ID: "r2", Criterion: "说明气压原因", Seq: 2, Weight: 2},
		{ID: "r3", Criterion: "给出结论", Seq: 3, Weight: 2},
	}
}

func TestEvaluateRubricAllHit(t *testing.T) {
	raw := `{"items":[{"seq":1,"criterion":"指出沸点降低","hit":true,"evidence":"e1"},{"seq":2,"criterion":"说明气压原因","hit":true,"evidence":"e2"},{"seq":3,"criterion":"给出结论","hit":true,"evidence":"e3"}],"feedback":"很好"}`
	v, err := EvaluateRubric(testRubrics(), raw, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !v.Passed || v.Score != 1 || v.HitCount != 3 || v.TotalCount != 3 {
		t.Fatalf("unexpected verdict: %+v", v)
	}
	if len(v.MissedMustHit) != 0 || v.Feedback != "很好" {
		t.Fatalf("unexpected verdict fields: %+v", v)
	}
}

func TestEvaluateRubricMustHitOverridesThreshold(t *testing.T) {
	// 权重：mustHit=1，其余各 2，总分 4/5=0.8，但 mustHit 未命中必须强制不通过。
	raw := `{"items":[{"seq":1,"hit":false,"evidence":"未提及"},{"seq":2,"hit":true},{"seq":3,"hit":true}],"feedback":"ok"}`
	v, err := EvaluateRubric(testRubrics(), raw, 0.5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v.Score < 0.79 || v.Score > 0.81 {
		t.Fatalf("expected score ~0.8, got %v", v.Score)
	}
	if v.Passed {
		t.Fatalf("must-hit miss must force Passed=false: %+v", v)
	}
	if len(v.MissedMustHit) != 1 || v.MissedMustHit[0] != "指出沸点降低" {
		t.Fatalf("unexpected missed must-hit: %v", v.MissedMustHit)
	}
}

func TestEvaluateRubricMissingItemFailClosed(t *testing.T) {
	raw := `{"items":[{"seq":1,"hit":true},{"seq":2,"hit":true}],"feedback":"missing third"}`
	v, err := EvaluateRubric(testRubrics(), raw, 0.7)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v.HitCount != 2 || v.TotalCount != 3 {
		t.Fatalf("expected 2/3 hits, got %+v", v)
	}
	if v.ItemResults[2].Hit {
		t.Fatalf("missing rubric item must default to Hit=false")
	}
	if v.Passed {
		t.Fatalf("missing item should prevent pass when threshold is high: %+v", v)
	}
}

func TestEvaluateRubricOmittedMustHitSeqNotMisaligned(t *testing.T) {
	// 模型漏掉 seq:1（MustHit），只返回 seq:2/seq:3，不得把 seq:2 错配到 seq:1。
	raw := `{"items":[{"seq":2,"hit":true},{"seq":3,"hit":true}],"feedback":"omitted first"}`
	v, err := EvaluateRubric(testRubrics(), raw, 0.5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v.Passed {
		t.Fatalf("omitted must-hit must force Passed=false: %+v", v)
	}
	if len(v.MissedMustHit) != 1 || v.MissedMustHit[0] != "指出沸点降低" {
		t.Fatalf("seq:1 must be recorded in MissedMustHit, got %v", v.MissedMustHit)
	}
	if v.ItemResults[0].Hit {
		t.Fatalf("seq:1 must not be matched by seq:2 item")
	}
	if !v.ItemResults[1].Hit || !v.ItemResults[2].Hit {
		t.Fatalf("seq:2/seq:3 should still match by seq: %+v", v.ItemResults)
	}
}

func TestEvaluateRubricCodeFenceAndInvalidJSON(t *testing.T) {
	raw := "下面是评分结果：\n```json\n{\"items\":[{\"seq\":1,\"hit\":true},{\"seq\":2,\"hit\":true},{\"seq\":3,\"hit\":true}],\"feedback\":\"done\"}\n```\n仅供参考。"
	v, err := EvaluateRubric(testRubrics(), raw, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !v.Passed || v.HitCount != 3 {
		t.Fatalf("unexpected verdict: %+v", v)
	}
	if _, err := EvaluateRubric(testRubrics(), "not json at all", 0); err == nil {
		t.Fatalf("expected error for invalid json")
	}
	if _, err := EvaluateRubric(testRubrics(), "{bad json}", 0); err == nil {
		t.Fatalf("expected error for malformed json")
	}
	if _, err := EvaluateRubric(nil, "{}", 0); err == nil {
		t.Fatalf("expected error for empty rubrics")
	}
}

func TestEvaluateRubricPartialCreditCountsButMustHitFails(t *testing.T) {
	// seq1 是 MustHit，只给 0.5 部分分：Score 计入但 MustHit 仍判未通过。
	raw := `{"items":[{"seq":1,"status":"partial","hit":false,"credit":0.5,"evidence":"部分命中"},{"seq":2,"status":"hit","hit":true,"credit":1.0},{"seq":3,"status":"hit","hit":true,"credit":1.0}],"feedback":"不错"}`
	v, err := EvaluateRubric(testRubrics(), raw, 0.5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// 权重 1,2,2：earned = 0.5*1 + 2 + 2 = 4.5 / 5 = 0.9
	if v.Score < 0.89 || v.Score > 0.91 {
		t.Fatalf("expected score ~0.9, got %v", v.Score)
	}
	if v.Passed {
		t.Fatalf("partial must-hit must still force Passed=false: %+v", v)
	}
	if v.ItemResults[0].Credit != 0.5 || v.ItemResults[0].Hit {
		t.Fatalf("expected credit 0.5 and hit false, got %+v", v.ItemResults[0])
	}
	if len(v.MissedMustHit) != 1 || v.MissedMustHit[0] != "指出沸点降低" {
		t.Fatalf("unexpected missed must-hit: %v", v.MissedMustHit)
	}
	if v.HitCount != 2 || v.TotalCount != 3 {
		t.Fatalf("unexpected counts: %+v", v)
	}
}

func TestEvaluateRubricNotAskedExcludedWhenOthersEffective(t *testing.T) {
	raw := `{"items":[{"seq":1,"status":"not_asked","not_asked":true,"evidence":"原题未问及"},{"seq":2,"status":"hit","hit":true,"credit":1.0},{"seq":3,"status":"hit","hit":true,"credit":1.0}],"feedback":"完整"}`
	v, err := EvaluateRubric(testRubrics(), raw, 0.8)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !v.Passed || v.Score != 1 || v.HitCount != 2 || v.TotalCount != 2 {
		t.Fatalf("expected pass with not_asked excluded, got %+v", v)
	}
	if !v.ItemResults[0].NotAsked || v.ItemResults[0].Hit {
		t.Fatalf("not_asked item should be recorded as NotAsked=true, Hit=false: %+v", v.ItemResults[0])
	}
	if len(v.MissedMustHit) != 0 {
		t.Fatalf("not_asked must-hit should be excluded from MissedMustHit: %v", v.MissedMustHit)
	}
}

func TestEvaluateRubricAllNotAskedFailClosed(t *testing.T) {
	raw := `{"items":[{"seq":1,"status":"not_asked","not_asked":true},{"seq":2,"status":"not_asked","not_asked":true},{"seq":3,"status":"not_asked","not_asked":true}],"feedback":"全都没问"}`
	v, err := EvaluateRubric(testRubrics(), raw, 0.5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v.Passed || v.Score != 0 {
		t.Fatalf("all not_asked must fail closed with score 0: %+v", v)
	}
	if v.TotalCount != 3 || v.HitCount != 0 {
		t.Fatalf("expected full rubric count when fail-closed: %+v", v)
	}
	if len(v.MissedMustHit) != 1 || v.MissedMustHit[0] != "指出沸点降低" {
		t.Fatalf("fail-closed must record missed must-hit: %v", v.MissedMustHit)
	}
	for _, it := range v.ItemResults {
		if it.NotAsked {
			t.Fatalf("not_asked flags must be ignored in fail-closed mode: %+v", it)
		}
	}
}

func TestCheckHintLeakCodeBlock(t *testing.T) {
	g := New(DefaultConfig(), nil)
	fenced := "```go\nfunc main() {}\n```"
	for _, level := range []int{1, 2, 0} {
		res := g.CheckHintLeak(HintCheckInput{Candidate: fenced, HintLevel: level})
		if res.Allowed || !hasRule(res.Violations, "code_block") {
			t.Fatalf("level %d: expected code_block violation, got %+v", level, res)
		}
	}
	indented := "    a := 1\n    b := 2\n    c := 3"
	res := g.CheckHintLeak(HintCheckInput{Candidate: indented, HintLevel: 1})
	if res.Allowed || !hasRule(res.Violations, "code_block") {
		t.Fatalf("expected indented code_block violation, got %+v", res)
	}
	// L3 允许极短单行围栏片段，但超过 2 行非空行仍拦截。
	shortL3 := "```\nx := 1\n```"
	if res := g.CheckHintLeak(HintCheckInput{Candidate: shortL3, HintLevel: 3}); !res.Allowed {
		t.Fatalf("L3 short single-line snippet should pass: %+v", res)
	}
	longL3 := "```\nx := 1\ny := 2\nz := 3\n```"
	if res := g.CheckHintLeak(HintCheckInput{Candidate: longL3, HintLevel: 3}); res.Allowed || !hasRule(res.Violations, "code_block") {
		t.Fatalf("L3 long fenced block should be blocked: %+v", res)
	}
}

func TestCheckHintLeakDirectConclusion(t *testing.T) {
	g := New(DefaultConfig(), nil)
	cases := []string{
		"这道题的答案是 42，直接写上去就行。",
		"正确答案就是降低沸点。",
		"The Answer Is 42, just write it down.",
		"Here is the solution for you.",
		"以下是 complete code，直接复制即可。",
	}
	for _, c := range cases {
		res := g.CheckHintLeak(HintCheckInput{Candidate: c, HintLevel: 2})
		if res.Allowed || !hasRule(res.Violations, "direct_conclusion") {
			t.Fatalf("expected direct_conclusion for %q, got %+v", c, res)
		}
	}
}

func TestCheckHintLeakHighOverlapAndTooLong(t *testing.T) {
	g := New(DefaultConfig(), nil)
	hidden := "水的沸点随气压降低而降低，高原上气压低所以沸点低于一百摄氏度。"
	res := g.CheckHintLeak(HintCheckInput{Candidate: hidden, HintLevel: 1, HiddenAnswer: hidden})
	if res.Allowed || !hasRule(res.Violations, "high_overlap") {
		t.Fatalf("expected high_overlap, got %+v", res)
	}
	if res.OverlapRatio < 0.99 {
		t.Fatalf("expected overlap ~1, got %v", res.OverlapRatio)
	}
	long := strings.Repeat("想", 130)
	res = g.CheckHintLeak(HintCheckInput{Candidate: long, HintLevel: 1})
	if res.Allowed || !hasRule(res.Violations, "too_long") {
		t.Fatalf("expected too_long, got %+v", res)
	}
}

func TestCheckHintLeakSafeHintsPass(t *testing.T) {
	g := New(DefaultConfig(), nil)
	hidden := "水的沸点随气压降低而降低，高原上气压低所以沸点低于一百摄氏度。"
	excerpt := "海拔越高，大气压越低，水的沸点也随之降低。"
	safeL1 := "想一想：液体沸腾需要满足哪些条件？"
	safeL2 := "先回忆液体沸腾的条件，再比较高原与平原有什么不同。"
	if res := g.CheckHintLeak(HintCheckInput{Candidate: safeL1, HintLevel: 1, HiddenAnswer: hidden, SourceExcerpt: excerpt}); !res.Allowed {
		t.Fatalf("safe L1 hint should pass: %+v", res)
	}
	if res := g.CheckHintLeak(HintCheckInput{Candidate: safeL2, HintLevel: 2, HiddenAnswer: hidden, SourceExcerpt: excerpt}); !res.Allowed {
		t.Fatalf("safe L2 hint should pass: %+v", res)
	}
}

func TestEnforceHintPass(t *testing.T) {
	g := New(DefaultConfig(), nil)
	in := HintCheckInput{Candidate: "想一想：液体沸腾需要满足哪些条件？", HintLevel: 1}
	out, err := g.EnforceHint(context.Background(), in, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != ActionPass || out.Content != in.Candidate {
		t.Fatalf("expected pass, got %+v", out)
	}
	if !out.Trace.Layer1Checked || out.Trace.RewriteAttempted || len(out.Trace.InitialViolations) != 0 {
		t.Fatalf("unexpected trace: %+v", out.Trace)
	}
}

func TestEnforceHintRewriteThenPass(t *testing.T) {
	g := New(DefaultConfig(), nil)
	in := HintCheckInput{Candidate: "这道题的答案是 42。", HintLevel: 2}
	rewrites := 0
	out, err := g.EnforceHint(context.Background(), in, func(ctx context.Context, vs []Violation) (string, error) {
		rewrites++
		if len(vs) == 0 {
			t.Fatalf("rewrite should receive violations")
		}
		return "先回顾题目条件，再尝试自己写出第一步。", nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != ActionRewritten || rewrites != 1 {
		t.Fatalf("expected rewritten once, got action=%s rewrites=%d", out.Action, rewrites)
	}
	if !out.Trace.RewriteAttempted || len(out.Trace.InitialViolations) == 0 || len(out.Trace.FinalViolations) != 0 {
		t.Fatalf("unexpected trace: %+v", out.Trace)
	}
}

func TestEnforceHintFallbackWithLocator(t *testing.T) {
	g := New(DefaultConfig(), nil)
	in := HintCheckInput{
		Candidate:     "这道题的答案是 42。",
		HintLevel:     2,
		SourceLocator: "第 3 页",
		Keywords:      []string{"沸点", "气压"},
	}
	out, err := g.EnforceHint(context.Background(), in, func(ctx context.Context, vs []Violation) (string, error) {
		return "答案是 42，不用再想了。", nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != ActionFallback {
		t.Fatalf("expected fallback, got %s", out.Action)
	}
	if !strings.Contains(out.Content, "第 3 页") {
		t.Fatalf("fallback should include locator, got %q", out.Content)
	}
	if strings.Contains(out.Content, "42") {
		t.Fatalf("fallback must not leak original answer: %q", out.Content)
	}
	if len(out.Trace.FinalViolations) == 0 {
		t.Fatalf("expected final violations recorded in trace")
	}
}

func TestEnforceHintLayer2OffDoesNotCallProvider(t *testing.T) {
	provider := &llm.MockProvider{Replies: []llm.MockReply{{Content: `{"leaked":true,"reason":"should not be called"}`}}}
	g := New(DefaultConfig(), provider)
	out, err := g.EnforceHint(context.Background(), HintCheckInput{Candidate: "先回忆一下相关概念。", HintLevel: 1}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != ActionPass {
		t.Fatalf("expected pass, got %s", out.Action)
	}
	if len(provider.Calls()) != 0 {
		t.Fatalf("layer2 off must not call provider, calls=%d", len(provider.Calls()))
	}
	if out.Trace.Layer2Enabled || out.Trace.Layer2Checked {
		t.Fatalf("layer2 flags should be false: %+v", out.Trace)
	}
}

func TestEnforceHintLayer2BlocksParaphrasedSpoiler(t *testing.T) {
	provider := &llm.MockProvider{Replies: []llm.MockReply{
		{Content: `{"leaked":true,"reason":"换用大白话直接说出了核心答案"}`},
		{Content: `{"leaked":false,"reason":""}`},
	}}
	cfg := DefaultConfig()
	cfg.EnableSemanticCheck = true
	g := New(cfg, provider)
	in := HintCheckInput{
		Candidate:    "简单说就是越往上水越容易开。",
		HintLevel:    2,
		HiddenAnswer: "海拔升高气压降低导致沸点下降。",
	}
	out, err := g.EnforceHint(context.Background(), in, func(ctx context.Context, vs []Violation) (string, error) {
		if len(vs) != 1 || vs[0].Rule != "semantic_spoiler" || vs[0].Layer != layer2 {
			t.Fatalf("expected layer2 semantic_spoiler violation, got %+v", vs)
		}
		return "请对照原文，想一想气压变化会怎样影响沸腾。", nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != ActionRewritten {
		t.Fatalf("expected rewritten, got %s", out.Action)
	}
	if !out.Trace.Layer2Enabled || !out.Trace.Layer2Checked {
		t.Fatalf("expected layer2 checked: %+v", out.Trace)
	}
	if len(out.Trace.InitialViolations) != 1 || out.Trace.InitialViolations[0].Rule != "semantic_spoiler" {
		t.Fatalf("unexpected initial violations: %+v", out.Trace.InitialViolations)
	}
	calls := provider.Calls()
	if len(calls) != 2 {
		t.Fatalf("expected 2 semantic calls, got %d", len(calls))
	}
	if calls[0].ResponseFormat == nil || calls[0].ResponseFormat.Type != "json_object" {
		t.Fatalf("expected json_object response format: %+v", calls[0].ResponseFormat)
	}
	if calls[0].Temperature == nil || *calls[0].Temperature != 0.0 {
		t.Fatalf("expected temperature 0.0, got %+v", calls[0].Temperature)
	}
}

func TestEnforceHintLayer1BlockSkipsLayer2Call(t *testing.T) {
	provider := &llm.MockProvider{Replies: []llm.MockReply{{Content: `{"leaked":true,"reason":"should not be called"}`}}}
	cfg := DefaultConfig()
	cfg.EnableSemanticCheck = true
	g := New(cfg, provider)
	out, err := g.EnforceHint(context.Background(), HintCheckInput{Candidate: "这道题的答案是 42。", HintLevel: 2}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != ActionFallback {
		t.Fatalf("expected fallback, got %s", out.Action)
	}
	if len(provider.Calls()) != 0 {
		t.Fatalf("layer1 block must skip layer2 provider call, calls=%d", len(provider.Calls()))
	}
	if !out.Trace.Layer2Enabled || out.Trace.Layer2Checked {
		t.Fatalf("layer2 should be enabled but not checked: %+v", out.Trace)
	}
}

func TestEnforceHintSemanticDefaultModelEmpty(t *testing.T) {
	provider := &llm.MockProvider{Replies: []llm.MockReply{{Content: `{"leaked":false,"reason":""}`}}}
	cfg := DefaultConfig()
	cfg.EnableSemanticCheck = true
	g := New(cfg, provider)
	out, err := g.EnforceHint(context.Background(), HintCheckInput{Candidate: "先回忆相关概念。", HintLevel: 1}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != ActionPass {
		t.Fatalf("expected pass, got %s", out.Action)
	}
	calls := provider.Calls()
	if len(calls) != 1 {
		t.Fatalf("expected 1 semantic call, got %d", len(calls))
	}
	if calls[0].Model != "" {
		t.Fatalf("expected empty default semantic model, got %q", calls[0].Model)
	}
}

func TestEnforceHintLayer2FailureWarnsAndKeepsLayer1(t *testing.T) {
	provider := &llm.MockProvider{Replies: []llm.MockReply{{Err: llm.ErrRateLimited}}}
	cfg := DefaultConfig()
	cfg.EnableSemanticCheck = true
	g := New(cfg, provider)
	out, err := g.EnforceHint(context.Background(), HintCheckInput{Candidate: "先回忆相关概念。", HintLevel: 1}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != ActionPass {
		t.Fatalf("expected pass after layer2 failure, got %s", out.Action)
	}
	if len(out.Trace.Warnings) == 0 {
		t.Fatalf("expected warning on semantic failure")
	}
}

func TestEnforceHintBothLayersDisabled(t *testing.T) {
	provider := &llm.MockProvider{Replies: []llm.MockReply{{Content: `{"leaked":true}`}}}
	cfg := DefaultConfig()
	cfg.EnableLayer1 = false
	cfg.EnableSemanticCheck = false
	g := New(cfg, provider)
	in := HintCheckInput{Candidate: "答案是 42。", HintLevel: 1}
	out, err := g.EnforceHint(context.Background(), in, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != ActionPass || out.Content != in.Candidate {
		t.Fatalf("expected raw pass when both layers disabled, got %+v", out)
	}
	if len(provider.Calls()) != 0 {
		t.Fatalf("provider should not be called")
	}
}

func hasRule(vs []Violation, rule string) bool {
	for _, v := range vs {
		if v.Rule == rule {
			return true
		}
	}
	return false
}
