package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/Aporis/core/memory"
)

// headlessWidth/headlessHeight 与真实窗口默认尺寸保持一致，确保 1440×880 无头渲染验证。
const (
	headlessWidth  = 1440
	headlessHeight = 880
)

// resetDesktopUIState 隔离并恢复所有包级 UI 状态，避免冒烟测试污染其他测试。
func resetDesktopUIState(t *testing.T) {
	t.Helper()
	oldCollapsedSources := collapsedSources
	oldSidebarCollapsed := sidebarCollapsed
	oldChatScroll := wbChatScroll
	oldChatFollowEnd := wbChatFollowEnd
	oldChatJumpBottom := wbChatJumpBottom
	oldChatLastMaxY := wbChatLastMaxY
	oldChatLastSig := wbChatLastSig
	oldChatSigReady := wbChatSigReady
	oldSplitPct := wbSplitPct
	oldRightOpen := wbRightOpen
	oldRightTab := wbRightTab
	oldComposerMode := wbComposerMode
	oldDarkTheme := wbDarkTheme
	oldLightTheme := wbLightTheme
	oldShowDebriefItems := wbShowDebriefItems
	oldFollowupNoteDraft := wbFollowupNoteDraft
	oldShowHypothesisInput := wbShowHypothesisInput
	oldAppealOpenItemID := wbAppealOpenItemID
	oldQRShowExamPlanner := qrShowExamPlanner

	collapsedSources = map[string]bool{}
	sidebarCollapsed = false
	wbResetChatScrollState()
	wbSplitPct = 54
	wbRightOpen = false
	wbRightTab = "source"
	wbComposerMode = "auto"
	wbDarkTheme = nil
	wbLightTheme = nil
	wbShowDebriefItems = false
	wbFollowupNoteDraft = ""
	wbShowHypothesisInput = false
	wbAppealOpenItemID = ""
	qrShowExamPlanner = false

	t.Cleanup(func() {
		collapsedSources = oldCollapsedSources
		sidebarCollapsed = oldSidebarCollapsed
		wbChatScroll = oldChatScroll
		wbChatFollowEnd = oldChatFollowEnd
		wbChatJumpBottom = oldChatJumpBottom
		wbChatLastMaxY = oldChatLastMaxY
		wbChatLastSig = oldChatLastSig
		wbChatSigReady = oldChatSigReady
		wbSplitPct = oldSplitPct
		wbRightOpen = oldRightOpen
		wbRightTab = oldRightTab
		wbComposerMode = oldComposerMode
		wbDarkTheme = oldDarkTheme
		wbLightTheme = oldLightTheme
		wbShowDebriefItems = oldShowDebriefItems
		wbFollowupNoteDraft = oldFollowupNoteDraft
		wbShowHypothesisInput = oldShowHypothesisInput
		wbAppealOpenItemID = oldAppealOpenItemID
		qrShowExamPlanner = oldQRShowExamPlanner
	})
}

// newHeadlessState 创建隔离的 Mock 模式 AppState（配置目录与凭据均在内存/临时目录）。
// 默认关闭联网查证，避免普通导入/短材料测试访问外网；需要搜索的用例应注入本地替身。
func newHeadlessState(t *testing.T) (*AppState, string) {
	t.Helper()
	resetDesktopUIState(t)
	dir := t.TempDir()
	cfg := DefaultAppConfig(dir)
	cfg.WebSearchEnabled = false
	cfg.WebSearchProvider = "off"
	if err := SaveAppConfig(dir, cfg); err != nil {
		t.Fatalf("SaveAppConfig: %v", err)
	}
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, dir
}

// newHeadlessTester 启动 1440×880 无头离屏测试器并渲染首帧。
func newHeadlessTester(t *testing.T, st *AppState, dark bool) *ui.Tester {
	t.Helper()
	tt := ui.NewTesterWith(st.view, headlessWidth, headlessHeight, ui.TesterOptions{Dark: dark})
	tt.Frame()
	return tt
}

func sampleHeadlessTexts(texts []string) string {
	if len(texts) == 0 {
		return "[]"
	}
	limit := len(texts)
	if limit > 12 {
		limit = 12
	}
	out := make([]string, 0, limit)
	for _, s := range texts[:limit] {
		if len(s) > 40 {
			s = s[:40] + "…"
		}
		out = append(out, s)
	}
	return "[" + strings.Join(out, " | ") + "]"
}

// assertHeadlessFrame 校验无头帧非空（有尺寸、有文本、像素非纯色）并包含期望文案。
func assertHeadlessFrame(t *testing.T, tt *ui.Tester, want ...string) {
	t.Helper()
	img := tt.Image()
	if img == nil {
		t.Fatal("无头渲染未产生图像")
	}
	if b := img.Bounds(); b.Dx() != headlessWidth || b.Dy() != headlessHeight {
		t.Fatalf("无头渲染尺寸 = %dx%d, want %dx%d", b.Dx(), b.Dy(), headlessWidth, headlessHeight)
	}
	texts := tt.Texts()
	if len(texts) == 0 {
		t.Fatal("无头渲染布局为空：没有任何文本节点")
	}
	pix := img.Pix
	if len(pix) < 8 {
		t.Fatal("无头渲染图像像素为空")
	}
	base := [4]byte{pix[0], pix[1], pix[2], pix[3]}
	varied := false
	for i := 4; i+3 < len(pix); i += 4 * 37 {
		if pix[i] != base[0] || pix[i+1] != base[1] || pix[i+2] != base[2] || pix[i+3] != base[3] {
			varied = true
			break
		}
	}
	if !varied {
		t.Fatal("无头渲染画面为单一颜色，疑似空布局")
	}
	for _, w := range want {
		if !tt.HasText(w) {
			t.Fatalf("无头渲染缺少文案 %q；当前文本样例=%s", w, sampleHeadlessTexts(texts))
		}
	}
}

func headlessVisibleContains(tt *ui.Tester, needle string) bool {
	if tt.HasText(needle) {
		return true
	}
	for _, access := range tt.AccessAll() {
		if strings.Contains(access.Name, needle) || strings.Contains(access.Value, needle) {
			return true
		}
	}
	return false
}

func assertHeadlessNoVisibleText(t *testing.T, tt *ui.Tester, forbidden ...string) {
	t.Helper()
	for _, text := range forbidden {
		if headlessVisibleContains(tt, text) {
			t.Fatalf("无头渲染不应出现文案 %q；当前文本样例=%s", text, sampleHeadlessTexts(tt.Texts()))
		}
	}
}

func findLastVerdictMessage(st *AppState) *ChatMessage {
	for i := len(st.Messages) - 1; i >= 0; i-- {
		if st.Messages[i].Role == "verdict" {
			return &st.Messages[i]
		}
	}
	return nil
}

// TestHeadlessAllTabsDarkAndLight 验证五大板块在深色与浅色模式下 1440×880 无头渲染均正常。
func TestHeadlessAllTabsDarkAndLight(t *testing.T) {
	st, _ := newHeadlessState(t)
	st.LoadSampleMaterialAsync()
	st.WaitIdle()

	tabs := []string{TabWorkbench, TabWeakness, TabQuickRef, TabPlugins, TabSettings}
	for _, dark := range []bool{true, false} {
		st.Cfg.DarkMode = dark
		tt := newHeadlessTester(t, st, dark)
		for _, tab := range tabs {
			st.ActiveTab = tab
			tt.Frame()
			want := []string{}
			if tab == TabSettings {
				want = []string{"联网查证（防幻觉）", "允许联网查证", "搜索 API Key（可选）"}
			}
			assertHeadlessFrame(t, tt, want...)
		}
	}
}

