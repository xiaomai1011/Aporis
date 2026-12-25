package guardrail

import (
	"strings"
	"testing"
)

func frozenTestSpecs() []FrozenItemSpec {
	return []FrozenItemSpec{
		{Seq: 1, Ask: "关键点一", Expected: "答案一", Weight: 1, MustHit: true, TargetID: "t1"},
		{Seq: 2, Ask: "关键点二", Expected: "答案二", Weight: 2, TargetID: "t2"},
		{Seq: 3, Ask: "关键点三", Expected: "答案三", Weight: 2, TargetID: "t3"},
	}
}

func nearlyEqual(a, b float64) bool {
	const epsilon = 1e-9
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	return diff < epsilon
}

func TestEvaluateFrozenGradingCompleteAndWeighted(t *testing.T) {
	raw := `{
		"items": [
			{"seq": 1, "status": "hit", "hit": true, "credit": 1, "evidence": "e1", "quote": "q1"},
			{"seq": 2, "status": "hit", "hit": true, "credit": 1, "evidence": "e2", "quote": "q2"},
			{"seq": 3, "status": "hit", "hit": true, "credit": 1, "evidence": "e3", "quote": "q3"}
		],
		"feedback": "全部答对",
		"is_guess_unverified": true,
		"error_hypothesis": {"description": "可能混淆了条件", "student_quote": "我猜", "unknown": false}
	}`
	res, err := EvaluateFrozenGrading(frozenTestSpecs(), raw, nil, 0.8)
	if err != nil {
		t.Fatalf("EvaluateFrozenGrading 失败: %v", err)
	}
	if res.Status != FrozenGradingGraded || !res.Passed {
		t.Fatalf("完整正确输出应通过: %+v", res)
	}
	if !nearlyEqual(res.Score, 1) || !nearlyEqual(res.EarnedPoints, 5) || !nearlyEqual(res.MaxPoints, 5) {
		t.Fatalf("加权得分异常: %+v", res)
	}
	if res.HitCount != 3 || res.TotalCount != 3 || len(res.MissedMustHit) != 0 {
		t.Fatalf("计数或必答项异常: %+v", res)
	}
	if len(res.MissingModelSeqs) != 0 || len(res.ClarificationSeqs) != 0 {
		t.Fatalf("不应存在漏返或澄清: %+v", res)
	}
	if !res.IsGuessUnverified || res.Hypothesis == nil || res.Hypothesis.Description == "" {
		t.Fatalf("猜测/错因假设字段未解析: %+v", res)
	}
	if res.Feedback != "全部答对" || res.RawJSON == "" {
		t.Fatalf("反馈或原始 JSON 缺失: %+v", res)
	}
}

func TestEvaluateFrozenGradingMissAndSystemMissingOutput(t *testing.T) {
	specs := []FrozenItemSpec{
		{Seq: 1, Ask: "必答项", Expected: "甲", Weight: 1, MustHit: true},
		{Seq: 2, Ask: "普通项", Expected: "乙", Weight: 2},
	}

	t.Run("student miss", func(t *testing.T) {
		raw := `{"items":[{"seq":1,"status":"miss","hit":false,"credit":0},{"seq":2,"hit":true,"credit":1}],"feedback":"漏了必答项"}`
		res, err := EvaluateFrozenGrading(specs, raw, nil, 0.5)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != FrozenGradingGraded || res.Passed {
			t.Fatalf("必答项未命中必须不通过: %+v", res)
		}
		if !nearlyEqual(res.Score, 2.0/3.0) || res.HitCount != 1 || res.TotalCount != 2 {
			t.Fatalf("部分得分异常: %+v", res)
		}
		if len(res.MissedMustHit) != 1 || res.MissedMustHit[0] != "必答项" {
			t.Fatalf("必答项记录异常: %v", res.MissedMustHit)
		}
	})

	t.Run("system omitted a frozen item", func(t *testing.T) {
		raw := `{"items":[{"seq":2,"status":"hit","hit":true,"credit":1}],"feedback":"只返回一项"}`
		res, err := EvaluateFrozenGrading(specs, raw, nil, 0.5)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != FrozenGradingIncompleteOutput || res.Passed {
			t.Fatalf("模型漏返必须是 incomplete_output 且不通过: %+v", res)
		}
		if len(res.MissingModelSeqs) != 1 || res.MissingModelSeqs[0] != 1 {
			t.Fatalf("MissingModelSeqs 异常: %v", res.MissingModelSeqs)
		}
		if !res.ItemResults[0].MissingFromModel || res.ItemResults[0].Hit || res.ItemResults[0].Credit != 0 {
			t.Fatalf("缺失项不得被误当成学生命中: %+v", res.ItemResults[0])
		}
		if len(res.MissedMustHit) != 0 {
			t.Fatalf("系统漏返不得记作学生漏答: %v", res.MissedMustHit)
		}
		if res.TotalCount != 2 || !nearlyEqual(res.MaxPoints, 3) || res.Score >= 1 {
			t.Fatalf("漏返不得给满分或缩小分母: %+v", res)
		}
	})
}

