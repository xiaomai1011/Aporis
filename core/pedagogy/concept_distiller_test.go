package pedagogy

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

func mustV2JSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal test JSON: %v", err)
	}
	return string(raw)
}

func assertV2Frontmatter(t *testing.T, markdown string) map[string]string {
	t.Helper()
	if !strings.HasPrefix(markdown, "---\n") {
		t.Fatalf("markdown does not start with YAML frontmatter: %q", markdown)
	}
	rest := markdown[len("---\n"):]
	end := strings.Index(rest, "\n---\n")
	if end < 0 {
		t.Fatalf("markdown frontmatter is not closed: %q", markdown)
	}
	block := rest[:end]
	values := map[string]string{}
	for _, line := range strings.Split(block, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, "  - ") {
			raw := strings.TrimPrefix(line, "  - ")
			if _, err := strconv.Unquote(raw); err != nil {
				t.Errorf("invalid YAML list scalar %q: %v", raw, err)
			}
			continue
		}
		key, raw, ok := strings.Cut(line, ":")
		if !ok {
			t.Errorf("invalid YAML frontmatter line %q", line)
			continue
		}
		key = strings.TrimSpace(key)
		raw = strings.TrimSpace(raw)
		if raw == "" {
			values[key] = ""
			continue
		}
		if strings.HasPrefix(raw, `"`) {
			value, err := strconv.Unquote(raw)
			if err != nil {
				t.Errorf("invalid YAML quoted scalar for %s: %q (%v)", key, raw, err)
				continue
			}
			values[key] = value
			continue
		}
		if key != "has_active_pitfall" && raw != "[]" {
			t.Errorf("frontmatter scalar %s should be quoted: %q", key, raw)
		}
		values[key] = raw
	}
	for _, required := range []string{
		"id",
		"title",
		"course",
		"aliases",
		"evidence_level",
		"last_verified_at",
		"has_active_pitfall",
		"updated_at",
	} {
		if _, ok := values[required]; !ok {
			t.Errorf("frontmatter missing required key %q", required)
		}
	}
	return values
}

