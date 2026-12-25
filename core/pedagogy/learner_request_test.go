package pedagogy

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

func TestLearnerRequestConstraints(t *testing.T) {
	cases := []struct {
		raw       string
		qtype     string
		required  []string
		forbidden []string
	}{
		{"给我出一道用蓝莓举例的 KNN 单选题", learnerQuestionSingleChoice, []string{"蓝莓", "KNN"}, nil},
		{"给我出一道不用标准化的 KNN 题", "", []string{"KNN"}, []string{"标准化"}},
		{"考考我没听懂的部分", "", nil, nil},
		{"我想练一道 KNN 题", "", []string{"KNN"}, nil},
		{"请给我出一道关于 KNN 的选择题", learnerQuestionChoice, []string{"KNN"}, nil},
		{"用橙子924举例的 PCA 多选题，不涉及标准化", learnerQuestionMultipleChoice, []string{"橙子924", "PCA"}, []string{"标准化"}},
	}
	for _, tc := range cases {
		got := parseLearnerRequest(tc.raw)
		if got.QuestionType != tc.qtype {
			t.Errorf("%q type=%q want %q", tc.raw, got.QuestionType, tc.qtype)
		}
		has := func(terms []string, want string) bool {
			for _, term := range terms {
				if strings.EqualFold(normalizeLearnerMatch(term), normalizeLearnerMatch(want)) {
					return true
				}
			}
			return false
		}
		for _, term := range tc.required {
			if !has(got.RequiredTerms, term) {
				t.Errorf("%q missing required %q in %v", tc.raw, term, got.RequiredTerms)
			}
		}
		for _, term := range tc.forbidden {
			if !has(got.ForbiddenTerms, term) {
				t.Errorf("%q missing forbidden %q in %v", tc.raw, term, got.ForbiddenTerms)
			}
		}
	}
}

func TestStartSingleActivityValidatesLearnerRequestBeforeFreeze(t *testing.T) {
	rawRequest := "给我出一道用蓝莓举例的 KNN 单选题，不用标准化"
	first := `{"question_type":"concept","question":"请说明「标准化」与 KNN 的关系。","check_items":[{"seq":1,"ask":"结论","expected":"A","weight":1,"must_hit":true}],"max_score":1}`
	second := `{"question_type":"concept","question":"【单选题】以蓝莓为情境，围绕 KNN：条件标记是「A」对应正确结论，条件标记是「B」对应旧错结论。请选择正确的一项：\nA. A\nB. B\nC. 都不对\nD. 无法确定","check_items":[{"seq":1,"ask":"正确选项","expected":"A","weight":1,"must_hit":true}],"max_score":1}`
	snapshotCalls := 0
	var prompts []string
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		text := ptText(req)
		if strings.Contains(text, "严谨的出题老师") {
			snapshotCalls++
			prompts = append(prompts, text)
			if snapshotCalls == 1 {
				return first, nil
			}
			return second, nil
		}
		return `{"independent_answer":"A","ambiguous":false,"missing_conditions":[],"alternative_methods":[],"notes":""}`, nil
	}
	f := newPTFixture(t, "KNN 取最近的 K 个邻居投票，标准化用于消除量纲差异。", provider, nil)
	target := f.addTarget("标准化与 KNN", "能按条件完成分类判断", "第3章", nil)
	view, err := f.tutor.StartSingleActivity(context.Background(), StartSingleActivityRequest{
		SessionID:      f.session.ID,
		TargetID:       target.ID,
		Kind:           memory.ActivitySinglePractice,
		Mode:           memory.ModePractice,
		LearnerRequest: rawRequest,
	})
	if err != nil {
		t.Fatalf("StartSingleActivity: %v", err)
	}
	if snapshotCalls != 2 {
		t.Fatalf("expected one rewrite after invalid constraint, got %d calls", snapshotCalls)
	}
	for i, prompt := range prompts {
		if !strings.Contains(prompt, rawRequest) {
			t.Fatalf("outbound call %d lost learner request: %s", i+1, prompt)
		}
	}
	if !strings.Contains(prompts[1], "必须满足学生原始要求") {
		t.Fatalf("rewrite prompt did not carry validation issue: %s", prompts[1])
	}
	var frozen FrozenItemSnapshot
	if err := json.Unmarshal([]byte(view.CurrentItem.FrozenSnapshotJSON), &frozen); err != nil {
		t.Fatalf("parse frozen snapshot: %v", err)
	}
	if frozen.LearnerRequest != rawRequest {
		t.Fatalf("frozen learner request=%q want %q", frozen.LearnerRequest, rawRequest)
	}
	for _, want := range []string{"蓝莓", "KNN", "A.", "B.", "C.", "D."} {
		if !strings.Contains(frozen.Question, want) {
			t.Fatalf("frozen question missing %q: %s", want, frozen.Question)
		}
	}
	if strings.Contains(frozen.Question, "标准化") {
		t.Fatalf("frozen question leaked excluded term: %s", frozen.Question)
	}
}

