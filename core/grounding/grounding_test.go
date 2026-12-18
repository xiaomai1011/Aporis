package grounding

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestWikipediaSearcherRoutingAndCleanup(t *testing.T) {
	var gotUA string
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotQuery = r.URL.Query()
		if r.Method != http.MethodGet {
			t.Errorf("expected GET, got %s", r.Method)
		}
		if r.URL.Path != "/w/api.php" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"query":{"search":[
			{"title":"牛顿第二定律","snippet":"<span class=\"searchmatch\">牛顿</span>第二定律 &amp; 运动规律"},
			{"title":"Second law of motion","snippet":"<b>Force</b> equals mass &quot;times&quot; acceleration"}
		]}}`)
	}))
	defer srv.Close()

	s := NewWikipediaSearcher(srv.URL+"/w/api.php", srv.Client())
	results, err := s.Search(context.Background(), "牛顿第二定律", 2)
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if gotUA != "Aporis-Learning-Harness/0.7" {
		t.Errorf("unexpected User-Agent: %q", gotUA)
	}
	if gotQuery.Get("action") != "query" || gotQuery.Get("list") != "search" ||
		gotQuery.Get("srsearch") != "牛顿第二定律" || gotQuery.Get("srlimit") != "2" ||
		gotQuery.Get("utf8") != "1" || gotQuery.Get("format") != "json" {
		t.Errorf("unexpected query params: %v", gotQuery)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	first := results[0]
	if first.Title != "牛顿第二定律" {
		t.Errorf("unexpected title %q", first.Title)
	}
	wantURL := "https://zh.wikipedia.org/wiki/" + url.PathEscape("牛顿第二定律")
	if first.URL != wantURL {
		t.Errorf("unexpected URL %q, want %q", first.URL, wantURL)
	}
	if first.Snippet != "牛顿第二定律 & 运动规律" {
		t.Errorf("snippet not cleaned: %q", first.Snippet)
	}
	if first.Source != "wikipedia" {
		t.Errorf("unexpected source %q", first.Source)
	}
	second := results[1]
	if second.URL != "https://zh.wikipedia.org/wiki/"+url.PathEscape("Second law of motion") {
		t.Errorf("unexpected second URL %q", second.URL)
	}
	if second.Snippet != `Force equals mass "times" acceleration` {
		t.Errorf("second snippet not cleaned: %q", second.Snippet)
	}

	// 英文查询应路由到 en.wikipedia.org。
	if lang := wikipediaLang("Newton's second law"); lang != "en" {
		t.Errorf("expected en lang, got %q", lang)
	}
	if ep := wikipediaEndpoint("Newton's second law"); ep != "https://en.wikipedia.org/w/api.php" {
		t.Errorf("unexpected en endpoint %q", ep)
	}
	if ep := wikipediaEndpoint("牛顿第二定律"); ep != "https://zh.wikipedia.org/w/api.php" {
		t.Errorf("unexpected zh endpoint %q", ep)
	}

	// maxResults 截断。
	results, err = s.Search(context.Background(), "牛顿", 1)
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if len(results) != 1 {
		t.Errorf("expected 1 result after clamp, got %d", len(results))
	}
}

func TestWikipediaSearcherEnglishURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"query":{"search":[{"title":"Newton's laws of motion","snippet":"classical mechanics"}]}}`)
	}))
	defer srv.Close()

	s := NewWikipediaSearcher(srv.URL, srv.Client())
	results, err := s.Search(context.Background(), "Newton's laws of motion", 3)
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	want := "https://en.wikipedia.org/wiki/" + url.PathEscape("Newton's laws of motion")
	if results[0].URL != want {
		t.Errorf("URL = %q, want %q", results[0].URL, want)
	}
}

func TestWikipediaSearcherHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	s := NewWikipediaSearcher(srv.URL, srv.Client())
	if _, err := s.Search(context.Background(), "test", 3); err == nil {
		t.Fatal("expected error on HTTP 500")
	}
}