func TestDistillMergesSameConceptAcrossSessions(t *testing.T) {
	notesDir := t.TempDir()
	provider := &llm.MockProvider{}
	tutor, store := newV2TestTutor(t, provider, func(cfg *TutorConfig) {
		cfg.NotesDir = notesDir
	})
	firstSession := mustV2StudySession(t, store, "PCA 第一课")
	secondSession := mustV2StudySession(t, store, "PCA 第二课")
	thirdSession := mustV2StudySession(t, store, "PCA 第三课")

	insightOne := "PCA 就是把高维数据投影到方差最大的方向"
	firstReply := mustV2JSON(t, map[string]any{
		"concepts": []any{map[string]any{
			"action":              "create",
			"canonical_name":      "PCA 主成分分析",
			"aliases":             []string{"主成分分析", "PCA"},
			"course":              "机器学习",
			"core_summary":        "PCA 通过正交变换把相关变量变成少数互不相关的主成分。",
			"boundaries":          []string{"先对原始变量中心化"},
			"student_paraphrased": true,
			"user_insight":        insightOne,
			"pitfalls":            []map[string]any{{"description": "把主成分方向与原始特征一一对应"}},
		}},
	})
	provider.Replies = []llm.MockReply{{Content: firstReply}}
	first, err := tutor.DistillV2Turn(context.Background(), DistillRequest{
		SessionID: firstSession.ID,
		Course:    "机器学习",
		FileName:  "pca.pdf",
		Page:      12,
		UserText:  "我觉得 " + insightOne + "，可以看成重新找一组坐标轴。",
		ReplyText: "PCA 是对中心化后的数据做正交变换，按解释方差排序保留主成分。",
		NotesDir:  notesDir,
	})
	if err != nil {
		t.Fatalf("first DistillV2Turn: %v", err)
	}
	if first.CreatedCount != 1 || first.MergedCount != 0 || len(first.UpdatedCards) != 1 {
		t.Fatalf("unexpected first distill result: %#v", first)
	}
	card := first.UpdatedCards[0]
	if card.EvidenceLevel != memory.EvidenceParaphrased {
		t.Fatalf("chat distill evidence = %q, want paraphrased", card.EvidenceLevel)
	}
	if len(card.UserInsights) != 1 || card.UserInsights[0].Text != insightOne {
		t.Fatalf("first card insights = %#v", card.UserInsights)
	}
	if len(card.Pitfalls) != 1 || len(card.Sources) == 0 {
		t.Fatalf("first card missing pitfalls or sources: %#v", card)
	}
	if card.MarkdownPath == "" {
		t.Fatal("first distill did not sync Markdown path")
	}

	insightTwo := "PCA 是把相关性高的变量压缩成几个综合指标"
	secondReply := mustV2JSON(t, map[string]any{
		"concepts": []any{map[string]any{
			"action":              "merge",
			"existing_card_id":    card.ID,
			"canonical_name":      "PCA 主成分分析",
			"aliases":             []string{"主成分分析"},
			"course":              "机器学习",
			"core_summary":        "PCA 用正交变换构造互不相关的主成分，并用解释方差衡量信息量。",
			"boundaries":          []string{"主成分按解释方差从大到小排列"},
			"student_paraphrased": true,
			"user_insight":        insightTwo,
			"pitfalls":            []map[string]any{{"description": "误以为第一主成分对应方差最大的原始变量"}},
		}},
	})
	provider.Reset()
	provider.Replies = []llm.MockReply{{Content: secondReply}}
	second, err := tutor.DistillV2Turn(context.Background(), DistillRequest{
		SessionID: secondSession.ID,
		Course:    "机器学习",
		FileName:  "pca.pdf",
		Page:      15,
		UserText:  "我理解 " + insightTwo + "。",
		ReplyText: "主成分之间互不相关，第一主成分解释方差最大。",
		NotesDir:  notesDir,
	})
	if err != nil {
		t.Fatalf("second DistillV2Turn: %v", err)
	}
	if second.MergedCount != 1 || second.CreatedCount != 0 || len(second.UpdatedCards) != 1 {
		t.Fatalf("unexpected direct merge result: %#v", second)
	}
	if second.UpdatedCards[0].ID != card.ID {
		t.Fatalf("direct merge created another card: got %s want %s", second.UpdatedCards[0].ID, card.ID)
	}
	cards, err := store.ListConceptCards(memory.ConceptCardFilter{Limit: 10})
	if err != nil {
		t.Fatalf("list concept cards: %v", err)
	}
	if len(cards) != 1 {
		t.Fatalf("direct merge should keep 1 card, got %d", len(cards))
	}
	if cards[0].MergedSessionCount() != 2 {
		t.Fatalf("merged card session count = %d, want 2", cards[0].MergedSessionCount())
	}
	if len(cards[0].UserInsights) != 2 || len(cards[0].Pitfalls) != 2 {
		t.Fatalf("merged card did not preserve both sessions: %#v", cards[0])
	}

	thirdReply := mustV2JSON(t, map[string]any{
		"concepts": []any{map[string]any{
			"action":              "create",
			"canonical_name":      "PCA 主成分分析",
			"aliases":             []string{"主成分分析"},
			"course":              "机器学习",
			"core_summary":        "PCA 是保留最大方差方向的正交降维方法。",
			"boundaries":          []string{"只适用于线性降维场景"},
			"student_paraphrased": false,
		}},
	})
	provider.Reset()
	provider.Replies = []llm.MockReply{{Content: thirdReply}}
	third, err := tutor.DistillV2Turn(context.Background(), DistillRequest{
		SessionID: thirdSession.ID,
		Course:    "机器学习",
		FileName:  "pca.pdf",
		Page:      18,
		UserText:  "请再讲一遍 PCA 主成分分析。",
		ReplyText: "PCA 用少数主成分概括原始变量的大部分方差。",
		NotesDir:  notesDir,
	})
	if err != nil {
		t.Fatalf("third DistillV2Turn: %v", err)
	}
	if third.MergedCount != 1 || third.CreatedCount != 0 {
		t.Fatalf("mistaken create should deterministically merge: %#v", third)
	}
	cards, err = store.ListConceptCards(memory.ConceptCardFilter{Limit: 10})
	if err != nil {
		t.Fatalf("list concept cards after mistaken create: %v", err)
	}
	if len(cards) != 1 || cards[0].ID != card.ID {
		t.Fatalf("mistaken create produced duplicate cards: %#v", cards)
	}
	if cards[0].MergedSessionCount() != 3 {
		t.Fatalf("card should reference 3 sessions, got %d", cards[0].MergedSessionCount())
	}
}

