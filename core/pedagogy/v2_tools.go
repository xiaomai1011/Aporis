package pedagogy

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/xiaomai1011/Aporis/core/experiment"
	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

const (
	v2ToolReadMaterial    = "read_material"
	v2ToolSearchKnowledge = "search_knowledge"
	v2ToolWebVerify       = "web_verify"
	v2ToolUpdateHandout   = "update_handout"
	v2ToolRunSandbox      = "run_sandbox"
	v2ToolStartQuiz       = "start_quiz"

	v2MaxToolRounds     = 4
	v2WebVerifyMaxRunes = 120

	v2WebVerifyDegradeJSON = "{\"verified\":false,\"reason\":\"当前未开启联网核实或查询包含私有内容，请直接向学生坦白依据不足\"}"
)

func v2ToolDefinitions() []llm.ToolDefinition {
	object := func(props map[string]any, required ...string) map[string]any {
		schema := map[string]any{
			"type":       "object",
			"properties": props,
		}
		if len(required) > 0 {
			schema["required"] = required
		}
		return schema
	}
	return []llm.ToolDefinition{
		{
			Name:        v2ToolReadMaterial,
			Description: "按页码或关键词读取当前会话挂接资料的原文片段，返回带 [P页码] 标注的内容。",
			Parameters: object(map[string]any{
				"file_id": map[string]any{"type": "string", "description": "托管文件 ID；留空时使用当前会话的活动文件"},
				"page":    map[string]any{"type": "integer", "description": "优先读取的页码"},
				"query":   map[string]any{"type": "string", "description": "要在原文中查找的关键词"},
			}),
		},
		{
			Name:        v2ToolSearchKnowledge,
			Description: "检索已经整理过的旧概念卡，返回核心摘要、学生过去的理解、待巩固的易混点和当前状态。",
			Parameters: object(map[string]any{
				"query":  map[string]any{"type": "string", "description": "概念名称或检索词"},
				"course": map[string]any{"type": "string", "description": "可选课程名"},
			}, "query"),
		},
		{
			Name:        v2ToolWebVerify,
			Description: "仅用简短公开主题联网核实定义、定理、标准 API 或关键数值；禁止发送学习资料、课件全文、换行文本、本地路径或超过 120 字的查询。",
			Parameters: object(map[string]any{
				"public_query": map[string]any{"type": "string", "description": "不超过 120 字的公开检索主题，不得包含私有内容"},
			}, "public_query"),
		},
		{
			Name:        v2ToolUpdateHandout,
			Description: "更新当前会话右侧动态讲义。widgets 仅允许 stepper、compare_table、param_slider 三种受控类型。",
			Parameters: object(map[string]any{
				"title":     map[string]any{"type": "string"},
				"steps":     map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"sections":  map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"widgets":   map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"citations": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
			}, "title"),
		},
		{
			Name:        v2ToolRunSandbox,
			Description: "在隔离子进程中运行受限 Starlark 代码并返回真实标准输出或错误。",
			Parameters: object(map[string]any{
				"starlark_code": map[string]any{"type": "string", "description": "不超过 16 KB 的受限 Starlark 代码"},
			}, "starlark_code"),
		},
		{
			Name:        v2ToolStartQuiz,
			Description: "记录一次随堂快测或综合小测请求，交由界面进入检验模式；不在对话中泄露题目。",
			Parameters: object(map[string]any{
				"scope": map[string]any{"type": "string", "description": "检验范围或主题"},
				"count": map[string]any{"type": "integer", "description": "题目数量；快测 1-3 题，综合 3-5 题"},
				"mode":  map[string]any{"type": "string", "enum": []string{"quick", "comprehensive"}},
			}),
		},
	}
}

func v2IsKnownTool(name string) bool {
	switch strings.TrimSpace(name) {
	case v2ToolReadMaterial, v2ToolSearchKnowledge, v2ToolWebVerify,
		v2ToolUpdateHandout, v2ToolRunSandbox, v2ToolStartQuiz:
		return true
	default:
		return false
	}
}

type v2ToolRuntime struct {
	tutor        *Tutor
	session      memory.StudySession
	req          V2TurnRequest
	result       *V2TurnResult
	currentPage  int
	whisperCards []string
}

