package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	hctx "github.com/xiaomai1011/Aporis/core/context"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

// Local, deterministic, reversible context folding for study turns.
// The archive is a pure in-memory cache derived from the current session's
// messages. It never writes to the store and never calls a model.
const (
	studyArchiveBlockSize          = 4
	studyArchiveMaxSummaryBlocks   = 3
	studyArchiveMaxCrossBlocks     = 1
	studyArchiveDefaultExactLimit  = 2
	studyArchiveMaxExactLimit      = 4
	studyArchiveStrongHitThreshold = 12.0
	studyArchiveAlgorithm          = "archive-v1"
)

// studyArchive is stored by value on AppState; the zero value is ready to use.
// Blocks are partitioned from the beginning of the foldable range into fixed
// intervals. Existing intervals are reused when their content checksum matches.
type studyArchive struct {
	scope       string
	key         string
	blocks      []studyArchiveBlock
	lastReused  int
	lastAction  string
	lastArchive int
}

type studyArchiveBlock struct {
	Key      string
	Start    int
	End      int
	Checksum string
	Text     string
	Items    []studyArchiveMessage
}

type studyArchiveMessage struct {
	ID       string
	Role     string
	Content  string
	Summary  string
	Question string
	Excerpt  string
	Reply    string
	Later    string
	TargetID string
	Version  int
	Index    int
	Checksum string
}

type studyArchiveHit struct {
	Block        studyArchiveBlock
	Score        float64
	MatchedItems []int
}

type studyArchiveStatus struct {
	Active            bool
	SessionID         string
	TargetID          string
	Version           int
	TotalMessages     int
	WindowMessages    int
	ArchivedMessages  int
	CompressibleStart int
	CompressibleEnd   int
	SummaryBlocks     int
	SummaryChars      int
	ReusedBlocks      int
	LastAction        string
}

var studyArchiveNumberPattern = regexp.MustCompile(`[0-9]+(?:\.[0-9]+)?`)