func TestDistillFourLayersObsidianSyncAndHonestEvidence(t *testing.T) {
	notesDir := t.TempDir()
	provider := &llm.MockProvider{}
	tutor, store := newV2TestTutor(t, provider, func(cfg *TutorConfig) {
		cfg.NotesDir = notesDir
	})
	session := mustV2StudySession(t, store, "PCA 与特征值")
	prerequisite := seedV2ConceptCard(t, store, memory.ConceptCard{
		CanonicalName: "特征值与特征向量",
		Course:        "线性代数",
		CoreSummary:   "矩阵作用在特征向量上只做缩放，缩放倍数就是特征值。",
		EvidenceLevel: memory.EvidenceParaphrased,
	})
	insight := "PCA 是把相关的原始变量换成少数互不相关的新方向"
	reply := mustV2JSON(t, map[string]any{
		"concepts": []any{map[string]any{
			"action":              "create",
			"canonical_name":      "PCA 主成分分析",
			"aliases":             []string{"主成分分析"},
			"course":              "线性代数",
			"core_summary":        "PCA 通过正交变换把相关变量转成少数互不相关的主成分。",
			"boundaries":          []string{"先对变量中心化", "主成分按解释方差从大到小排列"},
			"student_paraphrased": true,
			"user_insight":        insight,
			"pitfalls": []map[string]any{{
				"description": "误以为主成分只是删除不重要的原始列",
				"resolved":    false,
			}},
			"related_concepts": []map[string]any{{
				"name":          "特征值与特征向量",
				"relation_type": "prerequisite",
			}},
			"evidence_level":   "verified_independent",
			"last_verified_at": "2026-12-30",
		}},
	})
	provider.Replies = []llm.MockReply{{Content: reply}}
	result, err := tutor.DistillV2Turn(context.Background(), DistillRequest{
		SessionID: session.ID,
		Course:    "线性代数",
		FileName:  "pca.pdf",
		Page:      12,
		UserText:  "我觉得 " + insight + "，它和特征值有什么关系？",
		ReplyText: "PCA 依赖协方差矩阵的特征分解，主成分方向就是特征向量。",
		NotesDir:  notesDir,
	})
	if err != nil {
		t.Fatalf("DistillV2Turn: %v", err)
	}
	if len(result.UpdatedCards) != 1 {
		t.Fatalf("expected 1 updated card, got %d", len(result.UpdatedCards))
	}
	card := result.UpdatedCards[0]
	if card.EvidenceLevel != memory.EvidenceParaphrased || card.LastVerifiedAt != "" {
		t.Fatalf("chat distill fabricated evidence: level=%q verified=%q", card.EvidenceLevel, card.LastVerifiedAt)
	}
	if card.CoreSummary == "" || len(card.Boundaries) < 2 {
		t.Fatalf("first layer missing core or boundaries: %#v", card)
	}
	if len(card.UserInsights) != 1 || card.UserInsights[0].Text != insight {
		t.Fatalf("second layer missing student insight: %#v", card.UserInsights)
	}
	if len(card.Pitfalls) != 1 || card.Pitfalls[0].Description != "误以为主成分只是删除不重要的原始列" {
		t.Fatalf("third layer missing concrete pitfall: %#v", card.Pitfalls)
	}
	links, err := store.ListConceptLinks(card.ID)
	if err != nil {
		t.Fatalf("list concept links: %v", err)
	}
	if len(links) != 1 || links[0].ToCardID != prerequisite.ID || links[0].RelationType != memory.RelationPrerequisite {
		t.Fatalf("fourth layer missing related concept link: %#v", links)
	}
	if card.MarkdownPath == "" {
		t.Fatal("markdown path is empty")
	}
	raw, err := os.ReadFile(card.MarkdownPath)
	if err != nil {
		t.Fatalf("read synced markdown: %v", err)
	}
	markdown := string(raw)
	frontmatter := assertV2Frontmatter(t, markdown)
	if frontmatter["title"] != "PCA 主成分分析" ||
		frontmatter["course"] != "线性代数" ||
		frontmatter["evidence_level"] != "paraphrased" ||
		frontmatter["last_verified_at"] != "" ||
		frontmatter["has_active_pitfall"] != "true" {
		t.Fatalf("unexpected frontmatter: %#v", frontmatter)
	}
	for _, heading := range []string{
		"## 核心与边界",
		"## 我自己的理解",
		"## 踩过的具体坑与易混点",
		"## 关联概念",
	} {
		if !strings.Contains(markdown, heading) {
			t.Fatalf("markdown missing four-layer heading %q:\n%s", heading, markdown)
		}
	}
	if !strings.Contains(markdown, "[[特征值与特征向量]]") {
		t.Fatalf("markdown missing wikilink:\n%s", markdown)
	}
}

