package main

import (
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/knowledge"
	"github.com/xiaomai1011/Aporis/core/memory"
)

func TestBuildStudyGuideUsesRealMaterialTopicsAndPages(t *testing.T) {
	chunks := []memory.Chunk{
		{ID: "c5", Seq: 5, PageNo: 5, Heading: "第 5 页", Content: "红酒分类任务：Wine 数据集，13 项特征，分成 3 类。"},
		{ID: "c7", Seq: 7, PageNo: 7, Heading: "第 7 页", Content: "为什么图是二维平面？13 个特征 = 13 维空间。"},
		{ID: "c10", Seq: 10, PageNo: 10, Heading: "第 10 页", Content: "PCA 的本质：用更少的轴保留更多的信息。"},
		{ID: "c11", Seq: 11, PageNo: 11, Heading: "第 11 页", Content: "KNN 分类流程：计算距离，选出最近的 K 个邻居并投票。"},
		{ID: "c12", Seq: 12, PageNo: 12, Heading: "第 12 页", Content: "KNN 分类的基础流程：加载数据、划分、训练与评估。"},
	}
	kps := []memory.KnowledgePoint{
		{ID: "k5", ChunkID: "c5", Title: "Wine 红酒数据集与分类任务", Summary: "Wine 是内置数据集，包含 13 项特征。"},
	}
	targets := []memory.LearningTarget{
		{ID: "t5", KPID: "k5", ChunkID: "c5", Title: "Wine 红酒数据集与分类任务", ActionGoal: "Wine 是内置数据集，包含 178 杯酒的 13 项特征，分成 3 类。", Status: memory.TargetActive},
		{ID: "t7", ChunkID: "c7", Title: "高维特征的可视化与维度限制", ActionGoal: "13 个特征构成 13 维空间，二维图只能展示其中 2 个特征。", Status: memory.TargetActive},
		{ID: "t10", ChunkID: "c10", Title: "PCA 降维可视化的本质", ActionGoal: "PCA 用更少的轴保留更多信息，把高维特征投影到二维平面。", Status: memory.TargetActive},
		{ID: "t11", ChunkID: "c11", Title: "KNN 分类算法原理与流程", ActionGoal: "KNN 通过计算距离并选出最近的 K 个邻居投票决定类别。", Status: memory.TargetActive},
		{ID: "t12", ChunkID: "c12", Title: "KNN 分类的基础流程", ActionGoal: "导入库、加载数据、划分训练集与测试集、训练并评估。", Status: memory.TargetActive},
		// Must not appear as guide topics.
		{ID: "q7", ChunkID: "c7", Title: "资料原题：为什么图是二维平面？", OriginTag: memory.OriginTagSourceQuestion, OriginalQuestion: &memory.OriginalQuestionRef{Question: "为什么图是二维平面？"}, Status: memory.TargetActive},
		{ID: "cmd", ChunkID: "c5", Title: "/出题", ActionGoal: "生成一道练习题", Status: memory.TargetActive},
		{ID: "page1", ChunkID: "c5", Title: "第 1 页", ExpansionState: memory.ExpansionCoarse, Status: memory.TargetActive},
	}
	guide := buildStudyGuide(memory.Source{Title: "机器学习（二）", SourceType: ingest.TypePDF}, chunks, kps, targets, knowledge.LessonIntro{})
	for _, want := range []string{
		"Wine 红酒数据集与分类任务", "第 5 页", "PCA 降维可视化的本质",
		"KNN 分类算法原理与流程", "建议先看", "也可以直接看", "看课件",
	} {
		if !strings.Contains(guide.Body, want) {
			t.Fatalf("导览缺少 %q:\n%s", want, guide.Body)
		}
	}
	for _, bad := range []string{"资料原题", "为什么图是二维平面", "/出题", "生成一道练习题"} {
		if strings.Contains(guide.Body, bad) {
			t.Fatalf("导览不应包含命令或原题答案 %q:\n%s", bad, guide.Body)
		}
	}
	intro := knowledge.LessonIntro{Overview: "观察分类流程和可视化的关系。", StartTitle: "KNN 分类算法原理与流程", Reason: "从投票看分类。"}
	suggested := buildStudyGuide(memory.Source{}, chunks, kps, targets, intro)
	if suggested.StartTargetID != "t11" || suggested.StartPage != 11 || !strings.Contains(suggested.Body, intro.Reason) {
		t.Fatal(suggested)
	}
	if guide.StartTargetID != "t5" || guide.StartKPID != "k5" || guide.StartPage != 5 {
		t.Fatalf("起点应落在按原文顺序最早的命名主题: %+v", guide)
	}

	// A different material must not inherit any of the first material's topics.
	osChunks := []memory.Chunk{
		{ID: "o1", Seq: 1, PageNo: 1, Heading: "进程状态", Content: "进程在运行、就绪、阻塞三种状态之间切换。"},
		{ID: "o2", Seq: 2, PageNo: 2, Heading: "调度算法", Content: "时间片轮转让就绪进程轮流使用 CPU。"},
	}
	osTargets := []memory.LearningTarget{
		{ID: "os1", ChunkID: "o1", Title: "进程状态与切换", ActionGoal: "进程在运行、就绪、阻塞之间切换。", Status: memory.TargetActive},
		{ID: "os2", ChunkID: "o2", Title: "时间片轮转调度", ActionGoal: "就绪进程轮流使用 CPU。", Status: memory.TargetActive},
	}
	osGuide := buildStudyGuide(memory.Source{Title: "操作系统短讲义", SourceType: ingest.TypeText}, osChunks, nil, osTargets, knowledge.LessonIntro{})
	for _, want := range []string{"进程状态与切换", "时间片轮转调度", "第 1 页", "建议先看"} {
		if !strings.Contains(osGuide.Body, want) {
			t.Fatalf("短讲义导览缺少 %q:\n%s", want, osGuide.Body)
		}
	}
	for _, bad := range []string{"Wine", "KNN", "PCA"} {
		if strings.Contains(osGuide.Body, bad) {
			t.Fatalf("导览不应写死其他资料主题 %q:\n%s", bad, osGuide.Body)
		}
	}

	gap := buildStudyGuide(memory.Source{Title: "不可读样本"}, nil, nil, nil, knowledge.LessonIntro{})
	if !strings.Contains(gap.Body, "没有读到可用的正文") || !strings.Contains(gap.Body, "提问") {
		t.Fatalf("资料不足时应明确缺口:\n%s", gap.Body)
	}
}

