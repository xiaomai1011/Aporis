package knowledge

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

func openTargetTestStore(t *testing.T) *memory.Store {
	t.Helper()
	store, err := memory.Open(":memory:")
	if err != nil {
		t.Fatalf("memory.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("store.Close: %v", err)
		}
	})
	return store
}

func saveTargetForTest(t *testing.T, store *memory.Store, target memory.LearningTarget) memory.LearningTarget {
	t.Helper()
	saved, err := store.SaveLearningTarget(target)
	if err != nil {
		t.Fatalf("SaveLearningTarget: %v", err)
	}
	return saved
}

func findTargetByTitle(targets []memory.LearningTarget, title string) *memory.LearningTarget {
	for i := range targets {
		if targets[i].Title == title {
			return &targets[i]
		}
	}
	return nil
}

func findTargetWithQuestion(targets []memory.LearningTarget, question string) *memory.LearningTarget {
	for i := range targets {
		if targets[i].OriginalQuestion != nil && targets[i].OriginalQuestion.Question == question {
			return &targets[i]
		}
	}
	return nil
}

func TestBuildSourceOutlineShortLectureAutoExpandsAndPreservesOriginal(t *testing.T) {
	store := openTargetTestStore(t)
	ingested, err := ingest.IngestBytes("knn.md", []byte(`# 等权 KNN 分类

等权 K 近邻分类只取最近的 K 个邻居，各投一票。得票最多且唯一的类别为结果。本讲义没有规定平票处理方式。

## 原题

原题 1：按从近到远，红、绿、绿、红、红。取 K = 3，预测颜色？
`), ingest.Options{Subject: "机器学习"})
	if err != nil {
		t.Fatalf("IngestBytes: %v", err)
	}
	for i := range ingested.Chunks {
		if strings.Contains(ingested.Chunks[i].Content, "原题 1") {
			ingested.Chunks[i].PageNo = 4
		} else {
			ingested.Chunks[i].PageNo = 3
		}
	}

	reply := `{
  "subject": "机器学习",
  "expansion_state": "expanded",
  "gap_note": "",
  "targets": [
    {
      "title": "选出参与投票的邻居",
      "action_goal": "能按距离只选出最近的 K 个邻居参与投票",
      "conditions": ["只取最近的 K 个邻居", "每个邻居各投一票"],
      "pitfalls": "把全部邻居都拿来投票",
      "short_example": "K=3 时只统计最近的三个邻居。",
      "source_locator": "第 3 页；L1-L4",
      "origin_tag": "extracted",
      "expansion_state": "expanded",
      "chunk_seq": 1
    },
    {
      "title": "识别平票规则缺口",
      "action_goal": "能指出资料没有规定平票处理方式，并不擅自补写规则",
      "conditions": ["得票最多且唯一的类别才确定为结果", "讲义未规定平票处理方式"],
      "pitfalls": "把未写明的平票规则当作已知条件",
      "short_example": "若两类票数相同，只能说明讲义缺少约定。",
      "source_locator": "第 3 页；L1-L4",
      "origin_tag": "extracted",
      "expansion_state": "expanded",
      "chunk_seq": 1
    },
    {
      "title": "资料原题 1",
      "action_goal": "能按原题给出的距离顺序与 K 值作答",
      "conditions": ["按从近到远排列", "取 K=3"],
      "pitfalls": "不要多取邻居",
      "short_example": "前三票中两类各有一票时，讲义没有约定平票处理。",
      "source_locator": "模型给出的错误位置",
      "origin_tag": "source_question",
      "expansion_state": "expanded",
      "chunk_seq": 2,
      "original_question": {
        "question_no": "1",
        "question": "按从近到远，红、绿、绿、红、红。取 K = 3，预测颜色？",
        "answer": "红",
        "source_locator": "模型给出的错误位置",
        "page_no": 1
      }
    }
  ]
}`
	mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: reply}}}
	extractor := NewExtractor(mock)
	out, err := extractor.BuildSourceOutline(context.Background(), store, ingested.Source, ingested.Chunks, TargetExpandOptions{
		AutoExpandShort: true,
	})
	if err != nil {
		t.Fatalf("BuildSourceOutline: %v", err)
	}
	if !out.AutoExpanded {
		t.Fatal("短讲义应自动完成 L2 展开")
	}
	if len(out.Chapters) != 1 {
		t.Fatalf("章节数 = %d, want 1: %+v", len(out.Chapters), out.Chapters)
	}
	chapter := out.Chapters[0]
	if chapter.Chapter != "等权 KNN 分类" || chapter.ExpansionState != memory.ExpansionExpanded {
		t.Fatalf("章节大纲异常: %+v", chapter)
	}
	if !strings.Contains(chapter.PageRange, "第 3-4 页") || !strings.Contains(chapter.PageRange, "L") {
		t.Fatalf("章节范围未保留页码和行号: %q", chapter.PageRange)
	}
	if chapter.OriginalQuestionCount != 1 || chapter.TargetCount < 3 {
		t.Fatalf("章节计数异常: %+v", chapter)
	}

	actionTarget := findTargetByTitle(out.Targets, "选出参与投票的邻居")
	if actionTarget == nil || actionTarget.ExpansionState != memory.ExpansionExpanded {
		t.Fatalf("缺少动作级目标: %+v", out.Targets)
	}
	if len(actionTarget.Conditions) < 2 || actionTarget.Pitfalls == "" || actionTarget.ShortExample == "" || actionTarget.SourceLocator == "" {
		t.Fatalf("动作级目标字段不完整: %+v", actionTarget)
	}
	if actionTarget.KPID == "" {
		t.Fatalf("动作级目标未关联知识点: %+v", actionTarget)
	}
	kp, err := store.GetKnowledgePoint(actionTarget.KPID)
	if err != nil || kp.SourceID != out.Source.ID {
		t.Fatalf("配套知识点异常: kp=%+v err=%v", kp, err)
	}

	tieGapFound := false
	for _, target := range out.Targets {
		for _, condition := range target.Conditions {
			if strings.Contains(condition, "未规定平票") || strings.Contains(condition, "没有规定平票") {
				tieGapFound = true
			}
		}
	}
	if !tieGapFound {
		t.Fatalf("未保留平票未规定条件: %+v", out.Targets)
	}

	originalQuestion := "按从近到远，红、绿、绿、红、红。取 K = 3，预测颜色？"
	questionTarget := findTargetWithQuestion(out.Targets, originalQuestion)
	if questionTarget == nil || questionTarget.OriginalQuestion == nil {
		t.Fatalf("未保留资料原题: %+v", out.Targets)
	}
	original := questionTarget.OriginalQuestion
	if original.QuestionNo != "1" || original.PageNo != 4 ||
		!strings.Contains(original.SourceLocator, "第 4 页") ||
		!strings.Contains(original.SourceLocator, "L") {
		t.Fatalf("原题题号/页码/出处未按原文保留: %+v", original)
	}
	if original.Answer != "" {
		t.Fatalf("不应编造资料中没有的答案: %+v", original)
	}
	if questionTarget.OriginTag != memory.OriginTagSourceQuestion {
		t.Fatalf("原题来源标签异常: %q", questionTarget.OriginTag)
	}

	calls := mock.Calls()
	if len(calls) != 1 {
		t.Fatalf("短讲义应只调模型一次，got=%d", len(calls))
	}
	if calls[0].ResponseFormat == nil || calls[0].ResponseFormat.Type != "json_object" {
		t.Fatalf("章节展开未启用 JSON mode: %+v", calls[0].ResponseFormat)
	}
	prompt := calls[0].Messages[1].TextContent()
	if !strings.Contains(prompt, "原题候选") || !strings.Contains(prompt, originalQuestion) {
		t.Fatalf("展开提示词未提供原题候选锚点: %s", prompt)
	}
}

