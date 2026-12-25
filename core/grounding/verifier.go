package grounding

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/xiaomai1011/Aporis/core/guardrail"
	"github.com/xiaomai1011/Aporis/core/memory"
)

const (
	LevelSourceFound            = "source_found"
	LevelBodyVerified           = "body_verified"
	LevelMaterialDerived        = "material_derived"
	LevelInsufficientOrConflict = "insufficient_or_conflict"

	defaultFetchTimeout  = 6 * time.Second
	defaultFetchMaxBytes = int64(512 * 1024)
)

type FetchedPage struct {
	URL            string
	StatusCode     int
	ContentType    string
	RawBody        string
	CleanText      string
	Tables         []guardrail.StructuredTable
	Truncated      bool
	FetchLatencyMs int64
}

type PageFetcher interface {
	Fetch(ctx context.Context, rawURL string) (FetchedPage, error)
}

type HTTPPageFetcher struct {
	Client            *http.Client
	MaxBytes          int64
	AllowPrivateHosts bool
}

type VerifiedClaim struct {
	Field         string
	ExpectedValue string
	ObservedValue string
	Status        string
	SourceURL     string
}

type VerifiedOutcome struct {
	Query         string
	Level         string
	Citations     []memory.Citation
	FetchedPages  []FetchedPage
	TableBindings []guardrail.TableFieldBinding
	ClaimChecks   []VerifiedClaim
	ConflictNotes []string
	Warnings      []string
	ContextText   string
	LatencyMs     int64
}

var (
	fetchScriptStylePattern  = regexp.MustCompile(`(?is)<(?:script|style)\b[^>]*>.*?</(?:script|style)\s*>`)
	fetchHeadPattern         = regexp.MustCompile(`(?is)<head\b[^>]*>.*?</head\s*>`)
	fetchTitlePattern        = regexp.MustCompile(`(?is)<title\b[^>]*>.*?</title\s*>`)
	fetchNoscriptPattern     = regexp.MustCompile(`(?is)<noscript\b[^>]*>.*?</noscript\s*>`)
	fetchBodyPattern         = regexp.MustCompile(`(?is)<body\b[^>]*>(.*?)</body\s*>`)
	fetchHTMLDocumentPattern = regexp.MustCompile(`(?i)<(?:html|head|body|title|noscript|table)\b`)
	fetchHTMLCommentPattern  = regexp.MustCompile(`(?s)<!--.*?-->`)
	fetchHTMLBlockPattern    = regexp.MustCompile(`(?i)</?(?:p|div|section|article|li|ul|ol|tr|td|th|h[1-6]|table|thead|tbody|br)\b[^>]*>`)
	fetchHTMLTagPattern      = regexp.MustCompile(`(?s)<[^>]*>`)
)

func parseFetchableURL(rawURL string) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, errors.New("URL 为空")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("URL 无效: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("不支持抓取的 URL 协议: %q", parsed.Scheme)
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return nil, errors.New("URL 缺少主机名")
	}
	return parsed, nil
}

func isValidFetchableURL(rawURL string) bool {
	_, err := parseFetchableURL(rawURL)
	return err == nil
}

func isForbiddenFetchIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return true
		}
		if v4[0] == 0 {
			return true
		}
	}
	return !ip.IsGlobalUnicast()
}

func resolveFetchIPs(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		return []net.IP{ip}, nil
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addresses) == 0 {
		return nil, fmt.Errorf("主机 %q 没有可用地址", host)
	}
	ips := make([]net.IP, 0, len(addresses))
	for _, address := range addresses {
		ips = append(ips, address.IP)
	}
	return ips, nil
}

func validatePublicFetchHost(ctx context.Context, host string) error {
	ips, err := resolveFetchIPs(ctx, host)
	if err != nil {
		return err
	}
	for _, ip := range ips {
		if isForbiddenFetchIP(ip) {
			return fmt.Errorf("拒绝访问私网、回环或保留地址 %s", ip.String())
		}
	}
	return nil
}

func secureFetchDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := resolveFetchIPs(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if isForbiddenFetchIP(ip) {
			return nil, fmt.Errorf("拒绝连接私网、回环或保留地址 %s", ip.String())
		}
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, ip := range ips {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr == nil {
		lastErr = errors.New("没有可用连接地址")
	}
	return nil, lastErr
}

func pageLooksHTML(contentType, body string) bool {
	lowerType := strings.ToLower(contentType)
	if strings.Contains(lowerType, "html") || strings.Contains(lowerType, "xhtml") {
		return true
	}
	return fetchHTMLDocumentPattern.MatchString(body)
}

func fetchedPageMainContent(rawBody, contentType string) string {
	if rawBody == "" || !pageLooksHTML(contentType, rawBody) {
		return rawBody
	}
	text := fetchHeadPattern.ReplaceAllString(rawBody, " ")
	text = fetchTitlePattern.ReplaceAllString(text, " ")
	text = fetchNoscriptPattern.ReplaceAllString(text, " ")
	text = fetchScriptStylePattern.ReplaceAllString(text, " ")
	if match := fetchBodyPattern.FindStringSubmatch(text); len(match) > 1 {
		text = match[1]
	}
	return text
}

func fetchedPageStructuredTables(rawBody, contentType string) []guardrail.StructuredTable {
	return guardrail.ParseStructuredTables(fetchedPageMainContent(rawBody, contentType))
}

func cleanFetchedPageText(rawBody, contentType string) string {
	if rawBody == "" {
		return ""
	}
	if !pageLooksHTML(contentType, rawBody) {
		return strings.TrimSpace(rawBody)
	}
	text := fetchedPageMainContent(rawBody, contentType)
	if pageLooksHTML(contentType, rawBody) {
		text = fetchHTMLCommentPattern.ReplaceAllString(text, " ")
		text = fetchHTMLBlockPattern.ReplaceAllString(text, "\n")
		text = fetchHTMLTagPattern.ReplaceAllString(text, " ")
		text = html.UnescapeString(text)
		return strings.Join(strings.Fields(text), " ")
	}
	return strings.TrimSpace(text)
}

func (f *HTTPPageFetcher) clientForFetch(ctx context.Context) *http.Client {
	var client http.Client
	if f.Client != nil {
		client = *f.Client
	} else {
		transport := &http.Transport{Proxy: http.ProxyFromEnvironment}
		if base, ok := http.DefaultTransport.(*http.Transport); ok {
			transport = base.Clone()
		}
		if !f.AllowPrivateHosts {
			transport.DialContext = secureFetchDialContext
		}
		client.Transport = transport
	}
	if client.Timeout <= 0 {
		client.Timeout = defaultFetchTimeout
	}
	previousRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if _, err := parseFetchableURL(req.URL.String()); err != nil {
			return err
		}
		if !f.AllowPrivateHosts {
			if err := validatePublicFetchHost(ctx, req.URL.Hostname()); err != nil {
				return err
			}
		}
		if previousRedirect != nil {
			return previousRedirect(req, via)
		}
		if len(via) >= 10 {
			return errors.New("重定向次数过多")
		}
		return nil
	}
	return &client
}

// Fetch 拉取网页正文，执行协议与私网限制，并从原始正文解析结构化表格。
func (f *HTTPPageFetcher) Fetch(ctx context.Context, rawURL string) (FetchedPage, error) {
	start := time.Now()
	if f == nil {
		return FetchedPage{}, errors.New("PageFetcher 为 nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	fetchTimeout := defaultFetchTimeout
	if f.Client != nil && f.Client.Timeout > 0 {
		fetchTimeout = f.Client.Timeout
	}
	fetchCtx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()

	parsed, err := parseFetchableURL(rawURL)
	if err != nil {
		return FetchedPage{}, err
	}
	if !f.AllowPrivateHosts {
		if err := validatePublicFetchHost(fetchCtx, parsed.Hostname()); err != nil {
			return FetchedPage{URL: parsed.String(), FetchLatencyMs: time.Since(start).Milliseconds()}, err
		}
	}

	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return FetchedPage{URL: parsed.String(), FetchLatencyMs: time.Since(start).Milliseconds()}, err
	}
	req.Header.Set("User-Agent", userAgent)
	client := f.clientForFetch(fetchCtx)
	resp, err := client.Do(req)
	if err != nil {
		return FetchedPage{URL: parsed.String(), FetchLatencyMs: time.Since(start).Milliseconds()}, err
	}
	defer resp.Body.Close()

	page := FetchedPage{
		URL:         parsed.String(),
		StatusCode:  resp.StatusCode,
		ContentType: resp.Header.Get("Content-Type"),
	}
	if resp.Request != nil && resp.Request.URL != nil {
		page.URL = resp.Request.URL.String()
	}

	maxBytes := f.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultFetchMaxBytes
	}
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if readErr != nil {
		page.FetchLatencyMs = time.Since(start).Milliseconds()
		return page, readErr
	}
	if int64(len(data)) > maxBytes {
		page.Truncated = true
		data = data[:maxBytes]
	}
	page.RawBody = string(data)
	page.CleanText = cleanFetchedPageText(page.RawBody, page.ContentType)
	page.Tables = fetchedPageStructuredTables(page.RawBody, page.ContentType)
	page.FetchLatencyMs = time.Since(start).Milliseconds()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return page, fmt.Errorf("抓取 %s 返回 HTTP %d", page.URL, resp.StatusCode)
	}
	return page, nil
}