func TestEvaluateFrozenGradingNotAskedNeverShrinksDenominator(t *testing.T) {
	specs := []FrozenItemSpec{
		{Seq: 1, Ask: "冻结项", Expected: "甲", Weight: 1, MustHit: true},
		{Seq: 2, Ask: "另一项", Expected: "乙", Weight: 1},
	}
	raw := `{"items":[
		{"seq":1,"status":"not_asked","not_asked":true,"evidence":"题面没问"},
		{"seq":2,"status":"hit","hit":true,"credit":1}
	]}`
	res, err := EvaluateFrozenGrading(specs, raw, nil, 0.5)
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalCount != 2 || !nearlyEqual(res.MaxPoints, 2) || !nearlyEqual(res.Score, 0.5) {
		t.Fatalf("not_asked 不得移出冻结分母: %+v", res)
	}
	if res.Passed || res.HitCount != 1 {
		t.Fatalf("not_asked 项不得给分或通过: %+v", res)
	}
	first := res.ItemResults[0]
	if first.Hit || first.Credit != 0 || first.Status != "not_asked_violation" {
		t.Fatalf("not_asked 项未按违规未命中处理: %+v", first)
	}
	if len(res.MissedMustHit) != 1 || res.MissedMustHit[0] != "冻结项" {
		t.Fatalf("not_asked 的必答项应记为未命中: %v", res.MissedMustHit)
	}
}

func TestEvaluateFrozenGradingObjectiveQuoteCorrection(t *testing.T) {
	declared := &DeclaredField{Object: "表", Field: "Rows", Value: "3"}
	specs := []FrozenItemSpec{
		{Seq: 1, Ask: "Rows", Expected: "3", Weight: 1, MustHit: true, Declared: declared},
		{Seq: 2, Ask: "其他", Expected: "ok", Weight: 1},
	}
	wrongQuote := `{"items":[
		{"seq":1,"status":"hit","hit":true,"credit":1,"evidence":"模型放水","quote":"实际是 13"},
		{"seq":2,"status":"hit","hit":true,"credit":1,"quote":"ok"}
	]}`
	res, err := EvaluateFrozenGrading(specs, wrongQuote, nil, 0.5)
	if err != nil {
		t.Fatal(err)
	}
	first := res.ItemResults[0]
	if first.Hit || first.Credit != 0 || first.Status != "miss" {
		t.Fatalf("客观值 13 与声明 3 冲突时必须拒绝模型 hit: %+v", first)
	}
	if !strings.Contains(first.Evidence, "客观值不符") || res.Passed {
		t.Fatalf("拒绝原因或最终通过状态异常: %+v", res)
	}

	rightQuote := `{"items":[
		{"seq":1,"status":"hit","hit":true,"credit":1,"quote":"最终填写 3"},
		{"seq":2,"status":"hit","hit":true,"credit":1,"quote":"ok"}
	]}`
	ok, err := EvaluateFrozenGrading(specs, rightQuote, nil, 0.5)
	if err != nil {
		t.Fatal(err)
	}
	if !ok.Passed || !ok.ItemResults[0].Hit {
		t.Fatalf("完整数值 3 应通过客观校验: %+v", ok)
	}
}

