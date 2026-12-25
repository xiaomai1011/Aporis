package ingest

import (
	"bytes"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
	"github.com/xiaomai1011/Aporis/core/memory"
)

// pdfPageStats 记录单页原始提取文本中的异常字符统计，用于识别特殊字体编码/防复制混淆页。
type pdfPageStats struct {
	totalRunes       int
	controlRunes     int
	replacementRunes int
}

// suspicious 判断该页是否具有明显的控制字符/替换符异常特征。
func (s pdfPageStats) suspicious() bool {
	if s.totalRunes <= 0 {
		return false
	}
	ratio := func(n int) float64 {
		return float64(n) / float64(s.totalRunes)
	}
	if s.controlRunes >= 10 && ratio(s.controlRunes) >= 0.02 {
		return true
	}
	if s.replacementRunes >= 10 && ratio(s.replacementRunes) >= 0.02 {
		return true
	}
	return false
}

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
	var obfuscatedPages []int
	seq := 0
	for i := 1; i <= pageCount; i++ {
		page := r.Page(i)
		text, stats, perr := extractPageTextWithStats(page)
		if perr != nil {
			return nil, fmt.Errorf("解析 PDF 第 %d 页失败: %w", i, perr)
		}
		if stats.suspicious() {
			obfuscatedPages = append(obfuscatedPages, i)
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
	if len(obfuscatedPages) > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"第 %s 页检测到特殊字体编码或防复制混淆字符，提取文本可能不准确，建议直接查看「原课件 PDF」或截图导入走多模态解析",
			joinPageNumbers(obfuscatedPages),
		))
	}
	src.MetadataJSON = marshalMetadata(map[string]int{
		"page_count":  pageCount,
		"text_pages":  pageCount - len(emptyPages),
		"empty_pages": len(emptyPages),
	})
	return &Result{Source: src, Chunks: chunks, Warnings: warnings}, nil
}

// extractPageText 优先按页面真实坐标重组文本，失败或为空时回退到纯文本提取。
func extractPageText(page pdf.Page) (string, error) {
	text, _, err := extractPageTextWithStats(page)
	return text, err
}

// extractPageTextWithStats 提取单页文本并返回原始文本的异常字符统计。
func extractPageTextWithStats(page pdf.Page) (string, pdfPageStats, error) {
	// 1. 首选基于字形坐标（Content().Text 已应用 CTM）重组，能正确处理
	//    Chrome 打印 PDF 的倒置坐标系、arXiv 零坐标单行坍缩、TJ 拆词与双栏排版。
	if raw := glyphPageText(page); raw != "" {
		stats := analyzePDFText(raw)
		if text := cleanPDFText(raw); text != "" {
			// 部分双字节字体在按字形解码时会多出 U+FFFD，且零字宽
			// 会让同一行中文按微小的负字距倒排。按完整文本段解码再比较。
			if stats.replacementRunes > 0 {
				if alt, ok := recoverPDFRows(page, text); ok {
					return alt, analyzePDFText(alt), nil
				}
			}
			if stats.suspicious() {
				if alt, ok := recoverMappedText(page); ok {
					return alt, analyzePDFText(alt), nil
				}
			}
			return text, stats, nil
		}
	}

	// 2. 回退到 GetTextByRow，并按内容流 Y 方向决定行排序方向。
	rows, rerr := page.GetTextByRow()
	if rerr == nil && len(rows) > 0 && !isDegenerateRows(rows) {
		asc := detectAscendingRowOrder(page)
		raw := rowsToTextOrdered(rows, asc)
		if raw != "" {
			stats := analyzePDFText(raw)
			if text := cleanPDFText(raw); text != "" {
				return text, stats, nil
			}
		}
	}

	// 3. 最后回退到纯文本提取。
	text, perr := page.GetPlainText(nil)
	if perr != nil {
		return "", pdfPageStats{}, perr
	}
	stats := analyzePDFText(text)
	return cleanPDFText(text), stats, nil
}

