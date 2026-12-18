package grounding

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

const (
	maxQueryRunes   = 80
	maxSnippetRunes = 240
	contextHeader   = "[联网参考依据 - 仅供参考与核实，如与导入原文一致则相互印证，若有差异须如实说明]"
)

// Grounder 负责清洗查询、调用搜索适配器并生成可追溯的引用与上下文。
type Grounder struct {
	cfg      Config
	searcher Searcher
}

// NewGrounder 构造联网查证器；未显式提供 searcher 时按配置自动组装。
func NewGrounder(cfg Config, searcher Searcher) *Grounder {
	if searcher == nil {
		searcher = NewSearcherFromConfig(cfg, nil)
	}
	return &Grounder{cfg: cfg, searcher: searcher}
}

// NormalizeQuery 去除多余空白、换行与常见中文口语前缀，并按 rune 截断到 80 字。
func NormalizeQuery(raw string) string {
	q := strings.Join(strings.Fields(raw), " ")
	q = strings.TrimSpace(q)
	for {
		trimmed := strings.TrimLeft(q, " \t\r\n，,。.、:：;；?？!！")
		if trimmed != q {
			q = trimmed
			continue
		}
		changed := false
		for _, prefix := range chinesePrefixes {
			if strings.HasPrefix(q, prefix) {
				q = strings.TrimSpace(strings.TrimPrefix(q, prefix))
				changed = true
				break
			}
		}
		if !changed {
			break
		}
	}
	q = strings.TrimSpace(q)
	return truncateRunes(q, maxQueryRunes)
}

// chinesePrefixes 按长度从长到短排列，避免短前缀抢先匹配。
var chinesePrefixes = []string{
	"请帮我解释一下",
	"请帮我查一下",
	"帮我解释一下",
	"麻烦帮我查一下",
	"麻烦问一下",
	"我想问一下",
	"请问一下",
	"帮我查一下",
	"你能告诉我",
	"可以告诉我",
	"帮我解释",
	"帮我查",
	"我想问",
	"我想知道",
	"请问",
	"麻烦问",
	"解释一下",
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// Ground 执行一次联网查证。任何错误都会转化为 Warnings，不会向调用方抛出致命错误。
func (g *Grounder) Ground(ctx context.Context, rawQuery string) Outcome {
	if g == nil || !g.cfg.Enabled || g.searcher == nil {
		return Outcome{}
	}
	query := NormalizeQuery(rawQuery)
	if query == "" {
		return Outcome{}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	timeout := g.cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultConfig().Timeout
	}
	maxResults := g.cfg.MaxResults
	if maxResults <= 0 {
		maxResults = DefaultConfig().MaxResults
	}

	start := time.Now()
	outcome := Outcome{
		Query:    query,
		Provider: g.searcher.Name(),
	}

	searchCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rawResults, err := g.searcher.Search(searchCtx, query, maxResults)
	if wp, ok := g.searcher.(interface{ Warnings() []string }); ok {
		outcome.Warnings = append(outcome.Warnings, wp.Warnings()...)
	}
	if err != nil {
		outcome.Warnings = append(outcome.Warnings, fmt.Sprintf("联网查证失败(%s): %v", g.searcher.Name(), err))
		outcome.LatencyMs = time.Since(start).Milliseconds()
		return outcome
	}

	seen := make(map[string]struct{}, len(rawResults))
	results := make([]SearchResult, 0, len(rawResults))
	for _, res := range rawResults {
		if _, dup := seen[res.URL]; dup {
			continue
		}
		seen[res.URL] = struct{}{}
		res.Snippet = truncateRunes(res.Snippet, maxSnippetRunes)
		results = append(results, res)
		if len(results) >= maxResults {
			break
		}
	}
	outcome.Results = results
	if len(results) > 0 && outcome.Provider == "fallback" && results[0].Source != "" {
		outcome.Provider = results[0].Source
	}

	if len(results) > 0 {
		citations := make([]memory.Citation, 0, len(results))
		var b strings.Builder
		b.WriteString(contextHeader)
		for i, res := range results {
			citations = append(citations, memory.Citation{
				Label:   res.Title,
				URL:     res.URL,
				Locator: "联网参考(" + res.Source + ")",
			})
			fmt.Fprintf(&b, "\n%d. %s (%s)", i+1, res.Title, res.URL)
			if res.Snippet != "" {
				fmt.Fprintf(&b, "\n   %s", res.Snippet)
			}
		}
		outcome.Citations = citations
		outcome.ContextText = b.String()
	}

	outcome.LatencyMs = time.Since(start).Milliseconds()
	return outcome
}
