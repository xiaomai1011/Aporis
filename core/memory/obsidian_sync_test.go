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

func TestSyncConceptCardMarkdownFrontmatterAndFourSections(t *testing.T) {
	notesDir := t.TempDir()
	updated := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	card := ConceptCard{
		ID:            "card-1",
		CanonicalName: "梯度下降",
		Aliases:       []string{"GD", "最速下降"},
		Course:        "机器学习",
		CoreSummary:   "沿负梯度方向迭代更新参数",
		Boundaries:    []string{"目标函数可微", "学习率合适"},
		UserInsights: []ConceptInsight{
			{Text: "学习率太大\n会来回震荡", SessionID: "s1"},
			{Text: "每次只走一小步", SessionID: "s2"},
		},
		Pitfalls: []ConceptPitfall{
			{ID: "p1", Description: "把梯度方向记反", Resolved: false},
			{ID: "p2", Description: "忽略特征缩放", Resolved: true, ResolvedAt: "2026-12-29"},
		},
		EvidenceLevel:  EvidenceVerifiedIndependent,
		LastVerifiedAt: "2026-12-30",
		Sources: []ConceptSourceRef{{
			SessionID: "s1",
			FileID:    "f1",
			FileName:  "ml.pdf",
			PageRange: "14-16",
			URL:       "https://example.com/ml",
			Note:      "定义",
		}},
		UpdatedAt: updated,
	}
	links := []ConceptLink{
		{FromCardID: "card-1", ToCardID: "card-2", RelationType: RelationPrerequisite},
		{FromCardID: "card-1", ToCardID: "card-3", RelationType: RelationContrast},
		{FromCardID: "card-4", ToCardID: "card-1", RelationType: RelationRelated},
		{FromCardID: "card-1", ToCardID: "card-2", RelationType: RelationPrerequisite},
	}
	names := map[string]string{
		"card-2": "线性代数",
		"card-3": "梯度上升",
		"card-4": "凸优化",
	}
	resolve := func(id string) string { return names[id] }

	path, err := SyncConceptCardMarkdown(notesDir, card, links, resolve)
	if err != nil {
		t.Fatalf("SyncConceptCardMarkdown 失败: %v", err)
	}
	wantPath := filepath.Join(notesDir, "concepts", "机器学习", "梯度下降.md")
	if path != wantPath {
		t.Fatalf("Markdown 路径不符: got=%s want=%s", path, wantPath)
	}
	if !isWithinDir(notesDir, path) {
		t.Fatalf("Markdown 路径逃出 notesDir: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 Markdown 失败: %v", err)
	}
	md := string(data)

	if !strings.HasPrefix(md, "---\n") {
		t.Fatalf("缺少 YAML frontmatter 起始符:\n%s", md)
	}
	for _, needle := range []string{
		`id: "card-1"`,
		`title: "梯度下降"`,
		`course: "机器学习"`,
		"aliases:\n  - \"GD\"\n  - \"最速下降\"",
		`evidence_level: "verified_independent"`,
		`last_verified_at: "2026-12-30"`,
		`has_active_pitfall: true`,
		`updated_at: "2026-12-30T12:00:00Z"`,
		"---\n\n## 核心与边界",
		"沿负梯度方向迭代更新参数",
		"- 目标函数可微",
		"- 学习率合适",
		"ml.pdf",
		"14-16",
		"https://example.com/ml",
		"> 学习率太大",
		"> 会来回震荡",
		"> 每次只走一小步",
		"- [ ] 把梯度方向记反",
		"- [x] 忽略特征缩放（解决于 2026-12-29）",
		"前置：[[线性代数]]",
		"易混：[[梯度上升]]",
		"关联：[[凸优化]]",
	} {
		if !strings.Contains(md, needle) {
			t.Fatalf("Markdown 缺少 %q:\n%s", needle, md)
		}
	}

	headings := []string{"## 核心与边界", "## 我自己的理解", "## 踩过的具体坑与易混点", "## 关联概念"}
	lastIndex := -1
	for _, heading := range headings {
		idx := strings.Index(md, heading)
		if idx < 0 {
			t.Fatalf("缺少四层标题 %q:\n%s", heading, md)
		}
		if idx <= lastIndex {
			t.Fatalf("四层标题顺序错误: %q\n%s", heading, md)
		}
		lastIndex = idx
	}
	if got := strings.Count(md, "\n## "); got != 4 {
		t.Fatalf("正文应严格包含 4 个二级标题，got=%d:\n%s", got, md)
	}

	// 重复写入应原子覆盖且不残留临时文件。
	card.CoreSummary = "更新后的核心摘要"
	path2, err := SyncConceptCardMarkdown(notesDir, card, links, resolve)
	if err != nil || path2 != path {
		t.Fatalf("二次同步失败: path=%q err=%v", path2, err)
	}
	data, _ = os.ReadFile(path)
	if !strings.Contains(string(data), "更新后的核心摘要") {
		t.Fatalf("原子覆盖未生效:\n%s", string(data))
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 || entries[0].Name() != "梯度下降.md" {
		t.Fatalf("Markdown 目录残留临时文件: %+v", entries)
	}
}

func TestSyncConceptCardMarkdownSanitizesPathAndEscapesYAML(t *testing.T) {
	notesDir := t.TempDir()
	card := ConceptCard{
		ID:            "card-safe",
		CanonicalName: "CON",
		Aliases:       []string{`a"b` + "\n" + "c"},
		Course:        `..\..\etc:pass`,
		UpdatedAt:     time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC),
	}
	path, err := SyncConceptCardMarkdown(notesDir, card, nil, nil)
	if err != nil {
		t.Fatalf("恶意路径同步失败: %v", err)
	}
	if !isWithinDir(notesDir, path) {
		t.Fatalf("恶意路径逃出 notesDir: %s", path)
	}
	rel, err := filepath.Rel(filepath.Join(notesDir, "concepts"), path)
	if err != nil || strings.HasPrefix(rel, "..") {
		t.Fatalf("路径未收敛在 concepts 下: %s", path)
	}
	if filepath.Base(path) != "_CON.md" {
		t.Fatalf("Windows 保留设备名未规避: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 Markdown 失败: %v", err)
	}
	md := string(data)
	if strings.Contains(md, `a"b`+"\n"+`c"`) {
		t.Fatalf("YAML 字符串未转义换行/引号:\n%s", md)
	}
	if !strings.Contains(md, `  - "a\"b\nc"`) {
		t.Fatalf("YAML 别名转义不符合预期:\n%s", md)
	}
	if !strings.Contains(md, `evidence_level: "touched"`) || !strings.Contains(md, `has_active_pitfall: false`) {
		t.Fatalf("空证据等级/坑点默认值异常:\n%s", md)
	}
	if !strings.Contains(md, "## 我自己的理解\n\n（暂无）") || !strings.Contains(md, "## 关联概念\n\n- （暂无）") {
		t.Fatalf("空章节占位符异常:\n%s", md)
	}

	// 无课程与无规范名时分别回落“通用”和 ID。
	emptyCourse := ConceptCard{ID: "only-id", Course: "   ", UpdatedAt: card.UpdatedAt}
	path2, err := SyncConceptCardMarkdown(notesDir, emptyCourse, nil, nil)
	if err != nil {
		t.Fatalf("无课程同步失败: %v", err)
	}
	if filepath.Base(filepath.Dir(path2)) != "通用" || filepath.Base(path2) != "only-id.md" {
		t.Fatalf("无课程/无规范名回退异常: %s", path2)
	}
	if _, err := SyncConceptCardMarkdown("", card, nil, nil); err == nil {
		t.Fatal("空 notesDir 应返回错误")
	}
}