// TestHeadlessQuestionPartialRetryFlow 验证 1 对 1 出题 → 部分答对 → 补答模式 → 补答通过的全链路渲染。
func TestHeadlessQuestionPartialRetryFlow(t *testing.T) {
	st, _ := newHeadlessState(t)
	st.Cfg.DarkMode = true
	tt := newHeadlessTester(t, st, true)

	st.LoadSampleMaterialAsync()
	st.WaitIdle()
	tcpKP, ok := findKPByTitle(st, "TCP")
	if !ok {
		t.Fatalf("示例资料未抽取 TCP 考点: %+v", st.KnowledgePoints)
	}
	st.SelectKP(tcpKP.ID)
	st.AskQuestionAsync()
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("出题出错: %s", st.ErrorBanner)
	}
	tt.Frame()
	assertHeadlessFrame(t, tt, "考察题", "独立作答")

	// 首轮只答对第一点：应出现 ✅/❌ 且不暴露内部裁决术语。
	st.AnswerInput = "只答第一点：核心机制"
	st.SubmitAnswerAsync()
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("提交作答出错: %s", st.ErrorBanner)
	}
	verdict := findLastVerdictMessage(st)
	if verdict == nil {
		t.Fatal("首轮作答后未生成评分气泡")
	}
	if !strings.Contains(verdict.Body, "✅") || !strings.Contains(verdict.Body, "❌") {
		t.Fatalf("评分气泡应同时包含 ✅ 与 ❌: %s", verdict.Body)
	}
	for _, forbidden := range []string{"要点命中", "裁决：", "independent_mastery"} {
		if strings.Contains(verdict.Body, forbidden) {
			t.Fatalf("评分气泡不应包含内部术语 %q: %s", forbidden, verdict.Body)
		}
	}
	if !st.PendingRetry {
		t.Fatal("首轮部分答对应开启补答模式")
	}
	if len(st.RetryPassedSeqs) < 1 {
		t.Fatalf("首轮部分答对应保留已通过项，实际 %v", st.RetryPassedSeqs)
	}
	weaknessCount := len(st.Weaknesses)
	weaknessID := ""
	if weaknessCount > 0 {
		weaknessID = st.Weaknesses[0].ID
	}

	tt.Frame()
	assertHeadlessFrame(t, tt, "补答机会", "提交补答 ↑", "核心机制（已命中）")
	for _, forbidden := range []string{"要点命中", "裁决：", "independent_mastery"} {
		if tt.HasText(forbidden) {
			t.Fatalf("无头渲染不应出现内部术语 %q", forbidden)
		}
	}

	// 第 2 轮补答通过：关闭补答，盲区不重复插入，工作台正常渲染。
	st.AnswerInput = "确认双方收发能力正常，并同步初始序列号。"
	st.SubmitAnswerAsync()
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("补答出错: %s", st.ErrorBanner)
	}
	if st.PendingRetry {
		t.Fatal("补答通过后应关闭补答模式")
	}
	if len(st.Weaknesses) != weaknessCount {
		t.Fatalf("补答通过不应重复插入盲区: before=%d after=%d", weaknessCount, len(st.Weaknesses))
	}
	if weaknessCount > 0 && st.Weaknesses[0].ID != weaknessID {
		t.Fatalf("补答通过后盲区行被替换: before=%q after=%q", weaknessID, st.Weaknesses[0].ID)
	}
	retryVerdict := findLastVerdictMessage(st)
	if retryVerdict == nil {
		t.Fatal("补答后未生成评分气泡")
	}
	for _, forbidden := range []string{"裁决：", "independent_mastery", "要点命中"} {
		if strings.Contains(retryVerdict.Body, forbidden) {
			t.Fatalf("补答气泡不应包含内部术语 %q: %s", forbidden, retryVerdict.Body)
		}
	}
	tt.Frame()
	// 题目已结束，恢复学习入口，不再要求提交或补答。
	assertHeadlessFrame(t, tt, "笔记", "出题", "发送 ↑")
	assertHeadlessNoVisibleText(t, tt, "提交补答 ↑", "补答机会")
}

// TestHeadlessFreeAskLiberated 验证默认提问、无片段追问与代码块正常渲染。
func TestHeadlessFreeAskLiberated(t *testing.T) {
	st, _ := newHeadlessState(t)
	st.Cfg.DarkMode = false
	st.EnableWebSearch = true
	st.Cfg.WebSearchEnabled = true
	tt := newHeadlessTester(t, st, false)

	st.LoadSampleMaterialAsync()
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("载入示例出错: %s", st.ErrorBanner)
	}

	st.FreeAskExcerpt = ""
	tt.Frame()
	assertHeadlessFrame(t, tt, "发送 ↑", "出题")
	assertHeadlessNoVisibleText(t, tt, "联网核实：", "作答模式", "自由追问", "Harness 透视", "Rubric")
	st.SelectedTargetID = "" // 无可用目标时仍能提问
	for _, old := range []string{"追问片段", "引用片段："} {
		if tt.HasText(old) {
			t.Fatalf("无片段自由追问不应显示旧版常驻控件 %q", old)
		}
	}

	st.FreeAskQuestion = "请用 Go 代码解释 sync.Mutex"
	st.sendStudyQuestion()
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("自由追问出错: %s", st.ErrorBanner)
	}
	reply := &st.Messages[len(st.Messages)-1]
	if reply.Role != "tutor" || reply.Title != "自由追问" {
		t.Fatalf("自由追问回复消息不符: role=%q title=%q", reply.Role, reply.Title)
	}
	if !strings.Contains(reply.Body, "```go") {
		t.Fatalf("自由追问回复应包含 Go 代码块: %s", reply.Body)
	}
	tt.Frame()
	assertHeadlessFrame(t, tt, "理论要点", "代码示例")

	assertHeadlessNoVisibleText(t, tt, "联网核实：")
}

