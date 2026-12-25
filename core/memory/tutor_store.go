package memory

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

type sqlQueryExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

type sqlQuerier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

func queryListWith[T any](q sqlQuerier, query string, args []any, scan func(rowScanner) (T, error)) ([]T, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		value, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, rows.Err()
}

func normalizedTime(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC()
}

func encodeStringSlice(raw string, values []string) (string, []string, error) {
	if strings.TrimSpace(raw) != "" {
		var decoded []string
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			return "", nil, fmt.Errorf("解析字符串列表 JSON 失败: %w", err)
		}
		if decoded == nil {
			decoded = []string{}
		}
		return raw, decoded, nil
	}
	if values == nil {
		values = []string{}
	}
	data, err := json.Marshal(values)
	if err != nil {
		return "", nil, err
	}
	return string(data), values, nil
}

func decodeStringSlice(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return []string{}, nil
	}
	var values []string
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil, err
	}
	if values == nil {
		values = []string{}
	}
	return values, nil
}

func encodeIntSlice(raw string, values []int) (string, []int, error) {
	if strings.TrimSpace(raw) != "" {
		var decoded []int
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			return "", nil, fmt.Errorf("解析整数列表 JSON 失败: %w", err)
		}
		if decoded == nil {
			decoded = []int{}
		}
		return raw, decoded, nil
	}
	if values == nil {
		values = []int{}
	}
	data, err := json.Marshal(values)
	if err != nil {
		return "", nil, err
	}
	return string(data), values, nil
}

func decodeIntSlice(raw string) ([]int, error) {
	if strings.TrimSpace(raw) == "" {
		return []int{}, nil
	}
	var values []int
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil, err
	}
	if values == nil {
		values = []int{}
	}
	return values, nil
}

const targetCols = `id, kp_id, source_id, chunk_id, subject, chapter, title, action_goal, conditions_json, pitfalls, short_example, source_locator, origin_tag, expansion_state, gap_note, original_question_json, semantic_version, state_revision, status, merged_into_id, personal_tag, personal_note, created_at, updated_at`

func scanLearningTarget(sc rowScanner) (LearningTarget, error) {
	var target LearningTarget
	var conditionsJSON, originalJSON, originTag, expansionState, status, personalTag, created, updated string
	err := sc.Scan(&target.ID, &target.KPID, &target.SourceID, &target.ChunkID, &target.Subject,
		&target.Chapter, &target.Title, &target.ActionGoal, &conditionsJSON, &target.Pitfalls,
		&target.ShortExample, &target.SourceLocator, &originTag, &expansionState, &target.GapNote,
		&originalJSON, &target.SemanticVersion, &target.StateRevision, &status, &target.MergedIntoID,
		&personalTag, &target.PersonalNote, &created, &updated)
	if err != nil {
		return target, err
	}
	target.Conditions, err = decodeStringSlice(conditionsJSON)
	if err != nil {
		return target, fmt.Errorf("解析目标条件失败: %w", err)
	}
	target.ConditionsJSON = conditionsJSON
	target.OriginalQuestionJSON = originalJSON
	if strings.TrimSpace(originalJSON) != "" && strings.TrimSpace(originalJSON) != "null" {
		var original OriginalQuestionRef
		if err := json.Unmarshal([]byte(originalJSON), &original); err != nil {
			return target, fmt.Errorf("解析资料原题失败: %w", err)
		}
		target.OriginalQuestion = &original
	}
	target.OriginTag = TargetOriginTag(originTag)
	target.ExpansionState = TargetExpansionState(expansionState)
	target.Status = TargetStatus(status)
	target.PersonalTag = PersonalTag(personalTag)
	target.CreatedAt, target.UpdatedAt = parseTime(created), parseTime(updated)
	return target, nil
}