func TestEvaluateFrozenGradingRevisionOperations(t *testing.T) {
	spec := []FrozenItemSpec{{Seq: 1, Ask: "结论", Expected: "甲", Weight: 1, MustHit: true}}

	t.Run("keep inherits prior evidence and quote", func(t *testing.T) {
		prior := map[int]PriorItemState{
			1: {Seq: 1, Hit: true, Credit: 1, Evidence: "上次证据", Quote: "回答甲，后面不变"},
		}
		raw := `{"items":[{"seq":1,"revision_op":"keep","hit":false,"credit":0,"evidence":"本轮不应覆盖","quote":"本轮不应覆盖"}]}`
		res, err := EvaluateFrozenGrading(spec, raw, prior, 0.8)
		if err != nil {
			t.Fatal(err)
		}
		item := res.ItemResults[0]
		if !res.Passed || !item.Hit || item.Credit != 1 || item.Evidence != "上次证据" ||
			item.Quote != "回答甲，后面不变" || item.RevisionOp != "keep" {
			t.Fatalf("keep 未继承 prior: %+v", res)
		}
	})

	t.Run("withdraw removes prior credit", func(t *testing.T) {
		prior := map[int]PriorItemState{
			1: {Seq: 1, Hit: true, Credit: 1, Evidence: "旧证据", Quote: "旧回答"},
		}
		raw := `{"items":[{"seq":1,"revision_op":"withdraw","hit":false,"credit":0,"quote":"后半句撤回原结论"}]}`
		res, err := EvaluateFrozenGrading(spec, raw, prior, 0.5)
		if err != nil {
			t.Fatal(err)
		}
		item := res.ItemResults[0]
		if item.Hit || item.Credit != 0 || item.Status != "withdrawn" || res.Passed {
			t.Fatalf("withdraw 必须撤回旧命中: %+v", res)
		}
		if len(res.MissedMustHit) != 1 {
			t.Fatalf("撤回必答项应记未命中: %v", res.MissedMustHit)
		}
	})

	t.Run("same sentence later withdrawal wins via last revision", func(t *testing.T) {
		prior := map[int]PriorItemState{
			1: {Seq: 1, Hit: true, Credit: 1, Evidence: "旧证据", Quote: "甲"},
		}
		raw := `{"items":[
			{"seq":1,"revision_op":"replace","hit":true,"credit":1,"quote":"我先答甲"},
			{"seq":1,"revision_op":"withdraw","hit":false,"credit":0,"quote":"不对，后面半句撤回"}
		]}`
		res, err := EvaluateFrozenGrading(spec, raw, prior, 0.5)
		if err != nil {
			t.Fatal(err)
		}
		if res.ItemResults[0].Hit || res.ItemResults[0].Status != "withdrawn" || res.Passed {
			t.Fatalf("同句后半句撤回应覆盖前半句命中: %+v", res)
		}
	})

	t.Run("replace reverses wrong answer to right answer", func(t *testing.T) {
		prior := map[int]PriorItemState{
			1: {Seq: 1, Hit: false, Credit: 0, Evidence: "原答错误", Quote: "乙"},
		}
		raw := `{"items":[{"seq":1,"revision_op":"replace","hit":true,"credit":1,"evidence":"改对","quote":"改为甲"}]}`
		res, err := EvaluateFrozenGrading(spec, raw, prior, 0.8)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Passed || !res.ItemResults[0].Hit || res.ItemResults[0].Credit != 1 {
			t.Fatalf("由错改对应得分: %+v", res)
		}
	})

	t.Run("replace reverses right answer to wrong answer", func(t *testing.T) {
		prior := map[int]PriorItemState{
			1: {Seq: 1, Hit: true, Credit: 1, Evidence: "原答正确", Quote: "甲"},
		}
		raw := `{"items":[{"seq":1,"revision_op":"replace","status":"miss","hit":false,"credit":0,"quote":"改为乙"}]}`
		res, err := EvaluateFrozenGrading(spec, raw, prior, 0.5)
		if err != nil {
			t.Fatal(err)
		}
		if res.Passed || res.ItemResults[0].Hit || res.ItemResults[0].Credit != 0 {
			t.Fatalf("由对改错应失分: %+v", res)
		}
	})

	t.Run("unclear requests clarification without killing must-hit", func(t *testing.T) {
		raw := `{"items":[{"seq":1,"revision_op":"unclear","unclear_prompt":"你想改的是结论还是理由？"}]}`
		res, err := EvaluateFrozenGrading(spec, raw, nil, 0.5)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != FrozenGradingClarificationNeeded || res.Passed {
			t.Fatalf("模糊改口必须进入澄清状态: %+v", res)
		}
		if len(res.ClarificationSeqs) != 1 || res.ClarificationSeqs[0] != 1 ||
			res.ClarificationPrompt != "你想改的是结论还是理由？" {
			t.Fatalf("澄清记录异常: %+v", res)
		}
		if res.TotalCount != 1 || len(res.MissedMustHit) != 0 || res.ItemResults[0].Status != "clarification_needed" {
			t.Fatalf("澄清前不得扣死或缩小分母: %+v", res)
		}
	})

	t.Run("unmodified items inherit while changed item replaces", func(t *testing.T) {
		specs := []FrozenItemSpec{
			{Seq: 1, Ask: "一", Expected: "甲", Weight: 1},
			{Seq: 2, Ask: "二", Expected: "乙", Weight: 1},
		}
		prior := map[int]PriorItemState{
			1: {Seq: 1, Hit: true, Credit: 1, Evidence: "e1", Quote: "甲"},
			2: {Seq: 2, Hit: true, Credit: 1, Evidence: "e2", Quote: "乙"},
		}
		raw := `{"items":[
			{"seq":1,"revision_op":"keep"},
			{"seq":2,"revision_op":"replace","status":"miss","hit":false,"credit":0,"quote":"改成丙"}
		]}`
		res, err := EvaluateFrozenGrading(specs, raw, prior, 0.5)
		if err != nil {
			t.Fatal(err)
		}
		if !res.ItemResults[0].Hit || res.ItemResults[0].Evidence != "e1" || res.ItemResults[1].Hit {
			t.Fatalf("未改项继承与改动项替换异常: %+v", res.ItemResults)
		}
	})
}