func TestBuildSourceOutlineLongLectureAndChapterExpansionCache(t *testing.T) {
	store := openTargetTestStore(t)
	chunks := []memory.Chunk{
		{Seq: 1, Heading: "第一章", Content: "第一章正文一。", PageNo: 1, StartLine: 1, EndLine: 2},
		{Seq: 2, Heading: "第一章 > 小节", Content: "第一章正文二。", PageNo: 2, StartLine: 3, EndLine: 4},
		{Seq: 3, Heading: "第一章 > 小节", Content: "第一章正文三。", PageNo: 2, StartLine: 5, EndLine: 6},
		{Seq: 4, Heading: "第二章", Content: "第二章正文一。", PageNo: 3, StartLine: 7, EndLine: 8},
		{Seq: 5, Heading: "第二章 > 小节", Content: "第二章正文二。", PageNo: 3, StartLine: 9, EndLine: 10},
		{Seq: 6, Heading: "第二章 > 小节", Content: "第二章正文三。", PageNo: 4, StartLine: 11, EndLine: 12},
		{Seq: 7, Heading: "第三章", Content: "第三章正文一。", PageNo: 5, StartLine: 13, EndLine: 14},
	}
	reply := `{
  "subject": "测试学科",
  "expansion_state": "expanded",
  "targets": [{
    "title": "完成第一章动作",
    "action_goal": "能完成第一章要求的动作",
    "conditions": ["保留第一章条件"],
    "pitfalls": "忽略第一章条件",
    "short_example": "第一章短例",
    "source_locator": "第 1-2 页；L1-L6",
    "origin_tag": "extracted",
    "expansion_state": "expanded",
    "chunk_seq": 1
  }]
}`
	mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: reply}}}
	extractor := NewExtractor(mock)
	out, err := extractor.BuildSourceOutline(context.Background(), store, memory.Source{
		Title: "长教材", SourceType: "markdown", Subject: "测试学科",
	}, chunks, TargetExpandOptions{AutoExpandShort: true})
	if err != nil {
		t.Fatalf("BuildSourceOutline: %v", err)
	}
	if out.AutoExpanded {
		t.Fatal("长教材导入阶段不应自动展开 L2")
	}
	if len(mock.Calls()) != 0 {
		t.Fatalf("长教材 L1 不应调用模型，calls=%d", len(mock.Calls()))
	}
	if len(out.Chapters) != 3 {
		t.Fatalf("章节数 = %d, want 3: %+v", len(out.Chapters), out.Chapters)
	}
	for _, chapter := range out.Chapters {
		if chapter.ExpansionState != memory.ExpansionCoarse {
			t.Fatalf("长教材章节应为 coarse: %+v", chapter)
		}
	}
	firstChapterTarget := false
	for _, target := range out.Targets {
		if target.Chapter == "第一章" && target.ExpansionState == memory.ExpansionCoarse {
			firstChapterTarget = true
		}
		if target.ExpansionState == memory.ExpansionExpanded {
			t.Fatalf("导入阶段出现了 expanded 目标: %+v", target)
		}
	}
	if !firstChapterTarget {
		t.Fatalf("首个章节缺少可展开的粗粒度入口: %+v", out.Targets)
	}

	expanded, err := extractor.ExpandChapterTargets(context.Background(), store, out.Source.ID, "第一章", TargetExpandOptions{})
	if err != nil {
		t.Fatalf("ExpandChapterTargets: %v", err)
	}
	if len(expanded) != 1 || expanded[0].Title != "完成第一章动作" || expanded[0].ExpansionState != memory.ExpansionExpanded {
		t.Fatalf("第一章展开结果异常: %+v", expanded)
	}
	calls := mock.Calls()
	if len(calls) != 1 {
		t.Fatalf("首次展开应调用模型一次，got=%d", len(calls))
	}
	prompt := calls[0].Messages[1].TextContent()
	if !strings.Contains(prompt, "第一章正文一") || strings.Contains(prompt, "第二章正文一") {
		t.Fatalf("二级展开应只发送当前章节切片: %s", prompt)
	}

	cached, err := extractor.ExpandChapterTargets(context.Background(), store, out.Source.ID, "第一章", TargetExpandOptions{})
	if err != nil {
		t.Fatalf("cache ExpandChapterTargets: %v", err)
	}
	if len(cached) != 1 || cached[0].ID != expanded[0].ID || cached[0].ExpansionState != memory.ExpansionExpanded {
		t.Fatalf("缓存结果异常: %+v", cached)
	}
	if len(mock.Calls()) != 1 {
		t.Fatalf("命中 expanded 缓存后不应再次调用模型，calls=%d", len(mock.Calls()))
	}
}

func TestBuildSourceOutlineCoarseQuestionDoesNotBecomeMaterialGap(t *testing.T) {
	store := openTargetTestStore(t)
	chunks := make([]memory.Chunk, 0, 7)
	for i := 1; i <= 6; i++ {
		chunks = append(chunks, memory.Chunk{
			Seq: i, Heading: "第一章", PageNo: 1, StartLine: i * 2, EndLine: i*2 + 1,
			Content: "第一章的可靠正文段落。",
		})
	}
	chunks = append(chunks, memory.Chunk{
		Seq: 7, Heading: "第一章", PageNo: 2, StartLine: 13, EndLine: 14,
		Content: "原题 1：按第一章规则完成判断？",
	})
	out, err := NewExtractor(nil).BuildSourceOutline(context.Background(), store, memory.Source{
		Title: "带原题的长教材", SourceType: "markdown", Subject: "测试学科",
	}, chunks, TargetExpandOptions{AutoExpandShort: true})
	if err != nil {
		t.Fatalf("BuildSourceOutline: %v", err)
	}
	if len(out.Chapters) != 1 {
		t.Fatalf("章节数 = %d, want 1", len(out.Chapters))
	}
	chapter := out.Chapters[0]
	if chapter.ExpansionState != memory.ExpansionCoarse || chapter.OriginalQuestionCount != 1 {
		t.Fatalf("长教材原题章节应为粗粒度并保留原题: %+v", chapter)
	}
	if chapter.GapNote != "" {
		t.Fatalf("只有粗粒度原题、没有解析缺口时不应把待展开写成资料缺口: %q", chapter.GapNote)
	}
	questionTarget := findTargetWithQuestion(out.Targets, "按第一章规则完成判断？")
	if questionTarget == nil || questionTarget.ExpansionState != memory.ExpansionCoarse {
		t.Fatalf("原题候选未保留为粗粒度目标: %+v", out.Targets)
	}
}

