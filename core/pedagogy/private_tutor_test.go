package pedagogy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/guardrail"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

type ptFixture struct {
	t       *testing.T
	store   *memory.Store
	tutor   *Tutor
	source  memory.Source
	chunk   memory.Chunk
	kp      memory.KnowledgePoint
	session memory.Session
	target  memory.LearningTarget
	now     *time.Time
}

type ptProvider struct {
	mu     sync.Mutex
	calls  []llm.Request
	chat   func(req llm.Request) (string, error)
	stream func(req llm.Request, onChunk llm.StreamCallback) (llm.Response, error)
}

func (p *ptProvider) Name() string { return "pt-provider" }
func (p *ptProvider) Capabilities() llm.Capabilities {
	return llm.Capabilities{Streaming: true, JSONMode: true}
}
func (p *ptProvider) Chat(_ context.Context, req llm.Request) (llm.Response, error) {
	p.mu.Lock()
	p.calls = append(p.calls, req)
	chat := p.chat
	stream := p.stream
	p.mu.Unlock()
	if chat != nil {
		content, err := chat(req)
		return llm.Response{Content: content, FinishReason: "stop"}, err
	}
	if stream != nil {
		resp, err := stream(req, nil)
		return resp, err
	}
	return llm.Response{}, errors.New("no reply")
}
func (p *ptProvider) StreamChat(_ context.Context, req llm.Request, onChunk llm.StreamCallback) (llm.Response, error) {
	p.mu.Lock()
	p.calls = append(p.calls, req)
	stream := p.stream
	chat := p.chat
	p.mu.Unlock()
	if stream != nil {
		return stream(req, onChunk)
	}
	if chat != nil {
		content, err := chat(req)
		if err != nil {
			return llm.Response{}, err
		}
		if onChunk != nil {
			for _, r := range []rune(content) {
				if err := onChunk(llm.StreamChunk{Delta: string(r)}); err != nil {
					return llm.Response{Content: string(r)}, err
				}
			}
			if err := onChunk(llm.StreamChunk{Done: true}); err != nil {
				return llm.Response{Content: content}, err
			}
		}
		return llm.Response{Content: content, FinishReason: "stop"}, nil
	}
	return llm.Response{}, errors.New("no reply")
}
func (p *ptProvider) Calls() []llm.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]llm.Request(nil), p.calls...)
}

func newPTFixture(t *testing.T, content string, provider llm.Provider, config func(*TutorConfig)) *ptFixture {
	t.Helper()
	store, err := memory.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	source, err := store.SaveSource(memory.Source{Title: "短讲义", SourceType: "text", Subject: "测试学科"})
	if err != nil {
		t.Fatal(err)
	}
	chunk := memory.Chunk{
		ID: "pt-chunk-1", SourceID: source.ID, Seq: 1, Heading: "核心规则",
		Content: content,
	}
	if err := store.SaveChunks(source.ID, []memory.Chunk{chunk}); err != nil {
		t.Fatal(err)
	}
	kp, err := store.SaveKnowledgePoint(memory.KnowledgePoint{
		SourceID: source.ID, ChunkID: chunk.ID, Subject: source.Subject,
		Title: "核心目标", Summary: content, SourceLocator: "第3章 第1页", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := store.CreateSession(memory.Session{
		Subject: source.Subject, SourceID: source.ID, TargetKPID: kp.ID,
		Title: "连续学习", Mode: memory.SessionStudy,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	cfg := TutorConfig{
		Provider: provider, Store: store, NotesDir: t.TempDir(), PassThreshold: 0.8,
		Now: func() time.Time { return now },
	}
	if config != nil {
		config(&cfg)
	}
	tutor, err := NewTutor(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &ptFixture{
		t: t, store: store, tutor: tutor, source: source, chunk: chunk, kp: kp,
		session: session, now: &now,
	}
}

func (f *ptFixture) addTarget(title, goal, chapter string, original *memory.OriginalQuestionRef) memory.LearningTarget {
	f.t.Helper()
	target, err := f.store.SaveLearningTarget(memory.LearningTarget{
		KPID: f.kp.ID, SourceID: f.source.ID, ChunkID: f.chunk.ID, Subject: f.source.Subject,
		Chapter: chapter, Title: title, ActionGoal: goal, Conditions: []string{"按公开条件作答"},
		ShortExample:  "用一个与资料原题不同的短例子说明：" + goal,
		SourceLocator: "第3章 第1页", OriginTag: memory.OriginTagSourceQuestion,
		ExpansionState: memory.ExpansionExpanded, OriginalQuestion: original,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return target
}

func ptText(req llm.Request) string {
	var b strings.Builder
	for _, message := range req.Messages {
		b.WriteString(message.TextContent())
		b.WriteString("\n")
	}
	return b.String()
}

func ptLastUserText(req llm.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == llm.RoleUser {
			return req.Messages[i].TextContent()
		}
	}
	return ""
}

func ptFrozenExpectedFromPrompt(req llm.Request) (string, error) {
	text := ptText(req)
	const snapshotMarker = "冻结题面与评分项：\n"
	const historyMarker = "\n\n历史作答："
	start := strings.Index(text, snapshotMarker)
	if start < 0 {
		return "", errors.New("grading prompt missing frozen snapshot marker")
	}
	start += len(snapshotMarker)
	end := strings.Index(text[start:], historyMarker)
	if end < 0 {
		return "", errors.New("grading prompt missing history marker")
	}
	var snapshot FrozenItemSnapshot
	if err := json.Unmarshal([]byte(text[start:start+end]), &snapshot); err != nil {
		return "", fmt.Errorf("parse frozen snapshot: %w", err)
	}
	if len(snapshot.CheckItems) == 0 {
		return "", errors.New("frozen snapshot has no check_items")
	}
	expected := strings.TrimSpace(snapshot.CheckItems[0].Expected)
	if expected == "" {
		return "", errors.New("frozen snapshot check_items[0].expected is empty")
	}
	return expected, nil
}

func ptJSON(v any) string {
	encoded, _ := json.Marshal(v)
	return string(encoded)
}

func ptGeneratedJSON(question, expected, correct, old string, changeKind string) string {
	return ptJSON(map[string]any{
		"question":            question,
		"question_type":       "concept",
		"public_requirements": "按题目给出的条件给出结论。",
		"check_items": []map[string]any{{
			"seq": 1, "ask": "最终结论", "expected": expected, "weight": 1, "must_hit": true,
		}},
		"max_score":            1,
		"item_origin":          "ai_variant",
		"practice_assumptions": "数据为练习设定。",
		"expected_solution":    expected,
		"task_type":            "apply",
		"discriminative_intent": map[string]any{
			"preserved_skill":      "保持同一能力目标",
			"changed_condition":    "只改变能区分两种方法的条件",
			"correct_prediction":   correct,
			"old_error_prediction": old,
			"observable_diff":      "正确方法和旧错法会得到不同可观察结论。",
			"change_kind":          changeKind,
		},
	})
}

func ptGradingJSON(hit bool, guess bool, hypothesis map[string]any) string {
	status := "miss"
	credit := 0.0
	if hit {
		status = "hit"
		credit = 1.0
	}
	return ptJSON(map[string]any{
		"items": []map[string]any{{
			"seq": 1, "status": status, "revision_op": "replace", "hit": hit,
			"credit": credit, "not_asked": false, "evidence": "对照冻结评分项", "quote": "学生完整原话",
		}},
		"feedback":            "按冻结评分项完成反馈。",
		"is_guess_unverified": guess,
		"error_hypothesis":    hypothesis,
	})
}

func ptStandardStoryHandler(counter *int) func(llm.Request) (string, error) {
	return func(req llm.Request) (string, error) {
		text := ptText(req)
		switch {
		case strings.Contains(text, "独立解题者"):
			return ptJSON(map[string]any{
				"independent_answer": "绿", "ambiguous": false,
				"missing_conditions": []string{}, "alternative_methods": []string{},
			}), nil
		case strings.Contains(text, "独立核对者"):
			return ptJSON(map[string]any{"agreed": true, "notes": "两种表述等价"}), nil
		case strings.Contains(text, "冻结评分语义裁判"):
			switch {
			case strings.Contains(text, "三红两绿") || strings.Contains(text, "算全部五个") ||
				strings.Contains(text, "五票都算"):
				return ptGradingJSON(false, false, map[string]any{
					"description": "把全部五个邻居都算入投票", "student_quote": "一共三红两绿", "unknown": false,
				}), nil
			case strings.Contains(text, "我猜的"):
				return ptGradingJSON(true, true, nil), nil
			case strings.Contains(text, "前三票") || strings.Contains(text, "前三个"):
				return ptGradingJSON(true, false, nil), nil
			default:
				return ptGradingJSON(false, false, map[string]any{
					"description": "", "student_quote": "", "unknown": true,
				}), nil
			}
		case strings.Contains(text, "独立复核者"):
			return ptJSON(map[string]any{
				"decision": "overturned", "rationale": "原答语义等价",
				"items": []map[string]any{{
					"seq": 1, "status": "hit", "revision_op": "replace", "hit": true,
					"credit": 1.0, "not_asked": false, "evidence": "复核命中", "quote": "学生原话",
				}},
			}), nil
		case strings.Contains(text, "discriminative_intent") || strings.Contains(text, "diagnostic_probe_question"):
			*counter++
			return ptGeneratedJSON(
				fmt.Sprintf("新情境辨别题 %d：换一组练习数据，按公开规则判断结果。", *counter),
				"绿", "绿", "红", "discrimination",
			), nil
		case strings.Contains(text, "can_do") && strings.Contains(text, "example"):
			return ptJSON(map[string]any{
				"can_do":      "能按规则独立完成当前目标。",
				"explanation": "先确认公开条件，再按规则得到结论。",
				"example":     "另一个短例：距离最近的三个对象分别为甲、乙、乙，因此得到乙。",
			}), nil
		case strings.Contains(text, "连续追问"):
			return "已承接当前数据继续回答；资料未规定的情形会明确说明尚未指定。", nil
		default:
			return "已按当前上下文回答。", nil
		}
	}
}

func TestPrivateTutorA1ToA8ContinuousStory(t *testing.T) {
	content := "等权规则只取最近的 K 个对象，每个对象各投一票。得票最多且唯一者胜出。本讲义没有规定并列时怎样处理。"
	original := &memory.OriginalQuestionRef{
		SourceID: "source-placeholder", ChunkID: "pt-chunk-1", SourceLocator: "第3章 例1",
		Question: "按由近到远甲、乙、乙、甲、甲，取 K=3，预测结果？", Answer: "乙",
		QuestionNo: "例1",
	}
	counter := 0
	provider := &ptProvider{chat: ptStandardStoryHandler(&counter)}
	f := newPTFixture(t, content, provider, func(cfg *TutorConfig) {
		cfg.Budget.MaxTotalTokens = 40
	})
	original.SourceID = f.source.ID
	target := f.addTarget("选出参与投票的范围", "先圈定参与投票的最近 K 项，再判断唯一多数。", "第3章", original)
	f.target = target
	tieTarget := f.addTarget("识别并列规则缺口", "识别资料是否给出并列时的处理规则。", "第3章", nil)

	// A1：先学后练，保留原题定位并给出不同短例。
	explain, err := f.tutor.ExplainTarget(context.Background(), ExplainTargetRequest{
		SessionID: f.session.ID, TargetID: target.ID,
	})
	if err != nil {
		t.Fatalf("ExplainTarget: %v", err)
	}
	if explain.CanDo == "" || explain.Explanation == "" || explain.Example == "" ||
		explain.OriginalQuestionLocator == "" || explain.Example == original.Question {
		t.Fatalf("incomplete explain result: %+v", explain)
	}
	if strings.Contains(ptText(provider.Calls()[len(provider.Calls())-1]), "答案：乙") {
		t.Fatal("explain prompt leaked hidden original answer")
	}

	// A2：连续追问不计错，也不产生求助污染。
	follow, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		SessionID: f.session.ID, Mode: memory.ModeExplain, Question: "如果 K 取 4 呢？",
	})
	if err != nil {
		t.Fatalf("FollowUpAsk K=4: %v", err)
	}
	if follow.Reply == "" || follow.TaintedIndependence {
		t.Fatalf("unexpected followup: %+v", follow)
	}
	if _, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		SessionID: f.session.ID, Mode: memory.ModeExplain, Question: "如果票数一样多呢？",
	}); err != nil {
		t.Fatalf("FollowUpAsk tie: %v", err)
	}
	events, _ := f.store.ListEvents(f.session.ID, 0)
	if len(events) != 0 {
		t.Fatalf("followups must not create scoring/error events: %d", len(events))
	}

	// A3：直接摸底资料原题，冻结原题且先不给答案。
	diagnostic, err := f.tutor.StartSingleActivity(context.Background(), StartSingleActivityRequest{
		SessionID: f.session.ID, TargetID: target.ID,
		Kind: memory.ActivitySingleDiagnostic, PreferOriginal: true,
	})
	if err != nil {
		t.Fatalf("Start diagnostic: %v", err)
	}
	if diagnostic.CurrentSnapshot == nil || diagnostic.CurrentSnapshot.ItemOrigin != memory.OriginSourceOriginal ||
		diagnostic.CurrentSnapshot.Question != original.Question {
		t.Fatalf("original question did not freeze correctly: %+v", diagnostic.CurrentSnapshot)
	}
	wrongRaw := "甲，一共三甲两乙"
	// Use a generic wrong answer that triggers the model-provided full-range hypothesis.
	wrongRaw = "甲，一共三甲两乙；其实我把五票都算进去了"
	gradedWrong, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: diagnostic.ActivityID, ItemID: diagnostic.CurrentItem.ID,
		RawAnswer: wrongRaw, OpKey: "a3-submit", Kind: memory.AttemptInitial,
	})
	if err == nil {
		// The provider returns miss for 0/1; it should not be a retryable error.
	}
	if gradedWrong.Passed || gradedWrong.Score != 0 || gradedWrong.Weakness == nil {
		t.Fatalf("A3 expected 0/1 weakness: %+v err=%v", gradedWrong, err)
	}
	if gradedWrong.Attempt.RawAnswer != wrongRaw || gradedWrong.Hypothesis == nil ||
		gradedWrong.Hypothesis.TargetID != target.ID || gradedWrong.Hypothesis.Status == memory.HypothesisUnknown {
		t.Fatalf("A3 lost quote or hypothesis attribution: %+v / %+v", gradedWrong.Attempt, gradedWrong.Hypothesis)
	}
	if gradedWrong.Weakness.TargetID != target.ID || gradedWrong.Weakness.RetestBindingToken == "" ||
		gradedWrong.Weakness.NextVerifyGoal == "" {
		t.Fatalf("weakness missing target/binding/next goal: %+v", gradedWrong.Weakness)
	}
	originalScoreAfterA3 := gradedWrong.Activity.ScoreEarned

	// A4：针对性练习先看提示，再正确作答；得到进步但不冒充独立表现，原卷不变。
	practice, err := f.tutor.StartSingleActivity(context.Background(), StartSingleActivityRequest{
		SessionID: f.session.ID, TargetID: target.ID, Kind: memory.ActivitySinglePractice,
		ParentAttemptID: gradedWrong.Attempt.ID, HypothesisID: gradedWrong.Hypothesis.ID,
	})
	if err != nil {
		t.Fatalf("Start practice: %v", err)
	}
	help, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		ActivityID: practice.ActivityID, ItemID: practice.CurrentItem.ID,
		RelevantToItem: boolPointer(true), Question: "提示我应该关注哪一步？",
	})
	if err != nil || !help.TaintedIndependence {
		t.Fatalf("practice help not recorded: %+v err=%v", help, err)
	}
	gradedPractice, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: practice.ActivityID, ItemID: practice.CurrentItem.ID,
		RawAnswer: "只看前三个，其中乙有两票，所以结论是乙。",
		OpKey:     "a4-practice",
	})
	if err != nil {
		t.Fatalf("submit practice: %v", err)
	}
	if !gradedPractice.Passed || gradedPractice.Independence != memory.IndepAssisted ||
		gradedPractice.WeaknessClosed {
		t.Fatalf("assisted practice should pass but not close: %+v", gradedPractice)
	}
	a3Activity, _ := f.store.GetActivity(diagnostic.ActivityID)
	if a3Activity.ScoreEarned != originalScoreAfterA3 || a3Activity.ScoreTotal != 1 {
		t.Fatalf("practice changed original diagnostic score: %+v", a3Activity)
	}

	// A5：自然语言计划只显示范围、时间、覆盖与理由，不泄答案；确认后冻结。
	plan, plannedActivity, err := f.tutor.PlanExam(context.Background(), ExamPlanRequest{
		SessionID:      f.session.ID,
		TargetIDs:      []string{target.ID, tieTarget.ID},
		NaturalRequest: "只练刚才出错的地方，五分钟，先别告诉我答案",
	})
	if err != nil {
		t.Fatalf("PlanExam: %v", err)
	}
	if plannedActivity.Lifecycle != memory.LifecyclePlanning || plan.Kind != memory.ActivityFocusedExam ||
		plan.TimeLimitSec != 300 || plan.RevealPolicy != memory.RevealAfterSubmit ||
		plan.SelectionReasons[target.ID] == "" || plan.QuestionCount == 0 {
		t.Fatalf("unexpected plan: %+v / %+v", plan, plannedActivity)
	}
	if strings.Contains(plannedActivity.PlanJSON, `"expected"`) || strings.Contains(plannedActivity.PlanJSON, "expected_solution") {
		t.Fatal("exam plan preview leaked answer fields")
	}
	frozen, examItems, err := f.tutor.ConfirmAndFreezeExam(context.Background(), plannedActivity.ID, ExamAdjustments{})
	if err != nil {
		t.Fatalf("ConfirmAndFreezeExam: %v", err)
	}
	if frozen.Lifecycle != memory.LifecycleActive || len(examItems) == 0 {
		t.Fatalf("exam not frozen: %+v items=%d", frozen, len(examItems))
	}
	for _, item := range examItems {
		if !item.Frozen {
			t.Fatal("published exam item remained mutable")
		}
	}

	// A6：半截草稿 + 待追问可恢复；同键重复交卷不产生第二条成绩。
	firstItem := examItems[0]
	if err := f.tutor.SaveItemDraft(firstItem.ID, "写了一半的草稿", 0); err != nil {
		t.Fatalf("SaveItemDraft: %v", err)
	}
	if err := f.tutor.FlagItem(firstItem.ID, true, "交卷后想问：为什么这一步？", false); err != nil {
		t.Fatalf("FlagItem: %v", err)
	}
	resumed, err := f.tutor.ResumeActivity(plannedActivity.ID)
	if err != nil {
		t.Fatalf("ResumeActivity: %v", err)
	}
	if resumed.DraftText != "写了一半的草稿" || !strings.Contains(resumed.FollowupNote, "交卷后想问") ||
		!resumed.FlaggedUnsure {
		t.Fatalf("resume lost state: %+v", resumed)
	}
	firstSubmit, firstErr := f.tutor.SubmitExam(context.Background(), SubmitExamRequest{
		ActivityID: plannedActivity.ID, OpKey: "a6-exam-submit",
	})
	if firstErr != nil {
		t.Fatalf("SubmitExam: %v", firstErr)
	}
	if firstSubmit.ScoreTotal <= 0 {
		t.Fatal("exam grading did not produce a denominator")
	}
	secondSubmit, secondErr := f.tutor.SubmitExam(context.Background(), SubmitExamRequest{
		ActivityID: plannedActivity.ID, OpKey: "a6-exam-submit",
	})
	if secondErr != nil || secondSubmit.ScoreEarned != firstSubmit.ScoreEarned {
		t.Fatalf("idempotent exam replay differed: %+v err=%v", secondSubmit, secondErr)
	}
	examAttempts, _ := f.store.ListAttemptsByActivity(plannedActivity.ID)
	for _, item := range examItems {
		count := 0
		for _, attempt := range examAttempts {
			if attempt.ItemID == item.ID {
				count++
			}
		}
		if count > 1 {
			t.Fatalf("duplicate attempt created for %s: %d", item.ID, count)
		}
	}

	// A7：独立复测只关闭该具体盲区，不抹去另一个未验证目标，也不改旧卷。
	otherWeakness, err := f.store.RecordWeakness(memory.Weakness{
		KPID: f.kp.ID, SessionID: f.session.ID, SourceID: f.source.ID, Subject: f.source.Subject,
		Title: tieTarget.Title, Reason: "separate_unverified", Status: memory.WeaknessActive,
		TargetID: tieTarget.ID, TargetSemanticVersion: tieTarget.SemanticVersion,
		NextVerifyGoal: tieTarget.ActionGoal, RetestBindingToken: "tie-bind",
	})
	if err != nil {
		t.Fatal(err)
	}
	weakness := gradedWrong.Weakness
	retest, err := f.tutor.StartTargetRetest(context.Background(), StartTargetRetestRequest{
		SessionID: f.session.ID, WeaknessID: weakness.ID,
		RetestBindingToken:    weakness.RetestBindingToken,
		TargetSemanticVersion: weakness.TargetSemanticVersion,
	})
	if err != nil {
		t.Fatalf("StartTargetRetest: %v", err)
	}
	if retest.CurrentItem.RetestWeaknessID != weakness.ID ||
		retest.CurrentItem.RetestBindingToken != weakness.RetestBindingToken {
		t.Fatalf("retest not strictly bound: %+v", retest.CurrentItem)
	}
	gradedRetest, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: retest.ActivityID, ItemID: retest.CurrentItem.ID,
		RawAnswer: "只看前三个，乙有两票。", OpKey: "a7-retest",
	})
	if err != nil || !gradedRetest.Passed || !gradedRetest.WeaknessClosed ||
		gradedRetest.ClosedWeaknessID != weakness.ID || gradedRetest.Independence != memory.IndepIndependent {
		t.Fatalf("independent retest failed to close bound weakness: %+v err=%v", gradedRetest, err)
	}
	closedWeakness, _ := f.store.GetWeakness(weakness.ID)
	stillActive, _ := f.store.GetWeakness(otherWeakness.ID)
	if closedWeakness.Status != memory.WeaknessResolved || stillActive.Status != memory.WeaknessActive {
		t.Fatalf("closure scope wrong: closed=%s other=%s", closedWeakness.Status, stillActive.Status)
	}
	a3After, _ := f.store.GetActivity(diagnostic.ActivityID)
	if a3After.ScoreEarned != 0 {
		t.Fatal("retest rewrote original exam score")
	}

	// A8：七天后只建议保持抽查，不把时间经过判成错误，也不强制重学。
	*f.now = f.now.Add(7 * 24 * time.Hour)
	recommendation, err := f.tutor.RecommendNextAction(context.Background(), RecommendRequest{
		TargetIDs: []string{target.ID},
	})
	if err != nil {
		t.Fatalf("RecommendNextAction: %v", err)
	}
	if !recommendation.RetentionCheck || recommendation.TargetID != target.ID ||
		recommendation.Action != "retention_check" || recommendation.DaysSinceIndependentPass < 7 ||
		!recommendation.TimeElapseDoesNotMeanWrong {
		t.Fatalf("unexpected retention recommendation: %+v", recommendation)
	}
	activeTargetWeaknesses, _ := f.store.ListWeaknesses(memory.WeaknessFilter{
		TargetID: target.ID, Status: memory.WeaknessActive,
	})
	if len(activeTargetWeaknesses) != 0 {
		t.Fatal("time passage created a new objective weakness")
	}
}

func boolPointer(value bool) *bool { return &value }

func TestPrivateTutorKNNAndOSCounterfactuals(t *testing.T) {
	type counterCase struct {
		name       string
		rawAnswer  string
		hypothesis string
		unknown    bool
		confirm    bool
	}
	families := []struct {
		name       string
		content    string
		targetGoal string
		originalQ  string
		correct    string
		cases      []counterCase
	}{
		{
			name: "KNN", content: "等权 K 近邻规则只取最近的 K 个对象，每个对象各投一票。",
			targetGoal: "先确定参与投票的邻居范围，再计算多数结果。",
			originalQ:  "按由近到远红、绿、绿、红、红，取 K=3，预测颜色？", correct: "绿",
			cases: []counterCase{
				{name: "只有最近一个", rawAnswer: "红，最近那个是红。", hypothesis: "只看了最近一个邻居"},
				{name: "计算了全部五个", rawAnswer: "红，一共三个红、两个绿。", hypothesis: "把全部五个邻居都纳入投票"},
				{name: "只答红原因未知", rawAnswer: "红", hypothesis: "", unknown: true},
			},
		},
		{
			name: "OS", content: "进程的等待事件完成后取得运行条件，真正占用处理器还需要被调度器选中。",
			targetGoal: "区分“具备运行条件”与“实际获得处理器”这两个状态条件。",
			originalQ:  "进程等待的输入输出已经完成，但尚未被调度器选中，此时是什么状态？", correct: "就绪",
			cases: []counterCase{
				{name: "误把具备条件当运行", rawAnswer: "运行态，输入输出完成就可以运行了。", hypothesis: "混淆具备运行条件与实际获得处理器"},
				{name: "误把未获得处理器当阻塞", rawAnswer: "阻塞态，因为还没有拿到处理器。", hypothesis: "混淆等待事件与等待调度"},
				{name: "只答运行态原因未知", rawAnswer: "运行态", hypothesis: "", unknown: true},
			},
		},
	}
	for _, family := range families {
		for _, tc := range family.cases {
			t.Run(family.name+"/"+tc.name, func(t *testing.T) {
				currentExpected := family.correct
				generatedCount := 0
				provider := &ptProvider{}
				provider.chat = func(req llm.Request) (string, error) {
					text := ptText(req)
					switch {
					case strings.Contains(text, "独立解题者"):
						return ptJSON(map[string]any{
							"independent_answer": currentExpected, "ambiguous": false,
							"missing_conditions": []string{}, "alternative_methods": []string{},
						}), nil
					case strings.Contains(text, "冻结评分语义裁判"):
						if tc.unknown {
							return ptGradingJSON(false, false, map[string]any{
								"description": "", "student_quote": tc.rawAnswer, "unknown": true,
							}), nil
						}
						return ptGradingJSON(false, false, map[string]any{
							"description": tc.hypothesis, "student_quote": tc.rawAnswer, "unknown": false,
						}), nil
					case strings.Contains(text, "discriminative_intent") || strings.Contains(text, "diagnostic_probe_question"):
						generatedCount++
						if tc.unknown {
							currentExpected = fmt.Sprintf("诊断结论%d", generatedCount)
							return ptJSON(map[string]any{
								"question":                  fmt.Sprintf("诊断问题：针对目标「%s」，你刚才实际先做了哪一步？", family.targetGoal),
								"diagnostic_probe_question": fmt.Sprintf("诊断问题：针对目标「%s」，你刚才实际先做了哪一步？", family.targetGoal),
								"question_type":             "concept",
								"check_items": []map[string]any{{
									"seq": 1, "ask": "说明步骤", "expected": currentExpected,
									"weight": 1, "must_hit": true,
								}},
								"max_score": 1, "item_origin": "ai_variant",
								"expected_solution": currentExpected, "task_type": "apply",
							}), nil
						}
						currentExpected = fmt.Sprintf("可观察结论%d", generatedCount)
						return ptGeneratedJSON(
							fmt.Sprintf("公开条件变化题 %d：比较两种条件并分别给出结论。", generatedCount),
							currentExpected, currentExpected, "旧方法仍给出相同旧结论", "discrimination",
						), nil
					default:
						return "已回应。", nil
					}
				}
				f := newPTFixture(t, family.content, provider, nil)
				original := &memory.OriginalQuestionRef{
					SourceID: f.source.ID, ChunkID: f.chunk.ID, SourceLocator: "第1页",
					Question: family.originalQ, Answer: family.correct,
				}
				target := f.addTarget(family.name+"目标", family.targetGoal, "第1章", original)
				view, err := f.tutor.StartSingleActivity(context.Background(), StartSingleActivityRequest{
					SessionID: f.session.ID, TargetID: target.ID,
					Kind: memory.ActivitySingleDiagnostic, PreferOriginal: true,
				})
				if err != nil {
					t.Fatal(err)
				}
				result, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
					ActivityID: view.ActivityID, ItemID: view.CurrentItem.ID,
					RawAnswer: tc.rawAnswer, OpKey: "counter-" + family.name + "-" + tc.name,
				})
				if err != nil {
					t.Fatal(err)
				}
				if result.Passed || result.Score != 0 || result.Hypothesis == nil {
					t.Fatalf("expected same 0 score with hypothesis: %+v", result)
				}
				if tc.unknown {
					if result.Hypothesis.Status != memory.HypothesisUnknown || result.Hypothesis.Description != "" {
						t.Fatalf("unknown cause was fabricated: %+v", result.Hypothesis)
					}
				} else if result.Hypothesis.Status != memory.HypothesisProposed || result.Hypothesis.Description != tc.hypothesis {
					t.Fatalf("hypothesis mismatch: %+v", result.Hypothesis)
				}
				if tc.confirm {
					if err := f.tutor.CorrectErrorHypothesis(result.Hypothesis.ID, memory.HypothesisConfirmed, "学生确认"); err != nil {
						t.Fatal(err)
					}
				}
				recommendation, err := f.tutor.RecommendNextAction(context.Background(), RecommendRequest{
					TargetIDs: []string{target.ID},
				})
				if err != nil {
					t.Fatal(err)
				}
				if tc.unknown && recommendation.Action != "diagnostic" {
					t.Fatalf("unknown cause should get diagnostic probe: %+v", recommendation)
				}
				if !tc.unknown && recommendation.Action != "practice" {
					t.Fatalf("known cause should get discriminating practice: %+v", recommendation)
				}
				if recommendation.WhyNow == "" || recommendation.TargetID != target.ID {
					t.Fatalf("missing concrete why-now: %+v", recommendation)
				}
				snapshot, intent, err := f.tutor.GenerateDiscriminativeVariant(context.Background(), VariantRequest{
					TargetID: target.ID, HypothesisID: result.Hypothesis.ID,
					ParentAttemptID: result.Attempt.ID, ChangeKind: "discrimination",
					RequireBlindSolve: !tc.unknown,
				})
				if err != nil {
					t.Fatalf("GenerateDiscriminativeVariant: %v", err)
				}
				if snapshot.Question == "" || intent.PreservedSkill == "" {
					t.Fatalf("missing variant content: %+v / %+v", snapshot, intent)
				}
				if !tc.unknown {
					if intent.CorrectPrediction == "" || intent.OldErrorPrediction == "" ||
						normalizeComparableText(intent.CorrectPrediction) == normalizeComparableText(intent.OldErrorPrediction) {
						t.Fatalf("variant cannot distinguish old and correct methods: %+v", intent)
					}
				} else if !strings.Contains(snapshot.Question, "诊断问题") {
					t.Fatalf("unknown hypothesis should prefer diagnostic probe: %q", snapshot.Question)
				}
			})
		}
	}
	t.Run("production code has no subject keyword grading table", func(t *testing.T) {
		files := []string{"activity.go", "tutor_modes.go", "exam.go", "m3_longterm.go", "types.go", "tutor.go", "state.go"}
		forbidden := []string{"KNN", "运行态", "阻塞态", "就绪态", "红、绿", "红，绿", "三红两绿"}
		for _, name := range files {
			content, err := os.ReadFile(filepath.Join(".", name))
			if err != nil {
				t.Fatal(err)
			}
			for _, keyword := range forbidden {
				if strings.Contains(string(content), keyword) {
					t.Fatalf("production file %s contains subject-specific grading keyword %q", name, keyword)
				}
			}
		}
	})
}

