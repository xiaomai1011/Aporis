package memory

import (
	"strings"
	"time"
)

// ConceptEvidenceLevel 表示概念卡当前可核实的证据状态。
// 只允许三档离散状态，严禁使用百分比或连续分数。
type ConceptEvidenceLevel string

const (
	EvidenceTouched             ConceptEvidenceLevel = "touched"
	EvidenceParaphrased         ConceptEvidenceLevel = "paraphrased"
	EvidenceVerifiedIndependent ConceptEvidenceLevel = "verified_independent"
)

// ConceptRelationType 表示两个原子概念之间的关联类型。
type ConceptRelationType string

const (
	RelationPrerequisite ConceptRelationType = "prerequisite"
	RelationContrast     ConceptRelationType = "contrast"
	RelationRelated      ConceptRelationType = "related"
)

// ManagedFile 表示一份按内容哈希托管到本地的原始资料副本。
type ManagedFile struct {
	ID          string    `json:"id"`
	ContentHash string    `json:"content_hash"`
	OrigName    string    `json:"orig_name"`
	StoredPath  string    `json:"stored_path"`
	MIMEType    string    `json:"mime_type"`
	PageCount   int       `json:"page_count"`
	ByteSize    int64     `json:"byte_size"`
	SourceID    string    `json:"source_id"`
	CreatedAt   time.Time `json:"created_at"`
}

// StudySession 表示一条连续的粗粒度学习会话，可零文件起手并随时挂接资料。
type StudySession struct {
	ID                 string    `json:"id"`
	Title              string    `json:"title"`
	Folder             string    `json:"folder"`
	ActiveFileID       string    `json:"active_file_id"`
	LastPage           int       `json:"last_page"`
	HandoutJSON        string    `json:"handout_json"`
	RollingSummary     string    `json:"rolling_summary"`
	SummarizedUntilSeq int       `json:"summarized_until_seq"`
	Archived           bool      `json:"archived"`
	LegacySessionID    string    `json:"legacy_session_id"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// LearnerProfile 表示跨会话长期沉淀的学生学习小档案。
type LearnerProfile struct {
	Content   string    `json:"content"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SessionFile 表示学习会话与托管文件之间的挂接关系。
type SessionFile struct {
	SessionID  string    `json:"session_id"`
	FileID     string    `json:"file_id"`
	Role       string    `json:"role"`
	AttachedAt time.Time `json:"attached_at"`
}

// SessionMessageAttachment 表示会话消息携带的原文摘录、截图或文件附件。
type SessionMessageAttachment struct {
	Kind     string `json:"kind"`
	Page     int    `json:"page"`
	Label    string `json:"label"`
	Text     string `json:"text"`
	ImageB64 string `json:"image_b64"`
	MIME     string `json:"mime"`
}

// SessionCitation 表示会话消息或动态讲义引用的原文位置或联网来源。
type SessionCitation struct {
	Page     int    `json:"page"`
	Label    string `json:"label"`
	Snippet  string `json:"snippet"`
	URL      string `json:"url"`
	Verified bool   `json:"verified"`
}

// SessionMessage 表示粗会话中永久只追加的原始消息。
// 用户编辑或删除概念卡永不篡改这里的原始对话。
type SessionMessage struct {
	ID          string                     `json:"id"`
	SessionID   string                     `json:"session_id"`
	Seq         int                        `json:"seq"`
	Role        string                     `json:"role"`
	Content     string                     `json:"content"`
	Attachments []SessionMessageAttachment `json:"attachments"`
	Citations   []SessionCitation          `json:"citations"`
	WhisperNote string                     `json:"whisper_note"`
	CreatedAt   time.Time                  `json:"created_at"`
}

// ConceptSourceRef 表示概念卡的一条精准出处。
type ConceptSourceRef struct {
	SessionID string `json:"session_id"`
	FileID    string `json:"file_id"`
	FileName  string `json:"file_name"`
	PageRange string `json:"page_range"`
	URL       string `json:"url"`
	Note      string `json:"note"`
}

// ConceptInsight 表示学生在对话中留下的原话理解或顿悟。
type ConceptInsight struct {
	Text       string `json:"text"`
	SessionID  string `json:"session_id"`
	RecordedAt string `json:"recorded_at"`
}

// ConceptPitfall 表示一个具体坑点或易混点，攻克后保留记录与解决时间。
type ConceptPitfall struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Resolved    bool   `json:"resolved"`
	SessionID   string `json:"session_id"`
	ResolvedAt  string `json:"resolved_at"`
	CreatedAt   string `json:"created_at"`
}