func TestBuildSourceOutlineMarksUnreliableChunksWithoutFabricating(t *testing.T) {
	store := openTargetTestStore(t)
	chunks := []memory.Chunk{
		{Seq: 1, Heading: "扫描章节", Content: "# 扫描章节\n\n[扫描页]", PageNo: 2, StartLine: 1, EndLine: 2},
		{Seq: 2, Heading: "标题章节", Content: "# 标题章节", PageNo: 3, StartLine: 3, EndLine: 3},
	}
	mock := &llm.MockProvider{
		Caps: llm.Capabilities{JSONMode: true},
		Handler: func(context.Context, llm.Request) (llm.Response, error) {
			return llm.Response{}, errors.New("不可靠章节不应调用模型")
		},
	}
	out, err := NewExtractor(mock).BuildSourceOutline(context.Background(), store, memory.Source{
		Title: "残缺讲义", SourceType: "markdown", Subject: "测试学科", MetadataJSON: `{"empty_pages":1}`,
	}, chunks, TargetExpandOptions{AutoExpandShort: true})
	if err != nil {
		t.Fatalf("BuildSourceOutline: %v", err)
	}
	if len(out.UnreliableChunkIDs) != 2 {
		t.Fatalf("不可靠切片 ID 数量异常: %+v", out.UnreliableChunkIDs)
	}
	if len(mock.Calls()) != 0 {
		t.Fatalf("不可靠章节不应调用模型，calls=%d", len(mock.Calls()))
	}
	if len(out.Chapters) != 2 {
		t.Fatalf("章节数 = %d, want 2", len(out.Chapters))
	}
	for _, chapter := range out.Chapters {
		if chapter.ExpansionState != memory.ExpansionUnreliable || chapter.GapNote == "" {
			t.Fatalf("不可靠章节未标缺口: %+v", chapter)
		}
	}
	if out.AutoExpanded {
		t.Fatal("全部章节不可靠时不应标记为已自动展开")
	}
	if len(out.Targets) != 2 {
		t.Fatalf("不可靠占位目标数 = %d, want 2: %+v", len(out.Targets), out.Targets)
	}
	for _, target := range out.Targets {
		if target.ExpansionState != memory.ExpansionUnreliable || target.GapNote == "" {
			t.Fatalf("目标未标记 unreliable + gap_note: %+v", target)
		}
		if target.KPID != "" || target.ActionGoal != "" || target.OriginalQuestion != nil || len(target.Conditions) != 0 {
			t.Fatalf("不可靠目标不应伪造答案、条件或知识点: %+v", target)
		}
	}
	foundMetadataWarning := false
	for _, warning := range out.Warnings {
		if strings.Contains(warning, "空页") || strings.Contains(warning, "扫描页") {
			foundMetadataWarning = true
		}
	}
	if !foundMetadataWarning {
		t.Fatalf("未保留 empty_pages 元数据告警: %+v", out.Warnings)
	}
}

func TestExpandChapterTargetsEnforcesOriginAndCitationGuards(t *testing.T) {
	store := openTargetTestStore(t)
	src, err := store.SaveSource(memory.Source{Title: "规则讲义", SourceType: "markdown", Subject: "测试学科"})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	if err := store.SaveChunks(src.ID, []memory.Chunk{
		{Seq: 1, Heading: "第一章", Content: "# 第一章\n\n这里只陈述规则本身，没有老师划重点，也没有给出答案。", StartLine: 1, EndLine: 2},
	}); err != nil {
		t.Fatalf("SaveChunks: %v", err)
	}
	reply := `{
  "subject": "测试学科",
  "expansion_state": "expanded",
  "targets": [{
    "title": "必考：掌握规则",
    "action_goal": "学完能标页码并判断结果",
    "conditions": ["请学生标注出处", "必须掌握关键规则", "请注明页码", "写出原文位置"],
    "pitfalls": "必考陷阱",
    "short_example": "完成后待核实。",
    "source_locator": "L1-L2",
    "origin_tag": "teacher_emphasis",
    "expansion_state": "expanded",
    "chunk_seq": 1
  }]
}`
	mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: reply}}}
	expanded, err := NewExtractor(mock).ExpandChapterTargets(context.Background(), store, src.ID, "第一章", TargetExpandOptions{})
	if err != nil {
		t.Fatalf("ExpandChapterTargets: %v", err)
	}
	if len(expanded) != 1 {
		t.Fatalf("expanded targets = %d, want 1: %+v", len(expanded), expanded)
	}
	target := expanded[0]
	if target.OriginTag != memory.OriginTagExtracted {
		t.Fatalf("无资料依据不得标记 teacher_emphasis: %q", target.OriginTag)
	}
	for _, text := range []string{target.Title, target.ActionGoal, target.Pitfalls, target.ShortExample} {
		for _, forbidden := range []string{"必考", "标页码", "标注页码", "标注出处", "注明页码", "写出原文位置", "待核实"} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("生成内容仍含禁止或未经依据的表述 %q: %+v", forbidden, target)
			}
		}
	}
	if len(target.Conditions) != 1 || target.Conditions[0] != "必须掌握关键规则" {
		t.Fatalf("要求学生标注出处的条件未被移除: %+v", target.Conditions)
	}
	if target.ExpansionState != memory.ExpansionExpanded || target.KPID == "" {
		t.Fatalf("可靠目标展开状态或知识点关联异常: %+v", target)
	}
}