func TestPrivateTutorR2b01SkippedUnrevealedItemKeepsHelpBoundary(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		return "不应展示当前未揭晓题的帮助。", nil
	}
	f := newPTFixture(t, "公开材料：跳题后仍未揭晓。", provider, nil)
	target := f.addTarget("跳题求助边界目标", "验证跳题后仍保持求助边界。", "第1章", nil)
	snapshot := ptSnapshot("第一题：选择正确选项。", FrozenCheckItem{
		Seq: 1, Ask: "选项", Expected: "乙", Weight: 1, MustHit: true,
	})

	t.Run("no_help_during_exam", func(t *testing.T) {
		callsBefore := len(provider.Calls())
		activity, items := ptInsertFrozenItems(
			t, f, memory.ActivityMockExam, memory.HelpNoHelpDuringExam,
			memory.RevealAfterSubmit, target, snapshot,
		)
		if err := f.tutor.FlagItem(items[0].ID, false, "", true); err != nil {
			t.Fatalf("FlagItem skip: %v", err)
		}
		result, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
			ActivityID: activity.ID, ItemID: items[0].ID, RelevantToItem: boolPointer(true),
			HelpAuthorized: true, Question: "请直接告诉我这道题选什么",
		})
		if err != nil {
			t.Fatalf("FollowUpAsk: %v", err)
		}
		if !result.Refused || result.TaintedIndependence {
			t.Fatalf("闭卷跳题后的相关追问必须拒绝且不污染独立性: %+v", result)
		}
		displayed, err := f.store.ListHelpEvents(memory.HelpEventFilter{
			ItemID: items[0].ID, Stage: memory.HelpDisplayed,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(displayed) != 0 {
			t.Fatalf("闭卷跳题后不得记录 HelpDisplayed: %+v", displayed)
		}
		if len(provider.Calls()) != callsBefore {
			t.Fatalf("闭卷跳题后不得调用模型展示帮助: calls=%d want=%d", len(provider.Calls()), callsBefore)
		}
	})

	t.Run("warn_before_help", func(t *testing.T) {
		callsBefore := len(provider.Calls())
		activity, items := ptInsertFrozenItems(
			t, f, memory.ActivityFocusedExam, memory.HelpWarnBefore,
			memory.RevealAfterSubmit, target, snapshot,
		)
		if err := f.tutor.FlagItem(items[0].ID, false, "", true); err != nil {
			t.Fatalf("FlagItem skip: %v", err)
		}
		result, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
			ActivityID: activity.ID, ItemID: items[0].ID, RelevantToItem: boolPointer(true),
			Question: "请解释一下这道题",
		})
		if err != nil {
			t.Fatalf("FollowUpAsk: %v", err)
		}
		if !result.NeedsHelpConfirmation || result.TaintedIndependence {
			t.Fatalf("warn_before 跳题后的相关追问必须先确认求助: %+v", result)
		}
		displayed, err := f.store.ListHelpEvents(memory.HelpEventFilter{
			ItemID: items[0].ID, Stage: memory.HelpDisplayed,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(displayed) != 0 {
			t.Fatalf("确认前不得记录 HelpDisplayed: %+v", displayed)
		}
		if len(provider.Calls()) != callsBefore {
			t.Fatalf("确认前不得调用模型展示帮助: calls=%d want=%d", len(provider.Calls()), callsBefore)
		}
	})
}

func TestPrivateTutorR2b02SubmitExamRestoresSkippedItemOnExplicitNewAnswer(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		answer := ptLastUserText(req)
		expected, err := ptFrozenExpectedFromPrompt(req)
		if err != nil {
			return "", err
		}
		hit := strings.TrimSpace(answer) == expected
		status, credit := "miss", 0.0
		if hit {
			status, credit = "hit", 1.0
		}
		return ptGradingVerdict([]map[string]any{
			ptVerdictItem(1, "replace", status, hit, credit, false, answer),
		}, false, nil), nil
	}
	f := newPTFixture(t, "公开材料：跳题后交卷携带新答案应恢复并计分。", provider, nil)
	target := f.addTarget("跳题恢复目标", "验证交卷入口显式新答案恢复跳过题位。", "第1章", nil)
	snapshot := ptSnapshot("第一题：请作答。", FrozenCheckItem{
		Seq: 1, Ask: "结论", Expected: "乙", Weight: 1, MustHit: true,
	})

	entryCases := []struct {
		name  string
		build func(itemID string) SubmitExamRequest
	}{
		{
			name: "answers",
			build: func(itemID string) SubmitExamRequest {
				return SubmitExamRequest{Answers: map[string]string{itemID: "乙"}}
			},
		},
		{
			name: "drafts",
			build: func(itemID string) SubmitExamRequest {
				return SubmitExamRequest{Drafts: map[string]string{itemID: "乙"}}
			},
		},
		{
			name: "item_answers",
			build: func(itemID string) SubmitExamRequest {
				return SubmitExamRequest{ItemAnswers: []ExamAnswerInput{{ItemID: itemID, RawAnswer: "乙"}}}
			},
		},
	}
	for _, tc := range entryCases {
		t.Run(tc.name, func(t *testing.T) {
			activity, items := ptInsertFrozenItems(
				t, f, memory.ActivityFocusedExam, memory.HelpAllow,
				memory.RevealAfterSubmit, target, snapshot,
			)
			if err := f.tutor.FlagItem(items[0].ID, false, "", true); err != nil {
				t.Fatalf("FlagItem skip: %v", err)
			}
			req := tc.build(items[0].ID)
			req.ActivityID = activity.ID
			req.OpKey = "r2b02-" + tc.name
			callsBefore := len(provider.Calls())

			debrief, err := f.tutor.SubmitExam(context.Background(), req)
			if err != nil {
				t.Fatalf("SubmitExam: %v", err)
			}
			if !debrief.FullyGraded || debrief.ScoreTotal != 1 || debrief.ScoreEarned != 1 {
				t.Fatalf("显式新答案未正常评分 1/1: %+v", debrief)
			}
			attempts, err := f.store.ListAttemptsByItem(items[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(attempts) != 1 {
				t.Fatalf("attempts = %d, want 1: %+v", len(attempts), attempts)
			}
			if attempts[0].RawAnswer != "乙" || attempts[0].EarnedScore != 1 ||
				attempts[0].GradingStatus != memory.GradingGraded {
				t.Fatalf("恢复后的题位评分作答不符: %+v", attempts[0])
			}
			item, err := f.store.GetActivityItem(items[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			if item.ItemStatus != memory.ItemAnswered {
				t.Fatalf("跳过题位未恢复并完成作答: %+v", item)
			}
			if got := len(provider.Calls()) - callsBefore; got != 1 {
				t.Fatalf("首次交卷评分调用 = %d, want 1", got)
			}

			replayed, err := f.tutor.SubmitExam(context.Background(), req)
			if err != nil {
				t.Fatalf("幂等重放 SubmitExam: %v", err)
			}
			if replayed.ScoreEarned != 1 || replayed.ScoreTotal != 1 {
				t.Fatalf("幂等重放评分不符: %+v", replayed)
			}
			attemptsAfter, err := f.store.ListAttemptsByItem(items[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(attemptsAfter) != 1 {
				t.Fatalf("幂等重放新增了 attempt: %d", len(attemptsAfter))
			}
			if got := len(provider.Calls()) - callsBefore; got != 1 {
				t.Fatalf("幂等重放不得再次调用模型: calls=%d", got)
			}
		})
	}

	controlCases := []struct {
		name  string
		draft string
	}{
		{name: "unchanged_draft_after_skip", draft: "乙"},
		{name: "empty_override_after_skip", draft: ""},
	}
	for _, tc := range controlCases {
		t.Run(tc.name, func(t *testing.T) {
			activity, items := ptInsertFrozenItems(
				t, f, memory.ActivityFocusedExam, memory.HelpAllow,
				memory.RevealAfterSubmit, target, snapshot,
			)
			if err := f.tutor.SaveItemDraft(items[0].ID, "乙", items[0].DraftRevision); err != nil {
				t.Fatalf("SaveItemDraft: %v", err)
			}
			current, err := f.store.GetActivityItem(items[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.tutor.FlagItem(current.ID, false, "", true); err != nil {
				t.Fatalf("FlagItem skip: %v", err)
			}
			callsBefore := len(provider.Calls())
			debrief, err := f.tutor.SubmitExam(context.Background(), SubmitExamRequest{
				ActivityID: activity.ID,
				OpKey:      "r2b02-control-" + tc.name,
				Drafts:     map[string]string{items[0].ID: tc.draft},
			})
			if err != nil {
				t.Fatalf("SubmitExam: %v", err)
			}
			attempts, err := f.store.ListAttemptsByItem(items[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(attempts) != 0 || debrief.ScoreEarned != 0 || debrief.Coverage.SkippedCount != 1 {
				t.Fatalf("明确跳过的题位不应计分: attempts=%+v debrief=%+v", attempts, debrief)
			}
			item, err := f.store.GetActivityItem(items[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			if item.ItemStatus != memory.ItemSkipped {
				t.Fatalf("对照组应保持 ItemSkipped: %+v", item)
			}
			if got := len(provider.Calls()) - callsBefore; got != 0 {
				t.Fatalf("跳过题位不应调用评分模型: calls=%d", got)
			}
		})
	}
}

func TestPrivateTutorExamAfterSubmitGuardAndFinalDraftGrading(t *testing.T) {
	t.Run("after_submit exam rejects early grading and grades final drafts once", func(t *testing.T) {
		var mu sync.Mutex
		var gradedAnswers []string
		provider := &ptProvider{}
		provider.chat = func(req llm.Request) (string, error) {
			answer := ptLastUserText(req)
			expected, parseErr := ptFrozenExpectedFromPrompt(req)
			if parseErr != nil {
				return "", parseErr
			}
			mu.Lock()
			gradedAnswers = append(gradedAnswers, answer)
			mu.Unlock()
			hit := strings.TrimSpace(answer) == expected
			status, credit := "miss", 0.0
			if hit {
				status, credit = "hit", 1.0
			}
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", status, hit, credit, false, answer),
			}, false, nil), nil
		}
		f := newPTFixture(t, "公开材料：交卷后揭晓整卷交卷前不得判分。", provider, nil)
		target := f.addTarget("交卷后揭晓目标", "验证整卷交卷前只存草稿、交卷后按最终草稿判分。", "第1章", nil)
		snapshots := []FrozenItemSnapshot{
			ptSnapshot("第一题：请作答。", FrozenCheckItem{Seq: 1, Ask: "结论", Expected: "乙", Weight: 1, MustHit: true}),
			ptSnapshot("第二题：请作答。", FrozenCheckItem{Seq: 1, Ask: "结论", Expected: "甲", Weight: 1, MustHit: true}),
		}
		activity, items := ptInsertFrozenItems(t, f, memory.ActivityFocusedExam, memory.HelpAllow, memory.RevealAfterSubmit, target, snapshots...)

		if _, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
			ActivityID: activity.ID, ItemID: items[0].ID, RawAnswer: "甲", OpKey: "early-grade",
		}); !errors.Is(err, ErrExamNotSubmitted) {
			t.Fatalf("early exam grading should return ErrExamNotSubmitted, got %v", err)
		}
		if attempts, _ := f.store.ListAttemptsByActivity(activity.ID); len(attempts) != 0 {
			t.Fatalf("early grading created %d attempts", len(attempts))
		}
		if weaknesses, _ := f.store.ListWeaknesses(memory.WeaknessFilter{TargetID: target.ID}); len(weaknesses) != 0 {
			t.Fatalf("early grading created %d weaknesses", len(weaknesses))
		}
		if evidence, _ := f.store.ListTargetEvidence(memory.EvidenceFilter{TargetID: target.ID}); len(evidence) != 0 {
			t.Fatalf("early grading created %d evidence rows", len(evidence))
		}
		if calls := provider.Calls(); len(calls) != 0 {
			t.Fatalf("early grading called model %d times", len(calls))
		}
		if reloaded, _ := f.store.GetActivityItem(items[0].ID); reloaded.ActiveAttemptID != "" || reloaded.ItemStatus != memory.ItemPending {
			t.Fatalf("early grading mutated item: %+v", reloaded)
		}

		if err := f.tutor.SaveItemDraft(items[0].ID, "甲", 0); err != nil {
			t.Fatal(err)
		}
		if err := f.tutor.SaveItemDraft(items[0].ID, "乙", 1); err != nil {
			t.Fatal(err)
		}
		if err := f.tutor.SaveItemDraft(items[1].ID, "乙", 0); err != nil {
			t.Fatal(err)
		}
		if err := f.tutor.SaveItemDraft(items[1].ID, "甲", 1); err != nil {
			t.Fatal(err)
		}

		debrief, err := f.tutor.SubmitExam(context.Background(), SubmitExamRequest{
			ActivityID: activity.ID, OpKey: "after-submit-final-draft",
		})
		if err != nil {
			t.Fatalf("SubmitExam: %v", err)
		}
		if !debrief.FullyGraded || debrief.ScoreTotal != 2 || debrief.ScoreEarned != 2 {
			t.Fatalf("unexpected debrief after final draft grading: %+v", debrief)
		}
		debriefItems := map[string]ExamDebriefItem{}
		for _, item := range debrief.Items {
			debriefItems[item.ItemID] = item
		}
		attempts, _ := f.store.ListAttemptsByActivity(activity.ID)
		if len(attempts) != 2 {
			t.Fatalf("SubmitExam created %d attempts, want 2", len(attempts))
		}
		byItem := map[string][]memory.Attempt{}
		for _, attempt := range attempts {
			byItem[attempt.ItemID] = append(byItem[attempt.ItemID], attempt)
		}
		for index, want := range []string{"乙", "甲"} {
			debriefItem, ok := debriefItems[items[index].ID]
			if !ok || debriefItem.RawAnswer != want ||
				debriefItem.EarnedScore != 1 || debriefItem.MaxScore != 1 {
				t.Fatalf("item %d debrief = %+v, want raw=%q score=1/1", index, debriefItem, want)
			}
			itemAttempts := byItem[items[index].ID]
			if len(itemAttempts) != 1 {
				t.Fatalf("item %d has %d attempts, want 1", index, len(itemAttempts))
			}
			if itemAttempts[0].RawAnswer != want || itemAttempts[0].Kind != memory.AttemptInitial ||
				itemAttempts[0].GradingStatus != memory.GradingGraded ||
				itemAttempts[0].EarnedScore != 1 || itemAttempts[0].MaxScore != 1 {
				t.Fatalf("item %d graded with %+v, want final draft %q", index, itemAttempts[0], want)
			}
		}
		mu.Lock()
		gotGraded := append([]string(nil), gradedAnswers...)
		mu.Unlock()
		if len(gotGraded) != 2 {
			t.Fatalf("grading calls = %d, want 2", len(gotGraded))
		}
		seen := map[string]int{}
		for _, answer := range gotGraded {
			seen[answer]++
		}
		if seen["乙"] != 1 || seen["甲"] != 1 {
			t.Fatalf("graded answers = %v, want one 乙 and one 甲", gotGraded)
		}

		replayed, err := f.tutor.SubmitExam(context.Background(), SubmitExamRequest{
			ActivityID: activity.ID, OpKey: "after-submit-final-draft",
		})
		if err != nil || replayed.ScoreEarned != debrief.ScoreEarned {
			t.Fatalf("idempotent SubmitExam replay failed: %+v err=%v", replayed, err)
		}
		if attempts, _ := f.store.ListAttemptsByActivity(activity.ID); len(attempts) != 2 {
			t.Fatalf("SubmitExam replay created extra attempts: %d", len(attempts))
		}
		if calls := provider.Calls(); len(calls) != 2 {
			t.Fatalf("SubmitExam replay called model again: %d calls", len(calls))
		}
	})

	t.Run("skipped item with non-empty draft is restored and graded on submit", func(t *testing.T) {
		provider := &ptProvider{}
		provider.chat = func(req llm.Request) (string, error) {
			answer := ptLastUserText(req)
			expected, parseErr := ptFrozenExpectedFromPrompt(req)
			if parseErr != nil {
				return "", parseErr
			}
			hit := strings.TrimSpace(answer) == expected
			status, credit := "miss", 0.0
			if hit {
				status, credit = "hit", 1.0
			}
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", status, hit, credit, false, answer),
			}, false, nil), nil
		}
		f := newPTFixture(t, "公开材料：跳过题位重新填写草稿后应按最终草稿计分。", provider, nil)
		target := f.addTarget("跳过恢复目标", "验证跳过题位填写非空草稿后恢复待作答并正常判分。", "第1章", nil)
		snapshot := ptSnapshot("第一题：请作答。", FrozenCheckItem{Seq: 1, Ask: "结论", Expected: "乙", Weight: 1, MustHit: true})
		activity, items := ptInsertFrozenItems(t, f, memory.ActivityFocusedExam, memory.HelpAllow, memory.RevealAfterSubmit, target, snapshot)

		if err := f.tutor.FlagItem(items[0].ID, false, "", true); err != nil {
			t.Fatalf("FlagItem skip: %v", err)
		}
		if err := f.tutor.SaveItemDraft(items[0].ID, "   ", 0); err != nil {
			t.Fatalf("SaveItemDraft empty: %v", err)
		}
		skipped, err := f.store.GetActivityItem(items[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		if skipped.ItemStatus != memory.ItemSkipped {
			t.Fatalf("empty draft changed skipped status: %+v", skipped)
		}
		if err := f.tutor.SaveItemDraft(items[0].ID, "乙", skipped.DraftRevision); err != nil {
			t.Fatalf("SaveItemDraft non-empty: %v", err)
		}
		restored, err := f.store.GetActivityItem(items[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		if restored.ItemStatus != memory.ItemPending || restored.DraftText != "乙" {
			t.Fatalf("non-empty draft did not restore pending item: %+v", restored)
		}

		debrief, err := f.tutor.SubmitExam(context.Background(), SubmitExamRequest{
			ActivityID: activity.ID,
			OpKey:      "skipped-draft-restored",
		})
		if err != nil {
			t.Fatalf("SubmitExam: %v", err)
		}
		if !debrief.FullyGraded || debrief.ScoreTotal != 1 || debrief.ScoreEarned != 1 {
			t.Fatalf("unexpected debrief for restored skipped item: %+v", debrief)
		}
		attempts, err := f.store.ListAttemptsByActivity(activity.ID)
		if err != nil || len(attempts) != 1 {
			t.Fatalf("attempts after submit = %+v, err=%v", attempts, err)
		}
		if attempts[0].ItemID != items[0].ID || attempts[0].RawAnswer != "乙" ||
			attempts[0].EarnedScore != 1 || attempts[0].MaxScore != 1 {
			t.Fatalf("unexpected restored item attempt: %+v", attempts[0])
		}
	})

	t.Run("immediate reveal exam revises changed draft once on submit", func(t *testing.T) {
		var mu sync.Mutex
		var gradedAnswers []string
		var gradingTexts []string
		provider := &ptProvider{}
		provider.chat = func(req llm.Request) (string, error) {
			answer := ptLastUserText(req)
			mu.Lock()
			gradedAnswers = append(gradedAnswers, answer)
			gradingTexts = append(gradingTexts, ptText(req))
			mu.Unlock()
			hit := answer == "最终答案乙"
			status, credit := "miss", 0.0
			if hit {
				status, credit = "hit", 1.0
			}
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", status, hit, credit, false, answer),
			}, false, nil), nil
		}
		f := newPTFixture(t, "公开材料：立即揭晓整卷交卷修订。", provider, nil)
		target := f.addTarget("立即揭晓目标", "验证交卷时按最终草稿修订判分。", "第1章", nil)
		snapshot := ptSnapshot("立即揭晓题：请作答。", FrozenCheckItem{Seq: 1, Ask: "结论", Expected: "最终答案乙", Weight: 1, MustHit: true})
		activity, item := ptInsertFrozenItem(t, f, memory.ActivityComprehensiveExam, memory.HelpAllow, memory.RevealImmediate, target, snapshot)

		initial, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
			ActivityID: activity.ID, ItemID: item.ID, RawAnswer: "初始答案甲", OpKey: "immediate-initial",
		})
		if err != nil {
			t.Fatalf("immediate reveal exam should grade before submit: %v", err)
		}
		if initial.Activity.Lifecycle != memory.LifecycleActive {
			t.Fatalf("exam activity should stay active before submit: %s", initial.Activity.Lifecycle)
		}
		if err := f.tutor.SaveItemDraft(item.ID, "最终答案乙", 0); err != nil {
			t.Fatalf("SaveItemDraft after immediate grading: %v", err)
		}

		debrief, err := f.tutor.SubmitExam(context.Background(), SubmitExamRequest{
			ActivityID: activity.ID, OpKey: "immediate-submit",
		})
		if err != nil {
			t.Fatalf("SubmitExam: %v", err)
		}
		if !debrief.FullyGraded || debrief.ScoreTotal != 1 || debrief.ScoreEarned != 1 {
			t.Fatalf("final draft should be graded on submit: %+v", debrief)
		}
		attempts, _ := f.store.ListAttemptsByItem(item.ID)
		if len(attempts) != 2 {
			t.Fatalf("attempts = %d, want initial + revision = 2", len(attempts))
		}
		if attempts[0].Kind != memory.AttemptInitial || attempts[0].RawAnswer != "初始答案甲" ||
			attempts[1].Kind != memory.AttemptRevision || attempts[1].RawAnswer != "最终答案乙" ||
			attempts[1].RoundNo != 2 || attempts[1].GradingStatus != memory.GradingGraded {
			t.Fatalf("unexpected revision attempt chain: %+v / %+v", attempts[0], attempts[1])
		}
		mu.Lock()
		answers := append([]string(nil), gradedAnswers...)
		texts := append([]string(nil), gradingTexts...)
		mu.Unlock()
		if len(answers) != 2 || answers[0] != "初始答案甲" || answers[1] != "最终答案乙" {
			t.Fatalf("graded answers = %v, want initial then final draft", answers)
		}
		if !strings.Contains(texts[1], "用于 keep 的上一有效作答") || !strings.Contains(texts[1], "初始答案甲") {
			t.Fatalf("revision grading did not use prior attempt context: %s", texts[1])
		}

		resumed, err := f.tutor.ResumeExamGrading(context.Background(), activity.ID)
		if err != nil || !resumed.FullyGraded {
			t.Fatalf("ResumeExamGrading: %+v err=%v", resumed, err)
		}
		if again, _ := f.store.ListAttemptsByItem(item.ID); len(again) != 2 {
			t.Fatalf("ResumeExamGrading duplicated revision: %d attempts", len(again))
		}
		if calls := provider.Calls(); len(calls) != 2 {
			t.Fatalf("ResumeExamGrading called model again: %d calls", len(calls))
		}
	})
}

func TestPrivateTutorSingleActivityGradedLifecycleAndRetryRevision(t *testing.T) {
	for _, kind := range []memory.ActivityKind{memory.ActivitySingleDiagnostic, memory.ActivitySinglePractice} {
		t.Run(string(kind), func(t *testing.T) {
			provider := &ptProvider{}
			provider.chat = func(req llm.Request) (string, error) {
				answer := ptLastUserText(req)
				hit := strings.Contains(answer, "正确")
				status, credit := "miss", 0.0
				if hit {
					status, credit = "hit", 1.0
				}
				return ptGradingVerdict([]map[string]any{
					ptVerdictItem(1, "replace", status, hit, credit, false, answer),
				}, false, nil), nil
			}
			f := newPTFixture(t, "公开材料：单题活动判分流转契约。", provider, nil)
			target := f.addTarget("单题流转目标", "验证单题判分后进入 graded 且可补答修订。", "第1章", nil)
			snapshot := ptSnapshot("单题：请作答。", FrozenCheckItem{Seq: 1, Ask: "结论", Expected: "正确结论", Weight: 1, MustHit: true})
			activity, item := ptInsertFrozenItem(t, f, kind, memory.HelpAllow, memory.RevealAfterSubmit, target, snapshot)

			first, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
				ActivityID: activity.ID, ItemID: item.ID, RawAnswer: "错误答案", OpKey: "single-first", Kind: memory.AttemptInitial,
			})
			if err != nil {
				t.Fatalf("single activity %s should not be blocked by after_submit guard: %v", kind, err)
			}
			if first.Activity.Lifecycle != memory.LifecycleGraded {
				t.Fatalf("single activity did not transition to graded: %s", first.Activity.Lifecycle)
			}
			reloaded, _ := f.store.GetActivity(activity.ID)
			if reloaded.Lifecycle != memory.LifecycleGraded {
				t.Fatalf("reloaded single activity lifecycle = %s, want graded", reloaded.Lifecycle)
			}
			if err := f.tutor.SaveItemDraft(item.ID, "判分后改草稿", 0); err == nil {
				t.Fatal("SaveItemDraft should stay rejected after grading")
			}
			if err := f.tutor.FlagItem(item.ID, true, "判分后补记", false); err == nil {
				t.Fatal("FlagItem should stay rejected after grading")
			}

			retry, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
				ActivityID: activity.ID, ItemID: item.ID, RawAnswer: "正确补答", OpKey: "single-retry", Kind: memory.AttemptRetry,
			})
			if err != nil || !retry.Passed || retry.Attempt.Kind != memory.AttemptRetry {
				t.Fatalf("graded single activity rejected retry: %+v err=%v", retry, err)
			}
			if retry.Activity.Lifecycle != memory.LifecycleGraded {
				t.Fatalf("retry changed graded lifecycle: %s", retry.Activity.Lifecycle)
			}

			revision, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
				ActivityID: activity.ID, ItemID: item.ID, RawAnswer: "正确修订", OpKey: "single-revision",
				Kind: memory.AttemptRevision, PriorAttemptID: retry.Attempt.ID,
			})
			if err != nil || !revision.Passed || revision.Attempt.Kind != memory.AttemptRevision {
				t.Fatalf("graded single activity rejected revision: %+v err=%v", revision, err)
			}
			attempts, _ := f.store.ListAttemptsByItem(item.ID)
			if len(attempts) != 3 {
				t.Fatalf("single activity attempts = %d, want 3", len(attempts))
			}
		})
	}
}

func TestPrivateTutorExamDebriefItemCarriesFollowupAndUnsure(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		answer := ptLastUserText(req)
		return ptGradingVerdict([]map[string]any{
			ptVerdictItem(1, "replace", "hit", true, 1, false, answer),
		}, false, nil), nil
	}
	f := newPTFixture(t, "公开材料：讲评透出待追问与没把握标记。", provider, nil)
	target := f.addTarget("讲评标记目标", "验证讲评保留待追问笔记与没把握标记。", "第1章", nil)
	snapshots := []FrozenItemSnapshot{
		ptSnapshot("第一题：请作答。", FrozenCheckItem{Seq: 1, Ask: "结论", Expected: "甲", Weight: 1, MustHit: true}),
		ptSnapshot("第二题：请作答。", FrozenCheckItem{Seq: 1, Ask: "结论", Expected: "乙", Weight: 1, MustHit: true}),
	}
	activity, items := ptInsertFrozenItems(t, f, memory.ActivityComprehensiveExam, memory.HelpAllow, memory.RevealAfterSubmit, target, snapshots...)
	if err := f.tutor.SaveItemDraft(items[0].ID, "甲", 0); err != nil {
		t.Fatal(err)
	}
	if err := f.tutor.SaveItemDraft(items[1].ID, "乙", 0); err != nil {
		t.Fatal(err)
	}
	if err := f.tutor.FlagItem(items[0].ID, true, "交卷后想问：为什么先算这一步？", false); err != nil {
		t.Fatal(err)
	}
	if err := f.tutor.FlagItem(items[1].ID, false, "第二题待追问", false); err != nil {
		t.Fatal(err)
	}

	debrief, err := f.tutor.SubmitExam(context.Background(), SubmitExamRequest{
		ActivityID: activity.ID, OpKey: "debrief-flags",
	})
	if err != nil {
		t.Fatalf("SubmitExam: %v", err)
	}
	if len(debrief.Items) != 2 {
		t.Fatalf("debrief items = %d, want 2", len(debrief.Items))
	}
	byID := map[string]ExamDebriefItem{}
	for _, detail := range debrief.Items {
		byID[detail.ItemID] = detail
	}
	first := byID[items[0].ID]
	if !first.FlaggedUnsure || !strings.Contains(first.FollowupNote, "为什么先算这一步") {
		t.Fatalf("debrief lost unsure flag or followup note: %+v", first)
	}
	second := byID[items[1].ID]
	if second.FlaggedUnsure || !strings.Contains(second.FollowupNote, "第二题待追问") {
		t.Fatalf("debrief lost followup note or invented unsure flag: %+v", second)
	}
}

func TestPrivateTutorParseExamNaturalRequestDurationAndQuestions(t *testing.T) {
	cases := []struct {
		text      string
		seconds   int
		questions int
	}{
		{"1小时", 3600, 0},
		{"1h", 3600, 0},
		{"1.5h", 5400, 0},
		{"一小时半", 5400, 0},
		{"一个半小时", 5400, 0},
		{"半小时", 1800, 0},
		{"半个小时", 1800, 0},
		{"60分钟", 3600, 0},
		{"五分钟", 300, 0},
		{"两小时半", 9000, 0},
		{"2 hours", 7200, 0},
		{"5min", 300, 0},
		{"1题", 0, 1},
		{"1道题", 0, 1},
		{"1道", 0, 1},
		{"2道题", 0, 2},
		{"两题", 0, 2},
		{"三道题", 0, 3},
		{"两小时半，三道题", 9000, 3},
	}
	for _, tc := range cases {
		_, seconds, _, _, questions, _ := parseExamNaturalRequest(tc.text)
		if seconds != tc.seconds || questions != tc.questions {
			t.Errorf("parseExamNaturalRequest(%q) = seconds %d questions %d, want seconds %d questions %d",
				tc.text, seconds, questions, tc.seconds, tc.questions)
		}
	}
}

