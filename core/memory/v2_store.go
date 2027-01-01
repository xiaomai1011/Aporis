package memory

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
)

const managedFileCols = `id, content_hash, orig_name, stored_path, mime_type, page_count, byte_size, source_id, created_at`

func scanManagedFile(sc rowScanner) (ManagedFile, error) {
	var file ManagedFile
	var created string
	err := sc.Scan(&file.ID, &file.ContentHash, &file.OrigName, &file.StoredPath, &file.MIMEType,
		&file.PageCount, &file.ByteSize, &file.SourceID, &created)
	file.CreatedAt = parseTime(created)
	return file, err
}

// UpsertManagedFile 按 content_hash 去重保存托管文件；命中已有记录时复用原 ID，
// 并仅在 stored_path/source_id 等字段缺失时补齐。
func (s *Store) UpsertManagedFile(f ManagedFile) (ManagedFile, error) {
	f.ContentHash = strings.TrimSpace(f.ContentHash)
	if f.ContentHash == "" {
		return f, errors.New("托管文件缺少 content_hash")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return f, err
	}
	defer tx.Rollback()

	existing, err := scanManagedFile(tx.QueryRow(`SELECT `+managedFileCols+` FROM managed_files WHERE content_hash = ?`, f.ContentHash))
	if err == nil {
		changed := false
		if existing.StoredPath == "" && f.StoredPath != "" {
			existing.StoredPath = f.StoredPath
			changed = true
		}
		if existing.SourceID == "" && f.SourceID != "" {
			existing.SourceID = f.SourceID
			changed = true
		}
		if existing.OrigName == "" && f.OrigName != "" {
			existing.OrigName = f.OrigName
			changed = true
		}
		if existing.MIMEType == "" && f.MIMEType != "" {
			existing.MIMEType = f.MIMEType
			changed = true
		}
		if existing.PageCount == 0 && f.PageCount != 0 {
			existing.PageCount = f.PageCount
			changed = true
		}
		if existing.ByteSize == 0 && f.ByteSize != 0 {
			existing.ByteSize = f.ByteSize
			changed = true
		}
		if changed {
			if _, err := tx.Exec(`UPDATE managed_files SET orig_name=?, stored_path=?, mime_type=?, page_count=?, byte_size=?, source_id=? WHERE id=?`,
				existing.OrigName, existing.StoredPath, existing.MIMEType, existing.PageCount, existing.ByteSize, existing.SourceID, existing.ID); err != nil {
				return f, err
			}
		}
		if err := tx.Commit(); err != nil {
			return f, err
		}
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return f, err
	}

	if f.ID == "" {
		f.ID = newID()
	}
	if f.CreatedAt.IsZero() {
		f.CreatedAt = nowUTC()
	} else {
		f.CreatedAt = f.CreatedAt.UTC()
	}
	if _, err := tx.Exec(`INSERT INTO managed_files (`+managedFileCols+`) VALUES (?,?,?,?,?,?,?,?,?)`,
		f.ID, f.ContentHash, f.OrigName, f.StoredPath, f.MIMEType, f.PageCount, f.ByteSize, f.SourceID, formatV2Time(f.CreatedAt)); err != nil {
		return f, err
	}
	if err := tx.Commit(); err != nil {
		return f, err
	}
	return f, nil
}