// archiveHistory returns extra archived summaries and, only when the current
// question needs exact detail, a small number of original turns. Callers put
// these turns before studyHistoryForQuestion so the recent window stays intact.
func (s *AppState) archiveHistory(target memory.LearningTarget, question string) []hctx.Turn {
	if courseContextRestricted(question) {
		return nil
	}
	if _, _, otherPage := s.courseOtherPageRequest(question); otherPage {
		return nil
	}
	resolved, ok := s.archiveValidTarget(target)
	if !ok {
		return nil
	}
	blocks := s.compress(resolved, question)
	explicitCross := archiveExplicitReviewCue(question)
	if len(blocks) == 0 && !explicitCross {
		return nil
	}
	hits := s.search_context(resolved, question)
	selected := studyArchiveSelectBlocks(blocks, hits, question)
	out := make([]hctx.Turn, 0, len(selected)+studyArchiveMaxExactLimit+2)
	for _, b := range selected {
		if strings.TrimSpace(b.Text) == "" {
			continue
		}
		out = append(out, hctx.Turn{Role: llm.RoleAssistant, Content: b.Text})
	}
	if len(selected) > 0 && (studyArchiveQuestionNeedsExact(question) || studyArchiveTopHitStrong(hits)) {
		out = append(out, s.decompressHits(resolved, question, hits, selected, studyArchiveDefaultExactLimit)...)
	}
	if explicitCross {
		cross := s.archiveCrossHistory(resolved, question)
		if len(cross) > 0 {
			out = append(cross, out...)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// compress folds all completed same-target turns that fell out of the recent
// window into stable, reusable intervals. It is also the automatic trigger
// used by archiveHistory.
func (s *AppState) compress(target memory.LearningTarget, question string) []studyArchiveBlock {
	resolved, ok := s.archiveValidTarget(target)
	if !ok {
		return nil
	}
	if s.ActiveSession == nil {
		return nil
	}
	msgs := s.archiveEligibleMessages(resolved, question)
	scope := fmt.Sprintf("%s|%s|%s|%d|%s", s.ActiveSession.ID, resolved.SourceID, resolved.ID, resolved.SemanticVersion, studyArchiveAlgorithm)
	a := &s.archive
	if a.scope != scope {
		a.scope = scope
		a.blocks = nil
		a.key = ""
		a.lastReused = 0
	}
	contentKey := studyArchiveMsgsChecksum(msgs)
	if a.key == contentKey && len(a.blocks) == (len(msgs)+studyArchiveBlockSize-1)/studyArchiveBlockSize {
		return append([]studyArchiveBlock(nil), a.blocks...)
	}
	old := make(map[string]studyArchiveBlock, len(a.blocks))
	for _, b := range a.blocks {
		old[b.Key] = b
	}
	persisted := map[string]memory.StudyArchiveCacheEntry{}
	if store := s.studyArchiveStore(); store != nil {
		if rows, err := store.LoadStudyArchiveCache(s.ActiveSession.ID, resolved.ID, resolved.SemanticVersion, studyArchiveAlgorithm); err == nil {
			for _, row := range rows {
				persisted[fmt.Sprintf("%d:%d:%s", row.Start, row.End, row.Checksum)] = row
			}
		}
	}
	blocks := make([]studyArchiveBlock, 0, (len(msgs)+studyArchiveBlockSize-1)/studyArchiveBlockSize)
	toSave := make([]memory.StudyArchiveCacheEntry, 0, len(blocks))
	reused := 0
	header := studyArchiveTargetHeader(resolved)
	for start := 0; start < len(msgs); start += studyArchiveBlockSize {
		end := start + studyArchiveBlockSize
		if end > len(msgs) {
			end = len(msgs)
		}
		chunk := msgs[start:end]
		checksum := studyArchiveMsgsChecksum(chunk)
		key := fmt.Sprintf("%d:%d:%s", start, end, checksum)
		if b, exists := old[key]; exists {
			blocks = append(blocks, b)
			reused++
			continue
		}
		if row, exists := persisted[key]; exists && strings.TrimSpace(row.Summary) != "" {
			blocks = append(blocks, studyArchiveBlock{
				Key:      key,
				Start:    start,
				End:      end,
				Checksum: checksum,
				Text:     row.Summary,
				Items:    append([]studyArchiveMessage(nil), chunk...),
			})
			reused++
			continue
		}
		text := studyArchiveBuildBlockText(header, start, end, chunk)
		blocks = append(blocks, studyArchiveBlock{
			Key:      key,
			Start:    start,
			End:      end,
			Checksum: checksum,
			Text:     text,
			Items:    append([]studyArchiveMessage(nil), chunk...),
		})
		if end-start == studyArchiveBlockSize {
			toSave = append(toSave, memory.StudyArchiveCacheEntry{
				SessionID: s.ActiveSession.ID,
				TargetID:  resolved.ID,
				Version:   resolved.SemanticVersion,
				Algorithm: studyArchiveAlgorithm,
				Start:     start,
				End:       end,
				Checksum:  checksum,
				Summary:   text,
			})
		}
	}
	if store := s.studyArchiveStore(); store != nil && len(toSave) > 0 {
		_ = store.SaveStudyArchiveCache(toSave)
	}
	a.blocks = blocks
	a.key = contentKey
	a.lastReused = reused
	a.lastAction = "compress"
	a.lastArchive = len(msgs)
	return append([]studyArchiveBlock(nil), blocks...)
}

func (s *AppState) studyArchiveStore() *memory.Store {
	if s == nil || s.harness == nil {
		return nil
	}
	return s.harness.Store()
}

// decompress restores a minimal set of exact original messages matching the
// question. It never removes or mutates the archived summaries.
func (s *AppState) decompress(target memory.LearningTarget, question string, limit int) []hctx.Turn {
	resolved, ok := s.archiveValidTarget(target)
	if !ok {
		return nil
	}
	hits := s.search_context(resolved, question)
	blocks := s.compress(resolved, question)
	selected := studyArchiveSelectBlocks(blocks, hits, question)
	return s.decompressHits(resolved, question, hits, selected, limit)
}

// search_context searches compressed summaries and their original item text
// for the terms and numbers in the question.
func (s *AppState) search_context(target memory.LearningTarget, question string) []studyArchiveHit {
	resolved, ok := s.archiveValidTarget(target)
	if !ok {
		return nil
	}
	blocks := s.compress(resolved, question)
	terms := studyArchiveTerms(question)
	hits := make([]studyArchiveHit, 0, len(blocks))
	for _, b := range blocks {
		full := b.Text
		for _, item := range b.Items {
			full += "\n" + item.Content
		}
		score := studyArchiveScoreText(terms, full)
		matched := make([]int, 0, len(b.Items))
		for i, item := range b.Items {
			itemScore := studyArchiveScoreText(terms, item.Content+"\n"+item.Summary)
			if len(terms) == 0 || itemScore > 0 {
				matched = append(matched, i)
			}
		}
		if len(terms) > 0 && score <= 0 {
			continue
		}
		hits = append(hits, studyArchiveHit{Block: b, Score: score, MatchedItems: matched})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Block.Start > hits[j].Block.Start
	})
	return hits
}

// acp_status reports the current window, foldable archived range and cache state.
func (s *AppState) acp_status(target memory.LearningTarget) studyArchiveStatus {
	status := studyArchiveStatus{}
	if s == nil {
		return status
	}
	status.TotalMessages = len(s.Messages)
	resolved, ok := s.archiveValidTarget(target)
	if !ok {
		return status
	}
	status.Active = true
	status.SessionID = s.ActiveSession.ID
	status.TargetID = resolved.ID
	status.Version = resolved.SemanticVersion
	archived := s.archiveEligibleMessages(resolved, "")
	status.ArchivedMessages = len(archived)
	if len(archived) > 0 {
		status.CompressibleStart = 1
		status.CompressibleEnd = len(archived)
	}
	window := 0
	for i := range s.Messages {
		m := &s.Messages[i]
		if m.Study == nil || m.SkipHistory || m.Study.OffTopic {
			continue
		}
		got, ok := s.studyHistoryMessageTarget(m)
		if ok && got.ID == resolved.ID {
			window++
		}
	}
	if window > maxContextHistoryTurns {
		window = maxContextHistoryTurns
	}
	status.WindowMessages = window
	scope := fmt.Sprintf("%s|%s|%s|%d|%s", s.ActiveSession.ID, resolved.SourceID, resolved.ID, resolved.SemanticVersion, studyArchiveAlgorithm)
	a := &s.archive
	if a.scope == scope {
		status.SummaryBlocks = len(a.blocks)
		status.ReusedBlocks = a.lastReused
		status.LastAction = a.lastAction
		status.SummaryChars = utf8.RuneCountInString(studyArchiveBlocksText(a.blocks))
	}
	return status
}

func studyArchiveBlocksText(blocks []studyArchiveBlock) string {
	var b strings.Builder
	for _, block := range blocks {
		b.WriteString(block.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

func (s *AppState) archiveValidTarget(target memory.LearningTarget) (memory.LearningTarget, bool) {
	if s == nil || !s.studying() || s.ActiveSession == nil {
		return memory.LearningTarget{}, false
	}
	if strings.TrimSpace(target.ID) == "" {
		return memory.LearningTarget{}, false
	}
	if s.ActiveSession.SourceID != "" && target.SourceID != s.ActiveSession.SourceID {
		return memory.LearningTarget{}, false
	}
	if s.SelectedSourceID != "" && target.SourceID != s.SelectedSourceID {
		return memory.LearningTarget{}, false
	}
	for _, t := range s.Targets {
		if t.ID != target.ID {
			continue
		}
		if t.SourceID != target.SourceID || t.SemanticVersion != target.SemanticVersion {
			return memory.LearningTarget{}, false
		}
		return t, true
	}
	return memory.LearningTarget{}, false
}

func studyArchiveExcludedLabels(text string) bool {
	for _, word := range []string{"考试", "交卷", "评分", "参考解析", "我的作答", "补答", "考察题", "作答", "草稿", "打断", "偏题提示"} {
		if strings.Contains(text, word) {
			return true
		}
	}
	return false
}

func studyArchiveEligible(m *ChatMessage) bool {
	if m == nil || m.Study == nil || (m.Role != "user" && m.Role != "tutor") {
		return false
	}
	if m.SkipHistory || m.Study.OffTopic {
		return false
	}
	if studyTurnHasAssessmentLabel(m) {
		return false
	}
	labels := m.Title + " " + m.Badge + " " + m.Study.Title + " " + m.Study.Badge
	if studyArchiveExcludedLabels(labels) {
		return false
	}
	if strings.TrimSpace(m.Body) == "" && strings.TrimSpace(m.Study.Question) == "" {
		return false
	}
	return true
}

// archiveEligibleMessages returns completed turns for target that are strictly
// older than the recent window studyHistoryForQuestion keeps. Only messages
// from the current session/source and matching semantic version are eligible.
func (s *AppState) archiveEligibleMessages(target memory.LearningTarget, question string) []studyArchiveMessage {
	if s.ActiveSession == nil || target.ID == "" {
		return nil
	}
	prior, _, _, _ := studyQuestionCues(question)
	retained := map[int]bool{}
	retainedIDs := map[string]bool{}
	same := 0
	for i := len(s.Messages) - 1; i >= 0; i-- {
		m := &s.Messages[i]
		if m.Study == nil || (m.Role != "user" && m.Role != "tutor") {
			continue
		}
		if m.Badge == "已打断" && question != "" && (same > 0 || !prior && !continuesInterruptedQuestion(question)) {
			continue
		}
		resolved, ok := s.studyHistoryMessageTarget(m)
		if !ok || resolved.SourceID != target.SourceID || resolved.ID != target.ID {
			continue
		}
		if same < maxContextHistoryTurns && m.Study.Version == target.SemanticVersion {
			retained[i] = true
			if m.StudyID != "" {
				retainedIDs[m.StudyID] = true
			}
			same++
		}
	}
	out := make([]studyArchiveMessage, 0)
	for i := range s.Messages {
		if retained[i] {
			continue
		}
		m := &s.Messages[i]
		if m.StudyID != "" && retainedIDs[m.StudyID] {
			continue
		}
		if !studyArchiveEligible(m) {
			continue
		}
		resolved, ok := s.studyHistoryMessageTarget(m)
		if !ok || resolved.ID != target.ID || resolved.SourceID != target.SourceID {
			continue
		}
		if m.Study.Version != target.SemanticVersion {
			continue
		}
		item := studyArchiveMessageFrom(m, i, target.ID, target.SemanticVersion)
		if correction := s.desk.corrections[m.StudyID]; correction != "" && m.Role == "tutor" {
			annotation := "【学生事后更正，优先采纳】" + correction
			item.Content += "\n" + annotation
			item.Summary = annotation + "\n" + item.Summary
			item.Checksum = studyArchiveMsgsChecksum([]studyArchiveMessage{item})
		}
		out = append(out, item)
	}
	return out
}

func studyArchiveMessageFrom(m *ChatMessage, index int, targetID string, version int) studyArchiveMessage {
	turn := studyHistoryMessageTurn(m)
	item := studyArchiveMessage{
		ID:       m.StudyID,
		Role:     m.Role,
		Content:  turn.Content,
		TargetID: targetID,
		Version:  version,
		Index:    index,
	}
	if item.ID == "" {
		item.ID = fmt.Sprintf("%s#%d", targetID, index)
	}
	if m.Role == "user" {
		item.Question = strings.TrimSpace(m.Study.Question)
		if item.Question == "" {
			item.Question = strings.TrimSpace(m.Body)
		}
		item.Excerpt = strings.TrimSpace(m.Study.Excerpt)
		item.Later = strings.TrimSpace(m.Study.Note.Later)
	} else {
		item.Reply = strings.TrimSpace(m.Body)
		if item.Reply == "" {
			item.Reply = strings.TrimSpace(m.Study.Reply)
		}
		item.Later = strings.TrimSpace(m.Study.Note.Later)
	}
	item.Summary = studyArchiveDistill(item)
	item.Checksum = studyArchiveMsgsChecksum([]studyArchiveMessage{item})
	return item
}

func studyArchiveTargetHeader(target memory.LearningTarget) string {
	label := strings.TrimSpace(target.Title)
	if label == "" {
		label = "当前知识点"
	}
	if locator := strings.TrimSpace(target.SourceLocator); locator != "" {
		label += "·" + locator
	}
	return fmt.Sprintf("%s·版本v%d", label, target.SemanticVersion)
}

func studyArchiveDistill(item studyArchiveMessage) string {
	if item.Role == "user" {
		var b strings.Builder
		b.WriteString("学生原话：")
		if strings.TrimSpace(item.Excerpt) != "" {
			b.WriteString("引用课件：")
			b.WriteString(studyArchiveClip(studyArchiveExtract(item.Excerpt, 1, 90), 90))
			b.WriteString("；")
		}
		question := studyArchiveExtract(item.Question, 2, 180)
		if question == "" {
			question = studyArchiveClip(strings.TrimSpace(item.Question), 180)
		}
		b.WriteString(question)
		return strings.TrimSpace(b.String())
	}
	reply := strings.TrimSpace(item.Reply)
	if reply == "" {
		reply = strings.TrimSpace(item.Content)
	}
	summary := studyArchiveExtract(reply, 3, 240)
	if summary == "" {
		summary = studyArchiveClip(reply, 240)
	}
	if summary == "" {
		return ""
	}
	out := "老师讲解：" + summary
	if strings.TrimSpace(item.Later) != "" {
		out += "\n待办：" + studyArchiveClip(strings.TrimSpace(item.Later), 120)
	}
	return out
}

func studyArchiveBuildBlockText(header string, start, end int, items []studyArchiveMessage) string {
	var b strings.Builder
	fmt.Fprintf(&b, "【旧对话摘要·%s·第%d-%d条】", header, start+1, end)
	seen := map[string]bool{}
	for _, item := range items {
		line := strings.TrimSpace(item.Summary)
		if line == "" {
			continue
		}
		key := strings.ToLower(strings.Join(strings.Fields(line), " "))
		if seen[key] {
			continue
		}
		seen[key] = true
		b.WriteByte('\n')
		b.WriteString(line)
	}
	return studyArchiveClip(b.String(), 1200)
}

func studyArchiveBuildEphemeralBlocks(target memory.LearningTarget, msgs []studyArchiveMessage) []studyArchiveBlock {
	header := studyArchiveTargetHeader(target)
	blocks := make([]studyArchiveBlock, 0, (len(msgs)+studyArchiveBlockSize-1)/studyArchiveBlockSize)
	for start := 0; start < len(msgs); start += studyArchiveBlockSize {
		end := start + studyArchiveBlockSize
		if end > len(msgs) {
			end = len(msgs)
		}
		chunk := msgs[start:end]
		checksum := studyArchiveMsgsChecksum(chunk)
		blocks = append(blocks, studyArchiveBlock{
			Key:      fmt.Sprintf("%s:%d:%d:%s", target.ID, start, end, checksum),
			Start:    start,
			End:      end,
			Checksum: checksum,
			Text:     studyArchiveBuildBlockText(header, start, end, chunk),
			Items:    append([]studyArchiveMessage(nil), chunk...),
		})
	}
	return blocks
}

func studyArchiveMsgsChecksum(msgs []studyArchiveMessage) string {
	h := sha256.New()
	for _, m := range msgs {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00", m.ID, m.Role, m.Content, m.Summary)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func studyArchiveSelectBlocks(blocks []studyArchiveBlock, hits []studyArchiveHit, question string) []studyArchiveBlock {
	if len(blocks) == 0 {
		return nil
	}
	terms := studyArchiveTerms(question)
	if len(terms) == 0 {
		start := len(blocks) - 2
		if start < 0 {
			start = 0
		}
		return append([]studyArchiveBlock(nil), blocks[start:]...)
	}
	selected := make([]studyArchiveBlock, 0, studyArchiveMaxSummaryBlocks)
	seen := map[string]bool{}
	for _, h := range hits {
		if h.Score <= 0 {
			continue
		}
		if seen[h.Block.Key] {
			continue
		}
		seen[h.Block.Key] = true
		selected = append(selected, h.Block)
		if len(selected) >= studyArchiveMaxSummaryBlocks {
			break
		}
	}
	if len(selected) == 0 {
		selected = append(selected, blocks[len(blocks)-1])
	}
	sort.SliceStable(selected, func(i, j int) bool { return selected[i].Start < selected[j].Start })
	return selected
}

func studyArchiveTopHitStrong(hits []studyArchiveHit) bool {
	if len(hits) == 0 {
		return false
	}
	return hits[0].Score >= studyArchiveStrongHitThreshold
}

func (s *AppState) decompressHits(target memory.LearningTarget, question string, hits []studyArchiveHit, selected []studyArchiveBlock, limit int) []hctx.Turn {
	if !studyArchiveQuestionNeedsExact(question) && !studyArchiveTopHitStrong(hits) {
		return nil
	}
	if limit <= 0 {
		limit = studyArchiveDefaultExactLimit
	}
	if limit > studyArchiveMaxExactLimit {
		limit = studyArchiveMaxExactLimit
	}
	terms := studyArchiveTerms(question)
	exactTerms := append([]string(nil), terms...)
	for _, num := range studyArchiveNumberPattern.FindAllString(question, -1) {
		exactTerms = append(exactTerms, num)
	}
	for _, quoted := range studyArchiveQuotedTerms(question) {
		exactTerms = append(exactTerms, quoted)
	}
	type candidate struct {
		block studyArchiveBlock
		item  studyArchiveMessage
		score float64
		order int
	}
	var candidates []candidate
	consider := make([]studyArchiveBlock, 0, 3)
	seenBlocks := map[string]bool{}
	for _, h := range hits {
		if h.Score <= 0 || seenBlocks[h.Block.Key] {
			continue
		}
		seenBlocks[h.Block.Key] = true
		consider = append(consider, h.Block)
		if len(consider) >= 2 {
			break
		}
	}
	if len(consider) == 0 {
		for i := len(selected) - 1; i >= 0 && len(consider) < 2; i-- {
			consider = append(consider, selected[i])
		}
	}
	for bi, b := range consider {
		for ii, item := range b.Items {
			text := item.Content + "\n" + item.Summary
			score := studyArchiveScoreText(exactTerms, text)
			if score <= 0 {
				if !studyArchiveItemMatchesDetail(item, question) {
					continue
				}
				score = 0.5
			}
			candidates = append(candidates, candidate{block: b, item: item, score: score, order: bi*1000 + ii})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].order > candidates[j].order
	})
	chosen := make([]candidate, 0, limit)
	seen := map[string]bool{}
	for _, c := range candidates {
		key := fmt.Sprintf("%s#%d", c.item.ID, c.item.Index)
		if seen[key] {
			continue
		}
		seen[key] = true
		chosen = append(chosen, c)
		if len(chosen) >= limit {
			break
		}
	}
	sort.SliceStable(chosen, func(i, j int) bool {
		if chosen[i].block.Start != chosen[j].block.Start {
			return chosen[i].block.Start < chosen[j].block.Start
		}
		return chosen[i].item.Index < chosen[j].item.Index
	})
	out := make([]hctx.Turn, 0, len(chosen))
	prov := studyArchiveExactLabel(target)
	for _, c := range chosen {
		role := llm.RoleAssistant
		if c.item.Role == "user" {
			role = llm.RoleUser
		}
		out = append(out, hctx.Turn{Role: role, Content: prov + "\n" + c.item.Content})
	}
	if len(out) > 0 {
		s.archive.lastAction = "decompress"
	}
	return out
}

func studyArchiveExactLabel(target memory.LearningTarget) string {
	label := strings.TrimSpace(target.Title)
	if label == "" {
		label = "当前知识点"
	}
	if locator := strings.TrimSpace(target.SourceLocator); locator != "" {
		label += "·" + locator
	}
	return fmt.Sprintf("【旧原文·%s·版本v%d】", label, target.SemanticVersion)
}

func (s *AppState) archiveCrossHistory(current memory.LearningTarget, question string) []hctx.Turn {
	prior, wording, example, pending := studyQuestionCues(question)
	if !prior && !archiveExplicitReviewCue(question) {
		return nil
	}
	terms := studyArchiveTerms(question)
	type crossCandidate struct {
		target  memory.LearningTarget
		block   studyArchiveBlock
		score   float64
		recency int
	}
	var best *crossCandidate
	for _, t := range s.Targets {
		if t.ID == current.ID || t.SourceID != current.SourceID || t.SemanticVersion <= 0 {
			continue
		}
		if s.ActiveSession != nil && s.ActiveSession.SourceID != "" && t.SourceID != s.ActiveSession.SourceID {
			continue
		}
		msgs := s.archiveEligibleMessages(t, question)
		if len(msgs) == 0 {
			continue
		}
		blocks := studyArchiveBuildEphemeralBlocks(t, msgs)
		for _, b := range blocks {
			full := b.Text
			recency := 0
			for _, item := range b.Items {
				full += "\n" + item.Content
				if item.Index > recency {
					recency = item.Index
				}
			}
			score := studyArchiveScoreText(terms, full)
			if pending && strings.Contains(full, "待办：") {
				score += 5
			}
			if example && studyTextHasExample(full) {
				score += 3
			}
			if wording && strings.Contains(full, "学生原话：") {
				score += 1
			}
			if archiveExplicitReviewCue(question) && score == 0 {
				score = 0.5
			}
			if score <= 0 {
				continue
			}
			if best == nil || score > best.score || (score == best.score && recency > best.recency) {
				best = &crossCandidate{target: t, block: b, score: score, recency: recency}
			}
		}
	}
	if best == nil {
		return nil
	}
	prov := studyCrossProvenance(best.target)
	out := []hctx.Turn{{Role: llm.RoleAssistant, Content: prov + "\n" + best.block.Text}}
	if studyArchiveQuestionNeedsExact(question) {
		exactTerms := append([]string(nil), terms...)
		for _, num := range studyArchiveNumberPattern.FindAllString(question, -1) {
			exactTerms = append(exactTerms, num)
		}
		type scoredItem struct {
			item  studyArchiveMessage
			score float64
		}
		var items []scoredItem
		for _, item := range best.block.Items {
			score := studyArchiveScoreText(exactTerms, item.Content+"\n"+item.Summary)
			if score <= 0 {
				if !studyArchiveItemMatchesDetail(item, question) {
					continue
				}
				score = 0.5
			}
			items = append(items, scoredItem{item: item, score: score})
		}
		sort.SliceStable(items, func(i, j int) bool { return items[i].score > items[j].score })
		limit := studyArchiveDefaultExactLimit
		if len(items) > limit {
			items = items[:limit]
		}
		sort.SliceStable(items, func(i, j int) bool { return items[i].item.Index < items[j].item.Index })
		for _, it := range items {
			role := llm.RoleAssistant
			if it.item.Role == "user" {
				role = llm.RoleUser
			}
			out = append(out, hctx.Turn{Role: role, Content: prov + "\n" + it.item.Content})
		}
	}
	if len(out) > studyArchiveMaxCrossBlocks+studyArchiveDefaultExactLimit {
		out = out[:studyArchiveMaxCrossBlocks+studyArchiveDefaultExactLimit]
	}
	s.archive.lastAction = "cross"
	return out
}

func archiveExplicitReviewCue(question string) bool {
	if strings.TrimSpace(question) == "" {
		return false
	}
	if prior, _, _, _ := studyQuestionCues(question); prior {
		return true
	}
	q := strings.ToLower(strings.Join(strings.Fields(question), ""))
	for _, word := range []string{"回顾", "回看", "翻看", "翻回", "翻历史", "其他知识点", "别的知识点", "另一个知识点", "上一个知识点", "前面那个知识点", "之前那个知识点", "其他章节", "别的章节"} {
		if strings.Contains(q, word) {
			return true
		}
	}
	return false
}

func studyArchiveQuestionNeedsExact(question string) bool {
	q := strings.TrimSpace(question)
	if q == "" {
		return false
	}
	if studyArchiveNumberPattern.MatchString(q) || strings.ContainsAny(q, "“”\"'「」『』`") {
		return true
	}
	lower := strings.ToLower(q)
	for _, word := range []string{
		"原话", "原文", "精确", "具体", "准确", "细节", "数字", "多少", "第几",
		"页码", "出处", "来源", "代码", "公式", "叫法", "命名", "待办", "留到", "引用",
	} {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

func studyArchiveItemMatchesDetail(item studyArchiveMessage, question string) bool {
	text := item.Content + "\n" + item.Summary
	q := strings.TrimSpace(question)
	if numbers := studyArchiveNumberPattern.FindAllString(q, -1); len(numbers) > 0 {
		for _, n := range numbers {
			if strings.Contains(text, n) {
				return true
			}
		}
		return false
	}
	if quoted := studyArchiveQuotedTerms(q); len(quoted) > 0 {
		lower := strings.ToLower(text)
		for _, part := range quoted {
			if strings.Contains(lower, strings.ToLower(part)) {
				return true
			}
		}
		return false
	}
	lowerQ := strings.ToLower(q)
	containsAny := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(lowerQ, w) {
				return true
			}
		}
		return false
	}
	if containsAny("原话", "我说过", "叫法", "命名") && item.Role == "user" {
		return true
	}
	if containsAny("待办", "留到") && (strings.TrimSpace(item.Later) != "" || strings.Contains(text, "待办")) {
		return true
	}
	if containsAny("代码", "公式", "步骤") && studyArchiveContainsCode(text) {
		return true
	}
	if containsAny("出处", "来源", "页码", "引用") && studyArchiveContainsSource(text) {
		return true
	}
	return containsAny("精确", "具体", "细节", "准确", "原始", "原文", "数字", "多少", "第几")
}

func studyArchiveQuotedTerms(question string) []string {
	var out []string
	for _, pair := range [][2]string{{"“", "”"}, {"\"", "\""}, {"「", "」"}, {"『", "』"}, {"'", "'"}} {
		start := 0
		for {
			i := strings.Index(question[start:], pair[0])
			if i < 0 {
				break
			}
			i += start + len(pair[0])
			j := strings.Index(question[i:], pair[1])
			if j < 0 {
				break
			}
			part := strings.TrimSpace(question[i : i+j])
			if part != "" {
				out = append(out, part)
			}
			start = i + j + len(pair[1])
			if pair[0] == pair[1] && start >= len(question) {
				break
			}
		}
	}
	return out
}

func studyArchiveContainsCode(text string) bool {
	if strings.Contains(text, "`") {
		return true
	}
	lower := strings.ToLower(text)
	for _, marker := range []string{"def ", "func ", "return ", "print(", "for ", "while ", "if ", ":=", "==", "->", "{", "}", "()"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func studyArchiveContainsSource(text string) bool {
	lower := strings.ToLower(text)
	for _, marker := range []string{"页", "第", "章", "节", "来源", "出处", "原文", "课件", "教材", "引用", "pdf", "http"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func studyArchiveScoreText(terms []string, text string) float64 {
	if len(terms) == 0 || text == "" {
		return 0
	}
	lower := strings.ToLower(text)
	score := 0.0
	for _, term := range terms {
		count := strings.Count(lower, term)
		if count == 0 {
			continue
		}
		weight := float64(utf8.RuneCountInString(term))
		score += weight * weight * float64(count)
	}
	return score
}

func studyArchiveTerms(query string) []string {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	seen := map[string]bool{}
	var terms []string
	add := func(term string) {
		term = strings.ToLower(strings.TrimSpace(term))
		if term == "" || seen[term] || studyArchiveStopTerms[term] {
			return
		}
		seen[term] = true
		terms = append(terms, term)
	}
	for _, num := range studyArchiveNumberPattern.FindAllString(query, -1) {
		add(num)
	}
	var cjkRun, word []rune
	flushCJK := func() {
		if len(cjkRun) == 0 {
			return
		}
		if len(cjkRun) == 1 {
			add(string(cjkRun))
		} else {
			for i := 0; i+1 < len(cjkRun); i++ {
				add(string(cjkRun[i : i+2]))
			}
		}
		cjkRun = cjkRun[:0]
	}
	flushWord := func() {
		if len(word) == 0 {
			return
		}
		candidate := string(word)
		if utf8.RuneCountInString(candidate) >= 2 || strings.IndexFunc(candidate, unicode.IsDigit) >= 0 {
			add(candidate)
		}
		word = word[:0]
	}
	for _, r := range strings.ToLower(query) {
		switch {
		case unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r):
			flushWord()
			cjkRun = append(cjkRun, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushCJK()
			word = append(word, r)
		default:
			flushCJK()
			flushWord()
		}
	}
	flushCJK()
	flushWord()
	return terms
}

var studyArchiveStopTerms = map[string]bool{
	"什么": true, "怎么": true, "么样": true, "为什": true, "一下": true, "这个": true,
	"那个": true, "哪个": true, "如何": true, "可以": true, "我们": true, "你们": true,
	"刚才": true, "刚刚": true, "之前": true, "前面": true, "还是": true, "就是": true,
	"是不": true, "不是": true, "有没": true, "没有": true, "意思": true, "讲讲": true,
	"再说": true, "解释": true, "说明": true, "问题": true, "关于": true, "如果": true,
	"那么": true, "然后": true, "所以": true, "但是": true, "以及": true, "或者": true,
	"一个": true, "这些": true, "那些": true, "这里": true, "那里": true, "请再": true,
	"顺便": true, "告诉": true, "老师": true, "同学": true,
}

func studyArchiveExtract(text string, maxSegments int, maxRunes int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	segments := studyArchiveSegments(text)
	if len(segments) == 0 {
		return studyArchiveClip(text, maxRunes)
	}
	type scored struct {
		index int
		text  string
		score int
	}
	list := make([]scored, 0, len(segments))
	for i, seg := range segments {
		list = append(list, scored{index: i, text: seg, score: studyArchiveSegmentScore(seg, i)})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score > list[j].score
		}
		return list[i].index < list[j].index
	})
	if maxSegments <= 0 {
		maxSegments = 1
	}
	if len(list) > maxSegments {
		list = list[:maxSegments]
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].index < list[j].index })
	seen := map[string]bool{}
	parts := make([]string, 0, len(list))
	for _, s := range list {
		key := strings.ToLower(strings.Join(strings.Fields(s.text), " "))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		parts = append(parts, s.text)
	}
	return studyArchiveClip(strings.Join(parts, " "), maxRunes)
}

func studyArchiveSegments(text string) []string {
	var segments []string
	var current strings.Builder
	flush := func() {
		s := strings.TrimSpace(current.String())
		if s != "" {
			segments = append(segments, s)
		}
		current.Reset()
	}
	inFence := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			flush()
			inFence = !inFence
			continue
		}
		if inFence {
			flush()
			if trimmed != "" {
				segments = append(segments, strings.TrimRight(line, " \t"))
			}
			continue
		}
		for _, r := range line {
			current.WriteRune(r)
			if r == '。' || r == '！' || r == '？' || r == '；' || r == ';' {
				flush()
			}
		}
		flush()
	}
	return segments
}

func studyArchiveSegmentScore(segment string, index int) int {
	score := 1
	if index == 0 {
		score += 2
	}
	if studyArchiveNumberPattern.MatchString(segment) {
		score += 5
	}
	lower := strings.ToLower(segment)
	for _, word := range []string{"页", "第", "章", "节", "来源", "出处", "原文", "课件", "教材", "引用", "http", "pdf", "图表"} {
		if strings.Contains(lower, word) {
			score += 4
			break
		}
	}
	for _, word := range []string{"待办", "留到下次", "下次", "待确认", "未完成", "还没", "尚未", "记得", "复习", "回头"} {
		if strings.Contains(lower, word) {
			score += 5
			break
		}
	}
	if studyArchiveContainsCode(segment) || strings.Contains(segment, "=") || strings.Contains(segment, "→") {
		score += 4
	}
	for _, word := range []string{"定义", "公式", "结论", "注意", "区别", "步骤", "原因"} {
		if strings.Contains(lower, word) {
			score += 2
			break
		}
	}
	return score
}

func studyArchiveClip(text string, maxRunes int) string {
	text = strings.TrimSpace(text)
	if maxRunes <= 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	if maxRunes <= 1 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-1]) + "…"
}