func TestDistillNeverFabricatesVerifiedIndependent(t *testing.T) {
	provider := &llm.MockProvider{}
	tutor, store := newV2TestTutor(t, provider, nil)
	session := mustV2StudySession(t, store, "诚实证据")
	reply := mustV2JSON(t, map[string]any{
		"concepts": []any{
			map[string]any{
				"action":              "create",
				"canonical_name":      "协方差矩阵",
				"course":              "线性代数",
				"core_summary":        "协方差矩阵描述变量之间的线性相关程度。",
				"boundaries":          []string{"对角线元素是各变量方差"},
				"student_paraphrased": false,
				"user_insight":        "协方差矩阵描述变量之间的线性相关程度。",
				"evidence_level":      "verified_independent",
				"last_verified_at":    "2026-12-30",
			},
			map[string]any{
				"action":              "create",
				"canonical_name":      "奇异值分解",
				"course":              "线性代数",
				"core_summary":        "奇异值分解把矩阵拆成正交矩阵、对角矩阵和正交矩阵的乘积。",
				"boundaries":          []string{"奇异值按非负从大到小排列"},
				"student_paraphrased": true,
				"user_insight":        "矩阵可以写成正交矩阵、对角矩阵和正交矩阵的乘积。",
				"evidence_level":      "verified_independent",
				"last_verified_at":    "2026-12-30",
			},
		},
	})
	provider.Replies = []llm.MockReply{{Content: reply}}
	result, err := tutor.DistillV2Turn(context.Background(), DistillRequest{
		SessionID: session.ID,
		Course:    "线性代数",
		UserText:  "请解释协方差矩阵和奇异值分解。",
		ReplyText: "协方差矩阵描述变量之间的线性相关程度。矩阵可以写成正交矩阵、对角矩阵和正交矩阵的乘积。",
	})
	if err != nil {
		t.Fatalf("DistillV2Turn: %v", err)
	}
	if len(result.UpdatedCards) != 2 {
		t.Fatalf("expected 2 cards, got %d", len(result.UpdatedCards))
	}
	for _, card := range result.UpdatedCards {
		if card.EvidenceLevel != memory.EvidenceTouched {
			t.Errorf("card %q evidence = %q, want touched", card.CanonicalName, card.EvidenceLevel)
		}
		if card.LastVerifiedAt != "" {
			t.Errorf("card %q should not have verification date, got %q", card.CanonicalName, card.LastVerifiedAt)
		}
		if len(card.UserInsights) != 0 {
			t.Errorf("card %q accepted fabricated student insight: %#v", card.CanonicalName, card.UserInsights)
		}
	}
	verified, err := store.ListConceptCards(memory.ConceptCardFilter{OnlyVerified: true, Limit: 10})
	if err != nil {
		t.Fatalf("list verified cards: %v", err)
	}
	if len(verified) != 0 {
		t.Fatalf("chat distill should never create verified_independent cards: %#v", verified)
	}
}

const (
	v2QuizCardName = "PCA 主成分分析"
	v2QuizExpected = "PCA 通过正交变换把原始变量转换为一组互不相关的主成分，并按解释方差排序。"
	v2QuizQuestion = "请用自己的话说明 PCA 的核心思想，并指出主成分之间有什么关系。"
	v2QuizSnippet  = "主成分之间互不相关，并按解释方差排序。"
	v2QuizPitfall  = "把 PCA 降维误解成删除原始列"
)

type v2QuizFixture struct {
	tutor    *Tutor
	store    *memory.Store
	session  memory.StudySession
	card     memory.ConceptCard
	notesDir string
}

func newV2QuizFixture(t *testing.T, provider *llm.MockProvider) *v2QuizFixture {
	t.Helper()
	notesDir := t.TempDir()
	tutor, store := newV2TestTutor(t, provider, func(cfg *TutorConfig) {
		cfg.NotesDir = notesDir
	})
	session := mustV2StudySession(t, store, "PCA 随堂检验")
	file := seedV2Material(t, store, session.ID, "pca.pdf", map[int]string{
		2: "第二页：先对原始变量做中心化。",
		7: v2QuizSnippet,
	})
	card := seedV2ConceptCard(t, store, memory.ConceptCard{
		CanonicalName:  v2QuizCardName,
		Course:         "机器学习",
		CoreSummary:    v2QuizExpected,
		Boundaries:     []string{"数据需先中心化", "主成分互不相关"},
		EvidenceLevel:  memory.EvidenceParaphrased,
		LastVerifiedAt: "",
		Sources: []memory.ConceptSourceRef{{
			SessionID: session.ID,
			FileID:    file.ID,
			FileName:  file.OrigName,
			PageRange: "7",
			Note:      v2QuizSnippet,
		}},
	})
	return &v2QuizFixture{
		tutor:    tutor,
		store:    store,
		session:  session,
		card:     card,
		notesDir: notesDir,
	}
}

func v2QuizGenJSON(t *testing.T, cardID, question, expected, snippet string) string {
	t.Helper()
	return mustV2JSON(t, map[string]any{
		"items": []any{map[string]any{
			"concept_card_id": cardID,
			"concept_name":    v2QuizCardName,
			"question":        question,
			"expected":        expected,
			"check_points":    []string{"数据需先中心化", "主成分互不相关"},
			"source_page":     7,
			"source_snippet":  snippet,
		}},
	})
}

