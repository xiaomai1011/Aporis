package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/guardrail"
	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/knowledge"
	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
)

func settle(st *AppState) {
	st.WaitIdle()
	st.DrainPending()
}

func lastMessage(st *AppState) *ChatMessage {
	if len(st.Messages) == 0 {
		return &ChatMessage{}
	}
	return &st.Messages[len(st.Messages)-1]
}

func findKPByTitle(st *AppState, substr string) (memory.KnowledgePoint, bool) {
	for _, kp := range st.KnowledgePoints {
		if strings.Contains(kp.Title, substr) {
			return kp, true
		}
	}
	return memory.KnowledgePoint{}, false
}

func writeTestPNG(t *testing.T, dir string) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 3))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	path := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("写入测试图片失败: %v", err)
	}
	return path
}

func buildTestPDF(pages []string) []byte {
	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	buf.WriteString("%PDF-1.4\n")
	n := len(pages)
	kids := make([]string, n)
	for i := 0; i < n; i++ {
		kids[i] = fmt.Sprintf("%d 0 R", 4+i)
	}
	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(2, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	writeObj(3, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for i, content := range pages {
		pageNum := 4 + i
		contentNum := 4 + n + i
		writeObj(pageNum, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", contentNum))
		writeObj(contentNum, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content))
	}
	xrefOffset := buf.Len()
	total := 4 + 2*n
	fmt.Fprintf(&buf, "xref\n0 %d\n", total)
	buf.WriteString("0000000000 65535 f \n")
	for num := 1; num < total; num++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[num])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", total, xrefOffset)
	return buf.Bytes()
}

func writeTestPDF(t *testing.T, dir string) string {
	t.Helper()
	data := buildTestPDF([]string{
		"BT /F1 12 Tf 72 720 Td (Page one algorithm) Tj ET",
		"BT /F1 12 Tf 72 720 Td (Page two neural network) Tj ET",
	})
	path := filepath.Join(dir, "slides.pdf")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("写入测试 PDF 失败: %v", err)
	}
	return path
}

func TestConfigDefaultsRoundTripAndNoAPIKey(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultAppConfig(dir)
	if cfg.ProviderMode != "mock" {
		t.Fatalf("默认 ProviderMode = %q, want mock", cfg.ProviderMode)
	}
	if cfg.BaseURL != "https://api.openai.com/v1" {
		t.Fatalf("默认 BaseURL = %q", cfg.BaseURL)
	}
	if cfg.Model != "gpt-4o" || cfg.SupportsVision != "yes" {
		t.Fatalf("默认模型配置不符: %+v", cfg)
	}
	if cfg.NotesDir != filepath.Join(dir, "notes") || cfg.DBPath != filepath.Join(dir, "aporis.db") {
		t.Fatalf("默认路径不符: notes=%q db=%q", cfg.NotesDir, cfg.DBPath)
	}
	if cfg.ActivePackID != "ladder" || !cfg.DarkMode || cfg.EnableSemanticCheck {
		t.Fatalf("默认开关不符: %+v", cfg)
	}
	if cfg.AgentSpecPath != engine.ResolveAgentSpecPath("") {
		t.Fatalf("默认 AgentSpecPath = %q, want %q", cfg.AgentSpecPath, engine.ResolveAgentSpecPath(""))
	}

	// 缺失配置文件返回默认值。
	missingDir := t.TempDir()
	loadedMissing, err := LoadAppConfig(missingDir)
	if err != nil {
		t.Fatalf("LoadAppConfig(missing): %v", err)
	}
	if loadedMissing.ProviderMode != "mock" || !loadedMissing.DarkMode {
		t.Fatalf("缺失配置默认值不符: %+v", loadedMissing)
	}

	// 保存与读取；ollama 空 BaseURL 自动回填本地默认地址。
	cfg.ProviderMode = "ollama"
	cfg.BaseURL = ""
	cfg.Model = "qwen2.5:7b"
	if err := SaveAppConfig(dir, cfg); err != nil {
		t.Fatalf("SaveAppConfig: %v", err)
	}
	loaded, err := LoadAppConfig(dir)
	if err != nil {
		t.Fatalf("LoadAppConfig: %v", err)
	}
	if loaded.ProviderMode != "ollama" || loaded.BaseURL != "http://127.0.0.1:11434/v1" || loaded.Model != "qwen2.5:7b" {
		t.Fatalf("读取配置不符: %+v", loaded)
	}

	// 通过控制器保存 API Key：只进凭据存储，绝不写入 config.json。
	secrets := newMemorySecretStore()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: secrets})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()
	secret := "sk-test-secret-must-not-appear-in-config"
	st.Cfg.ProviderMode = "mock"
	st.APIKeyInput = secret
	st.SaveSettings()
	if !st.APIKeySaved {
		t.Fatal("APIKeySaved 应为 true")
	}
	got, err := secrets.Get(apiKeySecretKey)
	if err != nil || got != secret {
		t.Fatalf("凭据存储中的 API Key 不符: got=%q err=%v", got, err)
	}
	configPath := filepath.Join(dir, "config.json")
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("读取 config.json: %v", err)
	}
	if strings.Contains(string(data), secret) {
		t.Fatalf("config.json 不应包含 API Key")
	}

	st.ClearAPIKey()
	if st.APIKeySaved {
		t.Fatal("ClearAPIKey 后 APIKeySaved 应为 false")
	}
	if got, _ := secrets.Get(apiKeySecretKey); got != "" {
		t.Fatalf("ClearAPIKey 后凭据应被清除，got=%q", got)
	}
	data, _ = os.ReadFile(configPath)
	if strings.Contains(string(data), secret) {
		t.Fatalf("ClearAPIKey 后 config.json 仍不应包含 API Key")
	}
}

