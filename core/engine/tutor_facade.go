package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/knowledge"
	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
)

type harnessChapterTargetExpander struct {
	extractor *knowledge.Extractor
	store     *memory.Store
	opts      knowledge.TargetExpandOptions
}

func (e *harnessChapterTargetExpander) ExpandChapterTargets(
	ctx context.Context,
	sourceID, chapter string,
) ([]memory.LearningTarget, error) {
	return e.extractor.ExpandChapterTargets(ctx, e.store, sourceID, chapter, e.opts)
}

func normalizeFacadeContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func (h *Harness) recordSyntheticTrace(sessionID, kpID, action, summary string) {
	h.recordTrace(sessionID, kpID, pedagogy.StepTrace{
		Action:  action,
		Plugins: []string{"tutor_facade"},
	}, summary)
}

func (h *Harness) targetKPID(targetID string) string {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" || h == nil || h.store == nil {
		return ""
	}
	target, err := h.store.GetLearningTarget(targetID)
	if err != nil {
		return ""
	}
	return target.KPID
}

func (h *Harness) activityTraceContext(activityID string) (string, string) {
	activity, err := h.store.GetActivity(strings.TrimSpace(activityID))
	if err != nil {
		return "", ""
	}
	kpID := ""
	items, listErr := h.store.ListActivityItems(activity.ID)
	if listErr == nil {
		for i := range items {
			if kpID = h.targetKPID(items[i].TargetID); kpID != "" {
				break
			}
		}
	}
	return activity.SessionID, kpID
}

func (h *Harness) itemTraceContext(item memory.ActivityItem) (string, string) {
	sessionID := ""
	if activity, err := h.store.GetActivity(item.ActivityID); err == nil {
		sessionID = activity.SessionID
	}
	return sessionID, h.targetKPID(item.TargetID)
}

// BuildSourceOutline 构建资料章节大纲与目标。
func (h *Harness) BuildSourceOutline(
	ctx context.Context,
	sourceID string,
	opts knowledge.TargetExpandOptions,
) (*knowledge.OutlineResult, error) {
	ctx = normalizeFacadeContext(ctx)
	if strings.TrimSpace(opts.AgentSpec) == "" {
		opts.AgentSpec = h.agentSpec
	}
	src, err := h.store.GetSource(strings.TrimSpace(sourceID))
	if err != nil {
		return nil, err
	}
	chunks, err := h.store.ListChunks(src.ID)
	if err != nil {
		return nil, err
	}
	out, err := h.extractor.BuildSourceOutline(ctx, h.store, src, chunks, opts)
	if err != nil {
		return out, err
	}
	h.recordSyntheticTrace("", "", "build_source_outline",
		fmt.Sprintf("资料 %s：%d 章、%d 个目标", out.Source.Title, len(out.Chapters), len(out.Targets)))
	return out, nil
}

// ExpandChapterTargets 懒展开单章的动作级学习目标。
func (h *Harness) ExpandChapterTargets(
	ctx context.Context,
	sourceID, chapter string,
	opts knowledge.TargetExpandOptions,
) ([]memory.LearningTarget, error) {
	ctx = normalizeFacadeContext(ctx)
	if strings.TrimSpace(opts.AgentSpec) == "" {
		opts.AgentSpec = h.agentSpec
	}
	targets, err := h.extractor.ExpandChapterTargets(ctx, h.store, strings.TrimSpace(sourceID), strings.TrimSpace(chapter), opts)
	if err != nil {
		return targets, err
	}
	h.recordSyntheticTrace("", "", "expand_chapter_targets",
		fmt.Sprintf("章节「%s」展开 %d 个学习目标", chapter, len(targets)))
	return targets, nil
}

// ListLearningTargets 转发学习目标列表查询。
func (h *Harness) ListLearningTargets(filter memory.TargetFilter) ([]memory.LearningTarget, error) {
	return h.store.ListLearningTargets(filter)
}

// GetLearningTarget 转发单个学习目标查询。
func (h *Harness) GetLearningTarget(id string) (memory.LearningTarget, error) {
	return h.store.GetLearningTarget(strings.TrimSpace(id))
}

