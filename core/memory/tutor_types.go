package memory

import (
	"errors"
	"time"
)

// TeachingMode 描述教学模式；教学模式不替代活动生命周期、揭晓策略与求助策略。
type TeachingMode string

const (
	ModeExplain    TeachingMode = "explain"
	ModePractice   TeachingMode = "practice"
	ModeAssessment TeachingMode = "assessment"
	ModeReview     TeachingMode = "review"
)

// ActivityKind 描述统一活动模型中的活动类型。
type ActivityKind string

const (
	ActivitySinglePractice    ActivityKind = "single_practice"
	ActivitySingleDiagnostic  ActivityKind = "single_diagnostic"
	ActivityComprehensiveExam ActivityKind = "comprehensive_exam"
	ActivityFocusedExam       ActivityKind = "focused_exam"
	ActivityMockExam          ActivityKind = "mock_exam"
	ActivityRetest            ActivityKind = "retest"
)

// ActivityLifecycle 描述活动生命周期。
type ActivityLifecycle string

const (
	LifecyclePlanning  ActivityLifecycle = "planning"
	LifecycleActive    ActivityLifecycle = "active"
	LifecycleSubmitted ActivityLifecycle = "submitted"
	LifecycleGraded    ActivityLifecycle = "graded"
	LifecycleClosed    ActivityLifecycle = "closed"
)

// RevealPolicy 描述活动级答案揭晓策略。
type RevealPolicy string

const (
	RevealImmediate   RevealPolicy = "immediate"
	RevealAfterSubmit RevealPolicy = "after_submit"
)

// HelpPolicy 描述活动级求助策略。
type HelpPolicy string

const (
	HelpAllow            HelpPolicy = "allow_help"
	HelpWarnBefore       HelpPolicy = "warn_before_help"
	HelpNoHelpDuringExam HelpPolicy = "no_help_during_exam"
)

// RevealState 描述逐题揭晓状态。
type RevealState string

const (
	ItemHidden   RevealState = "hidden"
	ItemHinted   RevealState = "hinted"
	ItemRevealed RevealState = "revealed"
)

// ItemOrigin 描述题目的来源类型。
type ItemOrigin string

const (
	OriginSourceOriginal ItemOrigin = "source_original"
	OriginAIVariant      ItemOrigin = "ai_variant"
	OriginAINew          ItemOrigin = "ai_new"
)

// ItemStatus 描述题位状态。
type ItemStatus string

const (
	ItemPending            ItemStatus = "pending"
	ItemAnswered           ItemStatus = "answered"
	ItemSkipped            ItemStatus = "skipped"
	ItemVoided             ItemStatus = "voided"
	ItemUngradedDiscussion ItemStatus = "ungraded_discussion"
)

// AttemptKind 描述作答轮次性质。
type AttemptKind string

const (
	AttemptInitial    AttemptKind = "initial"
	AttemptRetry      AttemptKind = "retry"
	AttemptRevision   AttemptKind = "revision"
	AttemptCorrection AttemptKind = "correction"
)

// GradingStatus 描述评分状态。
type GradingStatus string

const (
	GradingFrozenPending       GradingStatus = "frozen_pending"
	GradingGraded              GradingStatus = "graded"
	GradingIncompleteOutput    GradingStatus = "incomplete_output"
	GradingFailedRetryable     GradingStatus = "failed_retryable"
	GradingClarificationNeeded GradingStatus = "clarification_needed"
)

// TaskType 描述目标能力证据对应的任务类型。
type TaskType string

const (
	TaskRecall    TaskType = "recall"
	TaskExplain   TaskType = "explain"
	TaskApply     TaskType = "apply"
	TaskTransfer  TaskType = "transfer"
	TaskRetention TaskType = "retention"
)

// IndependenceKind 描述能力证据的独立程度。
type IndependenceKind string

const (
	IndepIndependent      IndependenceKind = "independent"
	IndepAssisted         IndependenceKind = "assisted"
	IndepGuessUnverified  IndependenceKind = "guess_unverified"
	IndepRetry            IndependenceKind = "retry"
	IndepAppealOverturned IndependenceKind = "appeal_overturned"
)