// TestHeadlessPerSourceSessionsAndSidebarCollapse 验证按资料隔离 Session、+新对话、历史切换与左栏折叠渲染。
func TestHeadlessPerSourceSessionsAndSidebarCollapse(t *testing.T) {
	st, _ := newHeadlessState(t)
	st.Cfg.DarkMode = true
	tt := newHeadlessTester(t, st, true)

	// 资料 A：导入示例并完成一轮考察题与作答，形成历史对话。
	st.LoadSampleMaterialAsync()
	st.WaitIdle()
	sourceA := st.SelectedSourceID
	if sourceA == "" || st.ActiveSession == nil {
		t.Fatalf("资料 A 导入状态不符: source=%q session=%+v", sourceA, st.ActiveSession)
	}
	sessionA := st.ActiveSession.ID
	tcpKP, ok := findKPByTitle(st, "TCP")
	if !ok {
		t.Fatalf("示例资料未抽取 TCP 考点: %+v", st.KnowledgePoints)
	}
	st.SelectKP(tcpKP.ID)
	st.AskQuestionAsync()
	st.WaitIdle()
	st.AnswerInput = "客户端发送 SYN，服务端回复 SYN+ACK，客户端再发送 ACK 确认。"
	st.SubmitAnswerAsync()
	st.WaitIdle()
	aCount := len(st.Messages)
	if aCount < 3 {
		t.Fatalf("资料 A 历史对话消息不足: %d", aCount)
	}
	aQuestion := ""
	for i := range st.Messages {
		m := &st.Messages[i]
		if m.Role == "tutor" && m.Title == "考察题" {
			aQuestion = m.Body
		}
	}
	if aQuestion == "" {
		t.Fatalf("资料 A 未记录考察题: %+v", st.Messages)
	}

	// 资料 B：通过 ImportFileAsync 导入临时 Go 文件，应有独立干净的会话。
	fileDir := t.TempDir()
	goFile := filepath.Join(fileDir, "mutex_demo.go")
	goSrc := `package demo

import "sync"

// Counter 演示 sync.Mutex 的加锁与解锁。
type Counter struct {
	mu    sync.Mutex
	value int
}

func (c *Counter) Inc() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.value++
}
`
	if err := os.WriteFile(goFile, []byte(goSrc), 0o644); err != nil {
		t.Fatalf("写入临时 Go 资料失败: %v", err)
	}
	st.ImportFileAsync(goFile)
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("导入资料 B 出错: %s", st.ErrorBanner)
	}
	sourceB := st.SelectedSourceID
	if sourceB == "" || sourceB == sourceA {
		t.Fatalf("资料 B 未正确选中: A=%q B=%q", sourceA, sourceB)
	}
	if st.ActiveSession == nil || st.ActiveSession.ID == sessionA {
		t.Fatalf("资料 B 应使用独立新会话: %+v", st.ActiveSession)
	}
	for i := range st.Messages {
		m := &st.Messages[i]
		if strings.Contains(m.Body, aQuestion) {
			t.Fatalf("资料 B 对话串入资料 A 的历史: %+v", m)
		}
	}

	// 切回资料 A：恢复 A 的历史对话。
	st.SelectSource(sourceA)
	if st.ActiveSession == nil || st.ActiveSession.ID != sessionA {
		t.Fatalf("切回资料 A 未恢复原会话: %+v", st.ActiveSession)
	}
	if len(st.Messages) != aCount {
		t.Fatalf("切回资料 A 消息数 = %d, want %d", len(st.Messages), aCount)
	}
	tt.Frame()
	assertHeadlessFrame(t, tt, "考察题")

	// +新：为资料 A 开启新会话，清空主画布且左栏出现会话切换条。
	st.StartNewSourceSession(sourceA)
	if st.ErrorBanner != "" {
		t.Fatalf("StartNewSourceSession 出错: %s", st.ErrorBanner)
	}
	if len(st.Messages) != 0 {
		t.Fatalf("新会话主画布未清空: messages=%d", len(st.Messages))
	}
	if len(st.SourceSessions) < 2 {
		t.Fatalf("新会话后 SourceSessions 数量不足: %+v", st.SourceSessions)
	}
	tt.Frame()
	assertHeadlessFrame(t, tt, "已开启新对话")

	// 切回第 1 条历史会话：恢复原对话。
	oldID := sessionA
	st.SelectSession(oldID)
	if st.ErrorBanner != "" {
		t.Fatalf("SelectSession 出错: %s", st.ErrorBanner)
	}
	if st.ActiveSession == nil || st.ActiveSession.ID != oldID {
		t.Fatalf("SelectSession 未切换回历史会话: %+v", st.ActiveSession)
	}
	if len(st.Messages) != aCount {
		t.Fatalf("SelectSession 恢复消息数 = %d, want %d", len(st.Messages), aCount)
	}
	tt.Frame()
	assertHeadlessFrame(t, tt, "考察题", "▾")

	// 左栏折叠资料 A：箭头由 ▾ 变为 ▸，渲染不崩溃。
	collapsedSources[sourceA] = true
	tt.Frame()
	assertHeadlessFrame(t, tt, "▸", "+新")
	if tt.HasText("▾") {
		t.Fatal("资料折叠后左栏不应再显示展开箭头 ▾")
	}
}

// TestHeadlessCrossRestartSQLiteRecovery 验证关闭后在同一配置目录重启可从 SQLite 还原历史并正常渲染首帧。
func TestHeadlessCrossRestartSQLiteRecovery(t *testing.T) {
	st, dir := newHeadlessState(t)
	st.Cfg.DarkMode = true

	st.LoadSampleMaterialAsync()
	st.WaitIdle()
	sourceA := st.SelectedSourceID
	if sourceA == "" {
		t.Fatal("重启前未选中资料 A")
	}
	tcpKP, ok := findKPByTitle(st, "TCP")
	if !ok {
		t.Fatalf("示例资料未抽取 TCP 考点: %+v", st.KnowledgePoints)
	}
	st.SelectKP(tcpKP.ID)
	st.AskQuestionAsync()
	st.WaitIdle()
	st.AnswerInput = "客户端发送 SYN，服务端回复 SYN+ACK，客户端再发送 ACK 确认。"
	st.SubmitAnswerAsync()
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("重启前作答出错: %s", st.ErrorBanner)
	}
	before := len(st.Messages)
	if before == 0 {
		t.Fatal("重启前对话消息为空")
	}
	if err := st.Close(); err != nil {
		t.Fatalf("关闭第一个 AppState 失败: %v", err)
	}

	st2, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState(restart): %v", err)
	}
	t.Cleanup(func() { _ = st2.Close() })
	st2.SelectSource(sourceA)
	if st2.ErrorBanner != "" {
		t.Fatalf("重启后选择资料 A 出错: %s", st2.ErrorBanner)
	}
	if len(st2.Messages) == 0 {
		t.Fatal("重启后未从 SQLite events 还原历史对话")
	}
	tt := newHeadlessTester(t, st2, true)
	assertHeadlessFrame(t, tt, "考察题", "评分结果")
}

func expandHeadlessSampleTargets(t *testing.T, st *AppState) {
	t.Helper()
	seen := map[string]bool{}
	chapters := make([]string, 0, len(st.Targets))
	for _, target := range st.Targets {
		chapter := strings.TrimSpace(target.Chapter)
		if chapter == "" || seen[chapter] {
			continue
		}
		seen[chapter] = true
		chapters = append(chapters, chapter)
	}
	for _, chapter := range chapters {
		st.ExpandChapterTargetsAsync(st.SelectedSourceID, chapter)
		st.WaitIdle()
		if st.ErrorBanner != "" {
			t.Fatalf("展开示例资料章节 %q 失败: %s", chapter, st.ErrorBanner)
		}
	}
	if len(st.Targets) == 0 {
		t.Fatal("展开示例资料后没有可用学习目标")
	}
}

func newHeadlessExamState(t *testing.T, closedBook bool) *AppState {
	t.Helper()
	st, _ := newHeadlessState(t)
	st.LoadSampleMaterialAsync()
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("载入示例资料失败: %s", st.ErrorBanner)
	}
	expandHeadlessSampleTargets(t, st)
	st.SelectTarget(st.Targets[0].ID)
	st.ExamSelectedTargetIDs = map[string]bool{}
	st.ToggleExamTargetSelection(st.Targets[0].ID)
	st.ExamNaturalInput = ""
	if closedBook {
		st.ExamHelpPolicyInput = memory.HelpNoHelpDuringExam
	} else {
		st.ExamHelpPolicyInput = memory.HelpWarnBefore
	}
	st.PlanExamFromQuickRefAsync()
	st.WaitIdle()
	if st.ErrorBanner != "" || st.PendingExamPlan == nil || st.PendingExamActivityID == "" {
		t.Fatalf("生成整卷计划失败: err=%q plan=%+v activity=%q",
			st.ErrorBanner, st.PendingExamPlan, st.PendingExamActivityID)
	}
	st.ConfirmAndFreezeExamAsync(1)
	st.WaitIdle()
	if st.ErrorBanner != "" || st.ActiveActivity == nil || len(st.ActiveItems) == 0 || st.ActiveSnapshot == nil {
		t.Fatalf("冻结整卷失败: err=%q activity=%+v items=%d snapshot=%+v",
			st.ErrorBanner, st.ActiveActivity, len(st.ActiveItems), st.ActiveSnapshot)
	}
	if closedBook && st.ActiveActivity.HelpPolicy != memory.HelpNoHelpDuringExam {
		t.Fatalf("闭卷整卷求助策略不符: %+v", st.ActiveActivity)
	}
	return st
}

