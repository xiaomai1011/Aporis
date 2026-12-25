package main

import (
	"encoding/json"
	"sort"
	"strings"

	hctx "github.com/xiaomai1011/Aporis/core/context"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

func (s *AppState) studying() bool {
	return s.ActiveSession != nil && s.SelectedTargetID != "" && s.ActiveActivity == nil &&
		s.ActiveLegacyKPID == "" && len(s.ActiveCheckItems) == 0 && !s.PendingRetry && s.LatestExamDebrief == nil
}

// Load and display exactly the same speaker-labelled pair on both visits.
func studyMessages(ev memory.Event, turn memory.StudyTurn) []ChatMessage {
	msgs := make([]ChatMessage, 0, 2)
	add := func(role, title, body, badge string) {
		msgs = append(msgs, newMessageAt(role, title, body, badge, ev.CreatedAt.Local()))
		m := &msgs[len(msgs)-1]
		m.Study, m.StudyID, m.SkipHistory = &turn, ev.ID, turn.OffTopic
	}
	if turn.Question != "" {
		add("user", "连续追问", turn.Question, "")
	}
	add("tutor", turn.Title, turn.Reply, turn.Badge)
	return msgs
}

func (s *AppState) recordStudy(sessionID string, turn memory.StudyTurn) {
	ev, err := s.harness.Store().AppendStudyTurn(sessionID, turn)
	if err != nil {
		s.ErrorBanner = "本轮只在当前窗口可见，学习记录未保存：" + err.Error()
	}
	s.Messages = append(s.Messages, studyMessages(ev, turn)...)
	if s.ActiveTab == tabLibrary || s.ActiveTab == tabReview {
		s.refreshDesk()
	}
}

// Never include a grade, an answer key, another lesson or a teacher example
// mislabelled as student work in a follow-up request.
func (s *AppState) studyHistory(target memory.LearningTarget) []hctx.Turn {
	return s.studyHistoryForQuestion(target, "")
}

const maxStudyCrossMessages = 4

// Keep chronological order and speaker labels. Only explicit callbacks can
// bring in another point. A generic request for a new example stays local.
func (s *AppState) studyHistoryForQuestion(target memory.LearningTarget, question string) []hctx.Turn {
	if !s.studying() {
		return nil
	}
	prior, wording, example, pending := studyQuestionCues(question)
	history := make([]hctx.Turn, 0, maxContextHistoryTurns+maxStudyCrossMessages)
	same, cross := 0, 0
	chosen := map[string]bool{}
	for i := len(s.Messages) - 1; i >= 0; i-- {
		m := &s.Messages[i]
		if m.Study == nil || (m.Role != "user" && m.Role != "tutor") {
			continue
		}
		// The old request remains visible, but it is not another task for
		// the teacher. Keep it only when the new wording needs a referent.
		if m.Badge == "已打断" && question != "" && (same > 0 || !prior && !continuesInterruptedQuestion(question)) {
			continue
		}
		resolved, ok := s.studyHistoryMessageTarget(m)
		if !ok || resolved.SourceID != target.SourceID {
			continue
		}
		if resolved.ID == target.ID {
			if same < maxContextHistoryTurns && m.Study.Version == target.SemanticVersion {
				history = append(history, s.annotatedTurn(m, studyHistoryMessageTurn(m)))
				same++
			}
			continue
		}
		if !prior || m.StudyID == "" || cross >= maxStudyCrossMessages {
			continue
		}
		if !chosen[m.StudyID] {
			if len(chosen) >= maxStudyCrossMessages/2 {
				continue
			}
			switch {
			case pending && !s.studyResolved[m.StudyID] && s.studyReminder(m) != "":
				pending = false
			case wording && m.Study.Question != "":
				wording = false
			case example && studyTextHasExample(m.Study.Reply):
				example = false
			case len(chosen) == 0:
				// Resolve a plain "刚才" to the most recent other point.
			default:
				continue
			}
			chosen[m.StudyID] = true
		}
		history = append(history, s.annotatedTurn(m, studyCrossHistoryMessageTurn(m, resolved)))
		cross++
	}
	for i, j := 0, len(history)-1; i < j; i, j = i+1, j-1 {
		history[i], history[j] = history[j], history[i]
	}
	return history
}

func continuesInterruptedQuestion(question string) bool {
	q := strings.TrimSpace(question)
	for _, cue := range []string{"简单一点", "简单点", "说慢", "详细点", "再讲", "接着", "继续", "改成", "换个", "换一个", "换种", "举例", "举个", "一个例子", "这一步", "这里", "这个", "那一步", "用一句", "简短"} {
		if strings.Contains(q, cue) {
			return true
		}
	}
	return false
}

func studyHistoryMessageTurn(m *ChatMessage) hctx.Turn {
	turn := hctx.Turn{Role: llm.RoleAssistant, Content: m.Body}
	if m.Role == "user" {
		turn.Role = llm.RoleUser
		body := m.Body
		if strings.TrimSpace(body) == "" && m.Study != nil {
			body = m.Study.Question
		}
		if m.Study != nil && m.Study.Excerpt != "" {
			turn.Content = "引用课件：" + m.Study.Excerpt + "\n学生原话：" + body
		} else {
			turn.Content = body
		}
		return turn
	}
	if strings.TrimSpace(turn.Content) == "" && m.Study != nil {
		turn.Content = m.Study.Reply
	}
	return turn
}

func studyCrossProvenance(target memory.LearningTarget) string {
	parts := []string{"同资料前文", "其他知识点"}
	if title := strings.TrimSpace(target.Title); title != "" {
		parts = append(parts, title)
	}
	if locator := strings.TrimSpace(target.SourceLocator); locator != "" {
		parts = append(parts, locator)
	}
	return "【" + strings.Join(parts, "·") + "】"
}

func studyCrossHistoryMessageTurn(m *ChatMessage, target memory.LearningTarget) hctx.Turn {
	prov := studyCrossProvenance(target)
	if m.Role == "user" {
		question := strings.TrimSpace(m.Study.Question)
		if question == "" {
			question = strings.TrimSpace(m.Body)
		}
		content := prov + "学生原话：" + question
		if excerpt := strings.TrimSpace(m.Study.Excerpt); excerpt != "" {
			content = prov + "引用课件：" + excerpt + "\n学生原话：" + question
		}
		if later := strings.TrimSpace(m.Study.Note.Later); later != "" && !strings.Contains(question, later) {
			content += "\n留到下次：" + later
		}
		return hctx.Turn{Role: llm.RoleUser, Content: content}
	}
	body := strings.TrimSpace(m.Body)
	if body == "" {
		body = strings.TrimSpace(m.Study.Reply)
	}
	return hctx.Turn{Role: llm.RoleAssistant, Content: prov + "老师讲解：" + body}
}

func (s *AppState) studyHistoryMessageTarget(m *ChatMessage) (memory.LearningTarget, bool) {
	if m == nil || m.Study == nil || m.SkipHistory || m.Study.OffTopic || s.desk.excluded[m.StudyID] {
		return memory.LearningTarget{}, false
	}
	if studyTurnHasAssessmentLabel(m) {
		return memory.LearningTarget{}, false
	}
	target, ok := s.studyTarget(m)
	return target, ok && target.MergedIntoID == "" && target.Status != memory.TargetMerged && target.Status != memory.TargetArchived
}

func studyTurnHasAssessmentLabel(m *ChatMessage) bool {
	labels := strings.Join([]string{
		m.Title, m.Badge, m.Study.Title, m.Study.Badge,
	}, " ")
	for _, word := range []string{"考试", "交卷", "评分", "参考解析", "我的作答", "补答", "考察题", "作答"} {
		if strings.Contains(labels, word) {
			return true
		}
	}
	return false
}

func studyQuestionCues(question string) (prior, wording, example, pending bool) {
	q := strings.ToLower(strings.Join(strings.Fields(question), ""))
	has := func(words ...string) bool {
		for _, word := range words {
			if strings.Contains(q, word) {
				return true
			}
		}
		return false
	}
	wording = has("沿用", "叫法", "称呼", "原话", "说法", "措辞", "命名", "刚才叫", "我说过", "我的叫")
	example = has("例子", "举例", "比喻", "类比", "对照", "投影", "比方", "假设", "情景", "情境", "那个图", "刚才那图")
	pending = has("待办", "留下的问题", "上次留下", "还没讲", "没讲完", "还欠", "欠着")
	prior = wording || pending || has(
		"刚才", "刚刚", "上次", "之前", "前面", "先前", "上面说", "上面讲", "你刚才",
		"你说过", "提到过", "接着刚才", "照刚才", "按刚才", "跟刚才", "和刚才", "与刚才",
		"还记得", "前面提到", "上一个", "刚才那个", "前面那个", "那个例子", "这个例子",
		"那个说法", "这个说法",
	)
	return prior, wording, example, pending
}

func studyTextHasExample(text string) bool {
	for _, word := range []string{"例子", "例：", "例如", "举例", "比如", "假设", "比喻", "类比", "比方", "就像", "好比", "情境", "情景", "投影", "想象"} {
		if strings.Contains(text, word) {
			return true
		}
	}
	return false
}

func (s *AppState) studyTarget(m *ChatMessage) (memory.LearningTarget, bool) {
	if m == nil || m.Study == nil {
		return memory.LearningTarget{}, false
	}
	turn := m.Study
	for _, target := range s.Targets {
		if target.ID != turn.TargetID {
			continue
		}
		if turn.Version != target.SemanticVersion {
			return memory.LearningTarget{}, false
		}
		if s.SelectedSourceID != "" && target.SourceID != s.SelectedSourceID {
			return memory.LearningTarget{}, false
		}
		if s.ActiveSession != nil && s.ActiveSession.SourceID != "" && target.SourceID != s.ActiveSession.SourceID {
			return memory.LearningTarget{}, false
		}
		return target, true
	}
	return memory.LearningTarget{}, false
}

func (s *AppState) resumeStudy() {
	s.rebuildCourseMemory()
	if !s.studying() {
		return
	}
	s.FreeAskQuestion, s.FreeAskExcerpt = "", ""
	wbComposerMode = "auto"
	// Reopen at the pending question first, even when the latest message is
	// another knowledge point in the same session.
	if m := s.pendingStudy(); m != nil {
		if target, ok := s.studyTarget(m); ok {
			s.SelectTarget(target.ID)
			return
		}
	}
	for i := len(s.Messages) - 1; i >= 0; i-- {
		m := &s.Messages[i]
		if target, ok := s.studyTarget(m); ok {
			s.SelectTarget(target.ID)
			return
		}
	}
	if target, ok := s.wbSelectedTarget(); ok && target.KPID != "" {
		s.SelectTarget(target.ID)
	}
}

// studyVisible shows every valid knowledge point of the current study session
// while keeping semantic-version isolation and other sessions separate.
func (s *AppState) studyVisible(m *ChatMessage) bool {
	if m.Study == nil {
		if s.ActiveActivity != nil && (m.Badge == "课程导览" || s.wbHasActiveQuestionCard() && m.Role == "tutor" && m.Body == s.ActiveSnapshot.Question) {
			return false
		}
		return true
	}
	if !s.studying() {
		return false
	}
	_, ok := s.studyTarget(m)
	return ok
}

const studyReviewEvent = "study_review"

type studyReview struct {
	TurnID string `json:"turn_id"`
	Done   bool   `json:"done"`
}

func (s *AppState) applyStudyReview(ev memory.Event) {
	var mark studyReview
	if json.Unmarshal([]byte(ev.PayloadJSON), &mark) != nil || mark.TurnID == "" {
		return
	}
	if s.studyResolved == nil {
		s.studyResolved = map[string]bool{}
	}
	s.studyResolved[mark.TurnID] = mark.Done
}

func (s *AppState) toggleStudyReview(id string) {
	if !s.studying() || id == "" {
		return
	}
	var selected *ChatMessage
	for i := range s.Messages {
		m := &s.Messages[i]
		if m.StudyID == id && m.Study != nil && s.studyVisible(m) && m.Role == "tutor" {
			selected = m
			break
		}
	}
	if selected == nil {
		return
	}
	b, _ := json.Marshal(studyReview{TurnID: id, Done: s.studyReminder(selected) != "" && !s.studyResolved[id]})
	ev, err := s.harness.Store().AppendEvent(memory.Event{SessionID: s.ActiveSession.ID, EventType: studyReviewEvent, PayloadJSON: string(b)})
	if err != nil {
		s.ErrorBanner = "无法保存复习标记：" + err.Error()
		return
	}
	s.applyStudyReview(ev)
	s.clearDeferral(id)
}

func (s *AppState) studyReminder(m *ChatMessage) string {
	if later := m.Study.Note.Later; later != "" {
		// A question mark may have split a short reminder off its question.
		// Recover the student's original wording even for previously saved notes.
		when := strings.TrimRight(strings.TrimSpace(later), "。！!")
		switch when {
		case "留到下次", "下次再讲", "下次再学", "下次再说", "明天再讲":
			raw := strings.TrimRight(strings.TrimSpace(m.Study.Question), "。！!")
			if before, ok := strings.CutSuffix(raw, when); ok && strings.TrimSpace(before) != "" {
				return strings.TrimRight(before, "，, \n")
			}
		}
		return later
	}
	if _, marked := s.studyResolved[m.StudyID]; marked {
		return m.Study.Question
	}
	return ""
}

func (s *AppState) pendingStudy() *ChatMessage {
	if !s.studying() {
		return nil
	}
	for i := len(s.Messages) - 1; i >= 0; i-- {
		m := &s.Messages[i]
		if m.Role != "tutor" || m.Study == nil || m.StudyID == "" || m.SkipHistory || s.desk.excluded[m.StudyID] {
			continue
		}
		if _, ok := s.studyTarget(m); !ok {
			continue
		}
		if s.studyResolved[m.StudyID] || s.reviewDeferred(m.StudyID) || s.studyReminder(m) == "" {
			continue
		}
		return m
	}
	return nil
}

func returnToQuestionIntent(question string) bool {
	compact := strings.NewReplacer(" ", "", "\t", "", "\n", "", "\r", "", "，", "", "。", "", "！", "", "？", "", "?", "", "!", "", ",", "").Replace(strings.TrimSpace(question))
	// A filled (possibly edited) reminder is an actual question. Routing it
	// back to the reminder would replace the student's edits on every Enter.
	if compact == "" || strings.Contains(compact, "上次留下的问题是") {
		return false
	}
	for _, neg := range []string{"不要回到", "别回到", "不用回到", "不想回到", "不要返回", "别返回", "不用返回", "不想返回", "不要继续刚才", "别继续刚才", "不要接着刚才"} {
		if strings.Contains(compact, neg) {
			return false
		}
	}
	for _, query := range []string{"为什么", "为何", "怎么", "怎样", "是否"} {
		if strings.Contains(compact, query) {
			return false
		}
	}
	hasAction := strings.Contains(compact, "回到") || strings.Contains(compact, "返回") ||
		strings.Contains(compact, "继续") || strings.Contains(compact, "接着")
	hasPast := strings.Contains(compact, "刚才") || strings.Contains(compact, "上次") ||
		strings.Contains(compact, "之前") || strings.Contains(compact, "留到下次") || strings.Contains(compact, "待办")
	hasObject := strings.Contains(compact, "问题") || strings.Contains(compact, "待办")
	return hasAction && hasPast && hasObject
}

// returnToQuestion handles an explicit request to go back to the pending
// question. It only moves the lesson and fills an editable draft; it never
// sends a message, changes mastery or touches an active activity draft.
func (s *AppState) returnToQuestion(question string) bool {
	if !returnToQuestionIntent(question) || !s.studying() || s.Busy {
		return false
	}
	m := s.pendingStudy()
	if m == nil {
		return false
	}
	target, ok := s.studyTarget(m)
	if !ok {
		return false
	}
	reminder := strings.TrimSpace(s.studyReminder(m))
	if reminder == "" {
		return false
	}
	if s.SelectedTargetID != target.ID {
		s.SelectTarget(target.ID)
	}
	if s.SelectedTargetID != target.ID {
		return false
	}
	s.continueQuestion(reminder, returnToQuestionExtra(question))
	return true
}

// returnToQuestionExtra keeps any new condition attached to a return request
// (for example "这次请用 Python 演示") in the editable draft.
func returnToQuestionExtra(question string) string {
	q := strings.TrimSpace(question)
	if q == "" {
		return ""
	}
	replacer := strings.NewReplacer(
		"继续上次留下的问题", " ",
		"继续上次的问题", " ",
		"继续刚才留下的问题", " ",
		"继续刚才的问题", " ",
		"回到上次留下的问题", " ",
		"回到上次的问题", " ",
		"回到刚才留下的问题", " ",
		"回到刚才的问题", " ",
		"返回上次留下的问题", " ",
		"返回上次的问题", " ",
		"返回刚才留下的问题", " ",
		"返回刚才的问题", " ",
		"接着上次留下的问题", " ",
		"接着上次的问题", " ",
		"接着刚才留下的问题", " ",
		"接着刚才的问题", " ",
		"继续上次", " ", "继续刚才", " ",
		"回到上次", " ", "回到刚才", " ",
		"返回上次", " ", "返回刚才", " ",
		"接着上次", " ", "接着刚才", " ",
		"上次留下的问题", " ", "上次的问题", " ",
		"刚才留下的问题", " ", "刚才的问题", " ",
		"那个问题", " ", "这个问题", " ",
		"继续学", " ", "接着学", " ",
		"继续", " ", "回到", " ", "返回", " ", "接着", " ", "问题", " ",
	)
	cleaned := replacer.Replace(q)
	clauses := strings.FieldsFunc(cleaned, func(r rune) bool {
		switch r {
		case '，', ',', '。', '.', '；', ';', '！', '!', '？', '?', '\n', '\r', '\t':
			return true
		}
		return false
	})
	kept := make([]string, 0, len(clauses))
	for _, clause := range clauses {
		clause = strings.TrimSpace(clause)
		if clause == "" {
			continue
		}
		compact := strings.NewReplacer(" ", "", "　", "", "，", "", "。", "", "！", "", "!", "", "？", "", "?", "").Replace(clause)
		switch compact {
		case "", "吧", "呢", "一下", "这次", "先", "请", "再", "老师", "帮我", "给我":
			continue
		}
		kept = append(kept, clause)
	}
	return strings.Join(kept, "，")
}

// resumeReminder backs the "接着学" action: switch to the reminder's target
// and reuse continueQuestion to leave an editable draft without sending it.
func (s *AppState) resumeReminder(m *ChatMessage) {
	if m == nil || m.Study == nil || !s.studying() || s.Busy {
		return
	}
	reminder := strings.TrimSpace(s.studyReminder(m))
	if reminder == "" {
		return
	}
	target, ok := s.studyTarget(m)
	if !ok {
		return
	}
	if s.SelectedTargetID != target.ID {
		s.SelectTarget(target.ID)
	}
	if s.SelectedTargetID != target.ID {
		return
	}
	s.continueQuestion(reminder, "")
}

// Keep the raw page outline and source questions available, but put named
// knowledge points in reading order first. Page numbers sort numerically.
func (s *AppState) orderPDFTargets() {
	pages := map[string]int{}
	for _, c := range s.Chunks {
		if c.PageNo > 0 {
			pages[c.ID] = c.PageNo
		}
	}
	if len(pages) == 0 {
		return
	}
	sort.SliceStable(s.Targets, func(i, j int) bool {
		a, b := s.Targets[i], s.Targets[j]
		if (a.KPID == "") != (b.KPID == "") {
			return a.KPID != ""
		}
		return pages[a.ChunkID] < pages[b.ChunkID]
	})
}

func pdfNormalizeFrontTitle(title string) string {
	s := strings.TrimSpace(title)
	s = strings.NewReplacer(" ", "", "\t", "", "\r", "", "\n", "", "　", "", "#", "", ":", "", "：", "", "-", "", "—", "", "·", "", ".", "").Replace(s)
	return strings.ToLower(s)
}

func pdfFrontMatterTOCTitle(title string) bool {
	switch pdfNormalizeFrontTitle(title) {
	case "目录", "课程目录", "内容目录", "章节目录", "contents", "tableofcontents":
		return true
	}
	return false
}

func pdfFrontMatterCoverTitle(title string) bool {
	switch pdfNormalizeFrontTitle(title) {
	case "封面", "cover", "coverpage", "titlepage":
		return true
	}
	return false
}

func pdfChunkFirstLine(content string) string {
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#"))
		if line != "" {
			return line
		}
	}
	return ""
}

