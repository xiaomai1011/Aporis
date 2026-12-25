package ingest

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/ledongthuc/pdf"
	"github.com/xiaomai1011/Aporis/core/memory"
)

func TestIngestMarkdown_BreadcrumbsAndFence(t *testing.T) {
	content := "# 计算机网络\r\n" +
		"\r\n" +
		"## TCP\r\n" +
		"\r\n" +
		"### 三次握手\r\n" +
		"\r\n" +
		"正文第一段。\r\n" +
		"\r\n" +
		"```go\r\n" +
		"# 这是代码注释\r\n" +
		"func main() {}\r\n" +
		"```\r\n" +
		"\r\n" +
		"## 拥塞控制\r\n" +
		"\r\n" +
		"慢启动。\r\n"
	data := append([]byte{0xEF, 0xBB, 0xBF}, []byte(content)...)
	res, err := IngestBytes("net.md", data, Options{Subject: "cs"})
	if err != nil {
		t.Fatalf("IngestBytes: %v", err)
	}
	if res.Source.SourceType != TypeMarkdown {
		t.Fatalf("source type = %q", res.Source.SourceType)
	}
	if res.Source.Title != "net" || res.Source.Subject != "cs" || res.Source.ContentHash == "" {
		t.Fatalf("unexpected source: %+v", res.Source)
	}
	if len(res.Chunks) != 4 {
		t.Fatalf("chunks = %d, want 4: %+v", len(res.Chunks), res.Chunks)
	}
	var tcpChunk *memory.Chunk
	var congestChunk *memory.Chunk
	for i := range res.Chunks {
		ch := &res.Chunks[i]
		if strings.Contains(ch.Content, "\r") || strings.Contains(ch.Content, "\ufeff") {
			t.Fatalf("chunk %d not normalized: %q", i, ch.Content)
		}
		if ch.ByteLen != len(ch.Content) {
			t.Fatalf("chunk %d ByteLen=%d len=%d", i, ch.ByteLen, len(ch.Content))
		}
		if ch.Seq != i+1 {
			t.Fatalf("chunk %d seq=%d", i, ch.Seq)
		}
		if strings.Contains(ch.Heading, "三次握手") {
			tcpChunk = ch
		}
		if strings.HasSuffix(ch.Heading, "拥塞控制") {
			congestChunk = ch
		}
	}
	if tcpChunk == nil {
		t.Fatal("missing 三次握手 chunk")
	}
	if tcpChunk.Heading != "计算机网络 > TCP > 三次握手" {
		t.Fatalf("heading = %q", tcpChunk.Heading)
	}
	if tcpChunk.StartLine != 5 || tcpChunk.EndLine != 12 {
		t.Fatalf("lines = %d-%d, want 5-12", tcpChunk.StartLine, tcpChunk.EndLine)
	}
	if !strings.Contains(tcpChunk.Content, "# 这是代码注释") || !strings.Contains(tcpChunk.Content, "func main() {}") {
		t.Fatalf("fence content split: %q", tcpChunk.Content)
	}
	if congestChunk == nil || congestChunk.Heading != "计算机网络 > 拥塞控制" {
		t.Fatalf("congestion heading wrong: %+v", congestChunk)
	}
	if congestChunk.StartLine != 14 || congestChunk.EndLine != 16 {
		t.Fatalf("congestion lines = %d-%d", congestChunk.StartLine, congestChunk.EndLine)
	}
}

func TestIngestMarkdown_TildeFence(t *testing.T) {
	text := "# A\n~~~python\n## not heading\nx = 1\n~~~\n## B\n"
	res, err := IngestBytes("a.md", []byte(text), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Chunks) != 2 {
		t.Fatalf("chunks = %d, want 2", len(res.Chunks))
	}
	if res.Chunks[0].Heading != "A" || !strings.Contains(res.Chunks[0].Content, "## not heading") {
		t.Fatalf("first chunk = %+v", res.Chunks[0])
	}
	if res.Chunks[1].Heading != "A > B" {
		t.Fatalf("second heading = %q", res.Chunks[1].Heading)
	}
}