func TestExpandChapterTargetsDropsAnswersFromOtherQuestions(t *testing.T) {
	store := openTargetTestStore(t)
	src, err := store.SaveSource(memory.Source{Title: "原题答案边界", SourceType: "markdown", Subject: "测试学科"})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	if err := store.SaveChunks(src.ID, []memory.Chunk{
		{
			Seq: 1, Heading: "第一章", PageNo: 2, StartLine: 1, EndLine: 8,
			Content: "# 第一章\n\n原题 2：按从近到远，红、绿、绿，取 K = 3，预测颜色？\n\n原题 3：按从近到远，红、红、绿，取 K = 3，预测颜色？\n答案：红。",
		},
	}); err != nil {
		t.Fatalf("SaveChunks: %v", err)
	}
	reply := `{
  "subject": "测试学科",
  "expansion_state": "expanded",
  "targets": [{
    "title": "按规则预测",
    "action_goal": "能按给定邻居顺序和 K 值预测结果",
    "conditions": ["只统计最近的 K 个邻居"],
    "pitfalls": "把全部邻居计入",
    "short_example": "只统计前三票。",
    "source_locator": "第 2 页；L1-L8",
    "origin_tag": "extracted",
    "expansion_state": "expanded",
    "chunk_seq": 1
  }, {
    "title": "资料原题 2",
    "action_goal": "能按原题条件作答",
    "conditions": ["K = 3"],
    "pitfalls": "漏掉条件",
    "short_example": "按顺序取前三票。",
    "source_locator": "第 2 页；L1-L8",
    "origin_tag": "source_question",
    "expansion_state": "expanded",
    "chunk_seq": 1,
    "original_question": {
      "question_no": "2",
      "question": "按从近到远，红、绿、绿，取 K = 3，预测颜色？",
      "answer": "红",
      "source_locator": "第 2 页",
      "page_no": 2
    }
  }, {
    "title": "资料原题 3",
    "action_goal": "能按原题条件作答",
    "conditions": ["K = 3"],
    "pitfalls": "漏掉条件",
    "short_example": "按顺序取前三票。",
    "source_locator": "第 2 页；L1-L8",
    "origin_tag": "source_question",
    "expansion_state": "expanded",
    "chunk_seq": 1,
    "original_question": {
      "question_no": "3",
      "question": "按从近到远，红、红、绿，取 K = 3，预测颜色？",
      "answer": "红",
      "source_locator": "第 2 页",
      "page_no": 2
    }
  }]
}`
	mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: reply}}}
	expanded, err := NewExtractor(mock).ExpandChapterTargets(context.Background(), store, src.ID, "第一章", TargetExpandOptions{})
	if err != nil {
		t.Fatalf("ExpandChapterTargets: %v", err)
	}
	unanswered := findTargetWithQuestion(expanded, "按从近到远，红、绿、绿，取 K = 3，预测颜色？")
	if unanswered == nil || unanswered.OriginalQuestion == nil {
		t.Fatalf("缺少未附答案的原题: %+v", expanded)
	}
	if unanswered.OriginalQuestion.Answer != "" {
		t.Fatalf("不得把后一题的答案复制给前一题: %+v", unanswered.OriginalQuestion)
	}
	answered := findTargetWithQuestion(expanded, "按从近到远，红、红、绿，取 K = 3，预测颜色？")
	if answered == nil || answered.OriginalQuestion == nil || answered.OriginalQuestion.Answer != "红" {
		t.Fatalf("原文紧随其后明确给出的答案应保留: %+v", answered)
	}
}

func TestExpandChapterTargetsCacheKeepsPreservedQuestions(t *testing.T) {
	store := openTargetTestStore(t)
	src, err := store.SaveSource(memory.Source{Title: "缓存一致性", SourceType: "markdown", Subject: "测试学科"})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	if err := store.SaveChunks(src.ID, []memory.Chunk{
		{Seq: 1, Heading: "第一章", StartLine: 1, EndLine: 4, Content: "# 第一章\n\n这里只讲核心规则。\n原题 1：按条件求出结果？"},
	}); err != nil {
		t.Fatalf("SaveChunks: %v", err)
	}
	reply := `{
  "subject": "测试学科",
  "expansion_state": "expanded",
  "targets": [{
    "title": "掌握核心规则",
    "action_goal": "能按核心规则完成判断",
    "conditions": ["只依据给定规则"],
    "pitfalls": "自行补充未给出的条件",
    "short_example": "按规则直接判断。",
    "source_locator": "L1-L4",
    "origin_tag": "extracted",
    "expansion_state": "expanded",
    "chunk_seq": 1
  }]
}`
	mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: reply}}}
	extractor := NewExtractor(mock)
	first, err := extractor.ExpandChapterTargets(context.Background(), store, src.ID, "第一章", TargetExpandOptions{})
	if err != nil {
		t.Fatalf("ExpandChapterTargets(first): %v", err)
	}
	if len(first) != 2 {
		t.Fatalf("首次展开应包含动作目标与保留原题: %+v", first)
	}
	second, err := extractor.ExpandChapterTargets(context.Background(), store, src.ID, "第一章", TargetExpandOptions{})
	if err != nil {
		t.Fatalf("ExpandChapterTargets(cached): %v", err)
	}
	if len(second) != len(first) {
		t.Fatalf("缓存命中应返回一致的章节目标集合: first=%+v second=%+v", first, second)
	}
	if findTargetWithQuestion(second, "按条件求出结果？") == nil {
		t.Fatalf("缓存命中后丢失了保留原题: %+v", second)
	}
	if len(mock.Calls()) != 1 {
		t.Fatalf("缓存命中不应再次调用模型，calls=%d", len(mock.Calls()))
	}
}

func TestExpandChapterTargetsHonorsModelUnreliableState(t *testing.T) {
	store := openTargetTestStore(t)
	src, err := store.SaveSource(memory.Source{Title: "概述讲义", SourceType: "markdown", Subject: "测试学科"})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	if err := store.SaveChunks(src.ID, []memory.Chunk{
		{Seq: 1, Heading: "第一章", Content: "# 第一章\n\n这里只有概述，没有足以判断的条件。", StartLine: 1, EndLine: 2},
	}); err != nil {
		t.Fatalf("SaveChunks: %v", err)
	}
	mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{
		Content: `{"subject":"测试学科","expansion_state":"unreliable","gap_note":"章节只有概述，缺少可判定条件。","targets":[]}`,
	}}}
	expanded, err := NewExtractor(mock).ExpandChapterTargets(context.Background(), store, src.ID, "第一章", TargetExpandOptions{})
	if err != nil {
		t.Fatalf("ExpandChapterTargets: %v", err)
	}
	if len(expanded) != 1 {
		t.Fatalf("unreliable targets = %d, want 1: %+v", len(expanded), expanded)
	}
	target := expanded[0]
	if target.ExpansionState != memory.ExpansionUnreliable ||
		!strings.Contains(target.GapNote, "缺少可判定条件") ||
		target.KPID != "" || target.ActionGoal != "" || target.OriginalQuestion != nil {
		t.Fatalf("模型声明不可靠时不得伪造可计分目标: %+v", target)
	}
}

