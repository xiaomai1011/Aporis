package memory

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// NotebookEditEvent stores user edits applied over raw study_turn events.
// The original exchange is never rewritten.
const NotebookEditEvent = "notebook_edit"

const studyReviewNotebookEvent = "study_review"

// NotebookEntry is one editable learning-memory item for a course source.
// ID is the raw study_turn Event.ID. Correction is always separate from
// Question so a user's correction is never passed off as their original words.
type NotebookEntry struct {
	ID          string
	SessionID   string
	SourceID    string
	SourceTitle string
	TargetID    string
	TargetTitle string
	Locator     string
	Question    string
	Reply       string
	Attempt     string
	Explanation string
	Later       string
	Correction  string
	Version     int
	CreatedAt   time.Time
	Disabled    bool
	Resolved    bool
}

type notebookEditPayload struct {
	TurnID string `json:"turn_id"`
	Action string `json:"action"`
	Text   string `json:"text,omitempty"`
}

type notebookReviewPayload struct {
	TurnID string `json:"turn_id"`
	Done   bool   `json:"done"`
}

type notebookOverlay struct {
	disabled    bool
	forgotten   bool
	correction  string
	resolved    bool
	resolvedSet bool
}

type notebookTargetRow struct {
	id, title, sourceID, locator string
	version                      int
}

type notebookState struct {
	entries    []NotebookEntry
	exclusions map[string]bool
	overlays   map[string]notebookOverlay
}

func notebookEligibleTurn(turn StudyTurn) bool {
	if turn.OffTopic || strings.TrimSpace(turn.TargetID) == "" || strings.TrimSpace(turn.Reply) == "" || turn.Version <= 0 {
		return false
	}
	// A study_turn should describe a real lesson or follow-up, never an exam,
	// interruption, refusal/cancel placeholder or explicitly informal item.
	marker := turn.Badge + " " + turn.Title
	for _, word := range []string{
		"偏题", "考试", "考察题", "隐藏", "交卷", "参考解析", "作答", "评分", "补答", "复测", "出题", "已打断", "打断", "回答中断",
		"中断", "待确认", "已延后", "已取消", "已拒绝", "非正式",
	} {
		if strings.Contains(marker, word) {
			return false
		}
	}
	return true
}

// applyNotebookEvent folds edit/review events into overlays in event order.
func applyNotebookEvent(ev Event, overlays map[string]notebookOverlay) {
	switch ev.EventType {
	case NotebookEditEvent:
		var p notebookEditPayload
		if json.Unmarshal([]byte(ev.PayloadJSON), &p) != nil || p.TurnID == "" {
			return
		}
		o := overlays[p.TurnID]
		switch p.Action {
		case "correct":
			o.correction = strings.TrimSpace(p.Text)
		case "disable":
			o.disabled = true
		case "enable":
			if !o.forgotten {
				o.disabled = false
			}
		case "forget":
			o.forgotten = true
		case "resolve":
			o.resolved, o.resolvedSet = true, true
		case "reopen":
			o.resolved, o.resolvedSet = false, true
		default:
			return
		}
		overlays[p.TurnID] = o
	case studyReviewNotebookEvent:
		var p notebookReviewPayload
		if json.Unmarshal([]byte(ev.PayloadJSON), &p) != nil || p.TurnID == "" {
			return
		}
		o := overlays[p.TurnID]
		o.resolved, o.resolvedSet = p.Done, true
		overlays[p.TurnID] = o
	}
}