func declaredFieldName(field guardrail.DeclaredField) string {
	name := strings.TrimSpace(field.Field)
	if name == "" {
		name = strings.TrimSpace(field.Object)
	}
	return name
}

func declaredExpectedValue(field guardrail.DeclaredField) string {
	value := strings.TrimSpace(field.Value)
	unit := strings.TrimSpace(field.Unit)
	if unit != "" && !strings.HasSuffix(value, unit) {
		return value + " " + unit
	}
	return value
}

func fetchedPageHasBody(page FetchedPage) bool {
	return strings.TrimSpace(page.CleanText) != "" || len(page.Tables) > 0
}

func distinctJoin(values []string) string {
	seen := make(map[string]bool, len(values))
	var out []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return strings.Join(out, "; ")
}

func tableSourceURL(tableURLs []string, tableIndex int) string {
	if tableIndex < 0 || tableIndex >= len(tableURLs) {
		return ""
	}
	return tableURLs[tableIndex]
}

func explicitTableFieldNames(tables []guardrail.StructuredTable) []string {
	seen := make(map[string]bool)
	var names []string
	add := func(name string) {
		name = strings.TrimSpace(name)
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			return
		}
		seen[key] = true
		names = append(names, name)
	}
	for _, table := range tables {
		for _, header := range table.Headers {
			add(header)
		}
		for _, row := range table.Rows {
			if len(row) == 2 {
				add(row[0])
			}
		}
	}
	return names
}

func findOtherTableBinding(
	tables []guardrail.StructuredTable,
	excludedField string,
	declared guardrail.DeclaredField,
) (string, string) {
	for _, fieldName := range explicitTableFieldNames(tables) {
		if strings.EqualFold(fieldName, strings.TrimSpace(excludedField)) {
			continue
		}
		for _, binding := range guardrail.BindTableField(tables, fieldName) {
			checked, matched, _ := guardrail.CheckDeclaredFieldMatch(declared, binding.Value)
			if checked && matched {
				return fieldName, binding.Value
			}
		}
	}
	return "", ""
}