// GetManagedFile 按 ID 读取托管文件。
func (s *Store) GetManagedFile(id string) (ManagedFile, error) {
	file, err := scanManagedFile(s.db.QueryRow(`SELECT `+managedFileCols+` FROM managed_files WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return file, notFound("托管文件", id)
	}
	return file, err
}

// FindManagedFileByHash 按内容哈希查找托管文件。
func (s *Store) FindManagedFileByHash(hash string) (ManagedFile, bool, error) {
	file, err := scanManagedFile(s.db.QueryRow(`SELECT `+managedFileCols+` FROM managed_files WHERE content_hash = ?`, strings.TrimSpace(hash)))
	if errors.Is(err, sql.ErrNoRows) {
		return ManagedFile{}, false, nil
	}
	if err != nil {
		return ManagedFile{}, false, err
	}
	return file, true, nil
}

// ListManagedFiles 列出全部托管文件。
func (s *Store) ListManagedFiles() ([]ManagedFile, error) {
	return queryList(s, `SELECT `+managedFileCols+` FROM managed_files ORDER BY created_at ASC, id ASC`, nil, scanManagedFile)
}

// UpdateManagedFileSourceID 更新托管文件关联的 v1 source_id。
func (s *Store) UpdateManagedFileSourceID(fileID, sourceID string) error {
	res, err := s.db.Exec(`UPDATE managed_files SET source_id = ? WHERE id = ?`, sourceID, fileID)
	if err != nil {
		return err
	}
	return requireRow(res, "托管文件", fileID)
}

const studySessionCols = `id, title, folder, active_file_id, last_page, handout_json, rolling_summary, summarized_until_seq, archived, legacy_session_id, created_at, updated_at`

func scanStudySession(sc rowScanner) (StudySession, error) {
	var sess StudySession
	var archived int
	var created, updated string
	err := sc.Scan(&sess.ID, &sess.Title, &sess.Folder, &sess.ActiveFileID, &sess.LastPage,
		&sess.HandoutJSON, &sess.RollingSummary, &sess.SummarizedUntilSeq, &archived,
		&sess.LegacySessionID, &created, &updated)
	sess.Archived = archived != 0
	sess.CreatedAt, sess.UpdatedAt = parseTime(created), parseTime(updated)
	return sess, err
}

// CreateStudySession 新建粗会话，允许零文件起手。
func (s *Store) CreateStudySession(sess StudySession) (StudySession, error) {
	if sess.ID == "" {
		sess.ID = newID()
	}
	if sess.LastPage <= 0 {
		sess.LastPage = 1
	}
	if strings.TrimSpace(sess.HandoutJSON) == "" {
		sess.HandoutJSON = "{}"
	}
	now := nowUTC()
	if sess.CreatedAt.IsZero() {
		sess.CreatedAt = now
	} else {
		sess.CreatedAt = sess.CreatedAt.UTC()
	}
	if sess.UpdatedAt.IsZero() {
		sess.UpdatedAt = sess.CreatedAt
	} else {
		sess.UpdatedAt = sess.UpdatedAt.UTC()
	}
	_, err := s.db.Exec(`INSERT INTO study_sessions (`+studySessionCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		sess.ID, sess.Title, sess.Folder, sess.ActiveFileID, sess.LastPage, sess.HandoutJSON,
		sess.RollingSummary, sess.SummarizedUntilSeq, boolToInt(sess.Archived), sess.LegacySessionID,
		formatV2Time(sess.CreatedAt), formatV2Time(sess.UpdatedAt))
	if err != nil {
		return sess, err
	}
	return sess, nil
}

// GetStudySession 按 ID 读取粗会话。
func (s *Store) GetStudySession(id string) (StudySession, error) {
	sess, err := scanStudySession(s.db.QueryRow(`SELECT `+studySessionCols+` FROM study_sessions WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return sess, notFound("学习会话", id)
	}
	return sess, err
}

// ListStudySessions 列出粗会话，默认过滤归档会话，按 updated_at 倒序。
func (s *Store) ListStudySessions(includeArchived bool) ([]StudySession, error) {
	q := `SELECT ` + studySessionCols + ` FROM study_sessions`
	if !includeArchived {
		q += ` WHERE archived = 0`
	}
	q += ` ORDER BY updated_at DESC, id ASC`
	return queryList(s, q, nil, scanStudySession)
}

// UpdateStudySession 更新粗会话的可变字段并保留 created_at。
func (s *Store) UpdateStudySession(sess StudySession) (StudySession, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return sess, err
	}
	defer tx.Rollback()

	existing, err := scanStudySession(tx.QueryRow(`SELECT `+studySessionCols+` FROM study_sessions WHERE id = ?`, sess.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return sess, notFound("学习会话", sess.ID)
	}
	if err != nil {
		return sess, err
	}
	if sess.LastPage <= 0 {
		sess.LastPage = 1
	}
	if strings.TrimSpace(sess.HandoutJSON) == "" {
		sess.HandoutJSON = "{}"
	}
	if sess.RollingSummary == "" && sess.SummarizedUntilSeq == 0 {
		sess.RollingSummary = existing.RollingSummary
		sess.SummarizedUntilSeq = existing.SummarizedUntilSeq
	}
	sess.CreatedAt = existing.CreatedAt
	if sess.UpdatedAt.IsZero() || sess.UpdatedAt.Equal(existing.UpdatedAt) {
		sess.UpdatedAt = nextTimestamp(existing.UpdatedAt)
	} else {
		sess.UpdatedAt = sess.UpdatedAt.UTC()
	}
	if _, err := tx.Exec(`UPDATE study_sessions SET title=?, folder=?, active_file_id=?, last_page=?, handout_json=?, rolling_summary=?, summarized_until_seq=?, archived=?, legacy_session_id=?, updated_at=? WHERE id=?`,
		sess.Title, sess.Folder, sess.ActiveFileID, sess.LastPage, sess.HandoutJSON,
		sess.RollingSummary, sess.SummarizedUntilSeq, boolToInt(sess.Archived),
		sess.LegacySessionID, formatV2Time(sess.UpdatedAt), sess.ID); err != nil {
		return sess, err
	}
	if err := tx.Commit(); err != nil {
		return sess, err
	}
	return sess, nil
}

// UpdateStudySessionSummary 原子推进会话前情备忘与已压缩水位，不回退旧水位。
func (s *Store) UpdateStudySessionSummary(sessionID, summary string, untilSeq int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var existing int
	if err := tx.QueryRow(`SELECT summarized_until_seq FROM study_sessions WHERE id = ?`, sessionID).Scan(&existing); errors.Is(err, sql.ErrNoRows) {
		return notFound("学习会话", sessionID)
	} else if err != nil {
		return err
	}
	if untilSeq < existing {
		return nil
	}
	if _, err := tx.Exec(`UPDATE study_sessions SET rolling_summary = ?, summarized_until_seq = ? WHERE id = ?`,
		strings.TrimSpace(summary), untilSeq, sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

// GetLearnerProfile 读取跨会话学习小档案；尚无记录时返回零值且不报错。
func (s *Store) GetLearnerProfile() (LearnerProfile, error) {
	var content, updated string
	err := s.db.QueryRow(`SELECT content, updated_at FROM learner_profile WHERE id = 'default'`).Scan(&content, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return LearnerProfile{}, nil
	}
	if err != nil {
		return LearnerProfile{}, err
	}
	return LearnerProfile{Content: content, UpdatedAt: parseTime(updated)}, nil
}

// SaveLearnerProfile 写入跨会话学习小档案并返回落库后的结果。
func (s *Store) SaveLearnerProfile(content string) (LearnerProfile, error) {
	content = strings.TrimSpace(content)
	now := nowUTC()
	if _, err := s.db.Exec(`INSERT OR REPLACE INTO learner_profile (id, content, updated_at) VALUES ('default', ?, ?)`,
		content, formatV2Time(now)); err != nil {
		return LearnerProfile{}, err
	}
	return LearnerProfile{Content: content, UpdatedAt: now}, nil
}

// UpdateStudySessionPage 更新会话当前页码并刷新 updated_at。
func (s *Store) UpdateStudySessionPage(sessionID string, page int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var updated string
	if err := tx.QueryRow(`SELECT updated_at FROM study_sessions WHERE id = ?`, sessionID).Scan(&updated); errors.Is(err, sql.ErrNoRows) {
		return notFound("学习会话", sessionID)
	} else if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE study_sessions SET last_page = ?, updated_at = ? WHERE id = ?`,
		page, formatV2Time(nextTimestamp(parseTime(updated))), sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateStudySessionHandout 保存动态讲义 JSON 并刷新会话更新时间。
func (s *Store) UpdateStudySessionHandout(sessionID string, handout DynamicHandout) error {
	if strings.TrimSpace(handout.UpdatedAt) == "" {
		handout.UpdatedAt = formatTime(nowUTC())
	}
	if handout.Steps == nil {
		handout.Steps = []HandoutStep{}
	}
	if handout.Sections == nil {
		handout.Sections = []HandoutSection{}
	}
	if handout.Widgets == nil {
		handout.Widgets = []HandoutWidget{}
	}
	if handout.Citations == nil {
		handout.Citations = []SessionCitation{}
	}
	raw, err := json.Marshal(handout)
	if err != nil {
		return fmt.Errorf("序列化动态讲义失败: %w", err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var updated string
	if err := tx.QueryRow(`SELECT updated_at FROM study_sessions WHERE id = ?`, sessionID).Scan(&updated); errors.Is(err, sql.ErrNoRows) {
		return notFound("学习会话", sessionID)
	} else if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE study_sessions SET handout_json = ?, updated_at = ? WHERE id = ?`,
		string(raw), formatV2Time(nextTimestamp(parseTime(updated))), sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

// AttachFileToSession 将托管文件挂接到粗会话；active_file_id 为空或 role=primary 时切换当前文件。
func (s *Store) AttachFileToSession(sessionID, fileID, role string) error {
	role = strings.TrimSpace(role)
	if role == "" {
		role = "primary"
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var sessionUpdated string
	if err := tx.QueryRow(`SELECT updated_at FROM study_sessions WHERE id = ?`, sessionID).Scan(&sessionUpdated); errors.Is(err, sql.ErrNoRows) {
		return notFound("学习会话", sessionID)
	} else if err != nil {
		return err
	}
	var exists int
	if err := tx.QueryRow(`SELECT 1 FROM managed_files WHERE id = ?`, fileID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return notFound("托管文件", fileID)
	} else if err != nil {
		return err
	}

	now := formatV2Time(nextTimestamp(parseTime(sessionUpdated)))
	if _, err := tx.Exec(`INSERT INTO session_files (session_id, file_id, role, attached_at) VALUES (?,?,?,?)
		ON CONFLICT(session_id, file_id) DO UPDATE SET role = excluded.role, attached_at = excluded.attached_at`,
		sessionID, fileID, role, now); err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE study_sessions
		SET active_file_id = CASE WHEN active_file_id = '' OR ? = 'primary' THEN ? ELSE active_file_id END,
		    updated_at = ?
		WHERE id = ?`, role, fileID, now, sessionID)
	if err != nil {
		return err
	}
	if err := requireRow(res, "学习会话", sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

// ListSessionFiles 列出会话挂接的托管文件。
func (s *Store) ListSessionFiles(sessionID string) ([]ManagedFile, error) {
	return queryList(s, `SELECT mf.id, mf.content_hash, mf.orig_name, mf.stored_path, mf.mime_type,
		mf.page_count, mf.byte_size, mf.source_id, mf.created_at
		FROM session_files sf JOIN managed_files mf ON mf.id = sf.file_id
		WHERE sf.session_id = ? ORDER BY sf.attached_at ASC, mf.id ASC`, []any{sessionID}, scanManagedFile)
}

// DeleteStudySession 删除粗会话并级联清理挂接关系与消息。
func (s *Store) DeleteStudySession(sessionID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM study_sessions WHERE id = ?`, sessionID)
	if err != nil {
		return err
	}
	if err := requireRow(res, "学习会话", sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

const sessionMessageCols = `id, session_id, seq, role, content, attachments_json, citations_json, whisper_note, created_at`

func scanSessionMessage(sc rowScanner) (SessionMessage, error) {
	var msg SessionMessage
	var attachmentsJSON, citationsJSON, created string
	err := sc.Scan(&msg.ID, &msg.SessionID, &msg.Seq, &msg.Role, &msg.Content,
		&attachmentsJSON, &citationsJSON, &msg.WhisperNote, &created)
	if err != nil {
		return msg, err
	}
	msg.Attachments, err = decodeConceptJSON[SessionMessageAttachment](attachmentsJSON, "attachments")
	if err != nil {
		return msg, err
	}
	msg.Citations, err = decodeConceptJSON[SessionCitation](citationsJSON, "citations")
	if err != nil {
		return msg, err
	}
	msg.CreatedAt = parseTime(created)
	return msg, nil
}

// AppendSessionMessage 追加一条会话原文消息，自动递增 seq 并刷新会话 updated_at。
func (s *Store) AppendSessionMessage(msg SessionMessage) (SessionMessage, error) {
	if strings.TrimSpace(msg.SessionID) == "" {
		return msg, errors.New("消息缺少 session_id")
	}
	if msg.ID == "" {
		msg.ID = newID()
	}
	msg.Role = strings.TrimSpace(msg.Role)
	if msg.Role == "" {
		msg.Role = "user"
	}
	switch msg.Role {
	case "user", "assistant", "quiz", "system":
	default:
		return msg, fmt.Errorf("非法会话消息角色: %q", msg.Role)
	}
	if msg.Attachments == nil {
		msg.Attachments = []SessionMessageAttachment{}
	}
	if msg.Citations == nil {
		msg.Citations = []SessionCitation{}
	}
	attachmentsJSON, err := encodeConceptJSON(msg.Attachments)
	if err != nil {
		return msg, fmt.Errorf("序列化消息附件失败: %w", err)
	}
	citationsJSON, err := encodeConceptJSON(msg.Citations)
	if err != nil {
		return msg, fmt.Errorf("序列化消息引用失败: %w", err)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return msg, err
	}
	defer tx.Rollback()

	var sessionUpdated string
	if err := tx.QueryRow(`SELECT updated_at FROM study_sessions WHERE id = ?`, msg.SessionID).Scan(&sessionUpdated); errors.Is(err, sql.ErrNoRows) {
		return msg, notFound("学习会话", msg.SessionID)
	} else if err != nil {
		return msg, err
	}
	var maxSeq int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(seq), 0) FROM session_messages WHERE session_id = ?`, msg.SessionID).Scan(&maxSeq); err != nil {
		return msg, err
	}
	msg.Seq = maxSeq + 1
	now := nowUTC()
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = now
	} else {
		msg.CreatedAt = msg.CreatedAt.UTC()
	}
	if _, err := tx.Exec(`INSERT INTO session_messages (`+sessionMessageCols+`) VALUES (?,?,?,?,?,?,?,?,?)`,
		msg.ID, msg.SessionID, msg.Seq, msg.Role, msg.Content, attachmentsJSON, citationsJSON,
		msg.WhisperNote, formatV2Time(msg.CreatedAt)); err != nil {
		return msg, err
	}
	if _, err := tx.Exec(`UPDATE study_sessions SET updated_at = ? WHERE id = ?`,
		formatV2Time(nextTimestamp(parseTime(sessionUpdated))), msg.SessionID); err != nil {
		return msg, err
	}
	if err := tx.Commit(); err != nil {
		return msg, err
	}
	return msg, nil
}

// ListSessionMessages 按 seq 与创建时间顺序列出会话原文消息。
func (s *Store) ListSessionMessages(sessionID string) ([]SessionMessage, error) {
	return queryList(s, `SELECT `+sessionMessageCols+` FROM session_messages
		WHERE session_id = ? ORDER BY seq ASC, created_at ASC, id ASC`, []any{sessionID}, scanSessionMessage)
}

const conceptCardCols = `id, canonical_name, aliases_json, course, core_summary, boundaries_json,
	user_insights_json, pitfalls_json, evidence_level, last_verified_at, sources_json, markdown_path,
	deleted, created_at, updated_at`

func scanConceptCard(sc rowScanner) (ConceptCard, error) {
	var card ConceptCard
	var aliasesJSON, boundariesJSON, insightsJSON, pitfallsJSON, sourcesJSON string
	var level, created, updated string
	var deleted int
	err := sc.Scan(&card.ID, &card.CanonicalName, &aliasesJSON, &card.Course, &card.CoreSummary,
		&boundariesJSON, &insightsJSON, &pitfallsJSON, &level, &card.LastVerifiedAt, &sourcesJSON,
		&card.MarkdownPath, &deleted, &created, &updated)
	if err != nil {
		return card, err
	}
	if card.Aliases, err = decodeConceptJSON[string](aliasesJSON, "aliases"); err != nil {
		return card, err
	}
	if card.Boundaries, err = decodeConceptJSON[string](boundariesJSON, "boundaries"); err != nil {
		return card, err
	}
	if card.UserInsights, err = decodeConceptJSON[ConceptInsight](insightsJSON, "user_insights"); err != nil {
		return card, err
	}
	if card.Pitfalls, err = decodeConceptJSON[ConceptPitfall](pitfallsJSON, "pitfalls"); err != nil {
		return card, err
	}
	if card.Sources, err = decodeConceptJSON[ConceptSourceRef](sourcesJSON, "sources"); err != nil {
		return card, err
	}
	card.EvidenceLevel = normalizeConceptEvidenceLevel(ConceptEvidenceLevel(level))
	card.Deleted = deleted != 0
	card.CreatedAt, card.UpdatedAt = parseTime(created), parseTime(updated)
	return card, nil
}

func decodeConceptJSON[T any](raw, field string) ([]T, error) {
	out := []T{}
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("解析概念卡 %s 失败: %w", field, err)
	}
	if out == nil {
		out = []T{}
	}
	return out, nil
}

func encodeConceptJSON[T any](v []T) (string, error) {
	if v == nil {
		v = []T{}
	}
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func normalizeConceptEvidenceLevel(level ConceptEvidenceLevel) ConceptEvidenceLevel {
	switch level {
	case EvidenceTouched, EvidenceParaphrased, EvidenceVerifiedIndependent:
		return level
	default:
		return EvidenceTouched
	}
}

func conceptEvidenceRank(level ConceptEvidenceLevel) int {
	switch normalizeConceptEvidenceLevel(level) {
	case EvidenceVerifiedIndependent:
		return 2
	case EvidenceParaphrased:
		return 1
	default:
		return 0
	}
}

func normalizeConceptRelationType(relation ConceptRelationType) ConceptRelationType {
	switch relation {
	case RelationPrerequisite, RelationContrast, RelationRelated:
		return relation
	default:
		return RelationRelated
	}
}

func normalizeConceptCard(card ConceptCard, now time.Time) ConceptCard {
	card.EvidenceLevel = normalizeConceptEvidenceLevel(card.EvidenceLevel)
	if card.Aliases == nil {
		card.Aliases = []string{}
	}
	if card.Boundaries == nil {
		card.Boundaries = []string{}
	}
	if card.UserInsights == nil {
		card.UserInsights = []ConceptInsight{}
	}
	if card.Pitfalls == nil {
		card.Pitfalls = []ConceptPitfall{}
	}
	if card.Sources == nil {
		card.Sources = []ConceptSourceRef{}
	}
	stamp := formatTime(now)
	for i := range card.UserInsights {
		if strings.TrimSpace(card.UserInsights[i].RecordedAt) == "" {
			card.UserInsights[i].RecordedAt = stamp
		}
	}
	for i := range card.Pitfalls {
		if strings.TrimSpace(card.Pitfalls[i].ID) == "" {
			card.Pitfalls[i].ID = newID()
		}
		if strings.TrimSpace(card.Pitfalls[i].CreatedAt) == "" {
			card.Pitfalls[i].CreatedAt = stamp
		}
		if card.Pitfalls[i].Resolved && strings.TrimSpace(card.Pitfalls[i].ResolvedAt) == "" {
			card.Pitfalls[i].ResolvedAt = stamp
		}
	}
	return card
}

func saveConceptCardTx(tx *sql.Tx, card ConceptCard) (ConceptCard, error) {
	now := nowUTC()
	if card.ID == "" {
		card.ID = newID()
	}
	card = normalizeConceptCard(card, now)

	var existingCreated, existingUpdated string
	err := tx.QueryRow(`SELECT created_at, updated_at FROM concept_cards WHERE id = ?`, card.ID).Scan(&existingCreated, &existingUpdated)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return card, err
	}
	if exists {
		card.CreatedAt = parseTime(existingCreated)
		if card.CreatedAt.IsZero() {
			card.CreatedAt = now
		}
		card.UpdatedAt = nextTimestamp(parseTime(existingUpdated))
	} else {
		if card.CreatedAt.IsZero() {
			card.CreatedAt = now
		} else {
			card.CreatedAt = card.CreatedAt.UTC()
		}
		if card.UpdatedAt.IsZero() {
			card.UpdatedAt = now
		} else {
			card.UpdatedAt = card.UpdatedAt.UTC()
		}
	}

	aliasesJSON, err := encodeConceptJSON(card.Aliases)
	if err != nil {
		return card, fmt.Errorf("序列化别名失败: %w", err)
	}
	boundariesJSON, err := encodeConceptJSON(card.Boundaries)
	if err != nil {
		return card, fmt.Errorf("序列化边界失败: %w", err)
	}
	insightsJSON, err := encodeConceptJSON(card.UserInsights)
	if err != nil {
		return card, fmt.Errorf("序列化用户理解失败: %w", err)
	}
	pitfallsJSON, err := encodeConceptJSON(card.Pitfalls)
	if err != nil {
		return card, fmt.Errorf("序列化坑点失败: %w", err)
	}
	sourcesJSON, err := encodeConceptJSON(card.Sources)
	if err != nil {
		return card, fmt.Errorf("序列化出处失败: %w", err)
	}

	if exists {
		if _, err := tx.Exec(`UPDATE concept_cards SET
			canonical_name=?, aliases_json=?, course=?, core_summary=?, boundaries_json=?,
			user_insights_json=?, pitfalls_json=?, evidence_level=?, last_verified_at=?,
			sources_json=?, markdown_path=?, deleted=?, updated_at=? WHERE id=?`,
			card.CanonicalName, aliasesJSON, card.Course, card.CoreSummary, boundariesJSON,
			insightsJSON, pitfallsJSON, string(card.EvidenceLevel), card.LastVerifiedAt,
			sourcesJSON, card.MarkdownPath, boolToInt(card.Deleted), formatV2Time(card.UpdatedAt), card.ID); err != nil {
			return card, err
		}
	} else {
		if _, err := tx.Exec(`INSERT INTO concept_cards (`+conceptCardCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			card.ID, card.CanonicalName, aliasesJSON, card.Course, card.CoreSummary, boundariesJSON,
			insightsJSON, pitfallsJSON, string(card.EvidenceLevel), card.LastVerifiedAt,
			sourcesJSON, card.MarkdownPath, boolToInt(card.Deleted),
			formatV2Time(card.CreatedAt), formatV2Time(card.UpdatedAt)); err != nil {
			return card, err
		}
	}

	if _, err := tx.Exec(`DELETE FROM concept_fts WHERE card_id = ?`, card.ID); err != nil {
		return card, err
	}
	if !card.Deleted {
		aliases := make([]string, 0, len(card.Aliases))
		for _, alias := range card.Aliases {
			if strings.TrimSpace(alias) != "" {
				aliases = append(aliases, alias)
			}
		}
		insights := make([]string, 0, len(card.UserInsights))
		for _, insight := range card.UserInsights {
			if strings.TrimSpace(insight.Text) != "" {
				insights = append(insights, insight.Text)
			}
		}
		pitfalls := make([]string, 0, len(card.Pitfalls))
		for _, pitfall := range card.Pitfalls {
			if strings.TrimSpace(pitfall.Description) != "" {
				pitfalls = append(pitfalls, pitfall.Description)
			}
		}
		if _, err := tx.Exec(`INSERT INTO concept_fts (card_id, canonical_name, aliases, course, core_summary, user_insights, pitfalls)
			VALUES (?,?,?,?,?,?,?)`,
			card.ID, card.CanonicalName, strings.Join(aliases, " "), card.Course, card.CoreSummary,
			strings.Join(insights, " "), strings.Join(pitfalls, " ")); err != nil {
			return card, err
		}
	}
	return card, nil
}

// SaveConceptCard 在单事务内 upsert 概念卡并重建其 FTS5 索引。
func (s *Store) SaveConceptCard(card ConceptCard) (ConceptCard, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return card, err
	}
	defer tx.Rollback()
	saved, err := saveConceptCardTx(tx, card)
	if err != nil {
		return card, err
	}
	if err := tx.Commit(); err != nil {
		return card, err
	}
	return saved, nil
}

// GetConceptCard 按 ID 读取概念卡（包含软删卡）。
func (s *Store) GetConceptCard(id string) (ConceptCard, error) {
	card, err := scanConceptCard(s.db.QueryRow(`SELECT `+conceptCardCols+` FROM concept_cards WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return card, notFound("概念卡", id)
	}
	return card, err
}

// ListConceptCards 按课程、待巩固、已过关、删除状态与查询条件过滤概念卡。
func (s *Store) ListConceptCards(filter ConceptCardFilter) ([]ConceptCard, error) {
	query := strings.TrimSpace(filter.Query)
	if query != "" {
		ids, err := s.searchConceptCardIDs(query, filter.Course, filter.IncludeDeleted, 0)
		if err != nil {
			return nil, err
		}
		out := make([]ConceptCard, 0, len(ids))
		for _, id := range ids {
			card, err := s.GetConceptCard(id)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if !filter.IncludeDeleted && card.Deleted {
				continue
			}
			if filter.Course != "" && card.Course != filter.Course {
				continue
			}
			if filter.OnlyVerified && card.EvidenceLevel != EvidenceVerifiedIndependent {
				continue
			}
			if filter.OnlyNeedsReview && !card.HasActivePitfall() {
				continue
			}
			out = append(out, card)
			if filter.Limit > 0 && len(out) >= filter.Limit {
				break
			}
		}
		return out, nil
	}

	var where []string
	var args []any
	if !filter.IncludeDeleted {
		where = append(where, "deleted = 0")
	}
	if filter.Course != "" {
		where = append(where, "course = ?")
		args = append(args, filter.Course)
	}
	if filter.OnlyVerified {
		where = append(where, "evidence_level = ?")
		args = append(args, string(EvidenceVerifiedIndependent))
	}
	q, args := joinWhere(`SELECT `+conceptCardCols+` FROM concept_cards`, where, args)
	q += ` ORDER BY updated_at DESC, id ASC`
	if !filter.OnlyNeedsReview && filter.Limit > 0 {
		q += ` LIMIT ?`
		args = append(args, filter.Limit)
	}
	cards, err := queryList(s, q, args, scanConceptCard)
	if err != nil {
		return nil, err
	}
	if filter.OnlyNeedsReview {
		filtered := make([]ConceptCard, 0, len(cards))
		for _, card := range cards {
			if !card.HasActivePitfall() {
				continue
			}
			filtered = append(filtered, card)
			if filter.Limit > 0 && len(filtered) >= filter.Limit {
				break
			}
		}
		return filtered, nil
	}
	return cards, nil
}

// SearchConceptCards 检索未删除概念卡：优先 FTS5，中文短词或语法异常时回退 LIKE。
func (s *Store) SearchConceptCards(query, course string, limit int) ([]ConceptCard, error) {
	if limit <= 0 {
		limit = 20
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return s.ListConceptCards(ConceptCardFilter{Course: course, Limit: limit})
	}
	ids, err := s.searchConceptCardIDs(q, course, false, limit)
	if err != nil {
		return nil, err
	}
	out := make([]ConceptCard, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		card, err := s.GetConceptCard(id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if card.Deleted {
			continue
		}
		seen[card.ID] = true
		out = append(out, card)
	}
	if len(out) >= limit {
		return out, nil
	}
	extra, err := s.searchConceptCardsByBigram(q, course, limit-len(out), seen)
	if err != nil {
		return nil, err
	}
	out = append(out, extra...)
	return out, nil
}

func (s *Store) searchConceptCardsByBigram(query, course string, limit int, seen map[string]bool) ([]ConceptCard, error) {
	if limit <= 0 {
		return nil, nil
	}
	terms := conceptSearchTerms(query)
	if len(terms) == 0 {
		return nil, nil
	}
	cards, err := s.ListConceptCards(ConceptCardFilter{Course: course})
	if err != nil {
		return nil, err
	}
	type scoredCard struct {
		card  ConceptCard
		score float64
	}
	scored := make([]scoredCard, 0)
	for _, card := range cards {
		if card.Deleted || seen[card.ID] {
			continue
		}
		nameText := strings.ToLower(card.CanonicalName + " " + strings.Join(card.Aliases, " "))
		var contentParts []string
		contentParts = append(contentParts, card.CoreSummary)
		for _, insight := range card.UserInsights {
			contentParts = append(contentParts, insight.Text)
		}
		for _, pitfall := range card.Pitfalls {
			contentParts = append(contentParts, pitfall.Description)
		}
		contentText := strings.ToLower(strings.Join(contentParts, "\n"))
		score := 0.0
		for _, term := range terms {
			if strings.Contains(nameText, term) {
				score += 3.0
			}
			if strings.Contains(contentText, term) {
				score += 1.0
			}
		}
		if score >= 2.0 {
			scored = append(scored, scoredCard{card: card, score: score})
		}
	}
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		if !scored[i].card.UpdatedAt.Equal(scored[j].card.UpdatedAt) {
			return scored[i].card.UpdatedAt.After(scored[j].card.UpdatedAt)
		}
		return scored[i].card.ID < scored[j].card.ID
	})
	if len(scored) > limit {
		scored = scored[:limit]
	}
	out := make([]ConceptCard, 0, len(scored))
	for _, item := range scored {
		out = append(out, item.card)
	}
	return out, nil
}

func conceptSearchTerms(query string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(term string) {
		term = strings.ToLower(strings.TrimSpace(term))
		if term == "" || seen[term] {
			return
		}
		seen[term] = true
		out = append(out, term)
	}
	var ascii []rune
	var han []rune
	flushASCII := func() {
		if len(ascii) >= 2 {
			add(string(ascii))
		}
		ascii = ascii[:0]
	}
	flushHan := func() {
		for i := 0; i+1 < len(han); i++ {
			add(string(han[i : i+2]))
		}
		han = han[:0]
	}
	for _, r := range query {
		switch {
		case unicode.Is(unicode.Han, r):
			flushASCII()
			han = append(han, r)
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			flushHan()
			ascii = append(ascii, unicode.ToLower(r))
		default:
			flushASCII()
			flushHan()
		}
	}
	flushASCII()
	flushHan()
	return out
}

func (s *Store) searchConceptCardIDs(query, course string, includeDeleted bool, limit int) ([]string, error) {
	q := strings.TrimSpace(query)
	ids := make([]string, 0)
	seen := map[string]bool{}
	add := func(id string) bool {
		if id == "" || seen[id] {
			return false
		}
		seen[id] = true
		ids = append(ids, id)
		return limit > 0 && len(ids) >= limit
	}

	if q == "" {
		sqlStr := `SELECT id FROM concept_cards`
		var where []string
		var args []any
		if !includeDeleted {
			where = append(where, "deleted = 0")
		}
		if course != "" {
			where = append(where, "course = ?")
			args = append(args, course)
		}
		sqlStr, args = joinWhere(sqlStr, where, args)
		sqlStr += ` ORDER BY updated_at DESC, id ASC`
		if limit > 0 {
			sqlStr += ` LIMIT ?`
			args = append(args, limit)
		}
		rows, err := s.db.Query(sqlStr, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			if add(id) {
				break
			}
		}
		return ids, rows.Err()
	}

	if match := buildFTSQuery(q); match != "" {
		sqlStr := `SELECT concept_fts.card_id FROM concept_fts
			JOIN concept_cards c ON c.id = concept_fts.card_id
			WHERE concept_fts MATCH ?`
		args := []any{match}
		if !includeDeleted {
			sqlStr += ` AND c.deleted = 0`
		}
		if course != "" {
			sqlStr += ` AND c.course = ?`
			args = append(args, course)
		}
		sqlStr += ` ORDER BY c.updated_at DESC, c.id ASC`
		if limit > 0 {
			sqlStr += ` LIMIT ?`
			args = append(args, limit)
		}
		if rows, err := s.db.Query(sqlStr, args...); err == nil {
			for rows.Next() {
				var id string
				if rows.Scan(&id) != nil || add(id) {
					break
				}
			}
			rows.Close()
		}
	}

	if limit > 0 && len(ids) >= limit {
		return ids, nil
	}
	terms := strings.Fields(q)
	if len(terms) == 0 {
		return ids, nil
	}
	var conds []string
	var args []any
	for _, term := range terms {
		pat := "%" + escapeLike(term) + "%"
		conds = append(conds, `(c.canonical_name LIKE ? ESCAPE '\' OR c.aliases_json LIKE ? ESCAPE '\' OR c.course LIKE ? ESCAPE '\' OR c.core_summary LIKE ? ESCAPE '\' OR c.user_insights_json LIKE ? ESCAPE '\' OR c.pitfalls_json LIKE ? ESCAPE '\')`)
		args = append(args, pat, pat, pat, pat, pat, pat)
	}
	if !includeDeleted {
		conds = append(conds, "c.deleted = 0")
	}
	if course != "" {
		conds = append(conds, "c.course = ?")
		args = append(args, course)
	}
	sqlStr := `SELECT c.id FROM concept_cards c WHERE ` + strings.Join(conds, " AND ") + ` ORDER BY c.updated_at DESC, c.id ASC`
	if limit > 0 {
		sqlStr += ` LIMIT ?`
		args = append(args, limit+len(ids))
	}
	rows, err := s.db.Query(sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if add(id) {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

// FindConceptCardByNameOrAlias 大小写不敏感地精确匹配规范名或别名，仅查未删除卡。
func (s *Store) FindConceptCardByNameOrAlias(name, course string) (ConceptCard, bool, error) {
	target := strings.TrimSpace(name)
	if target == "" {
		return ConceptCard{}, false, nil
	}
	var where []string
	var args []any
	where = append(where, "deleted = 0")
	if course != "" {
		where = append(where, "course = ?")
		args = append(args, course)
	}
	q, args := joinWhere(`SELECT `+conceptCardCols+` FROM concept_cards`, where, args)
	q += ` ORDER BY updated_at DESC, id ASC`
	cards, err := queryList(s, q, args, scanConceptCard)
	if err != nil {
		return ConceptCard{}, false, err
	}
	var aliasMatch *ConceptCard
	for i := range cards {
		card := cards[i]
		if strings.EqualFold(strings.TrimSpace(card.CanonicalName), target) {
			return card, true, nil
		}
		for _, alias := range card.Aliases {
			if strings.EqualFold(strings.TrimSpace(alias), target) {
				if aliasMatch == nil {
					copy := card
					aliasMatch = &copy
				}
				break
			}
		}
	}
	if aliasMatch != nil {
		return *aliasMatch, true, nil
	}
	return ConceptCard{}, false, nil
}

// MergeConceptCard 将 incoming 去重归并到已有概念卡，单调升级证据等级并刷新 FTS5。
func (s *Store) MergeConceptCard(existingID string, incoming ConceptCard) (ConceptCard, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return ConceptCard{}, err
	}
	defer tx.Rollback()

	existing, err := scanConceptCard(tx.QueryRow(`SELECT `+conceptCardCols+` FROM concept_cards WHERE id = ?`, existingID))
	if errors.Is(err, sql.ErrNoRows) {
		return ConceptCard{}, notFound("概念卡", existingID)
	}
	if err != nil {
		return ConceptCard{}, err
	}
	merged := mergeConceptCards(existing, incoming, nowUTC())
	saved, err := saveConceptCardTx(tx, merged)
	if err != nil {
		return ConceptCard{}, err
	}
	if err := tx.Commit(); err != nil {
		return ConceptCard{}, err
	}
	return saved, nil
}

func mergeConceptCards(existing, incoming ConceptCard, now time.Time) ConceptCard {
	out := existing
	if strings.TrimSpace(out.CanonicalName) == "" {
		out.CanonicalName = incoming.CanonicalName
	}
	if strings.TrimSpace(out.Course) == "" {
		out.Course = incoming.Course
	}
	out.Aliases = mergeStringLists(out.Aliases, incoming.Aliases)
	out.Boundaries = mergeStringLists(out.Boundaries, incoming.Boundaries)
	out.UserInsights = mergeConceptInsights(out.UserInsights, incoming.UserInsights)
	out.Pitfalls = mergeConceptPitfalls(out.Pitfalls, incoming.Pitfalls, now)
	out.Sources = mergeConceptSources(out.Sources, incoming.Sources)
	out.CoreSummary = moreCompleteText(out.CoreSummary, incoming.CoreSummary)
	out.LastVerifiedAt = mergeLastVerifiedAt(out.LastVerifiedAt, incoming.LastVerifiedAt)
	out.EvidenceLevel = normalizeConceptEvidenceLevel(out.EvidenceLevel)
	incomingLevel := normalizeConceptEvidenceLevel(incoming.EvidenceLevel)
	if conceptEvidenceRank(incomingLevel) > conceptEvidenceRank(out.EvidenceLevel) {
		out.EvidenceLevel = incomingLevel
	}
	if strings.TrimSpace(out.MarkdownPath) == "" {
		out.MarkdownPath = incoming.MarkdownPath
	}
	return out
}

func mergeStringLists(existing, incoming []string) []string {
	out := make([]string, 0, len(existing)+len(incoming))
	seen := make(map[string]bool, len(existing)+len(incoming))
	for _, list := range [][]string{existing, incoming} {
		for _, value := range list {
			trimmed := strings.TrimSpace(value)
			if trimmed == "" {
				continue
			}
			key := strings.ToLower(trimmed)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, value)
		}
	}
	return out
}

func mergeConceptInsights(existing, incoming []ConceptInsight) []ConceptInsight {
	out := make([]ConceptInsight, 0, len(existing)+len(incoming))
	index := make(map[string]int, len(existing)+len(incoming))
	for _, insight := range append(append([]ConceptInsight{}, existing...), incoming...) {
		text := strings.TrimSpace(insight.Text)
		session := strings.TrimSpace(insight.SessionID)
		if text == "" && session == "" {
			continue
		}
		key := strings.ToLower(session) + "\x00" + strings.ToLower(text)
		if i, ok := index[key]; ok {
			if out[i].SessionID == "" && insight.SessionID != "" {
				out[i].SessionID = insight.SessionID
			}
			if out[i].RecordedAt == "" && insight.RecordedAt != "" {
				out[i].RecordedAt = insight.RecordedAt
			}
			continue
		}
		index[key] = len(out)
		out = append(out, insight)
	}
	return out
}

func mergeConceptPitfalls(existing, incoming []ConceptPitfall, now time.Time) []ConceptPitfall {
	out := make([]ConceptPitfall, 0, len(existing)+len(incoming))
	stamp := formatTime(now)
	for _, pitfall := range append(append([]ConceptPitfall{}, existing...), incoming...) {
		match := -1
		for i := range out {
			if pitfall.ID != "" && strings.EqualFold(strings.TrimSpace(out[i].ID), strings.TrimSpace(pitfall.ID)) {
				match = i
				break
			}
			if strings.TrimSpace(pitfall.Description) != "" &&
				strings.EqualFold(strings.TrimSpace(out[i].Description), strings.TrimSpace(pitfall.Description)) {
				match = i
				break
			}
		}
		if match < 0 {
			out = append(out, pitfall)
			continue
		}
		cur := &out[match]
		if cur.ID == "" && pitfall.ID != "" {
			cur.ID = pitfall.ID
		}
		if strings.TrimSpace(cur.Description) == "" && pitfall.Description != "" {
			cur.Description = pitfall.Description
		}
		if strings.TrimSpace(cur.SessionID) == "" && pitfall.SessionID != "" {
			cur.SessionID = pitfall.SessionID
		}
		if strings.TrimSpace(cur.CreatedAt) == "" && pitfall.CreatedAt != "" {
			cur.CreatedAt = pitfall.CreatedAt
		}
		if pitfall.Resolved {
			if !cur.Resolved {
				cur.Resolved = true
				cur.ResolvedAt = pitfall.ResolvedAt
			} else if strings.TrimSpace(cur.ResolvedAt) == "" {
				cur.ResolvedAt = pitfall.ResolvedAt
			}
		}
		if cur.Resolved && strings.TrimSpace(cur.ResolvedAt) == "" {
			cur.ResolvedAt = stamp
		}
	}
	return out
}

func mergeConceptSources(existing, incoming []ConceptSourceRef) []ConceptSourceRef {
	out := make([]ConceptSourceRef, 0, len(existing)+len(incoming))
	seen := make(map[string]bool, len(existing)+len(incoming))
	for _, source := range append(append([]ConceptSourceRef{}, existing...), incoming...) {
		key := strings.Join([]string{
			strings.TrimSpace(source.SessionID), strings.TrimSpace(source.FileID),
			strings.TrimSpace(source.FileName), strings.TrimSpace(source.PageRange),
			strings.TrimSpace(source.URL), strings.TrimSpace(source.Note),
		}, "\x00")
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, source)
	}
	return out
}

func moreCompleteText(existing, incoming string) string {
	existingTrim := strings.TrimSpace(existing)
	incomingTrim := strings.TrimSpace(incoming)
	if existingTrim == "" {
		return incoming
	}
	if incomingTrim == "" {
		return existing
	}
	if len([]rune(incomingTrim)) > len([]rune(existingTrim)) {
		return incoming
	}
	return existing
}

func mergeLastVerifiedAt(existing, incoming string) string {
	existingTrim := strings.TrimSpace(existing)
	incomingTrim := strings.TrimSpace(incoming)
	if existingTrim == "" {
		return incoming
	}
	if incomingTrim == "" {
		return existing
	}
	if incomingTrim > existingTrim {
		return incoming
	}
	return existing
}

// SoftDeleteConceptCard 软删概念卡并立即移除 FTS5 索引，绝不触碰 session_messages。
func (s *Store) SoftDeleteConceptCard(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var updated string
	if err := tx.QueryRow(`SELECT updated_at FROM concept_cards WHERE id = ?`, id).Scan(&updated); errors.Is(err, sql.ErrNoRows) {
		return notFound("概念卡", id)
	} else if err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE concept_cards SET deleted = 1, updated_at = ? WHERE id = ?`,
		formatV2Time(nextTimestamp(parseTime(updated))), id)
	if err != nil {
		return err
	}
	if err := requireRow(res, "概念卡", id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM concept_fts WHERE card_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// SetConceptCardLinks 在事务内替换指定卡片的全部出向概念关联。
func (s *Store) SetConceptCardLinks(fromCardID string, links []ConceptLink) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRow(`SELECT 1 FROM concept_cards WHERE id = ?`, fromCardID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return notFound("概念卡", fromCardID)
	} else if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM concept_links WHERE from_card_id = ?`, fromCardID); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, link := range links {
		toID := strings.TrimSpace(link.ToCardID)
		if toID == "" {
			return errors.New("概念关联缺少 to_card_id")
		}
		relation := normalizeConceptRelationType(link.RelationType)
		key := toID + "\x00" + string(relation)
		if seen[key] {
			continue
		}
		seen[key] = true
		if err := tx.QueryRow(`SELECT 1 FROM concept_cards WHERE id = ?`, toID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
			return notFound("概念卡", toID)
		} else if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO concept_links (from_card_id, to_card_id, relation_type) VALUES (?,?,?)`,
			fromCardID, toID, string(relation)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpsertConceptLink 幂等写入一条概念关联。
func (s *Store) UpsertConceptLink(link ConceptLink) error {
	fromID := strings.TrimSpace(link.FromCardID)
	toID := strings.TrimSpace(link.ToCardID)
	if fromID == "" || toID == "" {
		return errors.New("概念关联缺少 from_card_id 或 to_card_id")
	}
	relation := normalizeConceptRelationType(link.RelationType)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRow(`SELECT 1 FROM concept_cards WHERE id = ?`, fromID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return notFound("概念卡", fromID)
	} else if err != nil {
		return err
	}
	if err := tx.QueryRow(`SELECT 1 FROM concept_cards WHERE id = ?`, toID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return notFound("概念卡", toID)
	} else if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO concept_links (from_card_id, to_card_id, relation_type) VALUES (?,?,?)
		ON CONFLICT(from_card_id, to_card_id, relation_type) DO NOTHING`,
		fromID, toID, string(relation)); err != nil {
		return err
	}
	return tx.Commit()
}

// ListConceptLinks 返回以 cardID 为起点或终点的所有概念关联。
func (s *Store) ListConceptLinks(cardID string) ([]ConceptLink, error) {
	return queryList(s, `SELECT from_card_id, to_card_id, relation_type FROM concept_links
		WHERE from_card_id = ? OR to_card_id = ?
		ORDER BY from_card_id ASC, to_card_id ASC, relation_type ASC`,
		[]any{cardID, cardID}, func(sc rowScanner) (ConceptLink, error) {
			var link ConceptLink
			var relation string
			err := sc.Scan(&link.FromCardID, &link.ToCardID, &relation)
			link.RelationType = normalizeConceptRelationType(ConceptRelationType(relation))
			return link, err
		})
}

// UpdateConceptEvidence 单调更新证据等级、追加/解决坑点并刷新 FTS5。
func (s *Store) UpdateConceptEvidence(cardID string, level ConceptEvidenceLevel, verifiedAt string, newPitfall *ConceptPitfall, resolvedPitfallID string) (ConceptCard, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return ConceptCard{}, err
	}
	defer tx.Rollback()

	card, err := scanConceptCard(tx.QueryRow(`SELECT `+conceptCardCols+` FROM concept_cards WHERE id = ?`, cardID))
	if errors.Is(err, sql.ErrNoRows) {
		return ConceptCard{}, notFound("概念卡", cardID)
	}
	if err != nil {
		return ConceptCard{}, err
	}
	now := nowUTC()
	stamp := formatTime(now)
	verifiedAt = strings.TrimSpace(verifiedAt)

	existingLevel := normalizeConceptEvidenceLevel(card.EvidenceLevel)
	incomingLevel := normalizeConceptEvidenceLevel(level)
	upgraded := conceptEvidenceRank(incomingLevel) > conceptEvidenceRank(existingLevel)
	if upgraded {
		card.EvidenceLevel = incomingLevel
	} else {
		card.EvidenceLevel = existingLevel
	}
	if verifiedAt != "" && (incomingLevel == EvidenceVerifiedIndependent || upgraded) {
		card.LastVerifiedAt = verifiedAt
	}

	if newPitfall != nil {
		p := *newPitfall
		if strings.TrimSpace(p.ID) == "" {
			p.ID = newID()
		}
		if strings.TrimSpace(p.CreatedAt) == "" {
			p.CreatedAt = stamp
		}
		if p.Resolved && strings.TrimSpace(p.ResolvedAt) == "" {
			if verifiedAt != "" {
				p.ResolvedAt = verifiedAt
			} else {
				p.ResolvedAt = stamp
			}
		}
		replaced := false
		for i := range card.Pitfalls {
			if strings.EqualFold(strings.TrimSpace(card.Pitfalls[i].ID), strings.TrimSpace(p.ID)) {
				card.Pitfalls[i] = p
				replaced = true
				break
			}
		}
		if !replaced {
			card.Pitfalls = append(card.Pitfalls, p)
		}
	}

	if resolvedPitfallID != "" {
		found := false
		for i := range card.Pitfalls {
			if strings.EqualFold(strings.TrimSpace(card.Pitfalls[i].ID), strings.TrimSpace(resolvedPitfallID)) {
				card.Pitfalls[i].Resolved = true
				if strings.TrimSpace(card.Pitfalls[i].ResolvedAt) == "" {
					if verifiedAt != "" {
						card.Pitfalls[i].ResolvedAt = verifiedAt
					} else {
						card.Pitfalls[i].ResolvedAt = stamp
					}
				}
				found = true
				break
			}
		}
		if !found {
			return ConceptCard{}, fmt.Errorf("概念卡 %q 的坑点 %q 不存在: %w", cardID, resolvedPitfallID, sql.ErrNoRows)
		}
	}

	saved, err := saveConceptCardTx(tx, card)
	if err != nil {
		return ConceptCard{}, err
	}
	if err := tx.Commit(); err != nil {
		return ConceptCard{}, err
	}
	return saved, nil
}

func (s *Store) updateConceptCardMarkdownPath(cardID, markdownPath string) error {
	res, err := s.db.Exec(`UPDATE concept_cards SET markdown_path = ? WHERE id = ?`, markdownPath, cardID)
	if err != nil {
		return err
	}
	return requireRow(res, "概念卡", cardID)
}

func formatV2Time(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

func nextTimestamp(previous time.Time) time.Time {
	now := nowUTC()
	if !previous.IsZero() && !now.After(previous) {
		return previous.Add(time.Nanosecond)
	}
	return now
}
