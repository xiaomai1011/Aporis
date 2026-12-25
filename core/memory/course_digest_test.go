package memory

import (
	"testing"
	"time"
)

func digestTestEntry(id, source, session, target, targetTitle, question, reply string, at time.Time) NotebookEntry {
	return NotebookEntry{
		ID: id, SessionID: session, SourceID: source, SourceTitle: "资料-" + source,
		TargetID: target, TargetTitle: targetTitle, Locator: "p.12",
		Question: question, Reply: reply, Version: 2, CreatedAt: at,
	}
}

func digestIDs(entries []NotebookEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.ID
	}
	return out
}

func hasDigestID(entries []NotebookEntry, id string) bool {
	for _, e := range entries {
		if e.ID == id {
			return true
		}
	}
	return false
}

func TestCourseDigestRecallScopeSessionAndFiltering(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	knn := digestTestEntry("knn1", "ml2", "old", "t-knn", "KNN", "KNN 怎么选 K 值？", "用交叉验证选择 K。", base)
	kmeans := digestTestEntry("km1", "ml2", "old2", "t-km", "K-Means", "K-Means 的 K 怎么定？", "可用肘部法。", base.Add(time.Minute))
	otherCourse := digestTestEntry("pca1", "ml1", "old3", "t-pca", "PCA", "KNN 和 K-Means 有什么区别？", "另一门课的内容。", base.Add(2*time.Minute))
	currentSession := digestTestEntry("cur1", "ml2", "current", "t-knn", "KNN", "KNN 的 K 怎么选？", "当前会话。", base.Add(3*time.Minute))
	disabled := digestTestEntry("dis1", "ml2", "old4", "t-knn", "KNN", "KNN 的 K 怎么选？", "已停用。", base.Add(4*time.Minute))
	disabled.Disabled = true
	guess := digestTestEntry("guess1", "ml2", "old5", "t-knn", "KNN", "我猜的：KNN 的 K 选 3", "猜测不记。", base.Add(5*time.Minute))
	dontRemember := digestTestEntry("nomem1", "ml2", "old6", "t-knn", "KNN", "不要记 KNN 这个说法", "不要记。", base.Add(6*time.Minute))
	chat := digestTestEntry("chat1", "ml2", "old7", "t-knn", "KNN", "只是好奇随便聊聊 KNN", "闲聊。", base.Add(7*time.Minute))
	informal := digestTestEntry("inf1", "ml2", "old8", "t-knn", "KNN", "非正式地聊聊 KNN", "非正式。", base.Add(8*time.Minute))

	entries := []NotebookEntry{knn, kmeans, otherCourse, currentSession, disabled, guess, dontRemember, chat, informal}
	d := BuildCourseDigest(entries)

	got := d.Recall([]string{"ml2"}, "current", "t-knn", "KNN和K-Means有什么区别", 10)
	if !hasDigestID(got, "knn1") || !hasDigestID(got, "km1") {
		t.Fatalf("同课程 KNN/K-Means 均应召回, got=%v", digestIDs(got))
	}
	for _, bad := range []string{"pca1", "cur1", "dis1", "guess1", "nomem1", "chat1", "inf1"} {
		if hasDigestID(got, bad) {
			t.Fatalf("不应召回 %s, got=%v", bad, digestIDs(got))
		}
	}

	// 空课程范围、空问题或无明确相关性都不能整盘返回。
	if got := d.Recall(nil, "", "t-knn", "KNN", 5); len(got) != 0 {
		t.Fatalf("无课程范围应返回空, got=%v", digestIDs(got))
	}
	if got := d.Recall([]string{"ml2"}, "current", "t-knn", "", 5); len(got) != 0 {
		t.Fatalf("空问题应返回空, got=%v", digestIDs(got))
	}
	if got := d.Recall([]string{"ml2"}, "current", "t-knn", "今天天气怎么样", 5); len(got) != 0 {
		t.Fatalf("无相关性应返回空, got=%v", digestIDs(got))
	}
	if got := d.Recall([]string{"ml2"}, "current", "t-knn", "PCA主成分怎么算", 5); len(got) != 0 {
		t.Fatalf("不相关概念不应召回, got=%v", digestIDs(got))
	}
}

