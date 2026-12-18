package grounding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	userAgent         = "Aporis-Learning-Harness/0.7"
	maxResponseBytes  = 1 << 20 // 1MB
	defaultMaxResults = 3
)

var defaultHTTPClient = &http.Client{}

func httpClientOr(client *http.Client) *http.Client {
	if client != nil {
		return client
	}
	return defaultHTTPClient
}

// doJSONRequest 发送请求并读取受上限保护的响应体，统一注入 User-Agent。
func doJSONRequest(ctx context.Context, client *http.Client, method, endpoint string, body []byte, headers map[string]string) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := httpClientOr(client).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s %s: HTTP %d: %s", method, endpoint, resp.StatusCode, truncateRunes(strings.TrimSpace(string(data)), 200))
	}
	return data, nil
}

func clampMaxResults(n int) int {
	if n <= 0 {
		return defaultMaxResults
	}
	return n
}

func withQuery(endpoint string, params url.Values) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	q := u.Query()
	for k, vals := range params {
		for _, v := range vals {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func containsChinese(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Wikipedia
// ---------------------------------------------------------------------------

var htmlTagRe = regexp.MustCompile(`<[^>]*>`)

// WikipediaSearcher 通过 MediaWiki 官方 JSON API 检索维基百科词条。
type WikipediaSearcher struct {
	Endpoint string // 为空时按查询语言自动选择 zh/en 官方端点
	Client   *http.Client
}

// NewWikipediaSearcher 构造维基百科检索器。
func NewWikipediaSearcher(endpoint string, client *http.Client) *WikipediaSearcher {
	return &WikipediaSearcher{Endpoint: endpoint, Client: client}
}

func (s *WikipediaSearcher) Name() string { return "wikipedia" }

func wikipediaLang(query string) string {
	if containsChinese(query) {
		return "zh"
	}
	return "en"
}

func wikipediaEndpoint(query string) string {
	return "https://" + wikipediaLang(query) + ".wikipedia.org/w/api.php"
}

func cleanWikiSnippet(s string) string {
	s = htmlTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	return strings.Join(strings.Fields(s), " ")
}

type wikipediaResponse struct {
	Query struct {
		Search []struct {
			Title   string `json:"title"`
			Snippet string `json:"snippet"`
		} `json:"search"`
	} `json:"query"`
}

func containsLatinLetter(s string) bool {
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

func (s *WikipediaSearcher) searchLang(ctx context.Context, lang, query string, maxResults int) ([]SearchResult, error) {
	endpoint := s.Endpoint
	if endpoint == "" {
		endpoint = "https://" + lang + ".wikipedia.org/w/api.php"
	}
	target, err := withQuery(endpoint, url.Values{
		"action":   {"query"},
		"list":     {"search"},
		"srsearch": {query},
		"srlimit":  {fmt.Sprintf("%d", maxResults)},
		"utf8":     {"1"},
		"format":   {"json"},
	})
	if err != nil {
		return nil, fmt.Errorf("wikipedia: invalid endpoint: %w", err)
	}

	data, err := doJSONRequest(ctx, s.Client, http.MethodGet, target, nil, nil)
	if err != nil {
		return nil, err
	}
	var resp wikipediaResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("wikipedia: decode response: %w", err)
	}

	results := make([]SearchResult, 0, len(resp.Query.Search))
	for _, item := range resp.Query.Search {
		title := strings.TrimSpace(item.Title)
		if title == "" {
			continue
		}
		results = append(results, SearchResult{
			Title:   title,
			URL:     "https://" + lang + ".wikipedia.org/wiki/" + url.PathEscape(title),
			Snippet: cleanWikiSnippet(item.Snippet),
			Source:  "wikipedia",
		})
		if len(results) >= maxResults {
			break
		}
	}
	return results, nil
}

func (s *WikipediaSearcher) Search(ctx context.Context, query string, maxResults int) ([]SearchResult, error) {
	maxResults = clampMaxResults(maxResults)
	lang := wikipediaLang(query)
	results, err := s.searchLang(ctx, lang, query, maxResults)
	if err != nil {
		return nil, err
	}
	// 中文维基对混合中英文技术词条常返回空结果：仅在未自定义端点且查询含英文字母时，
	// 自动用英文维基兜底查一次。
	if len(results) == 0 && s.Endpoint == "" && lang == "zh" && containsLatinLetter(query) {
		if enResults, enErr := s.searchLang(ctx, "en", query, maxResults); enErr == nil && len(enResults) > 0 {
			return enResults, nil
		}
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// DuckDuckGo Instant Answer
// ---------------------------------------------------------------------------

// DuckDuckGoSearcher 通过 DuckDuckGo Instant Answer JSON API 检索摘要与相关主题。
type DuckDuckGoSearcher struct {
	Endpoint string // 为空时使用 https://api.duckduckgo.com/
	Client   *http.Client
}

// NewDuckDuckGoSearcher 构造 DuckDuckGo 检索器。
func NewDuckDuckGoSearcher(endpoint string, client *http.Client) *DuckDuckGoSearcher {
	return &DuckDuckGoSearcher{Endpoint: endpoint, Client: client}
}

func (s *DuckDuckGoSearcher) Name() string { return "duckduckgo" }

type ddgTopic struct {
	Text     string     `json:"Text"`
	FirstURL string     `json:"FirstURL"`
	Topics   []ddgTopic `json:"Topics"`
}

type ddgResponse struct {
	Heading       string     `json:"Heading"`
	AbstractText  string     `json:"AbstractText"`
	AbstractURL   string     `json:"AbstractURL"`
	RelatedTopics []ddgTopic `json:"RelatedTopics"`
}

func collectDDGTopics(topics []ddgTopic, out *[]SearchResult, max int) {
	for _, t := range topics {
		if len(*out) >= max {
			return
		}
		if len(t.Topics) > 0 {
			collectDDGTopics(t.Topics, out, max)
			continue
		}
		text := strings.TrimSpace(t.Text)
		firstURL := strings.TrimSpace(t.FirstURL)
		if text == "" || firstURL == "" {
			continue
		}
		*out = append(*out, SearchResult{
			Title:   text,
			URL:     firstURL,
			Snippet: text,
			Source:  "duckduckgo",
		})
	}
}

func (s *DuckDuckGoSearcher) Search(ctx context.Context, query string, maxResults int) ([]SearchResult, error) {
	maxResults = clampMaxResults(maxResults)
	endpoint := s.Endpoint
	if endpoint == "" {
		endpoint = "https://api.duckduckgo.com/"
	}
	target, err := withQuery(endpoint, url.Values{
		"q":             {query},
		"format":        {"json"},
		"no_html":       {"1"},
		"skip_disambig": {"1"},
	})
	if err != nil {
		return nil, fmt.Errorf("duckduckgo: invalid endpoint: %w", err)
	}

	data, err := doJSONRequest(ctx, s.Client, http.MethodGet, target, nil, nil)
	if err != nil {
		return nil, err
	}
	var resp ddgResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("duckduckgo: decode response: %w", err)
	}

	results := make([]SearchResult, 0, maxResults)
	abstractText := strings.TrimSpace(resp.AbstractText)
	abstractURL := strings.TrimSpace(resp.AbstractURL)
	if abstractText != "" && abstractURL != "" {
		title := strings.TrimSpace(resp.Heading)
		if title == "" {
			title = abstractText
		}
		results = append(results, SearchResult{
			Title:   title,
			URL:     abstractURL,
			Snippet: abstractText,
			Source:  "duckduckgo",
		})
	}
	if len(results) < maxResults {
		collectDDGTopics(resp.RelatedTopics, &results, maxResults)
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// Tavily
// ---------------------------------------------------------------------------

// TavilySearcher 通过 Tavily Search API 执行专业联网检索。
type TavilySearcher struct {
	APIKey   string
	Endpoint string // 为空时使用 https://api.tavily.com/search
	Client   *http.Client
}

// NewTavilySearcher 构造 Tavily 检索器。
func NewTavilySearcher(apiKey, endpoint string, client *http.Client) *TavilySearcher {
	return &TavilySearcher{APIKey: apiKey, Endpoint: endpoint, Client: client}
}

func (s *TavilySearcher) Name() string { return "tavily" }

type tavilyRequest struct {
	APIKey      string `json:"api_key"`
	Query       string `json:"query"`
	MaxResults  int    `json:"max_results"`
	SearchDepth string `json:"search_depth"`
}

type tavilyResponse struct {
	Results []struct {
		Title   string `json:"title"`
		URL     string `json:"url"`
		Content string `json:"content"`
	} `json:"results"`
}

func (s *TavilySearcher) Search(ctx context.Context, query string, maxResults int) ([]SearchResult, error) {
	if strings.TrimSpace(s.APIKey) == "" {
		return nil, errors.New("tavily: API key is required")
	}
	maxResults = clampMaxResults(maxResults)
	endpoint := s.Endpoint
	if endpoint == "" {
		endpoint = "https://api.tavily.com/search"
	}
	payload, err := json.Marshal(tavilyRequest{
		APIKey:      s.APIKey,
		Query:       query,
		MaxResults:  maxResults,
		SearchDepth: "basic",
	})
	if err != nil {
		return nil, err
	}

	data, err := doJSONRequest(ctx, s.Client, http.MethodPost, endpoint, payload, nil)
	if err != nil {
		return nil, err
	}
	var resp tavilyResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("tavily: decode response: %w", err)
	}

	results := make([]SearchResult, 0, len(resp.Results))
	for _, item := range resp.Results {
		title := strings.TrimSpace(item.Title)
		itemURL := strings.TrimSpace(item.URL)
		if title == "" && itemURL == "" {
			continue
		}
		results = append(results, SearchResult{
			Title:   title,
			URL:     itemURL,
			Snippet: strings.TrimSpace(item.Content),
			Source:  "tavily",
		})
		if len(results) >= maxResults {
			break
		}
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// Bocha（博查）
// ---------------------------------------------------------------------------

// BochaSearcher 通过博查 Web Search API 执行专业联网检索。
type BochaSearcher struct {
	APIKey   string
	Endpoint string // 为空时使用 https://api.bochaai.com/v1/web-search
	Client   *http.Client
}

// NewBochaSearcher 构造博查检索器。
func NewBochaSearcher(apiKey, endpoint string, client *http.Client) *BochaSearcher {
	return &BochaSearcher{APIKey: apiKey, Endpoint: endpoint, Client: client}
}

func (s *BochaSearcher) Name() string { return "bocha" }

type bochaRequest struct {
	Query   string `json:"query"`
	Count   int    `json:"count"`
	Summary bool   `json:"summary"`
}

type bochaResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		WebPages struct {
			Value []struct {
				Name    string `json:"name"`
				URL     string `json:"url"`
				Snippet string `json:"snippet"`
				Summary string `json:"summary"`
			} `json:"value"`
		} `json:"webPages"`
	} `json:"data"`
}

func (s *BochaSearcher) Search(ctx context.Context, query string, maxResults int) ([]SearchResult, error) {
	if strings.TrimSpace(s.APIKey) == "" {
		return nil, errors.New("bocha: API key is required")
	}
	maxResults = clampMaxResults(maxResults)
	endpoint := s.Endpoint
	if endpoint == "" {
		endpoint = "https://api.bochaai.com/v1/web-search"
	}
	payload, err := json.Marshal(bochaRequest{
		Query:   query,
		Count:   maxResults,
		Summary: true,
	})
	if err != nil {
		return nil, err
	}

	data, err := doJSONRequest(ctx, s.Client, http.MethodPost, endpoint, payload, map[string]string{
		"Authorization": "Bearer " + s.APIKey,
	})
	if err != nil {
		return nil, err
	}
	var resp bochaResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("bocha: decode response: %w", err)
	}
	if resp.Code != 0 && resp.Code != 200 && len(resp.Data.WebPages.Value) == 0 {
		msg := strings.TrimSpace(resp.Msg)
		if msg == "" {
			msg = "unknown error"
		}
		return nil, fmt.Errorf("bocha: API error (%d): %s", resp.Code, msg)
	}

	results := make([]SearchResult, 0, len(resp.Data.WebPages.Value))
	for _, item := range resp.Data.WebPages.Value {
		title := strings.TrimSpace(item.Name)
		itemURL := strings.TrimSpace(item.URL)
		if title == "" && itemURL == "" {
			continue
		}
		snippet := strings.TrimSpace(item.Snippet)
		if snippet == "" {
			snippet = strings.TrimSpace(item.Summary)
		}
		results = append(results, SearchResult{
			Title:   title,
			URL:     itemURL,
			Snippet: snippet,
			Source:  "bocha",
		})
		if len(results) >= maxResults {
			break
		}
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// Fallback
// ---------------------------------------------------------------------------

// FallbackSearcher 按顺序尝试多个搜索提供方，首个返回非空结果的提供方生效。
type FallbackSearcher struct {
	Searchers []Searcher

	mu       sync.Mutex
	warnings []string
}

// NewFallbackSearcher 构造顺序降级检索器。
func NewFallbackSearcher(searchers ...Searcher) *FallbackSearcher {
	return &FallbackSearcher{Searchers: searchers}
}

func (f *FallbackSearcher) Name() string { return "fallback" }

// Warnings 返回最近一次 Search 过程中记录的降级告警。
func (f *FallbackSearcher) Warnings() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.warnings) == 0 {
		return nil
	}
	out := make([]string, len(f.warnings))
	copy(out, f.warnings)
	return out
}

func (f *FallbackSearcher) addWarning(msg string) {
	f.mu.Lock()
	f.warnings = append(f.warnings, msg)
	f.mu.Unlock()
}

func (f *FallbackSearcher) Search(ctx context.Context, query string, maxResults int) ([]SearchResult, error) {
	f.mu.Lock()
	f.warnings = nil
	f.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	searchers := make([]Searcher, 0, len(f.Searchers))
	for _, s := range f.Searchers {
		if s != nil {
			searchers = append(searchers, s)
		}
	}

	var lastErr error
	for i, s := range searchers {
		searchCtx := ctx
		var cancel context.CancelFunc
		// 为非最后一个检索器分配有界子超时，防止首个源偶发卡顿吃光全部超时预算。
		if i < len(searchers)-1 {
			if deadline, ok := ctx.Deadline(); ok {
				remaining := time.Until(deadline)
				if remaining > 0 {
					remainingCount := len(searchers) - i
					budget := remaining / time.Duration(remainingCount)
					if budget < 1500*time.Millisecond {
						budget = 1500 * time.Millisecond
					}
					if budget > 4500*time.Millisecond {
						budget = 4500 * time.Millisecond
					}
					if budget > remaining {
						budget = remaining
					}
					if budget > 0 {
						searchCtx, cancel = context.WithTimeout(ctx, budget)
					}
				}
			}
		}
		results, err := s.Search(searchCtx, query, maxResults)
		if cancel != nil {
			cancel()
		}
		if err != nil {
			f.addWarning(fmt.Sprintf("%s 检索失败: %v", s.Name(), err))
			lastErr = err
			if ctx.Err() != nil {
				break
			}
			continue
		}
		if len(results) > 0 {
			return results, nil
		}
		f.addWarning(fmt.Sprintf("%s 未返回结果", s.Name()))
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, nil
}

// NewSearcherFromConfig 根据配置组装搜索适配器；关闭时返回 nil。
func NewSearcherFromConfig(cfg Config, client *http.Client) Searcher {
	if !cfg.Enabled {
		return nil
	}
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "" {
		provider = "auto"
	}
	switch provider {
	case "off":
		return nil
	case "tavily":
		return NewTavilySearcher(cfg.APIKey, cfg.Endpoint, client)
	case "bocha":
		return NewBochaSearcher(cfg.APIKey, cfg.Endpoint, client)
	case "wikipedia":
		return NewWikipediaSearcher(cfg.Endpoint, client)
	case "duckduckgo":
		return NewDuckDuckGoSearcher(cfg.Endpoint, client)
	default: // "auto" 及未知值
		var chain []Searcher
		if strings.TrimSpace(cfg.APIKey) != "" {
			chain = append(chain, NewTavilySearcher(cfg.APIKey, cfg.Endpoint, client))
		}
		chain = append(chain,
			NewWikipediaSearcher(cfg.Endpoint, client),
			NewDuckDuckGoSearcher(cfg.Endpoint, client),
		)
		return NewFallbackSearcher(chain...)
	}
}