// AddManualTarget 新增学生手动学习目标。
func (h *Harness) AddManualTarget(target memory.LearningTarget) (memory.LearningTarget, error) {
	saved, err := knowledge.AddManualTarget(h.store, target)
	if err != nil {
		return saved, err
	}
	h.recordSyntheticTrace("", saved.KPID, "add_manual_target", "新增手动目标："+saved.Title)
	return saved, nil
}

// RenameOrUpdateTarget 更新目标展示信息或实质语义。
func (h *Harness) RenameOrUpdateTarget(
	targetID, title, actionGoal string,
	conditions []string,
	pitfalls, shortExample string,
	bumpSemantic bool,
) (memory.LearningTarget, error) {
	updated, err := knowledge.RenameOrUpdateTarget(
		h.store, targetID, title, actionGoal, conditions, pitfalls, shortExample, bumpSemantic,
	)
	if err != nil {
		return updated, err
	}
	h.recordSyntheticTrace("", updated.KPID, "rename_or_update_target",
		fmt.Sprintf("更新目标「%s」，语义版本 %d", updated.Title, updated.SemanticVersion))
	return updated, nil
}

// MergeTargets 合并同义目标并保留出处。
func (h *Harness) MergeTargets(keepID, mergeID string) error {
	if err := knowledge.MergeTargets(h.store, strings.TrimSpace(keepID), strings.TrimSpace(mergeID)); err != nil {
		return err
	}
	keep, _ := h.store.GetLearningTarget(strings.TrimSpace(keepID))
	h.recordSyntheticTrace("", keep.KPID, "merge_targets",
		fmt.Sprintf("将目标 %s 合并到 %s", mergeID, keepID))
	return nil
}

// SkipTarget 标记跳过目标而不改变其客观证据。
func (h *Harness) SkipTarget(targetID, reason string) error {
	if err := knowledge.SkipTarget(h.store, strings.TrimSpace(targetID), reason); err != nil {
		return err
	}
	h.recordSyntheticTrace("", h.targetKPID(targetID), "skip_target",
		fmt.Sprintf("跳过目标 %s：%s", targetID, strings.TrimSpace(reason)))
	return nil
}

// SetTargetOriginTag 显式设置目标来源标签。
func (h *Harness) SetTargetOriginTag(targetID string, tag memory.TargetOriginTag) error {
	if err := knowledge.SetTargetOriginTag(h.store, strings.TrimSpace(targetID), tag); err != nil {
		return err
	}
	h.recordSyntheticTrace("", h.targetKPID(targetID), "set_target_origin_tag",
		fmt.Sprintf("目标 %s 来源标签设为 %s", targetID, tag))
	return nil
}

// MigrateSourceRevision 导入修订资料并迁移目标语义版本。
func (h *Harness) MigrateSourceRevision(
	ctx context.Context,
	sourceID string,
	name string,
	data []byte,
	ingestOpts ingest.Options,
	opts knowledge.TargetExpandOptions,
) (memory.SourceRevisionMigrationResult, error) {
	ctx = normalizeFacadeContext(ctx)
	ingested, err := ingest.IngestBytes(name, data, ingestOpts)
	if err != nil {
		return memory.SourceRevisionMigrationResult{}, err
	}
	ingested.Source.ID = strings.TrimSpace(sourceID)
	if strings.TrimSpace(opts.AgentSpec) == "" {
		opts.AgentSpec = h.agentSpec
	}
	result, err := h.extractor.MigrateSourceRevision(ctx, h.store, ingested.Source, ingested.Chunks, opts)
	if err != nil {
		return result, err
	}
	h.recordSyntheticTrace("", "", "migrate_source_revision",
		fmt.Sprintf("资料修订到版本 %d：变更 %d 个目标，未变 %d 个",
			result.Source.Revision, len(result.ChangedTargets), len(result.UnchangedTargets)))
	return result, nil
}

// ExplainTarget 执行先学后练讲解。
func (h *Harness) ExplainTarget(
	ctx context.Context,
	req pedagogy.ExplainTargetRequest,
) (pedagogy.ExplainTargetResult, error) {
	res, err := h.tutor.ExplainTarget(normalizeFacadeContext(ctx), req)
	if err != nil {
		return res, err
	}
	h.recordTrace(req.SessionID, res.Target.KPID, res.Trace, "讲解目标："+res.Target.Title)
	return res, nil
}

