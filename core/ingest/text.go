package ingest

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

type lineRef struct {
	no   int
	text string
}

type piece struct {
	content   string
	startLine int
	endLine   int
}

func toLineRefs(text string) []lineRef {
	raw := strings.Split(text, "\n")
	lines := make([]lineRef, len(raw))
	for i, s := range raw {
		lines[i] = lineRef{no: i + 1, text: s}
	}
	return lines
}

func joinLineRefs(lines []lineRef) string {
	parts := make([]string, len(lines))
	for i, l := range lines {
		parts[i] = l.text
	}
	return strings.Join(parts, "\n")
}

func trimTrailingBlank(lines []lineRef) []lineRef {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1].text) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// hardSplit 按字节上限切分单行，尽量在 UTF-8 字符边界断开。
func hardSplit(s string, maxBytes int) []string {
	var parts []string
	for len(s) > maxBytes {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		if cut == 0 {
			_, size := utf8.DecodeRuneInString(s)
			cut = size
		}
		parts = append(parts, s[:cut])
		s = s[cut:]
	}
	if s != "" {
		parts = append(parts, s)
	}
	return parts
}

// splitLinesGreedy 按行贪心合并至不超过 maxBytes，超长单行硬切分。
func splitLinesGreedy(lines []lineRef, maxBytes int) []piece {
	var out []piece
	var cur []lineRef
	curLen := 0
	flush := func() {
		if len(cur) == 0 {
			return
		}
		out = append(out, piece{
			content:   joinLineRefs(cur),
			startLine: cur[0].no,
			endLine:   cur[len(cur)-1].no,
		})
		cur = nil
		curLen = 0
	}
	for _, l := range lines {
		if len(l.text) > maxBytes {
			flush()
			for _, part := range hardSplit(l.text, maxBytes) {
				out = append(out, piece{content: part, startLine: l.no, endLine: l.no})
			}
			continue
		}
		need := len(l.text)
		if len(cur) > 0 {
			need++
		}
		if len(cur) > 0 && curLen+need > maxBytes {
			flush()
			need = len(l.text)
		}
		cur = append(cur, l)
		curLen += need
	}
	flush()
	return out
}

// splitParagraphs 按空行分段并贪心合并相邻短段，超长段再按行拆分。
func splitParagraphs(lines []lineRef, maxBytes int) []piece {
	var blocks [][]lineRef
	var block []lineRef
	for _, l := range lines {
		if strings.TrimSpace(l.text) == "" {
			if len(block) > 0 {
				blocks = append(blocks, block)
				block = nil
			}
			continue
		}
		block = append(block, l)
	}
	if len(block) > 0 {
		blocks = append(blocks, block)
	}
	if len(blocks) == 0 {
		if len(lines) == 0 {
			return nil
		}
		return []piece{{content: joinLineRefs(lines), startLine: lines[0].no, endLine: lines[len(lines)-1].no}}
	}

	var out []piece
	var acc []string
	accStart, accEnd, accLen := 0, 0, 0
	flush := func() {
		if len(acc) == 0 {
			return
		}
		out = append(out, piece{content: strings.Join(acc, "\n\n"), startLine: accStart, endLine: accEnd})
		acc = nil
		accStart, accEnd, accLen = 0, 0, 0
	}
	for _, b := range blocks {
		content := joinLineRefs(b)
		start, end := b[0].no, b[len(b)-1].no
		if len(content) > maxBytes {
			flush()
			out = append(out, splitLinesGreedy(b, maxBytes)...)
			continue
		}
		addLen := len(content)
		if len(acc) > 0 {
			addLen += 2
		}
		if len(acc) > 0 && accLen+addLen > maxBytes {
			flush()
			addLen = len(content)
		}
		if len(acc) == 0 {
			accStart = start
		}
		acc = append(acc, content)
		accEnd = end
		accLen += addLen
	}
	flush()
	return out
}

func newChunk(heading, content string, seq, pageNo, startLine, endLine int) memory.Chunk {
	return memory.Chunk{
		Heading:   heading,
		Content:   content,
		Seq:       seq,
		PageNo:    pageNo,
		StartLine: startLine,
		EndLine:   endLine,
		ByteLen:   len(content),
	}
}

// parseATXHeading 解析 ATX 标题行（# – ######），返回级别、标题文本。
func parseATXHeading(line string) (int, string, bool) {
	spaces := 0
	for spaces < len(line) && line[spaces] == ' ' {
		spaces++
	}
	if spaces > 3 {
		return 0, "", false
	}
	rest := line[spaces:]
	n := 0
	for n < len(rest) && rest[n] == '#' {
		n++
	}
	if n < 1 || n > 6 {
		return 0, "", false
	}
	if n < len(rest) && rest[n] != ' ' && rest[n] != '\t' {
		return 0, "", false
	}
	text := strings.TrimSpace(rest[n:])
	if trimmed := strings.TrimRight(text, "#"); trimmed != text {
		if trimmed == "" || strings.HasSuffix(trimmed, " ") || strings.HasSuffix(trimmed, "\t") {
			text = strings.TrimSpace(trimmed)
		}
	}
	return n, text, true
}

