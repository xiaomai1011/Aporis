package memory

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openV2Store(t *testing.T) *Store {
	t.Helper()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:) 失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestSchemaV4MigrationPreservesLegacyV1ToV3Data(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-v3.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("打开旧库失败: %v", err)
	}
	raw.SetMaxOpenConns(1)
	if _, err := raw.Exec(`PRAGMA foreign_keys = ON;`); err != nil {
		t.Fatalf("启用外键失败: %v", err)
	}
	if _, err := raw.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL);`); err != nil {
		t.Fatalf("创建迁移表失败: %v", err)
	}
	legacy := &Store{db: raw}
	for _, migration := range []struct {
		version int
		apply   func(*sql.Tx) error
	}{
		{1, migrateV1}, {2, migrateV2}, {3, migrateV3},
	} {
		if err := legacy.applyMigration(migration.version, migration.apply); err != nil {
			t.Fatalf("构造 v%d 老库失败: %v", migration.version, err)
		}
	}

	now := formatTime(time.Now().UTC())
	legacyRows := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO sources (id, title, source_type, origin_path, content_hash, subject, revision, metadata_json, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)`,
			[]any{"legacy-src", "旧版讲义", "markdown", "old.md", "legacy-hash", "计算机网络", 2, `{"pages":3}`, now, now}},
		{`INSERT INTO chunks (id, source_id, seq, heading, page_no, start_line, end_line, content, byte_len, created_at) VALUES (?,?,?,?,?,?,?,?,?,?)`,
			[]any{"legacy-chunk", "legacy-src", 1, "TCP", 2, 1, 10, "三次握手建立连接", 27, now}},
		{`INSERT INTO knowledge_points (id, source_id, chunk_id, subject, title, summary, status, enabled, revision, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			[]any{"legacy-kp", "legacy-src", "legacy-chunk", "计算机网络", "TCP 握手", "SYN/SYN-ACK/ACK", "weakness", 1, 1, now, now}},
		{`INSERT INTO sessions (id, mode, subject, source_id, target_kp_id, title, status, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
			[]any{"legacy-sess", "study", "计算机网络", "legacy-src", "legacy-kp", "旧会话", "active", now, now}},
		{`INSERT INTO weaknesses (id, kp_id, session_id, source_id, subject, title, reason, hint_level_used, gave_up, status, notes, created_at, updated_at, resolved_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			[]any{"legacy-w", "legacy-kp", "legacy-sess", "legacy-src", "计算机网络", "握手顺序", "记反 ACK", 1, 0, "active", "旧盲区", now, now, ""}},
		{`INSERT INTO quickref_cards (id, kp_id, source_id, subject, title, summary, pitfalls, comparisons, citations_json, revision, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
			[]any{"legacy-q", "legacy-kp", "legacy-src", "计算机网络", "TCP 速查", "可靠传输", "顺序", "TCP vs UDP", `[]`, 1, now, now}},
		{`INSERT INTO events (id, session_id, kp_id, event_type, payload_json, created_at) VALUES (?,?,?,?,?,?)`,
			[]any{"legacy-ev", "legacy-sess", "legacy-kp", "legacy_event", `{"ok":true}`, now}},
	}
	for _, row := range legacyRows {
		if _, err := raw.Exec(row.query, row.args...); err != nil {
			raw.Close()
			t.Fatalf("写入旧数据失败: %v", err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("关闭旧库失败: %v", err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open 升级 v1-v3 老库失败: %v", err)
	}
	defer st.Close()

	var versions, maxVersion int
	if err := st.db.QueryRow(`SELECT COUNT(1), COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&versions, &maxVersion); err != nil {
		t.Fatalf("查询迁移版本失败: %v", err)
	}
	if versions != 5 || maxVersion != 5 {
		t.Fatalf("应记录 v1-v5 迁移，got versions=%d max=%d", versions, maxVersion)
	}
	for _, table := range []string{
		"managed_files", "study_sessions", "session_files", "session_messages",
		"concept_cards", "concept_links", "concept_fts",
	} {
		var count int
		if err := st.db.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE name = ?`, table).Scan(&count); err != nil || count != 1 {
			t.Fatalf("缺少 v4 表 %s: count=%d err=%v", table, count, err)
		}
	}

	src, err := st.GetSource("legacy-src")
	if err != nil || src.Title != "旧版讲义" || src.Revision != 2 {
		t.Fatalf("旧资料损坏: %+v err=%v", src, err)
	}
	kp, err := st.GetKnowledgePoint("legacy-kp")
	if err != nil || kp.Title != "TCP 握手" {
		t.Fatalf("旧知识点损坏: %+v err=%v", kp, err)
	}
	sess, err := st.GetSession("legacy-sess")
	if err != nil || sess.Title != "旧会话" {
		t.Fatalf("旧会话损坏: %+v err=%v", sess, err)
	}
	weakness, err := st.GetWeakness("legacy-w")
	if err != nil || weakness.Notes != "旧盲区" || weakness.Status != WeaknessActive {
		t.Fatalf("旧盲区损坏: %+v err=%v", weakness, err)
	}
	quick, err := st.GetQuickRefCard("legacy-q")
	if err != nil || quick.Title != "TCP 速查" {
		t.Fatalf("旧速查卡损坏: %+v err=%v", quick, err)
	}
	if events, err := st.ListEvents("legacy-sess", 0); err != nil || len(events) != 1 || events[0].ID != "legacy-ev" {
		t.Fatalf("旧事件损坏: %+v err=%v", events, err)
	}

	// 升级后可直接使用 v4 能力。
	file, err := st.UpsertManagedFile(ManagedFile{ContentHash: "v4-hash", OrigName: "v4.pdf", StoredPath: "/tmp/v4.pdf"})
	if err != nil || file.ID == "" {
		t.Fatalf("升级后写入托管文件失败: %+v err=%v", file, err)
	}
	v4sess, err := st.CreateStudySession(StudySession{Title: "v4 会话"})
	if err != nil || v4sess.ID == "" {
		t.Fatalf("升级后创建粗会话失败: %+v err=%v", v4sess, err)
	}
	card, err := st.SaveConceptCard(ConceptCard{CanonicalName: "升级验证", Course: "测试"})
	if err != nil || card.ID == "" {
		t.Fatalf("升级后保存概念卡失败: %+v err=%v", card, err)
	}
	if got, err := st.SearchConceptCards("升级验证", "", 10); err != nil || len(got) != 1 {
		t.Fatalf("升级后 FTS5 检索失败: %+v err=%v", got, err)
	}

	if err := st.Close(); err != nil {
		t.Fatalf("关闭升级库失败: %v", err)
	}
	st2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("二次打开升级库失败: %v", err)
	}
	defer st2.Close()
	if got, err := st2.GetConceptCard(card.ID); err != nil || got.CanonicalName != "升级验证" {
		t.Fatalf("二次打开后 v4 数据丢失: %+v err=%v", got, err)
	}
}

func TestManagedFilesPersistenceAndDeduplication(t *testing.T) {
	st := openV2Store(t)

	created, err := st.UpsertManagedFile(ManagedFile{
		ContentHash: "hash-a",
		OrigName:    "讲义.pdf",
		StoredPath:  "/data/sources/hash-a.pdf",
		MIMEType:    "application/pdf",
		PageCount:   24,
		ByteSize:    1024,
		SourceID:    "src-1",
	})
	if err != nil || created.ID == "" || created.CreatedAt.IsZero() {
		t.Fatalf("UpsertManagedFile 新建失败: %+v err=%v", created, err)
	}

	// 相同 hash 即使传入新 ID 也复用原 ID，并仅在缺失时补齐字段。
	deduped, err := st.UpsertManagedFile(ManagedFile{
		ID:          "different-id",
		ContentHash: "hash-a",
		OrigName:    "改名.pdf",
		StoredPath:  "/new/path.pdf",
		SourceID:    "src-2",
	})
	if err != nil {
		t.Fatalf("UpsertManagedFile 去重失败: %v", err)
	}
	if deduped.ID != created.ID || deduped.StoredPath != created.StoredPath || deduped.SourceID != created.SourceID || deduped.OrigName != created.OrigName {
		t.Fatalf("去重应复用原记录且不覆盖已有字段: created=%+v deduped=%+v", created, deduped)
	}

	// 缺失字段时补齐。
	minimal, err := st.UpsertManagedFile(ManagedFile{ContentHash: "hash-b"})
	if err != nil || minimal.ID == "" || minimal.StoredPath != "" || minimal.SourceID != "" {
		t.Fatalf("UpsertManagedFile 最小记录失败: %+v err=%v", minimal, err)
	}
	filled, err := st.UpsertManagedFile(ManagedFile{ContentHash: "hash-b", StoredPath: "/filled/b.bin", SourceID: "src-b"})
	if err != nil {
		t.Fatalf("UpsertManagedFile 补齐失败: %v", err)
	}
	if filled.ID != minimal.ID || filled.StoredPath != "/filled/b.bin" || filled.SourceID != "src-b" {
		t.Fatalf("缺失字段未补齐: %+v", filled)
	}

	found, ok, err := st.FindManagedFileByHash("hash-a")
	if err != nil || !ok || found.ID != created.ID {
		t.Fatalf("FindManagedFileByHash 命中异常: %+v ok=%v err=%v", found, ok, err)
	}
	if _, ok, err := st.FindManagedFileByHash("missing-hash"); err != nil || ok {
		t.Fatalf("FindManagedFileByHash 未命中异常: ok=%v err=%v", ok, err)
	}
	got, err := st.GetManagedFile(created.ID)
	if err != nil || got.ContentHash != "hash-a" || got.PageCount != 24 || got.ByteSize != 1024 {
		t.Fatalf("GetManagedFile 异常: %+v err=%v", got, err)
	}
	if _, err := st.GetManagedFile("missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetManagedFile 缺失应返回 ErrNoRows: %v", err)
	}

	if err := st.UpdateManagedFileSourceID(created.ID, "src-updated"); err != nil {
		t.Fatalf("UpdateManagedFileSourceID 失败: %v", err)
	}
	if err := st.UpdateManagedFileSourceID("missing", "src"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("UpdateManagedFileSourceID 缺失应返回 ErrNoRows: %v", err)
	}
	list, err := st.ListManagedFiles()
	if err != nil || len(list) != 2 {
		t.Fatalf("ListManagedFiles 异常: len=%d err=%v", len(list), err)
	}
	if _, err := st.UpsertManagedFile(ManagedFile{}); err == nil {
		t.Fatal("空 content_hash 应返回错误")
	}
}

