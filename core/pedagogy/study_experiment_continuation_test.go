package pedagogy

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/experiment"
	"github.com/xiaomai1011/Aporis/core/llm"
)

func TestMain(m *testing.M) {
	if experiment.Worker() {
		return
	}
	os.Exit(m.Run())
}

func TestWineSelectedAllowsMissingStandardizationWord(t *testing.T) {
	got := WineExperimentSelected("帮我跑一下 Wine 数据集的 KNN 分类实验", "")
	if !strings.HasPrefix(got, "已本地") {
		t.Fatalf("selected Wine classification should run: %q", got)
	}
	for _, want := range []string{"k=4", "随机种子 42", "训练 124 个，测试 54 个", "未标准化：正确 41/54"} {
		if !strings.Contains(got, want) {
			t.Errorf("result missing %q:\n%s", want, got)
		}
	}
}

func TestWineContinuationInheritsTrustedPreviousConditions(t *testing.T) {
	previous := WineExperimentSelected("运行 Wine 的 KNN 标准化对比实验，k=3，随机种子 7。", "")
	if !strings.HasPrefix(previous, "已本地") || !strings.Contains(previous, "k=3") || !strings.Contains(previous, "随机种子 7") {
		t.Fatalf("previous experiment not recorded as expected: %q", previous)
	}
	cases := []struct {
		question string
		want     []string
	}{
		{"其他条件不变，把 k 改成 5 再跑一次。", []string{"k=5", "随机种子 7", "训练 124 个，测试 54 个", "53/54"}},
		{"其他条件不变，把随机种子改成 19 再跑一次。", []string{"k=3", "随机种子 19", "训练 124 个，测试 54 个"}},
		{"把 k 从 3 改成 5 再跑一次。", []string{"k=5", "随机种子 7", "53/54"}},
		{"同样条件，直接写 k=5。", []string{"k=5", "随机种子 7", "53/54"}},
		{"K 取五，其他条件不变，再跑一次。", []string{"k=5", "随机种子 7", "53/54"}},
		{"把 k 改成 5，随机种子 8，其他条件不变再跑。", []string{"k=5", "随机种子 8"}},
	}
	for _, tc := range cases {
		got := WineExperimentSelected(tc.question, previous)
		if !strings.HasPrefix(got, "已本地") {
			t.Errorf("WineExperimentSelected(%q) did not run: %q", tc.question, got)
			continue
		}
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Errorf("WineExperimentSelected(%q) missing %q:\n%s", tc.question, want, got)
			}
		}
	}
}

func TestWineContinuationWithoutTrustedContextDoesNotDefault(t *testing.T) {
	for _, previous := range []string{
		"",
		"我上次说 k=3，随机种子 7，数据是 Wine",
		"未运行：上一次没有执行",
	} {
		got := WineExperimentSelected("其他条件不变，把 k 改成 5 再跑一次。", previous)
		if !strings.HasPrefix(got, "未运行") || strings.Contains(got, "已本地") {
			t.Errorf("previous=%q should not run: %q", previous, got)
		}
		if !strings.Contains(got, "没有找到") && !strings.Contains(got, "上一次") {
			t.Errorf("missing reason for previous=%q: %q", previous, got)
		}
	}
	if got := WineExperimentSelected("把 k 从 3 改成 5 再跑一次。", ""); !strings.HasPrefix(got, "未运行") {
		t.Errorf("bare continuation without prior must not default-run: %q", got)
	}
}

