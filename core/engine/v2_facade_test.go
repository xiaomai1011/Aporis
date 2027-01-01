package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
)

var v2FacadeNow = time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

func newV2FacadeHarness(t *testing.T, provider llm.Provider, notesDir string) *Harness {
	t.Helper()
	if notesDir == "" {
		notesDir = t.TempDir()
	}
	harness, err := NewHarness(Config{
		Provider: provider,
		DBPath:   filepath.Join(t.TempDir(), "v2-facade.db"),
		NotesDir: notesDir,
		Now: func() time.Time {
			return v2FacadeNow
		},
	})
	if err != nil {
		t.Fatalf("NewHarness: %v", err)
	}
	t.Cleanup(func() {
		_ = harness.Close()
	})
	return harness
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func TestV2FacadeImportManagedFileCopiesAndSurvivesOriginalRemoval(t *testing.T) {
	root := t.TempDir()
	sourcesDir := filepath.Join(root, "sources")
	originalPath := filepath.Join(root, "original.txt")
	content := "PCA 主成分分析讲义\n主成分通过正交变换得到，并按解释方差排序。"
	if err := os.WriteFile(originalPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write original file: %v", err)
	}
	harness := newV2FacadeHarness(t, &llm.MockProvider{}, "")
	managed, source, chunks, err := harness.ImportManagedFile(
		context.Background(),
		sourcesDir,
		originalPath,
		"机器学习",
	)
	if err != nil {
		t.Fatalf("ImportManagedFile: %v", err)
	}
	if managed.StoredPath == "" {
		t.Fatal("managed file stored path is empty")
	}
	rel, err := filepath.Rel(sourcesDir, managed.StoredPath)
	if err != nil || rel == "." || filepath.IsAbs(rel) || strings.HasPrefix(rel, "..") {
		t.Fatalf("managed copy is not under sources dir: stored=%q rel=%q err=%v", managed.StoredPath, rel, err)
	}
	copied, err := os.ReadFile(managed.StoredPath)
	if err != nil {
		t.Fatalf("read managed copy: %v", err)
	}
	if string(copied) != content {
		t.Fatalf("managed copy content mismatch: got %q want %q", string(copied), content)
	}
	if source.ID == "" || len(chunks) == 0 {
		t.Fatalf("import did not persist source/chunks: source=%#v chunks=%d", source, len(chunks))
	}
	if err := os.Remove(originalPath); err != nil {
		t.Fatalf("remove original file: %v", err)
	}
	if _, err := os.Stat(originalPath); !os.IsNotExist(err) {
		t.Fatalf("original file should be removed, stat err=%v", err)
	}
	afterRemoval, err := os.ReadFile(managed.StoredPath)
	if err != nil {
		t.Fatalf("managed copy unreadable after original removal: %v", err)
	}
	if string(afterRemoval) != content {
		t.Fatalf("managed copy changed after original removal: %q", string(afterRemoval))
	}
	reloaded, err := harness.Store().GetManagedFile(managed.ID)
	if err != nil {
		t.Fatalf("reload managed file: %v", err)
	}
	if reloaded.StoredPath != managed.StoredPath || reloaded.SourceID != source.ID {
		t.Fatalf("reloaded managed file mismatch: %#v", reloaded)
	}
}

func TestV2FacadeSessionZeroFilesThenAttachPreservesMessages(t *testing.T) {
	provider := &llm.MockProvider{
		Caps: llm.Capabilities{Tools: true},
		Replies: []llm.MockReply{
			{Content: "先从直觉理解 PCA：它是在找让方差最大的新方向。"},
			{Content: "结合刚挂接的资料，我们继续看正交变换。"},
		},
	}
	harness := newV2FacadeHarness(t, provider, "")
	session, err := harness.CreateV2Session("PCA 学习", "线性代数", "")
	if err != nil {
		t.Fatalf("CreateV2Session: %v", err)
	}
	if session.ID == "" || session.ActiveFileID != "" {
		t.Fatalf("unexpected new session: %#v", session)
	}
	first, err := harness.RunV2Turn(context.Background(), pedagogy.V2TurnRequest{
		SessionID: session.ID,
		UserText:  "请从零讲起 PCA",
	})
	if err != nil {
		t.Fatalf("first RunV2Turn: %v", err)
	}
	if first.Reply == "" || len(first.UserMessage.ID) == 0 || len(first.AssistantMsg.ID) == 0 {
		t.Fatalf("first turn did not persist messages: %#v", first)
	}
	_, filesBefore, messagesBefore, err := harness.GetV2Session(session.ID)
	if err != nil {
		t.Fatalf("GetV2Session before attach: %v", err)
	}
	if len(filesBefore) != 0 || len(messagesBefore) != 2 {
		t.Fatalf("zero-file session state unexpected: files=%d messages=%d", len(filesBefore), len(messagesBefore))
	}

	root := t.TempDir()
	filePath := filepath.Join(root, "pca-notes.txt")
	if err := os.WriteFile(filePath, []byte("PCA 通过正交变换得到互不相关的主成分。"), 0o644); err != nil {
		t.Fatalf("write attach file: %v", err)
	}
	managed, err := harness.AttachFileToV2Session(
		context.Background(),
		session.ID,
		filepath.Join(root, "sources"),
		filePath,
	)
	if err != nil {
		t.Fatalf("AttachFileToV2Session: %v", err)
	}
	sessionAfterAttach, filesAfter, messagesAfter, err := harness.GetV2Session(session.ID)
	if err != nil {
		t.Fatalf("GetV2Session after attach: %v", err)
	}
	if len(filesAfter) != 1 || filesAfter[0].ID != managed.ID {
		t.Fatalf("attached file missing: %#v", filesAfter)
	}
	if sessionAfterAttach.ActiveFileID != managed.ID {
		t.Fatalf("active file = %q, want %q", sessionAfterAttach.ActiveFileID, managed.ID)
	}
	if !reflect.DeepEqual(messagesBefore, messagesAfter) {
		t.Fatalf("attach changed existing messages:\nbefore=%#v\nafter=%#v", messagesBefore, messagesAfter)
	}

	second, err := harness.RunV2Turn(context.Background(), pedagogy.V2TurnRequest{
		SessionID: session.ID,
		UserText:  "继续讲",
	})
	if err != nil {
		t.Fatalf("second RunV2Turn: %v", err)
	}
	if second.Reply == "" {
		t.Fatal("second turn reply is empty")
	}
	calls := provider.Calls()
	if len(calls) != 2 {
		t.Fatalf("expected 2 provider calls, got %d", len(calls))
	}
	if !strings.Contains(calls[1].Messages[0].Content, "当前会话已挂接资料：pca-notes.txt") {
		t.Fatalf("second-turn prompt missing attached file: %q", calls[1].Messages[0].Content)
	}
	_, _, messagesFinal, err := harness.GetV2Session(session.ID)
	if err != nil {
		t.Fatalf("GetV2Session after second turn: %v", err)
	}
	if len(messagesFinal) != 4 {
		t.Fatalf("expected 4 persisted messages, got %d", len(messagesFinal))
	}
	if !reflect.DeepEqual(messagesBefore, messagesFinal[:2]) {
		t.Fatalf("second turn changed original messages:\nbefore=%#v\nafter=%#v", messagesBefore, messagesFinal[:2])
	}
}

func TestV2FacadeConceptCardEditDeleteAffectsRecallOnly(t *testing.T) {
	provider := &llm.MockProvider{
		Caps: llm.Capabilities{Tools: true},
		Handler: func(_ context.Context, _ llm.Request) (llm.Response, error) {
			return llm.Response{Content: "已收到。"}, nil
		},
	}
	notesDir := t.TempDir()
	harness := newV2FacadeHarness(t, provider, notesDir)
	session, err := harness.CreateV2Session("PCA 主成分分析", "", "")
	if err != nil {
		t.Fatalf("CreateV2Session: %v", err)
	}
	saved, err := harness.SaveConceptCardAndSync(memory.ConceptCard{
		CanonicalName: "PCA 主成分分析",
		Course:        "机器学习",
		CoreSummary:   "旧摘要：把高维数据投影到方差最大的方向。",
		Boundaries:    []string{"先中心化"},
		EvidenceLevel: memory.EvidenceTouched,
	}, nil)
	if err != nil {
		t.Fatalf("SaveConceptCardAndSync: %v", err)
	}
	if saved.ID == "" || saved.MarkdownPath == "" {
		t.Fatalf("card was not saved with markdown path: %#v", saved)
	}
	if _, err := os.Stat(saved.MarkdownPath); err != nil {
		t.Fatalf("card markdown not created: %v", err)
	}

	first, err := harness.RunV2Turn(context.Background(), pedagogy.V2TurnRequest{
		SessionID: session.ID,
		UserText:  "请解释 PCA 主成分分析",
	})
	if err != nil {
		t.Fatalf("first RunV2Turn: %v", err)
	}
	if !containsString(first.RecalledCardIDs, saved.ID) {
		t.Fatalf("initial card was not recalled: %#v", first.RecalledCardIDs)
	}
	_, _, messagesBeforeEdit, err := harness.GetV2Session(session.ID)
	if err != nil {
		t.Fatalf("GetV2Session before edit: %v", err)
	}
	if len(messagesBeforeEdit) != 2 {
		t.Fatalf("expected 2 messages before edit, got %d", len(messagesBeforeEdit))
	}

	editable, err := harness.Store().GetConceptCard(saved.ID)
	if err != nil {
		t.Fatalf("load card for edit: %v", err)
	}
	editable.CoreSummary = "新摘要：把相关变量变成少数互不相关的主成分。"
	edited, err := harness.SaveConceptCardAndSync(editable, nil)
	if err != nil {
		t.Fatalf("edit SaveConceptCardAndSync: %v", err)
	}
	if edited.CoreSummary != editable.CoreSummary {
		t.Fatalf("card edit not persisted: %#v", edited)
	}
	_, _, messagesAfterEdit, err := harness.GetV2Session(session.ID)
	if err != nil {
		t.Fatalf("GetV2Session after edit: %v", err)
	}
	if !reflect.DeepEqual(messagesBeforeEdit, messagesAfterEdit) {
		t.Fatalf("editing card changed session_messages:\nbefore=%#v\nafter=%#v", messagesBeforeEdit, messagesAfterEdit)
	}

	second, err := harness.RunV2Turn(context.Background(), pedagogy.V2TurnRequest{
		SessionID: session.ID,
		UserText:  "再讲讲 PCA 主成分分析",
	})
	if err != nil {
		t.Fatalf("second RunV2Turn: %v", err)
	}
	if !containsString(second.RecalledCardIDs, saved.ID) {
		t.Fatalf("edited card was not recalled: %#v", second.RecalledCardIDs)
	}
	calls := provider.Calls()
	if len(calls) != 2 {
		t.Fatalf("expected 2 provider calls after edit, got %d", len(calls))
	}
	editedSystemPrompt := calls[1].Messages[0].Content
	if !strings.Contains(editedSystemPrompt, "新摘要：把相关变量变成少数互不相关的主成分") ||
		strings.Contains(editedSystemPrompt, "旧摘要：把高维数据投影到方差最大的方向") {
		t.Fatalf("next recall did not use edited card summary: %q", editedSystemPrompt)
	}
	_, _, messagesBeforeDelete, err := harness.GetV2Session(session.ID)
	if err != nil {
		t.Fatalf("GetV2Session before delete: %v", err)
	}
	if len(messagesBeforeDelete) != 4 {
		t.Fatalf("expected 4 messages before delete, got %d", len(messagesBeforeDelete))
	}

	if err := harness.DeleteConceptCardAndSync(saved.ID); err != nil {
		t.Fatalf("DeleteConceptCardAndSync: %v", err)
	}
	if _, err := os.Stat(saved.MarkdownPath); !os.IsNotExist(err) {
		t.Fatalf("deleted card markdown still exists, stat err=%v", err)
	}
	deleted, err := harness.Store().GetConceptCard(saved.ID)
	if err != nil {
		t.Fatalf("reload deleted card: %v", err)
	}
	if !deleted.Deleted {
		t.Fatalf("card should be soft deleted: %#v", deleted)
	}
	_, _, messagesAfterDelete, err := harness.GetV2Session(session.ID)
	if err != nil {
		t.Fatalf("GetV2Session after delete: %v", err)
	}
	if !reflect.DeepEqual(messagesBeforeDelete, messagesAfterDelete) {
		t.Fatalf("deleting card changed session_messages:\nbefore=%#v\nafter=%#v", messagesBeforeDelete, messagesAfterDelete)
	}

	third, err := harness.RunV2Turn(context.Background(), pedagogy.V2TurnRequest{
		SessionID: session.ID,
		UserText:  "删除后还会想起 PCA 主成分分析吗",
	})
	if err != nil {
		t.Fatalf("third RunV2Turn: %v", err)
	}
	if containsString(third.RecalledCardIDs, saved.ID) {
		t.Fatalf("deleted card was still recalled: %#v", third.RecalledCardIDs)
	}
	calls = provider.Calls()
	if len(calls) != 3 {
		t.Fatalf("expected 3 provider calls after delete, got %d", len(calls))
	}
	if strings.Contains(calls[2].Messages[0].Content, "新摘要：把相关变量变成少数互不相关的主成分") {
		t.Fatalf("deleted card summary still leaked into recall prompt: %q", calls[2].Messages[0].Content)
	}
	_, _, messagesAfterThird, err := harness.GetV2Session(session.ID)
	if err != nil {
		t.Fatalf("GetV2Session after third turn: %v", err)
	}
	if len(messagesAfterThird) != 6 {
		t.Fatalf("expected 6 messages after third turn, got %d", len(messagesAfterThird))
	}
	if !reflect.DeepEqual(messagesBeforeDelete, messagesAfterThird[:4]) {
		t.Fatalf("post-delete turn changed prior conversation:\nbefore=%#v\nafter=%#v", messagesBeforeDelete, messagesAfterThird[:4])
	}
}

func TestV2FacadeLearnerProfileAndCompactForwarding(t *testing.T) {
	provider := &llm.MockProvider{
		Replies: []llm.MockReply{{Content: "前情备忘：学生准备 Go 后端面试。"}},
	}
	harness := newV2FacadeHarness(t, provider, "")
	saved, err := harness.SaveLearnerProfile("  平时写 Go，准备后端面试  ")
	if err != nil || saved.Content != "平时写 Go，准备后端面试" {
		t.Fatalf("SaveLearnerProfile: %+v err=%v", saved, err)
	}
	loaded, err := harness.GetLearnerProfile()
	if err != nil || loaded.Content != "平时写 Go，准备后端面试" {
		t.Fatalf("GetLearnerProfile: %+v err=%v", loaded, err)
	}

	session, err := harness.CreateV2Session("Go 后端", "", "")
	if err != nil {
		t.Fatalf("CreateV2Session: %v", err)
	}
	for i := 1; i <= 22; i++ {
		role := "user"
		if i%2 == 0 {
			role = "assistant"
		}
		if _, err := harness.Store().AppendSessionMessage(memory.SessionMessage{
			SessionID: session.ID,
			Role:      role,
			Content:   fmt.Sprintf("消息 %d", i),
		}); err != nil {
			t.Fatalf("AppendSessionMessage #%d: %v", i, err)
		}
	}
	compacted, err := harness.CompactV2Session(context.Background(), session.ID)
	if err != nil {
		t.Fatalf("CompactV2Session: %v", err)
	}
	if !compacted.Compacted || compacted.SummarizedUntil != 8 || compacted.CollapsedCount != 8 ||
		compacted.Summary != "前情备忘：学生准备 Go 后端面试。" {
		t.Fatalf("unexpected compact result: %#v", compacted)
	}
	reloaded, err := harness.Store().GetStudySession(session.ID)
	if err != nil {
		t.Fatalf("GetStudySession: %v", err)
	}
	if reloaded.RollingSummary != compacted.Summary || reloaded.SummarizedUntilSeq != 8 {
		t.Fatalf("compact forwarding did not persist session summary: %+v", reloaded)
	}
}
