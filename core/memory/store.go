package memory

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

type rowScanner interface{ Scan(dest ...any) error }
type queryRower interface {
	QueryRow(query string, args ...any) *sql.Row
}

func queryList[T any](s *Store, q string, args []any, scan func(rowScanner) (T, error)) ([]T, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func existingMeta(qr queryRower, table, id string) (created string, rev int, exists bool, err error) {
	err = qr.QueryRow(`SELECT created_at, revision FROM `+table+` WHERE id = ?`, id).Scan(&created, &rev)
	if err == sql.ErrNoRows {
		return "", 0, false, nil
	}
	return created, rev, err == nil, err
}

func requireRow(res sql.Result, what, id string) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%s %q 不存在: %w", what, id, sql.ErrNoRows)
	}
	return nil
}

func notFound(what, id string) error {
	return fmt.Errorf("%s %q 不存在: %w", what, id, sql.ErrNoRows)
}

func joinWhere(q string, where []string, args []any) (string, []any) {
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	return q, args
}

const sourceCols = `id, title, source_type, origin_path, content_hash, subject, revision, metadata_json, created_at, updated_at`

func scanSource(sc rowScanner) (Source, error) {
	var src Source
	var created, updated string
	err := sc.Scan(&src.ID, &src.Title, &src.SourceType, &src.OriginPath, &src.ContentHash, &src.Subject,
		&src.Revision, &src.MetadataJSON, &created, &updated)
	src.CreatedAt, src.UpdatedAt = parseTime(created), parseTime(updated)
	return src, err
}

// SaveSource 新增或更新资料；更新时递增 revision 并保留 created_at。
func (s *Store) SaveSource(src Source) (Source, error) {
	if src.ID == "" {
		src.ID = newID()
	}
	if src.Revision <= 0 {
		src.Revision = 1
	}
	created, rev, exists, err := existingMeta(s.db, "sources", src.ID)
	if err != nil {
		return src, err
	}
	now := nowUTC()
	if !exists {
		src.CreatedAt, src.UpdatedAt = now, now
		_, err = s.db.Exec(`INSERT INTO sources (`+sourceCols+`) VALUES (?,?,?,?,?,?,?,?,?,?)`,
			src.ID, src.Title, src.SourceType, src.OriginPath, src.ContentHash, src.Subject,
			src.Revision, src.MetadataJSON, formatTime(src.CreatedAt), formatTime(src.UpdatedAt))
		return src, err
	}
	src.CreatedAt = parseTime(created)
	if src.Revision <= rev {
		src.Revision = rev + 1
	}
	src.UpdatedAt = now
	_, err = s.db.Exec(`UPDATE sources SET title=?, source_type=?, origin_path=?, content_hash=?, subject=?, revision=?, metadata_json=?, updated_at=? WHERE id=?`,
		src.Title, src.SourceType, src.OriginPath, src.ContentHash, src.Subject, src.Revision, src.MetadataJSON, formatTime(src.UpdatedAt), src.ID)
	return src, err
}