func v2QuizGradeJSON(t *testing.T, passed bool, feedback, pitfall string) string {
	t.Helper()
	return mustV2JSON(t, map[string]any{
		"results": []any{map[string]any{
			"index":        1,
			"passed":       passed,
			"feedback":     feedback,
			"pitfall_note": pitfall,
		}},
	})
}

func TestConceptDistillerQuizAntiSpoilerHintAndHintedPass(t *testing.T) {
	provider := &llm.MockProvider{}
	fixture := newV2QuizFixture(t, provider)
	leakyQuestion := "请判断这句话是否正确：" + v2QuizExpected
	provider.Replies = []llm.MockReply{
		{Content: v2QuizGenJSON(t, fixture.card.ID, leakyQuestion, v2QuizExpected, v2QuizSnippet)},
		{Content: v2QuizGenJSON(t, fixture.card.ID, v2QuizQuestion, v2QuizExpected, v2QuizSnippet)},
	}
	quiz, err := fixture.tutor.StartV2Quiz(context.Background(), V2QuizStartRequest{
		SessionID:     fixture.session.ID,
		ConceptCardID: fixture.card.ID,
		Mode:          "quick",
		Count:         1,
	})
	if err != nil {
		t.Fatalf("StartV2Quiz: %v", err)
	}
	if len(provider.Calls()) != 2 {
		t.Fatalf("leaky question should trigger one rewrite call, got %d calls", len(provider.Calls()))
	}
	if len(quiz.Items) != 1 {
		t.Fatalf("expected 1 quiz item, got %d", len(quiz.Items))
	}
	if strings.Contains(quiz.Items[0].Question, v2QuizExpected) ||
		strings.Contains(quiz.Items[0].Question, "正交变换把原始变量转换为一组互不相关的主成分") {
		t.Fatalf("anti-spoiler guard failed, question leaks answer: %q", quiz.Items[0].Question)
	}
	if quiz.Items[0].Question != v2QuizQuestion || quiz.Items[0].SourcePage != 7 {
		t.Fatalf("unexpected rewritten quiz item: %#v", quiz.Items[0])
	}

	provider.Reset()
	provider.Replies = []llm.MockReply{
		{Content: mustV2JSON(t, map[string]any{"hint": "L1：" + v2QuizExpected})},
		{Content: mustV2JSON(t, map[string]any{"hint": "L2：先回到第 7 页，找出变换前后变量关系的关键词。"})},
	}
	hint, err := fixture.tutor.RequestV2QuizHint(context.Background(), quiz, 0)
	if err != nil {
		t.Fatalf("RequestV2QuizHint: %v", err)
	}
	if len(provider.Calls()) != 2 {
		t.Fatalf("leaky hint should trigger one rewrite call, got %d calls", len(provider.Calls()))
	}
	assertNoForbiddenCopy(t, hint)
	if strings.Contains(hint, v2QuizExpected) || strings.Contains(hint, "正交变换把原始变量转换为一组互不相关的主成分") {
		t.Fatalf("hint leaks hidden answer: %q", hint)
	}
	if quiz.Items[0].HintUsedCount != 1 || len(quiz.Items[0].HintsShown) != 1 {
		t.Fatalf("hint usage not recorded: %#v", quiz.Items[0])
	}

	provider.Reset()
	provider.Replies = []llm.MockReply{
		{Content: v2QuizGradeJSON(t, true, "回答覆盖了核心要点。", "")},
	}
	submitted, err := fixture.tutor.SubmitV2Quiz(context.Background(), quiz, []string{v2QuizExpected}, fixture.notesDir)
	if err != nil {
		t.Fatalf("SubmitV2Quiz: %v", err)
	}
	item := submitted.Items[0]
	if !item.Graded || !item.Passed || item.Independent {
		t.Fatalf("hinted pass should pass but not be independent: %#v", item)
	}
	if !strings.Contains(submitted.Summary, "借助提示通过 1 题") {
		t.Fatalf("summary did not separate hinted pass: %q", submitted.Summary)
	}
	card, err := fixture.store.GetConceptCard(fixture.card.ID)
	if err != nil {
		t.Fatalf("reload concept card: %v", err)
	}
	if card.EvidenceLevel != memory.EvidenceParaphrased || card.LastVerifiedAt != "" {
		t.Fatalf("hinted pass fabricated independent evidence: level=%q verified=%q", card.EvidenceLevel, card.LastVerifiedAt)
	}
}

