package pedagogy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/xiaomai1011/Aporis/core/guardrail"
	"github.com/xiaomai1011/Aporis/core/memory"
)

type flexString string

type flexStringSlice []string

type flexFloat float64

type flexInt int

type flexBool bool

type blindSolvePayload struct {
	IndependentAnswer  flexString      `json:"independent_answer"`
	Ambiguous          flexBool        `json:"ambiguous"`
	MissingConditions  flexStringSlice `json:"missing_conditions"`
	AlternativeMethods flexStringSlice `json:"alternative_methods"`
	Notes              flexString      `json:"notes"`
}

func decodeFlexJSON(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func flexJSONValueText(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case json.Number:
		return typed.String()
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(typed), 'f', -1, 32)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case bool:
		return strconv.FormatBool(typed)
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			if text := strings.TrimSpace(flexJSONValueText(item)); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "；")
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			if text := strings.TrimSpace(flexJSONValueText(typed[key])); text != "" {
				parts = append(parts, key+"："+text)
			}
		}
		return strings.Join(parts, "；")
	default:
		encoded, err := json.Marshal(typed)
		if err == nil {
			return string(encoded)
		}
		return fmt.Sprint(typed)
	}
}

func unwrapFlexScalar(value any) any {
	if items, ok := value.([]any); ok && len(items) == 1 {
		return items[0]
	}
	return value
}

func (value *flexString) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*value = ""
		return nil
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return err
		}
		*value = flexString(text)
		return nil
	}
	decoded, err := decodeFlexJSON(trimmed)
	if err != nil {
		return err
	}
	*value = flexString(flexJSONValueText(decoded))
	return nil
}

func (value *flexStringSlice) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*value = nil
		return nil
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return err
		}
		text = strings.TrimSpace(text)
		if text == "" {
			*value = nil
		} else {
			*value = []string{text}
		}
		return nil
	}
	decoded, err := decodeFlexJSON(trimmed)
	if err != nil {
		return err
	}
	if items, ok := decoded.([]any); ok {
		result := make([]string, 0, len(items))
		for _, item := range items {
			if text := strings.TrimSpace(flexJSONValueText(item)); text != "" {
				result = append(result, text)
			}
		}
		if len(result) == 0 {
			*value = nil
		} else {
			*value = result
		}
		return nil
	}
	text := strings.TrimSpace(flexJSONValueText(decoded))
	if text == "" {
		*value = nil
	} else {
		*value = []string{text}
	}
	return nil
}

func (value *flexFloat) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*value = 0
		return nil
	}
	decoded, err := decodeFlexJSON(trimmed)
	if err != nil {
		return err
	}
	decoded = unwrapFlexScalar(decoded)
	switch typed := decoded.(type) {
	case nil:
		*value = 0
		return nil
	case json.Number:
		number, parseErr := strconv.ParseFloat(typed.String(), 64)
		if parseErr != nil {
			return parseErr
		}
		*value = flexFloat(number)
		return nil
	case string:
		text := strings.TrimSpace(typed)
		if text == "" {
			*value = 0
			return nil
		}
		number, parseErr := strconv.ParseFloat(text, 64)
		if parseErr != nil {
			return parseErr
		}
		*value = flexFloat(number)
		return nil
	default:
		return fmt.Errorf("无法把 %T 解析为数字", decoded)
	}
}

func (value *flexInt) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*value = 0
		return nil
	}
	decoded, err := decodeFlexJSON(trimmed)
	if err != nil {
		return err
	}
	decoded = unwrapFlexScalar(decoded)
	var text string
	switch typed := decoded.(type) {
	case nil:
		*value = 0
		return nil
	case json.Number:
		text = typed.String()
	case string:
		text = strings.TrimSpace(typed)
		if text == "" {
			*value = 0
			return nil
		}
	default:
		return fmt.Errorf("无法把 %T 解析为整数", decoded)
	}
	number, parseErr := strconv.ParseFloat(text, 64)
	if parseErr != nil || math.Trunc(number) != number {
		if parseErr == nil {
			parseErr = fmt.Errorf("数字 %q 不是整数", text)
		}
		return parseErr
	}
	*value = flexInt(int(number))
	return nil
}

func (value *flexBool) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*value = false
		return nil
	}
	decoded, err := decodeFlexJSON(trimmed)
	if err != nil {
		return err
	}
	decoded = unwrapFlexScalar(decoded)
	switch typed := decoded.(type) {
	case nil:
		*value = false
		return nil
	case bool:
		*value = flexBool(typed)
		return nil
	case json.Number:
		number, parseErr := strconv.ParseFloat(typed.String(), 64)
		if parseErr != nil {
			return parseErr
		}
		switch number {
		case 0:
			*value = false
			return nil
		case 1:
			*value = true
			return nil
		default:
			return fmt.Errorf("无法把数字 %q 解析为布尔值", typed.String())
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "", "false", "0":
			*value = false
			return nil
		case "true", "1":
			*value = true
			return nil
		default:
			return fmt.Errorf("无法把 %q 解析为布尔值", typed)
		}
	default:
		return fmt.Errorf("无法把 %T 解析为布尔值", decoded)
	}
}

