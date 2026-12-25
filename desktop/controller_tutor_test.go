package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
)

const tutorDesktopMaterial = `# 第1章

等权规则只取最近的 K 个对象，每个对象各投一票。得票最多且唯一者胜出。本讲义没有规定并列时怎样处理。

例1：按由近到远甲、乙、乙、甲、甲，取 K=3，预测结果？
答案：乙

# 第2章

当参与范围或 K 值改变时，必须重新核对条件，不能沿用上一情境的结论。
`

func importAndExpandTutorTargets(t *testing.T, state *AppState) []memory.LearningTarget {
	t.Helper()
	state.EnableWebSearch = false
	state.importBytesAsync("tutor_rules.md", []byte(tutorDesktopMaterial), "正在导入…")
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("导入资料失败: %s", state.ErrorBanner)
	}
	if state.SelectedSourceID == "" || len(state.Targets) == 0 {
		t.Fatalf("导入后未生成学习目标: source=%q targets=%d", state.SelectedSourceID, len(state.Targets))
	}
	chapters := make([]string, 0, len(state.Targets))
	seen := map[string]bool{}
	for _, target := range state.Targets {
		if target.Chapter != "" && !seen[target.Chapter] {
			seen[target.Chapter] = true
			chapters = append(chapters, target.Chapter)
		}
	}
	sourceID := state.SelectedSourceID
	for _, chapter := range chapters {
		state.ExpandChapterTargetsAsync(sourceID, chapter)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("展开章节 %q 失败: %s", chapter, state.ErrorBanner)
		}
	}
	if len(state.Targets) < 4 {
		t.Fatalf("展开后学习目标数量不足: %d", len(state.Targets))
	}
	expandedByChapter := map[string]int{}
	for _, target := range state.Targets {
		if target.ExpansionState == memory.ExpansionExpanded {
			expandedByChapter[target.Chapter]++
		}
	}
	for _, chapter := range chapters {
		if expandedByChapter[chapter] < 2 {
			t.Fatalf("章节 %q 展开目标不足 2 个: %+v", chapter, state.Targets)
		}
	}
	return append([]memory.LearningTarget(nil), state.Targets...)
}

func selectTwoTutorTargets(t *testing.T, targets []memory.LearningTarget) (memory.LearningTarget, memory.LearningTarget) {
	t.Helper()
	var first memory.LearningTarget
	for _, target := range targets {
		if target.OriginalQuestion != nil {
			first = target
			break
		}
	}
	if first.ID == "" {
		first = targets[0]
	}
	for _, target := range targets {
		if target.ID != first.ID && target.Chapter != first.Chapter {
			return first, target
		}
	}
	for _, target := range targets {
		if target.ID != first.ID {
			return first, target
		}
	}
	t.Fatalf("没有找到两个不同的学习目标: %+v", targets)
	return memory.LearningTarget{}, memory.LearningTarget{}
}

type gatedHintProvider struct {
	base        *interactiveMockProvider
	hintStarted chan struct{}
	hintRelease chan struct{}
}

func (p *gatedHintProvider) Name() string { return p.base.Name() }

func (p *gatedHintProvider) Capabilities() llm.Capabilities {
	return p.base.Capabilities()
}

func (p *gatedHintProvider) waitForHint(ctx context.Context, req llm.Request) error {
	text := mockAllText(req)
	if strings.Contains(text, "上一次输出未通过防泄题护栏") {
		return nil
	}
	if !strings.Contains(text, "提示导师") && !strings.Contains(text, "请给出 L") {
		return nil
	}
	select {
	case p.hintStarted <- struct{}{}:
	default:
	}
	select {
	case <-p.hintRelease:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *gatedHintProvider) Chat(ctx context.Context, req llm.Request) (llm.Response, error) {
	if err := p.waitForHint(ctx, req); err != nil {
		return llm.Response{}, err
	}
	return p.base.Chat(ctx, req)
}

func (p *gatedHintProvider) StreamChat(
	ctx context.Context,
	req llm.Request,
	onChunk llm.StreamCallback,
) (llm.Response, error) {
	if err := p.waitForHint(ctx, req); err != nil {
		return llm.Response{}, err
	}
	return p.base.StreamChat(ctx, req, onChunk)
}

func installGatedHintProvider(t *testing.T, state *AppState) (chan struct{}, chan struct{}) {
	t.Helper()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	provider := &gatedHintProvider{
		base:        newInteractiveMockProvider(),
		hintStarted: started,
		hintRelease: release,
	}
	cfg := state.buildHarnessConfig(provider)
	old := state.harness
	if old != nil {
		_ = old.Close()
	}
	h, err := engine.NewHarness(cfg)
	if err != nil {
		t.Fatalf("重建带门控提示的 Harness 失败: %v", err)
	}
	state.harness = h
	state.provider = provider
	return started, release
}

func waitForHintStart(t *testing.T, started <-chan struct{}) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("提示请求未进入异步模型加载")
	}
}

type gatedFollowUpProvider struct {
	base            *interactiveMockProvider
	followUpStarted chan struct{}
	followUpRelease chan struct{}
}

func (p *gatedFollowUpProvider) Name() string { return p.base.Name() }

func (p *gatedFollowUpProvider) Capabilities() llm.Capabilities {
	return p.base.Capabilities()
}

func (p *gatedFollowUpProvider) waitForFollowUp(ctx context.Context, req llm.Request) error {
	if !strings.Contains(mockAllText(req), "连续追问") {
		return nil
	}
	select {
	case p.followUpStarted <- struct{}{}:
	default:
	}
	select {
	case <-p.followUpRelease:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *gatedFollowUpProvider) Chat(ctx context.Context, req llm.Request) (llm.Response, error) {
	if err := p.waitForFollowUp(ctx, req); err != nil {
		return llm.Response{}, err
	}
	return p.base.Chat(ctx, req)
}

func (p *gatedFollowUpProvider) StreamChat(
	ctx context.Context,
	req llm.Request,
	onChunk llm.StreamCallback,
) (llm.Response, error) {
	if err := p.waitForFollowUp(ctx, req); err != nil {
		return llm.Response{}, err
	}
	return p.base.StreamChat(ctx, req, onChunk)
}

func installGatedFollowUpProvider(t *testing.T, state *AppState) (chan struct{}, chan struct{}) {
	t.Helper()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	provider := &gatedFollowUpProvider{
		base:            newInteractiveMockProvider(),
		followUpStarted: started,
		followUpRelease: release,
	}
	cfg := state.buildHarnessConfig(provider)
	old := state.harness
	if old != nil {
		_ = old.Close()
	}
	h, err := engine.NewHarness(cfg)
	if err != nil {
		t.Fatalf("重建带门控追问的 Harness 失败: %v", err)
	}
	state.harness = h
	state.provider = provider
	return started, release
}

func waitForFollowUpStart(t *testing.T, started <-chan struct{}) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("追问请求未进入异步模型加载")
	}
}

func activeExpectedAnswer(t *testing.T, state *AppState) string {
	t.Helper()
	if state.ActiveSnapshot == nil || len(state.ActiveSnapshot.CheckItems) == 0 {
		t.Fatalf("当前题目缺少冻结评分项: snapshot=%+v", state.ActiveSnapshot)
	}
	expected := strings.TrimSpace(state.ActiveSnapshot.CheckItems[0].Expected)
	if expected == "" {
		t.Fatal("冻结评分项缺少预期答案")
	}
	return expected
}

func activeWeaknessForTarget(t *testing.T, state *AppState, targetID string) memory.Weakness {
	t.Helper()
	weaknesses, err := state.harness.ListWeaknesses(memory.WeaknessFilter{
		TargetID: targetID,
		Status:   memory.WeaknessActive,
	})
	if err != nil {
		t.Fatalf("读取目标活跃盲区失败: %v", err)
	}
	if len(weaknesses) != 1 {
		t.Fatalf("目标 %q 活跃盲区数量 = %d, want 1: %+v", targetID, len(weaknesses), weaknesses)
	}
	return weaknesses[0]
}

func helpEventsForItem(t *testing.T, state *AppState, itemID string) []memory.HelpEvent {
	t.Helper()
	events, err := state.harness.ListHelpEvents(memory.HelpEventFilter{ItemID: itemID})
	if err != nil {
		t.Fatalf("读取求助事件失败: %v", err)
	}
	return events
}

func helpStageCount(events []memory.HelpEvent, stage memory.HelpStage) int {
	count := 0
	for _, event := range events {
		if event.Stage == stage {
			count++
		}
	}
	return count
}

func findTutorMessage(state *AppState, role, title string) *ChatMessage {
	for index := len(state.Messages) - 1; index >= 0; index-- {
		message := &state.Messages[index]
		if message.Role == role && message.Title == title {
			return message
		}
	}
	return nil
}

func TestTutorLearningExplainFollowUpDiagnosticAndHypothesis(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	originalTarget, _ := selectTwoTutorTargets(t, targets)
	if originalTarget.OriginalQuestion == nil {
		t.Fatalf("展开目标未保留资料原题: %+v", originalTarget)
	}

	state.SelectTarget(originalTarget.ID)
	if state.SelectedTargetID != originalTarget.ID {
		t.Fatalf("SelectTarget 未选中目标: got=%q want=%q", state.SelectedTargetID, originalTarget.ID)
	}

	state.ExplainSelectedTargetAsync(false)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("先学后练讲解失败: %s", state.ErrorBanner)
	}
	if state.TeachingMode != memory.ModeExplain {
		t.Fatalf("讲解后 TeachingMode = %q, want explain", state.TeachingMode)
	}
	explainMessage := findTutorMessage(state, "tutor", "先学后练")
	if explainMessage == nil {
		t.Fatalf("未生成先学后练消息: %+v", state.Messages)
	}
	for _, want := range []string{"学完能做什么", "讲解", "短例"} {
		if !strings.Contains(explainMessage.Body, want) {
			t.Fatalf("讲解消息缺少 %q: %s", want, explainMessage.Body)
		}
	}
	if strings.Contains(explainMessage.Body, originalTarget.OriginalQuestion.Question) {
		t.Fatalf("讲解短例不得照抄资料原题: %s", explainMessage.Body)
	}

	state.FollowUpTutorAsync("为什么先确定参与范围？", false, false)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("连续追问失败: %s", state.ErrorBanner)
	}
	followUp := findTutorMessage(state, "tutor", "私人老师")
	if followUp == nil || strings.TrimSpace(followUp.Body) == "" {
		t.Fatalf("连续追问未返回回答: %+v", state.Messages)
	}
	if strings.Contains(followUp.Body, originalTarget.OriginalQuestion.Question) {
		t.Fatalf("连续追问不应泄露资料原题: %s", followUp.Body)
	}

	state.RefreshRecommendationAsync("")
	settle(state)
	if state.ErrorBanner != "" || state.LatestRecommendation == nil || state.LatestRecommendation.WhyNow == "" {
		t.Fatalf("证据驱动推荐未生成: err=%q rec=%+v", state.ErrorBanner, state.LatestRecommendation)
	}

	state.SwitchTeachingModeAsync("diagnostic")
	settle(state)
	if state.ErrorBanner != "" || state.TeachingMode != memory.ModeAssessment {
		t.Fatalf("显式切换直接考失败: err=%q mode=%q", state.ErrorBanner, state.TeachingMode)
	}

	state.StartSingleDiagnosticAsync(true)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("单点摸底失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity == nil || state.ActiveActivity.Kind != memory.ActivitySingleDiagnostic {
		t.Fatalf("未进入单点摸底活动: %+v", state.ActiveActivity)
	}
	if state.ActiveSnapshot == nil || state.ActiveSnapshot.Question != originalTarget.OriginalQuestion.Question {
		t.Fatalf("优先原题摸底未使用资料原题: %+v", state.ActiveSnapshot)
	}

	state.SubmitActiveItemAttemptAsync("甲，因为我把参与投票的对象范围理解成了得票最少的几个")
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("提交摸底作答失败: %s", state.ErrorBanner)
	}
	if len(state.ActiveEvidence) == 0 {
		t.Fatalf("摸底后未刷新能力证据: %+v", state.ActiveEvidence)
	}
	if len(state.ActiveHypotheses) == 0 || !state.ShowHypothesisBar {
		t.Fatalf("失分后未展示错因假设: hypotheses=%+v show=%v", state.ActiveHypotheses, state.ShowHypothesisBar)
	}
	hypothesis := state.ActiveHypotheses[len(state.ActiveHypotheses)-1]
	if hypothesis.Status != memory.HypothesisProposed {
		t.Fatalf("新错因假设状态 = %q, want proposed", hypothesis.Status)
	}

	state.CorrectHypothesisAsync(hypothesis.ID, memory.HypothesisConfirmed, "我把参与范围理解反了")
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("纠正错因假设失败: %s", state.ErrorBanner)
	}
	confirmed := false
	for _, current := range state.ActiveHypotheses {
		if current.ID == hypothesis.ID {
			confirmed = current.Status == memory.HypothesisConfirmed &&
				current.StudentCorrection == "我把参与范围理解反了"
		}
	}
	if !confirmed || state.HypothesisCorrection != "我把参与范围理解反了" {
		t.Fatalf("错因假设纠正未保存: hypotheses=%+v correction=%q", state.ActiveHypotheses, state.HypothesisCorrection)
	}

	state.StartSinglePracticeAsync(true)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("基于错因假设生成变题失败: %s", state.ErrorBanner)
	}
	if state.ActiveIntent == nil || state.ActiveIntent.ChangeKind != "discrimination" ||
		state.ActiveIntent.CorrectPrediction == "" ||
		state.ActiveIntent.CorrectPrediction == state.ActiveIntent.OldErrorPrediction {
		t.Fatalf("辨别力变题意图不完整: %+v", state.ActiveIntent)
	}
}

func TestTutorHelpConfirmationChainAndItemIsolation(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	firstTarget, secondTarget := selectTwoTutorTargets(t, targets)

	state.SelectTarget(firstTarget.ID)
	state.StartSingleDiagnosticAsync(false)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("创建第一题失败: %s", state.ErrorBanner)
	}
	firstItem, ok := state.currentTutorItem()
	if !ok {
		t.Fatal("第一题缺少当前题位")
	}
	question := "为什么这道题要先确认条件？"

	state.FollowUpTutorAsync(question, false, false)
	settle(state)
	if !state.PendingHelpConfirm || state.PendingHelpQuestion != question {
		t.Fatalf("求助未进入确认态: pending=%v question=%q", state.PendingHelpConfirm, state.PendingHelpQuestion)
	}
	if helpStageCount(helpEventsForItem(t, state, firstItem.ID), memory.HelpDisplayed) != 0 {
		t.Fatal("待确认阶段不应展示帮助")
	}

	state.CancelPendingHelp()
	settle(state)
	if state.PendingHelpConfirm {
		t.Fatal("取消求助后 PendingHelpConfirm 应为 false")
	}
	events := helpEventsForItem(t, state, firstItem.ID)
	if helpStageCount(events, memory.HelpCancelled) == 0 || helpStageCount(events, memory.HelpDisplayed) != 0 {
		t.Fatalf("取消求助事件链不符: %+v", events)
	}

	state.FollowUpTutorAsync(question, false, false)
	settle(state)
	state.DeferPendingHelpAsync()
	settle(state)
	if state.PendingHelpConfirm {
		t.Fatal("推迟求助后 PendingHelpConfirm 应为 false")
	}
	events = helpEventsForItem(t, state, firstItem.ID)
	if helpStageCount(events, memory.HelpDeferred) == 0 || helpStageCount(events, memory.HelpDisplayed) != 0 {
		t.Fatalf("推迟求助事件链不符: %+v", events)
	}
	updatedFirst, err := state.harness.Store().GetActivityItem(firstItem.ID)
	if err != nil {
		t.Fatalf("读取第一题失败: %v", err)
	}
	if !strings.Contains(updatedFirst.FollowupNote, question) {
		t.Fatalf("推迟求助未写入待追问笔记: %q", updatedFirst.FollowupNote)
	}

	state.FollowUpTutorAsync(question, false, false)
	settle(state)
	state.ConfirmPendingHelpAsync()
	settle(state)
	if state.ErrorBanner != "" || state.PendingHelpConfirm {
		t.Fatalf("确认求助失败: err=%q pending=%v", state.ErrorBanner, state.PendingHelpConfirm)
	}
	events = helpEventsForItem(t, state, firstItem.ID)
	if helpStageCount(events, memory.HelpRequested) == 0 ||
		helpStageCount(events, memory.HelpAuthorized) == 0 ||
		helpStageCount(events, memory.HelpDisplayed) == 0 {
		t.Fatalf("确认求助未记录完整事件链: %+v", events)
	}
	reply := findTutorMessage(state, "tutor", "私人老师")
	if reply == nil || reply.Badge != "已展示帮助" || strings.TrimSpace(reply.Body) == "" {
		t.Fatalf("确认后未展示已确认帮助: %+v", reply)
	}

	state.SubmitActiveItemAttemptAsync(activeExpectedAnswer(t, state))
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("提交第一题失败: %s", state.ErrorBanner)
	}
	firstEvidence, err := state.harness.ListTargetEvidence(memory.EvidenceFilter{ItemID: firstItem.ID})
	if err != nil || len(firstEvidence) == 0 {
		t.Fatalf("读取第一题证据失败: err=%v evidence=%+v", err, firstEvidence)
	}
	latestFirst := firstEvidence[len(firstEvidence)-1]
	if !latestFirst.HelpDisplayed || latestFirst.Independence != memory.IndepAssisted {
		t.Fatalf("已展示帮助应只污染第一题: %+v", latestFirst)
	}

	state.SelectTarget(secondTarget.ID)
	state.StartSingleDiagnosticAsync(false)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("创建第二题失败: %s", state.ErrorBanner)
	}
	secondItem, ok := state.currentTutorItem()
	if !ok {
		t.Fatal("第二题缺少当前题位")
	}
	if helpStageCount(helpEventsForItem(t, state, secondItem.ID), memory.HelpDisplayed) != 0 {
		t.Fatal("第二题不应继承第一题的帮助事件")
	}
	state.SubmitActiveItemAttemptAsync(activeExpectedAnswer(t, state))
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("提交第二题失败: %s", state.ErrorBanner)
	}
	secondEvidence, err := state.harness.ListTargetEvidence(memory.EvidenceFilter{ItemID: secondItem.ID})
	if err != nil || len(secondEvidence) == 0 {
		t.Fatalf("读取第二题证据失败: err=%v evidence=%+v", err, secondEvidence)
	}
	latestSecond := secondEvidence[len(secondEvidence)-1]
	if latestSecond.HelpDisplayed || latestSecond.Independence != memory.IndepIndependent {
		t.Fatalf("第一题帮助不应污染第二题: %+v", latestSecond)
	}

	state.StartSingleDiagnosticAsync(false)
	settle(state)
	thirdItem, ok := state.currentTutorItem()
	if !ok {
		t.Fatal("第三题缺少当前题位")
	}
	state.RequestActiveItemHelpAsync(1)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("请求分级提示失败: %s", state.ErrorBanner)
	}
	if !state.PendingHelpConfirm || state.PendingHelpKind != "hint_L1" || state.PendingHelpLevel != 1 {
		t.Fatalf("L1 提示应先进入确认态: confirm=%v kind=%q level=%d",
			state.PendingHelpConfirm, state.PendingHelpKind, state.PendingHelpLevel)
	}
	thirdEvents := helpEventsForItem(t, state, thirdItem.ID)
	if helpStageCount(thirdEvents, memory.HelpRequested) == 0 ||
		helpStageCount(thirdEvents, memory.HelpAuthorized) != 0 ||
		helpStageCount(thirdEvents, memory.HelpDisplayed) != 0 {
		t.Fatalf("确认前不应授权或展示提示: %+v", thirdEvents)
	}
	state.ConfirmPendingHelpAsync()
	settle(state)
	if state.ErrorBanner != "" || state.PendingHelpConfirm {
		t.Fatalf("确认分级提示失败: err=%q pending=%v", state.ErrorBanner, state.PendingHelpConfirm)
	}
	thirdEvents = helpEventsForItem(t, state, thirdItem.ID)
	if helpStageCount(thirdEvents, memory.HelpRequested) == 0 ||
		helpStageCount(thirdEvents, memory.HelpAuthorized) == 0 ||
		helpStageCount(thirdEvents, memory.HelpDisplayed) == 0 {
		t.Fatalf("分级提示事件链不完整: %+v", thirdEvents)
	}
	if hintMessage := findTutorMessage(state, "hint", "L1 提示"); hintMessage == nil || hintMessage.Body == "" {
		t.Fatalf("分级提示未展示消息: %+v", state.Messages)
	}
}

