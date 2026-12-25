package memory

import (
	"encoding/json"
	"testing"
)

func TestStudyTurnScopeAndVersion(t *testing.T) {
	st, src, kp, sess := newTutorBase(t)
	target := mustSaveTarget(t, st, LearningTarget{SourceID: src.ID, KPID: kp.ID, Title: kp.Title, Subject: kp.Subject})
	turn := StudyTurn{TargetID: target.ID, Version: target.SemanticVersion, Question: "我取前三个", Reply: "我替你算第四个", Note: StudyNote{Attempt: "我取前三个"}}
	other, err := st.SaveSource(Source{Title: "另一本书", SourceType: "pdf", ContentHash: "other"})
	if err != nil {
		t.Fatal(err)
	}
	otherSession, err := st.CreateSession(Session{SourceID: other.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendStudyTurn(otherSession.ID, turn); err == nil {
		t.Fatal("cross-source write")
	}
	stale := turn
	stale.Version++
	if _, err := st.AppendStudyTurn(sess.ID, stale); err == nil {
		t.Fatal("stale version accepted")
	}
	if _, err := st.AppendStudyTurn(sess.ID, turn); err != nil {
		t.Fatal(err)
	}
	events, err := st.ListEvents("", 0)
	if err != nil || len(events) != 1 || events[0].KPID != kp.ID || events[0].SessionID != sess.ID {
		t.Fatal(events, err)
	}
	var got StudyTurn
	if err := json.Unmarshal([]byte(events[0].PayloadJSON), &got); err != nil || got != turn {
		t.Fatal(got, err)
	}
	if after, err := st.GetSession(sess.ID); err != nil || !after.UpdatedAt.Equal(events[0].CreatedAt) {
		t.Fatal(after, err)
	}
}