// FollowUpAsk 执行任意教学模式下追问并记录求助/核实边界。
func (h *Harness) FollowUpAsk(
	ctx context.Context,
	req pedagogy.FollowUpAskRequest,
) (pedagogy.FollowUpAskResult, error) {
	res, err := h.tutor.FollowUpAsk(normalizeFacadeContext(ctx), req)
	if err != nil {
		return res, err
	}
	kpID := h.targetKPID(req.TargetID)
	if kpID == "" && req.ItemID != "" {
		if item, loadErr := h.store.GetActivityItem(req.ItemID); loadErr == nil {
			_, kpID = h.itemTraceContext(item)
		}
	}
	summary := fmt.Sprintf("追问：%s", req.Question)
	if res.NeedsHelpConfirmation {
		summary = "追问等待求助确认：" + req.Question
	} else if res.Deferred {
		summary = "追问已延后到交卷：" + req.Question
	} else if res.Cancelled || res.Refused || res.HelpFailedBeforeDisplay {
		summary = "追问边界处理：" + req.Question
	}
	h.recordTrace(req.SessionID, kpID, res.Trace, summary)
	return res, nil
}

// StartSingleActivity 启动单知识点诊断或练习。
func (h *Harness) StartSingleActivity(
	ctx context.Context,
	req pedagogy.StartSingleActivityRequest,
) (pedagogy.ActivitySessionView, error) {
	view, err := h.tutor.StartSingleActivity(normalizeFacadeContext(ctx), req)
	if err != nil {
		return view, err
	}
	kpID := req.KPID
	if kpID == "" && view.CurrentItem != nil {
		kpID = h.targetKPID(view.CurrentItem.TargetID)
	}
	h.recordSyntheticTrace(view.SessionID, kpID, "start_single_activity",
		fmt.Sprintf("启动 %s，共 %d 题", view.Activity.Kind, len(view.Items)))
	return view, nil
}

// StartTargetRetest 启动绑定目标版本与令牌的专项复测。
func (h *Harness) StartTargetRetest(
	ctx context.Context,
	req pedagogy.StartTargetRetestRequest,
) (pedagogy.ActivitySessionView, error) {
	view, err := h.tutor.StartTargetRetest(normalizeFacadeContext(ctx), req)
	if err != nil {
		return view, err
	}
	kpID := ""
	if view.CurrentItem != nil {
		kpID = h.targetKPID(view.CurrentItem.TargetID)
	}
	h.recordSyntheticTrace(view.SessionID, kpID, "start_target_retest",
		fmt.Sprintf("启动目标复测，共 %d 题", len(view.Items)))
	return view, nil
}

// GenerateDiscriminativeVariant 生成可区分旧错法与正确方法的变题。
func (h *Harness) GenerateDiscriminativeVariant(
	ctx context.Context,
	req pedagogy.VariantRequest,
) (pedagogy.FrozenItemSnapshot, pedagogy.DiscriminativeIntent, error) {
	snapshot, intent, err := h.tutor.GenerateDiscriminativeVariant(normalizeFacadeContext(ctx), req)
	if err != nil {
		return snapshot, intent, err
	}
	h.recordSyntheticTrace(req.SessionID, req.KPID, "generate_discriminative_variant",
		fmt.Sprintf("辨别力变题：正确预测「%s」，旧错法预测「%s」",
			intent.CorrectPrediction, intent.OldErrorPrediction))
	return snapshot, intent, nil
}

// BlindSolveItem 在无答案条件下独立盲解题目。
func (h *Harness) BlindSolveItem(
	ctx context.Context,
	snapshot pedagogy.FrozenItemSnapshot,
	sourceExcerpt string,
) (pedagogy.BlindSolveResult, error) {
	res, err := h.tutor.BlindSolveItem(normalizeFacadeContext(ctx), snapshot, sourceExcerpt)
	if err != nil {
		return res, err
	}
	h.recordSyntheticTrace("", "", "blind_solve_item",
		fmt.Sprintf("独立盲解：agreed=%t，ambiguous=%t", res.Agreed, res.Ambiguous))
	return res, nil
}