func TestControllerEndToEndFlow(t *testing.T) {
	dir := t.TempDir()
	secrets := newMemorySecretStore()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: secrets})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()

	var invalidations atomic.Int32
	st.SetInvalidate(func() { invalidations.Add(1) })

	if st.ActiveTab != TabWorkbench {
		t.Fatalf("默认 ActiveTab = %q", st.ActiveTab)
	}
	if len(st.AllPacks) < 3 {
		t.Fatalf("内置规则包数量不足: %d", len(st.AllPacks))
	}
	if st.SourceEditor == nil || !st.SourceEditor.ReadOnly || !st.SourceEditor.SoftWrap {
		t.Fatalf("SourceEditor 初始化不符: %+v", st.SourceEditor)
	}

	// 1. 一键导入内置样例。
	st.LoadSampleMaterialAsync()
	settle(st)
	if len(st.Sources) != 1 {
		t.Fatalf("导入后资料数 = %d, want 1", len(st.Sources))
	}
	if st.SelectedSourceID == "" || len(st.Chunks) == 0 {
		t.Fatalf("导入后未选中资料或切片为空: source=%q chunks=%d", st.SelectedSourceID, len(st.Chunks))
	}
	if len(st.KnowledgePoints) < 2 {
		t.Fatalf("抽取考点数 = %d, want >= 2", len(st.KnowledgePoints))
	}
	if len(st.QuickRefCards) < 2 {
		t.Fatalf("速查卡数 = %d, want >= 2", len(st.QuickRefCards))
	}
	if st.ActiveSession == nil || st.ActiveSession.Mode != memory.SessionStudy {
		t.Fatalf("未创建学习会话: %+v", st.ActiveSession)
	}
	editorText := st.SourceEditor.Buffer.String()
	if !strings.Contains(editorText, "TCP 建立连接") {
		t.Fatalf("只读原文未重建: %q", editorText)
	}
	if st.SourceEditor.Buffer.Language() == nil {
		t.Fatal("Markdown 原文应自动识别编辑器语言")
	}

	tcpKP, ok := findKPByTitle(st, "TCP")
	if !ok {
		t.Fatalf("未找到 TCP 考点: %+v", st.KnowledgePoints)
	}
	st.SelectKP(tcpKP.ID)
	if st.SelectedKPID != tcpKP.ID || st.CurrentHintLevel != 0 {
		t.Fatalf("SelectKP 状态不符: selected=%q hint=%d", st.SelectedKPID, st.CurrentHintLevel)
	}

	// 2. 流式出题。
	before := invalidations.Load()
	st.AskQuestionAsync()
	settle(st)
	if invalidations.Load() <= before+5 {
		t.Fatalf("流式输出应触发多次界面刷新，实际增量 %d", invalidations.Load()-before)
	}
	if st.Busy {
		t.Fatal("出题完成后 Busy 应为 false")
	}
	msg := lastMessage(st)
	if msg.Role != "tutor" || !strings.Contains(msg.Body, "TCP") {
		t.Fatalf("考察题消息不符: %+v", msg)
	}
	if st.StreamingText != "" {
		t.Fatalf("归档后 StreamingText 应清空，实际 %q", st.StreamingText)
	}
	if len(st.Traces) == 0 {
		t.Fatal("出题后应记录 Harness 透视")
	}

	// 3. L1 提示：首轮泄题 → 护栏重写留痕。
	st.RequestHintAsync(1)
	settle(st)
	if st.CurrentHintLevel != 1 {
		t.Fatalf("CurrentHintLevel = %d, want 1", st.CurrentHintLevel)
	}
	hintMsg := lastMessage(st)
	if hintMsg.Role != "hint" {
		t.Fatalf("提示消息角色 = %q", hintMsg.Role)
	}
	if !strings.Contains(hintMsg.Badge, "rewritten") || !strings.Contains(hintMsg.Badge, "重写") {
		t.Fatalf("提示徽章应显示护栏重写动作: %q", hintMsg.Badge)
	}
	if strings.Contains(hintMsg.Body, "答案是") {
		t.Fatalf("护栏重写后的提示不应包含泄题句式: %q", hintMsg.Body)
	}
	traceText := st.LatestTraceText()
	if !strings.Contains(traceText, "护栏动作：rewritten") || !strings.Contains(traceText, "初始 1 / 最终 0") {
		t.Fatalf("透视文本未体现护栏重写留痕: %s", traceText)
	}

	// 4. 用过提示后答对：强锁盲区。
	st.AnswerInput = "客户端先发送 SYN 报文，服务端回复 SYN+ACK 报文，客户端再发送 ACK 报文。"
	st.SubmitAnswerAsync()
	settle(st)
	verdictMsg := lastMessage(st)
	if verdictMsg.Role != "verdict" {
		t.Fatalf("评分结果角色不符: %+v", verdictMsg)
	}
	for _, forbidden := range []string{"裁决：", "independent_mastery", "used_hint_L1", "要点命中", "已归档解决"} {
		if strings.Contains(verdictMsg.Body, forbidden) {
			t.Fatalf("主气泡不应输出技术细节 %q: %s", forbidden, verdictMsg.Body)
		}
	}
	if !strings.Contains(verdictMsg.Body, "本次使用了提示") {
		t.Fatalf("用过提示通过时应给出人话盲区说明: %s", verdictMsg.Body)
	}
	if !strings.Contains(st.StatusBanner, "used_hint_L1") && !strings.Contains(st.LatestTraceText(), "used_hint_L1") {
		t.Fatalf("状态栏或 Harness 透视应准确记录 used_hint_L1: banner=%q trace=%s", st.StatusBanner, st.LatestTraceText())
	}
	kpAfter, _ := st.SelectedKP()
	if kpAfter.Status != memory.StatusWeakness {
		t.Fatalf("用过提示后考点状态 = %q, want weakness", kpAfter.Status)
	}
	if len(st.Weaknesses) != 1 {
		t.Fatalf("活跃盲区数 = %d, want 1", len(st.Weaknesses))
	}
	weaknessID := st.Weaknesses[0].ID

	// 5. 专项复测：切回工作台、清零提示并自动出题。
	st.StartWeaknessRetestAsync(weaknessID)
	settle(st)
	if st.ActiveTab != TabWorkbench {
		t.Fatalf("复测后 ActiveTab = %q, want workbench", st.ActiveTab)
	}
	if st.ActiveSession == nil || st.ActiveSession.Mode != memory.SessionWeaknessRetest || st.ActiveSession.TargetKPID != tcpKP.ID {
		t.Fatalf("复测会话不符: %+v", st.ActiveSession)
	}
	if st.SelectedKPID != tcpKP.ID || st.CurrentHintLevel != 0 {
		t.Fatalf("复测定位不符: kp=%q hint=%d", st.SelectedKPID, st.CurrentHintLevel)
	}
	retestMsg := lastMessage(st)
	if retestMsg.Role != "tutor" || retestMsg.Title != "专项复测题" || retestMsg.Body == "" {
		t.Fatalf("复测未自动出题: %+v", retestMsg)
	}

	// 6. 零提示独立答对：掌握升级，活跃盲区清零并归档。
	st.AnswerInput = "三次握手用于确认双方收发能力正常，并同步初始序列号。"
	st.SubmitAnswerAsync()
	settle(st)
	kpMastered, _ := st.SelectedKP()
	if kpMastered.Status != memory.StatusMastered {
		t.Fatalf("复测后考点状态 = %q, want mastered", kpMastered.Status)
	}
	if len(st.Weaknesses) != 0 {
		t.Fatalf("复测通过后活跃盲区应清零，实际 %d", len(st.Weaknesses))
	}
	st.ShowResolvedWeaknesses = true
	st.RefreshWeaknesses()
	foundResolved := false
	for _, w := range st.Weaknesses {
		if w.ID == weaknessID && w.Status == memory.WeaknessResolved {
			foundResolved = true
		}
	}
	if !foundResolved {
		t.Fatalf("未找到已归档盲区: %+v", st.Weaknesses)
	}
	mastered, weakness, untested, total := st.KPProgress()
	if mastered < 1 || mastered+weakness+untested != total || total != len(st.KnowledgePoints) {
		t.Fatalf("KPProgress 不符: mastered=%d weakness=%d untested=%d total=%d", mastered, weakness, untested, total)
	}
	if st.StatusLabel(memory.StatusMastered) != "已掌握" || st.StatusLabel(memory.StatusWeakness) != "盲区" {
		t.Fatal("StatusLabel 中文标签不符")
	}

	// 7. 速查检索与导出。
	st.QuickRefQuery = "握手"
	st.QuickRefSubject = ""
	st.SearchQuickRef()
	if len(st.QuickRefCards) == 0 || st.SelectedCardID == "" {
		t.Fatalf("速查检索结果为空: %+v", st.QuickRefCards)
	}
	if _, ok := st.SelectedCard(); !ok {
		t.Fatal("SelectedCard 应返回当前卡片")
	}
	st.ExportSelectedQuickRef()
	if st.ErrorBanner != "" {
		t.Fatalf("导出速查卡失败: %s", st.ErrorBanner)
	}
	quickRefDir := filepath.Join(st.Cfg.NotesDir, "quickref")
	if _, err := os.Stat(quickRefDir); err != nil {
		t.Fatalf("速查卡导出目录未生成: %v", err)
	}

	// 8. 手动考点、启停与人工改判。
	beforeKPs := len(st.KnowledgePoints)
	st.AddManualKP("手动考点", "手动摘要", "L1")
	if len(st.KnowledgePoints) != beforeKPs+1 {
		t.Fatalf("手动新增考点失败: before=%d after=%d", beforeKPs, len(st.KnowledgePoints))
	}
	manualID := st.SelectedKPID
	st.ToggleKPEnabled(manualID, false)
	manualKP, _ := st.SelectedKP()
	if manualKP.Enabled {
		t.Fatal("ToggleKPEnabled(false) 未生效")
	}
	st.ManualOverrideKP(manualID, memory.StatusManualMastered, "人工确认掌握")
	manualKP, _ = st.SelectedKP()
	if manualKP.Status != memory.StatusManualMastered {
		t.Fatalf("人工改判未生效: %q", manualKP.Status)
	}

	// 9. Agent 规范保存与重新载入。
	specPath := filepath.Join(dir, "agent.md")
	st.Cfg.AgentSpecPath = specPath
	st.AgentSpecDraft = "# 自定义规范\n请先引导学习者定位原文，再逐步追问。"
	st.SaveAgentSpecDraft()
	savedSpec, err := os.ReadFile(specPath)
	if err != nil || string(savedSpec) != st.AgentSpecDraft {
		t.Fatalf("Agent 规范未写入磁盘: err=%v content=%q", err, string(savedSpec))
	}
	if !strings.Contains(st.AgentSpecStatus, "已加载") {
		t.Fatalf("AgentSpecStatus = %q", st.AgentSpecStatus)
	}
	if err := os.WriteFile(specPath, []byte("# 外部更新\n保持单步聚焦。"), 0o644); err != nil {
		t.Fatal(err)
	}
	st.ReloadAgentSpecDraft()
	if !strings.Contains(st.AgentSpecDraft, "外部更新") {
		t.Fatalf("ReloadAgentSpecDraft 未更新草稿: %q", st.AgentSpecDraft)
	}

	// 10. 规则包切换与自定义保存。
	st.SelectRulePack("feynman")
	if st.ActiveRulePack().ID != "feynman" || st.Cfg.ActivePackID != "feynman" {
		t.Fatalf("规则包切换失败: active=%q cfg=%q", st.ActiveRulePack().ID, st.Cfg.ActivePackID)
	}
	if !st.Cfg.EnableSemanticCheck {
		t.Fatal("费曼规则包应启用第二层语义复查")
	}
	st.CustomPackName = "源码边界"
	st.CustomPackDesc = "围绕边界条件追问"
	st.CustomPackPreset = "strict"
	st.CustomPackDirectives = "围绕源码实现追问边界输入与异常回退路径。"
	st.SaveCustomRulePack()
	if len(st.Cfg.CustomPacks) != 1 {
		t.Fatalf("自定义规则包数量 = %d, want 1", len(st.Cfg.CustomPacks))
	}
	custom := st.Cfg.CustomPacks[0]
	if st.ActiveRulePack().ID != custom.ID || st.Cfg.ActivePackID != custom.ID {
		t.Fatalf("自定义规则包未启用: active=%q custom=%q", st.ActiveRulePack().ID, custom.ID)
	}
	foundCustom := false
	for _, p := range st.AllPacks {
		if p.ID == custom.ID {
			foundCustom = true
		}
	}
	if !foundCustom {
		t.Fatal("AllPacks 未包含自定义规则包")
	}
	cfgData, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil || !strings.Contains(string(cfgData), "源码边界") {
		t.Fatalf("config.json 未持久化自定义规则包: err=%v", err)
	}
	if st.CustomPackName != "" || st.CustomPackDirectives != "" {
		t.Fatal("保存自定义规则包后表单应清空")
	}
	st.SetLayer2Semantic(false)
	if st.Cfg.EnableSemanticCheck {
		t.Fatal("SetLayer2Semantic(false) 未生效")
	}
	st.SetGuardPresetOverride("relaxed")
	if st.Cfg.GuardPresetOverride != "relaxed" {
		t.Fatalf("SetGuardPresetOverride 未生效: %q", st.Cfg.GuardPresetOverride)
	}
	st.SetGuardPresetOverride("invalid")
	if st.ErrorBanner == "" || st.Cfg.GuardPresetOverride != "relaxed" {
		t.Fatalf("非法护栏档位应报错且保持原值: err=%q preset=%q", st.ErrorBanner, st.Cfg.GuardPresetOverride)
	}
}

func TestFreeAskSelectionAndSaveWeakness(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()

	st.LoadSampleMaterialAsync()
	settle(st)
	st.EnableWebSearch = false

	text := st.SourceEditor.Buffer.String()
	needle := "TCP 建立连接"
	idx := strings.Index(text, needle)
	if idx < 0 {
		t.Fatalf("原文中未找到选区片段: %q", text)
	}
	st.SourceEditor.Select(idx, idx+len(needle))
	if got := st.SelectedEditorText(); got != needle {
		t.Fatalf("SelectedEditorText = %q, want %q", got, needle)
	}
	st.FreeAskQuestion = "三次握手为什么需要三次而不是两次？"
	st.FreeAskAsync()
	settle(st)
	reply := lastMessage(st)
	if reply.Role != "tutor" || reply.Body == "" {
		t.Fatalf("自由追问回复不符: %+v", reply)
	}
	before := len(st.Weaknesses)
	st.SaveFreeAskWeaknessAsync()
	settle(st)
	if len(st.Weaknesses) != before+1 {
		t.Fatalf("自由追问收进盲区失败: before=%d after=%d", before, len(st.Weaknesses))
	}
	if msg := lastMessage(st); !strings.Contains(msg.Title+msg.Body, "盲区") {
		t.Fatalf("收进盲区反馈消息不符: %+v", msg)
	}
}

func TestTextOnlyOpenAIImageImportShowsFriendlyError(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()

	st.Cfg.ProviderMode = "openai"
	st.Cfg.BaseURL = "http://127.0.0.1:1/v1"
	st.Cfg.Model = "text-only-model"
	st.Cfg.SupportsVision = "no"
	st.SaveSettings()
	if st.CurrentCapabilities().Vision {
		t.Fatal("纯文本 OpenAI 配置的 Vision 应为 false")
	}

	imgPath := writeTestPNG(t, dir)
	st.ImportFileAsync(imgPath)
	settle(st)
	if st.ErrorBanner == "" || !strings.Contains(st.ErrorBanner, "不支持") {
		t.Fatalf("纯文本模型导入图片应给出清晰多模态提示，实际 ErrorBanner=%q", st.ErrorBanner)
	}
	if st.Busy {
		t.Fatal("导入失败后 Busy 应为 false")
	}
	if len(st.Sources) != 0 {
		t.Fatalf("纯文本模型导入图片不应保存资料，实际 %d", len(st.Sources))
	}

	st.ErrorBanner = ""
	st.PasteClipboardImageAsync()
	if !strings.Contains(st.ErrorBanner, "不支持") {
		t.Fatalf("纯文本模型粘贴图片应立即提示不支持，实际 ErrorBanner=%q", st.ErrorBanner)
	}
}

