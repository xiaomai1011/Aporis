package guardrail

import (
	"strings"
	"testing"
)

func TestValidateQuestionRejectsBadCloze(t *testing.T) {
	// 复现实机烂题：第三句「1956 年，（ ？ ）。」悬空整句挖空，第二空把长句目的解释硬塞进填空槽。
	in := QuestionCheckInput{
		Question:     "1950 年，英国数学家、逻辑学家图灵提出了（ ？ ），该测试的目的是判断（ ？ ）。1956 年，（ ？ ）。",
		QuestionType: "recall",
		CheckItems: []QuestionItemSpec{
			{Seq: 1, Ask: "测试名称", Expected: "图灵测试", MustHit: true},
			{Seq: 2, Ask: "测试目的", Expected: "机器能否表现出与人类无法区分的智能行为", MustHit: true},
			{Seq: 3, Ask: "会议名称", Expected: "达特茅斯会议", MustHit: true},
		},
	}
	res := ValidateQuestion(in)
	if res.Allowed {
		t.Fatalf("expected bad cloze rejected, got allowed: %+v", res)
	}
	if !hasRule(res.Violations, "ambiguous_cloze") {
		t.Fatalf("expected ambiguous_cloze, got %+v", res.Violations)
	}
	if !hasRule(res.Violations, "cloze_answer_too_long") {
		t.Fatalf("expected cloze_answer_too_long, got %+v", res.Violations)
	}
}

func TestValidateQuestionAllowsGoodQuestions(t *testing.T) {
	t.Run("recall short blanks with type hint", func(t *testing.T) {
		in := QuestionCheckInput{
			Question:     "1. 1956 年，人工智能诞生标志性的研讨会举办于（ ？ ，学院名称）。\n2. 1950 年，图灵提出了用于判断机器智能的（ ？ ，测试名称）。",
			QuestionType: "recall",
			CheckItems: []QuestionItemSpec{
				{Seq: 1, Ask: "研讨会举办地", Expected: "达特茅斯学院", MustHit: true},
				{Seq: 2, Ask: "测试名称", Expected: "图灵测试", MustHit: true},
			},
		}
		res := ValidateQuestion(in)
		if !res.Allowed {
			t.Fatalf("expected good recall allowed, got %+v", res.Violations)
		}
	})

	t.Run("concept numbered short answers", func(t *testing.T) {
		in := QuestionCheckInput{
			Question:     "1. 1950 年图灵测试的核心目的是什么？\n2. 1956 年达特茅斯会议为什么被视为人工智能诞生的标志？",
			QuestionType: "concept",
			CheckItems: []QuestionItemSpec{
				{Seq: 1, Ask: "图灵测试的核心目的", Expected: "判断机器能否表现出与人类无法区分的智能行为", MustHit: true},
				{Seq: 2, Ask: "达特茅斯会议的历史意义", Expected: "首次正式确立人工智能这一学科名称并汇聚奠基者", MustHit: true},
			},
		}
		res := ValidateQuestion(in)
		if !res.Allowed {
			t.Fatalf("expected good concept allowed, got %+v", res.Violations)
		}
	})
}

func TestValidateQuestionRejectsRules(t *testing.T) {
	t.Run("meta_leak", func(t *testing.T) {
		in := QuestionCheckInput{
			Question: "请回答图灵测试的定义，并在作答中标注页码、写待核实。",
		}
		res := ValidateQuestion(in)
		if res.Allowed || !hasRule(res.Violations, "meta_leak") {
			t.Fatalf("expected meta_leak, got %+v", res)
		}
	})

	t.Run("raw_underscores", func(t *testing.T) {
		in := QuestionCheckInput{Question: "1950 年图灵提出了 ____ 测试。"}
		res := ValidateQuestion(in)
		if res.Allowed || !hasRule(res.Violations, "raw_underscores") {
			t.Fatalf("expected raw_underscores, got %+v", res)
		}
	})

	t.Run("raw_underscores ignores code fences", func(t *testing.T) {
		in := QuestionCheckInput{Question: "阅读代码：\n```\nvar x = ____\n```\n说明变量用途。"}
		res := ValidateQuestion(in)
		if !res.Allowed {
			t.Fatalf("code fence underscores should be ignored, got %+v", res.Violations)
		}
	})

	t.Run("cloze_count_mismatch", func(t *testing.T) {
		in := QuestionCheckInput{
			Question: "1956 年，人工智能诞生标志性的研讨会举办于（ ？ ，学院名称），图灵提出了（ ？ ，测试名称）。",
			CheckItems: []QuestionItemSpec{
				{Seq: 1, Ask: "研讨会举办地", Expected: "达特茅斯学院", MustHit: true},
			},
		}
		res := ValidateQuestion(in)
		if res.Allowed || !hasRule(res.Violations, "cloze_count_mismatch") {
			t.Fatalf("expected cloze_count_mismatch, got %+v", res)
		}
	})

	t.Run("ask_spoiler", func(t *testing.T) {
		in := QuestionCheckInput{
			Question: "1. 1950 年图灵提出了什么测试？",
			CheckItems: []QuestionItemSpec{
				{Seq: 1, Ask: "图灵测试的名称是什么", Expected: "图灵测试", MustHit: true},
			},
		}
		res := ValidateQuestion(in)
		if res.Allowed || !hasRule(res.Violations, "ask_spoiler") {
			t.Fatalf("expected ask_spoiler, got %+v", res)
		}
	})

	t.Run("too_many_items", func(t *testing.T) {
		in := QuestionCheckInput{
			Question: "说明图灵测试的目的、提出者、年份、意义与影响。",
			CheckItems: []QuestionItemSpec{
				{Seq: 1, Ask: "目的", Expected: "判断机器智能", MustHit: true},
				{Seq: 2, Ask: "提出者", Expected: "图灵", MustHit: true},
				{Seq: 3, Ask: "年份", Expected: "1950", MustHit: true},
				{Seq: 4, Ask: "意义", Expected: "开启测试范式", MustHit: true},
				{Seq: 5, Ask: "影响", Expected: "影响后续AI研究", MustHit: true},
			},
		}
		res := ValidateQuestion(in)
		if res.Allowed || !hasRule(res.Violations, "too_many_items") {
			t.Fatalf("expected too_many_items, got %+v", res)
		}
	})

	t.Run("empty_question", func(t *testing.T) {
		res := ValidateQuestion(QuestionCheckInput{Question: "  \n\t "})
		if res.Allowed || !hasRule(res.Violations, "empty_question") {
			t.Fatalf("expected empty_question, got %+v", res)
		}
	})
}

func TestValidateQuestionRejectsLongAnswerOnlyWhenCloze(t *testing.T) {
	// 无槽位的 concept 题允许长参考答案。
	in := QuestionCheckInput{
		Question: "1. 1950 年图灵测试的核心目的是什么？",
		CheckItems: []QuestionItemSpec{
			{Seq: 1, Ask: "图灵测试的核心目的", Expected: strings.Repeat("判", 20), MustHit: true},
		},
	}
	if res := ValidateQuestion(in); !res.Allowed {
		t.Fatalf("concept long expected should be allowed, got %+v", res.Violations)
	}
}
