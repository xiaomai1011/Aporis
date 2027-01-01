package memory

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func newTutorBase(t *testing.T) (*Store, Source, KnowledgePoint, Session) {
	t.Helper()
	st := openTestStore(t)
	src, err := st.SaveSource(Source{Title: "私人老师讲义", SourceType: "markdown", ContentHash: "v1", Subject: "算法"})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	kp, err := st.SaveKnowledgePoint(KnowledgePoint{
		SourceID: src.ID, Subject: src.Subject, Title: "KNN 投票范围", Summary: "只统计前 K 个邻居", Enabled: true,
	})
	if err != nil {
		t.Fatalf("SaveKnowledgePoint: %v", err)
	}
	sess, err := st.CreateSession(Session{Subject: src.Subject, SourceID: src.ID, Title: "KNN 学习会话"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return st, src, kp, sess
}

func mustSaveTarget(t *testing.T, st *Store, target LearningTarget) LearningTarget {
	t.Helper()
	saved, err := st.SaveLearningTarget(target)
	if err != nil {
		t.Fatalf("SaveLearningTarget: %v", err)
	}
	return saved
}

func mustSaveItem(t *testing.T, st *Store, item ActivityItem) ActivityItem {
	t.Helper()
	saved, err := st.SaveActivityItem(item)
	if err != nil {
		t.Fatalf("SaveActivityItem: %v", err)
	}
	return saved
}

func mustCreateAttempt(t *testing.T, st *Store, attempt Attempt) Attempt {
	t.Helper()
	saved, _, err := st.CreateOrGetAttemptIdempotent(attempt)
	if err != nil {
		t.Fatalf("CreateOrGetAttemptIdempotent: %v", err)
	}
	return saved
}

func TestLegacyV1MigrationToV3PreservesDataWithoutFabricatedEvidence(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-v1.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	legacySchema := []string{
		`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL);`,
		`CREATE TABLE sources (id TEXT PRIMARY KEY, title TEXT NOT NULL DEFAULT '', source_type TEXT NOT NULL DEFAULT '', origin_path TEXT NOT NULL DEFAULT '', content_hash TEXT NOT NULL DEFAULT '', subject TEXT NOT NULL DEFAULT '', revision INTEGER NOT NULL DEFAULT 1, metadata_json TEXT NOT NULL DEFAULT '{}', created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`,
		`CREATE TABLE chunks (id TEXT PRIMARY KEY, source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE, seq INTEGER NOT NULL DEFAULT 0, heading TEXT NOT NULL DEFAULT '', page_no INTEGER NOT NULL DEFAULT 0, start_line INTEGER NOT NULL DEFAULT 0, end_line INTEGER NOT NULL DEFAULT 0, content TEXT NOT NULL DEFAULT '', byte_len INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL);`,
		`CREATE TABLE knowledge_points (id TEXT PRIMARY KEY, source_id TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE, chunk_id TEXT NOT NULL DEFAULT '', subject TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '', summary TEXT NOT NULL DEFAULT '', source_locator TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'untested', manual_override INTEGER NOT NULL DEFAULT 0, manual_reason TEXT NOT NULL DEFAULT '', enabled INTEGER NOT NULL DEFAULT 1, revision INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`,
		`CREATE TABLE rubric_items (id TEXT PRIMARY KEY, kp_id TEXT NOT NULL REFERENCES knowledge_points(id) ON DELETE CASCADE, seq INTEGER NOT NULL DEFAULT 0, criterion TEXT NOT NULL DEFAULT '', weight REAL NOT NULL DEFAULT 0, must_hit INTEGER NOT NULL DEFAULT 0);`,
		`CREATE TABLE sessions (id TEXT PRIMARY KEY, mode TEXT NOT NULL DEFAULT 'study', subject TEXT NOT NULL DEFAULT '', source_id TEXT NOT NULL DEFAULT '', target_kp_id TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'active', weakness_doc_path TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`,
		`CREATE TABLE weaknesses (id TEXT PRIMARY KEY, kp_id TEXT NOT NULL REFERENCES knowledge_points(id) ON DELETE CASCADE, session_id TEXT NOT NULL DEFAULT '', source_id TEXT NOT NULL DEFAULT '', subject TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '', hint_level_used INTEGER NOT NULL DEFAULT 0, gave_up INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'active', resolved_session_id TEXT NOT NULL DEFAULT '', notes TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL, resolved_at TEXT NOT NULL DEFAULT '');`,
		`CREATE TABLE quickref_cards (id TEXT PRIMARY KEY, kp_id TEXT NOT NULL DEFAULT '', source_id TEXT NOT NULL DEFAULT '', subject TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '', summary TEXT NOT NULL DEFAULT '', pitfalls TEXT NOT NULL DEFAULT '', comparisons TEXT NOT NULL DEFAULT '', citations_json TEXT NOT NULL DEFAULT '[]', revision INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`,
		`CREATE VIRTUAL TABLE quickref_fts USING fts5(card_id UNINDEXED, subject, title, summary, pitfalls, comparisons, tokenize='unicode61');`,
		`CREATE TABLE events (id TEXT PRIMARY KEY, session_id TEXT NOT NULL DEFAULT '', kp_id TEXT NOT NULL DEFAULT '', event_type TEXT NOT NULL DEFAULT '', payload_json TEXT NOT NULL DEFAULT '{}', created_at TEXT NOT NULL);`,
	}
	for _, stmt := range legacySchema {
		if _, err := raw.Exec(stmt); err != nil {
			raw.Close()
			t.Fatalf("创建 v1 schema 失败: %v", err)
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	statements := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO schema_migrations (version, applied_at) VALUES (1, ?)`, []any{now}},
		{`INSERT INTO sources (id, title, source_type, content_hash, subject, revision, metadata_json, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
			[]any{"legacy-src", "旧讲义", "markdown", "old-hash", "操作系统", 1, "{}", now, now}},
		{`INSERT INTO knowledge_points (id, source_id, subject, title, summary, status, enabled, revision, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)`,
			[]any{"legacy-kp", "legacy-src", "操作系统", "死锁", "四个必要条件", "weakness", 1, 1, now, now}},
		{`INSERT INTO sessions (id, mode, subject, source_id, target_kp_id, title, status, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
			[]any{"legacy-sess", "study", "操作系统", "legacy-src", "legacy-kp", "旧会话", "active", now, now}},
		{`INSERT INTO weaknesses (id, kp_id, session_id, source_id, subject, title, reason, hint_level_used, gave_up, status, notes, created_at, updated_at, resolved_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			[]any{"legacy-w", "legacy-kp", "legacy-sess", "legacy-src", "操作系统", "死锁条件", "漏答循环等待", 2, 0, "active", "旧备注", now, now, ""}},
		{`INSERT INTO events (id, session_id, kp_id, event_type, payload_json, created_at) VALUES (?,?,?,?,?,?)`,
			[]any{"legacy-ev", "legacy-sess", "legacy-kp", "legacy_event", "{}", now}},
	}
	for _, stmt := range statements {
		if _, err := raw.Exec(stmt.query, stmt.args...); err != nil {
			raw.Close()
			t.Fatalf("插入旧数据失败: %v", err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("关闭旧库失败: %v", err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open 升级旧库失败: %v", err)
	}
	defer st.Close()

	var versions, maxVersion int
	if err := st.db.QueryRow(`SELECT COUNT(1), COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&versions, &maxVersion); err != nil {
		t.Fatalf("查询迁移版本失败: %v", err)
	}
	if versions != 5 || maxVersion != 5 {
		t.Fatalf("应顺序记录 v1/v2/v3/v4/v5，got versions=%d max=%d", versions, maxVersion)
	}
	for _, table := range []string{
		"learning_targets", "activities", "activity_items", "attempts", "target_evidence",
		"error_hypotheses", "help_events", "grade_appeals", "grounding_records",
	} {
		var count int
		if err := st.db.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&count); err != nil || count != 1 {
			t.Fatalf("缺少迁移表 %s: count=%d err=%v", table, count, err)
		}
	}
	for _, column := range []string{
		"target_id", "target_semantic_version", "hypothesis_id", "source_attempt_id",
		"next_verify_goal", "retest_binding_token", "personal_archived",
	} {
		var count int
		if err := st.db.QueryRow(`SELECT COUNT(1) FROM pragma_table_info('weaknesses') WHERE name=?`, column).Scan(&count); err != nil || count != 1 {
			t.Fatalf("weaknesses 缺少扩展列 %s: count=%d err=%v", column, count, err)
		}
	}

	src, err := st.GetSource("legacy-src")
	if err != nil || src.Title != "旧讲义" || src.ContentHash != "old-hash" {
		t.Fatalf("旧资料丢失: %+v err=%v", src, err)
	}
	kp, err := st.GetKnowledgePoint("legacy-kp")
	if err != nil || kp.Title != "死锁" {
		t.Fatalf("旧知识点丢失: %+v err=%v", kp, err)
	}
	sess, err := st.GetSession("legacy-sess")
	if err != nil || sess.Title != "旧会话" {
		t.Fatalf("旧会话丢失: %+v err=%v", sess, err)
	}
	weakness, err := st.GetWeakness("legacy-w")
	if err != nil {
		t.Fatalf("旧盲区丢失: %v", err)
	}
	if weakness.TargetID != "" || weakness.TargetSemanticVersion != 1 || weakness.PersonalArchived ||
		weakness.HypothesisID != "" || weakness.SourceAttemptID != "" || weakness.RetestBindingToken != "" {
		t.Fatalf("旧盲区新列默认值异常: %+v", weakness)
	}
	if events, err := st.ListEvents("legacy-sess", 0); err != nil || len(events) != 1 || events[0].ID != "legacy-ev" {
		t.Fatalf("旧事件丢失: %+v err=%v", events, err)
	}
	if evidence, err := st.ListTargetEvidence(EvidenceFilter{}); err != nil || len(evidence) != 0 {
		t.Fatalf("旧库不应伪造能力证据: %+v err=%v", evidence, err)
	}
	if activities, err := st.ListActivities(ActivityFilter{}); err != nil || len(activities) != 0 {
		t.Fatalf("旧库不应伪造活动: %+v err=%v", activities, err)
	}
	if helpEvents, err := st.ListHelpEvents(HelpEventFilter{}); err != nil || len(helpEvents) != 0 {
		t.Fatalf("旧库不应伪造求助记录: %+v err=%v", helpEvents, err)
	}
}

func TestFrozenSnapshotImmutableAndDraftFlagsRemainEditable(t *testing.T) {
	st, src, kp, sess := newTutorBase(t)
	target := mustSaveTarget(t, st, LearningTarget{
		KPID: kp.ID, SourceID: src.ID, Subject: src.Subject, Title: "选邻居",
		ActionGoal: "只看距离最近的 K 个邻居", Conditions: []string{"K=3"},
	})
	activity, err := st.CreateActivity(Activity{
		SessionID: sess.ID, SourceID: src.ID, Subject: src.Subject, Title: "单题练习",
		Kind: ActivitySinglePractice, Mode: ModePractice,
	})
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	item := mustSaveItem(t, st, ActivityItem{
		ActivityID: activity.ID, KPID: kp.ID, TargetID: target.ID, TargetSemanticVersion: target.SemanticVersion,
		FrozenSnapshotJSON: `{"stem":"原题面","rubrics":[{"seq":1,"max_score":5}]}`, MaxScore: 5,
	})
	if err := st.FreezeActivity(activity.ID); err != nil {
		t.Fatalf("FreezeActivity: %v", err)
	}
	activity, _ = st.GetActivity(activity.ID)
	item, _ = st.GetActivityItem(item.ID)
	if activity.Lifecycle != LifecycleActive || !item.Frozen {
		t.Fatalf("冻结结果异常: activity=%+v item=%+v", activity, item)
	}

	item.FrozenSnapshotJSON = `{"stem":"被篡改"}`
	if _, err := st.SaveActivityItem(item); !errors.Is(err, ErrFrozenSnapshotImmutable) {
		t.Fatalf("覆盖冻结快照应返回 ErrFrozenSnapshotImmutable，got=%v", err)
	}
	if err := st.UpdateActivityItemDraft(item.ID, "我的草稿", 0); err != nil {
		t.Fatalf("冻结题位仍应允许更新草稿: %v", err)
	}
	if err := st.UpdateActivityItemDraft(item.ID, "错误版本草稿", 0); err == nil {
		t.Fatalf("草稿版本不匹配应拒绝")
	}
	if err := st.UpdateActivityItemFlags(item.ID, true, "等交卷后问", ItemSkipped, ItemHinted); err != nil {
		t.Fatalf("冻结题位仍应允许更新标记: %v", err)
	}
	got, err := st.GetActivityItem(item.ID)
	if err != nil {
		t.Fatalf("GetActivityItem: %v", err)
	}
	if got.FrozenSnapshotJSON != `{"stem":"原题面","rubrics":[{"seq":1,"max_score":5}]}` ||
		got.DraftText != "我的草稿" || got.DraftRevision != 1 || !got.FlaggedUnsure ||
		got.FollowupNote != "等交卷后问" || got.ItemStatus != ItemSkipped || got.RevealState != ItemHinted {
		t.Fatalf("冻结后草稿/标记状态异常: %+v", got)
	}
}

func TestAttemptAndActivitySubmissionIdempotency(t *testing.T) {
	st, src, kp, sess := newTutorBase(t)
	target := mustSaveTarget(t, st, LearningTarget{KPID: kp.ID, SourceID: src.ID, Title: "投票", ActionGoal: "选出前三票"})
	activity, err := st.CreateActivity(Activity{SessionID: sess.ID, SourceID: src.ID, Subject: src.Subject, Title: "幂等测试"})
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	item := mustSaveItem(t, st, ActivityItem{ActivityID: activity.ID, KPID: kp.ID, TargetID: target.ID, TargetSemanticVersion: 1})
	if err := st.FreezeActivity(activity.ID); err != nil {
		t.Fatalf("FreezeActivity: %v", err)
	}

	first, replayed, err := st.CreateOrGetAttemptIdempotent(Attempt{
		ActivityID: activity.ID, ItemID: item.ID, OpKey: "answer-1", PayloadHash: "hash-a",
		RawAnswer: "绿", EffectiveAnswer: "绿",
	})
	if err != nil || replayed || first.ID == "" {
		t.Fatalf("首次作答创建异常: attempt=%+v replayed=%v err=%v", first, replayed, err)
	}
	again, replayed, err := st.CreateOrGetAttemptIdempotent(Attempt{
		ActivityID: activity.ID, ItemID: item.ID, OpKey: "answer-1", PayloadHash: "hash-a",
		RawAnswer: "不同文本不应改写原记录", EffectiveAnswer: "绿",
	})
	if err != nil || !replayed || again.ID != first.ID || again.RawAnswer != "绿" {
		t.Fatalf("同键同 hash 应重放原记录: attempt=%+v replayed=%v err=%v", again, replayed, err)
	}
	_, replayed, err = st.CreateOrGetAttemptIdempotent(Attempt{
		ActivityID: activity.ID, ItemID: item.ID, OpKey: "answer-1", PayloadHash: "hash-b",
		RawAnswer: "绿",
	})
	if !errors.Is(err, ErrOpKeyPayloadConflict) || replayed {
		t.Fatalf("同键不同 hash 应冲突: replayed=%v err=%v", replayed, err)
	}

	submitted, replayed, err := st.MarkActivitySubmittedIdempotent(activity.ID, "submit-1", "submit-hash")
	if err != nil || replayed || submitted.Lifecycle != LifecycleSubmitted || submitted.SubmittedAt.IsZero() {
		t.Fatalf("首次交卷异常: activity=%+v replayed=%v err=%v", submitted, replayed, err)
	}
	items, _ := st.ListActivityItems(activity.ID)
	if len(items) != 1 || !items[0].Frozen {
		t.Fatalf("交卷应冻结全部题位: %+v", items)
	}
	replaySubmitted, replayed, err := st.MarkActivitySubmittedIdempotent(activity.ID, "submit-1", "submit-hash")
	if err != nil || !replayed || replaySubmitted.Revision != submitted.Revision {
		t.Fatalf("交卷同键同 hash 应幂等重放: %+v replayed=%v err=%v", replaySubmitted, replayed, err)
	}
	if _, _, err := st.MarkActivitySubmittedIdempotent(activity.ID, "submit-1", "other-hash"); !errors.Is(err, ErrOpKeyPayloadConflict) {
		t.Fatalf("交卷同键不同 hash 应冲突: %v", err)
	}
	if _, _, err := st.MarkActivitySubmittedIdempotent(activity.ID, "submit-2", "submit-hash"); !errors.Is(err, ErrOpKeyPayloadConflict) {
		t.Fatalf("已交卷活动换键应冲突: %v", err)
	}
}

func TestHelpEventTaintingChainAndItemIsolation(t *testing.T) {
	st, src, kp, sess := newTutorBase(t)
	target := mustSaveTarget(t, st, LearningTarget{KPID: kp.ID, SourceID: src.ID, Title: "邻居", ActionGoal: "选出邻居"})
	activity, _ := st.CreateActivity(Activity{SessionID: sess.ID, SourceID: src.ID, Subject: src.Subject})
	item1 := mustSaveItem(t, st, ActivityItem{ActivityID: activity.ID, KPID: kp.ID, TargetID: target.ID})
	item2 := mustSaveItem(t, st, ActivityItem{ActivityID: activity.ID, KPID: kp.ID, TargetID: target.ID})

	nonTainting := []HelpEvent{
		{ActivityID: activity.ID, ItemID: item1.ID, Stage: HelpRequested, RelevantToItem: true, TaintsIndependence: true},
		{ActivityID: activity.ID, ItemID: item1.ID, Stage: HelpCancelled, RelevantToItem: true, TaintsIndependence: true},
		{ActivityID: activity.ID, ItemID: item1.ID, Stage: HelpDeferred, RelevantToItem: true, TaintsIndependence: true},
		{ActivityID: activity.ID, ItemID: item1.ID, Stage: HelpFailedBeforeDisplay, RelevantToItem: true, TaintsIndependence: true},
		{ActivityID: activity.ID, ItemID: item1.ID, Stage: HelpFreeAskUnrelated, RelevantToItem: true, TaintsIndependence: true},
		{ActivityID: activity.ID, ItemID: item1.ID, Stage: HelpDisplayed, RelevantToItem: false, TaintsIndependence: true},
		{ActivityID: activity.ID, ItemID: item1.ID, Stage: HelpDisplayed, RelevantToItem: true, TaintsIndependence: false},
	}
	for _, event := range nonTainting {
		if _, err := st.RecordHelpEvent(event); err != nil {
			t.Fatalf("RecordHelpEvent(%s): %v", event.Stage, err)
		}
	}
	tainted, count, err := st.HasTaintingHelp(activity.ID, item1.ID)
	if err != nil || tainted || count != 0 {
		t.Fatalf("非展示/无关/不影响独立性事件不应触发: tainted=%v count=%d err=%v", tainted, count, err)
	}
	if _, err := st.RecordHelpEvent(HelpEvent{
		ActivityID: activity.ID, ItemID: item1.ID, Stage: HelpDisplayed,
		HelpKind: "hint_L2", RelevantToItem: true, TaintsIndependence: true, ContentPreview: "先圈出三个最近邻居",
	}); err != nil {
		t.Fatalf("RecordHelpEvent(displayed): %v", err)
	}
	tainted, count, err = st.HasTaintingHelp(activity.ID, item1.ID)
	if err != nil || !tainted || count != 1 {
		t.Fatalf("展示+相关+影响独立性应触发: tainted=%v count=%d err=%v", tainted, count, err)
	}
	tainted2, count2, err := st.HasTaintingHelp(activity.ID, item2.ID)
	if err != nil || tainted2 || count2 != 0 {
		t.Fatalf("求助影响必须严格隔离到单题: tainted=%v count=%d err=%v", tainted2, count2, err)
	}
	if _, err := st.RecordHelpEvent(HelpEvent{
		ActivityID: activity.ID, ItemID: item1.ID, Stage: HelpDisplayed,
		RelevantToItem: true, TaintsIndependence: true,
	}); err != nil {
		t.Fatalf("RecordHelpEvent(second): %v", err)
	}
	_, count, _ = st.HasTaintingHelp(activity.ID, item1.ID)
	if count != 2 {
		t.Fatalf("应累计 2 条有效求助，got=%d", count)
	}
}

type closureFixture struct {
	store    *Store
	source   Source
	kp       KnowledgePoint
	session  Session
	target   LearningTarget
	activity Activity
	item     ActivityItem
	attempt  Attempt
	weakness Weakness
}

func newClosureFixture(t *testing.T, weaknessSemantic int, weaknessToken, itemToken string, attemptKind AttemptKind) closureFixture {
	t.Helper()
	st, src, kp, sess := newTutorBase(t)
	target := mustSaveTarget(t, st, LearningTarget{
		KPID: kp.ID, SourceID: src.ID, Subject: src.Subject, Title: "选择投票邻居",
		ActionGoal: "只从最近 K 个邻居中计数", Conditions: []string{"K=3"},
	})
	activity, err := st.CreateActivity(Activity{
		SessionID: sess.ID, SourceID: src.ID, Subject: src.Subject, Title: "目标复测",
		Kind: ActivityRetest, Mode: ModePractice, RevealPolicy: RevealAfterSubmit,
	})
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	item := mustSaveItem(t, st, ActivityItem{
		ActivityID: activity.ID, KPID: kp.ID, TargetID: target.ID, TargetSemanticVersion: target.SemanticVersion,
		RetestBindingToken: itemToken, MaxScore: 1,
	})
	if err := st.FreezeActivity(activity.ID); err != nil {
		t.Fatalf("FreezeActivity: %v", err)
	}
	weakness, err := st.RecordWeakness(Weakness{
		KPID: kp.ID, SessionID: sess.ID, SourceID: src.ID, Subject: src.Subject,
		Title: target.Title, Reason: "旧盲区", TargetID: target.ID,
		TargetSemanticVersion: weaknessSemantic, RetestBindingToken: weaknessToken,
		NextVerifyGoal: target.ActionGoal,
	})
	if err != nil {
		t.Fatalf("RecordWeakness: %v", err)
	}
	if attemptKind == "" {
		attemptKind = AttemptInitial
	}
	attempt := mustCreateAttempt(t, st, Attempt{
		ActivityID: activity.ID, ItemID: item.ID, Kind: attemptKind, OpKey: "op-" + target.ID, PayloadHash: "payload",
		RawAnswer: "只数前三票", EffectiveAnswer: "只数前三票",
	})
	return closureFixture{
		store: st, source: src, kp: kp, session: sess, target: target,
		activity: activity, item: item, attempt: attempt, weakness: weakness,
	}
}

func independentPassEvidence(target LearningTarget, kp KnowledgePoint) *TargetEvidence {
	return &TargetEvidence{
		TargetID: target.ID, TargetSemanticVersion: target.SemanticVersion, KPID: kp.ID,
		TaskType: TaskApply, HelpDisplayed: false, HelpLevel: 0,
		Independence: IndepIndependent, Passed: true, ScoreRatio: 1,
	}
}

func TestConditionalWeaknessClosureIsExactAndVersioned(t *testing.T) {
	t.Run("closes only matching weakness and ignores state revision changes", func(t *testing.T) {
		f := newClosureFixture(t, 1, "token-1", "token-1", AttemptInitial)
		secondTarget := mustSaveTarget(t, f.store, LearningTarget{
			KPID: f.kp.ID, SourceID: f.source.ID, Subject: f.source.Subject,
			Title: "算出多数类", ActionGoal: "比较前三票的类别数量", Conditions: []string{"K=3"},
		})
		secondWeakness, err := f.store.RecordWeakness(Weakness{
			KPID: f.kp.ID, SessionID: f.session.ID, SourceID: f.source.ID, Subject: f.source.Subject,
			Title: secondTarget.Title, Reason: "另一个盲区", TargetID: secondTarget.ID,
			TargetSemanticVersion: secondTarget.SemanticVersion, RetestBindingToken: "token-2",
		})
		if err != nil {
			t.Fatalf("RecordWeakness(second): %v", err)
		}

		updated := f.target
		updated.Title = "只改显示标题"
		updated, err = f.store.SaveLearningTarget(updated, false)
		if err != nil {
			t.Fatalf("SaveLearningTarget(meta): %v", err)
		}
		if updated.SemanticVersion != 1 || updated.StateRevision != 2 {
			t.Fatalf("元数据更新应只递增 state_revision: %+v", updated)
		}

		result, err := f.store.CommitAttemptGradingTx(GradingCommitInput{
			AttemptID: f.attempt.ID, GradingStatus: GradingGraded, ActiveGradingVersion: 1,
			VerdictJSON: `{"passed":true}`, EarnedScore: 1, Passed: true,
			Evidence: independentPassEvidence(updated, f.kp),
			WeaknessClose: &ConditionalWeaknessCloseSpec{
				WeaknessID: f.weakness.ID, TargetID: f.target.ID,
				TargetSemanticVersion: f.target.SemanticVersion, RetestBindingToken: "token-1",
				ItemCoversTarget: true, Independent: true, Passed: true,
			},
		})
		if err != nil {
			t.Fatalf("CommitAttemptGradingTx: %v", err)
		}
		if !result.WeaknessClosed || result.ClosedWeaknessID != f.weakness.ID {
			t.Fatalf("应仅关闭匹配盲区: %+v", result)
		}
		closed, _ := f.store.GetWeakness(f.weakness.ID)
		other, _ := f.store.GetWeakness(secondWeakness.ID)
		if closed.Status != WeaknessResolved || closed.ResolvedAt == nil || closed.ResolvedSessionID != f.session.ID {
			t.Fatalf("目标盲区未正确关闭: %+v", closed)
		}
		if other.Status != WeaknessActive {
			t.Fatalf("同 KP 的另一目标盲区必须保持 active: %+v", other)
		}
	})

	t.Run("stale semantic version returns precondition error", func(t *testing.T) {
		f := newClosureFixture(t, 2, "token-1", "token-1", AttemptInitial)
		_, err := f.store.CommitAttemptGradingTx(GradingCommitInput{
			AttemptID: f.attempt.ID, GradingStatus: GradingGraded, EarnedScore: 1, Passed: true,
			Evidence: independentPassEvidence(f.target, f.kp),
			WeaknessClose: &ConditionalWeaknessCloseSpec{
				WeaknessID: f.weakness.ID, TargetID: f.target.ID,
				TargetSemanticVersion: 1, RetestBindingToken: "token-1",
				ItemCoversTarget: true, Independent: true, Passed: true,
			},
		})
		if !errors.Is(err, ErrWeaknessClosurePrecondition) {
			t.Fatalf("语义版本过期应返回 ErrWeaknessClosurePrecondition，got=%v", err)
		}
		got, _ := f.store.GetWeakness(f.weakness.ID)
		if got.Status != WeaknessActive {
			t.Fatalf("语义版本过期不得误关: %+v", got)
		}
		if evidence, _ := f.store.ListTargetEvidence(EvidenceFilter{AttemptID: f.attempt.ID}); len(evidence) != 0 {
			t.Fatalf("前置条件失败应回滚整个评分事务，got evidence=%+v", evidence)
		}
	})

	t.Run("retest binding token mismatch returns precondition error", func(t *testing.T) {
		f := newClosureFixture(t, 1, "expected-token", "expected-token", AttemptInitial)
		_, err := f.store.CommitAttemptGradingTx(GradingCommitInput{
			AttemptID: f.attempt.ID, GradingStatus: GradingGraded, EarnedScore: 1, Passed: true,
			Evidence: independentPassEvidence(f.target, f.kp),
			WeaknessClose: &ConditionalWeaknessCloseSpec{
				WeaknessID: f.weakness.ID, TargetID: f.target.ID,
				TargetSemanticVersion: 1, RetestBindingToken: "wrong-token",
				ItemCoversTarget: true, Independent: true, Passed: true,
			},
		})
		if !errors.Is(err, ErrWeaknessClosurePrecondition) {
			t.Fatalf("复测绑定不匹配应返回 ErrWeaknessClosurePrecondition，got=%v", err)
		}
		got, _ := f.store.GetWeakness(f.weakness.ID)
		if got.Status != WeaknessActive {
			t.Fatalf("复测绑定不匹配不得误关: %+v", got)
		}
	})

	t.Run("empty stored retest binding token cannot be bypassed", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			token string
		}{
			{name: "empty token", token: ""},
			{name: "forged token", token: "forged-token"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newClosureFixture(t, 1, "", "", AttemptInitial)
				_, err := f.store.CommitAttemptGradingTx(GradingCommitInput{
					AttemptID: f.attempt.ID, GradingStatus: GradingGraded, EarnedScore: 1, Passed: true,
					Evidence: independentPassEvidence(f.target, f.kp),
					WeaknessClose: &ConditionalWeaknessCloseSpec{
						WeaknessID: f.weakness.ID, TargetID: f.target.ID,
						TargetSemanticVersion: 1, RetestBindingToken: tc.token,
						ItemCoversTarget: true, Independent: true, Passed: true,
					},
				})
				if !errors.Is(err, ErrWeaknessClosurePrecondition) {
					t.Fatalf("空白库内 token 必须返回 ErrWeaknessClosurePrecondition，got=%v", err)
				}
				got, getErr := f.store.GetWeakness(f.weakness.ID)
				if getErr != nil {
					t.Fatalf("GetWeakness: %v", getErr)
				}
				if got.Status != WeaknessActive {
					t.Fatalf("空白库内 token 不得被关闭: %+v", got)
				}
			})
		}
	})

	t.Run("wrong target item cannot close weakness", func(t *testing.T) {
		f := newClosureFixture(t, 1, "token-1", "token-1", AttemptInitial)
		wrongTarget := mustSaveTarget(t, f.store, LearningTarget{
			KPID: f.kp.ID, SourceID: f.source.ID, Title: "错误目标", ActionGoal: "另一项能力",
		})
		if _, err := f.store.db.Exec(`UPDATE activity_items SET target_id = ?, target_semantic_version = ? WHERE id = ?`,
			wrongTarget.ID, wrongTarget.SemanticVersion, f.item.ID); err != nil {
			t.Fatalf("设置错目标题位: %v", err)
		}
		_, err := f.store.CommitAttemptGradingTx(GradingCommitInput{
			AttemptID: f.attempt.ID, GradingStatus: GradingGraded, EarnedScore: 1, Passed: true,
			Evidence: independentPassEvidence(f.target, f.kp),
			WeaknessClose: &ConditionalWeaknessCloseSpec{
				WeaknessID: f.weakness.ID, TargetID: f.target.ID,
				TargetSemanticVersion: 1, RetestBindingToken: "token-1",
				ItemCoversTarget: true, Independent: true, Passed: true,
			},
		})
		if !errors.Is(err, ErrWeaknessClosurePrecondition) {
			t.Fatalf("错目标题位应返回 ErrWeaknessClosurePrecondition，got=%v", err)
		}
		got, _ := f.store.GetWeakness(f.weakness.ID)
		if got.Status != WeaknessActive {
			t.Fatalf("错目标题位不得误关盲区: %+v", got)
		}
	})

	t.Run("displayed help prevents closure and marks affected item", func(t *testing.T) {
		f := newClosureFixture(t, 1, "token-1", "token-1", AttemptInitial)
		if _, err := f.store.RecordHelpEvent(HelpEvent{
			SessionID: f.session.ID, ActivityID: f.activity.ID, ItemID: f.item.ID, TargetID: f.target.ID,
			Stage: HelpDisplayed, HelpKind: "hint_L2", RelevantToItem: true, TaintsIndependence: true,
		}); err != nil {
			t.Fatalf("RecordHelpEvent: %v", err)
		}
		result, err := f.store.CommitAttemptGradingTx(GradingCommitInput{
			AttemptID: f.attempt.ID, GradingStatus: GradingGraded, EarnedScore: 1, Passed: true,
			HelpDisplayedLevel: 2, Evidence: independentPassEvidence(f.target, f.kp),
			WeaknessClose: &ConditionalWeaknessCloseSpec{
				WeaknessID: f.weakness.ID, TargetID: f.target.ID,
				TargetSemanticVersion: 1, RetestBindingToken: "token-1",
				ItemCoversTarget: true, Independent: true, Passed: true,
			},
		})
		if err != nil {
			t.Fatalf("使用了帮助的通过仍应正常提交成绩: %v", err)
		}
		if result.WeaknessClosed {
			t.Fatalf("用了提示不得关闭旧盲区")
		}
		got, _ := f.store.GetWeakness(f.weakness.ID)
		if got.Status != WeaknessActive {
			t.Fatalf("用了提示后旧盲区应保持 active: %+v", got)
		}
		if len(result.Activity.HelpAffectedItemIDs) != 1 || result.Activity.HelpAffectedItemIDs[0] != f.item.ID {
			t.Fatalf("活动求助影响题目列表异常: %+v", result.Activity.HelpAffectedItemIDs)
		}
		if result.Evidence == nil || result.Evidence.Independence != IndepAssisted || !result.Evidence.HelpDisplayed {
			t.Fatalf("帮助事实未进入证据: %+v", result.Evidence)
		}
	})

	t.Run("guess pass neither creates nor closes weakness", func(t *testing.T) {
		f := newClosureFixture(t, 1, "token-1", "token-1", AttemptInitial)
		before, _ := f.store.ListWeaknesses(WeaknessFilter{KPID: f.kp.ID})
		result, err := f.store.CommitAttemptGradingTx(GradingCommitInput{
			AttemptID: f.attempt.ID, GradingStatus: GradingGraded, EarnedScore: 1, Passed: true,
			IsGuessUnverified: true,
			Evidence: &TargetEvidence{
				TargetID: f.target.ID, TargetSemanticVersion: 1, KPID: f.kp.ID,
				Independence: IndepGuessUnverified, Passed: true,
			},
			WeaknessClose: &ConditionalWeaknessCloseSpec{
				WeaknessID: f.weakness.ID, TargetID: f.target.ID,
				TargetSemanticVersion: 1, RetestBindingToken: "token-1",
				ItemCoversTarget: true, Independent: true, Passed: true,
			},
			Weakness: &Weakness{Title: "不应新增", Reason: "guess_unverified"},
		})
		if err != nil {
			t.Fatalf("CommitAttemptGradingTx(guess): %v", err)
		}
		after, _ := f.store.ListWeaknesses(WeaknessFilter{KPID: f.kp.ID})
		if len(after) != len(before) || result.WeaknessClosed {
			t.Fatalf("猜对不得新增或关闭盲区: before=%d after=%d result=%+v", len(before), len(after), result)
		}
		got, _ := f.store.GetWeakness(f.weakness.ID)
		if got.Status != WeaknessActive {
			t.Fatalf("猜对后旧盲区必须保持 active: %+v", got)
		}
	})

	t.Run("retry pass does not close", func(t *testing.T) {
		f := newClosureFixture(t, 1, "token-1", "token-1", AttemptRetry)
		result, err := f.store.CommitAttemptGradingTx(GradingCommitInput{
			AttemptID: f.attempt.ID, GradingStatus: GradingGraded, EarnedScore: 1, Passed: true,
			Evidence: independentPassEvidence(f.target, f.kp),
			WeaknessClose: &ConditionalWeaknessCloseSpec{
				WeaknessID: f.weakness.ID, TargetID: f.target.ID,
				TargetSemanticVersion: 1, RetestBindingToken: "token-1",
				ItemCoversTarget: true, Independent: true, Passed: true,
			},
		})
		if err != nil {
			t.Fatalf("CommitAttemptGradingTx(retry): %v", err)
		}
		if result.WeaknessClosed {
			t.Fatalf("补答通过不得关闭旧盲区")
		}
		got, _ := f.store.GetWeakness(f.weakness.ID)
		if got.Status != WeaknessActive {
			t.Fatalf("补答后旧盲区应保持 active: %+v", got)
		}
	})

	t.Run("system incomplete output does not create weakness or evidence", func(t *testing.T) {
		f := newClosureFixture(t, 1, "token-1", "token-1", AttemptInitial)
		before, _ := f.store.ListWeaknesses(WeaknessFilter{KPID: f.kp.ID})
		result, err := f.store.CommitAttemptGradingTx(GradingCommitInput{
			AttemptID: f.attempt.ID, GradingStatus: GradingIncompleteOutput,
			VerdictJSON: `{}`, Weakness: &Weakness{Title: "系统漏返不应写入", Reason: "incomplete_output"},
		})
		if err != nil {
			t.Fatalf("CommitAttemptGradingTx(incomplete): %v", err)
		}
		after, _ := f.store.ListWeaknesses(WeaknessFilter{KPID: f.kp.ID})
		if len(after) != len(before) || result.Evidence != nil {
			t.Fatalf("系统输出不完整不得写成学生薄弱或证据: before=%d after=%d result=%+v", len(before), len(after), result)
		}
	})
}

func TestPersonalMarkersDoNotRewriteObjectiveRecords(t *testing.T) {
	f := newClosureFixture(t, 1, "token-1", "token-1", AttemptInitial)
	if _, err := f.store.CommitAttemptGradingTx(GradingCommitInput{
		AttemptID: f.attempt.ID, GradingStatus: GradingGraded, EarnedScore: 0,
		VerdictJSON: `{"passed":false}`,
		Evidence: &TargetEvidence{
			TargetID: f.target.ID, TargetSemanticVersion: 1, KPID: f.kp.ID,
			Independence: IndepAssisted, HelpDisplayed: true, HelpLevel: 1, Passed: false,
		},
		HelpDisplayedLevel: 1,
	}); err != nil {
		t.Fatalf("initial grading: %v", err)
	}
	attemptBefore, _ := f.store.GetAttempt(f.attempt.ID)
	evidenceBefore, _ := f.store.ListTargetEvidence(EvidenceFilter{AttemptID: f.attempt.ID})
	weaknessBefore, _ := f.store.GetWeakness(f.weakness.ID)

	if err := f.store.SetPersonalTargetTag(f.target.ID, PersonalTagManualKnown, "学生自认为已会"); err != nil {
		t.Fatalf("SetPersonalTargetTag: %v", err)
	}
	target, _ := f.store.GetLearningTarget(f.target.ID)
	if target.PersonalTag != PersonalTagManualKnown || target.PersonalNote != "学生自认为已会" ||
		target.Status != TargetActive || target.SemanticVersion != 1 || target.StateRevision <= 1 {
		t.Fatalf("个人目标标记状态异常: %+v", target)
	}
	if err := f.store.SetWeaknessPersonalArchived(f.weakness.ID, true); err != nil {
		t.Fatalf("SetWeaknessPersonalArchived: %v", err)
	}

	attemptAfter, _ := f.store.GetAttempt(f.attempt.ID)
	evidenceAfter, _ := f.store.ListTargetEvidence(EvidenceFilter{AttemptID: f.attempt.ID})
	weaknessAfter, _ := f.store.GetWeakness(f.weakness.ID)
	if !reflect.DeepEqual(attemptBefore, attemptAfter) {
		t.Fatalf("个人标记不得改写作答成绩: before=%+v after=%+v", attemptBefore, attemptAfter)
	}
	if !reflect.DeepEqual(evidenceBefore, evidenceAfter) {
		t.Fatalf("个人标记不得写入或修改能力证据: before=%+v after=%+v", evidenceBefore, evidenceAfter)
	}
	if weaknessAfter.Status != WeaknessActive || !weaknessAfter.PersonalArchived ||
		weaknessAfter.ResolvedAt != weaknessBefore.ResolvedAt || weaknessAfter.TargetID != weaknessBefore.TargetID {
		t.Fatalf("个人归档不得改变客观盲区状态: before=%+v after=%+v", weaknessBefore, weaknessAfter)
	}
	if len(evidenceAfter) != 1 || evidenceAfter[0].Independence != IndepAssisted {
		t.Fatalf("不得伪造 independent 证据: %+v", evidenceAfter)
	}
	if err := f.store.SetWeaknessPersonalArchived(f.weakness.ID, false); err != nil {
		t.Fatalf("取消个人归档: %v", err)
	}
	weaknessAfter, _ = f.store.GetWeakness(f.weakness.ID)
	if weaknessAfter.PersonalArchived || weaknessAfter.Status != WeaknessActive {
		t.Fatalf("取消个人归档后客观状态应不变: %+v", weaknessAfter)
	}
}

type appealFixture struct {
	store     *Store
	source    Source
	kp        KnowledgePoint
	session   Session
	target    LearningTarget
	activity  Activity
	item1     ActivityItem
	item2     ActivityItem
	attempt1  Attempt
	attempt2  Attempt
	weakness  Weakness
	evidence1 []TargetEvidence
}

func newAppealFixture(t *testing.T, helpOnFirst bool) appealFixture {
	t.Helper()
	st, src, kp, sess := newTutorBase(t)
	target := mustSaveTarget(t, st, LearningTarget{
		KPID: kp.ID, SourceID: src.ID, Subject: src.Subject, Title: "多数类",
		ActionGoal: "按前三票计算多数类", Conditions: []string{"K=3"},
	})
	activity, err := st.CreateActivity(Activity{
		SessionID: sess.ID, SourceID: src.ID, Subject: src.Subject, Title: "整卷申诉",
		Kind: ActivityFocusedExam, Mode: ModeAssessment, RevealPolicy: RevealAfterSubmit,
	})
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}
	item1 := mustSaveItem(t, st, ActivityItem{ActivityID: activity.ID, KPID: kp.ID, TargetID: target.ID, TargetSemanticVersion: 1, MaxScore: 2})
	item2 := mustSaveItem(t, st, ActivityItem{ActivityID: activity.ID, KPID: kp.ID, TargetID: target.ID, TargetSemanticVersion: 1, MaxScore: 3})
	if err := st.FreezeActivity(activity.ID); err != nil {
		t.Fatalf("FreezeActivity: %v", err)
	}
	attempt1 := mustCreateAttempt(t, st, Attempt{
		ActivityID: activity.ID, ItemID: item1.ID, OpKey: "a1", PayloadHash: "h1",
		RawAnswer: "原答案 1", EffectiveAnswer: "原答案 1",
	})
	attempt2 := mustCreateAttempt(t, st, Attempt{
		ActivityID: activity.ID, ItemID: item2.ID, OpKey: "a2", PayloadHash: "h2",
		RawAnswer: "原答案 2", EffectiveAnswer: "原答案 2",
	})
	helpDisplayed, helpLevel := false, 0
	independence := IndepIndependent
	if helpOnFirst {
		helpDisplayed, helpLevel, independence = true, 2, IndepAssisted
	}
	if _, err := st.CommitAttemptGradingTx(GradingCommitInput{
		AttemptID: attempt1.ID, GradingStatus: GradingGraded, ActiveGradingVersion: 1,
		VerdictJSON: `{"passed":false}`, EarnedScore: 1, Passed: false,
		HelpDisplayedLevel: helpLevel,
		Evidence: &TargetEvidence{
			TargetID: target.ID, TargetSemanticVersion: 1, KPID: kp.ID, TaskType: TaskApply,
			HelpDisplayed: helpDisplayed, HelpLevel: helpLevel, Independence: independence,
			Passed: false, ScoreRatio: 0.5,
		},
	}); err != nil {
		t.Fatalf("grade attempt1: %v", err)
	}
	if _, err := st.CommitAttemptGradingTx(GradingCommitInput{
		AttemptID: attempt2.ID, GradingStatus: GradingGraded, ActiveGradingVersion: 1,
		VerdictJSON: `{"passed":true}`, EarnedScore: 2, Passed: true,
		Evidence: &TargetEvidence{
			TargetID: target.ID, TargetSemanticVersion: 1, KPID: kp.ID, TaskType: TaskApply,
			Independence: IndepIndependent, Passed: true, ScoreRatio: 2.0 / 3.0,
		},
	}); err != nil {
		t.Fatalf("grade attempt2: %v", err)
	}
	weakness, err := st.RecordWeakness(Weakness{
		KPID: kp.ID, SessionID: sess.ID, SourceID: src.ID, Subject: src.Subject,
		Title: target.Title, Reason: "原评分未通过", TargetID: target.ID,
		TargetSemanticVersion: 1, RetestBindingToken: "appeal-token",
	})
	if err != nil {
		t.Fatalf("RecordWeakness: %v", err)
	}
	evidence1, _ := st.ListTargetEvidence(EvidenceFilter{AttemptID: attempt1.ID})
	return appealFixture{
		store: st, source: src, kp: kp, session: sess, target: target, activity: activity,
		item1: item1, item2: item2, attempt1: attempt1, attempt2: attempt2,
		weakness: weakness, evidence1: evidence1,
	}
}

func TestAppealResolutionTransactions(t *testing.T) {
	t.Run("upheld keeps scores evidence and weakness unchanged", func(t *testing.T) {
		f := newAppealFixture(t, false)
		appeal, err := f.store.CreateGradeAppeal(GradeAppeal{
			ActivityID: f.activity.ID, ItemID: f.item1.ID, AttemptID: f.attempt1.ID,
			DisputedSeqs: []int{1}, StudentReason: "我觉得第一项也对",
		})
		if err != nil {
			t.Fatalf("CreateGradeAppeal: %v", err)
		}
		beforeAttempt, _ := f.store.GetAttempt(f.attempt1.ID)
		beforeActivity, _ := f.store.GetActivity(f.activity.ID)
		result, err := f.store.CommitAppealResolutionTx(AppealCommitInput{
			AppealID: appeal.ID, Status: AppealUpheld, ReviewerRationale: "原评分有据",
		})
		if err != nil {
			t.Fatalf("CommitAppealResolutionTx(upheld): %v", err)
		}
		if result.Appeal.Status != AppealUpheld || result.Appeal.ResolvedAt.IsZero() ||
			result.Attempt.EarnedScore != beforeAttempt.EarnedScore ||
			result.Activity.ScoreEarned != beforeActivity.ScoreEarned ||
			result.Activity.ScoreTotal != beforeActivity.ScoreTotal || result.Evidence != nil {
			t.Fatalf("upheld 不应改分或追加证据: %+v", result)
		}
		gotWeakness, _ := f.store.GetWeakness(f.weakness.ID)
		if gotWeakness.Status != WeaknessActive {
			t.Fatalf("upheld 不应改变盲区: %+v", gotWeakness)
		}
	})

	t.Run("failed retryable preserves scores", func(t *testing.T) {
		f := newAppealFixture(t, false)
		appeal, _ := f.store.CreateGradeAppeal(GradeAppeal{
			ActivityID: f.activity.ID, ItemID: f.item1.ID, AttemptID: f.attempt1.ID,
			DisputedSeqs: []int{1}, StudentReason: "请求复核",
		})
		beforeAttempt, _ := f.store.GetAttempt(f.attempt1.ID)
		result, err := f.store.CommitAppealResolutionTx(AppealCommitInput{
			AppealID: appeal.ID, Status: AppealFailedRetryable, ReviewerRationale: "复核服务暂不可用",
		})
		if err != nil {
			t.Fatalf("CommitAppealResolutionTx(failed_retryable): %v", err)
		}
		if result.Appeal.Status != AppealFailedRetryable || !result.Appeal.ResolvedAt.IsZero() ||
			result.Attempt.EarnedScore != beforeAttempt.EarnedScore || result.Evidence != nil {
			t.Fatalf("failed_retryable 应保留原成绩与入口: %+v", result)
		}
	})

	t.Run("overturned preserves help facts and supersedes old evidence", func(t *testing.T) {
		f := newAppealFixture(t, true)
		appeal, _ := f.store.CreateGradeAppeal(GradeAppeal{
			ActivityID: f.activity.ID, ItemID: f.item1.ID, AttemptID: f.attempt1.ID,
			DisputedSeqs: []int{1}, StudentReason: "第二项应得分",
		})
		result, err := f.store.CommitAppealResolutionTx(AppealCommitInput{
			AppealID: appeal.ID, Status: AppealOverturned, ReviewerRationale: "复核改判",
			NewVerdictJSON: `{"passed":true,"earned_score":2}`, NewScore: 2, Passed: true,
			WeaknessClose: &ConditionalWeaknessCloseSpec{
				WeaknessID: f.weakness.ID, TargetID: f.target.ID, TargetSemanticVersion: 1,
				RetestBindingToken: "appeal-token", ItemCoversTarget: true, Independent: true, Passed: true,
			},
		})
		if err != nil {
			t.Fatalf("CommitAppealResolutionTx(overturned): %v", err)
		}
		if result.Attempt.EarnedScore != 2 || result.Attempt.ActiveGradingVersion != 2 ||
			result.Item.EarnedScore != 2 || result.Activity.ScoreEarned != 4 ||
			result.Activity.ScoreTotal != 5 {
			t.Fatalf("改判后成绩同步异常: %+v", result)
		}
		if result.Evidence == nil || !result.Evidence.HelpDisplayed || result.Evidence.HelpLevel != 2 ||
			result.Evidence.Independence != IndepAssisted || !result.Evidence.Passed ||
			result.Evidence.GradingVersion != 2 {
			t.Fatalf("改判证据未保留求助事实: %+v", result.Evidence)
		}
		if result.WeaknessClosed {
			t.Fatalf("求助事实存在时改判不得关闭旧盲区")
		}
		evidence, _ := f.store.ListTargetEvidence(EvidenceFilter{AttemptID: f.attempt1.ID})
		if len(evidence) != 2 {
			t.Fatalf("应保留旧证据并追加新证据: %+v", evidence)
		}
		var oldEvidence, newEvidence TargetEvidence
		for _, item := range evidence {
			if item.ID == result.Evidence.ID {
				newEvidence = item
			} else {
				oldEvidence = item
			}
		}
		if newEvidence.ID == "" || oldEvidence.SupersededByID != newEvidence.ID ||
			!oldEvidence.HelpDisplayed || oldEvidence.HelpLevel != 2 {
			t.Fatalf("旧证据应保留事实并标记 superseded: old=%+v new=%+v", oldEvidence, newEvidence)
		}
		gotWeakness, _ := f.store.GetWeakness(f.weakness.ID)
		if gotWeakness.Status != WeaknessActive {
			t.Fatalf("带求助的改判不应关闭盲区: %+v", gotWeakness)
		}
	})

	t.Run("independent overturn closes matching weakness", func(t *testing.T) {
		f := newClosureFixture(t, 1, "token-1", "token-1", AttemptInitial)
		if _, err := f.store.CommitAttemptGradingTx(GradingCommitInput{
			AttemptID: f.attempt.ID, GradingStatus: GradingGraded, EarnedScore: 0, Passed: false,
			VerdictJSON: `{"passed":false}`,
			Evidence: &TargetEvidence{
				TargetID: f.target.ID, TargetSemanticVersion: 1, KPID: f.kp.ID,
				Independence: IndepIndependent, Passed: false,
			},
		}); err != nil {
			t.Fatalf("initial failed grading: %v", err)
		}
		appeal, _ := f.store.CreateGradeAppeal(GradeAppeal{
			ActivityID: f.activity.ID, ItemID: f.item.ID, AttemptID: f.attempt.ID,
			DisputedSeqs: []int{1}, StudentReason: "原答案应判对",
		})
		result, err := f.store.CommitAppealResolutionTx(AppealCommitInput{
			AppealID: appeal.ID, Status: AppealOverturned, ReviewerRationale: "确认改判",
			NewVerdictJSON: `{"passed":true}`, NewScore: 1, Passed: true,
			WeaknessClose: &ConditionalWeaknessCloseSpec{
				WeaknessID: f.weakness.ID, TargetID: f.target.ID, TargetSemanticVersion: 1,
				RetestBindingToken: "token-1", ItemCoversTarget: true, Independent: true, Passed: true,
			},
		})
		if err != nil {
			t.Fatalf("CommitAppealResolutionTx(independent overturn): %v", err)
		}
		if !result.WeaknessClosed || result.Evidence == nil ||
			result.Evidence.Independence != IndepAppealOverturned || !result.Evidence.Passed {
			t.Fatalf("独立改判应关闭盲区并追加 appeal_overturned 证据: %+v", result)
		}
		got, _ := f.store.GetWeakness(f.weakness.ID)
		if got.Status != WeaknessResolved {
			t.Fatalf("盲区应已解决: %+v", got)
		}
	})

	t.Run("item voided recomputes denominator and adds no evidence or weakness", func(t *testing.T) {
		f := newAppealFixture(t, false)
		appeal, _ := f.store.CreateGradeAppeal(GradeAppeal{
			ActivityID: f.activity.ID, ItemID: f.item2.ID, AttemptID: f.attempt2.ID,
			DisputedSeqs: []int{1}, StudentReason: "题目条件有误",
		})
		beforeEvidence, _ := f.store.ListTargetEvidence(EvidenceFilter{AttemptID: f.attempt2.ID})
		beforeWeaknesses, _ := f.store.ListWeaknesses(WeaknessFilter{KPID: f.kp.ID})
		result, err := f.store.CommitAppealResolutionTx(AppealCommitInput{
			AppealID: appeal.ID, Status: AppealItemVoided, ReviewerRationale: "题目自身有误",
			ItemVoidReason: "缺少必要条件",
		})
		if err != nil {
			t.Fatalf("CommitAppealResolutionTx(item_voided): %v", err)
		}
		if result.Item.ItemStatus != ItemVoided || result.Item.EarnedScore != 0 ||
			result.Activity.ScoreTotal != 2 || result.Activity.ScoreEarned != 1 ||
			result.Appeal.Status != AppealItemVoided {
			t.Fatalf("撤题后分母/得分重算异常: %+v", result)
		}
		afterEvidence, _ := f.store.ListTargetEvidence(EvidenceFilter{AttemptID: f.attempt2.ID})
		afterWeaknesses, _ := f.store.ListWeaknesses(WeaknessFilter{KPID: f.kp.ID})
		if !reflect.DeepEqual(beforeEvidence, afterEvidence) || len(afterWeaknesses) != len(beforeWeaknesses) {
			t.Fatalf("撤题不得新增证据或盲区: evidence=%+v weaknesses=%+v", afterEvidence, afterWeaknesses)
		}
	})
}

func TestSourceRevisionMigrationPreservesHistoryAndBumpsSemantics(t *testing.T) {
	st, src, kp, sess := newTutorBase(t)
	same := mustSaveTarget(t, st, LearningTarget{
		KPID: kp.ID, SourceID: src.ID, Subject: src.Subject, Title: "选出邻居",
		ActionGoal: "只选最近 K 个邻居", Conditions: []string{"K=3"}, SourceLocator: "p.1",
	})
	changed := mustSaveTarget(t, st, LearningTarget{
		KPID: kp.ID, SourceID: src.ID, Subject: src.Subject, Title: "算出多数类",
		ActionGoal: "比较全部五票", Conditions: []string{"全部票数"}, SourceLocator: "p.2",
	})
	activity, _ := st.CreateActivity(Activity{
		SessionID: sess.ID, SourceID: src.ID, Subject: src.Subject, Title: "旧卷",
		Kind: ActivityComprehensiveExam, Mode: ModeAssessment, RevealPolicy: RevealAfterSubmit,
	})
	item := mustSaveItem(t, st, ActivityItem{
		ActivityID: activity.ID, KPID: kp.ID, TargetID: same.ID, TargetSemanticVersion: same.SemanticVersion,
		FrozenSnapshotJSON: `{"stem":"旧卷题面"}`, MaxScore: 1,
	})
	if err := st.FreezeActivity(activity.ID); err != nil {
		t.Fatalf("FreezeActivity: %v", err)
	}
	attempt := mustCreateAttempt(t, st, Attempt{
		ActivityID: activity.ID, ItemID: item.ID, OpKey: "old-op", PayloadHash: "old-hash",
		RawAnswer: "旧回答", EffectiveAnswer: "旧回答",
	})
	if _, err := st.CommitAttemptGradingTx(GradingCommitInput{
		AttemptID: attempt.ID, GradingStatus: GradingGraded, EarnedScore: 1, Passed: true,
		VerdictJSON: `{"passed":true}`,
		Evidence:    independentPassEvidence(same, kp),
	}); err != nil {
		t.Fatalf("CommitAttemptGradingTx: %v", err)
	}
	weakness, err := st.RecordWeakness(Weakness{
		KPID: kp.ID, SessionID: sess.ID, SourceID: src.ID, Subject: src.Subject,
		Title: "旧盲区", TargetID: changed.ID, TargetSemanticVersion: 1,
	})
	if err != nil {
		t.Fatalf("RecordWeakness: %v", err)
	}
	activityBefore, _ := st.GetActivity(activity.ID)
	itemBefore, _ := st.GetActivityItem(item.ID)
	attemptBefore, _ := st.GetAttempt(attempt.ID)
	evidenceBefore, _ := st.ListTargetEvidence(EvidenceFilter{})

	result, err := st.MigrateSourceRevisionTx(SourceRevisionMigrationInput{
		SourceID: src.ID,
		Source:   Source{Title: "私人老师讲义（修订）", ContentHash: "v2"},
		Targets: []LearningTarget{
			{ID: same.ID, Title: "只改展示标题", SourceLocator: "p.10"},
			{ID: changed.ID, ActionGoal: "只比较最近三票", Conditions: []string{"K=3"}},
		},
	})
	if err != nil {
		t.Fatalf("MigrateSourceRevisionTx: %v", err)
	}
	if result.Source.Revision != 2 || result.Source.Title != "私人老师讲义（修订）" || result.Source.ContentHash != "v2" {
		t.Fatalf("资料修订未递增 revision: %+v", result.Source)
	}
	sameAfter, _ := st.GetLearningTarget(same.ID)
	changedAfter, _ := st.GetLearningTarget(changed.ID)
	if sameAfter.SemanticVersion != 1 || sameAfter.StateRevision != 2 ||
		sameAfter.Status != TargetActive || sameAfter.SourceLocator != "p.10" {
		t.Fatalf("语义未变目标应保留 semantic_version: %+v", sameAfter)
	}
	if changedAfter.SemanticVersion != 2 || changedAfter.StateRevision != 2 ||
		changedAfter.Status != TargetNeedsReconfirm {
		t.Fatalf("语义变化目标应递增版本并标 needs_reconfirm: %+v", changedAfter)
	}
	if !reflect.DeepEqual(result.ChangedTargetIDs, []string{changed.ID}) {
		t.Fatalf("ChangedTargetIDs 异常: %+v", result.ChangedTargetIDs)
	}
	if len(result.UnchangedTargets) != 1 || result.UnchangedTargets[0].ID != same.ID {
		t.Fatalf("UnchangedTargets 异常: %+v", result.UnchangedTargets)
	}

	activityAfter, _ := st.GetActivity(activity.ID)
	itemAfter, _ := st.GetActivityItem(item.ID)
	attemptAfter, _ := st.GetAttempt(attempt.ID)
	evidenceAfter, _ := st.ListTargetEvidence(EvidenceFilter{})
	if !reflect.DeepEqual(activityBefore, activityAfter) ||
		!reflect.DeepEqual(itemBefore, itemAfter) ||
		!reflect.DeepEqual(attemptBefore, attemptAfter) ||
		!reflect.DeepEqual(evidenceBefore, evidenceAfter) {
		t.Fatalf("资料修订不得改写历史活动、题位、作答或证据")
	}
	weaknessAfter, _ := st.GetWeakness(weakness.ID)
	if !reflect.DeepEqual(weakness, weaknessAfter) {
		t.Fatalf("资料修订不得改写既有盲区: before=%+v after=%+v", weakness, weaknessAfter)
	}
}

func seedSourceTrace(t *testing.T, st *Store, label string) Source {
	t.Helper()
	src, err := st.SaveSource(Source{Title: "资料 " + label, SourceType: "markdown", Subject: "学科" + label})
	if err != nil {
		t.Fatalf("SaveSource(%s): %v", label, err)
	}
	kp, err := st.SaveKnowledgePoint(KnowledgePoint{SourceID: src.ID, Subject: src.Subject, Title: "目标 " + label, Enabled: true})
	if err != nil {
		t.Fatalf("SaveKnowledgePoint(%s): %v", label, err)
	}
	sess, err := st.CreateSession(Session{SourceID: src.ID, Subject: src.Subject, Title: "会话 " + label})
	if err != nil {
		t.Fatalf("CreateSession(%s): %v", label, err)
	}
	target := mustSaveTarget(t, st, LearningTarget{
		KPID: kp.ID, SourceID: src.ID, Subject: src.Subject, Title: "目标 " + label,
		ActionGoal: "执行 " + label, Conditions: []string{label},
	})
	activity, err := st.CreateActivity(Activity{
		SessionID: sess.ID, SourceID: src.ID, Subject: src.Subject, Title: "活动 " + label,
		Kind: ActivitySinglePractice, Mode: ModePractice,
	})
	if err != nil {
		t.Fatalf("CreateActivity(%s): %v", label, err)
	}
	item := mustSaveItem(t, st, ActivityItem{
		ActivityID: activity.ID, KPID: kp.ID, TargetID: target.ID, TargetSemanticVersion: 1, MaxScore: 1,
	})
	if err := st.FreezeActivity(activity.ID); err != nil {
		t.Fatalf("FreezeActivity(%s): %v", label, err)
	}
	attempt := mustCreateAttempt(t, st, Attempt{
		ActivityID: activity.ID, ItemID: item.ID, OpKey: "op-" + label, PayloadHash: "hash-" + label,
		RawAnswer: "回答 " + label, EffectiveAnswer: "回答 " + label,
	})
	if _, err := st.CommitAttemptGradingTx(GradingCommitInput{
		AttemptID: attempt.ID, GradingStatus: GradingGraded, EarnedScore: 1, Passed: true,
		Evidence: independentPassEvidence(target, kp),
	}); err != nil {
		t.Fatalf("CommitAttemptGradingTx(%s): %v", label, err)
	}
	if _, err := st.SaveErrorHypothesis(ErrorHypothesis{
		TargetID: target.ID, KPID: kp.ID, SourceAttemptID: attempt.ID,
		ActivityID: activity.ID, ItemID: item.ID, Description: "假设 " + label,
	}); err != nil {
		t.Fatalf("SaveErrorHypothesis(%s): %v", label, err)
	}
	if _, err := st.RecordHelpEvent(HelpEvent{
		SessionID: sess.ID, ActivityID: activity.ID, ItemID: item.ID, TargetID: target.ID,
		Stage: HelpDisplayed, RelevantToItem: true, TaintsIndependence: true,
	}); err != nil {
		t.Fatalf("RecordHelpEvent(%s): %v", label, err)
	}
	if _, err := st.CreateGradeAppeal(GradeAppeal{
		ActivityID: activity.ID, ItemID: item.ID, AttemptID: attempt.ID,
		DisputedSeqs: []int{1}, StudentReason: "申诉 " + label,
	}); err != nil {
		t.Fatalf("CreateGradeAppeal(%s): %v", label, err)
	}
	if _, err := st.SaveGroundingRecord(GroundingRecord{
		SessionID: sess.ID, ActivityID: activity.ID, ItemID: item.ID,
		Query: "查询 " + label, VerificationLevel: VerifySourceFound, Conclusion: "结论 " + label,
	}); err != nil {
		t.Fatalf("SaveGroundingRecord(%s): %v", label, err)
	}
	return src
}

func TestDeleteSourceCleansTutorTraceTables(t *testing.T) {
	st := openTestStore(t)
	sourceA := seedSourceTrace(t, st, "A")
	sourceB := seedSourceTrace(t, st, "B")
	if err := st.DeleteSource(sourceA.ID); err != nil {
		t.Fatalf("DeleteSource(A): %v", err)
	}
	if _, err := st.GetSource(sourceA.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("资料 A 应已删除: %v", err)
	}
	if _, err := st.GetSource(sourceB.ID); err != nil {
		t.Fatalf("资料 B 不应受影响: %v", err)
	}
	for _, table := range []string{
		"learning_targets", "activities", "activity_items", "attempts", "target_evidence",
		"error_hypotheses", "help_events", "grade_appeals", "grounding_records",
	} {
		var count int
		if err := st.db.QueryRow(`SELECT COUNT(1) FROM ` + table).Scan(&count); err != nil {
			t.Fatalf("统计 %s 失败: %v", table, err)
		}
		if count != 1 {
			t.Fatalf("DeleteSource 后 %s 应只保留资料 B 的 1 条，got=%d", table, count)
		}
	}
}

func TestHypothesisGroundingAndAppealFilters(t *testing.T) {
	st, src, kp, sess := newTutorBase(t)
	target := mustSaveTarget(t, st, LearningTarget{KPID: kp.ID, SourceID: src.ID, Title: "目标", ActionGoal: "行动"})
	activity, _ := st.CreateActivity(Activity{SessionID: sess.ID, SourceID: src.ID, Subject: src.Subject})
	item := mustSaveItem(t, st, ActivityItem{ActivityID: activity.ID, KPID: kp.ID, TargetID: target.ID})
	if err := st.FreezeActivity(activity.ID); err != nil {
		t.Fatalf("FreezeActivity: %v", err)
	}
	attempt := mustCreateAttempt(t, st, Attempt{ActivityID: activity.ID, ItemID: item.ID, OpKey: "h", PayloadHash: "p"})
	hypothesis, err := st.SaveErrorHypothesis(ErrorHypothesis{
		TargetID: target.ID, KPID: kp.ID, SourceAttemptID: attempt.ID,
		ActivityID: activity.ID, ItemID: item.ID, Description: "把全部五票都算进去了",
		StudentQuote: "五个我都数了",
	})
	if err != nil || hypothesis.Status != HypothesisProposed {
		t.Fatalf("SaveErrorHypothesis: %+v err=%v", hypothesis, err)
	}
	if err := st.UpdateErrorHypothesisStatus(hypothesis.ID, HypothesisConfirmed, "我确实数了五个", "对照题"); err != nil {
		t.Fatalf("UpdateErrorHypothesisStatus: %v", err)
	}
	gotHypothesis, _ := st.GetErrorHypothesis(hypothesis.ID)
	if gotHypothesis.Status != HypothesisConfirmed || gotHypothesis.StudentCorrection != "我确实数了五个" || gotHypothesis.ConfirmedBy != "对照题" {
		t.Fatalf("错因假设更新异常: %+v", gotHypothesis)
	}
	if list, _ := st.ListErrorHypotheses(HypothesisFilter{TargetID: target.ID, Status: HypothesisConfirmed}); len(list) != 1 {
		t.Fatalf("ListErrorHypotheses 过滤失败: %+v", list)
	}

	grounding, err := st.SaveGroundingRecord(GroundingRecord{
		SessionID: sess.ID, ActivityID: activity.ID, ItemID: item.ID,
		Query: "KNN K 值", VerificationLevel: VerifyMaterialDerived,
		Conclusion: "依据讲义", EvidenceJSON: `{"locator":"p.1"}`,
	})
	if err != nil || grounding.ID == "" {
		t.Fatalf("SaveGroundingRecord: %+v err=%v", grounding, err)
	}
	if list, _ := st.ListGroundingRecords(GroundingFilter{SessionID: sess.ID, VerificationLevel: VerifyMaterialDerived}); len(list) != 1 {
		t.Fatalf("ListGroundingRecords 过滤失败: %+v", list)
	}
	appeal, err := st.CreateGradeAppeal(GradeAppeal{
		ActivityID: activity.ID, ItemID: item.ID, AttemptID: attempt.ID,
		DisputedSeqs: []int{1, 2}, StudentReason: "复核请求",
	})
	if err != nil || len(appeal.DisputedSeqs) != 2 || appeal.Status != AppealPending {
		t.Fatalf("CreateGradeAppeal: %+v err=%v", appeal, err)
	}
	if list, _ := st.ListGradeAppeals(AppealFilter{ActivityID: activity.ID, Status: AppealPending}); len(list) != 1 {
		t.Fatalf("ListGradeAppeals 过滤失败: %+v", list)
	}
	raw, err := json.Marshal(appeal)
	if err != nil || len(raw) == 0 {
		t.Fatalf("新类型 JSON 序列化失败: %v", err)
	}
}