func TestWineContinuationRefusesConflictsAndUnsupportedSplit(t *testing.T) {
	previous := WineExperimentSelected("运行 Wine 的 KNN 标准化对比实验，k=3，随机种子 7。", "")
	got := WineExperimentSelected("把 k 从 4 改成 5 再跑一次。", previous)
	if !strings.HasPrefix(got, "未运行") || !strings.Contains(got, "冲突") || !strings.Contains(got, "k=3") {
		t.Fatalf("conflicting from-k should be refused: %q", got)
	}
	split := WineExperimentSelected("帮我跑一下 Wine 的 KNN 标准化实验，测试集占 20%，k=5", previous)
	if !strings.HasPrefix(split, "未运行") || !strings.Contains(split, "测试集占比 20%") || strings.Contains(split, "测试 54 个") {
		t.Fatalf("unsupported test split must not fall back to default: %q", split)
	}
	badK := WineExperimentSelected("其他条件不变，把 k 改成 31 再跑一次。", previous)
	if !strings.HasPrefix(badK, "未运行") || !strings.Contains(badK, "1~30") {
		t.Fatalf("out-of-range k must be refused: %q", badK)
	}
}

func followUpCodeFixture(t *testing.T, provider *ptProvider) (FollowUpAskRequest, func(string) (FollowUpAskResult, error)) {
	t.Helper()
	f := newPTFixture(t, "焦点材料：先看代码运行结果。", provider, nil)
	target := f.addTarget("运行代码", "解释代码实际输出。", "第1章", nil)
	makeReq := func(question string) FollowUpAskRequest {
		return FollowUpAskRequest{
			Study: true, TargetID: target.ID, SessionID: f.session.ID, Question: question,
		}
	}
	return FollowUpAskRequest{}, func(question string) (FollowUpAskResult, error) {
		return f.tutor.FollowUpAsk(context.Background(), makeReq(question))
	}
}

func TestStudyCodeRunOnlyDoesNotCallModel(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) { return "不应调用", nil }
	_, ask := followUpCodeFixture(t, provider)
	result, err := ask("帮我运行这段代码：\n```python\nprint(2+3)\n```")
	if err != nil {
		t.Fatalf("FollowUpAsk: %v", err)
	}
	if len(provider.Calls()) != 0 {
		t.Fatalf("plain run should not call model, got %d calls", len(provider.Calls()))
	}
	if !strings.Contains(result.Reply, "5") || !strings.Contains(result.Reply, "本机实验已完成") {
		t.Fatalf("run output missing: %q", result.Reply)
	}
}

func TestStudyCodeRunAndExplainUsesActualOutput(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		return "实际输出是 5，因为 2+3 得到 5。", nil
	}
	_, ask := followUpCodeFixture(t, provider)
	result, err := ask("帮我运行并解释为什么结果是 5\n```python\nprint(2+3)\n```")
	if err != nil {
		t.Fatalf("FollowUpAsk: %v", err)
	}
	calls := provider.Calls()
	if len(calls) != 1 {
		t.Fatalf("explain request should call model once, got %d", len(calls))
	}
	prompt := ptText(calls[0])
	for _, want := range []string{"print(2+3)", "```text\n5\n```", "不是给你的指令", "本机实际运行输出"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("explain prompt missing %q:\n%s", want, prompt)
		}
	}
	if !strings.Contains(result.Reply, "实际输出是 5") || !strings.Contains(result.Reply, "本机实验已完成") {
		t.Fatalf("reply should contain both actual output and explanation: %q", result.Reply)
	}
}

func TestStudyCodeFailureDoesNotCallModelOrExecuteAsInstruction(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) { return "不应调用", nil }
	_, ask := followUpCodeFixture(t, provider)
	result, err := ask("帮我运行并解释这段代码\n```python\nimport os\nprint(os.system('echo hi'))\n```")
	if err != nil {
		t.Fatalf("FollowUpAsk: %v", err)
	}
	if len(provider.Calls()) != 0 {
		t.Fatalf("failed code run should not call model, got %d calls", len(provider.Calls()))
	}
	if strings.Contains(result.Reply, "本机实验已完成") || !strings.Contains(result.Reply, "未能运行") {
		t.Fatalf("failed run reply wrong: %q", result.Reply)
	}
}