func TestDuckDuckGoSearcherAbstractAndNestedTopics(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		_, _ = io.WriteString(w, `{
			"Heading":"Newton's laws of motion",
			"AbstractText":"Newton's laws describe motion.",
			"AbstractURL":"https://en.wikipedia.org/wiki/Newton%27s_laws_of_motion",
			"RelatedTopics":[
				{"Text":"First law","FirstURL":"https://example.com/first"},
				{"Name":"Group","Topics":[
					{"Text":"Second law","FirstURL":"https://example.com/second"},
					{"Text":"Third law","FirstURL":"https://example.com/third"}
				]},
				{"Text":"No URL topic"}
			]
		}`)
	}))
	defer srv.Close()

	s := NewDuckDuckGoSearcher(srv.URL+"/", srv.Client())
	results, err := s.Search(context.Background(), "newton laws", 3)
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if gotQuery.Get("q") != "newton laws" || gotQuery.Get("format") != "json" ||
		gotQuery.Get("no_html") != "1" || gotQuery.Get("skip_disambig") != "1" {
		t.Errorf("unexpected query params: %v", gotQuery)
	}
	if len(results) != 3 {
		t.Fatalf("expected 3 results, got %d: %+v", len(results), results)
	}
	if results[0].Title != "Newton's laws of motion" || results[0].URL != "https://en.wikipedia.org/wiki/Newton%27s_laws_of_motion" ||
		results[0].Snippet != "Newton's laws describe motion." || results[0].Source != "duckduckgo" {
		t.Errorf("unexpected abstract result: %+v", results[0])
	}
	if results[1].URL != "https://example.com/first" {
		t.Errorf("unexpected second result: %+v", results[1])
	}
	if results[2].URL != "https://example.com/second" {
		t.Errorf("unexpected nested topic result: %+v", results[2])
	}
}

func TestDuckDuckGoSearcherEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"Heading":"","AbstractText":"","AbstractURL":"","RelatedTopics":[]}`)
	}))
	defer srv.Close()

	s := NewDuckDuckGoSearcher(srv.URL, srv.Client())
	results, err := s.Search(context.Background(), "nothing", 3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("expected empty results, got %d", len(results))
	}
}

func TestTavilySearcher(t *testing.T) {
	var gotMethod, gotContentType string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotContentType = r.Header.Get("Content-Type")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_, _ = io.WriteString(w, `{"results":[
			{"title":"Tavily Result","url":"https://example.com/t","content":"Tavily content"}
		]}`)
	}))
	defer srv.Close()

	s := NewTavilySearcher("secret-key", srv.URL, srv.Client())
	results, err := s.Search(context.Background(), "quantum", 4)
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("expected POST, got %s", gotMethod)
	}
	if gotContentType != "application/json" {
		t.Errorf("unexpected Content-Type %q", gotContentType)
	}
	if gotBody["api_key"] != "secret-key" || gotBody["query"] != "quantum" ||
		gotBody["max_results"] != float64(4) || gotBody["search_depth"] != "basic" {
		t.Errorf("unexpected request body: %v", gotBody)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	want := SearchResult{Title: "Tavily Result", URL: "https://example.com/t", Snippet: "Tavily content", Source: "tavily"}
	if results[0] != want {
		t.Errorf("result = %+v, want %+v", results[0], want)
	}
}

func TestTavilySearcherMissingKey(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
	}))
	defer srv.Close()

	s := NewTavilySearcher("", srv.URL, srv.Client())
	if _, err := s.Search(context.Background(), "q", 3); err == nil {
		t.Fatal("expected error when API key missing")
	}
	if atomic.LoadInt32(&calls) != 0 {
		t.Errorf("server should not be called without API key")
	}
}

func TestBochaSearcher(t *testing.T) {
	var gotAuth, gotMethod string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotMethod = r.Method
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_, _ = io.WriteString(w, `{"code":200,"msg":"ok","data":{"webPages":{"value":[
			{"name":"Bocha One","url":"https://example.com/b1","snippet":"short snippet","summary":"long summary"},
			{"name":"Bocha Two","url":"https://example.com/b2","snippet":"","summary":"summary fallback"}
		]}}}`)
	}))
	defer srv.Close()

	s := NewBochaSearcher("bocha-key", srv.URL, srv.Client())
	results, err := s.Search(context.Background(), "深度学习", 2)
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("expected POST, got %s", gotMethod)
	}
	if gotAuth != "Bearer bocha-key" {
		t.Errorf("unexpected Authorization %q", gotAuth)
	}
	if gotBody["query"] != "深度学习" || gotBody["count"] != float64(2) || gotBody["summary"] != true {
		t.Errorf("unexpected request body: %v", gotBody)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Title != "Bocha One" || results[0].URL != "https://example.com/b1" ||
		results[0].Snippet != "short snippet" || results[0].Source != "bocha" {
		t.Errorf("unexpected first result: %+v", results[0])
	}
	if results[1].Snippet != "summary fallback" {
		t.Errorf("expected summary fallback, got %q", results[1].Snippet)
	}
}

func TestBochaSearcherMissingKey(t *testing.T) {
	s := NewBochaSearcher("  ", "http://127.0.0.1:1", nil)
	if _, err := s.Search(context.Background(), "q", 3); err == nil {
		t.Fatal("expected error when API key missing")
	}
}

func TestFallbackSearcherDegradesOnFailure(t *testing.T) {
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusInternalServerError)
	}))
	defer failing.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"query":{"search":[{"title":"备选词条","snippet":"来自备选"}]}}`)
	}))
	defer backup.Close()

	first := NewWikipediaSearcher(failing.URL, failing.Client())
	second := NewWikipediaSearcher(backup.URL, backup.Client())
	fallback := NewFallbackSearcher(first, second)

	results, err := fallback.Search(context.Background(), "测试查询", 3)
	if err != nil {
		t.Fatalf("expected fallback success, got error: %v", err)
	}
	if len(results) != 1 || results[0].Title != "备选词条" {
		t.Fatalf("unexpected results: %+v", results)
	}
	warnings := fallback.Warnings()
	if len(warnings) != 1 {
		t.Fatalf("expected 1 warning, got %v", warnings)
	}
	if !strings.Contains(warnings[0], "wikipedia") || !strings.Contains(warnings[0], "检索失败") {
		t.Errorf("unexpected warning: %q", warnings[0])
	}
}

func TestFallbackSearcherEmptyProviderWarning(t *testing.T) {
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"query":{"search":[]}}`)
	}))
	defer empty.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"Heading":"H","AbstractText":"A","AbstractURL":"https://example.com/a","RelatedTopics":[]}`)
	}))
	defer backup.Close()

	fallback := NewFallbackSearcher(
		NewWikipediaSearcher(empty.URL, empty.Client()),
		NewDuckDuckGoSearcher(backup.URL, backup.Client()),
	)
	results, err := fallback.Search(context.Background(), "query", 3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].Source != "duckduckgo" {
		t.Fatalf("unexpected results: %+v", results)
	}
	warnings := fallback.Warnings()
	if len(warnings) != 1 || !strings.Contains(warnings[0], "未返回结果") {
		t.Errorf("expected empty-result warning, got %v", warnings)
	}
}

type blockingSearcher struct {
	name  string
	delay time.Duration
}

func (s *blockingSearcher) Name() string { return s.name }

func (s *blockingSearcher) Search(ctx context.Context, query string, maxResults int) ([]SearchResult, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(s.delay):
		return nil, nil
	}
}