func TestTutorExamRestartDebriefExportAndTargetedFollowUp(t *testing.T) {
	state, configDir := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)

	state.SelectTarget(targets[0].ID)
	state.StartSingleDiagnosticAsync(false)
	settle(state)
	state.SubmitActiveItemAttemptAsync("错误结论，因为我把适用条件看反了")
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("准备组卷历史记录失败: %s", state.ErrorBanner)
	}
	_ = activeWeaknessForTarget(t, state, targets[0].ID)

	if len(state.QuickRefCards) == 0 {
		t.Fatal("导入后应生成速查卡")
	}
	state.SelectExamTargetsForCard(state.QuickRefCards[0])
	if state.ErrorBanner != "" || len(state.ExamSelectedTargetIDs) == 0 {
		t.Fatalf("速查卡选入组卷范围失败: err=%q selected=%+v", state.ErrorBanner, state.ExamSelectedTargetIDs)
	}
	state.ExamSelectedTargetIDs = map[string]bool{}
	state.ExamNaturalInput = "第1到2章，半小时，多考我以前弄混的地方"
	state.PlanExamFromQuickRefAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("自然语言组卷计划失败: %s", state.ErrorBanner)
	}
	if state.PendingExamPlan == nil || state.PendingExamActivityID == "" {
		t.Fatalf("组卷计划预览为空: plan=%+v activity=%q", state.PendingExamPlan, state.PendingExamActivityID)
	}
	if state.PendingExamPlan.Kind != memory.ActivityFocusedExam ||
		state.PendingExamPlan.TimeLimitSec != 1800 ||
		state.PendingExamPlan.PlannedQuestionCount < 2 {
		t.Fatalf("自然语言组卷推断不符: %+v", state.PendingExamPlan)
	}
	for _, target := range targets {
		if target.Chapter != "第1章" && target.Chapter != "第2章" {
			t.Fatalf("测试目标章节未按自然语言范围命名: %+v", target)
		}
	}

	state.ConfirmAndFreezeExamAsync(2)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("确认冻结整卷失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity == nil || state.ActiveActivity.Lifecycle != memory.LifecycleActive ||
		len(state.ActiveItems) != 2 {
		t.Fatalf("整卷冻结状态不符: activity=%+v items=%d", state.ActiveActivity, len(state.ActiveItems))
	}
	examID := state.ActiveActivity.ID

	state.SaveActiveItemDraft("第一题草稿")
	settle(state)
	if state.ErrorBanner != "" || state.DraftDirty {
		t.Fatalf("保存第一题草稿失败: err=%q dirty=%v", state.ErrorBanner, state.DraftDirty)
	}
	state.ToggleActiveItemUnsure()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("标记第一题没把握失败: %s", state.ErrorBanner)
	}
	state.SaveActiveItemFollowupNote("第一题交卷后再讲")
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("保存第一题待追问失败: %s", state.ErrorBanner)
	}

	state.SelectExamItem(1)
	if state.ErrorBanner != "" || state.CurrentItemIndex != 1 {
		t.Fatalf("切换第二题失败: err=%q index=%d", state.ErrorBanner, state.CurrentItemIndex)
	}
	state.SaveActiveItemDraft("第二题草稿")
	settle(state)
	state.ToggleActiveItemUnsure()
	settle(state)
	state.SaveActiveItemFollowupNote("第二题交卷后再讲")
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("保存第二题标记与待追问失败: %s", state.ErrorBanner)
	}
	if err := state.Close(); err != nil {
		t.Fatalf("关闭第一个 AppState 失败: %v", err)
	}

	restarted, err := NewAppState(StateOptions{ConfigDir: configDir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("重启 AppState 失败: %v", err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	if restarted.ErrorBanner != "" {
		t.Fatalf("重启恢复状态失败: %s", restarted.ErrorBanner)
	}
	if restarted.ActiveActivity == nil || restarted.ActiveActivity.ID != examID ||
		len(restarted.ActiveItems) != 2 || restarted.CurrentItemIndex != 1 {
		t.Fatalf("重启后整卷题位未恢复: activity=%+v items=%d index=%d",
			restarted.ActiveActivity, len(restarted.ActiveItems), restarted.CurrentItemIndex)
	}
	if restarted.AnswerInput != "第二题草稿" ||
		restarted.ActiveItems[0].DraftText != "第一题草稿" ||
		restarted.ActiveItems[1].DraftText != "第二题草稿" {
		t.Fatalf("重启后草稿未恢复: input=%q items=%+v", restarted.AnswerInput, restarted.ActiveItems)
	}
	if !restarted.ActiveItems[0].FlaggedUnsure ||
		!restarted.ActiveItems[1].FlaggedUnsure ||
		restarted.ActiveItems[1].FollowupNote != "第二题交卷后再讲" {
		t.Fatalf("重启后标记或待追问未恢复: %+v", restarted.ActiveItems)
	}
	if !restarted.TutorResumeAvailable || !strings.Contains(restarted.TutorResumeSummary, "已保存草稿") {
		t.Fatalf("重启后恢复提示不符: available=%v summary=%q",
			restarted.TutorResumeAvailable, restarted.TutorResumeSummary)
	}

	restarted.ResumeLastActivityAsync()
	settle(restarted)
	if restarted.ErrorBanner != "" || restarted.TutorResumeAvailable ||
		restarted.CurrentItemIndex != 1 || restarted.AnswerInput != "第二题草稿" {
		t.Fatalf("继续上次活动未精确恢复: err=%q available=%v index=%d input=%q",
			restarted.ErrorBanner, restarted.TutorResumeAvailable,
			restarted.CurrentItemIndex, restarted.AnswerInput)
	}
	if restarted.ActiveItems[1].FollowupNote != "第二题交卷后再讲" {
		t.Fatalf("继续上次活动后待追问丢失: %+v", restarted.ActiveItems[1])
	}

	restarted.AnswerInput = activeExpectedAnswer(t, restarted)
	restarted.SubmitActiveExamAsync()
	settle(restarted)
	if restarted.ErrorBanner != "" {
		t.Fatalf("提交整卷失败: %s", restarted.ErrorBanner)
	}
	if restarted.LatestExamDebrief == nil || !restarted.LatestExamDebrief.FullyGraded {
		t.Fatalf("交卷讲评未生成: %+v", restarted.LatestExamDebrief)
	}
	if restarted.LatestExamDebrief.ScoreEarned <= 0 ||
		restarted.LatestExamDebrief.ScoreEarned >= restarted.LatestExamDebrief.ScoreTotal ||
		restarted.LatestExamDebrief.TopBottleneckItemID == "" ||
		restarted.LatestExamDebrief.TopBottleneckTargetID == "" {
		t.Fatalf("整卷应一题得分、一题失分: %+v", restarted.LatestExamDebrief)
	}
	originalScore := restarted.LatestExamDebrief.ScoreEarned

	restarted.ExportActiveExamMarkdown(false)
	if restarted.ErrorBanner != "" || restarted.ExamExportPreview == "" {
		t.Fatalf("导出空白卷失败: err=%q", restarted.ErrorBanner)
	}
	blankPreview := restarted.ExamExportPreview
	restarted.ExportActiveExamMarkdown(true)
	if restarted.ErrorBanner != "" || restarted.ExamExportPreview == "" ||
		restarted.ExamExportPreview == blankPreview {
		t.Fatalf("导出解析版失败: err=%q", restarted.ErrorBanner)
	}
	for _, suffix := range []string{"blank", "answers"} {
		path := filepath.Join(configDir, "notes", "exams", examID+"-"+suffix+".md")
		if data, err := os.ReadFile(path); err != nil || len(data) == 0 {
			t.Fatalf("整卷导出文件缺失 %s: err=%v", path, err)
		}
	}

	restarted.StartTargetedFollowUpFromExamAsync()
	settle(restarted)
	if restarted.ErrorBanner != "" {
		t.Fatalf("针对失分生成变题失败: %s", restarted.ErrorBanner)
	}
	if restarted.ActiveActivity == nil || restarted.ActiveActivity.ID == examID {
		t.Fatalf("失分变题未创建新活动: %+v", restarted.ActiveActivity)
	}
	if restarted.ActiveItems[0].ParentItemID == "" ||
		restarted.ActiveItems[0].ParentAttemptID == "" ||
		restarted.ActiveSnapshot == nil {
		t.Fatalf("失分变题缺少可追溯来源: %+v", restarted.ActiveItems[0])
	}
	originalExam, err := restarted.harness.GetActivity(examID)
	if err != nil {
		t.Fatalf("读取原卷失败: %v", err)
	}
	if originalExam.ScoreEarned != originalScore || originalExam.Lifecycle != memory.LifecycleGraded {
		t.Fatalf("失分变题改动了原卷成绩或状态: %+v", originalExam)
	}
}

func TestTutorUnifiedRetestClosesOnlyBoundWeakness(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	firstTarget, secondTarget := selectTwoTutorTargets(t, targets)

	failTarget := func(targetID string) memory.Weakness {
		state.SelectTarget(targetID)
		state.StartSingleDiagnosticAsync(false)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("为 %q 创建摸底题失败: %s", targetID, state.ErrorBanner)
		}
		state.SubmitActiveItemAttemptAsync("错误结论，因为我把适用条件看反了")
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("为 %q 提交错误答案失败: %s", targetID, state.ErrorBanner)
		}
		return activeWeaknessForTarget(t, state, targetID)
	}

	firstWeakness := failTarget(firstTarget.ID)
	secondWeakness := failTarget(secondTarget.ID)
	if firstWeakness.ID == secondWeakness.ID {
		t.Fatal("两个不同目标应生成两个独立盲区")
	}
	activeWeaknesses, err := state.harness.ListWeaknesses(memory.WeaknessFilter{Status: memory.WeaknessActive})
	if err != nil || len(activeWeaknesses) != 2 {
		t.Fatalf("应有两个活跃盲区: err=%v weaknesses=%+v", err, activeWeaknesses)
	}

	state.StartTargetRetestUnifiedAsync(firstWeakness.ID)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("开启统一复测失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity == nil || state.ActiveActivity.Kind != memory.ActivityRetest {
		t.Fatalf("统一复测活动类型不符: %+v", state.ActiveActivity)
	}
	retestItem, ok := state.currentTutorItem()
	if !ok || retestItem.RetestWeaknessID != firstWeakness.ID ||
		retestItem.TargetID != firstTarget.ID {
		t.Fatalf("复测未绑定指定盲区: %+v", retestItem)
	}
	state.SubmitActiveItemAttemptAsync(activeExpectedAnswer(t, state))
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("提交统一复测失败: %s", state.ErrorBanner)
	}

	closed, err := state.harness.Store().GetWeakness(firstWeakness.ID)
	if err != nil {
		t.Fatalf("读取已复测盲区失败: %v", err)
	}
	remaining, err := state.harness.Store().GetWeakness(secondWeakness.ID)
	if err != nil {
		t.Fatalf("读取另一个盲区失败: %v", err)
	}
	if closed.Status != memory.WeaknessResolved {
		t.Fatalf("绑定盲区未关闭: %+v", closed)
	}
	if remaining.Status != memory.WeaknessActive {
		t.Fatalf("另一个盲区不应被关闭: %+v", remaining)
	}
}

func TestTutorAppealAndPersonalMarksStaySeparated(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	target, _ := selectTwoTutorTargets(t, targets)

	state.SelectTarget(target.ID)
	state.StartSingleDiagnosticAsync(false)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("创建申诉题失败: %s", state.ErrorBanner)
	}
	item, ok := state.currentTutorItem()
	if !ok {
		t.Fatal("申诉题缺少当前题位")
	}

	state.FollowUpTutorAsync("为什么这里要先看条件？", false, false)
	settle(state)
	state.ConfirmPendingHelpAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("记录求助失败: %s", state.ErrorBanner)
	}
	beforeHelp := helpEventsForItem(t, state, item.ID)
	if helpStageCount(beforeHelp, memory.HelpDisplayed) == 0 {
		t.Fatalf("申诉前应已有已展示帮助记录: %+v", beforeHelp)
	}

	state.SubmitActiveItemAttemptAsync("我的推理语义正确，但结论写成了旧标记")
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("提交失分答案失败: %s", state.ErrorBanner)
	}
	weakness := activeWeaknessForTarget(t, state, target.ID)
	attempts, err := state.harness.ListAttemptsByItem(item.ID)
	if err != nil || len(attempts) == 0 {
		t.Fatalf("读取申诉前作答失败: err=%v attempts=%+v", err, attempts)
	}
	attempt := attempts[len(attempts)-1]
	priorScore := attempt.EarnedScore

	state.FileAndResolveAppealAsync(item.ID, attempt.ID, "我的回答语义等价，应该改判")
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("申诉复核失败: %s", state.ErrorBanner)
	}
	appeals, err := state.harness.ListGradeAppeals(memory.AppealFilter{ItemID: item.ID})
	if err != nil || len(appeals) == 0 {
		t.Fatalf("读取申诉记录失败: err=%v appeals=%+v", err, appeals)
	}
	resolvedAppeal := appeals[len(appeals)-1]
	if resolvedAppeal.Status != memory.AppealOverturned || resolvedAppeal.NewScore <= resolvedAppeal.PriorScore {
		t.Fatalf("正式申诉未改判: %+v", resolvedAppeal)
	}
	afterAttempt, err := state.harness.Store().GetAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("读取改判后作答失败: %v", err)
	}
	if afterAttempt.EarnedScore <= priorScore {
		t.Fatalf("改判后作答得分未提升: %.2f -> %.2f", priorScore, afterAttempt.EarnedScore)
	}
	evidence, err := state.harness.ListTargetEvidence(memory.EvidenceFilter{
		TargetID:    target.ID,
		ItemID:      item.ID,
		OnlyCurrent: true,
	})
	if err != nil || len(evidence) == 0 {
		t.Fatalf("读取改判后证据失败: err=%v evidence=%+v", err, evidence)
	}
	latestEvidence := evidence[len(evidence)-1]
	if !latestEvidence.Passed || latestEvidence.ScoreRatio != 1 || !latestEvidence.HelpDisplayed ||
		latestEvidence.Independence != memory.IndepAssisted {
		t.Fatalf("申诉改判未更新当前证据: %+v", latestEvidence)
	}
	afterHelp := helpEventsForItem(t, state, item.ID)
	if len(afterHelp) != len(beforeHelp) ||
		helpStageCount(afterHelp, memory.HelpDisplayed) != helpStageCount(beforeHelp, memory.HelpDisplayed) {
		t.Fatalf("申诉不得删除原有求助事实: before=%+v after=%+v", beforeHelp, afterHelp)
	}
	for _, event := range afterHelp {
		if event.Stage == memory.HelpDisplayed && !event.TaintsIndependence {
			t.Fatalf("已展示帮助的污染事实被改动: %+v", event)
		}
	}

	beforeTarget, err := state.harness.GetLearningTarget(target.ID)
	if err != nil {
		t.Fatalf("读取个人标记前目标失败: %v", err)
	}
	state.SetPersonalTargetTagAsync(target.ID, memory.PersonalTagManualKnown, "个人已会")
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("保存个人目标标记失败: %s", state.ErrorBanner)
	}
	afterTarget, err := state.harness.GetLearningTarget(target.ID)
	if err != nil {
		t.Fatalf("读取个人标记后目标失败: %v", err)
	}
	if afterTarget.PersonalTag != memory.PersonalTagManualKnown ||
		afterTarget.PersonalNote != "个人已会" {
		t.Fatalf("个人目标标记未保存: %+v", afterTarget)
	}
	if afterTarget.Status != beforeTarget.Status ||
		afterTarget.SemanticVersion != beforeTarget.SemanticVersion {
		t.Fatalf("个人目标标记改动了客观状态或语义版本: before=%+v after=%+v", beforeTarget, afterTarget)
	}

	beforeWeakness, err := state.harness.Store().GetWeakness(weakness.ID)
	if err != nil {
		t.Fatalf("读取个人归档前盲区失败: %v", err)
	}
	state.SetWeaknessPersonalArchivedAsync(weakness.ID, true)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("保存盲区个人归档失败: %s", state.ErrorBanner)
	}
	afterWeakness, err := state.harness.Store().GetWeakness(weakness.ID)
	if err != nil {
		t.Fatalf("读取个人归档后盲区失败: %v", err)
	}
	if !afterWeakness.PersonalArchived {
		t.Fatalf("盲区个人归档未保存: %+v", afterWeakness)
	}
	if afterWeakness.Status != beforeWeakness.Status ||
		afterWeakness.TargetSemanticVersion != beforeWeakness.TargetSemanticVersion {
		t.Fatalf("盲区个人归档改动了客观状态或语义版本: before=%+v after=%+v", beforeWeakness, afterWeakness)
	}
}

func planAndFreezeTutorExam(t *testing.T, state *AppState, natural string, maxItems int) {
	t.Helper()
	state.ExamSelectedTargetIDs = map[string]bool{}
	state.ExamNaturalInput = natural
	state.PlanExamFromQuickRefAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("生成组卷计划失败(%q): %s", natural, state.ErrorBanner)
	}
	if state.PendingExamPlan == nil || state.PendingExamActivityID == "" {
		t.Fatalf("组卷计划预览为空(%q)", natural)
	}
	state.ConfirmAndFreezeExamAsync(maxItems)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("冻结整卷失败(%q): %s", natural, state.ErrorBanner)
	}
	if state.ActiveActivity == nil || !isExamActivity(*state.ActiveActivity) {
		t.Fatalf("冻结后未进入整卷活动(%q): %+v", natural, state.ActiveActivity)
	}
}

func TestTutorAfterSubmitExamDraftOnlyAndAskGuard(t *testing.T) {
	state, _ := newHeadlessState(t)
	importAndExpandTutorTargets(t, state)
	planAndFreezeTutorExam(t, state, "第1到2章，1题", 1)

	if !state.IsAfterSubmitExamActive() {
		t.Fatal("未交卷整卷应处于 after_submit 状态")
	}
	item, ok := state.CurrentTutorItem()
	if !ok {
		t.Fatal("整卷缺少当前题位")
	}

	state.AnswerInput = "第一版草稿"
	state.SubmitActiveItemAttemptAsync("第一版草稿")
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("整卷保存草稿失败: %s", state.ErrorBanner)
	}
	if state.StatusBanner != "草稿已保存；点击「交卷讲评」后统一判分。" {
		t.Fatalf("整卷草稿状态提示不符: %q", state.StatusBanner)
	}
	if state.DraftDirty || state.AnswerInput != "第一版草稿" {
		t.Fatalf("整卷草稿未同步到内存: dirty=%v input=%q", state.DraftDirty, state.AnswerInput)
	}
	latest, err := state.harness.Store().GetActivityItem(item.ID)
	if err != nil || latest.DraftText != "第一版草稿" {
		t.Fatalf("整卷草稿未落库: err=%v item=%+v", err, latest)
	}
	attempts, err := state.harness.ListAttemptsByItem(item.ID)
	if err != nil {
		t.Fatalf("读取整卷作答历史失败: %v", err)
	}
	if len(attempts) != 0 {
		t.Fatalf("未交卷整卷不得创建评分作答: %+v", attempts)
	}

	state.AnswerInput = "第二版草稿"
	state.SubmitActiveItemAttemptAsync("第二版草稿")
	settle(state)
	if state.ErrorBanner != "" || state.StatusBanner != "草稿已保存；点击「交卷讲评」后统一判分。" {
		t.Fatalf("整卷改答只应保存草稿: err=%q status=%q", state.ErrorBanner, state.StatusBanner)
	}
	latest, err = state.harness.Store().GetActivityItem(item.ID)
	if err != nil || latest.DraftText != "第二版草稿" {
		t.Fatalf("整卷改答草稿未更新: err=%v item=%+v", err, latest)
	}
	attempts, err = state.harness.ListAttemptsByItem(item.ID)
	if err != nil || len(attempts) != 0 {
		t.Fatalf("整卷改答不得调用评分提交: err=%v attempts=%+v", err, attempts)
	}

	state.SaveActiveExamDraftExplicit("第二版草稿")
	if state.ErrorBanner != "" || state.StatusBanner != "草稿已保存；点击「交卷讲评」后统一判分。" {
		t.Fatalf("相同内容显式保存草稿不应报错: err=%q status=%q", state.ErrorBanner, state.StatusBanner)
	}

	examID := state.ActiveActivity.ID
	state.AskQuestionAsync()
	if state.ErrorBanner != "当前整卷尚未交卷，请先完成并点击「交卷讲评」，或点「新对话」另开学习会话。" {
		t.Fatalf("未交卷整卷出题拦截提示不符: %q", state.ErrorBanner)
	}
	if state.ActiveActivity == nil || state.ActiveActivity.ID != examID {
		t.Fatalf("未交卷整卷出题拦截不应清空当前整卷: %+v", state.ActiveActivity)
	}

	state.AnswerInput = "第二版草稿"
	state.SubmitActiveExamAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("交卷讲评失败: %s", state.ErrorBanner)
	}
	if state.LatestExamDebrief == nil || !state.LatestExamDebrief.FullyGraded {
		t.Fatalf("交卷后未生成完整讲评: %+v", state.LatestExamDebrief)
	}
	if state.IsAfterSubmitExamActive() {
		t.Fatal("交卷后不应仍处于 after_submit 状态")
	}
	attempts, err = state.harness.ListAttemptsByItem(item.ID)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("交卷讲评应创建 1 条正式评分作答: err=%v attempts=%+v", err, attempts)
	}

	state.SaveActiveItemDraft("交卷后不应落库")
	if state.ErrorBanner != "" {
		t.Fatalf("交卷后保存草稿不应报错: %s", state.ErrorBanner)
	}
	if state.AnswerInput != "交卷后不应落库" {
		t.Fatalf("交卷后草稿仅应更新输入框: %q", state.AnswerInput)
	}
	latest, err = state.harness.Store().GetActivityItem(item.ID)
	if err != nil || latest.DraftText != "第二版草稿" {
		t.Fatalf("已交卷整卷草稿不得被改写: err=%v item=%+v", err, latest)
	}
}

func TestTutorSessionSwitchSavesDraftAndIsolatesActivities(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	firstTarget, secondTarget := selectTwoTutorTargets(t, targets)

	state.SelectTarget(firstTarget.ID)
	state.StartSingleDiagnosticAsync(false)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("创建第一会话活动失败: %s", state.ErrorBanner)
	}
	firstActivity := *state.ActiveActivity
	firstItem, ok := state.CurrentTutorItem()
	if !ok {
		t.Fatal("第一会话缺少当前题位")
	}
	oldSessionID := state.ActiveSession.ID
	state.AnswerInput = "切换会话前的草稿"

	state.StartNewSourceSession(state.SelectedSourceID)
	if state.ErrorBanner != "" {
		t.Fatalf("开启新会话失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity != nil || len(state.ActiveItems) != 0 {
		t.Fatalf("新会话不应继承旧活动: activity=%+v items=%d", state.ActiveActivity, len(state.ActiveItems))
	}
	if state.ActiveSession == nil || state.ActiveSession.ID == oldSessionID {
		t.Fatalf("未创建独立新会话: session=%+v", state.ActiveSession)
	}
	savedFirst, err := state.harness.Store().GetActivityItem(firstItem.ID)
	if err != nil || savedFirst.DraftText != "切换会话前的草稿" {
		t.Fatalf("切换会话前未保存旧会话草稿: err=%v item=%+v", err, savedFirst)
	}
	state.RefreshTutorStateInternal()
	if state.ActiveActivity != nil {
		t.Fatalf("新会话刷新不应拉入旧会话活动: %+v", state.ActiveActivity)
	}

	state.SelectTarget(secondTarget.ID)
	state.StartSingleDiagnosticAsync(false)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("创建第二会话活动失败: %s", state.ErrorBanner)
	}
	secondActivity := *state.ActiveActivity
	secondItem, ok := state.CurrentTutorItem()
	if !ok {
		t.Fatal("第二会话缺少当前题位")
	}
	state.AnswerInput = "第二会话切走前的草稿"

	state.SelectSession(oldSessionID)
	if state.ErrorBanner != "" {
		t.Fatalf("切回旧会话失败: %s", state.ErrorBanner)
	}
	if state.ActiveSession == nil || state.ActiveSession.ID != oldSessionID {
		t.Fatalf("未切回旧会话: session=%+v", state.ActiveSession)
	}
	if state.ActiveActivity == nil || state.ActiveActivity.ID != firstActivity.ID ||
		state.ActiveActivity.SessionID != oldSessionID {
		t.Fatalf("切回旧会话后加载了错误活动: %+v", state.ActiveActivity)
	}
	if state.AnswerInput != "切换会话前的草稿" {
		t.Fatalf("切回旧会话未恢复旧草稿: %q", state.AnswerInput)
	}
	savedSecond, err := state.harness.Store().GetActivityItem(secondItem.ID)
	if err != nil || savedSecond.DraftText != "第二会话切走前的草稿" {
		t.Fatalf("切走前未保存第二会话草稿: err=%v item=%+v", err, savedSecond)
	}
	if secondActivity.SessionID == oldSessionID {
		t.Fatalf("第二会话活动归属异常: %+v", secondActivity)
	}

	state.ActiveActivity.SessionID = "foreign-session"
	state.AnswerInput = "不应写入旧会话"
	state.SaveActiveItemDraft("不应写入旧会话")
	latestFirst, err := state.harness.Store().GetActivityItem(firstItem.ID)
	if err != nil || latestFirst.DraftText != "切换会话前的草稿" {
		t.Fatalf("错配活动草稿被串写: err=%v item=%+v", err, latestFirst)
	}
	state.SubmitActiveItemAttemptAsync("不应写入旧会话")
	if state.ErrorBanner == "" {
		t.Fatal("错配活动提交应报错")
	}
	attempts, err := state.harness.ListAttemptsByItem(firstItem.ID)
	if err != nil || len(attempts) != 0 {
		t.Fatalf("错配活动不得提交评分: err=%v attempts=%+v", err, attempts)
	}
	state.ErrorBanner = ""
	state.ToggleActiveItemUnsure()
	if state.ErrorBanner == "" {
		t.Fatal("错配活动标记应报错")
	}
	latestFirst, _ = state.harness.Store().GetActivityItem(firstItem.ID)
	if latestFirst.FlaggedUnsure {
		t.Fatal("错配活动不得写入题目标记")
	}
	state.ErrorBanner = ""
	state.RequestActiveItemHelpAsync(1)
	if state.ErrorBanner == "" {
		t.Fatal("错配活动请求提示应报错")
	}
	helpEvents, err := state.harness.ListHelpEvents(memory.HelpEventFilter{ItemID: firstItem.ID})
	if err != nil || len(helpEvents) != 0 {
		t.Fatalf("错配活动不得记录求助: err=%v events=%+v", err, helpEvents)
	}
}