func TestConceptDistillerQuizIndependentPassUpgradesEvidence(t *testing.T) {
	provider := &llm.MockProvider{}
	fixture := newV2QuizFixture(t, provider)
	provider.Replies = []llm.MockReply{
		{Content: v2QuizGenJSON(t, fixture.card.ID, v2QuizQuestion, v2QuizExpected, v2QuizSnippet)},
	}
	quiz, err := fixture.tutor.StartV2Quiz(context.Background(), V2QuizStartRequest{
		SessionID:     fixture.session.ID,
		ConceptCardID: fixture.card.ID,
		Mode:          "quick",
		Count:         1,
	})
	if err != nil {
		t.Fatalf("StartV2Quiz: %v", err)
	}
	provider.Reset()
	provider.Replies = []llm.MockReply{
		{Content: v2QuizGradeJSON(t, true, "独立回答覆盖了核心要点。", "")},
	}
	submitted, err := fixture.tutor.SubmitV2Quiz(context.Background(), quiz, []string{v2QuizExpected}, fixture.notesDir)
	if err != nil {
		t.Fatalf("SubmitV2Quiz: %v", err)
	}
	item := submitted.Items[0]
	if !item.Passed || !item.Independent {
		t.Fatalf("unhinted correct answer should be independent pass: %#v", item)
	}
	if !strings.Contains(submitted.Summary, "独立通过 1 题") {
		t.Fatalf("summary did not record independent pass: %q", submitted.Summary)
	}
	card, err := fixture.store.GetConceptCard(fixture.card.ID)
	if err != nil {
		t.Fatalf("reload concept card: %v", err)
	}
	if card.EvidenceLevel != memory.EvidenceVerifiedIndependent {
		t.Fatalf("evidence level = %q, want verified_independent", card.EvidenceLevel)
	}
	if card.LastVerifiedAt != "2026-12-30" {
		t.Fatalf("verified date = %q, want 2026-12-30", card.LastVerifiedAt)
	}
	raw, err := os.ReadFile(card.MarkdownPath)
	if err != nil {
		t.Fatalf("read upgraded markdown: %v", err)
	}
	frontmatter := assertV2Frontmatter(t, string(raw))
	if frontmatter["evidence_level"] != "verified_independent" ||
		frontmatter["last_verified_at"] != "2026-12-30" {
		t.Fatalf("markdown evidence not upgraded: %#v", frontmatter)
	}
}

func TestConceptDistillerQuizWrongAnswerPitfallAndRevealPage(t *testing.T) {
	provider := &llm.MockProvider{}
	fixture := newV2QuizFixture(t, provider)
	provider.Replies = []llm.MockReply{
		{Content: v2QuizGenJSON(t, fixture.card.ID, v2QuizQuestion, v2QuizExpected, v2QuizSnippet)},
	}
	quiz, err := fixture.tutor.StartV2Quiz(context.Background(), V2QuizStartRequest{
		SessionID:     fixture.session.ID,
		ConceptCardID: fixture.card.ID,
		Mode:          "quick",
		Count:         1,
	})
	if err != nil {
		t.Fatalf("StartV2Quiz: %v", err)
	}
	provider.Reset()
	provider.Replies = []llm.MockReply{
		{Content: v2QuizGradeJSON(t, false, "混淆了降维与删列。", v2QuizPitfall)},
	}
	submitted, err := fixture.tutor.SubmitV2Quiz(
		context.Background(),
		quiz,
		[]string{"PCA 就是删除不重要的原始列"},
		fixture.notesDir,
	)
	if err != nil {
		t.Fatalf("SubmitV2Quiz: %v", err)
	}
	item := submitted.Items[0]
	if item.Passed || item.Independent {
		t.Fatalf("wrong answer should not pass: %#v", item)
	}
	if item.PitfallNote != v2QuizPitfall {
		t.Fatalf("pitfall note = %q, want %q", item.PitfallNote, v2QuizPitfall)
	}
	if !strings.Contains(submitted.Summary, "待巩固 1 题") {
		t.Fatalf("summary missing failed count: %q", submitted.Summary)
	}
	if submitted.RevealPage != 7 || submitted.RevealQuote != v2QuizSnippet {
		t.Fatalf("unexpected reveal location: page=%d quote=%q", submitted.RevealPage, submitted.RevealQuote)
	}
	card, err := fixture.store.GetConceptCard(fixture.card.ID)
	if err != nil {
		t.Fatalf("reload concept card: %v", err)
	}
	foundPitfall := false
	for _, pitfall := range card.Pitfalls {
		if pitfall.Description == v2QuizPitfall && pitfall.SessionID == fixture.session.ID {
			foundPitfall = true
		}
	}
	if !foundPitfall {
		t.Fatalf("specific pitfall not recorded on card: %#v", card.Pitfalls)
	}
	if card.EvidenceLevel != memory.EvidenceParaphrased || card.LastVerifiedAt != "" {
		t.Fatalf("wrong answer changed evidence incorrectly: level=%q verified=%q", card.EvidenceLevel, card.LastVerifiedAt)
	}
	raw, err := os.ReadFile(card.MarkdownPath)
	if err != nil {
		t.Fatalf("read synced markdown: %v", err)
	}
	if !strings.Contains(string(raw), v2QuizPitfall) {
		t.Fatalf("markdown missing recorded pitfall:\n%s", string(raw))
	}
}