func TestIngestMarkdown_OversizedSection(t *testing.T) {
	var b strings.Builder
	b.WriteString("# 长节\n")
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&b, "段落%02d 内容内容内容\n\n", i)
	}
	res, err := IngestBytes("long.md", []byte(b.String()), Options{MaxChunkBytes: 80})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Chunks) < 2 {
		t.Fatalf("expected split chunks, got %d", len(res.Chunks))
	}
	for i, ch := range res.Chunks {
		if len(ch.Content) > 80 || ch.ByteLen != len(ch.Content) {
			t.Fatalf("chunk %d too big: %d", i, ch.ByteLen)
		}
		if ch.Heading != "长节" {
			t.Fatalf("chunk %d heading = %q", i, ch.Heading)
		}
		if ch.StartLine < 1 || ch.EndLine < ch.StartLine {
			t.Fatalf("chunk %d bad lines %d-%d", i, ch.StartLine, ch.EndLine)
		}
		if i > 0 && ch.StartLine <= res.Chunks[i-1].StartLine {
			t.Fatalf("chunk %d lines not increasing", i)
		}
	}
	if res.Chunks[0].StartLine != 1 || res.Chunks[len(res.Chunks)-1].EndLine != 24 {
		t.Fatalf("line range = %d-%d", res.Chunks[0].StartLine, res.Chunks[len(res.Chunks)-1].EndLine)
	}
}

func TestIngestText_ParagraphMergeAndLineSplit(t *testing.T) {
	text := "para one line one\npara one line two\n\npara two\n\npara three\n"
	res, err := IngestBytes("note.txt", []byte(text), Options{MaxChunkBytes: 40})
	if err != nil {
		t.Fatal(err)
	}
	if res.Source.SourceType != TypeText {
		t.Fatalf("type = %q", res.Source.SourceType)
	}
	if len(res.Chunks) != 2 {
		t.Fatalf("chunks = %d, want 2: %+v", len(res.Chunks), res.Chunks)
	}
	c0, c1 := res.Chunks[0], res.Chunks[1]
	if c0.Content != "para one line one\npara one line two" || c0.StartLine != 1 || c0.EndLine != 2 || c0.ByteLen != 35 {
		t.Fatalf("chunk0 = %+v", c0)
	}
	if c1.Content != "para two\n\npara three" || c1.StartLine != 4 || c1.EndLine != 6 || c1.ByteLen != 20 {
		t.Fatalf("chunk1 = %+v", c1)
	}

	longPara := strings.Repeat("abcdefghij", 10) + "\n" + strings.Repeat("klmnopqrst", 5)
	res2, err := IngestBytes("long.txt", []byte(longPara), Options{MaxChunkBytes: 40})
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Chunks) < 3 {
		t.Fatalf("long paragraph chunks = %d", len(res2.Chunks))
	}
	for i, ch := range res2.Chunks {
		if len(ch.Content) > 40 || ch.ByteLen != len(ch.Content) {
			t.Fatalf("chunk %d exceeds limit: %d", i, ch.ByteLen)
		}
		if ch.StartLine < 1 || ch.EndLine > 2 {
			t.Fatalf("chunk %d bad lines: %d-%d", i, ch.StartLine, ch.EndLine)
		}
	}
}