func TestRemoveConceptCardMarkdownSafety(t *testing.T) {
	notesDir := t.TempDir()
	inside := filepath.Join(notesDir, "concepts", "课程", "卡.md")
	if err := os.MkdirAll(filepath.Dir(inside), 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	if err := os.WriteFile(inside, []byte("content"), 0o644); err != nil {
		t.Fatalf("写入 Markdown 失败: %v", err)
	}
	if err := RemoveConceptCardMarkdown(notesDir, inside); err != nil {
		t.Fatalf("删除内部 Markdown 失败: %v", err)
	}
	if _, err := os.Stat(inside); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("内部 Markdown 应被删除: %v", err)
	}
	if err := RemoveConceptCardMarkdown(notesDir, inside); err != nil {
		t.Fatalf("重复删除不存在文件不应报错: %v", err)
	}
	if err := RemoveConceptCardMarkdown(notesDir, ""); err != nil {
		t.Fatalf("空路径应直接返回 nil: %v", err)
	}

	externalDir := t.TempDir()
	external := filepath.Join(externalDir, "outside.md")
	if err := os.WriteFile(external, []byte("keep"), 0o644); err != nil {
		t.Fatalf("写入外部文件失败: %v", err)
	}
	if err := RemoveConceptCardMarkdown(notesDir, external); err == nil {
		t.Fatal("外部路径应被拒绝")
	}
	if _, err := os.Stat(external); err != nil {
		t.Fatalf("外部文件不应被删除: %v", err)
	}

	traversal := filepath.Join(notesDir, "..", "outside.md")
	if err := RemoveConceptCardMarkdown(notesDir, traversal); err == nil {
		t.Fatal("穿越路径应被拒绝")
	}
	txt := filepath.Join(notesDir, "concepts", "note.txt")
	if err := os.WriteFile(txt, []byte("keep"), 0o644); err != nil {
		t.Fatalf("写入 txt 失败: %v", err)
	}
	if err := RemoveConceptCardMarkdown(notesDir, txt); err == nil {
		t.Fatal("非 .md 文件应被拒绝")
	}
	if _, err := os.Stat(txt); err != nil {
		t.Fatalf("非 .md 文件不应被删除: %v", err)
	}
	if err := RemoveConceptCardMarkdown("", external); err == nil {
		t.Fatal("空 notesDir 应被拒绝")
	}
	dirNamedMD := filepath.Join(notesDir, "concepts", "dir.md")
	if err := os.MkdirAll(dirNamedMD, 0o755); err != nil {
		t.Fatalf("创建 .md 目录失败: %v", err)
	}
	if err := RemoveConceptCardMarkdown(notesDir, dirNamedMD); err == nil {
		t.Fatal("目录不应被当作 Markdown 删除")
	}
}