func TestMockProviderImageImport(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()

	imgPath := writeTestPNG(t, dir)
	st.ImportFileAsync(imgPath)
	settle(st)
	if st.ErrorBanner != "" {
		t.Fatalf("Mock 导入图片失败: %s", st.ErrorBanner)
	}
	if len(st.Sources) != 1 {
		t.Fatalf("导入图片后资料数 = %d, want 1", len(st.Sources))
	}
	if st.SourceImage == nil {
		t.Fatal("导入图片后 SourceImage 应已解码")
	}
	if !strings.Contains(st.SourceImageInfo, "图片") {
		t.Fatalf("SourceImageInfo = %q", st.SourceImageInfo)
	}
	if len(st.KnowledgePoints) < 2 {
		t.Fatalf("图片素材抽取考点数 = %d, want >= 2", len(st.KnowledgePoints))
	}
}

func TestOpenAIModelsAutoFetchAndSelectModel(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"gateway-small"},{"id":"Qwen4-Max"}]}`)
	}))
	defer srv.Close()

	dir := t.TempDir()
	secrets := newMemorySecretStore()
	_ = secrets.Set(apiKeySecretKey, "sk-test")

	cfg := DefaultAppConfig(dir)
	cfg.ProviderMode = "openai"
	cfg.BaseURL = srv.URL + "/v1"
	cfg.Model = "gpt-4o"
	if err := SaveAppConfig(dir, cfg); err != nil {
		t.Fatalf("SaveAppConfig: %v", err)
	}

	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: secrets})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()
	st.WaitIdle()
	st.DrainPending()

	if gotPath != "/v1/models" {
		t.Fatalf("启动时应自动请求 /v1/models，实际 %q", gotPath)
	}
	if gotAuth != "Bearer sk-test" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if st.ModelsLoading {
		t.Fatal("拉取完成后 ModelsLoading 应为 false")
	}
	if strings.Join(st.AvailableModels, ",") != "Qwen4-Max,gateway-small" {
		t.Fatalf("AvailableModels = %v", st.AvailableModels)
	}
	if !strings.Contains(st.ModelsStatus, "已自动读取 2 个模型") {
		t.Fatalf("ModelsStatus = %q", st.ModelsStatus)
	}
	if st.Cfg.Model != "Qwen4-Max" {
		t.Fatalf("默认模型不在列表时应自动切换到首选模型，实际 %q", st.Cfg.Model)
	}
	loaded, err := LoadAppConfig(dir)
	if err != nil || loaded.Model != "Qwen4-Max" {
		t.Fatalf("自动切换模型应持久化: %+v, %v", loaded, err)
	}

	st.SelectModel("gateway-small")
	if st.Cfg.Model != "gateway-small" {
		t.Fatalf("SelectModel 未更新 Cfg.Model: %q", st.Cfg.Model)
	}
	if st.StatusBanner != "已切换模型：gateway-small" {
		t.Fatalf("StatusBanner = %q", st.StatusBanner)
	}
	loaded, _ = LoadAppConfig(dir)
	if loaded.Model != "gateway-small" {
		t.Fatalf("SelectModel 应持久化配置，实际 %q", loaded.Model)
	}

	// Mock 模式无需远程拉取。
	st.Cfg.ProviderMode = "mock"
	st.FetchModelsAsync()
	if st.ModelsStatus != "离线 Mock 模式无需拉取远程模型" {
		t.Fatalf("Mock 模式 ModelsStatus = %q", st.ModelsStatus)
	}
}

func TestPDFPreviewServer(t *testing.T) {
	dir := t.TempDir()
	pdfPath := filepath.Join(dir, "course.pdf")
	payload := []byte("%PDF-1.4\npreview-payload-bytes")
	if err := os.WriteFile(pdfPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	srv, err := newPDFPreviewServer()
	if err != nil {
		t.Fatalf("newPDFPreviewServer: %v", err)
	}
	defer srv.Close()
	if !strings.HasPrefix(srv.baseURL, "http://127.0.0.1:") {
		t.Fatalf("预览服务应仅监听 127.0.0.1，实际 %q", srv.baseURL)
	}

	if srv.Register("", pdfPath) != "" || srv.Register("empty", "") != "" {
		t.Fatal("空 sourceID 或空路径不应注册成功")
	}
	if srv.Register("missing", filepath.Join(dir, "missing.pdf")) != "" {
		t.Fatal("不存在的 PDF 不应注册成功")
	}
	txtPath := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(txtPath, []byte("txt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if srv.Register("txt", txtPath) != "" {
		t.Fatal("非 .pdf 文件不应注册成功")
	}
	if srv.URLFor("unregistered", 1) != "" {
		t.Fatal("未注册 sourceID 的 URLFor 应为空")
	}
	if base := srv.Register("src-1", pdfPath); base == "" {
		t.Fatal("合法 PDF 注册失败")
	}
	if got := srv.URLFor("src-1", 2); !strings.Contains(got, "?p=2#page=2") {
		t.Fatalf("URLFor 页码格式不符: %q", got)
	}
	if got := srv.URLFor("src-1", 0); !strings.Contains(got, "?p=1#page=1") {
		t.Fatalf("URLFor page<=0 应默认第 1 页: %q", got)
	}

	resp, err := http.Get(srv.URLFor("src-1", 1))
	if err != nil {
		t.Fatalf("GET pdf: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "inline") {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if !bytes.Equal(body, payload) {
		t.Fatalf("响应内容与文件不一致: %q", body)
	}

	// Range 分片加载。
	req, err := http.NewRequest(http.MethodGet, srv.URLFor("src-1", 1), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes=0-3")
	rangeResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rangeBody, _ := io.ReadAll(rangeResp.Body)
	rangeResp.Body.Close()
	if rangeResp.StatusCode != http.StatusPartialContent || string(rangeBody) != "%PDF" {
		t.Fatalf("Range 响应不符: status=%d body=%q", rangeResp.StatusCode, rangeBody)
	}

	for _, u := range []string{
		srv.baseURL + "/pdf/wrongtoken/src-1",
		srv.baseURL + "/pdf/" + srv.token + "/not-registered",
		srv.baseURL + "/pdf/" + srv.token + "/",
	} {
		resp, err := http.Get(u)
		if err != nil {
			t.Fatalf("GET %s: %v", u, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", u, resp.StatusCode)
		}
	}
}

func TestExtractPageNumber(t *testing.T) {
	cases := []struct {
		locator   string
		chunkPage int
		want      int
	}{
		{"4.2.1 多层感知机应用实践 / 第30-34页", 0, 30},
		{"第 12 页", 0, 12},
		{"p.8", 0, 8},
		{"page 15", 0, 15},
		{"任意定位串", 5, 5},
		{"无页码定位", 0, 1},
	}
	for _, tc := range cases {
		if got := extractPageNumber(tc.locator, tc.chunkPage); got != tc.want {
			t.Errorf("extractPageNumber(%q, %d) = %d, want %d", tc.locator, tc.chunkPage, got, tc.want)
		}
	}
}

func TestFormatVerdictBodyDoesNotLeakMissedAnswers(t *testing.T) {
	secret := "标准答案：1950 年某人提出某测试"
	feedback := "请补充缺失的思考维度并回看原文第 2 页。"
	res := pedagogy.AnswerResult{
		Verdict: guardrail.GradeVerdict{
			Passed: false, Score: 0.33, HitCount: 1, TotalCount: 3,
			MissedMustHit: []string{secret, "另一条标准答案全文"},
			Feedback:      feedback,
		},
		Outcome:    pedagogy.MasteryOutcome{NewStatus: memory.StatusWeakness, Reason: "rubric_miss"},
		WeaknessID: "9d01b0aaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}
	body := formatVerdictBody(res)
	if !strings.HasPrefix(body, feedback) {
		t.Fatalf("verdict body should lead with human feedback: %s", body)
	}
	if strings.Contains(body, secret) || strings.Contains(body, "另一条标准答案全文") {
		t.Fatalf("verdict body leaked missed must-hit answers: %s", body)
	}
	for _, forbidden := range []string{"要点命中", "裁决：", "rubric_miss", "independent_mastery", "已归档解决", "尚有"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("verdict body should not expose technical detail %q: %s", forbidden, body)
		}
	}
	if strings.Contains(body, "已记录盲区 ID：") || strings.Contains(body, res.WeaknessID) {
		t.Fatalf("verdict body should not expose raw weakness UUID: %s", body)
	}

	// 无反馈、无逐项清单时给出极简兜底文案。
	empty := pedagogy.AnswerResult{
		Verdict: guardrail.GradeVerdict{Passed: false},
		Outcome: pedagogy.MasteryOutcome{NewStatus: memory.StatusWeakness, Reason: "rubric_miss"},
	}
	if got := formatVerdictBody(empty); got != "尚未完整命中要点，可在右侧「Harness 透视」查看明细。" {
		t.Fatalf("未通过兜底文案不符: %q", got)
	}
	empty.Verdict.Passed = true
	empty.Outcome.NewStatus = memory.StatusMastered
	if got := formatVerdictBody(empty); got != "回答准确，已独立掌握。" {
		t.Fatalf("通过兜底文案不符: %q", got)
	}
}

func TestSubmitAnswerAsyncPassesHistoryWithoutDuplicatingCurrentAnswer(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()

	st.LoadSampleMaterialAsync()
	settle(st)
	tcpKP, ok := findKPByTitle(st, "TCP")
	if !ok {
		t.Fatalf("未找到 TCP 考点: %+v", st.KnowledgePoints)
	}
	st.SelectKP(tcpKP.ID)

	st.Messages = append(st.Messages,
		st.newMessage("tutor", "考察题", "历史考察题标记：请说明三次握手的作用。", "出题"),
		st.newMessage("system", "系统消息", "系统噪声不应进入历史", ""),
		st.newMessage("hint", "L1 提示", "历史提示标记：回看原文第一段。", ""),
		st.newMessage("verdict", "评分结果", "历史评分噪声不应进入历史", ""),
	)
	history := st.buildContextHistory()
	if len(history) != 2 {
		t.Fatalf("buildContextHistory 应仅保留 tutor/hint/user 消息，实际 %d: %+v", len(history), history)
	}
	for _, turn := range history {
		if turn.Role != "assistant" {
			t.Fatalf("tutor/hint 应映射为 assistant 角色: %+v", turn)
		}
	}

	var mu sync.Mutex
	var captured []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		if captured == nil {
			captured = body
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"{\"items\":[{\"seq\":1,\"criterion\":\"c1\",\"hit\":true,\"evidence\":\"e1\"},{\"seq\":2,\"criterion\":\"c2\",\"hit\":true,\"evidence\":\"e2\"},{\"seq\":3,\"criterion\":\"c3\",\"hit\":true,\"evidence\":\"e3\"}],\"feedback\":\"回答覆盖主要要点。\"}"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	st.Cfg.ProviderMode = "openai"
	st.Cfg.BaseURL = srv.URL + "/v1"
	st.Cfg.Model = "test-model"
	st.Cfg.SupportsVision = "no"
	if err := st.ReloadHarness(); err != nil {
		t.Fatalf("ReloadHarness: %v", err)
	}

	const answerMarker = "当前作答唯一标记XYZ"
	st.AnswerInput = answerMarker
	st.SubmitAnswerAsync()
	settle(st)
	if st.ErrorBanner != "" {
		t.Fatalf("SubmitAnswerAsync 出错: %s", st.ErrorBanner)
	}

	mu.Lock()
	raw := append([]byte(nil), captured...)
	mu.Unlock()
	if len(raw) == 0 {
		t.Fatal("未捕获到评分请求")
	}
	var payload struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("解析评分请求失败: %v body=%s", err, raw)
	}
	var all strings.Builder
	for _, m := range payload.Messages {
		all.WriteString(m.Content)
		all.WriteString("\n")
	}
	text := all.String()
	if !strings.Contains(text, "历史考察题标记：请说明三次握手的作用。") {
		t.Fatalf("评分请求未包含出题历史: %s", text)
	}
	if !strings.Contains(text, "历史提示标记：回看原文第一段。") {
		t.Fatalf("评分请求未包含提示历史: %s", text)
	}
	if strings.Contains(text, "系统噪声不应进入历史") || strings.Contains(text, "历史评分噪声不应进入历史") {
		t.Fatalf("评分请求不应包含 system/verdict 消息: %s", text)
	}
	if got := strings.Count(text, answerMarker); got != 1 {
		t.Fatalf("当前作答应仅出现 1 次（不得同时进入 History 与 Answer），实际 %d 次: %s", got, text)
	}
}

func TestPDFPreviewImportAndKPPageSync(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()

	pdfPath := writeTestPDF(t, dir)
	st.ImportFileAsync(pdfPath)
	settle(st)
	if st.ErrorBanner != "" {
		t.Fatalf("导入 PDF 失败: %s", st.ErrorBanner)
	}
	if len(st.Sources) != 1 {
		t.Fatalf("资料数 = %d, want 1", len(st.Sources))
	}
	if !st.PDFFileAvailable || st.PDFViewMode != "pdf" || st.PDFPage < 1 {
		t.Fatalf("PDF 预览状态不符: available=%v mode=%q page=%d", st.PDFFileAvailable, st.PDFViewMode, st.PDFPage)
	}
	if st.PDFWebView != nil {
		t.Fatal("无窗口测试不应创建 WebView")
	}
	if len(st.KnowledgePoints) > 0 {
		st.SelectKP(st.KnowledgePoints[0].ID)
		if st.PDFPage < 1 {
			t.Fatalf("SelectKP 后 PDFPage = %d", st.PDFPage)
		}
	}

	st.AddManualKP("第二页考点", "摘要", "4.2.1 多层感知机应用实践 / 第 2 页")
	manualID := st.SelectedKPID
	st.PDFPage = 1
	st.SelectKP(manualID)
	if st.PDFPage != 2 {
		t.Fatalf("SelectKP 未自动定位到第 2 页: PDFPage=%d", st.PDFPage)
	}
	if st.ErrorBanner != "" {
		t.Fatalf("SelectKP 出错: %s", st.ErrorBanner)
	}

	st.SetPDFViewMode("text")
	if st.PDFViewMode != "text" {
		t.Fatalf("SetPDFViewMode(text) 失败: %q", st.PDFViewMode)
	}
	st.SetPDFViewMode("pdf")
	if st.PDFViewMode != "pdf" || !st.PDFFileAvailable || st.PDFPage != 2 {
		t.Fatalf("切回 PDF 视图状态不符: mode=%q available=%v page=%d", st.PDFViewMode, st.PDFFileAvailable, st.PDFPage)
	}
	st.JumpPDFPage(0)
	if st.PDFPage != 1 {
		t.Fatalf("JumpPDFPage(0) 应置为 1，实际 %d", st.PDFPage)
	}

	// 切换到非 PDF 资料时清空可用标记。
	st.LoadSampleMaterialAsync()
	settle(st)
	if st.PDFFileAvailable {
		t.Fatal("非 PDF 资料不应保持 PDFFileAvailable=true")
	}
}

func TestFormatVerdictBodyRendersChecklistWithoutLeakingExpected(t *testing.T) {
	res := pedagogy.AnswerResult{
		Verdict: guardrail.GradeVerdict{
			Passed: false, Score: 1.0 / 3.0, HitCount: 1, TotalCount: 3,
			Feedback: "你答对了举办地，继续补全其余要点。",
			ItemResults: []guardrail.RubricItemResult{
				{Seq: 1, Ask: "研讨会举办地", Criterion: "达特茅斯学院", Hit: true, Credit: 1.0, MustHit: true},
				{Seq: 2, Ask: "首次举办年份", Criterion: "1956年", Hit: false, Credit: 0.0, MustHit: true},
				{Seq: 3, Ask: "会议主题", Criterion: "人工智能", Hit: false, Credit: 0.5, MustHit: false},
			},
		},
		Outcome:  pedagogy.MasteryOutcome{NewStatus: memory.StatusWeakness, Reason: "rubric_miss", RecordWeakness: true},
		CanRetry: true,
	}
	body := formatVerdictBody(res)
	for _, want := range []string{
		"- ✅ 研讨会举办地（已命中）",
		"- ❌ 首次举办年份（未完整答出）",
		"- ◐ 会议主题（部分命中，可再补全细节）",
		"补答 1 次（已 ✅ 项自动保留，无需重打）",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("verdict body missing %q: %s", want, body)
		}
	}
	for _, forbidden := range []string{"要点命中", "裁决：", "rubric_miss", "independent_mastery", "已归档解决"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("verdict body should not expose technical detail %q: %s", forbidden, body)
		}
	}
	for _, leak := range []string{"达特茅斯学院", "1956年", "人工智能"} {
		if strings.Contains(body, leak) {
			t.Fatalf("verdict body leaked expected answer %q: %s", leak, body)
		}
	}

	kept := res
	kept.CanRetry = false
	kept.IsRetry = true
	kept.Verdict.Passed = true
	kept.Outcome.Reason = "passed_on_retry"
	kept.Verdict.ItemResults = []guardrail.RubricItemResult{
		{Seq: 1, Ask: "研讨会举办地", Criterion: "达特茅斯学院", Hit: true, Credit: 1.0, Evidence: "首轮已命中（自动保留）", MustHit: true},
		{Seq: 2, Ask: "首次举办年份", Criterion: "1956年", Hit: true, Credit: 1.0, MustHit: true},
	}
	keptBody := formatVerdictBody(kept)
	if !strings.Contains(keptBody, "- ✅ 研讨会举办地（首轮已命中）") ||
		!strings.Contains(keptBody, "补答已全对，已记入盲区清单，后续可一键复测拿「独立掌握」。") {
		t.Fatalf("retry verdict body missing preserved mark/warm feedback: %s", keptBody)
	}
	if strings.Contains(keptBody, "裁决：") || strings.Contains(keptBody, "passed_on_retry") || strings.Contains(keptBody, "要点命中") {
		t.Fatalf("retry verdict body should not expose technical detail: %s", keptBody)
	}
	if strings.Contains(keptBody, "达特茅斯学院") || strings.Contains(keptBody, "1956年") {
		t.Fatalf("retry verdict body leaked expected answer: %s", keptBody)
	}
}

func TestControllerRetryFlowPartialThenRetry(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()

	st.LoadSampleMaterialAsync()
	settle(st)
	tcpKP, ok := findKPByTitle(st, "TCP")
	if !ok {
		t.Fatalf("未找到 TCP 考点: %+v", st.KnowledgePoints)
	}
	st.SelectKP(tcpKP.ID)
	st.AskQuestionAsync()
	settle(st)
	if len(st.ActiveCheckItems) != 2 || st.PendingRetry {
		t.Fatalf("出题后应锁定 check_items: items=%+v pending=%v", st.ActiveCheckItems, st.PendingRetry)
	}
	questionMsg := lastMessage(st)
	if !strings.Contains(questionMsg.Body, "（ ？ ）") || strings.Contains(questionMsg.Body, "{") || strings.Contains(questionMsg.Body, "check_items") {
		t.Fatalf("考察题消息应只展示干净题干: %+v", questionMsg)
	}

	// 首轮部分答对：开启补答，展示逐项 ✅/❌ 且不泄露 expected。
	st.AnswerInput = "只答第一点：客户端发送 SYN 报文"
	st.SubmitAnswerAsync()
	settle(st)
	if !st.PendingRetry || len(st.RetryPassedSeqs) != 1 || st.RetryPassedSeqs[0] != 1 {
		t.Fatalf("首轮未全对应开启补答: pending=%v passed=%v", st.PendingRetry, st.RetryPassedSeqs)
	}
	firstBody := lastMessage(st).Body
	for _, want := range []string{"- ✅ 核心机制（已命中）", "- ❌ 实际作用（未完整答出）", "补答 1 次"} {
		if !strings.Contains(firstBody, want) {
			t.Fatalf("首轮评分正文缺少 %q: %s", want, firstBody)
		}
	}
	for _, leak := range []string{"围绕「TCP 三次握手」的核心机制与关键条件", "结合原文说明「TCP 三次握手」在实际场景中的关键作用"} {
		if strings.Contains(firstBody, leak) {
			t.Fatalf("首轮评分正文泄露隐藏参考答案: %s", firstBody)
		}
	}
	if len(st.Weaknesses) != 1 {
		t.Fatalf("首轮未全对应记 1 条活跃盲区，实际 %d", len(st.Weaknesses))
	}
	weaknessID := st.Weaknesses[0].ID

	// 第 2 轮只补答漏项：保留首轮 ✅ 项，补答全对记为 passed_on_retry 且不重复插盲区。
	st.AnswerInput = "确认双方收发能力正常，并同步初始序列号。"
	st.SubmitAnswerAsync()
	settle(st)
	if st.PendingRetry || len(st.RetryPassedSeqs) != 0 {
		t.Fatalf("补答通过后应关闭补答: pending=%v passed=%v", st.PendingRetry, st.RetryPassedSeqs)
	}
	retryBody := lastMessage(st).Body
	for _, want := range []string{"- ✅ 核心机制（首轮已命中）", "- ✅ 实际作用（已命中）", "补答已全对"} {
		if !strings.Contains(retryBody, want) {
			t.Fatalf("补答正文缺少 %q: %s", want, retryBody)
		}
	}
	for _, forbidden := range []string{"裁决：", "passed_on_retry", "independent_mastery", "要点命中", "已归档解决"} {
		if strings.Contains(retryBody, forbidden) {
			t.Fatalf("补答主气泡不应输出技术细节 %q: %s", forbidden, retryBody)
		}
	}
	if !strings.Contains(st.LatestTraceText(), "passed_on_retry") {
		t.Fatalf("Harness 透视应记录 passed_on_retry: %s", st.LatestTraceText())
	}
	if len(st.Weaknesses) != 1 || st.Weaknesses[0].ID != weaknessID {
		t.Fatalf("补答后不应重复插入盲区: before=%q after=%+v", weaknessID, st.Weaknesses)
	}
	foundRetryMsg := false
	for i := len(st.Messages) - 1; i >= 0; i-- {
		if st.Messages[i].Role == "user" && st.Messages[i].Title == "补答" {
			foundRetryMsg = true
			break
		}
	}
	if !foundRetryMsg {
		t.Fatal("第 2 轮用户消息标题应为「补答」")
	}
	kpAfter, _ := st.SelectedKP()
	if kpAfter.Status != memory.StatusWeakness {
		t.Fatalf("补答通过仍应保持盲区状态，实际 %q", kpAfter.Status)
	}
}

const secondMaterialMarkdown = `# 操作系统基础