func TestIngestCode_GoAndPython(t *testing.T) {
	goSrc := "package main\n\nimport \"fmt\"\n\nfunc hello() {\n\tfmt.Println(\"hi\")\n}\n\nfunc bye() {\n\tfmt.Println(\"bye\")\n}\n"
	res, err := IngestBytes("demo.go", []byte(goSrc), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Source.SourceType != TypeCode {
		t.Fatalf("type = %q", res.Source.SourceType)
	}
	var meta map[string]string
	if err := json.Unmarshal([]byte(res.Source.MetadataJSON), &meta); err != nil {
		t.Fatalf("metadata json: %v", err)
	}
	if meta["language"] != "go" {
		t.Fatalf("language = %q", meta["language"])
	}
	if len(res.Chunks) != 3 {
		t.Fatalf("go chunks = %d, want 3: %+v", len(res.Chunks), res.Chunks)
	}
	if res.Chunks[0].Heading != "package main" || res.Chunks[0].StartLine != 1 || res.Chunks[0].EndLine != 3 {
		t.Fatalf("go chunk0 = %+v", res.Chunks[0])
	}
	if res.Chunks[1].Heading != "func hello() {" || res.Chunks[1].StartLine != 5 || res.Chunks[1].EndLine != 7 {
		t.Fatalf("go chunk1 = %+v", res.Chunks[1])
	}
	if res.Chunks[2].Heading != "func bye() {" || res.Chunks[2].StartLine != 9 || res.Chunks[2].EndLine != 11 {
		t.Fatalf("go chunk2 = %+v", res.Chunks[2])
	}

	pySrc := "import os\n\nclass Greeter:\n    def greet(self):\n        return \"hi\"\n\ndef main():\n    print(\"hi\")\n"
	res2, err := IngestBytes("demo.py", []byte(pySrc), Options{})
	if err != nil {
		t.Fatal(err)
	}
	var meta2 map[string]string
	if err := json.Unmarshal([]byte(res2.Source.MetadataJSON), &meta2); err != nil {
		t.Fatal(err)
	}
	if meta2["language"] != "python" {
		t.Fatalf("python language = %q", meta2["language"])
	}
	if len(res2.Chunks) != 3 {
		t.Fatalf("python chunks = %d, want 3: %+v", len(res2.Chunks), res2.Chunks)
	}
	if res2.Chunks[0].Heading != "L1-L1" || res2.Chunks[0].StartLine != 1 || res2.Chunks[0].EndLine != 1 {
		t.Fatalf("python preamble = %+v", res2.Chunks[0])
	}
	if res2.Chunks[1].Heading != "class Greeter:" || res2.Chunks[1].StartLine != 3 || res2.Chunks[1].EndLine != 5 {
		t.Fatalf("python class = %+v", res2.Chunks[1])
	}
	if res2.Chunks[2].Heading != "def main():" || res2.Chunks[2].StartLine != 7 || res2.Chunks[2].EndLine != 8 {
		t.Fatalf("python func = %+v", res2.Chunks[2])
	}
}

// buildPDF 用纯 Go 字节构造最小合法 PDF。
func buildPDF(pages []string) []byte {
	return buildPDFWithFont("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>", pages)
}

func buildPDFWithFont(fontObj string, pages []string) []byte {
	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	buf.WriteString("%PDF-1.4\n")
	n := len(pages)
	kids := make([]string, n)
	for i := 0; i < n; i++ {
		kids[i] = fmt.Sprintf("%d 0 R", 4+i)
	}
	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(2, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	writeObj(3, fontObj)
	for i, content := range pages {
		pageNum := 4 + i
		contentNum := 4 + n + i
		writeObj(pageNum, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", contentNum))
		writeObj(contentNum, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content))
	}
	xrefOffset := buf.Len()
	total := 4 + 2*n
	fmt.Fprintf(&buf, "xref\n0 %d\n", total)
	buf.WriteString("0000000000 65535 f \n")
	for num := 1; num < total; num++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[num])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", total, xrefOffset)
	return buf.Bytes()
}

func textStream(text string) string {
	return fmt.Sprintf("BT /F1 12 Tf 72 720 Td (%s) Tj ET", text)
}

func TestIngestPDF_TextPages(t *testing.T) {
	data := buildPDF([]string{textStream("Hello page one"), textStream("Second page content")})
	res, err := IngestBytes("doc.pdf", data, Options{})
	if err != nil {
		t.Fatalf("IngestBytes PDF: %v", err)
	}
	if res.Source.SourceType != TypePDF || res.Source.Title != "doc" {
		t.Fatalf("source = %+v", res.Source)
	}
	if len(res.Chunks) != 2 {
		t.Fatalf("chunks = %d, want 2: %+v", len(res.Chunks), res.Chunks)
	}
	if res.Chunks[0].PageNo != 1 || res.Chunks[0].Heading != "第 1 页" || !strings.Contains(res.Chunks[0].Content, "Hello page one") {
		t.Fatalf("page1 = %+v", res.Chunks[0])
	}
	if res.Chunks[1].PageNo != 2 || res.Chunks[1].Heading != "第 2 页" || !strings.Contains(res.Chunks[1].Content, "Second page content") {
		t.Fatalf("page2 = %+v", res.Chunks[1])
	}
	for i, ch := range res.Chunks {
		if ch.ByteLen != len(ch.Content) || ch.StartLine < 1 || ch.EndLine < ch.StartLine {
			t.Fatalf("chunk %d invalid: %+v", i, ch)
		}
	}
	var meta map[string]int
	if err := json.Unmarshal([]byte(res.Source.MetadataJSON), &meta); err != nil {
		t.Fatalf("metadata: %v (%s)", err, res.Source.MetadataJSON)
	}
	if meta["page_count"] != 2 || meta["text_pages"] != 2 || meta["empty_pages"] != 0 {
		t.Fatalf("metadata = %v", meta)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("warnings = %v", res.Warnings)
	}
}

func TestIngestPDF_RowReconstruction(t *testing.T) {
	// 同行多个中英文片段按 X 坐标重组；第二行与第一行保持换行。
	row1 := "BT /F1 12 Tf " +
		"1 0 0 1 72 720 Tm <4E2D6587> Tj " + // 中文
		"1 0 0 1 96 720 Tm <59276A21578B> Tj " + // 大模型
		"1 0 0 1 132 720 Tm <0043004E004E> Tj " + // CNN
		"1 0 0 1 152 720 Tm <006C0061007900650072> Tj ET" // layer
	row2 := "BT /F1 12 Tf 1 0 0 1 72 700 Tm <7B2C4E8C884C> Tj ET" // 第二行
	fontObj := "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /UniGB-UCS2-H >>"
	data := buildPDFWithFont(fontObj, []string{row1 + " " + row2})

	res, err := IngestBytes("slides.pdf", data, Options{})
	if err != nil {
		t.Fatalf("IngestBytes row PDF: %v", err)
	}
	if len(res.Chunks) != 1 {
		t.Fatalf("chunks = %d, want 1: %+v", len(res.Chunks), res.Chunks)
	}
	content := res.Chunks[0].Content
	if !strings.Contains(content, "中文大模型") {
		t.Fatalf("同行中文片段未连续重组: %q", content)
	}
	if !strings.Contains(content, "CNN layer") {
		t.Fatalf("同行英文词未补空格重组: %q", content)
	}
	if strings.Contains(content, "中\n文") || strings.Contains(content, "C\nN") {
		t.Fatalf("文本仍碎成一字一行: %q", content)
	}
	if !strings.Contains(content, "\n第二行") {
		t.Fatalf("第二行未按行保留换行: %q", content)
	}
	if res.Chunks[0].PageNo != 1 {
		t.Fatalf("PageNo = %d, want 1", res.Chunks[0].PageNo)
	}
}

func TestIngestPDF_ChromeInvertedYAxisRestoresOrder(t *testing.T) {
	// 模拟 Chrome 打印 PDF：全局 CTM 翻转 Y 轴，内容流中 Y 递增但视觉上先上后下。
	content := "1 0 0 -1 0 792 cm " +
		"BT /F1 12 Tf 72 100 Td (First line) Tj ET " +
		"BT /F1 12 Tf 72 140 Td (Second line) Tj ET"
	res, err := IngestBytes("chrome.pdf", buildPDF([]string{content}), Options{})
	if err != nil {
		t.Fatalf("IngestBytes chrome PDF: %v", err)
	}
	if len(res.Chunks) != 1 {
		t.Fatalf("chunks = %d, want 1", len(res.Chunks))
	}
	text := res.Chunks[0].Content
	first := strings.Index(text, "First line")
	second := strings.Index(text, "Second line")
	if first < 0 || second < 0 {
		t.Fatalf("missing lines in %q", text)
	}
	if first > second {
		t.Fatalf("倒序 Y 轴页面未恢复正序: %q", text)
	}
}

func TestIngestPDF_TJSplitWordsAndWhitespace(t *testing.T) {
	// 同一 X 坐标的 TJ 拆字与空白片段应无空格拼接还原完整英文词。
	frags := pdf.TextHorizontal{
		{S: "Pr", X: 72},
		{S: "omp", X: 72},
		{S: "t", X: 72},
		{S: " ", X: 72},
		{S: "test", X: 72},
	}
	if got := joinRowFragments(frags); got != "Prompt test" {
		t.Fatalf("joinRowFragments = %q, want %q", got, "Prompt test")
	}

	pieces := []glyphPiece{
		glyphToPiece(pdf.Text{S: "Pr", X: 72, Y: 720, FontSize: 12}),
		glyphToPiece(pdf.Text{S: "omp", X: 72, Y: 720, FontSize: 12}),
		glyphToPiece(pdf.Text{S: "t", X: 72, Y: 720, FontSize: 12}),
		glyphToPiece(pdf.Text{S: " ", X: 72, Y: 720, FontSize: 12}),
		glyphToPiece(pdf.Text{S: "test", X: 72, Y: 720, FontSize: 12}),
	}
	if got := piecesToText(mergeZeroWidthPieces(pieces)); got != "Prompt test" {
		t.Fatalf("mergeZeroWidthPieces text = %q, want %q", got, "Prompt test")
	}

	content := "BT /F1 12 Tf 72 720 Td [(Pr) 0 (omp) 0 (t) 0 ( ) 0 (test)] TJ ET"
	res, err := IngestBytes("tj.pdf", buildPDF([]string{content}), Options{})
	if err != nil {
		t.Fatalf("IngestBytes TJ PDF: %v", err)
	}
	if len(res.Chunks) != 1 {
		t.Fatalf("chunks = %d, want 1", len(res.Chunks))
	}
	text := res.Chunks[0].Content
	if !strings.Contains(text, "Prompt test") || strings.Contains(text, "Pr omp") {
		t.Fatalf("TJ 拆词拼接错误: %q", text)
	}
}

func TestIngestPDF_TwoColumnOrder(t *testing.T) {
	left := []string{
		"Left column line one",
		"Left column line two",
		"Left column line three",
		"Left column line four",
	}
	right := []string{
		"Right column line one",
		"Right column line two",
		"Right column line three",
		"Right column line four",
	}
	leftY := []int{720, 700, 680, 660}
	rightY := []int{710, 690, 670, 650}
	var b strings.Builder
	for i := range left {
		fmt.Fprintf(&b, "BT /F1 12 Tf 72 %d Td (%s) Tj ET ", leftY[i], left[i])
		fmt.Fprintf(&b, "BT /F1 12 Tf 330 %d Td (%s) Tj ET ", rightY[i], right[i])
	}
	res, err := IngestBytes("columns.pdf", buildPDF([]string{b.String()}), Options{})
	if err != nil {
		t.Fatalf("IngestBytes columns PDF: %v", err)
	}
	if len(res.Chunks) != 1 {
		t.Fatalf("chunks = %d, want 1", len(res.Chunks))
	}
	text := res.Chunks[0].Content
	lastLeft := -1
	firstRight := len(text) + 1
	for _, line := range left {
		idx := strings.Index(text, line)
		if idx < 0 {
			t.Fatalf("missing left line %q in %q", line, text)
		}
		if idx > lastLeft {
			lastLeft = idx
		}
	}
	for _, line := range right {
		idx := strings.Index(text, line)
		if idx < 0 {
			t.Fatalf("missing right line %q in %q", line, text)
		}
		if idx < firstRight {
			firstRight = idx
		}
	}
	if lastLeft > firstRight {
		t.Fatalf("双栏输出应先左栏后右栏: %q", text)
	}
}

func TestIngestPDF_ControlCharsCleanedAndWarned(t *testing.T) {
	runes := []rune("Readable text ")
	ctrl := []rune{0x0001, 0x0002, 0x007f, 0x0081, 0x0082, 0x009f}
	for i := 0; i < 3; i++ {
		runes = append(runes, ctrl...)
	}
	runes = append(runes, []rune(" end")...)
	var hex strings.Builder
	for _, r := range runes {
		fmt.Fprintf(&hex, "%04X", r)
	}
	content := fmt.Sprintf("BT /F1 12 Tf 72 720 Td <%s> Tj ET", hex.String())
	fontObj := "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /UniGB-UCS2-H >>"
	res, err := IngestBytes("obfuscated.pdf", buildPDFWithFont(fontObj, []string{content}), Options{})
	if err != nil {
		t.Fatalf("IngestBytes control PDF: %v", err)
	}
	if len(res.Chunks) != 1 {
		t.Fatalf("chunks = %d, want 1", len(res.Chunks))
	}
	text := res.Chunks[0].Content
	for _, r := range text {
		if unicode.IsControl(r) {
			t.Fatalf("提取文本仍含控制字符 %U: %q", r, text)
		}
	}
	if !strings.Contains(text, "Readable text") || !strings.Contains(text, "end") {
		t.Fatalf("可读文本丢失: %q", text)
	}
	foundWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "混淆") {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("expected obfuscation warning, got %v", res.Warnings)
	}
}

