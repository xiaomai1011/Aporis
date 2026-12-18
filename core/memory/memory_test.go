package memory

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:) 失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestOpenIdempotentAndParentDir(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "nested", "deep", "memory.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("首次打开失败: %v", err)
	}
	if _, err := st.SaveSource(Source{Title: "资料", Subject: "网络"}); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("关闭失败: %v", err)
	}

	st2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("二次打开失败: %v", err)
	}
	defer st2.Close()
	var count int
	if err := st2.db.QueryRow(`SELECT COUNT(1) FROM schema_migrations WHERE version = 1`).Scan(&count); err != nil {
		t.Fatalf("查询迁移表失败: %v", err)
	}
	if count != 1 {
		t.Fatalf("迁移版本记录应唯一，got=%d", count)
	}
	sources, err := st2.ListSources("")
	if err != nil || len(sources) != 1 {
		t.Fatalf("二次打开后数据丢失: len=%d err=%v", len(sources), err)
	}
	var fk int
	if err := st2.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign_keys 未开启: fk=%d err=%v", fk, err)
	}
}

func TestSourceChunkKPRubricAndCascade(t *testing.T) {
	st := openTestStore(t)

	src, err := st.SaveSource(Source{
		Title: "计算机网络讲义", SourceType: "markdown", OriginPath: "notes/net.md",
		ContentHash: "hash1", Subject: "计算机网络", MetadataJSON: `{"pages":2}`,
	})
	if err != nil || src.ID == "" || src.Revision != 1 || src.CreatedAt.IsZero() {
		t.Fatalf("SaveSource 新记录异常: %+v err=%v", src, err)
	}
	created := src.CreatedAt
	src2, err := st.SaveSource(Source{
		ID: src.ID, Title: "计算机网络讲义（修订）", Subject: "计算机网络", ContentHash: "hash2",
	})
	if err != nil {
		t.Fatalf("SaveSource 更新失败: %v", err)
	}
	if src2.Revision != 2 {
		t.Fatalf("revision 应递增到 2，got=%d", src2.Revision)
	}
	if !src2.CreatedAt.Equal(created) {
		t.Fatalf("created_at 应保留")
	}
	gotSrc, err := st.GetSource(src.ID)
	if err != nil || gotSrc.Title != "计算机网络讲义（修订）" {
		t.Fatalf("GetSource 异常: %+v err=%v", gotSrc, err)
	}
	if list, err := st.ListSources("计算机网络"); err != nil || len(list) != 1 {
		t.Fatalf("ListSources 过滤失败: len=%d err=%v", len(list), err)
	}
	if list, err := st.ListSources("其他"); err != nil || len(list) != 0 {
		t.Fatalf("ListSources 空过滤异常: len=%d err=%v", len(list), err)
	}

	if err := st.SaveChunks(src.ID, []Chunk{
		{Seq: 1, Heading: "TCP", Content: "TCP 三次握手"},
		{Seq: 2, Heading: "UDP", Content: "UDP 无连接"},
	}); err != nil {
		t.Fatalf("SaveChunks 失败: %v", err)
	}
	chunks, err := st.ListChunks(src.ID)
	if err != nil || len(chunks) != 2 || chunks[0].ByteLen == 0 {
		t.Fatalf("ListChunks 异常: len=%d err=%v", len(chunks), err)
	}
	if err := st.SaveChunks(src.ID, []Chunk{{Seq: 1, Heading: "TCP", Content: "替换后的内容"}}); err != nil {
		t.Fatalf("SaveChunks 替换失败: %v", err)
	}
	chunks, _ = st.ListChunks(src.ID)
	if len(chunks) != 1 || chunks[0].Content != "替换后的内容" {
		t.Fatalf("chunks 未事务替换: %+v", chunks)
	}

	kp, err := st.SaveKnowledgePoint(KnowledgePoint{
		SourceID: src.ID, ChunkID: chunks[0].ID, Subject: "计算机网络",
		Title: "TCP 三次握手", Summary: "SYN/SYN-ACK/ACK", SourceLocator: "p.1",
		Status: StatusUntested, Enabled: true,
	})
	if err != nil || kp.ID == "" || kp.Revision != 1 {
		t.Fatalf("SaveKnowledgePoint 失败: %+v err=%v", kp, err)
	}
	if err := st.ReplaceRubricItems(kp.ID, []RubricItem{
		{Seq: 1, Criterion: "说出 SYN", Weight: 1, MustHit: true},
		{Seq: 2, Criterion: "说出 ACK", Weight: 2},
	}); err != nil {
		t.Fatalf("ReplaceRubricItems 失败: %v", err)
	}
	items, err := st.ListRubricItems(kp.ID)
	if err != nil || len(items) != 2 || !items[0].MustHit || items[1].Weight != 2 {
		t.Fatalf("ListRubricItems 异常: %+v err=%v", items, err)
	}
	// 替换 rubric
	if err := st.ReplaceRubricItems(kp.ID, []RubricItem{{Seq: 1, Criterion: "新细则", Weight: 3}}); err != nil {
		t.Fatalf("ReplaceRubricItems 二次失败: %v", err)
	}
	items, _ = st.ListRubricItems(kp.ID)
	if len(items) != 1 || items[0].Criterion != "新细则" {
		t.Fatalf("rubric 未事务替换: %+v", items)
	}

	if err := st.UpdateKnowledgePointStatus(kp.ID, StatusManualMastered, true, "自认为已掌握"); err != nil {
		t.Fatalf("手动改判失败: %v", err)
	}
	updated, err := st.GetKnowledgePoint(kp.ID)
	if err != nil || updated.Status != StatusManualMastered || !updated.ManualOverride || updated.ManualReason != "自认为已掌握" || updated.Revision != 2 {
		t.Fatalf("手动改判结果异常: %+v err=%v", updated, err)
	}
	if err := st.UpdateKnowledgePointStatus(kp.ID, MasteryStatus("bogus"), true, "x"); err == nil {
		t.Fatalf("非法状态应被拒绝")
	}
	if _, err := st.SaveKnowledgePoint(KnowledgePoint{SourceID: src.ID, Status: MasteryStatus("bogus")}); err == nil {
		t.Fatalf("SaveKnowledgePoint 非法状态应被拒绝")
	}
	if !ValidMasteryStatus(StatusUntested) || ValidMasteryStatus("x") {
		t.Fatalf("ValidMasteryStatus 异常")
	}

	list, err := st.ListKnowledgePoints(KPFilter{SourceID: src.ID, Subject: "计算机网络", Status: StatusManualMastered, OnlyEnabled: true})
	if err != nil || len(list) != 1 {
		t.Fatalf("ListKnowledgePoints 过滤失败: len=%d err=%v", len(list), err)
	}
	if list, _ := st.ListKnowledgePoints(KPFilter{Status: StatusMastered}); len(list) != 0 {
		t.Fatalf("状态过滤不应命中: %+v", list)
	}

	// 外键级联：删除 source 后 chunks / KP / rubric 均被清理
	if _, err := st.db.Exec(`DELETE FROM sources WHERE id = ?`, src.ID); err != nil {
		t.Fatalf("删除 source 失败: %v", err)
	}
	if _, err := st.GetKnowledgePoint(kp.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("KP 应被级联删除: %v", err)
	}
	if items, _ := st.ListRubricItems(kp.ID); len(items) != 0 {
		t.Fatalf("rubric 应被级联删除: %+v", items)
	}
	if chunks, _ := st.ListChunks(src.ID); len(chunks) != 0 {
		t.Fatalf("chunks 应被级联删除: %+v", chunks)
	}
}