// HypothesisStatus 描述错因假设状态。
type HypothesisStatus string

const (
	HypothesisProposed  HypothesisStatus = "proposed"
	HypothesisConfirmed HypothesisStatus = "confirmed"
	HypothesisRefuted   HypothesisStatus = "refuted"
	HypothesisWithdrawn HypothesisStatus = "withdrawn"
	HypothesisUnknown   HypothesisStatus = "unknown"
)

// HelpStage 描述求助事件链阶段。
type HelpStage string

const (
	HelpRequested           HelpStage = "requested"
	HelpAuthorized          HelpStage = "authorized"
	HelpDisplayed           HelpStage = "displayed"
	HelpCancelled           HelpStage = "cancelled"
	HelpDeferred            HelpStage = "deferred"
	HelpFailedBeforeDisplay HelpStage = "failed_before_display"
	HelpFreeAskUnrelated    HelpStage = "free_ask_unrelated"
)

// AppealStatus 描述评分申诉状态。
type AppealStatus string

const (
	AppealPending         AppealStatus = "pending"
	AppealUpheld          AppealStatus = "upheld"
	AppealOverturned      AppealStatus = "overturned"
	AppealItemVoided      AppealStatus = "item_voided"
	AppealFailedRetryable AppealStatus = "failed_retryable"
)

// VerificationLevel 描述联网依据的四级核实程度。
type VerificationLevel string

const (
	VerifySourceFound            VerificationLevel = "source_found"
	VerifyBodyVerified           VerificationLevel = "body_verified"
	VerifyMaterialDerived        VerificationLevel = "material_derived"
	VerifyInsufficientOrConflict VerificationLevel = "insufficient_or_conflict"
)

// TargetExpansionState 描述学习目标的展开可靠程度。
type TargetExpansionState string

const (
	ExpansionCoarse     TargetExpansionState = "coarse"
	ExpansionExpanded   TargetExpansionState = "expanded"
	ExpansionUnreliable TargetExpansionState = "unreliable"
)

// TargetOriginTag 描述目标来源标签。
type TargetOriginTag string

const (
	OriginTagTeacherEmphasis   TargetOriginTag = "teacher_emphasis"
	OriginTagSourceQuestion    TargetOriginTag = "source_question"
	OriginTagSystemRecommended TargetOriginTag = "system_recommended"
	OriginTagExtracted         TargetOriginTag = "extracted"
)

// PersonalTag 描述与客观状态分离的个人标记。
type PersonalTag string

const (
	PersonalTagNone             PersonalTag = ""
	PersonalTagManualKnown      PersonalTag = "manual_known"
	PersonalTagPersonalArchived PersonalTag = "personal_archived"
)

// TargetStatus 描述学习目标生命周期状态。
type TargetStatus string

const (
	TargetActive         TargetStatus = "active"
	TargetMerged         TargetStatus = "merged"
	TargetSkipped        TargetStatus = "skipped"
	TargetArchived       TargetStatus = "archived"
	TargetNeedsReconfirm TargetStatus = "needs_reconfirm"
)

var (
	// ErrFrozenSnapshotImmutable 表示尝试覆盖已冻结题目的快照。
	ErrFrozenSnapshotImmutable = errors.New("frozen snapshot is immutable")
	// ErrOpKeyPayloadConflict 表示同一操作键提交了不同内容。
	ErrOpKeyPayloadConflict = errors.New("operation key payload conflict")
	// ErrWeaknessClosurePrecondition 表示条件关闭盲区的前置条件未全部满足。
	ErrWeaknessClosurePrecondition = errors.New("weakness closure precondition not satisfied")
)

// ValidTeachingMode 判断教学模式是否合法。
func ValidTeachingMode(v TeachingMode) bool {
	switch v {
	case ModeExplain, ModePractice, ModeAssessment, ModeReview:
		return true
	}
	return false
}

// ValidActivityKind 判断活动类型是否合法。
func ValidActivityKind(v ActivityKind) bool {
	switch v {
	case ActivitySinglePractice, ActivitySingleDiagnostic, ActivityComprehensiveExam,
		ActivityFocusedExam, ActivityMockExam, ActivityRetest:
		return true
	}
	return false
}