func getLearningTargetWith(qr queryRower, id string) (LearningTarget, error) {
	target, err := scanLearningTarget(qr.QueryRow(`SELECT `+targetCols+` FROM learning_targets WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return target, notFound("学习目标", id)
	}
	return target, err
}

func targetOriginalJSON(t LearningTarget) (string, error) {
	if t.OriginalQuestionJSON != "" {
		return t.OriginalQuestionJSON, nil
	}
	if t.OriginalQuestion == nil {
		return "", nil
	}
	if *t.OriginalQuestion == (OriginalQuestionRef{}) {
		return "", nil
	}
	data, err := json.Marshal(t.OriginalQuestion)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func targetSemanticFingerprint(t LearningTarget) string {
	conditions := make([]string, 0, len(t.Conditions))
	for _, condition := range t.Conditions {
		conditions = append(conditions, strings.TrimSpace(condition))
	}
	sort.Strings(conditions)
	data, _ := json.Marshal(struct {
		ActionGoal string   `json:"action_goal"`
		Conditions []string `json:"conditions"`
	}{
		ActionGoal: strings.TrimSpace(t.ActionGoal),
		Conditions: conditions,
	})
	return string(data)
}

func validateLearningTarget(t LearningTarget) error {
	if !ValidTargetOriginTag(t.OriginTag) {
		return fmt.Errorf("非法目标来源标签: %q", t.OriginTag)
	}
	if !ValidTargetExpansionState(t.ExpansionState) {
		return fmt.Errorf("非法目标展开状态: %q", t.ExpansionState)
	}
	if !ValidTargetStatus(t.Status) {
		return fmt.Errorf("非法目标状态: %q", t.Status)
	}
	if !ValidPersonalTag(t.PersonalTag) {
		return fmt.Errorf("非法个人标记: %q", t.PersonalTag)
	}
	return nil
}

func insertLearningTargetWith(qe sqlQueryExecer, target LearningTarget, conditionsJSON, originalJSON string) error {
	_, err := qe.Exec(`INSERT INTO learning_targets (`+targetCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		target.ID, target.KPID, target.SourceID, target.ChunkID, target.Subject, target.Chapter, target.Title,
		target.ActionGoal, conditionsJSON, target.Pitfalls, target.ShortExample, target.SourceLocator,
		string(target.OriginTag), string(target.ExpansionState), target.GapNote, originalJSON,
		target.SemanticVersion, target.StateRevision, string(target.Status), target.MergedIntoID,
		string(target.PersonalTag), target.PersonalNote, formatTime(target.CreatedAt), formatTime(target.UpdatedAt))
	return err
}

func updateLearningTargetWith(qe sqlQueryExecer, target LearningTarget, conditionsJSON, originalJSON string) error {
	_, err := qe.Exec(`UPDATE learning_targets SET kp_id=?, source_id=?, chunk_id=?, subject=?, chapter=?, title=?,
		action_goal=?, conditions_json=?, pitfalls=?, short_example=?, source_locator=?, origin_tag=?,
		expansion_state=?, gap_note=?, original_question_json=?, semantic_version=?, state_revision=?,
		status=?, merged_into_id=?, personal_tag=?, personal_note=?, updated_at=? WHERE id=?`,
		target.KPID, target.SourceID, target.ChunkID, target.Subject, target.Chapter, target.Title,
		target.ActionGoal, conditionsJSON, target.Pitfalls, target.ShortExample, target.SourceLocator,
		string(target.OriginTag), string(target.ExpansionState), target.GapNote, originalJSON,
		target.SemanticVersion, target.StateRevision, string(target.Status), target.MergedIntoID,
		string(target.PersonalTag), target.PersonalNote, formatTime(target.UpdatedAt), target.ID)
	return err
}

func saveLearningTargetWith(qe sqlQueryExecer, target LearningTarget, bumpSemantic ...bool) (LearningTarget, error) {
	if target.ID == "" {
		target.ID = newID()
	}
	if target.Conditions == nil && strings.TrimSpace(target.ConditionsJSON) != "" {
		conditions, err := decodeStringSlice(target.ConditionsJSON)
		if err != nil {
			return target, fmt.Errorf("解析目标条件失败: %w", err)
		}
		target.Conditions = conditions
	}
	originProvided := target.OriginTag != ""
	expansionProvided := target.ExpansionState != ""
	statusProvided := target.Status != ""
	personalTagProvided := target.PersonalTag != ""
	if target.OriginTag == "" {
		target.OriginTag = OriginTagExtracted
	}
	if target.ExpansionState == "" {
		target.ExpansionState = ExpansionExpanded
	}
	if target.Status == "" {
		target.Status = TargetActive
	}
	if target.PersonalTag == "" {
		target.PersonalTag = PersonalTagNone
	}
	if target.SemanticVersion <= 0 {
		target.SemanticVersion = 1
	}
	if target.StateRevision <= 0 {
		target.StateRevision = 1
	}

	existing, err := getLearningTargetWith(qe, target.ID)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return target, err
	}
	now := nowUTC()
	if !exists {
		if target.Conditions == nil {
			target.Conditions = []string{}
		}
		target.CreatedAt, target.UpdatedAt = now, now
		if err := validateLearningTarget(target); err != nil {
			return target, err
		}
		conditionsJSON, conditions, err := encodeStringSlice("", target.Conditions)
		if err != nil {
			return target, err
		}
		target.Conditions = conditions
		target.ConditionsJSON = conditionsJSON
		originalJSON, err := targetOriginalJSON(target)
		if err != nil {
			return target, err
		}
		if err := insertLearningTargetWith(qe, target, conditionsJSON, originalJSON); err != nil {
			return target, err
		}
		return target, nil
	}

	if target.KPID == "" {
		target.KPID = existing.KPID
	}
	if target.SourceID == "" {
		target.SourceID = existing.SourceID
	}
	if target.ChunkID == "" {
		target.ChunkID = existing.ChunkID
	}
	if target.Subject == "" {
		target.Subject = existing.Subject
	}
	if target.Chapter == "" {
		target.Chapter = existing.Chapter
	}
	if target.Title == "" {
		target.Title = existing.Title
	}
	if target.ActionGoal == "" {
		target.ActionGoal = existing.ActionGoal
	}
	if target.Conditions == nil {
		target.Conditions = append([]string(nil), existing.Conditions...)
	}
	if target.Pitfalls == "" {
		target.Pitfalls = existing.Pitfalls
	}
	if target.ShortExample == "" {
		target.ShortExample = existing.ShortExample
	}
	if target.SourceLocator == "" {
		target.SourceLocator = existing.SourceLocator
	}
	if !originProvided && existing.OriginTag != "" {
		target.OriginTag = existing.OriginTag
	}
	if !expansionProvided && existing.ExpansionState != "" {
		target.ExpansionState = existing.ExpansionState
	}
	if target.GapNote == "" {
		target.GapNote = existing.GapNote
	}
	if target.OriginalQuestion == nil && target.OriginalQuestionJSON == "" {
		target.OriginalQuestion = existing.OriginalQuestion
		target.OriginalQuestionJSON = existing.OriginalQuestionJSON
	}
	if !statusProvided && existing.Status != "" {
		target.Status = existing.Status
	}
	if target.MergedIntoID == "" {
		target.MergedIntoID = existing.MergedIntoID
	}
	if !personalTagProvided && existing.PersonalTag != "" {
		target.PersonalTag = existing.PersonalTag
	}
	if target.PersonalNote == "" {
		target.PersonalNote = existing.PersonalNote
	}

	semanticChanged := targetSemanticFingerprint(existing) != targetSemanticFingerprint(target)
	bump := semanticChanged
	if len(bumpSemantic) > 0 {
		bump = bumpSemantic[0]
	}
	target.SemanticVersion = existing.SemanticVersion
	if bump {
		target.SemanticVersion = existing.SemanticVersion + 1
	}
	target.StateRevision = existing.StateRevision + 1
	target.CreatedAt = existing.CreatedAt
	target.UpdatedAt = now
	if err := validateLearningTarget(target); err != nil {
		return target, err
	}
	conditionsJSON, conditions, err := encodeStringSlice("", target.Conditions)
	if err != nil {
		return target, err
	}
	target.Conditions = conditions
	target.ConditionsJSON = conditionsJSON
	originalJSON, err := targetOriginalJSON(target)
	if err != nil {
		return target, err
	}
	if err := updateLearningTargetWith(qe, target, conditionsJSON, originalJSON); err != nil {
		return target, err
	}
	return target, nil
}

// SaveLearningTarget 新增或更新学习目标。省略 bumpSemantic 时按“含义+条件”自动判定；
// 显式传入 bool 时可严格控制 semantic_version 是否递增。state_revision 始终独立递增。
func (s *Store) SaveLearningTarget(target LearningTarget, bumpSemantic ...bool) (LearningTarget, error) {
	return saveLearningTargetWith(s.db, target, bumpSemantic...)
}

// UpdateLearningTargetContent 保存实质内容变化并递增 semantic_version。
func (s *Store) UpdateLearningTargetContent(target LearningTarget) (LearningTarget, error) {
	return s.SaveLearningTarget(target, true)
}

// UpdateLearningTargetMeta 保存状态或元数据变化，不改变 semantic_version。
func (s *Store) UpdateLearningTargetMeta(target LearningTarget) (LearningTarget, error) {
	return s.SaveLearningTarget(target, false)
}

// GetLearningTarget 按 ID 读取学习目标。
func (s *Store) GetLearningTarget(id string) (LearningTarget, error) {
	return getLearningTargetWith(s.db, id)
}

// ListLearningTargets 按过滤条件列出学习目标。
func (s *Store) ListLearningTargets(filter TargetFilter) ([]LearningTarget, error) {
	var where []string
	var args []any
	if filter.ID != "" {
		where, args = append(where, "id = ?"), append(args, filter.ID)
	}
	if filter.SourceID != "" {
		where, args = append(where, "source_id = ?"), append(args, filter.SourceID)
	}
	if filter.KPID != "" {
		where, args = append(where, "kp_id = ?"), append(args, filter.KPID)
	}
	if filter.Subject != "" {
		where, args = append(where, "subject = ?"), append(args, filter.Subject)
	}
	if filter.Status != "" {
		where, args = append(where, "status = ?"), append(args, string(filter.Status))
	}
	if filter.PersonalTag != "" {
		where, args = append(where, "personal_tag = ?"), append(args, string(filter.PersonalTag))
	}
	if filter.OriginTag != "" {
		where, args = append(where, "origin_tag = ?"), append(args, string(filter.OriginTag))
	}
	if filter.ExpansionState != "" {
		where, args = append(where, "expansion_state = ?"), append(args, string(filter.ExpansionState))
	}
	if filter.MergedIntoID != "" {
		where, args = append(where, "merged_into_id = ?"), append(args, filter.MergedIntoID)
	}
	query, args := joinWhere(`SELECT `+targetCols+` FROM learning_targets`, where, args)
	query += ` ORDER BY updated_at DESC, id ASC`
	return queryListWith(s.db, query, args, scanLearningTarget)
}

// MergeLearningTargets 将 mergeID 标记为并入 keepID，不修改历史证据或语义版本。
func (s *Store) MergeLearningTargets(keepID, mergeID string) error {
	if keepID == "" || mergeID == "" {
		return fmt.Errorf("合并目标需要 keepID 与 mergeID")
	}
	if keepID == mergeID {
		return fmt.Errorf("不能将学习目标并入自身")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	keep, err := getLearningTargetWith(tx, keepID)
	if err != nil {
		return err
	}
	merge, err := getLearningTargetWith(tx, mergeID)
	if err != nil {
		return err
	}
	if keep.Status == TargetMerged {
		return fmt.Errorf("保留目标 %q 已处于 merged 状态", keepID)
	}
	if merge.Status == TargetMerged && merge.MergedIntoID == keepID {
		return tx.Commit()
	}
	now := formatTime(nowUTC())
	if _, err := tx.Exec(`UPDATE learning_targets SET status=?, merged_into_id=?, state_revision=state_revision+1, updated_at=? WHERE id=?`,
		string(TargetMerged), keepID, now, mergeID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE learning_targets SET state_revision=state_revision+1, updated_at=? WHERE id=?`, now, keepID); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteLearningTarget 删除学习目标本身，不删除历史活动、作答或能力证据。
func (s *Store) DeleteLearningTarget(id string) error {
	res, err := s.db.Exec(`DELETE FROM learning_targets WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return requireRow(res, "学习目标", id)
}

// SetPersonalTargetTag 更新个人标记与备注，不改变客观状态、证据或成绩。
func (s *Store) SetPersonalTargetTag(targetID string, tag PersonalTag, note string) error {
	if !ValidPersonalTag(tag) {
		return fmt.Errorf("非法个人标记: %q", tag)
	}
	res, err := s.db.Exec(`UPDATE learning_targets SET personal_tag=?, personal_note=?, state_revision=state_revision+1, updated_at=? WHERE id=?`,
		string(tag), note, formatTime(nowUTC()), targetID)
	if err != nil {
		return err
	}
	return requireRow(res, "学习目标", targetID)
}

const activityCols = `id, session_id, source_id, subject, kind, mode, title, scope_json, plan_json, reveal_policy, help_policy, lifecycle, time_limit_sec, elapsed_sec, current_item_index, revision, submit_op_key, submit_payload_hash, score_earned, score_total, help_affected_item_ids_json, resume_note, recommendation_reason, created_at, updated_at, submitted_at, graded_at`

func scanActivity(sc rowScanner) (Activity, error) {
	var activity Activity
	var kind, mode, revealPolicy, helpPolicy, lifecycle, helpIDsJSON, created, updated, submitted, graded string
	err := sc.Scan(&activity.ID, &activity.SessionID, &activity.SourceID, &activity.Subject, &kind, &mode,
		&activity.Title, &activity.ScopeJSON, &activity.PlanJSON, &revealPolicy, &helpPolicy, &lifecycle,
		&activity.TimeLimitSec, &activity.ElapsedSec, &activity.CurrentItemIndex, &activity.Revision,
		&activity.SubmitOpKey, &activity.SubmitPayloadHash, &activity.ScoreEarned, &activity.ScoreTotal,
		&helpIDsJSON, &activity.ResumeNote, &activity.RecommendationReason, &created, &updated, &submitted, &graded)
	if err != nil {
		return activity, err
	}
	activity.Kind = ActivityKind(kind)
	activity.Mode = TeachingMode(mode)
	activity.RevealPolicy = RevealPolicy(revealPolicy)
	activity.HelpPolicy = HelpPolicy(helpPolicy)
	activity.Lifecycle = ActivityLifecycle(lifecycle)
	activity.HelpAffectedItemIDsJSON = helpIDsJSON
	activity.HelpAffectedItemIDs, err = decodeStringSlice(helpIDsJSON)
	if err != nil {
		return activity, fmt.Errorf("解析求助影响题目列表失败: %w", err)
	}
	activity.CreatedAt, activity.UpdatedAt = parseTime(created), parseTime(updated)
	activity.SubmittedAt, activity.GradedAt = parseTime(submitted), parseTime(graded)
	return activity, nil
}

func getActivityWith(qr queryRower, id string) (Activity, error) {
	activity, err := scanActivity(qr.QueryRow(`SELECT `+activityCols+` FROM activities WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return activity, notFound("活动", id)
	}
	return activity, err
}

func validateActivity(a Activity) error {
	if !ValidActivityKind(a.Kind) {
		return fmt.Errorf("非法活动类型: %q", a.Kind)
	}
	if !ValidTeachingMode(a.Mode) {
		return fmt.Errorf("非法教学模式: %q", a.Mode)
	}
	if !ValidRevealPolicy(a.RevealPolicy) {
		return fmt.Errorf("非法揭晓策略: %q", a.RevealPolicy)
	}
	if !ValidHelpPolicy(a.HelpPolicy) {
		return fmt.Errorf("非法求助策略: %q", a.HelpPolicy)
	}
	if !ValidActivityLifecycle(a.Lifecycle) {
		return fmt.Errorf("非法活动生命周期: %q", a.Lifecycle)
	}
	return nil
}

// CreateActivity 创建统一活动，默认处于 planning 生命周期。
func (s *Store) CreateActivity(activity Activity) (Activity, error) {
	if activity.ID == "" {
		activity.ID = newID()
	}
	if activity.Kind == "" {
		activity.Kind = ActivitySinglePractice
	}
	if activity.Mode == "" {
		activity.Mode = ModePractice
	}
	if activity.RevealPolicy == "" {
		activity.RevealPolicy = RevealImmediate
	}
	if activity.HelpPolicy == "" {
		activity.HelpPolicy = HelpAllow
	}
	if activity.Lifecycle == "" {
		activity.Lifecycle = LifecyclePlanning
	}
	if activity.ScopeJSON == "" {
		activity.ScopeJSON = "{}"
	}
	if activity.PlanJSON == "" {
		activity.PlanJSON = "{}"
	}
	if activity.Revision <= 0 {
		activity.Revision = 1
	}
	if err := validateActivity(activity); err != nil {
		return activity, err
	}
	helpIDsJSON, helpIDs, err := encodeStringSlice(activity.HelpAffectedItemIDsJSON, activity.HelpAffectedItemIDs)
	if err != nil {
		return activity, err
	}
	activity.HelpAffectedItemIDs = helpIDs
	activity.HelpAffectedItemIDsJSON = helpIDsJSON
	now := nowUTC()
	activity.CreatedAt = normalizedTime(activity.CreatedAt)
	if activity.CreatedAt.IsZero() {
		activity.CreatedAt = now
	}
	activity.UpdatedAt = now
	activity.SubmittedAt = normalizedTime(activity.SubmittedAt)
	activity.GradedAt = normalizedTime(activity.GradedAt)
	_, err = s.db.Exec(`INSERT INTO activities (`+activityCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		activity.ID, activity.SessionID, activity.SourceID, activity.Subject, string(activity.Kind), string(activity.Mode),
		activity.Title, activity.ScopeJSON, activity.PlanJSON, string(activity.RevealPolicy), string(activity.HelpPolicy),
		string(activity.Lifecycle), activity.TimeLimitSec, activity.ElapsedSec, activity.CurrentItemIndex, activity.Revision,
		activity.SubmitOpKey, activity.SubmitPayloadHash, activity.ScoreEarned, activity.ScoreTotal, helpIDsJSON,
		activity.ResumeNote, activity.RecommendationReason, formatTime(activity.CreatedAt), formatTime(activity.UpdatedAt),
		formatTime(activity.SubmittedAt), formatTime(activity.GradedAt))
	return activity, err
}

// GetActivity 按 ID 读取活动。
func (s *Store) GetActivity(id string) (Activity, error) {
	return getActivityWith(s.db, id)
}

// ListActivities 按过滤条件列出活动。
func (s *Store) ListActivities(filter ActivityFilter) ([]Activity, error) {
	var where []string
	var args []any
	if filter.ID != "" {
		where, args = append(where, "id = ?"), append(args, filter.ID)
	}
	if filter.SessionID != "" {
		where, args = append(where, "session_id = ?"), append(args, filter.SessionID)
	}
	if filter.SourceID != "" {
		where, args = append(where, "source_id = ?"), append(args, filter.SourceID)
	}
	if filter.Subject != "" {
		where, args = append(where, "subject = ?"), append(args, filter.Subject)
	}
	if filter.Kind != "" {
		where, args = append(where, "kind = ?"), append(args, string(filter.Kind))
	}
	if filter.Mode != "" {
		where, args = append(where, "mode = ?"), append(args, string(filter.Mode))
	}
	if filter.Lifecycle != "" {
		where, args = append(where, "lifecycle = ?"), append(args, string(filter.Lifecycle))
	}
	query, args := joinWhere(`SELECT `+activityCols+` FROM activities`, where, args)
	query += ` ORDER BY updated_at DESC, id ASC`
	return queryListWith(s.db, query, args, scanActivity)
}

// UpdateActivityState 更新活动的生命周期、计时、当前位置与恢复信息。
func (s *Store) UpdateActivityState(activity Activity) error {
	existing, err := getActivityWith(s.db, activity.ID)
	if err != nil {
		return err
	}
	if activity.SessionID != "" {
		existing.SessionID = activity.SessionID
	}
	if activity.SourceID != "" {
		existing.SourceID = activity.SourceID
	}
	if activity.Subject != "" {
		existing.Subject = activity.Subject
	}
	if activity.Kind != "" {
		existing.Kind = activity.Kind
	}
	if activity.Mode != "" {
		existing.Mode = activity.Mode
	}
	if activity.Title != "" {
		existing.Title = activity.Title
	}
	if activity.ScopeJSON != "" {
		existing.ScopeJSON = activity.ScopeJSON
	}
	if activity.PlanJSON != "" {
		existing.PlanJSON = activity.PlanJSON
	}
	if activity.RevealPolicy != "" {
		existing.RevealPolicy = activity.RevealPolicy
	}
	if activity.HelpPolicy != "" {
		existing.HelpPolicy = activity.HelpPolicy
	}
	if activity.Lifecycle != "" {
		existing.Lifecycle = activity.Lifecycle
	}
	if activity.TimeLimitSec != 0 {
		existing.TimeLimitSec = activity.TimeLimitSec
	}
	if activity.ElapsedSec != 0 {
		existing.ElapsedSec = activity.ElapsedSec
	}
	if activity.CurrentItemIndex != 0 {
		existing.CurrentItemIndex = activity.CurrentItemIndex
	}
	if activity.ResumeNote != "" {
		existing.ResumeNote = activity.ResumeNote
	}
	if activity.RecommendationReason != "" {
		existing.RecommendationReason = activity.RecommendationReason
	}
	if err := validateActivity(existing); err != nil {
		return err
	}
	revision := existing.Revision + 1
	if activity.Revision > revision {
		revision = activity.Revision
	}
	res, err := s.db.Exec(`UPDATE activities SET session_id=?, source_id=?, subject=?, kind=?, mode=?, title=?,
		scope_json=?, plan_json=?, reveal_policy=?, help_policy=?, lifecycle=?, time_limit_sec=?, elapsed_sec=?,
		current_item_index=?, revision=?, resume_note=?, recommendation_reason=?, updated_at=? WHERE id=?`,
		existing.SessionID, existing.SourceID, existing.Subject, string(existing.Kind), string(existing.Mode), existing.Title,
		existing.ScopeJSON, existing.PlanJSON, string(existing.RevealPolicy), string(existing.HelpPolicy),
		string(existing.Lifecycle), existing.TimeLimitSec, existing.ElapsedSec, existing.CurrentItemIndex, revision,
		existing.ResumeNote, existing.RecommendationReason, formatTime(nowUTC()), existing.ID)
	if err != nil {
		return err
	}
	return requireRow(res, "活动", existing.ID)
}

// FreezeActivity 将 planning 活动冻结为 active，并冻结全部题位；重复调用幂等。
func (s *Store) FreezeActivity(activityID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	activity, err := getActivityWith(tx, activityID)
	if err != nil {
		return err
	}
	var unfrozen int
	if err := tx.QueryRow(`SELECT COUNT(1) FROM activity_items WHERE activity_id = ? AND frozen = 0`, activityID).Scan(&unfrozen); err != nil {
		return err
	}
	lifecycle := activity.Lifecycle
	changed := unfrozen > 0
	if lifecycle == LifecyclePlanning {
		lifecycle = LifecycleActive
		changed = true
	}
	now := formatTime(nowUTC())
	if unfrozen > 0 {
		if _, err := tx.Exec(`UPDATE activity_items SET frozen = 1, updated_at = ? WHERE activity_id = ? AND frozen = 0`, now, activityID); err != nil {
			return err
		}
	}
	if changed {
		if _, err := tx.Exec(`UPDATE activities SET lifecycle = ?, revision = revision + 1, updated_at = ? WHERE id = ?`,
			string(lifecycle), now, activityID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const activityItemCols = `id, activity_id, seq, kp_id, target_id, target_semantic_version, item_origin, parent_item_id, parent_attempt_id, retest_weakness_id, retest_binding_token, frozen_snapshot_json, discriminative_intent_json, frozen, reveal_state, item_status, void_reason, flagged_unsure, followup_note, draft_text, draft_revision, max_score, earned_score, active_attempt_id, created_at, updated_at`

func scanActivityItem(sc rowScanner) (ActivityItem, error) {
	var item ActivityItem
	var itemOrigin, revealState, itemStatus, created, updated string
	var frozen, flaggedUnsure int
	err := sc.Scan(&item.ID, &item.ActivityID, &item.Seq, &item.KPID, &item.TargetID,
		&item.TargetSemanticVersion, &itemOrigin, &item.ParentItemID, &item.ParentAttemptID,
		&item.RetestWeaknessID, &item.RetestBindingToken, &item.FrozenSnapshotJSON,
		&item.DiscriminativeIntentJSON, &frozen, &revealState, &itemStatus, &item.VoidReason,
		&flaggedUnsure, &item.FollowupNote, &item.DraftText, &item.DraftRevision, &item.MaxScore,
		&item.EarnedScore, &item.ActiveAttemptID, &created, &updated)
	if err != nil {
		return item, err
	}
	item.ItemOrigin = ItemOrigin(itemOrigin)
	item.RevealState = RevealState(revealState)
	item.ItemStatus = ItemStatus(itemStatus)
	item.Frozen, item.FlaggedUnsure = frozen != 0, flaggedUnsure != 0
	item.CreatedAt, item.UpdatedAt = parseTime(created), parseTime(updated)
	return item, nil
}

func getActivityItemWith(qr queryRower, id string) (ActivityItem, error) {
	item, err := scanActivityItem(qr.QueryRow(`SELECT `+activityItemCols+` FROM activity_items WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return item, notFound("活动题目", id)
	}
	return item, err
}

func validateActivityItem(item ActivityItem) error {
	if !ValidItemOrigin(item.ItemOrigin) {
		return fmt.Errorf("非法题目来源类型: %q", item.ItemOrigin)
	}
	if !ValidRevealState(item.RevealState) {
		return fmt.Errorf("非法揭晓状态: %q", item.RevealState)
	}
	if !ValidItemStatus(item.ItemStatus) {
		return fmt.Errorf("非法题位状态: %q", item.ItemStatus)
	}
	return nil
}

// SaveActivityItem 新增或更新题位；已冻结题位拒绝覆盖并返回 ErrFrozenSnapshotImmutable。
func (s *Store) SaveActivityItem(item ActivityItem) (ActivityItem, error) {
	if item.ID == "" {
		item.ID = newID()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return item, err
	}
	defer tx.Rollback()

	existing, getErr := getActivityItemWith(tx, item.ID)
	exists := getErr == nil
	if getErr != nil && !errors.Is(getErr, sql.ErrNoRows) {
		return item, getErr
	}
	if exists && existing.Frozen {
		return item, ErrFrozenSnapshotImmutable
	}
	activity, err := getActivityWith(tx, item.ActivityID)
	if err != nil {
		return item, err
	}
	if !exists && activity.Lifecycle != LifecyclePlanning {
		return item, ErrFrozenSnapshotImmutable
	}

	if item.ItemOrigin == "" {
		item.ItemOrigin = OriginAINew
	}
	if item.RevealState == "" {
		item.RevealState = ItemHidden
	}
	if item.ItemStatus == "" {
		item.ItemStatus = ItemPending
	}
	if item.FrozenSnapshotJSON == "" {
		item.FrozenSnapshotJSON = "{}"
	}
	if item.DiscriminativeIntentJSON == "" {
		item.DiscriminativeIntentJSON = "{}"
	}
	if item.TargetSemanticVersion <= 0 {
		item.TargetSemanticVersion = 1
		if item.TargetID != "" {
			if target, err := getLearningTargetWith(tx, item.TargetID); err == nil && target.SemanticVersion > 0 {
				item.TargetSemanticVersion = target.SemanticVersion
			}
		}
	}
	if item.MaxScore <= 0 {
		item.MaxScore = 1
	}
	if item.Seq <= 0 {
		if err := tx.QueryRow(`SELECT COALESCE(MAX(seq), 0) + 1 FROM activity_items WHERE activity_id = ?`, item.ActivityID).Scan(&item.Seq); err != nil {
			return item, err
		}
	}
	now := nowUTC()
	if exists {
		item.CreatedAt = existing.CreatedAt
		item.UpdatedAt = now
	} else {
		item.CreatedAt, item.UpdatedAt = now, now
	}
	if err := validateActivityItem(item); err != nil {
		return item, err
	}
	if !exists {
		_, err = tx.Exec(`INSERT INTO activity_items (`+activityItemCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			item.ID, item.ActivityID, item.Seq, item.KPID, item.TargetID, item.TargetSemanticVersion,
			string(item.ItemOrigin), item.ParentItemID, item.ParentAttemptID, item.RetestWeaknessID,
			item.RetestBindingToken, item.FrozenSnapshotJSON, item.DiscriminativeIntentJSON, boolToInt(item.Frozen),
			string(item.RevealState), string(item.ItemStatus), item.VoidReason, boolToInt(item.FlaggedUnsure),
			item.FollowupNote, item.DraftText, item.DraftRevision, item.MaxScore, item.EarnedScore,
			item.ActiveAttemptID, formatTime(item.CreatedAt), formatTime(item.UpdatedAt))
	} else {
		_, err = tx.Exec(`UPDATE activity_items SET activity_id=?, seq=?, kp_id=?, target_id=?, target_semantic_version=?,
			item_origin=?, parent_item_id=?, parent_attempt_id=?, retest_weakness_id=?, retest_binding_token=?,
			frozen_snapshot_json=?, discriminative_intent_json=?, frozen=?, reveal_state=?, item_status=?,
			void_reason=?, flagged_unsure=?, followup_note=?, draft_text=?, draft_revision=?, max_score=?,
			earned_score=?, active_attempt_id=?, updated_at=? WHERE id=?`,
			item.ActivityID, item.Seq, item.KPID, item.TargetID, item.TargetSemanticVersion,
			string(item.ItemOrigin), item.ParentItemID, item.ParentAttemptID, item.RetestWeaknessID,
			item.RetestBindingToken, item.FrozenSnapshotJSON, item.DiscriminativeIntentJSON, boolToInt(item.Frozen),
			string(item.RevealState), string(item.ItemStatus), item.VoidReason, boolToInt(item.FlaggedUnsure),
			item.FollowupNote, item.DraftText, item.DraftRevision, item.MaxScore, item.EarnedScore,
			item.ActiveAttemptID, formatTime(item.UpdatedAt), item.ID)
	}
	if err != nil {
		return item, err
	}
	if err := tx.Commit(); err != nil {
		return item, err
	}
	return item, nil
}

// GetActivityItem 按 ID 读取题位。
func (s *Store) GetActivityItem(id string) (ActivityItem, error) {
	return getActivityItemWith(s.db, id)
}

// ListActivityItems 按题位顺序列出活动的全部题目。
func (s *Store) ListActivityItems(activityID string) ([]ActivityItem, error) {
	return queryListWith(s.db, `SELECT `+activityItemCols+` FROM activity_items WHERE activity_id = ? ORDER BY seq ASC, id ASC`,
		[]any{activityID}, scanActivityItem)
}

// UpdateActivityItemDraft 使用独立草稿版本更新草稿，绝不修改冻结快照。
func (s *Store) UpdateActivityItemDraft(itemID, draftText string, expectedDraftRev int) error {
	item, err := s.GetActivityItem(itemID)
	if err != nil {
		return err
	}
	if item.DraftRevision != expectedDraftRev {
		return fmt.Errorf("草稿版本冲突: got=%d want=%d", item.DraftRevision, expectedDraftRev)
	}
	res, err := s.db.Exec(`UPDATE activity_items SET draft_text=?, draft_revision=draft_revision+1, updated_at=?
		WHERE id=? AND draft_revision=?`,
		draftText, formatTime(nowUTC()), itemID, expectedDraftRev)
	if err != nil {
		return err
	}
	if err := requireRow(res, "活动题目", itemID); err != nil {
		return err
	}
	return nil
}

// UpdateActivityItemFlags 更新没把握标记、追问备注、题位状态与揭晓状态，绝不修改冻结快照。
func (s *Store) UpdateActivityItemFlags(itemID string, flaggedUnsure bool, followupNote string, itemStatus ItemStatus, revealState RevealState) error {
	item, err := s.GetActivityItem(itemID)
	if err != nil {
		return err
	}
	if itemStatus == "" {
		itemStatus = item.ItemStatus
	}
	if revealState == "" {
		revealState = item.RevealState
	}
	if !ValidItemStatus(itemStatus) {
		return fmt.Errorf("非法题位状态: %q", itemStatus)
	}
	if !ValidRevealState(revealState) {
		return fmt.Errorf("非法揭晓状态: %q", revealState)
	}
	res, err := s.db.Exec(`UPDATE activity_items SET flagged_unsure=?, followup_note=?, item_status=?, reveal_state=?, updated_at=? WHERE id=?`,
		boolToInt(flaggedUnsure), followupNote, string(itemStatus), string(revealState), formatTime(nowUTC()), itemID)
	if err != nil {
		return err
	}
	return requireRow(res, "活动题目", itemID)
}

// VoidActivityItemTx 在事务内撤销题位计分并重算活动分母与得分。
func (s *Store) VoidActivityItemTx(activityID, itemID, voidReason string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	item, err := getActivityItemWith(tx, itemID)
	if err != nil {
		return err
	}
	if item.ActivityID != activityID {
		return fmt.Errorf("题目 %q 不属于活动 %q", itemID, activityID)
	}
	now := formatTime(nowUTC())
	if _, err := tx.Exec(`UPDATE activity_items SET item_status=?, void_reason=?, earned_score=0, updated_at=? WHERE id=?`,
		string(ItemVoided), voidReason, now, itemID); err != nil {
		return err
	}
	if _, err := recomputeActivityTx(tx, activityID); err != nil {
		return err
	}
	return tx.Commit()
}

const attemptCols = `id, activity_id, item_id, round_no, kind, op_key, payload_hash, raw_answer, effective_answer, revision_ops_json, grading_status, active_grading_version, verdict_json, earned_score, max_score, is_guess_unverified, help_displayed_level, created_at, updated_at`

func scanAttempt(sc rowScanner) (Attempt, error) {
	var attempt Attempt
	var kind, gradingStatus, created, updated string
	var guess int
	err := sc.Scan(&attempt.ID, &attempt.ActivityID, &attempt.ItemID, &attempt.RoundNo, &kind,
		&attempt.OpKey, &attempt.PayloadHash, &attempt.RawAnswer, &attempt.EffectiveAnswer,
		&attempt.RevisionOpsJSON, &gradingStatus, &attempt.ActiveGradingVersion, &attempt.VerdictJSON,
		&attempt.EarnedScore, &attempt.MaxScore, &guess, &attempt.HelpDisplayedLevel, &created, &updated)
	if err != nil {
		return attempt, err
	}
	attempt.Kind = AttemptKind(kind)
	attempt.GradingStatus = GradingStatus(gradingStatus)
	attempt.IsGuessUnverified = guess != 0
	attempt.CreatedAt, attempt.UpdatedAt = parseTime(created), parseTime(updated)
	return attempt, nil
}

func getAttemptWith(qr queryRower, id string) (Attempt, error) {
	attempt, err := scanAttempt(qr.QueryRow(`SELECT `+attemptCols+` FROM attempts WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return attempt, notFound("作答", id)
	}
	return attempt, err
}

func getAttemptByOpKeyWith(qr queryRower, activityID, itemID, opKey string) (Attempt, error) {
	attempt, err := scanAttempt(qr.QueryRow(`SELECT `+attemptCols+` FROM attempts WHERE activity_id = ? AND item_id = ? AND op_key = ?`,
		activityID, itemID, opKey))
	if err == sql.ErrNoRows {
		return attempt, sql.ErrNoRows
	}
	return attempt, err
}

func validateAttempt(attempt Attempt) error {
	if !ValidAttemptKind(attempt.Kind) {
		return fmt.Errorf("非法作答轮次类型: %q", attempt.Kind)
	}
	if !ValidGradingStatus(attempt.GradingStatus) {
		return fmt.Errorf("非法评分状态: %q", attempt.GradingStatus)
	}
	return nil
}

// CreateOrGetAttemptIdempotent 按 (activity_id, item_id, op_key) 幂等创建作答；
// 同键同 hash 返回已有记录与 replayed=true，同键不同 hash 返回 ErrOpKeyPayloadConflict。
func (s *Store) CreateOrGetAttemptIdempotent(attempt Attempt) (Attempt, bool, error) {
	if attempt.ID == "" {
		attempt.ID = newID()
	}
	if attempt.RoundNo <= 0 {
		attempt.RoundNo = 1
	}
	if attempt.Kind == "" {
		attempt.Kind = AttemptInitial
	}
	if attempt.GradingStatus == "" {
		attempt.GradingStatus = GradingFrozenPending
	}
	if attempt.ActiveGradingVersion <= 0 {
		attempt.ActiveGradingVersion = 1
	}
	if attempt.RevisionOpsJSON == "" {
		attempt.RevisionOpsJSON = "[]"
	}
	if attempt.VerdictJSON == "" {
		attempt.VerdictJSON = "{}"
	}
	if attempt.MaxScore <= 0 {
		var itemMax sql.NullFloat64
		if err := s.db.QueryRow(`SELECT max_score FROM activity_items WHERE id = ?`, attempt.ItemID).Scan(&itemMax); err == nil && itemMax.Valid && itemMax.Float64 > 0 {
			attempt.MaxScore = itemMax.Float64
		} else {
			attempt.MaxScore = 1
		}
	}
	if err := validateAttempt(attempt); err != nil {
		return attempt, false, err
	}

	if attempt.OpKey != "" {
		existing, err := getAttemptByOpKeyWith(s.db, attempt.ActivityID, attempt.ItemID, attempt.OpKey)
		if err == nil {
			if existing.PayloadHash != attempt.PayloadHash {
				return existing, false, ErrOpKeyPayloadConflict
			}
			return existing, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return attempt, false, err
		}
	}

	now := nowUTC()
	attempt.CreatedAt = normalizedTime(attempt.CreatedAt)
	if attempt.CreatedAt.IsZero() {
		attempt.CreatedAt = now
	}
	attempt.UpdatedAt = now
	_, err := s.db.Exec(`INSERT INTO attempts (`+attemptCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		attempt.ID, attempt.ActivityID, attempt.ItemID, attempt.RoundNo, string(attempt.Kind),
		attempt.OpKey, attempt.PayloadHash, attempt.RawAnswer, attempt.EffectiveAnswer,
		attempt.RevisionOpsJSON, string(attempt.GradingStatus), attempt.ActiveGradingVersion,
		attempt.VerdictJSON, attempt.EarnedScore, attempt.MaxScore, boolToInt(attempt.IsGuessUnverified),
		attempt.HelpDisplayedLevel, formatTime(attempt.CreatedAt), formatTime(attempt.UpdatedAt))
	if err != nil && attempt.OpKey != "" {
		if existing, lookupErr := getAttemptByOpKeyWith(s.db, attempt.ActivityID, attempt.ItemID, attempt.OpKey); lookupErr == nil {
			if existing.PayloadHash != attempt.PayloadHash {
				return existing, false, ErrOpKeyPayloadConflict
			}
			return existing, true, nil
		}
	}
	return attempt, false, err
}

// GetAttempt 按 ID 读取作答。
func (s *Store) GetAttempt(id string) (Attempt, error) {
	return getAttemptWith(s.db, id)
}

// ListAttemptsByItem 按轮次列出题目的全部作答历史。
func (s *Store) ListAttemptsByItem(itemID string) ([]Attempt, error) {
	return queryListWith(s.db, `SELECT `+attemptCols+` FROM attempts WHERE item_id = ? ORDER BY round_no ASC, created_at ASC, id ASC`,
		[]any{itemID}, scanAttempt)
}

// ListAttemptsByActivity 列出活动的全部作答历史。
func (s *Store) ListAttemptsByActivity(activityID string) ([]Attempt, error) {
	return queryListWith(s.db, `SELECT `+attemptCols+` FROM attempts WHERE activity_id = ? ORDER BY item_id ASC, round_no ASC, created_at ASC, id ASC`,
		[]any{activityID}, scanAttempt)
}

// MarkActivitySubmittedIdempotent 冻结整卷题面并进入 submitted；
// 同键同 hash 重放返回 replayed=true，同键不同内容或重复交卷返回 ErrOpKeyPayloadConflict。
func (s *Store) MarkActivitySubmittedIdempotent(activityID, opKey, payloadHash string) (Activity, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Activity{}, false, err
	}
	defer tx.Rollback()
	activity, err := getActivityWith(tx, activityID)
	if err != nil {
		return activity, false, err
	}

	terminal := activity.Lifecycle == LifecycleSubmitted || activity.Lifecycle == LifecycleGraded || activity.Lifecycle == LifecycleClosed
	if terminal || activity.SubmitOpKey != "" || activity.SubmitPayloadHash != "" {
		sameKey := activity.SubmitOpKey == opKey
		sameHash := activity.SubmitPayloadHash == payloadHash
		if sameKey && sameHash && (opKey != "" || payloadHash != "") {
			return activity, true, nil
		}
		if sameKey && sameHash && activity.SubmitOpKey == "" && activity.SubmitPayloadHash == "" && opKey == "" && payloadHash == "" {
			return activity, true, nil
		}
		return activity, false, ErrOpKeyPayloadConflict
	}

	now := formatTime(nowUTC())
	if _, err := tx.Exec(`UPDATE activity_items SET frozen = 1, updated_at = ? WHERE activity_id = ? AND frozen = 0`, now, activityID); err != nil {
		return activity, false, err
	}
	if _, err := tx.Exec(`UPDATE activities SET lifecycle=?, submit_op_key=?, submit_payload_hash=?,
		submitted_at=?, revision=revision+1, updated_at=? WHERE id=?`,
		string(LifecycleSubmitted), opKey, payloadHash, now, now, activityID); err != nil {
		return activity, false, err
	}
	updated, err := getActivityWith(tx, activityID)
	if err != nil {
		return updated, false, err
	}
	if err := tx.Commit(); err != nil {
		return updated, false, err
	}
	return updated, false, nil
}

const helpEventCols = `id, session_id, activity_id, item_id, target_id, stage, help_kind, relevant_to_item, content_preview, taints_independence, created_at`

func scanHelpEvent(sc rowScanner) (HelpEvent, error) {
	var event HelpEvent
	var stage, created string
	var relevant, taints int
	err := sc.Scan(&event.ID, &event.SessionID, &event.ActivityID, &event.ItemID, &event.TargetID,
		&stage, &event.HelpKind, &relevant, &event.ContentPreview, &taints, &created)
	if err != nil {
		return event, err
	}
	event.Stage = HelpStage(stage)
	event.RelevantToItem, event.TaintsIndependence = relevant != 0, taints != 0
	event.CreatedAt = parseTime(created)
	return event, nil
}

// RecordHelpEvent 记录求助事件链中的一个事实节点。
func (s *Store) RecordHelpEvent(event HelpEvent) (HelpEvent, error) {
	if event.ID == "" {
		event.ID = newID()
	}
	if event.Stage == "" {
		event.Stage = HelpRequested
	}
	if !ValidHelpStage(event.Stage) {
		return event, fmt.Errorf("非法求助阶段: %q", event.Stage)
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = nowUTC()
	} else {
		event.CreatedAt = event.CreatedAt.UTC()
	}
	_, err := s.db.Exec(`INSERT INTO help_events (`+helpEventCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		event.ID, event.SessionID, event.ActivityID, event.ItemID, event.TargetID, string(event.Stage),
		event.HelpKind, boolToInt(event.RelevantToItem), event.ContentPreview,
		boolToInt(event.TaintsIndependence), formatTime(event.CreatedAt))
	return event, err
}

// ListHelpEvents 按过滤条件列出求助事件。
func (s *Store) ListHelpEvents(filter HelpEventFilter) ([]HelpEvent, error) {
	var where []string
	var args []any
	if filter.SessionID != "" {
		where, args = append(where, "session_id = ?"), append(args, filter.SessionID)
	}
	if filter.ActivityID != "" {
		where, args = append(where, "activity_id = ?"), append(args, filter.ActivityID)
	}
	if filter.ItemID != "" {
		where, args = append(where, "item_id = ?"), append(args, filter.ItemID)
	}
	if filter.TargetID != "" {
		where, args = append(where, "target_id = ?"), append(args, filter.TargetID)
	}
	if filter.Stage != "" {
		where, args = append(where, "stage = ?"), append(args, string(filter.Stage))
	}
	if filter.HelpKind != "" {
		where, args = append(where, "help_kind = ?"), append(args, filter.HelpKind)
	}
	query, args := joinWhere(`SELECT `+helpEventCols+` FROM help_events`, where, args)
	query += ` ORDER BY created_at ASC, id ASC`
	return queryListWith(s.db, query, args, scanHelpEvent)
}

func countTaintingHelpWith(qr queryRower, activityID, itemID string) (int, error) {
	var count int
	err := qr.QueryRow(`SELECT COUNT(1) FROM help_events
		WHERE activity_id = ? AND item_id = ? AND stage = ? AND relevant_to_item = 1 AND taints_independence = 1`,
		activityID, itemID, string(HelpDisplayed)).Scan(&count)
	return count, err
}

// HasTaintingHelp 仅统计已实际展示、与当前题相关且会影响独立性的求助事实。
func (s *Store) HasTaintingHelp(activityID, itemID string) (bool, int, error) {
	count, err := countTaintingHelpWith(s.db, activityID, itemID)
	if err != nil {
		return false, 0, err
	}
	return count > 0, count, nil
}

const errorHypothesisCols = `id, target_id, kp_id, source_attempt_id, activity_id, item_id, description, student_quote, status, student_correction, confirmed_by, created_at, updated_at`

func scanErrorHypothesis(sc rowScanner) (ErrorHypothesis, error) {
	var hypothesis ErrorHypothesis
	var status, created, updated string
	err := sc.Scan(&hypothesis.ID, &hypothesis.TargetID, &hypothesis.KPID, &hypothesis.SourceAttemptID,
		&hypothesis.ActivityID, &hypothesis.ItemID, &hypothesis.Description, &hypothesis.StudentQuote,
		&status, &hypothesis.StudentCorrection, &hypothesis.ConfirmedBy, &created, &updated)
	if err != nil {
		return hypothesis, err
	}
	hypothesis.Status = HypothesisStatus(status)
	hypothesis.CreatedAt, hypothesis.UpdatedAt = parseTime(created), parseTime(updated)
	return hypothesis, nil
}

func getErrorHypothesisWith(qr queryRower, id string) (ErrorHypothesis, error) {
	hypothesis, err := scanErrorHypothesis(qr.QueryRow(`SELECT `+errorHypothesisCols+` FROM error_hypotheses WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return hypothesis, notFound("错因假设", id)
	}
	return hypothesis, err
}

func saveErrorHypothesisWith(qe sqlQueryExecer, hypothesis ErrorHypothesis) (ErrorHypothesis, error) {
	if hypothesis.ID == "" {
		hypothesis.ID = newID()
	}
	if hypothesis.Status == "" {
		hypothesis.Status = HypothesisProposed
	}
	if !ValidHypothesisStatus(hypothesis.Status) {
		return hypothesis, fmt.Errorf("非法错因假设状态: %q", hypothesis.Status)
	}
	var created string
	err := qe.QueryRow(`SELECT created_at FROM error_hypotheses WHERE id = ?`, hypothesis.ID).Scan(&created)
	now := nowUTC()
	if err == sql.ErrNoRows {
		hypothesis.CreatedAt, hypothesis.UpdatedAt = now, now
		_, err = qe.Exec(`INSERT INTO error_hypotheses (`+errorHypothesisCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			hypothesis.ID, hypothesis.TargetID, hypothesis.KPID, hypothesis.SourceAttemptID,
			hypothesis.ActivityID, hypothesis.ItemID, hypothesis.Description, hypothesis.StudentQuote,
			string(hypothesis.Status), hypothesis.StudentCorrection, hypothesis.ConfirmedBy,
			formatTime(hypothesis.CreatedAt), formatTime(hypothesis.UpdatedAt))
		return hypothesis, err
	}
	if err != nil {
		return hypothesis, err
	}
	hypothesis.CreatedAt = parseTime(created)
	hypothesis.UpdatedAt = now
	_, err = qe.Exec(`UPDATE error_hypotheses SET target_id=?, kp_id=?, source_attempt_id=?, activity_id=?,
		item_id=?, description=?, student_quote=?, status=?, student_correction=?, confirmed_by=?, updated_at=?
		WHERE id=?`,
		hypothesis.TargetID, hypothesis.KPID, hypothesis.SourceAttemptID, hypothesis.ActivityID,
		hypothesis.ItemID, hypothesis.Description, hypothesis.StudentQuote, string(hypothesis.Status),
		hypothesis.StudentCorrection, hypothesis.ConfirmedBy, formatTime(hypothesis.UpdatedAt), hypothesis.ID)
	return hypothesis, err
}

// SaveErrorHypothesis 新增或更新错因假设。
func (s *Store) SaveErrorHypothesis(hypothesis ErrorHypothesis) (ErrorHypothesis, error) {
	return saveErrorHypothesisWith(s.db, hypothesis)
}

// GetErrorHypothesis 按 ID 读取错因假设。
func (s *Store) GetErrorHypothesis(id string) (ErrorHypothesis, error) {
	return getErrorHypothesisWith(s.db, id)
}

// ListErrorHypotheses 按过滤条件列出错因假设。
func (s *Store) ListErrorHypotheses(filter HypothesisFilter) ([]ErrorHypothesis, error) {
	var where []string
	var args []any
	if filter.TargetID != "" {
		where, args = append(where, "target_id = ?"), append(args, filter.TargetID)
	}
	if filter.KPID != "" {
		where, args = append(where, "kp_id = ?"), append(args, filter.KPID)
	}
	if filter.SourceAttemptID != "" {
		where, args = append(where, "source_attempt_id = ?"), append(args, filter.SourceAttemptID)
	}
	if filter.ActivityID != "" {
		where, args = append(where, "activity_id = ?"), append(args, filter.ActivityID)
	}
	if filter.ItemID != "" {
		where, args = append(where, "item_id = ?"), append(args, filter.ItemID)
	}
	if filter.Status != "" {
		where, args = append(where, "status = ?"), append(args, string(filter.Status))
	}
	query, args := joinWhere(`SELECT `+errorHypothesisCols+` FROM error_hypotheses`, where, args)
	query += ` ORDER BY created_at ASC, id ASC`
	return queryListWith(s.db, query, args, scanErrorHypothesis)
}

// UpdateErrorHypothesisStatus 更新错因假设状态及学生纠正、确认来源。
func (s *Store) UpdateErrorHypothesisStatus(id string, status HypothesisStatus, studentCorrection, confirmedBy string) error {
	if !ValidHypothesisStatus(status) {
		return fmt.Errorf("非法错因假设状态: %q", status)
	}
	res, err := s.db.Exec(`UPDATE error_hypotheses SET status=?, student_correction=?, confirmed_by=?, updated_at=? WHERE id=?`,
		string(status), studentCorrection, confirmedBy, formatTime(nowUTC()), id)
	if err != nil {
		return err
	}
	return requireRow(res, "错因假设", id)
}

const targetEvidenceCols = `id, target_id, target_semantic_version, kp_id, activity_id, item_id, attempt_id, grading_version, task_type, help_displayed, help_level, independence, passed, score_ratio, quote_snippet, superseded_by_id, observed_at, created_at`

func scanTargetEvidence(sc rowScanner) (TargetEvidence, error) {
	var evidence TargetEvidence
	var taskType, independence, observed, created string
	var helpDisplayed, passed int
	err := sc.Scan(&evidence.ID, &evidence.TargetID, &evidence.TargetSemanticVersion, &evidence.KPID,
		&evidence.ActivityID, &evidence.ItemID, &evidence.AttemptID, &evidence.GradingVersion,
		&taskType, &helpDisplayed, &evidence.HelpLevel, &independence, &passed, &evidence.ScoreRatio,
		&evidence.QuoteSnippet, &evidence.SupersededByID, &observed, &created)
	if err != nil {
		return evidence, err
	}
	evidence.TaskType = TaskType(taskType)
	evidence.Independence = IndependenceKind(independence)
	evidence.HelpDisplayed, evidence.Passed = helpDisplayed != 0, passed != 0
	evidence.ObservedAt, evidence.CreatedAt = parseTime(observed), parseTime(created)
	return evidence, nil
}

func listTargetEvidenceWith(q sqlQuerier, query string, args []any) ([]TargetEvidence, error) {
	return queryListWith(q, query, args, scanTargetEvidence)
}

// ListTargetEvidence 按过滤条件列出逐目标能力证据；默认保留已替代历史。
func (s *Store) ListTargetEvidence(filter EvidenceFilter) ([]TargetEvidence, error) {
	var where []string
	var args []any
	if filter.TargetID != "" {
		where, args = append(where, "target_id = ?"), append(args, filter.TargetID)
	}
	if filter.TargetSemanticVersion > 0 {
		where, args = append(where, "target_semantic_version = ?"), append(args, filter.TargetSemanticVersion)
	}
	if filter.KPID != "" {
		where, args = append(where, "kp_id = ?"), append(args, filter.KPID)
	}
	if filter.ActivityID != "" {
		where, args = append(where, "activity_id = ?"), append(args, filter.ActivityID)
	}
	if filter.ItemID != "" {
		where, args = append(where, "item_id = ?"), append(args, filter.ItemID)
	}
	if filter.AttemptID != "" {
		where, args = append(where, "attempt_id = ?"), append(args, filter.AttemptID)
	}
	if filter.GradingVersion > 0 {
		where, args = append(where, "grading_version = ?"), append(args, filter.GradingVersion)
	}
	if filter.TaskType != "" {
		where, args = append(where, "task_type = ?"), append(args, string(filter.TaskType))
	}
	if filter.Independence != "" {
		where, args = append(where, "independence = ?"), append(args, string(filter.Independence))
	}
	if filter.Passed != nil {
		where, args = append(where, "passed = ?"), append(args, boolToInt(*filter.Passed))
	}
	if filter.OnlyCurrent {
		where = append(where, "superseded_by_id = ''")
	}
	query, args := joinWhere(`SELECT `+targetEvidenceCols+` FROM target_evidence`, where, args)
	query += ` ORDER BY observed_at ASC, created_at ASC, id ASC`
	return listTargetEvidenceWith(s.db, query, args)
}

func listEvidenceByAttemptWith(q sqlQuerier, attemptID string) ([]TargetEvidence, error) {
	return listTargetEvidenceWith(q, `SELECT `+targetEvidenceCols+` FROM target_evidence WHERE attempt_id = ?
		ORDER BY grading_version DESC, created_at DESC, id DESC`, []any{attemptID})
}

const groundingRecordCols = `id, session_id, activity_id, item_id, query, verification_level, conclusion, evidence_json, created_at`

func scanGroundingRecord(sc rowScanner) (GroundingRecord, error) {
	var record GroundingRecord
	var level, created string
	err := sc.Scan(&record.ID, &record.SessionID, &record.ActivityID, &record.ItemID, &record.Query,
		&level, &record.Conclusion, &record.EvidenceJSON, &created)
	if err != nil {
		return record, err
	}
	record.VerificationLevel = VerificationLevel(level)
	record.CreatedAt = parseTime(created)
	return record, nil
}

// SaveGroundingRecord 新增或更新联网核实记录。
func (s *Store) SaveGroundingRecord(record GroundingRecord) (GroundingRecord, error) {
	if record.ID == "" {
		record.ID = newID()
	}
	if record.VerificationLevel == "" {
		record.VerificationLevel = VerifyInsufficientOrConflict
	}
	if !ValidVerificationLevel(record.VerificationLevel) {
		return record, fmt.Errorf("非法核实等级: %q", record.VerificationLevel)
	}
	if record.EvidenceJSON == "" {
		record.EvidenceJSON = "{}"
	}
	var created string
	err := s.db.QueryRow(`SELECT created_at FROM grounding_records WHERE id = ?`, record.ID).Scan(&created)
	now := nowUTC()
	if err == sql.ErrNoRows {
		record.CreatedAt = normalizedTime(record.CreatedAt)
		if record.CreatedAt.IsZero() {
			record.CreatedAt = now
		}
		_, err = s.db.Exec(`INSERT INTO grounding_records (`+groundingRecordCols+`) VALUES (?,?,?,?,?,?,?,?,?)`,
			record.ID, record.SessionID, record.ActivityID, record.ItemID, record.Query,
			string(record.VerificationLevel), record.Conclusion, record.EvidenceJSON, formatTime(record.CreatedAt))
		return record, err
	}
	if err != nil {
		return record, err
	}
	record.CreatedAt = parseTime(created)
	_, err = s.db.Exec(`UPDATE grounding_records SET session_id=?, activity_id=?, item_id=?, query=?,
		verification_level=?, conclusion=?, evidence_json=? WHERE id=?`,
		record.SessionID, record.ActivityID, record.ItemID, record.Query, string(record.VerificationLevel),
		record.Conclusion, record.EvidenceJSON, record.ID)
	return record, err
}

// ListGroundingRecords 按过滤条件列出联网核实记录。
func (s *Store) ListGroundingRecords(filter GroundingFilter) ([]GroundingRecord, error) {
	var where []string
	var args []any
	if filter.SessionID != "" {
		where, args = append(where, "session_id = ?"), append(args, filter.SessionID)
	}
	if filter.ActivityID != "" {
		where, args = append(where, "activity_id = ?"), append(args, filter.ActivityID)
	}
	if filter.ItemID != "" {
		where, args = append(where, "item_id = ?"), append(args, filter.ItemID)
	}
	if filter.Query != "" {
		where, args = append(where, "query = ?"), append(args, filter.Query)
	}
	if filter.VerificationLevel != "" {
		where, args = append(where, "verification_level = ?"), append(args, string(filter.VerificationLevel))
	}
	query, args := joinWhere(`SELECT `+groundingRecordCols+` FROM grounding_records`, where, args)
	query += ` ORDER BY created_at ASC, id ASC`
	return queryListWith(s.db, query, args, scanGroundingRecord)
}

const gradeAppealCols = `id, activity_id, item_id, attempt_id, disputed_seqs_json, student_reason, status, reviewer_rationale, prior_verdict_json, new_verdict_json, prior_score, new_score, created_at, updated_at, resolved_at`

func scanGradeAppeal(sc rowScanner) (GradeAppeal, error) {
	var appeal GradeAppeal
	var disputedJSON, status, created, updated, resolved string
	err := sc.Scan(&appeal.ID, &appeal.ActivityID, &appeal.ItemID, &appeal.AttemptID, &disputedJSON,
		&appeal.StudentReason, &status, &appeal.ReviewerRationale, &appeal.PriorVerdictJSON,
		&appeal.NewVerdictJSON, &appeal.PriorScore, &appeal.NewScore, &created, &updated, &resolved)
	if err != nil {
		return appeal, err
	}
	appeal.DisputedSeqsJSON = disputedJSON
	appeal.DisputedSeqs, err = decodeIntSlice(disputedJSON)
	if err != nil {
		return appeal, fmt.Errorf("解析争议评分项失败: %w", err)
	}
	appeal.Status = AppealStatus(status)
	appeal.CreatedAt, appeal.UpdatedAt = parseTime(created), parseTime(updated)
	appeal.ResolvedAt = parseTime(resolved)
	return appeal, nil
}

func getGradeAppealWith(qr queryRower, id string) (GradeAppeal, error) {
	appeal, err := scanGradeAppeal(qr.QueryRow(`SELECT `+gradeAppealCols+` FROM grade_appeals WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return appeal, notFound("评分申诉", id)
	}
	return appeal, err
}

// CreateGradeAppeal 创建评分申诉，默认处于 pending 状态。
func (s *Store) CreateGradeAppeal(appeal GradeAppeal) (GradeAppeal, error) {
	if appeal.ID == "" {
		appeal.ID = newID()
	}
	if appeal.Status == "" {
		appeal.Status = AppealPending
	}
	if !ValidAppealStatus(appeal.Status) {
		return appeal, fmt.Errorf("非法申诉状态: %q", appeal.Status)
	}
	disputedJSON, disputed, err := encodeIntSlice(appeal.DisputedSeqsJSON, appeal.DisputedSeqs)
	if err != nil {
		return appeal, err
	}
	appeal.DisputedSeqsJSON, appeal.DisputedSeqs = disputedJSON, disputed
	if appeal.PriorVerdictJSON == "" {
		appeal.PriorVerdictJSON = "{}"
	}
	if appeal.NewVerdictJSON == "" {
		appeal.NewVerdictJSON = "{}"
	}
	now := nowUTC()
	appeal.CreatedAt = normalizedTime(appeal.CreatedAt)
	if appeal.CreatedAt.IsZero() {
		appeal.CreatedAt = now
	}
	appeal.UpdatedAt = now
	appeal.ResolvedAt = normalizedTime(appeal.ResolvedAt)
	_, err = s.db.Exec(`INSERT INTO grade_appeals (`+gradeAppealCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		appeal.ID, appeal.ActivityID, appeal.ItemID, appeal.AttemptID, disputedJSON, appeal.StudentReason,
		string(appeal.Status), appeal.ReviewerRationale, appeal.PriorVerdictJSON, appeal.NewVerdictJSON,
		appeal.PriorScore, appeal.NewScore, formatTime(appeal.CreatedAt), formatTime(appeal.UpdatedAt),
		formatTime(appeal.ResolvedAt))
	return appeal, err
}

// GetGradeAppeal 按 ID 读取评分申诉。
func (s *Store) GetGradeAppeal(id string) (GradeAppeal, error) {
	return getGradeAppealWith(s.db, id)
}

// ListGradeAppeals 按过滤条件列出评分申诉。
func (s *Store) ListGradeAppeals(filter AppealFilter) ([]GradeAppeal, error) {
	var where []string
	var args []any
	if filter.ActivityID != "" {
		where, args = append(where, "activity_id = ?"), append(args, filter.ActivityID)
	}
	if filter.ItemID != "" {
		where, args = append(where, "item_id = ?"), append(args, filter.ItemID)
	}
	if filter.AttemptID != "" {
		where, args = append(where, "attempt_id = ?"), append(args, filter.AttemptID)
	}
	if filter.Status != "" {
		where, args = append(where, "status = ?"), append(args, string(filter.Status))
	}
	query, args := joinWhere(`SELECT `+gradeAppealCols+` FROM grade_appeals`, where, args)
	query += ` ORDER BY created_at ASC, id ASC`
	return queryListWith(s.db, query, args, scanGradeAppeal)
}

func getWeaknessWith(qr queryRower, id string) (Weakness, error) {
	weakness, err := scanWeakness(qr.QueryRow(`SELECT `+weaknessCols+` FROM weaknesses WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return weakness, notFound("盲区", id)
	}
	return weakness, err
}

func insertTargetEvidenceWith(qe sqlQueryExecer, evidence TargetEvidence) error {
	if evidence.ID == "" {
		evidence.ID = newID()
	}
	_, err := qe.Exec(`INSERT INTO target_evidence (`+targetEvidenceCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		evidence.ID, evidence.TargetID, evidence.TargetSemanticVersion, evidence.KPID,
		evidence.ActivityID, evidence.ItemID, evidence.AttemptID, evidence.GradingVersion,
		string(evidence.TaskType), boolToInt(evidence.HelpDisplayed), evidence.HelpLevel,
		string(evidence.Independence), boolToInt(evidence.Passed), evidence.ScoreRatio,
		evidence.QuoteSnippet, evidence.SupersededByID, formatTime(evidence.ObservedAt),
		formatTime(evidence.CreatedAt))
	return err
}

func upsertWeaknessWith(qe sqlQueryExecer, weakness Weakness) (Weakness, error) {
	if weakness.ID == "" {
		weakness.ID = newID()
	}
	if weakness.Status == "" {
		weakness.Status = WeaknessActive
	}
	if weakness.TargetSemanticVersion <= 0 {
		weakness.TargetSemanticVersion = 1
	}
	var created string
	err := qe.QueryRow(`SELECT created_at FROM weaknesses WHERE id = ?`, weakness.ID).Scan(&created)
	now := nowUTC()
	if err == sql.ErrNoRows {
		weakness.CreatedAt, weakness.UpdatedAt = now, now
		_, err = qe.Exec(`INSERT INTO weaknesses (`+weaknessCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			weakness.ID, weakness.KPID, weakness.SessionID, weakness.SourceID, weakness.Subject,
			weakness.Title, weakness.Reason, weakness.HintLevelUsed, boolToInt(weakness.GaveUp),
			string(weakness.Status), weakness.ResolvedSessionID, weakness.Notes,
			formatTime(weakness.CreatedAt), formatTime(weakness.UpdatedAt), "",
			weakness.TargetID, weakness.TargetSemanticVersion, weakness.HypothesisID,
			weakness.SourceAttemptID, weakness.NextVerifyGoal, weakness.RetestBindingToken,
			boolToInt(weakness.PersonalArchived))
		return weakness, err
	}
	if err != nil {
		return weakness, err
	}
	weakness.CreatedAt = parseTime(created)
	weakness.UpdatedAt = now
	_, err = qe.Exec(`UPDATE weaknesses SET
		kp_id = CASE WHEN ? <> '' THEN ? ELSE kp_id END,
		session_id = CASE WHEN ? <> '' THEN ? ELSE session_id END,
		source_id = CASE WHEN ? <> '' THEN ? ELSE source_id END,
		subject = CASE WHEN ? <> '' THEN ? ELSE subject END,
		title = CASE WHEN ? <> '' THEN ? ELSE title END,
		reason = CASE WHEN ? <> '' THEN ? ELSE reason END,
		hint_level_used = MAX(hint_level_used, ?),
		gave_up = MAX(gave_up, ?),
		notes = CASE WHEN ? <> '' THEN ? ELSE notes END,
		target_id = CASE WHEN ? <> '' THEN ? ELSE target_id END,
		target_semantic_version = CASE WHEN ? > 0 THEN ? ELSE target_semantic_version END,
		hypothesis_id = CASE WHEN ? <> '' THEN ? ELSE hypothesis_id END,
		source_attempt_id = CASE WHEN ? <> '' THEN ? ELSE source_attempt_id END,
		next_verify_goal = CASE WHEN ? <> '' THEN ? ELSE next_verify_goal END,
		retest_binding_token = CASE WHEN ? <> '' THEN ? ELSE retest_binding_token END,
		updated_at = ?
		WHERE id = ?`,
		weakness.KPID, weakness.KPID, weakness.SessionID, weakness.SessionID,
		weakness.SourceID, weakness.SourceID, weakness.Subject, weakness.Subject,
		weakness.Title, weakness.Title, weakness.Reason, weakness.Reason,
		weakness.HintLevelUsed, boolToInt(weakness.GaveUp), weakness.Notes, weakness.Notes,
		weakness.TargetID, weakness.TargetID, weakness.TargetSemanticVersion, weakness.TargetSemanticVersion,
		weakness.HypothesisID, weakness.HypothesisID, weakness.SourceAttemptID, weakness.SourceAttemptID,
		weakness.NextVerifyGoal, weakness.NextVerifyGoal, weakness.RetestBindingToken, weakness.RetestBindingToken,
		formatTime(weakness.UpdatedAt), weakness.ID)
	if err != nil {
		return weakness, err
	}
	return getWeaknessWith(qe, weakness.ID)
}

func recomputeActivityTx(tx *sql.Tx, activityID string) (Activity, error) {
	var earned, total float64
	if err := tx.QueryRow(`SELECT
		COALESCE(SUM(CASE WHEN item_status <> ? THEN earned_score ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN item_status <> ? THEN max_score ELSE 0 END), 0)
		FROM activity_items WHERE activity_id = ?`,
		string(ItemVoided), string(ItemVoided), activityID).Scan(&earned, &total); err != nil {
		return Activity{}, err
	}

	helpSet := map[string]struct{}{}
	rows, err := tx.Query(`SELECT DISTINCT item_id FROM help_events
		WHERE activity_id = ? AND stage = ? AND relevant_to_item = 1 AND taints_independence = 1 AND item_id <> ''`,
		activityID, string(HelpDisplayed))
	if err != nil {
		return Activity{}, err
	}
	for rows.Next() {
		var itemID string
		if err := rows.Scan(&itemID); err != nil {
			rows.Close()
			return Activity{}, err
		}
		helpSet[itemID] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return Activity{}, err
	}
	rows.Close()

	rows, err = tx.Query(`SELECT DISTINCT item_id FROM attempts
		WHERE activity_id = ? AND help_displayed_level > 0 AND item_id <> ''`, activityID)
	if err != nil {
		return Activity{}, err
	}
	for rows.Next() {
		var itemID string
		if err := rows.Scan(&itemID); err != nil {
			rows.Close()
			return Activity{}, err
		}
		helpSet[itemID] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return Activity{}, err
	}
	rows.Close()

	helpIDs := make([]string, 0, len(helpSet))
	for itemID := range helpSet {
		helpIDs = append(helpIDs, itemID)
	}
	sort.Strings(helpIDs)
	helpIDsJSON, err := json.Marshal(helpIDs)
	if err != nil {
		return Activity{}, err
	}
	now := formatTime(nowUTC())
	res, err := tx.Exec(`UPDATE activities SET score_earned=?, score_total=?, help_affected_item_ids_json=?,
		revision=revision+1, updated_at=? WHERE id=?`,
		earned, total, string(helpIDsJSON), now, activityID)
	if err != nil {
		return Activity{}, err
	}
	if err := requireRow(res, "活动", activityID); err != nil {
		return Activity{}, err
	}
	return getActivityWith(tx, activityID)
}

func closeWeaknessConditionalTx(
	tx *sql.Tx,
	spec *ConditionalWeaknessCloseSpec,
	item ActivityItem,
	evidence *TargetEvidence,
	activity Activity,
	resolvedSessionID string,
) (bool, string, error) {
	if spec == nil {
		return false, "", nil
	}
	if strings.TrimSpace(spec.RetestBindingToken) == "" {
		return false, "", fmt.Errorf("%w: 缺少有效复测绑定 token", ErrWeaknessClosurePrecondition)
	}
	targetID := spec.TargetID
	semanticVersion := spec.TargetSemanticVersion
	if evidence != nil {
		if targetID == "" {
			targetID = evidence.TargetID
		}
		if semanticVersion <= 0 {
			semanticVersion = evidence.TargetSemanticVersion
		}
	}
	if targetID == "" {
		targetID = item.TargetID
	}
	if semanticVersion <= 0 {
		semanticVersion = item.TargetSemanticVersion
	}
	if targetID == "" || semanticVersion <= 0 {
		return false, "", fmt.Errorf("%w: 缺少目标或语义版本", ErrWeaknessClosurePrecondition)
	}
	itemMatches := item.TargetID != "" && item.TargetID == targetID && item.TargetSemanticVersion == semanticVersion
	covers := itemMatches || (spec.ItemCoversTarget && item.TargetID == "")
	if !covers {
		return false, "", fmt.Errorf("%w: 题目未覆盖待验证目标", ErrWeaknessClosurePrecondition)
	}
	resolvedSession := spec.ResolvedSessionID
	if resolvedSession == "" {
		resolvedSession = resolvedSessionID
	}
	if resolvedSession == "" {
		resolvedSession = activity.SessionID
	}
	now := formatTime(nowUTC())
	res, err := tx.Exec(`UPDATE weaknesses SET status=?, resolved_session_id=?, resolved_at=?, updated_at=?
		WHERE id=? AND status=? AND target_id=? AND target_semantic_version=?
		AND retest_binding_token <> '' AND retest_binding_token = ?`,
		string(WeaknessResolved), resolvedSession, now, now, spec.WeaknessID,
		string(WeaknessActive), targetID, semanticVersion, spec.RetestBindingToken)
	if err != nil {
		return false, "", err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, "", err
	}
	if affected == 0 {
		return false, "", fmt.Errorf("%w: 盲区 %q 未处于 active 或目标/版本/复测绑定不匹配",
			ErrWeaknessClosurePrecondition, spec.WeaknessID)
	}
	return true, spec.WeaknessID, nil
}

func evidenceIsIndependentPass(evidence *TargetEvidence, attempt Attempt, helpLevel, taintCount int) bool {
	if evidence == nil || !evidence.Passed || attempt.IsGuessUnverified || attempt.Kind != AttemptInitial {
		return false
	}
	if helpLevel > 0 || taintCount > 0 || evidence.HelpDisplayed || evidence.HelpLevel > 0 {
		return false
	}
	return evidence.Independence == IndepIndependent
}

func buildGradingEvidence(
	input GradingCommitInput,
	attempt Attempt,
	item ActivityItem,
	version int,
	helpLevel int,
	taintCount int,
	closeSpec *ConditionalWeaknessCloseSpec,
) (*TargetEvidence, error) {
	if input.GradingStatus != GradingGraded {
		return nil, nil
	}
	if input.Evidence == nil && item.TargetID == "" && (closeSpec == nil || closeSpec.TargetID == "") {
		return nil, nil
	}
	var evidence TargetEvidence
	if input.Evidence != nil {
		evidence = *input.Evidence
	}
	if evidence.ID == "" {
		evidence.ID = newID()
	}
	if evidence.TargetID == "" {
		evidence.TargetID = item.TargetID
	}
	if evidence.TargetID == "" && closeSpec != nil {
		evidence.TargetID = closeSpec.TargetID
	}
	if evidence.TargetSemanticVersion <= 0 {
		evidence.TargetSemanticVersion = item.TargetSemanticVersion
	}
	if evidence.TargetSemanticVersion <= 0 && closeSpec != nil {
		evidence.TargetSemanticVersion = closeSpec.TargetSemanticVersion
	}
	if evidence.TargetSemanticVersion <= 0 {
		evidence.TargetSemanticVersion = 1
	}
	if evidence.KPID == "" {
		evidence.KPID = item.KPID
	}
	evidence.ActivityID = attempt.ActivityID
	evidence.ItemID = attempt.ItemID
	evidence.AttemptID = attempt.ID
	if evidence.GradingVersion <= 0 {
		evidence.GradingVersion = version
	}
	if evidence.TaskType == "" {
		if input.TaskType != "" {
			evidence.TaskType = input.TaskType
		} else {
			evidence.TaskType = TaskApply
		}
	}
	if !ValidTaskType(evidence.TaskType) {
		return nil, fmt.Errorf("非法任务类型: %q", evidence.TaskType)
	}
	helpDisplayed := helpLevel > 0 || taintCount > 0
	if helpDisplayed {
		evidence.HelpDisplayed = true
	}
	if helpLevel > evidence.HelpLevel {
		evidence.HelpLevel = helpLevel
	}
	if evidence.Independence == "" {
		switch {
		case input.IsGuessUnverified || attempt.IsGuessUnverified:
			evidence.Independence = IndepGuessUnverified
		case helpDisplayed:
			evidence.Independence = IndepAssisted
		case attempt.Kind == AttemptRetry:
			evidence.Independence = IndepRetry
		default:
			evidence.Independence = IndepIndependent
		}
	}
	if helpDisplayed && evidence.Independence == IndepIndependent {
		evidence.Independence = IndepAssisted
	}
	if !ValidIndependenceKind(evidence.Independence) {
		return nil, fmt.Errorf("非法独立程度: %q", evidence.Independence)
	}
	evidence.Passed = evidence.Passed || input.Passed
	maxScore := item.MaxScore
	if maxScore <= 0 {
		maxScore = attempt.MaxScore
	}
	if evidence.ScoreRatio == 0 && maxScore > 0 {
		evidence.ScoreRatio = attempt.EarnedScore / maxScore
	}
	if evidence.QuoteSnippet == "" {
		if input.QuoteSnippet != "" {
			evidence.QuoteSnippet = input.QuoteSnippet
		} else {
			evidence.QuoteSnippet = attempt.EffectiveAnswer
		}
	}
	now := nowUTC()
	if !input.ObservedAt.IsZero() {
		evidence.ObservedAt = input.ObservedAt.UTC()
	} else if evidence.ObservedAt.IsZero() {
		evidence.ObservedAt = now
	} else {
		evidence.ObservedAt = evidence.ObservedAt.UTC()
	}
	evidence.CreatedAt = now
	return &evidence, nil
}

func recordGradingWeaknessTx(
	tx *sql.Tx,
	input GradingCommitInput,
	attempt Attempt,
	item ActivityItem,
	activity Activity,
	evidence *TargetEvidence,
	hypothesis *ErrorHypothesis,
	helpLevel int,
	closeSpec *ConditionalWeaknessCloseSpec,
) (*Weakness, error) {
	if input.Weakness == nil {
		return nil, nil
	}
	weakness := *input.Weakness
	if weakness.ID == "" {
		weakness.ID = newID()
	}
	var target LearningTarget
	if item.TargetID != "" {
		if loaded, err := getLearningTargetWith(tx, item.TargetID); err == nil {
			target = loaded
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	if weakness.KPID == "" {
		weakness.KPID = item.KPID
		if weakness.KPID == "" {
			weakness.KPID = target.KPID
		}
	}
	if weakness.SessionID == "" {
		weakness.SessionID = activity.SessionID
		if weakness.SessionID == "" {
			weakness.SessionID = input.ResolvedSessionID
		}
	}
	if weakness.SourceID == "" {
		weakness.SourceID = activity.SourceID
	}
	if weakness.Subject == "" {
		weakness.Subject = activity.Subject
		if weakness.Subject == "" {
			weakness.Subject = target.Subject
		}
	}
	if weakness.Title == "" {
		weakness.Title = target.Title
	}
	if weakness.Reason == "" {
		switch {
		case input.IsGuessUnverified:
			weakness.Reason = "guess_unverified"
		case attempt.Kind == AttemptRetry && input.Passed:
			weakness.Reason = "passed_on_retry"
		case helpLevel > 0:
			weakness.Reason = "used_help"
		default:
			weakness.Reason = "grading_not_passed"
		}
	}
	if weakness.HintLevelUsed < helpLevel {
		weakness.HintLevelUsed = helpLevel
	}
	if weakness.Status == "" {
		weakness.Status = WeaknessActive
	}
	if weakness.TargetID == "" {
		weakness.TargetID = item.TargetID
		if weakness.TargetID == "" && closeSpec != nil {
			weakness.TargetID = closeSpec.TargetID
		}
	}
	if weakness.TargetSemanticVersion <= 0 {
		weakness.TargetSemanticVersion = item.TargetSemanticVersion
		if weakness.TargetSemanticVersion <= 0 && closeSpec != nil {
			weakness.TargetSemanticVersion = closeSpec.TargetSemanticVersion
		}
		if weakness.TargetSemanticVersion <= 0 {
			weakness.TargetSemanticVersion = 1
		}
	}
	if weakness.HypothesisID == "" && hypothesis != nil {
		weakness.HypothesisID = hypothesis.ID
	}
	if weakness.SourceAttemptID == "" {
		weakness.SourceAttemptID = attempt.ID
	}
	if weakness.NextVerifyGoal == "" {
		weakness.NextVerifyGoal = target.ActionGoal
	}
	if weakness.RetestBindingToken == "" {
		weakness.RetestBindingToken = item.RetestBindingToken
		if weakness.RetestBindingToken == "" && closeSpec != nil {
			weakness.RetestBindingToken = closeSpec.RetestBindingToken
		}
	}
	if evidence != nil && evidence.TargetID != "" && weakness.TargetID == "" {
		weakness.TargetID = evidence.TargetID
	}
	saved, err := upsertWeaknessWith(tx, weakness)
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

// CommitAttemptGradingTx 在单个事务中完成评分版本、证据、题位、盲区与活动统计更新。
func (s *Store) CommitAttemptGradingTx(input GradingCommitInput) (GradingCommitResult, error) {
	var result GradingCommitResult
	if input.AttemptID == "" {
		return result, fmt.Errorf("评分提交缺少 attempt_id")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	attempt, err := getAttemptWith(tx, input.AttemptID)
	if err != nil {
		return result, err
	}
	item, err := getActivityItemWith(tx, attempt.ItemID)
	if err != nil {
		return result, err
	}
	activity, err := getActivityWith(tx, attempt.ActivityID)
	if err != nil {
		return result, err
	}

	status := input.GradingStatus
	if status == "" {
		status = attempt.GradingStatus
	}
	if !ValidGradingStatus(status) {
		return result, fmt.Errorf("非法评分状态: %q", status)
	}
	version := input.ActiveGradingVersion
	if version <= 0 {
		version = attempt.ActiveGradingVersion
	}
	if version <= 0 {
		version = 1
	}
	taintCount, err := countTaintingHelpWith(tx, attempt.ActivityID, attempt.ItemID)
	if err != nil {
		return result, err
	}
	helpLevel := input.HelpDisplayedLevel
	if attempt.HelpDisplayedLevel > helpLevel {
		helpLevel = attempt.HelpDisplayedLevel
	}
	guess := input.IsGuessUnverified || attempt.IsGuessUnverified
	verdictJSON := input.VerdictJSON
	if verdictJSON == "" {
		verdictJSON = attempt.VerdictJSON
	}
	if verdictJSON == "" {
		verdictJSON = "{}"
	}
	now := nowUTC()
	if _, err := tx.Exec(`UPDATE attempts SET grading_status=?, active_grading_version=?, verdict_json=?,
		earned_score=?, is_guess_unverified=?, help_displayed_level=?, updated_at=? WHERE id=?`,
		string(status), version, verdictJSON, input.EarnedScore, boolToInt(guess), helpLevel,
		formatTime(now), attempt.ID); err != nil {
		return result, err
	}
	attempt, err = getAttemptWith(tx, attempt.ID)
	if err != nil {
		return result, err
	}

	var hypothesis *ErrorHypothesis
	if input.Hypothesis != nil {
		candidate := *input.Hypothesis
		if candidate.ID == "" {
			candidate.ID = newID()
		}
		if candidate.TargetID == "" {
			candidate.TargetID = item.TargetID
		}
		if candidate.KPID == "" {
			candidate.KPID = item.KPID
		}
		if candidate.SourceAttemptID == "" {
			candidate.SourceAttemptID = attempt.ID
		}
		if candidate.ActivityID == "" {
			candidate.ActivityID = attempt.ActivityID
		}
		if candidate.ItemID == "" {
			candidate.ItemID = attempt.ItemID
		}
		saved, err := saveErrorHypothesisWith(tx, candidate)
		if err != nil {
			return result, err
		}
		hypothesis = &saved
	}

	itemStatus := input.ItemStatus
	if itemStatus == "" {
		if item.ItemStatus == ItemVoided {
			itemStatus = ItemVoided
		} else if status == GradingGraded {
			itemStatus = ItemAnswered
		} else {
			itemStatus = item.ItemStatus
		}
	}
	if !ValidItemStatus(itemStatus) {
		return result, fmt.Errorf("非法题位状态: %q", itemStatus)
	}
	revealState := input.RevealState
	if revealState == "" {
		revealState = item.RevealState
		if status == GradingGraded &&
			(activity.RevealPolicy == RevealImmediate ||
				activity.Lifecycle == LifecycleSubmitted ||
				activity.Lifecycle == LifecycleGraded ||
				activity.Lifecycle == LifecycleClosed) {
			revealState = ItemRevealed
		}
	}
	if !ValidRevealState(revealState) {
		return result, fmt.Errorf("非法揭晓状态: %q", revealState)
	}
	itemEarned := input.EarnedScore
	if itemStatus == ItemVoided {
		itemEarned = 0
	}
	if _, err := tx.Exec(`UPDATE activity_items SET earned_score=?, active_attempt_id=?, item_status=?,
		reveal_state=?, updated_at=? WHERE id=?`,
		itemEarned, attempt.ID, string(itemStatus), string(revealState), formatTime(now), item.ID); err != nil {
		return result, err
	}
	item, err = getActivityItemWith(tx, item.ID)
	if err != nil {
		return result, err
	}

	evidence, err := buildGradingEvidence(input, attempt, item, version, helpLevel, taintCount, input.WeaknessClose)
	if err != nil {
		return result, err
	}
	if evidence != nil {
		if err := insertTargetEvidenceWith(tx, *evidence); err != nil {
			return result, err
		}
	}

	var savedWeakness *Weakness
	closed := false
	closedID := ""
	if input.WeaknessClose != nil && evidenceIsIndependentPass(evidence, attempt, helpLevel, taintCount) {
		closed, closedID, err = closeWeaknessConditionalTx(tx, input.WeaknessClose, item, evidence, activity, input.ResolvedSessionID)
		if err != nil {
			return result, err
		}
		if closed {
			weakness, err := getWeaknessWith(tx, closedID)
			if err != nil {
				return result, err
			}
			savedWeakness = &weakness
		}
	} else if status == GradingGraded {
		passed := input.Passed || (evidence != nil && evidence.Passed)
		guessPassed := guess && passed
		independentlyPassed := evidenceIsIndependentPass(evidence, attempt, helpLevel, taintCount)
		if !guessPassed && !independentlyPassed && input.Weakness != nil {
			savedWeakness, err = recordGradingWeaknessTx(tx, input, attempt, item, activity, evidence, hypothesis, helpLevel, input.WeaknessClose)
			if err != nil {
				return result, err
			}
		}
	}

	activity, err = recomputeActivityTx(tx, activity.ID)
	if err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	result = GradingCommitResult{
		Attempt:          attempt,
		Evidence:         evidence,
		Activity:         activity,
		Item:             item,
		Hypothesis:       hypothesis,
		Weakness:         savedWeakness,
		WeaknessClosed:   closed,
		ClosedWeaknessID: closedID,
	}
	return result, nil
}

func verdictPassedFlag(raw string) (bool, bool) {
	if strings.TrimSpace(raw) == "" {
		return false, false
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return false, false
	}
	for _, key := range []string{"passed", "is_passed"} {
		if value, ok := payload[key].(bool); ok {
			return value, true
		}
	}
	return false, false
}

// CommitAppealResolutionTx 在单个事务中完成申诉裁决、成绩更正、证据替代与盲区同步。
func (s *Store) CommitAppealResolutionTx(input AppealCommitInput) (AppealCommitResult, error) {
	var result AppealCommitResult
	if input.AppealID == "" {
		return result, fmt.Errorf("申诉裁决缺少 appeal_id")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	appeal, err := getGradeAppealWith(tx, input.AppealID)
	if err != nil {
		return result, err
	}
	attempt, err := getAttemptWith(tx, appeal.AttemptID)
	if err != nil {
		return result, err
	}
	item, err := getActivityItemWith(tx, attempt.ItemID)
	if err != nil {
		return result, err
	}
	activity, err := getActivityWith(tx, attempt.ActivityID)
	if err != nil {
		return result, err
	}

	status := input.Status
	if status == "" {
		status = appeal.Status
	}
	if !ValidAppealStatus(status) {
		return result, fmt.Errorf("非法申诉状态: %q", status)
	}
	now := nowUTC()
	priorScore := attempt.EarnedScore
	if input.PriorScore != 0 {
		priorScore = input.PriorScore
	}
	priorVerdict := attempt.VerdictJSON
	if priorVerdict == "" {
		priorVerdict = "{}"
	}
	if input.PriorVerdictJSON != "" {
		priorVerdict = input.PriorVerdictJSON
	}
	newScore := priorScore
	newVerdict := priorVerdict
	var newEvidence *TargetEvidence
	var supersededIDs []string
	var savedWeakness *Weakness
	closed := false
	closedID := ""

	switch status {
	case AppealOverturned:
		newScore = input.NewScore
		if input.NewVerdictJSON != "" {
			newVerdict = input.NewVerdictJSON
		} else if appeal.NewVerdictJSON != "" && appeal.NewVerdictJSON != "{}" {
			newVerdict = appeal.NewVerdictJSON
		}
		newVersion := attempt.ActiveGradingVersion + 1
		if _, err := tx.Exec(`UPDATE attempts SET grading_status=?, active_grading_version=?, verdict_json=?,
			earned_score=?, updated_at=? WHERE id=?`,
			string(GradingGraded), newVersion, newVerdict, newScore, formatTime(now), attempt.ID); err != nil {
			return result, err
		}
		attempt, err = getAttemptWith(tx, attempt.ID)
		if err != nil {
			return result, err
		}
		itemStatus := item.ItemStatus
		if itemStatus != ItemVoided {
			itemStatus = ItemAnswered
		}
		itemEarned := newScore
		if itemStatus == ItemVoided {
			itemEarned = 0
		}
		if _, err := tx.Exec(`UPDATE activity_items SET earned_score=?, active_attempt_id=?, item_status=?, updated_at=? WHERE id=?`,
			itemEarned, attempt.ID, string(itemStatus), formatTime(now), item.ID); err != nil {
			return result, err
		}
		item, err = getActivityItemWith(tx, item.ID)
		if err != nil {
			return result, err
		}

		oldEvidence, err := listEvidenceByAttemptWith(tx, attempt.ID)
		if err != nil {
			return result, err
		}
		var latest *TargetEvidence
		if len(oldEvidence) > 0 {
			copyEvidence := oldEvidence[0]
			latest = &copyEvidence
		}
		taintCount, err := countTaintingHelpWith(tx, attempt.ActivityID, attempt.ItemID)
		if err != nil {
			return result, err
		}
		helpDisplayed := attempt.HelpDisplayedLevel > 0 || taintCount > 0
		helpLevel := attempt.HelpDisplayedLevel
		if latest != nil {
			if latest.HelpDisplayed {
				helpDisplayed = true
			}
			if latest.HelpLevel > helpLevel {
				helpLevel = latest.HelpLevel
			}
		}
		passed := input.Passed
		if !passed {
			if value, ok := verdictPassedFlag(newVerdict); ok {
				passed = value
			}
		}
		maxScore := item.MaxScore
		if maxScore <= 0 {
			maxScore = attempt.MaxScore
		}
		if !passed && maxScore > 0 && newScore > 0 && newScore >= maxScore {
			passed = true
		}
		independence := input.NewIndependence
		if helpDisplayed || helpLevel > 0 {
			independence = IndepAssisted
		} else if attempt.IsGuessUnverified {
			independence = IndepGuessUnverified
		} else if independence == "" {
			independence = IndepAppealOverturned
		}
		if !ValidIndependenceKind(independence) {
			return result, fmt.Errorf("非法独立程度: %q", independence)
		}
		evidence := TargetEvidence{
			ID:                    newID(),
			TargetID:              item.TargetID,
			TargetSemanticVersion: item.TargetSemanticVersion,
			KPID:                  item.KPID,
			ActivityID:            attempt.ActivityID,
			ItemID:                attempt.ItemID,
			AttemptID:             attempt.ID,
			GradingVersion:        newVersion,
			TaskType:              TaskApply,
			HelpDisplayed:         helpDisplayed,
			HelpLevel:             helpLevel,
			Independence:          independence,
			Passed:                passed,
			QuoteSnippet:          attempt.EffectiveAnswer,
			ObservedAt:            now,
			CreatedAt:             now,
		}
		if latest != nil {
			if latest.TargetID != "" {
				evidence.TargetID = latest.TargetID
			}
			if latest.TargetSemanticVersion > 0 {
				evidence.TargetSemanticVersion = latest.TargetSemanticVersion
			}
			if evidence.KPID == "" {
				evidence.KPID = latest.KPID
			}
			if latest.TaskType != "" {
				evidence.TaskType = latest.TaskType
			}
		}
		if input.TaskType != "" {
			evidence.TaskType = input.TaskType
		}
		if input.QuoteSnippet != "" {
			evidence.QuoteSnippet = input.QuoteSnippet
		}
		if evidence.TargetSemanticVersion <= 0 {
			evidence.TargetSemanticVersion = 1
		}
		if maxScore > 0 {
			evidence.ScoreRatio = newScore / maxScore
		}
		if input.WeaknessClose != nil && evidence.TargetID == "" {
			evidence.TargetID = input.WeaknessClose.TargetID
		}
		if input.WeaknessClose != nil && evidence.TargetSemanticVersion <= 0 {
			evidence.TargetSemanticVersion = input.WeaknessClose.TargetSemanticVersion
		}
		if !ValidTaskType(evidence.TaskType) {
			return result, fmt.Errorf("非法任务类型: %q", evidence.TaskType)
		}
		if err := insertTargetEvidenceWith(tx, evidence); err != nil {
			return result, err
		}
		newEvidence = &evidence
		for _, old := range oldEvidence {
			if old.SupersededByID != "" {
				continue
			}
			if _, err := tx.Exec(`UPDATE target_evidence SET superseded_by_id=? WHERE id=?`, evidence.ID, old.ID); err != nil {
				return result, err
			}
			supersededIDs = append(supersededIDs, old.ID)
		}
		if input.WeaknessClose != nil && passed && !helpDisplayed && !attempt.IsGuessUnverified &&
			item.ItemStatus != ItemVoided && (independence == IndepAppealOverturned || independence == IndepIndependent) {
			closed, closedID, err = closeWeaknessConditionalTx(tx, input.WeaknessClose, item, newEvidence, activity, input.ResolvedSessionID)
			if err != nil {
				return result, err
			}
			if closed {
				weakness, err := getWeaknessWith(tx, closedID)
				if err != nil {
					return result, err
				}
				savedWeakness = &weakness
			}
		}
		activity, err = recomputeActivityTx(tx, activity.ID)
		if err != nil {
			return result, err
		}
	case AppealItemVoided:
		newScore = 0
		voidReason := input.ItemVoidReason
		if voidReason == "" {
			voidReason = input.ReviewerRationale
		}
		if _, err := tx.Exec(`UPDATE activity_items SET item_status=?, void_reason=?, earned_score=0, updated_at=? WHERE id=?`,
			string(ItemVoided), voidReason, formatTime(now), item.ID); err != nil {
			return result, err
		}
		item, err = getActivityItemWith(tx, item.ID)
		if err != nil {
			return result, err
		}
		activity, err = recomputeActivityTx(tx, activity.ID)
		if err != nil {
			return result, err
		}
	case AppealUpheld, AppealFailedRetryable, AppealPending:
	default:
		return result, fmt.Errorf("非法申诉状态: %q", status)
	}

	resolvedAt := normalizedTime(input.ResolvedAt)
	if resolvedAt.IsZero() && status != AppealFailedRetryable && status != AppealPending {
		resolvedAt = now
	}
	if status == AppealFailedRetryable || status == AppealPending {
		resolvedAt = time.Time{}
	}
	if _, err := tx.Exec(`UPDATE grade_appeals SET status=?, reviewer_rationale=?, prior_verdict_json=?,
		new_verdict_json=?, prior_score=?, new_score=?, updated_at=?, resolved_at=? WHERE id=?`,
		string(status), input.ReviewerRationale, priorVerdict, newVerdict, priorScore, newScore,
		formatTime(now), formatTime(resolvedAt), appeal.ID); err != nil {
		return result, err
	}
	appeal, err = getGradeAppealWith(tx, appeal.ID)
	if err != nil {
		return result, err
	}
	if status != AppealOverturned && status != AppealItemVoided {
		activity, err = getActivityWith(tx, activity.ID)
		if err != nil {
			return result, err
		}
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	result = AppealCommitResult{
		Appeal:                appeal,
		Attempt:               attempt,
		Activity:              activity,
		Item:                  item,
		Evidence:              newEvidence,
		SupersededEvidenceIDs: supersededIDs,
		Weakness:              savedWeakness,
		WeaknessClosed:        closed,
		ClosedWeaknessID:      closedID,
	}
	return result, nil
}

func getSourceWith(qr queryRower, id string) (Source, error) {
	source, err := scanSource(qr.QueryRow(`SELECT `+sourceCols+` FROM sources WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return source, notFound("资料", id)
	}
	return source, err
}

// MigrateSourceRevisionTx 在单个事务中递增资料版本并迁移目标语义版本；
// 历史活动、题位、作答与能力证据保持不变。
func (s *Store) MigrateSourceRevisionTx(input SourceRevisionMigrationInput) (SourceRevisionMigrationResult, error) {
	var result SourceRevisionMigrationResult
	sourceID := input.SourceID
	if sourceID == "" {
		sourceID = input.Source.ID
	}
	if sourceID == "" {
		return result, fmt.Errorf("资料修订迁移缺少 source_id")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	existingSource, err := getSourceWith(tx, sourceID)
	if err != nil {
		return result, err
	}
	source := existingSource
	if input.Source.Title != "" {
		source.Title = input.Source.Title
	}
	if input.Source.SourceType != "" {
		source.SourceType = input.Source.SourceType
	}
	if input.Source.OriginPath != "" {
		source.OriginPath = input.Source.OriginPath
	}
	if input.Source.ContentHash != "" {
		source.ContentHash = input.Source.ContentHash
	}
	if input.Source.Subject != "" {
		source.Subject = input.Source.Subject
	}
	if input.Source.MetadataJSON != "" {
		source.MetadataJSON = input.Source.MetadataJSON
	}
	source.Revision = existingSource.Revision + 1
	now := nowUTC()
	if !input.UpdatedAt.IsZero() {
		now = input.UpdatedAt.UTC()
	}
	source.UpdatedAt = now
	if _, err := tx.Exec(`UPDATE sources SET title=?, source_type=?, origin_path=?, content_hash=?,
		subject=?, revision=?, metadata_json=?, updated_at=? WHERE id=?`,
		source.Title, source.SourceType, source.OriginPath, source.ContentHash, source.Subject,
		source.Revision, source.MetadataJSON, formatTime(source.UpdatedAt), source.ID); err != nil {
		return result, err
	}

	for _, update := range input.Targets {
		if update.ID == "" {
			return result, fmt.Errorf("资料修订迁移中的目标缺少 id")
		}
		if update.Conditions == nil && strings.TrimSpace(update.ConditionsJSON) != "" {
			conditions, err := decodeStringSlice(update.ConditionsJSON)
			if err != nil {
				return result, fmt.Errorf("解析目标条件失败: %w", err)
			}
			update.Conditions = conditions
		}
		old, err := getLearningTargetWith(tx, update.ID)
		if errors.Is(err, sql.ErrNoRows) {
			target := update
			target.SourceID = sourceID
			if target.OriginTag == "" {
				target.OriginTag = OriginTagExtracted
			}
			if target.ExpansionState == "" {
				target.ExpansionState = ExpansionExpanded
			}
			if target.Status == "" {
				target.Status = TargetActive
			}
			if target.Conditions == nil {
				target.Conditions = []string{}
			}
			target.SemanticVersion = 1
			target.StateRevision = 1
			target.CreatedAt, target.UpdatedAt = now, now
			if err := validateLearningTarget(target); err != nil {
				return result, err
			}
			conditionsJSON, conditions, err := encodeStringSlice("", target.Conditions)
			if err != nil {
				return result, err
			}
			target.Conditions = conditions
			target.ConditionsJSON = conditionsJSON
			originalJSON, err := targetOriginalJSON(target)
			if err != nil {
				return result, err
			}
			if err := insertLearningTargetWith(tx, target, conditionsJSON, originalJSON); err != nil {
				return result, err
			}
			result.Targets = append(result.Targets, target)
			result.ChangedTargets = append(result.ChangedTargets, target)
			result.ChangedTargetIDs = append(result.ChangedTargetIDs, target.ID)
			continue
		}
		if err != nil {
			return result, err
		}
		if old.SourceID != sourceID {
			return result, fmt.Errorf("目标 %q 不属于资料 %q", old.ID, sourceID)
		}
		target := old
		if update.KPID != "" {
			target.KPID = update.KPID
		}
		if update.ChunkID != "" {
			target.ChunkID = update.ChunkID
		}
		if update.Subject != "" {
			target.Subject = update.Subject
		}
		if update.Chapter != "" {
			target.Chapter = update.Chapter
		}
		if update.Title != "" {
			target.Title = update.Title
		}
		if update.ActionGoal != "" {
			target.ActionGoal = update.ActionGoal
		}
		if update.Conditions != nil {
			target.Conditions = append([]string(nil), update.Conditions...)
		}
		if update.Pitfalls != "" {
			target.Pitfalls = update.Pitfalls
		}
		if update.ShortExample != "" {
			target.ShortExample = update.ShortExample
		}
		if update.SourceLocator != "" {
			target.SourceLocator = update.SourceLocator
		}
		if update.OriginTag != "" {
			target.OriginTag = update.OriginTag
		}
		if update.ExpansionState != "" {
			target.ExpansionState = update.ExpansionState
		}
		if update.GapNote != "" {
			target.GapNote = update.GapNote
		}
		if update.OriginalQuestion != nil || update.OriginalQuestionJSON != "" {
			target.OriginalQuestion = update.OriginalQuestion
			target.OriginalQuestionJSON = update.OriginalQuestionJSON
		}
		if update.PersonalTag != "" {
			target.PersonalTag = update.PersonalTag
		}
		if update.PersonalNote != "" {
			target.PersonalNote = update.PersonalNote
		}
		if update.MergedIntoID != "" {
			target.MergedIntoID = update.MergedIntoID
		}
		target.SourceID = sourceID
		changed := targetSemanticFingerprint(old) != targetSemanticFingerprint(target)
		target.SemanticVersion = old.SemanticVersion
		target.Status = old.Status
		if changed {
			target.SemanticVersion = old.SemanticVersion + 1
			target.Status = TargetNeedsReconfirm
		}
		target.StateRevision = old.StateRevision + 1
		target.CreatedAt = old.CreatedAt
		target.UpdatedAt = now
		if err := validateLearningTarget(target); err != nil {
			return result, err
		}
		conditionsJSON, conditions, err := encodeStringSlice("", target.Conditions)
		if err != nil {
			return result, err
		}
		target.Conditions = conditions
		target.ConditionsJSON = conditionsJSON
		originalJSON, err := targetOriginalJSON(target)
		if err != nil {
			return result, err
		}
		if err := updateLearningTargetWith(tx, target, conditionsJSON, originalJSON); err != nil {
			return result, err
		}
		result.Targets = append(result.Targets, target)
		if changed {
			result.ChangedTargets = append(result.ChangedTargets, target)
			result.ChangedTargetIDs = append(result.ChangedTargetIDs, target.ID)
		} else {
			result.UnchangedTargets = append(result.UnchangedTargets, target)
		}
	}

	source, err = getSourceWith(tx, sourceID)
	if err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	result.Source = source
	return result, nil
}

// SetWeaknessPersonalArchived 仅设置个人归档标记，不改变客观 status 或任何证据。
func (s *Store) SetWeaknessPersonalArchived(weaknessID string, archived bool) error {
	res, err := s.db.Exec(`UPDATE weaknesses SET personal_archived=?, updated_at=? WHERE id=?`,
		boolToInt(archived), formatTime(nowUTC()), weaknessID)
	if err != nil {
		return err
	}
	return requireRow(res, "盲区", weaknessID)
}