func TestHeadlessPrivateTutorWorkbenchFlow(t *testing.T) {
	st, _ := newHeadlessState(t)
	st.LoadSampleMaterialAsync()
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("载入示例资料失败: %s", st.ErrorBanner)
	}
	expandHeadlessSampleTargets(t, st)
	st.SelectTarget(st.Targets[0].ID)
	st.wbShowSource()
	const sourceSensitiveText = "并同步初始序列号，避免历史连接请求造成混乱"

	for _, dark := range []bool{true, false} {
		st.Cfg.DarkMode = dark
		tt := newHeadlessTester(t, st, dark)
		assertHeadlessFrame(t, tt, "学习目标", "继续学习", "我的课程")
		if !headlessVisibleContains(tt, sourceSensitiveText) {
			t.Fatalf("未开始答题时原课件应可见原文 %q，当前文本=%s",
				sourceSensitiveText, sampleHeadlessTexts(tt.Texts()))
		}
	}

	st.ExplainSelectedTargetAsync(false)
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("先学后练讲解失败: %s", st.ErrorBanner)
	}
	st.StartSingleDiagnosticAsync(true)
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("单点摸底失败: %s", st.ErrorBanner)
	}
	if st.ActiveActivity == nil || len(st.ActiveItems) == 0 {
		t.Fatalf("单点摸底未进入答题态: activity=%+v items=%d", st.ActiveActivity, len(st.ActiveItems))
	}
	originLabel := wbItemOriginLabel(st.wbCurrentItemOrigin())
	if originLabel == "" {
		t.Fatalf("当前题缺少来源标签: origin=%q", st.wbCurrentItemOrigin())
	}
	seqLabel := strconv.Itoa(st.ActiveItems[st.CurrentItemIndex].Seq)

	for _, dark := range []bool{true, false} {
		st.Cfg.DarkMode = dark
		tt := newHeadlessTester(t, st, dark)
		assertHeadlessFrame(t, tt, "继续学习", "单点摸底", originLabel, "记下")
		if _, ok := tt.Find(seqLabel); !ok {
			t.Fatalf("活动答题态缺少题号 %q，当前文本=%s", seqLabel, sampleHeadlessTexts(tt.Texts()))
		}
		hasFollowupPlaceholder := false
		for _, access := range tt.AccessAll() {
			if access.Placeholder == "记个问题，交卷后再问…" {
				hasFollowupPlaceholder = true
				break
			}
		}
		if !hasFollowupPlaceholder {
			t.Fatalf("活动答题态缺少待追问笔记栏，当前文本=%s", sampleHeadlessTexts(tt.Texts()))
		}
		for _, forbidden := range []string{"independent_mastery", "rubric_miss", "semantic_version", "op_key"} {
			if tt.HasText(forbidden) {
				t.Fatalf("活动答题态不应暴露内部术语 %q", forbidden)
			}
		}
	}

	st.PendingHelpConfirm = true
	st.PendingHelpPrompt = "求助提示将影响本题独立状态"
	for _, dark := range []bool{true, false} {
		st.Cfg.DarkMode = dark
		tt := newHeadlessTester(t, st, dark)
		assertHeadlessFrame(t, tt, "求助提示将影响本题独立状态", "现在看提示", "先记下，交卷再讲", "取消")
	}
	st.CancelPendingHelp()
	if st.PendingHelpConfirm {
		t.Fatal("取消求助边界确认后不应保留待确认状态")
	}

	for _, tab := range []string{"source", "text", "dossier"} {
		wbRightTab = tab
		for _, dark := range []bool{true, false} {
			st.Cfg.DarkMode = dark
			tt := newHeadlessTester(t, st, dark)
			assertHeadlessFrame(t, tt, "独立作答防透题", "仍要查看原课件（计入帮助）")
			assertHeadlessNoVisibleText(t, tt, sourceSensitiveText)
		}
	}

	st.SubmitActiveItemAttemptAsync("客户端发送 SYN，服务端回复 SYN+ACK，客户端再发送 ACK，完成三次握手并同步初始序列号。")
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("单题提交评分失败: %s", st.ErrorBanner)
	}
	if st.ActiveActivity == nil || st.ActiveActivity.Lifecycle != memory.LifecycleGraded {
		t.Fatalf("单题提交后未完成评分揭晓: activity=%+v", st.ActiveActivity)
	}
	wbRightTab = "dossier"
	for _, dark := range []bool{true, false} {
		st.Cfg.DarkMode = dark
		tt := newHeadlessTester(t, st, dark)
		assertHeadlessFrame(t, tt, "学习档案", "能力证据", "错因假设", "最近联网核实")
		assertHeadlessNoVisibleText(t, tt, "独立作答防透题", "仍要查看原课件（计入帮助）")
		assertHeadlessNoVisibleText(t, tt, "继续上次", "当前范围没有可推荐的历史证据")
		for _, label := range []string{"回到学习", "提交订正 ↑", "换道变题"} {
			if _, ok := tt.Find(label); !ok {
				t.Fatalf("单题评分后缺少立即可见的入口 %q，当前文本=%s",
					label, sampleHeadlessTexts(tt.Texts()))
			}
		}
	}
}

func TestHeadlessAfterSubmitExamRevealAndClosedBookShield(t *testing.T) {
	st := newHeadlessExamState(t, true)
	if !st.IsAfterSubmitExamActive() {
		t.Fatalf("确认开考后应处于交卷后统一判分状态: activity=%+v", st.ActiveActivity)
	}
	if st.ActiveSnapshot == nil || strings.TrimSpace(st.ActiveSnapshot.Question) == "" {
		t.Fatalf("整卷缺少冻结题干: snapshot=%+v", st.ActiveSnapshot)
	}
	if !st.SourceShieldedForActiveItem() || st.CanUnlockShieldedSource() {
		t.Fatalf("闭卷整卷应遮罩且不可解锁: shielded=%v canUnlock=%v",
			st.SourceShieldedForActiveItem(), st.CanUnlockShieldedSource())
	}

	wbRightOpen, wbRightTab = true, "source"
	for _, dark := range []bool{true, false} {
		st.Cfg.DarkMode = dark
		tt := newHeadlessTester(t, st, dark)
		assertHeadlessFrame(t, tt,
			st.ActiveSnapshot.Question,
			"交卷后统一判分",
			"闭卷模式禁止查看原课件",
		)
		if _, ok := tt.Find("保存草稿"); !ok {
			t.Fatalf("整卷作答态底部按钮应为「保存草稿」，当前文本=%s", sampleHeadlessTexts(tt.Texts()))
		}
		assertHeadlessNoVisibleText(t, tt, "提交 ↑", "仍要查看原课件")
	}
}

