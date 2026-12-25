package main

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	hctx "github.com/xiaomai1011/Aporis/core/context"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

// courseLocation remembers the exact study position before a same-course
// material switch. It is deliberately small: one previous material only.
type courseLocation struct {
	SourceID     string
	SessionID    string
	KPID         string
	TargetID     string
	Page         int
	Draft        string
	FreeQuestion string
	FreeExcerpt  string
	PDFViewMode  string
	// ArrivedSessionID is the session active right after switching. It lets the
	// first explicit reference question work even before any tutor reply exists,
	// while a genuinely new session no longer matches.
	ArrivedSessionID string
}

var (
	courseLeadingSeries  = regexp.MustCompile(`^\s*(?:\d+(?:\.\d+)+(?:-\d+)?|\d+(?:-\d+)+)[\s_\-–—]*`)
	courseTrailingSeries = regexp.MustCompile(`[\s_\-–—]*[（(]\s*([一二三四五六七八九十百零〇两\d]+)\s*[）)]\s*$`)
	courseTrailingUnit   = regexp.MustCompile(`[\s_\-–—]*第\s*([一二三四五六七八九十百零〇两\d]+)\s*(?:讲|章|节|份|册|课)\s*$`)
)

// courseName resolves the explicit course grouping first. An explicit empty
// string in config means the source is standalone. Without config we only
// infer from a recognizable series title, never from a broad subject.
func (s *AppState) courseName(src memory.Source) string {
	if s != nil && s.Cfg.CourseNames != nil {
		if name, ok := s.Cfg.CourseNames[src.ID]; ok {
			return strings.TrimSpace(name)
		}
	}
	return inferCourseName(src)
}

func inferCourseName(src memory.Source) string {
	title := courseSourceLabel(src)
	if title == "" {
		return ""
	}
	title = courseTrimKnownExt(title)
	core := strings.TrimSpace(title)
	hadLeading := false
	if loc := courseLeadingSeries.FindStringIndex(core); loc != nil && loc[0] == 0 {
		core = strings.TrimSpace(core[loc[1]:])
		hadLeading = true
	}
	hadTrailing := false
	if loc := courseTrailingSeries.FindStringSubmatchIndex(core); loc != nil {
		core = strings.TrimSpace(core[:loc[0]])
		hadTrailing = true
	} else if loc := courseTrailingUnit.FindStringSubmatchIndex(core); loc != nil {
		core = strings.TrimSpace(core[:loc[0]])
		hadTrailing = true
	}
	if core == "" || (!hadLeading && !hadTrailing) {
		return ""
	}
	core = strings.Trim(core, " \t\r\n_-–—·.")
	if core == "" {
		return ""
	}
	return strings.Join(strings.Fields(core), " ")
}

func courseSourceLabel(src memory.Source) string {
	if title := strings.TrimSpace(src.Title); title != "" {
		return title
	}
	path := strings.TrimSpace(src.OriginPath)
	if path == "" {
		return ""
	}
	path = strings.ReplaceAll(path, "\\", "/")
	return filepath.Base(path)
}

func courseTrimKnownExt(name string) string {
	lower := strings.ToLower(name)
	for _, ext := range []string{".pdf", ".md", ".markdown", ".txt", ".pptx", ".ppt", ".docx", ".doc"} {
		if strings.HasSuffix(lower, ext) {
			return strings.TrimSpace(name[:len(name)-len(ext)])
		}
	}
	return strings.TrimSpace(name)
}

func courseNormalize(v string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(v)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func courseSameName(a, b string) bool {
	na, nb := courseNormalize(a), courseNormalize(b)
	return na != "" && na == nb
}

func (s *AppState) courseCurrentSource() (memory.Source, bool) {
	if s == nil {
		return memory.Source{}, false
	}
	if src, ok := findSource(s.Sources, s.SelectedSourceID); ok {
		return src, true
	}
	if src, ok := s.resolveSource(s.SelectedSourceID); ok {
		return src, true
	}
	return memory.Source{}, false
}

func (s *AppState) courseSourcesFor(name string) []memory.Source {
	if s == nil || strings.TrimSpace(name) == "" {
		return nil
	}
	sources := append([]memory.Source(nil), s.Sources...)
	if len(sources) == 0 && s.harness != nil {
		if list, err := s.harness.ListSources(""); err == nil {
			sources = append(sources, list...)
		}
	}
	out := make([]memory.Source, 0)
	for _, src := range sources {
		if courseSameName(s.courseName(src), name) {
			out = append(out, src)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return courseSourceLess(out[i], out[j], s)
	})
	return out
}

type courseSeriesKey struct {
	hasLeading bool
	parts      []int
	hasNum     bool
	num        int
}

func courseSeriesPosition(src memory.Source) courseSeriesKey {
	title := courseTrimKnownExt(courseSourceLabel(src))
	var key courseSeriesKey
	if loc := courseLeadingSeries.FindString(title); loc != "" {
		raw := strings.TrimRightFunc(loc, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '_' || r == '-' || r == '–' || r == '—'
		})
		raw = strings.ReplaceAll(raw, "-", ".")
		for _, part := range strings.Split(raw, ".") {
			if n, err := strconv.Atoi(part); err == nil {
				key.parts = append(key.parts, n)
			}
		}
		key.hasLeading = len(key.parts) > 0
	}
	if m := courseTrailingSeries.FindStringSubmatch(title); len(m) == 2 {
		if n := courseNumberValue(m[1]); n > 0 {
			key.hasNum, key.num = true, n
		}
	} else if m := courseTrailingUnit.FindStringSubmatch(title); len(m) == 2 {
		if n := courseNumberValue(m[1]); n > 0 {
			key.hasNum, key.num = true, n
		}
	}
	return key
}