func TestV2DistillConcurrentCrossSessionNeverDuplicates(t *testing.T) {
	provider := &llm.MockProvider{
		Caps: llm.Capabilities{JSONMode: true},
		Handler: func(_ context.Context, _ llm.Request) (llm.Response, error) {
			return llm.Response{
				Content: `{"concepts":[{"action":"create","canonical_name":"特征值分解","aliases":["EVD"],"course":"线性代数","core_summary":"对称矩阵可正交对角化。","boundaries":["要求矩阵可对角化"]}]}`,
			}, nil
		},
	}
	tutor, store := newV2TestTutor(t, provider, nil)
	s1 := mustV2StudySession(t, store, "会话一")
	s2 := mustV2StudySession(t, store, "会话二")
	notesDir := t.TempDir()

	errs := make(chan error, 2)
	run := func(sid string) {
		_, err := tutor.DistillV2Turn(context.Background(), DistillRequest{
			SessionID: sid,
			Course:    "线性代数",
			UserText:  "讲解一下特征值分解",
			ReplyText: "对称矩阵可正交对角化。",
			NotesDir:  notesDir,
		})
		errs <- err
	}
	go run(s1.ID)
	go run(s2.ID)
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent DistillV2Turn #%d failed: %v", i+1, err)
		}
	}

	cards, err := store.ListConceptCards(memory.ConceptCardFilter{Limit: 20})
	if err != nil {
		t.Fatalf("ListConceptCards: %v", err)
	}
	if len(cards) != 1 {
		t.Fatalf("expected exactly 1 merged card under concurrent distillation, got %d (%+v)", len(cards), cards)
	}
}

func TestV2DistillPreservesSlightlyReframedChineseAnalogy(t *testing.T) {
	provider := &llm.MockProvider{
		Caps: llm.Capabilities{JSONMode: true},
		Handler: func(_ context.Context, _ llm.Request) (llm.Response, error) {
			return llm.Response{
				Content: `{"concepts":[{"action":"create","canonical_name":"死锁","course":"操作系统","core_summary":"多进程互相等待资源形成环路。","student_paraphrased":true,"user_insights":["把死锁比喻成十字路口四辆车互相堵死谁也不肯倒车"]}]}`,
			}, nil
		},
	}
	tutor, store := newV2TestTutor(t, provider, nil)
	s := mustV2StudySession(t, store, "操作系统")
	res, err := tutor.DistillV2Turn(context.Background(), DistillRequest{
		SessionID: s.ID,
		Course:    "操作系统",
		UserText:  "我把死锁理解成十字路口四辆车互相堵死谁也不肯倒车，这样理解对吗？",
		ReplyText: "这个比喻很形象，正好对应循环等待与占有并等待。",
		NotesDir:  t.TempDir(),
	})
	if err != nil {
		t.Fatalf("DistillV2Turn: %v", err)
	}
	if len(res.UpdatedCards) != 1 {
		t.Fatalf("expected 1 card, got %d", len(res.UpdatedCards))
	}
	card := res.UpdatedCards[0]
	if len(card.UserInsights) != 1 || !strings.Contains(card.UserInsights[0].Text, "十字路口") {
		t.Fatalf("expected Chinese learner analogy preserved, got insights=%+v", card.UserInsights)
	}
	if card.EvidenceLevel != memory.EvidenceParaphrased {
		t.Fatalf("expected EvidenceParaphrased, got %s", card.EvidenceLevel)
	}
}