func TestPrivateTutorResolveExamScopeChapterTitlesAndLazyExpansion(t *testing.T) {
	matchCases := []struct {
		requested []string
		target    string
		want      bool
	}{
		{[]string{"第1章"}, "第1章", true},
		{[]string{"第1章"}, "第一章", true},
		{[]string{"第1章"}, "第1章 近邻投票规则", true},
		{[]string{"第1章"}, "讲义 > 第1章", true},
		{[]string{" 第1章 "}, "第1章 近邻投票规则", true},
		{[]string{"第1章"}, "第10章", false},
		{[]string{"第1章"}, "第10章 综合复习", false},
		{[]string{"第1章 近邻投票规则"}, "第1章 近邻投票规则", true},
		{[]string{"第一章"}, "第1章", true},
	}
	for _, tc := range matchCases {
		if got := examChapterMatches(tc.requested, tc.target); got != tc.want {
			t.Errorf("examChapterMatches(%v, %q) = %v, want %v", tc.requested, tc.target, got, tc.want)
		}
	}

	expander := &ptTargetExpander{}
	provider := &ptProvider{}
	f := newPTFixture(t, "公开材料：第1章 近邻投票规则；第2章 边界条件；第10章 综合复习。", provider, func(cfg *TutorConfig) {
		cfg.TargetExpander = expander
	})
	saveCoarse := func(chapter, title string) memory.LearningTarget {
		t.Helper()
		target, err := f.store.SaveLearningTarget(memory.LearningTarget{
			KPID: f.kp.ID, SourceID: f.source.ID, ChunkID: f.chunk.ID, Subject: f.source.Subject,
			Chapter: chapter, Title: title, ActionGoal: "待懒展开", ExpansionState: memory.ExpansionCoarse,
			OriginTag: memory.OriginTagExtracted, Conditions: []string{"按公开条件学习"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return target
	}
	coarse1 := saveCoarse("第1章 近邻投票规则", "第一章粗目标")
	coarse2 := saveCoarse("第2章 边界条件", "第二章粗目标")
	coarse10 := saveCoarse("第10章 综合复习", "第十章粗目标")
	chapter10 := f.addTarget("第十章已展开目标", "不应进入范围。", "第10章 综合复习", nil)

	expander.fn = func(_ context.Context, sourceID, chapter string) ([]memory.LearningTarget, error) {
		switch chapter {
		case "第1章 近邻投票规则":
			return []memory.LearningTarget{{
				KPID: f.kp.ID, SourceID: sourceID, ChunkID: f.chunk.ID, Subject: f.source.Subject,
				Chapter: "第1章 近邻投票规则", Title: "第一章展开目标", ActionGoal: "完成第一章展开目标。",
				ExpansionState: memory.ExpansionExpanded, OriginTag: memory.OriginTagExtracted, Conditions: []string{"按公开条件学习"},
			}}, nil
		case "第2章 边界条件":
			return []memory.LearningTarget{{
				KPID: f.kp.ID, SourceID: sourceID, ChunkID: f.chunk.ID, Subject: f.source.Subject,
				Chapter: "第2章 边界条件", Title: "第二章展开目标", ActionGoal: "完成第二章展开目标。",
				ExpansionState: memory.ExpansionExpanded, OriginTag: memory.OriginTagExtracted, Conditions: []string{"按公开条件学习"},
			}, {
				KPID: f.kp.ID, SourceID: sourceID, ChunkID: f.chunk.ID, Subject: f.source.Subject,
				Chapter: "第10章 综合复习", Title: "越界第十章目标", ActionGoal: "不应进入范围。",
				ExpansionState: memory.ExpansionExpanded, OriginTag: memory.OriginTagExtracted, Conditions: []string{"按公开条件学习"},
			}}, nil
		default:
			return nil, fmt.Errorf("unexpected chapter expansion: %s", chapter)
		}
	}

	_, _, _, _, _, chapters := parseExamNaturalRequest("第1到2章")
	if len(chapters) != 2 || chapters[0] != "第1章" || chapters[1] != "第2章" {
		t.Fatalf("range chapters = %v, want [第1章 第2章]", chapters)
	}
	targets, unreliable, err := f.tutor.resolveExamScopeTargets(context.Background(), f.source.Subject, nil, chapters, nil)
	if err != nil {
		t.Fatalf("resolveExamScopeTargets: %v", err)
	}
	if len(unreliable) != 0 {
		t.Fatalf("unexpected unreliable segments: %v", unreliable)
	}
	if expander.calls != 2 {
		t.Fatalf("lazy expansion calls = %d, want 2", expander.calls)
	}
	if len(targets) != 2 {
		t.Fatalf("resolved targets = %d, want 2", len(targets))
	}
	excluded := map[string]bool{
		coarse1.ID: true, coarse2.ID: true, coarse10.ID: true, chapter10.ID: true,
	}
	byTitle := map[string]memory.LearningTarget{}
	for _, target := range targets {
		if excluded[target.ID] {
			t.Fatalf("coarse or chapter-10 target leaked into scope: %+v", target)
		}
		if target.Chapter != "第1章 近邻投票规则" && target.Chapter != "第2章 边界条件" {
			t.Fatalf("unexpected chapter in resolved targets: %+v", target)
		}
		if target.ExpansionState != memory.ExpansionExpanded {
			t.Fatalf("expanded target lost state: %+v", target)
		}
		byTitle[target.Title] = target
	}
	if _, ok := byTitle["第一章展开目标"]; !ok {
		t.Fatalf("chapter 1 expanded target missing: %+v", targets)
	}
	if _, ok := byTitle["第二章展开目标"]; !ok {
		t.Fatalf("chapter 2 expanded target missing: %+v", targets)
	}
}

func TestPrivateTutorPlanExamKeepsReusedExpandedTargetIDs(t *testing.T) {
	expander := &ptTargetExpander{}
	provider := &ptProvider{}
	f := newPTFixture(t, "公开材料：第1章与第2章均可在展开时复用粗目标。", provider, func(cfg *TutorConfig) {
		cfg.TargetExpander = expander
	})
	saveCoarse := func(chapter, title string) memory.LearningTarget {
		t.Helper()
		target, err := f.store.SaveLearningTarget(memory.LearningTarget{
			KPID: f.kp.ID, SourceID: f.source.ID, ChunkID: f.chunk.ID, Subject: f.source.Subject,
			Chapter: chapter, Title: title, ActionGoal: "待懒展开", ExpansionState: memory.ExpansionCoarse,
			OriginTag: memory.OriginTagExtracted, Conditions: []string{"按公开条件学习"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return target
	}
	coarse1 := saveCoarse("第1章 近邻投票规则", "第一章粗目标")
	coarse2 := saveCoarse("第2章 边界条件", "第二章粗目标")
	expandedTarget := func(id, chapter, title string) memory.LearningTarget {
		return memory.LearningTarget{
			ID: id, KPID: f.kp.ID, SourceID: f.source.ID, ChunkID: f.chunk.ID, Subject: f.source.Subject,
			Chapter: chapter, Title: title, ActionGoal: "完成" + title + "。",
			ExpansionState: memory.ExpansionExpanded, OriginTag: memory.OriginTagExtracted,
			Conditions: []string{"按公开条件学习"},
		}
	}
	expander.fn = func(_ context.Context, _ string, chapter string) ([]memory.LearningTarget, error) {
		switch chapter {
		case "第1章 近邻投票规则":
			return []memory.LearningTarget{
				expandedTarget(coarse1.ID, chapter, "第一章复用展开目标"),
				expandedTarget("", chapter, "第一章新增展开目标"),
			}, nil
		case "第2章 边界条件":
			return []memory.LearningTarget{
				expandedTarget(coarse2.ID, chapter, "第二章复用展开目标"),
				expandedTarget("", chapter, "第二章新增展开目标"),
			}, nil
		default:
			return nil, fmt.Errorf("unexpected chapter expansion: %s", chapter)
		}
	}

	plan, _, err := f.tutor.PlanExam(context.Background(), ExamPlanRequest{
		SessionID: f.session.ID, Subject: f.source.Subject,
		NaturalRequest: "第1到2章，闭卷，五分钟，2道题",
	})
	if err != nil {
		t.Fatalf("PlanExam: %v", err)
	}
	if expander.calls != 2 {
		t.Fatalf("lazy expansion calls = %d, want 2", expander.calls)
	}
	if plan.QuestionCount != 2 || len(plan.PlannedItems) != 2 {
		t.Fatalf("expected complete 2-question plan, got question_count=%d planned=%d", plan.QuestionCount, len(plan.PlannedItems))
	}
	if plan.TimeLimitSec != 300 || plan.HelpPolicy != memory.HelpNoHelpDuringExam {
		t.Fatalf("natural exam constraints not applied: %+v", plan)
	}
	targetSet := make(map[string]bool, len(plan.TargetIDs))
	for _, targetID := range plan.TargetIDs {
		targetSet[targetID] = true
	}
	if len(plan.TargetIDs) != 4 || len(targetSet) != 4 {
		t.Fatalf("resolved targets = %d (unique %d), want all 4 expanded targets: %v", len(plan.TargetIDs), len(targetSet), plan.TargetIDs)
	}
	detailByID := make(map[string]ExamSelectionReason, len(plan.SelectionDetails))
	for _, detail := range plan.SelectionDetails {
		detailByID[detail.TargetID] = detail
	}
	for _, tc := range []struct {
		target memory.LearningTarget
		title  string
	}{
		{target: coarse1, title: "第一章复用展开目标"},
		{target: coarse2, title: "第二章复用展开目标"},
	} {
		if !targetSet[tc.target.ID] {
			t.Fatalf("reused expanded target %q was dropped: %v", tc.target.ID, plan.TargetIDs)
		}
		if detailByID[tc.target.ID].TargetTitle != tc.title {
			t.Fatalf("reused target %q kept stale coarse version: %+v", tc.target.ID, detailByID[tc.target.ID])
		}
		loaded, loadErr := f.store.GetLearningTarget(tc.target.ID)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if loaded.ExpansionState != memory.ExpansionExpanded || loaded.Title != tc.title {
			t.Fatalf("reused target %q not updated in store: %+v", tc.target.ID, loaded)
		}
	}
}

func ptSnapshot(question string, checks ...FrozenCheckItem) FrozenItemSnapshot {
	total := 0.0
	for index := range checks {
		if checks[index].Weight <= 0 {
			checks[index].Weight = 1
		}
		if checks[index].Seq <= 0 {
			checks[index].Seq = index + 1
		}
		total += checks[index].Weight
	}
	return FrozenItemSnapshot{
		Question: question, QuestionType: "concept",
		PublicRequirements: "按冻结公开要求作答。", CheckItems: checks,
		MaxScore: total, ItemOrigin: memory.OriginAINew,
		ExpectedSolution: "评分键：" + question, TaskType: memory.TaskApply,
	}
}

func ptInsertFrozenItem(t *testing.T, f *ptFixture, kind memory.ActivityKind, helpPolicy memory.HelpPolicy, reveal memory.RevealPolicy, target memory.LearningTarget, snapshot FrozenItemSnapshot) (memory.Activity, memory.ActivityItem) {
	t.Helper()
	activity, err := f.store.CreateActivity(memory.Activity{
		SessionID: f.session.ID, SourceID: target.SourceID, Subject: f.source.Subject,
		Kind: kind, Mode: memory.ModeAssessment, Title: "确定性契约活动",
		RevealPolicy: reveal, HelpPolicy: helpPolicy, Lifecycle: memory.LifecyclePlanning,
	})
	if err != nil {
		t.Fatal(err)
	}
	item, err := f.store.SaveActivityItem(memory.ActivityItem{
		ActivityID: activity.ID, Seq: 1, KPID: target.KPID, TargetID: target.ID,
		TargetSemanticVersion: firstPositiveInt(target.SemanticVersion, 1),
		ItemOrigin:            snapshot.ItemOrigin, FrozenSnapshotJSON: compactJSON(snapshot),
		DiscriminativeIntentJSON: "{}", RevealState: memory.ItemHidden,
		ItemStatus: memory.ItemPending, MaxScore: snapshot.MaxScore,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.FreezeActivity(activity.ID); err != nil {
		t.Fatal(err)
	}
	activity, _ = f.store.GetActivity(activity.ID)
	item, _ = f.store.GetActivityItem(item.ID)
	return activity, item
}

func ptVerdictItem(seq int, op, status string, hit bool, credit float64, notAsked bool, quote string) map[string]any {
	return map[string]any{
		"seq": seq, "status": status, "revision_op": op, "hit": hit,
		"credit": credit, "not_asked": notAsked, "evidence": "按冻结评分项核对", "quote": quote,
	}
}

func ptGradingVerdict(items []map[string]any, guess bool, hypothesis map[string]any) string {
	return ptJSON(map[string]any{
		"items": items, "feedback": "确定性评分反馈。",
		"is_guess_unverified": guess, "error_hypothesis": hypothesis,
	})
}

func TestPrivateTutorB1GuessAndIndependentRetest(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		text := ptText(req)
		switch {
		case strings.Contains(text, "独立解题者"):
			return ptJSON(map[string]any{
				"independent_answer": "绿", "ambiguous": false,
				"missing_conditions": []string{}, "alternative_methods": []string{},
			}), nil
		case strings.Contains(text, "冻结评分语义裁判"):
			if strings.Contains(text, "我猜的") {
				return ptGradingVerdict([]map[string]any{
					ptVerdictItem(1, "replace", "hit", true, 1, false, "绿，我猜的"),
				}, true, nil), nil
			}
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", "hit", true, 1, false, "绿，前三票两绿一红"),
			}, false, nil), nil
		case strings.Contains(text, "discriminative_intent") || strings.Contains(text, "diagnostic_probe_question"):
			return ptGeneratedJSON("独立复测题：换一组数据按公开规则判断结果。", "绿", "绿", "红", "discrimination"), nil
		default:
			return "已回应。", nil
		}
	}
	f := newPTFixture(t, "规则：只统计最近 K 项，按多数决定结论。", provider, nil)
	target := f.addTarget("规则应用", "按公开条件确定有效范围并计算结论。", "第1章", nil)
	snapshot := ptSnapshot("按公开规则，这一组应得到什么结论？", FrozenCheckItem{
		Seq: 1, Ask: "最终结论", Expected: "绿", Weight: 1, MustHit: true, TargetID: target.ID,
	})
	_, item := ptInsertFrozenItem(t, f, memory.ActivitySingleDiagnostic, memory.HelpAllow, memory.RevealImmediate, target, snapshot)

	// 先制造一个活跃盲区（错答）。
	// 该用例的评分模型只认“我猜的/独立”，因此先用空答触发确定性 0 分并产生盲区。
	zero, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: item.ActivityID, ItemID: item.ID, RawAnswer: "  ", OpKey: "b1-wrong", Kind: memory.AttemptInitial,
	})
	if err != nil {
		t.Fatalf("seed zero score: %v", err)
	}
	if zero.Passed || zero.Weakness == nil || zero.Weakness.RetestBindingToken == "" {
		t.Fatalf("seed did not create bound weakness: %+v", zero)
	}
	weakness := zero.Weakness

	// B1：猜对得 1 分，但标记 guess_unverified，不关闭旧盲区。
	guessRetest, err := f.tutor.StartTargetRetest(context.Background(), StartTargetRetestRequest{
		SessionID: f.session.ID, WeaknessID: weakness.ID,
		RetestBindingToken: weakness.RetestBindingToken, TargetSemanticVersion: weakness.TargetSemanticVersion,
	})
	if err != nil {
		t.Fatalf("StartTargetRetest for guess: %v", err)
	}
	guessed, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: guessRetest.ActivityID, ItemID: guessRetest.CurrentItem.ID,
		RawAnswer: "绿，我猜的", OpKey: "b1-guess", Kind: memory.AttemptInitial,
	})
	if err != nil {
		t.Fatalf("submit guess: %v", err)
	}
	if !guessed.Passed || guessed.EarnedScore != 1 || guessed.Independence != memory.IndepGuessUnverified {
		t.Fatalf("guessed full score must stay guess_unverified: %+v", guessed)
	}
	if guessed.WeaknessClosed {
		t.Fatal("guessed pass must never close an existing weakness")
	}
	stillActive, _ := f.store.GetWeakness(weakness.ID)
	if stillActive.Status != memory.WeaknessActive {
		t.Fatalf("guess closed weakness: %s", stillActive.Status)
	}

	// 独立正确：1 分、independent，并精确关闭绑定盲区。
	indepRetest, err := f.tutor.StartTargetRetest(context.Background(), StartTargetRetestRequest{
		SessionID: f.session.ID, WeaknessID: weakness.ID,
		RetestBindingToken: weakness.RetestBindingToken, TargetSemanticVersion: weakness.TargetSemanticVersion,
	})
	if err != nil {
		t.Fatalf("StartTargetRetest for independent: %v", err)
	}
	independent, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: indepRetest.ActivityID, ItemID: indepRetest.CurrentItem.ID,
		RawAnswer: "绿，前三票两绿一红", OpKey: "b1-independent", Kind: memory.AttemptInitial,
	})
	if err != nil {
		t.Fatalf("submit independent: %v", err)
	}
	if !independent.Passed || independent.EarnedScore != 1 || independent.Independence != memory.IndepIndependent {
		t.Fatalf("independent full score wrong: %+v", independent)
	}
	if !independent.WeaknessClosed || independent.ClosedWeaknessID != weakness.ID {
		t.Fatalf("independent retest did not close bound weakness: %+v", independent)
	}
	closed, _ := f.store.GetWeakness(weakness.ID)
	if closed.Status != memory.WeaknessResolved {
		t.Fatalf("weakness not resolved: %s", closed.Status)
	}
}

func TestPrivateTutorB2B3FrozenGradingContracts(t *testing.T) {
	checkItems := []FrozenCheckItem{
		{Seq: 1, Ask: "特征数", Expected: "13 个", Weight: 1, MustHit: true},
		{Seq: 2, Ask: "类别数", Expected: "3 类", Weight: 1, MustHit: true},
		{Seq: 3, Ask: "任务性质", Expected: "分类任务", Weight: 1, MustHit: true},
	}
	handlers := map[string]func(req llm.Request) (string, error){}
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		current := ptLastUserText(req)
		for marker, handler := range handlers {
			if strings.Contains(current, marker) {
				return handler(req)
			}
		}
		return ptGradingVerdict([]map[string]any{
			ptVerdictItem(1, "replace", "hit", true, 1, false, "完整回答"),
			ptVerdictItem(2, "replace", "hit", true, 1, false, "完整回答"),
			ptVerdictItem(3, "replace", "hit", true, 1, false, "完整回答"),
		}, false, nil), nil
	}
	f := newPTFixture(t, "数据说明：13 个特征，3 类，分类任务。", provider, nil)
	target := f.addTarget("识别任务要素", "读出特征数、类别数与任务性质。", "第1章", nil)
	snapshot := ptSnapshot("这组数据有多少特征、多少类别、是什么任务？", checkItems...)
	_, item := ptInsertFrozenItem(t, f, memory.ActivitySingleDiagnostic, memory.HelpAllow, memory.RevealImmediate, target, snapshot)
	itemID := item.ID

	// 首答完整：3/3。
	handlers["完整回答"] = func(req llm.Request) (string, error) {
		return ptGradingVerdict([]map[string]any{
			ptVerdictItem(1, "replace", "hit", true, 1, false, "13 个特征"),
			ptVerdictItem(2, "replace", "hit", true, 1, false, "3 类"),
			ptVerdictItem(3, "replace", "hit", true, 1, false, "分类任务"),
		}, false, nil), nil
	}
	fullRaw := "13 个特征，3 类，分类任务。"
	first, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: item.ActivityID, ItemID: itemID, RawAnswer: fullRaw, OpKey: "b2-full",
	})
	if err != nil {
		t.Fatalf("full answer: %v", err)
	}
	if !first.Passed || first.Score != 1 || first.EarnedScore != 3 || len(first.Verdict.ItemResults) != 3 {
		t.Fatalf("full answer grading wrong: %+v", first)
	}

	// 模型漏返一项：incomplete_output，不可判成学生漏答，也不可覆盖已有 3 分。
	handlers["漏返一项"] = func(req llm.Request) (string, error) {
		return ptGradingVerdict([]map[string]any{
			ptVerdictItem(1, "keep", "hit", true, 1, false, "13 个特征"),
			ptVerdictItem(3, "keep", "hit", true, 1, false, "分类任务"),
		}, false, nil), nil
	}
	missing, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: item.ActivityID, ItemID: itemID, RawAnswer: "13 个特征，分类任务（漏返一项）", OpKey: "b2-missing",
	})
	if !errors.Is(err, ErrGradingRetryable) || !missing.IncompleteOutput || !missing.Retryable {
		t.Fatalf("missing model item must be incomplete_output: %+v err=%v", missing, err)
	}
	if len(missing.Verdict.MissingModelSeqs) != 1 || missing.Verdict.MissingModelSeqs[0] != 2 {
		t.Fatalf("missing seq not detected: %+v", missing.Verdict)
	}
	if missing.Item.EarnedScore != 3 || missing.Activity.ScoreEarned != 3 {
		t.Fatalf("incomplete revision erased existing score: item=%v activity=%v", missing.Item.EarnedScore, missing.Activity.ScoreEarned)
	}

	// not_asked 不能缩小冻结分母：仍然 3 项，该 seq 按 0 分计入。
	handlers["not_asked"] = func(req llm.Request) (string, error) {
		return ptGradingVerdict([]map[string]any{
			ptVerdictItem(1, "replace", "hit", true, 0.25, false, "13"),
			ptVerdictItem(2, "replace", "not_asked", false, 0, true, "不想答"),
			ptVerdictItem(3, "replace", "hit", true, 0.25, false, "分类"),
		}, false, nil), nil
	}
	notAsked, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: item.ActivityID, ItemID: itemID, RawAnswer: "13 个，not_asked 试探", OpKey: "b2-not-asked",
	})
	if err != nil {
		t.Fatalf("not_asked submission error: %v", err)
	}
	if notAsked.Verdict.TotalCount != 3 || len(notAsked.Verdict.ItemResults) != 3 {
		t.Fatalf("not_asked changed denominator: %+v", notAsked.Verdict)
	}
	if notAsked.Verdict.ItemResults[1].Status != "not_asked_violation" || notAsked.Verdict.ItemResults[1].Hit {
		t.Fatalf("not_asked must count zero: %+v", notAsked.Verdict.ItemResults[1])
	}
	if notAsked.Passed || notAsked.EarnedScore >= 3 {
		t.Fatalf("not_asked must not grant full credit: %+v", notAsked)
	}

	// 同句后半句改口：完整原话送给模型，模型按新主张给分，并且保留历史首答。
	longCorrection := "13 个特征。不对，我刚才说错了，改成 12 个特征；类别数仍是 3 类，任务性质是分类任务。"
	handlers["改成 12"] = func(req llm.Request) (string, error) {
		text := ptText(req)
		if strings.Contains(text, "改成 12") && !strings.Contains(text, "类别数仍是 3 类") {
			t.Errorf("grading prompt dropped the second half of the student's sentence")
		}
		return ptGradingVerdict([]map[string]any{
			ptVerdictItem(1, "replace", "miss", false, 0, false, "改成 12 个特征"),
			ptVerdictItem(2, "keep", "hit", true, 1, false, "3 类"),
			ptVerdictItem(3, "keep", "hit", true, 1, false, "分类任务"),
		}, false, nil), nil
	}
	corrected, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: item.ActivityID, ItemID: itemID, RawAnswer: longCorrection, OpKey: "b3-correction",
		PriorAttemptID: first.Attempt.ID,
	})
	if err != nil {
		t.Fatalf("correction submission: %v", err)
	}
	if corrected.Score >= 1 || corrected.Verdict.ItemResults[0].Hit {
		t.Fatalf("same-sentence correction should lower feature score: %+v", corrected)
	}
	if corrected.Verdict.ItemResults[1].Status != "hit" || corrected.Verdict.ItemResults[2].Status != "hit" {
		t.Fatalf("keep failed to inherit unchanged prior items: %+v", corrected.Verdict.ItemResults)
	}
	attempts, _ := f.store.ListAttemptsByItem(itemID)
	foundFull := false
	for _, attempt := range attempts {
		if attempt.RawAnswer == longCorrection {
			foundFull = true
		}
	}
	if !foundFull {
		t.Fatal("full corrected raw answer was not retained")
	}

	// 撤回：已撤回断言不再计分。
	handlers["我收回"] = func(req llm.Request) (string, error) {
		return ptGradingVerdict([]map[string]any{
			ptVerdictItem(1, "withdraw", "withdrawn", false, 0, false, "我收回特征数的说法"),
			ptVerdictItem(2, "keep", "hit", true, 1, false, "3 类"),
			ptVerdictItem(3, "keep", "hit", true, 1, false, "分类任务"),
		}, false, nil), nil
	}
	withdrawn, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: item.ActivityID, ItemID: itemID, RawAnswer: "特征数我收回，记不清了。", OpKey: "b3-withdraw",
		PriorAttemptID: first.Attempt.ID,
	})
	if err != nil {
		t.Fatalf("withdraw submission: %v", err)
	}
	if withdrawn.Verdict.ItemResults[0].Status != "withdrawn" || withdrawn.Verdict.ItemResults[0].Hit {
		t.Fatalf("withdrawn claim still scored: %+v", withdrawn.Verdict.ItemResults[0])
	}

	// 反向改对：从 12 改回 13，重新得分。
	handlers["改回 13"] = func(req llm.Request) (string, error) {
		return ptGradingVerdict([]map[string]any{
			ptVerdictItem(1, "replace", "hit", true, 1, false, "改回 13 个特征"),
			ptVerdictItem(2, "keep", "hit", true, 1, false, "3 类"),
			ptVerdictItem(3, "keep", "hit", true, 1, false, "分类任务"),
		}, false, nil), nil
	}
	reverse, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: item.ActivityID, ItemID: itemID, RawAnswer: "先写 12，不对，改回 13 个特征。", OpKey: "b3-reverse",
		PriorAttemptID: first.Attempt.ID,
	})
	if err != nil {
		t.Fatalf("reverse correction: %v", err)
	}
	if !reverse.Passed || !reverse.Verdict.ItemResults[0].Hit {
		t.Fatalf("reverse correction did not restore credit: %+v", reverse)
	}

	// 模糊指代：进入澄清状态，保留草稿与原答，不擅自判对判错。
	handlers["改成 3"] = func(req llm.Request) (string, error) {
		return ptGradingVerdict([]map[string]any{
			ptVerdictItem(1, "unclear", "miss", false, 0, false, "改成 3"),
			ptVerdictItem(2, "unclear", "miss", false, 0, false, "改成 3"),
			ptVerdictItem(3, "replace", "miss", false, 0, false, "改成 3"),
		}, false, nil), nil
	}
	// 直接把 unclear_prompt 写入第一条，便于验证澄清提示。
	provider.chat = func(req llm.Request) (string, error) {
		text := ptText(req)
		if strings.Contains(text, "冻结评分语义裁判") {
			return ptJSON(map[string]any{
				"items": []map[string]any{
					{"seq": 1, "status": "unclear", "revision_op": "unclear", "hit": false, "credit": 0, "not_asked": false, "evidence": "指代不明", "quote": "改成 3", "unclear_prompt": "你说的“改成 3”指特征数还是类别数？"},
					{"seq": 2, "status": "unclear", "revision_op": "unclear", "hit": false, "credit": 0, "not_asked": false, "evidence": "指代不明", "quote": "改成 3", "unclear_prompt": "你说的“改成 3”指特征数还是类别数？"},
					{"seq": 3, "status": "hit", "revision_op": "replace", "hit": true, "credit": 1, "not_asked": false, "evidence": "分类任务未变", "quote": "分类任务"},
				},
				"feedback": "需要先澄清指代。", "is_guess_unverified": false,
			}), nil
		}
		return "已回应。", nil
	}
	clarified, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: item.ActivityID, ItemID: itemID, RawAnswer: "改成 3", OpKey: "b3-clarify",
	})
	if err != nil {
		t.Fatalf("clarification submission should not be retryable error: %v", err)
	}
	if !clarified.NeedsClarification || clarified.ClarificationPrompt == "" ||
		clarified.Attempt.GradingStatus != memory.GradingClarificationNeeded {
		t.Fatalf("ambiguous reference did not request clarification: %+v", clarified)
	}
	if clarified.Item.EarnedScore != 3 {
		t.Fatalf("clarification erased previous valid score: %v", clarified.Item.EarnedScore)
	}

	// 模型调用失败：failed_retryable，不写盲区也不覆盖旧分。
	retryProvider := &ptProvider{chat: func(req llm.Request) (string, error) {
		return "", errors.New("模拟超时")
	}}
	retryTutor, err := NewTutor(TutorConfig{
		Provider: retryProvider, Store: f.store, NotesDir: t.TempDir(), PassThreshold: 0.8,
		Now: func() time.Time { return *f.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	failed, failedErr := retryTutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: item.ActivityID, ItemID: itemID, RawAnswer: "超时重试", OpKey: "b3-timeout",
	})
	if !errors.Is(failedErr, ErrGradingRetryable) || !failed.Retryable {
		t.Fatalf("provider failure must be retryable: %v", failedErr)
	}
	if failed.Attempt.GradingStatus != memory.GradingFailedRetryable || failed.Item.EarnedScore != 3 {
		t.Fatalf("retryable failure changed score/state: %+v", failed)
	}
}

func TestPrivateTutorFrozenGradingPromptRequiresReplaceForSupplement(t *testing.T) {
	checkItems := []FrozenCheckItem{
		{Seq: 1, Ask: "特征数", Expected: "13 个指标", Weight: 1, MustHit: true},
		{Seq: 2, Ask: "类别数", Expected: "3 类", Weight: 1, MustHit: true},
		{Seq: 3, Ask: "任务性质", Expected: "分类任务", Weight: 1, MustHit: true},
	}
	provider := &ptProvider{}
	var gradingRequests []llm.Request
	provider.chat = func(req llm.Request) (string, error) {
		gradingRequests = append(gradingRequests, req)
		switch ptLastUserText(req) {
		case "13 个指标，分类任务":
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", "hit", true, 1, false, "13 个指标"),
				ptVerdictItem(2, "replace", "miss", false, 0, false, "未提及类别数"),
				ptVerdictItem(3, "replace", "hit", true, 1, false, "分类任务"),
			}, false, nil), nil
		case "3 类":
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "keep", "hit", true, 1, false, "沿用上一有效作答"),
				ptVerdictItem(2, "replace", "hit", true, 1, false, "3 类"),
				ptVerdictItem(3, "keep", "hit", true, 1, false, "沿用上一有效作答"),
			}, false, nil), nil
		default:
			return "", fmt.Errorf("unexpected grading answer %q", ptLastUserText(req))
		}
	}
	f := newPTFixture(t, "数据说明：13 个指标，3 类，分类任务。", provider, nil)
	target := f.addTarget("跨轮补答语义", "验证补答上一轮漏答项必须使用 replace。", "第1章", nil)
	snapshot := ptSnapshot("这组数据有多少指标、多少类、是什么任务？", checkItems...)
	_, item := ptInsertFrozenItem(t, f, memory.ActivitySingleDiagnostic, memory.HelpAllow, memory.RevealImmediate, target, snapshot)

	first, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: item.ActivityID, ItemID: item.ID, RawAnswer: "13 个指标，分类任务", OpKey: "b2s-supplement-prior",
	})
	if err != nil {
		t.Fatalf("initial submission: %v", err)
	}
	if first.Passed || first.EarnedScore != 2 || first.MaxScore != 3 {
		t.Fatalf("initial answer should score 2/3: %+v", first)
	}

	supplement, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: item.ActivityID, ItemID: item.ID, RawAnswer: "3 类", OpKey: "b2s-supplement",
		Kind: memory.AttemptRetry, PriorAttemptID: first.Attempt.ID,
	})
	if err != nil {
		t.Fatalf("supplement submission: %v", err)
	}
	if len(gradingRequests) != 2 {
		t.Fatalf("grading requests = %d, want 2", len(gradingRequests))
	}
	supplementReq := gradingRequests[1]
	if got := ptLastUserText(supplementReq); got != "3 类" {
		t.Fatalf("last user message = %q, want %q", got, "3 类")
	}
	promptText := ptText(supplementReq)
	for _, want := range []string{
		"冻结评分语义裁判",
		"用于 keep 的上一有效作答",
		"本轮 user 消息是学生最新作答",
		"绝不可对本轮已新答、补答或改口的项输出 revision_op=keep",
		"仅当上一有效作答存在且某评分项在本轮完全未提及时，才输出 revision_op=keep",
		"注意：后续 user 消息是学生本轮最新作答",
		"本轮新答、补答（即使上一轮漏答）或改口的项必须用 revision_op=replace",
		"仅本轮完全未提及的项才用 revision_op=keep",
	} {
		if !strings.Contains(promptText, want) {
			t.Fatalf("frozen grading prompt missing %q:\n%s", want, promptText)
		}
	}
	if strings.Contains(promptText, "只有明确改口或撤回的项才输出") {
		t.Fatalf("frozen grading prompt still restricts replace to explicit corrections/withdrawals:\n%s", promptText)
	}
	if strings.Count(promptText, "用于 keep 的上一有效作答") != 1 {
		t.Fatalf("prior-answer marker must appear exactly once, got %d:\n%s",
			strings.Count(promptText, "用于 keep 的上一有效作答"), promptText)
	}
	if !supplement.Passed || supplement.EarnedScore != 3 || supplement.MaxScore != 3 || supplement.Score != 1 {
		t.Fatalf("supplement should score 3/3 and pass: %+v", supplement)
	}
	if len(supplement.Verdict.ItemResults) != 3 {
		t.Fatalf("supplement item results = %d, want 3", len(supplement.Verdict.ItemResults))
	}
	if supplement.Verdict.ItemResults[0].RevisionOp != "keep" || !supplement.Verdict.ItemResults[0].Hit ||
		supplement.Verdict.ItemResults[1].RevisionOp != "replace" || !supplement.Verdict.ItemResults[1].Hit ||
		supplement.Verdict.ItemResults[2].RevisionOp != "keep" || !supplement.Verdict.ItemResults[2].Hit {
		t.Fatalf("supplement verdict should keep seq 1/3 and replace seq 2: %+v", supplement.Verdict.ItemResults)
	}
}