func TestDeleteKnowledgePointCascadeAndNotFound(t *testing.T) {
	st := openTestStore(t)
	src, err := st.SaveSource(Source{Title: "数据库", Subject: "数据库"})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	kp, err := st.SaveKnowledgePoint(KnowledgePoint{SourceID: src.ID, Subject: "数据库", Title: "事务隔离级别", Enabled: true})
	if err != nil {
		t.Fatalf("SaveKnowledgePoint: %v", err)
	}
	keep, err := st.SaveKnowledgePoint(KnowledgePoint{SourceID: src.ID, Subject: "数据库", Title: "索引", Enabled: true})
	if err != nil {
		t.Fatalf("SaveKnowledgePoint(keep): %v", err)
	}
	if err := st.ReplaceRubricItems(kp.ID, []RubricItem{{Seq: 1, Criterion: "说出四种隔离级别", Weight: 1, MustHit: true}}); err != nil {
		t.Fatalf("ReplaceRubricItems: %v", err)
	}
	if _, err := st.RecordWeakness(Weakness{KPID: kp.ID, SourceID: src.ID, Subject: "数据库", Title: "事务隔离级别", Reason: "混淆幻读"}); err != nil {
		t.Fatalf("RecordWeakness: %v", err)
	}

	if err := st.DeleteKnowledgePoint(kp.ID); err != nil {
		t.Fatalf("DeleteKnowledgePoint: %v", err)
	}
	if _, err := st.GetKnowledgePoint(kp.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("删除后知识点应不存在: %v", err)
	}
	if items, err := st.ListRubricItems(kp.ID); err != nil || len(items) != 0 {
		t.Fatalf("rubric_items 应级联清理: %+v err=%v", items, err)
	}
	if weaknesses, err := st.ListWeaknesses(WeaknessFilter{KPID: kp.ID}); err != nil || len(weaknesses) != 0 {
		t.Fatalf("weaknesses 应级联清理: %+v err=%v", weaknesses, err)
	}
	if got, err := st.GetKnowledgePoint(keep.ID); err != nil || got.ID != keep.ID {
		t.Fatalf("其他知识点不应受影响: %+v err=%v", got, err)
	}
	if err := st.DeleteKnowledgePoint("missing-kp"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("删除不存在知识点应返回 ErrNoRows: %v", err)
	}
}

