package experiment

import (
	"strings"
	"testing"
)

func TestEmptyCode(t *testing.T) {
	for _, code := range []string{"", "   \n\t\n"} {
		out, err := Evaluate(code)
		if err != nil {
			t.Fatalf("Evaluate(%q) error: %v", code, err)
		}
		if out != "" {
			t.Fatalf("Evaluate(%q) = %q, want empty", code, out)
		}
	}
}

func TestNormalOutput(t *testing.T) {
	code := `
x = 3
y = 4
print("x + y =", x + y)
print("x * y =", x * y)
print("平均:", mean([1, 2, 3, 4]))
print("平方根:", sqrt(9))
print("绝对值:", abs(-7), "和:", sum([1, 2, 3]))
`
	out, err := Evaluate(code)
	if err != nil {
		t.Fatalf("Evaluate error: %v", err)
	}
	want := strings.Join([]string{
		"x + y = 7",
		"x * y = 12",
		"平均: 2.5",
		"平方根: 3.0",
		"绝对值: 7 和: 6",
	}, "\n")
	if out != want {
		t.Fatalf("output mismatch:\n got: %q\nwant: %q", out, want)
	}
}

func TestTopLevelControlFlowAndFunctions(t *testing.T) {
	code := `
def classify(n):
    if n >= 60:
        return "通过"
    else:
        return "未通过"

scores = [95, 52, 73]
passed = 0
for s in scores:
    if s >= 60:
        passed += 1
    print(s, classify(s))
print("通过人数:", passed)
sorted_scores = sorted(scores)
print("排序:", sorted_scores)
`
	out, err := Evaluate(code)
	if err != nil {
		t.Fatalf("Evaluate error: %v", err)
	}
	want := strings.Join([]string{
		"95 通过",
		"52 未通过",
		"73 通过",
		"通过人数: 2",
		"排序: [52, 73, 95]",
	}, "\n")
	if out != want {
		t.Fatalf("output mismatch:\n got: %q\nwant: %q", out, want)
	}
}

func TestLoopLimit(t *testing.T) {
	// 大循环在有限步数内被拒绝，而不是一直运行。
	_, err := Evaluate(`
for i in range(150000):
    x = i * 2
`)
	if err == nil {
		t.Fatal("expected step limit error, got nil")
	}
	if !strings.Contains(err.Error(), "步数上限") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestOutputLimit(t *testing.T) {
	_, err := Evaluate(`
for i in range(5000):
    print("这是一行比较长的输出，用来测试输出长度限制", i)
`)
	if err == nil {
		t.Fatal("expected output limit error, got nil")
	}
	if !strings.Contains(err.Error(), "输出过长") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestInputLengthLimit(t *testing.T) {
	code := strings.Repeat("x = 1\n", MaxCodeBytes)
	_, err := Evaluate(code)
	if err == nil || !strings.Contains(err.Error(), "代码过长") {
		t.Fatalf("expected code length error, got %v", err)
	}
}

func TestHighCostExpressionsRejected(t *testing.T) {
	cases := []string{
		"x = 10e300",
		"x = [0] * 1000000",
		"x = 'a' * 1000000",
		"x = 1000000000",
		"x = [0] * 1000000 + [0] * 1000000",
	}
	for _, code := range cases {
		if _, err := Evaluate(code); err == nil {
			t.Fatalf("Evaluate(%q) should be rejected", code)
		}
	}
}

func TestSyntaxErrorHasLocation(t *testing.T) {
	_, err := Evaluate("x = 1\ny = * 2\n")
	if err == nil {
		t.Fatal("expected syntax error")
	}
	if !strings.Contains(err.Error(), "第 2 行") {
		t.Fatalf("syntax error should mention line 2: %v", err)
	}
}

func TestImportNotAllowed(t *testing.T) {
	for _, code := range []string{
		`load("helper.star", "x")`,
		`import os`,
		`from os import path`,
	} {
		_, err := Evaluate(code)
		if err == nil {
			t.Fatalf("Evaluate(%q) should fail", code)
		}
		if strings.Contains(err.Error(), "lesson.star:") {
			t.Fatalf("error should be user-friendly, got: %v", err)
		}
	}
}

func TestWhileAndRecursionRestricted(t *testing.T) {
	_, err := Evaluate("while True:\n    pass\n")
	if err == nil {
		t.Fatal("while loop should be rejected")
	}
	if !strings.Contains(err.Error(), "不支持 while 循环") ||
		strings.Contains(err.Error(), "lesson.star:") ||
		strings.Contains(err.Error(), "this Starlark dialect") {
		t.Fatalf("while error should be localized Chinese without internal path: %v", err)
	}
	_, recErr := Evaluate("def f(n):\n    return f(n - 1)\nprint(f(3))\n")
	if recErr == nil {
		t.Fatal("recursion should be rejected")
	}
	if !strings.Contains(recErr.Error(), "不支持递归") {
		t.Fatalf("recursion error should be localized Chinese: %v", recErr)
	}
}

func TestSmallKNNDemo(t *testing.T) {
	code := `
def knn_predict(train, labels, query, k):
    dists = []
    for i in range(len(train)):
        point = train[i]
        dx = point[0] - query[0]
        dy = point[1] - query[1]
        d = sqrt(dx * dx + dy * dy)
        dists.append((d, labels[i]))
    dists = sorted(dists)
    votes = {}
    for i in range(k):
        label = dists[i][1]
        votes[label] = votes.get(label, 0) + 1
    best_label = ""
    best_count = -1
    for label in votes:
        if votes[label] > best_count:
            best_label = label
            best_count = votes[label]
    return best_label

train = [[0, 0], [1, 1], [5, 5], [6, 5]]
labels = ["A", "A", "B", "B"]
print("预测类别:", knn_predict(train, labels, [2, 2], 3))
print("训练样本数:", len(train))
`
	out, err := Evaluate(code)
	if err != nil {
		t.Fatalf("Evaluate error: %v", err)
	}
	want := "预测类别: A\n训练样本数: 4"
	if out != want {
		t.Fatalf("output mismatch:\n got: %q\nwant: %q", out, want)
	}
}

func TestRuntimeErrorFriendly(t *testing.T) {
	_, err := Evaluate("x = 1\nprint(1 / 0)\n")
	if err == nil {
		t.Fatal("expected runtime error")
	}
	if !strings.Contains(err.Error(), "第 2 行") {
		t.Fatalf("runtime error should mention line 2: %v", err)
	}
	if !strings.Contains(err.Error(), "division by zero") {
		t.Fatalf("expected division by zero message, got: %v", err)
	}
}
