package memory

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func notebookByID(t *testing.T, entries []NotebookEntry, id string) (NotebookEntry, bool) {
	t.Helper()
	for _, e := range entries {
		if e.ID == id {
			return e, true
		}
	}
	return NotebookEntry{}, false
}

func appendNotebookRaw(t *testing.T, st *Store, ev Event, turn StudyTurn) Event {
	t.Helper()
	data, err := json.Marshal(turn)
	if err != nil {
		t.Fatal(err)
	}
	ev.EventType = StudyTurnEvent
	ev.PayloadJSON = string(data)
	saved, err := st.AppendEvent(ev)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func TestNotebookFieldsSourcesCurrentVersionAndOrdering(t *testing.T) {
	st, src, kp, sess := newTutorBase(t)
	target := mustSaveTarget(t, st, LearningTarget{SourceID: src.ID, KPID: kp.ID, Title: kp.Title, Subject: kp.Subject, SourceLocator: "第3页"})
	first, err := st.AppendStudyTurn(sess.ID, StudyTurn{
		TargetID: target.ID, Version: target.SemanticVersion, Question: "为什么只取前三个？", Reply: "因为 K=3。",
		Title: "私人老师", Badge: "连续追问",
		Note: StudyNote{Attempt: "我取了全部", Explanation: "只投票前 K 个", Later: "明天复习"},
	})
	if err != nil {
		t.Fatal(err)
	}
	second := appendNotebookRaw(t, st, Event{SessionID: sess.ID, CreatedAt: first.CreatedAt.Add(time.Second)},
		StudyTurn{TargetID: target.ID, Version: target.SemanticVersion, Question: "那 K=1 呢？", Reply: "只看最近的一个。", Title: "私人老师", Badge: "连续追问"})

	other, err := st.SaveSource(Source{Title: "另一门课", SourceType: "pdf", ContentHash: "other", Subject: "统计"})
	if err != nil {
		t.Fatal(err)
	}
	kp2, err := st.SaveKnowledgePoint(KnowledgePoint{SourceID: other.ID, Subject: other.Subject, Title: "方差", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	sess2, err := st.CreateSession(Session{SourceID: other.ID, Subject: other.Subject})
	if err != nil {
		t.Fatal(err)
	}
	target2 := mustSaveTarget(t, st, LearningTarget{SourceID: other.ID, KPID: kp2.ID, Title: kp2.Title, Subject: kp2.Subject, SourceLocator: "p9"})
	third := appendNotebookRaw(t, st, Event{SessionID: sess2.ID, CreatedAt: first.CreatedAt.Add(2 * time.Second)},
		StudyTurn{TargetID: target2.ID, Version: target2.SemanticVersion, Question: "方差怎么算？", Reply: "离均差平方的均值。", Title: "私人老师", Badge: "讲解"})

	// Non-formal, off-topic, exam, interruption, stale and malformed events are skipped.
	appendNotebookRaw(t, st, Event{SessionID: sess.ID, CreatedAt: first.CreatedAt.Add(3 * time.Second)},
		StudyTurn{TargetID: target.ID, Version: target.SemanticVersion, Question: "偏题", Reply: "偏题回答", Title: "私人老师", OffTopic: true})
	appendNotebookRaw(t, st, Event{SessionID: sess.ID, CreatedAt: first.CreatedAt.Add(4 * time.Second)},
		StudyTurn{TargetID: target.ID, Version: target.SemanticVersion, Question: "考考我", Reply: "题目", Title: "考察题", Badge: "考察题"})
	stale := appendNotebookRaw(t, st, Event{SessionID: sess2.ID, CreatedAt: first.CreatedAt.Add(5 * time.Second)},
		StudyTurn{TargetID: target2.ID, Version: target2.SemanticVersion, Question: "旧版问题", Reply: "旧版讲解", Title: "私人老师", Badge: "连续追问"})
	// A raw interruption/informal event and a broken study_turn payload are ignored.
	if _, err := st.AppendEvent(Event{SessionID: sess.ID, EventType: "study_interrupted", PayloadJSON: `{"question":"打断"}`}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendEvent(Event{SessionID: sess.ID, EventType: "informal_note", PayloadJSON: `{"question":"闲聊"}`}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendEvent(Event{SessionID: sess.ID, EventType: StudyTurnEvent, PayloadJSON: `{bad`}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendEvent(Event{SessionID: "missing-session", EventType: StudyTurnEvent, PayloadJSON: `{"target_id":"` + target.ID + `","version":1,"reply":"x"}`}); err != nil {
		t.Fatal(err)
	}
	// Updating target content bumps its semantic version, making older turns stale.
	target2.Title = "方差（新版）"
	if _, err := st.UpdateLearningTargetContent(target2); err != nil {
		t.Fatal(err)
	}

	entries, err := st.Notebook(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].ID != second.ID || entries[1].ID != first.ID {
		t.Fatalf("want newest-first formal current turns, got %+v", entries)
	}
	got := entries[1]
	if got.SessionID != sess.ID || got.SourceID != src.ID || got.SourceTitle != src.Title ||
		got.TargetID != target.ID || got.TargetTitle != target.Title || got.Locator != "第3页" ||
		got.Question != "为什么只取前三个？" || got.Reply != "因为 K=3。" ||
		got.Attempt != "我取了全部" || got.Explanation != "只投票前 K 个" || got.Later != "明天复习" ||
		got.Version != target.SemanticVersion || !got.CreatedAt.Equal(first.CreatedAt) ||
		got.Disabled || got.Resolved || got.Correction != "" {
		t.Fatalf("unexpected entry: %+v", got)
	}
	if _, ok := notebookByID(t, entries, third.ID); ok {
		t.Fatal("stale target version turn must be skipped after content update")
	}
	if _, ok := notebookByID(t, entries, stale.ID); ok {
		t.Fatal("stale turn must be skipped")
	}
	onlyOther, err := st.Notebook([]string{other.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(onlyOther) == 0 {
		// third is stale now; the other source still has its own session and target.
		newTurn := appendNotebookRaw(t, st, Event{SessionID: sess2.ID},
			StudyTurn{TargetID: target2.ID, Version: 2, Question: "新版问题", Reply: "新版讲解", Title: "私人老师", Badge: "连续追问"})
		onlyOther, err = st.Notebook([]string{other.ID})
		if err != nil {
			t.Fatal(err)
		}
		if len(onlyOther) != 1 || onlyOther[0].ID != newTurn.ID || onlyOther[0].SourceID != other.ID || onlyOther[0].SourceTitle != other.Title {
			t.Fatalf("source filter mismatch: %+v", onlyOther)
		}
	} else if len(onlyOther) != 1 || onlyOther[0].SourceID != other.ID {
		t.Fatalf("source filter mismatch: %+v", onlyOther)
	}
	all, err := st.Notebook(nil)
	if err != nil || len(all) < 2 {
		t.Fatal(all, err)
	}
	for _, e := range all {
		if e.SourceID != src.ID && e.SourceID != other.ID {
			t.Fatalf("unexpected source %+v", e)
		}
	}
	none, err := st.Notebook([]string{"no-such-source"})
	if err != nil || len(none) != 0 {
		t.Fatal(none, err)
	}
}

func TestNotebookEditsReviewAndExclusions(t *testing.T) {
	st, src, kp, sess := newTutorBase(t)
	target := mustSaveTarget(t, st, LearningTarget{SourceID: src.ID, KPID: kp.ID, Title: kp.Title, Subject: kp.Subject})
	turn := StudyTurn{TargetID: target.ID, Version: target.SemanticVersion, Question: "原问题", Reply: "原回答", Title: "私人老师", Badge: "连续追问", Note: StudyNote{Attempt: "原尝试"}}
	ev, err := st.AppendStudyTurn(sess.ID, turn)
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.AppendStudyTurn(sess.ID, StudyTurn{TargetID: target.ID, Version: target.SemanticVersion, Question: "第二问", Reply: "第二答", Title: "私人老师", Badge: "连续追问"})
	if err != nil {
		t.Fatal(err)
	}

	// Existing desktop study_review marks drive Resolved.
	mark, _ := json.Marshal(notebookReviewPayload{TurnID: ev.ID, Done: true})
	if _, err := st.AppendEvent(Event{SessionID: sess.ID, EventType: "study_review", PayloadJSON: string(mark)}); err != nil {
		t.Fatal(err)
	}
	entries, err := st.Notebook(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := notebookByID(t, entries, ev.ID); !ok || !got.Resolved {
		t.Fatalf("study_review mark not reflected: %+v", entries)
	}
	if err := st.EditNotebook(ev.ID, "reopen", ""); err != nil {
		t.Fatal(err)
	}
	entries, _ = st.Notebook(nil)
	if got, _ := notebookByID(t, entries, ev.ID); got.Resolved {
		t.Fatal("reopen must clear resolved")
	}
	if err := st.EditNotebook(ev.ID, "resolve", ""); err != nil {
		t.Fatal(err)
	}
	entries, _ = st.Notebook(nil)
	if got, _ := notebookByID(t, entries, ev.ID); !got.Resolved {
		t.Fatal("resolve must set resolved")
	}

	// Correction stays separate from the student's original question and reply.
	if err := st.EditNotebook(ev.ID, "correct", "  我当时想问的是邻居范围  "); err != nil {
		t.Fatal(err)
	}
	entries, _ = st.Notebook(nil)
	got, _ := notebookByID(t, entries, ev.ID)
	if got.Correction != "我当时想问的是邻居范围" || got.Question != "原问题" || got.Reply != "原回答" || got.Attempt != "原尝试" || !got.Resolved {
		t.Fatalf("correction must not overwrite original words: %+v", got)
	}

	// Disabled items stay visible and are exposed for history filtering.
	if err := st.EditNotebook(ev.ID, "disable", ""); err != nil {
		t.Fatal(err)
	}
	entries, _ = st.Notebook(nil)
	got, ok := notebookByID(t, entries, ev.ID)
	if !ok || !got.Disabled {
		t.Fatalf("disabled entry must remain viewable: %+v", got)
	}
	excl, err := st.NotebookExclusions(sess.ID)
	if err != nil || !excl[ev.ID] || excl[second.ID] {
		t.Fatalf("exclusions after disable: %+v %v", excl, err)
	}
	if err := st.EditNotebook(ev.ID, "enable", ""); err != nil {
		t.Fatal(err)
	}
	entries, _ = st.Notebook(nil)
	if got, _ = notebookByID(t, entries, ev.ID); got.Disabled {
		t.Fatal("enable must clear disabled")
	}
	excl, _ = st.NotebookExclusions(sess.ID)
	if excl[ev.ID] {
		t.Fatal("re-enabled item should not be excluded")
	}

	// Forget removes only recallable memory; raw event stays intact and cannot be revived.
	if err := st.EditNotebook(ev.ID, "forget", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.EditNotebook(ev.ID, "forget", ""); err != nil {
		t.Fatalf("forget should be idempotent: %v", err)
	}
	entries, _ = st.Notebook(nil)
	if _, ok := notebookByID(t, entries, ev.ID); ok {
		t.Fatal("forgotten entry must not be listed")
	}
	excl, _ = st.NotebookExclusions(sess.ID)
	if !excl[ev.ID] {
		t.Fatal("forgotten turn must be excluded from history")
	}
	for _, action := range []string{"enable", "disable", "correct", "resolve", "reopen"} {
		if err := st.EditNotebook(ev.ID, action, "试图恢复"); err == nil {
			t.Fatalf("forgotten entry must reject %s", action)
		}
	}
	events, err := st.ListEvents(sess.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	rawFound := false
	for _, e := range events {
		if e.ID == ev.ID && e.EventType == StudyTurnEvent {
			rawFound = true
			var raw StudyTurn
			if err := json.Unmarshal([]byte(e.PayloadJSON), &raw); err != nil || raw != turn {
				t.Fatalf("raw study_turn was modified: %+v %v", raw, err)
			}
		}
	}
	if !rawFound {
		t.Fatal("forget must preserve raw study_turn event")
	}

	// Rejections: unknown ids/actions, empty correction, non-note and grade events.
	if err := st.EditNotebook("missing", "disable", ""); err == nil {
		t.Fatal("unknown id accepted")
	}
	if err := st.EditNotebook(second.ID, "explode", ""); err == nil {
		t.Fatal("unknown action accepted")
	}
	if err := st.EditNotebook(second.ID, "correct", "   "); err == nil {
		t.Fatal("empty correction accepted")
	}
	grade, err := st.AppendEvent(Event{ID: "grade-attempt-1", SessionID: sess.ID, EventType: "attempt", PayloadJSON: `{"score":1}`})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EditNotebook(grade.ID, "correct", "改成满分"); err == nil {
		t.Fatal("grade event must not be editable")
	}
	if err := st.EditNotebook(grade.ID, "forget", ""); err == nil {
		t.Fatal("grade event must not be forgettable")
	}
	events, _ = st.ListEvents(sess.ID, 0)
	for _, e := range events {
		if e.ID == grade.ID && (e.EventType != "attempt" || e.PayloadJSON != `{"score":1}`) {
			t.Fatalf("grade event changed: %+v", e)
		}
	}

	// Session isolation: exclusions for another session stay empty.
	other, _ := st.SaveSource(Source{Title: "别的资料", SourceType: "pdf", ContentHash: "s3"})
	otherKP, _ := st.SaveKnowledgePoint(KnowledgePoint{SourceID: other.ID, Title: "极限", Enabled: true})
	sessB, _ := st.CreateSession(Session{SourceID: other.ID, Subject: other.Subject})
	targetB := mustSaveTarget(t, st, LearningTarget{SourceID: other.ID, KPID: otherKP.ID, Title: otherKP.Title})
	evB, err := st.AppendStudyTurn(sessB.ID, StudyTurn{TargetID: targetB.ID, Version: targetB.SemanticVersion, Question: "B问", Reply: "B答", Title: "私人老师", Badge: "连续追问"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EditNotebook(evB.ID, "disable", ""); err != nil {
		t.Fatal(err)
	}
	exclB, _ := st.NotebookExclusions(sessB.ID)
	if !exclB[evB.ID] || exclB[ev.ID] {
		t.Fatalf("session exclusions leaked: %+v", exclB)
	}
	exclA, _ := st.NotebookExclusions(sess.ID)
	if exclA[evB.ID] {
		t.Fatalf("session exclusions leaked across sessions: %+v", exclA)
	}

	// Stale-version and off-topic turns cannot be edited either.
	targetB.Title = "极限（新版）"
	if _, err := st.UpdateLearningTargetContent(targetB); err != nil {
		t.Fatal(err)
	}
	if err := st.EditNotebook(evB.ID, "enable", ""); err == nil {
		t.Fatal("stale-version turn must not be editable")
	}
	off, err := st.AppendStudyTurn(sessB.ID, StudyTurn{TargetID: targetB.ID, Version: 2, Question: "偏题", Reply: "偏题答", Title: "私人老师", OffTopic: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EditNotebook(off.ID, "disable", ""); err == nil || !strings.Contains(err.Error(), "正式") {
		t.Fatalf("off-topic turn must not be editable: %v", err)
	}
}

func TestNotebookExclusionsDerivedFromRawReviewAndEdits(t *testing.T) {
	st, src, kp, sess := newTutorBase(t)
	target := mustSaveTarget(t, st, LearningTarget{SourceID: src.ID, KPID: kp.ID, Title: kp.Title, Subject: kp.Subject})
	a, err := st.AppendStudyTurn(sess.ID, StudyTurn{TargetID: target.ID, Version: target.SemanticVersion, Question: "a", Reply: "A", Title: "私人老师", Badge: "连续追问"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.AppendStudyTurn(sess.ID, StudyTurn{TargetID: target.ID, Version: target.SemanticVersion, Question: "b", Reply: "B", Title: "私人老师", Badge: "连续追问"})
	if err != nil {
		t.Fatal(err)
	}
	empty, err := st.NotebookExclusions(sess.ID)
	if err != nil || len(empty) != 0 {
		t.Fatal(empty, err)
	}
	if err := st.EditNotebook(a.ID, "disable", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.EditNotebook(b.ID, "forget", ""); err != nil {
		t.Fatal(err)
	}
	excl, err := st.NotebookExclusions(sess.ID)
	if err != nil || !excl[a.ID] || !excl[b.ID] || len(excl) != 2 {
		t.Fatalf("want both disabled and forgotten exclusions, got %+v %v", excl, err)
	}
	// Enabling the non-forgotten item clears only its own exclusion.
	if err := st.EditNotebook(a.ID, "disable", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.EditNotebook(a.ID, "enable", ""); err != nil {
		t.Fatal(err)
	}
	excl, _ = st.NotebookExclusions(sess.ID)
	if excl[a.ID] || !excl[b.ID] {
		t.Fatalf("unexpected exclusions after re-enable: %+v", excl)
	}
}