func fenceOpen(s string) (byte, int, bool) {
	if len(s) < 3 || (s[0] != '`' && s[0] != '~') {
		return 0, 0, false
	}
	c := s[0]
	n := 0
	for n < len(s) && s[n] == c {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	return c, n, true
}

func isFenceClose(s string, c byte, minLen int) bool {
	n := 0
	for n < len(s) && s[n] == c {
		n++
	}
	if n < minLen {
		return false
	}
	return strings.TrimSpace(s[n:]) == ""
}

func buildBreadcrumb(headings [6]string) string {
	parts := make([]string, 0, 6)
	for _, h := range headings {
		if h != "" {
			parts = append(parts, h)
		}
	}
	return strings.Join(parts, " > ")
}

// chunkMarkdown 按 ATX 标题分层切分，忽略围栏代码块内的 # 行。
func chunkMarkdown(text string, maxBytes int) []memory.Chunk {
	lines := toLineRefs(text)
	chunks := make([]memory.Chunk, 0)
	seq := 0
	var headings [6]string
	var curHeading string
	var curLines []lineRef
	inFence := false
	var fenceChar byte
	fenceLen := 0

	emit := func(p piece, heading string) {
		seq++
		chunks = append(chunks, newChunk(heading, p.content, seq, 0, p.startLine, p.endLine))
	}
	flush := func() {
		curLines = trimTrailingBlank(curLines)
		if len(curLines) == 0 {
			return
		}
		content := joinLineRefs(curLines)
		if len(content) <= maxBytes {
			emit(piece{content: content, startLine: curLines[0].no, endLine: curLines[len(curLines)-1].no}, curHeading)
		} else {
			for _, p := range splitParagraphs(curLines, maxBytes) {
				emit(p, curHeading)
			}
		}
		curLines = nil
	}

	for i, line := range lines {
		no := i + 1
		trimmedLeft := strings.TrimLeft(line.text, " \t")
		if inFence {
			if isFenceClose(trimmedLeft, fenceChar, fenceLen) {
				inFence = false
			}
			curLines = append(curLines, lineRef{no: no, text: line.text})
			continue
		}
		if c, n, ok := fenceOpen(trimmedLeft); ok {
			inFence = true
			fenceChar, fenceLen = c, n
			curLines = append(curLines, lineRef{no: no, text: line.text})
			continue
		}
		if lvl, title, ok := parseATXHeading(line.text); ok {
			flush()
			headings[lvl-1] = title
			for j := lvl; j < 6; j++ {
				headings[j] = ""
			}
			curHeading = buildBreadcrumb(headings)
			curLines = append(curLines, lineRef{no: no, text: line.text})
			continue
		}
		curLines = append(curLines, lineRef{no: no, text: line.text})
	}
	flush()
	return chunks
}

// chunkText 按空行分段并贪心合并，超长段落按行拆分。
func chunkText(text string, maxBytes int) []memory.Chunk {
	pieces := splitParagraphs(toLineRefs(text), maxBytes)
	chunks := make([]memory.Chunk, 0, len(pieces))
	for i, p := range pieces {
		heading := fmt.Sprintf("L%d-L%d", p.startLine, p.endLine)
		chunks = append(chunks, newChunk(heading, p.content, i+1, 0, p.startLine, p.endLine))
	}
	return chunks
}

var codeBoundaryPrefixes = []string{
	"func ", "type ", "def ", "class ", "fn ", "struct ", "impl ", "impl<", "trait ", "function ", "export ",
	"pub ", "async ", "interface ", "enum ", "namespace ", "module ", "package ", "const ", "var ", "let ",
	"public ", "private ", "protected ", "internal ", "static ", "final ", "abstract ", "sealed ",
}

func isCodeBoundary(line string) bool {
	if line == "" || line[0] == ' ' || line[0] == '\t' {
		return false
	}
	for _, p := range codeBoundaryPrefixes {
		if strings.HasPrefix(line, p) {
			return true
		}
	}
	return false
}

// chunkCode 识别常见顶层声明边界并按边界与字节上限切分。
func chunkCode(text string, maxBytes int) []memory.Chunk {
	lines := toLineRefs(text)
	chunks := make([]memory.Chunk, 0)
	seq := 0
	var heading string
	var curLines []lineRef

	emit := func(p piece, h string) {
		seq++
		chunks = append(chunks, newChunk(h, p.content, seq, 0, p.startLine, p.endLine))
	}
	flush := func() {
		curLines = trimTrailingBlank(curLines)
		if len(curLines) == 0 {
			return
		}
		h := heading
		if h == "" {
			h = fmt.Sprintf("L%d-L%d", curLines[0].no, curLines[len(curLines)-1].no)
		}
		content := joinLineRefs(curLines)
		if len(content) <= maxBytes {
			emit(piece{content: content, startLine: curLines[0].no, endLine: curLines[len(curLines)-1].no}, h)
		} else {
			for _, p := range splitParagraphs(curLines, maxBytes) {
				emit(p, h)
			}
		}
		curLines = nil
		heading = ""
	}

	for i, line := range lines {
		ref := lineRef{no: i + 1, text: line.text}
		if isCodeBoundary(line.text) {
			flush()
			heading = strings.TrimSpace(line.text)
		}
		curLines = append(curLines, ref)
	}
	flush()
	return chunks
}
