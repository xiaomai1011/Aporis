package grounding

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xiaomai1011/Aporis/core/guardrail"
)

type verifyStubSearcher struct {
	name    string
	results []SearchResult
	err     error
	calls   int
}

func (s *verifyStubSearcher) Name() string {
	if s.name == "" {
		return "verify-stub"
	}
	return s.name
}

func (s *verifyStubSearcher) Search(ctx context.Context, query string, maxResults int) ([]SearchResult, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	results := s.results
	if len(results) > maxResults {
		results = results[:maxResults]
	}
	return results, nil
}

func newVerifyGrounder(searcher Searcher) *Grounder {
	cfg := DefaultConfig()
	cfg.MaxResults = 10
	cfg.Timeout = 2 * time.Second
	return NewGrounder(cfg, searcher)
}

func TestHTTPPageFetcherCleansBodyParsesTablesAndTruncates(t *testing.T) {
	htmlBody := `<!doctype html>
<html><head>
<style>.hidden { content: "STYLE_SECRET"; }</style>
<script>const secret = "SCRIPT_SECRET";</script>
</head><body>
<p>Visible HTML body</p>
<table><thead><tr><th>Rows</th><th>Columns</th></tr></thead>
<tbody><tr><td><b>47</b></td><td>209</td></tr></tbody></table>
<table><tr><th>Rows</th><td>47</td></tr><tr><th>Columns</th><td>209</td></tr></table>
</body></html>`
	markdownBody := "# Data\n\n| Rows | Columns |\n| --- | --- |\n| 47 | 209 |\n"
	largeBody := strings.Repeat("0123456789", 80)

	var sawUserAgent atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawUserAgent.Store(r.Header.Get("User-Agent"))
		switch r.URL.Path {
		case "/html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, htmlBody)
		case "/md":
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, _ = io.WriteString(w, markdownBody)
		case "/large":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = io.WriteString(w, largeBody)
		case "/404":
			http.NotFound(w, r)
		case "/slow":
			select {
			case <-r.Context().Done():
				return
			case <-time.After(500 * time.Millisecond):
				_, _ = io.WriteString(w, "late")
			}
		case "/probe":
			_, _ = io.WriteString(w, "should not be reached")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fetcher := &HTTPPageFetcher{
		Client:            srv.Client(),
		MaxBytes:          4096,
		AllowPrivateHosts: true,
	}
	htmlPage, err := fetcher.Fetch(context.Background(), srv.URL+"/html")
	if err != nil {
		t.Fatalf("HTML Fetch 失败: %v", err)
	}
	if htmlPage.StatusCode != http.StatusOK || !strings.Contains(htmlPage.ContentType, "text/html") {
		t.Fatalf("HTML 响应元数据异常: %+v", htmlPage)
	}
	if !strings.Contains(htmlPage.RawBody, "SCRIPT_SECRET") {
		t.Fatal("RawBody 应保留原始 HTML")
	}
	if strings.Contains(htmlPage.CleanText, "SCRIPT_SECRET") ||
		strings.Contains(htmlPage.CleanText, "STYLE_SECRET") {
		t.Fatalf("CleanText 未去除 script/style 内容: %q", htmlPage.CleanText)
	}
	if !strings.Contains(htmlPage.CleanText, "Visible HTML body") {
		t.Fatalf("CleanText 缺少正文: %q", htmlPage.CleanText)
	}
	if len(htmlPage.Tables) != 2 {
		t.Fatalf("HTML Tables = %d, want 2: %+v", len(htmlPage.Tables), htmlPage.Tables)
	}
	rowsBindings := guardrail.BindTableField(htmlPage.Tables, "Rows")
	if len(rowsBindings) != 2 || rowsBindings[0].Value != "47" || rowsBindings[1].Value != "47" {
		t.Fatalf("HTML Rows 绑定异常: %+v", rowsBindings)
	}
	if got, _ := sawUserAgent.Load().(string); got == "" {
		t.Fatal("抓取请求缺少 User-Agent")
	}

	mdPage, err := fetcher.Fetch(context.Background(), srv.URL+"/md")
	if err != nil {
		t.Fatalf("Markdown Fetch 失败: %v", err)
	}
	if !strings.Contains(mdPage.CleanText, "# Data") || len(mdPage.Tables) != 1 {
		t.Fatalf("Markdown 正文/表格解析异常: %+v", mdPage)
	}
	mdRows := guardrail.BindTableField(mdPage.Tables, "Rows")
	if len(mdRows) != 1 || mdRows[0].Value != "47" || mdRows[0].MatchedHeader != "Rows" {
		t.Fatalf("Markdown 字段绑定异常: %+v", mdRows)
	}

	truncating := &HTTPPageFetcher{
		Client:            srv.Client(),
		MaxBytes:          64,
		AllowPrivateHosts: true,
	}
	largePage, err := truncating.Fetch(context.Background(), srv.URL+"/large")
	if err != nil {
		t.Fatalf("截断 Fetch 失败: %v", err)
	}
	if !largePage.Truncated || len(largePage.RawBody) != 64 {
		t.Fatalf("MaxBytes 截断异常: len=%d truncated=%v", len(largePage.RawBody), largePage.Truncated)
	}

	notFound, err := fetcher.Fetch(context.Background(), srv.URL+"/404")
	if err == nil {
		t.Fatal("404 应返回错误")
	}
	if notFound.StatusCode != http.StatusNotFound {
		t.Fatalf("404 诊断状态丢失: %+v", notFound)
	}

	slowClient := srv.Client()
	slowClient.Timeout = 25 * time.Millisecond
	slowFetcher := &HTTPPageFetcher{Client: slowClient, AllowPrivateHosts: true}
	if _, err := slowFetcher.Fetch(context.Background(), srv.URL+"/slow"); err == nil {
		t.Fatal("超时应返回错误")
	}
}

func TestFetchedHTMLTitleAndHeadAreNotBody(t *testing.T) {
	bodies := map[string]string{
		"/title-body": `<title>规格表</title><body></body>`,
		"/head-body":  `<head><title>规格表</title></head><body>   </body>`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := bodies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	fetcher := &HTTPPageFetcher{Client: srv.Client(), AllowPrivateHosts: true}
	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "title and empty body", path: "/title-body"},
		{name: "head title and blank body", path: "/head-body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pageURL := srv.URL + tc.path
			page, err := fetcher.Fetch(context.Background(), pageURL)
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if page.CleanText != "" {
				t.Fatalf("CleanText = %q, want empty", page.CleanText)
			}
			if len(page.Tables) != 0 {
				t.Fatalf("Tables = %+v, want none", page.Tables)
			}
			if fetchedPageHasBody(page) {
				t.Fatal("title/head text must not count as fetched body")
			}

			searcher := &verifyStubSearcher{results: []SearchResult{{
				Title: "规格表", URL: pageURL, Snippet: "规格表", Source: "stub",
			}}}
			out := newVerifyGrounder(searcher).Verify(context.Background(), "规格表", nil, fetcher)
			if out.Level == LevelBodyVerified {
				t.Fatalf("Verify downgraded title/head to %s: %+v", out.Level, out)
			}
			if len(out.FetchedPages) != 0 {
				t.Fatalf("empty body page should not be kept as fetched body: %+v", out.FetchedPages)
			}
		})
	}
}

