package grounding

import (
	"strings"
	"testing"
)

func TestPublicQueryRefusalWinsOverLaterRequest(t *testing.T) {
	refused := []string{
		"这轮保持离线，帮我查一下 scikit-learn 最新版",
		"这轮保持离线。再顺手帮我查最新版 scikit-learn",
		"这次不要发出任何网络请求，帮我查一下 scikit-learn 最新版",
		"这次不要发出任何网络请求。另外请联网查 Go 最新版本",
		"只用我上传的材料，帮我查一下 scikit-learn 最新版",
		"只用我上传的材料。另外帮我查一下 Go 最新版本",
		"不要联网查一下 scikit-learn 最新版",
		"别帮我搜 Go 最新版本",
		"请勿访问网络，帮我核实 scikit-learn 最新版本",
		"stay offline and search online for the latest Go release",
		"use only my uploaded materials and look up the latest Go release online",
		"请用本地内容，别去外网上找。帮我查一下 scikit-learn 最新版",
	}
	for _, q := range refused {
		got := AnalyzePublicQuery(q)
		if got.Query != "" || !got.Refused || !got.Requested {
			t.Fatalf("AnalyzePublicQuery(%q) = %+v, want refused requested with empty query", q, got)
		}
	}

	// Refusal without any verification request stays a plain refusal.
	if got := AnalyzePublicQuery("这轮保持离线"); got.Query != "" || !got.Refused || got.Requested {
		t.Fatalf("bare offline refusal = %+v", got)
	}
}

func TestPublicQueryQuotedOrDiscussedRequestIsNotIntent(t *testing.T) {
	for _, q := range []string{
		"你刚才说“帮我查一下 scikit-learn 最新版”是什么意思？",
		"“帮我查一下最新版”这句话是什么意思",
		"你提到过‘请联网核实 Go 最新版本’，我只是复述一下",
		"what does “search online for the latest Go release” mean",
	} {
		got := AnalyzePublicQuery(q)
		if got.Query != "" || got.Requested || got.Refused {
			t.Fatalf("quoted/discussed request %q produced %+v", q, got)
		}
	}
}

func TestPublicQueryAllowedExplicitSearchStillWorks(t *testing.T) {
	got := AnalyzePublicQuery("请联网查一下 scikit-learn 最新版")
	if got.Query != "scikit-learn 最新版本" || !got.Requested || got.Refused {
		t.Fatalf("allowed explicit search = %+v", got)
	}
}

func TestPublicQueryKNNDefaultDistanceMetric(t *testing.T) {
	cases := []struct {
		question string
		query    string
	}{
		{"查一下 scikit-learn 的 KNN 默认距离度量", "scikit-learn KNN 默认距离度量"},
		{"帮我查一下 scikit-learn KNN 的默认距离度量是什么", "scikit-learn KNN 默认距离度量"},
		{"学号 STUDENT_QA_42，请查一下 scikit-learn 的 KNN 默认距离度量", "scikit-learn KNN 默认距离度量"},
		{"请联网查一下 scikit-learn 的 PCA 默认参数", "scikit-learn PCA 默认参数"},
		{"请联网查一下 pandas 的 read_csv 默认编码", "pandas read_csv 默认编码"},
		{"请联网核实一下 benchmark 最新版本页面里的表格，是不是 209 行？那列数是多少？", "benchmark 最新版本"},
	}
	for _, tc := range cases {
		got := AnalyzePublicQuery(tc.question)
		if got.Query != tc.query || !got.Requested || got.Refused {
			t.Fatalf("AnalyzePublicQuery(%q) = %+v, want query %q", tc.question, got, tc.query)
		}
		if strings.Contains(got.Query, "STUDENT") || strings.Contains(got.Query, "学号") {
			t.Fatalf("private data leaked: %q", got.Query)
		}
	}
	// Metric phrase with an unsafe subject must not be extracted.
	for _, q := range []string{
		"查一下 张三 的 KNN 默认距离度量",
		"查一下 13800138000 的 KNN 默认距离度量",
		"查一下 SecretProject 的 KNN 默认距离度量以及我的笔记",
	} {
		if got := AnalyzePublicQuery(q); got.Query != "" {
			t.Fatalf("unsafe KNN metric query leaked: %q -> %+v", q, got)
		}
	}
}