func TestHeadlessFollowupNoteAndColdRestartRecovery(t *testing.T) {
	st := newHeadlessExamState(t, true)
	st.ToggleActiveItemUnsure()
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("标记没把握失败: %s", st.ErrorBanner)
	}
	const followupNote = "交卷后讲一下这一步"
	st.SaveActiveItemFollowupNote(followupNote)
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("保存待追问笔记失败: %s", st.ErrorBanner)
	}
	item, ok := st.CurrentTutorItem()
	if !ok || !item.FlaggedUnsure || item.FollowupNote != followupNote {
		t.Fatalf("待追问笔记或没把握标记未保存: ok=%v item=%+v", ok, item)
	}
	if st.ActiveSnapshot == nil || strings.TrimSpace(st.ActiveSnapshot.Question) == "" {
		t.Fatalf("缺少冻结题干: snapshot=%+v", st.ActiveSnapshot)
	}

	st.Messages = nil
	st.TutorResumeAvailable = true
	st.TutorResumeSummary = "继续整卷"
	for _, dark := range []bool{true, false} {
		st.Cfg.DarkMode = dark
		tt := newHeadlessTester(t, st, dark)
		assertHeadlessFrame(t, tt,
			st.ActiveSnapshot.Question,
			"待追问笔记：",
			followupNote,
			"没把握",
			"继续上次",
			"继续整卷",
		)
		assertHeadlessNoVisibleText(t, tt, "准备好了吗？")
	}
}

func TestHeadlessExamDebriefShowsFollowupAndUnsure(t *testing.T) {
	st := newHeadlessExamState(t, false)
	st.ToggleActiveItemUnsure()
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("标记没把握失败: %s", st.ErrorBanner)
	}
	const followupNote = "交卷讲评时先讲这题"
	st.SaveActiveItemFollowupNote(followupNote)
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("保存待追问笔记失败: %s", st.ErrorBanner)
	}

	st.AnswerInput = "我的整卷作答"
	st.SubmitActiveExamAsync()
	st.WaitIdle()
	if st.ErrorBanner != "" || st.LatestExamDebrief == nil {
		t.Fatalf("交卷讲评失败: err=%q debrief=%+v", st.ErrorBanner, st.LatestExamDebrief)
	}

	wbShowDebriefItems = true
	for _, dark := range []bool{true, false} {
		st.Cfg.DarkMode = dark
		tt := newHeadlessTester(t, st, dark)
		assertHeadlessFrame(t, tt, "第 1 题", "待追问笔记：", followupNote, "没把握")
	}
}

func TestHeadlessImportShowsTeachingEntriesDirectly(t *testing.T) {
	st, _ := newHeadlessState(t)
	st.LoadSampleMaterialAsync()
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("导入示例资料失败: %s", st.ErrorBanner)
	}
	if len(st.Messages) == 0 || lastMessage(st).Badge != "课程导览" || lastMessage(st).Role != "tutor" {
		t.Fatalf("导入后应主动导览: %+v", st.Messages)
	}
	if st.SelectedTargetID == "" || len(st.Targets) == 0 {
		t.Fatalf("导入后应自动选中可教学的学习目标: selected=%q targets=%d",
			st.SelectedTargetID, len(st.Targets))
	}

	for _, dark := range []bool{true, false} {
		st.Cfg.DarkMode = dark
		tt := newHeadlessTester(t, st, dark)
		assertHeadlessFrame(t, tt, "课程导览")
		assertHeadlessNoVisibleText(t, tt, "先学后练", "直接摸底", "联网核实：", "作答模式", "自由追问")
		for _, label := range []string{"发送 ↑", "出题", "笔记", "看课件"} {
			if _, ok := tt.Find(label); !ok {
				t.Fatalf("导入后无需新对话即应显示入口 %q，当前文本=%s",
					label, sampleHeadlessTexts(tt.Texts()))
			}
		}
	}
}

func TestHeadlessQuickRefExamPlannerAndDebrief(t *testing.T) {
	st, _ := newHeadlessState(t)
	st.LoadSampleMaterialAsync()
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("载入示例资料失败: %s", st.ErrorBanner)
	}
	expandHeadlessSampleTargets(t, st)
	if len(st.QuickRefCards) == 0 {
		t.Fatal("示例资料未生成速查卡")
	}

	st.ActiveTab = TabQuickRef
	qrShowExamPlanner = true
	st.ToggleExamTargetSelection(st.Targets[0].ID)
	if st.ErrorBanner != "" || len(st.ExamSelectedTargetIDs) == 0 {
		t.Fatalf("学习目标未选入组卷范围: err=%q selected=%+v", st.ErrorBanner, st.ExamSelectedTargetIDs)
	}
	st.PlanExamFromQuickRefAsync()
	st.WaitIdle()
	if st.ErrorBanner != "" || st.PendingExamPlan == nil {
		t.Fatalf("生成组卷计划预览失败: err=%q plan=%+v", st.ErrorBanner, st.PendingExamPlan)
	}

	for _, dark := range []bool{true, false} {
		st.Cfg.DarkMode = dark
		tt := newHeadlessTester(t, st, dark)
		assertHeadlessFrame(t, tt, "知识点速查", "预览出卷计划", "确认开考", "只显示题量与覆盖范围")
	}

	st.ConfirmAndFreezeExamAsync(0)
	st.WaitIdle()
	if st.ErrorBanner != "" || st.ActiveActivity == nil || len(st.ActiveItems) == 0 {
		t.Fatalf("确认开考失败: err=%q activity=%+v items=%d", st.ErrorBanner, st.ActiveActivity, len(st.ActiveItems))
	}
	st.ActiveTab = TabWorkbench
	st.AnswerInput = "错误结论：我把适用条件看反了"
	st.SubmitActiveExamAsync()
	st.WaitIdle()
	if st.ErrorBanner != "" || st.LatestExamDebrief == nil {
		t.Fatalf("交卷讲评失败: err=%q debrief=%+v", st.ErrorBanner, st.LatestExamDebrief)
	}
	if strings.TrimSpace(st.LatestExamDebrief.TopBottleneck) == "" {
		t.Fatalf("交卷讲评缺少首要瓶颈: %+v", st.LatestExamDebrief)
	}

	for _, dark := range []bool{true, false} {
		st.Cfg.DarkMode = dark
		tt := newHeadlessTester(t, st, dark)
		assertHeadlessFrame(t, tt, "本卷成绩", "针对失分出变题", "导出空白卷", "展开逐题明细")
		if tt.HasText("我觉得判错了") {
			t.Fatal("逐题明细未展开时不应显示申诉入口")
		}
	}

	wbShowDebriefItems = true
	for _, dark := range []bool{true, false} {
		st.Cfg.DarkMode = dark
		tt := newHeadlessTester(t, st, dark)
		assertHeadlessFrame(t, tt, "我觉得判错了", "第 1 题")
	}
}