func TestGuideTargetMatchesOnlyClearTopicIntent(t *testing.T) {
	st := &AppState{
		SelectedSourceID: "s1",
		Chunks: []memory.Chunk{
			{ID: "c10", PageNo: 10}, {ID: "c11", PageNo: 11},
			{ID: "c12", PageNo: 12}, {ID: "c16", PageNo: 16},
		},
		Targets: []memory.LearningTarget{
			{ID: "t-early", SourceID: "s1", ChunkID: "c10", Title: "高维特征的可视化与KNN距离"},
			{ID: "t-pca", SourceID: "s1", ChunkID: "c10", Title: "PCA 降维可视化的本质", ActionGoal: "主成分分析把高维特征投影到二维平面。", Status: memory.TargetActive},
			{ID: "t-knn", SourceID: "s1", ChunkID: "c11", Title: "KNN 分类算法原理与流程", ActionGoal: "KNN 计算距离并选出最近的 K 个邻居投票。", Status: memory.TargetActive},
			{ID: "t-knn-flow", SourceID: "s1", ChunkID: "c12", Title: "KNN 分类的基础流程", ActionGoal: "加载数据、划分训练集与测试集、训练并评估。", Status: memory.TargetActive},
			{ID: "t-knn-opt", SourceID: "s1", ChunkID: "c16", Title: "KNN 算法优化：标准化与 K 值调优", ActionGoal: "增加数据标准化预处理并尝试不同 K 值。", Status: memory.TargetActive},
			{ID: "t-question", SourceID: "s1", ChunkID: "c11", Title: "资料原题：为什么图是二维平面？", OriginTag: memory.OriginTagSourceQuestion, OriginalQuestion: &memory.OriginalQuestionRef{Question: "为什么图是二维平面？"}, Status: memory.TargetActive},
		},
	}
	cases := map[string]string{
		"今天只看 KNN，十分钟，别考我": "t-knn",
		"切到 PCA，看看降维图":     "t-pca",
		"回到 PCA":           "t-pca",
		"只看标准化和 K 值调优":     "t-knn-opt",
		"那 13 维到底指什么？":     "",
		"为什么算距离前要标准化？":     "",
		"这题怎么理解，先别出题":      "",
		"别考我":              "",
		"只看不存在的量子纠缠":       "",
	}
	for q, want := range cases {
		if got := st.guideTarget(q); got != want {
			t.Fatalf("guideTarget(%q)=%q，期望 %q", q, got, want)
		}
	}

	// Different material, same generic matcher: no hardcoded subject names.
	st2 := &AppState{
		SelectedSourceID: "s2",
		Chunks:           []memory.Chunk{{ID: "o1", PageNo: 1}},
		Targets: []memory.LearningTarget{
			{ID: "os-state", SourceID: "s2", ChunkID: "o1", Title: "进程状态与切换", ActionGoal: "进程在运行、就绪、阻塞之间切换。", Status: memory.TargetActive},
		},
	}
	if got := st2.guideTarget("只看进程状态"); got != "os-state" {
		t.Fatalf("应匹配本资料目标: %q", got)
	}
	if got := st2.guideTarget("只看 KNN"); got != "" {
		t.Fatalf("不应猜测本资料没有的主题: %q", got)
	}
}