// 行解码只是修复选项，遇到损坏的内容流仍返回可用的字形结果。
func recoverPDFRows(page pdf.Page, original string) (string, bool) {
	defer func() { _ = recover() }()
	rows, err := page.GetTextByRow()
	if err != nil || isDegenerateRows(rows) {
		return "", false
	}
	alt := rowsToTextOrdered(rows, detectAscendingRowOrder(page))
	if !preferPDFRows(original, alt) {
		return "", false
	}
	return cleanPDFText(alt), true
}

func preferPDFRows(original, alt string) bool {
	// 不用明显缺字或以控制字符替代乱码的候选文本。
	content := func(s string) int {
		n := 0
		for _, r := range s {
			if r != utf8.RuneError && !unicode.IsSpace(r) && !isPDFControlRune(r) {
				n++
			}
		}
		return n
	}
	a, b := analyzePDFText(original), analyzePDFText(alt)
	n := content(alt)
	return b.replacementRunes < a.replacementRunes && b.controlRunes <= a.controlRunes &&
		n > 0 && n*10 >= content(original)*9
}

// isDegenerateRows 检测类似 2405.00302 的退化单行：仅 1 行、Position==0 且内容超长。
func isDegenerateRows(rows pdf.Rows) bool {
	if len(rows) != 1 {
		return false
	}
	row := rows[0]
	if row == nil {
		return true
	}
	if row.Position != 0 {
		return false
	}
	total := 0
	for _, f := range row.Content {
		total += utf8.RuneCountInString(f.S)
	}
	return total > 400
}

// ---------------------------------------------------------------------------
// 基于字形坐标的重组
// ---------------------------------------------------------------------------

type glyphPiece struct {
	text     string
	x        float64
	endX     float64
	fontSize float64
	isSpace  bool
	noWidth  bool
}

type glyphLine struct {
	y      float64
	pieces []glyphPiece
}

type orderedLine struct {
	text           string
	y              float64
	paragraphBreak bool
}

// safePageContent 调用 Content() 并捕获损坏内容流可能触发的 panic。
func safePageContent(page pdf.Page) (content pdf.Content, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			content = pdf.Content{}
			ok = false
		}
	}()
	content = page.Content()
	return content, true
}

// glyphPageText 依据 page.Content().Text 的真实字形坐标重建整页文本。
func glyphPageText(page pdf.Page) string {
	content, ok := safePageContent(page)
	if !ok || len(content.Text) == 0 {
		return ""
	}
	lines := buildGlyphLines(content.Text)
	if len(lines) == 0 {
		return ""
	}
	ordered := orderGlyphLines(lines)
	if len(ordered) == 0 {
		return ""
	}
	return linesToText(ordered)
}

func buildGlyphLines(glyphs []pdf.Text) []glyphLine {
	filtered := make([]pdf.Text, 0, len(glyphs))
	for _, g := range glyphs {
		if g.S == "" || g.S == "\n" || g.S == "\r" {
			continue
		}
		filtered = append(filtered, g)
	}
	if len(filtered) == 0 {
		return nil
	}
	// 视觉坐标系下 Y 越大越靠上，按 Y 降序分组为行。
	sort.SliceStable(filtered, func(i, j int) bool {
		return filtered[i].Y > filtered[j].Y
	})

	lines := make([]glyphLine, 0)
	for _, g := range filtered {
		if n := len(lines); n > 0 {
			anchor := lines[n-1]
			fs := g.FontSize
			if fs <= 0 {
				fs = 10
			}
			tol := math.Max(1.0, 0.25*fs)
			if math.Abs(g.Y-anchor.y) <= tol {
				lines[n-1].pieces = append(lines[n-1].pieces, glyphToPiece(g))
				continue
			}
		}
		lines = append(lines, glyphLine{y: g.Y, pieces: []glyphPiece{glyphToPiece(g)}})
	}

	// 行内按 X 稳定排序（相同 X 的 TJ 拆分片段保持原始顺序），并合并零宽同 X 片段。
	for i := range lines {
		sort.SliceStable(lines[i].pieces, func(a, b int) bool {
			return lines[i].pieces[a].x < lines[i].pieces[b].x
		})
		lines[i].pieces = mergeZeroWidthPieces(lines[i].pieces)
	}
	// 过滤空行（仅空白字符）。
	out := lines[:0]
	for _, line := range lines {
		text := piecesToText(line.pieces)
		if text == "" {
			continue
		}
		out = append(out, line)
	}
	return out
}

