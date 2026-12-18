package grounding

import (
	"context"
	"time"

	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

// SearchResult 是一条经联网检索获得的可追溯参考条目。
type SearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
	Source  string `json:"source"` // 提供方标识：wikipedia / duckduckgo / tavily / bocha
}

// Searcher 是可插拔外部搜索适配器接口。
type Searcher interface {
	Name() string
	Search(ctx context.Context, query string, maxResults int) ([]SearchResult, error)
}

// Config 配置联网查证行为。
type Config struct {
	Enabled    bool
	Provider   string // "auto" | "wikipedia" | "duckduckgo" | "tavily" | "bocha" | "off"
	APIKey     string // 仅 tavily / bocha 需要
	Endpoint   string // 可选覆盖上游 URL（便于单测或自建代理）
	Timeout    time.Duration
	MaxResults int
}

// Outcome 汇总一次联网查证的结果与诊断信息（供 Harness 透视消费）。
type Outcome struct {
	Query       string
	Provider    string
	Results     []SearchResult
	Citations   []memory.Citation
	ContextText string
	Warnings    []string
	LatencyMs   int64
}

// DefaultConfig 返回开箱即用的默认联网查证配置。
func DefaultConfig() Config {
	return Config{
		Enabled:    true,
		Provider:   "auto",
		Timeout:    6 * time.Second,
		MaxResults: 3,
	}
}