func TestDeleteSourceCascadesQuickRefSessionsEvents(t *testing.T) {
	st := openTestStore(t)
	srcA, err := st.SaveSource(Source{Title: "资料 A", Subject: "网络"})
	if err != nil {
		t.Fatalf("SaveSource A: %v", err)
	}
	srcB, err := st.SaveSource(Source{Title: "资料 B", Subject: "网络"})
	if err != nil {
		t.Fatalf("SaveSource B: %v", err)
	}
	kpA, _ := st.SaveKnowledgePoint(KnowledgePoint{SourceID: srcA.ID, Subject: "网络", Title: "TCP 握手", Enabled: true})
	kpB, _ := st.SaveKnowledgePoint(KnowledgePoint{SourceID: srcB.ID, Subject: "网络", Title: "UDP", Enabled: true})

	cardA, err := st.SaveQuickRefCard(QuickRefCard{SourceID: srcA.ID, KPID: kpA.ID, Subject: "网络", Title: "握手卡片", Summary: "三次握手 A"})
	if err != nil {
		t.Fatalf("SaveQuickRefCard A: %v", err)
	}
	cardB, err := st.SaveQuickRefCard(QuickRefCard{SourceID: srcB.ID, KPID: kpB.ID, Subject: "网络", Title: "保留卡片", Summary: "无连接 B"})
	if err != nil {
		t.Fatalf("SaveQuickRefCard B: %v", err)
	}

	sessA, err := st.CreateSession(Session{Subject: "网络", SourceID: srcA.ID, Title: "A 会话"})
	if err != nil {
		t.Fatalf("CreateSession A: %v", err)
	}
	sessB, err := st.CreateSession(Session{Subject: "网络", SourceID: srcB.ID, Title: "B 会话"})
	if err != nil {
		t.Fatalf("CreateSession B: %v", err)
	}
	if _, err := st.AppendEvent(Event{SessionID: sessA.ID, EventType: "ask_question"}); err != nil {
		t.Fatalf("AppendEvent A-session: %v", err)
	}
	if _, err := st.AppendEvent(Event{KPID: kpA.ID, EventType: "grade"}); err != nil {
		t.Fatalf("AppendEvent A-kp: %v", err)
	}
	evB, err := st.AppendEvent(Event{SessionID: sessB.ID, KPID: kpB.ID, EventType: "ask_question"})
	if err != nil {
		t.Fatalf("AppendEvent B: %v", err)
	}

	if err := st.DeleteSource(srcA.ID); err != nil {
		t.Fatalf("DeleteSource A: %v", err)
	}

	if _, err := st.GetSource(srcA.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("资料 A 应已删除: %v", err)
	}
	if _, err := st.GetSource(srcB.ID); err != nil {
		t.Fatalf("资料 B 不应受影响: %v", err)
	}
	if _, err := st.GetKnowledgePoint(kpA.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("资料 A 的考点应级联删除: %v", err)
	}
	if _, err := st.GetKnowledgePoint(kpB.ID); err != nil {
		t.Fatalf("资料 B 的考点不应受影响: %v", err)
	}
	if _, err := st.GetQuickRefCard(cardA.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("资料 A 的速查卡应删除: %v", err)
	}
	if _, err := st.GetQuickRefCard(cardB.ID); err != nil {
		t.Fatalf("资料 B 的速查卡不应受影响: %v", err)
	}
	var ftsA int
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM quickref_fts WHERE card_id = ?`, cardA.ID).Scan(&ftsA); err != nil || ftsA != 0 {
		t.Fatalf("资料 A 的 FTS 索引应清空: count=%d err=%v", ftsA, err)
	}
	if res, err := st.SearchQuickRef("握手卡片", "", "", 10); err != nil || len(res) != 0 {
		t.Fatalf("已删资料速查卡不应被检索到: %+v err=%v", res, err)
	}
	if res, err := st.SearchQuickRef("保留卡片", "", "", 10); err != nil || len(res) != 1 || res[0].ID != cardB.ID {
		t.Fatalf("另一份资料速查卡应可检索: %+v err=%v", res, err)
	}
	if _, err := st.GetSession(sessA.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("资料 A 的会话应删除: %v", err)
	}
	if sessions, err := st.ListSessions(""); err != nil || len(sessions) != 1 || sessions[0].ID != sessB.ID {
		t.Fatalf("会话列表应只剩资料 B: %+v err=%v", sessions, err)
	}
	if events, err := st.ListEvents(sessA.ID, 0); err != nil || len(events) != 0 {
		t.Fatalf("资料 A 会话事件应清空: %+v err=%v", events, err)
	}
	allEvents, err := st.ListEvents("", 0)
	if err != nil || len(allEvents) != 1 || allEvents[0].ID != evB.ID {
		t.Fatalf("事件应只剩资料 B 的一条: %+v err=%v", allEvents, err)
	}
	if err := st.DeleteSource("missing-source"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("删除不存在资料应返回 ErrNoRows: %v", err)
	}
}

func TestDeleteKnowledgePointCascadesQuickRefAndEvents(t *testing.T) {
	st := openTestStore(t)
	src, err := st.SaveSource(Source{Title: "数据库", Subject: "数据库"})
	if err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	kp1, _ := st.SaveKnowledgePoint(KnowledgePoint{SourceID: src.ID, Subject: "数据库", Title: "隔离级别", Enabled: true})
	kp2, _ := st.SaveKnowledgePoint(KnowledgePoint{SourceID: src.ID, Subject: "数据库", Title: "索引", Enabled: true})
	card1, err := st.SaveQuickRefCard(QuickRefCard{SourceID: src.ID, KPID: kp1.ID, Subject: "数据库", Title: "隔离级别速查", Summary: "脏读幻读"})
	if err != nil {
		t.Fatalf("SaveQuickRefCard kp1: %v", err)
	}
	card2, err := st.SaveQuickRefCard(QuickRefCard{SourceID: src.ID, KPID: kp2.ID, Subject: "数据库", Title: "索引速查", Summary: "B+ 树"})
	if err != nil {
		t.Fatalf("SaveQuickRefCard kp2: %v", err)
	}
	if _, err := st.AppendEvent(Event{KPID: kp1.ID, EventType: "grade"}); err != nil {
		t.Fatalf("AppendEvent kp1: %v", err)
	}
	keepEv, err := st.AppendEvent(Event{KPID: kp2.ID, EventType: "grade"})
	if err != nil {
		t.Fatalf("AppendEvent kp2: %v", err)
	}

	if err := st.DeleteKnowledgePoint(kp1.ID); err != nil {
		t.Fatalf("DeleteKnowledgePoint kp1: %v", err)
	}
	if _, err := st.GetQuickRefCard(card1.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("考点 1 的速查卡应删除: %v", err)
	}
	var ftsCount int
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM quickref_fts WHERE card_id = ?`, card1.ID).Scan(&ftsCount); err != nil || ftsCount != 0 {
		t.Fatalf("考点 1 的 FTS 索引应清空: count=%d err=%v", ftsCount, err)
	}
	if res, err := st.SearchQuickRef("隔离级别速查", "", "", 10); err != nil || len(res) != 0 {
		t.Fatalf("已删考点的速查卡不应被检索到: %+v err=%v", res, err)
	}
	if _, err := st.GetQuickRefCard(card2.ID); err != nil {
		t.Fatalf("另一考点的速查卡不应受影响: %v", err)
	}
	events, err := st.ListEvents("", 0)
	if err != nil || len(events) != 1 || events[0].ID != keepEv.ID {
		t.Fatalf("事件应只剩另一考点的一条: %+v err=%v", events, err)
	}
	if err := st.DeleteKnowledgePoint("missing-kp"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("删除不存在考点应返回 ErrNoRows: %v", err)
	}
}