func (r *v2ToolRuntime) addCitation(c memory.SessionCitation) {
	if r == nil || r.result == nil {
		return
	}
	c.Label = strings.TrimSpace(c.Label)
	c.URL = strings.TrimSpace(c.URL)
	c.Snippet = v2TruncateRunes(strings.TrimSpace(c.Snippet), 200)
	if c.Label == "" && c.URL == "" && c.Page == 0 {
		return
	}
	for i := range r.result.Citations {
		existing := &r.result.Citations[i]
		if c.URL != "" && existing.URL == c.URL {
			if existing.Label == "" {
				existing.Label = c.Label
			}
			if existing.Snippet == "" {
				existing.Snippet = c.Snippet
			}
			if c.Verified {
				existing.Verified = true
			}
			return
		}
		if c.URL == "" && existing.URL == "" && c.Page == existing.Page && strings.EqualFold(existing.Label, c.Label) {
			if existing.Snippet == "" {
				existing.Snippet = c.Snippet
			}
			if c.Verified {
				existing.Verified = true
			}
			return
		}
	}
	r.result.Citations = append(r.result.Citations, c)
}

func (r *v2ToolRuntime) addWhisperCard(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	for _, existing := range r.whisperCards {
		if strings.EqualFold(existing, name) {
			return
		}
	}
	r.whisperCards = append(r.whisperCards, name)
}

func (r *v2ToolRuntime) status(text string) {
	if r == nil || r.req.OnToolStatus == nil {
		return
	}
	text = strings.TrimSpace(v2SanitizeCopy(text))
	if text != "" {
		r.req.OnToolStatus(text)
	}
}

func (r *v2ToolRuntime) executeTool(ctx context.Context, name, rawArgs string) string {
	if ctx == nil {
		ctx = context.Background()
	}
	switch strings.TrimSpace(name) {
	case v2ToolReadMaterial:
		return r.toolReadMaterial(rawArgs)
	case v2ToolSearchKnowledge:
		return r.toolSearchKnowledge(rawArgs)
	case v2ToolWebVerify:
		return r.toolWebVerify(ctx, rawArgs)
	case v2ToolUpdateHandout:
		return r.toolUpdateHandout(rawArgs)
	case v2ToolRunSandbox:
		return r.toolRunSandbox(ctx, rawArgs)
	case v2ToolStartQuiz:
		return r.toolStartQuiz(rawArgs)
	default:
		return v2ToolErrorJSON(fmt.Sprintf("未知工具：%s", strings.TrimSpace(name)))
	}
}

func v2ToolErrorJSON(message string) string {
	payload := struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}{OK: false, Error: v2SanitizeCopy(strings.TrimSpace(message))}
	raw, err := json.Marshal(payload)
	if err != nil {
		return `{"ok":false,"error":"工具执行失败"}`
	}
	return string(raw)
}

func v2ToolOKJSON(payload map[string]any) string {
	if payload == nil {
		payload = map[string]any{}
	}
	payload["ok"] = true
	raw, err := json.Marshal(payload)
	if err != nil {
		return `{"ok":true}`
	}
	return string(raw)
}