// DeleteSource 在单个事务内删除指定资料及其速查卡、FTS5 索引、会话、活动与事件；
// 依赖外键级联清理 chunks、knowledge_points、rubric_items、weaknesses、learning_targets、
// activity_items 与 attempts，并显式清理无外键的追溯表。
func (s *Store) DeleteSource(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	activitySet := `SELECT id FROM activities WHERE source_id = ? OR session_id IN (SELECT id FROM sessions WHERE source_id = ?)`
	itemSet := `SELECT ai.id FROM activity_items ai WHERE ai.activity_id IN (` + activitySet + `)`
	attemptSet := `SELECT at.id FROM attempts at WHERE at.activity_id IN (` + activitySet + `)`
	targetSet := `SELECT id FROM learning_targets WHERE source_id = ?`
	kpSet := `SELECT id FROM knowledge_points WHERE source_id = ?`
	sessionSet := `SELECT id FROM sessions WHERE source_id = ?`

	if _, err := tx.Exec(`DELETE FROM grounding_records WHERE session_id IN (`+sessionSet+`) OR activity_id IN (`+activitySet+`) OR item_id IN (`+itemSet+`)`,
		id, id, id, id, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM grade_appeals WHERE activity_id IN (`+activitySet+`) OR item_id IN (`+itemSet+`) OR attempt_id IN (`+attemptSet+`)`,
		id, id, id, id, id, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM help_events WHERE session_id IN (`+sessionSet+`) OR activity_id IN (`+activitySet+`) OR item_id IN (`+itemSet+`) OR target_id IN (`+targetSet+`)`,
		id, id, id, id, id, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM target_evidence WHERE kp_id IN (`+kpSet+`) OR target_id IN (`+targetSet+`) OR activity_id IN (`+activitySet+`) OR item_id IN (`+itemSet+`) OR attempt_id IN (`+attemptSet+`)`,
		id, id, id, id, id, id, id, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM error_hypotheses WHERE kp_id IN (`+kpSet+`) OR target_id IN (`+targetSet+`) OR activity_id IN (`+activitySet+`) OR item_id IN (`+itemSet+`) OR source_attempt_id IN (`+attemptSet+`)`,
		id, id, id, id, id, id, id, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM activities WHERE id IN (`+activitySet+`)`, id, id); err != nil {
		return err
	}

	if _, err := tx.Exec(`DELETE FROM quickref_fts WHERE card_id IN (SELECT id FROM quickref_cards WHERE source_id = ?)`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM quickref_cards WHERE source_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM events WHERE session_id IN (SELECT id FROM sessions WHERE source_id = ?) OR kp_id IN (SELECT id FROM knowledge_points WHERE source_id = ?)`, id, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE source_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM sources WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return notFound("资料", id)
	}
	return tx.Commit()
}