// RecordHelpEvent 记录求助事实阶段。
func (h *Harness) RecordHelpEvent(
	ctx context.Context,
	in pedagogy.HelpEventInput,
) (memory.HelpEvent, error) {
	event, err := h.tutor.RecordHelpEvent(normalizeFacadeContext(ctx), in)
	if err != nil {
		return event, err
	}
	h.recordSyntheticTrace(event.SessionID, h.targetKPID(event.TargetID), "record_help_event",
		fmt.Sprintf("求助阶段 %s，影响独立性=%t", event.Stage, event.TaintsIndependence))
	return event, nil
}

// RecordPartialHelpDisplayed 记录流式帮助已展示部分内容后中断。
func (h *Harness) RecordPartialHelpDisplayed(
	activityID, itemID, kind, preview string,
) (memory.HelpEvent, error) {
	event, err := h.tutor.RecordPartialHelpDisplayed(activityID, itemID, kind, preview)
	if err != nil {
		return event, err
	}
	h.recordSyntheticTrace(event.SessionID, h.targetKPID(event.TargetID), "record_partial_help",
		fmt.Sprintf("已展示部分帮助并保留影响，kind=%s", event.HelpKind))
	return event, nil
}

// SaveItemDraft 保存题位草稿并校验草稿版本。
func (h *Harness) SaveItemDraft(itemID, draftText string, expectedDraftRev int) error {
	itemID = strings.TrimSpace(itemID)
	if err := h.tutor.SaveItemDraft(itemID, draftText, expectedDraftRev); err != nil {
		return err
	}
	if item, err := h.store.GetActivityItem(itemID); err == nil {
		sessionID, kpID := h.itemTraceContext(item)
		h.recordSyntheticTrace(sessionID, kpID, "save_item_draft",
			fmt.Sprintf("保存草稿至版本 %d", item.DraftRevision))
	}
	return nil
}

// FlagItem 标记没把握、待追问或跳过。
func (h *Harness) FlagItem(
	itemID string,
	flaggedUnsure bool,
	followupNote string,
	skip bool,
) error {
	itemID = strings.TrimSpace(itemID)
	if err := h.tutor.FlagItem(itemID, flaggedUnsure, followupNote, skip); err != nil {
		return err
	}
	if item, err := h.store.GetActivityItem(itemID); err == nil {
		sessionID, kpID := h.itemTraceContext(item)
		h.recordSyntheticTrace(sessionID, kpID, "flag_item",
			fmt.Sprintf("题位标记：没把握=%t，跳过=%t，待追问=%t",
				item.FlaggedUnsure, item.ItemStatus == memory.ItemSkipped, item.FollowupNote != ""))
	}
	return nil
}

// SubmitItemAttempt 提交冻结题位作答并完成评分闭环。
func (h *Harness) SubmitItemAttempt(
	ctx context.Context,
	req pedagogy.SubmitItemAttemptRequest,
) (pedagogy.SubmitItemAttemptResult, error) {
	res, err := h.tutor.SubmitItemAttempt(normalizeFacadeContext(ctx), req)
	if err != nil {
		return res, err
	}
	sessionID, kpID := h.itemTraceContext(res.Item)
	h.recordSyntheticTrace(sessionID, kpID, "submit_item_attempt",
		fmt.Sprintf("题位评分 %.2f/%.2f，通过=%t，独立性=%s",
			res.EarnedScore, res.MaxScore, res.Passed, res.Independence))
	return res, nil
}

// ResumeActivity 恢复活动当前题、草稿、待追问与待重试状态。
func (h *Harness) ResumeActivity(sessionOrActivityID string) (pedagogy.ActivitySessionView, error) {
	view, err := h.tutor.ResumeActivity(strings.TrimSpace(sessionOrActivityID))
	if err != nil {
		return view, err
	}
	kpID := ""
	if view.CurrentItem != nil {
		kpID = h.targetKPID(view.CurrentItem.TargetID)
	}
	h.recordSyntheticTrace(view.SessionID, kpID, "resume_activity",
		fmt.Sprintf("恢复活动：状态=%s，草稿长度=%d，待追问=%t",
			view.ResumeState, len([]rune(view.DraftText)), strings.TrimSpace(view.FollowupNote) != ""))
	return view, nil
}