// ValidActivityLifecycle 判断活动生命周期是否合法。
func ValidActivityLifecycle(v ActivityLifecycle) bool {
	switch v {
	case LifecyclePlanning, LifecycleActive, LifecycleSubmitted, LifecycleGraded, LifecycleClosed:
		return true
	}
	return false
}

// ValidRevealPolicy 判断揭晓策略是否合法。
func ValidRevealPolicy(v RevealPolicy) bool {
	return v == RevealImmediate || v == RevealAfterSubmit
}

// ValidHelpPolicy 判断求助策略是否合法。
func ValidHelpPolicy(v HelpPolicy) bool {
	switch v {
	case HelpAllow, HelpWarnBefore, HelpNoHelpDuringExam:
		return true
	}
	return false
}

// ValidRevealState 判断逐题揭晓状态是否合法。
func ValidRevealState(v RevealState) bool {
	switch v {
	case ItemHidden, ItemHinted, ItemRevealed:
		return true
	}
	return false
}

// ValidItemOrigin 判断题目来源类型是否合法。
func ValidItemOrigin(v ItemOrigin) bool {
	switch v {
	case OriginSourceOriginal, OriginAIVariant, OriginAINew:
		return true
	}
	return false
}

// ValidItemStatus 判断题位状态是否合法。
func ValidItemStatus(v ItemStatus) bool {
	switch v {
	case ItemPending, ItemAnswered, ItemSkipped, ItemVoided, ItemUngradedDiscussion:
		return true
	}
	return false
}

// ValidAttemptKind 判断作答轮次性质是否合法。
func ValidAttemptKind(v AttemptKind) bool {
	switch v {
	case AttemptInitial, AttemptRetry, AttemptRevision, AttemptCorrection:
		return true
	}
	return false
}

// ValidGradingStatus 判断评分状态是否合法。
func ValidGradingStatus(v GradingStatus) bool {
	switch v {
	case GradingFrozenPending, GradingGraded, GradingIncompleteOutput, GradingFailedRetryable, GradingClarificationNeeded:
		return true
	}
	return false
}

// ValidTaskType 判断任务类型是否合法。
func ValidTaskType(v TaskType) bool {
	switch v {
	case TaskRecall, TaskExplain, TaskApply, TaskTransfer, TaskRetention:
		return true
	}
	return false
}

// ValidIndependenceKind 判断独立程度是否合法。
func ValidIndependenceKind(v IndependenceKind) bool {
	switch v {
	case IndepIndependent, IndepAssisted, IndepGuessUnverified, IndepRetry, IndepAppealOverturned:
		return true
	}
	return false
}

// ValidHypothesisStatus 判断错因假设状态是否合法。
func ValidHypothesisStatus(v HypothesisStatus) bool {
	switch v {
	case HypothesisProposed, HypothesisConfirmed, HypothesisRefuted, HypothesisWithdrawn, HypothesisUnknown:
		return true
	}
	return false
}

// ValidHelpStage 判断求助事件阶段是否合法。
func ValidHelpStage(v HelpStage) bool {
	switch v {
	case HelpRequested, HelpAuthorized, HelpDisplayed, HelpCancelled, HelpDeferred, HelpFailedBeforeDisplay, HelpFreeAskUnrelated:
		return true
	}
	return false
}

// ValidAppealStatus 判断申诉状态是否合法。
func ValidAppealStatus(v AppealStatus) bool {
	switch v {
	case AppealPending, AppealUpheld, AppealOverturned, AppealItemVoided, AppealFailedRetryable:
		return true
	}
	return false
}

// ValidVerificationLevel 判断核实等级是否合法。
func ValidVerificationLevel(v VerificationLevel) bool {
	switch v {
	case VerifySourceFound, VerifyBodyVerified, VerifyMaterialDerived, VerifyInsufficientOrConflict:
		return true
	}
	return false
}

// ValidTargetExpansionState 判断目标展开状态是否合法。
func ValidTargetExpansionState(v TargetExpansionState) bool {
	switch v {
	case ExpansionCoarse, ExpansionExpanded, ExpansionUnreliable:
		return true
	}
	return false
}