func TestFinishImportGuideMessageKeepsWarningsAndSession(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()
	src, err := st.harness.Store().SaveSource(memory.Source{Title: "告警资料", SourceType: ingest.TypeText, Subject: "测试"})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	outcome := engine.ImportOutcome{
		Ingest:     &ingest.Result{Source: src, Warnings: []string{"警告一"}},
		Extraction: &knowledge.ExtractionResult{Source: src, Warnings: []string{"警告二"}},
	}
	st.finishImportInWorker(st.harness, outcome, nil)
	settle(st)
	if st.ErrorBanner != "" {
		t.Fatalf("导入完成不应报错: %s", st.ErrorBanner)
	}
	msg := lastMessage(st)
	if msg.Badge != "课程导览" || msg.Title != "资料已导入" || !strings.Contains(msg.Body, "警告一") || !strings.Contains(msg.Body, "警告二") {
		t.Fatalf("导入导览消息不符: %+v", msg)
	}
	if !strings.Contains(msg.Body, "没有读到可用的正文") {
		t.Fatalf("无正文时应明确导览缺口: %s", msg.Body)
	}
	if msg.Study != nil {
		t.Fatal("导览不应写入学习历史")
	}
	sessionID := st.ActiveSession.ID
	sessions, err := st.harness.ListSessions("")
	if err != nil || len(sessions) != 1 {
		t.Fatalf("导入应只创建一个学习会话: %v %+v", err, sessions)
	}
	// Re-importing the same source must reuse the session rather than create another.
	st.finishImportInWorker(st.harness, outcome, nil)
	settle(st)
	sessions, err = st.harness.ListSessions("")
	if err != nil || len(sessions) != 1 || st.ActiveSession.ID != sessionID {
		t.Fatalf("重复导入不应创建重复会话: %v %+v", err, sessions)
	}
}

func TestUnstartedGuideVersionAndHistory(t *testing.T) {
	s, _ := newHeadlessState(t)
	for i := 0; i < 2; i++ {
		s.importBytesAsync("guide.md", []byte(tutorDesktopMaterial), "import")
		settle(s)
		if s.ErrorBanner != "" || len(s.Messages) != 1 || !s.Messages[0].SkipHistory {
			t.Fatal(s.ErrorBanner, s.Messages)
		}
	}
	id := s.ActiveSession.ID
	events, err := s.harness.Store().ListEvents(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	var guides []memory.Event
	for _, event := range events {
		if event.EventType == studyGuideEvent {
			guides = append(guides, event)
		}
	}
	if len(guides) != 1 || len(s.restoreGuide(guides[0])) != 1 {
		t.Fatal("expected one restorable guide", len(guides))
	}
	for i := range s.Sources {
		if s.Sources[i].ID != s.SelectedSourceID {
			continue
		}
		hash := s.Sources[i].ContentHash
		s.Sources[i].ContentHash = "new material"
		if len(s.restoreGuide(guides[0])) != 0 {
			t.Fatal("guide leaked across versions")
		}
		s.Sources[i].ContentHash = hash
	}
	s.FreeAskQuestion = "怎么理解投票？"
	s.sendStudyQuestion()
	settle(s)
	msgs, _ := s.loadSessionMessagesFromStore(id)
	if len(msgs) != 2 || msgs[0].Study == nil || msgs[1].Study == nil {
		t.Fatal("conversation must supersede initial guide", msgs, s.ErrorBanner)
	}
}

func TestSparseOutlineFollowsPrintedHeadings(t *testing.T) {
	s := &AppState{SelectedSourceID: "lecture", Targets: []memory.LearningTarget{
		{ID: "a", SourceID: "lecture", ChunkID: "1", Title: "第 1 页"},
		{ID: "b", SourceID: "lecture", ChunkID: "2", Title: "第 2 页"},
	}, Chunks: []memory.Chunk{
		{ID: "1", PageNo: 1, Content: "调度策略\n调度概述\n后面会介绍 FIFO"},
		{ID: "2", PageNo: 2, Content: "调度策略\n\nFIFO 算法"},
	}}
	if got := s.guideTarget("只看 FIFO"); got != "b" {
		t.Fatal("wrong target", got)
	}
	if got := s.guideTarget("FIFO 是什么？"); got != "" {
		t.Fatal("ordinary question changed pages")
	}
}
