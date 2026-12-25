package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/memory"
)

func openArchiveTestState(t *testing.T, dir string) *AppState {
	t.Helper()
	resetDesktopUIState(t)
	cfg := DefaultAppConfig(dir)
	cfg.WebSearchEnabled = false
	cfg.WebSearchProvider = "off"
	if err := SaveAppConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	st, err := NewAppState(StateOptions{ConfigDir: dir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	settle(st)
	return st
}

func TestStudyArchiveIncrementalExactRecallAndEventsUntouched(t *testing.T) {
	dir := t.TempDir()
	st := openArchiveTestState(t, dir)
	targets := importAndExpandTutorTargets(t, st)
	first := targets[len(targets)-1]
	st.SelectTarget(first.ID)
	sessionID := st.ActiveSession.ID
	baseMessages := len(st.Messages) // Course guide is outside the study history.
	record := func(i int, extra string) {
		question := fmt.Sprintf("第%d轮问题：编号%05d，来源见第%d页，留到下次复习。", i, 10000+i*137, i)
		reply := fmt.Sprintf("第%d轮讲解：结论值%d，公式 y=%d*2，代码 def f%d(x): return x+%d。", i, 700+i*31, i, i, i)
		if extra != "" {
			reply += extra
		}
		st.recordStudy(sessionID, memory.StudyTurn{
			TargetID: first.ID, Version: first.SemanticVersion,
			Question: question, Reply: reply, Title: "私人老师",
			Note: memory.StudyNote{Later: fmt.Sprintf("第%d个待办", i)},
		})
	}
	for i := 1; i <= 22; i++ {
		extra := ""
		if i == 3 {
			extra = "唯一精确句：蓝色风筝飘过山谷。这句话只在完整原文里。"
		}
		record(i, extra)
	}
	if len(st.Messages)-baseMessages != 44 {
		t.Fatalf("expected 44 study messages, got %d", len(st.Messages)-baseMessages)
	}
	eventsBefore, err := st.harness.Store().ListEvents(sessionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var payloadsBefore []string
	for _, ev := range eventsBefore {
		if ev.EventType == memory.StudyTurnEvent {
			payloadsBefore = append(payloadsBefore, ev.ID+"\x00"+ev.PayloadJSON)
		}
	}
	if len(payloadsBefore) != 22 {
		t.Fatalf("expected 22 study_turn events, got %d", len(payloadsBefore))
	}

	history := st.archiveHistory(first, "第3轮的编号10411和第3页的公式、待办是什么？")
	text := historyText(history)
	if len(history) == 0 || !strings.Contains(text, "旧对话摘要") {
		t.Fatalf("missing archived summary: %q", text)
	}
	for _, want := range []string{"学生原话", "老师讲解", "10411", "第3页", "待办", "旧原文"} {
		if !strings.Contains(text, want) {
			t.Fatalf("archive history missing %q: %s", want, text)
		}
	}
	// Recent window turns 17-22 must not be folded or duplicated.
	if strings.Contains(text, "第22轮") || strings.Contains(text, "第20轮") {
		t.Fatalf("recent window was folded into archive: %s", text)
	}
	// Exact recall restores detail omitted from the compressed summary.
	exact := st.archiveHistory(first, "蓝色风筝飘过山谷 具体原文")
	exactText := historyText(exact)
	if !strings.Contains(exactText, "蓝色风筝飘过山谷") || !strings.Contains(exactText, "旧原文") {
		t.Fatalf("exact original detail not restored: %s", exactText)
	}

	// The history budget may be consumed by recent answers. Preserve the
	// specifically recalled turn outside that rolling window.
	req := st.newFollowUpRequest("蓝色风筝飘过山谷 具体原文", false, false)
	if !strings.Contains(historyText(req.StudyReferences), "蓝色风筝飘过山谷") {
		t.Fatal("explicit recall lost before assembly")
	}
	// Blocks partition the archived range without duplicate messages.
	st.compress(first, "")
	blocks := append([]studyArchiveBlock(nil), st.archive.blocks...)
	if len(blocks) != 8 {
		t.Fatalf("expected 8 archived blocks for 16 old turns, got %d", len(blocks))
	}
	seen := map[string]bool{}
	archivedCount := 0
	for _, block := range blocks {
		for _, item := range block.Items {
			key := fmt.Sprintf("%s#%d", item.ID, item.Index)
			if seen[key] {
				t.Fatalf("duplicate archived item %s", key)
			}
			seen[key] = true
			archivedCount++
		}
	}
	if archivedCount != 32 {
		t.Fatalf("expected 32 archived messages, got %d", archivedCount)
	}
	if got := studyArchiveBlocksText(blocks); strings.Contains(got, "隐藏答案") {
		t.Fatal("unexpected hidden content")
	}

	// Adding a new turn keeps the full older prefix cached and only rebuilds
	// the shifted tail block.
	record(23, "")
	_ = st.archiveHistory(first, "继续讲")
	if st.archive.lastReused < len(blocks) {
		t.Fatalf("incremental cache did not reuse stable blocks: reused=%d old=%d", st.archive.lastReused, len(blocks))
	}
	reusedFound := 0
	for _, old := range blocks {
		for _, cur := range st.archive.blocks {
			if old.Key == cur.Key && old.Text == cur.Text {
				reusedFound++
				break
			}
		}
	}
	if reusedFound != len(blocks) {
		t.Fatalf("stable prefix changed after append: %d/%d", reusedFound, len(blocks))
	}

	// Repeated compression is idempotent.
	beforeBlocks := studyArchiveBlocksText(st.archive.blocks)
	st.compress(first, "")
	if after := studyArchiveBlocksText(st.archive.blocks); after != beforeBlocks {
		t.Fatal("repeated compression duplicated or changed summaries")
	}

	// acp_status and search_context expose the actual archive state and hits.
	status := st.acp_status(first)
	if !status.Active || status.ArchivedMessages != 34 || status.WindowMessages != 12 || status.SummaryBlocks != 9 {
		t.Fatalf("unexpected acp status: %+v", status)
	}
	hits := st.search_context(first, "10411 第3页")
	if len(hits) == 0 || hits[0].Score <= 0 || !strings.Contains(hits[0].Block.Text, "10411") {
		t.Fatalf("search_context missed archived detail: %+v", hits)
	}
	restored := st.decompress(first, "蓝色风筝飘过山谷 具体原文", 2)
	if len(restored) == 0 || len(restored) > 2 || !strings.Contains(historyText(restored), "蓝色风筝飘过山谷") {
		t.Fatalf("decompress did not restore a minimal original: %+v", restored)
	}

	eventsAfter, err := st.harness.Store().ListEvents(sessionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var payloadsAfter []string
	for _, ev := range eventsAfter {
		if ev.EventType == memory.StudyTurnEvent && ev.ID != eventsAfter[len(eventsAfter)-1].ID {
			payloadsAfter = append(payloadsAfter, ev.ID+"\x00"+ev.PayloadJSON)
		}
	}
	if len(payloadsAfter) != len(payloadsBefore) {
		t.Fatalf("archive calls changed stored study_turn events: before=%d after=%d", len(payloadsBefore), len(payloadsAfter))
	}
	for i := range payloadsBefore {
		if payloadsBefore[i] != payloadsAfter[i] {
			t.Fatalf("stored study_turn payload was modified at %d", i)
		}
	}
}

func TestStudyArchiveExclusionsVersionSessionAndCrossPoint(t *testing.T) {
	dir := t.TempDir()
	st := openArchiveTestState(t, dir)
	targets := importAndExpandTutorTargets(t, st)
	first, other := targets[len(targets)-1], targets[0]
	if first.ID == other.ID {
		t.Fatal("need two targets")
	}
	st.SelectTarget(first.ID)
	sessionID := st.ActiveSession.ID

	// Old excluded records must never enter summaries or decompression.
	interrupted := memory.StudyTurn{
		TargetID: first.ID, Version: first.SemanticVersion,
		Question: "打断内容KEY", Reply: "不应归档", Title: "连续追问",
	}
	st.Messages = append(st.Messages, ChatMessage{
		Role: "user", Title: "连续追问", Body: interrupted.Question, Badge: "已打断",
		Study: &interrupted,
	})
	st.recordStudy(sessionID, memory.StudyTurn{
		TargetID: first.ID, Version: first.SemanticVersion,
		Question: "偏题隐藏KEY", Reply: "偏题回答KEY", Title: "私人老师", OffTopic: true,
	})
	st.recordStudy(sessionID, memory.StudyTurn{
		TargetID: first.ID, Version: first.SemanticVersion,
		Question: "考试答案KEY", Reply: "评分解析KEY", Title: "考试评分", Badge: "评分",
	})
	st.recordStudy(sessionID, memory.StudyTurn{
		TargetID: first.ID, Version: first.SemanticVersion,
		Question: "草稿内容KEY", Reply: "草稿回答KEY", Title: "草稿", Badge: "草稿",
	})

	for i := 1; i <= 22; i++ {
		st.recordStudy(sessionID, memory.StudyTurn{
			TargetID: first.ID, Version: first.SemanticVersion,
			Question: fmt.Sprintf("第一知识点第%d轮：结论MARK%d，第%d页，留到下次。", i, i, i),
			Reply:    fmt.Sprintf("第一知识点老师讲解%d：保留数字%d。", i, 9000+i),
			Title:    "私人老师",
			Note:     memory.StudyNote{Later: fmt.Sprintf("第一待办%d", i)},
		})
	}
	st.compress(first, "")
	all := studyArchiveBlocksText(st.archive.blocks)
	for _, banned := range []string{"偏题隐藏KEY", "考试答案KEY", "评分解析KEY", "草稿内容KEY", "打断内容KEY", "不应归档"} {
		if strings.Contains(all, banned) {
			t.Fatalf("excluded record leaked into archive: %s", banned)
		}
	}
	if got := historyText(st.archiveHistory(first, "偏题隐藏KEY 考试答案KEY 草稿内容KEY")); strings.Contains(got, "KEY") {
		t.Fatalf("excluded record returned by archiveHistory: %s", got)
	}

	// Another point with a long history is only included on explicit review.
	st.SelectTarget(other.ID)
	otherSession := st.ActiveSession.ID
	for i := 1; i <= 18; i++ {
		st.recordStudy(otherSession, memory.StudyTurn{
			TargetID: other.ID, Version: other.SemanticVersion,
			Question: fmt.Sprintf("另一个知识点第%d轮：旧结论%d。", i, 55550+i),
			Reply:    fmt.Sprintf("另一个知识点讲解第%d轮：旧结论%d，第%d页。", i, 55550+i, i),
			Title:    "私人老师",
		})
	}
	st.SelectTarget(first.ID)
	if got := historyText(st.archiveHistory(first, "旧结论55551是什么")); strings.Contains(got, "55551") {
		t.Fatalf("cross-point archived content leaked without explicit review: %s", got)
	}
	cross := historyText(st.archiveHistory(first, "回顾刚才另一个知识点的旧结论55551"))
	if !strings.Contains(cross, "55551") || !strings.Contains(cross, "同资料前文") || !strings.Contains(cross, "其他知识点") {
		t.Fatalf("explicit cross-point review missing provenance or original point: %s", cross)
	}

	// Session isolation: a new session cannot see the old archive.
	st.StartNewSourceSession(st.SelectedSourceID)
	if got := st.archiveHistory(first, "回顾刚才旧结论55551"); len(got) != 0 {
		t.Fatalf("archive leaked across sessions: %+v", got)
	}
	st.SelectSession(sessionID)
	if got := historyText(st.archiveHistory(first, "第一知识点第3轮结论MARK3")); !strings.Contains(got, "MARK3") {
		t.Fatalf("archive did not rebuild after returning to session: %s", got)
	}

	// Version isolation: both current and cross-point old turns become stale.
	updatedOther := other
	updatedOther.Title = other.Title + "（新版）"
	if _, err := st.harness.Store().UpdateLearningTargetContent(updatedOther); err != nil {
		t.Fatal(err)
	}
	st.RefreshTargetsInternal()
	if got := historyText(st.archiveHistory(first, "回顾刚才另一个知识点的旧结论55551")); strings.Contains(got, "55551") {
		t.Fatalf("stale cross-point version leaked: %s", got)
	}
	updatedFirst := first
	updatedFirst.Title = first.Title + "（新版）"
	if _, err := st.harness.Store().UpdateLearningTargetContent(updatedFirst); err != nil {
		t.Fatal(err)
	}
	st.RefreshTargetsInternal()
	if got := st.archiveHistory(first, "第一知识点第3轮结论MARK3"); len(got) != 0 {
		t.Fatalf("stale target version returned archive: %+v", got)
	}
	var current memory.LearningTarget
	for _, target := range st.Targets {
		if target.ID == first.ID {
			current = target
			break
		}
	}
	if current.SemanticVersion == first.SemanticVersion {
		t.Fatal("test setup expected a bumped semantic version")
	}
	if got := st.archiveHistory(current, "第一知识点第3轮结论MARK3"); len(got) != 0 {
		t.Fatalf("new version reused stale archived turns: %+v", got)
	}
	status := st.acp_status(current)
	if status.ArchivedMessages != 0 || status.SummaryBlocks != 0 {
		t.Fatalf("stale archive status not invalidated: %+v", status)
	}
}
