package memory

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// Store 封装本地 SQLite 记忆库。
type Store struct {
	db *sql.DB
}

// Open 打开（必要时创建）SQLite 记忆库并执行幂等迁移。
func Open(dbPath string) (*Store, error) {
	isMemory := dbPath == ":memory:"
	if !isMemory && !strings.HasPrefix(dbPath, "file:") {
		if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("创建数据库目录失败: %w", err)
			}
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite 失败: %w", err)
	}
	db.SetMaxOpenConns(1) // Windows 下单写连接避免 SQLITE_BUSY
	pragmas := []string{"PRAGMA foreign_keys = ON;", "PRAGMA busy_timeout = 5000;"}
	if !isMemory {
		pragmas = append(pragmas, "PRAGMA journal_mode = WAL;")
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			db.Close()
			return nil, fmt.Errorf("设置 SQLite 参数失败 (%s): %w", p, err)
		}
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close 关闭数据库连接。
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) migrate() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL);`); err != nil {
		return fmt.Errorf("创建迁移表失败: %w", err)
	}
	var applied int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM schema_migrations WHERE version = 1`).Scan(&applied); err != nil {
		return fmt.Errorf("检查迁移版本失败: %w", err)
	}
	if applied > 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS sources (
			id TEXT PRIMARY KEY, title TEXT NOT NULL DEFAULT '', source_type TEXT NOT NULL DEFAULT '',
			origin_path TEXT NOT NULL DEFAULT '', content_hash TEXT NOT NULL DEFAULT '', subject TEXT NOT NULL DEFAULT '',
			revision INTEGER NOT NULL DEFAULT 1, metadata_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`,
		`CREATE TABLE IF NOT EXISTS chunks (
			id TEXT PRIMARY KEY, source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
			seq INTEGER NOT NULL DEFAULT 0, heading TEXT NOT NULL DEFAULT '', page_no INTEGER NOT NULL DEFAULT 0,
			start_line INTEGER NOT NULL DEFAULT 0, end_line INTEGER NOT NULL DEFAULT 0,
			content TEXT NOT NULL DEFAULT '', byte_len INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_chunks_source_seq ON chunks(source_id, seq);`,
		`CREATE TABLE IF NOT EXISTS knowledge_points (
			id TEXT PRIMARY KEY, source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
			chunk_id TEXT NOT NULL DEFAULT '', subject TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '', source_locator TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'untested', manual_override INTEGER NOT NULL DEFAULT 0,
			manual_reason TEXT NOT NULL DEFAULT '', enabled INTEGER NOT NULL DEFAULT 1,
			revision INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_kp_source ON knowledge_points(source_id);`,
		`CREATE INDEX IF NOT EXISTS idx_kp_subject_status ON knowledge_points(subject, status);`,
		`CREATE TABLE IF NOT EXISTS rubric_items (
			id TEXT PRIMARY KEY, kp_id TEXT NOT NULL REFERENCES knowledge_points(id) ON DELETE CASCADE,
			seq INTEGER NOT NULL DEFAULT 0, criterion TEXT NOT NULL DEFAULT '',
			weight REAL NOT NULL DEFAULT 0, must_hit INTEGER NOT NULL DEFAULT 0);`,
		`CREATE INDEX IF NOT EXISTS idx_rubric_kp_seq ON rubric_items(kp_id, seq);`,
		`CREATE TABLE IF NOT EXISTS sessions (
			id TEXT PRIMARY KEY, mode TEXT NOT NULL DEFAULT 'study', subject TEXT NOT NULL DEFAULT '',
			source_id TEXT NOT NULL DEFAULT '', target_kp_id TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'active', weakness_doc_path TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_subject ON sessions(subject);`,
		`CREATE TABLE IF NOT EXISTS weaknesses (
			id TEXT PRIMARY KEY, kp_id TEXT NOT NULL REFERENCES knowledge_points(id) ON DELETE CASCADE,
			session_id TEXT NOT NULL DEFAULT '', source_id TEXT NOT NULL DEFAULT '', subject TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '',
			hint_level_used INTEGER NOT NULL DEFAULT 0, gave_up INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'active', resolved_session_id TEXT NOT NULL DEFAULT '',
			notes TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
			resolved_at TEXT NOT NULL DEFAULT '');`,
		`CREATE INDEX IF NOT EXISTS idx_weakness_session_status ON weaknesses(session_id, status);`,
		`CREATE INDEX IF NOT EXISTS idx_weakness_kp_status ON weaknesses(kp_id, status);`,
		`CREATE TABLE IF NOT EXISTS quickref_cards (
			id TEXT PRIMARY KEY, kp_id TEXT NOT NULL DEFAULT '', source_id TEXT NOT NULL DEFAULT '',
			subject TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '', summary TEXT NOT NULL DEFAULT '',
			pitfalls TEXT NOT NULL DEFAULT '', comparisons TEXT NOT NULL DEFAULT '',
			citations_json TEXT NOT NULL DEFAULT '[]', revision INTEGER NOT NULL DEFAULT 1,
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_quickref_subject ON quickref_cards(subject);`,
		`CREATE INDEX IF NOT EXISTS idx_quickref_source ON quickref_cards(source_id);`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS quickref_fts USING fts5(
			card_id UNINDEXED, subject, title, summary, pitfalls, comparisons, tokenize='unicode61');`,
		`CREATE TABLE IF NOT EXISTS events (
			id TEXT PRIMARY KEY, session_id TEXT NOT NULL DEFAULT '', kp_id TEXT NOT NULL DEFAULT '',
			event_type TEXT NOT NULL DEFAULT '', payload_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_events_session_created ON events(session_id, created_at);`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("执行迁移失败: %w", err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (1, ?)`, formatTime(nowUTC())); err != nil {
		return fmt.Errorf("记录迁移版本失败: %w", err)
	}
	return tx.Commit()
}