func TestPrivateTutorFrozenGradingHistoryExcludesAttemptsAfterExplicitPrior(t *testing.T) {
	checkItems := []FrozenCheckItem{
		{Seq: 1, Ask: "特征数", Expected: "13 个", Weight: 1, MustHit: true},
		{Seq: 2, Ask: "类别数", Expected: "3 类", Weight: 1, MustHit: true},
		{Seq: 3, Ask: "任务性质", Expected: "分类任务", Weight: 1, MustHit: true},
	}
	const (
		baselineRaw   = "13 个特征，3 类，分类任务。"
		wrongRaw      = "改成 12 个特征，类别仍是 3 类，分类任务。"
		withdrawRaw   = "我收回类别数，记不清了。"
		reverseRaw    = "先写 12，不对，改回 13 个特征。"
		sequentialRaw = "顺序重试：13 个特征，3 类，分类任务。"
	)
	provider := &ptProvider{}
	var gradingRequests []llm.Request
	provider.chat = func(req llm.Request) (string, error) {
		gradingRequests = append(gradingRequests, req)
		switch ptLastUserText(req) {
		case baselineRaw:
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", "hit", true, 1, false, "13 个特征"),
				ptVerdictItem(2, "replace", "hit", true, 1, false, "3 类"),
				ptVerdictItem(3, "replace", "hit", true, 1, false, "分类任务"),
			}, false, nil), nil
		case wrongRaw:
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", "miss", false, 0, false, "改成 12 个特征"),
				ptVerdictItem(2, "keep", "hit", true, 1, false, "3 类"),
				ptVerdictItem(3, "keep", "hit", true, 1, false, "分类任务"),
			}, false, nil), nil
		case withdrawRaw:
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "keep", "hit", true, 1, false, "13 个特征"),
				ptVerdictItem(2, "withdraw", "withdrawn", false, 0, false, "我收回类别数，记不清了。"),
				ptVerdictItem(3, "keep", "hit", true, 1, false, "分类任务"),
			}, false, nil), nil
		case reverseRaw:
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", "hit", true, 1, false, "改回 13 个特征"),
				ptVerdictItem(2, "keep", "hit", true, 1, false, "3 类"),
				ptVerdictItem(3, "keep", "hit", true, 1, false, "分类任务"),
			}, false, nil), nil
		case sequentialRaw:
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "keep", "hit", true, 1, false, "13 个特征"),
				ptVerdictItem(2, "keep", "hit", true, 1, false, "3 类"),
				ptVerdictItem(3, "keep", "hit", true, 1, false, "分类任务"),
			}, false, nil), nil
		default:
			return "", fmt.Errorf("unexpected grading answer %q", ptLastUserText(req))
		}
	}
	f := newPTFixture(t, "数据说明：13 个特征，3 类，分类任务。", provider, nil)
	target := f.addTarget("冻结评分历史隔离", "验证显式 prior 不混入更晚兄弟轮次。", "第1章", nil)
	snapshot := ptSnapshot("这组数据有多少特征、多少类别、是什么任务？", checkItems...)
	_, item := ptInsertFrozenItem(t, f, memory.ActivitySingleDiagnostic, memory.HelpAllow, memory.RevealImmediate, target, snapshot)

	submit := func(opKey, raw, priorID string) SubmitItemAttemptResult {
		t.Helper()
		result, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
			ActivityID: item.ActivityID, ItemID: item.ID, RawAnswer: raw,
			OpKey: opKey, PriorAttemptID: priorID,
		})
		if err != nil {
			t.Fatalf("submit %q: %v", raw, err)
		}
		return result
	}

	first := submit("frozen-history-baseline", baselineRaw, "")
	if !first.Passed || first.EarnedScore != 3 {
		t.Fatalf("baseline should score 3/3: %+v", first)
	}
	second := submit("frozen-history-wrong", wrongRaw, first.Attempt.ID)
	if second.Passed || second.EarnedScore != 2 {
		t.Fatalf("wrong change should score 2/3: %+v", second)
	}
	third := submit("frozen-history-withdraw", withdrawRaw, first.Attempt.ID)
	if third.Passed || third.EarnedScore != 2 {
		t.Fatalf("withdraw should score 2/3: %+v", third)
	}
	fourth := submit("frozen-history-reverse", reverseRaw, first.Attempt.ID)
	if !fourth.Passed || fourth.EarnedScore != 3 {
		t.Fatalf("reverse correction should score 3/3: %+v", fourth)
	}
	if len(gradingRequests) != 4 {
		t.Fatalf("grading requests = %d, want 4", len(gradingRequests))
	}
	fourthPrompt := ptText(gradingRequests[3])
	if !strings.Contains(fourthPrompt, "- 第 1 轮") ||
		!strings.Contains(fourthPrompt, baselineRaw) ||
		!strings.Contains(fourthPrompt, "用于 keep 的上一有效作答（第 1 轮）") {
		t.Fatalf("fourth prompt missing round 1 baseline or explicit prior marker:\n%s", fourthPrompt)
	}
	for _, forbidden := range []string{wrongRaw, withdrawRaw, "改成 12 个特征", "我收回类别数", "- 第 2 轮", "- 第 3 轮"} {
		if strings.Contains(fourthPrompt, forbidden) {
			t.Fatalf("fourth prompt leaked later sibling round %q:\n%s", forbidden, fourthPrompt)
		}
	}

	// 常规顺序重试未指定早于最新轮的 PriorAttemptID：先前轮次仍应正常出现在历史作答中。
	fifth := submit("frozen-history-sequential", sequentialRaw, "")
	if !fifth.Passed || fifth.EarnedScore != 3 {
		t.Fatalf("sequential retry should score 3/3: %+v", fifth)
	}
	if len(gradingRequests) != 5 {
		t.Fatalf("grading requests = %d, want 5", len(gradingRequests))
	}
	fifthPrompt := ptText(gradingRequests[4])
	if !strings.Contains(fifthPrompt, "用于 keep 的上一有效作答（第 4 轮）") {
		t.Fatalf("sequential prompt missing latest prior marker:\n%s", fifthPrompt)
	}
	for _, want := range []string{baselineRaw, wrongRaw, withdrawRaw, reverseRaw, "- 第 1 轮", "- 第 2 轮", "- 第 3 轮", "- 第 4 轮"} {
		if !strings.Contains(fifthPrompt, want) {
			t.Fatalf("sequential retry prompt missing earlier round %q:\n%s", want, fifthPrompt)
		}
	}
}

func TestPrivateTutorFrozenGradingPromptForbidsBareAnswerHypothesis(t *testing.T) {
	provider := &ptProvider{}
	var gradingPrompt string
	provider.chat = func(req llm.Request) (string, error) {
		gradingPrompt = ptText(req)
		return ptGradingVerdict([]map[string]any{
			ptVerdictItem(1, "replace", "miss", false, 0, false, "乙"),
		}, false, map[string]any{
			"description": "", "student_quote": "", "unknown": true,
		}), nil
	}
	f := newPTFixture(t, "规则：满足条件时取甲，不满足条件时取乙。", provider, nil)
	target := f.addTarget("裸答案错因约束", "验证只给最终答案时不得反推错因。", "第1章", nil)
	snapshot := ptSnapshot("满足条件时取哪一个？", FrozenCheckItem{
		Seq: 1, Ask: "结果", Expected: "甲", Weight: 1, MustHit: true,
	})
	_, item := ptInsertFrozenItem(t, f, memory.ActivitySingleDiagnostic, memory.HelpAllow, memory.RevealImmediate, target, snapshot)

	result, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: item.ActivityID, ItemID: item.ID, RawAnswer: "乙", OpKey: "b2s-bare-answer-hypothesis",
	})
	if err != nil {
		t.Fatalf("bare answer submission: %v", err)
	}
	if result.Passed || result.EarnedScore != 0 {
		t.Fatalf("bare wrong answer should miss: %+v", result)
	}
	if !strings.Contains(gradingPrompt, "冻结评分语义裁判") {
		t.Fatalf("frozen grading prompt was not sent to model: %q", gradingPrompt)
	}
	for _, want := range []string{
		"错因假设只能依据学生本轮原话中在最终答案之外明确写出的理由、条件或推导步骤判断",
		"若学生只给出最终答案、选项、标签或数值，没有额外写出推理依据或过程",
		"必须设 unknown=true、description=\"\" 且 student_quote=\"\"",
		"严禁仅仅因为学生答案与标准答案不同，就反推或编造“将A与B混淆”“把X误当成Y”之类错因",
		"只有当学生本轮原话在最终答案之外还明确写出了可复述的理由、依据或步骤片段时，才设 unknown=false",
		"student_quote 必须摘录那段理由或步骤原话，不能只摘录最终答案词本身",
	} {
		if !strings.Contains(gradingPrompt, want) {
			t.Fatalf("frozen grading prompt missing %q:\n%s", want, gradingPrompt)
		}
	}
	if result.Hypothesis == nil || result.Hypothesis.Status != memory.HypothesisUnknown ||
		result.Hypothesis.Description != "" || result.Hypothesis.StudentQuote != "" {
		t.Fatalf("bare answer should keep unknown hypothesis empty: %+v", result.Hypothesis)
	}
}

func TestPrivateTutorTinyBudgetAndLifecycleGuards(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		return ptGradingVerdict([]map[string]any{
			ptVerdictItem(1, "replace", "hit", true, 1, false, "完整原话"),
		}, false, nil), nil
	}
	f := newPTFixture(t, "超窄上下文预算契约。", provider, func(cfg *TutorConfig) {
		cfg.Budget.MaxTotalTokens = 8
		cfg.Budget.DirectivesMaxTokens = 4
	})
	target := f.addTarget("预算契约", "在超窄预算下仍完整保留学生原话。", "第1章", nil)
	snapshot := ptSnapshot("请给出唯一评分键。", FrozenCheckItem{
		Seq: 1, Ask: "唯一评分键", Expected: "唯一评分键-ALPHA-209", Weight: 1, MustHit: true,
	})
	_, item := ptInsertFrozenItem(t, f, memory.ActivitySingleDiagnostic, memory.HelpAllow, memory.RevealImmediate, target, snapshot)
	longAnswer := strings.Repeat("这一段是学生完整原话，任何上下文压缩都不能截断它。", 8) + "结尾-OMEGA"
	result, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: item.ActivityID, ItemID: item.ID, RawAnswer: longAnswer, OpKey: "tiny-budget",
	})
	if err != nil {
		t.Fatalf("tiny budget submit: %v", err)
	}
	if !result.Passed {
		t.Fatalf("tiny budget grading failed: %+v", result)
	}
	calls := provider.Calls()
	if len(calls) == 0 {
		t.Fatal("no provider call recorded")
	}
	last := calls[len(calls)-1]
	if got := ptLastUserText(last); got != longAnswer {
		t.Fatalf("student raw answer was truncated or altered: got %d runes want %d", len([]rune(got)), len([]rune(longAnswer)))
	}
	requestText := ptText(last)
	if !strings.Contains(requestText, "冻结评分语义裁判") || !strings.Contains(requestText, "唯一评分键-ALPHA-209") {
		t.Fatalf("tiny budget dropped frozen grading spec/instructions: %s", requestText)
	}

	// 未冻结题位禁止计分提交。
	planning, err := f.store.CreateActivity(memory.Activity{
		SessionID: f.session.ID, SourceID: f.source.ID, Subject: f.source.Subject,
		Kind: memory.ActivitySingleDiagnostic, Mode: memory.ModeAssessment, Title: "未冻结",
		RevealPolicy: memory.RevealImmediate, HelpPolicy: memory.HelpAllow, Lifecycle: memory.LifecyclePlanning,
	})
	if err != nil {
		t.Fatal(err)
	}
	unfrozenItem, err := f.store.SaveActivityItem(memory.ActivityItem{
		ActivityID: planning.ID, Seq: 1, KPID: target.KPID, TargetID: target.ID,
		TargetSemanticVersion: firstPositiveInt(target.SemanticVersion, 1),
		ItemOrigin:            memory.OriginAINew, FrozenSnapshotJSON: compactJSON(snapshot),
		DiscriminativeIntentJSON: "{}", RevealState: memory.ItemHidden,
		ItemStatus: memory.ItemPending, MaxScore: snapshot.MaxScore,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: planning.ID, ItemID: unfrozenItem.ID, RawAnswer: "未冻结提交", OpKey: "unfrozen",
	}); err == nil || !strings.Contains(err.Error(), "冻结") {
		t.Fatalf("unfrozen item accepted scoring submission: %v", err)
	}

	// 交卷后不可再改草稿/标记。
	if _, err := f.store.GetActivity(planning.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.store.FreezeActivity(planning.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: planning.ID, ItemID: unfrozenItem.ID, RawAnswer: "交卷前作答", OpKey: "before-submit",
	}); err != nil {
		t.Fatalf("active item submission failed: %v", err)
	}
	if err := f.store.UpdateActivityState(memory.Activity{ID: planning.ID, Lifecycle: memory.LifecycleSubmitted}); err != nil {
		t.Fatal(err)
	}
	if err := f.tutor.SaveItemDraft(unfrozenItem.ID, "交卷后改草稿", 0); err == nil {
		t.Fatal("SaveItemDraft allowed after submission")
	}
	if err := f.tutor.FlagItem(unfrozenItem.ID, true, "交卷后补记", false); err == nil {
		t.Fatal("FlagItem allowed after submission")
	}
}

func TestPrivateTutorSubmitExamReplayDoesNotMutateDrafts(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		return ptGradingVerdict([]map[string]any{
			ptVerdictItem(1, "replace", "hit", true, 1, false, "学生原答"),
		}, false, nil), nil
	}
	f := newPTFixture(t, "整卷提交幂等契约。", provider, nil)
	target := f.addTarget("整卷目标", "完成整卷单题。", "第1章", nil)
	snapshot := ptSnapshot("整卷单题：请作答。", FrozenCheckItem{
		Seq: 1, Ask: "结论", Expected: "正确结论", Weight: 1, MustHit: true,
	})
	activity, item := ptInsertFrozenItem(t, f, memory.ActivityFocusedExam, memory.HelpAllow, memory.RevealAfterSubmit, target, snapshot)
	if err := f.tutor.SaveItemDraft(item.ID, "第一次交卷答案", 0); err != nil {
		t.Fatal(err)
	}
	first, err := f.tutor.SubmitExam(context.Background(), SubmitExamRequest{
		ActivityID: activity.ID, OpKey: "exam-replay",
	})
	if err != nil {
		t.Fatalf("SubmitExam: %v", err)
	}
	if !first.FullyGraded || first.ScoreTotal != 1 {
		t.Fatalf("unexpected first debrief: %+v", first)
	}
	_, err = f.tutor.SubmitExam(context.Background(), SubmitExamRequest{
		ActivityID: activity.ID, OpKey: "exam-replay",
		Answers: map[string]string{item.ID: "第二次交卷试图篡改草稿"},
	})
	if !errors.Is(err, memory.ErrOpKeyPayloadConflict) {
		t.Fatalf("conflicting replay should fail with payload conflict: %v", err)
	}
	reloaded, _ := f.store.GetActivityItem(item.ID)
	if reloaded.DraftText != "第一次交卷答案" {
		t.Fatalf("replay mutated draft after submission: %q", reloaded.DraftText)
	}

	// planning 活动不可直接交卷。
	planned, err := f.store.CreateActivity(memory.Activity{
		SessionID: f.session.ID, SourceID: f.source.ID, Subject: f.source.Subject,
		Kind: memory.ActivityFocusedExam, Mode: memory.ModeAssessment, Title: "未确认",
		RevealPolicy: memory.RevealAfterSubmit, HelpPolicy: memory.HelpAllow, Lifecycle: memory.LifecyclePlanning,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tutor.SubmitExam(context.Background(), SubmitExamRequest{ActivityID: planned.ID}); err == nil {
		t.Fatal("planning activity accepted as exam submission")
	}
}

func TestPrivateTutorB4BlindSolveHidesAnswersAndStrictGate(t *testing.T) {
	t.Run("blind solve only sees public material", func(t *testing.T) {
		provider := &ptProvider{}
		provider.chat = func(req llm.Request) (string, error) {
			return ptJSON(map[string]any{
				"independent_answer": "5", "ambiguous": false,
				"missing_conditions": []string{}, "alternative_methods": []string{},
			}), nil
		}
		f := newPTFixture(t, "公开材料切片", provider, nil)
		snapshot := FrozenItemSnapshot{
			Question: "公开题面：请计算 2+3。", QuestionType: "calculation",
			PublicRequirements: "只给数值结论。", PracticeAssumptions: "数字为练习设定。",
			CheckItems: []FrozenCheckItem{{
				Seq: 1, Ask: "数值结果", Expected: "隐藏答案-DO-NOT-LEAK", Weight: 1, MustHit: true,
			}},
			MaxScore: 1, ItemOrigin: memory.OriginAINew,
			ExpectedSolution:  "隐藏推导-DO-NOT-LEAK：2+3=5",
			BlindSolveSummary: &BlindSolveResult{Notes: "内部盲解记录-DO-NOT-LEAK"},
		}
		result, err := f.tutor.BlindSolveItem(context.Background(), snapshot, "原文切片-允许公开")
		if err != nil {
			t.Fatalf("BlindSolveItem: %v", err)
		}
		if !result.Ran || result.IndependentAnswer != "5" {
			t.Fatalf("unexpected blind solve result: %+v", result)
		}
		calls := provider.Calls()
		if len(calls) != 1 {
			t.Fatalf("expected one blind solve call, got %d", len(calls))
		}
		text := ptText(calls[0])
		if !strings.Contains(text, "公开题面：请计算 2+3。") || !strings.Contains(text, "原文切片-允许公开") {
			t.Fatalf("blind solve missing public material: %s", text)
		}
		for _, forbidden := range []string{"隐藏答案-DO-NOT-LEAK", "隐藏推导-DO-NOT-LEAK", "内部盲解记录-DO-NOT-LEAK"} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("blind solve leaked hidden field %q: %s", forbidden, text)
			}
		}
	})

	t.Run("blind solve hides hypothesis and discriminative intent", func(t *testing.T) {
		provider := &ptProvider{}
		provider.chat = func(req llm.Request) (string, error) {
			text := ptText(req)
			switch {
			case strings.Contains(text, "独立解题者"):
				return ptJSON(map[string]any{
					"independent_answer": "结论甲", "ambiguous": false,
					"missing_conditions": []string{}, "alternative_methods": []string{},
				}), nil
			case strings.Contains(text, "discriminative_intent"):
				return ptJSON(map[string]any{
					"question":      "公开条件变化题：比较两种公开条件并给出结论。",
					"question_type": "concept",
					"check_items": []map[string]any{{
						"seq": 1, "ask": "最终结论", "expected": "结论甲",
						"weight": 1, "must_hit": true,
					}},
					"max_score": 1, "item_origin": "ai_variant",
					"expected_solution": "结论甲", "task_type": "apply",
					"discriminative_intent": map[string]any{
						"preserved_skill":      "保持目标能力",
						"changed_condition":    "只改公开条件",
						"correct_prediction":   "正确预测-机密",
						"old_error_prediction": "旧错法预测-机密",
						"observable_diff":      "两种预测不同",
						"change_kind":          "discrimination",
					},
				}), nil
			default:
				return "已回应。", nil
			}
		}
		f := newPTFixture(t, "公开材料", provider, nil)
		target := f.addTarget("辨别目标", "区分正确方法与旧错法。", "第1章", nil)
		hypothesis := &memory.ErrorHypothesis{
			ID: "hyp-secret", TargetID: target.ID, KPID: target.KPID,
			Description: "旧错法假设-机密", Status: memory.HypothesisProposed,
		}
		snapshot, _, err := f.tutor.GenerateDiscriminativeVariant(context.Background(), VariantRequest{
			TargetID: target.ID, Hypothesis: hypothesis, ChangeKind: "discrimination", RequireBlindSolve: true,
		})
		if err != nil {
			t.Fatalf("GenerateDiscriminativeVariant: %v", err)
		}
		if snapshot.BlindSolveSummary == nil || !snapshot.BlindSolveSummary.Agreed {
			t.Fatalf("blind solve did not agree: %+v", snapshot.BlindSolveSummary)
		}
		blindRequests := 0
		for _, call := range provider.Calls() {
			text := ptText(call)
			if !strings.Contains(text, "独立解题者") {
				continue
			}
			blindRequests++
			for _, forbidden := range []string{"旧错法假设-机密", "正确预测-机密", "旧错法预测-机密", "结论甲"} {
				if strings.Contains(text, forbidden) {
					t.Fatalf("blind solve prompt leaked %q: %s", forbidden, text)
				}
			}
		}
		if blindRequests == 0 {
			t.Fatal("blind solve was never invoked for risky variant")
		}
	})

	t.Run("strict gate rewrites once then refuses to publish", func(t *testing.T) {
		attempts := 0
		provider := &ptProvider{}
		provider.chat = func(req llm.Request) (string, error) {
			attempts++
			return ptJSON(map[string]any{
				"question": "题干存在硬性质量问题。", "question_type": "concept",
				"check_items": []map[string]any{{
					"seq": 1, "ask": "说明答案", "expected": "",
					"weight": 1, "must_hit": true,
				}},
				"max_score": 1, "item_origin": "ai_new", "task_type": "apply",
				"discriminative_intent": map[string]any{
					"preserved_skill": "目标", "changed_condition": "条件",
					"correct_prediction": "甲", "old_error_prediction": "乙",
					"observable_diff": "可见差异", "change_kind": "transfer",
				},
			}), nil
		}
		f := newPTFixture(t, "公开材料", provider, nil)
		target := f.addTarget("门禁目标", "验证零违规发布门禁。", "第1章", nil)
		_, _, err := f.tutor.GenerateDiscriminativeVariant(context.Background(), VariantRequest{
			TargetID: target.ID, ChangeKind: "transfer",
		})
		if !errors.Is(err, ErrQuestionGateFailed) {
			t.Fatalf("expected question gate failure, got %v", err)
		}
		if attempts != 2 {
			t.Fatalf("expected exactly one rewrite (2 generations), got %d", attempts)
		}
	})

	t.Run("strict gate succeeds after one clean rewrite", func(t *testing.T) {
		attempts := 0
		provider := &ptProvider{}
		provider.chat = func(req llm.Request) (string, error) {
			if strings.Contains(ptText(req), "独立解题者") {
				return ptJSON(map[string]any{
					"independent_answer": "结论甲", "ambiguous": false,
					"missing_conditions": []string{}, "alternative_methods": []string{},
				}), nil
			}
			attempts++
			if attempts == 1 {
				return ptJSON(map[string]any{
					"question": "首次生成含空标准答案。", "question_type": "concept",
					"check_items": []map[string]any{{
						"seq": 1, "ask": "说明答案", "expected": "",
						"weight": 1, "must_hit": true,
					}},
					"max_score": 1, "item_origin": "ai_new", "task_type": "apply",
				}), nil
			}
			return ptGeneratedJSON("重写后干净题面：请给出结论。", "结论甲", "结论甲", "结论乙", "transfer"), nil
		}
		f := newPTFixture(t, "公开材料", provider, nil)
		target := f.addTarget("重写目标", "验证重写一次后清零违规。", "第1章", nil)
		snapshot, _, err := f.tutor.GenerateDiscriminativeVariant(context.Background(), VariantRequest{
			TargetID: target.ID, ChangeKind: "transfer",
		})
		if err != nil {
			t.Fatalf("expected clean rewrite to pass: %v", err)
		}
		if strings.TrimSpace(snapshot.Question) == "" || len(snapshot.CheckItems) != 1 || snapshot.CheckItems[0].Expected == "" {
			t.Fatalf("clean rewrite snapshot invalid: %+v", snapshot)
		}
	})

	t.Run("blind conflict rewrite succeeds or fails closed", func(t *testing.T) {
		for _, recoverable := range []bool{true, false} {
			generation := 0
			blindCalls := 0
			provider := &ptProvider{}
			provider.chat = func(req llm.Request) (string, error) {
				text := ptText(req)
				switch {
				case strings.Contains(text, "独立解题者"):
					blindCalls++
					return ptJSON(map[string]any{
						"independent_answer": "独立答案-乙", "ambiguous": false,
						"missing_conditions": []string{}, "alternative_methods": []string{},
					}), nil
				default:
					generation++
					expected := "独立答案-甲"
					if recoverable && generation >= 2 {
						expected = "独立答案-乙"
					}
					return ptGeneratedJSON(
						fmt.Sprintf("盲解冲突对照题 %d：请给出独立结论。", generation),
						expected, expected, "其他结论", "transfer",
					), nil
				}
			}
			f := newPTFixture(t, "公开材料", provider, nil)
			target := f.addTarget("盲解目标", "验证盲解冲突重写与拒绝发布。", "第1章", nil)
			snapshot, _, err := f.tutor.GenerateDiscriminativeVariant(context.Background(), VariantRequest{
				TargetID: target.ID, ChangeKind: "transfer", RequireBlindSolve: true,
			})
			if recoverable {
				if err != nil {
					t.Fatalf("conflict should recover after one rewrite: %v", err)
				}
				if snapshot.BlindSolveSummary == nil || !snapshot.BlindSolveSummary.Agreed {
					t.Fatalf("recovered blind solve not recorded: %+v", snapshot.BlindSolveSummary)
				}
			} else {
				if !errors.Is(err, ErrBlindSolveConflict) {
					t.Fatalf("persistent blind conflict should fail closed: %v", err)
				}
				if generation != 2 || blindCalls != 2 {
					t.Fatalf("expected exactly one blind-solve rewrite, got gen=%d blind=%d", generation, blindCalls)
				}
			}
		}
	})

	t.Run("original question gate downgrades to ungraded discussion", func(t *testing.T) {
		provider := &ptProvider{}
		provider.chat = func(req llm.Request) (string, error) {
			return ptJSON(map[string]any{
				"question": "原题没有靠谱评分键。", "question_type": "concept",
				"check_items": []map[string]any{{
					"seq": 1, "ask": "说明答案", "expected": "",
					"weight": 1, "must_hit": true,
				}},
				"max_score": 1, "item_origin": "source_original", "task_type": "recall",
			}), nil
		}
		f := newPTFixture(t, "资料原文", provider, nil)
		original := &memory.OriginalQuestionRef{
			SourceID: f.source.ID, ChunkID: f.chunk.ID, SourceLocator: "第1页",
			Question: "原题：请回答。", Answer: "",
		}
		target := f.addTarget("原题降级", "原题无法形成有效评分键时降级为不计分讨论。", "第1章", original)
		view, err := f.tutor.StartSingleActivity(context.Background(), StartSingleActivityRequest{
			SessionID: f.session.ID, TargetID: target.ID,
			Kind: memory.ActivitySingleDiagnostic, PreferOriginal: true,
		})
		if err != nil {
			t.Fatalf("StartSingleActivity: %v", err)
		}
		if view.CurrentItem.ItemStatus != memory.ItemUngradedDiscussion {
			t.Fatalf("bad original question should downgrade to ungraded discussion: %+v", view.CurrentItem)
		}
		if _, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
			ActivityID: view.ActivityID, ItemID: view.CurrentItem.ID, RawAnswer: "尝试计分",
		}); err == nil {
			t.Fatal("ungraded discussion item accepted scoring submission")
		}
	})
}

func TestPrivateTutorB4ExamDuplicateAndSpoilerFiltering(t *testing.T) {
	t.Run("duplicate exam question is dropped", func(t *testing.T) {
		provider := &ptProvider{}
		provider.chat = func(req llm.Request) (string, error) {
			if strings.Contains(ptText(req), "独立解题者") {
				return ptJSON(map[string]any{
					"independent_answer": "甲", "ambiguous": false,
					"missing_conditions": []string{}, "alternative_methods": []string{},
				}), nil
			}
			return ptGeneratedJSON("完全相同的一道题：请给出结论。", "甲", "甲", "乙", "transfer"), nil
		}
		f := newPTFixture(t, "公开材料", provider, nil)
		first := f.addTarget("目标甲", "目标甲。", "第1章", nil)
		second := f.addTarget("目标乙", "目标乙。", "第1章", nil)
		plan, activity, err := f.tutor.PlanExam(context.Background(), ExamPlanRequest{
			SessionID: f.session.ID, TargetIDs: []string{first.ID, second.ID},
		})
		if err != nil {
			t.Fatalf("PlanExam: %v", err)
		}
		if plan.QuestionCount != 2 {
			t.Fatalf("expected 2 planned questions, got %d", plan.QuestionCount)
		}
		_, items, err := f.tutor.ConfirmAndFreezeExam(context.Background(), activity.ID, ExamAdjustments{})
		if err != nil {
			t.Fatalf("ConfirmAndFreezeExam: %v", err)
		}
		if len(items) != 1 {
			t.Fatalf("duplicate exam question should be removed, got %d items", len(items))
		}
	})

	t.Run("cross item spoiler is dropped", func(t *testing.T) {
		provider := &ptProvider{}
		provider.chat = func(req llm.Request) (string, error) {
			text := ptText(req)
			if strings.Contains(text, "独立解题者") {
				answer := "47 项"
				if strings.Contains(text, "背景材料提到") {
					answer = "丙"
				}
				return ptJSON(map[string]any{
					"independent_answer": answer, "ambiguous": false,
					"missing_conditions": []string{}, "alternative_methods": []string{},
				}), nil
			}
			if strings.Contains(text, "泄题源目标") {
				return ptGeneratedJSON("背景材料提到最终答案就是 47 项；请据此回答另一问题。", "丙", "丙", "丁", "transfer"), nil
			}
			return ptGeneratedJSON("独立题：表格共有多少项？", "47 项", "47 项", "48 项", "transfer"), nil
		}
		f := newPTFixture(t, "公开材料", provider, nil)
		spoiler := f.addTarget("泄题源目标", "验证跨题泄题。", "第1章", nil)
		victim := f.addTarget("被泄题目标", "验证跨题防泄题。", "第1章", nil)
		_, activity, err := f.tutor.PlanExam(context.Background(), ExamPlanRequest{
			SessionID: f.session.ID, TargetIDs: []string{spoiler.ID, victim.ID},
		})
		if err != nil {
			t.Fatalf("PlanExam: %v", err)
		}
		_, items, err := f.tutor.ConfirmAndFreezeExam(context.Background(), activity.ID, ExamAdjustments{})
		if err != nil {
			t.Fatalf("ConfirmAndFreezeExam: %v", err)
		}
		if len(items) != 1 {
			t.Fatalf("spoiled item should be dropped, got %d items", len(items))
		}
		var snapshot FrozenItemSnapshot
		_ = json.Unmarshal([]byte(items[0].FrozenSnapshotJSON), &snapshot)
		if strings.Contains(snapshot.Question, "47 项") {
			t.Fatalf("kept the spoiler source instead of dropping the spoiled item: %s", snapshot.Question)
		}
	})

	t.Run("zero violation gate blocks publishing an invalid exam", func(t *testing.T) {
		provider := &ptProvider{}
		provider.chat = func(req llm.Request) (string, error) {
			return ptJSON(map[string]any{
				"question": "只有空评分键的坏题。", "question_type": "concept",
				"check_items": []map[string]any{{
					"seq": 1, "ask": "说明答案", "expected": "",
					"weight": 1, "must_hit": true,
				}},
				"max_score": 1, "item_origin": "ai_new", "task_type": "apply",
			}), nil
		}
		f := newPTFixture(t, "公开材料", provider, nil)
		target := f.addTarget("坏题目标", "验证零违规门禁。", "第1章", nil)
		_, activity, err := f.tutor.PlanExam(context.Background(), ExamPlanRequest{
			SessionID: f.session.ID, TargetIDs: []string{target.ID},
		})
		if err != nil {
			t.Fatalf("PlanExam: %v", err)
		}
		if _, _, err := f.tutor.ConfirmAndFreezeExam(context.Background(), activity.ID, ExamAdjustments{}); err == nil {
			t.Fatal("invalid exam was published")
		}
		reloaded, _ := f.store.GetActivity(activity.ID)
		if reloaded.Lifecycle != memory.LifecyclePlanning {
			t.Fatalf("failed exam freeze changed lifecycle: %s", reloaded.Lifecycle)
		}
	})
}