func TestIngestPDF_PartialEmptyPagesWarning(t *testing.T) {
	data := buildPDF([]string{textStream("Only text page"), "q Q"})
	res, err := IngestBytes("mixed.pdf", data, Options{})
	if err != nil {
		t.Fatalf("mixed PDF: %v", err)
	}
	if len(res.Chunks) != 1 || res.Chunks[0].PageNo != 1 {
		t.Fatalf("chunks = %+v", res.Chunks)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "2") {
		t.Fatalf("warnings = %v", res.Warnings)
	}
	var meta map[string]int
	if err := json.Unmarshal([]byte(res.Source.MetadataJSON), &meta); err != nil {
		t.Fatal(err)
	}
	if meta["page_count"] != 2 || meta["text_pages"] != 1 || meta["empty_pages"] != 1 {
		t.Fatalf("metadata = %v", meta)
	}
}

func TestIngestPDF_ScannedAndCorrupt(t *testing.T) {
	scanned := buildPDF([]string{"q Q"})
	if _, err := IngestBytes("scan.pdf", scanned, Options{}); !errors.Is(err, ErrPDFScannedNoText) {
		t.Fatalf("scanned err = %v, want ErrPDFScannedNoText", err)
	}

	valid := buildPDF([]string{textStream("Hello page one"), textStream("Second page content")})
	corrupts := [][]byte{
		valid[:len(valid)/2],
		[]byte("%PDF-1.4\nthis is not a valid pdf"),
	}
	for i, data := range corrupts {
		if _, err := IngestBytes(fmt.Sprintf("bad%d.pdf", i), data, Options{}); err == nil {
			t.Fatalf("corrupt %d: expected error", i)
		}
	}
}