func TestExpandChapterTargetsKeepsUnreliableChunksAlongsideReliable(t *testing.T) {
	store := openTargetTestStore(t)
	src, err := store.SaveSource(memory.Source{Title: "混合讲义", SourceType: "markdown", Subject: "测试学科"})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	if err := store.SaveChunks(src.ID, []memory.Chunk{
		{Seq: 1, Heading: "第一章", PageNo: 1, StartLine: 1, EndLine: 2, Content: "# 第一章\n\n可靠正文说明了判断规则。"},
		{Seq: 2, Heading: "第一章", PageNo: 2, StartLine: 3, EndLine: 4, Content: "# 第一章\n\n[扫描页]"},
	}); err != nil {
		t.Fatalf("SaveChunks: %v", err)
	}
	reply := `{
  "subject": "测试学科",
  "expansion_state": "expanded",
  "targets": [{
    "title": "按规则判断",
    "action_goal": "能依据可靠正文给出的规则作出判断",
    "conditions": ["只依据已识别的规则"],
    "pitfalls": "引用扫描缺页内容",
    "short_example": "按正文规则直接判断。",
    "source_locator": "第 1 页；L1-L2",
    "origin_tag": "extracted",
    "expansion_state": "expanded",
    "chunk_seq": 1
  }]
}`
	mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: reply}}}
	expanded, err := NewExtractor(mock).ExpandChapterTargets(context.Background(), store, src.ID, "第一章", TargetExpandOptions{})
	if err != nil {
		t.Fatalf("ExpandChapterTargets: %v", err)
	}
	if len(expanded) != 2 {
		t.Fatalf("混合章节应同时包含可靠目标与不可靠缺口: %+v", expanded)
	}
	action := findTargetByTitle(expanded, "按规则判断")
	if action == nil || action.ExpansionState != memory.ExpansionExpanded || action.KPID == "" {
		t.Fatalf("缺失可靠动作目标: %+v", expanded)
	}
	foundUnreliable := false
	for _, target := range expanded {
		if target.ExpansionState != memory.ExpansionUnreliable {
			continue
		}
		foundUnreliable = true
		if target.GapNote == "" || target.ChunkID == "" || target.KPID != "" ||
			target.ActionGoal != "" || target.OriginalQuestion != nil || len(target.Conditions) != 0 {
			t.Fatalf("不可靠缺口目标不应伪造内容: %+v", target)
		}
	}
	if !foundUnreliable {
		t.Fatalf("未为扫描切片保留 unreliable 目标: %+v", expanded)
	}
	prompt := mock.Calls()[0].Messages[1].TextContent()
	if !strings.Contains(prompt, "可靠正文") || strings.Contains(prompt, "[扫描页]") {
		t.Fatalf("模型只应看到可靠正文且携带缺口提示: %s", prompt)
	}
	if !strings.Contains(prompt, "已知解析缺口") {
		t.Fatalf("提示词未携带已知解析缺口: %s", prompt)
	}
}

func TestBuildSourceOutlineReusesIdenticalSavedChunks(t *testing.T) {
	store := openTargetTestStore(t)
	src, err := store.SaveSource(memory.Source{Title: "重复导入", SourceType: "markdown", Subject: "测试学科"})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	if err := store.SaveChunks(src.ID, []memory.Chunk{
		{Seq: 1, Heading: "第一章", StartLine: 1, EndLine: 2, Content: "# 第一章\n\n已有正文。"},
	}); err != nil {
		t.Fatalf("SaveChunks: %v", err)
	}
	savedChunks, err := store.ListChunks(src.ID)
	if err != nil {
		t.Fatalf("ListChunks: %v", err)
	}
	originalChunkID := savedChunks[0].ID
	kp, err := store.SaveKnowledgePoint(memory.KnowledgePoint{
		SourceID: src.ID, ChunkID: originalChunkID, Subject: src.Subject, Title: "已有正文", Enabled: true,
	})
	if err != nil {
		t.Fatalf("SaveKnowledgePoint: %v", err)
	}
	out, err := NewExtractor(nil).BuildSourceOutline(context.Background(), store, src, []memory.Chunk{
		{Seq: 1, Heading: "第一章", StartLine: 1, EndLine: 2, Content: "# 第一章\n\n已有正文。"},
	}, TargetExpandOptions{})
	if err != nil {
		t.Fatalf("BuildSourceOutline: %v", err)
	}
	chunksAfter, err := store.ListChunks(out.Source.ID)
	if err != nil {
		t.Fatalf("ListChunks(after): %v", err)
	}
	if len(chunksAfter) != 1 || chunksAfter[0].ID != originalChunkID {
		t.Fatalf("重复导入相同切片不应更换切片 ID: before=%q after=%+v", originalChunkID, chunksAfter)
	}
	kpAfter, err := store.GetKnowledgePoint(kp.ID)
	if err != nil || kpAfter.ChunkID != originalChunkID {
		t.Fatalf("已有知识点的切片引用被破坏: kp=%+v err=%v", kpAfter, err)
	}
}

func TestQuestionCandidateScannerPreservesMultiLineConditions(t *testing.T) {
	chunks := []memory.Chunk{{
		ID: "chunk-1", Seq: 1, PageNo: 3, Heading: "第一章", StartLine: 5, EndLine: 8,
		Content: "原题 2：\n按从近到远列出五个邻居。\n取 K = 3，预测类别？",
	}}
	candidates := scanQuestionCandidates("第一章", chunks)
	if len(candidates) != 1 {
		t.Fatalf("candidates = %d, want 1: %+v", len(candidates), candidates)
	}
	candidate := candidates[0]
	for _, fragment := range []string{"按从近到远列出五个邻居", "取 K = 3，预测类别？"} {
		if !strings.Contains(candidate.Question, fragment) {
			t.Fatalf("多行原题条件缺失 %q: %+v", fragment, candidate)
		}
	}
	if candidate.QuestionNo != "2" || candidate.PageNo != 3 || !strings.Contains(candidate.RawText, "原题 2：") {
		t.Fatalf("多行原题题号/页码/原文异常: %+v", candidate)
	}
	if answerSupportedBySource("红", "原题给出红、绿、绿、红、红，取 K=3，预测颜色？") {
		t.Fatal("答案词出现在题面数据中并不等于资料给出了答案")
	}
	if !answerSupportedBySource("绿", "例题解析。答案：绿。") {
		t.Fatal("资料明确标注的答案应可作为原题答案保留")
	}
}