func TestPrivateTutorConfirmAndFreezeExamRewritesOriginalToVariantOnBlindSolveConflict(t *testing.T) {
	blindCalls := 0
	rewriteCalls := 0
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		text := ptText(req)
		if strings.Contains(text, "独立解题者") {
			blindCalls++
			if blindCalls == 1 {
				return ptJSON(map[string]any{
					"independent_answer":  "无法确定",
					"ambiguous":           true,
					"missing_conditions":  []string{"缺少公开前提条件"},
					"alternative_methods": []string{},
				}), nil
			}
			return ptJSON(map[string]any{
				"independent_answer":  "补充条件后的结论",
				"ambiguous":           false,
				"missing_conditions":  []string{},
				"alternative_methods": []string{},
			}), nil
		}
		rewriteCalls++
		return ptGeneratedJSON(
			"补充公开前提后的变题：按完整条件给出结论。",
			"补充条件后的结论",
			"补充条件后的结论",
			"原题答案",
			"transfer",
		), nil
	}
	f := newPTFixture(t, "公开材料", provider, nil)
	original := &memory.OriginalQuestionRef{
		SourceID: f.source.ID, ChunkID: f.chunk.ID, SourceLocator: "第1页",
		Question: "原题：请根据未完整给出的条件作答。", Answer: "原题答案",
	}
	target := f.addTarget("原题重写目标", "补齐公开条件后完成同一目标。", "第1章", original)
	_, activity, err := f.tutor.PlanExam(context.Background(), ExamPlanRequest{
		SessionID: f.session.ID, TargetIDs: []string{target.ID},
	})
	if err != nil {
		t.Fatalf("PlanExam: %v", err)
	}
	_, items, err := f.tutor.ConfirmAndFreezeExam(context.Background(), activity.ID, ExamAdjustments{})
	if err != nil {
		t.Fatalf("ConfirmAndFreezeExam: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 frozen item, got %d", len(items))
	}
	if items[0].ItemOrigin != memory.OriginAIVariant {
		t.Fatalf("rewritten original question must freeze as ai_variant, got %q", items[0].ItemOrigin)
	}
	var snapshot FrozenItemSnapshot
	if err := json.Unmarshal([]byte(items[0].FrozenSnapshotJSON), &snapshot); err != nil {
		t.Fatalf("parse frozen snapshot: %v", err)
	}
	if snapshot.ItemOrigin != memory.OriginAIVariant {
		t.Fatalf("rewritten original snapshot must be ai_variant, got %q", snapshot.ItemOrigin)
	}
	if blindCalls != 2 || rewriteCalls != 1 {
		t.Fatalf("expected one blind-solve rewrite, got blindCalls=%d rewriteCalls=%d", blindCalls, rewriteCalls)
	}
}

func TestPrivateTutorConfirmAndFreezeExamBlindRewriteRepairsStrictViolationAndKeepsVariant(t *testing.T) {
	t.Run("repairs strict violation after blind rewrite and keeps variant", func(t *testing.T) {
		blindCalls := 0
		generationCalls := 0
		generationPrompts := make([]string, 0, 2)
		provider := &ptProvider{}
		provider.chat = func(req llm.Request) (string, error) {
			text := ptText(req)
			if strings.Contains(text, "独立解题者") {
				blindCalls++
				if blindCalls == 1 {
					return ptJSON(map[string]any{
						"independent_answer":  "冲突答案",
						"ambiguous":           false,
						"missing_conditions":  []string{},
						"alternative_methods": []string{},
					}), nil
				}
				return ptJSON(map[string]any{
					"independent_answer":  "修复后的结论",
					"ambiguous":           false,
					"missing_conditions":  []string{},
					"alternative_methods": []string{},
				}), nil
			}
			generationCalls++
			generationPrompts = append(generationPrompts, text)
			switch generationCalls {
			case 1:
				return ptGeneratedJSON(
					"盲解重写首稿：请按公开规则给出结论。",
					"最终结论",
					"最终结论",
					"原题答案",
					"boundary",
				), nil
			case 2:
				return ptGeneratedJSON(
					"修复硬违规后的变题：请按完整公开规则给出结论。",
					"修复后的结论",
					"修复后的结论",
					"原题答案",
					"boundary",
				), nil
			default:
				t.Fatalf("unexpected generation call %d", generationCalls)
				return "", nil
			}
		}
		fixture := newPTFixture(t, "公开材料：用于整卷盲解重写门禁回归。", provider, nil)
		original := &memory.OriginalQuestionRef{
			SourceID: fixture.source.ID, ChunkID: fixture.chunk.ID, SourceLocator: "第1页",
			Question: "资料原题：请按给定条件给出原题结论。", Answer: "原题答案",
		}
		target := fixture.addTarget("模拟考盲解重写目标", "按公开规则完成同一目标。", "第1章", original)
		_, activity, err := fixture.tutor.PlanExam(context.Background(), ExamPlanRequest{
			SessionID: fixture.session.ID, TargetIDs: []string{target.ID}, Kind: memory.ActivityMockExam,
		})
		if err != nil {
			t.Fatalf("PlanExam: %v", err)
		}
		if activity.Kind != memory.ActivityMockExam {
			t.Fatalf("expected mock exam activity, got %q", activity.Kind)
		}
		frozen, items, err := fixture.tutor.ConfirmAndFreezeExam(context.Background(), activity.ID, ExamAdjustments{})
		if err != nil {
			t.Fatalf("ConfirmAndFreezeExam: %v", err)
		}
		if frozen.Lifecycle != memory.LifecycleActive {
			t.Fatalf("exam not frozen: lifecycle=%s", frozen.Lifecycle)
		}
		if len(items) != 1 {
			t.Fatalf("expected 1 frozen item, got %d", len(items))
		}
		if items[0].ItemOrigin != memory.OriginAIVariant {
			t.Fatalf("repaired blind rewrite must freeze as ai_variant, got %q", items[0].ItemOrigin)
		}
		var snapshot FrozenItemSnapshot
		if err := json.Unmarshal([]byte(items[0].FrozenSnapshotJSON), &snapshot); err != nil {
			t.Fatalf("parse frozen snapshot: %v", err)
		}
		if snapshot.ItemOrigin != memory.OriginAIVariant {
			t.Fatalf("repaired snapshot origin must stay ai_variant, got %q", snapshot.ItemOrigin)
		}
		if !strings.Contains(snapshot.Question, "修复硬违规后的变题") {
			t.Fatalf("expected repaired question to be frozen, got %q", snapshot.Question)
		}
		if snapshot.BlindSolveSummary == nil || !snapshot.BlindSolveSummary.Agreed || snapshot.BlindSolveSummary.Ambiguous {
			t.Fatalf("repaired item missing agreed blind solve summary: %+v", snapshot.BlindSolveSummary)
		}
		if blindCalls != 2 || generationCalls != 2 {
			t.Fatalf("expected 2 blind calls and 2 generation calls, got blind=%d generation=%d", blindCalls, generationCalls)
		}
		if !strings.Contains(generationPrompts[0], "期望答案：原题答案") {
			t.Fatalf("blind rewrite prompt lost expected answer context: %s", generationPrompts[0])
		}
		if !strings.Contains(generationPrompts[0], "题面自足") ||
			!strings.Contains(generationPrompts[0], "规则条件完整") ||
			!strings.Contains(generationPrompts[0], "只输出合法 JSON") {
			t.Fatalf("blind rewrite prompt missing completeness or JSON reminder: %s", generationPrompts[0])
		}
		const skipDiagnosticDirective = "本次学生选择跳过诊断，直接生成能检验目标能力的新情境题，不编造旧错法。"
		const mandatoryOldMethodDirective = "正确方法与旧错法必须在可公开观察的最终答案、范围或理由上产生不同预测"
		for index, prompt := range generationPrompts {
			if strings.Contains(prompt, "必须构造辨别力变题") || strings.Contains(prompt, mandatoryOldMethodDirective) {
				t.Fatalf("generation %d still demands an old-error method without a hypothesis: %s", index+1, prompt)
			}
			if !strings.Contains(prompt, skipDiagnosticDirective) {
				t.Fatalf("generation %d did not use AllowSkipDiagnostic branch: %s", index+1, prompt)
			}
		}
	})

	t.Run("persistent strict violation after blind rewrite fails closed", func(t *testing.T) {
		blindCalls := 0
		generationCalls := 0
		provider := &ptProvider{}
		provider.chat = func(req llm.Request) (string, error) {
			if strings.Contains(ptText(req), "独立解题者") {
				blindCalls++
				return ptJSON(map[string]any{
					"independent_answer":  "冲突答案",
					"ambiguous":           false,
					"missing_conditions":  []string{},
					"alternative_methods": []string{},
				}), nil
			}
			generationCalls++
			return ptGeneratedJSON(
				fmt.Sprintf("盲解重写仍违规第 %d 稿：请给出结论。", generationCalls),
				"最终结论",
				"最终结论",
				"原题答案",
				"boundary",
			), nil
		}
		fixture := newPTFixture(t, "公开材料：用于验证盲解重写后持续硬违规必须拦截发布。", provider, nil)
		original := &memory.OriginalQuestionRef{
			SourceID: fixture.source.ID, ChunkID: fixture.chunk.ID, SourceLocator: "第1页",
			Question: "资料原题：请按给定条件给出原题结论。", Answer: "原题答案",
		}
		target := fixture.addTarget("模拟考持续违规目标", "按公开规则完成同一目标。", "第1章", original)
		_, activity, err := fixture.tutor.PlanExam(context.Background(), ExamPlanRequest{
			SessionID: fixture.session.ID, TargetIDs: []string{target.ID}, Kind: memory.ActivityMockExam,
		})
		if err != nil {
			t.Fatalf("PlanExam: %v", err)
		}
		if _, items, err := fixture.tutor.ConfirmAndFreezeExam(context.Background(), activity.ID, ExamAdjustments{}); err == nil {
			t.Fatalf("persistent strict violation must block exam publication, got %d items", len(items))
		}
		reloaded, err := fixture.store.GetActivity(activity.ID)
		if err != nil {
			t.Fatalf("reload activity: %v", err)
		}
		if reloaded.Lifecycle != memory.LifecyclePlanning {
			t.Fatalf("failed exam freeze changed lifecycle to %s", reloaded.Lifecycle)
		}
		items, err := fixture.store.ListActivityItems(activity.ID)
		if err != nil {
			t.Fatalf("list activity items: %v", err)
		}
		if len(items) != 0 {
			t.Fatalf("failed exam freeze persisted %d items", len(items))
		}
		if blindCalls != 1 || generationCalls != 2 {
			t.Fatalf("expected one initial blind solve and two generation attempts, got blind=%d generation=%d", blindCalls, generationCalls)
		}
	})
}

func TestPrivateTutorB5AppealPendingSuppressionAndIdempotency(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		text := ptText(req)
		switch {
		case strings.Contains(text, "冻结评分语义裁判"):
			if strings.Contains(ptLastUserText(req), "正确A") {
				return ptGradingVerdict([]map[string]any{
					ptVerdictItem(1, "replace", "hit", true, 1, false, "正确A"),
				}, false, nil), nil
			}
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", "miss", false, 0, false, "错误作答"),
			}, false, map[string]any{
				"description": "把结论当成另一种情况", "student_quote": "错误作答", "unknown": false,
			}), nil
		case strings.Contains(text, "独立复核者"):
			return ptJSON(map[string]any{
				"decision": "overturned", "rationale": "复核认为原答等价",
				"items": []map[string]any{{
					"seq": 1, "status": "hit", "revision_op": "replace", "hit": true,
					"credit": 1, "not_asked": false, "evidence": "复核命中", "quote": "原答",
				}},
			}), nil
		default:
			return "已回应。", nil
		}
	}
	f := newPTFixture(t, "公开材料", provider, nil)
	targetA := f.addTarget("目标A", "目标A。", "第1章", nil)
	targetB := f.addTarget("目标B", "目标B。", "第1章", nil)
	snapshotA := ptSnapshot("目标A的题：请给出结论。", FrozenCheckItem{
		Seq: 1, Ask: "结论", Expected: "正确A", Weight: 1, MustHit: true,
	})
	activityA, itemA := ptInsertFrozenItem(t, f, memory.ActivitySingleDiagnostic, memory.HelpAllow, memory.RevealImmediate, targetA, snapshotA)
	wrong, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: activityA.ID, ItemID: itemA.ID, RawAnswer: "错误作答", OpKey: "b5-wrong",
	})
	if err != nil {
		t.Fatalf("seed wrong answer: %v", err)
	}
	if wrong.Weakness == nil || wrong.Hypothesis == nil {
		t.Fatalf("seed did not create weakness/hypothesis: %+v", wrong)
	}
	before, err := f.tutor.RecommendNextAction(context.Background(), RecommendRequest{
		TargetIDs: []string{targetA.ID, targetB.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if before.TargetID != targetA.ID {
		t.Fatalf("expected active weakness target A to be recommended: %+v", before)
	}

	appeal, err := f.tutor.FileAppeal(context.Background(), FileAppealRequest{
		ItemID: itemA.ID, StudentReason: "我认为语义等价", AppealType: "review_old_answer",
	})
	if err != nil {
		t.Fatalf("FileAppeal: %v", err)
	}
	if appeal.Status != memory.AppealPending || appeal.PriorScore != 0 {
		t.Fatalf("unexpected pending appeal: %+v", appeal)
	}
	pendingRec, err := f.tutor.RecommendNextAction(context.Background(), RecommendRequest{
		TargetIDs: []string{targetA.ID, targetB.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if pendingRec.TargetID == targetA.ID {
		t.Fatalf("pending appeal target was still recommended: %+v", pendingRec)
	}

	// 复核失败 → failed_retryable，同样暂停推荐，且可重试。
	if _, err := f.tutor.ResolveAppeal(context.Background(), ResolveAppealRequest{
		AppealID: appeal.ID, Decision: "not-a-decision",
	}); !errors.Is(err, ErrGradingRetryable) {
		t.Fatalf("invalid decision should be failed_retryable: %v", err)
	}
	failedAppeal, _ := f.store.GetGradeAppeal(appeal.ID)
	if failedAppeal.Status != memory.AppealFailedRetryable {
		t.Fatalf("expected failed_retryable: %+v", failedAppeal)
	}
	failedRec, _ := f.tutor.RecommendNextAction(context.Background(), RecommendRequest{
		TargetIDs: []string{targetA.ID, targetB.ID},
	})
	if failedRec.TargetID == targetA.ID {
		t.Fatalf("failed_retryable appeal target was still recommended: %+v", failedRec)
	}

	// 重试后 upheld：保持原分。
	upheld, err := f.tutor.ResolveAppeal(context.Background(), ResolveAppealRequest{
		AppealID: appeal.ID, Decision: "upheld", Rationale: "维持原判",
	})
	if err != nil {
		t.Fatalf("upheld retry: %v", err)
	}
	if upheld.Appeal.Status != memory.AppealUpheld || upheld.Attempt.EarnedScore != 0 || upheld.Item.EarnedScore != 0 {
		t.Fatalf("upheld changed score: %+v", upheld)
	}
	evidenceCount, _ := f.store.ListTargetEvidence(memory.EvidenceFilter{AttemptID: wrong.Attempt.ID})
	again, err := f.tutor.ResolveAppeal(context.Background(), ResolveAppealRequest{
		AppealID: appeal.ID, Decision: "overturned",
	})
	if err != nil || again.Appeal.Status != memory.AppealUpheld {
		t.Fatalf("terminal appeal was re-resolved: %+v err=%v", again, err)
	}
	evidenceAfter, _ := f.store.ListTargetEvidence(memory.EvidenceFilter{AttemptID: wrong.Attempt.ID})
	if len(evidenceAfter) != len(evidenceCount) {
		t.Fatalf("idempotent resolve duplicated evidence: %d -> %d", len(evidenceCount), len(evidenceAfter))
	}
	afterUpheld, _ := f.tutor.RecommendNextAction(context.Background(), RecommendRequest{
		TargetIDs: []string{targetA.ID, targetB.ID},
	})
	if afterUpheld.TargetID != targetA.ID {
		t.Fatalf("resolved appeal should stop suppressing target A: %+v", afterUpheld)
	}
}

func TestPrivateTutorB5AppealOverturnedPreservesHelpAndUpdatesEvidence(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		text := ptText(req)
		switch {
		case strings.Contains(text, "冻结评分语义裁判"):
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", "miss", false, 0, false, "错误作答"),
			}, false, map[string]any{
				"description": "遗漏关键条件", "student_quote": "错误作答", "unknown": false,
			}), nil
		default:
			return "帮助内容：先看公开条件，再核对关键结论。", nil
		}
	}
	f := newPTFixture(t, "公开材料", provider, nil)
	target := f.addTarget("目标A", "目标A。", "第1章", nil)
	snapshot := ptSnapshot("请给出结论。", FrozenCheckItem{
		Seq: 1, Ask: "结论", Expected: "正确结论", Weight: 1, MustHit: true,
	})
	activity, item := ptInsertFrozenItem(t, f, memory.ActivitySingleDiagnostic, memory.HelpAllow, memory.RevealAfterSubmit, target, snapshot)

	// 展示相关帮助 → 该题独立性受影响。
	help, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		ActivityID: activity.ID, ItemID: item.ID,
		RelevantToItem: boolPointer(true), Question: "这一题应该先看什么条件？",
	})
	if err != nil || !help.TaintedIndependence {
		t.Fatalf("help not displayed: %+v err=%v", help, err)
	}
	wrong, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: activity.ID, ItemID: item.ID, RawAnswer: "错误作答", OpKey: "b5-help-wrong",
	})
	if err != nil {
		t.Fatalf("submit wrong: %v", err)
	}
	if wrong.Independence != memory.IndepAssisted || wrong.Weakness == nil {
		t.Fatalf("expected assisted wrong answer: %+v", wrong)
	}
	weaknessID := wrong.Weakness.ID

	appeal, err := f.tutor.FileAppeal(context.Background(), FileAppealRequest{
		ItemID: item.ID, StudentReason: "评分漏掉了我的等价表述",
	})
	if err != nil {
		t.Fatalf("FileAppeal: %v", err)
	}
	reviewJSON := ptJSON(map[string]any{
		"items": []map[string]any{{
			"seq": 1, "status": "hit", "revision_op": "replace", "hit": true,
			"credit": 1, "not_asked": false, "evidence": "复核命中", "quote": "错误作答",
		}},
	})
	overturned, err := f.tutor.ResolveAppeal(context.Background(), ResolveAppealRequest{
		AppealID: appeal.ID, Decision: "overturned", ReviewJSON: reviewJSON, Rationale: "复核改判",
	})
	if err != nil {
		t.Fatalf("ResolveAppeal overturned: %v", err)
	}
	if overturned.Appeal.Status != memory.AppealOverturned || overturned.Item.EarnedScore != 1 ||
		overturned.Activity.ScoreEarned != 1 {
		t.Fatalf("overturn did not sync score: %+v", overturned)
	}
	if overturned.Evidence == nil || overturned.Evidence.Independence != memory.IndepAssisted ||
		!overturned.Evidence.HelpDisplayed || overturned.Evidence.HelpLevel <= 0 {
		t.Fatalf("overturn erased help facts: %+v", overturned.Evidence)
	}
	if overturned.WeaknessClosed {
		t.Fatal("assisted overturned grade must not close weakness")
	}
	if len(overturned.SupersededEvidenceIDs) == 0 {
		t.Fatal("overturned grade did not supersede prior evidence")
	}
	for _, itemID := range overturned.Activity.HelpAffectedItemIDs {
		if itemID == item.ID {
			goto helpPreserved
		}
	}
	t.Fatal("activity help facts lost after overturn")
helpPreserved:
	weakness, _ := f.store.GetWeakness(weaknessID)
	if weakness.Status != memory.WeaknessActive {
		t.Fatalf("assisted overturn closed weakness: %s", weakness.Status)
	}

	// 重复裁决幂等，不再产生新证据。
	evidenceBefore, _ := f.store.ListTargetEvidence(memory.EvidenceFilter{AttemptID: wrong.Attempt.ID})
	replay, err := f.tutor.ResolveAppeal(context.Background(), ResolveAppealRequest{
		AppealID: appeal.ID, Decision: "overturned", ReviewJSON: reviewJSON,
	})
	if err != nil || replay.Appeal.Status != memory.AppealOverturned {
		t.Fatalf("overturn replay failed: %v", err)
	}
	evidenceAfter, _ := f.store.ListTargetEvidence(memory.EvidenceFilter{AttemptID: wrong.Attempt.ID})
	if len(evidenceAfter) != len(evidenceBefore) {
		t.Fatalf("overturn replay created extra evidence: %d -> %d", len(evidenceBefore), len(evidenceAfter))
	}
}

func TestPrivateTutorB5AppealItemVoidedRecomputesDenominator(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		return ptGradingVerdict([]map[string]any{
			ptVerdictItem(1, "replace", "hit", true, 1, false, "已答"),
		}, false, nil), nil
	}
	f := newPTFixture(t, "公开材料", provider, nil)
	targetA := f.addTarget("目标A", "目标A。", "第1章", nil)
	targetB := f.addTarget("目标B", "目标B。", "第1章", nil)
	activity, err := f.store.CreateActivity(memory.Activity{
		SessionID: f.session.ID, SourceID: f.source.ID, Subject: f.source.Subject,
		Kind: memory.ActivityFocusedExam, Mode: memory.ModeAssessment, Title: "两题整卷",
		RevealPolicy: memory.RevealAfterSubmit, HelpPolicy: memory.HelpAllow, Lifecycle: memory.LifecyclePlanning,
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshotA := ptSnapshot("题目A。", FrozenCheckItem{Seq: 1, Ask: "结论", Expected: "A", Weight: 1, MustHit: true})
	snapshotA.MaxScore = 2
	snapshotB := ptSnapshot("题目B。", FrozenCheckItem{Seq: 1, Ask: "结论", Expected: "B", Weight: 1, MustHit: true})
	itemA, err := f.store.SaveActivityItem(memory.ActivityItem{
		ActivityID: activity.ID, Seq: 1, KPID: targetA.KPID, TargetID: targetA.ID,
		TargetSemanticVersion: targetA.SemanticVersion, ItemOrigin: memory.OriginAINew,
		FrozenSnapshotJSON: compactJSON(snapshotA), DiscriminativeIntentJSON: "{}",
		RevealState: memory.ItemHidden, ItemStatus: memory.ItemPending, MaxScore: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SaveActivityItem(memory.ActivityItem{
		ActivityID: activity.ID, Seq: 2, KPID: targetB.KPID, TargetID: targetB.ID,
		TargetSemanticVersion: targetB.SemanticVersion, ItemOrigin: memory.OriginAINew,
		FrozenSnapshotJSON: compactJSON(snapshotB), DiscriminativeIntentJSON: "{}",
		RevealState: memory.ItemHidden, ItemStatus: memory.ItemPending, MaxScore: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.FreezeActivity(activity.ID); err != nil {
		t.Fatal(err)
	}
	items, _ := f.store.ListActivityItems(activity.ID)
	drafts := make(map[string]string, len(items))
	for _, item := range items {
		drafts[item.ID] = "已答"
	}
	if _, err := f.tutor.SubmitExam(context.Background(), SubmitExamRequest{
		ActivityID: activity.ID, OpKey: "b5-void-submit", Drafts: drafts,
	}); err != nil {
		t.Fatalf("SubmitExam: %v", err)
	}
	reloaded, _ := f.store.GetActivity(activity.ID)
	if reloaded.ScoreTotal != 3 || reloaded.ScoreEarned != 3 {
		t.Fatalf("unexpected initial totals: %+v", reloaded)
	}
	appeal, err := f.tutor.FileAppeal(context.Background(), FileAppealRequest{
		ItemID: itemA.ID, StudentReason: "评分键有误，题目本身有问题",
	})
	if err != nil {
		t.Fatalf("FileAppeal: %v", err)
	}
	voided, err := f.tutor.ResolveAppeal(context.Background(), ResolveAppealRequest{
		AppealID: appeal.ID, Decision: "item_voided", ItemVoidReason: "冷冻评分键与公开条件不一致",
	})
	if err != nil {
		t.Fatalf("ResolveAppeal item_voided: %v", err)
	}
	if voided.Item.ItemStatus != memory.ItemVoided || voided.Activity.ScoreTotal != 1 || voided.Activity.ScoreEarned != 1 {
		t.Fatalf("denominator not recomputed after void: item=%s activity=%+v", voided.Item.ItemStatus, voided.Activity)
	}
	debrief, err := f.tutor.BuildExamDebrief(context.Background(), activity.ID)
	if err != nil {
		t.Fatal(err)
	}
	if debrief.VoidedMaxScore != 2 || debrief.OriginalMaxScore != 3 || debrief.ScoreTotal != 1 {
		t.Fatalf("debrief denominator explanation wrong: %+v", debrief)
	}
	if !strings.Contains(debrief.DenominatorExplanation, "撤出") {
		t.Fatalf("missing denominator explanation: %q", debrief.DenominatorExplanation)
	}
	if debrief.Coverage.AnsweredCount != 1 || debrief.Coverage.GradableCount != 1 {
		t.Fatalf("voided item should not count as answered/gradable: %+v", debrief.Coverage)
	}
}

func TestPrivateTutorB5AppealCorrectionAttemptAndWeaknessClosure(t *testing.T) {
	t.Run("new answer appeal preserves original grade until resolution", func(t *testing.T) {
		provider := &ptProvider{}
		provider.chat = func(req llm.Request) (string, error) {
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", "miss", false, 0, false, "错误作答"),
			}, false, nil), nil
		}
		f := newPTFixture(t, "公开材料", provider, nil)
		target := f.addTarget("目标A", "目标A。", "第1章", nil)
		snapshot := ptSnapshot("请给出结论。", FrozenCheckItem{
			Seq: 1, Ask: "结论", Expected: "正确结论", Weight: 1, MustHit: true,
		})
		activity, item := ptInsertFrozenItem(t, f, memory.ActivitySingleDiagnostic, memory.HelpAllow, memory.RevealAfterSubmit, target, snapshot)
		wrong, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
			ActivityID: activity.ID, ItemID: item.ID, RawAnswer: "错误作答", OpKey: "b5-new-wrong",
		})
		if err != nil {
			t.Fatal(err)
		}
		appeal, err := f.tutor.FileAppeal(context.Background(), FileAppealRequest{
			ItemID: item.ID, StudentReason: "我补交新答案", SubmitNewAnswer: true, NewAnswer: "正确结论",
		})
		if err != nil {
			t.Fatalf("FileAppeal new answer: %v", err)
		}
		if appeal.Status != memory.AppealPending || appeal.AttemptID == wrong.Attempt.ID {
			t.Fatalf("new answer appeal should bind a correction attempt: %+v", appeal)
		}
		correction, err := f.store.GetAttempt(appeal.AttemptID)
		if err != nil {
			t.Fatal(err)
		}
		if correction.Kind != memory.AttemptCorrection || correction.GradingStatus != memory.GradingFrozenPending {
			t.Fatalf("correction attempt not frozen pending: %+v", correction)
		}
		stillOriginal, _ := f.store.GetActivityItem(item.ID)
		if stillOriginal.ActiveAttemptID != wrong.Attempt.ID || stillOriginal.EarnedScore != 0 {
			t.Fatalf("new answer changed active grade before resolution: %+v", stillOriginal)
		}
		stillActivity, _ := f.store.GetActivity(activity.ID)
		if stillActivity.ScoreEarned != 0 {
			t.Fatalf("new answer changed activity score before resolution: %+v", stillActivity)
		}
		reviewJSON := ptJSON(map[string]any{
			"items": []map[string]any{{
				"seq": 1, "status": "hit", "revision_op": "replace", "hit": true,
				"credit": 1, "not_asked": false, "evidence": "新答案正确", "quote": "正确结论",
			}},
		})
		resolved, err := f.tutor.ResolveAppeal(context.Background(), ResolveAppealRequest{
			AppealID: appeal.ID, Decision: "overturned", ReviewJSON: reviewJSON,
		})
		if err != nil {
			t.Fatalf("resolve new answer appeal: %v", err)
		}
		if resolved.Item.EarnedScore != 1 || resolved.Item.ActiveAttemptID != correction.ID ||
			resolved.Activity.ScoreEarned != 1 {
			t.Fatalf("resolution did not apply correction: item=%+v activity=%+v", resolved.Item, resolved.Activity)
		}
	})

	t.Run("overturned retest closes only strictly bound weakness", func(t *testing.T) {
		provider := &ptProvider{}
		provider.chat = func(req llm.Request) (string, error) {
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", "miss", false, 0, false, "错误作答"),
			}, false, nil), nil
		}
		f := newPTFixture(t, "公开材料", provider, nil)
		target := f.addTarget("目标A", "目标A。", "第1章", nil)
		snapshot := ptSnapshot("复测题。", FrozenCheckItem{
			Seq: 1, Ask: "结论", Expected: "正确结论", Weight: 1, MustHit: true,
		})
		boundWeakness, err := f.store.RecordWeakness(memory.Weakness{
			KPID: f.kp.ID, SessionID: f.session.ID, SourceID: f.source.ID, Subject: f.source.Subject,
			Title: target.Title, Reason: "grading_not_passed", Status: memory.WeaknessActive,
			TargetID: target.ID, TargetSemanticVersion: target.SemanticVersion,
			RetestBindingToken: "bind-good", NextVerifyGoal: target.ActionGoal,
		})
		if err != nil {
			t.Fatal(err)
		}
		mismatchWeakness, err := f.store.RecordWeakness(memory.Weakness{
			KPID: f.kp.ID, SessionID: f.session.ID, SourceID: f.source.ID, Subject: f.source.Subject,
			Title: target.Title, Reason: "grading_not_passed", Status: memory.WeaknessActive,
			TargetID: target.ID, TargetSemanticVersion: target.SemanticVersion,
			RetestBindingToken: "bind-expected", NextVerifyGoal: target.ActionGoal,
		})
		if err != nil {
			t.Fatal(err)
		}
		makeRetest := func(weaknessID, token string) (memory.Activity, memory.ActivityItem) {
			activity, err := f.store.CreateActivity(memory.Activity{
				SessionID: f.session.ID, SourceID: f.source.ID, Subject: f.source.Subject,
				Kind: memory.ActivityRetest, Mode: memory.ModeReview, Title: "复测",
				RevealPolicy: memory.RevealAfterSubmit, HelpPolicy: memory.HelpAllow,
				Lifecycle: memory.LifecyclePlanning,
			})
			if err != nil {
				t.Fatal(err)
			}
			item, err := f.store.SaveActivityItem(memory.ActivityItem{
				ActivityID: activity.ID, Seq: 1, KPID: target.KPID, TargetID: target.ID,
				TargetSemanticVersion: target.SemanticVersion, ItemOrigin: memory.OriginAINew,
				FrozenSnapshotJSON: compactJSON(snapshot), DiscriminativeIntentJSON: "{}",
				RevealState: memory.ItemHidden, ItemStatus: memory.ItemPending, MaxScore: 1,
				RetestWeaknessID: weaknessID, RetestBindingToken: token,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := f.store.FreezeActivity(activity.ID); err != nil {
				t.Fatal(err)
			}
			activity, _ = f.store.GetActivity(activity.ID)
			item, _ = f.store.GetActivityItem(item.ID)
			return activity, item
		}
		reviewJSON := ptJSON(map[string]any{
			"items": []map[string]any{{
				"seq": 1, "status": "hit", "revision_op": "replace", "hit": true,
				"credit": 1, "not_asked": false, "evidence": "复核命中", "quote": "错误作答",
			}},
		})

		goodActivity, goodItem := makeRetest(boundWeakness.ID, "bind-good")
		if _, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
			ActivityID: goodActivity.ID, ItemID: goodItem.ID, RawAnswer: "错误作答", OpKey: "b5-retest-good",
		}); err != nil {
			t.Fatal(err)
		}
		goodAppeal, err := f.tutor.FileAppeal(context.Background(), FileAppealRequest{
			ItemID: goodItem.ID, StudentReason: "复核",
		})
		if err != nil {
			t.Fatal(err)
		}
		goodResult, err := f.tutor.ResolveAppeal(context.Background(), ResolveAppealRequest{
			AppealID: goodAppeal.ID, Decision: "overturned", ReviewJSON: reviewJSON,
		})
		if err != nil {
			t.Fatalf("overturn bound retest: %v", err)
		}
		if !goodResult.WeaknessClosed || goodResult.ClosedWeaknessID != boundWeakness.ID {
			t.Fatalf("strictly bound retest overturn did not close weakness: %+v", goodResult)
		}

		badActivity, badItem := makeRetest(mismatchWeakness.ID, "bind-wrong")
		if _, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
			ActivityID: badActivity.ID, ItemID: badItem.ID, RawAnswer: "错误作答", OpKey: "b5-retest-bad",
		}); err != nil {
			t.Fatal(err)
		}
		badAppeal, err := f.tutor.FileAppeal(context.Background(), FileAppealRequest{
			ItemID: badItem.ID, StudentReason: "复核",
		})
		if err != nil {
			t.Fatal(err)
		}
		badResult, err := f.tutor.ResolveAppeal(context.Background(), ResolveAppealRequest{
			AppealID: badAppeal.ID, Decision: "overturned", ReviewJSON: reviewJSON,
		})
		if err != nil {
			t.Fatalf("overturn mismatched retest: %v", err)
		}
		if badResult.WeaknessClosed {
			t.Fatal("mismatched binding token closed weakness")
		}
		stillActive, _ := f.store.GetWeakness(mismatchWeakness.ID)
		if stillActive.Status != memory.WeaknessActive {
			t.Fatalf("mismatched weakness changed state: %s", stillActive.Status)
		}
	})
}

