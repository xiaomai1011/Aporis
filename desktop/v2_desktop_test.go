package main

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/desktop/studio"
)

const (
	testWinW = 1440
	testWinH = 880
)

var forbiddenStudentUICopy = []string{
	"Harness 透视",
	"改判",
	"标为手动掌握",
	"能力证据",
	"错因假设",
	"L1",
	"L2",
	"L3",
	"确认忘记",
	"独立作答防透题",
	"知识点速查",
	"盲区中心",
}

func newV2TestState(t *testing.T, customProv llm.Provider) (*AppState, string) {
	t.Helper()
	deskResetChatScrollState()
	dir := t.TempDir()
	cfg := DefaultAppConfig(dir)
	cfg.WebSearchEnabled = false
	cfg.WebSearchProvider = "off"
	if err := SaveAppConfig(dir, cfg); err != nil {
		t.Fatalf("SaveAppConfig: %v", err)
	}
	st, err := NewAppState(StateOptions{
		ConfigDir: dir,
		Secrets:   newMemorySecretStore(),
		Provider:  customProv,
	})
	if err != nil {
		t.Fatalf("NewAppState: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, dir
}

func assertNoForbiddenCopy(t *testing.T, tt *ui.Tester, screen string) {
	t.Helper()
	texts := tt.Texts()
	joined := strings.Join(texts, "\n")
	for _, banned := range forbiddenStudentUICopy {
		if strings.Contains(joined, banned) {
			t.Fatalf("[%s] forbidden engineering copy %q leaked into student UI: %v", screen, banned, texts)
		}
	}
}

func assertNonBlankFrame(t *testing.T, tt *ui.Tester, want ...string) {
	t.Helper()
	img := tt.Image()
	if img == nil || img.Bounds().Dx() != testWinW || img.Bounds().Dy() != testWinH {
		t.Fatalf("unexpected headless frame dimensions")
	}
	pix := img.Pix
	base := [4]byte{pix[0], pix[1], pix[2], pix[3]}
	varied := false
	for i := 4; i+3 < len(pix); i += 4 * 41 {
		if pix[i] != base[0] || pix[i+1] != base[1] || pix[i+2] != base[2] || pix[i+3] != base[3] {
			varied = true
			break
		}
	}
	if !varied {
		t.Fatal("rendered frame is a single solid color")
	}
	for _, w := range want {
		if !tt.HasText(w) {
			t.Fatalf("missing expected text %q; got %v", w, tt.Texts())
		}
	}
}

func TestV2DesktopAllViewsLightAndDarkZeroForbiddenCopy(t *testing.T) {
	for _, dark := range []bool{false, true} {
		st, _ := newV2TestState(t, nil)
		st.Cfg.DarkMode = dark

		tt := ui.NewTesterWith(st.view, testWinW, testWinH, ui.TesterOptions{Dark: dark})
		// 1. Empty Focus View
		tt.Frame()
		assertNonBlankFrame(t, tt, "今天从哪里开始", "书桌", "知识库", "选择课件", "开始")
		assertNoForbiddenCopy(t, tt, "empty-focus")

		// 2. Zero-material Desk + Dynamic Handout
		st.StartBlankTopic("动态规划入门")
		st.WaitIdle()
		tt.Frame()
		assertNonBlankFrame(t, tt, "动态规划入门", "考考我", "动态讲义", "路线")
		assertNoForbiddenCopy(t, tt, "desk-zero-material")

		// 3. Slash command popover
		st.DraftInput = "/"
		tt.Frame()
		assertNonBlankFrame(t, tt, "/quiz", "/analogy", "/handout", "/attach")
		st.DraftInput = ""

		// 4. Zen Focus (Ctrl+\)
		st.ToggleZenFocus()
		tt.Frame()
		if tt.HasText("最近") {
			t.Fatal("expected sidebar hidden in Zen Focus mode")
		}
		st.ToggleZenFocus()
		tt.Frame()

		// 5. Fine Knowledge Base (Library)
		st.ActiveSpace = SpaceLibrary
		st.RefreshConceptCards()
		tt.Frame()
		assertNonBlankFrame(t, tt, "全部", "待巩固", "已过关", "核心与边界", "我自己的理解")
		assertNoForbiddenCopy(t, tt, "library")

		// 6. Settings (Developer diagnostics hidden by default)
		st.ActiveSpace = SpaceSettings
		tt.Frame()
		assertNonBlankFrame(t, tt, "模型与多模态", "联网核实（脱敏防线）", "开发者选项")
		assertNoForbiddenCopy(t, tt, "settings")
	}
}

func TestV2ManagedPDFCopySurvivesOriginalDeletionAndMidSessionAttach(t *testing.T) {
	st, dir := newV2TestState(t, nil)

	// Start with zero-material session first.
	st.StartBlankTopic("PCA 主成分分析入门")
	st.WaitIdle()
	if st.ActiveSession == nil || len(st.Messages) < 2 {
		t.Fatalf("expected zero-material session with Turn 1 messages, got %d", len(st.Messages))
	}
	priorCount := len(st.Messages)

	// Create a temporary PDF file (copy real fixture if available, else minimal valid PDF).
	origPDF := filepath.Join(dir, "original-desktop-slides.pdf")
	fixturePDF := `D:\Documents\Aporis\fixtures\StudyNext-Slides\2.1.2-01 机器学习（二）.pdf`
	if data, err := os.ReadFile(fixturePDF); err == nil {
		if err := os.WriteFile(origPDF, data, 0o600); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := os.WriteFile(origPDF, []byte("%PDF-1.4\n%minimal test pdf\n%%EOF\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Attach mid-session without losing prior messages!
	st.AttachFileAsync(origPDF)
	st.WaitIdle()

	if len(st.Messages) != priorCount {
		t.Fatalf("mid-session PDF attach altered prior dialogue: got %d, want %d", len(st.Messages), priorCount)
	}
	file := st.ActivePrimaryFile()
	if file == nil {
		t.Fatal("expected attached managed file")
	}
	if !strings.HasPrefix(file.StoredPath, st.SourcesDir()) {
		t.Fatalf("managed file stored outside sources/: %q", file.StoredPath)
	}

	// Delete the original user file — Studio PDF server MUST still serve from managed sources/ copy!
	if err := os.Remove(origPDF); err != nil {
		t.Fatalf("remove original pdf: %v", err)
	}
	pdfURL := st.studioServer.RegisterPDF(file.ID, file.StoredPath)
	if pdfURL == "" {
		t.Fatal("managed PDF failed to register after original deletion")
	}
	resp, err := http.Get(pdfURL)
	if err != nil {
		t.Fatalf("GET managed PDF failed: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(string(raw), "%PDF") {
		t.Fatalf("managed PDF response invalid: status=%d len=%d", resp.StatusCode, len(raw))
	}
}

func TestV2CrossSessionConceptMergeAndLibrarySovereignty(t *testing.T) {
	st, _ := newV2TestState(t, nil)

	// Session 1 discusses PCA.
	st.StartBlankTopic("PCA 主成分分析")
	st.WaitIdle()
	sess1ID := st.ActiveSession.ID

	// Session 2 also discusses PCA with a learner analogy.
	st.OpenEmptyFocus()
	st.StartBlankTopic("机器学习降维复习")
	st.WaitIdle()
	st.DraftInput = "我的理解是：PCA 就像给空中一团点找个最宽的拍照角度"
	st.SendChatAsync()
	st.WaitIdle()

	st.RefreshConceptCards()
	pcaCards := 0
	var pcaCard memory.ConceptCard
	for _, c := range st.ConceptCards {
		if strings.Contains(c.CanonicalName, "PCA") {
			pcaCards++
			pcaCard = c
		}
	}
	if pcaCards != 1 {
		t.Fatalf("expected cross-session PCA discussions to merge into exactly 1 concept card, got %d (%+v)", pcaCards, st.ConceptCards)
	}
	if pcaCard.MarkdownPath == "" {
		t.Fatal("expected Obsidian Markdown mirror path on concept card")
	}
	mdBytes, err := os.ReadFile(pcaCard.MarkdownPath)
	if err != nil {
		t.Fatalf("read Obsidian markdown %q: %v", pcaCard.MarkdownPath, err)
	}
	mdStr := string(mdBytes)
	if !strings.HasPrefix(mdStr, "---\n") || !strings.Contains(mdStr, "[[") {
		t.Fatalf("Obsidian markdown missing YAML frontmatter or [[wikilinks]]:\n%s", mdStr)
	}

	// Capture original Session 1 transcript before user edits & deletes card.
	_, _, beforeMsgs, err := st.harness.GetV2Session(sess1ID)
	if err != nil || len(beforeMsgs) == 0 {
		t.Fatalf("GetV2Session: %v", err)
	}

	// Edit & then delete card in Library -> original session messages MUST remain untouched.
	st.SelectConceptCard(pcaCard.ID)
	st.BeginEditSelectedCard()
	st.EditCore = "用户手动修正后的 PCA 核心定义"
	st.SaveEditedCard()
	st.DeleteSelectedCard()

	_, _, afterMsgs, err := st.harness.GetV2Session(sess1ID)
	if err != nil {
		t.Fatalf("GetV2Session after delete: %v", err)
	}
	if len(afterMsgs) != len(beforeMsgs) || afterMsgs[0].Content != beforeMsgs[0].Content {
		t.Fatalf("editing/deleting concept card mutated original session dialogue!")
	}
}

type captureVisionMock struct {
	v2MockProvider
	sawImage bool
}

func (c *captureVisionMock) Chat(ctx context.Context, req llm.Request) (llm.Response, error) {
	if req.HasImages() {
		c.sawImage = true
	}
	return c.v2MockProvider.Chat(ctx, req)
}

func (c *captureVisionMock) StreamChat(ctx context.Context, req llm.Request, onChunk llm.StreamCallback) (llm.Response, error) {
	if req.HasImages() {
		c.sawImage = true
	}
	return c.v2MockProvider.StreamChat(ctx, req, onChunk)
}

func TestV2FormulaCropMultimodalAndQuizCurtainFlow(t *testing.T) {
	spy := &captureVisionMock{}
	st, _ := newV2TestState(t, spy)
	st.StartBlankTopic("PCA 推导")
	st.WaitIdle()

	// Simulate Precision Loupe formula crop over StudioBridge.
	tinyPNG := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	studio.GlobalBridge().OnRegionCropped(st.ActiveSession.ID, 14, base64.StdEncoding.EncodeToString(tinyPNG))
	st.DrainPending()
	if len(st.PendingAttach) != 1 || st.PendingAttach[0].Kind != "image_crop" {
		t.Fatalf("expected image_crop attachment in composer, got %+v", st.PendingAttach)
	}

	st.DraftInput = "请解释这个框选公式的含义"
	st.SendChatAsync()
	st.WaitIdle()
	if !spy.sawImage {
		t.Fatal("expected cropped formula PNG to reach multimodal LLM request as PartImage")
	}

	// Start on-demand Quiz -> curtain lowers, hint works without L1/L2/L3, submit lifts curtain!
	st.StartQuizAsync("PCA 主成分分析", "quick")
	st.WaitIdle()
	if !st.QuizCurtainOn || st.ActiveQuiz == nil || len(st.ActiveQuiz.Items) == 0 {
		t.Fatalf("expected active quiz with Frosted Glass Curtain ON")
	}

	st.QuizAnswers[0] = "因为不加单位长度约束 ||w||=1 可以无限放大向量长度导致投影方差无意义地趋向无穷。"
	st.SubmitQuizAsync()
	st.WaitIdle()
	if st.QuizCurtainOn {
		t.Fatal("expected Frosted Glass Curtain to lift after submitting quiz")
	}
	if !st.ActiveQuiz.Submitted || !st.ActiveQuiz.Items[0].Independent {
		t.Fatalf("expected independent pass recorded after hintless correct answer: %+v", st.ActiveQuiz.Items[0])
	}
}

func TestV2UnifiedHeaderSingleTitleAndStudioControls(t *testing.T) {
	st, _ := newV2TestState(t, nil)
	st.StartBlankTopic("操作系统死锁专题")
	st.WaitIdle()

	for _, dark := range []bool{false, true} {
		st.Cfg.DarkMode = dark
		tt := ui.NewTesterWith(st.view, testWinW, testWinH, ui.TesterOptions{Dark: dark})
		tt.Frame()

		// Session title appears in sidebar list + unified Desk header + Turn 1 user message = 3
		// (never 4 from an extra stacked titlebar strip). In Zen Focus (sidebar hidden), it drops to 2.
		titleCount := 0
		for _, txt := range tt.Texts() {
			if txt == "操作系统死锁专题" {
				titleCount++
			}
		}
		if titleCount != 3 {
			t.Fatalf("dark=%v: expected session title 3 times (sidebar + single unified header + Turn 1 msg), got %d in %v", dark, titleCount, tt.Texts())
		}
		st.ToggleZenFocus()
		tt.Frame()
		zenTitleCount := 0
		for _, txt := range tt.Texts() {
			if txt == "操作系统死锁专题" {
				zenTitleCount++
			}
		}
		st.ToggleZenFocus()
		if zenTitleCount != 2 {
			t.Fatalf("dark=%v: expected session title 2 times in Zen Focus (single header + Turn 1 msg), got %d", dark, zenTitleCount)
		}

		// Studio mode & zoom state helpers stay consistent with native header.
		st.SetStudioMode("pdf")
		if st.StudioMode != "pdf" {
			t.Fatalf("SetStudioMode(pdf) got %q", st.StudioMode)
		}
		st.ZoomStudio("in")
		if st.StudioZoom <= 1.0 {
			t.Fatalf("ZoomStudio(in) expected > 1.0, got %v", st.StudioZoom)
		}
		st.ZoomStudio("reset")
		if st.StudioZoom != 1.0 {
			t.Fatalf("ZoomStudio(reset) expected 1.0, got %v", st.StudioZoom)
		}
		st.SetStudioMode("handout")
	}
}

func TestV2LearnerProfileSettingsAndSilentBackgroundCompaction(t *testing.T) {
	st, _ := newV2TestState(t, nil)

	// 1. Settings view renders "我的学习小档案" with zero forbidden copy and persists edits.
	st.ActiveSpace = SpaceSettings
	tt := ui.NewTesterWith(st.view, testWinW, testWinH, ui.TesterOptions{Dark: false})
	tt.Frame()
	assertNonBlankFrame(t, tt, "我的学习小档案", "保存小档案")
	assertNoForbiddenCopy(t, tt, "settings-profile")

	st.LearnerProfileDraft = "平时写 Go 和 Java，喜欢先听生活比喻再看底层代码"
	st.SaveLearnerProfileDraft()
	prof, err := st.harness.GetLearnerProfile()
	if err != nil || !strings.Contains(prof.Content, "Go 和 Java") {
		t.Fatalf("expected persisted learner profile, got %+v err=%v", prof, err)
	}

	// 2. Long session (>20 messages) triggers zero-friction background rolling compaction
	// without deleting or mutating any original session_messages.
	st.ActiveSpace = SpaceDesk
	st.StartBlankTopic("数据库事务隔离")
	st.WaitIdle()
	sessID := st.ActiveSession.ID

	for i := 0; i < 10; i++ {
		st.DraftInput = "继续拆解隔离级别里的幻读和 MVCC 细节"
		st.SendChatAsync()
		st.WaitIdle()
	}

	sess, _, msgs, err := st.harness.GetV2Session(sessID)
	if err != nil {
		t.Fatalf("GetV2Session: %v", err)
	}
	if len(msgs) < 20 {
		t.Fatalf("expected >= 20 original messages preserved, got %d", len(msgs))
	}
	if strings.TrimSpace(sess.RollingSummary) == "" || sess.SummarizedUntilSeq <= 0 {
		t.Fatalf("expected silent background compaction to populate rolling_summary and watermark, got seq=%d summary=%q",
			sess.SummarizedUntilSeq, sess.RollingSummary)
	}
}