func glyphToPiece(g pdf.Text) glyphPiece {
	fs := g.FontSize
	if fs <= 0 {
		fs = 10
	}
	if strings.TrimSpace(g.S) == "" {
		return glyphPiece{text: " ", x: g.X, endX: g.X, fontSize: fs, isSpace: true}
	}
	if g.W <= 0 {
		return glyphPiece{
			text:     g.S,
			x:        g.X,
			endX:     g.X + estimatedGlyphTextWidth(g.S, fs),
			fontSize: fs,
			noWidth:  true,
		}
	}
	return glyphPiece{text: g.S, x: g.X, endX: g.X + g.W, fontSize: fs}
}

// mergeZeroWidthPieces 将同一 X 坐标且缺少宽度信息的连续字形合并为一个片段，
// 避免按单字估算宽度导致词内被误插空格。
func mergeZeroWidthPieces(pieces []glyphPiece) []glyphPiece {
	out := make([]glyphPiece, 0, len(pieces))
	for _, p := range pieces {
		if n := len(out); n > 0 && !p.isSpace && !out[n-1].isSpace &&
			p.noWidth && out[n-1].noWidth && math.Abs(p.x-out[n-1].x) <= 0.05 {
			prev := &out[n-1]
			prev.text += p.text
			prev.endX = prev.x + estimatedGlyphTextWidth(prev.text, prev.fontSize)
			continue
		}
		out = append(out, p)
	}
	return out
}

func estimatedGlyphTextWidth(s string, fontSize float64) float64 {
	if fontSize <= 0 {
		fontSize = 10
	}
	var w float64
	for _, r := range s {
		switch {
		case isCJK(r):
			w += fontSize
		case unicode.IsSpace(r):
			w += 0.25 * fontSize
		default:
			w += 0.5 * fontSize
		}
	}
	return w
}

func piecesToText(pieces []glyphPiece) string {
	var b strings.Builder
	var prev *glyphPiece
	lastSpace := true
	for i := range pieces {
		p := &pieces[i]
		if p.isSpace {
			if b.Len() > 0 && !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
			prev = p
			continue
		}
		if prev != nil && !prev.isSpace && piecesNeedSpace(*prev, *p) {
			b.WriteByte(' ')
		}
		b.WriteString(p.text)
		lastSpace = false
		prev = p
	}
	return strings.TrimSpace(b.String())
}

func piecesNeedSpace(prev, cur glyphPiece) bool {
	if prev.text == "" || cur.text == "" {
		return false
	}
	pr, _ := utf8.DecodeLastRuneInString(prev.text)
	cr, _ := utf8.DecodeRuneInString(cur.text)
	if unicode.IsSpace(pr) || unicode.IsSpace(cr) {
		return false
	}
	gap := cur.x - prev.endX
	if gap <= 0 {
		return false
	}
	fs := math.Max(prev.fontSize, cur.fontSize)
	if fs <= 0 {
		fs = 10
	}
	if isCJK(pr) || isCJK(cr) {
		return gap > math.Max(0.5*fs, 4.0)
	}
	return gap > math.Max(0.15*fs, 0.8)
}

func lineExtent(pieces []glyphPiece) (minX, maxX float64, ok bool) {
	for _, p := range pieces {
		if p.isSpace {
			continue
		}
		if !ok {
			minX, maxX = p.x, p.endX
			ok = true
			continue
		}
		if p.x < minX {
			minX = p.x
		}
		if p.endX > maxX {
			maxX = p.endX
		}
	}
	return minX, maxX, ok
}

// splitLineSegments 按明显的水平空白将同一视觉行切分为多个片段（用于双栏/侧栏识别）。
func splitLineSegments(pieces []glyphPiece) [][]glyphPiece {
	var segments [][]glyphPiece
	var cur []glyphPiece
	havePrev := false
	var prevEnd, prevFS float64
	for _, p := range pieces {
		if p.isSpace {
			if len(cur) > 0 {
				cur = append(cur, p)
			}
			continue
		}
		if havePrev {
			fs := math.Max(prevFS, p.fontSize)
			if fs <= 0 {
				fs = 10
			}
			if p.x-prevEnd > math.Max(12, 1.5*fs) {
				if len(cur) > 0 {
					segments = append(segments, cur)
					cur = nil
				}
			}
		}
		cur = append(cur, p)
		prevEnd = p.endX
		prevFS = p.fontSize
		havePrev = true
	}
	if len(cur) > 0 {
		segments = append(segments, cur)
	}
	return segments
}

