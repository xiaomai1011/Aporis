package ingest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

var (
	markdownExts = map[string]bool{".md": true, ".markdown": true, ".mdx": true}
	textExts     = map[string]bool{".txt": true, ".rst": true, ".org": true, ".log": true}
	imageExts    = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".gif": true}
	extLanguages = map[string]string{
		".go": "go", ".py": "python", ".rs": "rust", ".ts": "typescript", ".tsx": "typescript",
		".js": "javascript", ".jsx": "javascript", ".java": "java", ".c": "c", ".h": "c",
		".cpp": "cpp", ".hpp": "cpp", ".cc": "cpp", ".cs": "csharp", ".rb": "ruby", ".php": "php",
		".sh": "shell", ".ps1": "powershell", ".sql": "sql", ".yaml": "yaml", ".yml": "yaml",
		".json": "json", ".toml": "toml", ".html": "html", ".css": "css",
	}
)

// IngestFile 读取本地文件并按扩展名自动分派解析。
func IngestFile(path string, opts Options) (*Result, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取文件失败: %w", err)
	}
	res, err := ingestBytes(filepath.Base(path), data, opts)
	if err != nil {
		return nil, err
	}
	res.Source.OriginPath = path
	return res, nil
}

// IngestBytes 按文件名扩展名解析内存中的资料字节，供测试与拖拽导入复用。
func IngestBytes(name string, data []byte, opts Options) (*Result, error) {
	return ingestBytes(name, data, opts)
}

// IngestImage 按真实图像魔数解析图片，不依赖文件名扩展名，适用于剪贴板截图。
func IngestImage(name string, data []byte, opts Options) (*Result, error) {
	opts = opts.normalized()
	if len(data) == 0 {
		return nil, ErrEmptyContent
	}
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		title = defaultTitle(name)
	}
	if title == "" {
		title = "剪贴板图片"
	}
	src := newSource(title, opts, data)
	return buildImageResult(data, src, opts)
}

func ingestBytes(name string, data []byte, opts Options) (*Result, error) {
	opts = opts.normalized()
	if len(data) == 0 {
		return nil, ErrEmptyContent
	}
	ext := strings.ToLower(filepath.Ext(name))
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		title = defaultTitle(name)
	}
	src := newSource(title, opts, data)

	switch {
	case markdownExts[ext]:
		text, err := normalizeText(data, opts.MaxTextBytes)
		if err != nil {
			return nil, err
		}
		src.SourceType = TypeMarkdown
		return &Result{Source: src, Chunks: chunkMarkdown(text, opts.MaxChunkBytes)}, nil
	case textExts[ext]:
		text, err := normalizeText(data, opts.MaxTextBytes)
		if err != nil {
			return nil, err
		}
		src.SourceType = TypeText
		return &Result{Source: src, Chunks: chunkText(text, opts.MaxChunkBytes)}, nil
	case extLanguages[ext] != "":
		text, err := normalizeText(data, opts.MaxTextBytes)
		if err != nil {
			return nil, err
		}
		src.SourceType = TypeCode
		src.MetadataJSON = marshalMetadata(map[string]string{"language": extLanguages[ext]})
		return &Result{Source: src, Chunks: chunkCode(text, opts.MaxChunkBytes)}, nil
	case ext == ".pdf":
		src.SourceType = TypePDF
		return parsePDF(data, src, opts)
	case ext == ".docx":
		src.SourceType = TypeDOCX
		return parseDOCX(data, src, opts)
	case imageExts[ext]:
		return buildImageResult(data, src, opts)
	default:
		if ext == "" {
			return nil, fmt.Errorf("%w: 缺少扩展名", ErrUnsupportedFormat)
		}
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedFormat, ext)
	}
}

func newSource(title string, opts Options, data []byte) memory.Source {
	now := time.Now().UTC()
	return memory.Source{
		Title:       title,
		OriginPath:  "",
		ContentHash: sha256Hex(data),
		Subject:     opts.Subject,
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
}

func defaultTitle(name string) string {
	base := filepath.Base(name)
	if base == "." || base == string(filepath.Separator) {
		return ""
	}
	return strings.TrimSuffix(base, filepath.Ext(base))
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func marshalMetadata(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// normalizeText 去除 UTF-8 BOM、校验编码、统一换行并检查大小与空内容。
func normalizeText(data []byte, maxBytes int) (string, error) {
	if len(data) > maxBytes {
		return "", fmt.Errorf("文本内容过大: %d 字节超过上限 %d 字节", len(data), maxBytes)
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(data) {
		return "", fmt.Errorf("文本内容不是有效的 UTF-8 编码")
	}
	text := string(data)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if strings.TrimSpace(text) == "" {
		return "", ErrEmptyContent
	}
	return text, nil
}