func courseNumberValue(v string) int {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil {
		return n
	}
	digits := map[rune]int{'零': 0, '〇': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}
	total, current := 0, 0
	seen := false
	for _, r := range v {
		if d, ok := digits[r]; ok {
			current = d
			seen = true
			continue
		}
		switch r {
		case '十':
			if current == 0 {
				current = 1
			}
			total += current * 10
			current = 0
			seen = true
		case '百':
			if current == 0 {
				current = 1
			}
			total += current * 100
			current = 0
			seen = true
		}
	}
	if !seen {
		return 0
	}
	return total + current
}

func courseSourceLess(a, b memory.Source, s *AppState) bool {
	ka, kb := courseSeriesPosition(a), courseSeriesPosition(b)
	if ka.hasLeading != kb.hasLeading {
		return ka.hasLeading
	}
	if ka.hasLeading && kb.hasLeading {
		if cmp := courseCompareInts(ka.parts, kb.parts); cmp != 0 {
			return cmp < 0
		}
	}
	if ka.hasNum != kb.hasNum {
		return ka.hasNum
	}
	if ka.hasNum && kb.hasNum && ka.num != kb.num {
		return ka.num < kb.num
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	if a.Title != b.Title {
		return a.Title < b.Title
	}
	return a.ID < b.ID
}

func courseCompareInts(a, b []int) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	}
	return 0
}

func courseActivityBlocked(s *AppState) bool {
	if s == nil {
		return false
	}
	// Planning, practice and exam activities all own the conversation area;
	// ordinary study questions must never pull cross-material history into them.
	return s.deskBlocked()
}

// resolveCourseReference maps explicit material names and "previous/next/
// another" wording onto another source in the current source's course.
func (s *AppState) resolveCourseReference(question string) (memory.Source, bool) {
	current, ok := s.courseCurrentSource()
	if !ok {
		return memory.Source{}, false
	}
	course := s.courseName(current)
	if course == "" {
		return memory.Source{}, false
	}
	all := s.courseSourcesFor(course)
	if len(all) < 2 {
		return memory.Source{}, false
	}
	others := make([]memory.Source, 0, len(all)-1)
	for _, src := range all {
		if src.ID != current.ID {
			others = append(others, src)
		}
	}
	if len(others) == 0 {
		return memory.Source{}, false
	}
	qNorm := courseNormalize(question)
	courseNorm := courseNormalize(course)
	var matched []memory.Source
	for _, src := range others {
		for _, alias := range courseSourceAliases(src, course) {
			if alias == "" || alias == courseNorm {
				continue
			}
			if strings.Contains(qNorm, alias) {
				matched = append(matched, src)
				break
			}
		}
	}
	if len(matched) == 1 {
		return matched[0], true
	}
	if len(matched) > 1 {
		return memory.Source{}, false
	}
	idx := -1
	for i, src := range all {
		if src.ID == current.ID {
			idx = i
			break
		}
	}
	q := strings.TrimSpace(question)
	if courseHasAny(q, "上一份", "前一份", "上一个课件", "前一个课件", "上一份课件", "上一份资料", "上一份材料", "上一份讲义", "上次那份") {
		if idx > 0 {
			return all[idx-1], true
		}
		return memory.Source{}, false
	}
	if courseHasAny(q, "下一份", "后一份", "下一个课件", "下一个资料", "下一份课件", "下一份资料", "下一份材料") {
		if idx >= 0 && idx+1 < len(all) {
			return all[idx+1], true
		}
		return memory.Source{}, false
	}
	if courseHasAny(q, "另一份课件", "另一份资料", "另一份材料", "另一份讲义", "另一个课件", "其他课件", "其他资料", "其他材料", "别的课件", "别的资料", "别的材料") || strings.Contains(courseNormalize(q), "另一份") {
		if len(others) == 1 {
			return others[0], true
		}
		if idx > 0 {
			return all[idx-1], true
		}
		if idx >= 0 && idx+1 < len(all) {
			return all[idx+1], true
		}
	}
	return memory.Source{}, false
}

