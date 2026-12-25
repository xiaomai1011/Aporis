package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/memory"
)

func TestStudyArchiveCacheReopenInvalidateAndFallback(t *testing.T) {
	dir := t.TempDir()
	st := openArchiveTestState(t, dir)
	targets := importAndExpandTutorTargets(t, st)
	target := targets[len(targets)-1]
	st.SelectTarget(target.ID)
	sessionID := st.ActiveSession.ID
	for i := 1; i <= 22; i++ {
		st.recordStudy(sessionID, memory.StudyTurn{
			TargetID: target.ID, Version: target.SemanticVersion,
			Question: fmt.Sprintf("缓存重开第%d轮：编号%05d，留到下次。", i, 20000+i),
			Reply:    fmt.Sprintf("缓存重开讲解第%d轮：结论%05d，公式 y=%d*2。", i, 20000+i, i),
			Title:    "私人老师",
			Note:     memory.StudyNote{Later: fmt.Sprintf("缓存待办%d", i)},
		})
	}
	blocks := st.compress(target, "")
	if len(blocks) < 4 {
		t.Fatalf("expected several archived blocks, got %d", len(blocks))
	}
	original := studyArchiveBlocksText(blocks)
	store := st.harness.Store()
	rows, err := store.LoadStudyArchiveCache(sessionID, target.ID, target.SemanticVersion, studyArchiveAlgorithm)
	if err != nil || len(rows) == 0 {
		t.Fatalf("cache rows not persisted: err=%v rows=%d", err, len(rows))
	}
	for _, row := range rows {
		if row.SessionID != sessionID || row.TargetID != target.ID || row.Version != target.SemanticVersion {
			t.Fatalf("cache row scope mismatch: %+v", row)
		}
		if row.End-row.Start != studyArchiveBlockSize {
			t.Fatalf("only stable full intervals should persist: %+v", row)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := openArchiveTestState(t, dir)
	reopened.SelectSession(sessionID)
	if reopened.ActiveSession == nil || reopened.ActiveSession.ID != sessionID {
		t.Fatalf("session not restored: %+v", reopened.ActiveSession)
	}
	var current memory.LearningTarget
	for _, candidate := range reopened.Targets {
		if candidate.ID == target.ID {
			current = candidate
			break
		}
	}
	if current.ID == "" {
		t.Fatal("target missing after reopen")
	}
	reopened.SelectTarget(current.ID)
	reusedBlocks := reopened.compress(current, "")
	if reopened.archive.lastReused < len(rows) {
		t.Fatalf("reopen did not reuse persisted blocks: reused=%d persisted=%d", reopened.archive.lastReused, len(rows))
	}
	if got := studyArchiveBlocksText(reusedBlocks); got != original {
		t.Fatalf("reopened archive changed:\n%s\nwant:\n%s", got, original)
	}

	// Missing cache must transparently rebuild from current valid records.
	reopened.archive = studyArchive{}
	if err := reopened.harness.Store().InvalidateStudyArchive(sessionID); err != nil {
		t.Fatal(err)
	}
	if rows, err := reopened.harness.Store().LoadStudyArchiveCache(sessionID, current.ID, current.SemanticVersion, studyArchiveAlgorithm); err != nil || len(rows) != 0 {
		t.Fatalf("invalidate did not clear session cache: err=%v rows=%d", err, len(rows))
	}
	rebuilt := reopened.compress(current, "")
	if got := studyArchiveBlocksText(rebuilt); got != original {
		t.Fatalf("cache miss fallback changed archive:\n%s\nwant:\n%s", got, original)
	}
	if reopened.archive.lastReused != 0 {
		t.Fatalf("fallback should rebuild instead of reusing missing cache: %d", reopened.archive.lastReused)
	}
	if rows, err := reopened.harness.Store().LoadStudyArchiveCache(sessionID, current.ID, current.SemanticVersion, studyArchiveAlgorithm); err != nil || len(rows) == 0 {
		t.Fatalf("fallback did not repopulate cache: err=%v rows=%d", err, len(rows))
	}
	if err := reopened.harness.Store().InvalidateStudyArchive(""); err != nil {
		t.Fatal(err)
	}
	if rows, err := reopened.harness.Store().LoadStudyArchiveCache(sessionID, current.ID, current.SemanticVersion, studyArchiveAlgorithm); err != nil || len(rows) != 0 {
		t.Fatalf("empty invalidate did not clear all cache: err=%v rows=%d", err, len(rows))
	}
}

func TestStudyArchiveCacheExcludesDisabledForgottenAndVersionChanges(t *testing.T) {
	dir := t.TempDir()
	st := openArchiveTestState(t, dir)
	targets := importAndExpandTutorTargets(t, st)
	target := targets[len(targets)-1]
	st.SelectTarget(target.ID)
	sessionID := st.ActiveSession.ID
	for i := 1; i <= 22; i++ {
		reply := fmt.Sprintf("第%d轮讲解：普通结论%05d。", i, 30000+i)
		if i == 1 {
			reply = "停用标记ALPHA：" + reply
		}
		if i == 2 {
			reply = "忘记标记BETA：" + reply
		}
		st.recordStudy(sessionID, memory.StudyTurn{
			TargetID: target.ID, Version: target.SemanticVersion,
			Question: fmt.Sprintf("第%d轮问题：编号%05d。", i, 30000+i),
			Reply:    reply,
			Title:    "私人老师",
		})
	}
	initial := studyArchiveBlocksText(st.compress(target, ""))
	if !strings.Contains(initial, "停用标记ALPHA") || !strings.Contains(initial, "忘记标记BETA") {
		t.Fatalf("test setup missing markers: %s", initial)
	}
	findTurnID := func(marker string) string {
		for i := range st.Messages {
			m := &st.Messages[i]
			if strings.Contains(m.Body, marker) && m.StudyID != "" {
				return m.StudyID
			}
		}
		t.Fatalf("marker %q not found in messages", marker)
		return ""
	}
	alphaID := findTurnID("停用标记ALPHA")
	betaID := findTurnID("忘记标记BETA")

	// Disabled memory must not be revived from a cached interval even when
	// the in-memory archive was reset without clearing the cache table.
	if err := st.harness.Store().EditNotebook(alphaID, "disable", ""); err != nil {
		t.Fatal(err)
	}
	st.updateMemory(alphaID, "disable", "")
	afterDisable := studyArchiveBlocksText(st.compress(target, ""))
	if strings.Contains(afterDisable, "停用标记ALPHA") {
		t.Fatalf("disabled memory leaked from cache: %s", afterDisable)
	}

	if err := st.harness.Store().EditNotebook(betaID, "forget", ""); err != nil {
		t.Fatal(err)
	}
	st.updateMemory(betaID, "forget", "")
	afterForget := studyArchiveBlocksText(st.compress(target, ""))
	if strings.Contains(afterForget, "忘记标记BETA") {
		t.Fatalf("forgotten memory leaked from cache: %s", afterForget)
	}

	// A semantic version bump must not reuse old cache rows.
	oldVersion := target.SemanticVersion
	updated := target
	updated.Title = target.Title + "（新版）"
	if _, err := st.harness.Store().UpdateLearningTargetContent(updated); err != nil {
		t.Fatal(err)
	}
	st.RefreshTargetsInternal()
	var current memory.LearningTarget
	for _, candidate := range st.Targets {
		if candidate.ID == target.ID {
			current = candidate
			break
		}
	}
	if current.ID == "" || current.SemanticVersion == oldVersion {
		t.Fatalf("version bump did not update target: %+v", current)
	}
	oldRows, err := st.harness.Store().LoadStudyArchiveCache(sessionID, target.ID, oldVersion, studyArchiveAlgorithm)
	if err != nil || len(oldRows) == 0 {
		t.Fatalf("expected old version cache rows before check: err=%v rows=%d", err, len(oldRows))
	}
	st.archive = studyArchive{}
	if blocks := st.compress(current, ""); len(blocks) != 0 {
		t.Fatalf("new version reused stale cache: %+v", blocks)
	}
	if status := st.acp_status(current); status.SummaryBlocks != 0 || status.ArchivedMessages != 0 {
		t.Fatalf("stale version status leaked cache: %+v", status)
	}
}
