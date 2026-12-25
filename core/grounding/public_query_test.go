package grounding

import (
	"strings"
	"testing"
)

func TestAnalyzePublicQueryExtractsMinimalPublicTarget(t *testing.T) {
	cases := []struct {
		name      string
		question  string
		query     string
		requested bool
		refused   bool
	}{
		{
			name:      "strips student id and score",
			question:  "学号 STUDENT_QA_42，我上次考试只有43分，请联网查一下 scikit-learn 最新版",
			query:     "scikit-learn 最新版本",
			requested: true,
		},
		{
			name:      "go release date",
			question:  "帮我查一下最新版 Go 的发布时间",
			query:     "Go 最新版本",
			requested: true,
		},
		{
			name:      "english release query",
			question:  "search online for the latest Go release",
			query:     "Go latest release",
			requested: true,
		},
		{
			name:      "multiline topic and request",
			question:  "第一行“scikit-learn 的版本说明”，第二行“请联网查一下最新版”",
			query:     "scikit-learn 最新版本",
			requested: true,
		},
		{
			name:      "new software name",
			question:  "请联网查一下 Kubernetes 最新版本",
			query:     "Kubernetes 最新版本",
			requested: true,
		},
		{
			name:      "public topic sentence",
			question:  "请联网核实一下 2024 年诺贝尔物理学奖的获得者",
			query:     "2024 年诺贝尔物理学奖",
			requested: true,
		},
		{
			name:      "name and email",
			question:  "我叫王小明，邮箱 wang@example.com，请联网查一下 Node.js 最新版",
			query:     "Node.js 最新版本",
			requested: true,
		},
		{
			name:      "refusal still records unmet request",
			question:  "请用本地内容，别去外网上找。帮我查一下 scikit-learn 最新版",
			requested: true,
			refused:   true,
		},
		{
			name:     "refusal without request",
			question: "不用搜索，直接讲 KNN",
			refused:  true,
		},
		{
			name:     "concept discussion",
			question: "我的目标是弄懂什么叫“联网搜索”，举个例子",
		},
		{
			name:      "vague verification",
			question:  "请联网核实最新版本",
			requested: true,
		},
		{
			name:      "vague conclusion",
			question:  "请帮我核实一下这个结论",
			requested: true,
		},
		{
			name:      "vague claim",
			question:  "帮我查证一下这个说法",
			requested: true,
		},
		{
			name:     "lesson lookup stays local",
			question: "帮我查一下课件里的公式",
		},
		{
			name:     "search engine principle",
			question: "搜索引擎的工作原理是什么？",
		},
		{
			name:     "why cannot search",
			question: "为什么不能联网搜索？",
		},
		{
			name:      "vague news",
			question:  "最近有什么新闻？请联网搜索一下",
			requested: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := AnalyzePublicQuery(tc.question)
			if got.Query != tc.query || got.Requested != tc.requested || got.Refused != tc.refused {
				t.Fatalf("AnalyzePublicQuery(%q) = %+v, want query=%q requested=%v refused=%v",
					tc.question, got, tc.query, tc.requested, tc.refused)
			}
		})
	}
}

func TestAnalyzePublicQueryNeverLeaksPrivateFields(t *testing.T) {
	q := "学号 STUDENT_QA_42，姓名张三，邮箱 zhangsan@example.com，电话 13800138000，我上次考试只有43分，请联网查一下 scikit-learn 最新版"
	got := AnalyzePublicQuery(q)
	if got.Query != "scikit-learn 最新版本" {
		t.Fatalf("unexpected query: %q", got.Query)
	}
	for _, bad := range []string{"STUDENT_QA_42", "张三", "zhangsan@example.com", "13800138000", "43", "姓名", "学号"} {
		if strings.Contains(got.Query, bad) {
			t.Fatalf("query leaked %q: %q", bad, got.Query)
		}
	}
}

func TestNoUnrelatedSearchContext(t *testing.T) {
	for _, q := range []string{
		"张同学今天没来\n请联网查一下最新版",
		"SecretProject\n请联网查一下最新版",
		"请联网查一下张三的住址", "请联网查一下 13800138000",
		"请联网查一下私人笔记中这段话", "请联网查一下 STUDENT_QA_42 最新版",
		"请联网查一下 alice@example.com 最新版", "请联网查一下 张三 的版本说明",
		"请联网查一下 43分 最新版本",
	} {
		if got := AnalyzePublicQuery(q); got.Query != "" {
			t.Errorf("%q leaked %q", q, got.Query)
		}
	}
}