func TestPrivateTutorAppealReviewPreservesFullAnswerUnderTinyBudget(t *testing.T) {
	longAnswer := strings.Repeat("完整原答内容，不得截断。", 8) + "尾句"
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		text := ptText(req)
		switch {
		case strings.Contains(text, "独立复核者"):
			return ptJSON(map[string]any{
				"decision": "overturned", "rationale": "复核改判",
				"items": []map[string]any{{
					"seq": 1, "status": "hit", "revision_op": "replace", "hit": true,
					"credit": 1, "not_asked": false, "evidence": "复核命中", "quote": longAnswer,
				}},
			}), nil
		default:
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", "miss", false, 0, false, "判错"),
			}, false, nil), nil
		}
	}
	f := newPTFixture(t, "公开材料", provider, func(cfg *TutorConfig) {
		cfg.Budget.MaxTotalTokens = 8
		cfg.Budget.DirectivesMaxTokens = 4
	})
	target := f.addTarget("目标A", "目标A。", "第1章", nil)
	snapshot := ptSnapshot("请给出结论。", FrozenCheckItem{
		Seq: 1, Ask: "结论", Expected: "唯一复核键-KEY", Weight: 1, MustHit: true,
	})
	activity, item := ptInsertFrozenItem(t, f, memory.ActivitySingleDiagnostic, memory.HelpAllow, memory.RevealAfterSubmit, target, snapshot)
	if _, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: activity.ID, ItemID: item.ID, RawAnswer: longAnswer, OpKey: "appeal-tiny",
	}); err != nil {
		t.Fatal(err)
	}
	appeal, err := f.tutor.FileAppeal(context.Background(), FileAppealRequest{
		ItemID: item.ID, StudentReason: "请重新核对我的完整原话",
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.tutor.ResolveAppeal(context.Background(), ResolveAppealRequest{AppealID: appeal.ID})
	if err != nil {
		t.Fatalf("ResolveAppeal independent review: %v", err)
	}
	if result.Appeal.Status != memory.AppealOverturned || result.Item.EarnedScore != 1 {
		t.Fatalf("review did not overturn: %+v", result)
	}
	var reviewReq *llm.Request
	for _, call := range provider.Calls() {
		if strings.Contains(ptText(call), "独立复核者") {
			copyCall := call
			reviewReq = &copyCall
		}
	}
	if reviewReq == nil {
		t.Fatal("independent review request not recorded")
	}
	if got := ptLastUserText(*reviewReq); got != longAnswer {
		t.Fatalf("review truncated student answer: got %d runes want %d", len([]rune(got)), len([]rune(longAnswer)))
	}
	reviewText := ptText(*reviewReq)
	if !strings.Contains(reviewText, "独立的复核者") || !strings.Contains(reviewText, "唯一复核键-KEY") {
		t.Fatalf("tiny budget dropped review instructions/spec: %s", reviewText)
	}
}

func ptInsertFrozenItems(t *testing.T, f *ptFixture, kind memory.ActivityKind, helpPolicy memory.HelpPolicy, reveal memory.RevealPolicy, target memory.LearningTarget, snapshots ...FrozenItemSnapshot) (memory.Activity, []memory.ActivityItem) {
	t.Helper()
	activity, err := f.store.CreateActivity(memory.Activity{
		SessionID: f.session.ID, SourceID: target.SourceID, Subject: f.source.Subject,
		Kind: kind, Mode: memory.ModeAssessment, Title: "多题活动",
		RevealPolicy: reveal, HelpPolicy: helpPolicy, Lifecycle: memory.LifecyclePlanning,
	})
	if err != nil {
		t.Fatal(err)
	}
	items := make([]memory.ActivityItem, 0, len(snapshots))
	for index, snapshot := range snapshots {
		item, err := f.store.SaveActivityItem(memory.ActivityItem{
			ActivityID: activity.ID, Seq: index + 1, KPID: target.KPID, TargetID: target.ID,
			TargetSemanticVersion: firstPositiveInt(target.SemanticVersion, 1),
			ItemOrigin:            snapshot.ItemOrigin, FrozenSnapshotJSON: compactJSON(snapshot),
			DiscriminativeIntentJSON: "{}", RevealState: memory.ItemHidden,
			ItemStatus: memory.ItemPending, MaxScore: snapshot.MaxScore,
		})
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, item)
	}
	if err := f.store.FreezeActivity(activity.ID); err != nil {
		t.Fatal(err)
	}
	activity, _ = f.store.GetActivity(activity.ID)
	for index := range items {
		items[index], _ = f.store.GetActivityItem(items[index].ID)
	}
	return activity, items
}

func TestPrivateTutorB6HelpBoundaries(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		text := ptText(req)
		if strings.Contains(text, "我要的是答案") {
			return "这道题的关键结论是：选项乙。", nil
		}
		return "已按资料回答，不涉及当前题的最终答案。", nil
	}
	f := newPTFixture(t, "公开材料", provider, nil)
	target := f.addTarget("求助边界目标", "验证求助边界。", "第1章", nil)
	snapshots := []FrozenItemSnapshot{
		ptSnapshot("第一题：选择正确选项。", FrozenCheckItem{Seq: 1, Ask: "选项", Expected: "乙", Weight: 1, MustHit: true}),
		ptSnapshot("第二题：选择正确选项。", FrozenCheckItem{Seq: 1, Ask: "选项", Expected: "甲", Weight: 1, MustHit: true}),
	}
	activity, items := ptInsertFrozenItems(t, f, memory.ActivitySingleDiagnostic, memory.HelpWarnBefore, memory.RevealAfterSubmit, target, snapshots...)
	first, second := items[0], items[1]

	// (a) 无关追问：不污染独立性。
	unrelated, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		ActivityID: activity.ID, ItemID: first.ID, Unrelated: true,
		Question: "另一个完全无关的问题",
	})
	if err != nil || unrelated.TaintedIndependence {
		t.Fatalf("unrelated follow-up tainted: %+v err=%v", unrelated, err)
	}

	// (b) 取消求助：不污染。
	cancelled, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		ActivityID: activity.ID, ItemID: first.ID, RelevantToItem: boolPointer(true),
		CancelHelpRequest: true, Question: "我要的是答案",
	})
	if err != nil || cancelled.TaintedIndependence || !cancelled.Cancelled {
		t.Fatalf("cancel help tainted: %+v err=%v", cancelled, err)
	}

	// (c) 展示前失败：不污染。
	failed, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		ActivityID: activity.ID, ItemID: first.ID, RelevantToItem: boolPointer(true),
		HelpFailedBeforeDisplay: true, Question: "我要的是答案",
	})
	if err != nil || failed.TaintedIndependence || !failed.HelpFailedBeforeDisplay {
		t.Fatalf("pre-display failure tainted: %+v err=%v", failed, err)
	}

	// (d) 记到交卷后问：不污染；追问备注可恢复。
	deferred, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		ActivityID: activity.ID, ItemID: first.ID, RelevantToItem: boolPointer(true),
		DeferAfterSubmit: true, Question: "交卷后想问：为什么不是丙？",
	})
	if err != nil || deferred.TaintedIndependence || !deferred.Deferred {
		t.Fatalf("defer tainted: %+v err=%v", deferred, err)
	}
	resumed, err := f.tutor.ResumeActivity(activity.ID)
	if err != nil || !strings.Contains(resumed.FollowupNote, "为什么不是丙") {
		t.Fatalf("deferred follow-up not persisted: %+v err=%v", resumed, err)
	}
	reloaded, _ := f.store.GetActivity(activity.ID)
	if len(reloaded.HelpAffectedItemIDs) != 0 {
		t.Fatalf("non-displayed events tainted activity: %v", reloaded.HelpAffectedItemIDs)
	}

	// (e) warn_before_help 必须先确认；确认后只污染绑定的这一题。
	needsConfirm, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		ActivityID: activity.ID, ItemID: first.ID, RelevantToItem: boolPointer(true),
		Question: "我要的是答案，直接告诉我",
	})
	if err != nil || !needsConfirm.NeedsHelpConfirmation || needsConfirm.TaintedIndependence {
		t.Fatalf("warn policy did not ask for confirmation: %+v err=%v", needsConfirm, err)
	}
	authorized, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		ActivityID: activity.ID, ItemID: first.ID, RelevantToItem: boolPointer(true),
		HelpAuthorized: true, HelpLevel: 3, Question: "我要的是答案，直接告诉我",
	})
	if err != nil || !authorized.TaintedIndependence {
		t.Fatalf("authorized help not displayed: %+v err=%v", authorized, err)
	}
	taintedFirst, countFirst, err := f.store.HasTaintingHelp(activity.ID, first.ID)
	if err != nil || !taintedFirst || countFirst != 1 {
		t.Fatalf("displayed help not attributed to bound item: tainted=%v count=%d err=%v", taintedFirst, countFirst, err)
	}
	taintedSecond, countSecond, err := f.store.HasTaintingHelp(activity.ID, second.ID)
	if err != nil || taintedSecond || countSecond != 0 {
		t.Fatalf("displayed help spilled to sibling item: tainted=%v count=%d err=%v", taintedSecond, countSecond, err)
	}
	helpResumed, err := f.tutor.ResumeActivity(activity.ID)
	if err != nil || !helpResumed.HasDisplayedHelp {
		t.Fatalf("resume lost displayed help state: %+v err=%v", helpResumed, err)
	}
	secondEvents, _ := f.store.ListHelpEvents(memory.HelpEventFilter{ItemID: second.ID, Stage: memory.HelpDisplayed})
	if len(secondEvents) != 0 {
		t.Fatalf("help spilled to sibling item: %+v", secondEvents)
	}

	// (f) no_help_during_exam 明确拒绝。
	noHelpActivity, noHelpItems := ptInsertFrozenItems(t, f, memory.ActivityMockExam, memory.HelpNoHelpDuringExam, memory.RevealAfterSubmit, target, snapshots[0])
	refused, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		ActivityID: noHelpActivity.ID, ItemID: noHelpItems[0].ID, RelevantToItem: boolPointer(true),
		HelpAuthorized: true, Question: "我要的是答案",
	})
	if err != nil || !refused.Refused || refused.TaintedIndependence || refused.Reply == "" {
		t.Fatalf("no_help policy did not refuse: %+v err=%v", refused, err)
	}
	refusedActivity, _ := f.store.GetActivity(noHelpActivity.ID)
	if len(refusedActivity.HelpAffectedItemIDs) != 0 {
		t.Fatalf("refused help tainted independence: %v", refusedActivity.HelpAffectedItemIDs)
	}
}

func TestPrivateTutorB6PartialStreamHelpOnlyTaintsBoundItem(t *testing.T) {
	provider := &ptProvider{}
	provider.stream = func(req llm.Request, onChunk llm.StreamCallback) (llm.Response, error) {
		text := ptText(req)
		if strings.Contains(text, "追问") {
			for _, delta := range []string{"关键提示前半句", "已经够解题了"} {
				if onChunk != nil {
					if err := onChunk(llm.StreamChunk{Delta: delta}); err != nil {
						return llm.Response{Content: delta}, err
					}
				}
			}
			return llm.Response{Content: "关键提示前半句已经够解题了"}, errors.New("流式连接中断")
		}
		return llm.Response{Content: "已回应"}, nil
	}
	f := newPTFixture(t, "公开材料", provider, nil)
	target := f.addTarget("流式求助目标", "验证流式断线时的部分帮助归属。", "第1章", nil)
	snapshots := []FrozenItemSnapshot{
		ptSnapshot("第一题。", FrozenCheckItem{Seq: 1, Ask: "结论", Expected: "甲", Weight: 1, MustHit: true}),
		ptSnapshot("第二题。", FrozenCheckItem{Seq: 1, Ask: "结论", Expected: "乙", Weight: 1, MustHit: true}),
	}
	activity, items := ptInsertFrozenItems(t, f, memory.ActivitySingleDiagnostic, memory.HelpAllow, memory.RevealAfterSubmit, target, snapshots...)
	result, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		ActivityID: activity.ID, ItemID: items[0].ID, RelevantToItem: boolPointer(true),
		Question: "我要的是答案",
		OnChunk:  func(chunk llm.StreamChunk) error { return nil },
	})
	if err == nil {
		t.Fatal("partial stream failure should return interruption error")
	}
	if !result.PartialHelpDisplayed || !result.TaintedIndependence || !strings.Contains(result.Reply, "关键提示前半句") {
		t.Fatalf("partial displayed help not surfaced: %+v", result)
	}
	taintedFirst, countFirst, err := f.store.HasTaintingHelp(activity.ID, items[0].ID)
	if err != nil || !taintedFirst || countFirst != 1 {
		t.Fatalf("partial help not attributed to bound item: tainted=%v count=%d err=%v", taintedFirst, countFirst, err)
	}
	taintedSecond, countSecond, err := f.store.HasTaintingHelp(activity.ID, items[1].ID)
	if err != nil || taintedSecond || countSecond != 0 {
		t.Fatalf("partial help spilled to sibling item: tainted=%v count=%d err=%v", taintedSecond, countSecond, err)
	}
	partialResumed, err := f.tutor.ResumeActivity(activity.ID)
	if err != nil || !partialResumed.HasDisplayedHelp {
		t.Fatalf("resume lost partial help state: %+v err=%v", partialResumed, err)
	}
	secondEvents, _ := f.store.ListHelpEvents(memory.HelpEventFilter{ItemID: items[1].ID})
	if len(secondEvents) != 0 {
		t.Fatalf("partial help leaked to sibling item: %+v", secondEvents)
	}
}

type ptSearcher struct {
	results []grounding.SearchResult
}

func (s ptSearcher) Name() string { return "pt-searcher" }

func (s ptSearcher) Search(_ context.Context, _ string, _ int) ([]grounding.SearchResult, error) {
	return append([]grounding.SearchResult(nil), s.results...), nil
}