func TestIngestPDF_LongPageSplit(t *testing.T) {
	long := strings.Repeat("word ", 30)
	data := buildPDF([]string{textStream(strings.TrimSpace(long))})
	res, err := IngestBytes("long.pdf", data, Options{MaxChunkBytes: 30})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Chunks) < 2 {
		t.Fatalf("expected split page chunks, got %d", len(res.Chunks))
	}
	for i, ch := range res.Chunks {
		if ch.PageNo != 1 || ch.Heading != "第 1 页" || len(ch.Content) > 30 || ch.ByteLen != len(ch.Content) {
			t.Fatalf("chunk %d invalid: %+v", i, ch)
		}
	}
}

func makePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png encode: %v", err)
	}
	return buf.Bytes()
}

func TestIngestImage_PNGAndClipboard(t *testing.T) {
	pngData := makePNG(t, 16, 8)
	res, err := IngestBytes("pic.png", pngData, Options{})
	if err != nil {
		t.Fatalf("IngestBytes png: %v", err)
	}
	if res.Source.SourceType != TypeImage || res.Source.Title != "pic" {
		t.Fatalf("source = %+v", res.Source)
	}
	if res.Image == nil || res.Image.MIME != "image/png" || res.Image.Width != 16 || res.Image.Height != 8 || res.Image.SizeBytes != len(pngData) {
		t.Fatalf("image = %+v", res.Image)
	}
	if res.Chunks == nil || len(res.Chunks) != 0 {
		t.Fatalf("chunks = %#v, want empty slice", res.Chunks)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(res.Source.MetadataJSON), &meta); err != nil {
		t.Fatal(err)
	}
	if meta["mime"] != "image/png" || meta["width"] != float64(16) || meta["height"] != float64(8) {
		t.Fatalf("image metadata = %v", meta)
	}

	clip, err := IngestImage("", pngData, Options{})
	if err != nil {
		t.Fatalf("IngestImage: %v", err)
	}
	if clip.Image == nil || clip.Image.MIME != "image/png" || clip.Source.Title != "剪贴板图片" {
		t.Fatalf("clipboard result = %+v", clip)
	}
	named, err := IngestImage("screenshot", pngData, Options{})
	if err != nil || named.Image == nil || named.Source.Title != "screenshot" {
		t.Fatalf("named clipboard = %+v, err=%v", named, err)
	}
}