本资料介绍进程调度与虚拟内存两个主题。

## 进程调度

时间片轮转调度让每个就绪进程轮流使用 CPU 时间片，保证公平性。

## 虚拟内存

虚拟内存通过页表把逻辑地址映射到物理页框，并由缺页中断按需换入页面。
`

func TestSourceSessionsIsolationAndRestartRecovery(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()

	// 资料 A：导入并完成一轮考察题作答。
	st.LoadSampleMaterialAsync()
	settle(st)
	sourceA := st.SelectedSourceID
	if sourceA == "" || st.ActiveSession == nil {
		t.Fatalf("资料 A 导入状态不符: source=%q session=%+v", sourceA, st.ActiveSession)
	}
	sessionA := st.ActiveSession.ID
	tcpKP, ok := findKPByTitle(st, "TCP")
	if !ok {
		t.Fatalf("未找到 TCP 考点: %+v", st.KnowledgePoints)
	}
	st.SelectKP(tcpKP.ID)
	st.AskQuestionAsync()
	settle(st)
	st.AnswerInput = "客户端发送 SYN，服务端回复 SYN+ACK，客户端再发送 ACK 确认。"
	st.SubmitAnswerAsync()
	settle(st)
	aCount := len(st.Messages)
	if aCount < 3 {
		t.Fatalf("资料 A 对话消息不足: %d", aCount)
	}
	aQuestion := ""
	for i := range st.Messages {
		m := &st.Messages[i]
		if m.Role == "tutor" && m.Title == "考察题" {
			aQuestion = m.Body
		}
	}
	if !strings.Contains(aQuestion, "TCP") {
		t.Fatalf("资料 A 考察题未记录: %q", aQuestion)
	}

	// 资料 B：导入后应有独立的新会话与干净对话。
	st.importBytesAsync("第二份资料.md", []byte(secondMaterialMarkdown), "正在导入第二份资料…")
	settle(st)
	sourceB := st.SelectedSourceID
	if sourceB == "" || sourceB == sourceA {
		t.Fatalf("资料 B 未正确选中: A=%q B=%q", sourceA, sourceB)
	}
	if st.ActiveSession == nil || st.ActiveSession.ID == sessionA {
		t.Fatalf("资料 B 应使用独立新会话: %+v", st.ActiveSession)
	}
	sessionB := st.ActiveSession.ID
	if len(st.SourceSessions) == 0 || st.SourceSessions[0].ID != sessionB {
		t.Fatalf("资料 B SourceSessions 未刷新: %+v", st.SourceSessions)
	}
	for i := range st.Messages {
		m := &st.Messages[i]
		if strings.Contains(m.Body, aQuestion) || strings.Contains(m.Body, "TCP") {
			t.Fatalf("资料 B 对话串入了资料 A 的内容: %+v", m)
		}
	}

	// 切回资料 A：恢复 A 的完整对话。
	st.SelectSource(sourceA)
	if st.ActiveSession == nil || st.ActiveSession.ID != sessionA {
		t.Fatalf("切回资料 A 未恢复原会话: %+v", st.ActiveSession)
	}
	if len(st.SourceSessions) == 0 || st.SourceSessions[0].ID != sessionA {
		t.Fatalf("切回资料 A SourceSessions 不符: %+v", st.SourceSessions)
	}
	if len(st.Messages) != aCount {
		t.Fatalf("切回资料 A 消息数 = %d, want %d", len(st.Messages), aCount)
	}
	foundQuestion, foundVerdict := false, false
	for i := range st.Messages {
		m := &st.Messages[i]
		if m.Role == "tutor" && m.Title == "考察题" && strings.Contains(m.Body, "TCP") {
			foundQuestion = true
		}
		if m.Role == "verdict" && m.Title == "评分结果" {
			foundVerdict = true
		}
	}
	if !foundQuestion || !foundVerdict {
		t.Fatalf("资料 A 对话未完整恢复: question=%v verdict=%v", foundQuestion, foundVerdict)
	}

	// 关闭并重新打开同一配置目录：从 SQLite events 还原资料 A 历史。
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	st2, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState(restart): %v", err)
	}
	defer st2.Close()
	st2.SelectSource(sourceA)
	if st2.ActiveSession == nil || st2.ActiveSession.ID != sessionA {
		t.Fatalf("重启后未恢复资料 A 会话: %+v", st2.ActiveSession)
	}
	foundQuestion, foundVerdict, foundAnswer := false, false, false
	for i := range st2.Messages {
		m := &st2.Messages[i]
		switch {
		case m.Role == "tutor" && m.Title == "考察题" && strings.Contains(m.Body, "TCP"):
			foundQuestion = true
		case m.Role == "verdict" && m.Title == "评分结果" && strings.Contains(m.Body, "回答覆盖了主要评分要点"):
			foundVerdict = true
		case m.Role == "user" && m.Title == "我的作答":
			foundAnswer = true
		}
	}
	if !foundQuestion || !foundVerdict || !foundAnswer {
		t.Fatalf("重启后 SQLite events 还原不完整: question=%v verdict=%v answer=%v messages=%+v",
			foundQuestion, foundVerdict, foundAnswer, st2.Messages)
	}
	if len(st2.ActiveCheckItems) != 0 || st2.PendingRetry {
		t.Fatalf("已结束传统题重启恢复后不应残留评分键: items=%d pending=%v", len(st2.ActiveCheckItems), st2.PendingRetry)
	}

	st2.SelectKP(tcpKP.ID)
	st2.AskQuestionAsync()
	settle(st2)
	if err := st2.Close(); err != nil {
		t.Fatalf("Close(st2): %v", err)
	}
	st3, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState(restart 2): %v", err)
	}
	defer st3.Close()
	st3.SelectSource(sourceA)
	if len(st3.ActiveCheckItems) == 0 {
		t.Fatal("未完成传统题重启恢复后应恢复 ActiveCheckItems")
	}
}

func TestStartNewSourceSessionAndSelectSession(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()

	st.LoadSampleMaterialAsync()
	settle(st)
	if st.ActiveSession == nil {
		t.Fatal("导入后未创建学习会话")
	}
	session1 := st.ActiveSession.ID
	tcpKP, ok := findKPByTitle(st, "TCP")
	if !ok {
		t.Fatalf("未找到 TCP 考点: %+v", st.KnowledgePoints)
	}
	st.SelectKP(tcpKP.ID)
	st.AskQuestionAsync()
	settle(st)
	originalCount := len(st.Messages)
	if originalCount < 2 || len(st.ActiveCheckItems) == 0 {
		t.Fatalf("旧会话状态不符: messages=%d checkItems=%d", originalCount, len(st.ActiveCheckItems))
	}

	st.StartNewSourceSession("")
	if st.ActiveSession == nil || st.ActiveSession.ID == session1 {
		t.Fatalf("StartNewSourceSession 未创建新会话: %+v", st.ActiveSession)
	}
	session2 := st.ActiveSession.ID
	if len(st.Messages) != 0 || st.PendingRetry || len(st.RetryPassedSeqs) != 0 || len(st.ActiveCheckItems) != 0 ||
		st.CurrentHintLevel != 0 || st.StreamingText != "" || st.AnswerInput != "" {
		t.Fatalf("新会话主画布未清空: messages=%d pending=%v items=%d hint=%d streaming=%q answer=%q",
			len(st.Messages), st.PendingRetry, len(st.ActiveCheckItems), st.CurrentHintLevel, st.StreamingText, st.AnswerInput)
	}
	if st.ActiveTab != TabWorkbench || st.StatusBanner != "已开启新对话" {
		t.Fatalf("新会话导航/状态不符: tab=%q banner=%q", st.ActiveTab, st.StatusBanner)
	}
	if len(st.SourceSessions) != 2 || st.SourceSessions[0].ID != session2 || st.SourceSessions[1].ID != session1 {
		t.Fatalf("SourceSessions 排序不符: %+v", st.SourceSessions)
	}

	st.SelectSession(session1)
	if st.ActiveSession == nil || st.ActiveSession.ID != session1 {
		t.Fatalf("SelectSession 未切换回旧会话: %+v", st.ActiveSession)
	}
	if len(st.Messages) != originalCount {
		t.Fatalf("SelectSession 恢复消息数 = %d, want %d", len(st.Messages), originalCount)
	}
	foundQuestion := false
	for i := range st.Messages {
		m := &st.Messages[i]
		if m.Role == "tutor" && m.Title == "考察题" && strings.Contains(m.Body, "TCP") {
			foundQuestion = true
		}
	}
	if !foundQuestion {
		t.Fatalf("SelectSession 未找回原考察题: %+v", st.Messages)
	}
	if len(st.ActiveCheckItems) == 0 {
		t.Fatal("SelectSession 应恢复 ActiveCheckItems")
	}
	if st.ActiveTab != TabWorkbench || st.StatusBanner != "已切换至历史对话" {
		t.Fatalf("SelectSession 导航/状态不符: tab=%q banner=%q", st.ActiveTab, st.StatusBanner)
	}
}

func TestFreeAskWithoutExcerptAndOffTopicExcludedFromHistory(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()
	st.EnableWebSearch = false

	st.LoadSampleMaterialAsync()
	settle(st)
	if got := strings.TrimSpace(st.SelectedEditorText()); got != "" || strings.TrimSpace(st.FreeAskExcerpt) != "" {
		t.Fatalf("测试前置应无选中片段: selection=%q excerpt=%q", got, st.FreeAskExcerpt)
	}

	var invalidations atomic.Int32
	st.SetInvalidate(func() { invalidations.Add(1) })
	before := invalidations.Load()
	st.FreeAskQuestion = "TCP 三次握手为什么不是两次？"
	st.FreeAskAsync()
	settle(st)
	if st.ErrorBanner != "" {
		t.Fatalf("无片段自由追问不应报错: %s", st.ErrorBanner)
	}
	if st.FreeAskQuestion != "" {
		t.Fatalf("提交后应清空 FreeAskQuestion: %q", st.FreeAskQuestion)
	}
	if invalidations.Load() <= before+5 {
		t.Fatalf("自由追答应流式触发多次界面刷新，实际增量 %d", invalidations.Load()-before)
	}
	reply := lastMessage(st)
	if reply.Role != "tutor" || reply.Title != "自由追问" || reply.Badge != "" || reply.SkipHistory {
		t.Fatalf("正常自由追问回复不符: %+v", reply)
	}
	if !strings.Contains(reply.Body, "理论要点") || !strings.Contains(reply.Body, "```go") {
		t.Fatalf("离线 Mock 应返回理论 + 代码示例解释: %s", reply.Body)
	}
	foundNormalInHistory := false
	for _, turn := range st.buildContextHistory() {
		if strings.Contains(turn.Content, "为什么不是两次") {
			foundNormalInHistory = true
		}
	}
	if !foundNormalInHistory {
		t.Fatal("正常自由追问应进入学习上下文历史")
	}

	// 通过 OpenAI 兼容桩模拟模型输出 [偏题提示]。
	content := "[偏题提示] 这个问题与当前资料无关，建议回到计算机网络主题继续学习。"
	payload, err := json.Marshal(map[string]any{
		"choices": []map[string]any{{
			"message":       map[string]any{"role": "assistant", "content": content},
			"finish_reason": "stop",
		}},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	st.Cfg.ProviderMode = "openai"
	st.Cfg.BaseURL = srv.URL + "/v1"
	st.Cfg.Model = "test-model"
	st.Cfg.SupportsVision = "no"
	if err := st.ReloadHarness(); err != nil {
		t.Fatalf("ReloadHarness: %v", err)
	}

	st.FreeAskQuestion = "帮我写一张周末请假条"
	st.FreeAskAsync()
	settle(st)
	if st.ErrorBanner != "" {
		t.Fatalf("偏题自由追问出错: %s", st.ErrorBanner)
	}
	n := len(st.Messages)
	if n < 2 {
		t.Fatalf("偏题自由追问消息不足: %d", n)
	}
	offUser := &st.Messages[n-2]
	offReply := &st.Messages[n-1]
	if offUser.Role != "user" || offUser.Title != "自由追问" || !offUser.SkipHistory {
		t.Fatalf("偏题用户消息应标记 SkipHistory: %+v", offUser)
	}
	if offReply.Role != "tutor" || offReply.Title != "自由追问" || !offReply.SkipHistory || offReply.Badge != "偏题提示" {
		t.Fatalf("偏题回复标记不符: %+v", offReply)
	}
	if strings.Contains(offReply.Body, "[偏题提示]") {
		t.Fatalf("偏题回复不应保留原始前缀: %s", offReply.Body)
	}
	if !strings.Contains(offReply.Body, "超出当前资料范围") {
		t.Fatalf("偏题回复缺少轻提示: %s", offReply.Body)
	}
	for _, turn := range st.buildContextHistory() {
		if strings.Contains(turn.Content, "周末请假条") || strings.Contains(turn.Content, "与当前资料无关") {
			t.Fatalf("偏题对话不应进入下一轮上下文历史: %+v", turn)
		}
	}
}

func TestStartupWithUTF8BOMConfig(t *testing.T) {
	dir := t.TempDir()
	path := configFilePath(dir)
	data := []byte("\ufeff{\r\n  \"provider_mode\":\"mock\", \"dark_mode\":false, \"model\":\"示例\ufeff模型\"\r\n}\r\n")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if st.Cfg.DarkMode || st.Cfg.Model != "示例\ufeff模型" || st.Cfg.WebSearchProvider != "auto" {
		t.Fatal("启动时未保留原有设置或旧配置默认值")
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("加载配置不应改写原文件: %v", err)
	}
}

func TestLoadAppConfigRejectsMalformedBOMConfig(t *testing.T) {
	dir := t.TempDir()
	for _, data := range []string{"\ufeff", "\ufeff{", "\ufeff\ufeff{}", "\ufeff{\"dark_mode\":\"false\"}"} {
		if err := os.WriteFile(configFilePath(dir), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadAppConfig(dir); err == nil {
			t.Errorf("accepted invalid config %q", data)
		}
	}
}

func TestWebSearchConfigAndSecretBoundary(t *testing.T) {
	// 旧配置兼容：缺少联网字段时默认开启 auto。
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"provider_mode":"mock"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	legacy, err := LoadAppConfig(dir)
	if err != nil {
		t.Fatalf("LoadAppConfig(legacy): %v", err)
	}
	if !legacy.WebSearchEnabled || legacy.WebSearchProvider != "auto" {
		t.Fatalf("旧配置兼容默认值不符: %+v", legacy)
	}
	norm := normalizeAppConfig(AppConfig{ProviderMode: "mock"}, dir)
	if !norm.WebSearchEnabled || norm.WebSearchProvider != "auto" {
		t.Fatalf("normalizeConfig 空 provider 应回退 auto 并开启: %+v", norm)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"provider_mode":"mock","web_search_provider":"off","web_search_enabled":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	offCfg, err := LoadAppConfig(dir)
	if err != nil {
		t.Fatalf("LoadAppConfig(off): %v", err)
	}
	if offCfg.WebSearchProvider != "off" || offCfg.WebSearchEnabled {
		t.Fatalf("provider=off 应关闭联网: %+v", offCfg)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"provider_mode":"mock","web_search_provider":"bogus","web_search_enabled":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	badCfg, err := LoadAppConfig(dir)
	if err != nil {
		t.Fatalf("LoadAppConfig(invalid): %v", err)
	}
	if badCfg.WebSearchProvider != "auto" {
		t.Fatalf("非法 provider 应回退 auto: %+v", badCfg)
	}
	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}

	secrets := newMemorySecretStore()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: secrets})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	if !st.EnableWebSearch || !st.Cfg.WebSearchEnabled || st.Cfg.WebSearchProvider != "auto" || st.WebSearchKeySaved {
		t.Fatalf("联网默认状态不符: enable=%v cfg=%+v saved=%v", st.EnableWebSearch, st.Cfg, st.WebSearchKeySaved)
	}
	secret := "tvly-test-secret-must-not-appear-in-config"
	st.WebSearchKeyInput = secret
	st.SaveSettings()
	if st.ErrorBanner != "" {
		t.Fatalf("SaveSettings: %s", st.ErrorBanner)
	}
	if !st.WebSearchKeySaved || st.WebSearchKeyInput != "" {
		t.Fatalf("保存搜索密钥后状态不符: saved=%v input=%q", st.WebSearchKeySaved, st.WebSearchKeyInput)
	}
	if got, err := secrets.Get(webSearchSecretKey); err != nil || got != secret {
		t.Fatalf("凭据存储中的搜索密钥不符: got=%q err=%v", got, err)
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("读取 config.json: %v", err)
	}
	if strings.Contains(string(data), secret) {
		t.Fatal("config.json 绝不应出现明文联网搜索密钥")
	}
	if !strings.Contains(string(data), `"web_search_provider": "auto"`) || !strings.Contains(string(data), `"web_search_enabled": true`) {
		t.Fatalf("config.json 应持久化联网搜索配置: %s", data)
	}
	st.Close()

	st2, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: secrets})
	if err != nil {
		t.Fatalf("NewAppState(restart): %v", err)
	}
	defer st2.Close()
	if !st2.WebSearchKeySaved || !st2.EnableWebSearch {
		t.Fatalf("重启后应恢复搜索密钥标记与联网开关: saved=%v enable=%v", st2.WebSearchKeySaved, st2.EnableWebSearch)
	}
	st2.ToggleWebSearch()
	if st2.EnableWebSearch || st2.Cfg.WebSearchEnabled {
		t.Fatalf("ToggleWebSearch 关闭未生效: enable=%v cfg=%v", st2.EnableWebSearch, st2.Cfg.WebSearchEnabled)
	}
	if loaded, err := LoadAppConfig(dir); err != nil || loaded.WebSearchEnabled {
		t.Fatalf("关闭联网应持久化: %+v err=%v", loaded, err)
	}
	st2.ToggleWebSearch()
	if !st2.EnableWebSearch || !st2.Cfg.WebSearchEnabled {
		t.Fatalf("ToggleWebSearch 开启未生效: enable=%v cfg=%v", st2.EnableWebSearch, st2.Cfg.WebSearchEnabled)
	}
	st2.ClearWebSearchKey()
	if st2.WebSearchKeySaved || st2.WebSearchKeyInput != "" {
		t.Fatalf("ClearWebSearchKey 后状态不符: saved=%v input=%q", st2.WebSearchKeySaved, st2.WebSearchKeyInput)
	}
	if got, _ := secrets.Get(webSearchSecretKey); got != "" {
		t.Fatalf("ClearWebSearchKey 后凭据应被清除: %q", got)
	}
	data, _ = os.ReadFile(cfgPath)
	if strings.Contains(string(data), secret) {
		t.Fatal("清除密钥后 config.json 仍不应出现明文密钥")
	}
}

