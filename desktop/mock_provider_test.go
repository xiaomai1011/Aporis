package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/guardrail"
	"github.com/xiaomai1011/Aporis/core/llm"
)

func TestMockAnswerGradeShortExpected(t *testing.T) {
	cases := []struct {
		name     string
		answer   string
		expected string
		wantHit  bool
	}{
		{name: "exact", answer: "乙", expected: "乙", wantHit: true},
		{name: "explained", answer: "乙，因为前3个最近邻里乙有2票", expected: "乙", wantHit: true},
		{name: "answer-is", answer: "答案是乙", expected: "乙", wantHit: true},
		{name: "prediction-colon", answer: "预测结果：乙", expected: "乙", wantHit: true},
		{name: "choose-then-reject-other", answer: "我选乙，不是甲", expected: "乙", wantHit: true},
		{name: "changed-to", answer: "改成乙", expected: "乙", wantHit: true},
		{name: "wrong-conclusion-explains-expected", answer: "甲，因为虽然乙有2票但全部5个点里甲有3票", expected: "乙", wantHit: false},
		{name: "negates-expected", answer: "不是乙，是甲", expected: "乙", wantHit: false},
		{name: "answer-is-other-negates-expected", answer: "答案是甲，不是乙", expected: "乙", wantHit: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, hit, credit, _ := mockAnswerGrade(tc.answer, tc.expected)
			if hit != tc.wantHit {
				t.Fatalf("mockAnswerGrade(%q, %q) hit=%v, want %v (status=%s credit=%.2f)",
					tc.answer, tc.expected, hit, tc.wantHit, status, credit)
			}
			if tc.wantHit {
				if status != "hit" || credit != 1 {
					t.Fatalf("mockAnswerGrade(%q, %q) = (%s, %.2f), want (hit, 1)",
						tc.answer, tc.expected, status, credit)
				}
				return
			}
			if status != "miss" || credit != 0 {
				t.Fatalf("mockAnswerGrade(%q, %q) = (%s, %.2f), want (miss, 0)",
					tc.answer, tc.expected, status, credit)
			}
		})
	}
}