func TestStudySessionZeroFileLifecycleAndMessages(t *testing.T) {
	st := openV2Store(t)

	sess, err := st.CreateStudySession(StudySession{Title: "无资料起手", Folder: "课程A"})
	if err != nil {
		t.Fatalf("CreateStudySession 失败: %v", err)
	}
	if sess.ID == "" || sess.LastPage != 1 || sess.HandoutJSON != "{}" || sess.ActiveFileID != "" || sess.CreatedAt.IsZero() || sess.UpdatedAt.IsZero() {
		t.Fatalf("零文件新会话默认值异常: %+v", sess)
	}

	f1, err := st.UpsertManagedFile(ManagedFile{ContentHash: "f1", OrigName: "a.pdf", StoredPath: "/a.pdf"})
	if err != nil {
		t.Fatalf("创建 f1 失败: %v", err)
	}
	f2, err := st.UpsertManagedFile(ManagedFile{ContentHash: "f2", OrigName: "b.pdf", StoredPath: "/b.pdf"})
	if err != nil {
		t.Fatalf("创建 f2 失败: %v", err)
	}

	// 中途挂接文件：active_file_id 为空时即使 secondary 也会成为当前文件。
	if err := st.AttachFileToSession(sess.ID, f1.ID, "secondary"); err != nil {
		t.Fatalf("Attach f1 失败: %v", err)
	}
	got, _ := st.GetStudySession(sess.ID)
	if got.ActiveFileID != f1.ID {
		t.Fatalf("active_file_id 为空时挂接应设为当前文件: got=%q", got.ActiveFileID)
	}
	// primary 总是切换当前文件。
	if err := st.AttachFileToSession(sess.ID, f2.ID, "primary"); err != nil {
		t.Fatalf("Attach f2 失败: %v", err)
	}
	got, _ = st.GetStudySession(sess.ID)
	if got.ActiveFileID != f2.ID {
		t.Fatalf("primary 挂接应切换 active_file_id: got=%q", got.ActiveFileID)
	}
	// 已有当前文件时挂接 secondary 不应抢焦点。
	if err := st.AttachFileToSession(sess.ID, f1.ID, "secondary"); err != nil {
		t.Fatalf("重挂 f1 失败: %v", err)
	}
	got, _ = st.GetStudySession(sess.ID)
	if got.ActiveFileID != f2.ID {
		t.Fatalf("secondary 挂接不应切换 active_file_id: got=%q", got.ActiveFileID)
	}
	files, err := st.ListSessionFiles(sess.ID)
	if err != nil || len(files) != 2 {
		t.Fatalf("ListSessionFiles 异常: len=%d err=%v", len(files), err)
	}

	if err := st.UpdateStudySessionPage(sess.ID, 7); err != nil {
		t.Fatalf("UpdateStudySessionPage 失败: %v", err)
	}
	got, _ = st.GetStudySession(sess.ID)
	if got.LastPage != 7 {
		t.Fatalf("last_page 未更新: %d", got.LastPage)
	}

	handout := DynamicHandout{
		Title: "梯度下降路线",
		Steps: []HandoutStep{
			{Title: "直觉", Status: "done", Summary: "沿坡向下"},
			{Title: "公式", Status: "current", Summary: "更新规则"},
		},
		Sections:  []HandoutSection{{Heading: "更新规则", Body: "θ ← θ - η∇f(θ)", Formula: `\theta_{t+1}=\theta_t-\eta\nabla f(\theta_t)`, SourceNote: "p.14"}},
		Widgets:   []HandoutWidget{{Kind: "param_slider", Title: "学习率", Data: map[string]any{"min": 0.001, "max": 1.0}}},
		Citations: []SessionCitation{{Page: 14, Label: "讲义", Snippet: "沿负梯度方向", URL: "https://example.com", Verified: true}},
	}
	if err := st.UpdateStudySessionHandout(sess.ID, handout); err != nil {
		t.Fatalf("UpdateStudySessionHandout 失败: %v", err)
	}
	got, _ = st.GetStudySession(sess.ID)
	var decoded DynamicHandout
	if err := json.Unmarshal([]byte(got.HandoutJSON), &decoded); err != nil {
		t.Fatalf("HandoutJSON 解析失败: %v", err)
	}
	if decoded.Title != handout.Title || len(decoded.Steps) != 2 || decoded.Steps[1].Status != "current" ||
		len(decoded.Sections) != 1 || len(decoded.Widgets) != 1 || len(decoded.Citations) != 1 || decoded.UpdatedAt == "" {
		t.Fatalf("动态讲义往返异常: %+v", decoded)
	}

	oldUpdated := got.UpdatedAt
	updated, err := st.UpdateStudySession(StudySession{
		ID:              sess.ID,
		Title:           "改名后的会话",
		Folder:          "课程B",
		ActiveFileID:    f2.ID,
		LastPage:        9,
		HandoutJSON:     got.HandoutJSON,
		Archived:        true,
		LegacySessionID: "legacy-1",
		CreatedAt:       sess.CreatedAt,
		UpdatedAt:       oldUpdated,
	})
	if err != nil {
		t.Fatalf("UpdateStudySession 失败: %v", err)
	}
	if updated.Title != "改名后的会话" || updated.Folder != "课程B" || updated.LastPage != 9 || !updated.Archived || updated.LegacySessionID != "legacy-1" {
		t.Fatalf("UpdateStudySession 字段异常: %+v", updated)
	}
	if !updated.CreatedAt.Equal(sess.CreatedAt) || !updated.UpdatedAt.After(oldUpdated) {
		t.Fatalf("更新时间异常: created=%v updated=%v old=%v", updated.CreatedAt, updated.UpdatedAt, oldUpdated)
	}
	if list, err := st.ListStudySessions(false); err != nil || len(list) != 0 {
		t.Fatalf("默认列表不应包含归档会话: %+v err=%v", list, err)
	}
	if list, err := st.ListStudySessions(true); err != nil || len(list) != 1 || list[0].ID != sess.ID {
		t.Fatalf("includeArchived 应包含归档会话: %+v err=%v", list, err)
	}

	// 刷新会话时间后再追加消息，验证 updated_at 被刷新。
	fixedOld := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	updated.UpdatedAt = fixedOld
	if _, err := st.UpdateStudySession(updated); err != nil {
		t.Fatalf("设置固定 updated_at 失败: %v", err)
	}
	msg1, err := st.AppendSessionMessage(SessionMessage{
		SessionID: sess.ID,
		Role:      "user",
		Content:   "请解释一下学习率",
		Attachments: []SessionMessageAttachment{{
			Kind: "quote", Page: 7, Label: "p.7", Text: "学习率控制步长", MIME: "text/plain",
		}},
		Citations:   []SessionCitation{{Page: 7, Label: "讲义", Snippet: "步长", URL: "https://example.com/p7", Verified: true}},
		WhisperNote: "旁注",
	})
	if err != nil || msg1.Seq != 1 || msg1.ID == "" || msg1.CreatedAt.IsZero() {
		t.Fatalf("AppendSessionMessage 首条异常: %+v err=%v", msg1, err)
	}
	afterMsg, _ := st.GetStudySession(sess.ID)
	if !afterMsg.UpdatedAt.After(fixedOld) {
		t.Fatalf("追加消息未刷新会话 updated_at: %v", afterMsg.UpdatedAt)
	}
	msg2, err := st.AppendSessionMessage(SessionMessage{
		SessionID: sess.ID,
		Seq:       99,
		Role:      "assistant",
		Content:   "学习率决定每步走多远",
	})
	if err != nil || msg2.Seq != 2 {
		t.Fatalf("AppendSessionMessage 应自动递增 seq: %+v err=%v", msg2, err)
	}
	if _, err := st.AppendSessionMessage(SessionMessage{SessionID: sess.ID, Role: "invalid", Content: "x"}); err == nil {
		t.Fatal("非法消息角色应返回错误")
	}
	msgs, err := st.ListSessionMessages(sess.ID)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("ListSessionMessages 异常: %+v err=%v", msgs, err)
	}
	if msgs[0].Seq != 1 || msgs[1].Seq != 2 || msgs[0].Content != "请解释一下学习率" || msgs[0].WhisperNote != "旁注" {
		t.Fatalf("消息顺序或内容异常: %+v", msgs)
	}
	if len(msgs[0].Attachments) != 1 || msgs[0].Attachments[0].Kind != "quote" || msgs[0].Attachments[0].Page != 7 ||
		len(msgs[0].Citations) != 1 || !msgs[0].Citations[0].Verified {
		t.Fatalf("消息附件/引用往返异常: %+v", msgs[0])
	}

	if err := st.AttachFileToSession("missing-session", f1.ID, "primary"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("挂接不存在会话应返回 ErrNoRows: %v", err)
	}
	if err := st.AttachFileToSession(sess.ID, "missing-file", "primary"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("挂接不存在文件应返回 ErrNoRows: %v", err)
	}
	if err := st.UpdateStudySessionPage("missing-session", 2); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("更新不存在会话页码应返回 ErrNoRows: %v", err)
	}

	if err := st.DeleteStudySession(sess.ID); err != nil {
		t.Fatalf("DeleteStudySession 失败: %v", err)
	}
	if _, err := st.GetStudySession(sess.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("删除后会话应不存在: %v", err)
	}
	if files, err := st.ListSessionFiles(sess.ID); err != nil || len(files) != 0 {
		t.Fatalf("删除后 session_files 应级联清理: %+v err=%v", files, err)
	}
	if msgs, err := st.ListSessionMessages(sess.ID); err != nil || len(msgs) != 0 {
		t.Fatalf("删除后 session_messages 应级联清理: %+v err=%v", msgs, err)
	}
	if _, err := st.GetManagedFile(f1.ID); err != nil {
		t.Fatalf("删除会话不应删除托管文件: %v", err)
	}
	if err := st.DeleteStudySession(sess.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("重复删除会话应返回 ErrNoRows: %v", err)
	}
}