// notebookState loads all relevant events and lookup tables in a fixed number
// of batch queries so listing memory never runs a query per entry.
func (s *Store) notebookState(sessionID string, sourceIDs []string) (notebookState, error) {
	state := notebookState{exclusions: map[string]bool{}, overlays: map[string]notebookOverlay{}}
	query := `SELECT e.id, e.session_id, e.event_type, e.payload_json, e.created_at
		FROM events e JOIN sessions s ON s.id = e.session_id
		WHERE e.event_type IN (?,?,?)`
	args := []any{StudyTurnEvent, NotebookEditEvent, studyReviewNotebookEvent}
	if sessionID != "" {
		query += ` AND e.session_id = ?`
		args = append(args, sessionID)
	}
	if len(sourceIDs) == 1 && sourceIDs[0] != "" {
		query += ` AND s.source_id = ?`
		args = append(args, sourceIDs[0])
	}
	query += ` ORDER BY e.created_at ASC, e.rowid ASC`

	type eventRow struct {
		id, sessionID, eventType, payload, created string
	}
	events, err := queryList(s, query, args, func(sc rowScanner) (eventRow, error) {
		var r eventRow
		err := sc.Scan(&r.id, &r.sessionID, &r.eventType, &r.payload, &r.created)
		return r, err
	})
	if err != nil {
		return state, err
	}

	type sessionRow struct{ id, sourceID string }
	sessionRows, err := queryList(s, `SELECT id, source_id FROM sessions`, nil, func(sc rowScanner) (sessionRow, error) {
		var r sessionRow
		err := sc.Scan(&r.id, &r.sourceID)
		return r, err
	})
	if err != nil {
		return state, err
	}
	sessionSources := make(map[string]string, len(sessionRows))
	for _, r := range sessionRows {
		sessionSources[r.id] = r.sourceID
	}

	type sourceRow struct{ id, title string }
	sourceRows, err := queryList(s, `SELECT id, title FROM sources`, nil, func(sc rowScanner) (sourceRow, error) {
		var r sourceRow
		err := sc.Scan(&r.id, &r.title)
		return r, err
	})
	if err != nil {
		return state, err
	}
	sourceTitles := make(map[string]string, len(sourceRows))
	for _, r := range sourceRows {
		sourceTitles[r.id] = r.title
	}

	targetRows, err := queryList(s, `SELECT id, title, source_id, source_locator, semantic_version FROM learning_targets WHERE status NOT IN ('archived','merged') AND merged_into_id=''`, nil, func(sc rowScanner) (notebookTargetRow, error) {
		var r notebookTargetRow
		err := sc.Scan(&r.id, &r.title, &r.sourceID, &r.locator, &r.version)
		return r, err
	})
	if err != nil {
		return state, err
	}
	targets := make(map[string]notebookTargetRow, len(targetRows))
	for _, r := range targetRows {
		targets[r.id] = r
	}

	allowed := map[string]bool{}
	for _, id := range sourceIDs {
		if id != "" {
			allowed[id] = true
		}
	}
	restrictSource := len(allowed) > 0

	type rawTurn struct {
		ev   eventRow
		turn StudyTurn
		ok   bool
	}
	raw := make([]rawTurn, 0)
	rawIDs := map[string]bool{}
	for _, ev := range events {
		if ev.eventType != StudyTurnEvent {
			applyNotebookEvent(Event{ID: ev.id, SessionID: ev.sessionID, EventType: ev.eventType, PayloadJSON: ev.payload}, state.overlays)
			continue
		}
		rawIDs[ev.id] = true
		var turn StudyTurn
		ok := json.Unmarshal([]byte(ev.payload), &turn) == nil
		raw = append(raw, rawTurn{ev: ev, turn: turn, ok: ok})
	}

	for id, o := range state.overlays {
		if rawIDs[id] && (o.disabled || o.forgotten) {
			state.exclusions[id] = true
		}
	}

	entries := make([]NotebookEntry, 0, len(raw))
	for _, rt := range raw {
		if !rt.ok {
			continue
		}
		overlay := state.overlays[rt.ev.id]
		if overlay.forgotten || !notebookEligibleTurn(rt.turn) {
			continue
		}
		sourceID, sessionOK := sessionSources[rt.ev.sessionID]
		if !sessionOK || sourceID == "" {
			continue
		}
		sourceTitle, sourceOK := sourceTitles[sourceID]
		if !sourceOK {
			continue
		}
		if restrictSource && !allowed[sourceID] {
			continue
		}
		target, targetOK := targets[rt.turn.TargetID]
		if !targetOK || target.id != rt.turn.TargetID || target.sourceID != sourceID {
			continue
		}
		if rt.turn.Version != target.version {
			continue
		}
		later := rt.turn.Note.Later
		if overlay.resolvedSet && strings.TrimSpace(later) == "" {
			later = rt.turn.Question
		}
		entries = append(entries, NotebookEntry{
			ID:          rt.ev.id,
			SessionID:   rt.ev.sessionID,
			SourceID:    sourceID,
			SourceTitle: sourceTitle,
			TargetID:    target.id,
			TargetTitle: target.title,
			Locator:     target.locator,
			Question:    rt.turn.Question,
			Reply:       rt.turn.Reply,
			Attempt:     rt.turn.Note.Attempt,
			Explanation: rt.turn.Note.Explanation,
			Later:       later,
			Correction:  overlay.correction,
			Version:     rt.turn.Version,
			CreatedAt:   parseTime(rt.ev.created),
			Disabled:    overlay.disabled,
			Resolved:    overlay.resolved,
		})
	}
	// Events were read oldest first; notebook lists newest first.
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
	state.entries = entries
	return state, nil
}