func TestMatchExactNumberAndExplicitUnits(t *testing.T) {
	numberCases := []struct {
		text string
		want float64
		ok   bool
	}{
		{"13", 13, true},
		{"13", 3, false},
		{"209", 20, false},
		{"209", 9, false},
		{"答案：13", 13, true},
		{"13.0", 13, true},
		{"-3.5e2", -350, true},
		{"1,234.50", 1234.5, true},
		{"比例 50%", 50, true},
		{"13abc", 13, false},
		{"版本v13", 13, false},
	}
	for _, tc := range numberCases {
		if got := MatchExactNumber(tc.text, tc.want); got != tc.ok {
			t.Errorf("MatchExactNumber(%q, %v) = %v, want %v", tc.text, tc.want, got, tc.ok)
		}
	}

	unitCases := []struct {
		gotVal, wantVal   float64
		gotUnit, wantUnit string
		supported, equal  bool
	}{
		{1000, 1, "ms", "s", true, true},
		{2, 120, "min", "s", true, true},
		{1, 1000, "km", "m", true, true},
		{1, 1000, "GB", "MB", true, true},
		{1, 1024, "GiB", "MiB", true, true},
		{50, 0.5, "%", "", true, true},
		{1, 2, "s", "s", true, false},
		{1, 1, "kg", "g", false, false},
		{1, 1, "s", "m", false, false},
	}
	for _, tc := range unitCases {
		supported, equal := CompareExplicitUnitValue(tc.gotVal, tc.gotUnit, tc.wantVal, tc.wantUnit)
		if supported != tc.supported || equal != tc.equal {
			t.Errorf("CompareExplicitUnitValue(%v %q, %v %q) = (%v,%v), want (%v,%v)",
				tc.gotVal, tc.gotUnit, tc.wantVal, tc.wantUnit, supported, equal, tc.supported, tc.equal)
		}
	}
}

