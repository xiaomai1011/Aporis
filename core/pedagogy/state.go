package pedagogy

import (
	"fmt"

	"github.com/xiaomai1011/pedagogy-harness/core/guardrail"
	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

// MasteryOutcome 是严格掌握状态机的确定性裁决结果。
type MasteryOutcome struct {
	NewStatus       memory.MasteryStatus
	RecordWeakness  bool
	ResolveWeakness bool
	Reason          string
}

// ClampHintLevel 将提示级别规范到 1..3。
func ClampHintLevel(level int) int {
	if level <= 1 {
		return 1
	}
	if level >= 3 {
		return 3
	}
	return level
}

// DecideMastery 以纯 Go 确定性规则裁决掌握状态：
// 放弃或未通过一律记盲区；只要用过任意级别提示，即使通过也强锁为 weakness，绝不标为独立掌握。
func DecideMastery(verdict guardrail.GradeVerdict, hintLevelUsed int, gaveUp bool) MasteryOutcome {
	if gaveUp {
		return MasteryOutcome{
			NewStatus:      memory.StatusWeakness,
			RecordWeakness: true,
			Reason:         "gave_up",
		}
	}
	if !verdict.Passed {
		reason := "rubric_miss"
		if hintLevelUsed > 0 {
			reason = fmt.Sprintf("used_hint_L%d_and_miss", hintLevelUsed)
		}
		return MasteryOutcome{
			NewStatus:      memory.StatusWeakness,
			RecordWeakness: true,
			Reason:         reason,
		}
	}
	if hintLevelUsed > 0 {
		return MasteryOutcome{
			NewStatus:      memory.StatusWeakness,
			RecordWeakness: true,
			Reason:         fmt.Sprintf("used_hint_L%d", hintLevelUsed),
		}
	}
	return MasteryOutcome{
		NewStatus:       memory.StatusMastered,
		RecordWeakness:  false,
		ResolveWeakness: true,
		Reason:          "independent_mastery",
	}
}

// DecideMasteryWithRetry 在 DecideMastery 基础上支持「针对 ❌ 项补答一次」：
// 补答全部命中仍记为盲区（passed_on_retry），只有首次零提示全对才算独立掌握。
func DecideMasteryWithRetry(verdict guardrail.GradeVerdict, hintLevel int, gaveUp bool, isRetry bool) MasteryOutcome {
	if gaveUp {
		return MasteryOutcome{
			NewStatus:      memory.StatusWeakness,
			RecordWeakness: true,
			Reason:         "gave_up",
		}
	}
	if !verdict.Passed {
		reason := "rubric_miss"
		if hintLevel > 0 {
			reason = fmt.Sprintf("used_hint_L%d_and_miss", hintLevel)
		}
		return MasteryOutcome{
			NewStatus:      memory.StatusWeakness,
			RecordWeakness: true,
			Reason:         reason,
		}
	}
	if isRetry {
		return MasteryOutcome{
			NewStatus:      memory.StatusWeakness,
			RecordWeakness: true,
			Reason:         "passed_on_retry",
		}
	}
	if hintLevel > 0 {
		return MasteryOutcome{
			NewStatus:      memory.StatusWeakness,
			RecordWeakness: true,
			Reason:         fmt.Sprintf("used_hint_L%d", hintLevel),
		}
	}
	return MasteryOutcome{
		NewStatus:       memory.StatusMastered,
		RecordWeakness:  false,
		ResolveWeakness: true,
		Reason:          "independent_mastery",
	}
}
