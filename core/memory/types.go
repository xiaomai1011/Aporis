package memory

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// MasteryStatus 描述知识点的掌握状态。
type MasteryStatus string

const (
	StatusUntested       MasteryStatus = "untested"
	StatusWeakness       MasteryStatus = "weakness"
	StatusMastered       MasteryStatus = "mastered"
	StatusManualMastered MasteryStatus = "manual_mastered"
	StatusManualWeakness MasteryStatus = "manual_weakness"
)

// ValidMasteryStatus 判断掌握状态是否合法。
func ValidMasteryStatus(s MasteryStatus) bool {
	switch s {
	case StatusUntested, StatusWeakness, StatusMastered, StatusManualMastered, StatusManualWeakness:
		return true
	}
	return false
}

// WeaknessStatus 描述盲区记录状态。
type WeaknessStatus string

const (
	WeaknessActive   WeaknessStatus = "active"
	WeaknessResolved WeaknessStatus = "resolved"
	WeaknessArchived WeaknessStatus = "archived"
)

// SessionMode 描述学习会话模式。
type SessionMode string

const (
	SessionStudy          SessionMode = "study"
	SessionWeaknessRetest SessionMode = "weakness_retest"
	SessionFreeAsk        SessionMode = "free_ask"
)

// 会话状态常量。
const (
	SessionActive    = "active"
	SessionCompleted = "completed"
)

// Source 表示一份导入的学习资料。
type Source struct {
	ID, Title, SourceType, OriginPath, ContentHash, Subject, MetadataJSON string
	Revision                                                              int
	CreatedAt, UpdatedAt                                                  time.Time
}

// Chunk 表示资料切分后的片段。
type Chunk struct {
	ID, SourceID, Heading, Content           string
	Seq, PageNo, StartLine, EndLine, ByteLen int
	CreatedAt                                time.Time
}

// KnowledgePoint 表示可追踪掌握情况的知识点。
type KnowledgePoint struct {
	ID, SourceID, ChunkID, Subject, Title, Summary, SourceLocator, ManualReason string
	Status                                                                      MasteryStatus
	ManualOverride, Enabled                                                     bool
	Revision                                                                    int
	CreatedAt, UpdatedAt                                                        time.Time
}

// RubricItem 表示知识点的评分细则条目。
type RubricItem struct {
	ID, KPID, Criterion string
	Seq                 int
	Weight              float64
	MustHit             bool
}

// Session 表示一次学习或复测会话。
type Session struct {
	ID, Subject, SourceID, TargetKPID, Title, Status, WeaknessDocPath string
	Mode                                                              SessionMode
	CreatedAt, UpdatedAt                                              time.Time
}

// Weakness 表示一个盲区记录，解决后仅归档不物理删除。
type Weakness struct {
	ID, KPID, SessionID, SourceID, Subject, Title, Reason string
	ResolvedSessionID, Notes                              string
	HintLevelUsed                                         int
	GaveUp                                                bool
	Status                                                WeaknessStatus
	CreatedAt, UpdatedAt                                  time.Time
	ResolvedAt                                            *time.Time
	TargetID                                              string `json:"target_id,omitempty"`
	TargetSemanticVersion                                 int    `json:"target_semantic_version"`
	HypothesisID                                          string `json:"hypothesis_id,omitempty"`
	SourceAttemptID                                       string `json:"source_attempt_id,omitempty"`
	NextVerifyGoal                                        string `json:"next_verify_goal,omitempty"`
	RetestBindingToken                                    string `json:"retest_binding_token,omitempty"`
	PersonalArchived                                      bool   `json:"personal_archived"`
}

// Citation 表示速查卡引用的来源。
type Citation struct {
	SourceID, Label, Locator, URL string
}

// QuickRefCard 表示一张知识点速查卡。
type QuickRefCard struct {
	ID, KPID, SourceID, Subject, Title, Summary, Pitfalls, Comparisons string
	Citations                                                          []Citation
	Revision                                                           int
	CreatedAt, UpdatedAt                                               time.Time
}

// Event 表示学习轨迹事件。
type Event struct {
	ID, SessionID, KPID, EventType, PayloadJSON string
	CreatedAt                                   time.Time
}

// KPFilter 过滤知识点列表。
type KPFilter struct {
	SourceID, Subject string
	Status            MasteryStatus
	OnlyEnabled       bool
}

// WeaknessFilter 过滤盲区列表。
type WeaknessFilter struct {
	Subject, SessionID, KPID string
	Status                   WeaknessStatus
	TargetID                 string `json:"target_id,omitempty"`
	SourceAttemptID          string `json:"source_attempt_id,omitempty"`
	HypothesisID             string `json:"hypothesis_id,omitempty"`
	RetestBindingToken       string `json:"retest_binding_token,omitempty"`
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%016x%016x", time.Now().UnixNano(), time.Now().Unix())
	}
	return hex.EncodeToString(b[:])
}

func nowUTC() time.Time { return time.Now().UTC() }

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
