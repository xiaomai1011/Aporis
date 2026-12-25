package pedagogy

import (
	"encoding/json"
	"strings"

	"github.com/xiaomai1011/Aporis/core/memory"
)

// studyNoteMarker is written by the model on its own line after the visible
// Markdown lesson. Everything after it is an optional note payload and never
// reaches the learner's stream.
const studyNoteMarker = "<!--aporis:study-note-->"

// splitStudyMarked extracts the visible Markdown body and the optional
// annotation after a standalone marker line. Marker-like lines inside fenced
// code blocks are treated as ordinary lesson content.
func splitStudyMarked(raw string) (string, string, bool) {
	inFence := false
	for i := 0; i <= len(raw); {
		lineEnd := len(raw)
		next := len(raw) + 1
		if j := strings.IndexByte(raw[i:], '\n'); j >= 0 {
			lineEnd = i + j
			next = lineEnd + 1
		}
		line := strings.TrimSuffix(raw[i:lineEnd], "\r")
		trimmedLeft := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(trimmedLeft, "```") || strings.HasPrefix(trimmedLeft, "~~~") {
			inFence = !inFence
		} else if !inFence {
			trimmed := strings.TrimSpace(line)
			if trimmed == studyNoteMarker {
				body := strings.TrimSpace(raw[:i])
				annotation := ""
				if next <= len(raw) {
					annotation = strings.TrimSpace(raw[next:])
				}
				return body, annotation, true
			}
			if strings.HasPrefix(trimmed, studyNoteMarker) {
				rest := strings.TrimSpace(strings.TrimPrefix(trimmed, studyNoteMarker))
				if rest == "" || strings.HasPrefix(rest, "{") {
					return strings.TrimSpace(raw[:i]), strings.TrimSpace(raw[i+strings.Index(line, studyNoteMarker)+len(studyNoteMarker):]), true
				}
			}
		}
		if next > len(raw) {
			break
		}
		i = next
	}
	return "", "", false
}

// parseStudyOutput understands the new Markdown+marker format, legacy JSON
// recordings, and plain-text responses. Optional note failures never remove
// the visible lesson.
func parseStudyOutput(raw, question string) (string, memory.StudyNote) {
	trimmed := strings.TrimSpace(raw)
	if body, annotation, ok := splitStudyMarked(trimmed); ok {
		note := parseStudyAnnotation(annotation, body, question)
		return body, note
	}
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "```json") {
		return trimmed, memory.StudyNote{Later: explicitReviewRequest(question)}
	}
	obj, err := extractFirstJSONObject(trimmed)
	if err != nil {
		if strings.Contains(trimmed, `"reply"`) {
			return "", memory.StudyNote{}
		}
		return trimmed, memory.StudyNote{Later: explicitReviewRequest(question)}
	}
	fields := extractStudyJSONFields(obj)
	if _, ok := fields["reply"]; !ok {
		return trimmed, memory.StudyNote{Later: explicitReviewRequest(question)}
	}
	reply := strings.TrimSpace(fields["reply"])
	return reply, normalizeStudyNote(reply, question, fields["attempt"], fields["later"], fields["explanation"])
}

func parseStudyAnnotation(annotation, reply, question string) memory.StudyNote {
	if strings.TrimSpace(annotation) == "" {
		return normalizeStudyNote(reply, question, "", "", "")
	}
	obj, err := extractFirstJSONObject(annotation)
	if err != nil {
		return normalizeStudyNote(reply, question, "", "", "")
	}
	fields := extractStudyJSONFields(obj)
	return normalizeStudyNote(reply, question, fields["attempt"], fields["later"], fields["explanation"])
}

func normalizeStudyNote(reply, question, attempt, later, explanation string) memory.StudyNote {
	var note memory.StudyNote
	quote := func(source, fragment string) string {
		fragment = strings.TrimSpace(fragment)
		if utf8RuneCount(fragment) > 90 || !strings.Contains(source, fragment) {
			return ""
		}
		return fragment
	}
	note.Attempt = quote(question, attempt)
	if strings.HasSuffix(note.Attempt, "？") || strings.HasSuffix(note.Attempt, "?") {
		note.Attempt = ""
	}
	note.Later = quote(question, later)
	if note.Later != "" && (explicitReviewRequest(question) == "" || !explicitLaterIntent(note.Later) || negatesLater(note.Later)) {
		note.Later = ""
	}
	if note.Later == "" {
		note.Later = explicitReviewRequest(question)
	}
	note.Explanation = quote(reply, explanation)
	return note
}