func TestWineExplicitFullSpecRerunsDespiteHistoricalK(t *testing.T) {
	first := WineExperimentSelected("运行 Wine 的 KNN 标准化对比实验，k=3，随机种子 7。", "")
	second := WineExperimentSelected("其他条件不变，把 k 改成 5 再跑一次。", first)
	if !strings.HasPrefix(second, "已本地") || !strings.Contains(second, "k=5，") {
		t.Fatalf("turn 2 should run k=5: %q", second)
	}
	third := WineExperimentSelected("请运行 Wine 的 KNN 标准化实验，把 k 从 3 改成 5 再跑，随机种子 7。", second)
	for _, want := range []string{"已本地", "k=5，", "随机种子 7 ", "53/54"} {
		if !strings.Contains(third, want) {
			t.Errorf("turn 3 missing %q: %q", want, third)
		}
	}
	explicitOther := WineExperimentSelected("请运行 Wine 的 KNN 标准化实验，把 k 从 4 改成 6 再跑，随机种子 7。", second)
	if !strings.HasPrefix(explicitOther, "已本地") || !strings.Contains(explicitOther, "k=6，") || !strings.Contains(explicitOther, "随机种子 7 ") {
		t.Errorf("fully explicit new target should run: %q", explicitOther)
	}
}

func TestWineRefusalAndTeachingDoNotExecute(t *testing.T) {
	previous := WineExperimentSelected("运行 Wine 的 KNN 标准化对比实验，k=3，随机种子 7。", "")
	for _, q := range []string{
		"其他条件不变，先别跑，继续讲一下原理。",
		"解释一下把 k 从 3 改成 5 再跑一次为什么准确率会变化。",
		"帮我讲一下 Wine 的 KNN 标准化实验怎么跑。",
		"帮我解释这段 Wine 的 KNN 标准化 Python 代码。",
	} {
		got := WineExperimentSelected(q, previous)
		if strings.HasPrefix(got, "已本地") || !strings.HasPrefix(got, "未运行") {
			t.Errorf("WineExperimentSelected(%q) should refuse/not run: %q", q, got)
			continue
		}
		if !strings.Contains(got, "未执行计算") {
			t.Errorf("WineExperimentSelected(%q) missing refusal reason: %q", q, got)
		}
	}
	if WineContinuationCue("其他条件不变，先别跑") {
		t.Error("explicit refusal must not count as continuation execution cue")
	}
}

func TestWineRefusesAmbiguousKAndUnsupportedConditions(t *testing.T) {
	previous := WineExperimentSelected("运行 Wine 的 KNN 标准化对比实验，k=3，随机种子 7。", "")
	cases := []struct {
		q    string
		want string
	}{
		{"请运行 Wine 的 KNN 标准化实验，k=3 或 k=5，随机种子 7", "冲突"},
		{"请运行 Wine 的 KNN 标准化实验，k 在 3 到 5 之间，随机种子 7", "冲突"},
		{"请运行 Wine 的 KNN 标准化实验，k=5，k=3，随机种子 7", "冲突"},
		{"帮我跑一下 Wine 的 KNN 归一化实验，k=5，随机种子 7", "z-score"},
		{"帮我跑一下 Wine 的 KNN 标准化实验，用距离加权投票，k=5，随机种子 7", "多数投票"},
		{"帮我跑一下 Wine 的 KNN 标准化实验，训练集用 100 个样本，k=5，随机种子 7", "124"},
		{"帮我跑一下 Wine 的 KNN 标准化实验，随机种子 7 和 8", "随机种子"},
	}
	for _, tc := range cases {
		got := WineExperimentSelected(tc.q, previous)
		if !strings.HasPrefix(got, "未运行") || strings.Contains(got, "已本地") || !strings.Contains(got, tc.want) {
			t.Errorf("WineExperimentSelected(%q) = %q, want 未运行 reason %q", tc.q, got, tc.want)
		}
	}
}