func TestSyncConceptCardAndPersistPathUpdatesAndCleansOld(t *testing.T) {
	st := openV2Store(t)
	notesDir := t.TempDir()

	cardA, err := st.SaveConceptCard(ConceptCard{
		CanonicalName: "反向传播",
		Course:        "深度学习",
		CoreSummary:   "链式法则反向求梯度",
		UserInsights:  []ConceptInsight{{Text: "逐层回传误差", SessionID: "s1"}},
	})
	if err != nil {
		t.Fatalf("保存 cardA: %v", err)
	}
	cardB, err := st.SaveConceptCard(ConceptCard{
		CanonicalName: "链式法则",
		Course:        "深度学习",
		CoreSummary:   "复合函数求导",
	})
	if err != nil {
		t.Fatalf("保存 cardB: %v", err)
	}
	if err := st.SetConceptCardLinks(cardA.ID, []ConceptLink{
		{ToCardID: cardB.ID, RelationType: RelationPrerequisite},
	}); err != nil {
		t.Fatalf("SetConceptCardLinks: %v", err)
	}

	path, err := SyncConceptCardAndPersistPath(st, notesDir, cardA.ID)
	if err != nil {
		t.Fatalf("SyncConceptCardAndPersistPath 失败: %v", err)
	}
	wantPath := filepath.Join(notesDir, "concepts", "深度学习", "反向传播.md")
	if path != wantPath {
		t.Fatalf("同步路径不符: got=%s want=%s", path, wantPath)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取同步文件失败: %v", err)
	}
	if !strings.Contains(string(data), "前置：[[链式法则]]") {
		t.Fatalf("双链未解析目标概念名:\n%s", string(data))
	}
	persisted, err := st.GetConceptCard(cardA.ID)
	if err != nil || persisted.MarkdownPath != path {
		t.Fatalf("markdown_path 未回写: got=%q err=%v", persisted.MarkdownPath, err)
	}

	// 改课程与规范名后重新同步：新路径生效且旧文件清理。
	persisted.Course = "机器学习"
	persisted.CanonicalName = "误差反向传播"
	if _, err := st.SaveConceptCard(persisted); err != nil {
		t.Fatalf("更新 cardA 失败: %v", err)
	}
	newPath, err := SyncConceptCardAndPersistPath(st, notesDir, cardA.ID)
	if err != nil {
		t.Fatalf("二次 SyncConceptCardAndPersistPath 失败: %v", err)
	}
	if newPath == path {
		t.Fatalf("课程/名称变化后路径应变化: %s", newPath)
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("新 Markdown 不存在: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("旧 Markdown 应被清理: %v", err)
	}
	persisted, _ = st.GetConceptCard(cardA.ID)
	if persisted.MarkdownPath != newPath {
		t.Fatalf("markdown_path 未更新到新路径: %q", persisted.MarkdownPath)
	}

	if _, err := SyncConceptCardAndPersistPath(nil, notesDir, cardA.ID); err == nil {
		t.Fatal("nil store 应返回错误")
	}
	if _, err := SyncConceptCardAndPersistPath(st, notesDir, "missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("不存在的概念卡应返回 ErrNoRows: %v", err)
	}
}