func TestTutorAskQuestionClearsStaleTutorActivity(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	state.SelectTarget(targets[0].ID)
	state.StartSingleDiagnosticAsync(false)
	settle(state)
	if state.ErrorBanner != "" || state.ActiveActivity == nil {
		t.Fatalf("准备旧私教活动失败: err=%q activity=%+v", state.ErrorBanner, state.ActiveActivity)
	}
	oldActivityID := state.ActiveActivity.ID
	oldSessionID := state.ActiveSession.ID
	state.SourceShieldUnlockedItemID = "stale-unlock"
	state.PendingHelpLevel = 2

	state.AskQuestionAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("生成考察题失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity != nil || len(state.ActiveItems) != 0 {
		t.Fatalf("出题后旧私教活动未清空: activity=%+v items=%d", state.ActiveActivity, len(state.ActiveItems))
	}
	if state.SourceShieldUnlockedItemID != "" || state.PendingHelpLevel != 0 {
		t.Fatalf("出题后旧遮罩或待确认等级未清空: unlock=%q level=%d",
			state.SourceShieldUnlockedItemID, state.PendingHelpLevel)
	}
	if state.ActiveSession == nil || state.ActiveSession.ID != oldSessionID {
		t.Fatalf("出题不应切换会话: %+v", state.ActiveSession)
	}
	questionMessage := findTutorMessage(state, "tutor", "考察题")
	if questionMessage == nil || questionMessage.Badge != "出题" || strings.TrimSpace(questionMessage.Body) == "" {
		t.Fatalf("未生成考察题消息: %+v", state.Messages)
	}
	if _, err := state.harness.GetActivity(oldActivityID); err != nil {
		t.Fatalf("旧活动记录不应被删除: %v", err)
	}
}

func TestTutorL3WarnBeforeHelpCancelConfirmAndDefer(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	state.SelectTarget(targets[0].ID)
	state.StartSingleDiagnosticAsync(false)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("创建摸底题失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity == nil || state.ActiveActivity.HelpPolicy != memory.HelpWarnBefore ||
		state.ActiveActivity.Lifecycle != memory.LifecycleActive {
		t.Fatalf("摸底活动应为 active + warn_before: %+v", state.ActiveActivity)
	}
	item, ok := state.CurrentTutorItem()
	if !ok {
		t.Fatal("摸底题缺少当前题位")
	}

	state.RequestActiveItemHelpAsync(3)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("请求 L3 提示失败: %s", state.ErrorBanner)
	}
	if !state.PendingHelpConfirm || state.PendingHelpKind != "hint_L3" || state.PendingHelpLevel != 3 ||
		state.PendingHelpQuestion != "请求 L3 提示" || state.PendingHelpPrompt == "" {
		t.Fatalf("L3 提示未进入待确认态: confirm=%v kind=%q level=%d question=%q prompt=%q",
			state.PendingHelpConfirm, state.PendingHelpKind, state.PendingHelpLevel,
			state.PendingHelpQuestion, state.PendingHelpPrompt)
	}
	events := helpEventsForItem(t, state, item.ID)
	if helpStageCount(events, memory.HelpRequested) != 1 ||
		helpStageCount(events, memory.HelpAuthorized) != 0 ||
		helpStageCount(events, memory.HelpDisplayed) != 0 {
		t.Fatalf("L3 确认前事件链不符: %+v", events)
	}
	if findTutorMessage(state, "system", "需要确认求助") == nil {
		t.Fatalf("L3 待确认缺少系统提示: %+v", state.Messages)
	}

	state.CancelPendingHelp()
	settle(state)
	if state.PendingHelpConfirm || state.PendingHelpLevel != 0 || state.PendingHelpKind != "" {
		t.Fatalf("取消 L3 后待确认状态未清空: confirm=%v level=%d kind=%q",
			state.PendingHelpConfirm, state.PendingHelpLevel, state.PendingHelpKind)
	}
	events = helpEventsForItem(t, state, item.ID)
	if helpStageCount(events, memory.HelpCancelled) != 1 ||
		helpStageCount(events, memory.HelpAuthorized) != 0 ||
		helpStageCount(events, memory.HelpDisplayed) != 0 {
		t.Fatalf("取消 L3 事件链不符: %+v", events)
	}

	state.RequestActiveItemHelpAsync(3)
	settle(state)
	if !state.PendingHelpConfirm {
		t.Fatal("第二次请求 L3 未进入待确认态")
	}
	state.DeferPendingHelpAsync()
	settle(state)
	if state.PendingHelpConfirm || state.PendingHelpLevel != 0 {
		t.Fatal("推迟 L3 后待确认状态未清空")
	}
	events = helpEventsForItem(t, state, item.ID)
	if helpStageCount(events, memory.HelpDeferred) != 1 ||
		helpStageCount(events, memory.HelpDisplayed) != 0 {
		t.Fatalf("推迟 L3 事件链不符: %+v", events)
	}
	updated, err := state.harness.Store().GetActivityItem(item.ID)
	if err != nil || !strings.Contains(updated.FollowupNote, "请求 L3 提示") {
		t.Fatalf("推迟 L3 未写入待追问笔记: err=%v item=%+v", err, updated)
	}

	state.RequestActiveItemHelpAsync(3)
	settle(state)
	if !state.PendingHelpConfirm || state.PendingHelpLevel != 3 {
		t.Fatal("第三次请求 L3 未进入待确认态")
	}
	state.ConfirmPendingHelpAsync()
	settle(state)
	if state.ErrorBanner != "" || state.PendingHelpConfirm || state.PendingHelpLevel != 0 {
		t.Fatalf("确认 L3 失败: err=%q confirm=%v level=%d",
			state.ErrorBanner, state.PendingHelpConfirm, state.PendingHelpLevel)
	}
	events = helpEventsForItem(t, state, item.ID)
	if helpStageCount(events, memory.HelpRequested) != 3 ||
		helpStageCount(events, memory.HelpAuthorized) != 1 ||
		helpStageCount(events, memory.HelpDisplayed) != 1 {
		t.Fatalf("确认 L3 事件链不符: %+v", events)
	}
	hintMessage := findTutorMessage(state, "hint", "L3 提示")
	if hintMessage == nil || strings.TrimSpace(hintMessage.Body) == "" {
		t.Fatalf("确认 L3 后未展示提示消息: %+v", state.Messages)
	}
}

func TestTutorSourceShieldWarnBeforeAndClosedPolicies(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	state.SelectTarget(targets[0].ID)
	state.StartSingleDiagnosticAsync(false)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("创建摸底题失败: %s", state.ErrorBanner)
	}
	item, ok := state.CurrentTutorItem()
	if !ok {
		t.Fatal("摸底题缺少当前题位")
	}
	if !state.SourceShieldedForActiveItem() || !state.CanUnlockShieldedSource() {
		t.Fatalf("warn_before 活动应遮罩原课件: shielded=%v canUnlock=%v",
			state.SourceShieldedForActiveItem(), state.CanUnlockShieldedSource())
	}
	if got, want := state.SourceShieldReason(),
		"独立作答保护中：已暂隐藏可能透题的原课件与档案内容，提交作答后自动恢复；若现在查看将记录为使用帮助并影响独立性。"; got != want {
		t.Fatalf("warn_before 遮罩说明不符: got=%q want=%q", got, want)
	}

	state.RequestUnlockShieldedSourceAsync()
	if state.ErrorBanner != "" {
		t.Fatalf("请求解锁原课件失败: %s", state.ErrorBanner)
	}
	if !state.PendingHelpConfirm || state.PendingHelpKind != "source_reveal" ||
		state.PendingHelpLevel != 0 || state.PendingHelpQuestion != "查看原课件" ||
		state.PendingHelpPrompt != "独立作答保护中：现在查看原课件可能看到原题答案，会记录为本题使用了帮助（不再计为独立完成）。是否确认查看？" {
		t.Fatalf("原课件解锁未进入确认态: confirm=%v kind=%q level=%d question=%q prompt=%q",
			state.PendingHelpConfirm, state.PendingHelpKind, state.PendingHelpLevel,
			state.PendingHelpQuestion, state.PendingHelpPrompt)
	}
	if !state.SourceShieldedForActiveItem() {
		t.Fatal("确认前不应解除遮罩")
	}
	events := helpEventsForItem(t, state, item.ID)
	if helpStageCount(events, memory.HelpRequested) != 1 ||
		helpStageCount(events, memory.HelpAuthorized) != 0 ||
		helpStageCount(events, memory.HelpDisplayed) != 0 {
		t.Fatalf("原课件待确认前事件链不符: %+v", events)
	}

	state.CancelPendingHelp()
	if state.PendingHelpConfirm || !state.SourceShieldedForActiveItem() {
		t.Fatal("取消解锁后应保持遮罩并清空待确认")
	}
	events = helpEventsForItem(t, state, item.ID)
	if helpStageCount(events, memory.HelpCancelled) != 1 ||
		helpStageCount(events, memory.HelpDisplayed) != 0 {
		t.Fatalf("取消解锁事件链不符: %+v", events)
	}

	state.RequestUnlockShieldedSourceAsync()
	if !state.PendingHelpConfirm {
		t.Fatal("再次请求解锁未进入待确认态")
	}
	state.DeferPendingHelpAsync()
	if state.PendingHelpConfirm || !state.SourceShieldedForActiveItem() {
		t.Fatal("推迟解锁后应保持遮罩并清空待确认")
	}
	events = helpEventsForItem(t, state, item.ID)
	if helpStageCount(events, memory.HelpDeferred) != 1 ||
		helpStageCount(events, memory.HelpDisplayed) != 0 {
		t.Fatalf("推迟解锁事件链不符: %+v", events)
	}
	updated, err := state.harness.Store().GetActivityItem(item.ID)
	if err != nil || !strings.Contains(updated.FollowupNote, "查看原课件") {
		t.Fatalf("推迟解锁未写入待追问笔记: err=%v item=%+v", err, updated)
	}

	state.RequestUnlockShieldedSourceAsync()
	if !state.PendingHelpConfirm {
		t.Fatal("第三次请求解锁未进入待确认态")
	}
	state.ConfirmPendingHelpAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("确认解锁原课件失败: %s", state.ErrorBanner)
	}
	if state.PendingHelpConfirm || state.SourceShieldUnlockedItemID != item.ID ||
		state.SourceShieldedForActiveItem() || state.CanUnlockShieldedSource() {
		t.Fatalf("确认后遮罩状态不符: confirm=%v unlocked=%q shielded=%v canUnlock=%v",
			state.PendingHelpConfirm, state.SourceShieldUnlockedItemID,
			state.SourceShieldedForActiveItem(), state.CanUnlockShieldedSource())
	}
	events = helpEventsForItem(t, state, item.ID)
	if helpStageCount(events, memory.HelpAuthorized) != 1 ||
		helpStageCount(events, memory.HelpDisplayed) != 1 {
		t.Fatalf("确认解锁事件链不符: %+v", events)
	}
	for _, event := range events {
		if event.Stage == memory.HelpDisplayed &&
			(event.HelpKind != "source_reveal" || !event.TaintsIndependence) {
			t.Fatalf("原课件展示事件未正确标记: %+v", event)
		}
	}

	planAndFreezeTutorExam(t, state, "闭卷，第1到2章，1题", 1)
	if state.ActiveActivity == nil || state.ActiveActivity.HelpPolicy != memory.HelpNoHelpDuringExam {
		t.Fatalf("闭卷整卷求助策略不符: %+v", state.ActiveActivity)
	}
	closedItem, ok := state.CurrentTutorItem()
	if !ok {
		t.Fatal("闭卷整卷缺少当前题位")
	}
	if !state.SourceShieldedForActiveItem() || state.CanUnlockShieldedSource() {
		t.Fatalf("闭卷整卷应遮罩且不可解锁: shielded=%v canUnlock=%v",
			state.SourceShieldedForActiveItem(), state.CanUnlockShieldedSource())
	}
	if got, want := state.SourceShieldReason(),
		"闭卷/正式考试期间已隐藏原课件与答案内容，交卷后自动恢复查看。"; got != want {
		t.Fatalf("闭卷遮罩说明不符: got=%q want=%q", got, want)
	}
	state.RequestUnlockShieldedSourceAsync()
	if state.PendingHelpConfirm {
		t.Fatal("闭卷考试不得进入原课件解锁确认态")
	}
	if state.StatusBanner != "当前闭卷考试期间禁止查看原课件；交卷后将自动恢复。" {
		t.Fatalf("闭卷原课件拒绝提示不符: %q", state.StatusBanner)
	}
	closedEvents := helpEventsForItem(t, state, closedItem.ID)
	if helpStageCount(closedEvents, memory.HelpRequested) != 1 ||
		helpStageCount(closedEvents, memory.HelpDisplayed) != 0 {
		t.Fatalf("闭卷原课件拒绝事件链不符: %+v", closedEvents)
	}
	if closedEvents[0].HelpKind != "source_reveal" {
		t.Fatalf("闭卷原课件拒绝应记录 source_reveal: %+v", closedEvents)
	}
	if state.SourceShieldUnlockedItemID != "" || !state.SourceShieldedForActiveItem() {
		t.Fatal("闭卷拒绝后不得解锁原课件")
	}

	state.SelectTarget(targets[0].ID)
	state.StartSinglePracticeAsync(false)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("创建随堂练习失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity == nil || state.ActiveActivity.HelpPolicy != memory.HelpAllow {
		t.Fatalf("随堂练习应为 HelpAllow: %+v", state.ActiveActivity)
	}
	if state.SourceShieldedForActiveItem() || state.CanUnlockShieldedSource() {
		t.Fatalf("HelpAllow 不应遮罩原课件: shielded=%v canUnlock=%v",
			state.SourceShieldedForActiveItem(), state.CanUnlockShieldedSource())
	}
}

func TestTutorExamItemSwitchResetsShieldAndPendingLevel(t *testing.T) {
	state, _ := newHeadlessState(t)
	importAndExpandTutorTargets(t, state)
	planAndFreezeTutorExam(t, state, "第1到2章，2题", 2)
	if len(state.ActiveItems) != 2 {
		t.Fatalf("整卷题位数量 = %d, want 2", len(state.ActiveItems))
	}
	if state.ActiveActivity == nil || state.ActiveActivity.HelpPolicy != memory.HelpWarnBefore {
		t.Fatalf("整卷求助策略应为 warn_before: %+v", state.ActiveActivity)
	}
	firstItem := state.ActiveItems[0]
	if !state.SourceShieldedForActiveItem() {
		t.Fatal("整卷第一题应遮罩原课件")
	}
	state.RequestUnlockShieldedSourceAsync()
	if !state.PendingHelpConfirm {
		t.Fatal("整卷第一题解锁未进入确认态")
	}
	state.ConfirmPendingHelpAsync()
	settle(state)
	if state.ErrorBanner != "" || state.SourceShieldUnlockedItemID != firstItem.ID {
		t.Fatalf("整卷第一题解锁失败: err=%q unlocked=%q", state.ErrorBanner, state.SourceShieldUnlockedItemID)
	}
	state.RequestActiveItemHelpAsync(2)
	settle(state)
	if !state.PendingHelpConfirm || state.PendingHelpLevel != 2 {
		t.Fatalf("整卷第一题请求 L2 未进入待确认态: confirm=%v level=%d",
			state.PendingHelpConfirm, state.PendingHelpLevel)
	}

	state.SelectExamItem(1)
	if state.ErrorBanner != "" {
		t.Fatalf("切换整卷题位失败: %s", state.ErrorBanner)
	}
	if state.CurrentItemIndex != 1 || state.PendingHelpConfirm || state.PendingHelpLevel != 0 ||
		state.SourceShieldUnlockedItemID != "" {
		t.Fatalf("切换题位未重置遮罩或待确认等级: index=%d confirm=%v level=%d unlocked=%q",
			state.CurrentItemIndex, state.PendingHelpConfirm, state.PendingHelpLevel,
			state.SourceShieldUnlockedItemID)
	}
	if !state.SourceShieldedForActiveItem() {
		t.Fatal("切换后的整卷第二题应重新遮罩原课件")
	}
}

func TestTutorFollowUpClearsFreeAskInput(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	state.SelectTarget(targets[0].ID)
	state.TeachingMode = memory.ModeExplain
	state.FreeAskQuestion = "残留的自由追问输入"

	state.FollowUpTutorAsync("为什么这里要先确认条件？", false, false)
	if state.FreeAskQuestion != "" {
		t.Fatalf("FollowUpTutorAsync 校验通过后应清空 FreeAskQuestion: %q", state.FreeAskQuestion)
	}
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("连续追问失败: %s", state.ErrorBanner)
	}

	state.FreeAskQuestion = "自由追问问题"
	state.FreeAskAsync()
	if state.FreeAskQuestion != "" {
		t.Fatalf("FreeAskAsync 应立即清空 FreeAskQuestion: %q", state.FreeAskQuestion)
	}
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("自由追问失败: %s", state.ErrorBanner)
	}
}

func TestTutorExamNaturalDurationCueRegex(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"1h", true},
		{"1.5h", true},
		{"1小时", true},
		{"一小时半", true},
		{"五分钟", true},
		{"半小时", true},
		{"半个小时", true},
		{"30min", true},
		{"2 hours", true},
		{"1 hr", true},
		{"1h左右", true},
		{"1H", true},
		{"1题", false},
		{"第1到2章", false},
		{"hourly", false},
		{"with", false},
		{"随便", false},
	}
	for _, tc := range cases {
		if got := examNaturalHasDurationCue(tc.text); got != tc.want {
			t.Errorf("examNaturalHasDurationCue(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestTutorExamNaturalDurationAndLazyChapterPlanning(t *testing.T) {
	state, _ := newHeadlessState(t)
	state.EnableWebSearch = false
	state.importBytesAsync("tutor_rules.md", []byte(tutorDesktopMaterial), "正在导入…")
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("导入资料失败: %s", state.ErrorBanner)
	}
	coarse := 0
	for _, target := range state.Targets {
		if target.ExpansionState == memory.ExpansionCoarse {
			coarse++
		}
	}
	if coarse == 0 {
		t.Fatalf("导入后应保留未展开章节目标: %+v", state.Targets)
	}

	planAndCheck := func(natural string, wantTimeLimit, wantQuestions int) {
		t.Helper()
		state.ExamSelectedTargetIDs = map[string]bool{}
		state.ExamNaturalInput = natural
		state.PlanExamFromQuickRefAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("组卷 %q 失败: %s", natural, state.ErrorBanner)
		}
		if state.PendingExamPlan == nil {
			t.Fatalf("组卷 %q 缺少计划", natural)
		}
		plan := state.PendingExamPlan
		if wantTimeLimit > 0 && plan.TimeLimitSec != wantTimeLimit {
			t.Fatalf("组卷 %q 时长 = %d, want %d", natural, plan.TimeLimitSec, wantTimeLimit)
		}
		if wantQuestions > 0 && plan.PlannedQuestionCount != wantQuestions {
			t.Fatalf("组卷 %q 题数 = %d, want %d", natural, plan.PlannedQuestionCount, wantQuestions)
		}
		if len(plan.CoveredTargetIDs) == 0 {
			t.Fatalf("组卷 %q 未覆盖任何目标", natural)
		}
	}

	planAndCheck("第1到2章，1h", 3600, 0)
	planAndCheck("第1到2章，1小时", 3600, 0)
	planAndCheck("第1到2章，一小时半", 5400, 0)
	planAndCheck("第1到2章，1题", 1200, 1)

	expanded := 0
	for _, target := range state.Targets {
		if target.ExpansionState == memory.ExpansionExpanded {
			expanded++
		}
	}
	if expanded < 2 {
		t.Fatalf("未展开章节组卷未触发懒展开: targets=%+v", state.Targets)
	}
}

func TestTutorSkippedUnrevealedItemKeepsShieldAndDraftRestoresGrading(t *testing.T) {
	state, _ := newHeadlessState(t)
	importAndExpandTutorTargets(t, state)
	planAndFreezeTutorExam(t, state, "第1到2章，1题", 1)
	item, ok := state.CurrentTutorItem()
	if !ok {
		t.Fatal("整卷缺少当前题位")
	}
	expected := activeExpectedAnswer(t, state)

	state.SkipActiveItem()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("跳过题位失败: %s", state.ErrorBanner)
	}
	skipped, err := state.harness.Store().GetActivityItem(item.ID)
	if err != nil || skipped.ItemStatus != memory.ItemSkipped {
		t.Fatalf("跳过状态未落库: err=%v item=%+v", err, skipped)
	}
	if !state.SourceShieldedForActiveItem() {
		t.Fatal("未揭晓的跳过题位仍应受防透题遮罩保护")
	}

	state.SaveActiveItemDraft(expected)
	restored, err := state.harness.Store().GetActivityItem(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restored.ItemStatus != memory.ItemPending || restored.DraftText != expected {
		t.Fatalf("非空草稿未恢复待作答: %+v", restored)
	}
	current, ok := state.CurrentTutorItem()
	if !ok || current.ItemStatus != memory.ItemPending {
		t.Fatalf("界面当前题位未同步恢复: %+v", current)
	}

	state.SubmitActiveExamAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("交卷失败: %s", state.ErrorBanner)
	}
	if state.LatestExamDebrief == nil || !state.LatestExamDebrief.FullyGraded ||
		state.LatestExamDebrief.ScoreEarned != 1 || state.LatestExamDebrief.ScoreTotal != 1 {
		t.Fatalf("恢复题位未正常计分: %+v", state.LatestExamDebrief)
	}
	attempts, err := state.harness.ListAttemptsByItem(item.ID)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("恢复题位评分作答数不符: err=%v attempts=%+v", err, attempts)
	}
	if attempts[0].RawAnswer != expected || attempts[0].EarnedScore != 1 {
		t.Fatalf("恢复题位作答或得分不符: %+v", attempts[0])
	}
}