func utf8RuneCount(s string) int {
	return len([]rune(s))
}

// extractStudyJSONFields reads top-level string fields tolerantly. Strict JSON
// tokens are decoded normally; a malformed token falls back to preserving
// backslashes (such as Windows paths) while still unescaping quotes.
func extractStudyJSONFields(obj string) map[string]string {
	fields := map[string]string{}
	start := strings.IndexByte(obj, '{')
	if start < 0 {
		return fields
	}
	i := start + 1
	for i < len(obj) {
		for i < len(obj) && (obj[i] == ' ' || obj[i] == '\t' || obj[i] == '\r' || obj[i] == '\n' || obj[i] == ',') {
			i++
		}
		if i >= len(obj) || obj[i] == '}' {
			break
		}
		if obj[i] != '"' {
			i++
			continue
		}
		keyToken, next, ok := scanJSONStringToken(obj, i)
		if !ok {
			break
		}
		key := decodeTolerantJSONString(keyToken)
		i = next
		for i < len(obj) && (obj[i] == ' ' || obj[i] == '\t' || obj[i] == '\r' || obj[i] == '\n') {
			i++
		}
		if i >= len(obj) || obj[i] != ':' {
			continue
		}
		i++
		for i < len(obj) && (obj[i] == ' ' || obj[i] == '\t' || obj[i] == '\r' || obj[i] == '\n') {
			i++
		}
		if i >= len(obj) {
			break
		}
		if obj[i] == '"' {
			valToken, after, ok := scanJSONStringToken(obj, i)
			if !ok {
				break
			}
			fields[key] = decodeTolerantJSONString(valToken)
			i = after
			continue
		}
		// Skip non-string values (false, null, arrays, objects).
		i = skipJSONValue(obj, i)
	}
	return fields
}

func scanJSONStringToken(s string, start int) (string, int, bool) {
	if start >= len(s) || s[start] != '"' {
		return "", start, false
	}
	escaped := false
	for i := start + 1; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == '"' {
			return s[start : i+1], i + 1, true
		}
	}
	return "", start, false
}

func decodeTolerantJSONString(token string) string {
	if len(token) < 2 || token[0] != '"' || token[len(token)-1] != '"' {
		return ""
	}
	var strict string
	if json.Unmarshal([]byte(token), &strict) == nil {
		return strict
	}
	inner := token[1 : len(token)-1]
	var b strings.Builder
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if c != '\\' || i+1 >= len(inner) {
			b.WriteByte(c)
			continue
		}
		next := inner[i+1]
		switch next {
		case '"':
			b.WriteByte('"')
			i++
		case '\\':
			b.WriteByte('\\')
			i++
		default:
			// Preserve malformed or path-like escape sequences literally.
			b.WriteByte('\\')
		}
	}
	return b.String()
}