func TestStartSingleActivityRejectsUnrepairedLearnerRequest(t *testing.T) {
	bad := `{"question_type":"concept","question":"请说明 KNN 的关系。","check_items":[{"seq":1,"ask":"结论","expected":"A","weight":1,"must_hit":true}],"max_score":1}`
	provider := &ptProvider{chat: func(req llm.Request) (string, error) { return bad, nil }}
	f := newPTFixture(t, "KNN 取最近的 K 个邻居投票。", provider, nil)
	target := f.addTarget("KNN", "能按条件完成分类判断", "第3章", nil)
	_, err := f.tutor.StartSingleActivity(context.Background(), StartSingleActivityRequest{
		SessionID:      f.session.ID,
		TargetID:       target.ID,
		Kind:           memory.ActivitySinglePractice,
		Mode:           memory.ModePractice,
		LearnerRequest: "给我出一道用蓝莓举例的 KNN 单选题",
	})
	if err == nil || !strings.Contains(err.Error(), "学生原始要求") {
		t.Fatalf("expected learner request rejection, got %v", err)
	}
	acts, listErr := f.store.ListActivities(memory.ActivityFilter{SessionID: f.session.ID})
	if listErr != nil {
		t.Fatal(listErr)
	}
	if len(acts) != 0 {
		t.Fatalf("invalid question must not freeze an activity: %d", len(acts))
	}
}

func TestSingleChoiceRejectsMultiSelectStem(t *testing.T) {
	item := FrozenItemSnapshot{Question: "【多选题】关于蓝莓的 KNN 分类，哪些是正确的？\nA. 先算距离\nB. 再选邻居"}
	if len(learnerRequestIssues("给我出一道用蓝莓举例的 KNN 单选题", item)) == 0 {
		t.Fatal("wrong choice type accepted")
	}
}

func TestLearnerRequestTargetTopicAndDisclaimedExclusion(t *testing.T) {
	// Natural English grammar single-choice item under target "一般过去时" must
	// not be forced to spoil the Chinese tense label verbatim in the stem.
	engStem := FrozenItemSnapshot{
		Question: "Choose the correct verb form:\nYesterday I ____ my friend.\nA. visit\nB. visited\nC. visits\nD. visiting",
	}
	if issues := learnerRequestIssuesForTarget("我准备好了，来一道关于一般过去时的单选题。", engStem, "一般过去时"); len(issues) != 0 {
		t.Fatalf("natural target-aligned English item rejected: %v", issues)
	}
	// If the learner asked for a different topic than the target title, still enforce it.
	if issues := learnerRequestIssuesForTarget("来一道关于最短路径问题的单选题。", engStem, "一般过去时"); len(issues) == 0 {
		t.Fatal("off-topic stem should still be rejected when requested topic differs from target")
	}

	// Explicit disclaimer mentioning the excluded term ("不考虑标准化") is not a violation,
	// whereas positively testing the excluded term ("标准化后的距离") still is.
	disclaimed := FrozenItemSnapshot{
		Question: "【单选题】以蓝莓分类为例，围绕 KNN（不考虑标准化，直接用原始尺寸计算欧氏距离），最近 3 个邻居为 2 熟 1 生，预测结果是？\nA. 熟\nB. 生\nC. 无法确定\nD. 平均",
	}
	if issues := learnerRequestIssuesForTarget("给我出一道用蓝莓举例的 KNN 单选题，不要涉及标准化。", disclaimed, "KNN 投票规则"); len(issues) != 0 {
		t.Fatalf("explicit disclaimer of excluded term should pass: %v", issues)
	}
	violating := FrozenItemSnapshot{
		Question: "【单选题】以蓝莓分类为例，先对特征做标准化再计算 KNN 距离，预测结果是？\nA. 熟\nB. 生",
	}
	if issues := learnerRequestIssuesForTarget("给我出一道用蓝莓举例的 KNN 单选题，不要涉及标准化。", violating, "KNN 投票规则"); len(issues) == 0 {
		t.Fatal("positive use of excluded term must still be rejected")
	}
}