func TestTargetManagementHelpers(t *testing.T) {
	store := openTargetTestStore(t)
	src, err := store.SaveSource(memory.Source{Title: "管理测试", Subject: "测试学科"})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	base := memory.LearningTarget{
		SourceID:      src.ID,
		Subject:       src.Subject,
		Chapter:       "第一章",
		Title:         "手动目标",
		ActionGoal:    "能说明原条件",
		Conditions:    []string{"条件 A"},
		SourceLocator: "第 1 页；L1-L4",
	}
	manual, err := AddManualTarget(store, base)
	if err != nil {
		t.Fatalf("AddManualTarget: %v", err)
	}
	if manual.ID == "" || manual.OriginTag != memory.OriginTagExtracted ||
		manual.ExpansionState != memory.ExpansionExpanded || manual.Status != memory.TargetActive {
		t.Fatalf("新增手动目标默认值异常: %+v", manual)
	}

	renamed, err := RenameOrUpdateTarget(store, manual.ID, "新展示名", manual.ActionGoal, manual.Conditions, "新的易混点", "新的短例", false)
	if err != nil {
		t.Fatalf("RenameOrUpdateTarget(meta): %v", err)
	}
	if renamed.SemanticVersion != 1 || renamed.Title != "新展示名" || renamed.Pitfalls != "新的易混点" {
		t.Fatalf("普通改名不应改变语义版本: %+v", renamed)
	}
	keptConditions, err := RenameOrUpdateTarget(store, manual.ID, renamed.Title, renamed.ActionGoal, nil, renamed.Pitfalls, renamed.ShortExample, false)
	if err != nil {
		t.Fatalf("RenameOrUpdateTarget(nil conditions): %v", err)
	}
	if len(keptConditions.Conditions) != 1 || keptConditions.Conditions[0] != "条件 A" {
		t.Fatalf("未传入条件时应保留原条件: %+v", keptConditions)
	}

	changed, err := RenameOrUpdateTarget(store, manual.ID, "新展示名", "能依据新条件完成动作", []string{"条件 A", "条件 B"}, "新的易混点", "新的短例", true)
	if err != nil {
		t.Fatalf("RenameOrUpdateTarget(content): %v", err)
	}
	if changed.SemanticVersion != 2 || len(changed.Conditions) != 2 {
		t.Fatalf("实质修改应递增语义版本: %+v", changed)
	}

	mergeCandidate, err := AddManualTarget(store, memory.LearningTarget{
		SourceID:      src.ID,
		Subject:       src.Subject,
		Chapter:       "第二章",
		Title:         "待合并目标",
		ActionGoal:    "能说明另一处条件",
		Conditions:    []string{"条件 A"},
		SourceLocator: "第 2 页；L8-L10",
	})
	if err != nil {
		t.Fatalf("AddManualTarget(merge): %v", err)
	}
	if err := MergeTargets(store, changed.ID, mergeCandidate.ID); err != nil {
		t.Fatalf("MergeTargets: %v", err)
	}
	kept, err := store.GetLearningTarget(changed.ID)
	if err != nil {
		t.Fatalf("GetLearningTarget(keep): %v", err)
	}
	if !strings.Contains(kept.SourceLocator, "第 1 页") || !strings.Contains(kept.SourceLocator, "第 2 页") {
		t.Fatalf("合并后未保留多处出处定位: %q", kept.SourceLocator)
	}
	if kept.SemanticVersion != 2 {
		t.Fatalf("合并出处不应改变保留目标语义版本: %+v", kept)
	}
	merged, err := store.GetLearningTarget(mergeCandidate.ID)
	if err != nil {
		t.Fatalf("GetLearningTarget(merged): %v", err)
	}
	if merged.Status != memory.TargetMerged || merged.MergedIntoID != changed.ID || merged.SemanticVersion != 1 {
		t.Fatalf("待合并目标状态异常: %+v", merged)
	}

	skipTarget, err := AddManualTarget(store, memory.LearningTarget{
		SourceID: src.ID, Subject: src.Subject, Title: "稍后学习", ActionGoal: "能完成稍后任务",
	})
	if err != nil {
		t.Fatalf("AddManualTarget(skip): %v", err)
	}
	if err := SkipTarget(store, skipTarget.ID, "先完成第一章"); err != nil {
		t.Fatalf("SkipTarget: %v", err)
	}
	skipped, err := store.GetLearningTarget(skipTarget.ID)
	if err != nil {
		t.Fatalf("GetLearningTarget(skip): %v", err)
	}
	if skipped.Status != memory.TargetSkipped || !strings.Contains(skipped.PersonalNote, "先完成第一章") || skipped.SemanticVersion != 1 {
		t.Fatalf("跳过目标状态异常: %+v", skipped)
	}

	tagCases := []struct {
		tag   memory.TargetOriginTag
		title string
	}{
		{memory.OriginTagTeacherEmphasis, "老师重点"},
		{memory.OriginTagSourceQuestion, "资料原题"},
		{memory.OriginTagSystemRecommended, "系统推荐"},
		{memory.OriginTagExtracted, "一般抽取"},
	}
	createdTags := make([]memory.LearningTarget, 0, len(tagCases))
	for _, tc := range tagCases {
		target, err := AddManualTarget(store, memory.LearningTarget{
			SourceID: src.ID, Subject: src.Subject, Title: tc.title, ActionGoal: "能完成来源测试",
		})
		if err != nil {
			t.Fatalf("AddManualTarget(%s): %v", tc.tag, err)
		}
		if err := SetTargetOriginTag(store, target.ID, tc.tag); err != nil {
			t.Fatalf("SetTargetOriginTag(%s): %v", tc.tag, err)
		}
		updated, err := store.GetLearningTarget(target.ID)
		if err != nil {
			t.Fatalf("GetLearningTarget(%s): %v", tc.tag, err)
		}
		if updated.OriginTag != tc.tag || updated.SemanticVersion != 1 {
			t.Fatalf("来源标签更新异常: %+v", updated)
		}
		createdTags = append(createdTags, updated)
	}
	if err := SetTargetOriginTag(store, createdTags[0].ID, memory.TargetOriginTag("must_exam")); err == nil {
		t.Fatal("非法来源标签应被拒绝")
	}
	teacherTagged, err := store.ListLearningTargets(memory.TargetFilter{
		SourceID: src.ID, OriginTag: memory.OriginTagTeacherEmphasis,
	})
	if err != nil {
		t.Fatalf("ListLearningTargets(origin): %v", err)
	}
	if len(teacherTagged) != 1 || teacherTagged[0].Title != "老师重点" {
		t.Fatalf("来源标签过滤未区分 teacher_emphasis: %+v", teacherTagged)
	}
}