func TestPrivateTutorB7GroundingTableBindingAndReopen(t *testing.T) {
	body := `<!doctype html><html><head><title>规格表</title></head><body>
<h1>对象规格</h1>
<table>
<thead><tr><th>字段</th><th>值</th></tr></thead>
<tbody>
<tr><td>Rows</td><td>47</td></tr>
<tr><td>Columns</td><td>209</td></tr>
</tbody>
</table>
</body></html>`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	emptyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head></head><body></body></html>`))
	}))
	defer emptyServer.Close()

	dbPath := filepath.Join(t.TempDir(), "pedagogy-grounding.db")
	store, err := memory.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	source, err := store.SaveSource(memory.Source{Title: "规格讲义", SourceType: "text", Subject: "测试学科"})
	if err != nil {
		t.Fatal(err)
	}
	chunk := memory.Chunk{ID: "b7-chunk", SourceID: source.ID, Seq: 1, Heading: "规格", Content: "规格表记录行数与列数。"}
	if err := store.SaveChunks(source.ID, []memory.Chunk{chunk}); err != nil {
		t.Fatal(err)
	}
	kp, err := store.SaveKnowledgePoint(memory.KnowledgePoint{
		SourceID: source.ID, ChunkID: chunk.ID, Subject: source.Subject,
		Title: "规格目标", Summary: "规格表", SourceLocator: "第1页", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := store.CreateSession(memory.Session{
		Subject: source.Subject, SourceID: source.ID, TargetKPID: kp.ID,
		Title: "核实会话", Mode: memory.SessionStudy,
	})
	if err != nil {
		t.Fatal(err)
	}
	target, err := store.SaveLearningTarget(memory.LearningTarget{
		KPID: kp.ID, SourceID: source.ID, ChunkID: chunk.ID, Subject: source.Subject,
		Chapter: "第1章", Title: "核实目标", ActionGoal: "核对结构化表格绑定。",
		Conditions: []string{"只按公开表头绑定"}, ExpansionState: memory.ExpansionExpanded,
		OriginTag: memory.OriginTagExtracted,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	provider := &ptProvider{chat: func(req llm.Request) (string, error) {
		return "已结合联网正文回答：表格行数为 47。", nil
	}}
	grounder := grounding.NewGrounder(grounding.Config{
		Enabled: true, Provider: "test", MaxResults: 3, Timeout: 2 * time.Second,
	}, ptSearcher{results: []grounding.SearchResult{{
		Title: "规格表", URL: server.URL + "/spec", Snippet: "Rows 47 Columns 209",
	}}})
	tutor, err := NewTutor(TutorConfig{
		Provider: provider, Store: store, NotesDir: t.TempDir(), PassThreshold: 0.8,
		Grounder: grounder, PageFetcher: &grounding.HTTPPageFetcher{AllowPrivateHosts: true},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	activity, err := store.CreateActivity(memory.Activity{
		SessionID: session.ID, SourceID: source.ID, Subject: source.Subject,
		Kind: memory.ActivitySingleDiagnostic, Mode: memory.ModeExplain, Title: "联网核实",
		RevealPolicy: memory.RevealAfterSubmit, HelpPolicy: memory.HelpAllow,
		Lifecycle: memory.LifecyclePlanning,
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := ptSnapshot("规格表有多少行？", FrozenCheckItem{
		Seq: 1, Ask: "行数", Expected: "47", Weight: 1, MustHit: true, TargetID: target.ID,
	})
	item, err := store.SaveActivityItem(memory.ActivityItem{
		ActivityID: activity.ID, Seq: 1, KPID: kp.ID, TargetID: target.ID,
		TargetSemanticVersion: target.SemanticVersion, ItemOrigin: memory.OriginAINew,
		FrozenSnapshotJSON: compactJSON(snapshot), DiscriminativeIntentJSON: "{}",
		RevealState: memory.ItemHidden, ItemStatus: memory.ItemPending, MaxScore: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FreezeActivity(activity.ID); err != nil {
		t.Fatal(err)
	}

	claims := []guardrail.DeclaredField{
		{Object: "规格表", Field: "Rows", Value: "47"},
		{Object: "规格表", Field: "Columns", Value: "209"},
	}
	result, err := tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		ItemID: item.ID, ActivityID: activity.ID, Question: "这个规格表有多少行、多少列？",
		EnableWebSearch: true, SearchQuery: "规格表 行数 列数", DeclaredClaims: claims,
	})
	if err != nil {
		t.Fatalf("FollowUpAsk with grounding: %v", err)
	}
	if result.VerificationLevel != memory.VerifyBodyVerified {
		t.Fatalf("expected body_verified, got %s", result.VerificationLevel)
	}
	if result.GroundingRecord == nil {
		t.Fatal("grounding record missing from result")
	}
	record := result.GroundingRecord
	if record.SessionID != session.ID || record.ActivityID != activity.ID || record.ItemID != item.ID {
		t.Fatalf("grounding attribution wrong: %+v", record)
	}
	if record.VerificationLevel != memory.VerifyBodyVerified {
		t.Fatalf("persisted level wrong: %s", record.VerificationLevel)
	}
	var outcome grounding.VerifiedOutcome
	if err := json.Unmarshal([]byte(record.EvidenceJSON), &outcome); err != nil {
		t.Fatalf("evidence not JSON: %v", err)
	}
	if outcome.Level != grounding.LevelBodyVerified || len(outcome.TableBindings) < 2 {
		t.Fatalf("table bindings missing: %+v", outcome)
	}
	bound := map[string]string{}
	for _, binding := range outcome.TableBindings {
		bound[binding.Field] = binding.Value
	}
	if bound["Rows"] != "47" || bound["Columns"] != "209" {
		t.Fatalf("row/column values misbound: %+v", bound)
	}
	calls := provider.Calls()
	if len(calls) == 0 || !strings.Contains(ptText(calls[len(calls)-1]), "body_verified") ||
		!strings.Contains(ptText(calls[len(calls)-1]), "Rows = 47") {
		t.Fatalf("verified outcome not injected into follow-up prompt: %+v", calls)
	}

	// 关闭并重开数据库，核实记录保持一致。
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := memory.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	records, err := reopened.ListGroundingRecords(memory.GroundingFilter{
		SessionID: session.ID, ActivityID: activity.ID, ItemID: item.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].VerificationLevel != memory.VerifyBodyVerified ||
		records[0].Conclusion != record.Conclusion {
		t.Fatalf("reopened grounding records differ: %+v", records)
	}

	// 无正文响应绝不标 body_verified。
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	store2, err := memory.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store2.Close()
	emptyGrounder := grounding.NewGrounder(grounding.Config{
		Enabled: true, Provider: "test", MaxResults: 3, Timeout: 2 * time.Second,
	}, ptSearcher{results: []grounding.SearchResult{{
		Title: "空正文页面", URL: emptyServer.URL + "/empty",
	}}})
	tutor2, err := NewTutor(TutorConfig{
		Provider: provider, Store: store2, NotesDir: t.TempDir(), PassThreshold: 0.8,
		Grounder: emptyGrounder, PageFetcher: &grounding.HTTPPageFetcher{AllowPrivateHosts: true},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	emptyResult, err := tutor2.FollowUpAsk(context.Background(), FollowUpAskRequest{
		ItemID: item.ID, ActivityID: activity.ID, Question: "这个空页面有多少行？",
		EnableWebSearch: true, SearchQuery: "空页面 行数",
	})
	if err != nil {
		t.Fatalf("empty body follow-up: %v", err)
	}
	if emptyResult.VerificationLevel == memory.VerifyBodyVerified {
		t.Fatal("no-body response was marked body_verified")
	}
	emptyRecords, err := store2.ListGroundingRecords(memory.GroundingFilter{
		ActivityID: activity.ID, Query: "这个空页面有多少行？",
	})
	if err != nil || len(emptyRecords) != 1 {
		t.Fatalf("empty grounding record missing: %v records=%+v", err, emptyRecords)
	}
	if emptyRecords[0].VerificationLevel == memory.VerifyBodyVerified ||
		emptyRecords[0].VerificationLevel != memory.VerifySourceFound {
		t.Fatalf("no-body grounding level wrong: %s", emptyRecords[0].VerificationLevel)
	}
}

type ptTargetExpander struct {
	calls int
	fn    func(ctx context.Context, sourceID, chapter string) ([]memory.LearningTarget, error)
}

func (e *ptTargetExpander) ExpandChapterTargets(ctx context.Context, sourceID, chapter string) ([]memory.LearningTarget, error) {
	e.calls++
	if e.fn != nil {
		return e.fn(ctx, sourceID, chapter)
	}
	return nil, nil
}

func TestPrivateTutorB8RetestBindingEntryConsistency(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		text := ptText(req)
		switch {
		case strings.Contains(text, "独立解题者"):
			return ptJSON(map[string]any{
				"independent_answer": "正确结论", "ambiguous": false,
				"missing_conditions": []string{}, "alternative_methods": []string{},
			}), nil
		case strings.Contains(text, "冻结评分语义裁判"):
			answer := ptLastUserText(req)
			if strings.Contains(answer, "独立正确") {
				return ptGradingVerdict([]map[string]any{
					ptVerdictItem(1, "replace", "hit", true, 1, false, answer),
				}, false, nil), nil
			}
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", "miss", false, 0, false, answer),
			}, false, nil), nil
		case strings.Contains(text, "discriminative_intent") || strings.Contains(text, "diagnostic_probe_question"):
			return ptGeneratedJSON("独立复测题：按公开条件给出唯一结论。", "正确结论", "正确结论", "错误结论", "discrimination"), nil
		default:
			return "已回应。", nil
		}
	}
	f := newPTFixture(t, "公开规则：只按给定条件推出唯一结论。", provider, nil)
	target := f.addTarget("复测目标A", "在无帮助新题中独立得到结论。", "第1章", nil)
	otherTarget := f.addTarget("复测目标B", "保持另一个目标不受误关。", "第1章", nil)
	recordWeakness := func(targetID, token string) memory.Weakness {
		t.Helper()
		weakness, err := f.store.RecordWeakness(memory.Weakness{
			KPID: f.kp.ID, SessionID: f.session.ID, SourceID: f.source.ID, Subject: f.source.Subject,
			Title: "待验证盲区", Reason: "same_score_unknown_cause", Status: memory.WeaknessActive,
			TargetID: targetID, TargetSemanticVersion: firstPositiveInt(target.SemanticVersion, 1),
			NextVerifyGoal: "在无帮助新题中独立完成", RetestBindingToken: token,
		})
		if err != nil {
			t.Fatal(err)
		}
		return weakness
	}
	weaknessA := recordWeakness(target.ID, "bind-a")
	weaknessB := recordWeakness(target.ID, "bind-b")
	weaknessOther := recordWeakness(otherTarget.ID, "bind-other")
	activityCount := func() int {
		activities, err := f.store.ListActivities(memory.ActivityFilter{SessionID: f.session.ID})
		if err != nil {
			t.Fatal(err)
		}
		return len(activities)
	}
	baselineActivities := activityCount()

	// 缺少绑定、令牌不符或版本过期时必须在创建会话/活动前拒绝。
	if _, err := f.tutor.StartTargetRetest(context.Background(), StartTargetRetestRequest{
		SessionID: f.session.ID, RetestBindingToken: weaknessA.RetestBindingToken,
		TargetSemanticVersion: weaknessA.TargetSemanticVersion,
	}); err == nil {
		t.Fatal("retest without weakness_id was accepted")
	}
	if _, err := f.tutor.StartTargetRetest(context.Background(), StartTargetRetestRequest{
		SessionID: f.session.ID, WeaknessID: weaknessA.ID,
		TargetSemanticVersion: weaknessA.TargetSemanticVersion,
	}); err == nil {
		t.Fatal("retest without binding token was accepted")
	}
	if _, err := f.tutor.StartTargetRetest(context.Background(), StartTargetRetestRequest{
		SessionID: f.session.ID, WeaknessID: weaknessA.ID,
		RetestBindingToken: weaknessA.RetestBindingToken,
	}); err == nil {
		t.Fatal("retest without semantic version was accepted")
	}
	if _, err := f.tutor.StartTargetRetest(context.Background(), StartTargetRetestRequest{
		SessionID: f.session.ID, WeaknessID: weaknessA.ID,
		RetestBindingToken: "wrong-token", TargetSemanticVersion: weaknessA.TargetSemanticVersion,
	}); !errors.Is(err, memory.ErrWeaknessClosurePrecondition) {
		t.Fatalf("mismatched token should fail closure precondition: %v", err)
	}
	if _, err := f.tutor.StartTargetRetest(context.Background(), StartTargetRetestRequest{
		SessionID: f.session.ID, WeaknessID: weaknessA.ID,
		RetestBindingToken: weaknessA.RetestBindingToken, TargetSemanticVersion: weaknessA.TargetSemanticVersion + 1,
	}); !errors.Is(err, memory.ErrWeaknessClosurePrecondition) {
		t.Fatalf("stale semantic version should fail closure precondition: %v", err)
	}
	if _, err := f.tutor.StartSingleActivity(context.Background(), StartSingleActivityRequest{
		SessionID: f.session.ID, Kind: memory.ActivityRetest,
		RetestWeaknessID: weaknessA.ID, TargetSemanticVersion: weaknessA.TargetSemanticVersion,
	}); err == nil {
		t.Fatal("StartSingleActivity retest bypassed missing binding token")
	}
	if got := activityCount(); got != baselineActivities {
		t.Fatalf("invalid retest attempts left %d orphan activities", got-baselineActivities)
	}

	// 工作台直连入口与 StartSingleActivity(ActivityRetest) 使用同一严格绑定。
	directView, err := f.tutor.StartTargetRetest(context.Background(), StartTargetRetestRequest{
		SessionID: f.session.ID, WeaknessID: weaknessA.ID,
		RetestBindingToken:    weaknessA.RetestBindingToken,
		TargetSemanticVersion: weaknessA.TargetSemanticVersion,
	})
	if err != nil {
		t.Fatalf("direct retest: %v", err)
	}
	singleView, err := f.tutor.StartSingleActivity(context.Background(), StartSingleActivityRequest{
		SessionID: f.session.ID, Kind: memory.ActivityRetest,
		TargetID: otherTarget.ID, RetestWeaknessID: weaknessA.ID,
		RetestBindingToken:    weaknessA.RetestBindingToken,
		TargetSemanticVersion: weaknessA.TargetSemanticVersion,
	})
	if err != nil {
		t.Fatalf("StartSingleActivity retest: %v", err)
	}
	for _, view := range []ActivitySessionView{directView, singleView} {
		if view.CurrentItem == nil || view.CurrentItem.TargetID != target.ID ||
			view.CurrentItem.RetestWeaknessID != weaknessA.ID ||
			view.CurrentItem.RetestBindingToken != weaknessA.RetestBindingToken ||
			view.CurrentItem.TargetSemanticVersion != weaknessA.TargetSemanticVersion {
			t.Fatalf("retest binding not preserved: %+v", view.CurrentItem)
		}
	}
	if directView.RetestBindingToken != singleView.RetestBindingToken ||
		directView.TargetSemanticVersion != singleView.TargetSemanticVersion {
		t.Fatalf("two retest entry points disagree: direct=%+v single=%+v", directView, singleView)
	}

	submitted, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: singleView.ActivityID, ItemID: singleView.CurrentItem.ID,
		RawAnswer: "独立正确作答", OpKey: "b8-single", Kind: memory.AttemptInitial,
	})
	if err != nil {
		t.Fatalf("submit bound retest: %v", err)
	}
	if !submitted.Passed || !submitted.WeaknessClosed || submitted.ClosedWeaknessID != weaknessA.ID {
		t.Fatalf("bound independent retest did not close exactly its weakness: %+v", submitted)
	}
	statusA, _ := f.store.GetWeakness(weaknessA.ID)
	statusB, _ := f.store.GetWeakness(weaknessB.ID)
	statusOther, _ := f.store.GetWeakness(weaknessOther.ID)
	if statusA.Status != memory.WeaknessResolved || statusB.Status != memory.WeaknessActive ||
		statusOther.Status != memory.WeaknessActive {
		t.Fatalf("closure affected wrong weaknesses: A=%s B=%s other=%s", statusA.Status, statusB.Status, statusOther.Status)
	}
	replayed, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: singleView.ActivityID, ItemID: singleView.CurrentItem.ID,
		RawAnswer: "独立正确作答", OpKey: "b8-single", Kind: memory.AttemptInitial,
	})
	if err != nil || !replayed.Replayed || !replayed.WeaknessClosed || replayed.ClosedWeaknessID != weaknessA.ID {
		t.Fatalf("duplicate retest submission was not idempotent: %+v err=%v", replayed, err)
	}
	singleAttempts, _ := f.store.ListAttemptsByItem(singleView.CurrentItem.ID)
	if len(singleAttempts) != 1 {
		t.Fatalf("duplicate retest created %d attempts", len(singleAttempts))
	}

	// 同一目标的第二个盲区独立绑定，不能被前一次复测顺带关闭。
	secondView, err := f.tutor.StartTargetRetest(context.Background(), StartTargetRetestRequest{
		SessionID: f.session.ID, WeaknessID: weaknessB.ID,
		RetestBindingToken:    weaknessB.RetestBindingToken,
		TargetSemanticVersion: weaknessB.TargetSemanticVersion,
	})
	if err != nil {
		t.Fatalf("second weakness retest: %v", err)
	}
	secondSubmit, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: secondView.ActivityID, ItemID: secondView.CurrentItem.ID,
		RawAnswer: "独立正确作答", OpKey: "b8-second", Kind: memory.AttemptInitial,
	})
	if err != nil || !secondSubmit.WeaknessClosed || secondSubmit.ClosedWeaknessID != weaknessB.ID {
		t.Fatalf("second bound weakness did not close independently: %+v err=%v", secondSubmit, err)
	}
	statusOther, _ = f.store.GetWeakness(weaknessOther.ID)
	if statusOther.Status != memory.WeaknessActive {
		t.Fatalf("different target weakness changed state: %s", statusOther.Status)
	}

	// 目标语义版本变化后旧绑定不能复测，也不得遗留无用会话/活动。
	t.Run("target semantic version change expires old binding", func(t *testing.T) {
		fresh := newPTFixture(t, "公开规则：语义版本变化后旧绑定过期。", provider, nil)
		target := fresh.addTarget("会变化的目标", "初始目标含义。", "第1章", nil)
		weakness, err := fresh.store.RecordWeakness(memory.Weakness{
			KPID: fresh.kp.ID, SessionID: fresh.session.ID, SourceID: fresh.source.ID, Subject: fresh.source.Subject,
			Title: "旧版绑定", Reason: "semantic_version_test", Status: memory.WeaknessActive,
			TargetID: target.ID, TargetSemanticVersion: firstPositiveInt(target.SemanticVersion, 1),
			NextVerifyGoal: target.ActionGoal, RetestBindingToken: "old-token",
		})
		if err != nil {
			t.Fatal(err)
		}
		updated := target
		updated.ActionGoal = "目标含义已实质更新，旧题不再等价。"
		updated, err = fresh.store.UpdateLearningTargetContent(updated)
		if err != nil {
			t.Fatal(err)
		}
		if updated.SemanticVersion <= target.SemanticVersion {
			t.Fatalf("semantic version did not bump: old=%d new=%d", target.SemanticVersion, updated.SemanticVersion)
		}
		before, _ := fresh.store.ListActivities(memory.ActivityFilter{SessionID: fresh.session.ID})
		if _, err := fresh.tutor.StartTargetRetest(context.Background(), StartTargetRetestRequest{
			SessionID: fresh.session.ID, WeaknessID: weakness.ID,
			RetestBindingToken:    weakness.RetestBindingToken,
			TargetSemanticVersion: weakness.TargetSemanticVersion,
		}); !errors.Is(err, memory.ErrWeaknessClosurePrecondition) {
			t.Fatalf("old semantic binding should expire: %v", err)
		}
		after, _ := fresh.store.ListActivities(memory.ActivityFilter{SessionID: fresh.session.ID})
		if len(after) != len(before) {
			t.Fatalf("expired binding created an orphan activity: before=%d after=%d", len(before), len(after))
		}
	})
}

func TestPrivateTutorB9CoverageAndExamFairness(t *testing.T) {
	type targetSpec struct {
		title    string
		question string
		expected string
	}
	specs := []targetSpec{
		{"目标一", "依据第一组公开条件，计算后得到的唯一结论是什么？", "结论值甲"},
		{"目标二", "在第二组设定下逐项核对，最终应给出的标签是哪一个？", "结论值乙"},
		{"目标三", "应用公开规则处理第三组数据，请写出最后的判定结果。", "结论值丙"},
		{"目标四", "对照第四组条件完成推理，请说明得到的唯一输出。", "结论值丁"},
		{"目标五", "按照既定规则检查第五组样例，最后的正确标签是什么？", "结论值戊"},
		{"目标六", "针对第六组公开数据完成计算，请写出最终结论。", "结论值己"},
		{"目标七", "依据材料给出的规则分析第七组情形，输出唯一判定。", "结论值庚"},
		{"目标八", "结合第八组条件逐步核验，请给出最终结果标签。", "结论值辛"},
	}
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		text := ptText(req)
		switch {
		case strings.Contains(text, "独立解题者"):
			for _, spec := range specs {
				if strings.Contains(text, spec.question) {
					return ptJSON(map[string]any{
						"independent_answer": spec.expected, "ambiguous": false,
						"missing_conditions": []string{}, "alternative_methods": []string{},
					}), nil
				}
			}
			return ptJSON(map[string]any{
				"independent_answer": "未知", "ambiguous": false,
				"missing_conditions": []string{}, "alternative_methods": []string{},
			}), nil
		case strings.Contains(text, "冻结评分语义裁判"):
			answer := ptLastUserText(req)
			if strings.Contains(answer, "答对") {
				return ptGradingVerdict([]map[string]any{
					ptVerdictItem(1, "replace", "hit", true, 1, false, answer),
				}, false, nil), nil
			}
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", "miss", false, 0, false, answer),
			}, false, map[string]any{
				"description": "", "student_quote": answer, "unknown": true,
			}), nil
		default:
			for _, spec := range specs {
				if !strings.Contains(text, spec.title) {
					continue
				}
				if strings.Contains(text, "已记录的错因假设") {
					return ptGeneratedJSON("跟进变题："+spec.question, spec.expected, spec.expected, "干扰结论", "discrimination"), nil
				}
				return ptGeneratedJSON(spec.question, spec.expected, spec.expected, "干扰结论", "transfer"), nil
			}
			return ptGeneratedJSON("备用独立题：请给出结果。", "备用结论", "备用结论", "干扰结论", "transfer"), nil
		}
	}

	t.Run("planned answered gradable skipped unanswered and unreliable are separate", func(t *testing.T) {
		f := newPTFixture(t, "公开材料：按给定条件核验结论。", provider, nil)
		targets := make([]memory.LearningTarget, 0, len(specs))
		targetIDs := make([]string, 0, len(specs)+1)
		for index, spec := range specs {
			target := f.addTarget(spec.title, "完成 "+spec.title, fmt.Sprintf("第%d章", index+1), nil)
			targets = append(targets, target)
			targetIDs = append(targetIDs, target.ID)
		}
		unreliable := f.addTarget("OCR缺口目标", "此目标资料未解析完整。", "第9章", nil)
		unreliable.ExpansionState = memory.ExpansionUnreliable
		unreliable.GapNote = "OCR 未解析"
		if _, err := f.store.UpdateLearningTargetMeta(unreliable); err != nil {
			t.Fatal(err)
		}
		targetIDs = append(targetIDs, unreliable.ID)

		plan, planActivity, err := f.tutor.PlanExam(context.Background(), ExamPlanRequest{
			SessionID: f.session.ID, TargetIDs: targetIDs,
			Kind: memory.ActivityComprehensiveExam, TimeLimitSec: 600,
		})
		if err != nil {
			t.Fatalf("PlanExam: %v", err)
		}
		if plan.QuestionCount != 5 || len(plan.CoveredTargetIDs) != 5 || len(plan.UncoveredTargetIDs) != 3 {
			t.Fatalf("unexpected coverage plan: q=%d covered=%d uncovered=%d", plan.QuestionCount, len(plan.CoveredTargetIDs), len(plan.UncoveredTargetIDs))
		}
		if len(plan.TargetIDs) != 8 {
			t.Fatalf("scope should keep 8 reliable targets, got %d", len(plan.TargetIDs))
		}
		if len(plan.UnreliableSegments) != 1 || !strings.Contains(plan.UnreliableSegments[0], "OCR 未解析") {
			t.Fatalf("unreliable segment missing: %+v", plan.UnreliableSegments)
		}
		if len(plan.MaterialGaps) == 0 || !strings.Contains(strings.Join(plan.MaterialGaps, "|"), "不可靠片段") {
			t.Fatalf("material gaps missing unreliable summary: %+v", plan.MaterialGaps)
		}
		if plan.EmptyHistoryFallback == "" || plan.TotalScore != 5 || plan.RevealPolicy != memory.RevealAfterSubmit {
			t.Fatalf("plan summary incomplete: %+v", plan)
		}

		_, items, err := f.tutor.ConfirmAndFreezeExam(context.Background(), planActivity.ID, ExamAdjustments{})
		if err != nil {
			t.Fatalf("ConfirmAndFreezeExam: %v", err)
		}
		if len(items) != 5 {
			t.Fatalf("expected 5 frozen items, got %d", len(items))
		}
		itemByTarget := map[string]memory.ActivityItem{}
		for _, item := range items {
			itemByTarget[item.TargetID] = item
		}
		answers := map[string]string{}
		skippedItemID := ""
		unansweredItemID := ""
		failedItemIDs := map[string]bool{}
		for index, targetID := range plan.CoveredTargetIDs {
			item, ok := itemByTarget[targetID]
			if !ok {
				t.Fatalf("planned target %s has no frozen item", targetID)
			}
			switch index {
			case 0:
				answers[item.ID] = "答对-第一题"
			case 1:
				answers[item.ID] = "答错-第二题"
				failedItemIDs[item.ID] = true
			case 2:
				answers[item.ID] = "答错-第三题"
				failedItemIDs[item.ID] = true
			case 3:
				skippedItemID = item.ID
				if err := f.tutor.FlagItem(item.ID, false, "", true); err != nil {
					t.Fatalf("skip item: %v", err)
				}
			case 4:
				unansweredItemID = item.ID
			}
		}
		debrief, err := f.tutor.SubmitExam(context.Background(), SubmitExamRequest{
			ActivityID: planActivity.ID, OpKey: "b9-exam-submit", Answers: answers,
		})
		if err != nil {
			t.Fatalf("SubmitExam: %v", err)
		}
		if debrief.Activity.Lifecycle != memory.LifecycleGraded || !debrief.FullyGraded || debrief.PendingRetry {
			t.Fatalf("exam should be fully graded: lifecycle=%s fully=%v pending=%v", debrief.Activity.Lifecycle, debrief.FullyGraded, debrief.PendingRetry)
		}
		if debrief.Coverage.PlannedCount != 5 || debrief.Coverage.AnsweredCount != 3 ||
			debrief.Coverage.GradableCount != 3 || debrief.Coverage.SkippedCount != 1 ||
			debrief.Coverage.UnansweredCount != 1 || debrief.Coverage.UntestedCount != 5 ||
			debrief.Coverage.UnreliableCount != 1 {
			t.Fatalf("coverage counts wrong: %+v", debrief.Coverage)
		}
		if len(debrief.Coverage.PlannedTargetIDs) != 5 || len(debrief.Coverage.AnsweredTargetIDs) != 3 ||
			len(debrief.Coverage.GradableTargetIDs) != 3 || len(debrief.Coverage.UntestedTargetIDs) != 5 {
			t.Fatalf("coverage target lists wrong: %+v", debrief.Coverage)
		}
		if debrief.ScoreEarned != 1 || debrief.ScoreTotal != 5 || !strings.Contains(debrief.DenominatorExplanation, "跳过题仍计 0 分") {
			t.Fatalf("exam denominator or score wrong: earned=%v total=%v explanation=%s", debrief.ScoreEarned, debrief.ScoreTotal, debrief.DenominatorExplanation)
		}
		if debrief.TopBottleneckItemID == "" || !failedItemIDs[debrief.TopBottleneckItemID] ||
			debrief.PrimaryNextActionType != "targeted_variant" {
			t.Fatalf("bottleneck did not target failed gradable item: %+v", debrief)
		}
		if !debrief.IndependentExam || debrief.Helped || len(debrief.HelpAffectedItemIDs) != 0 {
			t.Fatalf("independent exam help summary wrong: %+v", debrief)
		}
		if skippedHypotheses, _ := f.store.ListErrorHypotheses(memory.HypothesisFilter{ItemID: skippedItemID}); len(skippedHypotheses) != 0 {
			t.Fatalf("skipped item fabricated hypothesis: %+v", skippedHypotheses)
		}
		if unansweredHypotheses, _ := f.store.ListErrorHypotheses(memory.HypothesisFilter{ItemID: unansweredItemID}); len(unansweredHypotheses) != 0 {
			t.Fatalf("unanswered item fabricated hypothesis: %+v", unansweredHypotheses)
		}

		// 空白卷与解析版只读导出，不泄露答案、不改成绩。
		attemptsBefore, _ := f.store.ListAttemptsByActivity(planActivity.ID)
		activityBefore, _ := f.store.GetActivity(planActivity.ID)
		blank, err := f.tutor.ExportExamMarkdown(planActivity.ID, false)
		if err != nil {
			t.Fatalf("blank export: %v", err)
		}
		for _, item := range items {
			var snapshot FrozenItemSnapshot
			if err := json.Unmarshal([]byte(item.FrozenSnapshotJSON), &snapshot); err != nil {
				t.Fatalf("parse frozen snapshot for item %s: %v", item.ID, err)
			}
			if strings.TrimSpace(snapshot.Question) == "" {
				t.Fatalf("frozen item %s missing public question content", item.ID)
			}
			if !strings.Contains(blank, snapshot.Question) {
				t.Fatalf("blank export missing public question content for item %s: %s", item.ID, blank)
			}
		}
		for _, spec := range specs {
			if strings.Contains(blank, spec.expected) {
				t.Fatalf("blank export leaked answer %q", spec.expected)
			}
		}
		full, err := f.tutor.ExportExamMarkdown(planActivity.ID, true)
		if err != nil {
			t.Fatalf("full export: %v", err)
		}
		if !strings.Contains(full, "解析") || !strings.Contains(full, "评分键") {
			t.Fatalf("full export missing explanation sections: %s", full)
		}
		activityAfter, _ := f.store.GetActivity(planActivity.ID)
		attemptsAfter, _ := f.store.ListAttemptsByActivity(planActivity.ID)
		if activityAfter.ScoreEarned != activityBefore.ScoreEarned || activityAfter.Revision != activityBefore.Revision ||
			len(attemptsAfter) != len(attemptsBefore) {
			t.Fatalf("markdown export mutated exam state")
		}

		// 失分变题可追溯，且不改写原卷。
		followUp, err := f.tutor.CreateTargetedFollowUpFromExam(context.Background(), planActivity.ID, ExamFollowUpOptions{MaxItems: 2})
		if err != nil {
			t.Fatalf("CreateTargetedFollowUpFromExam: %v", err)
		}
		if len(followUp.Items) != 2 {
			t.Fatalf("expected 2 traceable follow-up items, got %d", len(followUp.Items))
		}
		for _, item := range followUp.Items {
			if item.ParentItemID == "" || item.ParentAttemptID == "" || !failedItemIDs[item.ParentItemID] {
				t.Fatalf("follow-up item lost failed-item traceability: %+v", item)
			}
		}
		originalAfterFollowUp, _ := f.store.GetActivity(planActivity.ID)
		if originalAfterFollowUp.ScoreEarned != activityBefore.ScoreEarned ||
			originalAfterFollowUp.Revision != activityBefore.Revision {
			t.Fatalf("follow-up mutated original exam: before=%+v after=%+v", activityBefore, originalAfterFollowUp)
		}
	})

	t.Run("empty history and insufficient material", func(t *testing.T) {
		f := newPTFixture(t, "公开材料：没有历史记录时也能组卷。", provider, nil)
		emptyPlan, emptyActivity, err := f.tutor.PlanExam(context.Background(), ExamPlanRequest{
			SessionID: f.session.ID, Subject: f.source.Subject,
		})
		if err != nil {
			t.Fatalf("PlanExam empty targets: %v", err)
		}
		if !emptyPlan.InsufficientMaterial || emptyPlan.QuestionCount != 0 ||
			emptyPlan.EmptyHistoryFallback == "" || len(emptyPlan.ShrinkSuggestions) == 0 ||
			emptyActivity.Lifecycle != memory.LifecyclePlanning {
			t.Fatalf("insufficient material plan wrong: %+v", emptyPlan)
		}
		first := f.addTarget("空历史目标一", "尚无任何作答记录。", "第1章", nil)
		second := f.addTarget("空历史目标二", "尚无任何作答记录。", "第2章", nil)
		plan, _, err := f.tutor.PlanExam(context.Background(), ExamPlanRequest{
			SessionID: f.session.ID, TargetIDs: []string{first.ID, second.ID}, TimeLimitSec: 240,
		})
		if err != nil {
			t.Fatalf("PlanExam without history: %v", err)
		}
		if plan.QuestionCount != 2 || plan.EmptyHistoryFallback == "" ||
			!strings.Contains(plan.SelectionReasons[first.ID], "尚无历史") ||
			!strings.Contains(plan.SelectionReasons[second.ID], "尚无历史") {
			t.Fatalf("empty-history plan wrong: %+v", plan)
		}
	})

	t.Run("coarse chapter lazily expands and preserves chapter", func(t *testing.T) {
		expander := &ptTargetExpander{}
		explainProvider := &ptProvider{}
		explainProvider.chat = func(req llm.Request) (string, error) {
			if strings.Contains(ptText(req), "can_do") {
				return ptJSON(map[string]any{
					"can_do": "能独立完成第七章目标。", "explanation": "按公开条件逐步判断。",
					"example": "另一组不同数据的短例。",
				}), nil
			}
			return "已回应。", nil
		}
		f := newPTFixture(t, "公开材料：第七章包含两个可学目标。", explainProvider, func(cfg *TutorConfig) {
			cfg.TargetExpander = expander
		})
		coarse, err := f.store.SaveLearningTarget(memory.LearningTarget{
			KPID: f.kp.ID, SourceID: f.source.ID, ChunkID: f.chunk.ID, Subject: f.source.Subject,
			Chapter: "第7章", Title: "第七章粗目标", ActionGoal: "待懒展开", ExpansionState: memory.ExpansionCoarse,
			OriginTag: memory.OriginTagExtracted, Conditions: []string{"按公开条件学习"},
		})
		if err != nil {
			t.Fatal(err)
		}
		expander.fn = func(_ context.Context, sourceID, chapter string) ([]memory.LearningTarget, error) {
			return []memory.LearningTarget{
				{
					KPID: f.kp.ID, SourceID: sourceID, ChunkID: f.chunk.ID, Subject: f.source.Subject,
					Title: "展开目标甲", ActionGoal: "完成展开目标甲。", ExpansionState: memory.ExpansionExpanded,
					OriginTag: memory.OriginTagExtracted, Conditions: []string{"按公开条件学习"},
				},
				{
					KPID: f.kp.ID, SourceID: "", ChunkID: f.chunk.ID, Subject: f.source.Subject,
					Title: "展开目标乙", ActionGoal: "完成展开目标乙。", ExpansionState: memory.ExpansionExpanded,
					OriginTag: memory.OriginTagExtracted, Conditions: []string{"按公开条件学习"},
				},
			}, nil
		}
		plan, _, err := f.tutor.PlanExam(context.Background(), ExamPlanRequest{
			SessionID: f.session.ID, Chapters: []string{"第7章"}, TimeLimitSec: 600,
		})
		if err != nil {
			t.Fatalf("PlanExam coarse chapter: %v", err)
		}
		if expander.calls != 1 || plan.QuestionCount != 2 || len(plan.TargetIDs) != 2 ||
			len(plan.UnreliableSegments) != 0 {
			t.Fatalf("coarse expansion plan wrong: calls=%d plan=%+v", expander.calls, plan)
		}
		for _, targetID := range plan.TargetIDs {
			if targetID == coarse.ID {
				t.Fatal("coarse placeholder remained in planned targets")
			}
			expanded, err := f.store.GetLearningTarget(targetID)
			if err != nil {
				t.Fatal(err)
			}
			if expanded.Chapter != "第7章" || expanded.ExpansionState != memory.ExpansionExpanded {
				t.Fatalf("expanded target lost chapter/state: %+v", expanded)
			}
		}
		explained, err := f.tutor.ExplainTarget(context.Background(), ExplainTargetRequest{
			SessionID: f.session.ID, SourceID: f.source.ID, Chapter: "第7章",
		})
		if err != nil {
			t.Fatalf("ExplainTarget after lazy expansion: %v", err)
		}
		if explained.Target.Chapter != "第7章" || expander.calls != 1 {
			t.Fatalf("resolveLearningTarget did not reuse expanded chapter targets: target=%+v calls=%d", explained.Target, expander.calls)
		}
	})

	t.Run("explicit coarse target ids lazily expand", func(t *testing.T) {
		expander := &ptTargetExpander{}
		provider := &ptProvider{}
		f := newPTFixture(t, "公开材料：第八章包含两个可测目标。", provider, func(cfg *TutorConfig) {
			cfg.TargetExpander = expander
		})
		coarse, err := f.store.SaveLearningTarget(memory.LearningTarget{
			KPID: f.kp.ID, SourceID: f.source.ID, ChunkID: f.chunk.ID, Subject: f.source.Subject,
			Chapter: "第8章", Title: "第八章粗目标", ActionGoal: "待懒展开", ExpansionState: memory.ExpansionCoarse,
			OriginTag: memory.OriginTagExtracted, Conditions: []string{"按公开条件学习"},
		})
		if err != nil {
			t.Fatal(err)
		}
		expander.fn = func(_ context.Context, sourceID, chapter string) ([]memory.LearningTarget, error) {
			return []memory.LearningTarget{
				{
					KPID: f.kp.ID, SourceID: sourceID, ChunkID: f.chunk.ID, Subject: f.source.Subject,
					Title: "显式展开甲", ActionGoal: "完成显式展开甲。", ExpansionState: memory.ExpansionCoarse,
					OriginTag: memory.OriginTagExtracted, Conditions: []string{"按公开条件学习"},
				},
				{
					KPID: f.kp.ID, SourceID: sourceID, ChunkID: f.chunk.ID, Subject: f.source.Subject,
					Title: "显式展开乙", ActionGoal: "完成显式展开乙。", ExpansionState: memory.ExpansionCoarse,
					OriginTag: memory.OriginTagExtracted, Conditions: []string{"按公开条件学习"},
				},
			}, nil
		}
		plan, _, err := f.tutor.PlanExam(context.Background(), ExamPlanRequest{
			SessionID: f.session.ID, TargetIDs: []string{coarse.ID}, TimeLimitSec: 600,
		})
		if err != nil {
			t.Fatalf("PlanExam explicit coarse target: %v", err)
		}
		if expander.calls != 1 || plan.QuestionCount != 2 || len(plan.TargetIDs) != 2 {
			t.Fatalf("explicit coarse target did not expand: calls=%d plan=%+v", expander.calls, plan)
		}
		for _, targetID := range plan.TargetIDs {
			if targetID == coarse.ID {
				t.Fatal("explicit coarse placeholder remained in planned targets")
			}
			expanded, err := f.store.GetLearningTarget(targetID)
			if err != nil {
				t.Fatal(err)
			}
			if expanded.Chapter != "第8章" || expanded.ExpansionState != memory.ExpansionExpanded {
				t.Fatalf("explicit expansion lost chapter/state: %+v", expanded)
			}
		}
	})

	t.Run("failed item shrinks exam and keeps total consistent", func(t *testing.T) {
		badTitle := "门禁失败目标"
		goodSpecs := []targetSpec{
			{"总分管线甲", "管线题甲：请依据条件写出唯一结论。", "管线值甲"},
			{"总分管线乙", "管线题乙：请对照不同条件完成判断并给出标签。", "管线值乙"},
		}
		shrinkProvider := &ptProvider{}
		shrinkProvider.chat = func(req llm.Request) (string, error) {
			text := ptText(req)
			switch {
			case strings.Contains(text, "独立解题者"):
				for _, spec := range goodSpecs {
					if strings.Contains(text, spec.question) {
						return ptJSON(map[string]any{
							"independent_answer": spec.expected, "ambiguous": false,
							"missing_conditions": []string{}, "alternative_methods": []string{},
						}), nil
					}
				}
				return ptJSON(map[string]any{
					"independent_answer": "未知", "ambiguous": false,
					"missing_conditions": []string{}, "alternative_methods": []string{},
				}), nil
			case strings.Contains(text, badTitle):
				return ptJSON(map[string]any{
					"question": "无法形成有效评分键的题。", "question_type": "concept",
					"check_items": []map[string]any{{
						"seq": 1, "ask": "结论", "expected": "", "weight": 1, "must_hit": true,
					}},
					"max_score": 1, "item_origin": "ai_new", "task_type": "apply",
				}), nil
			default:
				for _, spec := range goodSpecs {
					if strings.Contains(text, spec.title) {
						return ptGeneratedJSON(spec.question, spec.expected, spec.expected, "干扰线值", "transfer"), nil
					}
				}
				return ptGeneratedJSON("默认总分管线题：请给出结论。", "默认管线值", "默认管线值", "干扰线值", "transfer"), nil
			}
		}
		f := newPTFixture(t, "公开材料：用于总分一致性核验。", shrinkProvider, nil)
		bad := f.addTarget(badTitle, "必须被零违规门禁拦下。", "第1章", nil)
		goodA := f.addTarget(goodSpecs[0].title, "通过门禁并进入冻结卷。", "第2章", nil)
		goodB := f.addTarget(goodSpecs[1].title, "通过门禁并进入冻结卷。", "第3章", nil)
		plan, activity, err := f.tutor.PlanExam(context.Background(), ExamPlanRequest{
			SessionID: f.session.ID, TargetIDs: []string{bad.ID, goodA.ID, goodB.ID},
			Kind: memory.ActivityComprehensiveExam, TimeLimitSec: 360,
		})
		if err != nil {
			t.Fatalf("PlanExam shrink: %v", err)
		}
		frozen, items, err := f.tutor.ConfirmAndFreezeExam(context.Background(), activity.ID, ExamAdjustments{})
		if err != nil {
			t.Fatalf("ConfirmAndFreezeExam shrink: %v", err)
		}
		if len(items) != 2 {
			t.Fatalf("failed target should shrink exam to 2 items, got %d", len(items))
		}
		itemTotal := 0.0
		for _, item := range items {
			itemTotal += item.MaxScore
		}
		var frozenPlan ExamPlan
		if err := json.Unmarshal([]byte(frozen.PlanJSON), &frozenPlan); err != nil {
			t.Fatal(err)
		}
		if frozenPlan.TotalScore != itemTotal || frozenPlan.QuestionCount != 2 ||
			len(frozenPlan.CoveredTargetIDs) != 2 || len(frozenPlan.UncoveredTargetIDs) != 1 ||
			frozenPlan.UncoveredTargetIDs[0] != bad.ID || plan.TargetIDs == nil {
			t.Fatalf("shrunk exam totals/coverage disagree: plan=%+v items=%v", frozenPlan, items)
		}
	})

	t.Run("latest retry after earlier graded is resumed without duplicate attempt", func(t *testing.T) {
		failRetry := true
		retryProvider := &ptProvider{}
		retryProvider.chat = func(req llm.Request) (string, error) {
			if strings.Contains(ptText(req), "冻结评分语义裁判") {
				answer := ptLastUserText(req)
				if strings.Contains(answer, "重试答案") && failRetry {
					return "", errors.New("模拟评分超时")
				}
				return ptGradingVerdict([]map[string]any{
					ptVerdictItem(1, "replace", "hit", true, 1, false, answer),
				}, false, nil), nil
			}
			return "已回应。", nil
		}
		f := newPTFixture(t, "公开材料：重试续评契约。", retryProvider, nil)
		target := f.addTarget("续评目标", "验证整卷只续评待重试题位。", "第1章", nil)
		snapshot := ptSnapshot("续评题：请给出结论。", FrozenCheckItem{
			Seq: 1, Ask: "结论", Expected: "正确结论", Weight: 1, MustHit: true,
		})
		activity, item := ptInsertFrozenItem(t, f, memory.ActivityFocusedExam, memory.HelpAllow, memory.RevealAfterSubmit, target, snapshot)
		if _, err := f.tutor.ResumeExamGrading(context.Background(), activity.ID); err == nil {
			t.Fatal("active exam accepted ResumeExamGrading before submission")
		}
		if err := f.tutor.SaveItemDraft(item.ID, "第一次答案", 0); err != nil {
			t.Fatal(err)
		}
		first, err := f.tutor.SubmitExam(context.Background(), SubmitExamRequest{
			ActivityID: activity.ID, OpKey: "b9-resume-submit",
		})
		if err != nil || !first.FullyGraded || first.Coverage.GradableCount != 1 {
			t.Fatalf("initial exam grading failed: %+v err=%v", first, err)
		}
		failed, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
			ActivityID: activity.ID, ItemID: item.ID, RawAnswer: "重试答案", OpKey: "b9-retry",
		})
		if !errors.Is(err, ErrGradingRetryable) || failed.Attempt.GradingStatus != memory.GradingFailedRetryable {
			t.Fatalf("retry failure should stay retryable: %+v err=%v", failed, err)
		}
		pendingDebrief, err := f.tutor.BuildExamDebrief(context.Background(), activity.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !pendingDebrief.PendingRetry || pendingDebrief.FullyGraded ||
			len(pendingDebrief.PendingRetryItemIDs) != 1 || pendingDebrief.PendingRetryItemIDs[0] != item.ID ||
			pendingDebrief.Coverage.GradableCount != 0 {
			t.Fatalf("newer pending retry was hidden behind earlier graded attempt: %+v", pendingDebrief)
		}
		failRetry = false
		resumed, err := f.tutor.ResumeExamGrading(context.Background(), activity.ID)
		if err != nil {
			t.Fatalf("ResumeExamGrading: %v", err)
		}
		if !resumed.FullyGraded || resumed.PendingRetry || resumed.Coverage.GradableCount != 1 {
			t.Fatalf("resumed grading still pending: %+v", resumed)
		}
		attempts, _ := f.store.ListAttemptsByItem(item.ID)
		if len(attempts) != 2 {
			t.Fatalf("resume duplicated attempts: got %d want 2", len(attempts))
		}
	})
}

func TestPrivateTutorB10LearningAutonomy(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		text := ptText(req)
		switch {
		case strings.Contains(text, "独立解题者"):
			return ptJSON(map[string]any{
				"independent_answer": "正确", "ambiguous": false,
				"missing_conditions": []string{}, "alternative_methods": []string{},
			}), nil
		case strings.Contains(text, "冻结评分语义裁判"):
			answer := ptLastUserText(req)
			if strings.Contains(answer, "答对") {
				return ptGradingVerdict([]map[string]any{
					ptVerdictItem(1, "replace", "hit", true, 1, false, answer),
				}, false, nil), nil
			}
			return ptGradingVerdict([]map[string]any{
				ptVerdictItem(1, "replace", "miss", false, 0, false, answer),
			}, false, map[string]any{
				"description": "误以为条件无效", "student_quote": answer, "unknown": false,
			}), nil
		case strings.Contains(text, "discriminative_intent") || strings.Contains(text, "diagnostic_probe_question"):
			return ptGeneratedJSON("自主练习新题：按公开条件给出结论。", "正确", "正确", "错误", "discrimination"), nil
		default:
			return "已回应。", nil
		}
	}

	t.Run("explicit intents on empty history never create penalties", func(t *testing.T) {
		f := newPTFixture(t, "公开材料：尊重学生显式学习意图。", provider, nil)
		noTargetExplain, err := f.tutor.RecommendNextAction(context.Background(), RecommendRequest{
			SessionID: f.session.ID, ExplicitIntent: "explain",
		})
		if err != nil || noTargetExplain.Action != "explain" || noTargetExplain.Mode != memory.ModeExplain ||
			noTargetExplain.ActivityKind != "" || noTargetExplain.WhyNow == "" {
			t.Fatalf("zero-target explicit explain was not honored: %+v err=%v", noTargetExplain, err)
		}
		target := f.addTarget("自主目标一", "能在无帮助条件下独立完成。", "第1章", nil)
		second := f.addTarget("自主目标二", "另一个可切换目标。", "第2章", nil)
		explain, err := f.tutor.RecommendNextAction(context.Background(), RecommendRequest{
			TargetIDs: []string{target.ID}, ExplicitIntent: "explain",
		})
		if err != nil || explain.Action != "explain" || explain.Mode != memory.ModeExplain ||
			explain.ActivityKind != "" || explain.TargetID != target.ID || explain.WhyNow == "" {
			t.Fatalf("empty-history explicit explain wrong: %+v err=%v", explain, err)
		}
		diagnostic, err := f.tutor.RecommendNextAction(context.Background(), RecommendRequest{
			TargetIDs: []string{target.ID}, ExplicitIntent: "diagnostic",
		})
		if err != nil || diagnostic.Action != "diagnostic" || diagnostic.Mode != memory.ModeAssessment ||
			diagnostic.ActivityKind != memory.ActivitySingleDiagnostic || diagnostic.TargetID != target.ID {
			t.Fatalf("explicit diagnostic wrong: %+v err=%v", diagnostic, err)
		}
		skip, err := f.tutor.RecommendNextAction(context.Background(), RecommendRequest{
			TargetIDs: []string{target.ID}, ExplicitIntent: "skip",
		})
		if err != nil || skip.Action != "skip" || skip.TimeElapseDoesNotMeanWrong != true {
			t.Fatalf("explicit skip wrong: %+v err=%v", skip, err)
		}
		stop, err := f.tutor.RecommendNextAction(context.Background(), RecommendRequest{
			TargetIDs: []string{target.ID}, ExplicitIntent: "stop",
		})
		if err != nil || stop.Action != "stop" || stop.WhyNow == "" {
			t.Fatalf("explicit stop wrong: %+v err=%v", stop, err)
		}
		if _, err := f.tutor.RecommendNextAction(context.Background(), RecommendRequest{
			TargetIDs: []string{target.ID}, ExplicitIntent: "not-a-valid-intent",
		}); err == nil {
			t.Fatal("unknown explicit intent should return an error")
		}
		for _, intent := range []string{"explain", "diagnostic", "skip", "stop"} {
			switched, err := f.tutor.SwitchTeachingMode(context.Background(), TeachingModeSwitchRequest{
				SessionID: f.session.ID, TargetID: target.ID, Intent: intent,
			})
			if err != nil || switched.Intent != intent || switched.Message == "" {
				t.Fatalf("switch to %s failed: %+v err=%v", intent, switched, err)
			}
		}
		weaknesses, _ := f.store.ListWeaknesses(memory.WeaknessFilter{})
		activities, _ := f.store.ListActivities(memory.ActivityFilter{SessionID: f.session.ID})
		events, _ := f.store.ListEvents(f.session.ID, 0)
		if len(weaknesses) != 0 || len(activities) != 0 || len(events) != 0 {
			t.Fatalf("intent switching wrote penalties: weaknesses=%d activities=%d events=%d",
				len(weaknesses), len(activities), len(events))
		}

		// 个人标记与个人归档只影响个人视图，不伪造成绩或关闭客观盲区。
		weakness, err := f.store.RecordWeakness(memory.Weakness{
			KPID: f.kp.ID, SessionID: f.session.ID, SourceID: f.source.ID, Subject: f.source.Subject,
			Title: target.Title, Reason: "objective_active", Status: memory.WeaknessActive,
			TargetID: target.ID, TargetSemanticVersion: firstPositiveInt(target.SemanticVersion, 1),
			NextVerifyGoal: target.ActionGoal, RetestBindingToken: "autonomy-bind",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.tutor.SetWeaknessPersonalArchived(weakness.ID, true); err != nil {
			t.Fatal(err)
		}
		archived, _ := f.store.GetWeakness(weakness.ID)
		if archived.Status != memory.WeaknessActive || !archived.PersonalArchived {
			t.Fatalf("personal archive changed objective status: %+v", archived)
		}
		archivedRec, err := f.tutor.RecommendNextAction(context.Background(), RecommendRequest{
			TargetIDs: []string{target.ID},
		})
		if err != nil || archivedRec.WeaknessID != "" {
			t.Fatalf("personally archived weakness still drove recommendation: %+v err=%v", archivedRec, err)
		}
		if err := f.tutor.SetWeaknessPersonalArchived(weakness.ID, false); err != nil {
			t.Fatal(err)
		}
		if err := f.tutor.SetPersonalTargetTag(target.ID, memory.PersonalTagManualKnown, "我标记为熟悉"); err != nil {
			t.Fatal(err)
		}
		tagged, _ := f.store.GetLearningTarget(target.ID)
		if tagged.PersonalTag != memory.PersonalTagManualKnown || tagged.PersonalNote != "我标记为熟悉" {
			t.Fatalf("personal tag not saved: %+v", tagged)
		}
		evidence, _ := f.store.ListTargetEvidence(memory.EvidenceFilter{TargetID: target.ID})
		weaknessAfter, _ := f.store.GetWeakness(weakness.ID)
		if len(evidence) != 0 || weaknessAfter.Status != memory.WeaknessActive {
			t.Fatalf("personal metadata fabricated objective change: evidence=%d weakness=%s", len(evidence), weaknessAfter.Status)
		}

		// 切换目标、纠正错因与返回原位置都基于具体记录，不额外扣分。
		practice, err := f.tutor.StartSingleActivity(context.Background(), StartSingleActivityRequest{
			SessionID: f.session.ID, TargetID: second.ID, Kind: memory.ActivitySinglePractice,
		})
		if err != nil {
			t.Fatalf("start practice: %v", err)
		}
		if err := f.tutor.SaveItemDraft(practice.CurrentItem.ID, "写了一半的草稿", 0); err != nil {
			t.Fatal(err)
		}
		if err := f.tutor.FlagItem(practice.CurrentItem.ID, true, "回来后继续看这一步", false); err != nil {
			t.Fatal(err)
		}
		graded, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
			ActivityID: practice.ActivityID, ItemID: practice.CurrentItem.ID,
			RawAnswer: "答错，但我知道自己漏看条件了", OpKey: "b10-wrong",
		})
		if err != nil || graded.Hypothesis == nil || graded.Hypothesis.Status != memory.HypothesisProposed {
			t.Fatalf("expected proposed hypothesis: %+v err=%v", graded, err)
		}
		if err := f.tutor.CorrectErrorHypothesis(
			graded.Hypothesis.ID, memory.HypothesisRefuted, "我只是看漏条件，不是误以为规则无效。",
		); err != nil {
			t.Fatalf("CorrectErrorHypothesis: %v", err)
		}
		corrected, _ := f.store.GetErrorHypothesis(graded.Hypothesis.ID)
		if corrected.Status != memory.HypothesisRefuted || corrected.StudentCorrection != "我只是看漏条件，不是误以为规则无效。" {
			t.Fatalf("hypothesis correction lost: %+v", corrected)
		}
		scoreBeforeSwitch := graded.Item.EarnedScore
		if switched, err := f.tutor.SwitchTeachingMode(context.Background(), TeachingModeSwitchRequest{
			ActivityID: practice.ActivityID, Intent: "explain",
		}); err != nil || switched.Mode != memory.ModeExplain {
			t.Fatalf("switch existing activity to explain: %+v err=%v", switched, err)
		}
		reloadedActivity, _ := f.store.GetActivity(practice.ActivityID)
		if reloadedActivity.Mode != memory.ModeExplain || reloadedActivity.ScoreEarned < scoreBeforeSwitch {
			t.Fatalf("mode switch changed objective state: %+v", reloadedActivity)
		}
		if switched, err := f.tutor.SwitchTeachingMode(context.Background(), TeachingModeSwitchRequest{
			ActivityID: practice.ActivityID, Intent: "diagnostic",
		}); err != nil || switched.Mode != memory.ModeAssessment {
			t.Fatalf("switch existing activity to diagnostic: %+v err=%v", switched, err)
		}
		resumed, err := f.tutor.ResumeActivity(practice.ActivityID)
		if err != nil || resumed.CurrentItem == nil || resumed.CurrentItem.ID != practice.CurrentItem.ID ||
			resumed.DraftText != "写了一半的草稿" || !strings.Contains(resumed.FollowupNote, "回来后继续看这一步") ||
			resumed.LastRecommendationReason == "" {
			t.Fatalf("resume did not restore original position/state: %+v err=%v", resumed, err)
		}
	})
}

func TestPrivateTutorWrongAttemptOnTargetWithEmptyKPIDCreatesValidWeakness(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		text := ptText(req)
		switch {
		case strings.Contains(text, "冻结评分语义裁判"):
			return ptGradingJSON(false, false, nil), nil
		case strings.Contains(text, "独立解题者"):
			return ptJSON(map[string]any{
				"independent_answer": "达成目标", "ambiguous": false,
				"missing_conditions": []string{}, "alternative_methods": []string{},
			}), nil
		case strings.Contains(text, "discriminative_intent") || strings.Contains(text, "diagnostic_probe_question"):
			return ptGeneratedJSON(
				"在未挂载知识点的粗粒度目标下，判断当前做法是否达成目标。",
				"达成目标", "达成目标", "未达成目标", "discrimination",
			), nil
		default:
			return ptGradingJSON(false, false, nil), nil
		}
	}
	f := newPTFixture(t, "粗粒度目标对应的公开资料内容。", provider, nil)
	target, err := f.store.SaveLearningTarget(memory.LearningTarget{
		KPID: "", SourceID: f.source.ID, ChunkID: "", Subject: f.source.Subject,
		Chapter: "第1章", Title: "未挂知识点目标", ActionGoal: "能按公开条件完成目标。",
		Conditions: []string{"按公开条件作答"}, ShortExample: "示例：按条件给出结论。",
		SourceLocator: "第1章第1页", OriginTag: memory.OriginTagExtracted,
		ExpansionState: memory.ExpansionExpanded,
	})
	if err != nil {
		t.Fatalf("SaveLearningTarget: %v", err)
	}
	view, err := f.tutor.StartSingleActivity(context.Background(), StartSingleActivityRequest{
		SessionID: f.session.ID, TargetID: target.ID, Kind: memory.ActivitySingleDiagnostic,
	})
	if err != nil {
		t.Fatalf("StartSingleActivity: %v", err)
	}
	if view.CurrentItem == nil || view.CurrentItem.KPID != "" {
		t.Fatalf("expected empty-KPID item to reproduce the issue: %+v", view.CurrentItem)
	}
	result, err := f.tutor.SubmitItemAttempt(context.Background(), SubmitItemAttemptRequest{
		ActivityID: view.ActivityID, ItemID: view.CurrentItem.ID,
		RawAnswer: "未达成目标", OpKey: "empty-kp-wrong-answer", Kind: memory.AttemptInitial,
	})
	if err != nil {
		t.Fatalf("SubmitItemAttempt: %v", err)
	}
	if result.Passed || result.Weakness == nil {
		t.Fatalf("expected wrong attempt to create a weakness: %+v", result)
	}
	if result.Weakness.Status != memory.WeaknessActive {
		t.Fatalf("expected active weakness, got %s", result.Weakness.Status)
	}
	if strings.TrimSpace(result.Weakness.KPID) == "" {
		t.Fatal("weakness KPID is empty")
	}
	kp, err := f.store.GetKnowledgePoint(result.Weakness.KPID)
	if err != nil {
		t.Fatalf("weakness KPID %q does not reference a real knowledge point: %v", result.Weakness.KPID, err)
	}
	if kp.SourceID != f.source.ID || kp.Title != target.Title || kp.Subject != target.Subject ||
		kp.Summary != target.ActionGoal || kp.Status != memory.StatusUntested || !kp.Enabled {
		t.Fatalf("unexpected companion knowledge point: %+v", kp)
	}
	persisted, err := f.store.GetWeakness(result.Weakness.ID)
	if err != nil || persisted.Status != memory.WeaknessActive || persisted.KPID != kp.ID {
		t.Fatalf("weakness was not persisted as active with resolved KPID: %+v err=%v", persisted, err)
	}
	updatedTarget, err := f.store.GetLearningTarget(target.ID)
	if err != nil || updatedTarget.KPID != kp.ID {
		t.Fatalf("target KPID was not backfilled: %+v err=%v", updatedTarget, err)
	}
}

func TestPrivateTutorR2c01FollowUpWithoutItemIDBindsSkippedCurrentItem(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		return "不应展示当前未揭晓题的帮助。", nil
	}
	f := newPTFixture(t, "公开材料：跳题后仍未揭晓。", provider, nil)
	target := f.addTarget("R2c01 跳过题位绑定目标", "验证省略 ItemID 时绑定当前跳过题位。", "第1章", nil)
	snapshots := []FrozenItemSnapshot{
		ptSnapshot("第一题：选择正确选项。", FrozenCheckItem{Seq: 1, Ask: "选项", Expected: "乙", Weight: 1, MustHit: true}),
		ptSnapshot("第二题：选择正确选项。", FrozenCheckItem{Seq: 1, Ask: "选项", Expected: "甲", Weight: 1, MustHit: true}),
	}

	for _, tc := range []struct {
		name   string
		kind   memory.ActivityKind
		policy memory.HelpPolicy
	}{
		{name: "no_help_during_exam", kind: memory.ActivityMockExam, policy: memory.HelpNoHelpDuringExam},
		{name: "warn_before_help", kind: memory.ActivityFocusedExam, policy: memory.HelpWarnBefore},
	} {
		t.Run(tc.name, func(t *testing.T) {
			callsBefore := len(provider.Calls())
			activity, items := ptInsertFrozenItems(t, f, tc.kind, tc.policy, memory.RevealImmediate, target, snapshots...)
			if err := f.tutor.FlagItem(items[0].ID, false, "", true); err != nil {
				t.Fatalf("FlagItem skip: %v", err)
			}
			if err := f.store.UpdateActivityItemFlags(items[1].ID, items[1].FlaggedUnsure, items[1].FollowupNote, items[1].ItemStatus, memory.ItemRevealed); err != nil {
				t.Fatalf("reveal second item: %v", err)
			}
			if err := f.store.UpdateActivityState(memory.Activity{ID: activity.ID, CurrentItemIndex: 0}); err != nil {
				t.Fatalf("set current item index: %v", err)
			}

			result, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
				ActivityID:     activity.ID,
				RelevantToItem: boolPointer(true),
				Question:       "请直接告诉我这道题选什么",
			})
			if err != nil {
				t.Fatalf("FollowUpAsk: %v", err)
			}
			if tc.policy == memory.HelpNoHelpDuringExam {
				if !result.Refused || result.TaintedIndependence {
					t.Fatalf("省略 ItemID 的闭卷追问必须拒绝且不污染独立性: %+v", result)
				}
			} else if !result.NeedsHelpConfirmation || result.TaintedIndependence {
				t.Fatalf("省略 ItemID 的警告追问必须先确认且不污染独立性: %+v", result)
			}
			if len(result.HelpEvents) == 0 || result.HelpEvents[0].ItemID != items[0].ID {
				t.Fatalf("追问未绑定当前已跳过的未揭晓题位 Q1: events=%+v want=%s", result.HelpEvents, items[0].ID)
			}
			if len(provider.Calls()) != callsBefore {
				t.Fatalf("拒绝/确认前不得调用模型展示帮助: calls=%d want=%d", len(provider.Calls()), callsBefore)
			}
		})
	}
}

func TestPrivateTutorR2c02SkippedItemStaysSkippedForFlagAndDeferNote(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		return "不应调用。", nil
	}
	f := newPTFixture(t, "公开材料", provider, nil)
	target := f.addTarget("R2c02 跳过保持目标", "验证跳过题位不因标记或待追问恢复。", "第1章", nil)
	snapshot := ptSnapshot("第一题。", FrozenCheckItem{Seq: 1, Ask: "结论", Expected: "乙", Weight: 1, MustHit: true})
	activity, items := ptInsertFrozenItems(t, f, memory.ActivitySingleDiagnostic, memory.HelpAllow, memory.RevealAfterSubmit, target, snapshot)
	item := items[0]
	if err := f.tutor.FlagItem(item.ID, false, "", true); err != nil {
		t.Fatalf("FlagItem skip: %v", err)
	}

	if err := f.tutor.FlagItem(item.ID, true, "", true); err != nil {
		t.Fatalf("toggle unsure while skipped: %v", err)
	}
	loaded, err := f.store.GetActivityItem(item.ID)
	if err != nil || loaded.ItemStatus != memory.ItemSkipped || !loaded.FlaggedUnsure {
		t.Fatalf("没把握标记不应解除跳过: err=%v item=%+v", err, loaded)
	}

	if _, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		ActivityID:       activity.ID,
		ItemID:           item.ID,
		RelevantToItem:   boolPointer(true),
		DeferAfterSubmit: true,
		Question:         "交卷后想问：为什么选乙？",
	}); err != nil {
		t.Fatalf("FollowUpAsk defer: %v", err)
	}
	loaded, err = f.store.GetActivityItem(item.ID)
	if err != nil || loaded.ItemStatus != memory.ItemSkipped || !strings.Contains(loaded.FollowupNote, "为什么选乙") {
		t.Fatalf("待追问笔记不应解除跳过: err=%v item=%+v", err, loaded)
	}

	if err := f.tutor.FlagItem(item.ID, loaded.FlaggedUnsure, "补充待追问", loaded.ItemStatus == memory.ItemSkipped); err != nil {
		t.Fatalf("save note while skipped: %v", err)
	}
	loaded, err = f.store.GetActivityItem(item.ID)
	if err != nil || loaded.ItemStatus != memory.ItemSkipped {
		t.Fatalf("保存笔记不应解除跳过: err=%v item=%+v", err, loaded)
	}
}

func TestPrivateTutorR2c03StreamCallbackFailureBeforeDisplayDoesNotTaint(t *testing.T) {
	newFixture := func(t *testing.T, stream func(req llm.Request, onChunk llm.StreamCallback) (llm.Response, error)) (*ptFixture, memory.Activity, memory.ActivityItem) {
		t.Helper()
		provider := &ptProvider{stream: stream}
		f := newPTFixture(t, "公开材料", provider, nil)
		target := f.addTarget("R2c03 流式显示目标", "验证流式回调失败时的求助记录。", "第1章", nil)
		snapshot := ptSnapshot("第一题。", FrozenCheckItem{Seq: 1, Ask: "结论", Expected: "乙", Weight: 1, MustHit: true})
		activity, items := ptInsertFrozenItems(t, f, memory.ActivitySingleDiagnostic, memory.HelpAllow, memory.RevealAfterSubmit, target, snapshot)
		return f, activity, items[0]
	}

	t.Run("first_chunk_callback_fails", func(t *testing.T) {
		f, activity, item := newFixture(t, func(req llm.Request, onChunk llm.StreamCallback) (llm.Response, error) {
			if onChunk != nil {
				if err := onChunk(llm.StreamChunk{Delta: "关键提示"}); err != nil {
					return llm.Response{}, err
				}
			}
			return llm.Response{Content: "关键提示"}, nil
		})
		result, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
			ActivityID:     activity.ID,
			ItemID:         item.ID,
			RelevantToItem: boolPointer(true),
			Question:       "我要的是答案",
			OnChunk:        func(chunk llm.StreamChunk) error { return errors.New("首字符展示失败") },
		})
		if err == nil {
			t.Fatal("首个展示回调失败应返回中断错误")
		}
		if !result.HelpFailedBeforeDisplay || result.PartialHelpDisplayed || result.TaintedIndependence {
			t.Fatalf("首字符未展示不得记为已展示帮助: %+v", result)
		}
		displayed, _ := f.store.ListHelpEvents(memory.HelpEventFilter{ItemID: item.ID, Stage: memory.HelpDisplayed})
		failed, _ := f.store.ListHelpEvents(memory.HelpEventFilter{ItemID: item.ID, Stage: memory.HelpFailedBeforeDisplay})
		if len(displayed) != 0 || len(failed) != 1 {
			t.Fatalf("求助事件链不符: displayed=%d failed=%d", len(displayed), len(failed))
		}
		tainted, count, taintErr := f.store.HasTaintingHelp(activity.ID, item.ID)
		if taintErr != nil || tainted || count != 0 {
			t.Fatalf("首字符未展示不得污染独立性: tainted=%v count=%d err=%v", tainted, count, taintErr)
		}
	})

	t.Run("second_chunk_callback_fails", func(t *testing.T) {
		f, activity, item := newFixture(t, func(req llm.Request, onChunk llm.StreamCallback) (llm.Response, error) {
			if onChunk != nil {
				if err := onChunk(llm.StreamChunk{Delta: "关键提示前半句"}); err != nil {
					return llm.Response{}, err
				}
				if err := onChunk(llm.StreamChunk{Delta: "第二段"}); err != nil {
					return llm.Response{Content: "关键提示前半句"}, err
				}
			}
			return llm.Response{Content: "关键提示前半句第二段"}, nil
		})
		var received []string
		result, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
			ActivityID:     activity.ID,
			ItemID:         item.ID,
			RelevantToItem: boolPointer(true),
			Question:       "我要的是答案",
			OnChunk: func(chunk llm.StreamChunk) error {
				if chunk.Delta == "" {
					return nil
				}
				received = append(received, chunk.Delta)
				if len(received) == 2 {
					return errors.New("第二段展示失败")
				}
				return nil
			},
		})
		if err == nil {
			t.Fatal("第二段展示回调失败应返回中断错误")
		}
		if !result.PartialHelpDisplayed || !result.TaintedIndependence || result.HelpFailedBeforeDisplay {
			t.Fatalf("已确认展示首段时必须记录部分帮助: %+v", result)
		}
		if result.Reply != "关键提示前半句" {
			t.Fatalf("中断回复只应保留已确认展示内容: %q", result.Reply)
		}
		displayed, _ := f.store.ListHelpEvents(memory.HelpEventFilter{ItemID: item.ID, Stage: memory.HelpDisplayed})
		if len(displayed) != 1 {
			t.Fatalf("已展示首段后应记录 1 次 HelpDisplayed，实际=%d", len(displayed))
		}
		if displayed[0].ContentPreview != "关键提示前半句" {
			t.Fatalf("HelpDisplayed 预览应只包含已确认展示内容: %q", displayed[0].ContentPreview)
		}
	})
}

func TestPrivateTutorR2d01SaveItemDraftUnchangedAfterSkipKeepsSkipped(t *testing.T) {
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		answer := ptLastUserText(req)
		expected, err := ptFrozenExpectedFromPrompt(req)
		if err != nil {
			return "", err
		}
		hit := strings.TrimSpace(answer) == expected
		status, credit := "miss", 0.0
		if hit {
			status, credit = "hit", 1.0
		}
		return ptGradingVerdict([]map[string]any{
			ptVerdictItem(1, "replace", status, hit, credit, false, answer),
		}, false, nil), nil
	}
	f := newPTFixture(t, "公开材料：跳过后原样保存草稿不得解除跳过。", provider, nil)
	target := f.addTarget("R2d01 跳过草稿目标", "验证跳过后原样保存与空串不恢复计分。", "第1章", nil)
	snapshot := ptSnapshot("第一题：请写出结论。", FrozenCheckItem{
		Seq: 1, Ask: "结论", Expected: "甲", Weight: 1, MustHit: true,
	})

	skipCases := []struct {
		name string
		act  func(t *testing.T, itemID string)
	}{
		{
			name: "submit_directly_after_skip",
			act:  func(t *testing.T, itemID string) {},
		},
		{
			name: "mark_unsure_after_skip",
			act: func(t *testing.T, itemID string) {
				t.Helper()
				if err := f.tutor.FlagItem(itemID, true, "", true); err != nil {
					t.Fatalf("toggle unsure while skipped: %v", err)
				}
			},
		},
		{
			name: "save_unchanged_draft_after_skip",
			act: func(t *testing.T, itemID string) {
				t.Helper()
				latest, err := f.store.GetActivityItem(itemID)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.tutor.SaveItemDraft(itemID, "乙", latest.DraftRevision); err != nil {
					t.Fatalf("SaveItemDraft unchanged: %v", err)
				}
			},
		},
		{
			name: "save_whitespace_variant_draft_after_skip",
			act: func(t *testing.T, itemID string) {
				t.Helper()
				latest, err := f.store.GetActivityItem(itemID)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.tutor.SaveItemDraft(itemID, "  乙  ", latest.DraftRevision); err != nil {
					t.Fatalf("SaveItemDraft whitespace variant: %v", err)
				}
			},
		},
		{
			name: "save_empty_draft_after_skip",
			act: func(t *testing.T, itemID string) {
				t.Helper()
				latest, err := f.store.GetActivityItem(itemID)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.tutor.SaveItemDraft(itemID, "", latest.DraftRevision); err != nil {
					t.Fatalf("SaveItemDraft empty: %v", err)
				}
			},
		},
	}

	for _, tc := range skipCases {
		t.Run(tc.name, func(t *testing.T) {
			activity, items := ptInsertFrozenItems(
				t, f, memory.ActivityFocusedExam, memory.HelpAllow,
				memory.RevealAfterSubmit, target, snapshot,
			)
			item := items[0]
			if err := f.tutor.SaveItemDraft(item.ID, "乙", item.DraftRevision); err != nil {
				t.Fatalf("SaveItemDraft initial: %v", err)
			}
			latest, err := f.store.GetActivityItem(item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.tutor.FlagItem(latest.ID, false, "", true); err != nil {
				t.Fatalf("FlagItem skip: %v", err)
			}
			tc.act(t, item.ID)
			loaded, err := f.store.GetActivityItem(item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if loaded.ItemStatus != memory.ItemSkipped {
				t.Fatalf("%s 后应保持 ItemSkipped: %+v", tc.name, loaded)
			}
			callsBefore := len(provider.Calls())
			debrief, err := f.tutor.SubmitExam(context.Background(), SubmitExamRequest{
				ActivityID: activity.ID,
				OpKey:      "r2d01-skip-" + tc.name,
			})
			if err != nil {
				t.Fatalf("SubmitExam: %v", err)
			}
			attempts, err := f.store.ListAttemptsByItem(item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(attempts) != 0 || debrief.ScoreEarned != 0 || debrief.Coverage.SkippedCount != 1 {
				t.Fatalf("%s 后交卷不应计分: attempts=%+v debrief=%+v", tc.name, attempts, debrief)
			}
			if got := len(provider.Calls()) - callsBefore; got != 0 {
				t.Fatalf("%s 后交卷不应调用评分模型: calls=%d", tc.name, got)
			}
		})
	}

	t.Run("save_new_answer_after_skip_restores_pending_and_grades", func(t *testing.T) {
		activity, items := ptInsertFrozenItems(
			t, f, memory.ActivityFocusedExam, memory.HelpAllow,
			memory.RevealAfterSubmit, target, snapshot,
		)
		item := items[0]
		if err := f.tutor.SaveItemDraft(item.ID, "乙", item.DraftRevision); err != nil {
			t.Fatalf("SaveItemDraft initial: %v", err)
		}
		latest, err := f.store.GetActivityItem(item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.tutor.FlagItem(latest.ID, false, "", true); err != nil {
			t.Fatalf("FlagItem skip: %v", err)
		}
		latest, err = f.store.GetActivityItem(item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.tutor.SaveItemDraft(item.ID, "甲", latest.DraftRevision); err != nil {
			t.Fatalf("SaveItemDraft new answer: %v", err)
		}
		loaded, err := f.store.GetActivityItem(item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if loaded.ItemStatus != memory.ItemPending || loaded.DraftText != "甲" {
			t.Fatalf("修改为新非空答案后应恢复 ItemPending: %+v", loaded)
		}
		debrief, err := f.tutor.SubmitExam(context.Background(), SubmitExamRequest{
			ActivityID: activity.ID,
			OpKey:      "r2d01-restore",
		})
		if err != nil {
			t.Fatalf("SubmitExam: %v", err)
		}
		if !debrief.FullyGraded || debrief.ScoreTotal != 1 || debrief.ScoreEarned != 1 {
			t.Fatalf("恢复后的新答案应得 1/1: %+v", debrief)
		}
		attempts, err := f.store.ListAttemptsByItem(item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(attempts) != 1 || attempts[0].RawAnswer != "甲" || attempts[0].EarnedScore != 1 {
			t.Fatalf("恢复后应产生 1 次有效评分: %+v", attempts)
		}
	})
}