// Notebook returns editable learning memory for the given sources (all sources
// when sourceIDs is empty), newest first. Entries always point at a live source
// and the target's current semantic version.
func (s *Store) Notebook(sourceIDs []string) ([]NotebookEntry, error) {
	state, err := s.notebookState("", sourceIDs)
	if err != nil {
		return nil, err
	}
	return state.entries, nil
}

// NotebookExclusions returns raw turn IDs hidden from study history assembly:
// entries the user disabled and entries they forgot.
func (s *Store) NotebookExclusions(sessionID string) (map[string]bool, error) {
	state, err := s.notebookState(sessionID, nil)
	if err != nil {
		return nil, err
	}
	return state.exclusions, nil
}

// EditNotebook appends a user edit over a raw study_turn. Original chat events
// are preserved, corrections stay distinguishable from the student's original
// question, and grades/attempts can never be modified here.
func (s *Store) EditNotebook(id, action, text string) error {
	switch action {
	case "correct", "disable", "enable", "forget", "resolve", "reopen":
	default:
		return errors.New("不支持的笔记操作")
	}
	if strings.TrimSpace(id) == "" {
		return errors.New("缺少记忆条目")
	}
	correction := strings.TrimSpace(text)
	if action == "correct" && correction == "" {
		return errors.New("更正内容不能为空")
	}

	var sessionID, eventType, payload string
	err := s.db.QueryRow(`SELECT session_id, event_type, payload_json FROM events WHERE id = ?`, id).
		Scan(&sessionID, &eventType, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("学习记忆不存在")
	}
	if err != nil {
		return err
	}
	if eventType != StudyTurnEvent {
		return errors.New("只能编辑学习记忆，不能修改成绩或其他记录")
	}
	var turn StudyTurn
	if err := json.Unmarshal([]byte(payload), &turn); err != nil {
		return errors.New("学习记录已损坏")
	}
	if !notebookEligibleTurn(turn) {
		return errors.New("该记录不属于正式学习笔记")
	}

	// Respect the session's source and the target's current version.
	sourceID, sourceOK := s.notebookSessionSource(sessionID)
	if !sourceOK {
		return errors.New("学习会话或资料不存在")
	}
	target, err := getLearningTargetWith(s.db, turn.TargetID)
	if err != nil {
		return errors.New("学习目标不存在")
	}
	if target.SourceID != sourceID || target.SemanticVersion != turn.Version || target.MergedIntoID != "" || target.Status == TargetMerged || target.Status == TargetArchived {
		return errors.New("知识点已更新或不属于该资料，无法修改旧记忆")
	}
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sources WHERE id = ?`, sourceID).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return errors.New("资料来源不存在")
	}

	state, err := s.notebookState(sessionID, nil)
	if err != nil {
		return err
	}
	if overlay := state.overlays[id]; overlay.forgotten {
		if action == "forget" {
			return nil
		}
		return errors.New("已忘记的记忆不可恢复或修改")
	}

	var ev Event
	if action == "resolve" || action == "reopen" {
		data, err := json.Marshal(notebookReviewPayload{TurnID: id, Done: action == "resolve"})
		if err != nil {
			return err
		}
		ev = Event{SessionID: sessionID, KPID: "", EventType: studyReviewNotebookEvent, PayloadJSON: string(data)}
	} else {
		data, err := json.Marshal(notebookEditPayload{TurnID: id, Action: action, Text: correction})
		if err != nil {
			return err
		}
		ev = Event{SessionID: sessionID, EventType: NotebookEditEvent, PayloadJSON: string(data)}
	}
	_, err = s.AppendEvent(ev)
	return err
}

func (s *Store) notebookSessionSource(sessionID string) (string, bool) {
	if sessionID == "" {
		return "", false
	}
	var sourceID string
	if err := s.db.QueryRow(`SELECT source_id FROM sessions WHERE id = ?`, sessionID).Scan(&sourceID); err != nil || sourceID == "" {
		return "", false
	}
	return sourceID, true
}
