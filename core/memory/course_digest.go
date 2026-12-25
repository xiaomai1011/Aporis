package memory

import (
	"sort"
	"strings"
	"time"
	"unicode"
)

// CourseDigest is a read-only, in-memory index assembled from already loaded
// NotebookEntry values. It never touches the database or filesystem and keeps
// the original entry fields intact (student words, teacher reply, correction,
// locator/page and unfinished state stay distinguishable).
//
// Background callers build it from Store.Notebook output for finished sessions.
// Recall further excludes Disabled entries, omitted current sessions and any
// entry outside the requested course sources.
type CourseDigest struct {
	items []digestItem
}

type digestItem struct {
	entry          NotebookEntry
	questionToks   map[string]struct{}
	targetToks     map[string]struct{}
	replyToks      map[string]struct{}
	correctionToks map[string]struct{}
	noteToks       map[string]struct{}
	locatorToks    map[string]struct{}
	hasExample     bool
	hasDifficulty  bool
	hasUnfinished  bool
}

// digestStopReplacer removes Chinese conversational meta words before bigram
// tokenization so "之前在这门课我的例子/卡点/未完成" carries intent but does
// not pretend to be a topic.
var digestStopReplacer = strings.NewReplacer(
	"之前在这门课", " ", "在这门课", " ", "这门课", " ", "那门课", " ",
	"之前", " ", "上次", " ", "以前", " ", "我们", " ", "我的", " ",
	"例子", " ", "举例", " ", "示例", " ", "实验", " ", "案例", " ",
	"卡点", " ", "未完成", " ", "没完成", " ", "待办", " ",
	"什么", " ", "区别", " ", "比较", " ", "怎么", " ", "如何", " ",
	"为什么", " ", "请问", " ", "帮我", " ", "找一下", " ", "还记得", " ",
	"记得", " ", "学过", " ", "一下", " ", "有没有", " ", "哪些", " ",
	"关于", " ", "回顾", " ", "复习", " ", "总结", " ", "内容", " ",
	"问题", " ", "资料", " ", "课程", " ", "里面", " ", "中的", " ",
	"里的", " ", "是什么", " ", "什么是", " ", "有什么", " ", "还有", " ",
	"的", " ", "了", " ", "吗", " ", "呢", " ", "和", " ", "与", " ",
	"及", " ", "或", " ", "请", " ", "把", " ", "啊", " ", "吧", " ",
	"呀", " ", "嘛", " ", "哪", " ", "谁", " ", "么", " ",
)

// digestExcludedMarkers are explicit signals that a turn must not become
// long-term memory: guesses, requests not to remember, casual chat or
// informal remarks. Only student-authored fields are inspected.
var digestExcludedMarkers = []string{
	"我猜", "猜的", "不要记", "别记", "不用记", "不要保存", "不用保存",
	"别列为", "别把我", "只是好奇", "随便聊", "闲聊", "聊聊天", "非正式",
	"开玩笑", "别当真", "仅闲聊",
}

func digestEligible(e NotebookEntry) bool {
	if e.Disabled || e.Version <= 0 {
		return false
	}
	if strings.TrimSpace(e.SourceID) == "" || strings.TrimSpace(e.TargetID) == "" ||
		strings.TrimSpace(e.Question) == "" || strings.TrimSpace(e.Reply) == "" {
		return false
	}
	studentText := strings.ToLower(strings.Join([]string{e.Question, e.Attempt, e.Correction}, " "))
	for _, marker := range digestExcludedMarkers {
		if strings.Contains(studentText, marker) {
			return false
		}
	}
	return true
}

