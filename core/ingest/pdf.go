package ingest

import (
	"bytes"
	"fmt"
	"strings"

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
		text, perr := page.GetPlainText(nil)
		if perr != nil {
			return nil, fmt.Errorf("解析 PDF 第 %d 页失败: %w", i, perr)
		}
		text = cleanPDFText(text)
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