// ValidTargetOriginTag 判断目标来源标签是否合法。
func ValidTargetOriginTag(v TargetOriginTag) bool {
	switch v {
	case OriginTagTeacherEmphasis, OriginTagSourceQuestion, OriginTagSystemRecommended, OriginTagExtracted:
		return true
	}
	return false
}

// ValidPersonalTag 判断个人标记是否合法。
func ValidPersonalTag(v PersonalTag) bool {
	switch v {
	case PersonalTagNone, PersonalTagManualKnown, PersonalTagPersonalArchived:
		return true
	}
	return false
}

// ValidTargetStatus 判断学习目标状态是否合法。
func ValidTargetStatus(v TargetStatus) bool {
	switch v {
	case TargetActive, TargetMerged, TargetSkipped, TargetArchived, TargetNeedsReconfirm:
		return true
	}
	return false
}

// OriginalQuestionRef 表示资料原题的来源与原始问法。
type OriginalQuestionRef struct {
	SourceID      string `json:"source_id,omitempty"`
	ChunkID       string `json:"chunk_id,omitempty"`
	SourceLocator string `json:"source_locator,omitempty"`
	Locator       string `json:"locator,omitempty"`
	PageNo        int    `json:"page_no,omitempty"`
	QuestionNo    string `json:"question_no,omitempty"`
	Question      string `json:"question,omitempty"`
	Stem          string `json:"stem,omitempty"`
	Answer        string `json:"answer,omitempty"`
	RawText       string `json:"raw_text,omitempty"`
}

// LearningTarget 表示可单独验证的动作级学习目标。
type LearningTarget struct {
	ID                   string               `json:"id"`
	KPID                 string               `json:"kp_id"`
	SourceID             string               `json:"source_id"`
	ChunkID              string               `json:"chunk_id"`
	Subject              string               `json:"subject"`
	Chapter              string               `json:"chapter"`
	Title                string               `json:"title"`
	ActionGoal           string               `json:"action_goal"`
	Conditions           []string             `json:"conditions"`
	ConditionsJSON       string               `json:"-"`
	Pitfalls             string               `json:"pitfalls"`
	ShortExample         string               `json:"short_example"`
	SourceLocator        string               `json:"source_locator"`
	OriginTag            TargetOriginTag      `json:"origin_tag"`
	ExpansionState       TargetExpansionState `json:"expansion_state"`
	GapNote              string               `json:"gap_note"`
	OriginalQuestion     *OriginalQuestionRef `json:"original_question,omitempty"`
	OriginalQuestionJSON string               `json:"-"`
	SemanticVersion      int                  `json:"semantic_version"`
	StateRevision        int                  `json:"state_revision"`
	Status               TargetStatus         `json:"status"`
	MergedIntoID         string               `json:"merged_into_id"`
	PersonalTag          PersonalTag          `json:"personal_tag"`
	PersonalNote         string               `json:"personal_note"`
	CreatedAt            time.Time            `json:"created_at"`
	UpdatedAt            time.Time            `json:"updated_at"`
}

// TargetFilter 过滤学习目标列表。
type TargetFilter struct {
	ID             string               `json:"id,omitempty"`
	SourceID       string               `json:"source_id,omitempty"`
	KPID           string               `json:"kp_id,omitempty"`
	Subject        string               `json:"subject,omitempty"`
	Status         TargetStatus         `json:"status,omitempty"`
	PersonalTag    PersonalTag          `json:"personal_tag,omitempty"`
	OriginTag      TargetOriginTag      `json:"origin_tag,omitempty"`
	ExpansionState TargetExpansionState `json:"expansion_state,omitempty"`
	MergedIntoID   string               `json:"merged_into_id,omitempty"`
}