func TestIngestImage_JPEGAndGIF(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 12, 6))
	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, img, nil); err != nil {
		t.Fatal(err)
	}
	res, err := IngestBytes("a.jpg", jb.Bytes(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Image == nil || res.Image.MIME != "image/jpeg" || res.Image.Width != 12 || res.Image.Height != 6 {
		t.Fatalf("jpeg image = %+v", res.Image)
	}

	var gb bytes.Buffer
	if err := gif.Encode(&gb, img, nil); err != nil {
		t.Fatal(err)
	}
	res2, err := IngestBytes("a.gif", gb.Bytes(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Image == nil || res2.Image.MIME != "image/gif" || res2.Image.Width != 12 || res2.Image.Height != 6 {
		t.Fatalf("gif image = %+v", res2.Image)
	}

	if mime, ok := sniffImageMIME([]byte("RIFF\x00\x00\x00\x00WEBPVP8 ")); !ok || mime != "image/webp" {
		t.Fatalf("webp magic sniff = %q, %v", mime, ok)
	}
}

func TestIngestImage_Errors(t *testing.T) {
	pngData := makePNG(t, 8, 8)
	if _, err := IngestBytes("big.png", pngData, Options{MaxImageBytes: len(pngData) - 1}); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("too large err = %v", err)
	}
	if _, err := IngestImage("clip", pngData, Options{MaxImageBytes: 1}); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("clipboard too large err = %v", err)
	}
	if _, err := IngestBytes("fake.png", []byte("not an image"), Options{}); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("fake png err = %v", err)
	}
	if _, err := IngestImage("fake", []byte("not an image"), Options{}); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("fake clipboard err = %v", err)
	}
	// 魔数正确但缺少完整头信息，解码失败也应返回 ErrInvalidImage。
	if _, err := IngestBytes("trunc.png", pngData[:8], Options{}); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("truncated png err = %v", err)
	}
}

