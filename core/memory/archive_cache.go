package memory

import (
	"fmt"
	"strings"
)

// StudyArchiveCacheEntry 是派生缓存中的一段稳定摘要。它只保存摘要文本和
// 定位所需的范围与校验信息，不保存额外原文；恢复时仍以当前有效记录为准。
type StudyArchiveCacheEntry struct {
	SessionID string
	TargetID  string
	Version   int
	Algorithm string
	Start     int
	End       int
	Checksum  string
	Summary   string
}

func (s *Store) ensureStudyArchiveCache() error {
	if s == nil || s.db == nil {
		return nil
	}
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS study_archive_cache (
		session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
		target_id TEXT NOT NULL REFERENCES learning_targets(id) ON DELETE CASCADE,
		semantic_version INTEGER NOT NULL,
		algorithm TEXT NOT NULL,
		start_index INTEGER NOT NULL,
		end_index INTEGER NOT NULL,
		content_checksum TEXT NOT NULL,
		summary_text TEXT NOT NULL,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		PRIMARY KEY (session_id, target_id, semantic_version, algorithm, start_index, end_index, content_checksum))`)
	if err != nil {
		return fmt.Errorf("创建归档缓存表失败: %w", err)
	}
	return nil
}

// LoadStudyArchiveCache 一次读取某会话、目标、版本和算法的全部摘要缓存，
// 调用方按区间与当前内容校验和匹配，避免逐段查库。
func (s *Store) LoadStudyArchiveCache(sessionID, targetID string, version int, algorithm string) ([]StudyArchiveCacheEntry, error) {
	if s == nil || s.db == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(targetID) == "" {
		return nil, nil
	}
	if err := s.ensureStudyArchiveCache(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT start_index, end_index, content_checksum, summary_text
		FROM study_archive_cache
		WHERE session_id = ? AND target_id = ? AND semantic_version = ? AND algorithm = ?`,
		sessionID, targetID, version, algorithm)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StudyArchiveCacheEntry{}
	for rows.Next() {
		entry := StudyArchiveCacheEntry{
			SessionID: sessionID,
			TargetID:  targetID,
			Version:   version,
			Algorithm: algorithm,
		}
		if err := rows.Scan(&entry.Start, &entry.End, &entry.Checksum, &entry.Summary); err != nil {
			return nil, err
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

// SaveStudyArchiveCache 批量写入稳定区间的摘要；同一键更新文本与时间。
func (s *Store) SaveStudyArchiveCache(entries []StudyArchiveCacheEntry) error {
	if s == nil || s.db == nil || len(entries) == 0 {
		return nil
	}
	if err := s.ensureStudyArchiveCache(); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO study_archive_cache
		(session_id, target_id, semantic_version, algorithm, start_index, end_index, content_checksum, summary_text, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(session_id, target_id, semantic_version, algorithm, start_index, end_index, content_checksum)
		DO UPDATE SET summary_text = excluded.summary_text, updated_at = excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := formatTime(nowUTC())
	for _, entry := range entries {
		if strings.TrimSpace(entry.SessionID) == "" || strings.TrimSpace(entry.TargetID) == "" ||
			strings.TrimSpace(entry.Algorithm) == "" || strings.TrimSpace(entry.Checksum) == "" {
			continue
		}
		if _, err := stmt.Exec(entry.SessionID, entry.TargetID, entry.Version, entry.Algorithm,
			entry.Start, entry.End, entry.Checksum, entry.Summary, now, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// InvalidateStudyArchive 清除派生摘要缓存；空会话 ID 清全部，非空只清该会话。
func (s *Store) InvalidateStudyArchive(sessionID string) error {
	if s == nil || s.db == nil {
		return nil
	}
	if err := s.ensureStudyArchiveCache(); err != nil {
		return err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		_, err := s.db.Exec(`DELETE FROM study_archive_cache`)
		return err
	}
	_, err := s.db.Exec(`DELETE FROM study_archive_cache WHERE session_id = ?`, sessionID)
	return err
}
