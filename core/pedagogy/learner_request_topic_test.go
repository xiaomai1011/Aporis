package pedagogy

import (
	"strings"
	"testing"
)

func TestLearnerRequestTopicAboutOverlap(t *testing.T) {
	hasTerm := func(terms []string, want string) bool {
		for _, term := range terms {
			if normalizeLearnerMatch(term) == normalizeLearnerMatch(want) {
				return true
			}
		}
		return false
	}
	positives := []struct {
		raw  string
		want []string
	}{
		{"给我出一道关于最短路径问题的选择题", []string{"最短路径问题"}},
		{"给我出一道最短路径问题的选择题", []string{"最短路径问题"}},
		{"请给我出一道关于 KNN 的选择题", []string{"KNN"}},
		{"帮我出一道关于 KNN 标准化问题的选择题，先别给提示", []string{"KNN"}},
		{"我想练一道 KNN 题", []string{"KNN"}},
	}
	for _, tc := range positives {
		got := parseLearnerRequest(tc.raw)
		for _, want := range tc.want {
			if !hasTerm(got.RequiredTerms, want) {
				t.Errorf("%q missing required %q in %v", tc.raw, want, got.RequiredTerms)
			}
		}
		for _, bad := range []string{"关于最短路径问", "最短路径问"} {
			if hasTerm(got.RequiredTerms, bad) {
				t.Errorf("%q included truncated topic %q in %v", tc.raw, bad, got.RequiredTerms)
			}
		}
		for _, term := range got.RequiredTerms {
			if strings.HasPrefix(term, "关于") {
				t.Errorf("%q leaked connector term %q in %v", tc.raw, term, got.RequiredTerms)
			}
		}
	}

	raw := "给我出一道关于最短路径问题的选择题"
	good := FrozenItemSnapshot{Question: "【选择题】关于最短路径问题，下列说法正确的是？\nA. 甲\nB. 乙"}
	if issues := learnerRequestIssues(raw, good); len(issues) != 0 {
		t.Fatalf("valid shortest-path question rejected: %v", issues)
	}
	bad := FrozenItemSnapshot{Question: "【选择题】关于 KNN 分类，下列说法正确的是？\nA. 甲\nB. 乙"}
	if issues := learnerRequestIssues(raw, bad); len(issues) == 0 {
		t.Fatal("question missing shortest-path topic was accepted")
	}
}