// pdfFrontMatterChunkIDs identifies cover and table-of-contents pages in a PDF
// deck so they stay out of default learning targets and mastery denominators
// while remaining accessible under "全部页与原题".
func (s *AppState) pdfFrontMatterChunkIDs(sourceID string) map[string]bool {
	if s == nil || sourceID == "" {
		return nil
	}
	src, ok := findSource(s.Sources, sourceID)
	if !ok || src.SourceType != "pdf" {
		return nil
	}
	chunkPage := make(map[string]int, len(s.Chunks))
	maxPage := 0
	frontPages := map[int]bool{}
	frontChunks := map[string]bool{}
	tocPage := 0

	markTOC := func(chunkID string, page int) {
		if chunkID != "" {
			frontChunks[chunkID] = true
		}
		if page > 0 {
			frontPages[page] = true
			if tocPage == 0 || page < tocPage {
				tocPage = page
			}
		}
	}

	for _, ch := range s.Chunks {
		if ch.SourceID != "" && ch.SourceID != sourceID {
			continue
		}
		if ch.PageNo > 0 {
			chunkPage[ch.ID] = ch.PageNo
			if ch.PageNo > maxPage {
				maxPage = ch.PageNo
			}
		}
		firstLine := pdfChunkFirstLine(ch.Content)
		if pdfFrontMatterTOCTitle(ch.Heading) || pdfFrontMatterTOCTitle(firstLine) {
			markTOC(ch.ID, ch.PageNo)
		} else if pdfFrontMatterCoverTitle(ch.Heading) || pdfFrontMatterCoverTitle(firstLine) {
			frontChunks[ch.ID] = true
			if ch.PageNo > 0 {
				frontPages[ch.PageNo] = true
			}
		}
	}
	for _, kp := range s.KnowledgePoints {
		if kp.SourceID != "" && kp.SourceID != sourceID {
			continue
		}
		page := chunkPage[kp.ChunkID]
		if page == 0 {
			page = guidePageFromLocator(kp.SourceLocator)
		}
		if pdfFrontMatterTOCTitle(kp.Title) {
			markTOC(kp.ChunkID, page)
		} else if pdfFrontMatterCoverTitle(kp.Title) {
			if kp.ChunkID != "" {
				frontChunks[kp.ChunkID] = true
			}
			if page > 0 {
				frontPages[page] = true
			}
		}
	}
	for _, target := range s.Targets {
		if target.SourceID != sourceID {
			continue
		}
		page := chunkPage[target.ChunkID]
		if page == 0 {
			page = guidePageFromLocator(target.SourceLocator)
		}
		if pdfFrontMatterTOCTitle(target.Title) {
			markTOC(target.ChunkID, page)
		} else if pdfFrontMatterCoverTitle(target.Title) {
			if target.ChunkID != "" {
				frontChunks[target.ChunkID] = true
			}
			if page > 0 {
				frontPages[page] = true
			}
		}
	}
	// When a deck opens with a cover page immediately preceding an explicit
	// table-of-contents page (pages 2-3) and has real content pages after it,
	// page 1 is the cover page and should not pollute default targets/progress.
	if tocPage >= 2 && tocPage <= 3 && maxPage > tocPage {
		for p := 1; p < tocPage; p++ {
			frontPages[p] = true
		}
	}
	if len(frontPages) == 0 && len(frontChunks) == 0 {
		return nil
	}
	for id, page := range chunkPage {
		if frontPages[page] {
			frontChunks[id] = true
		}
	}
	return frontChunks
}

