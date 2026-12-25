package main

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
)

// rc2SaveScreenshot 仅在显式给出证据目录时保存 MyGo 离屏截图，普通回归不落盘。
func rc2SaveScreenshot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("APORIS_RC2_UI_SCREENSHOT_DIR"))
	if dir == "" {
		return
	}
	img := tt.Image()
	if img == nil {
		t.Fatalf("保存截图 %s 失败：离屏图像为空", name)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建截图目录失败: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("创建截图 %s 失败: %v", name, err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatalf("写入截图 %s 失败: %v", name, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("关闭截图 %s 失败: %v", name, err)
	}
}

// rc2QuestionInputBounds 按可访问性树定位多行提问输入框，不绑定具体演示占位文案。
func rc2QuestionInputBounds(t *testing.T, tt *ui.Tester) ui.Rect {
	t.Helper()
	for _, a := range tt.AccessAll() {
		if a.Role != ui.RoleTextField || !a.Multiline || a.Bounds.W <= 0 || a.Bounds.H <= 0 {
			continue
		}
		if strings.Contains(a.Placeholder, "问老师") || strings.Contains(a.Placeholder, "本地演示") || a.Focused {
			return a.Bounds
		}
	}
	t.Fatalf("未找到提问输入框；当前文本样例=%s", sampleHeadlessTexts(tt.Texts()))
	return ui.Rect{}
}

// rc2ClickComposerPlus 点击输入坞的加号按钮，避免误点侧栏同名「+」导入按钮。
func rc2ClickComposerPlus(t *testing.T, tt *ui.Tester) {
	t.Helper()
	var target ui.AccessInfo
	found := false
	for _, a := range tt.AccessAll() {
		if a.Role != ui.RoleButton || a.Name != "+" || a.Bounds.W <= 0 || a.Bounds.H <= 0 {
			continue
		}
		if strings.Contains(a.Description, "实验样例") || strings.Contains(a.Description, "Wine") {
			target, found = a, true
			break
		}
		if !found || a.Bounds.Y > target.Bounds.Y {
			target, found = a, true
		}
	}
	if !found {
		t.Fatalf("未找到输入坞加号按钮；当前文本样例=%s", sampleHeadlessTexts(tt.Texts()))
	}
	tt.ClickAt(target.Bounds.X+target.Bounds.W/2, target.Bounds.Y+target.Bounds.H/2)
	tt.Frame()
}

func rc2AssertVisible(t *testing.T, tt *ui.Tester, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !headlessVisibleContains(tt, want) {
			t.Fatalf("缺少可见文案 %q；当前文本样例=%s", want, sampleHeadlessTexts(tt.Texts()))
		}
	}
}

func TestRC2UIDemoFirstScreenIdentityAndRoutes(t *testing.T) {
	for _, dark := range []bool{true, false} {
		theme := "dark"
		if !dark {
			theme = "light"
		}
		t.Run(theme, func(t *testing.T) {
			st, _ := newHeadlessState(t)
			st.Cfg.DarkMode = dark
			tt := ui.NewTesterWith(st.view, 1440, 880, ui.TesterOptions{Dark: dark})
			tt.Frame()
			rc2AssertVisible(t, tt,
				"本地演示",
				"当前未连接授课模型",
				"当前为离线演示模式，对话回复均为固定示例，外部搜索已停用。",
				"连接授课模型",
				"跳过，继续体验",
			)
			rc2SaveScreenshot(t, tt, "rc2-ui-empty-"+theme+".png")

			if err := tt.Click("连接授课模型"); err != nil {
				t.Fatalf("点击连接授课模型失败: %v", err)
			}
			tt.Frame()
			if st.ActiveTab != TabSettings {
				t.Fatalf("连接授课模型后未进入设置页: tab=%q", st.ActiveTab)
			}
			rc2AssertVisible(t, tt, "联网查证（防幻觉）", "允许联网查证")

			st.switchTab(TabWorkbench)
			tt.Frame()
			if err := tt.Click("跳过，继续体验"); err != nil {
				t.Fatalf("点击跳过失败: %v", err)
			}
			tt.Frame()
			if !st.isDemoNoticeDismissed() {
				t.Fatal("点击跳过后未记录已跳过提示")
			}
			if headlessVisibleContains(tt, "当前未连接授课模型") {
				t.Fatalf("跳过后首屏说明仍显示；文本样例=%s", sampleHeadlessTexts(tt.Texts()))
			}
			rc2AssertVisible(t, tt, "本地演示", "连接授课模型")

			st.LoadSampleMaterialAsync()
			settle(st)
			tt.Frame()
			if !st.studying() {
				t.Fatalf("打开资料后未进入学习状态: %s", st.ErrorBanner)
			}
			rc2AssertVisible(t, tt, "本地演示")
			if headlessVisibleContains(tt, "当前为本地演示模式，以下回复为固定示例，外部搜索已停用。") {
				t.Fatalf("跳过后打开资料仍出现演示横幅；文本样例=%s", sampleHeadlessTexts(tt.Texts()))
			}
		})
	}
}