func TestTutorHintAsyncDraftEditAndContextSwitch(t *testing.T) {
	for _, level := range []int{1, 2, 3} {
		t.Run(fmt.Sprintf("draft_edit_during_L%d_load", level), func(t *testing.T) {
			state, _ := newHeadlessState(t)
			targets := importAndExpandTutorTargets(t, state)
			state.SelectTarget(targets[0].ID)
			state.StartSingleDiagnosticAsync(false)
			settle(state)
			if state.ErrorBanner != "" {
				t.Fatalf("创建摸底题失败: %s", state.ErrorBanner)
			}
			item, ok := state.CurrentTutorItem()
			if !ok {
				t.Fatal("摸底题缺少当前题位")
			}

			started, release := installGatedHintProvider(t, state)
			state.RequestActiveItemHelpAsync(level)
			settle(state)
			if !state.PendingHelpConfirm || state.PendingHelpLevel != level {
				t.Fatalf("L%d 提示未进入待确认态: confirm=%v level=%d",
					level, state.PendingHelpConfirm, state.PendingHelpLevel)
			}
			state.ConfirmPendingHelpAsync()
			waitForHintStart(t, started)

			state.SaveActiveItemDraft("加载期间继续编辑的草稿")
			close(release)
			settle(state)
			if state.ErrorBanner != "" {
				t.Fatalf("L%d 提示加载失败: %s", level, state.ErrorBanner)
			}
			if state.CurrentHintLevel != level {
				t.Fatalf("CurrentHintLevel = %d, want %d", state.CurrentHintLevel, level)
			}
			if findTutorMessage(state, "hint", fmt.Sprintf("L%d 提示", level)) == nil {
				t.Fatalf("L%d 提示未展示: %+v", level, state.Messages)
			}
			events := helpEventsForItem(t, state, item.ID)
			if helpStageCount(events, memory.HelpDisplayed) != 1 ||
				helpStageCount(events, memory.HelpFailedBeforeDisplay) != 0 {
				t.Fatalf("L%d 提示事件链不符: %+v", level, events)
			}
		})
	}

	t.Run("switch_item_during_load", func(t *testing.T) {
		state, _ := newHeadlessState(t)
		importAndExpandTutorTargets(t, state)
		planAndFreezeTutorExam(t, state, "第1到2章，2题", 2)
		if len(state.ActiveItems) != 2 {
			t.Fatalf("整卷题位数量 = %d, want 2", len(state.ActiveItems))
		}
		firstItem := state.ActiveItems[0]

		started, release := installGatedHintProvider(t, state)
		state.RequestActiveItemHelpAsync(2)
		settle(state)
		state.ConfirmPendingHelpAsync()
		waitForHintStart(t, started)
		state.SelectExamItem(1)
		if state.ErrorBanner != "" {
			t.Fatalf("加载期间切换题位失败: %s", state.ErrorBanner)
		}
		close(release)
		settle(state)

		if findTutorMessage(state, "hint", "L2 提示") != nil {
			t.Fatalf("切换题位后不应展示旧题提示: %+v", state.Messages)
		}
		if state.CurrentHintLevel != 0 {
			t.Fatalf("切换题位后 CurrentHintLevel = %d, want 0", state.CurrentHintLevel)
		}
		events := helpEventsForItem(t, state, firstItem.ID)
		if helpStageCount(events, memory.HelpDisplayed) != 0 ||
			helpStageCount(events, memory.HelpFailedBeforeDisplay) != 1 {
			t.Fatalf("切换题位后旧题事件链不符: %+v", events)
		}
	})

	t.Run("switch_session_during_load", func(t *testing.T) {
		state, _ := newHeadlessState(t)
		targets := importAndExpandTutorTargets(t, state)
		state.SelectTarget(targets[0].ID)
		state.StartSingleDiagnosticAsync(false)
		settle(state)
		item, ok := state.CurrentTutorItem()
		if !ok {
			t.Fatal("摸底题缺少当前题位")
		}

		started, release := installGatedHintProvider(t, state)
		state.RequestActiveItemHelpAsync(2)
		settle(state)
		state.ConfirmPendingHelpAsync()
		waitForHintStart(t, started)
		state.StartNewSourceSession(state.SelectedSourceID)
		if state.ErrorBanner != "" {
			t.Fatalf("加载期间切换会话失败: %s", state.ErrorBanner)
		}
		close(release)
		settle(state)

		if findTutorMessage(state, "hint", "L2 提示") != nil {
			t.Fatalf("切换会话后不应展示旧题提示: %+v", state.Messages)
		}
		if state.CurrentHintLevel != 0 {
			t.Fatalf("切换会话后 CurrentHintLevel = %d, want 0", state.CurrentHintLevel)
		}
		events := helpEventsForItem(t, state, item.ID)
		if helpStageCount(events, memory.HelpDisplayed) != 0 ||
			helpStageCount(events, memory.HelpFailedBeforeDisplay) != 1 {
			t.Fatalf("切换会话后旧题事件链不符: %+v", events)
		}
	})
}

func TestTutorR2e01UnconfirmedExamPreviewDoesNotHijackLegacyQuestion(t *testing.T) {
	setup := func(t *testing.T) (*AppState, memory.LearningTarget) {
		t.Helper()
		state, _ := newHeadlessState(t)
		targets := importAndExpandTutorTargets(t, state)
		target := targets[0]
		if target.KPID == "" {
			t.Fatalf("首选目标缺少考点 ID: %+v", target)
		}
		state.SelectTarget(target.ID)
		state.SelectKP(target.KPID)
		if state.ErrorBanner != "" || state.SelectedKPID != target.KPID {
			t.Fatalf("预置考点失败: err=%q selected=%q want=%q",
				state.ErrorBanner, state.SelectedKPID, target.KPID)
		}
		if state.ActiveSession == nil || state.ActiveSession.ID == "" {
			t.Fatalf("导入后应已有可用会话: %+v", state.ActiveSession)
		}
		return state, target
	}
	planPreview := func(t *testing.T, state *AppState) memory.Activity {
		t.Helper()
		state.ExamSelectedTargetIDs = map[string]bool{}
		state.ExamNaturalInput = "第1到2章，1题"
		state.PlanExamFromQuickRefAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("生成组卷计划预览失败: %s", state.ErrorBanner)
		}
		if state.PendingExamPlan == nil || state.PendingExamActivityID == "" {
			t.Fatalf("组卷计划预览未生成: plan=%+v activityID=%q",
				state.PendingExamPlan, state.PendingExamActivityID)
		}
		activity, err := state.harness.GetActivity(state.PendingExamActivityID)
		if err != nil {
			t.Fatalf("读取规划活动失败: %v", err)
		}
		if activity.Lifecycle != memory.LifecyclePlanning ||
			activity.RevealPolicy != memory.RevealAfterSubmit {
			t.Fatalf("规划活动应为 planning+after_submit: %+v", activity)
		}
		return activity
	}
	roundTrip := func(t *testing.T, state *AppState, sessionID string) {
		t.Helper()
		state.StartNewSourceSession(state.SelectedSourceID)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("新建对话失败: %s", state.ErrorBanner)
		}
		state.SelectSession(sessionID)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("切回原会话失败: %s", state.ErrorBanner)
		}
	}

	t.Run("unconfirmed_preview_then_legacy_ask_closes_preview", func(t *testing.T) {
		state, target := setup(t)
		oldSessionID := state.ActiveSession.ID
		preview := planPreview(t, state)
		if preview.SessionID != oldSessionID {
			t.Fatalf("规划预览应复用已有会话: got=%q want=%q", preview.SessionID, oldSessionID)
		}

		state.AskQuestionAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("传统出题失败: %s", state.ErrorBanner)
		}
		if len(state.ActiveCheckItems) == 0 || state.ActiveLegacyKPID != target.KPID {
			t.Fatalf("传统出题未绑定考点: checkItems=%d legacyKPID=%q want=%q",
				len(state.ActiveCheckItems), state.ActiveLegacyKPID, target.KPID)
		}
		if state.PendingExamPlan != nil || state.PendingExamActivityID != "" {
			t.Fatalf("传统出题后未清空待确认组卷计划: plan=%+v id=%q",
				state.PendingExamPlan, state.PendingExamActivityID)
		}
		closed, err := state.harness.GetActivity(preview.ID)
		if err != nil || closed.Lifecycle != memory.LifecycleClosed {
			t.Fatalf("未确认组卷预览应被关闭: err=%v activity=%+v", err, closed)
		}
		checkCount := len(state.ActiveCheckItems)

		roundTrip(t, state, oldSessionID)
		if state.ActiveActivity != nil || len(state.ActiveItems) != 0 {
			t.Fatalf("切回后未确认预览不得抢占传统题: activity=%+v items=%d",
				state.ActiveActivity, len(state.ActiveItems))
		}
		if state.PendingExamPlan != nil || state.PendingExamActivityID != "" {
			t.Fatalf("切回后不应恢复未确认组卷预览: plan=%+v id=%q",
				state.PendingExamPlan, state.PendingExamActivityID)
		}
		if len(state.ActiveCheckItems) != checkCount || state.ActiveLegacyKPID != target.KPID {
			t.Fatalf("切回后传统题评分键或考点丢失: checkItems=%d/%d legacyKPID=%q want=%q",
				len(state.ActiveCheckItems), checkCount, state.ActiveLegacyKPID, target.KPID)
		}
		if state.SelectedKPID != target.KPID {
			t.Fatalf("切回后未还原传统题原考点: got=%q want=%q", state.SelectedKPID, target.KPID)
		}
		stillClosed, err := state.harness.GetActivity(preview.ID)
		if err != nil || stillClosed.Lifecycle != memory.LifecycleClosed {
			t.Fatalf("切回后原规划活动应保持关闭: err=%v activity=%+v", err, stillClosed)
		}

		state.AnswerInput = "完整回答：覆盖全部评分要点，说明核心机制与实际作用。"
		state.SubmitAnswerAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("传统提交失败: %s", state.ErrorBanner)
		}
		verdict := findLastVerdictMessage(state)
		if verdict == nil || verdict.Badge != "已掌握" {
			t.Fatalf("直接提交传统答案应进入传统评分并独立掌握: %+v", verdict)
		}
		if state.ActiveActivity != nil {
			t.Fatalf("传统提交不应绑定私教活动: %+v", state.ActiveActivity)
		}
		kp, err := state.harness.Store().GetKnowledgePoint(target.KPID)
		if err != nil || kp.Status != memory.StatusMastered {
			t.Fatalf("传统评分未写入原考点: err=%v kp=%+v", err, kp)
		}
	})

	t.Run("legacy_question_then_unconfirmed_preview_does_not_hijack", func(t *testing.T) {
		state, target := setup(t)
		state.AskQuestionAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("传统出题失败: %s", state.ErrorBanner)
		}
		oldSessionID := state.ActiveSession.ID
		checkCount := len(state.ActiveCheckItems)
		if checkCount == 0 || state.ActiveLegacyKPID != target.KPID {
			t.Fatalf("传统出题未绑定考点: checkItems=%d legacyKPID=%q",
				checkCount, state.ActiveLegacyKPID)
		}

		preview := planPreview(t, state)
		if preview.SessionID != oldSessionID {
			t.Fatalf("预览应复用传统题所在会话: got=%q want=%q", preview.SessionID, oldSessionID)
		}
		if len(state.ActiveCheckItems) != checkCount || state.ActiveLegacyKPID != target.KPID {
			t.Fatalf("生成未确认预览不得清空传统题: checkItems=%d/%d legacyKPID=%q",
				len(state.ActiveCheckItems), checkCount, state.ActiveLegacyKPID)
		}

		roundTrip(t, state, oldSessionID)
		if state.ActiveActivity != nil || len(state.ActiveItems) != 0 {
			t.Fatalf("未确认预览不得抢占传统题: activity=%+v items=%d",
				state.ActiveActivity, len(state.ActiveItems))
		}
		if state.PendingExamPlan != nil || state.PendingExamActivityID != "" {
			t.Fatalf("切回后不应恢复未确认预览: plan=%+v id=%q",
				state.PendingExamPlan, state.PendingExamActivityID)
		}
		if len(state.ActiveCheckItems) != checkCount || state.ActiveLegacyKPID != target.KPID {
			t.Fatalf("切回后传统题状态丢失: checkItems=%d/%d legacyKPID=%q want=%q",
				len(state.ActiveCheckItems), checkCount, state.ActiveLegacyKPID, target.KPID)
		}
		if state.SelectedKPID != target.KPID {
			t.Fatalf("切回后未还原传统题原考点: got=%q want=%q", state.SelectedKPID, target.KPID)
		}
		stillPlanning, err := state.harness.GetActivity(preview.ID)
		if err != nil || stillPlanning.Lifecycle != memory.LifecyclePlanning {
			t.Fatalf("未确认预览应保持 planning 供后续确认: err=%v activity=%+v", err, stillPlanning)
		}
	})

	t.Run("confirmed_active_after_submit_exam_still_blocks_legacy_ask_without_memory_state", func(t *testing.T) {
		state, _ := setup(t)
		planAndFreezeTutorExam(t, state, "第1到2章，1题", 1)
		if state.ActiveActivity == nil {
			t.Fatal("整卷未冻结")
		}
		examID := state.ActiveActivity.ID
		state.ActiveActivity = nil
		state.ActiveItems = nil

		state.AskQuestionAsync()
		if state.ErrorBanner != "当前整卷尚未交卷，请先完成并点击「交卷讲评」，或点「新对话」另开学习会话。" {
			t.Fatalf("DB 级守卫提示不符: %q", state.ErrorBanner)
		}
		activeExam, err := state.harness.GetActivity(examID)
		if err != nil {
			t.Fatalf("读取整卷失败: %v", err)
		}
		if activeExam.Lifecycle != memory.LifecycleActive ||
			activeExam.RevealPolicy != memory.RevealAfterSubmit {
			t.Fatalf("整卷不应被传统出题关闭: %+v", activeExam)
		}
		if len(state.ActiveCheckItems) != 0 || state.ActiveLegacyKPID != "" {
			t.Fatalf("被守卫拦截后不应创建传统题状态: checkItems=%d legacyKPID=%q",
				len(state.ActiveCheckItems), state.ActiveLegacyKPID)
		}
		events, err := state.harness.Store().ListEvents(state.ActiveSession.ID, 0)
		if err != nil {
			t.Fatalf("读取会话事件失败: %v", err)
		}
		for _, ev := range events {
			if ev.EventType == "ask_question" {
				t.Fatalf("被 DB 级守卫拦截后仍写入 ask_question 事件: %+v", ev)
			}
		}
	})
}

func TestTutorR2e02CrossKPRetryRestoresOriginalKPWithoutManualSelect(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	targetA, targetB := selectTwoTutorTargets(t, targets)
	if targetA.KPID == "" || targetB.KPID == "" || targetA.KPID == targetB.KPID {
		t.Fatalf("需要两个不同考点: A=%+v B=%+v", targetA, targetB)
	}
	kpA, kpB := targetA.KPID, targetB.KPID

	state.SelectTarget(targetA.ID)
	state.SelectKP(kpA)
	state.AskQuestionAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("在考点 A 上出传统题失败: %s", state.ErrorBanner)
	}
	if state.ActiveLegacyKPID != kpA {
		t.Fatalf("ActiveLegacyKPID = %q, want %q", state.ActiveLegacyKPID, kpA)
	}
	sessionID := state.ActiveSession.ID

	state.AnswerInput = "只答第一点：核心机制"
	state.SubmitAnswerAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("考点 A 部分作答提交失败: %s", state.ErrorBanner)
	}
	if !state.PendingRetry || len(state.ActiveCheckItems) == 0 || len(state.RetryPassedSeqs) == 0 {
		t.Fatalf("部分作答应进入补答态: pending=%v checkItems=%d passed=%v",
			state.PendingRetry, len(state.ActiveCheckItems), state.RetryPassedSeqs)
	}
	checkCount := len(state.ActiveCheckItems)
	passedSeqs := append([]int(nil), state.RetryPassedSeqs...)

	state.StartNewSourceSession(state.SelectedSourceID)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("新建对话失败: %s", state.ErrorBanner)
	}
	state.SelectKP(kpB)
	if state.ErrorBanner != "" {
		t.Fatalf("选择考点 B 失败: %s", state.ErrorBanner)
	}
	if state.SelectedKPID != kpB || state.ActiveLegacyKPID != "" ||
		state.PendingRetry || len(state.ActiveCheckItems) != 0 {
		t.Fatalf("新会话选中 B 后状态不干净: selected=%q legacy=%q pending=%v checkItems=%d",
			state.SelectedKPID, state.ActiveLegacyKPID, state.PendingRetry, len(state.ActiveCheckItems))
	}

	beforeB, err := state.harness.Store().GetKnowledgePoint(kpB)
	if err != nil {
		t.Fatalf("读取考点 B 初始状态失败: %v", err)
	}
	beforeBWeaknesses, err := state.harness.ListWeaknesses(memory.WeaknessFilter{KPID: kpB})
	if err != nil {
		t.Fatalf("读取考点 B 初始盲区失败: %v", err)
	}

	state.SelectSession(sessionID)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("切回会话 1 失败: %s", state.ErrorBanner)
	}
	if state.SelectedKPID != kpA {
		t.Fatalf("切回后未自动还原原考点 A: selected=%q want=%q", state.SelectedKPID, kpA)
	}
	if state.ActiveLegacyKPID != kpA {
		t.Fatalf("切回后 ActiveLegacyKPID = %q, want %q", state.ActiveLegacyKPID, kpA)
	}
	if !state.PendingRetry || len(state.ActiveCheckItems) != checkCount ||
		len(state.RetryPassedSeqs) != len(passedSeqs) {
		t.Fatalf("切回后补答态不完整: pending=%v checkItems=%d/%d passed=%v/%v",
			state.PendingRetry, len(state.ActiveCheckItems), checkCount,
			state.RetryPassedSeqs, passedSeqs)
	}

	state.AnswerInput = "补答：完整覆盖剩余全部评分要点与实际作用"
	state.SubmitAnswerAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("补答提交失败: %s", state.ErrorBanner)
	}
	if state.PendingRetry || len(state.ActiveCheckItems) != 0 {
		t.Fatalf("补答结束后应清理传统题状态: pending=%v checkItems=%d",
			state.PendingRetry, len(state.ActiveCheckItems))
	}
	verdict := findLastVerdictMessage(state)
	if verdict == nil || !strings.Contains(verdict.Body, "补答已全对") {
		t.Fatalf("补答未进入传统补答通过路径: %+v", verdict)
	}

	afterA, err := state.harness.Store().GetKnowledgePoint(kpA)
	if err != nil {
		t.Fatalf("读取考点 A 评分后状态失败: %v", err)
	}
	if afterA.Status != memory.StatusWeakness || afterA.ManualReason != "passed_on_retry" {
		t.Fatalf("考点 A 补答通过应记为盲区并写入 passed_on_retry: status=%q reason=%q",
			afterA.Status, afterA.ManualReason)
	}
	weaknessesA, err := state.harness.ListWeaknesses(memory.WeaknessFilter{
		KPID: kpA, Status: memory.WeaknessActive,
	})
	if err != nil {
		t.Fatalf("读取考点 A 盲区失败: %v", err)
	}
	if len(weaknessesA) != 1 {
		t.Fatalf("考点 A 补答通过应保留 1 条活跃盲区: %+v", weaknessesA)
	}

	afterB, err := state.harness.Store().GetKnowledgePoint(kpB)
	if err != nil {
		t.Fatalf("读取考点 B 评分后状态失败: %v", err)
	}
	afterBWeaknesses, err := state.harness.ListWeaknesses(memory.WeaknessFilter{KPID: kpB})
	if err != nil {
		t.Fatalf("读取考点 B 评分后盲区失败: %v", err)
	}
	if afterB.Status != beforeB.Status {
		t.Fatalf("考点 B 掌握状态被误写: before=%q after=%q", beforeB.Status, afterB.Status)
	}
	if len(afterBWeaknesses) != len(beforeBWeaknesses) {
		t.Fatalf("考点 B 盲区数被误写: before=%d after=%d (%+v)",
			len(beforeBWeaknesses), len(afterBWeaknesses), afterBWeaknesses)
	}

	events, err := state.harness.Store().ListEvents(sessionID, 0)
	if err != nil {
		t.Fatalf("读取会话事件失败: %v", err)
	}
	lastGradeKPID := ""
	for _, ev := range events {
		if ev.EventType == "grade" {
			lastGradeKPID = ev.KPID
		}
	}
	if lastGradeKPID != kpA {
		t.Fatalf("补答评分事件写入考点 %q, want %q", lastGradeKPID, kpA)
	}
}