func (s *AppState) isPDFFrontMatterTarget(src memory.Source, target memory.LearningTarget, frontChunks map[string]bool) bool {
	if src.SourceType != "pdf" {
		return false
	}
	if target.ChunkID != "" && frontChunks[target.ChunkID] {
		return true
	}
	return pdfFrontMatterTOCTitle(target.Title) || pdfFrontMatterCoverTitle(target.Title)
}

func (s *AppState) isPDFFrontMatterKP(src memory.Source, kp memory.KnowledgePoint, frontChunks map[string]bool) bool {
	if src.SourceType != "pdf" {
		return false
	}
	if kp.ChunkID != "" && frontChunks[kp.ChunkID] {
		return true
	}
	return pdfFrontMatterTOCTitle(kp.Title) || pdfFrontMatterCoverTitle(kp.Title)
}

func (s *AppState) choosePointTarget(kp memory.KnowledgePoint) {
	if s.ActiveActivity != nil || s.ActiveLegacyKPID != "" {
		return
	}
	for _, target := range s.Targets {
		if target.KPID == kp.ID {
			if target.ID != s.SelectedTargetID {
				s.SelectTarget(target.ID)
			}
			return
		}
	}
	for _, target := range s.Targets {
		if target.ChunkID != "" && target.ChunkID == kp.ChunkID && target.KPID == "" && target.OriginalQuestion == nil {
			s.SelectTarget(target.ID)
			return
		}
	}
	if target, ok := s.wbSelectedTarget(); ok && strings.TrimSpace(target.KPID) != "" {
		s.SelectedTargetID = ""
	}
}