// ConceptCard 表示细知识库中的一张原子概念卡。
type ConceptCard struct {
	ID             string               `json:"id"`
	CanonicalName  string               `json:"canonical_name"`
	Aliases        []string             `json:"aliases"`
	Course         string               `json:"course"`
	CoreSummary    string               `json:"core_summary"`
	Boundaries     []string             `json:"boundaries"`
	UserInsights   []ConceptInsight     `json:"user_insights"`
	Pitfalls       []ConceptPitfall     `json:"pitfalls"`
	EvidenceLevel  ConceptEvidenceLevel `json:"evidence_level"`
	LastVerifiedAt string               `json:"last_verified_at"`
	Sources        []ConceptSourceRef   `json:"sources"`
	MarkdownPath   string               `json:"markdown_path"`
	Deleted        bool                 `json:"deleted"`
	CreatedAt      time.Time            `json:"created_at"`
	UpdatedAt      time.Time            `json:"updated_at"`
}

// HasActivePitfall 判断概念卡是否存在尚未攻克的坑点。
func (c ConceptCard) HasActivePitfall() bool {
	for _, p := range c.Pitfalls {
		if !p.Resolved {
			return true
		}
	}
	return false
}

// MergedSessionCount 返回该概念卡关联到的去重会话数量。
func (c ConceptCard) MergedSessionCount() int {
	seen := make(map[string]bool)
	add := func(sessionID string) {
		sessionID = strings.TrimSpace(sessionID)
		if sessionID != "" {
			seen[sessionID] = true
		}
	}
	for _, source := range c.Sources {
		add(source.SessionID)
	}
	for _, insight := range c.UserInsights {
		add(insight.SessionID)
	}
	for _, pitfall := range c.Pitfalls {
		add(pitfall.SessionID)
	}
	return len(seen)
}

// ConceptLink 表示概念卡之间的一条有向关联。
type ConceptLink struct {
	FromCardID   string              `json:"from_card_id"`
	ToCardID     string              `json:"to_card_id"`
	RelationType ConceptRelationType `json:"relation_type"`
}

// ConceptCardFilter 过滤知识库概念卡列表。
type ConceptCardFilter struct {
	Course          string `json:"course"`
	OnlyNeedsReview bool   `json:"only_needs_review"`
	OnlyVerified    bool   `json:"only_verified"`
	IncludeDeleted  bool   `json:"include_deleted"`
	Query           string `json:"query"`
	Limit           int    `json:"limit"`
}

// DynamicHandout 表示无资料或带资料会话右侧动态讲义的受控结构。
type DynamicHandout struct {
	Title     string            `json:"title"`
	Steps     []HandoutStep     `json:"steps"`
	Sections  []HandoutSection  `json:"sections"`
	Widgets   []HandoutWidget   `json:"widgets"`
	Citations []SessionCitation `json:"citations"`
	UpdatedAt string            `json:"updated_at"`
}

// HandoutStep 表示动态讲义学习路线中的一步。
type HandoutStep struct {
	Title   string `json:"title"`
	Status  string `json:"status"`
	Summary string `json:"summary"`
}

// HandoutSection 表示动态讲义中的一节正文。
type HandoutSection struct {
	Heading    string `json:"heading"`
	Body       string `json:"body"`
	Formula    string `json:"formula"`
	SourceNote string `json:"source_note"`
}

// HandoutWidget 表示动态讲义中的受控交互组件。
type HandoutWidget struct {
	Kind  string         `json:"kind"`
	Title string         `json:"title"`
	Data  map[string]any `json:"data"`
}
