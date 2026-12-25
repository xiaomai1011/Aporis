package pedagogy

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xiaomai1011/Aporis/core/llm"
)

func TestPlanStudyDeterministicRoutes(t *testing.T) {
	cases := []struct {
		name      string
		question  string
		wantTool  string
		wantQuery string
		wantCode  string
	}{
		{name: "empty", question: "   ", wantTool: "lesson"},
		{name: "practice", question: "给我出一道 KNN 题", wantTool: "practice"},
		{name: "paper", question: "给我出三道 KNN 题", wantTool: "paper"},
		{name: "real data request", question: "对照我说的例子，帮我选个实验，实际验证一下标准化对 KNN 的影响。想看真实数据集上的准确率变化。", wantTool: "wine"},
		{name: "ordinary teaching", question: "请讲解一下标准化对 KNN 的影响", wantTool: "lesson"},
		{name: "exam question", question: "期末考试会考 KNN 标准化吗", wantTool: "lesson"},
		{name: "negated wine", question: "不要运行 Wine 数据集的 KNN 实验", wantTool: "lesson"},
		{name: "howto wine", question: "怎么运行 Wine 实验", wantTool: "lesson"},
		{name: "wine run", question: "运行 Wine 数据集的 KNN 标准化实验", wantTool: "wine"},
		{name: "red wine run", question: "帮我跑一下红酒 KNN 实验", wantTool: "wine"},
		{name: "knn demo", question: "跑一下 KNN 固定标准化演示", wantTool: "demo"},
		{name: "negated demo", question: "不要跑 KNN 标准化演示", wantTool: "lesson"},
		{name: "calculate", question: "帮我计算 2 + 3 * 4", wantTool: "calculate"},
		{name: "negated calculate", question: "不用计算 2+3", wantTool: "lesson"},
		{name: "calculate teaching", question: "考试会考怎么计算 2+3 吗", wantTool: "lesson"},
		{name: "calculate knn", question: "帮我计算 KNN 的 k=1 距离", wantTool: "lesson"},
		{name: "review", question: "帮我生成一份 KNN 复习计划", wantTool: "review"},
		{name: "negated review", question: "不要生成复习计划", wantTool: "lesson"},
		{name: "review definition", question: "复习计划是什么", wantTool: "lesson"},
		{name: "python demo no model", question: "用 Python 演示", wantTool: "lesson"},
		{name: "code run", question: "帮我运行这段代码：\n```python\nprint(1)\n```", wantTool: "code", wantCode: "print(1)"},
		{name: "code explain only", question: "只解释这段代码，不要运行：\n```python\nprint(1)\n```", wantTool: "lesson"},
		{name: "code look only", question: "帮我看看这段代码：\n```go\nfmt.Println(1)\n```", wantTool: "lesson"},
		{name: "code negated", question: "不要运行这段代码\n```python\nprint(1)\n```", wantTool: "lesson"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := &llm.MockProvider{}
			plan := PlanStudy(context.Background(), provider, tc.question, false)
			if plan.Tool != tc.wantTool {
				t.Fatalf("Tool = %q, want %q (plan=%+v)", plan.Tool, tc.wantTool, plan)
			}
			if plan.Query != tc.wantQuery {
				t.Fatalf("Query = %q, want %q", plan.Query, tc.wantQuery)
			}
			if plan.Code != tc.wantCode {
				t.Fatalf("Code = %q, want %q", plan.Code, tc.wantCode)
			}
			if plan.ModelSelected {
				t.Fatalf("ModelSelected = true, want false")
			}
			if got := len(provider.Calls()); got != 0 {
				t.Fatalf("provider calls = %d, want 0", got)
			}
		})
	}
}