func TestWeaknessLifecycleAndMarkdownSync(t *testing.T) {
	st := openTestStore(t)
	baseDir := t.TempDir()

	src, _ := st.SaveSource(Source{Title: "操作系统", Subject: "操作系统"})
	kp1, _ := st.SaveKnowledgePoint(KnowledgePoint{SourceID: src.ID, Subject: "操作系统", Title: "死锁条件", Enabled: true})
	kp2, _ := st.SaveKnowledgePoint(KnowledgePoint{SourceID: src.ID, Subject: "操作系统", Title: "银行家算法", Enabled: true})

	sess, err := st.CreateSession(Session{Mode: SessionStudy, Subject: "操作系统", SourceID: src.ID, Title: "OS 第一章"})
	if err != nil || sess.ID == "" || sess.Status != SessionActive {
		t.Fatalf("CreateSession 异常: %+v err=%v", sess, err)
	}
	w1, err := st.RecordWeakness(Weakness{
		KPID: kp1.ID, SessionID: sess.ID, SourceID: src.ID, Subject: "操作系统",
		Title: "死锁条件", Reason: "互斥条件答漏", HintLevelUsed: 2, Notes: "需复述四个条件",
	})
	if err != nil || w1.Status != WeaknessActive {
		t.Fatalf("RecordWeakness 失败: %+v err=%v", w1, err)
	}
	w2, _ := st.RecordWeakness(Weakness{
		KPID: kp2.ID, SessionID: sess.ID, SourceID: src.ID, Subject: "操作系统",
		Title: "银行家算法", Reason: "安全序列计算错误", HintLevelUsed: 3, GaveUp: true,
	})

	docPath, err := st.SyncSessionWeaknessDoc(baseDir, sess.ID)
	if err != nil {
		t.Fatalf("SyncSessionWeaknessDoc 失败: %v", err)
	}
	wantPath := filepath.Join(baseDir, "weaknesses", "操作系统", sess.ID+".md")
	if docPath != wantPath {
		t.Fatalf("文档路径不符: got=%s want=%s", docPath, wantPath)
	}
	data, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("读取盲区文档失败: %v", err)
	}
	text := string(data)
	for _, needle := range []string{"OS 第一章", "操作系统", "死锁条件", "互斥条件答漏", "提示等级：2", "银行家算法", "需复述四个条件", "是否放弃：是"} {
		if !strings.Contains(text, needle) {
			t.Fatalf("盲区文档缺少 %q:\n%s", needle, text)
		}
	}
	gotSess, _ := st.GetSession(sess.ID)
	if gotSess.WeaknessDocPath != docPath {
		t.Fatalf("session.weakness_doc_path 未更新: %q", gotSess.WeaknessDocPath)
	}

	// 单点复测掌握：resolve w1，归档保留但 active 列表不再返回
	retest, _ := st.CreateSession(Session{Mode: SessionWeaknessRetest, Subject: "操作系统", TargetKPID: kp1.ID, Title: "死锁复测"})
	if err := st.ResolveWeakness(w1.ID, retest.ID); err != nil {
		t.Fatalf("ResolveWeakness 失败: %v", err)
	}
	active, _ := st.ListWeaknesses(WeaknessFilter{SessionID: sess.ID, Status: WeaknessActive})
	if len(active) != 1 || active[0].ID != w2.ID {
		t.Fatalf("active 列表应只剩 w2: %+v", active)
	}
	archived, err := st.GetWeakness(w1.ID)
	if err != nil {
		t.Fatalf("已解决盲区不应被物理删除: %v", err)
	}
	if archived.Status != WeaknessResolved || archived.ResolvedSessionID != retest.ID || archived.ResolvedAt == nil {
		t.Fatalf("归档字段异常: %+v", archived)
	}

	// 重新同步：文档移除已掌握条目，保留剩余 active 条目
	if _, err := st.SyncSessionWeaknessDoc(baseDir, sess.ID); err != nil {
		t.Fatalf("二次同步失败: %v", err)
	}
	data, _ = os.ReadFile(docPath)
	text = string(data)
	if strings.Contains(text, "死锁条件") || !strings.Contains(text, "银行家算法") {
		t.Fatalf("二次同步内容异常:\n%s", text)
	}

	// 通过 KP 批量归档剩余 active 盲区，active 归零
	n, err := st.ResolveActiveWeaknessesByKP(kp2.ID, retest.ID)
	if err != nil || n != 1 {
		t.Fatalf("ResolveActiveWeaknessesByKP 异常: n=%d err=%v", n, err)
	}
	if active, _ := st.ListWeaknesses(WeaknessFilter{SessionID: sess.ID, Status: WeaknessActive}); len(active) != 0 {
		t.Fatalf("active 应为空: %+v", active)
	}
	if resolved, _ := st.ListWeaknesses(WeaknessFilter{SessionID: sess.ID, Status: WeaknessResolved}); len(resolved) != 2 {
		t.Fatalf("SQLite 应保留 2 条 resolved 归档: %d", len(resolved))
	}

	// 归零后同步：删除 Markdown 文档、置空路径、返回空串
	path, err := st.SyncSessionWeaknessDoc(baseDir, sess.ID)
	if err != nil || path != "" {
		t.Fatalf("归零同步应返回空路径: path=%q err=%v", path, err)
	}
	if _, err := os.Stat(docPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("归零后盲区文档应被删除: %v", err)
	}
	gotSess, _ = st.GetSession(sess.ID)
	if gotSess.WeaknessDocPath != "" {
		t.Fatalf("weakness_doc_path 应置空: %q", gotSess.WeaknessDocPath)
	}
	// 再次同步应幂等（不报错）
	if path, err := st.SyncSessionWeaknessDoc(baseDir, sess.ID); err != nil || path != "" {
		t.Fatalf("幂等归零同步失败: path=%q err=%v", path, err)
	}

	// 学科列表、会话状态与事件
	subjects, err := st.ListWeaknessSubjects()
	if err != nil || len(subjects) != 1 || subjects[0] != "操作系统" {
		t.Fatalf("ListWeaknessSubjects 异常: %+v err=%v", subjects, err)
	}
	if err := st.CompleteSession(sess.ID); err != nil {
		t.Fatalf("CompleteSession 失败: %v", err)
	}
	gotSess, _ = st.GetSession(sess.ID)
	if gotSess.Status != SessionCompleted {
		t.Fatalf("会话状态应为 completed: %q", gotSess.Status)
	}
	if list, _ := st.ListSessions("操作系统"); len(list) != 2 {
		t.Fatalf("ListSessions 过滤异常: len=%d", len(list))
	}

	ev, err := st.AppendEvent(Event{SessionID: sess.ID, KPID: kp1.ID, EventType: "weakness_resolved", PayloadJSON: `{"ok":true}`})
	if err != nil || ev.ID == "" {
		t.Fatalf("AppendEvent 失败: %+v err=%v", ev, err)
	}
	_, _ = st.AppendEvent(Event{SessionID: sess.ID, EventType: "session_completed"})
	events, err := st.ListEvents(sess.ID, 1)
	if err != nil || len(events) != 1 || events[0].EventType != "weakness_resolved" {
		t.Fatalf("ListEvents limit 异常: %+v err=%v", events, err)
	}
	if all, _ := st.ListEvents("", 0); len(all) != 2 {
		t.Fatalf("ListEvents 全部异常: len=%d", len(all))
	}
}