func TestCheckDeclaredFieldMatchIsFiniteAndObjective(t *testing.T) {
	rows := DeclaredField{Object: "统计", Field: "Rows", Value: "3"}
	if checked, matched, _ := CheckDeclaredFieldMatch(rows, "表格写的是 13"); !checked || matched {
		t.Fatalf("13 不得因包含 3 而匹配: checked=%v matched=%v", checked, matched)
	}
	if checked, matched, _ := CheckDeclaredFieldMatch(rows, "Rows 为 3"); !checked || !matched {
		t.Fatalf("完整数值 3 应匹配: checked=%v matched=%v", checked, matched)
	}

	unitDeclared := DeclaredField{Field: "Timeout", Value: "1000", Unit: "ms"}
	if checked, matched, _ := CheckDeclaredFieldMatch(unitDeclared, "结果是 1 s"); !checked || !matched {
		t.Fatalf("显式单位换算应匹配: checked=%v matched=%v", checked, matched)
	}
	if checked, _, _ := CheckDeclaredFieldMatch(unitDeclared, "结果是 1秒"); checked {
		t.Fatal("中文单位不得由 Go 词典猜测，应返回 checked=false")
	}
	if checked, matched, _ := CheckDeclaredFieldMatch(unitDeclared, "结果是 3 s"); !checked || matched {
		t.Fatalf("显式标准单位冲突应被有限校验拦截: checked=%v matched=%v", checked, matched)
	}

	natural := DeclaredField{Field: "Explanation", Value: "需要通顺解释"}
	if checked, _, _ := CheckDeclaredFieldMatch(natural, "任意自然语言"); checked {
		t.Fatal("普通自然语言声明必须交还模型判断")
	}

	enum := DeclaredField{Field: "Color", Enum: []string{"red", "green"}}
	if checked, matched, _ := CheckDeclaredFieldMatch(enum, "最终选择 RED"); !checked || !matched {
		t.Fatalf("已声明枚举应命中: checked=%v matched=%v", checked, matched)
	}
	if checked, matched, _ := CheckDeclaredFieldMatch(enum, "credit"); !checked || matched {
		t.Fatalf("枚举不得做无边界子串匹配: checked=%v matched=%v", checked, matched)
	}

	set := DeclaredField{Field: "Items", Set: []string{"alpha", "beta"}}
	if checked, matched, _ := CheckDeclaredFieldMatch(set, "alpha 和 beta"); !checked || !matched {
		t.Fatalf("完整集合应匹配: checked=%v matched=%v", checked, matched)
	}
	if checked, matched, _ := CheckDeclaredFieldMatch(set, "只有 alpha"); !checked || matched {
		t.Fatalf("缺成员的集合不得匹配: checked=%v matched=%v", checked, matched)
	}
}

func TestParseStructuredTablesAndBindField(t *testing.T) {
	htmlBody := `<div>
<table><caption>统计 &amp; 结果</caption>
<thead><tr><th>Rows</th><th>Columns</th></tr></thead>
<tbody><tr><td><b>47</b></td><td>209</td></tr></tbody></table>
<table><tr><th>Rows</th><td>47</td></tr><tr><th>Columns</th><td>209</td></tr></table>
<script>const ignored = "<table>bad</table>";</script>
</div>`
	htmlTables := ParseStructuredTables(htmlBody)
	if len(htmlTables) != 2 {
		t.Fatalf("HTML 表格数量 = %d, want 2: %+v", len(htmlTables), htmlTables)
	}
	if htmlTables[0].Format != "html" || htmlTables[0].Caption != "统计 & 结果" ||
		strings.Join(htmlTables[0].Headers, ",") != "Rows,Columns" ||
		strings.Join(htmlTables[0].Rows[0], ",") != "47,209" {
		t.Fatalf("HTML 列式表解析异常: %+v", htmlTables[0])
	}
	if len(htmlTables[1].Headers) != 0 || strings.Join(htmlTables[1].Rows[0], ",") != "Rows,47" {
		t.Fatalf("HTML 键值表解析异常: %+v", htmlTables[1])
	}

	markdownBody := `
| Rows | Columns |
| --- | --- |
| 47 | 209 |

| Field | Value |
| --- | --- |
| Rows | 47 |
| Columns | 209 |

| Rows | 47 |
| Columns | 209 |
`
	mdTables := ParseStructuredTables(markdownBody)
	if len(mdTables) != 3 {
		t.Fatalf("Markdown 表格数量 = %d, want 3: %+v", len(mdTables), mdTables)
	}
	for _, table := range mdTables {
		if table.Format != "markdown" {
			t.Fatalf("Markdown Format 异常: %+v", table)
		}
	}
	rowsBindings := BindTableField(mdTables, " rows ")
	if len(rowsBindings) != 3 {
		t.Fatalf("Rows 绑定数量 = %d, want 3: %+v", len(rowsBindings), rowsBindings)
	}
	for _, binding := range rowsBindings {
		if binding.Value != "47" || !strings.EqualFold(binding.MatchedHeader, "Rows") {
			t.Fatalf("Rows 绑定异常: %+v", binding)
		}
	}

	manual := []StructuredTable{{
		Headers: []string{" ROWS ", "Columns"},
		Rows:    [][]string{{"47", "209"}},
		Format:  "markdown",
	}}
	bound := BindTableField(manual, "rows")
	if len(bound) != 1 || bound[0].Value != "47" || bound[0].ColIndex != 0 || bound[0].RowIndex != 0 {
		t.Fatalf("表头大小写/空白归一化绑定异常: %+v", bound)
	}
}

