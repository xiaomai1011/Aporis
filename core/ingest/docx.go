package ingest

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"

	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

const docxDocumentPath = "word/document.xml"

// docxBlock 表示从 document.xml 中提取出的一个顶层内容块（段落、标题或表格）。
type docxBlock struct {
	level int      // >0 表示标题层级（1-6）
	text  string   // 段落/标题文本
	rows  []string // 表格行（每行已按 " | " 拼接）
}

type docxParaFrame struct {
	style    string
	hasStyle bool
	text     strings.Builder
}

type docxTableFrame struct {
	rows      [][]string
	curRow    []string
	inCell    bool
	cellParas []string
}

// parseDOCX 使用纯 Go 标准库解析 .docx（OOXML）文档，提取段落、标题与表格，
// 再复用 markdown 切块策略生成带面包屑标题的分块。
func parseDOCX(data []byte, src memory.Source, opts Options) (res *Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			res = nil
			err = fmt.Errorf("解析 DOCX 失败（文件可能已损坏）: %v", r)
		}
	}()

	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("解析 DOCX 失败（文件可能已损坏或不是有效的 zip）: %w", err)
	}

	var docFile *zip.File
	for _, f := range zr.File {
		name := strings.TrimPrefix(f.Name, "/")
		if strings.EqualFold(name, docxDocumentPath) {
			docFile = f
			break
		}
	}
	if docFile == nil {
		return nil, fmt.Errorf("解析 DOCX 失败: 缺少 %s", docxDocumentPath)
	}

	rc, err := docFile.Open()
	if err != nil {
		return nil, fmt.Errorf("解析 DOCX 失败: 无法打开 %s: %w", docxDocumentPath, err)
	}
	defer rc.Close()

	// 防 Zip Bomb：限制解压后的 document.xml 字节数。
	xmlData, err := io.ReadAll(io.LimitReader(rc, int64(opts.MaxTextBytes)+1))
	if err != nil {
		return nil, fmt.Errorf("解析 DOCX 失败: 读取 %s 出错: %w", docxDocumentPath, err)
	}
	if len(xmlData) > opts.MaxTextBytes {
		return nil, fmt.Errorf("解析 DOCX 失败: %s 解压后大小超过上限 %d 字节", docxDocumentPath, opts.MaxTextBytes)
	}

	blocks, paragraphs, tables, headings, err := parseDOCXDocumentXML(xmlData)
	if err != nil {
		return nil, err
	}
	if len(blocks) == 0 {
		return nil, ErrEmptyContent
	}

	mdLines := renderDOCXBlocks(blocks)
	mdText := strings.Join(mdLines, "\n")
	if strings.TrimSpace(mdText) == "" {
		return nil, ErrEmptyContent
	}
	chunks := chunkMarkdown(mdText, opts.MaxChunkBytes)
	if len(chunks) == 0 {
		return nil, ErrEmptyContent
	}

	src.MetadataJSON = marshalMetadata(map[string]int{
		"paragraphs": paragraphs,
		"tables":     tables,
		"headings":   headings,
	})
	return &Result{Source: src, Chunks: chunks}, nil
}