// Activity 表示一次练习、摸底、专项复习或正式试卷。
type Activity struct {
	ID                      string            `json:"id"`
	SessionID               string            `json:"session_id"`
	SourceID                string            `json:"source_id"`
	Subject                 string            `json:"subject"`
	Kind                    ActivityKind      `json:"kind"`
	Mode                    TeachingMode      `json:"mode"`
	Title                   string            `json:"title"`
	ScopeJSON               string            `json:"scope_json"`
	PlanJSON                string            `json:"plan_json"`
	RevealPolicy            RevealPolicy      `json:"reveal_policy"`
	HelpPolicy              HelpPolicy        `json:"help_policy"`
	Lifecycle               ActivityLifecycle `json:"lifecycle"`
	TimeLimitSec            int               `json:"time_limit_sec"`
	ElapsedSec              int               `json:"elapsed_sec"`
	CurrentItemIndex        int               `json:"current_item_index"`
	Revision                int               `json:"revision"`
	SubmitOpKey             string            `json:"submit_op_key"`
	SubmitPayloadHash       string            `json:"submit_payload_hash"`
	ScoreEarned             float64           `json:"score_earned"`
	ScoreTotal              float64           `json:"score_total"`
	HelpAffectedItemIDs     []string          `json:"help_affected_item_ids"`
	HelpAffectedItemIDsJSON string            `json:"-"`
	ResumeNote              string            `json:"resume_note"`
	RecommendationReason    string            `json:"recommendation_reason"`
	CreatedAt               time.Time         `json:"created_at"`
	UpdatedAt               time.Time         `json:"updated_at"`
	SubmittedAt             time.Time         `json:"submitted_at"`
	GradedAt                time.Time         `json:"graded_at"`
}

// ActivityFilter 过滤活动列表。
type ActivityFilter struct {
	ID        string            `json:"id,omitempty"`
	SessionID string            `json:"session_id,omitempty"`
	SourceID  string            `json:"source_id,omitempty"`
	Subject   string            `json:"subject,omitempty"`
	Kind      ActivityKind      `json:"kind,omitempty"`
	Mode      TeachingMode      `json:"mode,omitempty"`
	Lifecycle ActivityLifecycle `json:"lifecycle,omitempty"`
}

// ActivityItem 表示统一活动模型中的冻结题位。
type ActivityItem struct {
	ID                       string      `json:"id"`
	ActivityID               string      `json:"activity_id"`
	Seq                      int         `json:"seq"`
	KPID                     string      `json:"kp_id"`
	TargetID                 string      `json:"target_id"`
	TargetSemanticVersion    int         `json:"target_semantic_version"`
	ItemOrigin               ItemOrigin  `json:"item_origin"`
	ParentItemID             string      `json:"parent_item_id"`
	ParentAttemptID          string      `json:"parent_attempt_id"`
	RetestWeaknessID         string      `json:"retest_weakness_id"`
	RetestBindingToken       string      `json:"retest_binding_token"`
	FrozenSnapshotJSON       string      `json:"frozen_snapshot_json"`
	DiscriminativeIntentJSON string      `json:"discriminative_intent_json"`
	Frozen                   bool        `json:"frozen"`
	RevealState              RevealState `json:"reveal_state"`
	ItemStatus               ItemStatus  `json:"item_status"`
	VoidReason               string      `json:"void_reason"`
	FlaggedUnsure            bool        `json:"flagged_unsure"`
	FollowupNote             string      `json:"followup_note"`
	DraftText                string      `json:"draft_text"`
	DraftRevision            int         `json:"draft_revision"`
	MaxScore                 float64     `json:"max_score"`
	EarnedScore              float64     `json:"earned_score"`
	ActiveAttemptID          string      `json:"active_attempt_id"`
	CreatedAt                time.Time   `json:"created_at"`
	UpdatedAt                time.Time   `json:"updated_at"`
}

// Attempt 表示首答、补答、订正或复核后的有效作答历史。
type Attempt struct {
	ID                   string        `json:"id"`
	ActivityID           string        `json:"activity_id"`
	ItemID               string        `json:"item_id"`
	RoundNo              int           `json:"round_no"`
	Kind                 AttemptKind   `json:"kind"`
	OpKey                string        `json:"op_key"`
	PayloadHash          string        `json:"payload_hash"`
	RawAnswer            string        `json:"raw_answer"`
	EffectiveAnswer      string        `json:"effective_answer"`
	RevisionOpsJSON      string        `json:"revision_ops_json"`
	GradingStatus        GradingStatus `json:"grading_status"`
	ActiveGradingVersion int           `json:"active_grading_version"`
	VerdictJSON          string        `json:"verdict_json"`
	EarnedScore          float64       `json:"earned_score"`
	MaxScore             float64       `json:"max_score"`
	IsGuessUnverified    bool          `json:"is_guess_unverified"`
	HelpDisplayedLevel   int           `json:"help_displayed_level"`
	CreatedAt            time.Time     `json:"created_at"`
	UpdatedAt            time.Time     `json:"updated_at"`
}

