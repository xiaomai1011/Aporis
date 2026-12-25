package main

import (
	"encoding/json"
	"fmt"
	"strings"

	hctx "github.com/xiaomai1011/Aporis/core/context"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

func (s *AppState) applyMemoryChange(ev memory.Event) {
	var edit struct {
		ID     string `json:"turn_id"`
		Action string `json:"action"`
		Text   string `json:"text"`
	}
	if json.Unmarshal([]byte(ev.PayloadJSON), &edit) == nil && edit.ID != "" {
		s.updateMemory(edit.ID, edit.Action, edit.Text)
	}
}

func (s *AppState) updateMemory(id, action, value string) {
	d := &s.desk
	if d.excluded == nil {
		d.excluded = make(map[string]bool)
	}
	if d.corrections == nil {
		d.corrections = make(map[string]string)
	}
	switch action {
	case "correct":
		d.corrections[id] = strings.TrimSpace(value)
	case "disable":
		d.excluded[id] = true
	case "forget":
		d.excluded[id] = true
		delete(d.corrections, id)
	case "enable":
		delete(d.excluded, id)
	case "resolve", "reopen":
		if s.studyResolved == nil {
			s.studyResolved = make(map[string]bool)
		}
		s.studyResolved[id] = action == "resolve"
	}
	s.archive = studyArchive{}
}

// Corrections are separate annotations. Never rewrite the original utterance.
func (s *AppState) annotatedTurn(m *ChatMessage, turn hctx.Turn) hctx.Turn {
	if correction := s.desk.corrections[m.StudyID]; correction != "" && m.Role == "tutor" {
		turn.Content += "\n【学生事后更正，优先于上面的旧记录】" + correction
	}
	return turn
}

// Separate explicitly retrieved evidence from the rolling history. Recent long
// explanations must not evict the exact sentence the learner just asked for.
func (s *AppState) learningContext(target memory.LearningTarget, question string) (history, references []hctx.Turn) {
	if !s.studying() || s.PendingExamPlan != nil {
		return nil, nil
	}
	if pref := strings.TrimSpace(s.Cfg.StudyPreferences); pref != "" {
		references = append(references, hctx.Turn{Role: llm.RoleAssistant, Content: "【学生设置的教学偏好，仅供调整讲解方式】" + courseClipRunes(pref, 320)})
	}
	restricted := courseContextRestricted(question)
	_, _, otherPage := s.courseOtherPageRequest(question)
	if otherPage {
		if page := s.coursePageEvidence(question); len(page) > 0 {
			references = append(references, page...)
		}
		// An explicit page lookup is answered from that page's current original
		// text (when readable), never from unrelated notes or summaries.
		return nil, references
	}
	if !restricted {
		if course := s.courseHistory(question); len(course) > 0 {
			references = append(references, course...)
		} else {
			references = append(references, s.previousLessons(target, question)...)
		}
		if courseHasAny(question, "实验", "当时", "数据划分", "上次", "随机种子", "准确率", "之前") {
			for i := len(s.Messages) - 1; i >= 0; i-- {
				m := &s.Messages[i]
				if m.Role != "tutor" || m.Study == nil || m.Study.Experiment == "" {
					continue
				}
				if !strings.HasPrefix(strings.TrimSpace(m.Study.Experiment), "已本地") {
					continue
				}
				origin, ok := s.studyHistoryMessageTarget(m)
				if !ok || origin.SourceID != target.SourceID || origin.ID != target.ID && !archiveExplicitReviewCue(question) {
					continue
				}
				references = append(references, hctx.Turn{Role: llm.RoleAssistant, Content: "【历史实验 · " + origin.SourceLocator + "】" + m.Study.Experiment})
				break
			}
		}
		archived := s.archiveHistory(target, question)
		if studyArchiveQuestionNeedsExact(question) || archiveExplicitReviewCue(question) {
			// Exact turns follow the summaries in archiveHistory. Reserve their space first.
			for _, tr := range archived {
				if strings.Contains(tr.Content, "【旧对话摘要·") {
					history = append(history, tr)
					continue
				}
				references = append(references, tr)
			}
			if len(history) > 0 {
				references = append(references, history[0])
				history = history[1:]
			}
		} else {
			history = archived
		}
	}
	if restricted {
		if !courseStrictHistoryExcluded(question) {
			history = append(history, s.restrictedStudyHistory(target, question)...)
			history = courseFilterRestrictedHistory(history)
		}
	} else {
		history = append(history, s.studyHistoryForQuestion(target, question)...)
	}
	return history, references
}

// courseStrictHistoryExcluded distinguishes an explicit ban on conversation
// history (or a request to use only the current page's original text) from
// narrower cross-material limits. Strict requests exclude even clean prior
// turns on the current page, while keeping courseware text and preferences.
func courseStrictHistoryExcluded(question string) bool {
	q := strings.ToLower(strings.TrimSpace(question))
	if q == "" {
		return false
	}
	if courseHasAny(q,
		"只用本页原文", "只看本页原文", "只根据本页原文", "只按本页原文", "只基于本页原文",
		"仅用本页原文", "仅看本页原文", "只用当前页原文", "只看当前页原文", "只用这页原文", "只看这页原文",
	) {
		return true
	}
	negs := []string{"不要", "不", "别", "不用", "不需要", "无需", "不必", "禁止", "勿", "先别", "先不", "暂时不要", "暂时不", "不许"}
	verbs := []string{"参考", "引用", "回顾", "使用", "用", "沿用", "带入", "调出", "翻看", "回看", "联系", "结合", "对照"}
	scopes := []string{
		"历史", "旧对话", "旧内容", "旧记录", "旧聊天", "旧消息",
		"对话历史", "历史对话", "聊天记录", "历史记录",
		"之前的对话", "以前的对话", "过往对话", "之前的聊天", "以前的聊天",
	}
	for _, neg := range negs {
		for _, verb := range verbs {
			for _, scope := range scopes {
				if strings.Contains(q, neg+verb+scope) || strings.Contains(q, neg+"再"+verb+scope) {
					return true
				}
			}
		}
	}
	return false
}

// restrictedStudyHistory keeps only recent same-target turns that did not rely
// on another lesson or external history. A previous cross-lesson exchange must
// not leak into the next "only this page / no history" request just because it
// was saved under the current target.
func (s *AppState) restrictedStudyHistory(target memory.LearningTarget, question string) []hctx.Turn {
	turns := s.studyHistoryForQuestion(target, question)
	if len(turns) == 0 {
		return turns
	}
	blockedIDs := map[string]bool{}
	for i := range s.Messages {
		m := &s.Messages[i]
		if m.Study == nil || m.StudyID == "" {
			continue
		}
		if s.studyMessageReferencedOtherLesson(m, target) {
			blockedIDs[m.StudyID] = true
		}
	}
	if len(blockedIDs) == 0 {
		return turns
	}
	type blockedTurn struct{ question, body, reply string }
	blocked := make([]blockedTurn, 0, len(blockedIDs))
	for i := range s.Messages {
		m := &s.Messages[i]
		if m.Study == nil || !blockedIDs[m.StudyID] {
			continue
		}
		blocked = append(blocked, blockedTurn{
			question: strings.TrimSpace(m.Study.Question),
			body:     strings.TrimSpace(m.Body),
			reply:    strings.TrimSpace(m.Study.Reply),
		})
	}
	out := make([]hctx.Turn, 0, len(turns))
	for _, tr := range turns {
		content := strings.TrimSpace(tr.Content)
		drop := false
		for _, b := range blocked {
			if b.question != "" && strings.Contains(content, b.question) {
				drop = true
				break
			}
			if b.body != "" && (content == b.body || strings.HasPrefix(content, b.body)) {
				drop = true
				break
			}
			if b.reply != "" && (content == b.reply || strings.HasPrefix(content, b.reply)) {
				drop = true
				break
			}
		}
		if drop {
			continue
		}
		out = append(out, tr)
	}
	return out
}

func (s *AppState) studyMessageReferencedOtherLesson(m *ChatMessage, target memory.LearningTarget) bool {
	if m == nil || m.Study == nil {
		return false
	}
	q := strings.TrimSpace(m.Study.Question)
	if q == "" {
		return false
	}
	if s.questionMentionsOtherSource(q, target) {
		return true
	}
	if ref, ok := s.resolveCourseReference(q); ok && ref.ID != target.SourceID {
		return true
	}
	return courseHasAny(q,
		"这门课", "这门课程", "上节课", "跨章节", "之前学过", "前面学过", "同课程", "同课旧对话",
		"旧对话", "旧原文", "历史实验", "之前", "上次", "上回", "昨天", "上节", "以前",
		"联系起来", "对照", "对比", "回顾",
	)
}

func (s *AppState) questionMentionsOtherSource(question string, target memory.LearningTarget) bool {
	qNorm := courseNormalize(question)
	if qNorm == "" {
		return false
	}
	for _, src := range s.Sources {
		if src.ID == target.SourceID {
			continue
		}
		course := s.courseName(src)
		for _, alias := range courseSourceAliases(src, course) {
			if len([]rune(alias)) < 2 {
				continue
			}
			if strings.Contains(qNorm, alias) {
				return true
			}
		}
	}
	return false
}

// reviewItemsForQuestion mirrors reviewPrompt for request assembly while also
// honoring in-memory exclusions and page/history restrictions.
func (s *AppState) reviewItemsForQuestion(q string) string {
	if !courseHasAny(q, "复习", "回顾", "待办", "温习") || courseContextRestricted(q) || s.harness == nil || s.deskBlocked() {
		return ""
	}
	if _, _, otherPage := s.courseOtherPageRequest(q); otherPage {
		return ""
	}
	ids := s.courseScope()
	if len(ids) == 0 {
		return ""
	}
	rows, err := s.harness.Store().Notebook(ids)
	if err != nil {
		return ""
	}
	s.orderReview(rows)
	var list []string
	for _, e := range rows {
		if e.Later == "" || e.Resolved || e.Disabled || s.desk.excluded[e.ID] || s.reviewDeferred(e.ID) {
			continue
		}
		list = append(list, fmt.Sprintf("《%s》%s  %s", e.SourceTitle, e.Locator, courseClipRunes(e.Later, 110)))
		if len(list) == 3 {
			break
		}
	}
	return strings.Join(list, "\n")
}

func courseFilterRestrictedHistory(turns []hctx.Turn) []hctx.Turn {
	if len(turns) == 0 {
		return nil
	}
	out := make([]hctx.Turn, 0, len(turns))
	for _, turn := range turns {
		content := turn.Content
		if strings.Contains(content, "【同课程") || strings.Contains(content, "【同课旧对话") ||
			strings.Contains(content, "【旧原文") || strings.Contains(content, "【旧对话摘要") ||
			strings.Contains(content, "【历史实验") || strings.Contains(content, "【同资料前文") {
			continue
		}
		out = append(out, turn)
	}
	return out
}