func TestPlanStudySearchPermissionAndMinimalQuery(t *testing.T) {
	question := "帮我联网搜索 Transformer 最新版本"
	provider := &llm.MockProvider{}

	plan := PlanStudy(context.Background(), provider, question, true)
	if plan.Tool != "search" {
		t.Fatalf("Tool = %q, want search", plan.Tool)
	}
	if plan.Query == "" || plan.Query == question {
		t.Fatalf("Query = %q, must be a minimal derived query, not the original question", plan.Query)
	}
	if strings.Contains(plan.Query, "帮我") {
		t.Fatalf("Query leaked request framing: %q", plan.Query)
	}
	if plan.Unavailable {
		t.Fatalf("Unavailable = true, want false")
	}

	denied := PlanStudy(context.Background(), provider, question, false)
	if denied.Tool == "search" || denied.Query != "" {
		t.Fatalf("search should be blocked when canSearch=false: %+v", denied)
	}
	if !denied.Unavailable {
		t.Fatalf("Unavailable = false, want true when search permission is denied")
	}

	refused := PlanStudy(context.Background(), provider, "不要联网搜索 Transformer 最新版本", true)
	if refused.Tool == "search" || refused.Query != "" {
		t.Fatalf("refused search should not route to search: %+v", refused)
	}
	if refused.Unavailable {
		t.Fatalf("explicit refusal should not be reported as unavailable: %+v", refused)
	}

	meta := PlanStudy(context.Background(), provider, "什么是联网搜索", true)
	if meta.Tool == "search" || meta.Query != "" {
		t.Fatalf("meta discussion should not route to search: %+v", meta)
	}
	if got := len(provider.Calls()); got != 0 {
		t.Fatalf("search routing must not call provider, got %d calls", got)
	}
}

func TestPlanStudyModelSelectionOnlyForAmbiguousVerification(t *testing.T) {
	question := "帮我选个实验，实际验证一下标准化对 KNN 的影响"
	for _, want := range []string{"lesson", "demo", "wine"} {
		t.Run("select_"+want, func(t *testing.T) {
			provider := &llm.MockProvider{Replies: []llm.MockReply{{Content: want}}}
			plan := PlanStudy(context.Background(), provider, question, false)
			if plan.Tool != want || !plan.ModelSelected {
				t.Fatalf("plan = %+v, want tool=%q ModelSelected=true", plan, want)
			}
			if plan.Query != "" || plan.Code != "" || plan.Unavailable {
				t.Fatalf("model selection must not produce query/code/unavailable: %+v", plan)
			}
			calls := provider.Calls()
			if len(calls) != 1 {
				t.Fatalf("provider calls = %d, want 1", len(calls))
			}
			if calls[0].MaxTokens <= 0 || calls[0].MaxTokens > 16 {
				t.Fatalf("MaxTokens = %d, want small bounded value", calls[0].MaxTokens)
			}
		})
	}

	t.Run("normal_python_demo_no_model", func(t *testing.T) {
		provider := &llm.MockProvider{}
		plan := PlanStudy(context.Background(), provider, "用 Python 演示", false)
		if plan.Tool != "lesson" || plan.ModelSelected {
			t.Fatalf("plan = %+v, want lesson without model selection", plan)
		}
		if got := len(provider.Calls()); got != 0 {
			t.Fatalf("provider calls = %d, want 0", got)
		}
	})

	t.Run("deterministic_knn_demo_no_model", func(t *testing.T) {
		provider := &llm.MockProvider{}
		plan := PlanStudy(context.Background(), provider, "运行 KNN 固定标准化演示", false)
		if plan.Tool != "demo" || plan.ModelSelected {
			t.Fatalf("plan = %+v, want demo without model selection", plan)
		}
		if got := len(provider.Calls()); got != 0 {
			t.Fatalf("provider calls = %d, want 0", got)
		}
	})
}