func TestToggleDarkModePersistsImmediately(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()
	if !st.Cfg.DarkMode {
		t.Fatal("默认应为深色主题")
	}
	st.ToggleDarkMode()
	if st.Cfg.DarkMode {
		t.Fatal("ToggleDarkMode 后 DarkMode 应翻转为 false")
	}
	loaded, err := LoadAppConfig(dir)
	if err != nil {
		t.Fatalf("LoadAppConfig: %v", err)
	}
	if loaded.DarkMode {
		t.Fatalf("config.json 应已持久化 dark_mode=false: %+v", loaded)
	}
	st.ToggleDarkMode()
	loaded, _ = LoadAppConfig(dir)
	if !loaded.DarkMode {
		t.Fatalf("再次切换后应持久化 dark_mode=true: %+v", loaded)
	}
}

func TestDeleteKnowledgePointAndSource(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()

	st.LoadSampleMaterialAsync()
	settle(st)
	if len(st.Sources) != 1 || len(st.KnowledgePoints) < 2 {
		t.Fatalf("初始导入状态异常: sources=%d kps=%d", len(st.Sources), len(st.KnowledgePoints))
	}
	kpID := st.SelectedKPID
	st.PendingRetry = true
	st.RetryPassedSeqs = []int{1}
	st.ActiveCheckItems = []pedagogy.QuestionCheckItem{{Seq: 1, Ask: "要点"}}
	st.DeleteKnowledgePoint(kpID)
	if st.ErrorBanner != "" {
		t.Fatalf("DeleteKnowledgePoint 出错: %s", st.ErrorBanner)
	}
	if st.StatusBanner != "已删除考点" {
		t.Fatalf("StatusBanner = %q, want 已删除考点", st.StatusBanner)
	}
	for _, kp := range st.KnowledgePoints {
		if kp.ID == kpID {
			t.Fatalf("已删除考点仍在列表: %s", kpID)
		}
	}
	if st.SelectedKPID == kpID || st.SelectedKPID == "" {
		t.Fatalf("删除当前考点后应切到剩余第一个考点: %q", st.SelectedKPID)
	}
	if st.PendingRetry || len(st.RetryPassedSeqs) != 0 || len(st.ActiveCheckItems) != 0 {
		t.Fatalf("删除考点后应重置重试状态: pending=%v seqs=%v items=%d", st.PendingRetry, st.RetryPassedSeqs, len(st.ActiveCheckItems))
	}

	// 导入第二份资料后删除当前资料，应自动切到剩余第一份。
	st.importBytesAsync("第二份.md", []byte("# 操作系统\n\n## 死锁\n\n死锁需要互斥、占有并等待、不可抢占、循环等待四个条件。\n"), "正在导入…")
	settle(st)
	if len(st.Sources) != 2 {
		t.Fatalf("导入第二份后资料数 = %d, want 2", len(st.Sources))
	}
	firstSelected := st.SelectedSourceID
	st.DeleteSource(firstSelected)
	if st.ErrorBanner != "" {
		t.Fatalf("DeleteSource 出错: %s", st.ErrorBanner)
	}
	if st.StatusBanner != "已删除资料" {
		t.Fatalf("StatusBanner = %q, want 已删除资料", st.StatusBanner)
	}
	if len(st.Sources) != 1 || st.SelectedSourceID != st.Sources[0].ID {
		t.Fatalf("删除后应切到剩余资料: sources=%d selected=%q", len(st.Sources), st.SelectedSourceID)
	}
	if st.SelectedSourceID == firstSelected {
		t.Fatalf("SelectedSourceID 不应仍指向已删除资料")
	}

	// 删除最后一份资料后应清空工作台状态。
	lastID := st.SelectedSourceID
	st.DeleteSource(lastID)
	if len(st.Sources) != 0 {
		t.Fatalf("最后一份资料删除后 Sources 应为空: %+v", st.Sources)
	}
	if st.SelectedSourceID != "" || len(st.KnowledgePoints) != 0 || len(st.Messages) != 0 || len(st.SourceSessions) != 0 || st.ActiveSession != nil || st.PDFFileAvailable {
		t.Fatalf("删除最后一份资料后状态未清空: src=%q kps=%d msgs=%d sessions=%d active=%v pdf=%v",
			st.SelectedSourceID, len(st.KnowledgePoints), len(st.Messages), len(st.SourceSessions), st.ActiveSession, st.PDFFileAvailable)
	}
}