func v2DecodeToolArgs(raw string) (map[string]any, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return map[string]any{}, nil
	}
	if strings.HasPrefix(s, `"`) {
		var inner string
		if err := json.Unmarshal([]byte(s), &inner); err == nil {
			s = strings.TrimSpace(inner)
		}
	}
	if s == "" {
		return map[string]any{}, nil
	}
	decoder := json.NewDecoder(strings.NewReader(s))
	decoder.UseNumber()
	var out map[string]any
	if err := decoder.Decode(&out); err != nil {
		return nil, fmt.Errorf("工具参数不是有效 JSON 对象: %w", err)
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

func v2ArgString(args map[string]any, keys ...string) string {
	for _, key := range keys {
		value, ok := args[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case string:
			if trimmed := strings.TrimSpace(typed); trimmed != "" {
				return trimmed
			}
		case json.Number:
			if trimmed := strings.TrimSpace(typed.String()); trimmed != "" {
				return trimmed
			}
		case float64:
			return strconv.FormatFloat(typed, 'f', -1, 64)
		case bool:
			return strconv.FormatBool(typed)
		}
	}
	return ""
}

func v2ArgInt(args map[string]any, keys ...string) int {
	for _, key := range keys {
		value, ok := args[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case json.Number:
			if n, err := typed.Int64(); err == nil {
				return int(n)
			}
			if f, err := typed.Float64(); err == nil {
				return int(f)
			}
		case float64:
			return int(typed)
		case int:
			return typed
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil {
				return n
			}
		}
	}
	return 0
}

func (r *v2ToolRuntime) resolveFile(fileID string) (memory.ManagedFile, error) {
	if r == nil || r.tutor == nil || r.tutor.cfg.Store == nil {
		return memory.ManagedFile{}, fmt.Errorf("记忆库未就绪")
	}
	fileID = strings.TrimSpace(fileID)
	if fileID == "" {
		fileID = strings.TrimSpace(r.session.ActiveFileID)
	}
	if fileID == "" {
		files, err := r.tutor.cfg.Store.ListSessionFiles(r.session.ID)
		if err != nil {
			return memory.ManagedFile{}, err
		}
		if len(files) > 0 {
			fileID = files[0].ID
		}
	}
	if fileID == "" {
		return memory.ManagedFile{}, fmt.Errorf("当前会话还没有挂接资料")
	}
	return r.tutor.cfg.Store.GetManagedFile(fileID)
}

func (r *v2ToolRuntime) toolReadMaterial(rawArgs string) string {
	args, err := v2DecodeToolArgs(rawArgs)
	if err != nil {
		return v2ToolErrorJSON(err.Error())
	}
	page := v2ArgInt(args, "page")
	query := v2ArgString(args, "query")
	fileID := v2ArgString(args, "file_id")
	if page > 0 {
		r.status(fmt.Sprintf("翻阅第 %d 页原文…", page))
	} else {
		r.status("翻阅原文资料…")
	}

	file, err := r.resolveFile(fileID)
	if err != nil {
		return v2ToolErrorJSON(err.Error())
	}
	if strings.TrimSpace(file.SourceID) == "" {
		return v2ToolErrorJSON("这份资料还没有可读取的原文切片")
	}
	chunks, err := r.tutor.cfg.Store.ListChunks(file.SourceID)
	if err != nil {
		return v2ToolErrorJSON("读取原文切片失败")
	}
	selected := v2SelectMaterialChunks(chunks, page, query)
	if len(selected) == 0 {
		if page > 0 {
			return v2ToolErrorJSON(fmt.Sprintf("第 %d 页没有找到相关原文片段", page))
		}
		return v2ToolErrorJSON("没有找到相关原文片段")
	}

	var b strings.Builder
	if strings.TrimSpace(file.OrigName) != "" {
		fmt.Fprintf(&b, "资料：%s\n", file.OrigName)
	}
	const maxRunes = 2800
	used := 0
	for _, chunk := range selected {
		pageNo := chunk.PageNo
		if pageNo <= 0 {
			pageNo = 1
		}
		content := strings.TrimSpace(chunk.Content)
		if content == "" {
			continue
		}
		remaining := maxRunes - used
		if remaining <= 0 {
			break
		}
		content = v2TruncateRunes(content, remaining)
		if content == "" {
			break
		}
		fmt.Fprintf(&b, "[P%d] %s\n\n", pageNo, content)
		used += utf8.RuneCountInString(content)
		r.addCitation(memory.SessionCitation{
			Page:     pageNo,
			Label:    file.OrigName,
			Snippet:  v2TruncateRunes(content, 180),
			Verified: true,
		})
	}
	if used == 0 {
		return v2ToolErrorJSON("没有找到可读的原文内容")
	}
	return strings.TrimSpace(b.String())
}

func v2SelectMaterialChunks(chunks []memory.Chunk, page int, query string) []memory.Chunk {
	q := strings.ToLower(strings.TrimSpace(query))
	qTokens := v2QueryTokens(q)
	matchesQuery := func(ch memory.Chunk) bool {
		if q == "" {
			return false
		}
		text := strings.ToLower(ch.Heading + "\n" + ch.Content)
		if strings.Contains(text, q) {
			return true
		}
		for _, token := range qTokens {
			if utf8.RuneCountInString(token) >= 2 && strings.Contains(text, token) {
				return true
			}
		}
		return false
	}

	var exact, adjacent, queryHits []memory.Chunk
	for _, chunk := range chunks {
		if page > 0 {
			switch chunk.PageNo {
			case page:
				exact = append(exact, chunk)
			case page - 1, page + 1:
				adjacent = append(adjacent, chunk)
			}
		}
		if matchesQuery(chunk) {
			queryHits = append(queryHits, chunk)
		}
	}

	var selected []memory.Chunk
	switch {
	case page > 0 && len(exact) > 0:
		if q != "" {
			for _, chunk := range exact {
				if matchesQuery(chunk) {
					selected = append(selected, chunk)
				}
			}
		}
		if len(selected) == 0 {
			selected = exact
		}
	case page > 0 && len(adjacent) > 0:
		selected = adjacent
	case len(queryHits) > 0:
		selected = queryHits
	case page <= 0 && q == "" && len(chunks) > 0:
		selected = chunks
	}
	if len(selected) > 3 {
		selected = selected[:3]
	}
	return selected
}

func (r *v2ToolRuntime) toolSearchKnowledge(rawArgs string) string {
	args, err := v2DecodeToolArgs(rawArgs)
	if err != nil {
		return v2ToolErrorJSON(err.Error())
	}
	query := v2ArgString(args, "query")
	course := v2ArgString(args, "course")
	if query != "" {
		r.status(fmt.Sprintf("对照旧笔记「%s」…", v2TruncateRunes(query, 16)))
	} else {
		r.status("翻阅旧笔记…")
	}
	cards, err := r.tutor.cfg.Store.SearchConceptCards(query, course, 6)
	if err != nil {
		return v2ToolErrorJSON("检索旧笔记失败")
	}
	if len(cards) == 0 {
		return "没有找到相关旧笔记。"
	}
	var b strings.Builder
	for i, card := range cards {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "%d. %s\n", i+1, card.CanonicalName)
		if summary := strings.TrimSpace(card.CoreSummary); summary != "" {
			fmt.Fprintf(&b, "核心摘要：%s\n", summary)
		}
		var insights []string
		for _, insight := range card.UserInsights {
			if text := strings.TrimSpace(insight.Text); text != "" {
				insights = append(insights, text)
			}
		}
		if len(insights) > 0 {
			fmt.Fprintf(&b, "我自己的理解：%s\n", strings.Join(insights, "；"))
		}
		var pitfalls []string
		for _, pitfall := range card.Pitfalls {
			if !pitfall.Resolved && strings.TrimSpace(pitfall.Description) != "" {
				pitfalls = append(pitfalls, strings.TrimSpace(pitfall.Description))
			}
		}
		if len(pitfalls) > 0 {
			fmt.Fprintf(&b, "待巩固的易混点：%s\n", strings.Join(pitfalls, "；"))
		}
		fmt.Fprintf(&b, "当前状态：%s\n", v2EvidenceLabel(card))
		r.addWhisperCard(card.CanonicalName)
	}
	return strings.TrimSpace(b.String())
}