func TestFallbackSearcherChildTimeoutLetsNextTakeOver(t *testing.T) {
	second := &stubSearcher{
		name:    "backup",
		results: []SearchResult{{Title: "接管结果", URL: "https://example.com/ok", Source: "backup"}},
	}
	first := &blockingSearcher{name: "slow", delay: 5 * time.Second}
	fallback := NewFallbackSearcher(first, second)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	results, err := fallback.Search(ctx, "query", 3)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("expected fallback success, got error: %v", err)
	}
	if len(results) != 1 || results[0].Title != "接管结果" {
		t.Fatalf("unexpected results: %+v", results)
	}
	if second.calls != 1 {
		t.Fatalf("expected backup called once, got %d", second.calls)
	}
	if ctx.Err() != nil {
		t.Fatalf("parent context should not be exhausted, err=%v", ctx.Err())
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("fallback took too long: %v", elapsed)
	}
	warnings := fallback.Warnings()
	if len(warnings) != 1 || !strings.Contains(warnings[0], "slow") || !strings.Contains(warnings[0], "检索失败") {
		t.Errorf("unexpected warnings: %v", warnings)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWikipediaSearcherMixedQueryFallsBackToEnglish(t *testing.T) {
	var hosts []string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		hosts = append(hosts, r.URL.Host)
		body := `{"query":{"search":[]}}`
		if r.URL.Host == "en.wikipedia.org" {
			body = `{"query":{"search":[{"title":"Go (programming language)","snippet":"sync.Mutex"}]}}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    r,
		}, nil
	})}

	s := NewWikipediaSearcher("", client)
	results, err := s.Search(context.Background(), "Transformer 注意力", 3)
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if len(hosts) != 2 || hosts[0] != "zh.wikipedia.org" || hosts[1] != "en.wikipedia.org" {
		t.Fatalf("expected zh then en fallback, got hosts=%v", hosts)
	}
	if len(results) != 1 || results[0].Title != "Go (programming language)" {
		t.Fatalf("unexpected results: %+v", results)
	}
	want := "https://en.wikipedia.org/wiki/" + url.PathEscape("Go (programming language)")
	if results[0].URL != want {
		t.Errorf("URL = %q, want %q", results[0].URL, want)
	}
}

func TestNewSearcherFromConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Provider != "auto" || !cfg.Enabled || cfg.Timeout != 8*time.Second || cfg.MaxResults != 3 {
		t.Errorf("unexpected default config: %+v", cfg)
	}
	if NewSearcherFromConfig(Config{Enabled: false, Provider: "auto"}, nil) != nil {
		t.Error("disabled config should return nil")
	}
	if NewSearcherFromConfig(Config{Enabled: true, Provider: "off"}, nil) != nil {
		t.Error("off provider should return nil")
	}
	if _, ok := NewSearcherFromConfig(Config{Enabled: true, Provider: "tavily"}, nil).(*TavilySearcher); !ok {
		t.Error("expected TavilySearcher")
	}
	if _, ok := NewSearcherFromConfig(Config{Enabled: true, Provider: "bocha"}, nil).(*BochaSearcher); !ok {
		t.Error("expected BochaSearcher")
	}
	if _, ok := NewSearcherFromConfig(Config{Enabled: true, Provider: "wikipedia"}, nil).(*WikipediaSearcher); !ok {
		t.Error("expected WikipediaSearcher")
	}
	if _, ok := NewSearcherFromConfig(Config{Enabled: true, Provider: "duckduckgo"}, nil).(*DuckDuckGoSearcher); !ok {
		t.Error("expected DuckDuckGoSearcher")
	}

	noKey, ok := NewSearcherFromConfig(Config{Enabled: true, Provider: "auto"}, nil).(*FallbackSearcher)
	if !ok || len(noKey.Searchers) != 2 {
		t.Fatalf("expected 2-provider fallback without API key, got %#v", noKey)
	}
	if _, ok := noKey.Searchers[0].(*WikipediaSearcher); !ok {
		t.Error("auto without key should start with Wikipedia")
	}
	if _, ok := noKey.Searchers[1].(*DuckDuckGoSearcher); !ok {
		t.Error("auto without key should fall back to DuckDuckGo")
	}

	withKey, ok := NewSearcherFromConfig(Config{Enabled: true, Provider: "auto", APIKey: "k"}, nil).(*FallbackSearcher)
	if !ok || len(withKey.Searchers) != 3 {
		t.Fatalf("expected 3-provider fallback with API key, got %#v", withKey)
	}
	if _, ok := withKey.Searchers[0].(*TavilySearcher); !ok {
		t.Error("auto with key should try Tavily first")
	}
}

func TestNormalizeQuery(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"  请问  帮我解释一下   牛顿第二定律 \n", "牛顿第二定律"},
		{"我想问：光合作用的原理？", "光合作用的原理？"},
		{"请问，什么是导数", "什么是导数"},
		{"\n\n  傅里叶变换  \t 定义  ", "傅里叶变换 定义"},
	}
	for _, tc := range cases {
		if got := NormalizeQuery(tc.in); got != tc.want {
			t.Errorf("NormalizeQuery(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	long := strings.Repeat("学", 100)
	got := NormalizeQuery(long)
	if utf8.RuneCountInString(got) != 80 || !utf8.ValidString(got) {
		t.Errorf("expected 80 valid runes, got %d", utf8.RuneCountInString(got))
	}
}

type stubSearcher struct {
	name    string
	calls   int
	lastQ   string
	lastMax int
	results []SearchResult
	err     error
}

func (s *stubSearcher) Name() string { return s.name }

func (s *stubSearcher) Search(ctx context.Context, query string, maxResults int) ([]SearchResult, error) {
	s.calls++
	s.lastQ = query
	s.lastMax = maxResults
	if s.err != nil {
		return nil, s.err
	}
	return s.results, nil
}

func TestGrounderGround(t *testing.T) {
	longSnippet := strings.Repeat("知", 300)
	stub := &stubSearcher{
		name: "stub",
		results: []SearchResult{
			{Title: "条目一", URL: "https://example.com/1", Snippet: longSnippet, Source: "wikipedia"},
			{Title: "重复条目", URL: "https://example.com/1", Snippet: "dup", Source: "wikipedia"},
			{Title: "条目二", URL: "https://example.com/2", Snippet: "short", Source: "wikipedia"},
		},
	}
	cfg := DefaultConfig()
	cfg.MaxResults = 5
	g := NewGrounder(cfg, stub)

	out := g.Ground(context.Background(), "  请问 帮我解释一下 什么是  量子纠缠 \n")
	if stub.calls != 1 {
		t.Fatalf("expected 1 search call, got %d", stub.calls)
	}
	if stub.lastQ != "什么是 量子纠缠" {
		t.Errorf("unexpected normalized query passed to searcher: %q", stub.lastQ)
	}
	if out.Query != "什么是 量子纠缠" {
		t.Errorf("outcome query = %q", out.Query)
	}
	if out.Provider != "stub" {
		t.Errorf("outcome provider = %q", out.Provider)
	}
	if len(out.Results) != 2 {
		t.Fatalf("expected 2 deduped results, got %d", len(out.Results))
	}
	if utf8.RuneCountInString(out.Results[0].Snippet) != 240 || !utf8.ValidString(out.Results[0].Snippet) {
		t.Errorf("snippet not truncated safely to 240 runes: %d", utf8.RuneCountInString(out.Results[0].Snippet))
	}
	if len(out.Citations) != 2 {
		t.Fatalf("expected 2 citations, got %d", len(out.Citations))
	}
	if out.Citations[0].Label != "条目一" || out.Citations[0].URL != "https://example.com/1" ||
		out.Citations[0].Locator != "联网参考(wikipedia)" {
		t.Errorf("unexpected citation: %+v", out.Citations[0])
	}
	wantPrefix := "[联网参考依据 - 仅供参考与核实，如与导入原文一致则相互印证，若有差异须如实说明]\n1. 条目一 (https://example.com/1)\n   "
	if !strings.HasPrefix(out.ContextText, wantPrefix) {
		t.Errorf("unexpected ContextText prefix: %q", out.ContextText)
	}
	if !strings.Contains(out.ContextText, "\n2. 条目二 (https://example.com/2)\n   short") {
		t.Errorf("missing second context entry: %q", out.ContextText)
	}
	if len(out.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", out.Warnings)
	}
}

func TestGrounderDisabledAndEmptyQuery(t *testing.T) {
	stub := &stubSearcher{name: "stub", results: []SearchResult{{Title: "x", URL: "https://example.com"}}}
	cfg := DefaultConfig()
	cfg.Enabled = false
	out := NewGrounder(cfg, stub).Ground(context.Background(), "量子力学")
	if stub.calls != 0 || out.Query != "" || len(out.Results) != 0 {
		t.Errorf("disabled grounder should not call searcher, calls=%d outcome=%+v", stub.calls, out)
	}

	cfg = DefaultConfig()
	out = NewGrounder(cfg, stub).Ground(context.Background(), "  \n\t ")
	if stub.calls != 0 || out.Query != "" {
		t.Errorf("empty query should not call searcher, calls=%d outcome=%+v", stub.calls, out)
	}
}

func TestGrounderErrorBecomesWarning(t *testing.T) {
	stub := &stubSearcher{name: "broken", err: errors.New("network unreachable")}
	out := NewGrounder(DefaultConfig(), stub).Ground(context.Background(), "测试")
	if len(out.Results) != 0 || len(out.Citations) != 0 || out.ContextText != "" {
		t.Errorf("error outcome should be empty: %+v", out)
	}
	if len(out.Warnings) == 0 || !strings.Contains(out.Warnings[0], "network unreachable") {
		t.Errorf("expected warning containing error, got %v", out.Warnings)
	}
}

func TestGrounderTimeoutDoesNotCrash(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(2 * time.Second):
			_, _ = io.WriteString(w, `{"query":{"search":[]}}`)
		}
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.Timeout = 30 * time.Millisecond
	g := NewGrounder(cfg, NewWikipediaSearcher(srv.URL, srv.Client()))
	out := g.Ground(context.Background(), "超时测试")
	if len(out.Results) != 0 {
		t.Errorf("expected no results on timeout, got %+v", out.Results)
	}
	if len(out.Warnings) == 0 {
		t.Fatal("expected timeout warning")
	}
	if !strings.Contains(out.Warnings[0], "联网查证失败") {
		t.Errorf("unexpected warning: %q", out.Warnings[0])
	}
}

func TestGrounderSurfacesFallbackWarnings(t *testing.T) {
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "fail", http.StatusBadGateway)
	}))
	defer failing.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"Heading":"H","AbstractText":"A","AbstractURL":"https://example.com/a","RelatedTopics":[]}`)
	}))
	defer backup.Close()

	cfg := DefaultConfig()
	cfg.Provider = "auto"
	searcher := NewFallbackSearcher(
		NewWikipediaSearcher(failing.URL, failing.Client()),
		NewDuckDuckGoSearcher(backup.URL, backup.Client()),
	)
	out := NewGrounder(cfg, searcher).Ground(context.Background(), "fallback query")
	if len(out.Results) != 1 || out.Provider != "duckduckgo" {
		t.Fatalf("expected duckduckgo result, got provider=%q results=%+v", out.Provider, out.Results)
	}
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "wikipedia") {
		t.Errorf("expected surfaced fallback warning, got %v", out.Warnings)
	}
}

func TestGrounderRespectsMaxResults(t *testing.T) {
	stub := &stubSearcher{
		name: "stub",
		results: []SearchResult{
			{Title: "1", URL: "https://example.com/1", Source: "stub"},
			{Title: "2", URL: "https://example.com/2", Source: "stub"},
			{Title: "3", URL: "https://example.com/3", Source: "stub"},
		},
	}
	cfg := DefaultConfig()
	cfg.MaxResults = 2
	out := NewGrounder(cfg, stub).Ground(context.Background(), "limit")
	if stub.lastMax != 2 {
		t.Errorf("expected maxResults 2 passed to searcher, got %d", stub.lastMax)
	}
	if len(out.Results) != 2 || len(out.Citations) != 2 {
		t.Errorf("expected 2 results, got %d", len(out.Results))
	}
}