func buildTestDOCX(t *testing.T) []byte {
	t.Helper()
	doc := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
		`<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>计算机网络基础</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>TCP 建立连接需要三次握手：客户端发送 SYN，服务端回复 SYN+ACK，客户端再发送 ACK。</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:pStyle w:val="Heading2"/></w:pPr><w:r><w:t>DNS 解析过程</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>DNS 将域名解析为 IP 地址：浏览器先检查本地缓存，再依次询问根、顶级与权威域名服务器。</w:t></w:r></w:p>` +
		`</w:body></w:document>`
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"></Types>`,
		"word/document.xml":   doc,
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestImportFileAsyncDOCX(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()

	path := filepath.Join(dir, "notes.docx")
	if err := os.WriteFile(path, buildTestDOCX(t), 0o644); err != nil {
		t.Fatalf("写入 docx 失败: %v", err)
	}
	st.ImportFileAsync(path)
	settle(st)
	if st.ErrorBanner != "" {
		t.Fatalf("导入 docx 失败: %s", st.ErrorBanner)
	}
	if len(st.Sources) != 1 || st.Sources[0].SourceType != "docx" {
		t.Fatalf("docx 资料状态不符: %+v", st.Sources)
	}
	if len(st.Chunks) == 0 {
		t.Fatal("docx 导入后切片不应为空")
	}
	if len(st.KnowledgePoints) == 0 {
		t.Fatalf("docx 导入后应抽取考点: messages=%+v", st.Messages)
	}
}

func TestCapabilityPluginTrustGateAndPersistence(t *testing.T) {
	dir := t.TempDir()
	pluginDir := filepath.Join(dir, "plugins", "demo-plugin")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	manifest := "id: demo-plugin\nname: 演示插件\nversion: 0.1.0\nkind: exporter\ncommand: [\"go\", \"run\", \".\"]\n"
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("写入插件清单失败: %v", err)
	}
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()

	if len(st.PluginCatalog) == 0 {
		t.Fatal("PluginCatalog 应包含官方目录")
	}
	found := false
	for _, p := range st.CapabilityPlugins {
		if p.Manifest.ID == "demo-plugin" {
			found = true
			if p.Trusted || p.Enabled || p.CanExecute() {
				t.Fatalf("外部插件默认必须未信任且未启用: %+v", p)
			}
		}
	}
	if !found {
		t.Fatalf("未发现配置目录下的插件: %+v", st.CapabilityPlugins)
	}

	// 未信任时调用必须直接拒绝，不启动子进程。
	st.PingCapabilityPluginAsync("demo-plugin")
	if st.ErrorBanner == "" {
		t.Fatal("未信任插件调用应被拒绝并设置 ErrorBanner")
	}
	if st.Busy {
		t.Fatal("被拒绝的插件调用不应进入后台任务")
	}

	// 未信任时即使传 enabled=true 也必须强制不启用。
	st.SetPluginTrustAndEnable("demo-plugin", false, true)
	if st.ErrorBanner != "" {
		t.Fatalf("SetPluginTrustAndEnable 出错: %s", st.ErrorBanner)
	}
	loaded, err := LoadAppConfig(dir)
	if err != nil {
		t.Fatalf("LoadAppConfig: %v", err)
	}
	if loaded.TrustedPlugins["demo-plugin"] || loaded.EnabledPlugins["demo-plugin"] {
		t.Fatalf("未信任插件应持久化为未信任且未启用: %+v", loaded)
	}

	st.SetPluginTrustAndEnable("demo-plugin", true, true)
	loaded, err = LoadAppConfig(dir)
	if err != nil {
		t.Fatalf("LoadAppConfig: %v", err)
	}
	if !loaded.TrustedPlugins["demo-plugin"] || !loaded.EnabledPlugins["demo-plugin"] {
		t.Fatalf("信任并启用后应落盘: %+v", loaded)
	}
	for _, p := range st.CapabilityPlugins {
		if p.Manifest.ID == "demo-plugin" && (!p.Trusted || !p.Enabled || !p.CanExecute()) {
			t.Fatalf("内存中插件状态未同步: %+v", p)
		}
	}
}

