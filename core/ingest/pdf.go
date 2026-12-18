package ingest

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

// parsePDF 使用纯 Go PDF 解析器按页提取文本，并检测无文本层的扫描页。
func parsePDF(data []byte, src memory.Source, opts Options) (res *Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			res = nil
			err = fmt.Errorf("解析 PDF 失败（文件可能已损坏）: %v", r)
		}
	}()

	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("解析 PDF 失败: %w", err)
	}
	pageCount := r.NumPage()
	if pageCount <= 0 {
		return nil, fmt.Errorf("解析 PDF 失败: 未找到任何页面")
	}

	chunks := make([]memory.Chunk, 0)
	var emptyPages []int
	seq := 0
	for i := 1; i <= pageCount; i++ {
		page := r.Page(i)
		text, perr := extractPageText(page)
		if perr != nil {
			return nil, fmt.Errorf("解析 PDF 第 %d 页失败: %w", i, perr)
		}
		if text == "" {
			emptyPages = append(emptyPages, i)
			continue
		}
		heading := fmt.Sprintf("第 %d 页", i)
		lines := toLineRefs(text)
		if len(text) <= opts.MaxChunkBytes {
			seq++
			chunks = append(chunks, newChunk(heading, text, seq, i, 1, len(lines)))
			continue
		}
		for _, p := range splitParagraphs(lines, opts.MaxChunkBytes) {
			seq++
			chunks = append(chunks, newChunk(heading, p.content, seq, i, p.startLine, p.endLine))
		}
	}

	if len(chunks) == 0 {
		return nil, ErrPDFScannedNoText
	}
	warnings := make([]string, 0)
	if len(emptyPages) > 0 {
		warnings = append(warnings, fmt.Sprintf("第 %s 页未检测到可提取文本层，可能为扫描图像，已跳过", joinPageNumbers(emptyPages)))
	}
	src.MetadataJSON = marshalMetadata(map[string]int{
		"page_count":  pageCount,
		"text_pages":  pageCount - len(emptyPages),
		"empty_pages": len(emptyPages),
	})
	return &Result{Source: src, Chunks: chunks, Warnings: warnings}, nil
}

// extractPageText 优先按页面真实行坐标重组文本，失败或为空时回退到纯文本提取。
func extractPageText(page pdf.Page) (string, error) {
	rows, rerr := page.GetTextByRow()
	if rerr == nil && len(rows) > 0 {
		if text := cleanPDFText(rowsToText(rows)); text != "" {
			return text, nil
		}
	}
	text, perr := page.GetPlainText(nil)
	if perr != nil {
		return "", perr
	}
	return cleanPDFText(text), nil
}

// rowsToText 将按行分组的文本片段重组为连续可读文本。
func rowsToText(rows pdf.Rows) string {
	sorted := make([]*pdf.Row, 0, len(rows))
	for _, row := range rows {
		if row != nil {
			sorted = append(sorted, row)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Position > sorted[j].Position
	})

	lines := make([]string, 0, len(sorted))
	positions := make([]int64, 0, len(sorted))
	for _, row := range sorted {
		line := joinRowFragments(row.Content)
		if line == "" {
			continue
		}
		lines = append(lines, line)
		positions = append(positions, row.Position)
	}
	if len(lines) == 0 {
		return ""
	}

	var b strings.Builder
	for i, line := range lines {
		if i > 0 {
			verticalGap := positions[i-1] - positions[i]
			if verticalGap > 22 || isNewEntryLine(line) {
				b.WriteString("\n\n")
			} else {
				b.WriteString("\n")
			}
		}
		b.WriteString(line)
	}
	return collapseBlankLines(b.String())
}

// joinRowFragments 按 X 坐标稳定排序并智能拼接同一行内的文本片段。
func joinRowFragments(frags pdf.TextHorizontal) string {
	items := make([]pdf.Text, 0, len(frags))
	for _, f := range frags {
		if strings.TrimSpace(f.S) == "" {
			continue
		}
		items = append(items, f)
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].X < items[j].X
	})

	var b strings.Builder
	for i, f := range items {
		if i > 0 && rowFragmentsNeedSpace(items[i-1], f) {
			b.WriteString(" ")
		}
		b.WriteString(f.S)
	}
	return strings.TrimSpace(b.String())
}

func rowFragmentsNeedSpace(prev, cur pdf.Text) bool {
	ps, cs := prev.S, cur.S
	if ps == "" || cs == "" {
		return false
	}
	pr, _ := utf8.DecodeLastRuneInString(ps)
	cr, _ := utf8.DecodeRuneInString(cs)
	if unicode.IsSpace(pr) || unicode.IsSpace(cr) {
		return false
	}
	gap := cur.X - (prev.X + estimatedPDFTextWidth(ps))
	significantGap := gap > 6.0
	if isCJK(pr) && isCJK(cr) {
		return significantGap
	}
	if isLatinWordRune(pr) && isLatinWordRune(cr) {
		return true
	}
	return significantGap
}

func estimatedPDFTextWidth(s string) float64 {
	var w float64
	for _, r := range s {
		switch {
		case isCJK(r):
			w += 12
		case unicode.IsSpace(r):
			w += 4
		default:
			w += 6.5
		}
	}
	return w
}

func isCJK(r rune) bool {
	switch {
	case r >= 0x2E80 && r <= 0x303F:
		return true
	case r >= 0x3400 && r <= 0x4DBF:
		return true
	case r >= 0x4E00 && r <= 0x9FFF:
		return true
	case r >= 0xF900 && r <= 0xFAFF:
		return true
	case r >= 0xFF00 && r <= 0xFFEF:
		return true
	default:
		return false
	}
}

func isLatinWordRune(r rune) bool {
	return r < 0x2E80 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_')
}

var newEntryLinePattern = regexp.MustCompile(`^(?:[-*•·●○▪■—]\s+|\d+(?:\.\d+)*[.、)）]\s*|[（(]\d+[)）]\s*|[一二三四五六七八九十]+[、.]\s*|第[一二三四五六七八九十百\d]+[章节讲部分课]\s*)`)

func isNewEntryLine(line string) bool {
	return newEntryLinePattern.MatchString(strings.TrimSpace(line))
}

var multiBlankLinePattern = regexp.MustCompile(`\n[ \t]*\n(?:[ \t]*\n)+`)

func collapseBlankLines(s string) string {
	return multiBlankLinePattern.ReplaceAllString(s, "\n\n")
}

func cleanPDFText(s string) string {
	s = strings.ToValidUTF8(s, "�")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}

func joinPageNumbers(pages []int) string {
	parts := make([]string, len(pages))
	for i, p := range pages {
		parts[i] = fmt.Sprintf("%d", p)
	}
	return strings.Join(parts, "、")
}