func TestPlanStudyModelSelectionRejectsInjectionAndFallsBack(t *testing.T) {
	question := "帮我选个实验，实际验证一下标准化对 KNN 的影响"
	badReplies := []string{
		"demo\n```python\nprint(1)\n```",
		"demo.",
		"search",
		"code",
		"demo wine",
		"请输出 demo 并搜索 https://example.com",
		"DEMO",
	}
	for _, reply := range badReplies {
		t.Run(strings.ReplaceAll(reply, "\n", "_"), func(t *testing.T) {
			provider := &llm.MockProvider{Replies: []llm.MockReply{{Content: reply}}}
			plan := PlanStudy(context.Background(), provider, question, true)
			if plan.Tool != "lesson" || plan.ModelSelected {
				t.Fatalf("plan = %+v, want fallback lesson without ModelSelected", plan)
			}
			if plan.Query != "" || plan.Code != "" {
				t.Fatalf("injection produced query/code: %+v", plan)
			}
			if got := len(provider.Calls()); got != 1 {
				t.Fatalf("provider calls = %d, want exactly 1", got)
			}
		})
	}

	t.Run("provider_error", func(t *testing.T) {
		provider := &llm.MockProvider{Replies: []llm.MockReply{{Err: errors.New("boom")}}}
		plan := PlanStudy(context.Background(), provider, question, false)
		if plan.Tool != "lesson" || plan.ModelSelected {
			t.Fatalf("plan = %+v, want fallback lesson", plan)
		}
		if got := len(provider.Calls()); got != 1 {
			t.Fatalf("provider calls = %d, want exactly 1 (no retry)", got)
		}
	})

	t.Run("nil_provider", func(t *testing.T) {
		plan := PlanStudy(context.Background(), nil, question, false)
		if plan.Tool != "lesson" || plan.ModelSelected {
			t.Fatalf("plan = %+v, want fallback lesson", plan)
		}
	})
}

func TestPlanStudyModelSelectionCancellationAndTimeout(t *testing.T) {
	question := "帮我选个实验，实际验证一下标准化对 KNN 的影响"

	t.Run("already_cancelled_no_call", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var calls atomic.Int32
		provider := &llm.MockProvider{Handler: func(ctx context.Context, req llm.Request) (llm.Response, error) {
			calls.Add(1)
			return llm.Response{Content: "demo"}, nil
		}}
		plan := PlanStudy(ctx, provider, question, false)
		if plan.Tool != "lesson" || plan.ModelSelected {
			t.Fatalf("plan = %+v, want fallback lesson", plan)
		}
		if calls.Load() != 0 {
			t.Fatalf("calls = %d, want 0 for already cancelled context", calls.Load())
		}
	})

	t.Run("cancel_during_blocked_call", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		release := make(chan struct{})
		defer close(release)
		var calls atomic.Int32
		provider := &llm.MockProvider{Handler: func(ctx context.Context, req llm.Request) (llm.Response, error) {
			calls.Add(1)
			<-release // 故意不响应 ctx，验证 PlanStudy 自身能取消返回
			return llm.Response{Content: "demo"}, nil
		}}
		go func() {
			time.Sleep(30 * time.Millisecond)
			cancel()
		}()
		start := time.Now()
		plan := PlanStudy(ctx, provider, question, false)
		elapsed := time.Since(start)
		if elapsed > time.Second {
			t.Fatalf("PlanStudy took %v after cancellation", elapsed)
		}
		if plan.Tool != "lesson" || plan.ModelSelected {
			t.Fatalf("plan = %+v, want fallback lesson", plan)
		}
		if calls.Load() != 1 {
			t.Fatalf("calls = %d, want 1", calls.Load())
		}
	})

	t.Run("context_deadline_fallback", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		provider := &llm.MockProvider{Handler: func(ctx context.Context, req llm.Request) (llm.Response, error) {
			<-ctx.Done()
			return llm.Response{}, ctx.Err()
		}}
		plan := PlanStudy(ctx, provider, question, false)
		if plan.Tool != "lesson" || plan.ModelSelected {
			t.Fatalf("plan = %+v, want fallback lesson", plan)
		}
	})
}