func TestIngest_UnsupportedEmptyAndLimits(t *testing.T) {
	if _, err := IngestBytes("data.xyz", []byte("hello"), Options{}); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("unsupported err = %v", err)
	}
	if _, err := IngestBytes("noext", []byte("hello"), Options{}); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("no ext err = %v", err)
	}
	if _, err := IngestBytes("empty.txt", nil, Options{}); !errors.Is(err, ErrEmptyContent) {
		t.Fatalf("empty err = %v", err)
	}
	if _, err := IngestBytes("blank.txt", []byte(" \n\t\r\n"), Options{}); !errors.Is(err, ErrEmptyContent) {
		t.Fatalf("blank err = %v", err)
	}
	if _, err := IngestBytes("bom.txt", []byte{0xEF, 0xBB, 0xBF}, Options{}); !errors.Is(err, ErrEmptyContent) {
		t.Fatalf("bom-only err = %v", err)
	}
	if _, err := IngestImage("empty", nil, Options{}); !errors.Is(err, ErrEmptyContent) {
		t.Fatalf("empty image err = %v", err)
	}
	if _, err := IngestBytes("big.txt", []byte("hello world"), Options{MaxTextBytes: 5}); err == nil {
		t.Fatal("expected MaxTextBytes error")
	}
	if _, err := IngestBytes("bad.txt", []byte{0xff, 0xfe, 0xfd}, Options{}); err == nil {
		t.Fatal("expected invalid UTF-8 error")
	}
}