func (item *FrozenCheckItem) UnmarshalJSON(data []byte) error {
	var raw struct {
		Seq      flexInt                  `json:"seq"`
		Ask      flexString               `json:"ask"`
		Expected flexString               `json:"expected"`
		Weight   flexFloat                `json:"weight"`
		MustHit  flexBool                 `json:"must_hit"`
		TargetID flexString               `json:"target_id"`
		Declared *guardrail.DeclaredField `json:"declared"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	item.Seq = int(raw.Seq)
	item.Ask = string(raw.Ask)
	item.Expected = string(raw.Expected)
	item.Weight = float64(raw.Weight)
	item.MustHit = bool(raw.MustHit)
	item.TargetID = string(raw.TargetID)
	if raw.Declared != nil && !declaredFieldIsEmpty(*raw.Declared) {
		item.Declared = raw.Declared
	} else {
		item.Declared = nil
	}
	return nil
}

func (intent *DiscriminativeIntent) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] != '{' {
		*intent = DiscriminativeIntent{}
		return nil
	}
	var raw struct {
		HypothesisID       flexString `json:"hypothesis_id"`
		HypothesisDesc     flexString `json:"hypothesis_desc"`
		PreservedSkill     flexString `json:"preserved_skill"`
		ChangedCondition   flexString `json:"changed_condition"`
		CorrectPrediction  flexString `json:"correct_prediction"`
		OldErrorPrediction flexString `json:"old_error_prediction"`
		ObservableDiff     flexString `json:"observable_diff"`
		ChangeKind         flexString `json:"change_kind"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	intent.HypothesisID = string(raw.HypothesisID)
	intent.HypothesisDesc = string(raw.HypothesisDesc)
	intent.PreservedSkill = string(raw.PreservedSkill)
	intent.ChangedCondition = string(raw.ChangedCondition)
	intent.CorrectPrediction = string(raw.CorrectPrediction)
	intent.OldErrorPrediction = string(raw.OldErrorPrediction)
	intent.ObservableDiff = string(raw.ObservableDiff)
	intent.ChangeKind = string(raw.ChangeKind)
	return nil
}

func (payload *generatedSnapshotPayload) UnmarshalJSON(data []byte) error {
	var raw struct {
		Question                flexString                `json:"question"`
		QuestionType            flexString                `json:"question_type"`
		PublicRequirements      flexString                `json:"public_requirements"`
		CheckItems              []FrozenCheckItem         `json:"check_items"`
		MaxScore                flexFloat                 `json:"max_score"`
		ItemOrigin              flexString                `json:"item_origin"`
		SourceCitation          flexString                `json:"source_citation"`
		OriginalLocator         flexString                `json:"original_locator"`
		OriginalQuestionNo      flexString                `json:"original_question_no"`
		PracticeAssumptions     flexString                `json:"practice_assumptions"`
		ExpectedSolution        flexString                `json:"expected_solution"`
		DeclaredFields          []guardrail.DeclaredField `json:"declared_fields"`
		TaskType                flexString                `json:"task_type"`
		DiscriminativeIntent    *DiscriminativeIntent     `json:"discriminative_intent"`
		DiagnosticProbeQuestion flexString                `json:"diagnostic_probe_question"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	payload.Question = string(raw.Question)
	payload.QuestionType = string(raw.QuestionType)
	payload.PublicRequirements = string(raw.PublicRequirements)
	payload.CheckItems = raw.CheckItems
	payload.MaxScore = float64(raw.MaxScore)
	payload.ItemOrigin = memory.ItemOrigin(raw.ItemOrigin)
	payload.SourceCitation = string(raw.SourceCitation)
	payload.OriginalLocator = string(raw.OriginalLocator)
	payload.OriginalQuestionNo = string(raw.OriginalQuestionNo)
	payload.PracticeAssumptions = string(raw.PracticeAssumptions)
	payload.ExpectedSolution = string(raw.ExpectedSolution)
	payload.DeclaredFields = payload.DeclaredFields[:0]
	for _, field := range raw.DeclaredFields {
		if !declaredFieldIsEmpty(field) {
			payload.DeclaredFields = append(payload.DeclaredFields, field)
		}
	}
	payload.TaskType = memory.TaskType(raw.TaskType)
	payload.DiscriminativeIntent = raw.DiscriminativeIntent
	payload.DiagnosticProbeQuestion = string(raw.DiagnosticProbeQuestion)
	return nil
}

func declaredFieldIsEmpty(field guardrail.DeclaredField) bool {
	return strings.TrimSpace(field.Object) == "" &&
		strings.TrimSpace(field.Field) == "" &&
		strings.TrimSpace(field.Value) == "" &&
		strings.TrimSpace(field.Unit) == "" &&
		len(field.Enum) == 0 &&
		len(field.Set) == 0
}

func (payload *explainTargetPayload) UnmarshalJSON(data []byte) error {
	var raw struct {
		CanDo       flexString `json:"can_do"`
		Explanation flexString `json:"explanation"`
		Example     flexString `json:"example"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	payload.CanDo = string(raw.CanDo)
	payload.Explanation = string(raw.Explanation)
	payload.Example = string(raw.Example)
	return nil
}

func (item *storedVerdictItem) UnmarshalJSON(data []byte) error {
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

func (payload *appealReviewPayload) UnmarshalJSON(data []byte) error {
	var raw struct {
		Decision       *flexString          `json:"decision"`
		Rationale      *flexString          `json:"rationale"`
		Items          *[]storedVerdictItem `json:"items"`
		ItemVoidReason *flexString          `json:"item_void_reason"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw.Decision != nil {
		payload.Decision = string(*raw.Decision)
	}
	if raw.Rationale != nil {
		payload.Rationale = string(*raw.Rationale)
	}
	if raw.Items != nil {
		payload.Items = *raw.Items
	}
	if raw.ItemVoidReason != nil {
		payload.ItemVoidReason = string(*raw.ItemVoidReason)
	}
	return nil
}