// Verify 在检索结果基础上最多拉取两个真实 URL 的正文，并生成四级核实结论。
func (g *Grounder) Verify(ctx context.Context, rawQuery string, declaredClaims []guardrail.DeclaredField, fetcher PageFetcher) VerifiedOutcome {
	start := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}
	out := VerifiedOutcome{Level: LevelInsufficientOrConflict}

	var base Outcome
	if g != nil {
		base = g.Ground(ctx, rawQuery)
	}
	out.Query = base.Query
	if out.Query == "" {
		out.Query = NormalizeQuery(rawQuery)
	}
	out.Citations = append(out.Citations, base.Citations...)
	out.Warnings = append(out.Warnings, base.Warnings...)

	var tables []guardrail.StructuredTable
	var tableURLs []string

	if len(base.Results) > 0 {
		out.Level = LevelSourceFound
		type candidate struct {
			result SearchResult
		}
		var candidates []candidate
		for _, result := range base.Results {
			if isValidFetchableURL(result.URL) {
				candidates = append(candidates, candidate{result: result})
			}
			if len(candidates) == 2 {
				break
			}
		}

		if fetcher == nil {
			out.Warnings = append(out.Warnings, "未提供网页正文抓取器，仅保留检索结果")
		} else if len(candidates) == 0 {
			out.Warnings = append(out.Warnings, "检索结果中没有可抓取的真实 HTTP(S) URL")
		}

		if fetcher != nil {
			for _, candidate := range candidates {
				if ctx.Err() != nil {
					out.Warnings = append(out.Warnings, "网页正文抓取已取消或超时: "+ctx.Err().Error())
					break
				}
				callStart := time.Now()
				page, err := fetcher.Fetch(ctx, candidate.result.URL)
				if page.FetchLatencyMs == 0 {
					page.FetchLatencyMs = time.Since(callStart).Milliseconds()
				}
				if err != nil {
					out.Warnings = append(out.Warnings, fmt.Sprintf("网页正文抓取失败(%s): %v", candidate.result.URL, err))
					continue
				}
				if page.URL == "" {
					page.URL = candidate.result.URL
				}
				if !isValidFetchableURL(page.URL) {
					out.Warnings = append(out.Warnings, fmt.Sprintf("抓取器返回了无效 URL: %q", page.URL))
					continue
				}
				if page.StatusCode != 0 && (page.StatusCode < 200 || page.StatusCode >= 300) {
					out.Warnings = append(out.Warnings, fmt.Sprintf("网页正文抓取失败(%s): HTTP %d", page.URL, page.StatusCode))
					continue
				}
				if page.CleanText == "" && page.RawBody != "" {
					page.CleanText = cleanFetchedPageText(page.RawBody, page.ContentType)
				}
				if len(page.Tables) == 0 {
					body := page.RawBody
					if body == "" {
						body = page.CleanText
					}
					page.Tables = fetchedPageStructuredTables(body, page.ContentType)
				}
				if !fetchedPageHasBody(page) {
					out.Warnings = append(out.Warnings, fmt.Sprintf("已获取响应但正文为空或不可读取(%s)", page.URL))
					continue
				}

				out.FetchedPages = append(out.FetchedPages, page)
				for _, table := range page.Tables {
					tables = append(tables, table)
					tableURLs = append(tableURLs, page.URL)
				}
			}
		}
	}

	if len(out.FetchedPages) > 0 {
		out.Level = LevelBodyVerified
	}

	if len(declaredClaims) > 0 {
		if len(out.FetchedPages) == 0 {
			for _, field := range declaredClaims {
				out.ClaimChecks = append(out.ClaimChecks, VerifiedClaim{
					Field:         declaredFieldName(field),
					ExpectedValue: declaredExpectedValue(field),
					Status:        "missing",
				})
			}
		} else {
			allSupported := true
			hasConflict := false
			for _, field := range declaredClaims {
				claim := VerifiedClaim{
					Field:         declaredFieldName(field),
					ExpectedValue: declaredExpectedValue(field),
					Status:        "missing",
				}
				bindings := guardrail.BindTableField(tables, field.Field)
				if len(bindings) == 0 {
					out.ClaimChecks = append(out.ClaimChecks, claim)
					out.Warnings = append(out.Warnings, fmt.Sprintf("声明字段 %s 未被结构化表格覆盖", claim.Field))
					allSupported = false
					continue
				}
				out.TableBindings = append(out.TableBindings, bindings...)

				var observed []string
				anyMatched := false
				anyContradicted := false
				anyUnverified := false
				var contradictionDetail string
				for _, binding := range bindings {
					observed = append(observed, binding.Value)
					if claim.SourceURL == "" {
						claim.SourceURL = tableSourceURL(tableURLs, binding.TableIndex)
					}
					checked, matched, detail := guardrail.CheckDeclaredFieldMatch(field, binding.Value)
					if !checked {
						anyUnverified = true
						continue
					}
					if matched {
						anyMatched = true
					} else {
						anyContradicted = true
						contradictionDetail = detail
					}
				}
				claim.ObservedValue = distinctJoin(observed)
				switch {
				case anyContradicted:
					claim.Status = "contradicted"
					allSupported = false
					hasConflict = true
					out.ConflictNotes = append(out.ConflictNotes, fmt.Sprintf(
						"field_value_mismatch: %s 期望 %s，表格绑定为 %q",
						claim.Field, claim.ExpectedValue, claim.ObservedValue))
					if otherField, otherValue := findOtherTableBinding(tables, field.Field, field); otherField != "" {
						out.ConflictNotes = append(out.ConflictNotes, fmt.Sprintf(
							"field_swapped: %s 期望 %s，但当前绑定为 %q；该值明确出现在表格字段 %s=%q",
							claim.Field, claim.ExpectedValue, claim.ObservedValue, otherField, otherValue))
					}
					if contradictionDetail != "" {
						out.ConflictNotes = append(out.ConflictNotes, fmt.Sprintf(
							"field_value_mismatch_detail: %s", contradictionDetail))
					}
				case anyMatched && !anyUnverified:
					claim.Status = "supported"
				default:
					claim.Status = "missing"
					allSupported = false
					out.Warnings = append(out.Warnings, fmt.Sprintf(
						"声明字段 %s 已绑定表格值，但该值不在有限客观校验支持范围内", claim.Field))
				}
				out.ClaimChecks = append(out.ClaimChecks, claim)
			}

			tableCheck := guardrail.ValidateDeclaredFieldsAgainstTables(declaredClaims, tables)
			for _, violation := range tableCheck.Violations {
				if violation.Rule == "field_swapped" {
					out.ConflictNotes = append(out.ConflictNotes, "field_swapped: "+violation.Detail)
				}
			}
			if hasConflict {
				out.Level = LevelInsufficientOrConflict
			} else if !allSupported {
				out.Level = LevelSourceFound
			} else {
				out.Level = LevelBodyVerified
			}
		}
	}

	out.LatencyMs = time.Since(start).Milliseconds()
	out.ContextText = buildVerifiedContextText(out, base.Results, tableURLs)
	return out
}