// CorrectErrorHypothesis 允许学生纠正、反驳或撤回错因假设。
func (h *Harness) CorrectErrorHypothesis(
	hypothesisID string,
	status memory.HypothesisStatus,
	studentCorrection string,
) error {
	hypothesisID = strings.TrimSpace(hypothesisID)
	if err := h.tutor.CorrectErrorHypothesis(hypothesisID, status, studentCorrection); err != nil {
		return err
	}
	if hypothesis, err := h.store.GetErrorHypothesis(hypothesisID); err == nil {
		sessionID, _ := h.activityTraceContext(hypothesis.ActivityID)
		h.recordSyntheticTrace(sessionID, hypothesis.KPID, "correct_error_hypothesis",
			fmt.Sprintf("错因假设改为 %s：%s", hypothesis.Status, hypothesis.StudentCorrection))
	}
	return nil
}

// PlanExam 从目标库生成可预览、可调整的组卷计划。
func (h *Harness) PlanExam(
	ctx context.Context,
	req pedagogy.ExamPlanRequest,
) (pedagogy.ExamPlan, memory.Activity, error) {
	plan, activity, err := h.tutor.PlanExam(normalizeFacadeContext(ctx), req)
	if err != nil {
		return plan, activity, err
	}
	kpID := ""
	if len(plan.TargetIDs) > 0 {
		kpID = h.targetKPID(plan.TargetIDs[0])
	}
	h.recordSyntheticTrace(plan.SessionID, kpID, "plan_exam",
		fmt.Sprintf("组卷预览：%d 题、预计 %d 分钟、覆盖 %d/%d 个目标",
			plan.PlannedQuestionCount, plan.EstimatedMinutes,
			len(plan.CoveredTargetIDs), len(plan.TargetIDs)))
	return plan, activity, nil
}

// ConfirmAndFreezeExam 确认调整并冻结整卷题位与评分键。
func (h *Harness) ConfirmAndFreezeExam(
	ctx context.Context,
	activityID string,
	adj pedagogy.ExamAdjustments,
) (memory.Activity, []memory.ActivityItem, error) {
	activity, items, err := h.tutor.ConfirmAndFreezeExam(normalizeFacadeContext(ctx), strings.TrimSpace(activityID), adj)
	if err != nil {
		return activity, items, err
	}
	kpID := ""
	if len(items) > 0 {
		kpID = h.targetKPID(items[0].TargetID)
	}
	h.recordSyntheticTrace(activity.SessionID, kpID, "confirm_and_freeze_exam",
		fmt.Sprintf("冻结整卷：%d 个题位，状态=%s", len(items), activity.Lifecycle))
	return activity, items, nil
}

// SubmitExam 幂等交卷并逐题批改。
func (h *Harness) SubmitExam(
	ctx context.Context,
	req pedagogy.SubmitExamRequest,
) (pedagogy.ExamDebrief, error) {
	debrief, err := h.tutor.SubmitExam(normalizeFacadeContext(ctx), req)
	if err != nil {
		return debrief, err
	}
	kpID := ""
	if len(debrief.Items) > 0 {
		kpID = h.targetKPID(debrief.Items[0].TargetID)
	}
	h.recordSyntheticTrace(debrief.Activity.SessionID, kpID, "submit_exam",
		fmt.Sprintf("交卷讲评：%.2f/%.2f，待复核=%d，待重试=%d",
			debrief.ScoreEarned, debrief.ScoreTotal,
			len(debrief.PendingReviewItemIDs), len(debrief.PendingRetryItemIDs)))
	return debrief, nil
}

// ResumeExamGrading 恢复中断的整卷批改。
func (h *Harness) ResumeExamGrading(ctx context.Context, activityID string) (pedagogy.ExamDebrief, error) {
	debrief, err := h.tutor.ResumeExamGrading(normalizeFacadeContext(ctx), strings.TrimSpace(activityID))
	if err != nil {
		return debrief, err
	}
	h.recordSyntheticTrace(debrief.Activity.SessionID, "", "resume_exam_grading",
		fmt.Sprintf("恢复整卷批改：完整=%t，待重试=%d", debrief.FullyGraded, len(debrief.PendingRetryItemIDs)))
	return debrief, nil
}

