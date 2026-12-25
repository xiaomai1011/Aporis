package guardrail

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type flexString string

type flexStringSlice []string

type flexFloat float64

type flexInt int

type flexBool bool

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

// DeclaredField 是题目或结构化来源已经明确声明归属的字段。
type DeclaredField struct {
	Object string
	Field  string
	Value  string
	Unit   string
	Enum   []string
	Set    []string
}

func (field *DeclaredField) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] != '{' {
		*field = DeclaredField{}
		return nil
	}
	var raw struct {
		Object flexString      `json:"object"`
		Field  flexString      `json:"field"`
		Value  flexString      `json:"value"`
		Unit   flexString      `json:"unit"`
		Enum   flexStringSlice `json:"enum"`
		Set    flexStringSlice `json:"set"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	field.Object = string(raw.Object)
	field.Field = string(raw.Field)
	field.Value = string(raw.Value)
	field.Unit = string(raw.Unit)
	field.Enum = []string(raw.Enum)
	field.Set = []string(raw.Set)
	return nil
}

// StructuredTable 是从 HTML 或 Markdown 中解析出的结构化表格。
type StructuredTable struct {
	Caption string
	Headers []string
	Rows    [][]string
	Format  string
}

// TableFieldBinding 是字段名与表格单元格之间严格按显式表头或键列形成的绑定。
type TableFieldBinding struct {
	TableIndex    int
	Field         string
	Value         string
	RowIndex      int
	ColIndex      int
	MatchedHeader string
}

var (
	numberLexemePattern = regexp.MustCompile(`[+\-−]?(?:(?:\d{1,3}(?:,\d{3})+|\d+)(?:\.\d+)?|\.\d+)(?:[eE][+\-−]?\d+)?%?`)
	pureNumberPattern   = regexp.MustCompile(`^([+\-−]?(?:(?:\d{1,3}(?:,\d{3})+|\d+)(?:\.\d+)?|\.\d+)(?:[eE][+\-−]?\d+)?)(?:[ \t]*(%|[A-Za-z]+))?$`)

	htmlTablePattern   = regexp.MustCompile(`(?is)<table\b[^>]*>(.*?)</table\s*>`)
	htmlCaptionPattern = regexp.MustCompile(`(?is)<caption\b[^>]*>(.*?)</caption\s*>`)
	htmlRowPattern     = regexp.MustCompile(`(?is)<tr\b[^>]*>(.*?)</tr\s*>`)
	htmlCellPattern    = regexp.MustCompile(`(?is)<t([hd])\b[^>]*>(.*?)</t[hd]\s*>`)
	htmlBreakPattern   = regexp.MustCompile(`(?i)<br\s*/?>`)
	htmlCommentPattern = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlAnyTagPattern  = regexp.MustCompile(`(?s)<[^>]*>`)
)

type numericOccurrence struct {
	value  float64
	unit   string
	strict bool
}

func isASCIIAlpha(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isASCIIDigit(r rune) bool {
	return r >= '0' && r <= '9'
}

func isASCIIWordRune(r rune) bool {
	return isASCIIAlpha(r) || isASCIIDigit(r) || r == '_'
}

func startsNumericToken(s string, at int) bool {
	if at >= len(s) {
		return false
	}
	r, size := utf8.DecodeRuneInString(s[at:])
	switch {
	case r == '+' || r == '-' || r == '−':
		return startsUnsignedNumericToken(s, at+size)
	case isASCIIDigit(r):
		return true
	case r == '.':
		return startsUnsignedNumericToken(s, at)
	default:
		return false
	}
}

func startsUnsignedNumericToken(s string, at int) bool {
	if at >= len(s) {
		return false
	}
	r, size := utf8.DecodeRuneInString(s[at:])
	if isASCIIDigit(r) {
		return true
	}
	if r != '.' || at+size >= len(s) {
		return false
	}
	next, _ := utf8.DecodeRuneInString(s[at+size:])
	return isASCIIDigit(next)
}

func scanNumericOccurrences(text string) []numericOccurrence {
	var occurrences []numericOccurrence
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r == '+' || r == '-' || r == '−' {
			if !startsNumericToken(text, i) {
				i += size
				continue
			}
			if i > 0 {
				prev, _ := utf8.DecodeLastRuneInString(text[:i])
				if isASCIIWordRune(prev) || prev == ')' || prev == ']' || prev == '%' {
					i += size
					continue
				}
			}
		} else if !isASCIIDigit(r) && r != '.' {
			i += size
			continue
		}
		if !startsNumericToken(text, i) {
			i += size
			continue
		}

		loc := numberLexemePattern.FindStringIndex(text[i:])
		if loc == nil || loc[0] != 0 {
			i += size
			continue
		}
		tokenEnd := i + loc[1]
		token := text[i:tokenEnd]

		beforeOK := true
		if i > 0 {
			prev, _ := utf8.DecodeLastRuneInString(text[:i])
			if isASCIIWordRune(prev) || prev == '.' {
				beforeOK = false
			}
		}
		if !beforeOK {
			i = tokenEnd
			continue
		}

		hasPercent := strings.HasSuffix(token, "%")
		unit := ""
		attachedUnknown := false
		afterInvalid := false
		if hasPercent {
			unit = "%"
			if tokenEnd < len(text) {
				next, _ := utf8.DecodeRuneInString(text[tokenEnd:])
				if isASCIIWordRune(next) || next == '.' {
					afterInvalid = true
				}
			}
		} else if tokenEnd < len(text) {
			next, _ := utf8.DecodeRuneInString(text[tokenEnd:])
			switch {
			case isASCIIAlpha(next):
				j := tokenEnd
				for j < len(text) {
					rr, rrSize := utf8.DecodeRuneInString(text[j:])
					if !isASCIIAlpha(rr) {
						break
					}
					j += rrSize
				}
				unit = text[tokenEnd:j]
				if _, ok := lookupExplicitUnit(unit); !ok {
					attachedUnknown = true
				}
				if j < len(text) {
					rr, _ := utf8.DecodeRuneInString(text[j:])
					if isASCIIWordRune(rr) || rr == '.' || rr == '%' {
						afterInvalid = true
					}
				}
			case isASCIIDigit(next) || next == '_':
				afterInvalid = true
			case next == '.':
				if _, digit := firstDigitAfterDot(text[tokenEnd:]); digit {
					afterInvalid = true
				}
			default:
				k := tokenEnd
				for k < len(text) && (text[k] == ' ' || text[k] == '\t') {
					k++
				}
				if k > tokenEnd && k < len(text) {
					rr, _ := utf8.DecodeRuneInString(text[k:])
					if isASCIIAlpha(rr) {
						j := k
						for j < len(text) {
							r2, size2 := utf8.DecodeRuneInString(text[j:])
							if !isASCIIAlpha(r2) {
								break
							}
							j += size2
						}
						unit = text[k:j]
					}
				}
			}
		}
		if afterInvalid {
			i = tokenEnd
			continue
		}
		value, ok := parseNumericToken(token)
		if !ok {
			i = tokenEnd
			continue
		}
		occurrences = append(occurrences, numericOccurrence{
			value:  value,
			unit:   unit,
			strict: !attachedUnknown,
		})
		i = tokenEnd
	}
	return occurrences
}

func firstDigitAfterDot(s string) (rune, bool) {
	if len(s) == 0 || s[0] != '.' || len(s) == 1 {
		return 0, false
	}
	r, _ := utf8.DecodeRuneInString(s[1:])
	return r, isASCIIDigit(r)
}

func parseNumericToken(token string) (float64, bool) {
	s := strings.TrimSuffix(strings.TrimSpace(token), "%")
	s = strings.ReplaceAll(s, ",", "")
	s = strings.ReplaceAll(s, "−", "-")
	value, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(value, 0) || math.IsNaN(value) {
		return 0, false
	}
	return value, true
}

// MatchExactNumber 只匹配完整数值词元，不做子串匹配。
func MatchExactNumber(text string, want float64) bool {
	if math.IsNaN(want) || math.IsInf(want, 0) {
		return false
	}
	for _, occurrence := range scanNumericOccurrences(text) {
		if occurrence.strict && occurrence.value == want {
			return true
		}
	}
	return false
}

type explicitUnit struct {
	dimension string
	factor    float64
}

func lookupExplicitUnit(raw string) (explicitUnit, bool) {
	unit := strings.TrimSpace(raw)
	if unit == "" {
		return explicitUnit{dimension: "ratio", factor: 1}, true
	}
	if unit == "%" {
		return explicitUnit{dimension: "ratio", factor: 0.01}, true
	}
	switch strings.ToLower(unit) {
	case "ms":
		return explicitUnit{dimension: "time", factor: 0.001}, true
	case "s":
		return explicitUnit{dimension: "time", factor: 1}, true
	case "min":
		return explicitUnit{dimension: "time", factor: 60}, true
	case "h":
		return explicitUnit{dimension: "time", factor: 3600}, true
	case "mm":
		return explicitUnit{dimension: "length", factor: 0.001}, true
	case "cm":
		return explicitUnit{dimension: "length", factor: 0.01}, true
	case "m":
		return explicitUnit{dimension: "length", factor: 1}, true
	case "km":
		return explicitUnit{dimension: "length", factor: 1000}, true
	case "b":
		return explicitUnit{dimension: "storage", factor: 1}, true
	case "kb":
		return explicitUnit{dimension: "storage", factor: 1000}, true
	case "mb":
		return explicitUnit{dimension: "storage", factor: 1000 * 1000}, true
	case "gb":
		return explicitUnit{dimension: "storage", factor: 1000 * 1000 * 1000}, true
	case "kib":
		return explicitUnit{dimension: "storage", factor: 1024}, true
	case "mib":
		return explicitUnit{dimension: "storage", factor: 1024 * 1024}, true
	case "gib":
		return explicitUnit{dimension: "storage", factor: 1024 * 1024 * 1024}, true
	default:
		return explicitUnit{}, false
	}
}

func explicitValuesEqual(a, b float64) bool {
	scale := math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
	return math.Abs(a-b) <= 1e-12*scale
}

// CompareExplicitUnitValue 仅换算白名单中的标准单位；不支持时返回 (false, false)。
func CompareExplicitUnitValue(gotVal float64, gotUnit string, wantVal float64, wantUnit string) (bool, bool) {
	got, gotOK := lookupExplicitUnit(gotUnit)
	want, wantOK := lookupExplicitUnit(wantUnit)
	if !gotOK || !wantOK || got.dimension != want.dimension {
		return false, false
	}
	normalizedGot := gotVal * got.factor
	normalizedWant := wantVal * want.factor
	return true, explicitValuesEqual(normalizedGot, normalizedWant)
}

func parseDeclaredNumber(declared DeclaredField) (float64, string, bool) {
	valueText := strings.TrimSpace(declared.Value)
	if valueText == "" {
		return 0, "", false
	}
	match := pureNumberPattern.FindStringSubmatch(valueText)
	if match == nil {
		return 0, "", false
	}
	value, ok := parseNumericToken(match[1])
	if !ok {
		return 0, "", false
	}
	embeddedUnit := strings.TrimSpace(match[2])
	declaredUnit := strings.TrimSpace(declared.Unit)
	if embeddedUnit != "" && declaredUnit != "" && !strings.EqualFold(embeddedUnit, declaredUnit) {
		return 0, "", false
	}
	unit := declaredUnit
	if unit == "" {
		unit = embeddedUnit
	}
	if _, ok := lookupExplicitUnit(unit); !ok {
		return 0, "", false
	}
	return value, unit, true
}

func containsDeclaredValue(candidate, value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	if match := pureNumberPattern.FindStringSubmatch(value); match != nil {
		if strings.TrimSpace(match[2]) == "" {
			number, ok := parseNumericToken(match[1])
			return ok && MatchExactNumber(candidate, number)
		}
	}
	haystack := strings.ToLower(candidate)
	needle := strings.ToLower(value)
	for from := 0; from <= len(haystack)-len(needle); {
		idx := strings.Index(haystack[from:], needle)
		if idx < 0 {
			return false
		}
		start := from + idx
		end := start + len(needle)
		first, _ := utf8.DecodeRuneInString(needle)
		last, _ := utf8.DecodeLastRuneInString(needle)
		leftOK := true
		rightOK := true
		if isASCIIWordRune(first) && start > 0 {
			prev, _ := utf8.DecodeLastRuneInString(haystack[:start])
			leftOK = !isASCIIWordRune(prev)
		}
		if isASCIIWordRune(last) && end < len(haystack) {
			next, _ := utf8.DecodeRuneInString(haystack[end:])
			rightOK = !isASCIIWordRune(next)
		}
		if leftOK && rightOK {
			return true
		}
		from = start + 1
	}
	return false
}

func declaredFieldLabel(declared DeclaredField) string {
	object := strings.TrimSpace(declared.Object)
	field := strings.TrimSpace(declared.Field)
	switch {
	case object != "" && field != "":
		return object + "." + field
	case field != "":
		return field
	case object != "":
		return object
	default:
		return "declared_field"
	}
}

// CheckDeclaredFieldMatch 只校验已声明的纯数值/单位、枚举或集合；其余情况交还模型判断。
func CheckDeclaredFieldMatch(declared DeclaredField, candidate string) (checked bool, matched bool, detail string) {
	label := declaredFieldLabel(declared)
	enumMatched := false
	if len(declared.Enum) > 0 {
		checked = true
		for _, allowed := range declared.Enum {
			if containsDeclaredValue(candidate, allowed) {
				enumMatched = true
				break
			}
		}
		if !enumMatched {
			return true, false, fmt.Sprintf("%s 未包含任何已声明枚举值", label)
		}
		if len(declared.Set) == 0 {
			return true, true, fmt.Sprintf("%s 命中已声明枚举值", label)
		}
	}
	if len(declared.Set) > 0 {
		checked = true
		var missing []string
		for _, required := range declared.Set {
			if strings.TrimSpace(required) == "" || !containsDeclaredValue(candidate, required) {
				missing = append(missing, strings.TrimSpace(required))
			}
		}
		if len(missing) > 0 {
			return true, false, fmt.Sprintf("%s 缺少已声明集合成员: %s", label, strings.Join(missing, ", "))
		}
		if enumMatched || len(declared.Enum) == 0 {
			return true, true, fmt.Sprintf("%s 完整包含已声明集合", label)
		}
	}

	wantValue, wantUnit, ok := parseDeclaredNumber(declared)
	if !ok {
		return false, false, fmt.Sprintf("%s 不是可有限校验的纯数值或枚举/集合", label)
	}
	checked = true
	occurrences := scanNumericOccurrences(candidate)
	if wantUnit == "" {
		for _, occurrence := range occurrences {
			if occurrence.strict && occurrence.value == wantValue {
				return true, true, fmt.Sprintf("%s 完整匹配数值 %s", label, declared.Value)
			}
		}
		return true, false, fmt.Sprintf("%s 未找到完整数值 %s", label, declared.Value)
	}

	if len(occurrences) == 0 {
		return true, false, fmt.Sprintf("%s 未找到可比较数值", label)
	}
	sawMismatch := false
	sawUnverified := false
	for _, occurrence := range occurrences {
		if !occurrence.strict || occurrence.unit == "" {
			sawUnverified = true
			continue
		}
		supported, equal := CompareExplicitUnitValue(occurrence.value, occurrence.unit, wantValue, wantUnit)
		if !supported {
			sawUnverified = true
			continue
		}
		if equal {
			return true, true, fmt.Sprintf("%s 与显式单位换算结果一致", label)
		}
		sawMismatch = true
	}
	if sawMismatch && !sawUnverified {
		return true, false, fmt.Sprintf("%s 的数值或显式单位与声明不符", label)
	}
	if sawUnverified {
		return false, false, fmt.Sprintf("%s 缺少可比较的显式标准单位", label)
	}
	return true, false, fmt.Sprintf("%s 的数值或显式单位与声明不符", label)
}

type positionedTable struct {
	pos   int
	table StructuredTable
}

func cleanHTMLCellText(text string) string {
	text = htmlCommentPattern.ReplaceAllString(text, " ")
	text = htmlBreakPattern.ReplaceAllString(text, " ")
	text = htmlAnyTagPattern.ReplaceAllString(text, " ")
	text = html.UnescapeString(text)
	return strings.Join(strings.Fields(text), " ")
}

func parseHTMLTable(inner string) StructuredTable {
	table := StructuredTable{Format: "html"}
	if match := htmlCaptionPattern.FindStringSubmatch(inner); match != nil {
		table.Caption = cleanHTMLCellText(match[1])
	}
	for _, rowMatch := range htmlRowPattern.FindAllStringSubmatch(inner, -1) {
		cellMatches := htmlCellPattern.FindAllStringSubmatch(rowMatch[1], -1)
		if len(cellMatches) == 0 {
			continue
		}
		row := make([]string, 0, len(cellMatches))
		allHeaderCells := true
		for _, cellMatch := range cellMatches {
			if strings.ToLower(cellMatch[1]) != "h" {
				allHeaderCells = false
			}
			row = append(row, cleanHTMLCellText(cellMatch[2]))
		}
		if allHeaderCells && len(table.Headers) == 0 {
			table.Headers = row
			continue
		}
		table.Rows = append(table.Rows, row)
	}
	return table
}

func splitMarkdownPipeRow(line string) ([]string, bool) {
	s := strings.TrimSpace(line)
	if !strings.Contains(s, "|") {
		return nil, false
	}
	var cells []string
	var current strings.Builder
	escaped := false
	for _, r := range s {
		if escaped {
			if r != '|' {
				current.WriteRune('\\')
			}
			current.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		if r == '|' {
			cells = append(cells, strings.TrimSpace(current.String()))
			current.Reset()
			continue
		}
		current.WriteRune(r)
	}
	if escaped {
		current.WriteRune('\\')
	}
	cells = append(cells, strings.TrimSpace(current.String()))
	if strings.HasPrefix(s, "|") && len(cells) > 0 && cells[0] == "" {
		cells = cells[1:]
	}
	if strings.HasSuffix(s, "|") && len(cells) > 0 && cells[len(cells)-1] == "" {
		cells = cells[:len(cells)-1]
	}
	return cells, len(cells) > 0
}

func isMarkdownSeparator(cells []string) bool {
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		c := strings.TrimSpace(cell)
		if strings.HasPrefix(c, ":") {
			c = c[1:]
		}
		if strings.HasSuffix(c, ":") {
			c = c[:len(c)-1]
		}
		if len(c) < 3 {
			return false
		}
		for _, r := range c {
			if r != '-' {
				return false
			}
		}
	}
	return true
}

func allEmptyCells(cells []string) bool {
	for _, cell := range cells {
		if strings.TrimSpace(cell) != "" {
			return false
		}
	}
	return true
}

func parseMarkdownTables(body string) []positionedTable {
	lines := strings.Split(body, "\n")
	starts := make([]int, len(lines))
	offset := 0
	for i, line := range lines {
		starts[i] = offset
		offset += len(line) + 1
	}
	var tables []positionedTable
	inFence := false
	for i := 0; i < len(lines); {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			i++
			continue
		}
		if inFence {
			i++
			continue
		}
		header, headerOK := splitMarkdownPipeRow(lines[i])
		if !headerOK || allEmptyCells(header) {
			i++
			continue
		}
		if i+1 < len(lines) {
			separator, sepOK := splitMarkdownPipeRow(lines[i+1])
			if sepOK && len(separator) == len(header) && isMarkdownSeparator(separator) {
				rows := make([][]string, 0)
				j := i + 2
				for ; j < len(lines); j++ {
					row, ok := splitMarkdownPipeRow(lines[j])
					if !ok {
						break
					}
					rows = append(rows, row)
				}
				tables = append(tables, positionedTable{
					pos: starts[i],
					table: StructuredTable{
						Headers: header,
						Rows:    rows,
						Format:  "markdown",
					},
				})
				i = j
				continue
			}
		}
		if len(header) == 2 {
			rows := [][]string{header}
			j := i + 1
			for ; j < len(lines); j++ {
				row, ok := splitMarkdownPipeRow(lines[j])
				if !ok || len(row) != 2 {
					break
				}
				rows = append(rows, row)
			}
			tables = append(tables, positionedTable{
				pos: starts[i],
				table: StructuredTable{
					Rows:   rows,
					Format: "markdown",
				},
			})
			i = j
			continue
		}
		i++
	}
	return tables
}

// ParseStructuredTables 解析 HTML 与 Markdown 中有明确结构的表格。
func ParseStructuredTables(body string) []StructuredTable {
	if strings.TrimSpace(body) == "" {
		return nil
	}
	body = strings.ReplaceAll(body, "\r\n", "\n")
	var found []positionedTable
	for _, match := range htmlTablePattern.FindAllStringSubmatchIndex(body, -1) {
		inner := body[match[2]:match[3]]
		table := parseHTMLTable(inner)
		if len(table.Headers) == 0 && len(table.Rows) == 0 {
			continue
		}
		found = append(found, positionedTable{pos: match[0], table: table})
	}
	found = append(found, parseMarkdownTables(body)...)
	sort.SliceStable(found, func(i, j int) bool { return found[i].pos < found[j].pos })
	out := make([]StructuredTable, 0, len(found))
	for _, item := range found {
		out = append(out, item.table)
	}
	return out
}

// BindTableField 仅按显式表头或两列键值表的键列绑定字段。
func BindTableField(tables []StructuredTable, fieldName string) []TableFieldBinding {
	want := strings.TrimSpace(fieldName)
	if want == "" {
		return nil
	}
	var bindings []TableFieldBinding
	for tableIndex, table := range tables {
		headerMatched := false
		for colIndex, header := range table.Headers {
			if !strings.EqualFold(strings.TrimSpace(header), want) {
				continue
			}
			headerMatched = true
			for rowIndex, row := range table.Rows {
				if colIndex >= len(row) {
					continue
				}
				bindings = append(bindings, TableFieldBinding{
					TableIndex:    tableIndex,
					Field:         want,
					Value:         strings.TrimSpace(row[colIndex]),
					RowIndex:      rowIndex,
					ColIndex:      colIndex,
					MatchedHeader: strings.TrimSpace(header),
				})
			}
		}
		if headerMatched {
			continue
		}
		for rowIndex, row := range table.Rows {
			if len(row) != 2 || !strings.EqualFold(strings.TrimSpace(row[0]), want) {
				continue
			}
			bindings = append(bindings, TableFieldBinding{
				TableIndex:    tableIndex,
				Field:         want,
				Value:         strings.TrimSpace(row[1]),
				RowIndex:      rowIndex,
				ColIndex:      1,
				MatchedHeader: strings.TrimSpace(row[0]),
			})
		}
	}
	return bindings
}

func bindingsSatisfyDeclared(declared DeclaredField, bindings []TableFieldBinding) bool {
	for _, binding := range bindings {
		checked, matched, _ := CheckDeclaredFieldMatch(declared, binding.Value)
		if checked && matched {
			return true
		}
	}
	return false
}

// ValidateDeclaredFieldsAgainstTables 检查已声明字段与结构化表格绑定值是否一致或发生对调。
func ValidateDeclaredFieldsAgainstTables(declared []DeclaredField, tables []StructuredTable) CheckResult {
	var res CheckResult
	add := func(rule, detail string) {
		res.Violations = append(res.Violations, Violation{Rule: rule, Layer: layer1, Detail: detail})
	}
	if len(declared) == 0 {
		res.Allowed = true
		return res
	}

	bindings := make([][]TableFieldBinding, len(declared))
	mismatched := make([]bool, len(declared))
	details := make([]string, len(declared))
	for i, field := range declared {
		bindings[i] = BindTableField(tables, field.Field)
		if len(bindings[i]) == 0 {
			mismatched[i] = true
			details[i] = fmt.Sprintf("%s 未在结构化表格中绑定到任何字段", declaredFieldLabel(field))
			continue
		}
		for _, binding := range bindings[i] {
			checked, matched, detail := CheckDeclaredFieldMatch(field, binding.Value)
			if checked && !matched {
				mismatched[i] = true
				details[i] = fmt.Sprintf("%s: %s（表格值 %q）", declaredFieldLabel(field), detail, binding.Value)
			}
		}
	}

	swapped := make([]bool, len(declared))
	for i := 0; i < len(declared); i++ {
		if !mismatched[i] || len(bindings[i]) == 0 {
			continue
		}
		for j := i + 1; j < len(declared); j++ {
			if !mismatched[j] || len(bindings[j]) == 0 {
				continue
			}
			if bindingsSatisfyDeclared(declared[i], bindings[j]) &&
				bindingsSatisfyDeclared(declared[j], bindings[i]) {
				swapped[i], swapped[j] = true, true
				add("field_swapped", fmt.Sprintf("%s 与 %s 的声明值在表格中发生字段对调",
					declaredFieldLabel(declared[i]), declaredFieldLabel(declared[j])))
			}
		}
	}
	for i := range declared {
		if mismatched[i] && !swapped[i] {
			add("field_value_mismatch", details[i])
		}
	}
	res.Allowed = len(res.Violations) == 0
	return res
}
