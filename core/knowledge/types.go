package knowledge

import (
	"fmt"
	"strings"

	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/memory"
)

// 抽取默认参数。
const (
	DefaultMaxPoints         = 8
	DefaultMinRubricPerPoint = 2
	DefaultMaxRubricPerPoint = 4
	DefaultMaxPromptBytes    = 16000
	DefaultSubject           = "未分类"
)

// ExtractOptions 控制考点抽取行为。
type ExtractOptions struct {
	MaxPoints         int
	MinRubricPerPoint int
	MaxRubricPerPoint int
	SubjectHint       string
	GenerateQuickRef  *bool
	AgentSpec         string
	MaxPromptBytes    int
	// Grounder 为可选联网查证器；nil 表示不联网。
	Grounder *grounding.Grounder
	// WebGroundingMode 控制速查卡联网查证触发策略："" / "auto" / "always" / "off"。
	WebGroundingMode string
}

func (o ExtractOptions) normalized() ExtractOptions {
	if o.MaxPoints <= 0 {
		o.MaxPoints = DefaultMaxPoints
	}
	if o.MinRubricPerPoint <= 0 {
		o.MinRubricPerPoint = DefaultMinRubricPerPoint
	}
	if o.MaxRubricPerPoint <= 0 {
		o.MaxRubricPerPoint = DefaultMaxRubricPerPoint
	}
	if o.MinRubricPerPoint > o.MaxRubricPerPoint {
		o.MinRubricPerPoint = o.MaxRubricPerPoint
	}
	if o.MaxPromptBytes <= 0 {
		o.MaxPromptBytes = DefaultMaxPromptBytes
	}
	return o
}

func (o ExtractOptions) generateQuickRef() bool {
	return o.GenerateQuickRef == nil || *o.GenerateQuickRef
}

// ExtractedPoint 是一个考点及其隐藏评分要点。
type ExtractedPoint struct {
	Point   memory.KnowledgePoint
	Rubrics []memory.RubricItem
}

// LessonIntro is optional. A missing suggestion never blocks a usable import.
// StartTitle is matched against actual extracted points in the desktop UI.
type LessonIntro struct {
	Overview   string `json:"overview"`
	StartTitle string `json:"start_title"`
	Reason     string `json:"reason"`
}

// ExtractionResult 是一次抽取的完整产物。
type ExtractionResult struct {
	Intro         LessonIntro
	Subject       string
	Source        memory.Source
	Points        []ExtractedPoint
	QuickRefCards []memory.QuickRefCard
	RawResponse   string
	Warnings      []string

	// quickRefKPIdx 记录每张速查卡关联的考点下标（-1 表示未关联），
	// 供 ExtractAndSave 在考点落库后回填真实 KPID。
	quickRefKPIdx []int
}

// FormatChunkLocator 生成切片的原文定位字符串。
func FormatChunkLocator(ch memory.Chunk) string {
	if ch.PageNo > 0 {
		return fmt.Sprintf("第 %d 页", ch.PageNo)
	}
	if ch.StartLine > 0 {
		if ch.EndLine > 0 && ch.EndLine != ch.StartLine {
			return fmt.Sprintf("L%d-L%d", ch.StartLine, ch.EndLine)
		}
		return fmt.Sprintf("L%d", ch.StartLine)
	}
	return strings.TrimSpace(ch.Heading)
}