func TestDeleteSourceRefreshesQuickRefCards(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()

	st.LoadSampleMaterialAsync()
	settle(st)
	sourceA := st.SelectedSourceID
	cardIDsA := map[string]bool{}
	for _, c := range st.QuickRefCards {
		if c.SourceID == sourceA {
			cardIDsA[c.ID] = true
		}
	}
	if len(cardIDsA) == 0 {
		t.Fatalf("资料 A 导入后应有速查卡: %+v", st.QuickRefCards)
	}

	st.importBytesAsync("第二份资料.md", []byte(secondMaterialMarkdown), "正在导入第二份资料…")
	settle(st)
	sourceB := st.SelectedSourceID
	if sourceB == "" || sourceB == sourceA {
		t.Fatalf("第二份资料未选中: A=%q B=%q", sourceA, sourceB)
	}

	st.DeleteSource(sourceA)
	if st.ErrorBanner != "" {
		t.Fatalf("DeleteSource 出错: %s", st.ErrorBanner)
	}
	for _, c := range st.QuickRefCards {
		if cardIDsA[c.ID] || c.SourceID == sourceA {
			t.Fatalf("删除资料后速查列表仍包含已删资料的卡片: %+v", c)
		}
	}
}

func TestCopiedOfficialPluginRunsOutsideRepoModule(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位测试文件路径")
	}
	srcDir := filepath.Join(filepath.Dir(thisFile), "..", "plugins", "anki-tsv-exporter")
	dir := t.TempDir()
	dstDir := filepath.Join(dir, "plugins", "anki-tsv-exporter")
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	for _, name := range []string{"main.go", "plugin.yaml", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(srcDir, name))
		if err != nil {
			t.Fatalf("读取官方插件文件 %s 失败: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dstDir, name), data, 0o644); err != nil {
			t.Fatalf("写入临时插件文件 %s 失败: %v", name, err)
		}
	}

	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()
	st.RefreshCapabilityPlugins()
	if _, ok := findCapabilityPlugin(st.CapabilityPlugins, "anki-tsv-exporter"); !ok {
		t.Fatalf("未发现复制到仓库外的官方插件: %+v", st.CapabilityPlugins)
	}
	st.SetPluginTrustAndEnable("anki-tsv-exporter", true, true)
	if st.ErrorBanner != "" {
		t.Fatalf("SetPluginTrustAndEnable 出错: %s", st.ErrorBanner)
	}
	st.PingCapabilityPluginAsync("anki-tsv-exporter")
	settle(st)
	if st.ErrorBanner != "" {
		t.Fatalf("仓库外复制插件探测失败: %s", st.ErrorBanner)
	}
	if !strings.Contains(st.PluginStatuses["anki-tsv-exporter"], "已连通") {
		t.Fatalf("插件连通状态不符: %q", st.PluginStatuses["anki-tsv-exporter"])
	}
}