func TestCourseDigestMetaRecallKeepsFieldsDistinct(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	example := digestTestEntry("ex1", "ml2", "s1", "t-stand", "标准化", "能举个例子吗？", "例如身高体重标准化。", base)
	example.Locator = "p.23"
	difficulty := digestTestEntry("diff1", "ml2", "s2", "t-knn", "KNN", "我还是不懂距离度量", "距离度量解释。", base.Add(time.Minute))
	difficulty.Attempt = "我填了欧氏距离，错了"
	difficulty.Explanation = "把曼哈顿距离当成欧氏距离"
	unfinished := digestTestEntry("un1", "ml2", "s3", "t-km", "K-Means", "肘部法怎么判断？", "看拐点。", base.Add(2*time.Minute))
	unfinished.Later = "下次继续看肘部法实验"
	unfinished.Resolved = false
	resolved := digestTestEntry("res1", "ml2", "s4", "t-km", "K-Means", "K-Means 初始化要注意什么？", "多次随机初始化。", base.Add(3*time.Minute))
	resolved.Later = "已复习初始化"
	resolved.Resolved = true
	unrelated := digestTestEntry("unrel", "ml2", "s5", "t-pca", "PCA", "PCA 的方差怎么算？", "协方差矩阵特征分解。", base.Add(4*time.Minute))

	d := BuildCourseDigest([]NotebookEntry{example, difficulty, unfinished, resolved, unrelated})
	got := d.Recall([]string{"ml2"}, "", "t-knn", "之前在这门课我的例子/卡点/未完成", 10)
	for _, id := range []string{"ex1", "diff1", "un1"} {
		if !hasDigestID(got, id) {
			t.Fatalf("应召回 %s, got=%v", id, digestIDs(got))
		}
	}
	if hasDigestID(got, "unrel") {
		t.Fatalf("不相关历史不应整盘返回, got=%v", digestIDs(got))
	}
	if !hasDigestID(got, "res1") && len(got) == 0 {
		t.Fatalf("至少应返回目标相关记录")
	}
	for _, e := range got {
		switch e.ID {
		case "ex1":
			if e.Question != "能举个例子吗？" || e.Reply != "例如身高体重标准化。" || e.Locator != "p.23" {
				t.Fatalf("原话/教师/页码被改写: %+v", e)
			}
		case "diff1":
			if e.Attempt == "" || e.Explanation == "" {
				t.Fatalf("卡点/作答与解释应保留: %+v", e)
			}
		case "un1":
			if e.Later == "" || e.Resolved {
				t.Fatalf("未完成状态应保留: %+v", e)
			}
		}
	}
}

func TestCourseDigestMergesDuplicatesAndKeepsCorrection(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	first := digestTestEntry("q1", "ml2", "s1", "t-knn", "KNN", "KNN 的 K 怎么选？", "旧回答", base)
	second := digestTestEntry("q2", "ml2", "s2", "t-knn", "KNN", "knn的k怎么选", "新回答", base.Add(time.Hour))
	second.Correction = "我之前说固定选 3 是错的，应该用交叉验证。"
	stale := digestTestEntry("oldver", "ml2", "s3", "t-knn", "KNN", "KNN 的 K 怎么选？", "过时版本", base.Add(2*time.Hour))
	stale.Version = 1

	d := BuildCourseDigest([]NotebookEntry{first, second, stale})
	got := d.Recall([]string{"ml2"}, "", "t-knn", "KNN 的 K 怎么选", 5)
	if len(got) != 1 {
		t.Fatalf("重复提问应合并为一条, got=%v", digestIDs(got))
	}
	e := got[0]
	if e.ID != "q2" || e.Question != "knn的k怎么选" || e.Reply != "新回答" {
		t.Fatalf("应保留最新提问原话与回答: %+v", e)
	}
	if e.Correction != second.Correction {
		t.Fatalf("显式更正应优先且独立保留: got=%q", e.Correction)
	}
	if e.Version != 2 {
		t.Fatalf("过时版本不应覆盖当前版本: version=%d", e.Version)
	}
}

func TestCourseDigestTargetBoostAndLimit(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	a := digestTestEntry("a", "ml2", "s1", "t-knn", "KNN", "KNN 的距离度量", "欧氏距离", base)
	b := digestTestEntry("b", "ml2", "s2", "t-km", "K-Means", "KNN 和 K-Means 的距离度量比较", "两种都用到距离", base.Add(time.Minute))
	c := digestTestEntry("c", "ml2", "s3", "t-km", "K-Means", "K-Means 的聚类步骤", "初始化后迭代", base.Add(2*time.Minute))

	d := BuildCourseDigest([]NotebookEntry{a, b, c})
	got := d.Recall([]string{"ml2"}, "", "t-knn", "KNN 距离度量", 1)
	if len(got) != 1 || got[0].ID != "a" {
		t.Fatalf("目标知识点应优先且受 limit 限制: %v", digestIDs(got))
	}
	got = d.Recall([]string{"ml2"}, "", "t-km", "KNN与K-Means比较", 5)
	if len(got) == 0 {
		t.Fatal("应能跨知识点召回同课程相关记忆")
	}
	for _, e := range got {
		if e.SourceID != "ml2" {
			t.Fatalf("跨课程不可返回: %+v", e)
		}
	}
}
