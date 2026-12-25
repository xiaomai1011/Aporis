package memory

import (
	"encoding/json"
	"errors"
	"strings"
)

const StudyTurnEvent = "study_turn"

// StudyNote is a set of optional excerpts, never evidence of mastery.
type StudyNote struct {
	Attempt     string `json:"attempt,omitempty"`
	Later       string `json:"later,omitempty"`
	Explanation string `json:"explanation,omitempty"`
}

// StudyTurn stores the two speakers together. A lesson requested by a button
// has no student message. The quoted source is not the student's own work.
type StudyTurn struct {
	Experiment string    `json:"experiment,omitempty"`
	TargetID   string    `json:"target_id"`
	Version    int       `json:"version"`
	Question   string    `json:"question,omitempty"`
	Excerpt    string    `json:"excerpt,omitempty"`
	Reply      string    `json:"reply"`
	Title      string    `json:"title"`
	Badge      string    `json:"badge,omitempty"`
	OffTopic   bool      `json:"off_topic,omitempty"`
	Note       StudyNote `json:"note,omitempty"`
}

// AppendStudyTurn updates recency only when the full exchange can be saved
// against the original session and target.
func (s *Store) AppendStudyTurn(sessionID string, turn StudyTurn) (Event, error) {
	if sessionID == "" || turn.TargetID == "" || strings.TrimSpace(turn.Reply) == "" {
		return Event{}, errors.New("学习记录缺少会话、目标或讲解")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Event{}, err
	}
	defer tx.Rollback()
	target, err := getLearningTargetWith(tx, turn.TargetID)
	if err != nil {
		return Event{}, err
	}
	if target.SemanticVersion != turn.Version {
		return Event{}, errors.New("知识点已更新，请重新提问")
	}
	now := nowUTC()
	result, err := tx.Exec("UPDATE sessions SET updated_at = ? WHERE id = ? AND source_id = ?", formatTime(now), sessionID, target.SourceID)
	if err != nil {
		return Event{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return Event{}, errors.New("学习会话与所选资料不匹配")
	}
	data, err := json.Marshal(turn)
	if err != nil {
		return Event{}, err
	}
	ev := Event{ID: newID(), SessionID: sessionID, KPID: target.KPID, EventType: StudyTurnEvent, PayloadJSON: string(data), CreatedAt: now}
	_, err = tx.Exec("INSERT INTO events (id, session_id, kp_id, event_type, payload_json, created_at) VALUES (?,?,?,?,?,?)",
		ev.ID, ev.SessionID, ev.KPID, ev.EventType, ev.PayloadJSON, formatTime(now))
	if err != nil {
		return Event{}, err
	}
	return ev, tx.Commit()
}
