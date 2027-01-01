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

	applied := map[int]bool{}
	rows, err := s.db.Query(`SELECT version FROM schema_migrations ORDER BY version ASC`)
	if err != nil {
		return fmt.Errorf("检查迁移版本失败: %w", err)
	}
	for rows.Next() {
		var version int
		if err := rows.Scan(&version); err != nil {
			rows.Close()
			return fmt.Errorf("读取迁移版本失败: %w", err)
		}
		applied[version] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("读取迁移版本失败: %w", err)
	}
	rows.Close()

	// 兼容只建过 v1 表、尚未写入迁移记录的老库。
	if len(applied) == 0 {
		var legacyV1 int
		if err := s.db.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type = 'table' AND name = 'sources'`).Scan(&legacyV1); err != nil {
			return fmt.Errorf("检查旧库结构失败: %w", err)
		}
		if legacyV1 > 0 {
			if _, err := s.db.Exec(`INSERT OR IGNORE INTO schema_migrations (version, applied_at) VALUES (1, ?)`, formatTime(nowUTC())); err != nil {
				return fmt.Errorf("记录旧库 v1 版本失败: %w", err)
			}
			applied[1] = true
		}
	}

	migrations := []struct {
		version int
		apply   func(*sql.Tx) error
	}{
		{version: 1, apply: migrateV1},
		{version: 2, apply: migrateV2},
		{version: 3, apply: migrateV3},
		{version: 4, apply: migrateV4},
		{version: 5, apply: migrateV5},
	}
	for _, migration := range migrations {
		if applied[migration.version] {
			continue
		}
		if err := s.applyMigration(migration.version, migration.apply); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) applyMigration(version int, apply func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("开始 v%d 迁移失败: %w", version, err)
	}
	defer tx.Rollback()
	if err := apply(tx); err != nil {
		return fmt.Errorf("执行 v%d 迁移失败: %w", version, err)
	}
	if _, err := tx.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, version, formatTime(nowUTC())); err != nil {
		return fmt.Errorf("记录 v%d 迁移版本失败: %w", version, err)
	}
	return tx.Commit()
}

func migrateV1(tx *sql.Tx) error {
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
			return err
		}
	}
	return nil
}

func migrateV2(tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS learning_targets (
			id TEXT PRIMARY KEY,
			kp_id TEXT NOT NULL DEFAULT '',
			source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
			chunk_id TEXT NOT NULL DEFAULT '',
			subject TEXT NOT NULL DEFAULT '',
			chapter TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			action_goal TEXT NOT NULL DEFAULT '',
			conditions_json TEXT NOT NULL DEFAULT '[]',
			pitfalls TEXT NOT NULL DEFAULT '',
			short_example TEXT NOT NULL DEFAULT '',
			source_locator TEXT NOT NULL DEFAULT '',
			origin_tag TEXT NOT NULL DEFAULT 'extracted',
			expansion_state TEXT NOT NULL DEFAULT 'expanded',
			gap_note TEXT NOT NULL DEFAULT '',
			original_question_json TEXT NOT NULL DEFAULT '',
			semantic_version INTEGER NOT NULL DEFAULT 1,
			state_revision INTEGER NOT NULL DEFAULT 1,
			status TEXT NOT NULL DEFAULT 'active',
			merged_into_id TEXT NOT NULL DEFAULT '',
			personal_tag TEXT NOT NULL DEFAULT '',
			personal_note TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_targets_source ON learning_targets(source_id);`,
		`CREATE INDEX IF NOT EXISTS idx_targets_kp_status ON learning_targets(kp_id, status);`,
		`CREATE INDEX IF NOT EXISTS idx_targets_subject_status ON learning_targets(subject, status);`,
		`CREATE INDEX IF NOT EXISTS idx_targets_merged_into ON learning_targets(merged_into_id);`,

		`CREATE TABLE IF NOT EXISTS activities (
			id TEXT PRIMARY KEY,
			session_id TEXT NOT NULL DEFAULT '',
			source_id TEXT NOT NULL DEFAULT '',
			subject TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL DEFAULT 'single_practice',
			mode TEXT NOT NULL DEFAULT 'practice',
			title TEXT NOT NULL DEFAULT '',
			scope_json TEXT NOT NULL DEFAULT '{}',
			plan_json TEXT NOT NULL DEFAULT '{}',
			reveal_policy TEXT NOT NULL DEFAULT 'immediate',
			help_policy TEXT NOT NULL DEFAULT 'allow_help',
			lifecycle TEXT NOT NULL DEFAULT 'planning',
			time_limit_sec INTEGER NOT NULL DEFAULT 0,
			elapsed_sec INTEGER NOT NULL DEFAULT 0,
			current_item_index INTEGER NOT NULL DEFAULT 0,
			revision INTEGER NOT NULL DEFAULT 1,
			submit_op_key TEXT NOT NULL DEFAULT '',
			submit_payload_hash TEXT NOT NULL DEFAULT '',
			score_earned REAL NOT NULL DEFAULT 0,
			score_total REAL NOT NULL DEFAULT 0,
			help_affected_item_ids_json TEXT NOT NULL DEFAULT '[]',
			resume_note TEXT NOT NULL DEFAULT '',
			recommendation_reason TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			submitted_at TEXT NOT NULL DEFAULT '',
			graded_at TEXT NOT NULL DEFAULT '');`,
		`CREATE INDEX IF NOT EXISTS idx_activities_session ON activities(session_id);`,
		`CREATE INDEX IF NOT EXISTS idx_activities_source ON activities(source_id);`,
		`CREATE INDEX IF NOT EXISTS idx_activities_lifecycle ON activities(lifecycle);`,

		`CREATE TABLE IF NOT EXISTS activity_items (
			id TEXT PRIMARY KEY,
			activity_id TEXT NOT NULL REFERENCES activities(id) ON DELETE CASCADE,
			seq INTEGER NOT NULL DEFAULT 1,
			kp_id TEXT NOT NULL DEFAULT '',
			target_id TEXT NOT NULL DEFAULT '',
			target_semantic_version INTEGER NOT NULL DEFAULT 1,
			item_origin TEXT NOT NULL DEFAULT 'ai_new',
			parent_item_id TEXT NOT NULL DEFAULT '',
			parent_attempt_id TEXT NOT NULL DEFAULT '',
			retest_weakness_id TEXT NOT NULL DEFAULT '',
			retest_binding_token TEXT NOT NULL DEFAULT '',
			frozen_snapshot_json TEXT NOT NULL DEFAULT '{}',
			discriminative_intent_json TEXT NOT NULL DEFAULT '{}',
			frozen INTEGER NOT NULL DEFAULT 0,
			reveal_state TEXT NOT NULL DEFAULT 'hidden',
			item_status TEXT NOT NULL DEFAULT 'pending',
			void_reason TEXT NOT NULL DEFAULT '',
			flagged_unsure INTEGER NOT NULL DEFAULT 0,
			followup_note TEXT NOT NULL DEFAULT '',
			draft_text TEXT NOT NULL DEFAULT '',
			draft_revision INTEGER NOT NULL DEFAULT 0,
			max_score REAL NOT NULL DEFAULT 1,
			earned_score REAL NOT NULL DEFAULT 0,
			active_attempt_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_activity_items_activity_seq ON activity_items(activity_id, seq);`,
		`CREATE INDEX IF NOT EXISTS idx_activity_items_target ON activity_items(target_id, target_semantic_version);`,
		`CREATE INDEX IF NOT EXISTS idx_activity_items_active_attempt ON activity_items(active_attempt_id);`,
		`CREATE INDEX IF NOT EXISTS idx_activity_items_retest_token ON activity_items(retest_binding_token);`,

		`CREATE TABLE IF NOT EXISTS attempts (
			id TEXT PRIMARY KEY,
			activity_id TEXT NOT NULL REFERENCES activities(id) ON DELETE CASCADE,
			item_id TEXT NOT NULL REFERENCES activity_items(id) ON DELETE CASCADE,
			round_no INTEGER NOT NULL DEFAULT 1,
			kind TEXT NOT NULL DEFAULT 'initial',
			op_key TEXT NOT NULL DEFAULT '',
			payload_hash TEXT NOT NULL DEFAULT '',
			raw_answer TEXT NOT NULL DEFAULT '',
			effective_answer TEXT NOT NULL DEFAULT '',
			revision_ops_json TEXT NOT NULL DEFAULT '[]',
			grading_status TEXT NOT NULL DEFAULT 'frozen_pending',
			active_grading_version INTEGER NOT NULL DEFAULT 1,
			verdict_json TEXT NOT NULL DEFAULT '{}',
			earned_score REAL NOT NULL DEFAULT 0,
			max_score REAL NOT NULL DEFAULT 1,
			is_guess_unverified INTEGER NOT NULL DEFAULT 0,
			help_displayed_level INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_attempts_activity_item_round ON attempts(activity_id, item_id, round_no);`,
		`CREATE INDEX IF NOT EXISTS idx_attempts_item ON attempts(item_id);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_attempts_op_key ON attempts(activity_id, item_id, op_key) WHERE op_key <> '';`,

		`CREATE TABLE IF NOT EXISTS target_evidence (
			id TEXT PRIMARY KEY,
			target_id TEXT NOT NULL DEFAULT '',
			target_semantic_version INTEGER NOT NULL DEFAULT 1,
			kp_id TEXT NOT NULL DEFAULT '',
			activity_id TEXT NOT NULL DEFAULT '',
			item_id TEXT NOT NULL DEFAULT '',
			attempt_id TEXT NOT NULL DEFAULT '',
			grading_version INTEGER NOT NULL DEFAULT 1,
			task_type TEXT NOT NULL DEFAULT 'apply',
			help_displayed INTEGER NOT NULL DEFAULT 0,
			help_level INTEGER NOT NULL DEFAULT 0,
			independence TEXT NOT NULL DEFAULT 'independent',
			passed INTEGER NOT NULL DEFAULT 0,
			score_ratio REAL NOT NULL DEFAULT 0,
			quote_snippet TEXT NOT NULL DEFAULT '',
			superseded_by_id TEXT NOT NULL DEFAULT '',
			observed_at TEXT NOT NULL,
			created_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_evidence_target_semantic ON target_evidence(target_id, target_semantic_version);`,
		`CREATE INDEX IF NOT EXISTS idx_evidence_activity_item ON target_evidence(activity_id, item_id);`,
		`CREATE INDEX IF NOT EXISTS idx_evidence_attempt ON target_evidence(attempt_id);`,
		`CREATE INDEX IF NOT EXISTS idx_evidence_superseded ON target_evidence(superseded_by_id);`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func migrateV3(tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS error_hypotheses (
			id TEXT PRIMARY KEY,
			target_id TEXT NOT NULL DEFAULT '',
			kp_id TEXT NOT NULL DEFAULT '',
			source_attempt_id TEXT NOT NULL DEFAULT '',
			activity_id TEXT NOT NULL DEFAULT '',
			item_id TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			student_quote TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'proposed',
			student_correction TEXT NOT NULL DEFAULT '',
			confirmed_by TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_hypotheses_target_status ON error_hypotheses(target_id, status);`,
		`CREATE INDEX IF NOT EXISTS idx_hypotheses_attempt ON error_hypotheses(source_attempt_id);`,
		`CREATE INDEX IF NOT EXISTS idx_hypotheses_activity_item ON error_hypotheses(activity_id, item_id);`,

		`CREATE TABLE IF NOT EXISTS help_events (
			id TEXT PRIMARY KEY,
			session_id TEXT NOT NULL DEFAULT '',
			activity_id TEXT NOT NULL DEFAULT '',
			item_id TEXT NOT NULL DEFAULT '',
			target_id TEXT NOT NULL DEFAULT '',
			stage TEXT NOT NULL DEFAULT 'requested',
			help_kind TEXT NOT NULL DEFAULT '',
			relevant_to_item INTEGER NOT NULL DEFAULT 0,
			content_preview TEXT NOT NULL DEFAULT '',
			taints_independence INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_help_events_activity_item_stage ON help_events(activity_id, item_id, stage);`,
		`CREATE INDEX IF NOT EXISTS idx_help_events_session ON help_events(session_id);`,
		`CREATE INDEX IF NOT EXISTS idx_help_events_target ON help_events(target_id);`,

		`CREATE TABLE IF NOT EXISTS grade_appeals (
			id TEXT PRIMARY KEY,
			activity_id TEXT NOT NULL DEFAULT '',
			item_id TEXT NOT NULL DEFAULT '',
			attempt_id TEXT NOT NULL DEFAULT '',
			disputed_seqs_json TEXT NOT NULL DEFAULT '[]',
			student_reason TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'pending',
			reviewer_rationale TEXT NOT NULL DEFAULT '',
			prior_verdict_json TEXT NOT NULL DEFAULT '{}',
			new_verdict_json TEXT NOT NULL DEFAULT '{}',
			prior_score REAL NOT NULL DEFAULT 0,
			new_score REAL NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			resolved_at TEXT NOT NULL DEFAULT '');`,
		`CREATE INDEX IF NOT EXISTS idx_grade_appeals_activity_item ON grade_appeals(activity_id, item_id);`,
		`CREATE INDEX IF NOT EXISTS idx_grade_appeals_attempt ON grade_appeals(attempt_id);`,
		`CREATE INDEX IF NOT EXISTS idx_grade_appeals_status ON grade_appeals(status);`,

		`CREATE TABLE IF NOT EXISTS grounding_records (
			id TEXT PRIMARY KEY,
			session_id TEXT NOT NULL DEFAULT '',
			activity_id TEXT NOT NULL DEFAULT '',
			item_id TEXT NOT NULL DEFAULT '',
			query TEXT NOT NULL DEFAULT '',
			verification_level TEXT NOT NULL DEFAULT 'insufficient_or_conflict',
			conclusion TEXT NOT NULL DEFAULT '',
			evidence_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_grounding_session ON grounding_records(session_id);`,
		`CREATE INDEX IF NOT EXISTS idx_grounding_activity_item ON grounding_records(activity_id, item_id);`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}

	columns, err := tableColumns(tx, "weaknesses")
	if err != nil {
		return err
	}
	alterColumns := []struct {
		name string
		ddl  string
	}{
		{name: "target_id", ddl: `ALTER TABLE weaknesses ADD COLUMN target_id TEXT NOT NULL DEFAULT ''`},
		{name: "target_semantic_version", ddl: `ALTER TABLE weaknesses ADD COLUMN target_semantic_version INTEGER NOT NULL DEFAULT 1`},
		{name: "hypothesis_id", ddl: `ALTER TABLE weaknesses ADD COLUMN hypothesis_id TEXT NOT NULL DEFAULT ''`},
		{name: "source_attempt_id", ddl: `ALTER TABLE weaknesses ADD COLUMN source_attempt_id TEXT NOT NULL DEFAULT ''`},
		{name: "next_verify_goal", ddl: `ALTER TABLE weaknesses ADD COLUMN next_verify_goal TEXT NOT NULL DEFAULT ''`},
		{name: "retest_binding_token", ddl: `ALTER TABLE weaknesses ADD COLUMN retest_binding_token TEXT NOT NULL DEFAULT ''`},
		{name: "personal_archived", ddl: `ALTER TABLE weaknesses ADD COLUMN personal_archived INTEGER NOT NULL DEFAULT 0`},
	}
	for _, col := range alterColumns {
		if columns[col.name] {
			continue
		}
		if _, err := tx.Exec(col.ddl); err != nil {
			return fmt.Errorf("扩展 weaknesses.%s 失败: %w", col.name, err)
		}
	}
	return nil
}

func migrateV4(tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS managed_files (
			id TEXT PRIMARY KEY,
			content_hash TEXT NOT NULL UNIQUE,
			orig_name TEXT NOT NULL DEFAULT '',
			stored_path TEXT NOT NULL DEFAULT '',
			mime_type TEXT NOT NULL DEFAULT '',
			page_count INTEGER NOT NULL DEFAULT 0,
			byte_size INTEGER NOT NULL DEFAULT 0,
			source_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_managed_files_source_id ON managed_files(source_id);`,

		`CREATE TABLE IF NOT EXISTS study_sessions (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL DEFAULT '',
			folder TEXT NOT NULL DEFAULT '',
			active_file_id TEXT NOT NULL DEFAULT '',
			last_page INTEGER NOT NULL DEFAULT 1,
			handout_json TEXT NOT NULL DEFAULT '{}',
			archived INTEGER NOT NULL DEFAULT 0,
			legacy_session_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_study_sessions_updated_at ON study_sessions(updated_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_study_sessions_archived_updated ON study_sessions(archived, updated_at DESC);`,

		`CREATE TABLE IF NOT EXISTS session_files (
			session_id TEXT NOT NULL REFERENCES study_sessions(id) ON DELETE CASCADE,
			file_id TEXT NOT NULL REFERENCES managed_files(id) ON DELETE CASCADE,
			role TEXT NOT NULL DEFAULT 'primary',
			attached_at TEXT NOT NULL,
			PRIMARY KEY (session_id, file_id));`,
		`CREATE INDEX IF NOT EXISTS idx_session_files_file_id ON session_files(file_id);`,

		`CREATE TABLE IF NOT EXISTS session_messages (
			id TEXT PRIMARY KEY,
			session_id TEXT NOT NULL REFERENCES study_sessions(id) ON DELETE CASCADE,
			seq INTEGER NOT NULL DEFAULT 0,
			role TEXT NOT NULL DEFAULT 'user',
			content TEXT NOT NULL DEFAULT '',
			attachments_json TEXT NOT NULL DEFAULT '[]',
			citations_json TEXT NOT NULL DEFAULT '[]',
			whisper_note TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_session_messages_session_seq ON session_messages(session_id, seq);`,

		`CREATE TABLE IF NOT EXISTS concept_cards (
			id TEXT PRIMARY KEY,
			canonical_name TEXT NOT NULL DEFAULT '',
			aliases_json TEXT NOT NULL DEFAULT '[]',
			course TEXT NOT NULL DEFAULT '',
			core_summary TEXT NOT NULL DEFAULT '',
			boundaries_json TEXT NOT NULL DEFAULT '[]',
			user_insights_json TEXT NOT NULL DEFAULT '[]',
			pitfalls_json TEXT NOT NULL DEFAULT '[]',
			evidence_level TEXT NOT NULL DEFAULT 'touched',
			last_verified_at TEXT NOT NULL DEFAULT '',
			sources_json TEXT NOT NULL DEFAULT '[]',
			markdown_path TEXT NOT NULL DEFAULT '',
			deleted INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL);`,
		`CREATE INDEX IF NOT EXISTS idx_concept_cards_course ON concept_cards(course);`,
		`CREATE INDEX IF NOT EXISTS idx_concept_cards_deleted_updated ON concept_cards(deleted, updated_at DESC);`,

		`CREATE TABLE IF NOT EXISTS concept_links (
			from_card_id TEXT NOT NULL REFERENCES concept_cards(id) ON DELETE CASCADE,
			to_card_id TEXT NOT NULL REFERENCES concept_cards(id) ON DELETE CASCADE,
			relation_type TEXT NOT NULL DEFAULT 'related',
			PRIMARY KEY (from_card_id, to_card_id, relation_type));`,
		`CREATE INDEX IF NOT EXISTS idx_concept_links_to_card ON concept_links(to_card_id);`,

		`CREATE VIRTUAL TABLE IF NOT EXISTS concept_fts USING fts5(
			card_id UNINDEXED, canonical_name, aliases, course, core_summary, user_insights, pitfalls,
			tokenize='unicode61');`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func migrateV5(tx *sql.Tx) error {
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS learner_profile (
		id TEXT PRIMARY KEY,
		content TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL);`); err != nil {
		return err
	}
	columns, err := tableColumns(tx, "study_sessions")
	if err != nil {
		return err
	}
	alterColumns := []struct {
		name string
		ddl  string
	}{
		{name: "rolling_summary", ddl: `ALTER TABLE study_sessions ADD COLUMN rolling_summary TEXT NOT NULL DEFAULT ''`},
		{name: "summarized_until_seq", ddl: `ALTER TABLE study_sessions ADD COLUMN summarized_until_seq INTEGER NOT NULL DEFAULT 0`},
	}
	for _, col := range alterColumns {
		if columns[col.name] {
			continue
		}
		if _, err := tx.Exec(col.ddl); err != nil {
			return fmt.Errorf("扩展 study_sessions.%s 失败: %w", col.name, err)
		}
	}
	return nil
}

func tableColumns(tx *sql.Tx, table string) (map[string]bool, error) {
	rows, err := tx.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return nil, fmt.Errorf("读取表 %s 结构失败: %w", table, err)
	}
	defer rows.Close()
	columns := map[string]bool{}
	for rows.Next() {
		var cid, notNull, pk int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			return nil, fmt.Errorf("读取表 %s 列失败: %w", table, err)
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return columns, nil
}