func TestQuickRefSearchAndExport(t *testing.T) {
	st := openTestStore(t)
	baseDir := t.TempDir()

	c1, err := st.SaveQuickRefCard(QuickRefCard{
		SourceID: "src-net", Subject: "计算机网络", Title: "TCP handshake 与网络分层",
		Summary:     "三次握手建立可靠连接，network layer 负责路由",
		Pitfalls:    "把 SYN 与 ACK 顺序记反",
		Comparisons: "TCP vs UDP",
		Citations:   []Citation{{SourceID: "src-net", Label: "计算机网络讲义", Locator: "p.12", URL: "https://example.com/net"}},
	})
	if err != nil || c1.ID == "" || c1.Revision != 1 {
		t.Fatalf("SaveQuickRefCard c1 失败: %+v err=%v", c1, err)
	}
	c2, _ := st.SaveQuickRefCard(QuickRefCard{
		SourceID: "src-ds", Subject: "数据结构", Title: "栈与队列",
		Summary: "栈后进先出 LIFO，队列先进先出 FIFO", Pitfalls: "栈溢出与下溢", Comparisons: "栈 vs 堆",
	})
	c3, _ := st.SaveQuickRefCard(QuickRefCard{
		SourceID: "src-os", Subject: "操作系统", Title: "死锁",
		Summary: "互斥、占有并等待、不可抢占、循环等待", Pitfalls: "忽略资源分配图", Comparisons: "死锁 vs 活锁",
	})

	// 英文 FTS5 搜索
	res, err := st.SearchQuickRef("handshake", "", "", 10)
	if err != nil || len(res) != 1 || res[0].ID != c1.ID {
		t.Fatalf("英文 FTS 搜索异常: %+v err=%v", res, err)
	}
	res, err = st.SearchQuickRef("LIFO", "", "", 10)
	if err != nil || len(res) != 1 || res[0].ID != c2.ID {
		t.Fatalf("英文摘要 FTS 搜索异常: %+v err=%v", res, err)
	}

	// 中文短词子串兜底
	res, err = st.SearchQuickRef("网络", "", "", 10)
	if err != nil || len(res) != 1 || res[0].ID != c1.ID {
		t.Fatalf("中文短词“网络”搜索异常: %+v err=%v", res, err)
	}
	res, err = st.SearchQuickRef("栈", "", "", 10)
	if err != nil || len(res) != 1 || res[0].ID != c2.ID {
		t.Fatalf("中文单字“栈”搜索异常: %+v err=%v", res, err)
	}
	res, err = st.SearchQuickRef("死锁", "", "", 10)
	if err != nil || len(res) != 1 || res[0].ID != c3.ID {
		t.Fatalf("中文“死锁”搜索异常: %+v err=%v", res, err)
	}
	// 引号/特殊字符不应导致 FTS 语法错误
	res, err = st.SearchQuickRef(`"SYN" OR`, "", "", 10)
	if err != nil {
		t.Fatalf("特殊字符搜索不应报错: %v", err)
	}
	_ = res

	// 学科与来源过滤
	if res, _ := st.SearchQuickRef("栈", "操作系统", "", 10); len(res) != 0 {
		t.Fatalf("学科过滤应无结果: %+v", res)
	}
	if res, _ := st.SearchQuickRef("", "数据结构", "", 10); len(res) != 1 || res[0].ID != c2.ID {
		t.Fatalf("空查询学科过滤异常: %+v", res)
	}
	if res, _ := st.SearchQuickRef("网络", "", "src-os", 10); len(res) != 0 {
		t.Fatalf("来源过滤应无结果: %+v", res)
	}
	if res, _ := st.SearchQuickRef("网络", "计算机网络", "src-net", 10); len(res) != 1 || res[0].ID != c1.ID {
		t.Fatalf("组合过滤异常: %+v", res)
	}
	if res, _ := st.SearchQuickRef("", "", "", 2); len(res) != 2 {
		t.Fatalf("limit 未生效: len=%d", len(res))
	}

	// 更新速查卡：revision 递增且 FTS 同步刷新
	c1u := c1
	c1u.Summary = "更新后的可靠传输说明 QUIC"
	c1u.Citations = []Citation{{SourceID: "src-net", Label: "讲义", Locator: "p.20", URL: "https://example.com/net2"}}
	updated, err := st.SaveQuickRefCard(c1u)
	if err != nil || updated.Revision != 2 {
		t.Fatalf("更新速查卡异常: %+v err=%v", updated, err)
	}
	if res, _ := st.SearchQuickRef("QUIC", "", "", 10); len(res) != 1 || res[0].ID != c1.ID {
		t.Fatalf("更新后 FTS 未刷新: %+v", res)
	}
	if res, _ := st.SearchQuickRef("handshake", "", "", 10); len(res) != 1 {
		t.Fatalf("更新后旧标题词仍应命中: %+v", res)
	}
	got, err := st.GetQuickRefCard(c1.ID)
	if err != nil || len(got.Citations) != 1 || got.Citations[0].URL != "https://example.com/net2" || got.Revision != 2 {
		t.Fatalf("GetQuickRefCard 异常: %+v err=%v", got, err)
	}

	// Markdown 导出（Obsidian 兼容 frontmatter）
	exportCard := got
	exportCard.Subject = `../计算机网络:协议?`
	docPath, err := st.ExportQuickRefDoc(baseDir, exportCard)
	if err != nil {
		t.Fatalf("ExportQuickRefDoc 失败: %v", err)
	}
	rel, err := filepath.Rel(baseDir, docPath)
	if err != nil || strings.HasPrefix(rel, "..") || strings.Contains(rel, "..") {
		t.Fatalf("导出路径逃逸: %s", docPath)
	}
	if !strings.HasPrefix(docPath, filepath.Join(baseDir, "quickref")) {
		t.Fatalf("导出路径不在 quickref 下: %s", docPath)
	}
	data, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("读取导出文档失败: %v", err)
	}
	md := string(data)
	for _, needle := range []string{
		"---", "id:", "subject:", "source_id:", "revision: 2", "updated_at:",
		"# TCP handshake 与网络分层", "## 核心定义", "QUIC", "## 常见坑点",
		"SYN 与 ACK", "## 易混对比", "TCP vs UDP", "## 参考来源",
		"https://example.com/net2", "p.20",
	} {
		if !strings.Contains(md, needle) {
			t.Fatalf("导出文档缺少 %q:\n%s", needle, md)
		}
	}

	// 删除速查卡并同步删除 FTS
	if err := st.DeleteQuickRefCard(c2.ID); err != nil {
		t.Fatalf("DeleteQuickRefCard 失败: %v", err)
	}
	if _, err := st.GetQuickRefCard(c2.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("删除后仍可读取: %v", err)
	}
	if res, _ := st.SearchQuickRef("LIFO", "", "", 10); len(res) != 0 {
		t.Fatalf("删除后 FTS 仍命中: %+v", res)
	}
	if res, _ := st.SearchQuickRef("栈", "", "", 10); len(res) != 0 {
		t.Fatalf("删除后 LIKE 仍命中: %+v", res)
	}
	if err := st.DeleteQuickRefCard("missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("删除不存在卡片应返回 ErrNoRows: %v", err)
	}
}