func TestTutorR2e03LegacyHintLevelPersistsAcrossSessionSwitchAndColdRestart(t *testing.T) {
	setup := func(t *testing.T) (*AppState, string, string) {
		t.Helper()
		state, configDir := newHeadlessState(t)
		targets := importAndExpandTutorTargets(t, state)
		target := targets[0]
		if target.KPID == "" {
			t.Fatalf("首选目标缺少考点 ID: %+v", target)
		}
		state.SelectTarget(target.ID)
		state.SelectKP(target.KPID)
		return state, configDir, target.KPID
	}
	askLegacy := func(t *testing.T, state *AppState, kpID string) {
		t.Helper()
		state.AskQuestionAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("传统出题失败: %s", state.ErrorBanner)
		}
		if len(state.ActiveCheckItems) == 0 || state.ActiveLegacyKPID != kpID {
			t.Fatalf("传统题未绑定考点 %q: checkItems=%d legacyKPID=%q",
				kpID, len(state.ActiveCheckItems), state.ActiveLegacyKPID)
		}
	}
	requestL3 := func(t *testing.T, state *AppState) {
		t.Helper()
		state.RequestHintAsync(3)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("请求 L3 提示失败: %s", state.ErrorBanner)
		}
		if state.CurrentHintLevel != 3 {
			t.Fatalf("请求 L3 提示后 CurrentHintLevel = %d, want 3", state.CurrentHintLevel)
		}
	}
	restart := func(t *testing.T, state *AppState, configDir string) *AppState {
		t.Helper()
		if err := state.Close(); err != nil {
			t.Fatalf("关闭 AppState 失败: %v", err)
		}
		restarted, err := NewAppState(StateOptions{ConfigDir: configDir, Secrets: newMemorySecretStore()})
		if err != nil {
			t.Fatalf("冷重启 AppState 失败: %v", err)
		}
		t.Cleanup(func() { _ = restarted.Close() })
		return restarted
	}
	const fullAnswer = "完整回答：说明核心机制、关键条件与实际场景中的全部作用。"

	t.Run("session_round_trip_keeps_hint_level_and_weakness", func(t *testing.T) {
		state, _, kpID := setup(t)
		askLegacy(t, state, kpID)
		sessionID := state.ActiveSession.ID
		requestL3(t, state)

		state.StartNewSourceSession(state.SelectedSourceID)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("新建对话失败: %s", state.ErrorBanner)
		}
		if state.CurrentHintLevel != 0 || state.ActiveLegacyKPID != "" {
			t.Fatalf("新对话不应继承提示或传统题状态: hint=%d legacy=%q",
				state.CurrentHintLevel, state.ActiveLegacyKPID)
		}
		state.SelectSession(sessionID)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("切回原会话失败: %s", state.ErrorBanner)
		}
		if state.CurrentHintLevel != 3 {
			t.Fatalf("会话切回后 CurrentHintLevel = %d, want 3", state.CurrentHintLevel)
		}
		if state.SelectedKPID != kpID || state.ActiveLegacyKPID != kpID {
			t.Fatalf("会话切回后未还原原考点: selected=%q legacy=%q want=%q",
				state.SelectedKPID, state.ActiveLegacyKPID, kpID)
		}

		state.AnswerInput = fullAnswer
		state.SubmitAnswerAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("首次完整答对提交失败: %s", state.ErrorBanner)
		}
		verdict := findLastVerdictMessage(state)
		if verdict == nil || verdict.Badge == "已掌握" {
			t.Fatalf("已看 L3 提示后答对不得判为独立掌握: %+v", verdict)
		}
		if !strings.Contains(verdict.Body, "本次使用了提示") {
			t.Fatalf("已看 L3 提示后答对应记录提示使用: %s", verdict.Body)
		}
		kp, err := state.harness.Store().GetKnowledgePoint(kpID)
		if err != nil {
			t.Fatalf("读取考点状态失败: %v", err)
		}
		if kp.Status != memory.StatusWeakness {
			t.Fatalf("已看 L3 提示后答对考点状态 = %q, want weakness", kp.Status)
		}
		weaknesses, err := state.harness.ListWeaknesses(memory.WeaknessFilter{
			KPID: kpID, Status: memory.WeaknessActive,
		})
		if err != nil {
			t.Fatalf("读取活跃盲区失败: %v", err)
		}
		if len(weaknesses) != 1 || weaknesses[0].Reason != "used_hint_L3" ||
			weaknesses[0].HintLevelUsed != 3 {
			t.Fatalf("应记录 used_hint_L3 活跃盲区: %+v", weaknesses)
		}
	})

	t.Run("cold_restart_keeps_hint_and_existing_weakness", func(t *testing.T) {
		state, configDir, kpID := setup(t)
		sourceID := state.SelectedSourceID
		askLegacy(t, state, kpID)
		state.GiveUpAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("放弃首题失败: %s", state.ErrorBanner)
		}
		before, err := state.harness.ListWeaknesses(memory.WeaknessFilter{
			KPID: kpID, Status: memory.WeaknessActive,
		})
		if err != nil || len(before) != 1 {
			t.Fatalf("预置活跃盲区失败: err=%v weaknesses=%+v", err, before)
		}
		existingWeaknessID := before[0].ID
		sessionID := state.ActiveSession.ID

		askLegacy(t, state, kpID)
		requestL3(t, state)

		restarted := restart(t, state, configDir)
		restarted.SelectSource(sourceID)
		settle(restarted)
		if restarted.ErrorBanner != "" {
			t.Fatalf("冷重启打开资料失败: %s", restarted.ErrorBanner)
		}
		if restarted.CurrentHintLevel != 3 {
			t.Fatalf("冷重启后 CurrentHintLevel = %d, want 3", restarted.CurrentHintLevel)
		}
		if restarted.SelectedKPID != kpID {
			t.Fatalf("冷重启后 SelectedKPID = %q, want %q", restarted.SelectedKPID, kpID)
		}
		if restarted.ActiveLegacyKPID != kpID || len(restarted.ActiveCheckItems) == 0 {
			t.Fatalf("冷重启后传统题状态未恢复: legacyKPID=%q checkItems=%d",
				restarted.ActiveLegacyKPID, len(restarted.ActiveCheckItems))
		}

		restarted.AnswerInput = fullAnswer
		restarted.SubmitAnswerAsync()
		settle(restarted)
		if restarted.ErrorBanner != "" {
			t.Fatalf("冷重启后首次完整答对提交失败: %s", restarted.ErrorBanner)
		}
		verdict := findLastVerdictMessage(restarted)
		if verdict == nil || verdict.Badge == "已掌握" {
			t.Fatalf("冷重启后已看 L3 提示答对不得判为已掌握: %+v", verdict)
		}
		kp, err := restarted.harness.Store().GetKnowledgePoint(kpID)
		if err != nil {
			t.Fatalf("冷重启后读取考点状态失败: %v", err)
		}
		if kp.Status != memory.StatusWeakness {
			t.Fatalf("冷重启后答对考点状态 = %q, want weakness", kp.Status)
		}
		kept, err := restarted.harness.Store().GetWeakness(existingWeaknessID)
		if err != nil {
			t.Fatalf("读取既有盲区失败: %v", err)
		}
		if kept.Status != memory.WeaknessActive {
			t.Fatalf("既有活跃盲区被错误关闭: %+v", kept)
		}
		active, err := restarted.harness.ListWeaknesses(memory.WeaknessFilter{
			SessionID: sessionID, KPID: kpID, Status: memory.WeaknessActive,
		})
		if err != nil || len(active) != 1 || active[0].ID != existingWeaknessID {
			t.Fatalf("既有活跃盲区应保持且不重复插入: err=%v active=%+v", err, active)
		}
	})

	t.Run("finished_or_new_legacy_question_clears_hint_after_restart", func(t *testing.T) {
		state, configDir, kpID := setup(t)
		sourceID := state.SelectedSourceID
		askLegacy(t, state, kpID)
		requestL3(t, state)
		state.AnswerInput = fullAnswer
		state.SubmitAnswerAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("结束带提示传统题失败: %s", state.ErrorBanner)
		}
		if state.CurrentHintLevel != 0 || state.ActiveLegacyKPID != "" {
			t.Fatalf("结束传统题后应清理提示与考点绑定: hint=%d legacy=%q",
				state.CurrentHintLevel, state.ActiveLegacyKPID)
		}

		restarted := restart(t, state, configDir)
		restarted.SelectSource(sourceID)
		settle(restarted)
		if restarted.ErrorBanner != "" {
			t.Fatalf("冷重启打开资料失败: %s", restarted.ErrorBanner)
		}
		if restarted.CurrentHintLevel != 0 || restarted.ActiveLegacyKPID != "" {
			t.Fatalf("结束传统题后重启应保持清零: hint=%d legacy=%q",
				restarted.CurrentHintLevel, restarted.ActiveLegacyKPID)
		}
		if len(restarted.ActiveCheckItems) != 0 || restarted.PendingRetry {
			t.Fatalf("结束传统题后重启不应残留评分键: checkItems=%d pending=%v",
				len(restarted.ActiveCheckItems), restarted.PendingRetry)
		}

		restarted.SelectKP(kpID)
		askLegacy(t, restarted, kpID)
		restartedAgain := restart(t, restarted, configDir)
		restartedAgain.SelectSource(sourceID)
		settle(restartedAgain)
		if restartedAgain.ErrorBanner != "" {
			t.Fatalf("二次冷重启打开资料失败: %s", restartedAgain.ErrorBanner)
		}
		if restartedAgain.CurrentHintLevel != 0 {
			t.Fatalf("新传统题冷重启后 CurrentHintLevel = %d, want 0", restartedAgain.CurrentHintLevel)
		}

		// 换题清理：旧题看过 L3 提示后直接开新传统题，重启后不得沿用旧提示等级。
		restartedAgain.RequestHintAsync(3)
		settle(restartedAgain)
		if restartedAgain.ErrorBanner != "" || restartedAgain.CurrentHintLevel != 3 {
			t.Fatalf("换题前请求 L3 提示失败: err=%q hint=%d",
				restartedAgain.ErrorBanner, restartedAgain.CurrentHintLevel)
		}
		askLegacy(t, restartedAgain, kpID)
		restartedFinal := restart(t, restartedAgain, configDir)
		restartedFinal.SelectSource(sourceID)
		settle(restartedFinal)
		if restartedFinal.ErrorBanner != "" {
			t.Fatalf("换题后冷重启打开资料失败: %s", restartedFinal.ErrorBanner)
		}
		if restartedFinal.CurrentHintLevel != 0 {
			t.Fatalf("换题后冷重启 CurrentHintLevel = %d, want 0", restartedFinal.CurrentHintLevel)
		}
	})
}

func TestTutorHintLevelSyncsAcrossItemSwitchAndRestore(t *testing.T) {
	state, configDir := newHeadlessState(t)
	importAndExpandTutorTargets(t, state)
	planAndFreezeTutorExam(t, state, "第1到2章，2题", 2)
	examID := state.ActiveActivity.ID
	oldSessionID := state.ActiveSession.ID

	state.RequestActiveItemHelpAsync(2)
	settle(state)
	state.ConfirmPendingHelpAsync()
	settle(state)
	if state.ErrorBanner != "" || state.CurrentHintLevel != 2 {
		t.Fatalf("L2 提示后状态不符: err=%q hint=%d", state.ErrorBanner, state.CurrentHintLevel)
	}

	state.SelectExamItem(1)
	if state.CurrentHintLevel != 0 {
		t.Fatalf("切到未求助题位后 CurrentHintLevel = %d, want 0", state.CurrentHintLevel)
	}
	state.SelectExamItem(0)
	if state.CurrentHintLevel != 2 {
		t.Fatalf("切回已求助题位后 CurrentHintLevel = %d, want 2", state.CurrentHintLevel)
	}

	state.StartNewSourceSession(state.SelectedSourceID)
	state.SelectSession(oldSessionID)
	if state.ErrorBanner != "" {
		t.Fatalf("切回原会话失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity == nil || state.ActiveActivity.ID != examID {
		t.Fatalf("切回原会话未恢复整卷: %+v", state.ActiveActivity)
	}
	if state.CurrentHintLevel != 2 {
		t.Fatalf("会话恢复后 CurrentHintLevel = %d, want 2", state.CurrentHintLevel)
	}

	if err := state.Close(); err != nil {
		t.Fatalf("关闭首个 AppState 失败: %v", err)
	}
	restarted, err := NewAppState(StateOptions{ConfigDir: configDir, Secrets: newMemorySecretStore()})
	if err != nil {
		t.Fatalf("冷重启 AppState 失败: %v", err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	restarted.SelectSession(oldSessionID)
	if restarted.ErrorBanner != "" {
		t.Fatalf("冷重启后恢复会话失败: %s", restarted.ErrorBanner)
	}
	if restarted.ActiveActivity == nil || restarted.ActiveActivity.ID != examID ||
		restarted.CurrentHintLevel != 2 {
		t.Fatalf("冷重启后活动或提示等级不符: activity=%+v hint=%d",
			restarted.ActiveActivity, restarted.CurrentHintLevel)
	}

	restarted.CurrentHintLevel = 0
	restarted.ResumeLastActivityAsync()
	settle(restarted)
	if restarted.ErrorBanner != "" || restarted.CurrentHintLevel != 2 {
		t.Fatalf("ResumeLastActivity 后提示等级不符: err=%q hint=%d",
			restarted.ErrorBanner, restarted.CurrentHintLevel)
	}
}

func TestTutorAskQuestionClosesSingleActivityAndSessionReturnDoesNotResurrect(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	state.SelectTarget(targets[0].ID)
	state.StartSingleDiagnosticAsync(false)
	settle(state)
	if state.ErrorBanner != "" || state.ActiveActivity == nil {
		t.Fatalf("创建旧单题活动失败: err=%q activity=%+v", state.ErrorBanner, state.ActiveActivity)
	}
	oldActivityID := state.ActiveActivity.ID
	oldSessionID := state.ActiveSession.ID
	oldItem, ok := state.CurrentTutorItem()
	if !ok {
		t.Fatal("旧单题活动缺少当前题位")
	}

	state.AskQuestionAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("传统出题失败: %s", state.ErrorBanner)
	}
	closed, err := state.harness.GetActivity(oldActivityID)
	if err != nil || closed.Lifecycle != memory.LifecycleClosed {
		t.Fatalf("旧单题活动未关闭: err=%v activity=%+v", err, closed)
	}

	state.StartNewSourceSession(state.SelectedSourceID)
	if state.ErrorBanner != "" {
		t.Fatalf("开启新会话失败: %s", state.ErrorBanner)
	}
	state.SelectSession(oldSessionID)
	if state.ErrorBanner != "" {
		t.Fatalf("切回原会话失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity != nil || len(state.ActiveItems) != 0 {
		t.Fatalf("切回原会话不得复活旧私教活动: activity=%+v items=%d",
			state.ActiveActivity, len(state.ActiveItems))
	}

	state.SelectedKPID = oldItem.KPID
	state.AnswerInput = "传统考察题回答"
	state.SubmitAnswerAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("传统 SubmitAnswerAsync 提交失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity != nil {
		t.Fatalf("传统提交不应重新绑定私教活动: %+v", state.ActiveActivity)
	}
	if findTutorMessage(state, "verdict", "评分结果") == nil {
		t.Fatalf("传统提交未生成评分结果: %+v", state.Messages)
	}
	attempts, err := state.harness.ListAttemptsByItem(oldItem.ID)
	if err != nil || len(attempts) != 0 {
		t.Fatalf("旧私教题不得产生评分作答: err=%v attempts=%+v", err, attempts)
	}
}

func TestTutorFirstNaturalExamRequestLazilyExpandsCoarseChapters(t *testing.T) {
	state, _ := newHeadlessState(t)
	state.EnableWebSearch = false
	state.importBytesAsync("tutor_rules.md", []byte(tutorDesktopMaterial), "正在导入…")
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("导入资料失败: %s", state.ErrorBanner)
	}
	coarse := 0
	for _, target := range state.Targets {
		if target.ExpansionState == memory.ExpansionCoarse {
			coarse++
		}
	}
	if coarse == 0 {
		t.Fatalf("全新导入后应存在未展开章节目标: %+v", state.Targets)
	}

	state.ExamNaturalInput = "第1到2章，闭卷，五分钟，2道题，交卷后讲评"
	state.PlanExamFromQuickRefAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("首次自然语言组卷失败: %s", state.ErrorBanner)
	}
	if state.PendingExamPlan == nil {
		t.Fatal("首次自然语言组卷未产出计划")
	}
	plan := state.PendingExamPlan
	if plan.PlannedQuestionCount != 2 || len(plan.PlannedItems) != 2 {
		t.Fatalf("计划题数 = %d/%d, want 2", plan.PlannedQuestionCount, len(plan.PlannedItems))
	}
	if plan.TimeLimitSec != 300 || plan.HelpPolicy != memory.HelpNoHelpDuringExam {
		t.Fatalf("自然语言约束未生效: time=%d help=%q", plan.TimeLimitSec, plan.HelpPolicy)
	}
	expanded := 0
	for _, target := range state.Targets {
		if target.ExpansionState == memory.ExpansionExpanded {
			expanded++
		}
	}
	if expanded < 2 {
		t.Fatalf("首次组卷未自动懒展开章节: targets=%+v", state.Targets)
	}
}

func TestTutorFollowUpDeferredDisplayCommitDropsOnSessionSwitch(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	state.SelectTarget(targets[0].ID)
	state.StartSingleDiagnosticAsync(false)
	settle(state)
	if state.ErrorBanner != "" || state.ActiveActivity == nil {
		t.Fatalf("创建摸底题失败: err=%q activity=%+v", state.ErrorBanner, state.ActiveActivity)
	}
	if state.ActiveActivity.HelpPolicy != memory.HelpWarnBefore {
		t.Fatalf("摸底题求助策略 = %q, want warn_before", state.ActiveActivity.HelpPolicy)
	}
	item, ok := state.currentTutorItem()
	if !ok {
		t.Fatal("摸底题缺少当前题位")
	}
	oldActivityID := state.ActiveActivity.ID
	oldSessionID := state.ActiveSession.ID
	expected := activeExpectedAnswer(t, state)
	question := "为什么这道题要先确认条件？"

	state.FollowUpTutorAsync(question, false, false)
	settle(state)
	if !state.PendingHelpConfirm || state.PendingHelpQuestion != question {
		t.Fatalf("求助未进入确认态: pending=%v question=%q", state.PendingHelpConfirm, state.PendingHelpQuestion)
	}

	started, release := installGatedFollowUpProvider(t, state)
	state.ConfirmPendingHelpAsync()
	waitForFollowUpStart(t, started)

	state.StartNewSourceSession(state.SelectedSourceID)
	if state.ErrorBanner != "" {
		t.Fatalf("切换会话失败: %s", state.ErrorBanner)
	}
	close(release)
	settle(state)

	if state.ErrorBanner != "" {
		t.Fatalf("上下文失效后不应显示错误横幅: %s", state.ErrorBanner)
	}
	if findTutorMessage(state, "tutor", "私人老师") != nil {
		t.Fatalf("上下文失效后不得展示导师回复: %+v", state.Messages)
	}
	events := helpEventsForItem(t, state, item.ID)
	if helpStageCount(events, memory.HelpDisplayed) != 0 ||
		helpStageCount(events, memory.HelpFailedBeforeDisplay) != 1 {
		t.Fatalf("上下文失效后求助事件链不符: %+v", events)
	}
	for _, event := range events {
		if event.Stage == memory.HelpFailedBeforeDisplay &&
			(event.HelpKind != "followup" || !event.RelevantToItem) {
			t.Fatalf("上下文失效事件未标记为相关追问失败: %+v", event)
		}
	}

	state.SelectSession(oldSessionID)
	if state.ErrorBanner != "" {
		t.Fatalf("切回原会话失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity == nil || state.ActiveActivity.ID != oldActivityID {
		t.Fatalf("切回原会话未恢复活动: %+v", state.ActiveActivity)
	}
	state.SubmitActiveItemAttemptAsync(expected)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("提交独立作答失败: %s", state.ErrorBanner)
	}
	evidence, err := state.harness.ListTargetEvidence(memory.EvidenceFilter{ItemID: item.ID})
	if err != nil || len(evidence) == 0 {
		t.Fatalf("读取作答证据失败: err=%v evidence=%+v", err, evidence)
	}
	latest := evidence[len(evidence)-1]
	if latest.HelpDisplayed || latest.Independence != memory.IndepIndependent {
		t.Fatalf("未展示的追问不得污染独立性: %+v", latest)
	}
}

func TestTutorAskQuestionClosesSecondSingleActivityAndDoesNotResurrectGraded(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	state.SelectTarget(targets[0].ID)

	state.StartSingleDiagnosticAsync(false)
	settle(state)
	if state.ErrorBanner != "" || state.ActiveActivity == nil {
		t.Fatalf("创建单题摸底 A 失败: err=%q activity=%+v", state.ErrorBanner, state.ActiveActivity)
	}
	activityA := *state.ActiveActivity
	itemA, ok := state.currentTutorItem()
	if !ok {
		t.Fatal("单题摸底 A 缺少当前题位")
	}
	state.SubmitActiveItemAttemptAsync(activeExpectedAnswer(t, state))
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("完成单题摸底 A 失败: %s", state.ErrorBanner)
	}
	loadedA, err := state.harness.GetActivity(activityA.ID)
	if err != nil || loadedA.Lifecycle != memory.LifecycleGraded {
		t.Fatalf("单题摸底 A 应为 graded: err=%v activity=%+v", err, loadedA)
	}
	oldSessionID := state.ActiveSession.ID

	state.StartSingleDiagnosticAsync(false)
	settle(state)
	if state.ErrorBanner != "" || state.ActiveActivity == nil {
		t.Fatalf("创建单题摸底 B 失败: err=%q activity=%+v", state.ErrorBanner, state.ActiveActivity)
	}
	activityB := *state.ActiveActivity
	if activityB.ID == activityA.ID || activityB.SessionID != oldSessionID {
		t.Fatalf("单题摸底 B 未复用原会话: A=%+v B=%+v", activityA, activityB)
	}
	itemB, ok := state.currentTutorItem()
	if !ok {
		t.Fatal("单题摸底 B 缺少当前题位")
	}

	state.AskQuestionAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("传统出题失败: %s", state.ErrorBanner)
	}
	closedB, err := state.harness.GetActivity(activityB.ID)
	if err != nil || closedB.Lifecycle != memory.LifecycleClosed {
		t.Fatalf("传统出题后单题摸底 B 未关闭: err=%v activity=%+v", err, closedB)
	}

	state.StartNewSourceSession(state.SelectedSourceID)
	if state.ErrorBanner != "" {
		t.Fatalf("开启新会话失败: %s", state.ErrorBanner)
	}
	state.SelectSession(oldSessionID)
	if state.ErrorBanner != "" {
		t.Fatalf("切回原会话失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity != nil || len(state.ActiveItems) != 0 {
		t.Fatalf("切回原会话不得复活历史 graded 活动: activity=%+v items=%d",
			state.ActiveActivity, len(state.ActiveItems))
	}

	state.SelectedKPID = itemB.KPID
	state.AnswerInput = "传统考察题回答"
	state.SubmitAnswerAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("传统 SubmitAnswerAsync 提交失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity != nil {
		t.Fatalf("传统提交不应重新绑定私教活动: %+v", state.ActiveActivity)
	}
	if findTutorMessage(state, "verdict", "评分结果") == nil {
		t.Fatalf("传统提交未进入评分路径: %+v", state.Messages)
	}

	attemptsA, err := state.harness.ListAttemptsByItem(itemA.ID)
	if err != nil || len(attemptsA) != 1 {
		t.Fatalf("单题摸底 A 的 attempt 数发生变化: err=%v attempts=%+v", err, attemptsA)
	}
	attemptsB, err := state.harness.ListAttemptsByItem(itemB.ID)
	if err != nil || len(attemptsB) != 0 {
		t.Fatalf("单题摸底 B 的 attempt 数发生变化: err=%v attempts=%+v", err, attemptsB)
	}
}