func segmentRuneCount(pieces []glyphPiece) int {
	n := 0
	for _, p := range pieces {
		if p.isSpace {
			continue
		}
		n += utf8.RuneCountInString(p.text)
	}
	return n
}

// detectColumnSplit 根据各视觉行起始 X 的聚类寻找左右栏分界位置。
func detectColumnSplit(lineStarts []float64) (splitStart float64, ok bool) {
	if len(lineStarts) < 4 {
		return 0, false
	}
	starts := append([]float64(nil), lineStarts...)
	sort.Float64s(starts)
	bestGap := 0.0
	bestIdx := -1
	for i := 0; i+1 < len(starts); i++ {
		gap := starts[i+1] - starts[i]
		if gap < 40 {
			continue
		}
		left := i + 1
		right := len(starts) - left
		if left < 2 || right < 2 {
			continue
		}
		if gap > bestGap {
			bestGap = gap
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return 0, false
	}
	return (starts[bestIdx] + starts[bestIdx+1]) / 2, true
}

// orderGlyphLines 按视觉阅读顺序排列行，并在双栏页面中先输出左栏、再输出右栏。
func orderGlyphLines(lines []glyphLine) []orderedLine {
	if len(lines) == 0 {
		return nil
	}
	type segInfo struct {
		pieces []glyphPiece
		y      float64
		minX   float64
		maxX   float64
	}
	lineSegs := make([][]segInfo, len(lines))
	lineStarts := make([]float64, 0, len(lines))
	for i, line := range lines {
		firstStart := math.Inf(1)
		for _, seg := range splitLineSegments(line.pieces) {
			lx, rx, ok := lineExtent(seg)
			if !ok {
				continue
			}
			lineSegs[i] = append(lineSegs[i], segInfo{pieces: seg, y: line.y, minX: lx, maxX: rx})
			if lx < firstStart {
				firstStart = lx
			}
		}
		if !math.IsInf(firstStart, 1) {
			lineStarts = append(lineStarts, firstStart)
		}
	}
	if len(lineStarts) == 0 {
		return nil
	}

	splitStart, hasSplit := detectColumnSplit(lineStarts)
	twoColumn := false
	splitX := splitStart
	if hasSplit {
		// 用右侧行起始 X 与左侧行内容的最大右边界确定真实中缝位置。
		rightStartMin := math.Inf(1)
		leftYMin, leftYMax := math.Inf(1), math.Inf(-1)
		rightYMin, rightYMax := math.Inf(1), math.Inf(-1)
		rightStarts := make([]float64, 0)
		leftLines, rightLines := 0, 0
		rightRunes := 0
		for _, segs := range lineSegs {
			if len(segs) == 0 {
				continue
			}
			lineStart := segs[0].minX
			for _, seg := range segs {
				if seg.minX < lineStart {
					lineStart = seg.minX
				}
			}
			if lineStart >= splitStart {
				rightLines++
				rightStarts = append(rightStarts, lineStart)
				if lineStart < rightStartMin {
					rightStartMin = lineStart
				}
				for _, seg := range segs {
					rightRunes += segmentRuneCount(seg.pieces)
					if seg.y < rightYMin {
						rightYMin = seg.y
					}
					if seg.y > rightYMax {
						rightYMax = seg.y
					}
				}
			} else {
				leftLines++
				for _, seg := range segs {
					if seg.y < leftYMin {
						leftYMin = seg.y
					}
					if seg.y > leftYMax {
						leftYMax = seg.y
					}
				}
			}
		}
		if !math.IsInf(rightStartMin, 1) {
			leftMaxEnd := math.Inf(-1)
			for _, segs := range lineSegs {
				for _, seg := range segs {
					if seg.minX < splitStart && seg.maxX <= rightStartMin && seg.maxX > leftMaxEnd {
						leftMaxEnd = seg.maxX
					}
				}
			}
			if !math.IsInf(leftMaxEnd, -1) && leftMaxEnd < rightStartMin {
				splitX = (leftMaxEnd + rightStartMin) / 2
			}
		}
		leftSpan := math.Max(leftYMax-leftYMin, 1)
		rightSpan := math.Max(rightYMax-rightYMin, 0)
		overlap := math.Min(leftYMax, rightYMax) - math.Max(leftYMin, rightYMin)
		interiorRight := 0
		for _, segs := range lineSegs {
			if len(segs) == 0 {
				continue
			}
			lineStart := segs[0].minX
			for _, seg := range segs {
				if seg.minX < lineStart {
					lineStart = seg.minX
				}
			}
			if lineStart >= splitStart &&
				segs[0].y >= leftYMin+0.15*leftSpan && segs[0].y <= leftYMax-0.15*leftSpan {
				interiorRight++
			}
		}
		clustered := false
		if len(rightStarts) >= 2 {
			sort.Float64s(rightStarts)
			spread := rightStarts[len(rightStarts)-1] - rightStarts[0]
			clustered = spread <= math.Max(80, 0.35*leftSpan)
		}
		totalLines := leftLines + rightLines
		if leftLines >= 2 && rightLines >= 3 &&
			float64(rightLines) >= 0.12*float64(totalLines) &&
			float64(leftLines) >= 0.12*float64(totalLines) &&
			rightRunes >= 15 && clustered &&
			interiorRight >= 2 && rightSpan >= 0.2*leftSpan &&
			overlap > 0.15*leftSpan {
			twoColumn = true
		}
	}

	out := make([]orderedLine, 0, len(lines))
	if !twoColumn {
		for _, line := range lines {
			if text := piecesToText(line.pieces); text != "" {
				out = append(out, orderedLine{text: text, y: line.y})
			}
		}
		return out
	}

	appendSeg := func(seg segInfo, paragraphBreak bool) {
		if text := piecesToText(seg.pieces); text != "" {
			out = append(out, orderedLine{text: text, y: seg.y, paragraphBreak: paragraphBreak})
		}
	}
	var leftSegs, rightSegs []segInfo
	flush := func() {
		firstRight := true
		for _, s := range leftSegs {
			appendSeg(s, false)
		}
		for _, s := range rightSegs {
			appendSeg(s, firstRight && len(leftSegs) > 0)
			firstRight = false
		}
		leftSegs, rightSegs = nil, nil
	}
	for i, segs := range lineSegs {
		if len(segs) == 0 {
			continue
		}
		hasCross, hasLeft, hasRight := false, false, false
		for _, seg := range segs {
			if seg.minX < splitX && seg.maxX > splitX+2 {
				hasCross = true
				break
			}
			if seg.minX < splitX {
				hasLeft = true
			} else {
				hasRight = true
			}
		}
		if hasCross {
			flush()
			appendSeg(segInfo{pieces: lines[i].pieces, y: lines[i].y}, false)
			continue
		}
		if hasLeft && hasRight {
			var lp, rp []glyphPiece
			for _, seg := range segs {
				if seg.minX < splitX {
					lp = append(lp, seg.pieces...)
				} else {
					rp = append(rp, seg.pieces...)
				}
			}
			leftSegs = append(leftSegs, segInfo{pieces: lp, y: lines[i].y})
			rightSegs = append(rightSegs, segInfo{pieces: rp, y: lines[i].y})
			continue
		}
		if hasLeft {
			leftSegs = append(leftSegs, segInfo{pieces: lines[i].pieces, y: lines[i].y})
		} else {
			rightSegs = append(rightSegs, segInfo{pieces: lines[i].pieces, y: lines[i].y})
		}
	}
	flush()
	return out
}

func linesToText(lines []orderedLine) string {
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	for i, line := range lines {
		if i > 0 {
			verticalGap := lines[i-1].y - line.y
			if line.paragraphBreak || verticalGap > 22 || isNewEntryLine(line.text) {
				b.WriteString("\n\n")
			} else {
				b.WriteString("\n")
			}
		}
		b.WriteString(line.text)
	}
	return collapseBlankLines(b.String())
}

// ---------------------------------------------------------------------------
// GetTextByRow 回退路径
// ---------------------------------------------------------------------------

// detectAscendingRowOrder 检测内容流 Y 是否随阅读方向递增（典型 Chrome 打印 PDF）。
func detectAscendingRowOrder(page pdf.Page) bool {
	content, ok := safePageContent(page)
	if !ok {
		return false
	}
	ys := make([]float64, 0, len(content.Text))
	for _, g := range content.Text {
		if strings.TrimSpace(g.S) == "" {
			continue
		}
		ys = append(ys, g.Y)
	}
	if len(ys) < 4 {
		return false
	}
	n := len(ys) / 5
	if n <= 0 {
		return false
	}
	first := medianFloat64(ys[:n])
	last := medianFloat64(ys[len(ys)-n:])
	return last > first+20
}

func medianFloat64(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	cp := make([]float64, len(values))
	copy(cp, values)
	sort.Float64s(cp)
	return cp[len(cp)/2]
}

// rowsToText 将按行分组的文本片段重组为连续可读文本（默认传统 Y 降序）。
func rowsToText(rows pdf.Rows) string {
	return rowsToTextOrdered(rows, false)
}

// rowsToTextOrdered 按指定方向（asc=true 表示按 Position 升序）重组行文本。
func rowsToTextOrdered(rows pdf.Rows, asc bool) string {
	sorted := make([]*pdf.Row, 0, len(rows))
	for _, row := range rows {
		if row != nil {
			sorted = append(sorted, row)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		if asc {
			return sorted[i].Position < sorted[j].Position
		}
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
			if verticalGap < 0 {
				verticalGap = -verticalGap
			}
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
		if f.S == "" {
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
	// 同一 X 坐标的片段通常是 TJ 拆字或紧邻字形，直接拼接不补空格。
	if math.Abs(cur.X-prev.X) <= 0.05 {
		return false
	}
	gap := cur.X - (prev.X + estimatedPDFTextWidth(ps))
	if isCJK(pr) && isCJK(cr) {
		return gap > 6.0
	}
	if isLatinWordRune(pr) && isLatinWordRune(cr) {
		return gap > 0
	}
	return gap > 6.0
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

// ---------------------------------------------------------------------------
// 文本清洗与异常统计
// ---------------------------------------------------------------------------

// pdfLigatureMap 将常见 TeX/Type1 连字控制码还原为对应字母组合。
var pdfLigatureMap = map[rune]string{
	0x0B: "ff",
	0x0C: "fi",
	0x0D: "fl",
	0x0E: "ffi",
	0x0F: "ffl",
	0x1B: "fi",
	0x1C: "ffi",
	0x1D: "ff",
	0x1E: "fl",
	0x1F: "ffl",
}

func isPDFControlRune(r rune) bool {
	if r == '\n' || r == '\r' || r == '\t' {
		return false
	}
	return r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f)
}

func analyzePDFText(s string) pdfPageStats {
	var stats pdfPageStats
	for _, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		stats.totalRunes++
		if isPDFControlRune(r) {
			stats.controlRunes++
		}
		if r == utf8.RuneError {
			stats.replacementRunes++
		}
	}
	return stats
}

func expandPDFLigatures(s string) string {
	if !strings.ContainsFunc(s, isPDFControlRune) {
		return s
	}
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	isASCIILetter := func(r rune) bool {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
	}
	for i, r := range runes {
		if rep, ok := pdfLigatureMap[r]; ok {
			var prev, next rune
			if i > 0 {
				prev = runes[i-1]
			}
			if i+1 < len(runes) {
				next = runes[i+1]
			}
			// 仅在英文词内（相邻任一侧为 ASCII 字母）还原连字，避免误改混淆字体噪声。
			if isASCIILetter(prev) || isASCIILetter(next) {
				b.WriteString(rep)
				continue
			}
		}
		b.WriteRune(r)
	}
	return b.String()
}

func cleanPDFText(s string) string {
	s = strings.ToValidUTF8(s, "�")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = expandPDFLigatures(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\t' {
			b.WriteRune(r)
			continue
		}
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func joinPageNumbers(pages []int) string {
	parts := make([]string, len(pages))
	for i, p := range pages {
		parts[i] = fmt.Sprintf("%d", p)
	}
	return strings.Join(parts, "、")
}