func TestRC2UIPlusMenuWineDraftEditableAndDoesNotOverwrite(t *testing.T) {
	for _, dark := range []bool{true, false} {
		theme := "dark"
		if !dark {
			theme = "light"
		}
		t.Run(theme, func(t *testing.T) {
			st, _ := newHeadlessState(t)
			st.Cfg.DarkMode = dark
			st.LoadSampleMaterialAsync()
			settle(st)
			if !st.studying() {
				t.Fatalf("缺少学习目标: %s", st.ErrorBanner)
			}
			tt := ui.NewTesterWith(st.view, 1100, 700, ui.TesterOptions{Dark: dark})
			tt.Frame()
			beforeMessages := len(st.Messages)

			rc2ClickComposerPlus(t, tt)
			rc2AssertVisible(t, tt,
				"导入本地文件", "粘贴截图", "Wine 分类对比", "试几行代码",
				"本地实验点选后仅填入可编辑草稿，不会自动发送",
			)
			if !st.isPlusMenuOpen() {
				t.Fatalf("点击输入坞加号后菜单未展开；文本样例=%s", sampleHeadlessTexts(tt.Texts()))
			}
			rc2SaveScreenshot(t, tt, "rc2-ui-plus-"+theme+".png")

			if err := tt.Click("Wine 分类对比"); err != nil {
				t.Fatalf("点击 Wine 样例失败: %v", err)
			}
			tt.Frame()
			draft := st.FreeAskQuestion
			for _, want := range []string{"Wine", "k=4", "随机种子 42"} {
				if !strings.Contains(draft, want) {
					t.Fatalf("Wine 草稿缺少 %q: %q", want, draft)
				}
			}
			if len(st.Messages) != beforeMessages || st.ActiveActivity != nil {
				t.Fatalf("点选 Wine 后误发送: messages=%d->%d activity=%v", beforeMessages, len(st.Messages), st.ActiveActivity != nil)
			}
			if st.isPlusMenuOpen() {
				t.Fatal("点选 Wine 后加号菜单未收起")
			}

			rect := rc2QuestionInputBounds(t, tt)
			if rect.X+rect.W > 1100 || rect.Y+rect.H > 700 {
				t.Fatalf("提问输入框超出 1100x700: %v", rect)
			}
			tt.ClickAt(rect.X+rect.W-14, rect.Y+rect.H-14)
			tt.Type("（可编辑）")
			tt.Frame()
			if st.FreeAskQuestion == draft || !strings.Contains(st.FreeAskQuestion, "（可编辑）") || !strings.Contains(st.FreeAskQuestion, "Wine") {
				t.Fatalf("Wine 草稿不可编辑: before=%q after=%q", draft, st.FreeAskQuestion)
			}
			if len(st.Messages) != beforeMessages {
				t.Fatal("编辑草稿时误发送消息")
			}

			existing := "已有草稿：保留我的问题"
			st.FreeAskQuestion = existing
			tt.Frame()
			rc2ClickComposerPlus(t, tt)
			rc2AssertVisible(t, tt, "输入框已有草稿，为避免覆盖请先发送或清空后再填入实验样例。")
			wine, ok := tt.AccessByRole(ui.RoleButton, "Wine 分类对比")
			if !ok {
				t.Fatal("未找到 Wine 分类对比按钮")
			}
			if !wine.Disabled {
				t.Fatal("已有草稿时 Wine 样例按钮未禁用")
			}
			tt.ClickAt(wine.Bounds.X+wine.Bounds.W/2, wine.Bounds.Y+wine.Bounds.H/2)
			tt.Frame()
			if st.FreeAskQuestion != existing || len(st.Messages) != beforeMessages {
				t.Fatalf("已有草稿被覆盖或误发送: draft=%q messages=%d", st.FreeAskQuestion, len(st.Messages))
			}
		})
	}
}