func TestHeadlessWeaknessUnifiedRetestAndPersonalArchive(t *testing.T) {
	st, _ := newHeadlessState(t)
	st.LoadSampleMaterialAsync()
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("载入示例资料失败: %s", st.ErrorBanner)
	}
	expandHeadlessSampleTargets(t, st)
	st.SelectTarget(st.Targets[0].ID)
	st.StartSingleDiagnosticAsync(true)
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("创建摸底题失败: %s", st.ErrorBanner)
	}
	st.SubmitActiveItemAttemptAsync("错误结论：我把适用条件看反了")
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("提交未通过作答失败: %s", st.ErrorBanner)
	}

	weaknesses, err := st.harness.ListWeaknesses(memory.WeaknessFilter{Status: memory.WeaknessActive})
	if err != nil {
		t.Fatalf("读取活跃盲区失败: %v", err)
	}
	if len(weaknesses) == 0 {
		t.Fatal("未通过作答未产生活跃盲区")
	}
	weakness := weaknesses[0]
	for _, candidate := range weaknesses {
		if candidate.TargetID == st.Targets[0].ID {
			weakness = candidate
			break
		}
	}

	st.ActiveTab = TabWeakness
	for _, dark := range []bool{true, false} {
		st.Cfg.DarkMode = dark
		tt := newHeadlessTester(t, st, dark)
		assertHeadlessFrame(t, tt, "盲区中心", "专项复测", "个人归档", weaknessReasonLabel(weakness.Reason))
		if weakness.Reason != "" && weakness.Reason != weaknessReasonLabel(weakness.Reason) && tt.HasText(weakness.Reason) {
			t.Fatalf("盲区页面暴露了原始英文内部原因码 %q", weakness.Reason)
		}
		for _, raw := range []string{"rubric_miss", "gave_up", "used_hint_L", "guess_unverified", "passed_on_retry"} {
			if tt.HasText(raw) {
				t.Fatalf("盲区页面不应暴露原始英文内部原因码 %q", raw)
			}
		}
	}

	st.SetWeaknessPersonalArchivedAsync(weakness.ID, true)
	st.WaitIdle()
	if st.ErrorBanner != "" {
		t.Fatalf("保存盲区个人归档失败: %s", st.ErrorBanner)
	}
	updated, err := st.harness.Store().GetWeakness(weakness.ID)
	if err != nil {
		t.Fatalf("读取个人归档后的盲区失败: %v", err)
	}
	if !updated.PersonalArchived {
		t.Fatalf("盲区未保存个人归档: %+v", updated)
	}
	if updated.Status != memory.WeaknessActive || strings.TrimSpace(updated.RetestBindingToken) == "" {
		t.Fatalf("个人归档不应改变盲区客观活跃或复测绑定: %+v", updated)
	}

	for _, dark := range []bool{true, false} {
		st.Cfg.DarkMode = dark
		tt := newHeadlessTester(t, st, dark)
		assertHeadlessFrame(t, tt, "已个人归档", "专项复测", "待复测", "取消个人归档")
	}
}

