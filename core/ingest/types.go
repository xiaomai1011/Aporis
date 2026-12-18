package ingest

import (
	"errors"

	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

// 资料类型常量。
const (
	TypeMarkdown = "markdown"
	TypeText     = "txt"
	TypeCode     = "code"
	TypePDF      = "pdf"
	TypeDOCX     = "docx"
	TypeImage    = "image"
)

// 默认限制。
const (
	DefaultMaxChunkBytes = 2400
	DefaultMaxImageBytes = 10 << 20 // 10MB
	DefaultMaxTextBytes  = 20 << 20 // 20MB
)

// 哨兵错误。
var (
	ErrUnsupportedFormat = errors.New("不支持的资料格式")
	ErrPDFScannedNoText  = errors.New("该 PDF 未检测到可提取文本层，可能为纯扫描件，请转为图片或截图后使用多模态模型导入")
	ErrImageTooLarge     = errors.New("图片大小超过限制")
	ErrInvalidImage      = errors.New("无效的图片内容")
	ErrEmptyContent      = errors.New("资料内容为空")
)

// ImageAsset 表示标准化后的图片资产，供上层多模态模型消费。
type ImageAsset struct {
	Data      []byte
	MIME      string
	Width     int
	Height    int
	SizeBytes int
}

// Result 是一次资料导入的产物。
type Result struct {
	Source   memory.Source
	Chunks   []memory.Chunk
	Image    *ImageAsset
	Warnings []string
}

// Options 控制导入与切块行为。
type Options struct {
	Subject       string
	Title         string
	MaxChunkBytes int
	MaxImageBytes int
	MaxTextBytes  int
}

func (o Options) normalized() Options {
	if o.MaxChunkBytes <= 0 {
		o.MaxChunkBytes = DefaultMaxChunkBytes
	}
	if o.MaxImageBytes <= 0 {
		o.MaxImageBytes = DefaultMaxImageBytes
	}
	if o.MaxTextBytes <= 0 {
		o.MaxTextBytes = DefaultMaxTextBytes
	}
	return o
}