func TestSanitizeSegmentAndPathSafety(t *testing.T) {
	cases := map[string]string{
		"":                    "uncategorized",
		"   ":                 "uncategorized",
		"..":                  "uncategorized",
		"../":                 "uncategorized",
		`..\..\etc\passwd`:    "etcpasswd",
		`a<b>c:d"e/f\g|h?i*j`: "abcdefghij",
		"  .隐藏..  ":           "隐藏",
		"网络\x00协议\n":          "网络协议",
		"正常学科":                "正常学科",
		"CON":                 "_CON",
		"nul":                 "_nul",
		"COM1":                "_COM1",
		"lpt9.txt":            "_lpt9.txt",
		"CONSOLE":             "CONSOLE",
	}
	for in, want := range cases {
		got := sanitizeSegment(in)
		if got != want {
			t.Errorf("sanitizeSegment(%q) = %q, want %q", in, got, want)
		}
		if strings.ContainsAny(got, `<>:"/\|?*`) || strings.Contains(got, "..") {
			t.Errorf("sanitizeSegment(%q) 仍含危险字符: %q", in, got)
		}
		if got == "" {
			t.Errorf("sanitizeSegment(%q) 不应为空", in)
		}
	}

	// 原子覆盖写入：目标已存在时覆盖成功且无残留临时文件
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "file.md")
	if err := writeFileAtomic(p, []byte("first")); err != nil {
		t.Fatalf("首次原子写入失败: %v", err)
	}
	if err := writeFileAtomic(p, []byte("second")); err != nil {
		t.Fatalf("覆盖原子写入失败: %v", err)
	}
	data, _ := os.ReadFile(p)
	if string(data) != "second" {
		t.Fatalf("覆盖内容不符: %q", string(data))
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	if len(entries) != 1 || entries[0].Name() != "file.md" {
		t.Fatalf("存在临时文件残留: %+v", entries)
	}

	// 通过 Store 使用恶意 session subject 时路径仍被限制在 baseDir 内
	st := openTestStore(t)
	base := t.TempDir()
	src, _ := st.SaveSource(Source{Subject: "安全"})
	kp, _ := st.SaveKnowledgePoint(KnowledgePoint{SourceID: src.ID, Subject: "安全", Title: "点", Enabled: true})
	sess, _ := st.CreateSession(Session{Subject: `../../etc:passwd*`, Title: "穿越测试"})
	_, _ = st.RecordWeakness(Weakness{KPID: kp.ID, SessionID: sess.ID, Subject: sess.Subject, Title: "盲点", Reason: "原因"})
	doc, err := st.SyncSessionWeaknessDoc(base, sess.ID)
	if err != nil {
		t.Fatalf("同步恶意学科文档失败: %v", err)
	}
	rel, err := filepath.Rel(base, doc)
	if err != nil || strings.HasPrefix(rel, "..") || strings.Contains(rel, "..") {
		t.Fatalf("盲区文档路径逃逸: %s", doc)
	}
	if !strings.HasPrefix(doc, filepath.Join(base, "weaknesses")) {
		t.Fatalf("盲区文档不在 weaknesses 下: %s", doc)
	}
}