func TestIngestFile_OriginPathAndTitle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(path, []byte("hello file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := IngestFile(path, Options{Subject: "math"})
	if err != nil {
		t.Fatalf("IngestFile: %v", err)
	}
	if res.Source.OriginPath != path || res.Source.Title != "notes" || res.Source.SourceType != TypeText || res.Source.Subject != "math" {
		t.Fatalf("source = %+v", res.Source)
	}
	if res.Source.ContentHash != sha256Hex([]byte("hello file\n")) {
		t.Fatalf("hash = %q", res.Source.ContentHash)
	}
	if _, err := IngestFile(filepath.Join(dir, "missing.txt"), Options{}); err == nil {
		t.Fatal("expected missing file error")
	}
}

// buildDOCX 在内存中构造包含指定 word/document.xml 的最小合法 .docx 文件。
func buildDOCX(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func buildDOCXDocument(t *testing.T, bodyXML string) []byte {
	t.Helper()
	doc := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
		`<w:body>` + bodyXML + `</w:body></w:document>`
	return buildDOCX(t, map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"></Types>`,
		"word/document.xml":   doc,
	})
}

func TestIngestDOCX_ParagraphsHeadingsTableAndMetadata(t *testing.T) {
	body := `
<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>实验报告</w:t></w:r></w:p>
<w:p><w:r><w:t>第一段</w:t><w:tab/><w:t>带制表符</w:t><w:br/><w:t>换行后</w:t></w:r></w:p>
<w:p><w:pPr><w:pStyle w:val="Heading2"/></w:pPr><w:r><w:t>数据记录</w:t></w:r></w:p>
<w:tbl>
  <w:tr>
    <w:tc><w:p><w:r><w:t>指标</w:t></w:r></w:p></w:tc>
    <w:tc><w:p><w:r><w:t>数值</w:t></w:r></w:p></w:tc>
  </w:tr>
  <w:tr>
    <w:tc><w:p><w:r><w:t>温度</w:t></w:r></w:p></w:tc>
    <w:tc><w:p><w:r><w:t>25℃</w:t></w:r></w:p></w:tc>
  </w:tr>
</w:tbl>
<w:p><w:r><w:t>结论</w:t></w:r></w:p>
`
	data := buildDOCXDocument(t, body)
	res, err := IngestBytes("report.docx", data, Options{Subject: "physics"})
	if err != nil {
		t.Fatalf("IngestBytes docx: %v", err)
	}
	if res.Source.SourceType != TypeDOCX || res.Source.Title != "report" || res.Source.Subject != "physics" {
		t.Fatalf("source = %+v", res.Source)
	}
	if len(res.Chunks) != 2 {
		t.Fatalf("chunks = %d, want 2: %+v", len(res.Chunks), res.Chunks)
	}
	c0, c1 := res.Chunks[0], res.Chunks[1]
	if c0.Heading != "实验报告" {
		t.Fatalf("chunk0 heading = %q", c0.Heading)
	}
	if !strings.Contains(c0.Content, "# 实验报告") ||
		!strings.Contains(c0.Content, "第一段\t带制表符") ||
		!strings.Contains(c0.Content, "\n换行后") {
		t.Fatalf("chunk0 content = %q", c0.Content)
	}
	if c0.StartLine != 1 || c0.EndLine != 4 {
		t.Fatalf("chunk0 lines = %d-%d, want 1-4", c0.StartLine, c0.EndLine)
	}
	if c1.Heading != "实验报告 > 数据记录" {
		t.Fatalf("chunk1 heading = %q", c1.Heading)
	}
	for _, want := range []string{"## 数据记录", "指标 | 数值", "温度 | 25℃", "结论"} {
		if !strings.Contains(c1.Content, want) {
			t.Fatalf("chunk1 missing %q in %q", want, c1.Content)
		}
	}
	if c1.StartLine != 6 || c1.EndLine != 11 {
		t.Fatalf("chunk1 lines = %d-%d, want 6-11", c1.StartLine, c1.EndLine)
	}
	for i, ch := range res.Chunks {
		if ch.ByteLen != len(ch.Content) || ch.Seq != i+1 {
			t.Fatalf("chunk %d invalid: %+v", i, ch)
		}
	}
	var meta map[string]int
	if err := json.Unmarshal([]byte(res.Source.MetadataJSON), &meta); err != nil {
		t.Fatalf("metadata: %v (%s)", err, res.Source.MetadataJSON)
	}
	if meta["paragraphs"] != 4 || meta["tables"] != 1 || meta["headings"] != 2 {
		t.Fatalf("metadata = %v", meta)
	}
}

func TestDOCXHeadingLevels(t *testing.T) {
	cases := map[string]int{
		"Heading1":  1,
		"Heading6":  6,
		"heading 2": 2,
		"3":         3,
		"标题 4":      4,
		"Title":     1,
		"Subtitle":  2,
		"Normal":    0,
		"":          0,
	}
	for style, want := range cases {
		if got := docxHeadingLevel(style); got != want {
			t.Fatalf("docxHeadingLevel(%q) = %d, want %d", style, got, want)
		}
	}
}

func TestIngestDOCX_EmptyCorruptMissingAndOversized(t *testing.T) {
	// 空文档（仅空段落）应返回 ErrEmptyContent。
	empty := buildDOCXDocument(t, `<w:p><w:r><w:t>   </w:t></w:r></w:p>`)
	if _, err := IngestBytes("empty.docx", empty, Options{}); !errors.Is(err, ErrEmptyContent) {
		t.Fatalf("empty docx err = %v, want ErrEmptyContent", err)
	}

	// 损坏的 zip。
	if _, err := IngestBytes("bad.docx", []byte("not a zip file"), Options{}); err == nil || !strings.Contains(err.Error(), "DOCX") {
		t.Fatalf("corrupt docx err = %v", err)
	}

	// 缺少 word/document.xml。
	missing := buildDOCX(t, map[string]string{"word/styles.xml": `<w:styles/>`})
	if _, err := IngestBytes("missing.docx", missing, Options{}); err == nil || !strings.Contains(err.Error(), "word/document.xml") {
		t.Fatalf("missing document.xml err = %v", err)
	}

	// 超限保护（Zip Bomb / 超大 document.xml）。
	big := buildDOCXDocument(t, `<w:p><w:r><w:t>`+strings.Repeat("长文本", 200)+`</w:t></w:r></w:p>`)
	if _, err := IngestBytes("big.docx", big, Options{MaxTextBytes: 128}); err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("oversized docx err = %v", err)
	}
}

func TestPreferPDFRows(t *testing.T) {
	const glyphs = "�践实法算习学督监有　�离距的点练训个每到点类分待出算"
	if !preferPDFRows(glyphs, "有监督学习算法实践\n算出待分类点到每个训练点的距离") {
		t.Fatal("should prefer intact text runs over broken glyphs")
	}
	for _, alt := range []string{"", "有监督学习", glyphs, "有监督学习算法实践\x01算出待分类点到每个训练点的距离"} {
		if preferPDFRows(glyphs, alt) {
			t.Fatalf("accepted degraded text %q", alt)
		}
	}
}