// TargetEvidence 表示与具体目标、任务类型和独立程度关联的能力证据。
type TargetEvidence struct {
	ID                    string           `json:"id"`
	TargetID              string           `json:"target_id"`
	TargetSemanticVersion int              `json:"target_semantic_version"`
	KPID                  string           `json:"kp_id"`
	ActivityID            string           `json:"activity_id"`
	ItemID                string           `json:"item_id"`
	AttemptID             string           `json:"attempt_id"`
	GradingVersion        int              `json:"grading_version"`
	TaskType              TaskType         `json:"task_type"`
	HelpDisplayed         bool             `json:"help_displayed"`
	HelpLevel             int              `json:"help_level"`
	Independence          IndependenceKind `json:"independence"`
	Passed                bool             `json:"passed"`
	ScoreRatio            float64          `json:"score_ratio"`
	QuoteSnippet          string           `json:"quote_snippet"`
	SupersededByID        string           `json:"superseded_by_id"`
	ObservedAt            time.Time        `json:"observed_at"`
	CreatedAt             time.Time        `json:"created_at"`
}

// EvidenceFilter 过滤逐目标能力证据。
type EvidenceFilter struct {
	TargetID              string           `json:"target_id,omitempty"`
	TargetSemanticVersion int              `json:"target_semantic_version,omitempty"`
	KPID                  string           `json:"kp_id,omitempty"`
	ActivityID            string           `json:"activity_id,omitempty"`
	ItemID                string           `json:"item_id,omitempty"`
	AttemptID             string           `json:"attempt_id,omitempty"`
	GradingVersion        int              `json:"grading_version,omitempty"`
	TaskType              TaskType         `json:"task_type,omitempty"`
	Independence          IndependenceKind `json:"independence,omitempty"`
	Passed                *bool            `json:"passed,omitempty"`
	OnlyCurrent           bool             `json:"only_current,omitempty"`
}

// ErrorHypothesis 表示可提出、确认、反驳、撤回或保持未知的错因假设。
type ErrorHypothesis struct {
	ID                string           `json:"id"`
	TargetID          string           `json:"target_id"`
	KPID              string           `json:"kp_id"`
	SourceAttemptID   string           `json:"source_attempt_id"`
	ActivityID        string           `json:"activity_id"`
	ItemID            string           `json:"item_id"`
	Description       string           `json:"description"`
	StudentQuote      string           `json:"student_quote"`
	Status            HypothesisStatus `json:"status"`
	StudentCorrection string           `json:"student_correction"`
	ConfirmedBy       string           `json:"confirmed_by"`
	CreatedAt         time.Time        `json:"created_at"`
	UpdatedAt         time.Time        `json:"updated_at"`
}

// HypothesisFilter 过滤错因假设。
type HypothesisFilter struct {
	TargetID        string           `json:"target_id,omitempty"`
	KPID            string           `json:"kp_id,omitempty"`
	SourceAttemptID string           `json:"source_attempt_id,omitempty"`
	ActivityID      string           `json:"activity_id,omitempty"`
	ItemID          string           `json:"item_id,omitempty"`
	Status          HypothesisStatus `json:"status,omitempty"`
}

// HelpEvent 表示一次求助事件链记录。
type HelpEvent struct {
	ID                 string    `json:"id"`
	SessionID          string    `json:"session_id"`
	ActivityID         string    `json:"activity_id"`
	ItemID             string    `json:"item_id"`
	TargetID           string    `json:"target_id"`
	Stage              HelpStage `json:"stage"`
	HelpKind           string    `json:"help_kind"`
	RelevantToItem     bool      `json:"relevant_to_item"`
	ContentPreview     string    `json:"content_preview"`
	TaintsIndependence bool      `json:"taints_independence"`
	CreatedAt          time.Time `json:"created_at"`
}