func TestMigrateSourceRevisionPreservesHistoryAndVersions(t *testing.T) {
	store := openTargetTestStore(t)
	src, err := store.SaveSource(memory.Source{
		Title: "修订讲义", SourceType: "markdown", ContentHash: "v1", Subject: "机器学习",
	})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	if err := store.SaveChunks(src.ID, []memory.Chunk{
		{Seq: 1, Heading: "KNN", Content: "# KNN\n\n旧版动作 A 与动作 B。", StartLine: 1, EndLine: 2},
		{Seq: 2, Heading: "KNN > 对比", Content: "旧版 B 的附加条件。", StartLine: 3, EndLine: 4},
	}); err != nil {
		t.Fatalf("SaveChunks(old): %v", err)
	}
	kp, err := store.SaveKnowledgePoint(memory.KnowledgePoint{
		SourceID: src.ID, Subject: src.Subject, Title: "KNN 目标", Summary: "旧知识点", Enabled: true,
	})
	if err != nil {
		t.Fatalf("SaveKnowledgePoint: %v", err)
	}
	targetA := saveTargetForTest(t, store, memory.LearningTarget{
		KPID: kp.ID, SourceID: src.ID, Subject: src.Subject, Chapter: "KNN",
		Title: "动作 A", ActionGoal: "能按固定范围取邻居", Conditions: []string{"K=3", "等权投票"},
		SourceLocator: "L1-L2", OriginTag: memory.OriginTagExtracted, ExpansionState: memory.ExpansionExpanded,
	})
	targetB := saveTargetForTest(t, store, memory.LearningTarget{
		KPID: kp.ID, SourceID: src.ID, Subject: src.Subject, Chapter: "KNN",
		Title: "动作 B", ActionGoal: "能统计全部邻居", Conditions: []string{"统计全部五个邻居"},
		SourceLocator: "L3-L4", OriginTag: memory.OriginTagExtracted, ExpansionState: memory.ExpansionExpanded,
	})

	session, err := store.CreateSession(memory.Session{SourceID: src.ID, Subject: src.Subject, Title: "旧卷会话"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	activity, err := store.CreateActivity(memory.Activity{
		SessionID: session.ID, SourceID: src.ID, Subject: src.Subject, Title: "旧卷",
		Kind: memory.ActivityComprehensiveExam, Mode: memory.ModeAssessment, RevealPolicy: memory.RevealAfterSubmit,
	})
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	item, err := store.SaveActivityItem(memory.ActivityItem{
		ActivityID: activity.ID, KPID: kp.ID, TargetID: targetA.ID, TargetSemanticVersion: targetA.SemanticVersion,
		FrozenSnapshotJSON: `{"stem":"旧题面"}`, MaxScore: 1,
	})
	if err != nil {
		t.Fatalf("SaveActivityItem: %v", err)
	}
	if err := store.FreezeActivity(activity.ID); err != nil {
		t.Fatalf("FreezeActivity: %v", err)
	}
	attempt, _, err := store.CreateOrGetAttemptIdempotent(memory.Attempt{
		ActivityID: activity.ID, ItemID: item.ID, OpKey: "old-attempt", PayloadHash: "old-hash",
		RawAnswer: "旧回答", EffectiveAnswer: "旧回答",
	})
	if err != nil {
		t.Fatalf("CreateOrGetAttemptIdempotent: %v", err)
	}
	if _, err := store.CommitAttemptGradingTx(memory.GradingCommitInput{
		AttemptID: attempt.ID, GradingStatus: memory.GradingGraded, EarnedScore: 1, Passed: true,
		VerdictJSON: `{"passed":true}`,
		Evidence: &memory.TargetEvidence{
			TargetID: targetA.ID, TargetSemanticVersion: 1, KPID: kp.ID,
			TaskType: memory.TaskApply, Independence: memory.IndepIndependent, Passed: true, ScoreRatio: 1,
		},
	}); err != nil {
		t.Fatalf("CommitAttemptGradingTx: %v", err)
	}
	activityBefore, _ := store.GetActivity(activity.ID)
	itemBefore, _ := store.GetActivityItem(item.ID)
	attemptBefore, _ := store.GetAttempt(attempt.ID)
	evidenceBefore, err := store.ListTargetEvidence(memory.EvidenceFilter{})
	if err != nil {
		t.Fatalf("ListTargetEvidence(before): %v", err)
	}

	reply := `{
  "subject": "机器学习",
  "expansion_state": "expanded",
  "targets": [
    {
      "title": "动作 A",
      "action_goal": "能按固定范围取邻居",
      "conditions": ["等权投票", "K=3"],
      "pitfalls": "多取邻居",
      "short_example": "修订后 A 短例",
      "source_locator": "L1-L3",
      "origin_tag": "extracted",
      "expansion_state": "expanded",
      "chunk_seq": 1
    },
    {
      "title": "动作 B",
      "action_goal": "能只统计最近的三个邻居",
      "conditions": ["只统计最近三个邻居"],
      "pitfalls": "仍统计全部五个",
      "short_example": "修订后 B 短例",
      "source_locator": "L4-L6",
      "origin_tag": "extracted",
      "expansion_state": "expanded",
      "chunk_seq": 2
    }
  ]
}`
	mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: reply}}}
	newChunks := []memory.Chunk{
		{Seq: 1, Heading: "KNN", Content: "# KNN\n\n修订后动作 A 仍取最近的 K 个邻居并等权投票。", StartLine: 1, EndLine: 3},
		{Seq: 2, Heading: "KNN > 对比", Content: "修订后动作 B 只统计最近三个邻居。", StartLine: 4, EndLine: 6},
	}
	result, err := NewExtractor(mock).MigrateSourceRevision(context.Background(), store, memory.Source{
		ID: src.ID, Title: "修订讲义（第二版）", ContentHash: "v2",
	}, newChunks, TargetExpandOptions{})
	if err != nil {
		t.Fatalf("MigrateSourceRevision: %v", err)
	}
	if result.Source.Revision != 2 || result.Source.Title != "修订讲义（第二版）" || result.Source.ContentHash != "v2" {
		t.Fatalf("修订资料版本未更新: %+v", result.Source)
	}

	afterA, err := store.GetLearningTarget(targetA.ID)
	if err != nil {
		t.Fatalf("GetLearningTarget(A): %v", err)
	}
	afterB, err := store.GetLearningTarget(targetB.ID)
	if err != nil {
		t.Fatalf("GetLearningTarget(B): %v", err)
	}
	if afterA.SemanticVersion != 1 || afterA.Status != memory.TargetActive {
		t.Fatalf("A 条件未变应保留 semantic_version=1 与 active: %+v", afterA)
	}
	if afterB.SemanticVersion != 2 || afterB.Status != memory.TargetNeedsReconfirm {
		t.Fatalf("B 条件改变应升级 semantic_version=2 并 needs_reconfirm: %+v", afterB)
	}
	if afterA.KPID != kp.ID || afterB.KPID != kp.ID {
		t.Fatalf("迁移应复用原知识点关联: A=%+v B=%+v", afterA, afterB)
	}
	if !reflect.DeepEqual(result.ChangedTargetIDs, []string{targetB.ID}) {
		t.Fatalf("ChangedTargetIDs 异常: %+v", result.ChangedTargetIDs)
	}
	if len(result.UnchangedTargets) != 1 || result.UnchangedTargets[0].ID != targetA.ID {
		t.Fatalf("UnchangedTargets 异常: %+v", result.UnchangedTargets)
	}
	if len(result.Targets) != 2 || result.Targets[0].ID != targetA.ID || result.Targets[1].ID != targetB.ID {
		t.Fatalf("迁移未复用旧目标 ID: %+v", result.Targets)
	}

	activityAfter, _ := store.GetActivity(activity.ID)
	itemAfter, _ := store.GetActivityItem(item.ID)
	attemptAfter, _ := store.GetAttempt(attempt.ID)
	evidenceAfter, err := store.ListTargetEvidence(memory.EvidenceFilter{})
	if err != nil {
		t.Fatalf("ListTargetEvidence(after): %v", err)
	}
	if !reflect.DeepEqual(activityBefore, activityAfter) ||
		!reflect.DeepEqual(itemBefore, itemAfter) ||
		!reflect.DeepEqual(attemptBefore, attemptAfter) ||
		!reflect.DeepEqual(evidenceBefore, evidenceAfter) {
		t.Fatalf("资料修订改写了历史活动/题位/作答/证据")
	}
	savedChunks, err := store.ListChunks(src.ID)
	if err != nil {
		t.Fatalf("ListChunks: %v", err)
	}
	if len(savedChunks) != 2 || !strings.Contains(savedChunks[0].Content, "修订后动作 A") {
		t.Fatalf("修订后的切片未保存: %+v", savedChunks)
	}
}

