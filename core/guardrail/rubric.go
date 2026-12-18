package guardrail

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

const defaultPassThreshold = 0.80

type rubricPayloadItem struct {
	Seq       int    `json:"seq"`
	Criterion string `json:"criterion"`
	Hit       bool   `json:"hit"`
	Evidence  string `json:"evidence"`
}

type rubricPayload struct {
	Items    []rubricPayloadItem `json:"items"`
	Feedback string              `json:"feedback"`
}

// extractJSONObject 从模型输出中提取首个 JSON 对象，容忍 markdown 代码块与前后说明文字。
func extractJSONObject(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("模型输出为空")
	}
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return "", errors.New("未找到 JSON 对象")
	}
	depth := 0
	inStr := false
	escaped := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1], nil
			}
		}
	}
	return "", errors.New("JSON 对象未闭合")
}

// EvaluateRubric 以 Go 代码裁决模型的结构化评分，硬性执行防放水不变量。
func EvaluateRubric(rubrics []memory.RubricItem, rawModelOutput string, threshold float64) (GradeVerdict, error) {
	if len(rubrics) == 0 {
		return GradeVerdict{}, errors.New("评分细则不能为空")
	}
	if threshold <= 0 {
		threshold = defaultPassThreshold
	}
	jsonText, err := extractJSONObject(rawModelOutput)
	if err != nil {
		return GradeVerdict{}, err
	}
	var payload rubricPayload
	if err := json.Unmarshal([]byte(jsonText), &payload); err != nil {
		return GradeVerdict{}, err
	}

	used := make([]bool, len(payload.Items))
	findItem := func(r memory.RubricItem, idx int) int {
		if r.Seq != 0 {
			for j, it := range payload.Items {
				if !used[j] && it.Seq == r.Seq {
					return j
				}
			}
		}
		crit := strings.TrimSpace(r.Criterion)
		if crit != "" {
			for j, it := range payload.Items {
				if used[j] || strings.TrimSpace(it.Criterion) != crit {
					continue
				}
				if it.Seq == 0 || r.Seq == 0 || it.Seq == r.Seq {
					return j
				}
			}
		}
		// 位置兜底仅适用于完全未标注 Seq/Criterion 的条目，避免把其他要点的 Seq 错配过来。
		if idx < len(payload.Items) && !used[idx] {
			it := payload.Items[idx]
			if it.Seq == 0 && strings.TrimSpace(it.Criterion) == "" {
				return idx
			}
		}
		return -1
	}

	verdict := GradeVerdict{
		TotalCount:  len(rubrics),
		ItemResults: make([]RubricItemResult, 0, len(rubrics)),
		Feedback:    payload.Feedback,
		RawJSON:     jsonText,
	}
	var totalWeight, hitWeight float64
	for i, r := range rubrics {
		w := r.Weight
		if w <= 0 {
			w = 1.0
		}
		totalWeight += w
		res := RubricItemResult{
			Seq:       r.Seq,
			Criterion: r.Criterion,
			Weight:    w,
			MustHit:   r.MustHit,
		}
		if j := findItem(r, i); j >= 0 {
			used[j] = true
			res.Hit = payload.Items[j].Hit
			res.Evidence = payload.Items[j].Evidence
		}
		if res.Hit {
			hitWeight += w
			verdict.HitCount++
		} else if r.MustHit {
			verdict.MissedMustHit = append(verdict.MissedMustHit, r.Criterion)
		}
		verdict.ItemResults = append(verdict.ItemResults, res)
	}
	if totalWeight > 0 {
		verdict.Score = hitWeight / totalWeight
	}
	verdict.Passed = len(verdict.MissedMustHit) == 0 && verdict.Score >= threshold
	return verdict, nil
}