func v2EvidenceLabel(card memory.ConceptCard) string {
	switch card.EvidenceLevel {
	case memory.EvidenceVerifiedIndependent:
		if date := strings.TrimSpace(card.LastVerifiedAt); date != "" {
			return "独立过关（" + date + "）"
		}
		return "独立过关"
	case memory.EvidenceParaphrased:
		return "自己复述过"
	default:
		return "已接触"
	}
}

func (r *v2ToolRuntime) toolWebVerify(ctx context.Context, rawArgs string) string {
	args, err := v2DecodeToolArgs(rawArgs)
	if err != nil {
		return v2ToolErrorJSON(err.Error())
	}
	query := strings.TrimSpace(v2ArgString(args, "public_query"))
	if !r.webQueryAllowed(query) {
		return v2WebVerifyDegradeJSON
	}
	r.status(fmt.Sprintf("联网核实「%s」…", v2TruncateRunes(query, 18)))
	out := r.tutor.cfg.Grounder.Verify(ctx, query, nil, r.tutor.cfg.PageFetcher)
	verified := (out.Level == grounding.LevelSourceFound || out.Level == grounding.LevelBodyVerified) && len(out.Citations) > 0
	if !verified {
		payload := struct {
			Verified bool   `json:"verified"`
			Reason   string `json:"reason"`
		}{
			Verified: false,
			Reason:   "联网核实没有找到可靠公开来源，请直接向学生坦白依据不足",
		}
		raw, _ := json.Marshal(payload)
		return string(raw)
	}

	sources := make([]memory.SessionCitation, 0, len(out.Citations))
	var titles []string
	for _, citation := range out.Citations {
		label := strings.TrimSpace(citation.Label)
		url := strings.TrimSpace(citation.URL)
		if label == "" {
			label = url
		}
		if label != "" {
			titles = append(titles, label)
		}
		snippet := v2VerifiedSnippet(out, url)
		sessionCitation := memory.SessionCitation{
			Label:    label,
			URL:      url,
			Snippet:  snippet,
			Verified: true,
		}
		sources = append(sources, sessionCitation)
		r.addCitation(sessionCitation)
	}
	summary := fmt.Sprintf("已核实公开来源（%s）", out.Level)
	if len(titles) > 0 {
		summary += "：" + strings.Join(titles, "；")
	}
	if excerpt := v2FirstFetchedExcerpt(out); excerpt != "" {
		summary += "。正文摘录：" + excerpt
	}
	payload := struct {
		Verified bool                     `json:"verified"`
		Query    string                   `json:"query,omitempty"`
		Level    string                   `json:"level,omitempty"`
		Summary  string                   `json:"summary,omitempty"`
		Context  string                   `json:"context,omitempty"`
		Sources  []memory.SessionCitation `json:"sources,omitempty"`
	}{
		Verified: true,
		Query:    query,
		Level:    out.Level,
		Summary:  v2TruncateRunes(summary, 600),
		Context:  v2TruncateRunes(strings.TrimSpace(out.ContextText), 1800),
		Sources:  sources,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return v2ToolErrorJSON("联网核实结果序列化失败")
	}
	return string(raw)
}