func TestTutorSkippedItemStaysSkippedAfterUnsureAndFollowupNote(t *testing.T) {
	for _, tc := range []struct {
		name  string
		apply func(*AppState)
	}{
		{name: "toggle_unsure", apply: func(state *AppState) { state.ToggleActiveItemUnsure() }},
		{name: "save_followup_note", apply: func(state *AppState) { state.SaveActiveItemFollowupNote("交卷后想问：为什么？") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _ := newHeadlessState(t)
			importAndExpandTutorTargets(t, state)
			planAndFreezeTutorExam(t, state, "第1到2章，1题", 1)
			item, ok := state.CurrentTutorItem()
			if !ok {
				t.Fatal("整卷缺少当前题位")
			}

			state.SaveActiveItemDraft("甲")
			if state.ErrorBanner != "" {
				t.Fatalf("保存草稿失败: %s", state.ErrorBanner)
			}
			state.SkipActiveItem()
			settle(state)
			if state.ErrorBanner != "" {
				t.Fatalf("跳过题位失败: %s", state.ErrorBanner)
			}
			skipped, err := state.harness.Store().GetActivityItem(item.ID)
			if err != nil || skipped.ItemStatus != memory.ItemSkipped {
				t.Fatalf("跳过状态未落库: err=%v item=%+v", err, skipped)
			}

			tc.apply(state)
			settle(state)
			if state.ErrorBanner != "" {
				t.Fatalf("执行 %s 失败: %s", tc.name, state.ErrorBanner)
			}
			afterAction, err := state.harness.Store().GetActivityItem(item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if afterAction.ItemStatus != memory.ItemSkipped {
				t.Fatalf("%s 不得解除跳过: %+v", tc.name, afterAction)
			}
			if tc.name == "toggle_unsure" && !afterAction.FlaggedUnsure {
				t.Fatalf("没把握标记未生效: %+v", afterAction)
			}
			if tc.name == "save_followup_note" && afterAction.FollowupNote == "" {
				t.Fatalf("待追问笔记未保存: %+v", afterAction)
			}

			state.SubmitActiveExamAsync()
			settle(state)
			if state.ErrorBanner != "" {
				t.Fatalf("交卷失败: %s", state.ErrorBanner)
			}
			latest, err := state.harness.Store().GetActivityItem(item.ID)
			if err != nil || latest.ItemStatus != memory.ItemSkipped {
				t.Fatalf("交卷后应保持跳过: err=%v item=%+v", err, latest)
			}
			attempts, err := state.harness.ListAttemptsByItem(item.ID)
			if err != nil || len(attempts) != 0 {
				t.Fatalf("跳过题不得产生 attempt: err=%v attempts=%+v", err, attempts)
			}
			if state.LatestExamDebrief == nil || state.LatestExamDebrief.ScoreEarned != 0 ||
				state.LatestExamDebrief.Coverage.SkippedCount != 1 {
				t.Fatalf("跳过题不得计分: debrief=%+v", state.LatestExamDebrief)
			}
		})
	}
}

func TestTutorAskQuestionClosesAllActiveTutorActivitiesAndLegacySubmitStaysLegacy(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	firstTarget, secondTarget := selectTwoTutorTargets(t, targets)

	state.SelectTarget(firstTarget.ID)
	state.StartSingleDiagnosticAsync(false)
	settle(state)
	if state.ErrorBanner != "" || state.ActiveActivity == nil {
		t.Fatalf("创建历史摸底失败: err=%q activity=%+v", state.ErrorBanner, state.ActiveActivity)
	}
	state.SubmitActiveItemAttemptAsync("错误结论，因为适用条件看反了")
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("提交历史错误作答失败: %s", state.ErrorBanner)
	}
	weakness := activeWeaknessForTarget(t, state, firstTarget.ID)

	state.SelectTarget(secondTarget.ID)
	state.StartSingleDiagnosticAsync(false)
	settle(state)
	if state.ErrorBanner != "" || state.ActiveActivity == nil {
		t.Fatalf("创建单题摸底 A 失败: err=%q activity=%+v", state.ErrorBanner, state.ActiveActivity)
	}
	activityA := *state.ActiveActivity
	itemA, ok := state.currentTutorItem()
	if !ok {
		t.Fatal("单题摸底 A 缺少当前题位")
	}
	if activityA.Lifecycle != memory.LifecycleActive {
		t.Fatalf("单题摸底 A 应保持 active: %+v", activityA)
	}

	state.StartTargetRetestUnifiedAsync(weakness.ID)
	settle(state)
	if state.ErrorBanner != "" || state.ActiveActivity == nil {
		t.Fatalf("创建专项复测 B 失败: err=%q activity=%+v", state.ErrorBanner, state.ActiveActivity)
	}
	activityB := *state.ActiveActivity
	if activityB.Kind != memory.ActivityRetest || activityB.SessionID != activityA.SessionID {
		t.Fatalf("专项复测 B 未复用原会话: A=%+v B=%+v", activityA, activityB)
	}
	itemB, ok := state.currentTutorItem()
	if !ok {
		t.Fatal("专项复测 B 缺少当前题位")
	}
	if activityB.Lifecycle != memory.LifecycleActive {
		t.Fatalf("专项复测 B 应保持 active: %+v", activityB)
	}
	oldSessionID := activityA.SessionID

	state.AskQuestionAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("传统出题失败: %s", state.ErrorBanner)
	}
	closedA, err := state.harness.GetActivity(activityA.ID)
	if err != nil || closedA.Lifecycle != memory.LifecycleClosed {
		t.Fatalf("传统出题后更早的单题摸底 A 未关闭: err=%v activity=%+v", err, closedA)
	}
	closedB, err := state.harness.GetActivity(activityB.ID)
	if err != nil || closedB.Lifecycle != memory.LifecycleClosed {
		t.Fatalf("传统出题后当前的专项复测 B 未关闭: err=%v activity=%+v", err, closedB)
	}

	state.StartNewSourceSession(state.SelectedSourceID)
	if state.ErrorBanner != "" {
		t.Fatalf("开启新会话失败: %s", state.ErrorBanner)
	}
	state.SelectSession(oldSessionID)
	if state.ErrorBanner != "" {
		t.Fatalf("切回原会话失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity != nil || len(state.ActiveItems) != 0 {
		t.Fatalf("存在传统考察题时不得恢复已关闭或已批改的私教活动: activity=%+v items=%d",
			state.ActiveActivity, len(state.ActiveItems))
	}
	state.RefreshTutorStateInternal()
	if state.ActiveActivity != nil {
		t.Fatalf("刷新后仍不得恢复已关闭或已批改的私教活动: %+v", state.ActiveActivity)
	}
	reloadedA, err := state.harness.GetActivity(activityA.ID)
	if err != nil || reloadedA.Lifecycle != memory.LifecycleClosed {
		t.Fatalf("切回后已关闭的单题摸底 A 应保持 closed: err=%v activity=%+v", err, reloadedA)
	}
	reloadedB, err := state.harness.GetActivity(activityB.ID)
	if err != nil || reloadedB.Lifecycle != memory.LifecycleClosed {
		t.Fatalf("切回后已关闭的专项复测 B 应保持 closed: err=%v activity=%+v", err, reloadedB)
	}

	state.SelectedKPID = itemA.KPID
	state.AnswerInput = "传统考察题回答"
	state.SubmitAnswerAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("传统 SubmitAnswerAsync 提交失败: %s", state.ErrorBanner)
	}
	if findTutorMessage(state, "verdict", "评分结果") == nil {
		t.Fatalf("传统提交未进入评分路径: %+v", state.Messages)
	}
	attemptsA, err := state.harness.ListAttemptsByItem(itemA.ID)
	if err != nil || len(attemptsA) != 0 {
		t.Fatalf("单题摸底 A 不得产生 attempt: err=%v attempts=%+v", err, attemptsA)
	}
	attemptsB, err := state.harness.ListAttemptsByItem(itemB.ID)
	if err != nil || len(attemptsB) != 0 {
		t.Fatalf("专项复测 B 不得产生 attempt: err=%v attempts=%+v", err, attemptsB)
	}
}

func TestTutorR2d02TargetedFollowUpClosedOnLegacyAskAndRoundTrip(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	state.SelectTarget(targets[0].ID)
	state.SelectedKPID = targets[0].KPID

	planAndFreezeTutorExam(t, state, "第1到2章，1题", 1)
	examID := state.ActiveActivity.ID
	examSessionID := state.ActiveSession.ID
	state.AnswerInput = "错误结论，因为适用条件看反了"
	state.SubmitActiveExamAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("整卷交卷失败: %s", state.ErrorBanner)
	}
	if state.LatestExamDebrief == nil || state.LatestExamDebrief.TopBottleneckItemID == "" {
		t.Fatalf("整卷未产生失分瓶颈: debrief=%+v", state.LatestExamDebrief)
	}

	state.StartTargetedFollowUpFromExamAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("针对失分生成变题失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity == nil ||
		state.ActiveActivity.Kind != memory.ActivityFocusedExam ||
		state.ActiveActivity.RevealPolicy != memory.RevealImmediate ||
		state.ActiveActivity.ID == examID {
		t.Fatalf("失分变题活动属性不符: %+v", state.ActiveActivity)
	}
	followUpID := state.ActiveActivity.ID
	if state.ActiveActivity.SessionID != examSessionID {
		t.Fatalf("失分变题应沿用原整卷会话: exam=%q followUp=%q",
			examSessionID, state.ActiveActivity.SessionID)
	}
	if state.ActiveActivity.Lifecycle != memory.LifecycleActive {
		t.Fatalf("失分变题应处于 active: %+v", state.ActiveActivity)
	}
	if len(state.ActiveItems) == 0 {
		t.Fatal("失分变题缺少题位")
	}
	followUpItemID := state.ActiveItems[0].ID

	state.AskQuestionAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("传统出题失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity != nil {
		t.Fatalf("传统出题后应立即清空失分变题: %+v", state.ActiveActivity)
	}
	closedFollowUp, err := state.harness.GetActivity(followUpID)
	if err != nil || closedFollowUp.Lifecycle != memory.LifecycleClosed {
		t.Fatalf("传统出题后失分变题应关闭: err=%v activity=%+v", err, closedFollowUp)
	}
	gradedExam, err := state.harness.GetActivity(examID)
	if err != nil || gradedExam.Lifecycle != memory.LifecycleGraded {
		t.Fatalf("原整卷应保持 graded: err=%v activity=%+v", err, gradedExam)
	}
	if len(state.ActiveCheckItems) == 0 {
		t.Fatal("传统出题后应保留考察题评分项")
	}
	legacyKPID := state.SelectedKPID

	state.StartNewSourceSession(state.SelectedSourceID)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("新建对话失败: %s", state.ErrorBanner)
	}
	state.SelectSession(examSessionID)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("切回原会话失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity != nil || len(state.ActiveItems) != 0 {
		t.Fatalf("切回原会话不得复活失分变题或已批改整卷: activity=%+v items=%d",
			state.ActiveActivity, len(state.ActiveItems))
	}
	if len(state.ActiveCheckItems) == 0 {
		t.Fatal("切回原会话应恢复传统考察题状态")
	}

	tt := newHeadlessTester(t, state, false)
	if !tt.HasText("提交 ↑") {
		t.Fatalf("切回后应显示传统提交按钮，当前文本=%s", sampleHeadlessTexts(tt.Texts()))
	}
	if _, ok := tt.Find("交卷讲评"); ok {
		t.Fatalf("切回后不应显示整卷交卷讲评入口，当前文本=%s", sampleHeadlessTexts(tt.Texts()))
	}

	state.SelectedKPID = legacyKPID
	state.AnswerInput = "传统考察题完整回答，覆盖全部评分要点。"
	state.SubmitAnswerAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("传统 SubmitAnswerAsync 提交失败: %s", state.ErrorBanner)
	}
	if state.ActiveActivity != nil {
		t.Fatalf("传统提交不应重新绑定失分变题: %+v", state.ActiveActivity)
	}
	if findTutorMessage(state, "verdict", "评分结果") == nil {
		t.Fatalf("传统提交未进入评分路径: %+v", state.Messages)
	}
	followUpAttempts, err := state.harness.ListAttemptsByItem(followUpItemID)
	if err != nil || len(followUpAttempts) != 0 {
		t.Fatalf("失分变题不得产生 attempt: err=%v attempts=%+v", err, followUpAttempts)
	}
	stillGraded, err := state.harness.GetActivity(examID)
	if err != nil || stillGraded.Lifecycle != memory.LifecycleGraded {
		t.Fatalf("传统提交后原整卷应保持 graded: err=%v activity=%+v", err, stillGraded)
	}
	stillClosed, err := state.harness.GetActivity(followUpID)
	if err != nil || stillClosed.Lifecycle != memory.LifecycleClosed {
		t.Fatalf("传统提交后失分变题应保持 closed: err=%v activity=%+v", err, stillClosed)
	}
}

func TestTutorR2d03LegacyStatesAndSubsequentTutorRecovery(t *testing.T) {
	setup := func(t *testing.T) *AppState {
		t.Helper()
		state, _ := newHeadlessState(t)
		targets := importAndExpandTutorTargets(t, state)
		state.SelectTarget(targets[0].ID)
		state.SelectedKPID = targets[0].KPID
		return state
	}
	askLegacy := func(t *testing.T, state *AppState) {
		t.Helper()
		state.AskQuestionAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("传统出题失败: %s", state.ErrorBanner)
		}
		if len(state.ActiveCheckItems) == 0 {
			t.Fatal("传统出题后缺少评分项")
		}
	}
	createGradedDiagnostic := func(t *testing.T, state *AppState) (memory.Activity, memory.ActivityItem) {
		t.Helper()
		state.StartSingleDiagnosticAsync(false)
		settle(state)
		if state.ErrorBanner != "" || state.ActiveActivity == nil {
			t.Fatalf("创建摸底失败: err=%q activity=%+v", state.ErrorBanner, state.ActiveActivity)
		}
		activity := *state.ActiveActivity
		item, ok := state.CurrentTutorItem()
		if !ok {
			t.Fatal("摸底缺少当前题位")
		}
		state.SubmitActiveItemAttemptAsync(activeExpectedAnswer(t, state))
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("完成摸底失败: %s", state.ErrorBanner)
		}
		loaded, err := state.harness.GetActivity(activity.ID)
		if err != nil || loaded.Lifecycle != memory.LifecycleGraded {
			t.Fatalf("摸底应为 graded: err=%v activity=%+v", err, loaded)
		}
		return activity, item
	}
	createActiveDiagnosticWithDraft := func(t *testing.T, state *AppState, draft string) (memory.Activity, memory.ActivityItem) {
		t.Helper()
		state.StartSingleDiagnosticAsync(false)
		settle(state)
		if state.ErrorBanner != "" || state.ActiveActivity == nil {
			t.Fatalf("创建新摸底失败: err=%q activity=%+v", state.ErrorBanner, state.ActiveActivity)
		}
		activity := *state.ActiveActivity
		item, ok := state.CurrentTutorItem()
		if !ok {
			t.Fatal("新摸底缺少当前题位")
		}
		state.SaveActiveItemDraft(draft)
		if state.ErrorBanner != "" {
			t.Fatalf("保存新摸底草稿失败: %s", state.ErrorBanner)
		}
		saved, err := state.harness.Store().GetActivityItem(item.ID)
		if err != nil || saved.DraftText != draft {
			t.Fatalf("新摸底草稿未落库: err=%v item=%+v", err, saved)
		}
		return activity, item
	}
	roundTrip := func(t *testing.T, state *AppState, oldSessionID string) {
		t.Helper()
		state.StartNewSourceSession(state.SelectedSourceID)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("新建对话失败: %s", state.ErrorBanner)
		}
		if state.ActiveActivity != nil || len(state.ActiveCheckItems) != 0 ||
			state.PendingRetry || len(state.RetryPassedSeqs) != 0 {
			t.Fatalf("新对话不应继承旧状态: activity=%+v checkItems=%d pending=%v passed=%v",
				state.ActiveActivity, len(state.ActiveCheckItems), state.PendingRetry, state.RetryPassedSeqs)
		}
		state.SelectSession(oldSessionID)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("切回原会话失败: %s", state.ErrorBanner)
		}
	}

	t.Run("gave_up_then_new_diagnostic_recovers", func(t *testing.T) {
		state := setup(t)
		askLegacy(t, state)
		oldSessionID := state.ActiveSession.ID
		state.GiveUpAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("放弃传统题失败: %s", state.ErrorBanner)
		}
		if len(state.ActiveCheckItems) != 0 || state.PendingRetry {
			t.Fatalf("放弃后应清空传统题状态: checkItems=%d pending=%v",
				len(state.ActiveCheckItems), state.PendingRetry)
		}
		const draft = "新摸底草稿：等权 K 近邻投票"
		activity, item := createActiveDiagnosticWithDraft(t, state, draft)
		if activity.SessionID != oldSessionID {
			t.Fatalf("新摸底未复用原会话: old=%q new=%q", oldSessionID, activity.SessionID)
		}
		roundTrip(t, state, oldSessionID)
		if state.ActiveActivity == nil || state.ActiveActivity.ID != activity.ID {
			t.Fatalf("切回后未恢复新摸底: activity=%+v want=%q", state.ActiveActivity, activity.ID)
		}
		if state.AnswerInput != draft {
			t.Fatalf("切回后未恢复新摸底草稿: got=%q want=%q", state.AnswerInput, draft)
		}
		if len(state.ActiveCheckItems) != 0 || state.PendingRetry || len(state.RetryPassedSeqs) != 0 {
			t.Fatalf("恢复活跃私教活动应清空传统题状态: checkItems=%d pending=%v passed=%v",
				len(state.ActiveCheckItems), state.PendingRetry, state.RetryPassedSeqs)
		}
		state.SubmitActiveItemAttemptAsync(state.AnswerInput)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("提交新摸底失败: %s", state.ErrorBanner)
		}
		if state.ActiveActivity == nil || state.ActiveActivity.ID != activity.ID {
			t.Fatalf("提交应进入私教评分而非传统评分: activity=%+v", state.ActiveActivity)
		}
		attempts, err := state.harness.ListAttemptsByItem(item.ID)
		if err != nil || len(attempts) != 1 {
			t.Fatalf("新摸底应产生 1 次私教评分: err=%v attempts=%+v", err, attempts)
		}
		graded, err := state.harness.GetActivity(activity.ID)
		if err != nil || graded.Lifecycle != memory.LifecycleGraded {
			t.Fatalf("新摸底提交后应为 graded: err=%v activity=%+v", err, graded)
		}
	})

	t.Run("independent_pass_then_new_diagnostic_recovers", func(t *testing.T) {
		state := setup(t)
		askLegacy(t, state)
		oldSessionID := state.ActiveSession.ID
		state.AnswerInput = "独立答对：完整覆盖全部评分要点"
		state.SubmitAnswerAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("传统提交失败: %s", state.ErrorBanner)
		}
		if state.PendingRetry || len(state.ActiveCheckItems) != 0 {
			t.Fatalf("独立通过后应结束传统题: pending=%v checkItems=%d",
				state.PendingRetry, len(state.ActiveCheckItems))
		}
		lastVerdict := findLastVerdictMessage(state)
		if lastVerdict == nil || lastVerdict.Badge != "已掌握" {
			t.Fatalf("独立通过应显示已掌握: %+v", lastVerdict)
		}
		const draft = "独立通过后新摸底草稿"
		activity, item := createActiveDiagnosticWithDraft(t, state, draft)
		if activity.SessionID != oldSessionID {
			t.Fatalf("新摸底未复用原会话: old=%q new=%q", oldSessionID, activity.SessionID)
		}
		roundTrip(t, state, oldSessionID)
		if state.ActiveActivity == nil || state.ActiveActivity.ID != activity.ID {
			t.Fatalf("切回后未恢复新摸底: activity=%+v want=%q", state.ActiveActivity, activity.ID)
		}
		if state.AnswerInput != draft {
			t.Fatalf("切回后未恢复新摸底草稿: got=%q want=%q", state.AnswerInput, draft)
		}
		if len(state.ActiveCheckItems) != 0 || state.PendingRetry || len(state.RetryPassedSeqs) != 0 {
			t.Fatalf("恢复活跃私教活动应清空传统题状态: checkItems=%d pending=%v passed=%v",
				len(state.ActiveCheckItems), state.PendingRetry, state.RetryPassedSeqs)
		}
		state.SubmitActiveItemAttemptAsync(state.AnswerInput)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("提交新摸底失败: %s", state.ErrorBanner)
		}
		if state.ActiveActivity == nil || state.ActiveActivity.ID != activity.ID {
			t.Fatalf("提交应进入私教评分而非传统评分: activity=%+v", state.ActiveActivity)
		}
		attempts, err := state.harness.ListAttemptsByItem(item.ID)
		if err != nil || len(attempts) != 1 {
			t.Fatalf("新摸底应产生 1 次私教评分: err=%v attempts=%+v", err, attempts)
		}
		graded, err := state.harness.GetActivity(activity.ID)
		if err != nil || graded.Lifecycle != memory.LifecycleGraded {
			t.Fatalf("新摸底提交后应为 graded: err=%v activity=%+v", err, graded)
		}
	})

	t.Run("retry_pending_does_not_resurrect_graded_diagnostic", func(t *testing.T) {
		state := setup(t)
		gradedActivity, gradedItem := createGradedDiagnostic(t, state)
		askLegacy(t, state)
		oldSessionID := state.ActiveSession.ID
		state.AnswerInput = "只答第一点：核心机制"
		state.SubmitAnswerAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("传统部分作答失败: %s", state.ErrorBanner)
		}
		if !state.PendingRetry || len(state.ActiveCheckItems) == 0 {
			t.Fatalf("部分答对应进入补答态: pending=%v checkItems=%d",
				state.PendingRetry, len(state.ActiveCheckItems))
		}
		checkCount := len(state.ActiveCheckItems)
		passedSeqs := append([]int(nil), state.RetryPassedSeqs...)
		legacyKPID := state.SelectedKPID

		roundTrip(t, state, oldSessionID)
		if state.ActiveActivity != nil || len(state.ActiveItems) != 0 {
			t.Fatalf("补答态不得恢复历史已批改摸底: activity=%+v items=%d",
				state.ActiveActivity, len(state.ActiveItems))
		}
		if !state.PendingRetry || len(state.ActiveCheckItems) != checkCount ||
			len(state.RetryPassedSeqs) != len(passedSeqs) {
			t.Fatalf("补答态恢复不完整: pending=%v checkItems=%d/%d passed=%v/%v",
				state.PendingRetry, len(state.ActiveCheckItems), checkCount,
				state.RetryPassedSeqs, passedSeqs)
		}
		state.SelectedKPID = legacyKPID
		state.AnswerInput = "补答：完整覆盖剩余全部要点"
		state.SubmitAnswerAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("传统补答提交失败: %s", state.ErrorBanner)
		}
		if state.PendingRetry || len(state.ActiveCheckItems) != 0 {
			t.Fatalf("补答结束后应清空传统题状态: pending=%v checkItems=%d",
				state.PendingRetry, len(state.ActiveCheckItems))
		}
		if state.ActiveActivity != nil {
			t.Fatalf("传统补答不应绑定私教活动: %+v", state.ActiveActivity)
		}
		verdict := findLastVerdictMessage(state)
		if verdict == nil || !strings.Contains(verdict.Body, "补答已全对") {
			t.Fatalf("补答未走传统补答通过路径: %+v", verdict)
		}
		diagAttempts, err := state.harness.ListAttemptsByItem(gradedItem.ID)
		if err != nil || len(diagAttempts) != 1 {
			t.Fatalf("历史已批改摸底 attempts 不应变化: err=%v attempts=%+v", err, diagAttempts)
		}
		reloaded, err := state.harness.GetActivity(gradedActivity.ID)
		if err != nil || reloaded.Lifecycle != memory.LifecycleGraded {
			t.Fatalf("历史摸底应保持 graded: err=%v activity=%+v", err, reloaded)
		}
	})

	t.Run("retry_pending_new_diagnostic_recovers", func(t *testing.T) {
		state := setup(t)
		createGradedDiagnostic(t, state)
		askLegacy(t, state)
		oldSessionID := state.ActiveSession.ID
		state.AnswerInput = "只答第一点：核心机制"
		state.SubmitAnswerAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("传统部分作答失败: %s", state.ErrorBanner)
		}
		if !state.PendingRetry || len(state.ActiveCheckItems) == 0 {
			t.Fatalf("部分答对应进入补答态: pending=%v checkItems=%d",
				state.PendingRetry, len(state.ActiveCheckItems))
		}
		const draft = "补答时新摸底草稿"
		activity, item := createActiveDiagnosticWithDraft(t, state, draft)
		if activity.SessionID != oldSessionID {
			t.Fatalf("新摸底未复用原会话: old=%q new=%q", oldSessionID, activity.SessionID)
		}
		roundTrip(t, state, oldSessionID)
		if state.ActiveActivity == nil || state.ActiveActivity.ID != activity.ID {
			t.Fatalf("切回后未恢复新摸底: activity=%+v want=%q", state.ActiveActivity, activity.ID)
		}
		if state.AnswerInput != draft {
			t.Fatalf("切回后未恢复新摸底草稿: got=%q want=%q", state.AnswerInput, draft)
		}
		if len(state.ActiveCheckItems) != 0 || state.PendingRetry || len(state.RetryPassedSeqs) != 0 {
			t.Fatalf("恢复活跃私教活动应清空传统补答态: checkItems=%d pending=%v passed=%v",
				len(state.ActiveCheckItems), state.PendingRetry, state.RetryPassedSeqs)
		}
		state.SubmitActiveItemAttemptAsync(state.AnswerInput)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("提交新摸底失败: %s", state.ErrorBanner)
		}
		if state.ActiveActivity == nil || state.ActiveActivity.ID != activity.ID {
			t.Fatalf("提交应进入私教评分: activity=%+v", state.ActiveActivity)
		}
		attempts, err := state.harness.ListAttemptsByItem(item.ID)
		if err != nil || len(attempts) != 1 {
			t.Fatalf("新摸底应产生 1 次私教评分: err=%v attempts=%+v", err, attempts)
		}
	})
}