func TestImportWarningsSurfacedInMessageAndBanner(t *testing.T) {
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
		Ingest: &ingest.Result{Source: src, Warnings: []string{"警告一", "警告二"}},
		Extraction: &knowledge.ExtractionResult{
			Source:   src,
			Warnings: []string{"警告二", "警告三"},
		},
	}
	st.finishImportInWorker(st.harness, outcome, nil)
	settle(st)
	if st.ErrorBanner != "" {
		t.Fatalf("导入完成不应报错: %s", st.ErrorBanner)
	}
	msg := lastMessage(st)
	if msg.Title != "资料已导入" || !strings.Contains(msg.Body, "《告警资料》") {
		t.Fatalf("导入消息不符: %+v", msg)
	}
	for _, want := range []string{"⚠️ 解析提示：", "- 警告一", "- 警告二", "- 警告三"} {
		if !strings.Contains(msg.Body, want) {
			t.Fatalf("导入消息缺少解析提示 %q: %s", want, msg.Body)
		}
	}
	if got := strings.Count(msg.Body, "警告二"); got != 1 {
		t.Fatalf("重复告警应去重，警告二出现 %d 次: %s", got, msg.Body)
	}
	if !strings.Contains(st.StatusBanner, "（含 3 条解析提示）") {
		t.Fatalf("StatusBanner 应附带解析提示计数: %q", st.StatusBanner)
	}
}

func TestCustomRulePackWeaknessNoteTemplate(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()

	// 非法模板语法应报错且不污染现有配置。
	st.CustomPackName = "非法模板包"
	st.CustomPackDesc = "包含非法模板语法"
	st.CustomPackDirectives = "请围绕原文提问。"
	st.CustomPackWeaknessTemplate = "{{if .Title"
	st.SaveCustomRulePack()
	if !strings.Contains(st.ErrorBanner, "盲区笔记模板无效") {
		t.Fatalf("非法模板应报错，实际 ErrorBanner=%q", st.ErrorBanner)
	}
	if len(st.Cfg.CustomPacks) != 0 {
		t.Fatalf("非法模板不应保存规则包，实际数量 %d", len(st.Cfg.CustomPacks))
	}
	if loaded, err := LoadAppConfig(dir); err != nil || len(loaded.CustomPacks) != 0 {
		t.Fatalf("非法模板不应落盘: packs=%d err=%v", len(loaded.CustomPacks), err)
	}

	// 合法模板保存后持久化、清空表单并生效于盲区文档。
	tmpl := "# 自定义盲区：{{.Title}}\n\n{{range $i, $w := .Items}}## {{inc $i}}. {{$w.Title}}\n- 原因：{{$w.Reason}}\n{{end}}"
	st.CustomPackName = "自定义盲区模板包"
	st.CustomPackDesc = "使用自定义盲区笔记"
	st.CustomPackDirectives = "请围绕原文提问。"
	st.CustomPackWeaknessTemplate = tmpl
	st.SaveCustomRulePack()
	if st.ErrorBanner != "" {
		t.Fatalf("合法模板保存失败: %s", st.ErrorBanner)
	}
	if len(st.Cfg.CustomPacks) != 1 {
		t.Fatalf("合法模板规则包数量 = %d, want 1", len(st.Cfg.CustomPacks))
	}
	if got := st.Cfg.CustomPacks[0].WeaknessNoteTemplate; got != tmpl {
		t.Fatalf("WeaknessNoteTemplate = %q, want %q", got, tmpl)
	}
	if st.CustomPackWeaknessTemplate != "" {
		t.Fatalf("保存后应清空输入字段，实际 %q", st.CustomPackWeaknessTemplate)
	}
	loaded, err := LoadAppConfig(dir)
	if err != nil {
		t.Fatalf("LoadAppConfig: %v", err)
	}
	if len(loaded.CustomPacks) != 1 || loaded.CustomPacks[0].WeaknessNoteTemplate != tmpl {
		t.Fatalf("自定义模板未持久化: %+v", loaded.CustomPacks)
	}

	// 触发盲区写入后，磁盘上的盲区文档应符合自定义模板格式。
	st.LoadSampleMaterialAsync()
	settle(st)
	tcpKP, ok := findKPByTitle(st, "TCP")
	if !ok {
		t.Fatalf("未找到 TCP 考点: %+v", st.KnowledgePoints)
	}
	st.SelectKP(tcpKP.ID)
	st.GiveUpAsync()
	settle(st)
	if st.ErrorBanner != "" {
		t.Fatalf("GiveUpAsync 出错: %s", st.ErrorBanner)
	}
	weakRoot := filepath.Join(st.Cfg.NotesDir, "weaknesses")
	var docPath string
	if err := filepath.Walk(weakRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && strings.HasSuffix(path, ".md") {
			docPath = path
		}
		return nil
	}); err != nil {
		t.Fatalf("遍历盲区目录失败: %v", err)
	}
	if docPath == "" {
		t.Fatalf("未生成盲区 Markdown 文档: %s", weakRoot)
	}
	data, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("读取盲区文档失败: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "# 自定义盲区：") || !strings.Contains(text, "## 1. TCP 三次握手") || !strings.Contains(text, "- 原因：") {
		t.Fatalf("盲区文档未按自定义模板渲染:\n%s", text)
	}
	if strings.Contains(text, "- 会话 ID：") {
		t.Fatalf("盲区文档不应使用默认模板格式:\n%s", text)
	}
}

func TestTrustedSearcherPluginMountedIntoGrounder(t *testing.T) {
	dir := t.TempDir()
	pluginDir := filepath.Join(dir, "plugins", "demo-searcher")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	manifest := "id: demo-searcher\nname: 演示搜索插件\nversion: 0.1.0\nkind: searcher\ncommand: [\"go\", \"run\", \".\"]\ntimeout_seconds: 20\n"
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("写入插件清单失败: %v", err)
	}
	src := `package main

import (
	"bufio"
	"encoding/json"
	"os"
)

type request struct {
	ID json.RawMessage ` + "`json:\"id\"`" + `
}

type result struct {
	Results []map[string]string ` + "`json:\"results\"`" + `
}

func main() {
	line, _ := bufio.NewReader(os.Stdin).ReadBytes('\n')
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		return
	}
	var id any = 1
	if len(req.ID) > 0 {
		_ = json.Unmarshal(req.ID, &id)
	}
	resp := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result": result{Results: []map[string]string{{
			"Title":   "外部搜索结果",
			"URL":     "https://custom.example.test/demo",
			"Snippet": "来自外部搜索插件",
			"Source":  "demo-searcher",
		}}},
	}
	_ = json.NewEncoder(os.Stdout).Encode(resp)
}
`
	if err := os.WriteFile(filepath.Join(pluginDir, "main.go"), []byte(src), 0o644); err != nil {
		t.Fatalf("写入插件源码失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "go.mod"), []byte("module aporis-plugin/demo-searcher\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatalf("写入插件 go.mod 失败: %v", err)
	}

	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	defer st.Close()

	if _, ok := findCapabilityPlugin(st.CapabilityPlugins, "demo-searcher"); !ok {
		t.Fatalf("启动时应发现已持久化的外部搜索插件: %+v", st.CapabilityPlugins)
	}

	cfg := grounding.DefaultConfig()
	// Provider=off 禁用内置搜索源，确保结果只可能来自外部插件。
	cfg.Provider = "off"
	cfg.Timeout = 20 * time.Second
	cfg.MaxResults = 3

	// 未信任时：buildGrounder 不应挂载外部插件。
	untrustedGrounder := st.buildGrounder(cfg)
	if untrustedGrounder == nil {
		t.Fatal("未信任插件场景 buildGrounder 不应返回 nil")
	}
	untrustedOut := untrustedGrounder.Ground(context.Background(), "测试")
	if len(untrustedOut.Results) != 0 || strings.Contains(untrustedOut.ContextText, "https://custom.example.test/demo") {
		t.Fatalf("未信任插件不应被挂载: %+v", untrustedOut)
	}

	// 信任并启用后：buildGrounder 自动挂载外部插件并返回其自定义 URL 与来源名。
	st.SetPluginTrustAndEnable("demo-searcher", true, true)
	if st.ErrorBanner != "" {
		t.Fatalf("SetPluginTrustAndEnable 出错: %s", st.ErrorBanner)
	}
	trustedGrounder := st.buildGrounder(cfg)
	if trustedGrounder == nil {
		t.Fatal("信任并启用后 buildGrounder 不应返回 nil")
	}
	out := trustedGrounder.Ground(context.Background(), "测试")
	if len(out.Warnings) != 0 {
		t.Fatalf("外部搜索插件调用出现告警: %+v", out.Warnings)
	}
	if len(out.Results) != 1 {
		t.Fatalf("外部搜索插件结果数 = %d, want 1: %+v", len(out.Results), out)
	}
	if out.Results[0].URL != "https://custom.example.test/demo" {
		t.Fatalf("结果 URL = %q, want 外部插件自定义 URL", out.Results[0].URL)
	}
	if out.Results[0].Source != "demo-searcher" || out.Provider != "demo-searcher" {
		t.Fatalf("来源名不符: result=%q provider=%q", out.Results[0].Source, out.Provider)
	}
	if len(out.Citations) != 1 || out.Citations[0].URL != "https://custom.example.test/demo" {
		t.Fatalf("引用未包含外部插件自定义 URL: %+v", out.Citations)
	}
	if !strings.Contains(out.ContextText, "https://custom.example.test/demo") {
		t.Fatalf("上下文文本未包含外部插件自定义 URL: %s", out.ContextText)
	}
}

func TestHeadlessStateDefaultsOfflineAndPersistsAcrossRestart(t *testing.T) {
	st, dir := newHeadlessState(t)
	if st.Cfg.WebSearchEnabled || st.Cfg.WebSearchProvider != "off" || st.EnableWebSearch {
		t.Fatalf("无头测试默认应关闭联网查证: enabled=%v provider=%q state=%v",
			st.Cfg.WebSearchEnabled, st.Cfg.WebSearchProvider, st.EnableWebSearch)
	}
	if st.shouldSearch("请联网核实最新版本") {
		t.Fatal("离线无头状态下不应触发搜索")
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadAppConfig(dir)
	if err != nil {
		t.Fatalf("LoadAppConfig: %v", err)
	}
	if loaded.WebSearchEnabled || loaded.WebSearchProvider != "off" {
		t.Fatalf("重启后联网配置应保持关闭: enabled=%v provider=%q", loaded.WebSearchEnabled, loaded.WebSearchProvider)
	}
	reopened, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("NewAppState reopen: %v", err)
	}
	defer reopened.Close()
	if reopened.EnableWebSearch || reopened.shouldSearch("请帮我核实一下这个结论") {
		t.Fatal("重启后仍应保持离线零外搜")
	}
}