func TestRC2UIWineExperimentSummaryAndRefusal(t *testing.T) {
	for _, dark := range []bool{true, false} {
		theme := "dark"
		if !dark {
			theme = "light"
		}
		t.Run(theme, func(t *testing.T) {
			st, _ := newHeadlessState(t)
			st.Cfg.DarkMode = dark
			st.LoadSampleMaterialAsync()
			settle(st)
			if !st.studying() {
				t.Fatalf("缺少学习目标: %s", st.ErrorBanner)
			}
			tt := ui.NewTesterWith(st.view, 1100, 700, ui.TesterOptions{Dark: dark})
			tt.Frame()
			rc2ClickComposerPlus(t, tt)
			if err := tt.Click("Wine 分类对比"); err != nil {
				t.Fatalf("点击 Wine 样例失败: %v", err)
			}
			tt.Frame()
			beforeMessages := len(st.Messages)
			if err := tt.Click("发送 ↑"); err != nil {
				t.Fatalf("发送 Wine 草稿失败: %v", err)
			}
			settle(st)
			tt.Frame()
			if st.ErrorBanner != "" {
				t.Fatalf("Wine 实验失败: %s", st.ErrorBanner)
			}
			if len(st.Messages) != beforeMessages+2 {
				t.Fatalf("Wine 提问未产生一轮对话: %d -> %d", beforeMessages, len(st.Messages))
			}
			msg := lastMessage(st)
			if msg.Study == nil || strings.TrimSpace(msg.Study.Experiment) == "" {
				t.Fatalf("回复缺少实际实验记录: %+v", msg.Study)
			}
			sum := parseExperimentSummary(msg.Study.Experiment)
			if !sum.ran || sum.skipped {
				t.Fatalf("实际 Wine 输出未被识别为已运行: %+v raw=%s", sum, msg.Study.Experiment)
			}
			if sum.kValue != "k=4" || sum.seedValue != "42" {
				t.Fatalf("Wine 摘要缺少参数或种子: k=%q seed=%q", sum.kValue, sum.seedValue)
			}
			if !strings.Contains(sum.splitValue, "70%/30%") || !strings.Contains(sum.splitValue, "124") || !strings.Contains(sum.splitValue, "54") {
				t.Fatalf("Wine 摘要划分不完整: %q", sum.splitValue)
			}
			rc2AssertVisible(t, tt,
				"已本地运行",
				"参数 k=4",
				"种子 42",
				"划分 "+sum.splitValue,
			)
			rc2SaveScreenshot(t, tt, "rc2-ui-wine-result-"+theme+".png")
		})
	}

	// End-to-end refusal card via submitChat + reopen + isolation from prior successful Wine run.
	st, dir := newHeadlessState(t)
	st.LoadSampleMaterialAsync()
	settle(st)
	if !st.studying() {
		t.Fatalf("缺少学习目标: %s", st.ErrorBanner)
	}
	st.FreeAskQuestion = "运行 Wine 数据集的 KNN 标准化对比实验，k=5，随机种子 7。"
	st.submitChat(false)
	settle(st)
	if !parseExperimentSummary(lastMessage(st).Study.Experiment).ran {
		t.Fatalf("前置成功 Wine 未运行: %+v", lastMessage(st).Study)
	}

	tt := ui.NewTesterWith(st.view, 1100, 700, ui.TesterOptions{Dark: true})
	for _, tc := range []struct {
		q          string
		wantReason string
	}{
		{"运行 Wine 的 KNN 标准化对比实验，k=31。", "k=31"},
		{"运行 Wine 的 KNN 标准化对比实验，测试集占 20%。", "20%"},
	} {
		st.FreeAskQuestion = tc.q
		st.submitChat(false)
		settle(st)
		if st.ErrorBanner != "" {
			t.Fatalf("拒跑提问 %q 报错: %s", tc.q, st.ErrorBanner)
		}
		msg := lastMessage(st)
		if msg.Study == nil || strings.TrimSpace(msg.Study.Experiment) == "" {
			t.Fatalf("拒跑提问 %q 未保存 Experiment 字段", tc.q)
		}
		refusal := parseExperimentSummary(msg.Study.Experiment)
		if !refusal.skipped || refusal.ran {
			t.Fatalf("拒跑输出未被识别为未运行: %+v raw=%s", refusal, msg.Study.Experiment)
		}
		if !strings.Contains(refusal.skipReason, tc.wantReason) {
			t.Fatalf("拒跑摘要缺少原因 %q: %q", tc.wantReason, refusal.skipReason)
		}
		if refusal.kValue != "" || refusal.seedValue != "" || refusal.splitValue != "" {
			t.Fatalf("拒跑摘要不应猜测参数: %+v", refusal)
		}
		wbChatScroll.Y = wbChatScroll.MaxY
		tt.Frame()
		tt.Frame()
		rc2AssertVisible(t, tt, "实验未运行", "未运行原因：", tc.wantReason)
	}

	// Reopen from disk and confirm the refused card persists intact.
	sid := st.ActiveSession.ID
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	resetDesktopUIState(t)
	reopened, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("reopen NewAppState: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	settle(reopened)
	if reopened.ActiveSession == nil || reopened.ActiveSession.ID != sid {
		t.Fatalf("重开后会话变化: got=%v want=%s", reopened.ActiveSession, sid)
	}
	restored := lastMessage(reopened)
	if restored.Study == nil || !parseExperimentSummary(restored.Study.Experiment).skipped {
		t.Fatalf("重开后未保留实验未运行记录: %+v", restored.Study)
	}
	ttReopen := ui.NewTesterWith(reopened.view, 1100, 700, ui.TesterOptions{Dark: true})
	wbChatScroll.Y = wbChatScroll.MaxY
	ttReopen.Frame()
	ttReopen.Frame()
	rc2AssertVisible(t, ttReopen, "实验未运行", "未运行原因：")

	// Failed experiment records must not overwrite or block reusing the prior
	// successful Wine parameters (seed 7).
	reopened.FreeAskQuestion = "其他条件不变，把 k 改成 3 再跑一次。"
	reopened.submitChat(false)
	settle(reopened)
	after := parseExperimentSummary(lastMessage(reopened).Study.Experiment)
	if !after.ran || after.kValue != "k=3" || after.seedValue != "7" {
		t.Fatalf("拒跑记录污染了先前成功实验参数继承: %+v raw=%q", after, lastMessage(reopened).Study.Experiment)
	}

	// Direct parser check on pedagogy output remains covered too.
	refusalQuestion := "帮我运行 Wine 数据集的 KNN 标准化准确率对比实验，k=31。"
	raw := pedagogy.WineExperimentSelected(refusalQuestion, "")
	if !strings.HasPrefix(raw, "未运行") {
		t.Fatalf("超出范围的 k 未拒绝运行: %q", raw)
	}
}

func TestRC3GenericWordsDoNotHijackOtherCoursesOrCalculator(t *testing.T) {
	// 1. Unrelated English course must never route generic time words to Wine.
	eng, _ := newHeadlessState(t)
	importCourseTestMaterial(t, eng, "英语语法.md", "# 一般过去时\n\n一般过去时描述过去发生的事。例句 I visited my friend yesterday.")
	for _, q := range []string{
		"给我举个一般过去时的例子。",
		"上次的例子我没听懂，换个比喻。",
		"上次的内容我有点忘了，能帮我回顾一下吗？",
	} {
		eng.FreeAskQuestion = q
		eng.submitChat(false)
		settle(eng)
		if eng.ErrorBanner != "" {
			t.Fatalf("英语课提问 %q 报错: %s", q, eng.ErrorBanner)
		}
		body := lastMessage(eng).Body
		if strings.Contains(body, "Wine") || strings.Contains(body, "实验记录") {
			t.Fatalf("英语课提问 %q 误串入 Wine: %q", q, body)
		}
	}

	// 2. With and without prior Wine runs, generic wording must not hijack
	// local calculator or ordinary review, while explicit seed change inherits Wine.
	for _, priorWine := range []bool{false, true} {
		st, _ := newHeadlessState(t)
		st.LoadSampleMaterialAsync()
		settle(st)
		if priorWine {
			st.FreeAskQuestion = "运行 Wine 的 KNN 标准化实验，k=5，随机种子 7。"
			st.submitChat(false)
			settle(st)
			if !parseExperimentSummary(lastMessage(st).Study.Experiment).ran {
				t.Fatalf("前置 Wine 未运行")
			}
		}
		for _, q := range []string{
			"其他条件不变，帮我验算 (18+24)/7",
			"同样条件，帮我验算 (1,2) 和 (4,6) 的欧氏距离",
			"上次的例子我没听懂，换个比喻。",
			"上次的内容我有点忘了，能帮我回顾一下吗？",
		} {
			st.FreeAskQuestion = q
			st.submitChat(false)
			settle(st)
			msg := lastMessage(st)
			sum := parseExperimentSummary(msg.Study.Experiment)
			if sum.ran || strings.Contains(msg.Body, "UCI Wine") {
				t.Fatalf("priorWine=%v 提问 %q 误触 Wine: body=%q exp=%q", priorWine, q, msg.Body, msg.Study.Experiment)
			}
		}
		if priorWine {
			st.FreeAskQuestion = "其他条件不变，把随机种子改成 19 再跑一次。"
			st.submitChat(false)
			settle(st)
			sum := parseExperimentSummary(lastMessage(st).Study.Experiment)
			if !sum.ran || sum.seedValue != "19" || sum.kValue != "k=5" {
				t.Fatalf("显式改种子续跑失败: %+v body=%q", sum, lastMessage(st).Body)
			}
		}
	}
}

func TestRC3PDFFrontMatterFilteredFromDefaultTargetsAndProgress(t *testing.T) {
	st, _ := newHeadlessState(t)
	src, err := st.harness.Store().SaveSource(memory.Source{
		Title: "机器学习（二）", Subject: "人工智能", SourceType: ingest.TypePDF,
	})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	if err := st.harness.Store().SaveChunks(src.ID, []memory.Chunk{
		{Seq: 1, PageNo: 1, Heading: "第 1 页", Content: "Artificial Intelligence\n人工智能导论", StartLine: 1, EndLine: 2},
		{Seq: 2, PageNo: 2, Heading: "第 2 页", Content: "目录\n1. 有监督学习\n2. KNN 分类", StartLine: 1, EndLine: 3},
		{Seq: 3, PageNo: 3, Heading: "第 3 页", Content: "KNN 分类算法\n按距离选出最近的 K 个邻居并投票。", StartLine: 1, EndLine: 2},
	}); err != nil {
		t.Fatalf("SaveChunks: %v", err)
	}
	chunks, err := st.harness.Store().ListChunks(src.ID)
	if err != nil {
		t.Fatalf("ListChunks: %v", err)
	}
	titles := []string{"Artificial Intelligence", "目录", "KNN 分类算法"}
	for i, ch := range chunks {
		kp, err := st.harness.Store().SaveKnowledgePoint(memory.KnowledgePoint{
			SourceID: src.ID, ChunkID: ch.ID, Title: titles[i], SourceLocator: ch.Heading, Enabled: true,
		})
		if err != nil {
			t.Fatalf("SaveKnowledgePoint: %v", err)
		}
		if _, err := st.harness.Store().SaveLearningTarget(memory.LearningTarget{
			SourceID: src.ID, KPID: kp.ID, ChunkID: ch.ID, Title: titles[i],
			SourceLocator: ch.Heading, Status: memory.TargetActive,
		}); err != nil {
			t.Fatalf("SaveLearningTarget: %v", err)
		}
	}
	st.RefreshAll()
	settle(st)

	mastered, _, _, total := st.KPProgress()
	if mastered != 0 || total != 1 {
		t.Fatalf("KPProgress 应排除封面与目录页: got %d/%d, want 0/1", mastered, total)
	}
	if sel, ok := st.wbSelectedTarget(); !ok || sel.Title != "KNN 分类算法" {
		t.Fatalf("默认选中目标应跳过封面与目录: %+v", sel)
	}

	tt := ui.NewTesterWith(st.view, 1440, 880, ui.TesterOptions{Dark: true})
	tt.Frame()
	tt.Frame()
	rc2AssertVisible(t, tt, "KNN 分类算法", "掌握 0/1")
	if headlessVisibleContains(tt, "Artificial Intelligence") || headlessVisibleContains(tt, "02 目录") || headlessVisibleContains(tt, "掌握 0/3") {
		t.Fatalf("默认左栏不应展示封面/目录或 0/3 计数；文本样例=%s", sampleHeadlessTexts(tt.Texts()))
	}
	if err := tt.Click("全部页与原题"); err != nil {
		t.Fatalf("点击全部页与原题失败: %v", err)
	}
	tt.Frame()
	rc2AssertVisible(t, tt, "Artificial Intelligence", "目录")
}