func TestWeaknessDocStaleAndExternalPathSafety(t *testing.T) {
	st := openTestStore(t)
	base := t.TempDir()

	src, _ := st.SaveSource(Source{Subject: "操作系统"})
	kp, _ := st.SaveKnowledgePoint(KnowledgePoint{SourceID: src.ID, Subject: "操作系统", Title: "死锁", Enabled: true})
	sess, _ := st.CreateSession(Session{Subject: "操作系统", Title: "盲区会话"})
	_, _ = st.RecordWeakness(Weakness{KPID: kp.ID, SessionID: sess.ID, Subject: "操作系统", Title: "死锁", Reason: "原因"})

	oldDoc, err := st.SyncSessionWeaknessDoc(base, sess.ID)
	if err != nil {
		t.Fatalf("首次同步失败: %v", err)
	}

	// 学科变更后重新同步：旧路径文件应被清理，新路径存在
	if _, err := st.db.Exec(`UPDATE sessions SET subject = ? WHERE id = ?`, "数据结构", sess.ID); err != nil {
		t.Fatalf("更新学科失败: %v", err)
	}
	newDoc, err := st.SyncSessionWeaknessDoc(base, sess.ID)
	if err != nil {
		t.Fatalf("学科变更后同步失败: %v", err)
	}
	if newDoc == oldDoc {
		t.Fatalf("学科变更后路径应变化: %s", newDoc)
	}
	if _, err := os.Stat(oldDoc); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("旧盲区文档应被清理: %v", err)
	}
	if _, err := os.Stat(newDoc); err != nil {
		t.Fatalf("新盲区文档应存在: %v", err)
	}

	// weakness_doc_path 被异常指向 baseDir 外部时，归零同步绝不删除外部文件
	externalDir := t.TempDir()
	external := filepath.Join(externalDir, "outside.md")
	if err := os.WriteFile(external, []byte("外部文件"), 0o644); err != nil {
		t.Fatalf("写入外部文件失败: %v", err)
	}
	if err := st.UpdateSessionWeaknessDocPath(sess.ID, external); err != nil {
		t.Fatalf("设置异常路径失败: %v", err)
	}
	if _, err := st.ResolveActiveWeaknessesByKP(kp.ID, sess.ID); err != nil {
		t.Fatalf("归档盲区失败: %v", err)
	}
	path, err := st.SyncSessionWeaknessDoc(base, sess.ID)
	if err != nil || path != "" {
		t.Fatalf("归零同步应返回空路径: path=%q err=%v", path, err)
	}
	if _, err := os.Stat(external); err != nil {
		t.Fatalf("baseDir 外部文件不应被删除: %v", err)
	}
	if _, err := os.Stat(newDoc); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("baseDir 内的盲区文档应被删除: %v", err)
	}
	gotSess, _ := st.GetSession(sess.ID)
	if gotSess.WeaknessDocPath != "" {
		t.Fatalf("weakness_doc_path 应置空: %q", gotSess.WeaknessDocPath)
	}

	// isWithinDir 边界
	if !isWithinDir(base, filepath.Join(base, "weaknesses", "x.md")) {
		t.Fatalf("baseDir 内路径应判定为内部")
	}
	if isWithinDir(base, external) {
		t.Fatalf("外部路径应判定为外部")
	}
	if isWithinDir(base, filepath.Join(base, "..", "escape.md")) {
		t.Fatalf("穿越路径应判定为外部")
	}
}