type gatedLegacyOpProvider struct {
	base    *interactiveMockProvider
	match   string
	failErr error
	started chan struct{}
	release chan struct{}
}

func (p *gatedLegacyOpProvider) Name() string { return p.base.Name() }

func (p *gatedLegacyOpProvider) Capabilities() llm.Capabilities {
	return p.base.Capabilities()
}

func (p *gatedLegacyOpProvider) wait(ctx context.Context, req llm.Request) error {
	if p.match == "" || !strings.Contains(mockAllText(req), p.match) {
		return nil
	}
	select {
	case p.started <- struct{}{}:
	default:
	}
	select {
	case <-p.release:
		return p.failErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *gatedLegacyOpProvider) Chat(ctx context.Context, req llm.Request) (llm.Response, error) {
	if err := p.wait(ctx, req); err != nil {
		return llm.Response{}, err
	}
	return p.base.Chat(ctx, req)
}

func (p *gatedLegacyOpProvider) StreamChat(
	ctx context.Context,
	req llm.Request,
	onChunk llm.StreamCallback,
) (llm.Response, error) {
	if err := p.wait(ctx, req); err != nil {
		return llm.Response{}, err
	}
	return p.base.StreamChat(ctx, req, onChunk)
}

func installGatedLegacyOpProvider(t *testing.T, state *AppState, match string) (chan struct{}, chan struct{}) {
	t.Helper()
	return installGatedLegacyOpProviderWithError(t, state, match, nil)
}

func installGatedLegacyOpProviderWithError(t *testing.T, state *AppState, match string, failErr error) (chan struct{}, chan struct{}) {
	t.Helper()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	provider := &gatedLegacyOpProvider{
		base:    newInteractiveMockProvider(),
		match:   match,
		failErr: failErr,
		started: started,
		release: release,
	}
	cfg := state.buildHarnessConfig(provider)
	old := state.harness
	if old != nil {
		_ = old.Close()
	}
	h, err := engine.NewHarness(cfg)
	if err != nil {
		t.Fatalf("重建带门控的 Harness 失败: %v", err)
	}
	state.harness = h
	state.provider = provider
	return started, release
}

func waitForLegacyOpStart(t *testing.T, started <-chan struct{}) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("异步任务未进入模型调用阻塞点")
	}
}

func seedLegacyWeaknessAndQuestion(t *testing.T, state *AppState, target memory.LearningTarget) (string, string, string) {
	t.Helper()
	kpID := target.KPID
	if kpID == "" {
		t.Fatalf("目标缺少考点 ID: %+v", target)
	}
	state.SelectTarget(target.ID)
	state.SelectKP(kpID)
	if state.ErrorBanner != "" || state.SelectedKPID != kpID {
		t.Fatalf("预置考点失败: err=%q selected=%q want=%q", state.ErrorBanner, state.SelectedKPID, kpID)
	}
	state.AskQuestionAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("首次出题失败: %s", state.ErrorBanner)
	}
	state.GiveUpAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("放弃首题失败: %s", state.ErrorBanner)
	}
	active, err := state.harness.ListWeaknesses(memory.WeaknessFilter{
		KPID: kpID, Status: memory.WeaknessActive,
	})
	if err != nil || len(active) != 1 {
		t.Fatalf("预置活跃盲区失败: err=%v active=%+v", err, active)
	}
	state.AskQuestionAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("二次出题失败: %s", state.ErrorBanner)
	}
	if state.ActiveLegacyKPID != kpID || len(state.ActiveCheckItems) == 0 {
		t.Fatalf("二次出题未绑定传统题: legacy=%q checkItems=%d",
			state.ActiveLegacyKPID, len(state.ActiveCheckItems))
	}
	if state.ActiveSession == nil || state.ActiveSession.ID == "" {
		t.Fatalf("二次出题后缺少活跃会话: %+v", state.ActiveSession)
	}
	return kpID, state.ActiveSession.ID, active[0].ID
}

type legacyOpStateSnapshot struct {
	sessionID        string
	selectedKPID     string
	activeLegacyKPID string
	checkItems       []pedagogy.QuestionCheckItem
	pendingRetry     bool
	retryPassedSeqs  []int
	hintLevel        int
	messages         []ChatMessage
}

func captureLegacyOpStateSnapshot(state *AppState) legacyOpStateSnapshot {
	snap := legacyOpStateSnapshot{
		selectedKPID:     state.SelectedKPID,
		activeLegacyKPID: state.ActiveLegacyKPID,
		checkItems:       append([]pedagogy.QuestionCheckItem(nil), state.ActiveCheckItems...),
		pendingRetry:     state.PendingRetry,
		retryPassedSeqs:  append([]int(nil), state.RetryPassedSeqs...),
		hintLevel:        state.CurrentHintLevel,
		messages:         append([]ChatMessage(nil), state.Messages...),
	}
	if state.ActiveSession != nil {
		snap.sessionID = state.ActiveSession.ID
	}
	return snap
}

func assertLegacyOpStateUnchanged(t *testing.T, state *AppState, want legacyOpStateSnapshot) {
	t.Helper()
	got := captureLegacyOpStateSnapshot(state)
	if got.sessionID != want.sessionID {
		t.Fatalf("ActiveSession.ID 被覆盖: got=%q want=%q", got.sessionID, want.sessionID)
	}
	if got.selectedKPID != want.selectedKPID {
		t.Fatalf("SelectedKPID 被覆盖: got=%q want=%q", got.selectedKPID, want.selectedKPID)
	}
	if got.activeLegacyKPID != want.activeLegacyKPID {
		t.Fatalf("ActiveLegacyKPID 被覆盖: got=%q want=%q", got.activeLegacyKPID, want.activeLegacyKPID)
	}
	if !reflect.DeepEqual(got.checkItems, want.checkItems) {
		t.Fatalf("ActiveCheckItems 被覆盖: got=%+v want=%+v", got.checkItems, want.checkItems)
	}
	if got.pendingRetry != want.pendingRetry {
		t.Fatalf("PendingRetry 被覆盖: got=%v want=%v", got.pendingRetry, want.pendingRetry)
	}
	if !reflect.DeepEqual(got.retryPassedSeqs, want.retryPassedSeqs) {
		t.Fatalf("RetryPassedSeqs 被覆盖: got=%v want=%v", got.retryPassedSeqs, want.retryPassedSeqs)
	}
	if got.hintLevel != want.hintLevel {
		t.Fatalf("CurrentHintLevel 被覆盖: got=%d want=%d", got.hintLevel, want.hintLevel)
	}
	if !reflect.DeepEqual(got.messages, want.messages) {
		t.Fatalf("Messages 被覆盖: got=%d 条 want=%d 条", len(got.messages), len(want.messages))
	}
}

func TestTutorR2f01ReclickingSameKPPreservesRetrySemantics(t *testing.T) {
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	targetA, targetB := selectTwoTutorTargets(t, targets)
	kpA, kpB := targetA.KPID, targetB.KPID
	if kpA == "" || kpB == "" || kpA == kpB {
		t.Fatalf("需要两个不同考点: A=%+v B=%+v", targetA, targetB)
	}
	_, sessionID, weaknessID := seedLegacyWeaknessAndQuestion(t, state, targetA)

	state.AnswerInput = "只答第一点：核心机制"
	state.SubmitAnswerAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("考点 A 部分作答失败: %s", state.ErrorBanner)
	}
	if !state.PendingRetry || len(state.RetryPassedSeqs) == 0 || len(state.ActiveCheckItems) == 0 {
		t.Fatalf("部分作答应进入补答态: pending=%v passed=%v checkItems=%d",
			state.PendingRetry, state.RetryPassedSeqs, len(state.ActiveCheckItems))
	}

	state.StartNewSourceSession(state.SelectedSourceID)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("新建会话失败: %s", state.ErrorBanner)
	}
	state.SelectKP(kpB)
	if state.ErrorBanner != "" {
		t.Fatalf("选择考点 B 失败: %s", state.ErrorBanner)
	}
	if state.ActiveLegacyKPID != "" || state.PendingRetry || len(state.ActiveCheckItems) != 0 {
		t.Fatalf("新会话切到 B 后应清空传统题状态: legacy=%q pending=%v checkItems=%d",
			state.ActiveLegacyKPID, state.PendingRetry, len(state.ActiveCheckItems))
	}

	state.SelectSession(sessionID)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("切回会话 A 失败: %s", state.ErrorBanner)
	}
	if !state.PendingRetry || len(state.RetryPassedSeqs) == 0 || len(state.ActiveCheckItems) == 0 || state.ActiveLegacyKPID != kpA {
		t.Fatalf("切回会话 A 后补答态不完整: pending=%v passed=%v checkItems=%d legacy=%q",
			state.PendingRetry, state.RetryPassedSeqs, len(state.ActiveCheckItems), state.ActiveLegacyKPID)
	}

	state.SelectKP(kpA)
	if state.ErrorBanner != "" {
		t.Fatalf("重点击考点 A 失败: %s", state.ErrorBanner)
	}
	if !state.PendingRetry || len(state.RetryPassedSeqs) == 0 || len(state.ActiveCheckItems) == 0 || state.ActiveLegacyKPID != kpA {
		t.Fatalf("重点击当前考点 A 后补答态被清空: pending=%v passed=%v checkItems=%d legacy=%q",
			state.PendingRetry, state.RetryPassedSeqs, len(state.ActiveCheckItems), state.ActiveLegacyKPID)
	}

	state.AnswerInput = "补答：完整覆盖剩余全部评分要点与实际作用"
	state.SubmitAnswerAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("补答提交失败: %s", state.ErrorBanner)
	}
	verdict := findLastVerdictMessage(state)
	if verdict == nil {
		t.Fatal("补答后缺少评分结果消息")
	}
	if verdict.Badge == "已掌握" {
		t.Fatalf("补答通过不得误判为独立掌握: %+v", verdict)
	}
	if !strings.Contains(verdict.Body, "补答已全对") {
		t.Fatalf("补答未走 passed_on_retry 路径: %s", verdict.Body)
	}
	kp, err := state.harness.Store().GetKnowledgePoint(kpA)
	if err != nil {
		t.Fatalf("读取考点 A 状态失败: %v", err)
	}
	if kp.Status != memory.StatusWeakness || kp.ManualReason != "passed_on_retry" {
		t.Fatalf("考点 A 应记录 passed_on_retry 而非独立掌握: status=%q reason=%q", kp.Status, kp.ManualReason)
	}
	kept, err := state.harness.Store().GetWeakness(weaknessID)
	if err != nil {
		t.Fatalf("读取既有盲区失败: %v", err)
	}
	if kept.Status != memory.WeaknessActive {
		t.Fatalf("既有盲区被错误关闭: %+v", kept)
	}
	active, err := state.harness.ListWeaknesses(memory.WeaknessFilter{
		KPID: kpA, Status: memory.WeaknessActive,
	})
	if err != nil || len(active) != 1 || active[0].ID != weaknessID {
		t.Fatalf("考点 A 活跃盲区应保持唯一且复用原 ID: err=%v active=%+v want=%q", err, active, weaknessID)
	}
}

func TestTutorR2f02ReclickingOrAddingManualKPPreservesLegacyHintLevel(t *testing.T) {
	const fullAnswer = "完整回答：说明核心机制、关键条件与实际场景中的全部作用。"

	t.Run("reclick_same_kp_preserves_l3_hint", func(t *testing.T) {
		state, _ := newHeadlessState(t)
		targets := importAndExpandTutorTargets(t, state)
		targetA, targetB := selectTwoTutorTargets(t, targets)
		kpA, kpB := targetA.KPID, targetB.KPID
		if kpA == "" || kpB == "" || kpA == kpB {
			t.Fatalf("需要两个不同考点: A=%+v B=%+v", targetA, targetB)
		}
		_, sessionID, weaknessID := seedLegacyWeaknessAndQuestion(t, state, targetA)
		state.RequestHintAsync(3)
		settle(state)
		if state.ErrorBanner != "" || state.CurrentHintLevel != 3 {
			t.Fatalf("请求 L3 提示失败: err=%q hint=%d", state.ErrorBanner, state.CurrentHintLevel)
		}

		state.StartNewSourceSession(state.SelectedSourceID)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("新建会话失败: %s", state.ErrorBanner)
		}
		state.SelectKP(kpB)
		state.SelectSession(sessionID)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("会话往返恢复失败: %s", state.ErrorBanner)
		}
		if state.CurrentHintLevel != 3 {
			t.Fatalf("会话往返后 CurrentHintLevel = %d, want 3", state.CurrentHintLevel)
		}

		state.SelectKP(kpA)
		if state.ErrorBanner != "" {
			t.Fatalf("重点击考点 A 失败: %s", state.ErrorBanner)
		}
		if state.CurrentHintLevel != 3 {
			t.Fatalf("重点击考点 A 后 CurrentHintLevel = %d, want 3", state.CurrentHintLevel)
		}
		if state.ActiveLegacyKPID != kpA || len(state.ActiveCheckItems) == 0 {
			t.Fatalf("重点击考点 A 后传统题绑定丢失: legacy=%q checkItems=%d",
				state.ActiveLegacyKPID, len(state.ActiveCheckItems))
		}

		state.AnswerInput = fullAnswer
		state.SubmitAnswerAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("L3 后完整作答提交失败: %s", state.ErrorBanner)
		}
		verdict := findLastVerdictMessage(state)
		if verdict == nil || verdict.Badge == "已掌握" || !strings.Contains(verdict.Body, "本次使用了提示") {
			t.Fatalf("看 L3 提示后答对应记为使用提示: %+v", verdict)
		}
		kp, err := state.harness.Store().GetKnowledgePoint(kpA)
		if err != nil {
			t.Fatalf("读取考点 A 状态失败: %v", err)
		}
		if kp.Status != memory.StatusWeakness || kp.ManualReason != "used_hint_L3" {
			t.Fatalf("考点 A 应记录 used_hint_L3: status=%q reason=%q", kp.Status, kp.ManualReason)
		}
		kept, err := state.harness.Store().GetWeakness(weaknessID)
		if err != nil || kept.Status != memory.WeaknessActive {
			t.Fatalf("既有盲区应保持活跃: err=%v weakness=%+v", err, kept)
		}
	})

	t.Run("add_manual_kp_preserves_active_legacy_hint_and_submits_to_original_kp", func(t *testing.T) {
		state, _ := newHeadlessState(t)
		targets := importAndExpandTutorTargets(t, state)
		targetA, _ := selectTwoTutorTargets(t, targets)
		kpA := targetA.KPID
		_, sessionID, weaknessID := seedLegacyWeaknessAndQuestion(t, state, targetA)
		state.RequestHintAsync(3)
		settle(state)
		if state.ErrorBanner != "" || state.CurrentHintLevel != 3 {
			t.Fatalf("请求 L3 提示失败: err=%q hint=%d", state.ErrorBanner, state.CurrentHintLevel)
		}

		state.AddManualKP("手动考点B", "手动摘要", "L1")
		if state.ErrorBanner != "" {
			t.Fatalf("新增手动考点失败: %s", state.ErrorBanner)
		}
		manualKPID := state.SelectedKPID
		if manualKPID == "" || manualKPID == kpA {
			t.Fatalf("AddManualKP 应选中新增考点: selected=%q kpA=%q", manualKPID, kpA)
		}
		if state.CurrentHintLevel != 3 {
			t.Fatalf("已有活跃传统题时 AddManualKP 不得清零提示等级: hint=%d", state.CurrentHintLevel)
		}
		if state.ActiveLegacyKPID != kpA {
			t.Fatalf("AddManualKP 后活跃传统题考点被改写: legacy=%q want=%q", state.ActiveLegacyKPID, kpA)
		}
		manualBefore, err := state.harness.Store().GetKnowledgePoint(manualKPID)
		if err != nil {
			t.Fatalf("读取手动考点失败: %v", err)
		}
		manualWeakBefore, err := state.harness.ListWeaknesses(memory.WeaknessFilter{KPID: manualKPID})
		if err != nil {
			t.Fatalf("读取手动考点盲区失败: %v", err)
		}

		state.AnswerInput = fullAnswer
		state.SubmitAnswerAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("新增手动考点后直接提交失败: %s", state.ErrorBanner)
		}
		events, err := state.harness.Store().ListEvents(sessionID, 0)
		if err != nil {
			t.Fatalf("读取会话事件失败: %v", err)
		}
		lastGradeKPID := ""
		for _, ev := range events {
			if ev.EventType == "grade" {
				lastGradeKPID = ev.KPID
			}
		}
		if lastGradeKPID != kpA {
			t.Fatalf("直接提交未自动归属原考点 A: lastGradeKPID=%q want=%q", lastGradeKPID, kpA)
		}
		verdict := findLastVerdictMessage(state)
		if verdict == nil || verdict.Badge == "已掌握" || !strings.Contains(verdict.Body, "本次使用了提示") {
			t.Fatalf("直接提交应保留 L3 提示语义: %+v", verdict)
		}
		kp, err := state.harness.Store().GetKnowledgePoint(kpA)
		if err != nil {
			t.Fatalf("读取考点 A 状态失败: %v", err)
		}
		if kp.Status != memory.StatusWeakness || kp.ManualReason != "used_hint_L3" {
			t.Fatalf("考点 A 应记录 used_hint_L3: status=%q reason=%q", kp.Status, kp.ManualReason)
		}
		kept, err := state.harness.Store().GetWeakness(weaknessID)
		if err != nil || kept.Status != memory.WeaknessActive {
			t.Fatalf("既有盲区应保持活跃: err=%v weakness=%+v", err, kept)
		}
		manualAfter, err := state.harness.Store().GetKnowledgePoint(manualKPID)
		if err != nil {
			t.Fatalf("读取手动考点提交后状态失败: %v", err)
		}
		if manualAfter.Status != manualBefore.Status || manualAfter.ManualReason != manualBefore.ManualReason {
			t.Fatalf("手动考点状态被误写: before=%+v after=%+v", manualBefore, manualAfter)
		}
		manualWeakAfter, err := state.harness.ListWeaknesses(memory.WeaknessFilter{KPID: manualKPID})
		if err != nil {
			t.Fatalf("读取手动考点提交后盲区失败: %v", err)
		}
		if len(manualWeakAfter) != len(manualWeakBefore) {
			t.Fatalf("手动考点盲区被误写: before=%d after=%d", len(manualWeakBefore), len(manualWeakAfter))
		}
	})
}