// HelpEventFilter 过滤求助事件。
type HelpEventFilter struct {
	SessionID  string    `json:"session_id,omitempty"`
	ActivityID string    `json:"activity_id,omitempty"`
	ItemID     string    `json:"item_id,omitempty"`
	TargetID   string    `json:"target_id,omitempty"`
	Stage      HelpStage `json:"stage,omitempty"`
	HelpKind   string    `json:"help_kind,omitempty"`
}

// GradeAppeal 表示对历史评分结果的正式复核。
type GradeAppeal struct {
	ID                string       `json:"id"`
	ActivityID        string       `json:"activity_id"`
	ItemID            string       `json:"item_id"`
	AttemptID         string       `json:"attempt_id"`
	DisputedSeqs      []int        `json:"disputed_seqs"`
	DisputedSeqsJSON  string       `json:"-"`
	StudentReason     string       `json:"student_reason"`
	Status            AppealStatus `json:"status"`
	ReviewerRationale string       `json:"reviewer_rationale"`
	PriorVerdictJSON  string       `json:"prior_verdict_json"`
	NewVerdictJSON    string       `json:"new_verdict_json"`
	PriorScore        float64      `json:"prior_score"`
	NewScore          float64      `json:"new_score"`
	CreatedAt         time.Time    `json:"created_at"`
	UpdatedAt         time.Time    `json:"updated_at"`
	ResolvedAt        time.Time    `json:"resolved_at"`
}

// AppealFilter 过滤评分申诉。
type AppealFilter struct {
	ActivityID string       `json:"activity_id,omitempty"`
	ItemID     string       `json:"item_id,omitempty"`
	AttemptID  string       `json:"attempt_id,omitempty"`
	Status     AppealStatus `json:"status,omitempty"`
}

// GroundingRecord 表示一次可追溯的联网核实记录。
type GroundingRecord struct {
	ID                string            `json:"id"`
	SessionID         string            `json:"session_id"`
	ActivityID        string            `json:"activity_id"`
	ItemID            string            `json:"item_id"`
	Query             string            `json:"query"`
	VerificationLevel VerificationLevel `json:"verification_level"`
	Conclusion        string            `json:"conclusion"`
	EvidenceJSON      string            `json:"evidence_json"`
	CreatedAt         time.Time         `json:"created_at"`
}

// GroundingFilter 过滤联网核实记录。
type GroundingFilter struct {
	SessionID         string            `json:"session_id,omitempty"`
	ActivityID        string            `json:"activity_id,omitempty"`
	ItemID            string            `json:"item_id,omitempty"`
	Query             string            `json:"query,omitempty"`
	VerificationLevel VerificationLevel `json:"verification_level,omitempty"`
}

// ConditionalWeaknessCloseSpec 描述逐项关闭具体盲区时必须核验的条件。
type ConditionalWeaknessCloseSpec struct {
	WeaknessID            string `json:"weakness_id"`
	TargetID              string `json:"target_id"`
	TargetSemanticVersion int    `json:"target_semantic_version"`
	RetestBindingToken    string `json:"retest_binding_token"`
	ItemCoversTarget      bool   `json:"item_covers_target"`
	Independent           bool   `json:"independent"`
	Passed                bool   `json:"passed"`
	ResolvedSessionID     string `json:"resolved_session_id,omitempty"`
}

