package ingest

import (
	"bytes"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"

	"golang.org/x/image/webp"

	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

func sniffImageMIME(data []byte) (string, bool) {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}):
		return "image/png", true
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "image/jpeg", true
	case len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a"):
		return "image/gif", true
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp", true
	}
	return "", false
}

func buildImageResult(data []byte, src memory.Source, opts Options) (*Result, error) {
	if len(data) == 0 {
		return nil, ErrEmptyContent
	}
	if len(data) > opts.MaxImageBytes {
		return nil, fmt.Errorf("%w: %d 字节超过上限 %d 字节", ErrImageTooLarge, len(data), opts.MaxImageBytes)
	}
	mime, ok := sniffImageMIME(data)
	if !ok {
		return nil, ErrInvalidImage
	}
	var cfg image.Config
	var err error
	reader := bytes.NewReader(data)
	switch mime {
	case "image/png":
		cfg, err = png.DecodeConfig(reader)
	case "image/jpeg":
		cfg, err = jpeg.DecodeConfig(reader)
	case "image/gif":
		cfg, err = gif.DecodeConfig(reader)
	case "image/webp":
		cfg, err = webp.DecodeConfig(reader)
	default:
		return nil, ErrInvalidImage
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidImage, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, ErrInvalidImage
	}

	asset := &ImageAsset{
		Data:      data,
		MIME:      mime,
		Width:     cfg.Width,
		Height:    cfg.Height,
		SizeBytes: len(data),
	}
	src.SourceType = TypeImage
	src.MetadataJSON = marshalMetadata(map[string]any{
		"mime":       mime,
		"width":      cfg.Width,
		"height":     cfg.Height,
		"size_bytes": len(data),
	})
	return &Result{Source: src, Chunks: []memory.Chunk{}, Image: asset}, nil
}