func courseSourceAliases(src memory.Source, course string) []string {
	labels := []string{}
	if label := courseSourceLabel(src); label != "" {
		labels = append(labels, label)
		noExt := courseTrimKnownExt(label)
		labels = append(labels, noExt)
		stripped := courseLeadingSeries.ReplaceAllString(noExt, "")
		stripped = strings.TrimSpace(stripped)
		if stripped != "" {
			labels = append(labels, stripped)
		}
	}
	if course != "" {
		key := courseSeriesPosition(src)
		if key.hasNum && key.num > 0 {
			labels = append(labels, course+strconv.Itoa(key.num), course+courseChineseNumeral(key.num))
		}
	}
	out := make([]string, 0, len(labels))
	seen := map[string]bool{}
	for _, label := range labels {
		norm := courseNormalize(label)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	return out
}

func courseChineseNumeral(n int) string {
	if n <= 0 {
		return ""
	}
	digits := []string{"零", "一", "二", "三", "四", "五", "六", "七", "八", "九"}
	if n < 10 {
		return digits[n]
	}
	if n == 10 {
		return "十"
	}
	if n < 20 {
		return "十" + digits[n%10]
	}
	if n < 100 {
		tens, ones := n/10, n%10
		if ones == 0 {
			return digits[tens] + "十"
		}
		return digits[tens] + "十" + digits[ones]
	}
	return strconv.Itoa(n)
}

func courseHasAny(s string, cues ...string) bool {
	for _, cue := range cues {
		if strings.Contains(s, cue) {
			return true
		}
	}
	return false
}

func courseExplicitReference(question string) bool {
	q := strings.TrimSpace(question)
	if q == "" {
		return false
	}
	if courseHasAny(q, "对照", "参考", "对比", "结合", "引用", "沿用", "翻看", "回看", "翻到", "调出", "借用") {
		return true
	}
	return courseHasAny(q, "里我说的", "里我提的", "里我写的", "里我举的", "里我讲的", "我之前说的", "我上次说的", "上次在", "之前在那")
}

var coursePageMentionPattern = regexp.MustCompile(`(?:第\s*(\d+)\s*页|(?i:page|p)\.?\s*(\d+))`)

func courseRequestedPage(question string) int {
	m := coursePageMentionPattern.FindStringSubmatch(question)
	if len(m) < 3 {
		return 0
	}
	for _, raw := range m[1:] {
		if raw == "" {
			continue
		}
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func courseNavigationForbidden(question string) bool {
	q := strings.TrimSpace(question)
	if q == "" {
		return false
	}
	for _, cue := range []string{
		"先别切", "先不要切", "先不切", "别切", "不要切", "不用切", "不需要切", "暂不切", "暂时不切",
		"先别换", "别换", "不要换", "不用换", "不要切换", "别切换", "不要转到", "别转到",
		"不要跳到", "别跳到", "不要打开", "别打开", "不要进入", "别进入", "不要调出", "别调出",
		"不要回到", "别回到", "不要返回", "别返回", "不要离开", "别离开",
		"留在当前", "留在本页", "留在这页", "留在这份", "别切走", "不要切走",
	} {
		if strings.Contains(q, cue) {
			return true
		}
	}
	return false
}

// splitCourseNavigation separates a leading pure navigation clause from a
// following concrete request. The concrete request is only executed after the
// switch succeeds, and only once.
func splitCourseNavigation(question string) (nav, task string, ok bool) {
	q := strings.TrimSpace(question)
	if q == "" || courseNavigationForbidden(q) {
		return "", "", false
	}
	bestIdx := -1
	var bestNav, bestTask string
	consider := func(idx int, prefixLen int) {
		if idx <= 0 || idx >= len(q) {
			return
		}
		prefix := strings.TrimSpace(q[:idx])
		if prefix == "" || !coursePureNavigation(prefix) {
			return
		}
		rest := strings.TrimSpace(q[idx+prefixLen:])
		for {
			trimmed := rest
			for _, cut := range []string{"并且", "然后", "接着", "顺便", "同时", "而且", "并", "再", "且"} {
				if strings.HasPrefix(trimmed, cut) {
					trimmed = strings.TrimSpace(trimmed[len(cut):])
					break
				}
			}
			if trimmed == rest {
				break
			}
			rest = trimmed
		}
		rest = strings.TrimLeft(rest, " ，,；;。:：")
		rest = strings.TrimSpace(rest)
		if rest == "" {
			return
		}
		if bestIdx == -1 || idx < bestIdx {
			bestIdx, bestNav, bestTask = idx, prefix, rest
		}
	}
	for _, sep := range []string{"，", ",", "；", ";", "。", "\n"} {
		for offset := 0; offset < len(q); {
			i := strings.Index(q[offset:], sep)
			if i < 0 {
				break
			}
			consider(offset+i, len(sep))
			offset += i + len(sep)
		}
	}
	for _, conn := range []string{"然后", "接着", "并且", "顺便", "同时", "再"} {
		if i := strings.Index(q, conn); i > 0 {
			consider(i, len(conn))
		}
	}
	for _, cue := range []string{"帮我", "请帮", "给我", "麻烦", "总结", "概括", "梳理", "讲讲", "讲一下", "解释一下", "解释", "说明", "看看", "说说", "复习"} {
		if i := strings.Index(q, cue); i > 0 {
			consider(i, 0)
		}
	}
	if bestIdx >= 0 {
		return bestNav, bestTask, true
	}
	if coursePureNavigation(q) {
		return q, "", true
	}
	return "", "", false
}

var courseOnlyCurrentPageCues = []string{
	"只用本页", "只看本页", "只根据本页", "只按本页", "只以本页", "只基于本页", "仅本页", "仅根据本页", "仅看本页", "只限本页", "限定本页",
	"只用这页", "只看这页", "只根据这页", "只用这一页", "只看这一页", "只根据这一页", "只讲本页", "只讲这一页",
	"只用当前页", "只看当前页", "只根据当前页", "只基于当前页", "只依据当前页",
	"只看当前课件", "只用当前课件", "只根据当前课件", "只基于当前课件", "只依据当前课件",
	"只看这份", "只用这份", "只根据这份", "只看当前资料", "只用当前资料", "只根据当前资料", "仅用当前资料", "仅看当前资料",
}

// courseContextRestricted recognizes explicit limits on which materials,
// history or summaries may be cited. It takes precedence over material names
// and recall keywords in the same question.
func courseContextRestricted(question string) bool {
	q := strings.ToLower(strings.TrimSpace(question))
	if q == "" {
		return false
	}
	if courseHasAny(q, courseOnlyCurrentPageCues...) {
		return true
	}
	if courseHasAny(q,
		"不要参考其他", "不要参考别的", "不要引用其他", "不要引用别的", "不要用其他", "不要用别的", "别用其他", "别用别的",
		"不要看其他", "不要看别的", "不需要其他资料", "不需要其他课件", "不要参考任何", "不参考任何",
		"不要参考之前的", "不参考之前的", "不要参考旧", "不参考旧", "不要用之前的", "不用之前的", "不要用旧", "不用旧",
		"不要回顾之前", "不回顾之前", "不要参考历史", "不参考历史", "不要参考笔记", "不参考笔记", "不要参考摘要", "不参考摘要",
		"不要参考旧对话", "不参考旧对话", "不要参考旧内容", "不参考旧内容", "新对话",
	) {
		return true
	}
	negs := []string{"不要", "不", "别", "不用", "不需要", "无需", "不必", "禁止", "勿", "先别", "先不", "暂时不要", "暂时不", "不许"}
	for _, neg := range negs {
		for _, verb := range []string{"参考", "引用", "回顾", "联系", "对照", "结合", "沿用", "翻看", "回看", "调出", "带入", "混入"} {
			if strings.Contains(q, neg+verb) || strings.Contains(q, neg+"再"+verb) {
				return true
			}
		}
	}
	scope := []string{
		"课件", "资料", "材料", "讲义", "笔记", "历史", "记忆", "摘要", "对话", "旧内容",
		"之前", "上次", "其他", "别的", "当前", "本页", "这页", "这一页", "例子", "内容", "课程", "机器学习", "比喻", "说法",
	}
	for _, neg := range negs {
		for _, verb := range []string{"提", "提到"} {
			if (strings.Contains(q, neg+verb) || strings.Contains(q, neg+"再"+verb)) && courseHasAny(q, scope...) {
				return true
			}
		}
		for _, verb := range []string{"用", "使用"} {
			needle := neg + verb
			at := strings.Index(q, needle)
			if at < 0 {
				continue
			}
			after := []rune(q[at+len(needle):])
			if len(after) > 16 {
				after = after[:16]
			}
			if courseHasAny(string(after), scope...) {
				return true
			}
		}
	}
	return false
}

func courseRestrictionBlocksSource(question string, target memory.Source) bool {
	if !courseContextRestricted(question) {
		return false
	}
	qLower := strings.ToLower(strings.TrimSpace(question))
	if courseHasAny(qLower, courseOnlyCurrentPageCues...) {
		return true
	}
	if courseHasAny(qLower,
		"不要参考其他", "不要参考别的", "不要引用其他", "不要引用别的", "不要用其他", "不要用别的", "别用其他", "别用别的",
		"不要看其他", "不要看别的", "不要参考任何", "不参考任何", "不需要其他资料", "不需要其他课件",
	) {
		return true
	}
	qNorm := courseNormalize(question)
	for _, alias := range courseSourceAliases(target, "") {
		if alias == "" {
			continue
		}
		idx := strings.Index(qNorm, alias)
		if idx < 0 {
			continue
		}
		before := qNorm[:idx]
		if len([]rune(before)) > 32 {
			r := []rune(before)
			before = string(r[len(r)-32:])
		}
		for _, neg := range []string{
			"不要参考", "不参考", "别参考", "不用参考", "不需要参考", "无需参考", "不要引用", "不引用", "别引用", "不用引用",
			"不要用", "别用", "不用", "不要使用", "不使用", "别使用",
			"不要回顾", "不回顾", "不用回顾", "不要对照", "不对照", "不要联系", "不联系", "不要结合", "不结合",
			"不要提到", "不提到", "别提", "不要提", "不要沿用", "不沿用", "不要翻开", "不要翻看", "不翻看", "不要回看", "不回看",
		} {
			at := strings.LastIndex(before, neg)
			if at < 0 {
				continue
			}
			between := before[at+len(neg):]
			if courseHasAny(between, "只看", "只用", "只根据", "只按", "仅看", "仅用", "改看", "直接看", "而是", "改参考") {
				continue
			}
			return true
		}
	}
	return false
}

func (s *AppState) courseOtherPageRequest(question string) (memory.Source, int, bool) {
	if s == nil || s.harness == nil || courseActivityBlocked(s) {
		return memory.Source{}, 0, false
	}
	page := courseRequestedPage(question)
	if page <= 0 {
		return memory.Source{}, 0, false
	}
	current, ok := s.courseCurrentSource()
	if !ok {
		return memory.Source{}, 0, false
	}
	course := s.courseName(current)
	if course == "" {
		return memory.Source{}, 0, false
	}
	target, ok := s.resolveCourseReference(question)
	if !ok || target.ID == current.ID || !courseSameName(s.courseName(target), course) {
		return memory.Source{}, 0, false
	}
	if courseRestrictionBlocksSource(question, target) {
		return memory.Source{}, 0, false
	}
	return target, page, true
}

// coursePageEvidence returns original text and page provenance from the
// current live version of an explicitly named same-course material. It never
// falls back to notebook summaries when the page is undiscussed or missing.
func (s *AppState) coursePageEvidence(question string) []hctx.Turn {
	target, page, ok := s.courseOtherPageRequest(question)
	if !ok || s.harness == nil || s.harness.Store() == nil {
		return nil
	}
	store := s.harness.Store()
	live, err := store.GetSource(target.ID)
	if err != nil || live.ID == "" {
		return nil
	}
	chunks, err := store.ListChunks(live.ID)
	if err != nil {
		return nil
	}
	parts := make([]string, 0, 2)
	for _, ch := range chunks {
		if ch.PageNo != page {
			continue
		}
		text := strings.TrimSpace(ch.Content)
		if text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	label := courseSourceLabel(live)
	if label == "" {
		label = "同课程资料"
	}
	prov := "【同课程·" + label + "·第" + strconv.Itoa(page) + "页·当前有效原文】"
	return []hctx.Turn{{
		Role:    llm.RoleAssistant,
		Content: prov + courseClipRunes(strings.Join(parts, "\n"), 1500),
	}}
}

func (s *AppState) hasCurrentStudyContext() bool {
	if s == nil || s.ActiveSession == nil || !s.studying() {
		return false
	}
	for i := range s.Messages {
		m := &s.Messages[i]
		if m.Study != nil && m.Role == "tutor" && !m.SkipHistory && !m.Study.OffTopic {
			return true
		}
	}
	// The in-memory cache can lag behind turns written directly to the store;
	// verify the active session itself (never other sessions or materials).
	if s.harness != nil && s.harness.Store() != nil && s.ActiveSession != nil {
		if events, err := s.harness.Store().ListEvents(s.ActiveSession.ID, 0); err == nil {
			for _, ev := range events {
				if ev.EventType != memory.StudyTurnEvent {
					continue
				}
				var turn memory.StudyTurn
				if json.Unmarshal([]byte(ev.PayloadJSON), &turn) != nil {
					continue
				}
				if strings.TrimSpace(turn.TargetID) == "" || strings.TrimSpace(turn.Reply) == "" || courseTurnHidden(turn) {
					continue
				}
				return true
			}
		}
	}
	// Right after a same-course switch the new material's first question may
	// explicitly reference the material just left. Once a fresh session starts
	// (different session ID) or the switch is returned from, this no longer applies.
	if s.courseBack.SourceID != "" && s.courseBack.ArrivedSessionID != "" &&
		s.ActiveSession.ID == s.courseBack.ArrivedSessionID {
		return true
	}
	return false
}

func courseTurnHidden(turn memory.StudyTurn) bool {
	if turn.OffTopic {
		return true
	}
	labels := turn.Title + " " + turn.Badge
	for _, word := range []string{"考试", "交卷", "评分", "参考解析", "我的作答", "补答", "考察题", "作答", "偏题提示", "回答中断", "已打断", "隐藏"} {
		if strings.Contains(labels, word) {
			return true
		}
	}
	return false
}

type courseTurnCandidate struct {
	turn       memory.StudyTurn
	target     memory.LearningTarget
	chunk      memory.Chunk
	page       int
	order      int
	score      int
	correction string
}

// courseHistory returns at most two short, attributed pairs from the most
// recent valid study session of a referenced same-course material. It reads the
// store's notebook whitelist in one batch so disabled, forgotten, archived and
// out-of-date entries can never leak across materials.
func (s *AppState) courseHistory(question string) []hctx.Turn {
	if s == nil || s.harness == nil || s.harness.Store() == nil {
		return nil
	}
	// newFollowUpRequest assembles history before launchChatOp marks the app
	// Busy. Do not gate this read on s.Busy, so valid requests really use it.
	if courseActivityBlocked(s) || courseContextRestricted(question) || !courseExplicitReference(question) || !s.hasCurrentStudyContext() {
		return nil
	}
	if _, _, otherPage := s.courseOtherPageRequest(question); otherPage {
		return nil
	}
	current, ok := s.courseCurrentSource()
	if !ok {
		return nil
	}
	course := s.courseName(current)
	if course == "" {
		return nil
	}
	targetSrc, ok := s.resolveCourseReference(question)
	if !ok || targetSrc.ID == current.ID || !courseSameName(s.courseName(targetSrc), course) {
		return nil
	}
	store := s.harness.Store()
	entries, err := store.Notebook([]string{targetSrc.ID})
	if err != nil || len(entries) == 0 {
		return nil
	}
	targets, err := store.ListLearningTargets(memory.TargetFilter{SourceID: targetSrc.ID})
	if err != nil {
		return nil
	}
	targetByID := make(map[string]memory.LearningTarget, len(targets))
	for _, target := range targets {
		targetByID[target.ID] = target
	}
	chunks, _ := store.ListChunks(targetSrc.ID)
	chunkByID := make(map[string]memory.Chunk, len(chunks))
	for _, ch := range chunks {
		chunkByID[ch.ID] = ch
	}

	bySession := map[string][]memory.NotebookEntry{}
	sessionLatest := map[string]time.Time{}
	for _, entry := range entries {
		if entry.Disabled || entry.SourceID != targetSrc.ID || strings.TrimSpace(entry.Reply) == "" {
			continue
		}
		target, live := targetByID[entry.TargetID]
		if !live || target.SourceID != targetSrc.ID || target.MergedIntoID != "" ||
			target.Status == memory.TargetMerged || target.Status == memory.TargetArchived ||
			entry.Version != target.SemanticVersion {
			continue
		}
		bySession[entry.SessionID] = append(bySession[entry.SessionID], entry)
		if _, seen := sessionLatest[entry.SessionID]; !seen {
			sessionLatest[entry.SessionID] = entry.CreatedAt
		}
	}
	if len(bySession) == 0 {
		return nil
	}
	sessions := make([]string, 0, len(bySession))
	for id := range bySession {
		sessions = append(sessions, id)
	}
	// Notebook lists newest first, so the first entry of a session is its latest.
	sort.SliceStable(sessions, func(i, j int) bool {
		ti, tj := sessionLatest[sessions[i]], sessionLatest[sessions[j]]
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return sessions[i] > sessions[j]
	})
	label := courseSourceLabel(targetSrc)
	if label == "" {
		label = "同课程资料"
	}
	for _, sessionID := range sessions {
		list := bySession[sessionID]
		// One batch read per session supplies the original excerpt when present.
		excerpts := map[string]string{}
		if events, loadErr := store.ListEvents(sessionID, 0); loadErr == nil {
			for _, ev := range events {
				if ev.EventType != memory.StudyTurnEvent {
					continue
				}
				var turn memory.StudyTurn
				if json.Unmarshal([]byte(ev.PayloadJSON), &turn) == nil && strings.TrimSpace(turn.Excerpt) != "" {
					excerpts[ev.ID] = turn.Excerpt
				}
			}
		}
		candidates := make([]courseTurnCandidate, 0, len(list))
		// Reverse to chronological order so selection matches event order.
		for i := len(list) - 1; i >= 0; i-- {
			entry := list[i]
			target := targetByID[entry.TargetID]
			ch := chunkByID[target.ChunkID]
			excerpt := strings.TrimSpace(excerpts[entry.ID])
			if excerpt == "" {
				excerpt = strings.TrimSpace(ch.Content)
			}
			if excerpt == "" {
				excerpt = strings.TrimSpace(entry.Locator)
			}
			page := courseTargetPage(target, chunkByID)
			candidates = append(candidates, courseTurnCandidate{
				turn: memory.StudyTurn{
					TargetID: entry.TargetID, Version: entry.Version,
					Question: entry.Question, Reply: entry.Reply,
					Excerpt: excerpt, Title: entry.TargetTitle,
				},
				target: target, chunk: ch, page: page, order: len(candidates),
				correction: entry.Correction,
			})
		}
		if len(candidates) == 0 {
			continue
		}
		chosen := courseSelectTurns(candidates, question)
		if len(chosen) == 0 {
			continue
		}
		out := make([]hctx.Turn, 0, len(chosen)*2)
		for _, c := range chosen {
			prov := "【同课程·" + label + "·第" + strconv.Itoa(c.page) + "页】"
			questionText := strings.TrimSpace(c.turn.Question)
			if questionText != "" {
				out = append(out, hctx.Turn{
					Role:    llm.RoleUser,
					Content: prov + "学生原话：" + courseClipRunes(courseSingleLine(questionText), 200),
				})
			}
			body := strings.TrimSpace(c.turn.Reply)
			content := prov + "老师讲解：" + courseClipRunes(courseSingleLine(body), 220)
			if excerpt := courseCandidateExcerpt(c); excerpt != "" {
				content += "\n原页片段：" + excerpt
			}
			if c.correction != "" {
				content += "\n【用户更正，优先于原回答】" + courseClipRunes(courseSingleLine(c.correction), 220)
			}
			out = append(out, hctx.Turn{Role: llm.RoleAssistant, Content: content})
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func courseTargetPage(target memory.LearningTarget, chunks map[string]memory.Chunk) int {
	if target.OriginalQuestion != nil && target.OriginalQuestion.PageNo > 0 {
		return target.OriginalQuestion.PageNo
	}
	if ch, ok := chunks[target.ChunkID]; ok && ch.PageNo > 0 {
		return ch.PageNo
	}
	if p := extractPageNumber(target.SourceLocator, 0); p > 0 {
		return p
	}
	return 1
}

func courseSelectTurns(candidates []courseTurnCandidate, question string) []courseTurnCandidate {
	if len(candidates) == 0 {
		return nil
	}
	qNorm := courseNormalize(question)
	qGrams := courseBigrams(qNorm)
	pool := make([]courseTurnCandidate, 0, len(candidates))
	for _, c := range candidates {
		if strings.TrimSpace(c.turn.Question) != "" {
			pool = append(pool, c)
		}
	}
	if len(pool) == 0 {
		pool = append(pool, candidates...)
	}
	for i := range pool {
		text := courseNormalize(pool[i].turn.Question + pool[i].turn.Reply + pool[i].target.Title + pool[i].turn.Excerpt + pool[i].chunk.Heading + pool[i].correction)
		textGrams := courseBigrams(text)
		score := 0
		for g := range qGrams {
			if textGrams[g] {
				score++
			}
		}
		if strings.TrimSpace(pool[i].turn.Question) != "" && countGrams(textGrams, qGrams) > 0 {
			score++
		}
		pool[i].score = score
	}
	any := false
	for _, c := range pool {
		if c.score > 0 {
			any = true
			break
		}
	}
	if any {
		relevant := make([]courseTurnCandidate, 0, len(pool))
		for _, c := range pool {
			if c.score > 0 {
				relevant = append(relevant, c)
			}
		}
		sort.SliceStable(relevant, func(i, j int) bool {
			if relevant[i].score != relevant[j].score {
				return relevant[i].score > relevant[j].score
			}
			return relevant[i].order > relevant[j].order
		})
		if len(relevant) > 2 {
			relevant = relevant[:2]
		}
		sort.SliceStable(relevant, func(i, j int) bool { return relevant[i].order < relevant[j].order })
		return relevant
	}
	if len(pool) > 2 {
		pool = pool[len(pool)-2:]
	}
	return pool
}

func courseBigrams(text string) map[string]bool {
	runes := []rune(text)
	out := map[string]bool{}
	for i := 0; i+1 < len(runes); i++ {
		out[string(runes[i:i+2])] = true
	}
	return out
}

func countGrams(text map[string]bool, query map[string]bool) int {
	n := 0
	for g := range query {
		if text[g] {
			n++
		}
	}
	return n
}

func courseCandidateExcerpt(c courseTurnCandidate) string {
	text := strings.TrimSpace(c.turn.Excerpt)
	if text == "" {
		text = strings.TrimSpace(c.chunk.Content)
	}
	if text == "" {
		text = strings.TrimSpace(c.target.SourceLocator)
	}
	text = courseSingleLine(text)
	if text == "" {
		return ""
	}
	return courseClipRunes(text, 140)
}

func courseSingleLine(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func courseClipRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

// navigateCourse only moves to an explicitly named or previous/next material
// in the same course. It never sends a message or edits the draft itself.
func (s *AppState) navigateCourse(question string) bool {
	if s == nil || s.harness == nil || s.Busy || courseActivityBlocked(s) {
		return false
	}
	if !coursePureNavigation(question) {
		return false
	}
	q := strings.TrimSpace(question)
	// The navigation phrase itself must never stay behind as a draft. A real
	// draft already in the composer is left untouched; on failure the phrase stays.
	navDraft := strings.TrimSpace(s.FreeAskQuestion) == q
	savedQuestion, savedExcerpt := s.FreeAskQuestion, s.FreeAskExcerpt
	clearNav := func() {
		if navDraft {
			s.FreeAskQuestion, s.FreeAskExcerpt = "", ""
		}
	}
	restoreNav := func() {
		if navDraft {
			s.FreeAskQuestion, s.FreeAskExcerpt = savedQuestion, savedExcerpt
		}
	}
	target, ok := s.resolveCourseReference(q)
	if !ok || target.ID == s.SelectedSourceID {
		// A generic "回到上一份课件" may also mean the material we just came
		// from, even when the current one is first in series order.
		if s.canReturnCourse() && courseHasAny(q, "上一份", "前一份", "回到", "返回", "回看", "上次那份") && !courseMentionsOtherMaterial(s, q) {
			clearNav()
			if s.returnCourseSource() {
				return true
			}
			restoreNav()
			return false
		}
		return false
	}
	clearNav()
	if s.canReturnCourse() && target.ID == s.courseBack.SourceID && courseHasAny(q, "回到", "返回", "回看") {
		if s.returnCourseSource() {
			return true
		}
		restoreNav()
		return false
	}
	if s.openCourseSource(target.ID) {
		if page := courseRequestedPage(q); page > 0 {
			s.JumpPDFPage(page)
		}
		return true
	}
	restoreNav()
	return false
}

func courseMentionsOtherMaterial(s *AppState, question string) bool {
	current, ok := s.courseCurrentSource()
	if !ok {
		return false
	}
	course := s.courseName(current)
	if course == "" {
		return false
	}
	qNorm := courseNormalize(question)
	courseNorm := courseNormalize(course)
	for _, src := range s.courseSourcesFor(course) {
		if src.ID == current.ID {
			continue
		}
		for _, alias := range courseSourceAliases(src, course) {
			if alias == "" || alias == courseNorm {
				continue
			}
			if strings.Contains(qNorm, alias) {
				return true
			}
		}
	}
	return false
}

func coursePureNavigation(question string) bool {
	q := strings.TrimSpace(question)
	if q == "" || len([]rune(q)) > 48 || courseNavigationForbidden(q) {
		return false
	}
	if courseHasAny(q, "为什么", "为何", "怎么", "怎样", "如何", "什么意思", "意思", "区别", "不同", "比较", "解释", "讲解", "证明", "推导", "答案", "题目", "考点", "知识点", "例子", "举例", "说了什么", "讲了什么", "提到", "说的", "讲过", "对照", "参考", "对比", "结合") {
		return false
	}
	hasVerb := courseHasAny(q, "切到", "切换到", "换到", "换去", "转到", "转去", "打开", "回到", "返回", "回看", "去看", "跳到", "进入", "调出")
	if !hasVerb {
		return false
	}
	qNorm := courseNormalize(q)
	if courseHasAny(q, "上一份", "前一份", "上一个课件", "前一个课件", "上一份课件", "下一份", "后一份", "下一份课件", "另一份", "另一个课件", "其他课件", "别的课件") || strings.Contains(qNorm, "上一份") || strings.Contains(qNorm, "下一份") {
		return true
	}
	// A concrete source name is checked by resolveCourseReference at call time;
	// reject only if no source-like noun or explicit alias could be present.
	return strings.Contains(q, "课件") || strings.Contains(q, "资料") || strings.Contains(q, "材料") || strings.Contains(q, "讲义") || courseLooksLikeMaterialMention(q)
}

func courseLooksLikeMaterialMention(q string) bool {
	if courseHasAny(q, "（", "(", "机器学习", "课件", "讲义", "资料", "材料") {
		return true
	}
	if regexp.MustCompile(`[（(][一二三四五六七八九十\d]+[）)]`).MatchString(q) {
		return true
	}
	if regexp.MustCompile(`(?i)\.(pdf|md|pptx?|docx?|txt)`).MatchString(q) {
		return true
	}
	if regexp.MustCompile(`\d+\.\d+`).MatchString(q) {
		return true
	}
	return false
}

// openCourseSource safely switches to another material of the same course
// and stores the single previous position for returnCourseSource.
func (s *AppState) openCourseSource(sourceID string) bool {
	if s == nil || s.harness == nil || s.Busy || courseActivityBlocked(s) {
		return false
	}
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return false
	}
	current, ok := s.courseCurrentSource()
	if !ok || current.ID == sourceID {
		return false
	}
	target, ok := s.resolveSource(sourceID)
	if !ok {
		return false
	}
	course := s.courseName(current)
	if course == "" || !courseSameName(course, s.courseName(target)) {
		return false
	}
	loc := courseLocation{
		SourceID:     current.ID,
		KPID:         s.SelectedKPID,
		TargetID:     s.SelectedTargetID,
		Page:         s.PDFPage,
		Draft:        s.AnswerInput,
		FreeQuestion: s.FreeAskQuestion,
		FreeExcerpt:  s.FreeAskExcerpt,
		PDFViewMode:  s.PDFViewMode,
	}
	if s.ActiveSession != nil {
		loc.SessionID = s.ActiveSession.ID
	}
	prevBack := s.courseBack
	s.SelectSource(sourceID)
	if s.SelectedSourceID != sourceID {
		s.courseBack = prevBack
		return false
	}
	loc.ArrivedSessionID = ""
	if s.ActiveSession != nil {
		loc.ArrivedSessionID = s.ActiveSession.ID
	}
	// Old-material composer text is stored in loc for returning, not carried
	// over as a draft on the new material.
	s.FreeAskQuestion, s.FreeAskExcerpt = "", ""
	s.courseBack = loc
	return true
}

// returnCourseSource restores the session, knowledge point, page and draft
// captured before the last same-course switch.
func (s *AppState) returnCourseSource() bool {
	if s == nil || s.harness == nil || s.Busy || courseActivityBlocked(s) {
		return false
	}
	if s.FreeAskQuestion != "" || s.FreeAskExcerpt != "" {
		s.StatusBanner = "当前还有问题草稿或引用，请先发送或清空。"
		return false
	}
	loc := s.courseBack
	if loc.SourceID == "" {
		return false
	}
	src, ok := s.resolveSource(loc.SourceID)
	if !ok {
		s.courseBack = courseLocation{}
		return false
	}
	s.SelectSource(src.ID)
	if s.SelectedSourceID != src.ID {
		return false
	}
	if loc.SessionID != "" {
		valid := false
		for _, sess := range s.SourceSessions {
			if sess.ID == loc.SessionID {
				valid = true
				break
			}
		}
		if !valid && s.harness != nil {
			if sess, err := s.harness.Store().GetSession(loc.SessionID); err == nil && sess.SourceID == src.ID {
				valid = true
			}
		}
		if valid {
			s.SelectSession(loc.SessionID)
		}
	}
	if loc.TargetID != "" && s.SelectedTargetID != loc.TargetID {
		if target, err := s.harness.GetLearningTarget(loc.TargetID); err == nil && target.SourceID == src.ID {
			s.SelectTarget(loc.TargetID)
		}
	}
	if loc.KPID != "" {
		if _, ok := findKP(s.KnowledgePoints, loc.KPID); ok {
			s.SelectKP(loc.KPID)
		}
	}
	if loc.PDFViewMode != "" {
		s.PDFViewMode = loc.PDFViewMode
	}
	if loc.Page > 0 {
		s.JumpPDFPage(loc.Page)
	}
	// Restore composer text last: SelectTarget/SelectSession may clear drafts.
	s.AnswerInput = loc.Draft
	s.FreeAskQuestion = loc.FreeQuestion
	s.FreeAskExcerpt = loc.FreeExcerpt
	s.courseBack = courseLocation{}
	return true
}

// canReturnCourse reports whether a valid previous same-course position exists.
func (s *AppState) canReturnCourse() bool {
	if s == nil || s.harness == nil || s.Busy || courseActivityBlocked(s) {
		return false
	}
	if s.courseBack.SourceID == "" || s.courseBack.SourceID == s.SelectedSourceID {
		return false
	}
	if s.courseBack.ArrivedSessionID != "" && (s.ActiveSession == nil || s.ActiveSession.ID != s.courseBack.ArrivedSessionID) {
		return false
	}
	prior, ok := findSource(s.Sources, s.courseBack.SourceID)
	current, curOK := findSource(s.Sources, s.SelectedSourceID)
	return ok && curOK && s.courseName(prior) != "" && courseSameName(s.courseName(prior), s.courseName(current))
}