func buildVerifiedContextText(out VerifiedOutcome, results []SearchResult, tableURLs []string) string {
	var b strings.Builder
	b.WriteString("[联网核实]\n")
	fmt.Fprintf(&b, "核实等级: %s\n", out.Level)
	if out.Query != "" {
		fmt.Fprintf(&b, "查询: %s\n", out.Query)
	}

	if len(results) == 0 {
		b.WriteString("检索结果: 无\n")
	} else {
		b.WriteString("检索结果:\n")
		for index, result := range results {
			fmt.Fprintf(&b, "%d. %s (%s)\n", index+1, result.Title, result.URL)
			if strings.TrimSpace(result.Snippet) != "" {
				fmt.Fprintf(&b, "   %s\n", strings.TrimSpace(result.Snippet))
			}
		}
	}

	b.WriteString("正文摘录:\n")
	if len(out.FetchedPages) == 0 {
		b.WriteString("- 无（未成功拉取网页正文）\n")
	} else {
		for _, page := range out.FetchedPages {
			excerpt := strings.TrimSpace(page.CleanText)
			if excerpt == "" {
				excerpt = "（正文无可提取文本）"
			} else {
				excerpt = truncateRunes(excerpt, 2400)
			}
			fmt.Fprintf(&b, "- %s\n  %s\n", page.URL, excerpt)
		}
	}

	b.WriteString("结构化表格绑定:\n")
	if len(out.TableBindings) == 0 {
		b.WriteString("- 无\n")
	} else {
		for _, binding := range out.TableBindings {
			sourceURL := tableSourceURL(tableURLs, binding.TableIndex)
			fmt.Fprintf(&b, "- %s = %s (table=%d, row=%d, col=%d, header=%s",
				binding.Field, binding.Value, binding.TableIndex, binding.RowIndex, binding.ColIndex, binding.MatchedHeader)
			if sourceURL != "" {
				fmt.Fprintf(&b, ", source=%s", sourceURL)
			}
			b.WriteString(")\n")
		}
	}

	b.WriteString("声明字段核对:\n")
	if len(out.ClaimChecks) == 0 {
		b.WriteString("- 无\n")
	} else {
		for _, claim := range out.ClaimChecks {
			fmt.Fprintf(&b, "- %s: %s (expected=%s", claim.Field, claim.Status, claim.ExpectedValue)
			if claim.ObservedValue != "" {
				fmt.Fprintf(&b, ", observed=%s", claim.ObservedValue)
			}
			if claim.SourceURL != "" {
				fmt.Fprintf(&b, ", source=%s", claim.SourceURL)
			}
			b.WriteString(")\n")
		}
	}

	b.WriteString("冲突说明:\n")
	if len(out.ConflictNotes) == 0 {
		b.WriteString("- 无\n")
	} else {
		for _, note := range out.ConflictNotes {
			fmt.Fprintf(&b, "- %s\n", note)
		}
	}

	if len(out.Warnings) > 0 {
		b.WriteString("抓取警告:\n")
		for _, warning := range out.Warnings {
			fmt.Fprintf(&b, "- %s\n", warning)
		}
	}
	return strings.TrimSpace(b.String())
}
