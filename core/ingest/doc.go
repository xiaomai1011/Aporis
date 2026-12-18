// Package ingest 读取并解析导入资料，产出可溯源的结构化内容。
//
// Phase 1 支持 Markdown、纯文本、常见源码、文字型 PDF（纯 Go 零 CGO）与图片，
// 复用 core/memory 的 Source/Chunk 结构，保留精确行号与标题层级。
package ingest