// BuildExamDebrief 重新读取并构建整卷讲评。
func (h *Harness) BuildExamDebrief(ctx context.Context, activityID string) (pedagogy.ExamDebrief, error) {
	debrief, err := h.tutor.BuildExamDebrief(normalizeFacadeContext(ctx), strings.TrimSpace(activityID))
	if err != nil {
		return debrief, err
	}
	h.recordSyntheticTrace(debrief.Activity.SessionID, "", "build_exam_debrief",
		fmt.Sprintf("构建讲评：得分 %.2f/%.2f", debrief.ScoreEarned, debrief.ScoreTotal))
	return debrief, nil
}

// CreateTargetedFollowUpFromExam 从原卷失分项创建新的针对性跟进活动。
func (h *Harness) CreateTargetedFollowUpFromExam(
	ctx context.Context,
	examActivityID string,
	opts pedagogy.ExamFollowUpOptions,
) (pedagogy.ActivitySessionView, error) {
	view, err := h.tutor.CreateTargetedFollowUpFromExam(normalizeFacadeContext(ctx), strings.TrimSpace(examActivityID), opts)
	if err != nil {
		return view, err
	}
	kpID := ""
	if view.CurrentItem != nil {
		kpID = h.targetKPID(view.CurrentItem.TargetID)
	}
	h.recordSyntheticTrace(view.SessionID, kpID, "create_targeted_followup_from_exam",
		fmt.Sprintf("从原卷创建跟进活动：%d 题", len(view.Items)))
	return view, nil
}

// ExportExamMarkdown 导出空白卷或带答案解析的 Markdown。
func (h *Harness) ExportExamMarkdown(activityID string, includeAnswers bool) (string, error) {
	activityID = strings.TrimSpace(activityID)
	markdown, err := h.tutor.ExportExamMarkdown(activityID, includeAnswers)
	if err != nil {
		return markdown, err
	}
	sessionID, kpID := h.activityTraceContext(activityID)
	h.recordSyntheticTrace(sessionID, kpID, "export_exam_markdown",
		fmt.Sprintf("导出整卷 Markdown：含答案=%t，长度=%d", includeAnswers, len([]rune(markdown))))
	return markdown, nil
}

// RecommendNextAction 基于具体记录给出长期下一步建议。
func (h *Harness) RecommendNextAction(
	ctx context.Context,
	req pedagogy.RecommendRequest,
) (pedagogy.Recommendation, error) {
	rec, err := h.tutor.RecommendNextAction(normalizeFacadeContext(ctx), req)
	if err != nil {
		return rec, err
	}
	kpID := h.targetKPID(rec.TargetID)
	h.recordSyntheticTrace(req.SessionID, kpID, "recommend_next_action",
		fmt.Sprintf("推荐 %s：%s", rec.Action, rec.WhyNow))
	return rec, nil
}

// FileAppeal 对历史评分发起正式复核。
func (h *Harness) FileAppeal(
	ctx context.Context,
	req pedagogy.FileAppealRequest,
) (memory.GradeAppeal, error) {
	appeal, err := h.tutor.FileAppeal(normalizeFacadeContext(ctx), req)
	if err != nil {
		return appeal, err
	}
	var sessionID, kpID string
	if item, loadErr := h.store.GetActivityItem(appeal.ItemID); loadErr == nil {
		sessionID, kpID = h.itemTraceContext(item)
	}
	h.recordSyntheticTrace(sessionID, kpID, "file_appeal",
		fmt.Sprintf("提交申诉 %s：%s", appeal.ID, appeal.StudentReason))
	return appeal, nil
}

// ResolveAppeal 独立复核并原子同步成绩、证据与盲区。
func (h *Harness) ResolveAppeal(
	ctx context.Context,
	req pedagogy.ResolveAppealRequest,
) (memory.AppealCommitResult, error) {
	res, err := h.tutor.ResolveAppeal(normalizeFacadeContext(ctx), req)
	if err != nil {
		return res, err
	}
	sessionID, kpID := h.itemTraceContext(res.Item)
	h.recordSyntheticTrace(sessionID, kpID, "resolve_appeal",
		fmt.Sprintf("申诉 %s 裁决为 %s，新分 %.2f", res.Appeal.ID, res.Appeal.Status, res.Appeal.NewScore))
	return res, nil
}