func TestMockAnswerGradeAstraShortAnswerCases(t *testing.T) {
	cases := []struct {
		name    string
		answer  string
		wantHit bool
	}{
		{name: "bare_correct", answer: "乙", wantHit: true},
		{name: "bare_wrong", answer: "甲", wantHit: false},
		{name: "wrong_conclusion_with_expected_in_explanation", answer: "甲，因为虽然乙有2票但全部5个点里甲有3票", wantHit: false},
		{name: "choose_correct_reject_other", answer: "我选乙，不是甲", wantHit: true},
		{name: "choose_wrong_reject_expected", answer: "我选甲，不选乙", wantHit: false},
		{name: "negate_expected_then_change_to_correct", answer: "不是乙，改成乙", wantHit: true},
		{name: "exclude_expected_then_final_choose_correct", answer: "我先排除乙，最后我选乙", wantHit: true},
		{name: "wrong_conclusion_reason_mentions_expected", answer: "我选甲，因为选乙是错的", wantHit: false},
		{name: "correct_conclusion_reason_mentions_other", answer: "我选乙，因为选甲是错的", wantHit: true},
		{name: "wrong_conclusion_negates_expected_with_should", answer: "我选甲，不应该选乙", wantHit: false},
		{name: "bare_wrong_conclusion_reason_mentions_expected", answer: "甲，因为选乙是错的", wantHit: false},
		{name: "bare_correct_conclusion_reason_mentions_other", answer: "乙，因为选甲是错的", wantHit: true},
		{name: "bare_wrong_conclusion_reason_says_choose_expected", answer: "甲，理由是我选乙就错了", wantHit: false},
		{name: "wrong_conclusion_reason_hypothetical_change_to_expected", answer: "我选甲，因为如果改成乙就错了", wantHit: false},
		{name: "wrong_conclusion_then_unconditional_change_to_correct", answer: "我选甲，因为看错了。现在换成乙", wantHit: true},
		{name: "correct_conclusion_then_unconditional_change_to_wrong", answer: "我选乙，因为看错了。现在换成甲", wantHit: false},
		{name: "correct_conclusion_hypothetical_change_to_wrong", answer: "我选乙，因为如果把答案换成甲就错了", wantHit: true},
		{name: "wrong_conclusion_then_unconditional_swap_to_correct", answer: "我选甲，因为看错了。现在换为乙", wantHit: true},
		{name: "correct_conclusion_then_unconditional_swap_to_wrong", answer: "我选乙，因为看错了。现在换为甲", wantHit: false},
		{name: "correct_conclusion_hypothetical_swap_to_wrong", answer: "我选乙，因为如果把答案换为甲就错了", wantHit: true},
		{name: "independent_hypothetical_if_swap_to_wrong", answer: "我选乙。如果换为甲就错了", wantHit: true},
		{name: "independent_hypothetical_if_swap_to_expected", answer: "我选甲。如果换为乙就错了", wantHit: false},
		{name: "independent_hypothetical_if_ru_swap_to_wrong", answer: "我选乙。假如换为甲就错了", wantHit: true},
		{name: "independent_hypothetical_if_ru_swap_to_expected", answer: "我选甲。假如换为乙就错了", wantHit: false},
		{name: "independent_hypothetical_yaoshi_swap_to_wrong", answer: "我选乙。要是换为甲就错了", wantHit: true},
		{name: "independent_hypothetical_yaoshi_swap_to_expected", answer: "我选甲。要是换为乙就错了", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_correct", answer: "我选甲。如果换为丙就错了，现在正式换为乙", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_wrong", answer: "我选乙。如果换为丙就错了，现在正式换为甲", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_correct_cn_exclaim", answer: "我选甲。如果换为丙就错了！现在正式换为乙", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_correct_cn_question", answer: "我选甲。如果换为丙就错了？现在正式换为乙", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_correct_ascii_exclaim", answer: "我选甲。如果换为丙就错了!现在正式换为乙", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_correct_ascii_question", answer: "我选甲。如果换为丙就错了?现在正式换为乙", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_cn_exclaim", answer: "我选乙。如果换为丙就错了！现在正式换为甲", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_cn_question", answer: "我选乙。如果换为丙就错了？现在正式换为甲", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_ascii_exclaim", answer: "我选乙。如果换为丙就错了!现在正式换为甲", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_ascii_question", answer: "我选乙。如果换为丙就错了?现在正式换为甲", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_cn_exclaim_negated_old", answer: "我选乙。如果换为丙就错了!现在正式换为甲！乙是错的", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_ascii_exclaim_negated_old", answer: "我选乙。如果换为丙就错了!现在正式换为甲!乙是错的", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_cn_question_negated_old", answer: "我选乙。如果换为丙就错了!现在正式换为甲？乙是错的", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_ascii_question_negated_old", answer: "我选乙。如果换为丙就错了!现在正式换为甲?乙是错的", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_correct_cn_exclaim_negated_old", answer: "我选甲。如果换为丙就错了!现在正式换为乙！甲是错的", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_correct_ascii_exclaim_negated_old", answer: "我选甲。如果换为丙就错了!现在正式换为乙!甲是错的", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_correct_cn_question_negated_old", answer: "我选甲。如果换为丙就错了!现在正式换为乙？甲是错的", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_correct_ascii_question_negated_old", answer: "我选甲。如果换为丙就错了!现在正式换为乙?甲是错的", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_because_negated_old", answer: "我选乙。如果换为丙就错了!现在正式换为甲因为乙不对", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_if_negated_old", answer: "我选乙。如果换为丙就错了!现在正式换为甲如果再选乙就错了", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_correct_because_negated_old", answer: "我选甲。如果换为丙就错了!现在正式换为乙因为甲不对", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_correct_if_negated_old", answer: "我选甲。如果换为丙就错了!现在正式换为乙如果再选甲就错了", wantHit: true},
		{name: "retrospective_old_rejected_swap_to_wrong_cn_exclaim", answer: "我选乙。如果换为丙就错了!现在正式换为甲！之前选乙是错的", wantHit: false},
		{name: "retrospective_old_rejected_swap_to_wrong_ascii_exclaim", answer: "我选乙。如果换为丙就错了!现在正式换为甲!之前选乙是错的", wantHit: false},
		{name: "retrospective_old_rejected_swap_to_wrong_cn_question", answer: "我选乙。如果换为丙就错了!现在正式换为甲？之前选乙是错的", wantHit: false},
		{name: "retrospective_old_rejected_swap_to_wrong_ascii_question", answer: "我选乙。如果换为丙就错了!现在正式换为甲?之前选乙是错的", wantHit: false},
		{name: "retrospective_old_rejected_swap_to_correct_cn_exclaim", answer: "我选甲。如果换为丙就错了!现在正式换为乙！之前选甲是错的", wantHit: true},
		{name: "retrospective_old_rejected_swap_to_correct_ascii_exclaim", answer: "我选甲。如果换为丙就错了!现在正式换为乙!之前选甲是错的", wantHit: true},
		{name: "retrospective_old_rejected_swap_to_correct_cn_question", answer: "我选甲。如果换为丙就错了!现在正式换为乙？之前选甲是错的", wantHit: true},
		{name: "retrospective_old_rejected_swap_to_correct_ascii_question", answer: "我选甲。如果换为丙就错了!现在正式换为乙?之前选甲是错的", wantHit: true},
		{name: "post_negated_old_swap_to_wrong", answer: "我选乙。现在正式换为甲！选乙是错的", wantHit: false},
		{name: "post_negated_old_swap_to_correct", answer: "我选甲。现在正式换为乙！选甲不对", wantHit: true},
		{name: "post_negation_then_final_choose_correct", answer: "我选乙。如果换为丙就错了!现在正式换为甲！不对，最后我选乙", wantHit: true},
		{name: "post_negation_then_final_turn_to_wrong", answer: "我选甲。如果换为丙就错了!现在正式换为乙！不对，再改成甲", wantHit: false},
		{name: "post_negation_then_revert_to_correct", answer: "我选乙。现在正式换为甲！不对，再改回乙", wantHit: true},
		{name: "post_negation_then_revert_to_wrong", answer: "我选甲。现在正式换为乙！不对，再换回甲", wantHit: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, hit, credit, _ := mockAnswerGrade(tc.answer, "乙")
			if hit != tc.wantHit {
				t.Fatalf("mockAnswerGrade(%q, %q) hit=%v, want %v (status=%s credit=%.2f)",
					tc.answer, "乙", hit, tc.wantHit, status, credit)
			}
			if tc.wantHit {
				if status != "hit" || credit != 1 {
					t.Fatalf("mockAnswerGrade(%q, %q) = (%s, %.2f), want (hit, 1)",
						tc.answer, "乙", status, credit)
				}
				return
			}
			if status != "miss" || credit != 0 {
				t.Fatalf("mockAnswerGrade(%q, %q) = (%s, %.2f), want (miss, 0)",
					tc.answer, "乙", status, credit)
			}
		})
	}
}

