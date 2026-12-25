package context

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

func findSection(t *testing.T, res AssembledContext, name string) SectionReport {
	t.Helper()
	for _, s := range res.Sections {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("未找到分区报告 %q", name)
	return SectionReport{}
}

func systemText(res AssembledContext) string {
	for _, m := range res.Messages {
		if m.Role == llm.RoleSystem {
			return m.TextContent()
		}
	}
	return ""
}

func TestDefaultEstimator(t *testing.T) {
	est := DefaultEstimator{}
	cases := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"hello", 2},
		{"a", 1},
		{"中", 2},
		{"中文", 3},
		{"abc中", 3},
	}
	for _, c := range cases {
		if got := est.Estimate(c.in); got != c.want {
			t.Errorf("Estimate(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestP1NeverEvictedUnderTightBudget(t *testing.T) {
	chunks := make([]memory.Chunk, 0, 5)
	for i := 0; i < 5; i++ {
		chunks = append(chunks, memory.Chunk{
			ID:      fmt.Sprintf("chunk-%d", i),
			Seq:     i,
			Heading: "超长资料",
			Content: strings.Repeat("超长原文内容用于挤占预算。", 100),
		})
	}
	history := make([]Turn, 0, 30)
	for i := 0; i < 30; i++ {
		role := llm.RoleUser
		if i%2 == 1 {
			role = llm.RoleAssistant
		}
		history = append(history, Turn{
			Role:    role,
			Content: strings.Repeat("历史对话轮次内容。", 30),
		})
	}
	in := AssembleInput{
		AgentSpec:        "AGENT_RULE_规则说明：" + strings.Repeat("必须严格遵循教学规范并保护隐藏评分细则。", 80),
		SystemDirectives: "DIRECTIVE_RULE_防泄指令：" + strings.Repeat("不得直接泄露标准答案，必须引导学生逐步推理。", 80),
		Query:            "光合作用",
		Chunks:           chunks,
		History:          history,
		CurrentUserTurn:  Turn{Role: llm.RoleUser, Content: "USER_QUESTION_请解释：" + strings.Repeat("光合作用光反应阶段的能量转换过程。", 80)},
		Budget:           Budget{MaxTotalTokens: 300, MaxTotalBytes: 900},
	}
	res, err := NewAssembler().Assemble(in)
	if err != nil {
		t.Fatalf("Assemble 失败: %v", err)
	}
	if res.TotalTokens > 300 {
		t.Errorf("TotalTokens = %d, 超过预算 300", res.TotalTokens)
	}
	if res.TotalBytes > 900 {
		t.Errorf("TotalBytes = %d, 超过字节预算 900", res.TotalBytes)
	}
	sys := systemText(res)
	if !strings.Contains(sys, "AGENT_RULE_规则说明：") {
		t.Errorf("系统提示缺少 AgentSpec 前缀: %q", clipRunes(sys, 80))
	}
	if !strings.Contains(sys, "DIRECTIVE_RULE_防泄指令：") {
		t.Errorf("系统提示缺少 SystemDirectives 前缀")
	}
	if len(res.Messages) == 0 {
		t.Fatal("消息列表为空")
	}
	last := res.Messages[len(res.Messages)-1]
	if last.Role != llm.RoleUser || !strings.HasPrefix(last.TextContent(), "USER_QUESTION_请解释：") {
		t.Errorf("最终用户轮次未被保留: %q", clipRunes(last.TextContent(), 80))
	}
	agent := findSection(t, res, SectionAgentSpec)
	if agent.Included != 1 || !agent.Truncated || agent.Tokens <= 0 {
		t.Errorf("AgentSpec 报告异常: %+v", agent)
	}
	dir := findSection(t, res, SectionSystemDirectives)
	if dir.Included != 1 || !dir.Truncated || dir.Tokens <= 0 {
		t.Errorf("SystemDirectives 报告异常: %+v", dir)
	}
	user := findSection(t, res, SectionCurrentUser)
	if user.Included != 1 || !user.Truncated || user.Tokens <= 0 {
		t.Errorf("CurrentUser 报告异常: %+v", user)
	}
	source := findSection(t, res, SectionSource)
	if source.Included+source.Dropped != len(chunks) {
		t.Errorf("Source 统计不守恒: %+v", source)
	}
}

func TestFocusChunkAndKeywordRecall(t *testing.T) {
	chunks := []memory.Chunk{
		{ID: "focus", Seq: 9, Heading: "当前考点", Content: "这是当前考点绑定的原文片段，涉及能量转换。", PageNo: 3, StartLine: 10, EndLine: 20},
		{ID: "cn", Seq: 2, Heading: "光合作用", Content: "光合作用是植物利用光能将二氧化碳和水合成有机物的过程，光反应发生在类囊体薄膜。", PageNo: 1, StartLine: 1, EndLine: 5},
		{ID: "en", Seq: 1, Heading: "Cellular Respiration", Content: "Glycolysis breaks down glucose, followed by the citric acid cycle and oxidative phosphorylation.", PageNo: 2, StartLine: 6, EndLine: 9},
		{ID: "other", Seq: 0, Heading: "历史", Content: "秦朝统一六国建立中央集权制度。", PageNo: 1, StartLine: 1, EndLine: 2},
	}
	res, err := NewAssembler().Assemble(AssembleInput{
		AgentSpec:       "规范",
		Query:           "光合作用 光反应",
		FocusChunkID:    "focus",
		Chunks:          chunks,
		CurrentUserTurn: Turn{Role: llm.RoleUser, Content: "解释一下"},
	})
	if err != nil {
		t.Fatalf("Assemble 失败: %v", err)
	}
	if len(res.SelectedChunkIDs) < 2 || res.SelectedChunkIDs[0] != "focus" || res.SelectedChunkIDs[1] != "cn" {
		t.Fatalf("召回顺序异常: %v", res.SelectedChunkIDs)
	}
	sys := systemText(res)
	if !strings.Contains(sys, "[出处: 当前考点 | 第3页 / L10-L20]") {
		t.Errorf("缺少当前考点出处标头: %q", sys)
	}
	if !strings.Contains(sys, "[出处: 光合作用 | 第1页 / L1-L5]") {
		t.Errorf("缺少中文切片出处标头")
	}

	res2, err := NewAssembler().Assemble(AssembleInput{
		Query:           "glycolysis citric acid cycle",
		Chunks:          chunks,
		CurrentUserTurn: Turn{Role: llm.RoleUser, Content: "explain"},
	})
	if err != nil {
		t.Fatalf("Assemble 失败: %v", err)
	}
	if len(res2.SelectedChunkIDs) == 0 || res2.SelectedChunkIDs[0] != "en" {
		t.Fatalf("英文关键词召回异常: %v", res2.SelectedChunkIDs)
	}
}

func TestHistorySlidingWindowAndSummary(t *testing.T) {
	history := make([]Turn, 0, 10)
	for i := 0; i < 10; i++ {
		role := llm.RoleUser
		if i%2 == 1 {
			role = llm.RoleAssistant
		}
		history = append(history, Turn{
			Role:    role,
			Content: fmt.Sprintf("第%d轮历史内容：请解释光合作用的第%d个要点。", i, i),
		})
	}
	in := AssembleInput{
		AgentSpec:       "规则",
		History:         history,
		CurrentUserTurn: Turn{Role: llm.RoleUser, Content: "当前问题"},
		Budget:          Budget{MaxTotalTokens: 2000, HistoryMaxTokens: 200},
	}
	res, err := NewAssembler().Assemble(in)
	if err != nil {
		t.Fatalf("Assemble 失败: %v", err)
	}
	hr := findSection(t, res, SectionHistory)
	if hr.Included == 0 || hr.Dropped == 0 || hr.Included+hr.Dropped != len(history) {
		t.Fatalf("历史窗口统计异常: %+v", hr)
	}
	if res.CompressedHistorySummary == "" || !strings.Contains(res.CompressedHistorySummary, "【历史对话摘要】") {
		t.Fatalf("缺少历史压缩摘要: %q", res.CompressedHistorySummary)
	}
	if !strings.Contains(systemText(res), res.CompressedHistorySummary) {
		t.Errorf("压缩摘要未注入系统消息")
	}
	// 最新一轮历史必须保留，并位于当前用户消息之前。
	if len(res.Messages) < 2 {
		t.Fatalf("消息数量不足: %d", len(res.Messages))
	}
	prev := res.Messages[len(res.Messages)-2]
	if prev.Content != history[len(history)-1].Content {
		t.Errorf("最新历史轮次未被保留: %q", prev.Content)
	}
	if prev.Role != history[len(history)-1].Role {
		t.Errorf("历史轮次角色错误: %q", prev.Role)
	}
	if last := res.Messages[len(res.Messages)-1]; last.TextContent() != "当前问题" {
		t.Errorf("当前用户轮次位置错误: %q", last.TextContent())
	}
	// 确定性：重复编排得到相同摘要。
	res2, err := NewAssembler().Assemble(in)
	if err != nil {
		t.Fatalf("Assemble 失败: %v", err)
	}
	if res2.CompressedHistorySummary != res.CompressedHistorySummary {
		t.Errorf("摘要非确定性: %q vs %q", res.CompressedHistorySummary, res2.CompressedHistorySummary)
	}
}

func TestWeaknessInjectionAndTruncation(t *testing.T) {
	weaknesses := []memory.Weakness{
		{ID: "w1", Status: memory.WeaknessActive, Title: "光合作用光反应", Subject: "生物", Reason: "混淆光反应与暗反应。"},
		{ID: "w2", Status: memory.WeaknessResolved, Title: "已解决盲区", Subject: "生物", Reason: "不应注入。"},
		{ID: "w3", Status: memory.WeaknessArchived, Title: "归档盲区", Subject: "生物", Reason: "不应注入。"},
		{ID: "w4", Status: "", Title: "呼吸作用", Subject: "生物", Reason: "未区分有氧与无氧呼吸。"},
		{ID: "w5", Status: memory.WeaknessActive, Title: "细胞分裂", Subject: "生物", Reason: "有丝分裂与减数分裂混淆。"},
		{ID: "w6", Status: memory.WeaknessActive, Title: "遗传规律", Subject: "生物", Reason: "分离定律与自由组合定律混淆。"},
	}
	res, err := NewAssembler().Assemble(AssembleInput{
		AgentSpec:         "规则",
		RelatedWeaknesses: weaknesses,
		CurrentUserTurn:   Turn{Role: llm.RoleUser, Content: "开始学习"},
		Budget:            Budget{MaxTotalTokens: 2000, WeaknessMaxTokens: 60},
	})
	if err != nil {
		t.Fatalf("Assemble 失败: %v", err)
	}
	wr := findSection(t, res, SectionWeakness)
	if wr.Included+wr.Dropped != 4 {
		t.Errorf("盲区统计应只计活跃盲区: %+v", wr)
	}
	if wr.Dropped == 0 || !wr.Truncated {
		t.Errorf("期望发生盲区截断/丢弃: %+v", wr)
	}
	if len(res.SelectedWeaknessIDs) != wr.Included || wr.Included == 0 {
		t.Errorf("SelectedWeaknessIDs 与 Included 不一致: %v, %+v", res.SelectedWeaknessIDs, wr)
	}
	selected := map[string]bool{}
	for _, id := range res.SelectedWeaknessIDs {
		selected[id] = true
	}
	if !selected["w1"] || selected["w2"] || selected["w3"] {
		t.Errorf("盲区过滤异常: %v", res.SelectedWeaknessIDs)
	}
	sys := systemText(res)
	if !strings.Contains(sys, "【已知盲区】") || !strings.Contains(sys, "光合作用光反应") {
		t.Errorf("系统提示未注入盲区: %q", sys)
	}
}

func TestMultimodalImageAttachment(t *testing.T) {
	imgData := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	res, err := NewAssembler().Assemble(AssembleInput{
		AgentSpec:       "规范",
		Image:           &ingest.ImageAsset{Data: imgData, MIME: "image/png", Width: 10, Height: 10, SizeBytes: len(imgData)},
		CurrentUserTurn: Turn{Role: llm.RoleUser, Content: "请解释这张图"},
	})
	if err != nil {
		t.Fatalf("Assemble 失败: %v", err)
	}
	last := res.Messages[len(res.Messages)-1]
	if last.Role != llm.RoleUser || !last.HasImages() {
		t.Fatalf("最终用户消息应包含图片: %+v", last)
	}
	if !strings.Contains(last.TextContent(), "请解释这张图") {
		t.Errorf("多模态用户文本丢失: %q", last.TextContent())
	}
	found := false
	for _, p := range last.Parts {
		if p.Type == llm.PartImage && bytes.Equal(p.ImageData, imgData) && p.ImageMIME == "image/png" {
			found = true
		}
	}
	if !found {
		t.Errorf("未找到匹配的图像片段: %+v", last.Parts)
	}
}

func TestTightBudgetUTF8SafeTruncation(t *testing.T) {
	in := AssembleInput{
		AgentSpec:        strings.Repeat("中文规范", 50),
		SystemDirectives: strings.Repeat("教学指令", 50),
		Query:            "中文问题",
		Chunks: []memory.Chunk{
			{ID: "c1", Seq: 0, Heading: "中文标题", Content: strings.Repeat("中文原文内容", 50)},
		},
		RelatedWeaknesses: []memory.Weakness{
			{ID: "w1", Status: memory.WeaknessActive, Title: "中文盲区", Subject: "语文", Reason: strings.Repeat("原因说明", 30)},
		},
		History: []Turn{
			{Role: llm.RoleUser, Content: strings.Repeat("历史问题", 30)},
			{Role: llm.RoleAssistant, Content: strings.Repeat("历史回答", 30)},
		},
		CurrentUserTurn: Turn{Role: llm.RoleUser, Content: strings.Repeat("当前问题", 50)},
		Budget:          Budget{MaxTotalTokens: 30, MaxTotalBytes: 70},
	}
	res, err := NewAssembler().Assemble(in)
	if err != nil {
		t.Fatalf("Assemble 失败: %v", err)
	}
	if res.TotalTokens > 30 {
		t.Errorf("TotalTokens = %d, 超过预算 30", res.TotalTokens)
	}
	if res.TotalBytes > 70 {
		t.Errorf("TotalBytes = %d, 超过字节预算 70", res.TotalBytes)
	}
	check := func(label, s string) {
		if !utf8.ValidString(s) {
			t.Errorf("%s 不是合法 UTF-8: %q", label, s)
		}
	}
	check("summary", res.CompressedHistorySummary)
	for i, m := range res.Messages {
		check(fmt.Sprintf("msg[%d].Content", i), m.Content)
		for j, p := range m.Parts {
			check(fmt.Sprintf("msg[%d].Parts[%d].Text", i, j), p.Text)
		}
	}
	for _, name := range []string{SectionAgentSpec, SectionSystemDirectives, SectionCurrentUser} {
		if rep := findSection(t, res, name); rep.Included != 1 || rep.Bytes == 0 {
			t.Errorf("%s 在极紧预算下被挤出: %+v", name, rep)
		}
	}
	out, _, n, truncated := truncateToBudget("中文测试", 100, 5, DefaultEstimator{})
	if out != "中" || n != 3 || !truncated || !utf8.ValidString(out) {
		t.Errorf("字节边界截断异常: out=%q n=%d truncated=%v", out, n, truncated)
	}
}

func TestCustomChunkScorerAndEstimator(t *testing.T) {
	chunks := []memory.Chunk{
		{ID: "a", Seq: 0, Heading: "普通", Content: "内容一"},
		{ID: "b", Seq: 5, Heading: "目标", Content: "内容二"},
		{ID: "c", Seq: 2, Heading: "其他", Content: "内容三"},
	}
	scorer := func(query string, ch memory.Chunk) float64 {
		if ch.ID == "b" {
			return 99
		}
		return 1
	}
	res, err := NewAssembler(WithChunkScorer(scorer)).Assemble(AssembleInput{
		Query:           "无关",
		Chunks:          chunks,
		CurrentUserTurn: Turn{Role: llm.RoleUser, Content: "问题"},
	})
	if err != nil {
		t.Fatalf("Assemble 失败: %v", err)
	}
	want := []string{"b", "a", "c"}
	if strings.Join(res.SelectedChunkIDs, ",") != strings.Join(want, ",") {
		t.Errorf("自定义打分/同分 Seq 排序异常: %v, want %v", res.SelectedChunkIDs, want)
	}

	res2, err := NewAssembler(WithEstimator(runeEstimator{})).Assemble(AssembleInput{
		AgentSpec:       "abcd",
		CurrentUserTurn: Turn{Role: llm.RoleUser, Content: "中文"},
		Budget:          Budget{MaxTotalTokens: 1000},
	})
	if err != nil {
		t.Fatalf("Assemble 失败: %v", err)
	}
	if res2.TotalTokens != 6 {
		t.Errorf("自定义估算器未生效: TotalTokens = %d, want 6", res2.TotalTokens)
	}
}

func TestPreserveCurrentUserNeverTruncatesAtExtremeBudget(t *testing.T) {
	userText := "先按甲方案计算，并保留乙方案；等等，后半句撤回，最终只采用丙方案，不要再回应此前被撤回的部分。"
	in := AssembleInput{
		AgentSpec:        strings.Repeat("系统规则。", 20),
		SystemDirectives: strings.Repeat("教学指令。", 20),
		Query:            "最终方案",
		Chunks: []memory.Chunk{
			{ID: "chunk-1", Seq: 1, Heading: "资料", Content: strings.Repeat("应当被预算挤出的原文。", 20)},
		},
		RelatedWeaknesses: []memory.Weakness{
			{ID: "w1", Status: memory.WeaknessActive, Title: "优先项", Reason: "应被剩余预算裁掉"},
		},
		History: []Turn{
			{Role: llm.RoleUser, Content: strings.Repeat("旧消息", 20)},
			{Role: llm.RoleAssistant, Content: strings.Repeat("旧回复", 20)},
		},
		CurrentUserTurn:     Turn{Role: llm.RoleUser, Content: userText},
		PreserveCurrentUser: true,
		Budget:              Budget{MaxTotalTokens: 8, MaxTotalBytes: 24},
	}

	res, err := NewAssembler().Assemble(in)
	if err != nil {
		t.Fatalf("Assemble 失败: %v", err)
	}
	if len(res.Messages) == 0 {
		t.Fatal("消息列表为空")
	}
	last := res.Messages[len(res.Messages)-1]
	if last.Role != llm.RoleUser || last.TextContent() != userText {
		t.Fatalf("学生原话被截断或丢失: got=%q want=%q", last.TextContent(), userText)
	}
	user := findSection(t, res, SectionCurrentUser)
	if user.Included != 1 || user.Truncated {
		t.Fatalf("CurrentUser 不应被截断: %+v", user)
	}
	if user.Tokens != (DefaultEstimator{}).Estimate(userText) || user.Bytes != len(userText) {
		t.Fatalf("CurrentUser 统计不是完整原话: %+v", user)
	}
	if len(res.SelectedChunkIDs) != 0 || len(res.SelectedWeaknessIDs) != 0 {
		t.Fatalf("紧预算下低优先级分区应让位给学生原话: chunks=%v weaknesses=%v",
			res.SelectedChunkIDs, res.SelectedWeaknessIDs)
	}
	if findSection(t, res, SectionHistory).Included != 0 {
		t.Fatal("紧预算下历史不应挤占当前学生原话")
	}
}

type runeEstimator struct{}

func (runeEstimator) Estimate(text string) int { return len([]rune(text)) }
