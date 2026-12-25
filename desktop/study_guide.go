package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/xiaomai1011/Aporis/core/knowledge"
	"github.com/xiaomai1011/Aporis/core/memory"
)

// studyGuide is the deterministic first-read guide shown with a fresh import.
// It only reuses the imported outline, knowledge points and readable text; it
// never calls a model or uploads the material.
type studyGuide struct {
	Body          string
	StartTargetID string
	StartKPID     string
	StartPage     int
}

type guideTopic struct {
	Title, Detail, TargetID, KPID string
	Page, Seq                     int
}

var (
	guidePageTitleRe  = regexp.MustCompile(`^(第\s*\d+\s*页|page\s*\d+|\d+)$`)
	guidePageNumRe    = regexp.MustCompile(`第\s*(\d+)\s*页`)
	guideAsciiTokenRe = regexp.MustCompile(`[a-z0-9]+`)
)

func guideNoiseTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" || guidePageTitleRe.MatchString(strings.ToLower(t)) {
		return true
	}
	for _, prefix := range []string{"/", "／", "资料原题", "原题", "习题", "参考答案", "答案", "解析：", "题目："} {
		if strings.HasPrefix(t, prefix) {
			return true
		}
	}
	return false
}

func guideTruncateRunes(s string, max int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

func guidePageFromLocator(locator string) int {
	m := guidePageNumRe.FindStringSubmatch(locator)
	if len(m) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

func guidePageLabel(page int) string {
	if page <= 0 {
		return ""
	}
	return fmt.Sprintf("第 %d 页", page)
}

func buildStudyGuide(source memory.Source, chunks []memory.Chunk, kps []memory.KnowledgePoint, targets []memory.LearningTarget, intro knowledge.LessonIntro) studyGuide {
	byID := make(map[string]memory.Chunk, len(chunks))
	readable := false
	for _, ch := range chunks {
		byID[ch.ID] = ch
		if strings.TrimSpace(ch.Content) != "" {
			readable = true
		}
	}
	var topics []guideTopic
	seen := map[string]bool{}
	addTopic := func(title, detail, chunkID, targetID, kpID, locator string) {
		title = strings.TrimSpace(title)
		if guideNoiseTitle(title) || seen[title] {
			return
		}
		seen[title] = true
		ch := byID[chunkID]
		page := ch.PageNo
		if page <= 0 {
			page = guidePageFromLocator(locator)
		}
		if strings.TrimSpace(detail) == "" || strings.Contains(detail, "能说明本章的关键条件并完成相应任务") {
			detail = ""
			// Keep a short, attributable excerpt when only an outline is available.
			for _, line := range strings.Split(ch.Content, "\n") {
				line = strings.TrimSpace(strings.TrimLeft(line, "# "))
				if line == title || guideNoiseTitle(line) || strings.ContainsAny(line, "？?") || strings.Contains(line, "答案：") {
					continue
				}
				if len([]rune(line)) >= 8 {
					detail = line
					break
				}
			}
		}
		topics = append(topics, guideTopic{Title: guideTruncateRunes(title, 36), Detail: guideTruncateRunes(detail, 64), Page: page, Seq: ch.Seq, TargetID: targetID, KPID: kpID})
	}
	for _, target := range targets {
		if target.Status == memory.TargetArchived || target.Status == memory.TargetMerged || target.OriginalQuestion != nil || target.OriginTag == memory.OriginTagSourceQuestion {
			continue
		}
		addTopic(target.Title, target.ActionGoal, target.ChunkID, target.ID, target.KPID, target.SourceLocator)
	}
	if len(topics) == 0 {
		for _, kp := range kps {
			addTopic(kp.Title, kp.Summary, kp.ChunkID, "", kp.ID, kp.SourceLocator)
		}
	}
	if len(topics) == 0 {
		for _, c := range chunks {
			if strings.TrimSpace(c.Content) != "" {
				addTopic(c.Heading, "", c.ID, "", "", "")
			}
		}
	}
	sort.SliceStable(topics, func(i, j int) bool {
		if topics[i].Page != topics[j].Page {
			return topics[i].Page < topics[j].Page
		}
		return topics[i].Seq < topics[j].Seq
	})
	// When a deck begins with a cover and an explicit table of contents,
	// start from the first actual lesson, including in offline mode.
	if len(topics) > 2 && topics[0].Page == 1 && topics[1].Page == 2 && pdfFrontMatterTOCTitle(topics[1].Title) {
		topics = topics[2:]
	}
	title := strings.TrimSpace(source.Title)
	if title == "" {
		title = "这份资料"
	} else {
		title = "《" + title + "》"
	}

	if !readable && source.SourceType != "image" {
		return studyGuide{Body: title + "暂时没有读到可用的正文。可以打开原页核对，换一份文字清晰的资料，或直接提问。"}
	}
	if len(topics) == 0 {
		return studyGuide{Body: title + "暂时没有足够的依据推荐学习起点。可以打开课件，选中有疑问的地方直接问我。"}
	}
	start := topics[0]
	overview, reason := "", ""
	for _, topic := range topics {
		if topic.Title == strings.TrimSpace(intro.StartTitle) && topic.TargetID != "" {
			start = topic
			overview = guideTruncateRunes(intro.Overview, 110)
			reason = guideTruncateRunes(intro.Reason, 55)
			break
		}
	}
	link := func(topic guideTopic) string {
		label := topic.Title
		if page := guidePageLabel(topic.Page); page != "" {
			label += "（" + page + "）"
		}
		return label
	}
	if overview == "" {
		overview = title
		if len(topics) > 1 {
			overview += "从「" + topics[0].Title + "」讲起，接着讨论「" + topics[len(topics)-1].Title + "」。"
		} else if start.Page > 0 {
			// A repeated slide header is one section, not a one-page lesson.
			// Read the next heading from each page sharing that header.
			for _, ch := range chunks {
				if ch.PageNo <= start.Page {
					continue
				}
				first, rest, ok := strings.Cut(strings.TrimSpace(ch.Content), "\n")
				if !ok || strings.TrimSpace(first) != start.Title {
					continue
				}
				line, _, _ := strings.Cut(strings.TrimSpace(rest), "\n")
				line = strings.TrimSpace(line)
				if guideNoiseTitle(line) || len([]rune(line)) > 42 || strings.ContainsAny(line, "？?") {
					continue
				}
				addTopic(line, "", ch.ID, "", "", "")
			}
			if len(topics) > 1 {
				overview += "这一节从「" + topics[1].Title + "」讲到「" + topics[len(topics)-1].Title + "」。"
			}
		}
	}
	if reason == "" {
		reason = strings.TrimLeft(strings.TrimPrefix(strings.TrimSpace(start.Detail), start.Title), " ：:-—。")
		reason = strings.TrimLeft(reason, " ●⚫▪◆•·○◉➢-")
		if reason != "" && start.Page > 0 && len([]rune(reason)) <= 36 && !strings.ContainsAny(reason, "。！？") {
			reason = "先弄清「" + reason + "」，再对照后面的例子。"
		} else if reason != "" && len(topics) > 1 && start.Page > 0 && strings.HasPrefix(start.Detail, start.Title) {
			reason = "先对照这一页的「" + reason + "」，再看后面的例子。"
		}
		if reason == "" {
			reason = "先弄清这里的基本概念，后面读到例子时就能对照原文。"
		}
	}
	body := overview + "\n\n建议先看 **" + link(start) + "**。" + reason
	var choices []string
	for _, topic := range topics {
		if topic.Title != start.Title {
			choices = append(choices, link(topic))
		}
		if len(choices) == 3 {
			break
		}
	}
	if len(choices) > 0 {
		body += "\n\n也可以直接看 " + strings.Join(choices, "、") + "。"
		body += "\n\n点「看课件」可以对照原文。想从哪里开始，直接告诉我就好。"
	} else {
		body += "\n\n也可以跳过这里，点「看课件」挑一段感兴趣的内容，直接问我。"
	}
	return studyGuide{Body: body, StartTargetID: start.TargetID, StartKPID: start.KPID, StartPage: start.Page}
}

var guideAsciiStop = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "this": true, "that": true,
	"page": true, "pdf": true, "md": true, "doc": true, "file": true,
}

var guideChineseStop = map[string]bool{
	"什么": true, "怎么": true, "为什么": true, "如何": true, "这个": true, "那个": true,
	"一个": true, "一下": true, "可以": true, "我们": true, "你们": true, "今天": true,
	"明天": true, "现在": true, "然后": true, "就是": true, "不是": true, "还是": true,
	"只看": true, "只学": true, "别考": true, "不要": true, "帮我": true, "给我": true,
	"讲讲": true, "讲解": true, "学习": true, "多少": true, "到底": true, "分钟": true,
	"十分": true, "天只": true, "考我": true, "指什": true, "的时": true, "时候": true,
	"问题": true, "这题": true, "理解": true, "出题": true, "先别": true, "别出": true,
	"切换": true, "回到": true, "开始": true, "复习": true, "主要": true, "重点": true,
	"看看": true, "资料": true, "内容": true, "课件": true, "老师": true,
}

// guideTarget returns the best matching learning target for an explicit topic
// selection request in the current material, or "" when intent is unclear.
// Prefer named targets and use page headings for sparse offline outlines.
func (s *AppState) guideTarget(question string) string {
	q := strings.TrimSpace(question)
	if q == "" || s == nil || len(s.Targets) == 0 {
		return ""
	}
	lowerQ := strings.ToLower(q)
	if !guideSelectionCue(lowerQ) && !wantsPractice(q) {
		return ""
	}
	if strings.Contains(lowerQ, "不要切") || strings.Contains(lowerQ, "不想看") || strings.Contains(lowerQ, "别切") {
		return ""
	}
	sourceID := strings.TrimSpace(s.SelectedSourceID)
	if sourceID == "" && s.ActiveSession != nil {
		sourceID = strings.TrimSpace(s.ActiveSession.SourceID)
	}

	// Only explicit topic selections reach here. Prefer titles to incidental
	// references in explanations, breaking ties in reading order.
	ascii, han := guideQueryAsciiTerms(lowerQ), guideQueryChineseTerms(lowerQ)
	bestID, bestScore := "", 0
	consider := func(id, title, goal string) {
		title, goal = strings.ToLower(title), strings.ToLower(goal)
		score := 0
		for _, term := range ascii {
			if guideHasAsciiWord(title, term) {
				score += 12
				if strings.HasPrefix(title, term) {
					score += 2
				}
			} else if guideHasAsciiWord(goal, term) {
				score += 2
			}
		}
		for _, term := range han {
			if strings.Contains(title, term) {
				score += len([]rune(term))
			}
		}
		if score > bestScore {
			bestID, bestScore = id, score
		}
	}
	pages := make(map[string]string)
	for _, target := range s.Targets {
		if target.SourceID != sourceID || target.OriginalQuestion != nil || target.OriginTag == memory.OriginTagSourceQuestion ||
			target.Status == memory.TargetArchived || target.Status == memory.TargetMerged {
			continue
		}
		if target.KPID == "" && target.ChunkID != "" {
			pages[target.ChunkID] = target.ID
		}
		if !guideNoiseTitle(target.Title) {
			consider(target.ID, target.Title, target.ActionGoal)
		}
	}
	if bestID != "" || len(ascii) == 0 && len(han) == 0 {
		return bestID
	}
	// Offline imports can have a generic page target for every slide but
	// only a few named points. Allow a title near the top of a page to
	// resolve an explicit topic, never a passing mention in the body.
	for _, ch := range s.Chunks {
		id := pages[ch.ID]
		if id == "" || ch.PageNo <= 0 {
			continue
		}
		lines := 0
		for _, line := range strings.Split(ch.Content, "\n") {
			line = strings.ToLower(strings.TrimSpace(line))
			if line == "" {
				continue
			}
			lines++
			if lines > 2 {
				break
			}
			if guideNoiseTitle(line) || len([]rune(line)) > 56 {
				continue
			}
			consider(id, line, "")
		}
	}
	return bestID
}

func guideSelectionCue(lowerQ string) bool {
	cues := []string{
		"只看", "只学", "只讲", "先看", "先学", "先讲", "切到", "切换到", "换到",
		"换成", "改看", "改学", "回到", "复习", "想学", "要学", "学一下", "看一下",
		"讲一下", "讲讲", "教我", "带我学", "开始学", "今天学", "今天看", "主要看",
		"重点看", "想看懂", "想看", "想听",
	}
	for _, cue := range cues {
		if strings.Contains(lowerQ, cue) {
			return true
		}
	}
	return false
}

func guideHasAsciiWord(text, word string) bool {
	for _, tok := range guideAsciiTokenRe.FindAllString(text, -1) {
		if tok == word {
			return true
		}
	}
	return false
}

func guideQueryAsciiTerms(lowerQ string) []string {
	seen := map[string]bool{}
	out := make([]string, 0)
	for _, tok := range guideAsciiTokenRe.FindAllString(lowerQ, -1) {
		if len(tok) < 2 || guideAsciiStop[tok] || seen[tok] {
			continue
		}
		seen[tok] = true
		out = append(out, tok)
	}
	return out
}

func guideQueryChineseTerms(lowerQ string) []string {
	seen := map[string]bool{}
	out := make([]string, 0)
	for _, run := range strings.FieldsFunc(lowerQ, func(r rune) bool {
		return !unicode.Is(unicode.Han, r)
	}) {
		rs := []rune(run)
		if len(rs) < 2 {
			continue
		}
		for n := 2; n <= 3; n++ {
			for i := 0; i+n <= len(rs); i++ {
				term := string(rs[i : i+n])
				if guideChineseStop[term] || seen[term] {
					continue
				}
				seen[term] = true
				out = append(out, term)
			}
		}
	}
	return out
}

// A guide is a navigation aid, not a completed conversation or model history.
const studyGuideEvent = "study_guide"

type savedGuide struct {
	SourceID string
	Hash     string
	Start    string
	Body     string
}

func (s *AppState) showImportGuide(src memory.Source, start, body string) {
	s.Messages = []ChatMessage{s.newMessage("tutor", "资料已导入", body, "课程导览")}
	s.Messages[0].SkipHistory = true
	s.Messages[0].guideStart = start
	if s.ActiveSession == nil {
		return
	}
	payload, _ := json.Marshal(savedGuide{src.ID, src.ContentHash, start, body})
	if _, err := s.harness.Store().AppendEvent(memory.Event{
		SessionID: s.ActiveSession.ID, EventType: studyGuideEvent, PayloadJSON: string(payload),
	}); err != nil {
		s.ErrorBanner = "导览仅在当前窗口可见，未能保存：" + err.Error()
	}
}

func (s *AppState) restoreGuide(ev memory.Event) []ChatMessage {
	var guide savedGuide
	if json.Unmarshal([]byte(ev.PayloadJSON), &guide) != nil || guide.Body == "" {
		return nil
	}
	src, ok := s.SelectedSource()
	if !ok || src.ID != guide.SourceID || src.ContentHash != guide.Hash {
		return nil
	}
	msgs := []ChatMessage{newMessageAt("tutor", "资料已导入", guide.Body, "课程导览", ev.CreatedAt.Local())}
	msgs[0].SkipHistory, msgs[0].guideStart = true, guide.Start
	return msgs
}

func (s *AppState) startGuideDraft() {
	if s.Busy || !s.studying() || s.FreeAskQuestion != "" {
		return
	}
	target, ok := s.wbSelectedTarget()
	if !ok {
		return
	}
	s.FreeAskQuestion = "从「" + target.Title + "」开始，先用一个简单的例子讲讲。"
	s.focusChatDraft = true
	wbComposerMode = "freeask"
}