func (r *v2ToolRuntime) webQueryAllowed(query string) bool {
	if r == nil || r.tutor == nil || r.tutor.cfg.Grounder == nil || !r.req.AllowWebVerify {
		return false
	}
	query = strings.TrimSpace(query)
	if query == "" || utf8.RuneCountInString(query) > v2WebVerifyMaxRunes {
		return false
	}
	if strings.ContainsAny(query, "\r\n\t") {
		return false
	}
	for _, ru := range query {
		if ru == 0 || unicode.IsControl(ru) {
			return false
		}
	}
	if strings.Contains(query, `\`) {
		return false
	}
	lower := strings.ToLower(query)
	for _, marker := range []string{
		"file://", "http://localhost", "https://localhost", "/users/", "/home/",
		"/root/", "/tmp/", "/private/", "/var/", "/etc/", "~/", `\\`, "../", "./",
		"@", "学号", "手机号", "身份证", "我的笔记", "我的作业", "我上传", "我的课件",
	} {
		if strings.Contains(lower, marker) {
			return false
		}
	}
	if v2HasLongDigitRun(query, 7) {
		return false
	}
	runes := []rune(query)
	for i := 0; i+2 < len(runes); i++ {
		if ((runes[i] >= 'a' && runes[i] <= 'z') || (runes[i] >= 'A' && runes[i] <= 'Z')) &&
			runes[i+1] == ':' && (runes[i+2] == '/' || runes[i+2] == '\\') {
			return false
		}
	}
	for _, attachment := range r.req.Attachments {
		if v2QueryOverlapsPrivate(query, attachment.Text, 10) {
			return false
		}
	}
	if r.tutor.cfg.Store != nil {
		// 1. Guard ALL managed files & courseware chunks across the local library (not just current session).
		allFiles, err := r.tutor.cfg.Store.ListManagedFiles()
		if err != nil {
			return false
		}
		for _, file := range allFiles {
			name := strings.ToLower(strings.TrimSpace(file.OrigName))
			if utf8.RuneCountInString(name) >= 4 && strings.Contains(lower, name) {
				return false
			}
			if strings.TrimSpace(file.SourceID) == "" {
				continue
			}
			chunks, listErr := r.tutor.cfg.Store.ListChunks(file.SourceID)
			if listErr != nil {
				return false
			}
			for _, chunk := range chunks {
				if v2QueryOverlapsPrivate(query, chunk.Content, 12) {
					return false
				}
			}
		}
		// 2. Guard ALL concept cards' verbatim user insights & private pitfalls across the entire Knowledge Base.
		cards, err := r.tutor.cfg.Store.ListConceptCards(memory.ConceptCardFilter{Limit: 500})
		if err != nil {
			return false
		}
		for _, card := range cards {
			for _, ins := range card.UserInsights {
				if v2QueryOverlapsPrivate(query, ins.Text, 10) {
					return false
				}
			}
			for _, pit := range card.Pitfalls {
				if v2QueryOverlapsPrivate(query, pit.Description, 10) {
					return false
				}
			}
		}
	}
	return true
}

func v2HasLongDigitRun(s string, minDigits int) bool {
	run := 0
	for _, r := range s {
		if r >= '0' && r <= '9' {
			run++
			if run >= minDigits {
				return true
			}
		} else {
			run = 0
		}
	}
	return false
}

func v2QueryOverlapsPrivate(query, privateText string, minOverlap int) bool {
	if minOverlap < 8 {
		minOverlap = 8
	}
	q := v2NormalizeForMatch(query)
	c := v2NormalizeForMatch(privateText)
	if q == "" || c == "" {
		return false
	}
	qRunes := []rune(q)
	cRunes := []rune(c)
	if len(qRunes) >= minOverlap && strings.Contains(c, q) {
		return true
	}
	if len(cRunes) >= minOverlap && strings.Contains(q, c) {
		return true
	}
	if len(qRunes) >= minOverlap && len(cRunes) >= minOverlap {
		for i := 0; i+minOverlap <= len(qRunes); i++ {
			if strings.Contains(c, string(qRunes[i:i+minOverlap])) {
				return true
			}
		}
	}
	return false
}

func v2VerifiedSnippet(out grounding.VerifiedOutcome, url string) string {
	for _, page := range out.FetchedPages {
		if strings.EqualFold(strings.TrimSpace(page.URL), strings.TrimSpace(url)) {
			if text := strings.TrimSpace(page.CleanText); text != "" {
				return v2TruncateRunes(text, 220)
			}
		}
	}
	return ""
}

func v2FirstFetchedExcerpt(out grounding.VerifiedOutcome) string {
	for _, page := range out.FetchedPages {
		if text := strings.TrimSpace(page.CleanText); text != "" {
			return v2TruncateRunes(text, 260)
		}
	}
	return ""
}

func (r *v2ToolRuntime) toolUpdateHandout(rawArgs string) string {
	args, err := v2DecodeToolArgs(rawArgs)
	if err != nil {
		return v2ToolErrorJSON(err.Error())
	}
	r.status("整理动态讲义…")
	title := v2ArgString(args, "title")
	if title == "" {
		title = strings.TrimSpace(r.session.Title)
	}
	if title == "" {
		title = "学习路线"
	}
	steps := v2ParseHandoutSteps(args["steps"])
	sections := v2ParseHandoutSections(args["sections"])
	widgets, filteredWidgets := v2ParseHandoutWidgets(args["widgets"])
	citations := v2ParseHandoutCitations(args["citations"])

	handout := memory.DynamicHandout{
		Title:     v2SanitizeCopy(title),
		Steps:     steps,
		Sections:  sections,
		Widgets:   widgets,
		Citations: citations,
		UpdatedAt: r.tutor.now().UTC().Format(time.RFC3339Nano),
	}
	if err := r.tutor.cfg.Store.UpdateStudySessionHandout(r.session.ID, handout); err != nil {
		return v2ToolErrorJSON("保存动态讲义失败")
	}
	persisted := handout
	if sess, err := r.tutor.cfg.Store.GetStudySession(r.session.ID); err == nil && strings.TrimSpace(sess.HandoutJSON) != "" {
		var decoded memory.DynamicHandout
		if json.Unmarshal([]byte(sess.HandoutJSON), &decoded) == nil {
			persisted = decoded
		}
	}
	for _, citation := range persisted.Citations {
		r.addCitation(citation)
	}
	r.result.HandoutUpdated = &persisted
	if r.req.OnHandoutUpdated != nil {
		r.req.OnHandoutUpdated(persisted)
	}
	return v2ToolOKJSON(map[string]any{
		"title":            persisted.Title,
		"steps":            len(persisted.Steps),
		"sections":         len(persisted.Sections),
		"widgets":          len(persisted.Widgets),
		"filtered_widgets": filteredWidgets,
	})
}

func v2ParseHandoutSteps(value any) []memory.HandoutStep {
	items := v2AnySlice(value)
	out := make([]memory.HandoutStep, 0, len(items))
	for _, item := range items {
		switch typed := item.(type) {
		case string:
			if text := strings.TrimSpace(typed); text != "" {
				out = append(out, memory.HandoutStep{Title: v2SanitizeCopy(text), Status: "todo"})
			}
		case map[string]any:
			title := v2ArgString(typed, "title", "name")
			status := v2ArgString(typed, "status")
			summary := v2ArgString(typed, "summary", "description")
			if title == "" && summary == "" {
				continue
			}
			if status == "" {
				status = "todo"
			}
			out = append(out, memory.HandoutStep{
				Title:   v2SanitizeCopy(title),
				Status:  v2SanitizeCopy(status),
				Summary: v2SanitizeCopy(summary),
			})
		}
		if len(out) >= 12 {
			break
		}
	}
	if out == nil {
		out = []memory.HandoutStep{}
	}
	return out
}

func v2ParseHandoutSections(value any) []memory.HandoutSection {
	items := v2AnySlice(value)
	out := make([]memory.HandoutSection, 0, len(items))
	for _, item := range items {
		switch typed := item.(type) {
		case string:
			if text := strings.TrimSpace(typed); text != "" {
				out = append(out, memory.HandoutSection{Body: v2SanitizeCopy(text)})
			}
		case map[string]any:
			heading := v2ArgString(typed, "heading", "title")
			body := v2ArgString(typed, "body", "content", "text")
			formula := v2ArgString(typed, "formula")
			sourceNote := v2ArgString(typed, "source_note", "source")
			if heading == "" && body == "" && formula == "" && sourceNote == "" {
				continue
			}
			out = append(out, memory.HandoutSection{
				Heading:    v2SanitizeCopy(heading),
				Body:       v2SanitizeCopy(body),
				Formula:    v2SanitizeCopy(formula),
				SourceNote: v2SanitizeCopy(sourceNote),
			})
		}
		if len(out) >= 20 {
			break
		}
	}
	if out == nil {
		out = []memory.HandoutSection{}
	}
	return out
}

func v2ParseHandoutWidgets(value any) ([]memory.HandoutWidget, int) {
	items := v2AnySlice(value)
	out := make([]memory.HandoutWidget, 0, len(items))
	filtered := 0
	for _, item := range items {
		typed, ok := item.(map[string]any)
		if !ok {
			filtered++
			continue
		}
		kind := strings.ToLower(v2ArgString(typed, "kind", "type"))
		switch kind {
		case "stepper", "compare_table", "param_slider":
		default:
			filtered++
			continue
		}
		title := v2ArgString(typed, "title", "name")
		rawData := map[string]any{}
		for key, val := range typed {
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "kind", "type", "title", "name", "data":
				continue
			default:
				rawData[key] = val
			}
		}
		if nestedData, ok := typed["data"].(map[string]any); ok {
			for key, val := range nestedData {
				rawData[key] = val
			}
		}
		data := v2SanitizeWidgetData(rawData)
		out = append(out, memory.HandoutWidget{
			Kind:  kind,
			Title: v2SanitizeCopy(title),
			Data:  data,
		})
		if len(out) >= 20 {
			break
		}
	}
	if out == nil {
		out = []memory.HandoutWidget{}
	}
	return out, filtered
}

func v2SanitizeWidgetData(data map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range data {
		cleanKey := strings.TrimSpace(key)
		if cleanKey == "" || v2UnsafeWidgetKey(cleanKey) {
			continue
		}
		if cleanValue, ok := v2SanitizeWidgetValue(value, 0); ok {
			out[cleanKey] = cleanValue
		}
	}
	return out
}

func v2UnsafeWidgetKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if strings.HasPrefix(lower, "on") {
		return true
	}
	switch lower {
	case "script", "javascript", "js", "html", "innerhtml", "outerhtml", "srcdoc",
		"eval", "exec", "iframe", "object", "embed", "formaction":
		return true
	}
	return false
}

func v2SanitizeWidgetValue(value any, depth int) (any, bool) {
	if depth > 4 {
		return nil, false
	}
	switch typed := value.(type) {
	case nil, bool:
		return typed, true
	case string:
		text := strings.TrimSpace(typed)
		lower := strings.ToLower(text)
		if strings.Contains(lower, "<script") || strings.Contains(lower, "javascript:") ||
			strings.Contains(lower, "data:text/html") || strings.Contains(lower, "<iframe") {
			return nil, false
		}
		return v2SanitizeCopy(v2TruncateRunes(text, 2000)), true
	case json.Number:
		return typed, true
	case float64, float32, int, int64, int32, uint, uint64:
		return typed, true
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			if len(out) >= 50 {
				break
			}
			if clean, ok := v2SanitizeWidgetValue(item, depth+1); ok {
				out = append(out, clean)
			}
		}
		return out, true
	case []string:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			if len(out) >= 50 {
				break
			}
			if clean, ok := v2SanitizeWidgetValue(item, depth+1); ok {
				out = append(out, clean)
			}
		}
		return out, true
	case map[string]any:
		return v2SanitizeWidgetData(typed), true
	default:
		return nil, false
	}
}

func v2ParseHandoutCitations(value any) []memory.SessionCitation {
	items := v2AnySlice(value)
	out := make([]memory.SessionCitation, 0, len(items))
	for _, item := range items {
		switch typed := item.(type) {
		case string:
			if label := strings.TrimSpace(typed); label != "" {
				out = append(out, memory.SessionCitation{Label: v2SanitizeCopy(label)})
			}
		case map[string]any:
			citation := memory.SessionCitation{
				Page:     v2ArgInt(typed, "page"),
				Label:    v2ArgString(typed, "label", "title", "source"),
				Snippet:  v2ArgString(typed, "snippet", "quote"),
				URL:      v2ArgString(typed, "url", "link"),
				Verified: v2ArgBool(typed, "verified"),
			}
			citation.Label = v2SanitizeCopy(citation.Label)
			citation.Snippet = v2SanitizeCopy(citation.Snippet)
			citation.URL = v2SanitizeCitationURL(citation.URL)
			if citation.Label == "" && citation.URL == "" && citation.Page == 0 {
				continue
			}
			out = append(out, citation)
		}
		if len(out) >= 20 {
			break
		}
	}
	if out == nil {
		out = []memory.SessionCitation{}
	}
	return out
}

func v2SanitizeCitationURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{"javascript:", "data:", "vbscript:"} {
		if strings.HasPrefix(lower, prefix) {
			return ""
		}
	}
	return trimmed
}

func v2AnySlice(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case []string:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	case string:
		if strings.TrimSpace(typed) == "" {
			return nil
		}
		return []any{typed}
	default:
		return nil
	}
}

func v2ArgBool(args map[string]any, keys ...string) bool {
	for _, key := range keys {
		value, ok := args[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case bool:
			return typed
		case string:
			switch strings.ToLower(strings.TrimSpace(typed)) {
			case "true", "1", "yes", "是":
				return true
			case "false", "0", "no", "否":
				return false
			}
		case json.Number:
			if n, err := typed.Int64(); err == nil {
				return n != 0
			}
		}
	}
	return false
}

func (r *v2ToolRuntime) toolRunSandbox(ctx context.Context, rawArgs string) string {
	args, err := v2DecodeToolArgs(rawArgs)
	if err != nil {
		return v2ToolErrorJSON(err.Error())
	}
	code := v2ArgString(args, "starlark_code", "code")
	if code == "" {
		return v2ToolErrorJSON("请提供非空的 Starlark 代码")
	}
	r.status("运行沙盒实验…")
	out, err := experiment.Run(ctx, code)
	if err != nil {
		payload := struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}{OK: false, Error: err.Error()}
		raw, _ := json.Marshal(payload)
		return string(raw)
	}
	return v2ToolOKJSON(map[string]any{"stdout": out})
}

func (r *v2ToolRuntime) toolStartQuiz(rawArgs string) string {
	args, err := v2DecodeToolArgs(rawArgs)
	if err != nil {
		return v2ToolErrorJSON(err.Error())
	}
	scope := v2ArgString(args, "scope")
	if scope == "" {
		scope = strings.TrimSpace(r.session.Title)
	}
	if scope == "" {
		scope = "当前学习内容"
	}
	mode, count := v2NormalizeQuizMode(v2ArgString(args, "mode"), v2ArgInt(args, "count"))
	r.status("准备随堂检验…")
	r.result.QuizTrigger = &V2QuizTrigger{
		Scope: v2SanitizeCopy(scope),
		Count: count,
		Mode:  mode,
	}
	return v2ToolOKJSON(map[string]any{
		"scope":   v2SanitizeCopy(scope),
		"count":   count,
		"mode":    mode,
		"message": "已准备好这次检验，请在界面上开始作答。",
	})
}

func v2ToolHistoryEntry(name, rawArgs string) string {
	name = strings.TrimSpace(name)
	args := strings.TrimSpace(rawArgs)
	if args == "" {
		return name
	}
	return name + " " + v2TruncateRunes(args, 160)
}

func v2TruncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return string(runes[:max-1]) + "…"
}

func v2SanitizeCopy(s string) string {
	replacer := strings.NewReplacer(
		"Harness 透视", "开发者诊断",
		"Harness透视", "开发者诊断",
		"改判", "更正",
		"标为手动掌握", "记为自己已掌握",
		"能力证据", "学习记录",
		"错因假设", "易错点",
		"确认忘记", "需要再确认",
		"独立作答防透题", "独立作答",
		"知识点速查", "要点回顾",
		"盲区中心", "待巩固",
		"L1/L2/L3", "",
		"L1 / L2 / L3", "",
		"L1、L2、L3", "",
		"l1/l2/l3", "",
		"l1 / l2 / l3", "",
		"L1", "",
		"L2", "",
		"L3", "",
		"l1", "",
		"l2", "",
		"l3", "",
	)
	return replacer.Replace(s)
}

func v2QueryTokens(s string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(token string) {
		token = strings.ToLower(strings.TrimSpace(token))
		if token == "" || seen[token] {
			return
		}
		seen[token] = true
		out = append(out, token)
	}
	runes := []rune(s)
	var word []rune
	var han []rune
	flushWord := func() {
		if len(word) > 0 {
			add(string(word))
			word = word[:0]
		}
	}
	flushHan := func() {
		if len(han) == 0 {
			return
		}
		if len(han) <= 16 {
			add(string(han))
		}
		if len(han) > 2 {
			limit := len(han) - 1
			if limit > 8 {
				limit = 8
			}
			for i := 0; i < limit; i++ {
				add(string(han[i : i+2]))
			}
		}
		han = han[:0]
	}
	for _, ru := range runes {
		switch {
		case unicode.Is(unicode.Han, ru):
			flushWord()
			han = append(han, ru)
		case ru < 128 && (unicode.IsLetter(ru) || unicode.IsDigit(ru)):
			flushHan()
			word = append(word, unicode.ToLower(ru))
		default:
			flushWord()
			flushHan()
		}
	}
	flushWord()
	flushHan()
	return out
}

func v2RecallQueries(title, question string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(q string) {
		q = strings.TrimSpace(q)
		if q == "" {
			return
		}
		key := strings.ToLower(q)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, q)
	}
	add(title)
	for _, token := range v2QueryTokens(title) {
		add(token)
	}
	add(v2TruncateRunes(question, 80))
	for _, token := range v2QueryTokens(question) {
		add(token)
		if len(out) >= 16 {
			break
		}
	}
	if len(out) > 16 {
		out = out[:16]
	}
	return out
}

func v2SortedCitationPages(citations []memory.SessionCitation) []int {
	seen := map[int]bool{}
	var pages []int
	for _, citation := range citations {
		if citation.Page > 0 && !seen[citation.Page] {
			seen[citation.Page] = true
			pages = append(pages, citation.Page)
		}
	}
	sort.Ints(pages)
	return pages
}

func v2HasVerifiedWebCitation(citations []memory.SessionCitation) bool {
	for _, citation := range citations {
		if citation.Verified && strings.TrimSpace(citation.URL) != "" {
			return true
		}
	}
	return false
}