// GradingCommitInput 是单事务评分闭环的输入。
type GradingCommitInput struct {
	AttemptID            string                        `json:"attempt_id"`
	GradingStatus        GradingStatus                 `json:"grading_status"`
	ActiveGradingVersion int                           `json:"active_grading_version"`
	VerdictJSON          string                        `json:"verdict_json"`
	EarnedScore          float64                       `json:"earned_score"`
	Passed               bool                          `json:"passed"`
	IsGuessUnverified    bool                          `json:"is_guess_unverified"`
	HelpDisplayedLevel   int                           `json:"help_displayed_level"`
	TaskType             TaskType                      `json:"task_type,omitempty"`
	Independence         IndependenceKind              `json:"independence,omitempty"`
	QuoteSnippet         string                        `json:"quote_snippet,omitempty"`
	ObservedAt           time.Time                     `json:"observed_at,omitempty"`
	Evidence             *TargetEvidence               `json:"evidence,omitempty"`
	Hypothesis           *ErrorHypothesis              `json:"hypothesis,omitempty"`
	ItemStatus           ItemStatus                    `json:"item_status,omitempty"`
	RevealState          RevealState                   `json:"reveal_state,omitempty"`
	WeaknessClose        *ConditionalWeaknessCloseSpec `json:"weakness_close,omitempty"`
	Weakness             *Weakness                     `json:"weakness,omitempty"`
	ResolvedSessionID    string                        `json:"resolved_session_id,omitempty"`
}

// GradingCommitResult 是单事务评分闭环提交后的可追溯结果。
type GradingCommitResult struct {
	Attempt          Attempt          `json:"attempt"`
	Evidence         *TargetEvidence  `json:"evidence,omitempty"`
	Activity         Activity         `json:"activity"`
	Item             ActivityItem     `json:"item"`
	Hypothesis       *ErrorHypothesis `json:"hypothesis,omitempty"`
	Weakness         *Weakness        `json:"weakness,omitempty"`
	WeaknessClosed   bool             `json:"weakness_closed"`
	ClosedWeaknessID string           `json:"closed_weakness_id,omitempty"`
}

// AppealCommitInput 是单事务申诉裁决的输入。
type AppealCommitInput struct {
	AppealID          string                        `json:"appeal_id"`
	Status            AppealStatus                  `json:"status"`
	ReviewerRationale string                        `json:"reviewer_rationale"`
	PriorVerdictJSON  string                        `json:"prior_verdict_json,omitempty"`
	NewVerdictJSON    string                        `json:"new_verdict_json,omitempty"`
	PriorScore        float64                       `json:"prior_score"`
	NewScore          float64                       `json:"new_score"`
	Passed            bool                          `json:"passed"`
	TaskType          TaskType                      `json:"task_type,omitempty"`
	NewIndependence   IndependenceKind              `json:"new_independence,omitempty"`
	QuoteSnippet      string                        `json:"quote_snippet,omitempty"`
	WeaknessClose     *ConditionalWeaknessCloseSpec `json:"weakness_close,omitempty"`
	ItemVoidReason    string                        `json:"item_void_reason,omitempty"`
	ResolvedSessionID string                        `json:"resolved_session_id,omitempty"`
	ResolvedAt        time.Time                     `json:"resolved_at,omitempty"`
}

// AppealCommitResult 是单事务申诉裁决提交后的可追溯结果。
type AppealCommitResult struct {
	Appeal                GradeAppeal     `json:"appeal"`
	Attempt               Attempt         `json:"attempt"`
	Activity              Activity        `json:"activity"`
	Item                  ActivityItem    `json:"item"`
	Evidence              *TargetEvidence `json:"evidence,omitempty"`
	SupersededEvidenceIDs []string        `json:"superseded_evidence_ids"`
	Weakness              *Weakness       `json:"weakness,omitempty"`
	WeaknessClosed        bool            `json:"weakness_closed"`
	ClosedWeaknessID      string          `json:"closed_weakness_id,omitempty"`
}

// SourceRevisionMigrationInput 是资料修订迁移的输入。
type SourceRevisionMigrationInput struct {
	SourceID  string           `json:"source_id"`
	Source    Source           `json:"source"`
	Targets   []LearningTarget `json:"targets"`
	UpdatedAt time.Time        `json:"updated_at,omitempty"`
}

// SourceRevisionMigrationResult 是资料修订迁移后的目标版本结果。
type SourceRevisionMigrationResult struct {
	Source           Source           `json:"source"`
	Targets          []LearningTarget `json:"targets"`
	ChangedTargets   []LearningTarget `json:"changed_targets"`
	UnchangedTargets []LearningTarget `json:"unchanged_targets"`
	ChangedTargetIDs []string         `json:"changed_target_ids"`
}
