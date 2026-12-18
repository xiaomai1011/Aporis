package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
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
	oldSplitPct := wbSplitPct
	oldRightOpen := wbRightOpen
	oldRightTab := wbRightTab
	oldComposerMode := wbComposerMode
	oldDarkTheme := wbDarkTheme
	oldLightTheme := wbLightTheme

	collapsedSources = map[string]bool{}
	sidebarCollapsed = false
	wbChatScroll = ui.ScrollState{}
	wbSplitPct = 54
	wbRightOpen = true
	wbRightTab = "source"
	wbComposerMode = "answer"
	wbDarkTheme = nil
	wbLightTheme = nil

	t.Cleanup(func() {
		collapsedSources = oldCollapsedSources
		sidebarCollapsed = oldSidebarCollapsed
		wbChatScroll = oldChatScroll
		wbSplitPct = oldSplitPct
		wbRightOpen = oldRightOpen
		wbRightTab = oldRightTab
		wbComposerMode = oldComposerMode
		wbDarkTheme = oldDarkTheme
		wbLightTheme = oldLightTheme
	})
}

// newHeadlessState 创建隔离的 Mock 模式 AppState（配置目录与凭据均在内存/临时目录）。
func newHeadlessState(t *testing.T) (*AppState, string) {
	t.Helper()
	resetDesktopUIState(t)
	dir := t.TempDir()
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
				want = []string{"联网查证（防幻觉）", "自由追问默认启用联网查证", "搜索 API Key（可选）"}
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
	assertHeadlessFrame(t, tt, "考察题")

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
	assertHeadlessFrame(t, tt, "独立作答")
}

// TestHeadlessFreeAskLiberated 验证无片段自由追问、代码块正常渲染与联网核实开关。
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

	wbComposerMode = "freeask"
	st.FreeAskExcerpt = ""
	tt.Frame()
	assertHeadlessFrame(t, tt, "自由追问", "联网核实：开")
	for _, old := range []string{"追问片段", "引用片段："} {
		if tt.HasText(old) {
			t.Fatalf("无片段自由追问不应显示旧版常驻控件 %q", old)
		}
	}

	st.FreeAskQuestion = "请用 Go 代码解释 sync.Mutex"
	st.FreeAskAsync()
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

	st.ToggleWebSearch()
	if st.ErrorBanner != "" {
		t.Fatalf("切换联网核实出错: %s", st.ErrorBanner)
	}
	tt.Frame()
	assertHeadlessFrame(t, tt, "联网核实：关")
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