func skipJSONValue(s string, i int) int {
	depth := 0
	inString := false
	escaped := false
	for i < len(s) {
		c := s[i]
		if inString {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			i++
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{', '[':
			depth++
		case '}', ']':
			if depth == 0 {
				return i
			}
			depth--
			if depth == 0 {
				return i + 1
			}
		case ',':
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return i
}

type studyStreamPhase int

const (
	studyPhaseBody studyStreamPhase = iota
	studyPhaseNote
)

// studyStreamFilter forwards only visible lesson Markdown. It holds a line
// only while it could still become the standalone note marker, so normal text
// streams immediately and markers split across chunks never leak.
type studyStreamFilter struct {
	prefix      string
	started     bool
	phase       studyStreamPhase
	inFence     bool
	atLineStart bool
	line        []rune
	fencePrefix []rune
	emitted     strings.Builder
	finished    bool
}

func newStudyStreamFilter() *studyStreamFilter {
	return &studyStreamFilter{atLineStart: true}
}

func (f *studyStreamFilter) Write(delta string) string {
	// Old recordings wrap the reply and private annotations together.
	// Buffer only a possible legacy wrapper. Regular Markdown streams at once.
	if !f.started {
		f.prefix += delta
		head := strings.TrimSpace(f.prefix)
		const fence = "```json"
		if strings.HasPrefix(fence, head) {
			return ""
		}
		head = strings.TrimSpace(strings.TrimPrefix(head, fence))
		if strings.HasPrefix(head, "{") {
			key := strings.TrimSpace(head[1:])
			for _, field := range []string{`"reply"`, `"attempt"`, `"later"`, `"explanation"`} {
				if strings.HasPrefix(field, key) || strings.HasPrefix(key, field) {
					return ""
				}
			}
		}
		delta, f.prefix, f.started = f.prefix, "", true
	}
	var out strings.Builder
	for _, r := range delta {
		if f.phase == studyPhaseNote || f.finished {
			continue
		}
		if !f.atLineStart || f.inFence {
			f.writeBodyRune(r, &out)
			continue
		}
		if r == '\n' {
			f.finishCandidateLine(&out)
			continue
		}
		f.line = append(f.line, r)
		content := strings.TrimLeft(string(f.line), " \t")
		if content == "" || strings.HasPrefix(studyNoteMarker, content) {
			continue
		}
		if strings.HasPrefix(content, studyNoteMarker) {
			rest := content[len(studyNoteMarker):]
			if rest == "" || strings.Trim(rest, " \t\r") == "" {
				continue
			}
			if strings.HasPrefix(strings.TrimSpace(rest), "{") {
				f.line = f.line[:0]
				f.phase = studyPhaseNote
				continue
			}
		}
		text := string(f.line)
		f.line = f.line[:0]
		out.WriteString(text)
		f.emitted.WriteString(text)
		f.fencePrefix = appendFencePrefix(nil, text)
		f.atLineStart = false
	}
	return out.String()
}

func (f *studyStreamFilter) finishCandidateLine(out *strings.Builder) {
	trimmed := strings.TrimSpace(string(f.line))
	if trimmed == studyNoteMarker {
		f.line = f.line[:0]
		f.phase = studyPhaseNote
		return
	}
	text := string(f.line)
	f.line = f.line[:0]
	out.WriteString(text)
	out.WriteByte('\n')
	f.emitted.WriteString(text)
	f.emitted.WriteByte('\n')
	f.updateFenceFromLine(text)
	// Stay at line start for the next line.
}

func (f *studyStreamFilter) writeBodyRune(r rune, out *strings.Builder) {
	out.WriteRune(r)
	f.emitted.WriteRune(r)
	if r == '\n' {
		f.updateFenceFromLine(string(f.fencePrefix))
		f.fencePrefix = f.fencePrefix[:0]
		f.atLineStart = true
		return
	}
	f.atLineStart = false
	if len(f.fencePrefix) < 16 {
		f.fencePrefix = append(f.fencePrefix, r)
	}
}

func appendFencePrefix(dst []rune, text string) []rune {
	for _, r := range text {
		if len(dst) >= 16 {
			break
		}
		dst = append(dst, r)
	}
	return dst
}

func (f *studyStreamFilter) updateFenceFromLine(line string) {
	trimmed := strings.TrimLeft(line, " \t")
	if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
		f.inFence = !f.inFence
	}
}

// Finish releases any held line that never became a marker. A complete marker
// at end of stream is dropped.
func (f *studyStreamFilter) Finish() string {
	if f.finished {
		return ""
	}
	f.finished = true
	if !f.started {
		body, _ := parseStudyOutput(f.prefix, "")
		f.emitted.WriteString(body)
		return body
	}
	if f.phase == studyPhaseNote {
		return ""
	}
	if f.atLineStart && !f.inFence && len(f.line) > 0 {
		trimmed := strings.TrimSpace(string(f.line))
		text := string(f.line)
		f.line = f.line[:0]
		if trimmed == studyNoteMarker {
			return ""
		}
		f.emitted.WriteString(text)
		return text
	}
	f.line = f.line[:0]
	return ""
}

func (f *studyStreamFilter) Emitted() string {
	return f.emitted.String()
}