func focusHeadlessAnswerInput(t *testing.T, tt *ui.Tester) {
	t.Helper()
	tt.Frame()
	found := false
	var bounds ui.Rect
	for _, access := range tt.AccessAll() {
		if access.Role == ui.RoleTextField && access.Multiline &&
			access.Bounds.W > 0 && access.Bounds.H > 0 {
			bounds = access.Bounds
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("未找到可见的多行作答输入框，当前文本=%s", sampleHeadlessTexts(tt.Texts()))
	}
	tt.ClickAt(bounds.X+bounds.W/2, bounds.Y+bounds.H/2)
	tt.Frame()
	for _, access := range tt.AccessAll() {
		if access.Role == ui.RoleTextField && access.Multiline && access.Focused {
			return
		}
	}
	t.Fatalf("点击后多行作答输入框未获得焦点，当前文本=%s", sampleHeadlessTexts(tt.Texts()))
}

func TestR2d01SkipThenUnchangedSaveDraftButtonAndCtrlEnterStaySkipped(t *testing.T) {
	paths := []struct {
		name    string
		trigger func(t *testing.T, st *AppState, tt *ui.Tester)
	}{
		{
			name: "save_draft_button",
			trigger: func(t *testing.T, st *AppState, tt *ui.Tester) {
				t.Helper()
				tt.Frame()
				if err := tt.Click("保存草稿"); err != nil {
					t.Fatalf("点击「保存草稿」按钮失败: %v；当前文本=%s",
						err, sampleHeadlessTexts(tt.Texts()))
				}
			},
		},
		{
			name: "ctrl_enter_shortcut",
			trigger: func(t *testing.T, st *AppState, tt *ui.Tester) {
				t.Helper()
				focusHeadlessAnswerInput(t, tt)
				tt.Key(ui.Ctrl, ui.KeyEnter)
				tt.Frame()
			},
		},
	}

	newSkippedExam := func(t *testing.T) (*AppState, memory.ActivityItem, string, string) {
		t.Helper()
		st := newHeadlessExamState(t, false)
		expected := activeExpectedAnswer(t, st)
		initial := "乙"
		if strings.TrimSpace(expected) == initial {
			initial = "甲"
		}
		if strings.TrimSpace(expected) == initial {
			t.Fatalf("无法构造与期望答案不同的初始草稿: expected=%q", expected)
		}
		st.SaveActiveItemDraft(initial)
		if st.ErrorBanner != "" {
			t.Fatalf("保存初始草稿失败: %s", st.ErrorBanner)
		}
		st.SkipActiveItem()
		st.WaitIdle()
		if st.ErrorBanner != "" {
			t.Fatalf("跳过题位失败: %s", st.ErrorBanner)
		}
		item, ok := st.CurrentTutorItem()
		if !ok {
			t.Fatal("整卷缺少当前题位")
		}
		skipped, err := st.harness.Store().GetActivityItem(item.ID)
		if err != nil || skipped.ItemStatus != memory.ItemSkipped {
			t.Fatalf("跳过状态未落库: err=%v item=%+v", err, skipped)
		}
		return st, skipped, expected, initial
	}

	for _, path := range paths {
		t.Run(path.name+"/unchanged_draft_stays_skipped", func(t *testing.T) {
			st, item, _, initial := newSkippedExam(t)
			tt := newHeadlessTester(t, st, false)
			path.trigger(t, st, tt)
			st.WaitIdle()

			afterSave, err := st.harness.Store().GetActivityItem(item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if afterSave.ItemStatus != memory.ItemSkipped {
				t.Fatalf("跳过后原样保存不得解除跳过: %+v", afterSave)
			}
			if afterSave.DraftText != initial {
				t.Fatalf("原样保存不应改写草稿: got=%q want=%q", afterSave.DraftText, initial)
			}
			if !strings.Contains(st.StatusBanner, "仍保持跳过状态") {
				t.Fatalf("跳过后原样保存应提示保持跳过: %q", st.StatusBanner)
			}
			tt.Frame()
			if !tt.HasText("当前题仍保持跳过状态") {
				t.Fatalf("界面未展示保持跳过提示，当前文本=%s", sampleHeadlessTexts(tt.Texts()))
			}

			st.SubmitActiveExamAsync()
			st.WaitIdle()
			if st.ErrorBanner != "" {
				t.Fatalf("交卷失败: %s", st.ErrorBanner)
			}
			if st.LatestExamDebrief == nil || st.LatestExamDebrief.ScoreEarned != 0 ||
				st.LatestExamDebrief.Coverage.SkippedCount != 1 {
				t.Fatalf("跳过后原样保存交卷应为 0 分且 1 题跳过: %+v", st.LatestExamDebrief)
			}
			attempts, err := st.harness.ListAttemptsByItem(item.ID)
			if err != nil || len(attempts) != 0 {
				t.Fatalf("跳过后原样保存交卷不得产生 attempt: err=%v attempts=%+v", err, attempts)
			}
		})

		t.Run(path.name+"/new_answer_restores_and_scores", func(t *testing.T) {
			st, item, expected, _ := newSkippedExam(t)
			tt := newHeadlessTester(t, st, false)
			st.AnswerInput = expected
			tt.Frame()
			path.trigger(t, st, tt)
			st.WaitIdle()

			afterSave, err := st.harness.Store().GetActivityItem(item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if afterSave.ItemStatus != memory.ItemPending || afterSave.DraftText != expected {
				t.Fatalf("修改为新非空答案后保存应恢复 ItemPending: %+v", afterSave)
			}
			if st.StatusBanner != "草稿已保存；点击「交卷讲评」后统一判分。" {
				t.Fatalf("恢复计分后状态提示不符: %q", st.StatusBanner)
			}

			st.SubmitActiveExamAsync()
			st.WaitIdle()
			if st.ErrorBanner != "" {
				t.Fatalf("交卷失败: %s", st.ErrorBanner)
			}
			if st.LatestExamDebrief == nil || !st.LatestExamDebrief.FullyGraded ||
				st.LatestExamDebrief.ScoreEarned != 1 || st.LatestExamDebrief.ScoreTotal != 1 {
				t.Fatalf("恢复后的新答案应交卷得 1/1: %+v", st.LatestExamDebrief)
			}
			attempts, err := st.harness.ListAttemptsByItem(item.ID)
			if err != nil || len(attempts) != 1 {
				t.Fatalf("恢复后应产生 1 次评分 attempt: err=%v attempts=%+v", err, attempts)
			}
		})
	}
}

func wbRoot(st *AppState) func(c *ui.Context) {
	return func(c *ui.Context) {
		st.DrainPending()
		st.viewWorkbench(c)
	}
}

func headlessComposerRoutesToTutor(st *AppState) bool {
	if st.ActiveActivity == nil {
		return false
	}
	return st.ActiveActivity.Lifecycle == memory.LifecycleActive ||
		(!isExamActivity(*st.ActiveActivity) && st.ActiveActivity.Lifecycle == memory.LifecycleGraded)
}

func countHeadlessSessionEvents(t *testing.T, st *AppState, sessionID, eventType, kpID string) int {
	t.Helper()
	events, err := st.harness.Store().ListEvents(sessionID, 0)
	if err != nil {
		t.Fatalf("读取会话 %s 事件失败: %v", sessionID, err)
	}
	count := 0
	for _, ev := range events {
		if ev.EventType == eventType && (kpID == "" || ev.KPID == kpID) {
			count++
		}
	}
	return count
}

func TestR2h02EarlyReturnWithGradedDiagnosticRoutesLegacySubmitAndCtrlEnter(t *testing.T) {
	const legacyAnswer = "只答第一点：核心机制"
	paths := []struct {
		name    string
		trigger func(t *testing.T, st *AppState, tt *ui.Tester)
	}{
		{
			name: "submit_button",
			trigger: func(t *testing.T, st *AppState, tt *ui.Tester) {
				t.Helper()
				st.AnswerInput = legacyAnswer
				tt.Frame()
				if !tt.HasText("提交 ↑") {
					t.Fatalf("延迟传统题完成后未显示「提交 ↑」按钮，当前文本=%s", sampleHeadlessTexts(tt.Texts()))
				}
				if err := tt.Click("提交 ↑"); err != nil {
					t.Fatalf("点击「提交 ↑」失败: %v；当前文本=%s", err, sampleHeadlessTexts(tt.Texts()))
				}
				st.WaitIdle()
				tt.Frame()
			},
		},
		{
			name: "ctrl_enter",
			trigger: func(t *testing.T, st *AppState, tt *ui.Tester) {
				t.Helper()
				st.AnswerInput = legacyAnswer
				tt.Frame()
				focusHeadlessAnswerInput(t, tt)
				tt.Key(ui.Ctrl, ui.KeyEnter)
				st.WaitIdle()
				tt.Frame()
			},
		},
	}

	for _, path := range paths {
		t.Run(path.name, func(t *testing.T) {
			st, _ := newHeadlessState(t)
			targets := importAndExpandTutorTargets(t, st)
			targetA, targetB := selectTwoTutorTargets(t, targets)
			kpA, kpB := targetA.KPID, targetB.KPID
			if kpA == "" || kpB == "" || kpA == kpB {
				t.Fatalf("需要两个不同考点: A=%+v B=%+v", targetA, targetB)
			}
			sourceID := st.SelectedSourceID

			// 会话 A：独立传统题状态，用于验证全程隔离。
			st.SelectTarget(targetA.ID)
			st.SelectKP(kpA)
			if st.ErrorBanner != "" {
				t.Fatalf("会话 A 选择考点失败: %s", st.ErrorBanner)
			}
			st.AskQuestionAsync()
			settle(st)
			if st.ErrorBanner != "" {
				t.Fatalf("会话 A 出题失败: %s", st.ErrorBanner)
			}
			if st.ActiveSession == nil || st.ActiveSession.ID == "" {
				t.Fatalf("会话 A 缺少活跃会话: %+v", st.ActiveSession)
			}
			sessionA := st.ActiveSession.ID
			snapA := captureLegacyOpStateSnapshot(st)
			eventsABefore := countHeadlessSessionEvents(t, st, sessionA, "", "")
			kpABefore, err := st.harness.Store().GetKnowledgePoint(kpA)
			if err != nil {
				t.Fatalf("读取考点 A 初始状态失败: %v", err)
			}

			// 会话 B：完成单点摸底 D（graded, attempts=1）。
			st.StartNewSourceSession(sourceID)
			settle(st)
			if st.ErrorBanner != "" {
				t.Fatalf("新建会话 B 失败: %s", st.ErrorBanner)
			}
			if st.ActiveSession == nil || st.ActiveSession.ID == "" || st.ActiveSession.ID == sessionA {
				t.Fatalf("会话 B 未创建独立会话: %+v", st.ActiveSession)
			}
			sessionB := st.ActiveSession.ID
			st.SelectTarget(targetB.ID)
			st.SelectKP(kpB)
			if st.ErrorBanner != "" {
				t.Fatalf("会话 B 选择考点失败: %s", st.ErrorBanner)
			}
			st.StartSingleDiagnosticAsync(true)
			settle(st)
			if st.ErrorBanner != "" || st.ActiveActivity == nil {
				t.Fatalf("会话 B 单点摸底创建失败: err=%q activity=%+v", st.ErrorBanner, st.ActiveActivity)
			}
			diagnosticActivityID := st.ActiveActivity.ID
			diagnosticItem, ok := st.CurrentTutorItem()
			if !ok || diagnosticItem.ID == "" {
				t.Fatalf("会话 B 摸底缺少题位: %+v", st.ActiveItems)
			}
			diagnosticAnswer := activeExpectedAnswer(t, st)
			if strings.TrimSpace(diagnosticAnswer) == "" || diagnosticAnswer == legacyAnswer {
				t.Fatalf("摸底答案异常: %q", diagnosticAnswer)
			}
			st.SubmitActiveItemAttemptAsync(diagnosticAnswer)
			settle(st)
			if st.ErrorBanner != "" {
				t.Fatalf("会话 B 单点摸底提交失败: %s", st.ErrorBanner)
			}
			gradedDiagnostic, err := st.harness.GetActivity(diagnosticActivityID)
			if err != nil {
				t.Fatalf("读取摸底活动失败: %v", err)
			}
			if gradedDiagnostic.Lifecycle != memory.LifecycleGraded {
				t.Fatalf("摸底 D 未完成评分: %+v", gradedDiagnostic)
			}
			diagnosticAttemptsBefore, err := st.harness.ListAttemptsByItem(diagnosticItem.ID)
			if err != nil || len(diagnosticAttemptsBefore) != 1 {
				t.Fatalf("摸底 D 初始 attempts = %d, want 1 (err=%v)", len(diagnosticAttemptsBefore), err)
			}

			// B 发起延迟传统出题 → 切 A → 模型释放前提前切回 B。
			started, release := installGatedLegacyOpProvider(t, st, "你是出题导师")
			st.AskQuestionAsync()
			waitForLegacyOpStart(t, started)

			st.SelectSession(sessionA)
			st.DrainPending()
			if st.ErrorBanner != "" {
				t.Fatalf("切到会话 A 失败: %s", st.ErrorBanner)
			}
			assertLegacyOpStateUnchanged(t, st, snapA)

			st.SelectSession(sessionB)
			st.DrainPending()
			if st.ErrorBanner != "" {
				t.Fatalf("模型释放前提前切回会话 B 失败: %s", st.ErrorBanner)
			}
			if st.ActiveSession == nil || st.ActiveSession.ID != sessionB {
				t.Fatalf("提前切回 B 后活跃会话不符: %+v", st.ActiveSession)
			}
			if st.ActiveActivity == nil || st.ActiveActivity.ID != diagnosticActivityID ||
				st.ActiveActivity.Lifecycle != memory.LifecycleGraded {
				t.Fatalf("提前切回 B 时历史已评分摸底 D 应被恢复: activity=%+v want=%s", st.ActiveActivity, diagnosticActivityID)
			}

			// 释放延迟模型，使传统新题落盘并显示。
			close(release)
			settle(st)
			if st.ErrorBanner != "" {
				t.Fatalf("B 延迟传统出题完成后状态异常: %s", st.ErrorBanner)
			}
			if st.ActiveSession == nil || st.ActiveSession.ID != sessionB {
				t.Fatalf("B 延迟出题完成后活跃会话被改写: %+v", st.ActiveSession)
			}
			if st.ActiveActivity != nil {
				t.Fatalf("B 延迟出题完成后应释放历史 graded 活动绑定: %+v", st.ActiveActivity)
			}
			if st.ActiveLegacyKPID != kpB || len(st.ActiveCheckItems) == 0 {
				t.Fatalf("B 延迟出题完成后传统题状态未同步: legacy=%q checkItems=%d want=%q",
					st.ActiveLegacyKPID, len(st.ActiveCheckItems), kpB)
			}
			if st.SelectedKPID != kpB {
				t.Fatalf("B 延迟出题完成后 SelectedKPID=%q, want %q", st.SelectedKPID, kpB)
			}
			if findTutorMessage(st, "tutor", "考察题") == nil {
				t.Fatalf("B 延迟出题完成后消息流缺少新考察题: %+v", st.Messages)
			}
			assertMessagesMatchStore(t, st, sessionB)
			if headlessComposerRoutesToTutor(st) {
				t.Fatal("B 延迟出题完成后提交路由仍指向历史私教活动")
			}

			tt := ui.NewTester(wbRoot(st), headlessWidth, headlessHeight)
			tt.Frame()
			if !tt.HasText("考察题") {
				t.Fatalf("无头工作台未显示新考察题，当前文本=%s", sampleHeadlessTexts(tt.Texts()))
			}
			if !tt.HasText("提交 ↑") {
				t.Fatalf("无头工作台未显示「提交 ↑」，当前文本=%s", sampleHeadlessTexts(tt.Texts()))
			}

			// 立即通过真实按钮 / Ctrl+Enter 提交与旧摸底不同的答案。
			path.trigger(t, st, tt)
			if st.ErrorBanner != "" {
				t.Fatalf("真实提交入口提交传统题失败: %s", st.ErrorBanner)
			}

			diagnosticAttemptsAfter, err := st.harness.ListAttemptsByItem(diagnosticItem.ID)
			if err != nil {
				t.Fatalf("读取摸底 D 提交后 attempts 失败: %v", err)
			}
			if len(diagnosticAttemptsAfter) != 1 {
				t.Fatalf("真实提交被错误路由到旧摸底 D: attempts=%d, want 1", len(diagnosticAttemptsAfter))
			}
			if got := countHeadlessSessionEvents(t, st, sessionB, "grade", kpB); got != 1 {
				t.Fatalf("新传统题应准确产生 1 条 grade 事件，got=%d", got)
			}
			if !st.PendingRetry || st.ActiveLegacyKPID != kpB || len(st.ActiveCheckItems) == 0 {
				t.Fatalf("新传统题首轮评分后补答态不符: pending=%v legacy=%q checkItems=%d",
					st.PendingRetry, st.ActiveLegacyKPID, len(st.ActiveCheckItems))
			}
			if st.ActiveActivity != nil {
				t.Fatalf("新传统题提交后不应绑定私教活动: %+v", st.ActiveActivity)
			}
			snapBAfterSubmit := captureLegacyOpStateSnapshot(st)

			// 再次切到 A 再切回 B，确认消息、传统题状态与提交路由一致。
			st.SelectSession(sessionA)
			settle(st)
			if st.ErrorBanner != "" {
				t.Fatalf("再次切到会话 A 失败: %s", st.ErrorBanner)
			}
			assertLegacyOpStateUnchanged(t, st, snapA)
			if got := countHeadlessSessionEvents(t, st, sessionA, "", ""); got != eventsABefore {
				t.Fatalf("会话 A 事件数被污染: got=%d want=%d", got, eventsABefore)
			}
			kpAAfter, err := st.harness.Store().GetKnowledgePoint(kpA)
			if err != nil {
				t.Fatalf("读取考点 A 最终状态失败: %v", err)
			}
			if kpAAfter.Status != kpABefore.Status || kpAAfter.ManualReason != kpABefore.ManualReason {
				t.Fatalf("会话 A 考点状态被污染: before=%+v after=%+v", kpABefore, kpAAfter)
			}

			st.SelectSession(sessionB)
			settle(st)
			if st.ErrorBanner != "" {
				t.Fatalf("再次切回会话 B 失败: %s", st.ErrorBanner)
			}
			if st.ActiveSession == nil || st.ActiveSession.ID != sessionB {
				t.Fatalf("再次切回 B 后活跃会话不符: %+v", st.ActiveSession)
			}
			if st.ActiveActivity != nil {
				t.Fatalf("再次切回 B 后历史 graded 活动重新绑定: %+v", st.ActiveActivity)
			}
			assertLegacyOpStateUnchanged(t, st, snapBAfterSubmit)
			if headlessComposerRoutesToTutor(st) {
				t.Fatal("再次切回 B 后提交路由不一致，仍指向历史私教活动")
			}
			if got := countHeadlessSessionEvents(t, st, sessionB, "grade", kpB); got != 1 {
				t.Fatalf("往返后新传统题 grade 事件数变化: got=%d want=1", got)
			}
			tt.Frame()
			if !tt.HasText("考察题") || !tt.HasText("评分结果") {
				t.Fatalf("再次切回 B 后工作台消息不完整，当前文本=%s", sampleHeadlessTexts(tt.Texts()))
			}
			if !tt.HasText("提交补答 ↑") {
				t.Fatalf("再次切回 B 后应保持传统题补答提交入口，当前文本=%s", sampleHeadlessTexts(tt.Texts()))
			}
		})
	}
}