// SetPersonalTargetTag 设置个人目标标记，不改客观状态。
func (h *Harness) SetPersonalTargetTag(targetID string, tag memory.PersonalTag, note string) error {
	targetID = strings.TrimSpace(targetID)
	if err := h.tutor.SetPersonalTargetTag(targetID, tag, note); err != nil {
		return err
	}
	h.recordSyntheticTrace("", h.targetKPID(targetID), "set_personal_target_tag",
		fmt.Sprintf("目标 %s 个人标记设为 %q", targetID, tag))
	return nil
}

// SetWeaknessPersonalArchived 设置盲区个人归档，不关闭客观盲区。
func (h *Harness) SetWeaknessPersonalArchived(weaknessID string, archived bool) error {
	weaknessID = strings.TrimSpace(weaknessID)
	if err := h.tutor.SetWeaknessPersonalArchived(weaknessID, archived); err != nil {
		return err
	}
	sessionID, kpID := "", ""
	if weakness, err := h.store.GetWeakness(weaknessID); err == nil {
		sessionID, kpID = weakness.SessionID, weakness.KPID
	}
	h.recordSyntheticTrace(sessionID, kpID, "set_weakness_personal_archived",
		fmt.Sprintf("盲区 %s 个人归档=%t", weaknessID, archived))
	return nil
}

// SwitchTeachingMode 在讲懂、直接考、跳过和停止之间切换。
func (h *Harness) SwitchTeachingMode(
	ctx context.Context,
	req pedagogy.TeachingModeSwitchRequest,
) (pedagogy.TeachingModeSwitchResult, error) {
	res, err := h.tutor.SwitchTeachingMode(normalizeFacadeContext(ctx), req)
	if err != nil {
		return res, err
	}
	h.recordSyntheticTrace(req.SessionID, h.targetKPID(req.TargetID), "switch_teaching_mode",
		fmt.Sprintf("学习模式切换为 %s：%s", res.Intent, res.Message))
	return res, nil
}

// ListActivities 转发活动列表查询。
func (h *Harness) ListActivities(filter memory.ActivityFilter) ([]memory.Activity, error) {
	return h.store.ListActivities(filter)
}

// GetActivity 转发单个活动查询。
func (h *Harness) GetActivity(id string) (memory.Activity, error) {
	return h.store.GetActivity(strings.TrimSpace(id))
}

// ListActivityItems 转发活动题位列表查询。
func (h *Harness) ListActivityItems(activityID string) ([]memory.ActivityItem, error) {
	return h.store.ListActivityItems(strings.TrimSpace(activityID))
}

// ListAttemptsByItem 转发逐题作答历史查询。
func (h *Harness) ListAttemptsByItem(itemID string) ([]memory.Attempt, error) {
	return h.store.ListAttemptsByItem(strings.TrimSpace(itemID))
}

// ListTargetEvidence 转发逐目标能力证据查询。
func (h *Harness) ListTargetEvidence(filter memory.EvidenceFilter) ([]memory.TargetEvidence, error) {
	return h.store.ListTargetEvidence(filter)
}

// ListErrorHypotheses 转发错因假设查询。
func (h *Harness) ListErrorHypotheses(filter memory.HypothesisFilter) ([]memory.ErrorHypothesis, error) {
	return h.store.ListErrorHypotheses(filter)
}

// ListGradeAppeals 转发申诉列表查询。
func (h *Harness) ListGradeAppeals(filter memory.AppealFilter) ([]memory.GradeAppeal, error) {
	return h.store.ListGradeAppeals(filter)
}

// ListGroundingRecords 转发联网核实记录查询。
func (h *Harness) ListGroundingRecords(filter memory.GroundingFilter) ([]memory.GroundingRecord, error) {
	return h.store.ListGroundingRecords(filter)
}

// ListHelpEvents 转发求助事件列表查询。
func (h *Harness) ListHelpEvents(filter memory.HelpEventFilter) ([]memory.HelpEvent, error) {
	return h.store.ListHelpEvents(filter)
}