// parseDOCXDocumentXML 流式解析 word/document.xml，按文档顺序收集顶层块。
func parseDOCXDocumentXML(xmlData []byte) (blocks []docxBlock, paragraphs, tables, headings int, err error) {
	dec := xml.NewDecoder(bytes.NewReader(xmlData))

	var pStack []*docxParaFrame
	var tblStack []*docxTableFrame
	pPrDepth := 0
	tDepth := 0

	for {
		tok, derr := dec.Token()
		if derr == io.EOF {
			break
		}
		if derr != nil {
			return nil, 0, 0, 0, fmt.Errorf("解析 DOCX 文档内容失败: %w", derr)
		}

		switch t := tok.(type) {
		case xml.StartElement:
			local := t.Name.Local
			switch local {
			case "pPr":
				pPrDepth++
			case "p":
				pStack = append(pStack, &docxParaFrame{})
			case "pStyle":
				if pPrDepth > 0 && len(pStack) > 0 {
					top := pStack[len(pStack)-1]
					if !top.hasStyle {
						top.style = docxAttr(t, "val")
						top.hasStyle = true
					}
				}
			case "t":
				if pPrDepth == 0 && len(pStack) > 0 {
					tDepth++
				}
			case "tab":
				if pPrDepth == 0 && len(pStack) > 0 {
					pStack[len(pStack)-1].text.WriteByte('\t')
				}
			case "br", "cr":
				if pPrDepth == 0 && len(pStack) > 0 {
					pStack[len(pStack)-1].text.WriteByte('\n')
				}
			case "tbl":
				tblStack = append(tblStack, &docxTableFrame{})
			case "tr":
				if len(tblStack) > 0 {
					top := tblStack[len(tblStack)-1]
					top.curRow = nil
					top.inCell = false
					top.cellParas = nil
				}
			case "tc":
				if len(tblStack) > 0 {
					top := tblStack[len(tblStack)-1]
					top.inCell = true
					top.cellParas = nil
				}
			}

		case xml.CharData:
			if tDepth > 0 && len(pStack) > 0 {
				pStack[len(pStack)-1].text.Write(t)
			}

		case xml.EndElement:
			local := t.Name.Local
			switch local {
			case "pPr":
				if pPrDepth > 0 {
					pPrDepth--
				}
			case "t":
				if tDepth > 0 {
					tDepth--
				}
			case "p":
				if len(pStack) == 0 {
					continue
				}
				frame := pStack[len(pStack)-1]
				pStack = pStack[:len(pStack)-1]
				text := normalizeDOCXParagraph(frame.text.String())
				if len(pStack) > 0 {
					// 嵌套段落（如文本框）合并进外层段落。
					pStack[len(pStack)-1].text.WriteString(text)
					continue
				}
				if text == "" {
					continue
				}
				if len(tblStack) > 0 {
					top := tblStack[len(tblStack)-1]
					if top.inCell {
						top.cellParas = append(top.cellParas, text)
						continue
					}
				}
				if lvl := docxHeadingLevel(frame.style); lvl > 0 {
					headingText := collapseDOCXInline(text)
					if headingText == "" {
						continue
					}
					blocks = append(blocks, docxBlock{level: lvl, text: headingText})
					paragraphs++
					headings++
					continue
				}
				blocks = append(blocks, docxBlock{text: text})
				paragraphs++
			case "tc":
				if len(tblStack) > 0 {
					top := tblStack[len(tblStack)-1]
					cellText := collapseDOCXInline(strings.Join(top.cellParas, " "))
					top.curRow = append(top.curRow, cellText)
					top.inCell = false
					top.cellParas = nil
				}
			case "tr":
				if len(tblStack) > 0 {
					top := tblStack[len(tblStack)-1]
					if hasNonEmptyDOCXCell(top.curRow) {
						top.rows = append(top.rows, top.curRow)
					}
					top.curRow = nil
				}
			case "tbl":
				if len(tblStack) == 0 {
					continue
				}
				frame := tblStack[len(tblStack)-1]
				tblStack = tblStack[:len(tblStack)-1]
				if len(frame.rows) == 0 {
					continue
				}
				rendered := renderDOCXTable(frame.rows)
				if len(tblStack) > 0 {
					parent := tblStack[len(tblStack)-1]
					if parent.inCell {
						parent.cellParas = append(parent.cellParas, strings.Join(rendered, " "))
						continue
					}
				}
				blocks = append(blocks, docxBlock{rows: rendered})
				tables++
			}
		}
	}

	return blocks, paragraphs, tables, headings, nil
}

func docxAttr(se xml.StartElement, local string) string {
	for _, a := range se.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// normalizeDOCXParagraph 统一换行、去除每行尾部空白并裁剪首尾空白。
func normalizeDOCXParagraph(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	rawLines := strings.Split(s, "\n")
	for i, l := range rawLines {
		rawLines[i] = strings.TrimRight(l, " \t")
	}
	return strings.TrimSpace(strings.Join(rawLines, "\n"))
}

// collapseDOCXInline 将标题/单元格文本压成单行。
func collapseDOCXInline(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return strings.Join(strings.Fields(s), " ")
}

func hasNonEmptyDOCXCell(cells []string) bool {
	for _, c := range cells {
		if strings.TrimSpace(c) != "" {
			return true
		}
	}
	return false
}

func renderDOCXTable(rows [][]string) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, strings.Join(row, " | "))
	}
	return out
}

// docxHeadingLevel 根据段落样式名识别标题层级，无法识别返回 0。
func docxHeadingLevel(style string) int {
	lower := strings.ToLower(strings.TrimSpace(style))
	if lower == "" {
		return 0
	}
	switch lower {
	case "title":
		return 1
	case "subtitle":
		return 2
	}
	compact := strings.ReplaceAll(lower, " ", "")
	compact = strings.ReplaceAll(compact, "　", "")
	switch compact {
	case "heading1", "标题1", "1":
		return 1
	case "heading2", "标题2", "2":
		return 2
	case "heading3", "标题3", "3":
		return 3
	case "heading4", "标题4", "4":
		return 4
	case "heading5", "标题5", "5":
		return 5
	case "heading6", "标题6", "6":
		return 6
	}
	return 0
}

// renderDOCXBlocks 将块序列渲染为 Markdown 文本行，块之间以空行分隔。
func renderDOCXBlocks(blocks []docxBlock) []string {
	var lines []string
	for i, b := range blocks {
		if i > 0 {
			lines = append(lines, "")
		}
		switch {
		case b.level > 0:
			lines = append(lines, strings.Repeat("#", b.level)+" "+b.text)
		case len(b.rows) > 0:
			lines = append(lines, b.rows...)
		default:
			lines = append(lines, strings.Split(b.text, "\n")...)
		}
	}
	return lines
}