func TestTutorR2fAsyncLegacySessionIsolation(t *testing.T) {
	setup := func(t *testing.T) (*AppState, string, string) {
		t.Helper()
		state, _ := newHeadlessState(t)
		targets := importAndExpandTutorTargets(t, state)
		targetA, targetB := selectTwoTutorTargets(t, targets)
		kpA, kpB := targetA.KPID, targetB.KPID
		if kpA == "" || kpB == "" || kpA == kpB {
			t.Fatalf("需要两个不同考点: A=%+v B=%+v", targetA, targetB)
		}
		_, _, _ = seedLegacyWeaknessAndQuestion(t, state, targetA)
		state.RequestHintAsync(3)
		settle(state)
		if state.ErrorBanner != "" || state.CurrentHintLevel != 3 {
			t.Fatalf("请求 L3 提示失败: err=%q hint=%d", state.ErrorBanner, state.CurrentHintLevel)
		}
		state.AnswerInput = "只答第一点：核心机制"
		state.SubmitAnswerAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("考点 A 部分作答失败: %s", state.ErrorBanner)
		}
		if !state.PendingRetry || len(state.RetryPassedSeqs) == 0 || len(state.ActiveCheckItems) == 0 ||
			state.ActiveLegacyKPID != kpA || state.CurrentHintLevel != 3 {
			t.Fatalf("考点 A 未进入带 L3 的补答态: pending=%v passed=%v checkItems=%d legacy=%q hint=%d",
				state.PendingRetry, state.RetryPassedSeqs, len(state.ActiveCheckItems),
				state.ActiveLegacyKPID, state.CurrentHintLevel)
		}
		return state, kpA, kpB
	}

	t.Run("ask_question_completion_does_not_overwrite_other_session", func(t *testing.T) {
		state, _, kpB := setup(t)
		snapA := captureLegacyOpStateSnapshot(state)
		sessionA := snapA.sessionID

		state.StartNewSourceSession(state.SelectedSourceID)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("新建会话 B 失败: %s", state.ErrorBanner)
		}
		state.SelectKP(kpB)
		if state.ErrorBanner != "" {
			t.Fatalf("会话 B 选择考点失败: %s", state.ErrorBanner)
		}
		if state.ActiveSession == nil || state.ActiveSession.ID == "" || state.ActiveSession.ID == sessionA {
			t.Fatalf("会话 B 未创建独立会话: %+v", state.ActiveSession)
		}
		sessionB := state.ActiveSession.ID

		started, release := installGatedLegacyOpProvider(t, state, "你是出题导师")
		state.AskQuestionAsync()
		waitForLegacyOpStart(t, started)

		state.SelectSession(sessionA)
		state.DrainPending()
		if state.ErrorBanner != "" {
			t.Fatalf("切回会话 A 失败: %s", state.ErrorBanner)
		}
		if state.ActiveSession == nil || state.ActiveSession.ID != sessionA {
			t.Fatalf("切回会话 A 后活跃会话不符: %+v", state.ActiveSession)
		}
		state.StreamingText = "A草稿"
		state.AnswerInput = "A草稿"
		state.StatusBanner = "A状态"

		close(release)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("会话 B 出题完成后状态异常: %s", state.ErrorBanner)
		}

		assertLegacyOpStateUnchanged(t, state, snapA)
		if state.StreamingText != "A草稿" || state.AnswerInput != "A草稿" || state.StatusBanner != "A状态" {
			t.Fatalf("迟到出题回调覆盖了会话 A 的临时状态: streaming=%q answer=%q status=%q",
				state.StreamingText, state.AnswerInput, state.StatusBanner)
		}

		state.SelectSession(sessionB)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("切回会话 B 失败: %s", state.ErrorBanner)
		}
		events, err := state.harness.Store().ListEvents(sessionB, 0)
		if err != nil {
			t.Fatalf("读取会话 B 事件失败: %v", err)
		}
		foundAsk := false
		for _, ev := range events {
			if ev.EventType == "ask_question" && ev.KPID == kpB {
				foundAsk = true
				break
			}
		}
		if !foundAsk {
			t.Fatalf("会话 B 的出题事件未持久化: %+v", events)
		}
		if state.SelectedKPID != kpB || state.ActiveLegacyKPID != kpB {
			t.Fatalf("切回会话 B 后未恢复 B 的传统题状态: selected=%q legacy=%q want=%q",
				state.SelectedKPID, state.ActiveLegacyKPID, kpB)
		}
		if findTutorMessage(state, "tutor", "考察题") == nil {
			t.Fatalf("切回会话 B 后未从 SQLite 恢复考察题消息: %+v", state.Messages)
		}
	})

	t.Run("submit_answer_completion_does_not_overwrite_other_session", func(t *testing.T) {
		state, _, kpB := setup(t)
		snapA := captureLegacyOpStateSnapshot(state)
		sessionA := snapA.sessionID

		state.StartNewSourceSession(state.SelectedSourceID)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("新建会话 B 失败: %s", state.ErrorBanner)
		}
		state.SelectKP(kpB)
		if state.ErrorBanner != "" {
			t.Fatalf("会话 B 选择考点失败: %s", state.ErrorBanner)
		}
		if state.ActiveSession == nil || state.ActiveSession.ID == "" || state.ActiveSession.ID == sessionA {
			t.Fatalf("会话 B 未创建独立会话: %+v", state.ActiveSession)
		}
		sessionB := state.ActiveSession.ID

		started, release := installGatedLegacyOpProvider(t, state, "你是客观评分员")
		state.AskQuestionAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("会话 B 出题失败: %s", state.ErrorBanner)
		}
		if state.ActiveLegacyKPID != kpB || len(state.ActiveCheckItems) == 0 {
			t.Fatalf("会话 B 出题未绑定考点: legacy=%q checkItems=%d",
				state.ActiveLegacyKPID, len(state.ActiveCheckItems))
		}
		state.AnswerInput = "完整回答：覆盖全部评分要点并说明实际作用。"
		state.SubmitAnswerAsync()
		waitForLegacyOpStart(t, started)

		state.SelectSession(sessionA)
		state.DrainPending()
		if state.ErrorBanner != "" {
			t.Fatalf("切回会话 A 失败: %s", state.ErrorBanner)
		}
		if state.ActiveSession == nil || state.ActiveSession.ID != sessionA {
			t.Fatalf("切回会话 A 后活跃会话不符: %+v", state.ActiveSession)
		}
		state.StreamingText = "A草稿"
		state.AnswerInput = "A草稿"
		state.StatusBanner = "A状态"

		close(release)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("会话 B 评分完成后状态异常: %s", state.ErrorBanner)
		}

		assertLegacyOpStateUnchanged(t, state, snapA)
		if state.StreamingText != "A草稿" || state.AnswerInput != "A草稿" || state.StatusBanner != "A状态" {
			t.Fatalf("迟到评分回调覆盖了会话 A 的临时状态: streaming=%q answer=%q status=%q",
				state.StreamingText, state.AnswerInput, state.StatusBanner)
		}

		events, err := state.harness.Store().ListEvents(sessionB, 0)
		if err != nil {
			t.Fatalf("读取会话 B 事件失败: %v", err)
		}
		foundGrade := false
		for _, ev := range events {
			if ev.EventType == "grade" && ev.KPID == kpB {
				foundGrade = true
				break
			}
		}
		if !foundGrade {
			t.Fatalf("会话 B 的评分事件未持久化: %+v", events)
		}
		kpBAfter, err := state.harness.Store().GetKnowledgePoint(kpB)
		if err != nil {
			t.Fatalf("读取考点 B 评分后状态失败: %v", err)
		}
		if kpBAfter.Status != memory.StatusMastered {
			t.Fatalf("会话 B 完整答对应写入独立掌握: status=%q", kpBAfter.Status)
		}

		state.SelectSession(sessionB)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("切回会话 B 失败: %s", state.ErrorBanner)
		}
		if findLastVerdictMessage(state) == nil {
			t.Fatalf("切回会话 B 后未从 SQLite 恢复评分结果: %+v", state.Messages)
		}
	})
}

func assertMessagesMatchStore(t *testing.T, state *AppState, sessionID string) {
	t.Helper()
	want, _ := state.loadSessionMessagesFromStore(sessionID)
	if len(state.Messages) != len(want) || (len(want) > 0 && !reflect.DeepEqual(state.Messages, want)) {
		t.Fatalf("当前消息与 SQLite 事件不一致: got=%d want=%d\n got=%+v\nwant=%+v",
			len(state.Messages), len(want), state.Messages, want)
	}
}

func TestTutorR2g01DelayedAsyncFailuresDoNotPolluteOtherSession(t *testing.T) {
	setup := func(t *testing.T) (*AppState, string, string, string, string, legacyOpStateSnapshot) {
		t.Helper()
		state, _ := newHeadlessState(t)
		targets := importAndExpandTutorTargets(t, state)
		targetA, targetB := selectTwoTutorTargets(t, targets)
		kpA, kpB := targetA.KPID, targetB.KPID
		if kpA == "" || kpB == "" || kpA == kpB {
			t.Fatalf("需要两个不同考点: A=%+v B=%+v", targetA, targetB)
		}
		_, sessionA, _ := seedLegacyWeaknessAndQuestion(t, state, targetA)
		state.RequestHintAsync(3)
		settle(state)
		if state.ErrorBanner != "" || state.CurrentHintLevel != 3 {
			t.Fatalf("请求 L3 提示失败: err=%q hint=%d", state.ErrorBanner, state.CurrentHintLevel)
		}
		state.AnswerInput = "只答第一点：核心机制"
		state.SubmitAnswerAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("考点 A 部分作答失败: %s", state.ErrorBanner)
		}
		if !state.PendingRetry || len(state.RetryPassedSeqs) == 0 || len(state.ActiveCheckItems) == 0 ||
			state.ActiveLegacyKPID != kpA || state.CurrentHintLevel != 3 {
			t.Fatalf("考点 A 未进入带 L3 的补答态: pending=%v passed=%v checkItems=%d legacy=%q hint=%d",
				state.PendingRetry, state.RetryPassedSeqs, len(state.ActiveCheckItems),
				state.ActiveLegacyKPID, state.CurrentHintLevel)
		}
		snapA := captureLegacyOpStateSnapshot(state)

		state.StartNewSourceSession(state.SelectedSourceID)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("新建会话 B 失败: %s", state.ErrorBanner)
		}
		state.SelectKP(kpB)
		if state.ErrorBanner != "" {
			t.Fatalf("会话 B 选择考点失败: %s", state.ErrorBanner)
		}
		if state.ActiveSession == nil || state.ActiveSession.ID == "" || state.ActiveSession.ID == sessionA {
			t.Fatalf("会话 B 未创建独立会话: %+v", state.ActiveSession)
		}
		return state, sessionA, state.ActiveSession.ID, kpA, kpB, snapA
	}

	type opCase struct {
		name     string
		match    string
		startOp  func(*AppState)
		forceErr bool
	}
	cases := []opCase{
		{
			name:  "ask_question_delayed_failure",
			match: "你是出题导师",
			startOp: func(state *AppState) {
				state.AskQuestionAsync()
			},
		},
		{
			name:  "request_hint_delayed_failure",
			match: "你是提示导师",
			startOp: func(state *AppState) {
				state.RequestHintAsync(2)
			},
		},
		{
			name:  "submit_answer_delayed_failure",
			match: "你是客观评分员",
			startOp: func(state *AppState) {
				state.AnswerInput = "完整回答：覆盖全部评分要点并说明实际作用。"
				state.SubmitAnswerAsync()
			},
		},
		{
			name:  "give_up_delayed_failure",
			match: "你是答疑导师",
			startOp: func(state *AppState) {
				state.GiveUpAsync()
			},
			forceErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state, sessionA, _, _, _, snapA := setup(t)
			started, release := installGatedLegacyOpProviderWithError(t, state, tc.match, errors.New("模拟模型失败"))
			tc.startOp(state)
			waitForLegacyOpStart(t, started)

			state.SelectSession(sessionA)
			state.DrainPending()
			if state.ErrorBanner != "" {
				t.Fatalf("切回会话 A 失败: %s", state.ErrorBanner)
			}
			if state.ActiveSession == nil || state.ActiveSession.ID != sessionA {
				t.Fatalf("切回会话 A 后活跃会话不符: %+v", state.ActiveSession)
			}
			if tc.forceErr {
				// GiveUp 会吞掉模型错误并降级为参考解析，关闭 Store 以让后续事件落盘失败，
				// 从而在阻塞释放后确定性地进入 GiveUpAsync 的延迟失败分支。
				if err := state.harness.Close(); err != nil {
					t.Fatalf("关闭 Harness 以注入持久化失败: %v", err)
				}
			}

			close(release)
			settle(state)
			if state.Busy || state.activeOps != 0 {
				t.Fatalf("延迟失败后 Busy/activeOps 未释放: busy=%v activeOps=%d", state.Busy, state.activeOps)
			}
			if state.ErrorBanner != "" {
				t.Fatalf("会话 A 被 B 的延迟失败污染 ErrorBanner: %q", state.ErrorBanner)
			}
			for i := range state.Messages {
				msg := &state.Messages[i]
				if msg.Role == "error" || msg.Title == "操作失败" {
					t.Fatalf("会话 A 被 B 的延迟失败追加错误气泡: role=%q title=%q", msg.Role, msg.Title)
				}
			}
			assertLegacyOpStateUnchanged(t, state, snapA)
		})
	}
}

func TestTutorR2g02ReclickSameKPDuringNewQuestionGenerationKeepsFreshL0(t *testing.T) {
	const fullAnswer = "完整回答：说明核心机制、关键条件与实际场景中的全部作用。"
	state, _ := newHeadlessState(t)
	targets := importAndExpandTutorTargets(t, state)
	targetA, _ := selectTwoTutorTargets(t, targets)
	kpA := targetA.KPID
	if kpA == "" {
		t.Fatalf("目标 A 缺少考点 ID: %+v", targetA)
	}
	_, _, _ = seedLegacyWeaknessAndQuestion(t, state, targetA)
	state.RequestHintAsync(3)
	settle(state)
	if state.ErrorBanner != "" || state.CurrentHintLevel != 3 {
		t.Fatalf("请求 L3 提示失败: err=%q hint=%d", state.ErrorBanner, state.CurrentHintLevel)
	}

	started, release := installGatedLegacyOpProvider(t, state, "你是出题导师")
	state.AskQuestionAsync()
	waitForLegacyOpStart(t, started)

	// 生成期间重点击同一考点：Q2 尚未落盘，SelectKP 会临时读到 Q1 的 L3。
	state.SelectKP(kpA)
	if state.ErrorBanner != "" {
		t.Fatalf("生成期间重点击考点失败: %s", state.ErrorBanner)
	}
	if state.CurrentHintLevel != 3 {
		t.Fatalf("生成期间重点击考点应临时还原 Q1 的 L3: hint=%d", state.CurrentHintLevel)
	}

	close(release)
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("新题 Q2 生成失败: %s", state.ErrorBanner)
	}
	if state.CurrentHintLevel != 0 {
		t.Fatalf("新题 Q2 完成后 CurrentHintLevel = %d, want 0", state.CurrentHintLevel)
	}
	if state.PendingRetry || state.ActiveLegacyKPID != kpA {
		t.Fatalf("新题 Q2 状态不符: pending=%v legacy=%q want=%q",
			state.PendingRetry, state.ActiveLegacyKPID, kpA)
	}
	if len(state.ActiveCheckItems) == 0 {
		t.Fatalf("新题 Q2 缺少评分项: %+v", state.ActiveCheckItems)
	}

	state.AnswerInput = fullAnswer
	state.SubmitAnswerAsync()
	settle(state)
	if state.ErrorBanner != "" {
		t.Fatalf("提交 Q2 完整作答失败: %s", state.ErrorBanner)
	}
	verdict := findLastVerdictMessage(state)
	if verdict == nil || verdict.Badge != "已掌握" {
		t.Fatalf("无提示独立答对 Q2 应判为已掌握: %+v", verdict)
	}
	kp, err := state.harness.Store().GetKnowledgePoint(kpA)
	if err != nil {
		t.Fatalf("读取考点 A 状态失败: %v", err)
	}
	if kp.Status != memory.StatusMastered || kp.ManualReason != "independent_mastery" {
		t.Fatalf("无提示独立答对 Q2 应记为 independent_mastery: status=%q reason=%q",
			kp.Status, kp.ManualReason)
	}
	active, err := state.harness.ListWeaknesses(memory.WeaknessFilter{
		KPID: kpA, Status: memory.WeaknessActive,
	})
	if err != nil {
		t.Fatalf("读取考点 A 活跃盲区失败: %v", err)
	}
	for _, weakness := range active {
		if strings.HasPrefix(weakness.Reason, "used_hint_") {
			t.Fatalf("无提示答对 Q2 不应记录 used_hint_L3: %+v", active)
		}
	}
}

func TestTutorR2g04ReturnToOriginalSessionBeforeAsyncCompletionStaysConsistent(t *testing.T) {
	setup := func(t *testing.T) (*AppState, string, string, string, legacyOpStateSnapshot) {
		t.Helper()
		state, _ := newHeadlessState(t)
		targets := importAndExpandTutorTargets(t, state)
		targetA, targetB := selectTwoTutorTargets(t, targets)
		kpA, kpB := targetA.KPID, targetB.KPID
		if kpA == "" || kpB == "" || kpA == kpB {
			t.Fatalf("需要两个不同考点: A=%+v B=%+v", targetA, targetB)
		}
		_, sessionA, _ := seedLegacyWeaknessAndQuestion(t, state, targetA)
		snapA := captureLegacyOpStateSnapshot(state)

		state.StartNewSourceSession(state.SelectedSourceID)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("新建会话 B 失败: %s", state.ErrorBanner)
		}
		state.SelectKP(kpB)
		if state.ErrorBanner != "" {
			t.Fatalf("会话 B 选择考点失败: %s", state.ErrorBanner)
		}
		if state.ActiveSession == nil || state.ActiveSession.ID == "" || state.ActiveSession.ID == sessionA {
			t.Fatalf("会话 B 未创建独立会话: %+v", state.ActiveSession)
		}
		return state, sessionA, state.ActiveSession.ID, kpB, snapA
	}

	t.Run("delayed_ask_question", func(t *testing.T) {
		state, sessionA, sessionB, kpB, snapA := setup(t)
		started, release := installGatedLegacyOpProvider(t, state, "你是出题导师")
		state.AskQuestionAsync()
		waitForLegacyOpStart(t, started)

		state.SelectSession(sessionA)
		state.DrainPending()
		if state.ErrorBanner != "" {
			t.Fatalf("切到会话 A 失败: %s", state.ErrorBanner)
		}
		assertLegacyOpStateUnchanged(t, state, snapA)

		state.SelectSession(sessionB)
		state.DrainPending()
		if state.ErrorBanner != "" {
			t.Fatalf("完成前切回会话 B 失败: %s", state.ErrorBanner)
		}
		if state.ActiveSession == nil || state.ActiveSession.ID != sessionB {
			t.Fatalf("完成前切回会话 B 后活跃会话不符: %+v", state.ActiveSession)
		}
		if findTutorMessage(state, "tutor", "考察题") != nil {
			t.Fatalf("B 出题尚未完成时不应提前出现新题面: %+v", state.Messages)
		}

		close(release)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("B 延迟出题完成后状态异常: %s", state.ErrorBanner)
		}
		if state.ActiveSession == nil || state.ActiveSession.ID != sessionB {
			t.Fatalf("B 出题完成后活跃会话被改写: %+v", state.ActiveSession)
		}
		if state.ActiveLegacyKPID != kpB || len(state.ActiveCheckItems) == 0 {
			t.Fatalf("B 出题完成后传统题状态未同步: legacy=%q checkItems=%d want=%q",
				state.ActiveLegacyKPID, len(state.ActiveCheckItems), kpB)
		}
		if findTutorMessage(state, "tutor", "考察题") == nil {
			t.Fatalf("B 出题完成后未立即显示新题面: %+v", state.Messages)
		}
		assertMessagesMatchStore(t, state, sessionB)

		state.SelectSession(sessionA)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("再次切到会话 A 失败: %s", state.ErrorBanner)
		}
		assertLegacyOpStateUnchanged(t, state, snapA)

		state.SelectSession(sessionB)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("再次切回会话 B 失败: %s", state.ErrorBanner)
		}
		if state.ActiveLegacyKPID != kpB || len(state.ActiveCheckItems) == 0 {
			t.Fatalf("再次往返后 B 传统题状态退回旧缓存: legacy=%q checkItems=%d",
				state.ActiveLegacyKPID, len(state.ActiveCheckItems))
		}
		if findTutorMessage(state, "tutor", "考察题") == nil {
			t.Fatalf("再次往返后 B 题面退回旧缓存: %+v", state.Messages)
		}
		assertMessagesMatchStore(t, state, sessionB)
	})

	t.Run("delayed_grade", func(t *testing.T) {
		state, sessionA, sessionB, kpB, snapA := setup(t)
		state.AskQuestionAsync()
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("会话 B 出题失败: %s", state.ErrorBanner)
		}
		if state.ActiveLegacyKPID != kpB || len(state.ActiveCheckItems) == 0 {
			t.Fatalf("会话 B 出题未绑定考点: legacy=%q checkItems=%d",
				state.ActiveLegacyKPID, len(state.ActiveCheckItems))
		}
		if findTutorMessage(state, "tutor", "考察题") == nil {
			t.Fatalf("会话 B 出题后缺少题面: %+v", state.Messages)
		}

		started, release := installGatedLegacyOpProvider(t, state, "你是客观评分员")
		state.AnswerInput = "只答第一点：核心机制"
		state.SubmitAnswerAsync()
		waitForLegacyOpStart(t, started)

		state.SelectSession(sessionA)
		state.DrainPending()
		if state.ErrorBanner != "" {
			t.Fatalf("切到会话 A 失败: %s", state.ErrorBanner)
		}
		assertLegacyOpStateUnchanged(t, state, snapA)

		state.SelectSession(sessionB)
		state.DrainPending()
		if state.ErrorBanner != "" {
			t.Fatalf("完成前切回会话 B 失败: %s", state.ErrorBanner)
		}
		if findLastVerdictMessage(state) != nil {
			t.Fatalf("B 评分尚未完成时不应提前出现评分结果: %+v", state.Messages)
		}

		close(release)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("B 延迟评分完成后状态异常: %s", state.ErrorBanner)
		}
		if state.ActiveSession == nil || state.ActiveSession.ID != sessionB {
			t.Fatalf("B 评分完成后活跃会话被改写: %+v", state.ActiveSession)
		}
		if findLastVerdictMessage(state) == nil {
			t.Fatalf("B 评分完成后未立即显示评分结果气泡: %+v", state.Messages)
		}
		if !state.PendingRetry || len(state.ActiveCheckItems) == 0 || state.ActiveLegacyKPID != kpB {
			t.Fatalf("B 评分完成后传统题状态未同步: pending=%v checkItems=%d legacy=%q want=%q",
				state.PendingRetry, len(state.ActiveCheckItems), state.ActiveLegacyKPID, kpB)
		}
		assertMessagesMatchStore(t, state, sessionB)

		state.SelectSession(sessionA)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("再次切到会话 A 失败: %s", state.ErrorBanner)
		}
		assertLegacyOpStateUnchanged(t, state, snapA)

		state.SelectSession(sessionB)
		settle(state)
		if state.ErrorBanner != "" {
			t.Fatalf("再次切回会话 B 失败: %s", state.ErrorBanner)
		}
		if findLastVerdictMessage(state) == nil {
			t.Fatalf("再次往返后 B 评分结果退回旧缓存: %+v", state.Messages)
		}
		if !state.PendingRetry || len(state.ActiveCheckItems) == 0 || state.ActiveLegacyKPID != kpB {
			t.Fatalf("再次往返后 B 传统题状态不一致: pending=%v checkItems=%d legacy=%q",
				state.PendingRetry, len(state.ActiveCheckItems), state.ActiveLegacyKPID)
		}
		assertMessagesMatchStore(t, state, sessionB)

		events, err := state.harness.Store().ListEvents(sessionB, 0)
		if err != nil {
			t.Fatalf("读取会话 B 事件失败: %v", err)
		}
		gradeCount := 0
		for _, ev := range events {
			if ev.EventType == "grade" && ev.KPID == kpB {
				gradeCount++
			}
		}
		if gradeCount != 1 {
			t.Fatalf("会话 B 应持久化 1 条评分事件: got=%d events=%+v", gradeCount, events)
		}
	})
}