func TestV2DistillSkipsLowInfoAndUpdatesLearnerProfile(t *testing.T) {
	t.Run("low_info_skips_model", func(t *testing.T) {
		provider := &llm.MockProvider{
			Handler: func(_ context.Context, _ llm.Request) (llm.Response, error) {
				return llm.Response{Content: `{"concepts":[]}`}, nil
			},
		}
		tutor, store := newV2TestTutor(t, provider, nil)
		session := mustV2StudySession(t, store, "低信息轮次")
		for _, userText := range []string{"嗯嗯", "继续", "好的，谢谢"} {
			res, err := tutor.DistillV2Turn(context.Background(), DistillRequest{
				SessionID: session.ID,
				UserText:  userText,
				ReplyText: "好的。",
			})
			if err != nil {
				t.Fatalf("DistillV2Turn(%q): %v", userText, err)
			}
			if res.ProfileUpdated || len(res.UpdatedCards) != 0 {
				t.Fatalf("low-info turn should not update anything: %#v", res)
			}
		}
		if calls := provider.Calls(); len(calls) != 0 {
			t.Fatalf("low-info turns should make zero model calls, got %d", len(calls))
		}

		topicProvider := &llm.MockProvider{Replies: []llm.MockReply{{Content: `{"concepts":[]}`}}}
		topicTutor, topicStore := newV2TestTutor(t, topicProvider, nil)
		topicSession := mustV2StudySession(t, topicStore, "新主题")
		if _, err := topicTutor.DistillV2Turn(context.Background(), DistillRequest{
			SessionID: topicSession.ID,
			UserText:  "死锁",
			ReplyText: "死锁是多个进程循环等待资源。",
		}); err != nil {
			t.Fatalf("DistillV2Turn(死锁): %v", err)
		}
		if calls := topicProvider.Calls(); len(calls) != 1 {
			t.Fatalf("substantive topic must not be skipped, calls=%d", len(calls))
		}
	})

	t.Run("student_statement_updates_profile", func(t *testing.T) {
		note := "学生平时写 Java，准备后端面试，喜欢先听生活比喻"
		provider := &llm.MockProvider{
			Handler: func(_ context.Context, _ llm.Request) (llm.Response, error) {
				return llm.Response{Content: mustV2JSON(t, map[string]any{
					"concepts":             []any{},
					"learner_profile_note": note,
				})}, nil
			},
		}
		tutor, store := newV2TestTutor(t, provider, nil)
		session := mustV2StudySession(t, store, "Java 面试")
		res, err := tutor.DistillV2Turn(context.Background(), DistillRequest{
			SessionID: session.ID,
			Course:    "Java",
			UserText:  "我平时写 Java，准备后端面试，喜欢先听生活比喻",
			ReplyText: "明白，我们先用生活里的例子来讲。",
		})
		if err != nil {
			t.Fatalf("DistillV2Turn: %v", err)
		}
		if !res.ProfileUpdated || !strings.Contains(res.UpdatedProfile, "Java") || !strings.Contains(res.UpdatedProfile, "生活比喻") {
			t.Fatalf("profile note was not saved: %#v", res)
		}
		profile, err := store.GetLearnerProfile()
		if err != nil || !strings.Contains(profile.Content, "Java") || !strings.Contains(profile.Content, "生活比喻") {
			t.Fatalf("learner profile not persisted: %+v err=%v", profile, err)
		}
		calls := provider.Calls()
		if len(calls) != 1 || !strings.Contains(calls[0].Messages[0].Content, "learner_profile_note") {
			t.Fatalf("distill prompt missing profile note contract: calls=%d", len(calls))
		}

		dup, err := tutor.DistillV2Turn(context.Background(), DistillRequest{
			SessionID: session.ID,
			Course:    "Java",
			UserText:  "我平时写 Java，准备后端面试，喜欢先听生活比喻",
			ReplyText: "明白，我们先用生活里的例子来讲。",
		})
		if err != nil {
			t.Fatalf("duplicate DistillV2Turn: %v", err)
		}
		if dup.ProfileUpdated {
			t.Fatalf("duplicate profile fact should not update again: %#v", dup)
		}
		profile, err = store.GetLearnerProfile()
		if err != nil || strings.Count(profile.Content, "Java") != 1 {
			t.Fatalf("duplicate profile fact was appended: %+v err=%v", profile, err)
		}
	})

	t.Run("pure_question_does_not_fabricate_profile", func(t *testing.T) {
		provider := &llm.MockProvider{
			Handler: func(_ context.Context, _ llm.Request) (llm.Response, error) {
				return llm.Response{Content: mustV2JSON(t, map[string]any{
					"concepts":             []any{},
					"learner_profile_note": "学生平时写 Java，喜欢先听生活比喻",
				})}, nil
			},
		}
		tutor, store := newV2TestTutor(t, provider, nil)
		session := mustV2StudySession(t, store, "死锁")
		res, err := tutor.DistillV2Turn(context.Background(), DistillRequest{
			SessionID: session.ID,
			UserText:  "请解释一下死锁",
			ReplyText: "死锁是多个进程循环等待资源。",
		})
		if err != nil {
			t.Fatalf("DistillV2Turn: %v", err)
		}
		if res.ProfileUpdated || res.UpdatedProfile != "" {
			t.Fatalf("pure question fabricated profile: %#v", res)
		}
		if _, err := tutor.DistillV2Turn(context.Background(), DistillRequest{
			SessionID: session.ID,
			UserText:  "我还是不懂死锁",
			ReplyText: "你平时写 Java，喜欢先听生活比喻，先记住这句话。",
		}); err != nil {
			t.Fatalf("teacher-only reply DistillV2Turn: %v", err)
		}
		profile, err := store.GetLearnerProfile()
		if err != nil || profile.Content != "" {
			t.Fatalf("teacher words leaked into learner profile: %+v err=%v", profile, err)
		}
	})
}