func TestStudySessionOrderingByUpdatedAt(t *testing.T) {
	st := openV2Store(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	older, err := st.CreateStudySession(StudySession{
		Title: "older", CreatedAt: base, UpdatedAt: base,
	})
	if err != nil {
		t.Fatalf("Create older: %v", err)
	}
	newer, err := st.CreateStudySession(StudySession{
		Title: "newer", CreatedAt: base.Add(500 * time.Millisecond), UpdatedAt: base.Add(500 * time.Millisecond),
	})
	if err != nil {
		t.Fatalf("Create newer: %v", err)
	}
	list, err := st.ListStudySessions(false)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListStudySessions: %+v err=%v", list, err)
	}
	if list[0].ID != newer.ID || list[1].ID != older.ID {
		t.Fatalf("会话应按 updated_at DESC 排序: got=%s,%s", list[0].ID, list[1].ID)
	}
}

func TestConceptCardFTSChineseFallbackAndSoftDelete(t *testing.T) {
	st := openV2Store(t)

	c1, err := st.SaveConceptCard(ConceptCard{
		CanonicalName: "反向传播",
		Aliases:       []string{"Backpropagation", "BP算法"},
		Course:        "深度学习",
		CoreSummary:   "通过链式法则沿计算图反向求梯度",
		Boundaries:    []string{"需要可微计算图"},
		UserInsights:  []ConceptInsight{{Text: "梯度从输出层逐层传回", SessionID: "s1"}},
		Pitfalls:      []ConceptPitfall{{Description: "忘记累加共享参数梯度", SessionID: "s1"}},
		Sources:       []ConceptSourceRef{{SessionID: "s1", FileID: "f1", FileName: "dl.pdf", PageRange: "10-12", Note: "链式法则"}},
		EvidenceLevel: ConceptEvidenceLevel("invalid-level"),
	})
	if err != nil {
		t.Fatalf("SaveConceptCard c1 失败: %v", err)
	}
	if c1.EvidenceLevel != EvidenceTouched {
		t.Fatalf("非法 evidence_level 应回落 touched: %q", c1.EvidenceLevel)
	}
	if len(c1.Pitfalls) != 1 || c1.Pitfalls[0].ID == "" || c1.Pitfalls[0].CreatedAt == "" {
		t.Fatalf("坑点应自动补全 ID/CreatedAt: %+v", c1.Pitfalls)
	}

	c2, err := st.SaveConceptCard(ConceptCard{
		CanonicalName:  "梯度下降",
		Aliases:        []string{"Gradient Descent", "最速下降"},
		Course:         "机器学习",
		CoreSummary:    "沿负梯度方向更新参数",
		Pitfalls:       []ConceptPitfall{{Description: "学习率过大会震荡", Resolved: true, ResolvedAt: "2026-12-20"}},
		EvidenceLevel:  EvidenceVerifiedIndependent,
		LastVerifiedAt: "2026-12-30",
	})
	if err != nil {
		t.Fatalf("SaveConceptCard c2 失败: %v", err)
	}
	c3, err := st.SaveConceptCard(ConceptCard{
		CanonicalName: "卷积神经网络",
		Course:        "深度学习",
		CoreSummary:   "局部感受野与权值共享",
		Pitfalls:      []ConceptPitfall{{Description: "混淆感受野与卷积核尺寸"}},
	})
	if err != nil {
		t.Fatalf("SaveConceptCard c3 失败: %v", err)
	}

	// 英文 FTS5 与中文短词 LIKE 回退。
	searchCases := []struct {
		query  string
		course string
		wantID string
	}{
		{"Backpropagation", "", c1.ID},
		{"gradient", "", c2.ID},
		{"链式法则", "", c1.ID},
		{"学习率", "", c2.ID},
		{"震荡", "", c2.ID},
		{"局部感受野", "", c3.ID},
	}
	for _, tc := range searchCases {
		res, err := st.SearchConceptCards(tc.query, tc.course, 10)
		if err != nil || len(res) != 1 || res[0].ID != tc.wantID {
			t.Fatalf("SearchConceptCards(%q, %q) 异常: %+v err=%v", tc.query, tc.course, res, err)
		}
	}
	if res, err := st.SearchConceptCards("梯度", "机器学习", 10); err != nil || len(res) != 1 || res[0].ID != c2.ID {
		t.Fatalf("课程过滤检索异常: %+v err=%v", res, err)
	}
	if res, err := st.SearchConceptCards("梯度", "深度学习", 10); err != nil || len(res) != 1 || res[0].ID != c1.ID {
		t.Fatalf("课程过滤检索 2 异常: %+v err=%v", res, err)
	}
	if res, err := st.SearchConceptCards(`"SYN" OR`, "", 10); err != nil {
		t.Fatalf("特殊字符搜索不应报错: %+v err=%v", res, err)
	}
	if res, err := st.SearchConceptCards("梯度", "", 1); err != nil || len(res) != 1 {
		t.Fatalf("SearchConceptCards limit 未生效: %+v err=%v", res, err)
	}
	if res, err := st.SearchConceptCards("完全不存在的词", "", 10); err != nil || len(res) != 0 {
		t.Fatalf("不存在查询应返回空: %+v err=%v", res, err)
	}

	// ListConceptCards 组合过滤。
	all, err := st.ListConceptCards(ConceptCardFilter{})
	if err != nil || len(all) != 3 {
		t.Fatalf("ListConceptCards 全量异常: len=%d err=%v", len(all), err)
	}
	if list, err := st.ListConceptCards(ConceptCardFilter{Course: "深度学习"}); err != nil || len(list) != 2 {
		t.Fatalf("ListConceptCards 课程过滤异常: len=%d err=%v", len(list), err)
	}
	if list, err := st.ListConceptCards(ConceptCardFilter{OnlyNeedsReview: true}); err != nil || len(list) != 2 {
		t.Fatalf("待巩固过滤异常: %+v err=%v", list, err)
	}
	if list, err := st.ListConceptCards(ConceptCardFilter{OnlyVerified: true}); err != nil || len(list) != 1 || list[0].ID != c2.ID {
		t.Fatalf("已过关过滤异常: %+v err=%v", list, err)
	}
	if list, err := st.ListConceptCards(ConceptCardFilter{Query: "链式法则"}); err != nil || len(list) != 1 || list[0].ID != c1.ID {
		t.Fatalf("ListConceptCards Query 异常: %+v err=%v", list, err)
	}
	if list, err := st.ListConceptCards(ConceptCardFilter{Limit: 1}); err != nil || len(list) != 1 {
		t.Fatalf("ListConceptCards Limit 异常: len=%d err=%v", len(list), err)
	}

	// 规范名/别名大小写不敏感精确匹配。
	if got, ok, err := st.FindConceptCardByNameOrAlias("backpropagation", ""); err != nil || !ok || got.ID != c1.ID {
		t.Fatalf("别名大小写不敏感匹配失败: %+v ok=%v err=%v", got, ok, err)
	}
	if got, ok, err := st.FindConceptCardByNameOrAlias("最速下降", "机器学习"); err != nil || !ok || got.ID != c2.ID {
		t.Fatalf("课程内别名匹配失败: %+v ok=%v err=%v", got, ok, err)
	}
	if _, ok, err := st.FindConceptCardByNameOrAlias("最速下降", "深度学习"); err != nil || ok {
		t.Fatalf("课程不匹配不应命中: ok=%v err=%v", ok, err)
	}
	if _, ok, err := st.FindConceptCardByNameOrAlias("不存在", ""); err != nil || ok {
		t.Fatalf("未命中异常: ok=%v err=%v", ok, err)
	}

	// 关联双链。
	if err := st.SetConceptCardLinks(c1.ID, []ConceptLink{
		{ToCardID: c2.ID, RelationType: RelationPrerequisite},
		{ToCardID: c3.ID, RelationType: RelationContrast},
		{ToCardID: c3.ID, RelationType: RelationContrast},
	}); err != nil {
		t.Fatalf("SetConceptCardLinks 失败: %v", err)
	}
	links, err := st.ListConceptLinks(c1.ID)
	if err != nil || len(links) != 2 {
		t.Fatalf("ListConceptLinks 出点异常: %+v err=%v", links, err)
	}
	if back, err := st.ListConceptLinks(c2.ID); err != nil || len(back) != 1 || back[0].FromCardID != c1.ID {
		t.Fatalf("ListConceptLinks 入点异常: %+v err=%v", back, err)
	}
	if err := st.UpsertConceptLink(ConceptLink{FromCardID: c1.ID, ToCardID: c2.ID, RelationType: RelationPrerequisite}); err != nil {
		t.Fatalf("UpsertConceptLink 幂等写入失败: %v", err)
	}
	if err := st.SetConceptCardLinks(c1.ID, []ConceptLink{{ToCardID: c2.ID, RelationType: RelationRelated}}); err != nil {
		t.Fatalf("SetConceptCardLinks 替换失败: %v", err)
	}
	if links, _ := st.ListConceptLinks(c1.ID); len(links) != 1 || links[0].RelationType != RelationRelated {
		t.Fatalf("SetConceptCardLinks 未替换旧关联: %+v", links)
	}
	if err := st.UpsertConceptLink(ConceptLink{FromCardID: c1.ID, ToCardID: "missing", RelationType: RelationRelated}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("关联不存在卡片应返回 ErrNoRows: %v", err)
	}

	// 保存原始对话，随后软删概念卡并验证消息一字未改。
	rawSession, err := st.CreateStudySession(StudySession{Title: "原始会话"})
	if err != nil {
		t.Fatalf("CreateStudySession: %v", err)
	}
	if _, err := st.AppendSessionMessage(SessionMessage{
		SessionID: rawSession.ID,
		Role:      "user",
		Content:   "这是绝对不能改写的原始对话",
		Attachments: []SessionMessageAttachment{{
			Kind: "image_crop", Page: 3, Label: "图3", Text: "截图说明", ImageB64: "iVBORw0KGgo=", MIME: "image/png",
		}},
		Citations: []SessionCitation{{Page: 3, Label: "原讲义", Snippet: "原文片段", URL: "https://example.com/raw", Verified: true}},
	}); err != nil {
		t.Fatalf("AppendSessionMessage: %v", err)
	}
	beforeMsgs, err := st.ListSessionMessages(rawSession.ID)
	if err != nil || len(beforeMsgs) != 1 {
		t.Fatalf("读取原始消息失败: %+v err=%v", beforeMsgs, err)
	}
	beforeJSON, _ := json.Marshal(beforeMsgs)

	if err := st.SoftDeleteConceptCard(c1.ID); err != nil {
		t.Fatalf("SoftDeleteConceptCard 失败: %v", err)
	}
	var ftsCount int
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM concept_fts WHERE card_id = ?`, c1.ID).Scan(&ftsCount); err != nil || ftsCount != 0 {
		t.Fatalf("软删后 FTS 行应清空: count=%d err=%v", ftsCount, err)
	}
	if res, err := st.SearchConceptCards("Backpropagation", "", 10); err != nil || len(res) != 0 {
		t.Fatalf("软删后不应被 FTS 检索: %+v err=%v", res, err)
	}
	if res, err := st.SearchConceptCards("链式法则", "", 10); err != nil || len(res) != 0 {
		t.Fatalf("软删后不应被 LIKE 检索: %+v err=%v", res, err)
	}
	if _, ok, err := st.FindConceptCardByNameOrAlias("反向传播", ""); err != nil || ok {
		t.Fatalf("软删后不应参与归并查重: ok=%v err=%v", ok, err)
	}
	if list, err := st.ListConceptCards(ConceptCardFilter{}); err != nil || len(list) != 2 {
		t.Fatalf("默认列表应过滤软删卡: len=%d err=%v", len(list), err)
	}
	if list, err := st.ListConceptCards(ConceptCardFilter{IncludeDeleted: true}); err != nil || len(list) != 3 {
		t.Fatalf("IncludeDeleted 应包含软删卡: len=%d err=%v", len(list), err)
	}
	deletedCard, err := st.GetConceptCard(c1.ID)
	if err != nil || !deletedCard.Deleted {
		t.Fatalf("软删后 GetConceptCard 应返回 Deleted=true: %+v err=%v", deletedCard, err)
	}

	afterMsgs, err := st.ListSessionMessages(rawSession.ID)
	if err != nil || len(afterMsgs) != 1 {
		t.Fatalf("软删概念卡影响了原始消息: %+v err=%v", afterMsgs, err)
	}
	afterJSON, _ := json.Marshal(afterMsgs)
	if string(beforeJSON) != string(afterJSON) {
		t.Fatalf("软删概念卡篡改了 session_messages:\nbefore=%s\nafter=%s", beforeJSON, afterJSON)
	}
	if err := st.SoftDeleteConceptCard("missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("软删不存在卡应返回 ErrNoRows: %v", err)
	}
}

func TestConceptCardMergeDedupAndMonotonicEvidence(t *testing.T) {
	st := openV2Store(t)

	s1, err := st.CreateStudySession(StudySession{Title: "会话一"})
	if err != nil {
		t.Fatalf("CreateStudySession s1: %v", err)
	}
	s2, err := st.CreateStudySession(StudySession{Title: "会话二"})
	if err != nil {
		t.Fatalf("CreateStudySession s2: %v", err)
	}
	if _, err := st.AppendSessionMessage(SessionMessage{SessionID: s1.ID, Role: "user", Content: "原始对话一"}); err != nil {
		t.Fatalf("Append s1: %v", err)
	}
	if _, err := st.AppendSessionMessage(SessionMessage{SessionID: s2.ID, Role: "assistant", Content: "原始对话二"}); err != nil {
		t.Fatalf("Append s2: %v", err)
	}

	existing, err := st.SaveConceptCard(ConceptCard{
		CanonicalName: "梯度下降",
		Aliases:       []string{"GD", "最速下降"},
		Course:        "机器学习",
		CoreSummary:   "沿梯度反方向更新参数",
		Boundaries:    []string{"目标函数可微", "学习率合适"},
		UserInsights:  []ConceptInsight{{Text: "学习率太大会震荡", SessionID: s1.ID, RecordedAt: "2026-12-20"}},
		Pitfalls:      []ConceptPitfall{{ID: "p1", Description: "把梯度方向记反", Resolved: false, SessionID: s1.ID}},
		Sources:       []ConceptSourceRef{{SessionID: s1.ID, FileID: "f1", FileName: "ml.pdf", PageRange: "14-16", Note: "定义"}},
		EvidenceLevel: EvidenceTouched,
	})
	if err != nil {
		t.Fatalf("SaveConceptCard existing: %v", err)
	}

	incoming := ConceptCard{
		CanonicalName: "梯度下降",
		Aliases:       []string{"gd", "Gradient Descent", "最速下降"},
		Course:        "机器学习",
		CoreSummary:   "沿负梯度方向迭代更新参数，学习率决定步长，过大会震荡、过小会收敛缓慢",
		Boundaries:    []string{"目标函数可微", "学习率合适", "需迭代求解"},
		UserInsights: []ConceptInsight{
			{Text: "学习率太大会震荡", SessionID: s1.ID, RecordedAt: "2026-12-21"},
			{Text: "每次走一小步直到收敛", SessionID: s2.ID, RecordedAt: "2026-12-22"},
		},
		Pitfalls: []ConceptPitfall{
			{ID: "p1", Description: "把梯度方向记反", Resolved: true, ResolvedAt: "2026-12-29", SessionID: s2.ID},
			{Description: "忽略特征缩放", SessionID: s2.ID},
		},
		Sources: []ConceptSourceRef{
			{SessionID: s1.ID, FileID: "f1", FileName: "ml.pdf", PageRange: "14-16", Note: "定义"},
			{SessionID: s2.ID, FileID: "f2", FileName: "notes.md", PageRange: "3", URL: "https://example.com/gd", Note: "补充"},
		},
		EvidenceLevel:  EvidenceParaphrased,
		LastVerifiedAt: "2026-12-29",
	}
	merged, err := st.MergeConceptCard(existing.ID, incoming)
	if err != nil {
		t.Fatalf("MergeConceptCard 失败: %v", err)
	}
	if merged.ID != existing.ID {
		t.Fatalf("归并应保留已有卡 ID: got=%s want=%s", merged.ID, existing.ID)
	}
	if len(merged.Aliases) != 3 || len(merged.Boundaries) != 3 {
		t.Fatalf("aliases/boundaries 去重归并异常: aliases=%v boundaries=%v", merged.Aliases, merged.Boundaries)
	}
	if len(merged.UserInsights) != 2 || len(merged.Pitfalls) != 2 || len(merged.Sources) != 2 {
		t.Fatalf("insights/pitfalls/sources 归并异常: insights=%+v pitfalls=%+v sources=%+v", merged.UserInsights, merged.Pitfalls, merged.Sources)
	}
	if merged.CoreSummary != incoming.CoreSummary {
		t.Fatalf("应保留更完整的 core_summary: %q", merged.CoreSummary)
	}
	if merged.EvidenceLevel != EvidenceParaphrased || merged.LastVerifiedAt != "2026-12-29" {
		t.Fatalf("证据等级/验证时间异常: level=%q verified=%q", merged.EvidenceLevel, merged.LastVerifiedAt)
	}
	if merged.MergedSessionCount() != 2 || !merged.HasActivePitfall() {
		t.Fatalf("便捷方法异常: sessions=%d activePitfall=%v", merged.MergedSessionCount(), merged.HasActivePitfall())
	}
	if merged.Pitfalls[0].ID != "p1" || !merged.Pitfalls[0].Resolved || merged.Pitfalls[0].ResolvedAt != "2026-12-29" {
		t.Fatalf("同 ID 坑点归并异常: %+v", merged.Pitfalls[0])
	}
	if merged.Pitfalls[1].ID == "" || merged.Pitfalls[1].CreatedAt == "" || merged.Pitfalls[1].Resolved {
		t.Fatalf("新坑点应补全元数据且保持未解决: %+v", merged.Pitfalls[1])
	}
	if cards, err := st.ListConceptCards(ConceptCardFilter{}); err != nil || len(cards) != 1 {
		t.Fatalf("跨会话归并后不应产生重复卡: %+v err=%v", cards, err)
	}
	if res, err := st.SearchConceptCards("特征缩放", "", 10); err != nil || len(res) != 1 || res[0].ID != existing.ID {
		t.Fatalf("归并后 FTS 未刷新: %+v err=%v", res, err)
	}

	// 低等级 incoming 不得降级。
	merged, err = st.MergeConceptCard(existing.ID, ConceptCard{
		CanonicalName: "梯度下降",
		EvidenceLevel: EvidenceTouched,
	})
	if err != nil {
		t.Fatalf("低等级 MergeConceptCard 失败: %v", err)
	}
	if merged.EvidenceLevel != EvidenceParaphrased || len(merged.Aliases) != 3 || len(merged.Sources) != 2 {
		t.Fatalf("低等级归并破坏了已有数据: %+v", merged)
	}

	// 证据升级、追加坑点并解决旧坑点。
	newPitfall := &ConceptPitfall{Description: "把学习率符号弄反", SessionID: s2.ID}
	upgraded, err := st.UpdateConceptEvidence(existing.ID, EvidenceVerifiedIndependent, "2026-12-30", newPitfall, "p1")
	if err != nil {
		t.Fatalf("UpdateConceptEvidence 升级失败: %v", err)
	}
	if upgraded.EvidenceLevel != EvidenceVerifiedIndependent || upgraded.LastVerifiedAt != "2026-12-30" {
		t.Fatalf("证据升级结果异常: %+v", upgraded)
	}
	if len(upgraded.Pitfalls) != 3 || upgraded.Pitfalls[2].ID == "" || upgraded.Pitfalls[2].Resolved {
		t.Fatalf("追加坑点异常: %+v", upgraded.Pitfalls)
	}
	newPitfallID := upgraded.Pitfalls[2].ID
	if !upgraded.Pitfalls[0].Resolved || upgraded.Pitfalls[0].ResolvedAt != "2026-12-29" {
		t.Fatalf("解决旧坑点不应丢失原解决时间: %+v", upgraded.Pitfalls[0])
	}

	// 尝试降级到 paraphrased 并解决新坑点：证据等级仍保持最高档。
	resolved, err := st.UpdateConceptEvidence(existing.ID, EvidenceParaphrased, "2026-12-31", nil, newPitfallID)
	if err != nil {
		t.Fatalf("UpdateConceptEvidence 解决坑点失败: %v", err)
	}
	if resolved.EvidenceLevel != EvidenceVerifiedIndependent || resolved.LastVerifiedAt != "2026-12-30" {
		t.Fatalf("证据等级不应回退或覆盖验证时间: level=%q verified=%q", resolved.EvidenceLevel, resolved.LastVerifiedAt)
	}
	if resolved.Pitfalls[2].ResolvedAt != "2026-12-31" {
		t.Fatalf("坑点解决时间应为 verifiedAt: %q", resolved.Pitfalls[2].ResolvedAt)
	}
	if !resolved.HasActivePitfall() {
		t.Fatalf("仍存在未解决坑点时应保持待巩固: %+v", resolved.Pitfalls)
	}
	resolved, err = st.UpdateConceptEvidence(existing.ID, EvidenceVerifiedIndependent, "", nil, resolved.Pitfalls[1].ID)
	if err != nil {
		t.Fatalf("解决剩余坑点失败: %v", err)
	}
	if resolved.HasActivePitfall() {
		t.Fatalf("所有坑点解决后 HasActivePitfall 应为 false: %+v", resolved.Pitfalls)
	}
	if list, err := st.ListConceptCards(ConceptCardFilter{OnlyNeedsReview: true}); err != nil || len(list) != 0 {
		t.Fatalf("坑点全部解决后不应再进入待巩固: %+v err=%v", list, err)
	}
	if list, err := st.ListConceptCards(ConceptCardFilter{OnlyVerified: true}); err != nil || len(list) != 1 {
		t.Fatalf("已过关过滤应命中升级卡: %+v err=%v", list, err)
	}
	if _, err := st.UpdateConceptEvidence(existing.ID, EvidenceTouched, "", nil, "missing-pitfall"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("解决不存在坑点应返回 ErrNoRows: %v", err)
	}
	if _, err := st.MergeConceptCard("missing-card", incoming); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("归并不存在卡应返回 ErrNoRows: %v", err)
	}

	// 原始消息必须保持原样。
	m1, _ := st.ListSessionMessages(s1.ID)
	m2, _ := st.ListSessionMessages(s2.ID)
	if len(m1) != 1 || m1[0].Content != "原始对话一" || len(m2) != 1 || m2[0].Content != "原始对话二" {
		t.Fatalf("概念归并影响了原始对话: m1=%+v m2=%+v", m1, m2)
	}
}

func TestConceptCardEmptySlicesAndFTSRemoveOnUpdate(t *testing.T) {
	st := openV2Store(t)
	card, err := st.SaveConceptCard(ConceptCard{CanonicalName: "状态机", Course: "编译原理", CoreSummary: "可判定性"})
	if err != nil {
		t.Fatalf("SaveConceptCard: %v", err)
	}
	var aliasesJSON, boundariesJSON, insightsJSON, pitfallsJSON, sourcesJSON string
	if err := st.db.QueryRow(`SELECT aliases_json, boundaries_json, user_insights_json, pitfalls_json, sources_json FROM concept_cards WHERE id = ?`, card.ID).
		Scan(&aliasesJSON, &boundariesJSON, &insightsJSON, &pitfallsJSON, &sourcesJSON); err != nil {
		t.Fatalf("查询 JSON 列失败: %v", err)
	}
	for name, raw := range map[string]string{
		"aliases": aliasesJSON, "boundaries": boundariesJSON, "insights": insightsJSON,
		"pitfalls": pitfallsJSON, "sources": sourcesJSON,
	} {
		if strings.TrimSpace(raw) != "[]" {
			t.Errorf("%s 空切片应存为 []，got=%q", name, raw)
		}
	}
	card.CoreSummary = "确定有限自动机 DFA"
	if _, err := st.SaveConceptCard(card); err != nil {
		t.Fatalf("更新概念卡失败: %v", err)
	}
	if res, err := st.SearchConceptCards("可判定性", "", 10); err != nil || len(res) != 0 {
		t.Fatalf("更新后旧 FTS 内容应失效: %+v err=%v", res, err)
	}
	if res, err := st.SearchConceptCards("DFA", "", 10); err != nil || len(res) != 1 || res[0].ID != card.ID {
		t.Fatalf("更新后新 FTS 内容应命中: %+v err=%v", res, err)
	}
}

func TestSchemaV5UpgradesV4StoreWithoutDataLoss(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-v4.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("打开 v4 旧库失败: %v", err)
	}
	raw.SetMaxOpenConns(1)
	if _, err := raw.Exec(`PRAGMA foreign_keys = ON;`); err != nil {
		t.Fatalf("启用外键失败: %v", err)
	}
	if _, err := raw.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL);`); err != nil {
		t.Fatalf("创建迁移表失败: %v", err)
	}
	legacy := &Store{db: raw}
	for _, migration := range []struct {
		version int
		apply   func(*sql.Tx) error
	}{
		{1, migrateV1}, {2, migrateV2}, {3, migrateV3}, {4, migrateV4},
	} {
		if err := legacy.applyMigration(migration.version, migration.apply); err != nil {
			t.Fatalf("构造 v%d 老库失败: %v", migration.version, err)
		}
	}
	now := formatTime(time.Now().UTC())
	if _, err := raw.Exec(`INSERT INTO study_sessions (id, title, folder, active_file_id, last_page, handout_json, archived, legacy_session_id, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, "old-v4-session", "旧版会话", "旧文件夹", "", 3, `{"title":"旧讲义"}`, 0, "", now, now); err != nil {
		raw.Close()
		t.Fatalf("写入 v4 会话失败: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("关闭 v4 旧库失败: %v", err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open 升级 v4 老库失败: %v", err)
	}
	defer st.Close()

	var versions, maxVersion int
	if err := st.db.QueryRow(`SELECT COUNT(1), COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&versions, &maxVersion); err != nil {
		t.Fatalf("查询迁移版本失败: %v", err)
	}
	if versions != 5 || maxVersion != 5 {
		t.Fatalf("应记录 v1-v5 迁移，got versions=%d max=%d", versions, maxVersion)
	}
	for _, column := range []string{"rolling_summary", "summarized_until_seq"} {
		var count int
		if err := st.db.QueryRow(`SELECT COUNT(1) FROM pragma_table_info('study_sessions') WHERE name=?`, column).Scan(&count); err != nil || count != 1 {
			t.Fatalf("study_sessions 缺少 v5 列 %s: count=%d err=%v", column, count, err)
		}
	}
	var profileTable int
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name='learner_profile'`).Scan(&profileTable); err != nil || profileTable != 1 {
		t.Fatalf("缺少 learner_profile 表: count=%d err=%v", profileTable, err)
	}
	sess, err := st.GetStudySession("old-v4-session")
	if err != nil {
		t.Fatalf("读取升级后的 v4 会话失败: %v", err)
	}
	if sess.Title != "旧版会话" || sess.Folder != "旧文件夹" || sess.LastPage != 3 || sess.HandoutJSON != `{"title":"旧讲义"}` {
		t.Fatalf("v4 会话数据丢失: %+v", sess)
	}
	if sess.RollingSummary != "" || sess.SummarizedUntilSeq != 0 {
		t.Fatalf("v5 新列默认值异常: %+v", sess)
	}
}

func TestStudySessionSummaryWatermarkAndProfilePersistence(t *testing.T) {
	st := openV2Store(t)
	sess, err := st.CreateStudySession(StudySession{Title: "摘要测试", HandoutJSON: `{"title":"路线"}`})
	if err != nil {
		t.Fatalf("CreateStudySession: %v", err)
	}
	if err := st.UpdateStudySessionPage(sess.ID, 6); err != nil {
		t.Fatalf("UpdateStudySessionPage: %v", err)
	}
	msg, err := st.AppendSessionMessage(SessionMessage{SessionID: sess.ID, Role: "user", Content: "原始消息不能变"})
	if err != nil {
		t.Fatalf("AppendSessionMessage: %v", err)
	}
	beforeMsgs, err := st.ListSessionMessages(sess.ID)
	if err != nil || len(beforeMsgs) != 1 {
		t.Fatalf("ListSessionMessages: %+v err=%v", beforeMsgs, err)
	}
	beforeJSON, _ := json.Marshal(beforeMsgs)

	if err := st.UpdateStudySessionSummary(sess.ID, "第一版前情备忘", 10); err != nil {
		t.Fatalf("UpdateStudySessionSummary: %v", err)
	}
	got, err := st.GetStudySession(sess.ID)
	if err != nil {
		t.Fatalf("GetStudySession: %v", err)
	}
	if got.RollingSummary != "第一版前情备忘" || got.SummarizedUntilSeq != 10 {
		t.Fatalf("摘要写入异常: %+v", got)
	}
	if got.LastPage != 6 || got.HandoutJSON != `{"title":"路线"}` {
		t.Fatalf("摘要更新不应碰页码或讲义: %+v", got)
	}

	if err := st.UpdateStudySessionSummary(sess.ID, "旧任务倒退", 5); err != nil {
		t.Fatalf("旧水位更新不应报错: %v", err)
	}
	got, _ = st.GetStudySession(sess.ID)
	if got.RollingSummary != "第一版前情备忘" || got.SummarizedUntilSeq != 10 {
		t.Fatalf("旧水位不应倒退覆盖: %+v", got)
	}
	if err := st.UpdateStudySessionSummary(sess.ID, "第二版前情备忘", 12); err != nil {
		t.Fatalf("推进摘要水位失败: %v", err)
	}

	updated, err := st.UpdateStudySession(StudySession{ID: sess.ID, Title: "只改标题"})
	if err != nil {
		t.Fatalf("UpdateStudySession: %v", err)
	}
	if updated.RollingSummary != "第二版前情备忘" || updated.SummarizedUntilSeq != 12 {
		t.Fatalf("UpdateStudySession 误清已有摘要: %+v", updated)
	}
	updated, err = st.UpdateStudySession(StudySession{
		ID: sess.ID, Title: "显式摘要", RollingSummary: "第三版前情备忘", SummarizedUntilSeq: 15,
	})
	if err != nil || updated.RollingSummary != "第三版前情备忘" || updated.SummarizedUntilSeq != 15 {
		t.Fatalf("显式摘要未生效: %+v err=%v", updated, err)
	}

	afterMsgs, err := st.ListSessionMessages(sess.ID)
	if err != nil || len(afterMsgs) != 1 || afterMsgs[0].ID != msg.ID {
		t.Fatalf("摘要更新影响了原始消息: %+v err=%v", afterMsgs, err)
	}
	afterJSON, _ := json.Marshal(afterMsgs)
	if string(beforeJSON) != string(afterJSON) {
		t.Fatalf("摘要更新篡改 session_messages:\nbefore=%s\nafter=%s", beforeJSON, afterJSON)
	}

	profile, err := st.GetLearnerProfile()
	if err != nil || profile.Content != "" || !profile.UpdatedAt.IsZero() {
		t.Fatalf("未保存时应返回零值: %+v err=%v", profile, err)
	}
	saved, err := st.SaveLearnerProfile("  喜欢先听生活比喻  ")
	if err != nil || saved.Content != "喜欢先听生活比喻" || saved.UpdatedAt.IsZero() {
		t.Fatalf("SaveLearnerProfile 首次保存异常: %+v err=%v", saved, err)
	}
	loaded, err := st.GetLearnerProfile()
	if err != nil || loaded.Content != "喜欢先听生活比喻" || !loaded.UpdatedAt.Equal(saved.UpdatedAt) {
		t.Fatalf("GetLearnerProfile 读取异常: %+v err=%v", loaded, err)
	}
	updatedProfile, err := st.SaveLearnerProfile("平时写 Java，准备后端面试")
	if err != nil || updatedProfile.Content != "平时写 Java，准备后端面试" {
		t.Fatalf("SaveLearnerProfile 更新异常: %+v err=%v", updatedProfile, err)
	}
	loaded, err = st.GetLearnerProfile()
	if err != nil || loaded.Content != "平时写 Java，准备后端面试" {
		t.Fatalf("GetLearnerProfile 更新后异常: %+v err=%v", loaded, err)
	}
}

func TestSearchConceptCardsChineseParaphraseBigramRecall(t *testing.T) {
	st := openV2Store(t)
	card, err := st.SaveConceptCard(ConceptCard{
		CanonicalName: "特征值分解",
		Aliases:       []string{"Eigen decomposition", "EVD"},
		Course:        "线性代数",
		CoreSummary:   "矩阵可对角化时，特征向量方向在变换后保持不变，特征值表示缩放倍数。",
		UserInsights:  []ConceptInsight{{Text: "把特征向量想成变换后方向不偏的轴", SessionID: "s1"}},
		Pitfalls:      []ConceptPitfall{{Description: "把特征值分解与奇异值分解混淆", SessionID: "s1"}},
	})
	if err != nil {
		t.Fatalf("SaveConceptCard: %v", err)
	}
	res, err := st.SearchConceptCards("矩阵特征向量方向为什么不变", "", 10)
	if err != nil || len(res) == 0 || res[0].ID != card.ID {
		t.Fatalf("中文换说法未召回已有概念卡: %+v err=%v", res, err)
	}
	if res, err := st.SearchConceptCards("矩阵特征向量方向为什么不变", "其他课程", 10); err != nil || len(res) != 0 {
		t.Fatalf("课程过滤应排除不相关课程: %+v err=%v", res, err)
	}
	if res, err := st.SearchConceptCards("今天晚饭吃什么", "", 10); err != nil || len(res) != 0 {
		t.Fatalf("不相关查询应返回空: %+v err=%v", res, err)
	}
}
