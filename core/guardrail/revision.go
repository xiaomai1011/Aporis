package guardrail

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
)

type RevisionOp string

const (
	RevisionKeep     RevisionOp = "keep"
	RevisionWithdraw RevisionOp = "withdraw"
	RevisionReplace  RevisionOp = "replace"
	RevisionUnclear  RevisionOp = "unclear"
)

type FrozenGradingStatus string

const (
	FrozenGradingGraded              FrozenGradingStatus = "graded"
	FrozenGradingIncompleteOutput    FrozenGradingStatus = "incomplete_output"
	FrozenGradingClarificationNeeded FrozenGradingStatus = "clarification_needed"
)

type FrozenItemSpec struct {
	Seq      int
	Ask      string
	Expected string
	Weight   float64
	MustHit  bool
	TargetID string
	Declared *DeclaredField
}

type PriorItemState struct {
	Seq      int
	Hit      bool
	Credit   float64
	Evidence string
	Quote    string
}

type ErrorHypothesisDraft struct {
	Description  string `json:"description"`
	StudentQuote string `json:"student_quote"`
	Unknown      bool   `json:"unknown"`
}

func (draft *ErrorHypothesisDraft) UnmarshalJSON(data []byte) error {
	var raw struct {
		Description  flexString `json:"description"`
		StudentQuote flexString `json:"student_quote"`
		Unknown      flexBool   `json:"unknown"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	draft.Description = string(raw.Description)
	draft.StudentQuote = string(raw.StudentQuote)
	draft.Unknown = bool(raw.Unknown)
	return nil
}

type FrozenItemVerdict struct {
	Seq              int
	Ask              string
	Expected         string
	Weight           float64
	MustHit          bool
	Status           string
	RevisionOp       string
	Hit              bool
	Credit           float64
	Evidence         string
	Quote            string
	UnclearPrompt    string
	MissingFromModel bool
}

type FrozenGradeResult struct {
	Status              FrozenGradingStatus
	Passed              bool
	Score               float64
	EarnedPoints        float64
	MaxPoints           float64
	HitCount            int
	TotalCount          int
	MissedMustHit       []string
	MissingModelSeqs    []int
	ClarificationSeqs   []int
	ClarificationPrompt string
	IsGuessUnverified   bool
	Hypothesis          *ErrorHypothesisDraft
	ItemResults         []FrozenItemVerdict
	Feedback            string
	RawJSON             string
}

type frozenGradingPayloadItem struct {
	Seq           int      `json:"seq"`
	Status        string   `json:"status"`
	RevisionOp    string   `json:"revision_op"`
	Hit           bool     `json:"hit"`
	Credit        *float64 `json:"credit"`
	NotAsked      bool     `json:"not_asked"`
	Evidence      string   `json:"evidence"`
	Quote         string   `json:"quote"`
	UnclearPrompt string   `json:"unclear_prompt"`
}

func (item *frozenGradingPayloadItem) UnmarshalJSON(data []byte) error {
	var raw struct {
		Seq           flexInt    `json:"seq"`
		Status        flexString `json:"status"`
		RevisionOp    flexString `json:"revision_op"`
		Hit           flexBool   `json:"hit"`
		Credit        *flexFloat `json:"credit"`
		NotAsked      flexBool   `json:"not_asked"`
		Evidence      flexString `json:"evidence"`
		Quote         flexString `json:"quote"`
		UnclearPrompt flexString `json:"unclear_prompt"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	item.Seq = int(raw.Seq)
	item.Status = string(raw.Status)
	item.RevisionOp = string(raw.RevisionOp)
	item.Hit = bool(raw.Hit)
	if raw.Credit != nil {
		credit := float64(*raw.Credit)
		item.Credit = &credit
	} else {
		item.Credit = nil
	}
	item.NotAsked = bool(raw.NotAsked)
	item.Evidence = string(raw.Evidence)
	item.Quote = string(raw.Quote)
	item.UnclearPrompt = string(raw.UnclearPrompt)
	return nil
}

type frozenGradingPayload struct {
	Items             []frozenGradingPayloadItem `json:"items"`
	Feedback          string                     `json:"feedback"`
	IsGuessUnverified bool                       `json:"is_guess_unverified"`
	ErrorHypothesis   *ErrorHypothesisDraft      `json:"error_hypothesis"`
}

func (payload *frozenGradingPayload) UnmarshalJSON(data []byte) error {
	var raw struct {
		Items             []frozenGradingPayloadItem `json:"items"`
		Feedback          flexString                 `json:"feedback"`
		IsGuessUnverified flexBool                   `json:"is_guess_unverified"`
		ErrorHypothesis   *ErrorHypothesisDraft      `json:"error_hypothesis"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	payload.Items = raw.Items
	payload.Feedback = string(raw.Feedback)
	payload.IsGuessUnverified = bool(raw.IsGuessUnverified)
	payload.ErrorHypothesis = raw.ErrorHypothesis
	return nil
}

func (item *rubricPayloadItem) UnmarshalJSON(data []byte) error {
	var raw struct {
		Seq       flexInt    `json:"seq"`
		Criterion flexString `json:"criterion"`
		Status    flexString `json:"status"`
		Hit       flexBool   `json:"hit"`
		Credit    *flexFloat `json:"credit"`
		NotAsked  flexBool   `json:"not_asked"`
		Evidence  flexString `json:"evidence"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	item.Seq = int(raw.Seq)
	item.Criterion = string(raw.Criterion)
	item.Status = string(raw.Status)
	item.Hit = bool(raw.Hit)
	if raw.Credit != nil {
		credit := float64(*raw.Credit)
		item.Credit = &credit
	} else {
		item.Credit = nil
	}
	item.NotAsked = bool(raw.NotAsked)
	item.Evidence = string(raw.Evidence)
	return nil
}

func (payload *rubricPayload) UnmarshalJSON(data []byte) error {
	var raw struct {
		Items    []rubricPayloadItem `json:"items"`
		Feedback flexString          `json:"feedback"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	payload.Items = raw.Items
	payload.Feedback = string(raw.Feedback)
	return nil
}

func canonicalRevisionOp(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(RevisionKeep):
		return string(RevisionKeep)
	case string(RevisionWithdraw):
		return string(RevisionWithdraw)
	case string(RevisionUnclear):
		return string(RevisionUnclear)
	case string(RevisionReplace):
		return string(RevisionReplace)
	case "":
		return ""
	default:
		return string(RevisionReplace)
	}
}

func clampCredit(value float64) float64 {
	if math.IsNaN(value) || value <= 0 {
		return 0
	}
	if value >= 1 {
		return 1
	}
	return value
}

func statusFromCredit(hit bool, credit float64) string {
	if hit || credit >= 0.999 {
		return "hit"
	}
	if credit > 0 {
		return "partial"
	}
	return "miss"
}

func resolveCurrentFrozenItem(item frozenGradingPayloadItem) (status string, hit bool, credit float64) {
	if item.Credit != nil {
		credit = clampCredit(*item.Credit)
		hit = credit >= 0.999
		return statusFromCredit(hit, credit), hit, credit
	}
	rawStatus := strings.ToLower(strings.TrimSpace(item.Status))
	switch rawStatus {
	case "hit":
		return "hit", true, 1
	case "partial":
		return "partial", false, 0.5
	case "miss":
		return "miss", false, 0
	case "withdrawn", "withdraw":
		return "withdrawn", false, 0
	}
	if item.Hit {
		return "hit", true, 1
	}
	return "miss", false, 0
}

func appendEvidence(existing, note string) string {
	existing = strings.TrimSpace(existing)
	note = strings.TrimSpace(note)
	switch {
	case existing == "":
		return note
	case note == "":
		return existing
	default:
		return existing + "；" + note
	}
}

// EvaluateFrozenGrading 对冻结评分项执行确定性计分、漏返检测与改口合并。
func EvaluateFrozenGrading(specs []FrozenItemSpec, rawModelOutput string, prior map[int]PriorItemState, threshold float64) (FrozenGradeResult, error) {
	if len(specs) == 0 {
		return FrozenGradeResult{}, errors.New("冻结评分项不能为空")
	}
	if threshold <= 0 || math.IsNaN(threshold) {
		threshold = defaultPassThreshold
	}
	jsonText, err := extractJSONObject(rawModelOutput)
	if err != nil {
		return FrozenGradeResult{}, err
	}
	var payload frozenGradingPayload
	if err := json.Unmarshal([]byte(jsonText), &payload); err != nil {
		return FrozenGradeResult{}, err
	}

	bySeq := make(map[int]frozenGradingPayloadItem, len(payload.Items))
	for _, item := range payload.Items {
		bySeq[item.Seq] = item
	}

	result := FrozenGradeResult{
		Status:            FrozenGradingGraded,
		TotalCount:        len(specs),
		ItemResults:       make([]FrozenItemVerdict, 0, len(specs)),
		IsGuessUnverified: payload.IsGuessUnverified,
		Hypothesis:        payload.ErrorHypothesis,
		Feedback:          payload.Feedback,
		RawJSON:           jsonText,
	}
	var clarificationPrompts []string

	for _, spec := range specs {
		weight := spec.Weight
		if weight <= 0 || math.IsNaN(weight) || math.IsInf(weight, 0) {
			weight = 1
		}
		verdict := FrozenItemVerdict{
			Seq:      spec.Seq,
			Ask:      spec.Ask,
			Expected: spec.Expected,
			Weight:   weight,
			MustHit:  spec.MustHit,
		}
		result.MaxPoints += weight

		item, present := bySeq[spec.Seq]
		if !present {
			verdict.Status = "incomplete_output"
			verdict.MissingFromModel = true
			verdict.Evidence = "模型未返回该冻结评分项"
			result.MissingModelSeqs = append(result.MissingModelSeqs, spec.Seq)
			result.ItemResults = append(result.ItemResults, verdict)
			continue
		}

		op := canonicalRevisionOp(item.RevisionOp)
		verdict.RevisionOp = op
		verdict.Evidence = item.Evidence
		verdict.Quote = item.Quote
		verdict.UnclearPrompt = strings.TrimSpace(item.UnclearPrompt)

		notAsked := item.NotAsked || strings.EqualFold(strings.TrimSpace(item.Status), "not_asked")
		evaluatedCurrent := false
		if notAsked {
			verdict.Status = "not_asked_violation"
			verdict.Hit = false
			verdict.Credit = 0
			verdict.Evidence = appendEvidence(verdict.Evidence, "冻结评分项不可标记为 not_asked，按 0 分计入")
		} else {
			switch op {
			case string(RevisionUnclear):
				verdict.Status = "clarification_needed"
				verdict.Hit = false
				verdict.Credit = 0
				result.ClarificationSeqs = append(result.ClarificationSeqs, spec.Seq)
				if verdict.UnclearPrompt != "" {
					clarificationPrompts = append(clarificationPrompts, verdict.UnclearPrompt)
				}
			case string(RevisionWithdraw):
				verdict.Status = "withdrawn"
				verdict.Hit = false
				verdict.Credit = 0
			case string(RevisionKeep):
				if previous, ok := prior[spec.Seq]; ok {
					verdict.Hit = previous.Hit
					verdict.Credit = clampCredit(previous.Credit)
					verdict.Evidence = previous.Evidence
					verdict.Quote = previous.Quote
					verdict.Status = statusFromCredit(verdict.Hit, verdict.Credit)
				} else {
					verdict.Status, verdict.Hit, verdict.Credit = resolveCurrentFrozenItem(item)
					evaluatedCurrent = true
				}
			default:
				verdict.Status, verdict.Hit, verdict.Credit = resolveCurrentFrozenItem(item)
				evaluatedCurrent = true
			}
		}

		claimedHit := verdict.Hit
		if evaluatedCurrent && !notAsked {
			claimedHit = claimedHit || item.Hit ||
				strings.EqualFold(strings.TrimSpace(item.Status), "hit") ||
				(item.Credit != nil && clampCredit(*item.Credit) >= 0.999)
		}
		if claimedHit && spec.Declared != nil {
			checked, matched, detail := CheckDeclaredFieldMatch(*spec.Declared, verdict.Quote)
			if checked && !matched {
				verdict.Status = "miss"
				verdict.Hit = false
				verdict.Credit = 0
				verdict.Evidence = appendEvidence(verdict.Evidence, "客观值不符："+detail)
			}
		}

		if verdict.Hit {
			result.HitCount++
		}
		result.EarnedPoints += verdict.Credit * weight
		if !verdict.Hit && spec.MustHit && verdict.Status != "clarification_needed" {
			label := strings.TrimSpace(spec.Ask)
			if label == "" {
				label = strings.TrimSpace(spec.Expected)
			}
			result.MissedMustHit = append(result.MissedMustHit, label)
		}
		result.ItemResults = append(result.ItemResults, verdict)
	}

	if result.MaxPoints > 0 {
		result.Score = result.EarnedPoints / result.MaxPoints
	}
	if len(result.MissingModelSeqs) > 0 {
		result.Status = FrozenGradingIncompleteOutput
	} else if len(result.ClarificationSeqs) > 0 {
		result.Status = FrozenGradingClarificationNeeded
	}
	if len(clarificationPrompts) > 0 {
		result.ClarificationPrompt = strings.Join(clarificationPrompts, " ")
	} else if len(result.ClarificationSeqs) > 0 {
		result.ClarificationPrompt = "你说的修改具体指哪一项？"
	}
	result.Passed = result.Status == FrozenGradingGraded &&
		len(result.MissedMustHit) == 0 &&
		result.Score >= threshold
	return result, nil
}