func TestValidateDeclaredFieldsAgainstTables(t *testing.T) {
	goodTable := []StructuredTable{{
		Headers: []string{"Rows", "Columns"},
		Rows:    [][]string{{"47", "209"}},
		Format:  "html",
	}}
	correct := []DeclaredField{
		{Object: "Table", Field: "Rows", Value: "47"},
		{Object: "Table", Field: "Columns", Value: "209"},
	}
	if res := ValidateDeclaredFieldsAgainstTables(correct, goodTable); !res.Allowed || len(res.Violations) != 0 {
		t.Fatalf("正确绑定不应违规: %+v", res)
	}

	mismatch := []DeclaredField{
		{Object: "Table", Field: "Rows", Value: "209"},
	}
	res := ValidateDeclaredFieldsAgainstTables(mismatch, goodTable)
	if res.Allowed || !hasRule(res.Violations, "field_value_mismatch") {
		t.Fatalf("值错配未拦截: %+v", res)
	}

	swappedTable := []StructuredTable{{
		Headers: []string{"Rows", "Columns"},
		Rows:    [][]string{{"209", "47"}},
		Format:  "markdown",
	}}
	res = ValidateDeclaredFieldsAgainstTables(correct, swappedTable)
	if res.Allowed || !hasRule(res.Violations, "field_swapped") {
		t.Fatalf("Rows/Columns 字段对调未拦截: %+v", res)
	}
}

func TestValidateQuestionStrictZeroViolationGate(t *testing.T) {
	good := StrictQuestionInput{
		Question:                      "请写出计算结果。",
		QuestionType:                  "short_answer",
		CheckItems:                    []QuestionItemSpec{{Seq: 1, Ask: "结果", Expected: "42", MustHit: true}},
		MaxScore:                      5,
		RequireExplicitZeroViolations: true,
	}
	if res := ValidateQuestionStrict(good); !res.Allowed || len(res.Violations) != 0 {
		t.Fatalf("零违规题应允许发布: %+v", res)
	}

	embedded := StrictQuestionInput{
		QuestionCheckInput: QuestionCheckInput{
			Question:   "请写出另一个结果。",
			CheckItems: []QuestionItemSpec{{Seq: 1, Ask: "结果", Expected: "7"}},
		},
		MaxScore: 2,
	}
	if res := ValidateQuestionStrict(embedded); !res.Allowed {
		t.Fatalf("嵌入输入形式也应工作: %+v", res)
	}

	t.Run("empty check items", func(t *testing.T) {
		in := good
		in.CheckItems = nil
		res := ValidateQuestionStrict(in)
		if res.Allowed || !hasRule(res.Violations, "empty_check_items") {
			t.Fatalf("空 check_items 未拦截: %+v", res)
		}
	})

	t.Run("invalid check items", func(t *testing.T) {
		in := good
		in.CheckItems = []QuestionItemSpec{
			{Seq: 1, Ask: "", Expected: "42"},
			{Seq: 2, Ask: "结果", Expected: ""},
			{Seq: 2, Ask: "另一结果", Expected: "7"},
		}
		res := ValidateQuestionStrict(in)
		if res.Allowed || !hasRule(res.Violations, "invalid_check_item") {
			t.Fatalf("非法 check_item 未拦截: %+v", res)
		}
	})

	t.Run("invalid max score", func(t *testing.T) {
		in := good
		in.MaxScore = 0
		res := ValidateQuestionStrict(in)
		if res.Allowed || !hasRule(res.Violations, "invalid_max_score") {
			t.Fatalf("非正 MaxScore 未拦截: %+v", res)
		}
	})

	t.Run("blind solve flags", func(t *testing.T) {
		in := good
		in.MultiSolutionFlag = true
		in.InsufficientConditionFlag = true
		res := ValidateQuestionStrict(in)
		if res.Allowed || !hasRule(res.Violations, "multi_solution") ||
			!hasRule(res.Violations, "insufficient_condition") {
			t.Fatalf("多解/条件不足标志未硬拦截: %+v", res)
		}
	})

	t.Run("existing rules still run", func(t *testing.T) {
		in := good
		in.Question = "请在作答中标注原文出处。"
		res := ValidateQuestionStrict(in)
		if res.Allowed || !hasRule(res.Violations, "meta_leak") {
			t.Fatalf("新路径应运行全部旧规则: %+v", res)
		}
	})

	t.Run("structured table mismatch blocks publication", func(t *testing.T) {
		in := good
		in.DeclaredFields = []DeclaredField{
			{Field: "Rows", Value: "47"},
			{Field: "Columns", Value: "209"},
		}
		in.SourceTables = []StructuredTable{{
			Headers: []string{"Rows", "Columns"},
			Rows:    [][]string{{"209", "47"}},
			Format:  "html",
		}}
		res := ValidateQuestionStrict(in)
		if res.Allowed || !hasRule(res.Violations, "field_swapped") {
			t.Fatalf("字段对调题不得发布: %+v", res)
		}
	})
}