func digestNormalizeQuestion(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// digestTokens builds Chinese bigrams and lowercase ASCII words. Hyphenated
// words such as K-Means also produce a joined token (kmeans) so "KNN" and
// "K-Means" never collapse into each other just because both mention K.
func digestTokens(text string) map[string]struct{} {
	out := map[string]struct{}{}
	cleaned := strings.ToLower(text)
	runes := []rune(cleaned)

	var han, word []rune
	addWordToken := func(w string) {
		if w == "" || isDigits(w) || len([]rune(w)) < 2 {
			return
		}
		out[w] = struct{}{}
	}
	flushWord := func() {
		if len(word) == 0 {
			return
		}
		raw := string(word)
		word = word[:0]
		if !strings.Contains(raw, "-") {
			addWordToken(raw)
			return
		}
		parts := strings.Split(raw, "-")
		for _, part := range parts {
			addWordToken(part)
		}
		// Join hyphenated forms so K-Means and kmeans share one token while
		// remaining distinct from KNN (knn).
		addWordToken(strings.ReplaceAll(raw, "-", ""))
	}
	flushHan := func() {
		if len(han) == 0 {
			return
		}
		replaced := digestStopReplacer.Replace(string(han))
		segment := make([]rune, 0, len(han))
		flushSegment := func() {
			if len(segment) >= 2 {
				for i := 0; i+1 < len(segment); i++ {
					out[string(segment[i:i+2])] = struct{}{}
				}
				out[string(segment)] = struct{}{}
			}
			segment = segment[:0]
		}
		for _, r := range replaced {
			if unicode.Is(unicode.Han, r) {
				segment = append(segment, r)
			} else {
				flushSegment()
			}
		}
		flushSegment()
		han = han[:0]
	}
	isASCIIAlnum := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
	}

	for i, r := range runes {
		switch {
		case unicode.Is(unicode.Han, r):
			flushWord()
			han = append(han, r)
		case isASCIIAlnum(r):
			flushHan()
			word = append(word, r)
		case r == '-':
			flushHan()
			if len(word) > 0 && i+1 < len(runes) && isASCIIAlnum(runes[i+1]) {
				word = append(word, r)
			} else {
				flushWord()
			}
		default:
			flushWord()
			flushHan()
		}
	}
	flushWord()
	flushHan()
	return out
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func digestContainsAny(text string, markers []string) bool {
	for _, m := range markers {
		if strings.Contains(text, m) {
			return true
		}
	}
	return false
}

type digestIntents struct {
	example    bool
	difficulty bool
	unfinished bool
	correction bool
}

func detectDigestIntents(question string) digestIntents {
	q := strings.ToLower(question)
	return digestIntents{
		example:    digestContainsAny(q, []string{"例子", "举例", "示例", "实验", "案例", "example"}),
		difficulty: digestContainsAny(q, []string{"卡点", "难点", "不会", "不懂", "没懂", "困难", "误解", "薄弱", "没掌握", "错在哪"}),
		unfinished: digestContainsAny(q, []string{"未完成", "没完成", "待办", "还没", "未解决", "继续", "接着", "遗留", "上次没"}),
		correction: digestContainsAny(q, []string{"更正", "纠正", "修正", "订正", "改过", "不是这样"}),
	}
}

func digestFlags(e NotebookEntry, intents digestIntents) (example, difficulty, unfinished bool) {
	text := strings.ToLower(strings.Join([]string{e.Question, e.Reply, e.Explanation}, " "))
	example = digestContainsAny(text, []string{"例子", "举例", "示例", "实验", "案例", "例如", "比如"})
	difficulty = strings.TrimSpace(e.Attempt) != "" || strings.TrimSpace(e.Explanation) != "" ||
		digestContainsAny(text, []string{"卡点", "不懂", "误解", "不会", "错在哪"})
	unfinished = strings.TrimSpace(e.Later) != "" && !e.Resolved
	return
}

// BuildCourseDigest builds an in-memory index from NotebookEntry values.
// It excludes disabled/incomplete/guess/"don't remember"/informal entries,
// drops stale versions of the same target when a newer version is present,
// and merges repeated questions while keeping corrections explicit and newest
// first for each merged item.
func BuildCourseDigest(entries []NotebookEntry) *CourseDigest {
	d := &CourseDigest{}
	if len(entries) == 0 {
		return d
	}

	// Deduplicate by ID defensively, keeping the newest/highest version.
	byID := make(map[string]NotebookEntry, len(entries))
	for _, e := range entries {
		if !digestEligible(e) {
			continue
		}
		old, ok := byID[e.ID]
		if !ok || e.Version > old.Version || (e.Version == old.Version && e.CreatedAt.After(old.CreatedAt)) {
			byID[e.ID] = e
		}
	}
	if len(byID) == 0 {
		return d
	}

	// Drop out-of-date semantic versions for a target when newer ones exist.
	maxVersion := map[string]int{}
	for _, e := range byID {
		if e.Version > maxVersion[e.TargetID] {
			maxVersion[e.TargetID] = e.Version
		}
	}

	type group struct {
		entries []NotebookEntry
	}
	groups := map[string]*group{}
	order := make([]string, 0, len(byID))
	for _, e := range byID {
		if e.Version != maxVersion[e.TargetID] {
			continue
		}
		key := e.SourceID + "|" + e.TargetID + "|" + digestNormalizeQuestion(e.Question)
		g, ok := groups[key]
		if !ok {
			g = &group{}
			groups[key] = g
			order = append(order, key)
		}
		g.entries = append(g.entries, e)
	}

	merged := make([]NotebookEntry, 0, len(order))
	for _, key := range order {
		g := groups[key]
		sort.SliceStable(g.entries, func(i, j int) bool {
			a, b := g.entries[i], g.entries[j]
			if !a.CreatedAt.Equal(b.CreatedAt) {
				return a.CreatedAt.After(b.CreatedAt)
			}
			return a.ID > b.ID
		})
		base := g.entries[0]
		// An explicit user correction always wins over the original wording
		// and stays in the separate Correction field; it never overwrites the
		// student's original question.
		var latestCorrection string
		var correctionAt time.Time
		for _, e := range g.entries {
			if strings.TrimSpace(e.Correction) != "" &&
				(latestCorrection == "" || e.CreatedAt.After(correctionAt) ||
					(e.CreatedAt.Equal(correctionAt) && e.ID > base.ID)) {
				latestCorrection = e.Correction
				correctionAt = e.CreatedAt
			}
		}
		if latestCorrection != "" {
			base.Correction = latestCorrection
		}
		// Preserve an earlier unfinished follow-up if the newest duplicate did
		// not restate it; keep it distinct from the original question.
		if strings.TrimSpace(base.Later) == "" {
			for _, e := range g.entries {
				if strings.TrimSpace(e.Later) != "" {
					base.Later = e.Later
					base.Resolved = e.Resolved
					break
				}
			}
		}
		if strings.TrimSpace(base.Attempt) == "" {
			for _, e := range g.entries {
				if strings.TrimSpace(e.Attempt) != "" {
					base.Attempt = e.Attempt
					break
				}
			}
		}
		if strings.TrimSpace(base.Explanation) == "" {
			for _, e := range g.entries {
				if strings.TrimSpace(e.Explanation) != "" {
					base.Explanation = e.Explanation
					break
				}
			}
		}
		merged = append(merged, base)
	}

	items := make([]digestItem, 0, len(merged))
	for _, e := range merged {
		intents := detectDigestIntents(e.Question)
		ex, diff, unfin := digestFlags(e, intents)
		items = append(items, digestItem{
			entry:          e,
			questionToks:   digestTokens(e.Question),
			targetToks:     digestTokens(e.TargetTitle),
			replyToks:      digestTokens(e.Reply),
			correctionToks: digestTokens(e.Correction),
			noteToks:       digestTokens(e.Attempt + " " + e.Explanation + " " + e.Later),
			locatorToks:    digestTokens(e.Locator),
			hasExample:     ex,
			hasDifficulty:  diff,
			hasUnfinished:  unfin,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i].entry, items[j].entry
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
		return a.ID > b.ID
	})
	d.items = items
	return d
}

func digestMaxWeight(tok string, item digestItem) float64 {
	best := 0.0
	if _, ok := item.questionToks[tok]; ok {
		best = 3.0
	}
	if _, ok := item.targetToks[tok]; ok && 2.5 > best {
		best = 2.5
	}
	if _, ok := item.correctionToks[tok]; ok && 3.2 > best {
		best = 3.2
	}
	if _, ok := item.noteToks[tok]; ok && 1.2 > best {
		best = 1.2
	}
	if _, ok := item.replyToks[tok]; ok && 1.0 > best {
		best = 1.0
	}
	if _, ok := item.locatorToks[tok]; ok && 0.8 > best {
		best = 0.8
	}
	return best
}

// Recall returns relevant NotebookEntry values ordered by relevance. sourceIDs
// is the hard course scope: an empty scope or an entry from another course is
// never returned. omitSession excludes the current conversation. targetID
// boosts entries on the current knowledge point but does not block relevant
// entries from another knowledge point in the same course (e.g. KNN when the
// student is now studying K-Means). When nothing is clearly relevant, Recall
// returns nil instead of dumping unrelated history. limit <= 0 defaults to 5.
func (d *CourseDigest) Recall(sourceIDs []string, omitSession, targetID, question string, limit int) []NotebookEntry {
	if d == nil || len(d.items) == 0 {
		return nil
	}
	allowed := map[string]bool{}
	for _, id := range sourceIDs {
		if strings.TrimSpace(id) != "" {
			allowed[id] = true
		}
	}
	if len(allowed) == 0 {
		return nil
	}
	question = strings.TrimSpace(question)
	if question == "" {
		return nil
	}
	if limit <= 0 {
		limit = 5
	}
	if limit > 20 {
		limit = 20
	}

	qToks := digestTokens(question)
	intents := detectDigestIntents(question)
	if len(qToks) == 0 && !intents.example && !intents.difficulty && !intents.unfinished && !intents.correction {
		return nil
	}

	type scored struct {
		item  digestItem
		score float64
	}
	results := make([]scored, 0, len(d.items))
	for _, it := range d.items {
		e := it.entry
		if omitSession != "" && e.SessionID == omitSession {
			continue
		}
		if e.Disabled || !allowed[e.SourceID] {
			continue
		}

		topicHits := 0
		topicScore := 0.0
		for tok := range qToks {
			if w := digestMaxWeight(tok, it); w > 0 {
				topicHits++
				topicScore += w
			}
		}
		// If the question names a concrete topic, that topic must match.
		// Intent keywords alone must not pull in unrelated concepts.
		if len(qToks) > 0 && topicHits == 0 {
			continue
		}

		intentScore := 0.0
		if intents.example && it.hasExample {
			intentScore += 6
		}
		if intents.difficulty && it.hasDifficulty {
			intentScore += 5
		}
		if intents.unfinished && it.hasUnfinished {
			if e.Resolved {
				intentScore += 2
			} else {
				intentScore += 7
			}
		}
		if intents.correction && strings.TrimSpace(e.Correction) != "" {
			intentScore += 5
		}
		if topicHits == 0 && intentScore == 0 {
			continue
		}

		score := topicScore + intentScore
		if targetID != "" && e.TargetID == targetID {
			score += 2
		}
		if strings.TrimSpace(e.Correction) != "" {
			score += 0.5
		}
		results = append(results, scored{item: it, score: score})
	}
	if len(results) == 0 {
		return nil
	}

	sort.SliceStable(results, func(i, j int) bool {
		a, b := results[i], results[j]
		if a.score != b.score {
			return a.score > b.score
		}
		ac := strings.TrimSpace(a.item.entry.Correction) != ""
		bc := strings.TrimSpace(b.item.entry.Correction) != ""
		if ac != bc {
			return ac
		}
		if !a.item.entry.CreatedAt.Equal(b.item.entry.CreatedAt) {
			return a.item.entry.CreatedAt.After(b.item.entry.CreatedAt)
		}
		return a.item.entry.ID > b.item.entry.ID
	})

	if limit > len(results) {
		limit = len(results)
	}
	out := make([]NotebookEntry, limit)
	for i := 0; i < limit; i++ {
		out[i] = results[i].item.entry
	}
	return out
}
