package pedagogy

import (
	"context"
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

func TestStudyFollowUpInjectsLearningToolEvidenceAndCitesResult(t *testing.T) {
	const body = "先核对运算顺序，再按本地结果作答。"
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) {
		return body + "\n" + studyNoteMarker + `{"attempt":"3*7+1","explanation":"先核对运算顺序"}`, nil
	}
	f := newPTFixture(t, "焦点材料：先乘除后加减。", provider, nil)
	target := f.addTarget("运算顺序", "按顺序计算算术式。", "第1章", nil)

	var chunks []string
	result, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		Study: true, TargetID: target.ID, SessionID: f.session.ID,
		Question: "计算 3*7+1",
		OnChunk: func(chunk llm.StreamChunk) error {
			if chunk.Delta != "" {
				chunks = append(chunks, chunk.Delta)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("FollowUpAsk: %v", err)
	}
	calls := provider.Calls()
	if len(calls) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(calls))
	}
	prompt := ptText(calls[0])
	evidenceAt := strings.Index(prompt, "程序已算（可直接引用）：")
	questionAt := strings.Index(prompt, "学生追问（必须完整阅读）：")
	if evidenceAt < 0 || questionAt < 0 || evidenceAt >= questionAt {
		t.Fatalf("工具核验须在学生追问之前: evidence=%d question=%d\n%s", evidenceAt, questionAt, prompt)
	}
	for _, want := range []string{
		"已本地验算：输入 3*7+1；输出 = 22。", "示例或自拟数字不是已核验结果",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	streamed := strings.Join(chunks, "")
	if strings.TrimSpace(streamed) != body || strings.Contains(streamed, studyNoteMarker) {
		t.Fatalf("stream behavior changed: %q", streamed)
	}
	if result.StudyNote.Attempt != "3*7+1" || result.StudyNote.Explanation != "先核对运算顺序" {
		t.Fatalf("study note lost: %+v", result.StudyNote)
	}
	if !strings.Contains(result.Reply, body) {
		t.Fatalf("teacher reply lost: %q", result.Reply)
	}
	citationAt := strings.Index(result.Reply, "【本地工具核验】")
	if citationAt < strings.Index(result.Reply, body) || citationAt < 0 {
		t.Fatalf("citation missing or before teacher reply: %q", result.Reply)
	}
	if !strings.Contains(result.Reply[citationAt:], "输出 = 22。") {
		t.Fatalf("citation missing raw tool value: %q", result.Reply)
	}
}

func TestStudyFollowUpMarksLearningToolFailureWithoutFabrication(t *testing.T) {
	const reply = "我们换一种写法再检查条件。"
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) { return reply, nil }
	f := newPTFixture(t, "焦点材料：除数不能为零。", provider, nil)
	target := f.addTarget("除法条件", "先检查除数。", "第1章", nil)

	result, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		Study: true, TargetID: target.ID, SessionID: f.session.ID,
		Question: "计算 1/(3-3)",
	})
	if err != nil {
		t.Fatalf("FollowUpAsk: %v", err)
	}
	prompt := ptText(provider.Calls()[0])
	if !strings.Contains(prompt, "程序未能完成（必须如实说明未完成，不得编造结果）：") ||
		!strings.Contains(prompt, "除数为零，无法验算") {
		t.Fatalf("failure evidence not clearly marked:\n%s", prompt)
	}
	if result.Reply != reply || strings.Contains(result.Reply, "【本地工具核验】") ||
		strings.Contains(result.Reply, "输出 =") {
		t.Fatalf("failure must not be appended as a computed result: %q", result.Reply)
	}
}

func TestLearningToolEvidenceNotInjectedIntoActivitiesOrExams(t *testing.T) {
	const reply = "按当前活动边界回答。"
	provider := &ptProvider{}
	provider.chat = func(req llm.Request) (string, error) { return reply, nil }
	f := newPTFixture(t, "焦点材料：先乘除后加减。", provider, nil)
	target := f.addTarget("运算顺序", "按顺序计算算术式。", "第1章", nil)
	snapshot := ptSnapshot("请作答当前题目。", FrozenCheckItem{Seq: 1, Ask: "结论", Expected: "答案", Weight: 1, MustHit: true})

	practice, practiceItem := ptInsertFrozenItem(
		t, f, memory.ActivitySinglePractice, memory.HelpAllow, memory.RevealAfterSubmit, target, snapshot,
	)
	practiceRes, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		ActivityID: practice.ID, ItemID: practiceItem.ID, RelevantToItem: boolPointer(true),
		Question: "计算 3*7+1",
	})
	if err != nil {
		t.Fatalf("practice FollowUpAsk: %v", err)
	}
	practicePrompt := ptText(provider.Calls()[0])
	if strings.Contains(practicePrompt, "本地学习工具核验") ||
		strings.Contains(practicePrompt, "程序已算") ||
		strings.Contains(practicePrompt, "输出 = 22") {
		t.Fatalf("practice leaked tool evidence into prompt:\n%s", practicePrompt)
	}
	if practiceRes.Reply != reply || strings.Contains(practiceRes.Reply, "【本地工具核验】") ||
		strings.Contains(practiceRes.Reply, "22") {
		t.Fatalf("practice reply leaked tool result: %q", practiceRes.Reply)
	}

	exam, examItem := ptInsertFrozenItem(
		t, f, memory.ActivityFocusedExam, memory.HelpNoHelpDuringExam, memory.RevealAfterSubmit, target, snapshot,
	)
	before := len(provider.Calls())
	examRes, err := f.tutor.FollowUpAsk(context.Background(), FollowUpAskRequest{
		Study: true, ActivityID: exam.ID, ItemID: examItem.ID, RelevantToItem: boolPointer(true),
		Question: "计算 3*7+1",
	})
	if err != nil {
		t.Fatalf("exam FollowUpAsk: %v", err)
	}
	if !examRes.Refused {
		t.Fatalf("exam help not refused: %+v", examRes)
	}
	if len(provider.Calls()) != before {
		t.Fatalf("exam help called model: %d -> %d", before, len(provider.Calls()))
	}
	if strings.Contains(examRes.Reply, "22") || strings.Contains(examRes.Reply, "本地工具核验") ||
		strings.Contains(examRes.Reply, "已本地") {
		t.Fatalf("exam reply leaked tool result: %q", examRes.Reply)
	}
}