func TestCheckExamDuplicatesAndSpoilers(t *testing.T) {
	t.Run("normalized duplicate and high token overlap", func(t *testing.T) {
		base := "请结合材料分别说明甲方案的适用条件乙方案的边界限制丙方案的推导步骤丁方案的验证方法戊方案的比较结论"
		near := strings.Replace(base, "比较结论", "最终结论", 1)
		items := []ExamItemCheckInput{
			{Question: "1. 请计算 47 + 1 的结果。"},
			{Question: "请计算  47 + 1 的结果"},
			{Question: base},
			{Question: near},
		}
		issues := CheckExamDuplicatesAndSpoilers(items)
		if len(issues) != 2 {
			t.Fatalf("应检出 2 组重复题干，实际 %d: %+v", len(issues), issues)
		}
		for _, issue := range issues {
			if issue.Type != "duplicate_question" || issue.Kind != "duplicate_question" ||
				issue.Rule != "duplicate_question" {
				t.Fatalf("重复问题类型异常: %+v", issue)
			}
		}
	})

	t.Run("cross item expected substring", func(t *testing.T) {
		items := []ExamItemCheckInput{
			{Question: "第一题", PresetAnalysis: "解析里提前写出了量子纠缠这个结论。"},
			{Question: "第二题", CheckItems: []QuestionItemSpec{{Seq: 1, Ask: "概念", Expected: "量子纠缠"}}},
		}
		issues := CheckExamDuplicatesAndSpoilers(items)
		if len(issues) != 1 || issues[0].Type != "cross_item_spoiler" ||
			issues[0].SourceIndex != 0 || issues[0].TargetIndex != 1 ||
			issues[0].Expected != "量子纠缠" {
			t.Fatalf("跨题答案泄漏未检出: %+v", issues)
		}
	})

	t.Run("cross item high overlap without exact substring", func(t *testing.T) {
		items := []ExamItemCheckInput{
			{Question: "第一题", Hint: "可从甲乙以及丙丁戊的关系切入"},
			{Question: "第二题", CheckItems: []QuestionItemSpec{{Seq: 1, Ask: "顺序", Expected: "甲乙丙丁戊"}}},
		}
		issues := CheckExamDuplicatesAndSpoilers(items)
		if len(issues) != 1 || issues[0].Type != "cross_item_spoiler" {
			t.Fatalf("高重合度跨题泄题未检出: %+v", issues)
		}
	})

	t.Run("trivial expected and reverse direction are not spoilers", func(t *testing.T) {
		items := []ExamItemCheckInput{
			{Question: "选择题 A", Hint: "A", CheckItems: []QuestionItemSpec{{Seq: 1, Expected: "量子纠缠"}}},
			{Question: "另一题提到量子纠缠", CheckItems: []QuestionItemSpec{{Seq: 1, Expected: "A"}}},
		}
		if issues := CheckExamDuplicatesAndSpoilers(items); len(issues) != 0 {
			t.Fatalf("平凡答案或反向出现不应误报泄题: %+v", issues)
		}
	})
}