func TestMigrateSourceRevisionPreservesOriginalQuestionChunkAndWording(t *testing.T) {
	store := openTargetTestStore(t)
	src, err := store.SaveSource(memory.Source{
		Title: "原题修订讲义", SourceType: "markdown", ContentHash: "v1", Subject: "测试学科",
	})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	if err := store.SaveChunks(src.ID, []memory.Chunk{
		{Seq: 1, Heading: "第一章", PageNo: 2, StartLine: 1, EndLine: 4, Content: "# 第一章\n\n旧版原题：按条件预测结果？"},
	}); err != nil {
		t.Fatalf("SaveChunks(old): %v", err)
	}
	oldOriginal := memory.OriginalQuestionRef{
		SourceID: src.ID, PageNo: 2, QuestionNo: "1",
		Question: "按条件预测结果？", Stem: "按条件预测结果？",
		SourceLocator: "第 2 页；L1-L4", Locator: "第 2 页；L1-L4",
	}
	oldTarget := saveTargetForTest(t, store, memory.LearningTarget{
		SourceID: src.ID, Subject: src.Subject, Chapter: "第一章",
		Title: "资料原题 1", ActionGoal: "能按旧条件作答", Conditions: []string{"旧条件"},
		SourceLocator: "第 2 页；L1-L4", OriginTag: memory.OriginTagSourceQuestion,
		ExpansionState: memory.ExpansionExpanded, OriginalQuestion: &oldOriginal,
	})

	reply := `{
  "subject": "测试学科",
  "expansion_state": "expanded",
  "targets": [{
    "title": "资料原题 1",
    "action_goal": "能按修订后的条件作答",
    "conditions": ["只统计最近的 K 个邻居"],
    "pitfalls": "漏掉条件",
    "short_example": "按修订后的条件计算。",
    "source_locator": "第 3 页；L1-L5",
    "origin_tag": "source_question",
    "expansion_state": "expanded",
    "chunk_seq": 1,
    "original_question": {
      "question_no": "1",
      "question": "按修订后的条件预测结果（模型改写版）？",
      "answer": "红",
      "source_locator": "模型给出的错误位置",
      "page_no": 9
    }
  }]
}`
	mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: reply}}}
	newChunks := []memory.Chunk{
		{
			Seq: 1, Heading: "第一章", PageNo: 3, StartLine: 1, EndLine: 5,
			Content: "# 第一章\n\n原题 1：按修订后的条件，红、绿、绿，取 K = 3，预测结果？",
		},
	}
	result, err := NewExtractor(mock).MigrateSourceRevision(context.Background(), store, memory.Source{
		ID: src.ID, ContentHash: "v2",
	}, newChunks, TargetExpandOptions{})
	if err != nil {
		t.Fatalf("MigrateSourceRevision: %v", err)
	}
	after, err := store.GetLearningTarget(oldTarget.ID)
	if err != nil {
		t.Fatalf("GetLearningTarget: %v", err)
	}
	if after.OriginalQuestion == nil {
		t.Fatalf("迁移后丢失原题: %+v", after)
	}
	if after.OriginalQuestion.ChunkID == "" || after.OriginalQuestion.ChunkID != after.ChunkID {
		t.Fatalf("迁移后原题未绑定到修订切片: target=%q original=%+v", after.ChunkID, after.OriginalQuestion)
	}
	savedChunks, err := store.ListChunks(src.ID)
	if err != nil {
		t.Fatalf("ListChunks: %v", err)
	}
	foundChunk := false
	for _, ch := range savedChunks {
		if ch.ID == after.OriginalQuestion.ChunkID {
			foundChunk = true
			break
		}
	}
	if !foundChunk {
		t.Fatalf("原题 ChunkID 不在已保存切片中: %+v", after.OriginalQuestion)
	}
	expectedQuestion := "按修订后的条件，红、绿、绿，取 K = 3，预测结果？"
	if after.OriginalQuestion.Question != expectedQuestion || after.OriginalQuestion.Stem != expectedQuestion {
		t.Fatalf("迁移不得篡改原题问法: %+v", after.OriginalQuestion)
	}
	if after.OriginalQuestion.PageNo != 3 || !strings.Contains(after.OriginalQuestion.SourceLocator, "第 3 页") {
		t.Fatalf("原题页码或出处未按修订资料保留: %+v", after.OriginalQuestion)
	}
	if after.OriginalQuestion.Answer != "" {
		t.Fatalf("资料未给出答案时不得保留模型编造答案: %+v", after.OriginalQuestion)
	}
	if after.Status != memory.TargetNeedsReconfirm || after.SemanticVersion != 2 {
		t.Fatalf("条件变化的目标应升级版本并要求再确认: %+v", after)
	}
	if len(result.ChangedTargetIDs) != 1 || result.ChangedTargetIDs[0] != oldTarget.ID {
		t.Fatalf("迁移未复用原目标 ID: %+v", result.ChangedTargetIDs)
	}
}