func TestWeaknessDocCustomTemplate(t *testing.T) {
	// ValidateWeaknessTemplate 边界校验
	if err := ValidateWeaknessTemplate(""); err != nil {
		t.Fatalf("空模板应合法: %v", err)
	}
	if err := ValidateWeaknessTemplate("   \n "); err != nil {
		t.Fatalf("空白模板应合法: %v", err)
	}
	if err := ValidateWeaknessTemplate(DefaultWeaknessDocTemplate); err != nil {
		t.Fatalf("默认模板应合法: %v", err)
	}
	custom := "## 自定义盲区：{{.Title}}（{{.Subject}}）\n{{range .Items}}- {{.Title}}：{{.Reason}}\n{{end}}"
	if err := ValidateWeaknessTemplate(custom); err != nil {
		t.Fatalf("合法自定义模板被拒绝: %v", err)
	}
	if err := ValidateWeaknessTemplate("{{range .Items}}{{.Title}"); err == nil {
		t.Fatal("非法模板语法应被拒绝")
	}
	if err := ValidateWeaknessTemplate("{{.NotAField}}"); err == nil {
		t.Fatal("非法字段访问应被拒绝")
	}

	st := openTestStore(t)
	baseDir := t.TempDir()
	src, _ := st.SaveSource(Source{Title: "操作系统", Subject: "操作系统"})
	kp, _ := st.SaveKnowledgePoint(KnowledgePoint{SourceID: src.ID, Subject: "操作系统", Title: "死锁条件", Enabled: true})
	sess, _ := st.CreateSession(Session{Mode: SessionStudy, Subject: "操作系统", SourceID: src.ID, Title: "模板会话"})
	if _, err := st.RecordWeakness(Weakness{
		KPID: kp.ID, SessionID: sess.ID, SourceID: src.ID, Subject: "操作系统",
		Title: "死锁条件", Reason: "漏答循环等待", HintLevelUsed: 1, Notes: "复习",
	}); err != nil {
		t.Fatalf("RecordWeakness: %v", err)
	}

	// 自定义模板正常渲染
	docPath, err := st.SyncSessionWeaknessDocWithTemplate(baseDir, sess.ID, custom)
	if err != nil {
		t.Fatalf("自定义模板同步失败: %v", err)
	}
	data, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("读取文档失败: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "## 自定义盲区：模板会话（操作系统）") || !strings.Contains(text, "- 死锁条件：漏答循环等待") {
		t.Fatalf("自定义模板渲染内容不符:\n%s", text)
	}

	// 空模板保持默认输出格式
	defaultPath, err := st.SyncSessionWeaknessDoc(baseDir, sess.ID)
	if err != nil {
		t.Fatalf("默认同步失败: %v", err)
	}
	data, _ = os.ReadFile(defaultPath)
	text = string(data)
	for _, needle := range []string{"# 盲区清单：模板会话", "## 1. 死锁条件", "- 原因：漏答循环等待", "- 提示等级：1"} {
		if !strings.Contains(text, needle) {
			t.Fatalf("空模板未输出默认格式，缺少 %q:\n%s", needle, text)
		}
	}

	// 非法模板运行时优雅降级为默认格式
	fallbackPath, err := st.SyncSessionWeaknessDocWithTemplate(baseDir, sess.ID, "{{range .Items}}{{.Title}")
	if err != nil {
		t.Fatalf("非法模板不应阻断同步: %v", err)
	}
	data, _ = os.ReadFile(fallbackPath)
	text = string(data)
	if !strings.Contains(text, "# 盲区清单：模板会话") || !strings.Contains(text, "死锁条件") {
		t.Fatalf("非法模板未降级为默认格式:\n%s", text)
	}

	// 非法字段访问运行时同样降级
	fallbackPath, err = st.SyncSessionWeaknessDocWithTemplate(baseDir, sess.ID, "{{.NoSuchField}}")
	if err != nil {
		t.Fatalf("非法字段模板不应阻断同步: %v", err)
	}
	data, _ = os.ReadFile(fallbackPath)
	if !strings.Contains(string(data), "# 盲区清单：模板会话") {
		t.Fatalf("非法字段模板未降级为默认格式:\n%s", string(data))
	}

	// 0 活跃盲区时自定义模板仍安全删除文档
	if _, err := st.ResolveActiveWeaknessesByKP(kp.ID, sess.ID); err != nil {
		t.Fatalf("归档盲区失败: %v", err)
	}
	path, err := st.SyncSessionWeaknessDocWithTemplate(baseDir, sess.ID, custom)
	if err != nil || path != "" {
		t.Fatalf("归零同步应返回空路径: path=%q err=%v", path, err)
	}
	if _, err := os.Stat(docPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("归零后盲区文档应被删除: %v", err)
	}
}

func TestTimeSerializationUTC(t *testing.T) {
	st := openTestStore(t)
	ts := time.Date(2026, 12, 18, 8, 0, 0, 123456789, time.FixedZone("CST", 8*3600))
	ev, err := st.AppendEvent(Event{SessionID: "s", EventType: "t", CreatedAt: ts})
	if err != nil {
		t.Fatalf("AppendEvent 失败: %v", err)
	}
	list, err := st.ListEvents("s", 0)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListEvents 失败: %+v err=%v", list, err)
	}
	if !list[0].CreatedAt.Equal(ts) || list[0].CreatedAt.Location() != time.UTC {
		t.Fatalf("时间未按 UTC 往返: got=%v want=%v", list[0].CreatedAt, ts.UTC())
	}
	if ev.CreatedAt.Location() != time.FixedZone("CST", 8*3600) && !ev.CreatedAt.Equal(ts) {
		t.Fatalf("返回值时间异常: %v", ev.CreatedAt)
	}
}