// GetSource 按 ID 读取资料。
func (s *Store) GetSource(id string) (Source, error) {
	src, err := scanSource(s.db.QueryRow(`SELECT `+sourceCols+` FROM sources WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return src, notFound("source", id)
	}
	return src, err
}

// ListSources 列出资料，subject 为空时返回全部。
func (s *Store) ListSources(subject string) ([]Source, error) {
	q, args := joinWhere(`SELECT `+sourceCols+` FROM sources`, nil, nil)
	if subject != "" {
		q, args = joinWhere(`SELECT `+sourceCols+` FROM sources`, []string{"subject = ?"}, []any{subject})
	}
	q += ` ORDER BY updated_at DESC, id ASC`
	return queryList(s, q, args, scanSource)
}

// SaveChunks 在事务内替换指定 source 的全部 chunks。
func (s *Store) SaveChunks(sourceID string, chunks []Chunk) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM chunks WHERE source_id = ?`, sourceID); err != nil {
		return err
	}
	now := nowUTC()
	for i, ch := range chunks {
		if ch.ID == "" {
			ch.ID = newID()
		}
		if ch.CreatedAt.IsZero() {
			ch.CreatedAt = now
		}
		if ch.ByteLen == 0 {
			ch.ByteLen = len(ch.Content)
		}
		if ch.Seq == 0 {
			ch.Seq = i + 1
		}
		if _, err := tx.Exec(`INSERT INTO chunks (id, source_id, seq, heading, page_no, start_line, end_line, content, byte_len, created_at) VALUES (?,?,?,?,?,?,?,?,?,?)`,
			ch.ID, sourceID, ch.Seq, ch.Heading, ch.PageNo, ch.StartLine, ch.EndLine, ch.Content, ch.ByteLen, formatTime(ch.CreatedAt)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListChunks 按顺序列出指定 source 的 chunks。
func (s *Store) ListChunks(sourceID string) ([]Chunk, error) {
	return queryList(s, `SELECT id, source_id, seq, heading, page_no, start_line, end_line, content, byte_len, created_at FROM chunks WHERE source_id = ? ORDER BY seq ASC, start_line ASC, id ASC`,
		[]any{sourceID}, func(sc rowScanner) (Chunk, error) {
			var ch Chunk
			var created string
			err := sc.Scan(&ch.ID, &ch.SourceID, &ch.Seq, &ch.Heading, &ch.PageNo, &ch.StartLine, &ch.EndLine, &ch.Content, &ch.ByteLen, &created)
			ch.CreatedAt = parseTime(created)
			return ch, err
		})
}

const kpCols = `id, source_id, chunk_id, subject, title, summary, source_locator, status, manual_override, manual_reason, enabled, revision, created_at, updated_at`

func scanKP(sc rowScanner) (KnowledgePoint, error) {
	var kp KnowledgePoint
	var status, created, updated string
	var manual, enabled int
	err := sc.Scan(&kp.ID, &kp.SourceID, &kp.ChunkID, &kp.Subject, &kp.Title, &kp.Summary, &kp.SourceLocator,
		&status, &manual, &kp.ManualReason, &enabled, &kp.Revision, &created, &updated)
	kp.Status, kp.ManualOverride, kp.Enabled = MasteryStatus(status), manual != 0, enabled != 0
	kp.CreatedAt, kp.UpdatedAt = parseTime(created), parseTime(updated)
	return kp, err
}

// SaveKnowledgePoint 新增或更新知识点。
func (s *Store) SaveKnowledgePoint(kp KnowledgePoint) (KnowledgePoint, error) {
	if kp.Status == "" {
		kp.Status = StatusUntested
	}
	if !ValidMasteryStatus(kp.Status) {
		return kp, fmt.Errorf("非法掌握状态: %q", kp.Status)
	}
	if kp.ID == "" {
		kp.ID = newID()
	}
	if kp.Revision <= 0 {
		kp.Revision = 1
	}
	created, rev, exists, err := existingMeta(s.db, "knowledge_points", kp.ID)
	if err != nil {
		return kp, err
	}
	now := nowUTC()
	if !exists {
		kp.CreatedAt, kp.UpdatedAt = now, now
		_, err = s.db.Exec(`INSERT INTO knowledge_points (`+kpCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			kp.ID, kp.SourceID, kp.ChunkID, kp.Subject, kp.Title, kp.Summary, kp.SourceLocator,
			string(kp.Status), boolToInt(kp.ManualOverride), kp.ManualReason, boolToInt(kp.Enabled),
			kp.Revision, formatTime(kp.CreatedAt), formatTime(kp.UpdatedAt))
		return kp, err
	}
	kp.CreatedAt = parseTime(created)
	if kp.Revision <= rev {
		kp.Revision = rev + 1
	}
	kp.UpdatedAt = now
	_, err = s.db.Exec(`UPDATE knowledge_points SET source_id=?, chunk_id=?, subject=?, title=?, summary=?, source_locator=?, status=?, manual_override=?, manual_reason=?, enabled=?, revision=?, updated_at=? WHERE id=?`,
		kp.SourceID, kp.ChunkID, kp.Subject, kp.Title, kp.Summary, kp.SourceLocator, string(kp.Status),
		boolToInt(kp.ManualOverride), kp.ManualReason, boolToInt(kp.Enabled), kp.Revision, formatTime(kp.UpdatedAt), kp.ID)
	return kp, err
}

// GetKnowledgePoint 按 ID 读取知识点。
func (s *Store) GetKnowledgePoint(id string) (KnowledgePoint, error) {
	kp, err := scanKP(s.db.QueryRow(`SELECT `+kpCols+` FROM knowledge_points WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return kp, notFound("知识点", id)
	}
	return kp, err
}

// DeleteKnowledgePoint 在单个事务内删除指定知识点及其速查卡、FTS5 索引与事件；
// 依赖外键级联清理 rubric_items 与 weaknesses。
func (s *Store) DeleteKnowledgePoint(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM quickref_fts WHERE card_id IN (SELECT id FROM quickref_cards WHERE kp_id = ?)`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM quickref_cards WHERE kp_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM events WHERE kp_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM knowledge_points WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return notFound("知识点", id)
	}
	return tx.Commit()
}

// ListKnowledgePoints 按过滤条件列出知识点。
func (s *Store) ListKnowledgePoints(f KPFilter) ([]KnowledgePoint, error) {
	var where []string
	var args []any
	if f.SourceID != "" {
		where, args = append(where, "source_id = ?"), append(args, f.SourceID)
	}
	if f.Subject != "" {
		where, args = append(where, "subject = ?"), append(args, f.Subject)
	}
	if f.Status != "" {
		where, args = append(where, "status = ?"), append(args, string(f.Status))
	}
	if f.OnlyEnabled {
		where = append(where, "enabled = 1")
	}
	q, args := joinWhere(`SELECT `+kpCols+` FROM knowledge_points`, where, args)
	q += ` ORDER BY updated_at DESC, id ASC`
	return queryList(s, q, args, scanKP)
}

// UpdateKnowledgePointStatus 手动更新掌握状态并记录改判原因。
func (s *Store) UpdateKnowledgePointStatus(kpID string, status MasteryStatus, manualOverride bool, manualReason string) error {
	if !ValidMasteryStatus(status) {
		return fmt.Errorf("非法掌握状态: %q", status)
	}
	res, err := s.db.Exec(`UPDATE knowledge_points SET status=?, manual_override=?, manual_reason=?, revision=revision+1, updated_at=? WHERE id=?`,
		string(status), boolToInt(manualOverride), manualReason, formatTime(nowUTC()), kpID)
	if err != nil {
		return err
	}
	return requireRow(res, "知识点", kpID)
}

// ReplaceRubricItems 在事务内替换知识点的评分细则。
func (s *Store) ReplaceRubricItems(kpID string, items []RubricItem) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM rubric_items WHERE kp_id = ?`, kpID); err != nil {
		return err
	}
	for i, it := range items {
		if it.ID == "" {
			it.ID = newID()
		}
		if it.Seq == 0 {
			it.Seq = i + 1
		}
		if _, err := tx.Exec(`INSERT INTO rubric_items (id, kp_id, seq, criterion, weight, must_hit) VALUES (?,?,?,?,?,?)`,
			it.ID, kpID, it.Seq, it.Criterion, it.Weight, boolToInt(it.MustHit)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListRubricItems 列出知识点的评分细则。
func (s *Store) ListRubricItems(kpID string) ([]RubricItem, error) {
	return queryList(s, `SELECT id, kp_id, seq, criterion, weight, must_hit FROM rubric_items WHERE kp_id = ? ORDER BY seq ASC, id ASC`,
		[]any{kpID}, func(sc rowScanner) (RubricItem, error) {
			var it RubricItem
			var mustHit int
			err := sc.Scan(&it.ID, &it.KPID, &it.Seq, &it.Criterion, &it.Weight, &mustHit)
			it.MustHit = mustHit != 0
			return it, err
		})
}

const sessionCols = `id, mode, subject, source_id, target_kp_id, title, status, weakness_doc_path, created_at, updated_at`

func scanSession(sc rowScanner) (Session, error) {
	var sess Session
	var mode, created, updated string
	err := sc.Scan(&sess.ID, &mode, &sess.Subject, &sess.SourceID, &sess.TargetKPID, &sess.Title,
		&sess.Status, &sess.WeaknessDocPath, &created, &updated)
	sess.Mode, sess.CreatedAt, sess.UpdatedAt = SessionMode(mode), parseTime(created), parseTime(updated)
	return sess, err
}

// CreateSession 创建学习会话。
func (s *Store) CreateSession(sess Session) (Session, error) {
	now := nowUTC()
	if sess.ID == "" {
		sess.ID = newID()
	}
	if sess.Mode == "" {
		sess.Mode = SessionStudy
	}
	if sess.Status == "" {
		sess.Status = SessionActive
	}
	sess.CreatedAt, sess.UpdatedAt = now, now
	_, err := s.db.Exec(`INSERT INTO sessions (`+sessionCols+`) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		sess.ID, string(sess.Mode), sess.Subject, sess.SourceID, sess.TargetKPID, sess.Title,
		sess.Status, sess.WeaknessDocPath, formatTime(sess.CreatedAt), formatTime(sess.UpdatedAt))
	return sess, err
}

// GetSession 按 ID 读取会话。
func (s *Store) GetSession(id string) (Session, error) {
	sess, err := scanSession(s.db.QueryRow(`SELECT `+sessionCols+` FROM sessions WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return sess, notFound("会话", id)
	}
	return sess, err
}

// ListSessions 列出会话，subject 为空时返回全部。
func (s *Store) ListSessions(subject string) ([]Session, error) {
	q, args := joinWhere(`SELECT `+sessionCols+` FROM sessions`, nil, nil)
	if subject != "" {
		q, args = joinWhere(`SELECT `+sessionCols+` FROM sessions`, []string{"subject = ?"}, []any{subject})
	}
	q += ` ORDER BY created_at DESC, id ASC`
	return queryList(s, q, args, scanSession)
}

// CompleteSession 将会话标记为已完成。
func (s *Store) CompleteSession(sessionID string) error {
	res, err := s.db.Exec(`UPDATE sessions SET status=?, updated_at=? WHERE id=?`, SessionCompleted, formatTime(nowUTC()), sessionID)
	if err != nil {
		return err
	}
	return requireRow(res, "会话", sessionID)
}

// UpdateSessionWeaknessDocPath 更新会话关联的盲区文档路径。
func (s *Store) UpdateSessionWeaknessDocPath(sessionID, docPath string) error {
	res, err := s.db.Exec(`UPDATE sessions SET weakness_doc_path=?, updated_at=? WHERE id=?`, docPath, formatTime(nowUTC()), sessionID)
	if err != nil {
		return err
	}
	return requireRow(res, "会话", sessionID)
}

const weaknessCols = `id, kp_id, session_id, source_id, subject, title, reason, hint_level_used, gave_up, status, resolved_session_id, notes, created_at, updated_at, resolved_at, target_id, target_semantic_version, hypothesis_id, source_attempt_id, next_verify_goal, retest_binding_token, personal_archived`

func scanWeakness(sc rowScanner) (Weakness, error) {
	var w Weakness
	var status, created, updated string
	var gaveUp, personalArchived int
	var resolvedAt sql.NullString
	err := sc.Scan(&w.ID, &w.KPID, &w.SessionID, &w.SourceID, &w.Subject, &w.Title, &w.Reason,
		&w.HintLevelUsed, &gaveUp, &status, &w.ResolvedSessionID, &w.Notes, &created, &updated, &resolvedAt,
		&w.TargetID, &w.TargetSemanticVersion, &w.HypothesisID, &w.SourceAttemptID, &w.NextVerifyGoal,
		&w.RetestBindingToken, &personalArchived)
	w.GaveUp, w.Status = gaveUp != 0, WeaknessStatus(status)
	w.PersonalArchived = personalArchived != 0
	w.CreatedAt, w.UpdatedAt = parseTime(created), parseTime(updated)
	if resolvedAt.Valid && resolvedAt.String != "" {
		t := parseTime(resolvedAt.String)
		w.ResolvedAt = &t
	}
	return w, err
}

// RecordWeakness 记录一条盲区（默认 active）。
func (s *Store) RecordWeakness(w Weakness) (Weakness, error) {
	now := nowUTC()
	if w.ID == "" {
		w.ID = newID()
	}
	if w.Status == "" {
		w.Status = WeaknessActive
	}
	if w.TargetSemanticVersion <= 0 {
		w.TargetSemanticVersion = 1
	}
	w.CreatedAt, w.UpdatedAt = now, now
	_, err := s.db.Exec(`INSERT INTO weaknesses (`+weaknessCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		w.ID, w.KPID, w.SessionID, w.SourceID, w.Subject, w.Title, w.Reason, w.HintLevelUsed,
		boolToInt(w.GaveUp), string(w.Status), w.ResolvedSessionID, w.Notes, formatTime(w.CreatedAt), formatTime(w.UpdatedAt), "",
		w.TargetID, w.TargetSemanticVersion, w.HypothesisID, w.SourceAttemptID, w.NextVerifyGoal, w.RetestBindingToken, boolToInt(w.PersonalArchived))
	return w, err
}

// GetWeakness 按 ID 读取盲区记录（包含已归档记录）。
func (s *Store) GetWeakness(id string) (Weakness, error) {
	w, err := scanWeakness(s.db.QueryRow(`SELECT `+weaknessCols+` FROM weaknesses WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return w, notFound("盲区", id)
	}
	return w, err
}

// ListWeaknesses 按条件列出盲区记录。
func (s *Store) ListWeaknesses(f WeaknessFilter) ([]Weakness, error) {
	var where []string
	var args []any
	if f.Subject != "" {
		where, args = append(where, "subject = ?"), append(args, f.Subject)
	}
	if f.SessionID != "" {
		where, args = append(where, "session_id = ?"), append(args, f.SessionID)
	}
	if f.KPID != "" {
		where, args = append(where, "kp_id = ?"), append(args, f.KPID)
	}
	if f.Status != "" {
		where, args = append(where, "status = ?"), append(args, string(f.Status))
	}
	if f.TargetID != "" {
		where, args = append(where, "target_id = ?"), append(args, f.TargetID)
	}
	if f.SourceAttemptID != "" {
		where, args = append(where, "source_attempt_id = ?"), append(args, f.SourceAttemptID)
	}
	if f.HypothesisID != "" {
		where, args = append(where, "hypothesis_id = ?"), append(args, f.HypothesisID)
	}
	if f.RetestBindingToken != "" {
		where, args = append(where, "retest_binding_token = ?"), append(args, f.RetestBindingToken)
	}
	q, args := joinWhere(`SELECT `+weaknessCols+` FROM weaknesses`, where, args)
	q += ` ORDER BY created_at ASC, id ASC`
	return queryList(s, q, args, scanWeakness)
}

// ListWeaknessSubjects 返回出现过的盲区学科列表（去重排序）。
func (s *Store) ListWeaknessSubjects() ([]string, error) {
	return queryList(s, `SELECT DISTINCT subject FROM weaknesses WHERE subject <> '' ORDER BY subject ASC`, nil,
		func(sc rowScanner) (string, error) {
			var subj string
			return subj, sc.Scan(&subj)
		})
}

// ResolveWeakness 将盲区标记为已解决并归档，绝不物理删除。
func (s *Store) ResolveWeakness(weaknessID, resolvedSessionID string) error {
	now := formatTime(nowUTC())
	res, err := s.db.Exec(`UPDATE weaknesses SET status=?, resolved_session_id=?, resolved_at=?, updated_at=? WHERE id=?`,
		string(WeaknessResolved), resolvedSessionID, now, now, weaknessID)
	if err != nil {
		return err
	}
	return requireRow(res, "盲区", weaknessID)
}

// ResolveActiveWeaknessesByKP 将某知识点下所有 active 盲区归档为 resolved，返回影响行数。
func (s *Store) ResolveActiveWeaknessesByKP(kpID, resolvedSessionID string) (int64, error) {
	now := formatTime(nowUTC())
	res, err := s.db.Exec(`UPDATE weaknesses SET status=?, resolved_session_id=?, resolved_at=?, updated_at=? WHERE kp_id=? AND status=?`,
		string(WeaknessResolved), resolvedSessionID, now, now, kpID, string(WeaknessActive))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

const quickRefCols = `id, kp_id, source_id, subject, title, summary, pitfalls, comparisons, citations_json, revision, created_at, updated_at`

func scanQuickRef(sc rowScanner) (QuickRefCard, error) {
	var c QuickRefCard
	var citationsJSON, created, updated string
	err := sc.Scan(&c.ID, &c.KPID, &c.SourceID, &c.Subject, &c.Title, &c.Summary, &c.Pitfalls,
		&c.Comparisons, &citationsJSON, &c.Revision, &created, &updated)
	if err != nil {
		return c, err
	}
	c.CreatedAt, c.UpdatedAt, c.Citations = parseTime(created), parseTime(updated), []Citation{}
	if citationsJSON != "" && citationsJSON != "[]" {
		if err := json.Unmarshal([]byte(citationsJSON), &c.Citations); err != nil {
			return c, fmt.Errorf("解析速查卡引用失败: %w", err)
		}
	}
	return c, nil
}

// SaveQuickRefCard 在事务内 upsert 速查卡并同步 FTS5 索引。
func (s *Store) SaveQuickRefCard(card QuickRefCard) (QuickRefCard, error) {
	if card.ID == "" {
		card.ID = newID()
	}
	if card.Revision <= 0 {
		card.Revision = 1
	}
	if card.Citations == nil {
		card.Citations = []Citation{}
	}
	citationsJSON, err := json.Marshal(card.Citations)
	if err != nil {
		return card, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return card, err
	}
	defer tx.Rollback()
	created, rev, exists, err := existingMeta(tx, "quickref_cards", card.ID)
	if err != nil {
		return card, err
	}
	now := nowUTC()
	if !exists {
		card.CreatedAt, card.UpdatedAt = now, now
		_, err = tx.Exec(`INSERT INTO quickref_cards (`+quickRefCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
			card.ID, card.KPID, card.SourceID, card.Subject, card.Title, card.Summary, card.Pitfalls,
			card.Comparisons, string(citationsJSON), card.Revision, formatTime(card.CreatedAt), formatTime(card.UpdatedAt))
	} else {
		card.CreatedAt = parseTime(created)
		if card.Revision <= rev {
			card.Revision = rev + 1
		}
		card.UpdatedAt = now
		_, err = tx.Exec(`UPDATE quickref_cards SET kp_id=?, source_id=?, subject=?, title=?, summary=?, pitfalls=?, comparisons=?, citations_json=?, revision=?, updated_at=? WHERE id=?`,
			card.KPID, card.SourceID, card.Subject, card.Title, card.Summary, card.Pitfalls, card.Comparisons,
			string(citationsJSON), card.Revision, formatTime(card.UpdatedAt), card.ID)
	}
	if err != nil {
		return card, err
	}
	if _, err := tx.Exec(`DELETE FROM quickref_fts WHERE card_id = ?`, card.ID); err != nil {
		return card, err
	}
	if _, err := tx.Exec(`INSERT INTO quickref_fts (card_id, subject, title, summary, pitfalls, comparisons) VALUES (?,?,?,?,?,?)`,
		card.ID, card.Subject, card.Title, card.Summary, card.Pitfalls, card.Comparisons); err != nil {
		return card, err
	}
	if err := tx.Commit(); err != nil {
		return card, err
	}
	return card, nil
}

// GetQuickRefCard 按 ID 读取速查卡。
func (s *Store) GetQuickRefCard(id string) (QuickRefCard, error) {
	card, err := scanQuickRef(s.db.QueryRow(`SELECT `+quickRefCols+` FROM quickref_cards WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return card, notFound("速查卡", id)
	}
	return card, err
}

// DeleteQuickRefCard 在事务内删除速查卡及其 FTS5 索引。
func (s *Store) DeleteQuickRefCard(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM quickref_fts WHERE card_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM quickref_cards WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if err := requireRow(res, "速查卡", id); err != nil {
		return err
	}
	return tx.Commit()
}

// SearchQuickRef 检索速查卡：FTS5 安全转义 + 中文子串 LIKE 兜底，按 id 去重。
func (s *Store) SearchQuickRef(query, subject, sourceID string, limit int) ([]QuickRefCard, error) {
	if limit <= 0 {
		limit = 20
	}
	q := strings.TrimSpace(query)
	if q == "" {
		var where []string
		var args []any
		if subject != "" {
			where, args = append(where, "subject = ?"), append(args, subject)
		}
		if sourceID != "" {
			where, args = append(where, "source_id = ?"), append(args, sourceID)
		}
		sqlStr, args := joinWhere(`SELECT `+quickRefCols+` FROM quickref_cards`, where, args)
		sqlStr += ` ORDER BY updated_at DESC, id ASC LIMIT ?`
		return queryList(s, sqlStr, append(args, limit), scanQuickRef)
	}

	ids := make([]string, 0, limit)
	seen := make(map[string]bool, limit)
	add := func(id string) bool {
		if seen[id] {
			return false
		}
		seen[id] = true
		ids = append(ids, id)
		return len(ids) >= limit
	}
	// 1) FTS5 安全转义查询
	if match := buildFTSQuery(q); match != "" {
		sqlStr := `SELECT quickref_fts.card_id FROM quickref_fts JOIN quickref_cards c ON c.id = quickref_fts.card_id WHERE quickref_fts MATCH ?`
		args := []any{match}
		if subject != "" {
			sqlStr, args = sqlStr+` AND c.subject = ?`, append(args, subject)
		}
		if sourceID != "" {
			sqlStr, args = sqlStr+` AND c.source_id = ?`, append(args, sourceID)
		}
		sqlStr += ` ORDER BY c.updated_at DESC, c.id ASC LIMIT ?`
		if rows, err := s.db.Query(sqlStr, append(args, limit)...); err == nil {
			for rows.Next() {
				var id string
				if rows.Scan(&id) != nil || add(id) {
					break
				}
			}
			rows.Close()
		}
	}
	// 2) LIKE 子串兜底（覆盖中文短词等 unicode61 无法切分命中的情况）
	if len(ids) < limit {
		var conds []string
		var args []any
		for _, term := range strings.Fields(q) {
			pat := "%" + escapeLike(term) + "%"
			conds = append(conds, `(c.title LIKE ? ESCAPE '\' OR c.summary LIKE ? ESCAPE '\' OR c.pitfalls LIKE ? ESCAPE '\' OR c.comparisons LIKE ? ESCAPE '\' OR c.subject LIKE ? ESCAPE '\')`)
			args = append(args, pat, pat, pat, pat, pat)
		}
		if subject != "" {
			conds, args = append(conds, "c.subject = ?"), append(args, subject)
		}
		if sourceID != "" {
			conds, args = append(conds, "c.source_id = ?"), append(args, sourceID)
		}
		sqlStr := `SELECT c.id FROM quickref_cards c WHERE ` + strings.Join(conds, " AND ") + ` ORDER BY c.updated_at DESC, c.id ASC LIMIT ?`
		rows, err := s.db.Query(sqlStr, append(args, limit)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			if add(id) {
				break
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	out := make([]QuickRefCard, 0, len(ids))
	for _, id := range ids {
		card, err := s.GetQuickRefCard(id)
		if err != nil {
			return nil, err
		}
		out = append(out, card)
	}
	return out, nil
}

func buildFTSQuery(q string) string {
	parts := strings.Fields(q)
	for i, p := range parts {
		parts[i] = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
	}
	return strings.Join(parts, " ")
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	return strings.ReplaceAll(s, `_`, `\_`)
}

// AppendEvent 追加一条学习轨迹事件。
func (s *Store) AppendEvent(ev Event) (Event, error) {
	if ev.ID == "" {
		ev.ID = newID()
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = nowUTC()
	}
	_, err := s.db.Exec(`INSERT INTO events (id, session_id, kp_id, event_type, payload_json, created_at) VALUES (?,?,?,?,?,?)`,
		ev.ID, ev.SessionID, ev.KPID, ev.EventType, ev.PayloadJSON, formatTime(ev.CreatedAt))
	return ev, err
}

// ListEvents 列出事件，可按 session 过滤并限制条数。
func (s *Store) ListEvents(sessionID string, limit int) ([]Event, error) {
	q := `SELECT id, session_id, kp_id, event_type, payload_json, created_at FROM events`
	var args []any
	if sessionID != "" {
		q += ` WHERE session_id = ?`
		args = append(args, sessionID)
	}
	q += ` ORDER BY created_at ASC, rowid ASC`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	return queryList(s, q, args, func(sc rowScanner) (Event, error) {
		var ev Event
		var created string
		err := sc.Scan(&ev.ID, &ev.SessionID, &ev.KPID, &ev.EventType, &ev.PayloadJSON, &created)
		ev.CreatedAt = parseTime(created)
		return ev, err
	})
}