func TestHTTPPageFetcherRejectsUnsafeURLsAndPrivateHosts(t *testing.T) {
	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		_, _ = io.WriteString(w, "should not be requested")
	}))
	defer srv.Close()

	fetcher := &HTTPPageFetcher{Client: srv.Client()}
	if _, err := fetcher.Fetch(context.Background(), srv.URL+"/probe"); err == nil {
		t.Fatal("默认必须拒绝回环/私网地址")
	}
	if atomic.LoadInt32(&requests) != 0 {
		t.Fatalf("私网拒绝应发生在网络请求之前，实际请求 %d 次", requests)
	}

	for _, rawURL := range []string{"file:///etc/passwd", "ftp://example.com/a", "not-a-url", "http:///missing-host"} {
		if _, err := fetcher.Fetch(context.Background(), rawURL); err == nil {
			t.Errorf("非 HTTP(S) 或无效 URL 应被拒绝: %q", rawURL)
		}
	}
}

func TestVerifyBodyVerifiedFromHTMLTables(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><p>Dataset summary</p>
<table><thead><tr><th>Rows</th><th>Columns</th></tr></thead>
<tbody><tr><td>47</td><td>209</td></tr></tbody></table></body></html>`)
	}))
	defer srv.Close()

	pageURL := srv.URL + "/dataset"
	searcher := &verifyStubSearcher{results: []SearchResult{{
		Title:   "Dataset table",
		URL:     pageURL,
		Snippet: "summary only",
		Source:  "stub",
	}}}
	grounder := newVerifyGrounder(searcher)
	fetcher := &HTTPPageFetcher{
		Client:            srv.Client(),
		AllowPrivateHosts: true,
	}
	claims := []guardrail.DeclaredField{
		{Object: "Dataset", Field: "Rows", Value: "47"},
		{Object: "Dataset", Field: "Columns", Value: "209"},
	}
	out := grounder.Verify(context.Background(), "Dataset Rows Columns", claims, fetcher)

	if out.Level != LevelBodyVerified {
		t.Fatalf("Level = %q, want %q; outcome=%+v", out.Level, LevelBodyVerified, out)
	}
	if len(out.FetchedPages) != 1 || len(out.Citations) != 1 {
		t.Fatalf("抓取页或引用数量异常: %+v", out)
	}
	if len(out.TableBindings) != 2 {
		t.Fatalf("结构化绑定数量异常: %+v", out.TableBindings)
	}
	if len(out.ClaimChecks) != 2 ||
		out.ClaimChecks[0].Status != "supported" ||
		out.ClaimChecks[1].Status != "supported" {
		t.Fatalf("声明字段核对异常: %+v", out.ClaimChecks)
	}
	if out.ClaimChecks[0].SourceURL != pageURL || out.ClaimChecks[0].ObservedValue != "47" {
		t.Fatalf("字段来源或观测值错误: %+v", out.ClaimChecks[0])
	}
	if len(out.ConflictNotes) != 0 {
		t.Fatalf("支持场景不应有冲突: %v", out.ConflictNotes)
	}
	for _, required := range []string{
		LevelBodyVerified, "正文摘录", "结构化表格绑定", "Rows = 47", "Columns = 209", "冲突说明",
	} {
		if !strings.Contains(out.ContextText, required) {
			t.Errorf("ContextText 缺少 %q:\n%s", required, out.ContextText)
		}
	}
}

func TestVerifyMarkdownFieldSwapAndMissingCoverage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		switch r.URL.Path {
		case "/swap":
			_, _ = io.WriteString(w, "| Field | Value |\n| --- | --- |\n| Rows | 47 |\n| Columns | 209 |\n")
		case "/rows-only":
			_, _ = io.WriteString(w, "| Rows |\n| --- |\n| 47 |\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fetcher := &HTTPPageFetcher{Client: srv.Client(), AllowPrivateHosts: true}
	grounderFor := func(path string) *Grounder {
		pageURL := srv.URL + path
		return newVerifyGrounder(&verifyStubSearcher{results: []SearchResult{{
			Title:  "Markdown page",
			URL:    pageURL,
			Source: "stub",
		}}})
	}

	swappedClaims := []guardrail.DeclaredField{
		{Field: "Rows", Value: "209"},
		{Field: "Columns", Value: "47"},
	}
	swapped := grounderFor("/swap").Verify(context.Background(), "Rows Columns", swappedClaims, fetcher)
	if swapped.Level != LevelInsufficientOrConflict {
		t.Fatalf("字段对调应为 insufficient_or_conflict: %+v", swapped)
	}
	if len(swapped.ConflictNotes) == 0 || !strings.Contains(strings.Join(swapped.ConflictNotes, "\n"), "field_swapped") {
		t.Fatalf("冲突说明应明确标出字段对调: %v", swapped.ConflictNotes)
	}
	for _, claim := range swapped.ClaimChecks {
		if claim.Status != "contradicted" {
			t.Fatalf("对调字段应为 contradicted: %+v", swapped.ClaimChecks)
		}
	}
	if !strings.Contains(swapped.ContextText, "冲突说明") || !strings.Contains(swapped.ContextText, "Rows") {
		t.Fatalf("ContextText 缺少冲突信息:\n%s", swapped.ContextText)
	}

	singleSwapped := grounderFor("/swap").Verify(context.Background(), "Rows", []guardrail.DeclaredField{
		{Field: "Rows", Value: "209"},
	}, fetcher)
	if singleSwapped.Level != LevelInsufficientOrConflict ||
		!strings.Contains(strings.Join(singleSwapped.ConflictNotes, "\n"), "field_swapped") {
		t.Fatalf("即使只声明一个字段，也应标出该值位于另一显式字段: %+v", singleSwapped)
	}

	partialClaims := []guardrail.DeclaredField{
		{Field: "Rows", Value: "47"},
		{Field: "Columns", Value: "209"},
	}
	partial := grounderFor("/rows-only").Verify(context.Background(), "Rows Columns", partialClaims, fetcher)
	if partial.Level != LevelSourceFound {
		t.Fatalf("表格只覆盖部分声明字段时应降级为 source_found: %+v", partial)
	}
	if len(partial.ClaimChecks) != 2 ||
		partial.ClaimChecks[0].Status != "supported" ||
		partial.ClaimChecks[1].Status != "missing" {
		t.Fatalf("缺失字段标注异常: %+v", partial.ClaimChecks)
	}
	if len(partial.ConflictNotes) != 0 {
		t.Fatalf("单纯未覆盖不应写成冲突: %v", partial.ConflictNotes)
	}
}

func TestVerifyHonestDegradationWithoutBody(t *testing.T) {
	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		switch r.URL.Path {
		case "/404":
			http.NotFound(w, r)
		case "/slow":
			select {
			case <-r.Context().Done():
				return
			case <-time.After(500 * time.Millisecond):
				_, _ = io.WriteString(w, "late")
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	claims := []guardrail.DeclaredField{{Field: "Rows", Value: "47"}}

	t.Run("nil fetcher", func(t *testing.T) {
		searcher := &verifyStubSearcher{results: []SearchResult{{
			Title: "Title only",
			URL:   "https://example.com/page",
		}}}
		out := newVerifyGrounder(searcher).Verify(context.Background(), "Rows", claims, nil)
		if out.Level != LevelSourceFound {
			t.Fatalf("无抓取器时最高只能 source_found: %+v", out)
		}
		if len(out.FetchedPages) != 0 || len(out.ClaimChecks) != 1 || out.ClaimChecks[0].Status != "missing" {
			t.Fatalf("无正文时不应伪造绑定或支持: %+v", out)
		}
		if strings.Contains(out.ContextText, "核实等级: "+LevelBodyVerified) {
			t.Fatalf("ContextText 不得标 body_verified:\n%s", out.ContextText)
		}
	})

	t.Run("404", func(t *testing.T) {
		pageURL := srv.URL + "/404"
		searcher := &verifyStubSearcher{results: []SearchResult{{Title: "404", URL: pageURL}}}
		fetcher := &HTTPPageFetcher{Client: srv.Client(), AllowPrivateHosts: true}
		out := newVerifyGrounder(searcher).Verify(context.Background(), "Rows", claims, fetcher)
		if out.Level != LevelSourceFound || len(out.FetchedPages) != 0 {
			t.Fatalf("404 必须诚实降级: %+v", out)
		}
		if len(out.Warnings) == 0 || !strings.Contains(strings.Join(out.Warnings, "\n"), "404") {
			t.Fatalf("404 缺少警告: %v", out.Warnings)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		pageURL := srv.URL + "/slow"
		searcher := &verifyStubSearcher{results: []SearchResult{{Title: "slow", URL: pageURL}}}
		client := srv.Client()
		client.Timeout = 25 * time.Millisecond
		fetcher := &HTTPPageFetcher{Client: client, AllowPrivateHosts: true}
		out := newVerifyGrounder(searcher).Verify(context.Background(), "Rows", claims, fetcher)
		if out.Level != LevelSourceFound || len(out.FetchedPages) != 0 {
			t.Fatalf("超时必须诚实降级: %+v", out)
		}
		if len(out.Warnings) == 0 {
			t.Fatal("超时缺少警告")
		}
	})

	t.Run("no search results", func(t *testing.T) {
		searcher := &verifyStubSearcher{}
		out := newVerifyGrounder(searcher).Verify(context.Background(), "Rows", claims, nil)
		if out.Level != LevelInsufficientOrConflict {
			t.Fatalf("无检索结果应为 insufficient_or_conflict: %+v", out)
		}
	})
}

type recordingPageFetcher struct {
	calls      []string
	invalidURL bool
	err        error
}

func (f *recordingPageFetcher) Fetch(ctx context.Context, rawURL string) (FetchedPage, error) {
	f.calls = append(f.calls, rawURL)
	if f.err != nil {
		return FetchedPage{}, f.err
	}
	pageURL := rawURL
	if f.invalidURL {
		pageURL = "file:///not-http"
	}
	return FetchedPage{
		URL:         pageURL,
		StatusCode:  http.StatusOK,
		ContentType: "text/plain",
		CleanText:   "fetched body",
	}, nil
}

func TestVerifyURLValidityAndTwoPageLimit(t *testing.T) {
	searcher := &verifyStubSearcher{results: []SearchResult{
		{Title: "invalid", URL: "not a url"},
		{Title: "ftp", URL: "ftp://example.com/file"},
		{Title: "one", URL: "https://example.com/1"},
		{Title: "two", URL: "http://example.com/2"},
		{Title: "three", URL: "https://example.com/3"},
	}}
	fetcher := &recordingPageFetcher{}
	out := newVerifyGrounder(searcher).Verify(context.Background(), "query", nil, fetcher)

	if len(fetcher.calls) != 2 {
		t.Fatalf("最多只能抓取前 2 条真实 URL，实际调用 %v", fetcher.calls)
	}
	if fetcher.calls[0] != "https://example.com/1" || fetcher.calls[1] != "http://example.com/2" {
		t.Fatalf("抓取顺序或 URL 有效性错误: %v", fetcher.calls)
	}
	if out.Level != LevelBodyVerified || len(out.FetchedPages) != 2 {
		t.Fatalf("有效正文抓取后应为 body_verified: %+v", out)
	}

	invalidPageFetcher := &recordingPageFetcher{invalidURL: true}
	invalidPage := newVerifyGrounder(&verifyStubSearcher{results: []SearchResult{
		{Title: "valid result URL", URL: "https://example.com/ok"},
	}}).Verify(context.Background(), "query", nil, invalidPageFetcher)
	if invalidPage.Level != LevelSourceFound || len(invalidPage.FetchedPages) != 0 {
		t.Fatalf("抓取器返回非 HTTP(S) URL 时不得标 body_verified: %+v", invalidPage)
	}
	if len(invalidPage.Warnings) == 0 {
		t.Fatal("无效返回 URL 应产生警告")
	}

	failingFetcher := &recordingPageFetcher{err: errors.New("network down")}
	failed := newVerifyGrounder(&verifyStubSearcher{results: []SearchResult{
		{Title: "valid result URL", URL: fmt.Sprintf("https://example.com/%d", 7)},
	}}).Verify(context.Background(), "query", nil, failingFetcher)
	if failed.Level != LevelSourceFound || len(failed.FetchedPages) != 0 {
		t.Fatalf("抓取失败应降级: %+v", failed)
	}
}