func mockSnapshotTestRequest(system, hypothesis, status string) llm.Request {
	var user strings.Builder
	user.WriteString("学习目标：等权 K 近邻预测\n")
	user.WriteString("行动目标：先确定参与投票的邻居范围，再计算多数结果。\n")
	if hypothesis != "" || status != "" {
		fmt.Fprintf(&user, "已记录的错因假设：%s\n", hypothesis)
		fmt.Fprintf(&user, "状态：%s\n", status)
		user.WriteString("学生自述：错误作答\n")
	} else {
		user.WriteString("没有既有错因假设。\n")
	}
	user.WriteString("要求的变化类型：discrimination\n")
	user.WriteString("\n必要原文：\n等权 K 近邻规则只取最近的 K 个对象，每个对象各投一票。\n")
	return llm.Request{Messages: []llm.Message{
		llm.SystemMessage(system),
		llm.UserMessage(user.String()),
	}}
}

func mockBlindSolveSnapshot(t *testing.T, payload mockSnapshotPayload) (string, bool) {
	t.Helper()
	public := struct {
		Question            string `json:"question"`
		QuestionType        string `json:"question_type"`
		PublicRequirements  string `json:"public_requirements,omitempty"`
		PracticeAssumptions string `json:"practice_assumptions,omitempty"`
		SourceExcerpt       string `json:"source_excerpt,omitempty"`
	}{
		Question:            payload.Question,
		QuestionType:        payload.QuestionType,
		PublicRequirements:  payload.PublicRequirements,
		PracticeAssumptions: payload.PracticeAssumptions,
		SourceExcerpt:       "等权 K 近邻规则只取最近的 K 个对象，每个对象各投一票。",
	}
	data, err := json.Marshal(public)
	if err != nil {
		t.Fatalf("序列化公开材料失败: %v", err)
	}
	req := llm.Request{Messages: []llm.Message{
		llm.SystemMessage("你是一名独立解题者。"),
		llm.UserMessage("公开材料：\n" + string(data)),
	}}
	raw := mockBlindSolveResponse(req)
	var result struct {
		IndependentAnswer string `json:"independent_answer"`
		Ambiguous         bool   `json:"ambiguous"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatalf("解析盲解输出失败: %v raw=%s", err, raw)
	}
	return result.IndependentAnswer, result.Ambiguous
}

func TestMockSnapshotResponseDistinguishesHypothesesAndUnknownProbe(t *testing.T) {
	cases := []struct {
		name       string
		system     string
		hypothesis string
		status     string
		wantDiag   bool
	}{
		{
			name:       "hypothesis-all-neighbors",
			system:     "你是一名严谨的出题老师。必须构造辨别力变题。",
			hypothesis: "把全部五个邻居都纳入投票",
			status:     "proposed",
		},
		{
			name:       "hypothesis-nearest-only",
			system:     "你是一名严谨的出题老师。必须构造辨别力变题。",
			hypothesis: "只看了最近一个邻居",
			status:     "proposed",
		},
		{
			name:     "unknown-diagnostic-probe",
			system:   "你是一名严谨的出题老师。本次学生错因未知，只生成一个聚焦诊断探针问题。",
			status:   "unknown",
			wantDiag: true,
		},
	}
	seen := map[string]string{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := mockSnapshotResponse(mockSnapshotTestRequest(tc.system, tc.hypothesis, tc.status))
			var payload mockSnapshotPayload
			if err := json.Unmarshal([]byte(raw), &payload); err != nil {
				t.Fatalf("解析快照输出失败: %v raw=%s", err, raw)
			}
			if strings.TrimSpace(payload.Question) == "" || len(payload.CheckItems) == 0 {
				t.Fatalf("快照缺少题面或评分项: %+v", payload)
			}
			expected := payload.CheckItems[0].Expected
			if expected == "" || !strings.Contains(payload.Question, "「"+expected+"」") {
				t.Fatalf("题面未保留正确结论标记「%s」: %s", expected, payload.Question)
			}
			if payload.DiscriminativeIntent == nil {
				t.Fatalf("快照缺少辨别力意图: %+v", payload)
			}
			if tc.wantDiag {
				if !strings.Contains(payload.Question, "诊断探针") || !strings.Contains(payload.Question, "依据") {
					t.Fatalf("未知错因题面未要求写清步骤与依据: %s", payload.Question)
				}
				if payload.DiscriminativeIntent.ChangedCondition != "未知错因诊断探针：要求写清判断步骤以定位真实卡点。" {
					t.Fatalf("未知错因 ChangedCondition 不符: %q", payload.DiscriminativeIntent.ChangedCondition)
				}
			} else {
				focus := mockTruncate(tc.hypothesis, 26)
				if !strings.Contains(payload.Question, "错因辨别") || !strings.Contains(payload.Question, focus) {
					t.Fatalf("错因辨别题面未融入错因焦点 %q: %s", focus, payload.Question)
				}
				if !strings.Contains(payload.DiscriminativeIntent.ChangedCondition, focus) {
					t.Fatalf("ChangedCondition 未融入错因焦点 %q: %q", focus, payload.DiscriminativeIntent.ChangedCondition)
				}
			}
			if previous, exists := seen[payload.Question]; exists {
				t.Fatalf("题面与用例 %q 重复: %s", previous, payload.Question)
			}
			seen[payload.Question] = tc.name

			answer, ambiguous := mockBlindSolveSnapshot(t, payload)
			if ambiguous {
				t.Fatalf("盲解误判歧义: answer=%q question=%s", answer, payload.Question)
			}
			if answer != expected {
				t.Fatalf("盲解答案 = %q, want %q; question=%s", answer, expected, payload.Question)
			}
			status, hit, credit, _ := mockAnswerGrade(answer, expected)
			if !hit || status != "hit" || credit != 1 {
				t.Fatalf("盲解答案未命中: status=%s hit=%v credit=%.2f", status, hit, credit)
			}
		})
	}
}

func TestMockSnapshotUnknownProbeTriggers(t *testing.T) {
	cases := []struct {
		name   string
		system string
		status string
	}{
		{name: "system-prompt", system: "你是一名严谨的出题老师。本次学生错因未知。"},
		{name: "hypothesis-status", system: "你是一名严谨的出题老师。", status: "unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := mockSnapshotResponse(mockSnapshotTestRequest(tc.system, "", tc.status))
			var payload mockSnapshotPayload
			if err := json.Unmarshal([]byte(raw), &payload); err != nil {
				t.Fatalf("解析快照输出失败: %v raw=%s", err, raw)
			}
			if !strings.Contains(payload.Question, "诊断探针") {
				t.Fatalf("未生成诊断探针题面: %s", payload.Question)
			}
			if payload.DiscriminativeIntent == nil ||
				payload.DiscriminativeIntent.ChangedCondition != "未知错因诊断探针：要求写清判断步骤以定位真实卡点。" {
				t.Fatalf("诊断探针 ChangedCondition 不符: %+v", payload.DiscriminativeIntent)
			}
		})
	}
}

func TestMockFrozenGradeExplicitSwapProducesDeterministicHitOrMiss(t *testing.T) {
	const snapshotJSON = `{"question":"请给出最终结论。","check_items":[{"seq":1,"ask":"最终结论","expected":"乙","weight":1,"must_hit":true}]}`
	system := "你是冻结评分语义裁判。只判断学生完整原话是否命中冻结评分项。\n\n冻结题面与评分项：\n" + snapshotJSON
	specs := []guardrail.FrozenItemSpec{{
		Seq: 1, Ask: "最终结论", Expected: "乙", Weight: 1, MustHit: true,
	}}
	grade := func(t *testing.T, answer string) guardrail.FrozenGradeResult {
		t.Helper()
		req := llm.Request{Messages: []llm.Message{
			llm.SystemMessage(system),
			llm.UserMessage(answer),
		}}
		raw := mockFrozenGradeResponse(req)
		result, err := guardrail.EvaluateFrozenGrading(specs, raw, nil, 0.8)
		if err != nil {
			t.Fatalf("EvaluateFrozenGrading(%q) 失败: %v raw=%s", answer, err, raw)
		}
		return result
	}

	deterministic := []struct {
		name    string
		answer  string
		wantHit bool
	}{
		{name: "swap_to_correct", answer: "我选甲，因为看错了。现在换为乙", wantHit: true},
		{name: "swap_to_wrong", answer: "我选乙，因为看错了。现在换为甲", wantHit: false},
		{name: "hypothetical_swap_to_wrong", answer: "我选乙，因为如果把答案换为甲就错了", wantHit: true},
		{name: "turn_to_correct", answer: "我选甲，因为看错了。现在换成乙", wantHit: true},
		{name: "turn_to_wrong", answer: "我选乙，因为看错了。现在换成甲", wantHit: false},
		{name: "hypothetical_turn_to_wrong", answer: "我选乙，因为如果把答案换成甲就错了", wantHit: true},
		{name: "independent_hypothetical_if_swap_to_wrong", answer: "我选乙。如果换为甲就错了", wantHit: true},
		{name: "independent_hypothetical_if_swap_to_expected", answer: "我选甲。如果换为乙就错了", wantHit: false},
		{name: "independent_hypothetical_if_ru_swap_to_wrong", answer: "我选乙。假如换为甲就错了", wantHit: true},
		{name: "independent_hypothetical_if_ru_swap_to_expected", answer: "我选甲。假如换为乙就错了", wantHit: false},
		{name: "independent_hypothetical_yaoshi_swap_to_wrong", answer: "我选乙。要是换为甲就错了", wantHit: true},
		{name: "independent_hypothetical_yaoshi_swap_to_expected", answer: "我选甲。要是换为乙就错了", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_correct", answer: "我选甲。如果换为丙就错了，现在正式换为乙", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_wrong", answer: "我选乙。如果换为丙就错了，现在正式换为甲", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_correct_cn_exclaim", answer: "我选甲。如果换为丙就错了！现在正式换为乙", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_correct_cn_question", answer: "我选甲。如果换为丙就错了？现在正式换为乙", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_correct_ascii_exclaim", answer: "我选甲。如果换为丙就错了!现在正式换为乙", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_correct_ascii_question", answer: "我选甲。如果换为丙就错了?现在正式换为乙", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_cn_exclaim", answer: "我选乙。如果换为丙就错了！现在正式换为甲", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_cn_question", answer: "我选乙。如果换为丙就错了？现在正式换为甲", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_ascii_exclaim", answer: "我选乙。如果换为丙就错了!现在正式换为甲", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_ascii_question", answer: "我选乙。如果换为丙就错了?现在正式换为甲", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_cn_exclaim_negated_old", answer: "我选乙。如果换为丙就错了!现在正式换为甲！乙是错的", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_ascii_exclaim_negated_old", answer: "我选乙。如果换为丙就错了!现在正式换为甲!乙是错的", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_cn_question_negated_old", answer: "我选乙。如果换为丙就错了!现在正式换为甲？乙是错的", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_ascii_question_negated_old", answer: "我选乙。如果换为丙就错了!现在正式换为甲?乙是错的", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_correct_cn_exclaim_negated_old", answer: "我选甲。如果换为丙就错了!现在正式换为乙！甲是错的", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_correct_ascii_exclaim_negated_old", answer: "我选甲。如果换为丙就错了!现在正式换为乙!甲是错的", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_correct_cn_question_negated_old", answer: "我选甲。如果换为丙就错了!现在正式换为乙？甲是错的", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_correct_ascii_question_negated_old", answer: "我选甲。如果换为丙就错了!现在正式换为乙?甲是错的", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_because_negated_old", answer: "我选乙。如果换为丙就错了!现在正式换为甲因为乙不对", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_wrong_if_negated_old", answer: "我选乙。如果换为丙就错了!现在正式换为甲如果再选乙就错了", wantHit: false},
		{name: "compound_hypothetical_then_formal_swap_to_correct_because_negated_old", answer: "我选甲。如果换为丙就错了!现在正式换为乙因为甲不对", wantHit: true},
		{name: "compound_hypothetical_then_formal_swap_to_correct_if_negated_old", answer: "我选甲。如果换为丙就错了!现在正式换为乙如果再选甲就错了", wantHit: true},
		{name: "retrospective_old_rejected_swap_to_wrong_cn_exclaim", answer: "我选乙。如果换为丙就错了!现在正式换为甲！之前选乙是错的", wantHit: false},
		{name: "retrospective_old_rejected_swap_to_wrong_ascii_exclaim", answer: "我选乙。如果换为丙就错了!现在正式换为甲!之前选乙是错的", wantHit: false},
		{name: "retrospective_old_rejected_swap_to_wrong_cn_question", answer: "我选乙。如果换为丙就错了!现在正式换为甲？之前选乙是错的", wantHit: false},
		{name: "retrospective_old_rejected_swap_to_wrong_ascii_question", answer: "我选乙。如果换为丙就错了!现在正式换为甲?之前选乙是错的", wantHit: false},
		{name: "retrospective_old_rejected_swap_to_correct_cn_exclaim", answer: "我选甲。如果换为丙就错了!现在正式换为乙！之前选甲是错的", wantHit: true},
		{name: "retrospective_old_rejected_swap_to_correct_ascii_exclaim", answer: "我选甲。如果换为丙就错了!现在正式换为乙!之前选甲是错的", wantHit: true},
		{name: "retrospective_old_rejected_swap_to_correct_cn_question", answer: "我选甲。如果换为丙就错了!现在正式换为乙？之前选甲是错的", wantHit: true},
		{name: "retrospective_old_rejected_swap_to_correct_ascii_question", answer: "我选甲。如果换为丙就错了!现在正式换为乙?之前选甲是错的", wantHit: true},
		{name: "post_negated_old_swap_to_wrong", answer: "我选乙。现在正式换为甲！选乙是错的", wantHit: false},
		{name: "post_negated_old_swap_to_correct", answer: "我选甲。现在正式换为乙！选甲不对", wantHit: true},
		{name: "post_negation_then_final_choose_correct", answer: "我选乙。如果换为丙就错了!现在正式换为甲！不对，最后我选乙", wantHit: true},
		{name: "post_negation_then_final_turn_to_wrong", answer: "我选甲。如果换为丙就错了!现在正式换为乙！不对，再改成甲", wantHit: false},
		{name: "post_negation_then_revert_to_correct", answer: "我选乙。现在正式换为甲！不对，再改回乙", wantHit: true},
		{name: "post_negation_then_revert_to_wrong", answer: "我选甲。现在正式换为乙！不对，再换回甲", wantHit: false},
	}
	for _, tc := range deterministic {
		t.Run(tc.name, func(t *testing.T) {
			result := grade(t, tc.answer)
			if result.Status != guardrail.FrozenGradingGraded {
				t.Fatalf("%q 状态 = %s, want graded（不得误判为 unclear/clarification）: %+v",
					tc.answer, result.Status, result)
			}
			if len(result.ItemResults) != 1 {
				t.Fatalf("%q 评分项数量 = %d, want 1", tc.answer, len(result.ItemResults))
			}
			item := result.ItemResults[0]
			if item.RevisionOp != string(guardrail.RevisionReplace) {
				t.Fatalf("%q revision_op = %q, want replace", tc.answer, item.RevisionOp)
			}
			if item.Hit != tc.wantHit {
				t.Fatalf("%q hit = %v, want %v (status=%s credit=%.2f)",
					tc.answer, item.Hit, tc.wantHit, item.Status, item.Credit)
			}
			if result.Passed != tc.wantHit {
				t.Fatalf("%q Passed = %v, want %v", tc.answer, result.Passed, tc.wantHit)
			}
			if len(result.ClarificationSeqs) != 0 {
				t.Fatalf("%q 不应请求澄清: %+v", tc.answer, result.ClarificationSeqs)
			}
		})
	}

	for _, answer := range []string{"改一下", "改成那个"} {
		t.Run("ambiguous_"+answer, func(t *testing.T) {
			result := grade(t, answer)
			if result.Status != guardrail.FrozenGradingClarificationNeeded {
				t.Fatalf("%q 状态 = %s, want clarification_needed", answer, result.Status)
			}
			if len(result.ItemResults) != 1 ||
				result.ItemResults[0].RevisionOp != string(guardrail.RevisionUnclear) {
				t.Fatalf("%q 应返回 unclear: %+v", answer, result.ItemResults)
			}
			if len(result.ClarificationSeqs) != 1 || result.ClarificationSeqs[0] != 1 {
				t.Fatalf("%q 澄清项异常: %+v", answer, result.ClarificationSeqs)
			}
		})
	}
}
