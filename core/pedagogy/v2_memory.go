package pedagogy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

const (
	v2KeepRecentMessages = 14
	v2CompactMinBatch    = 6
	v2HistoryCharBudget  = 24000
)

// V2CompactResult 是一次后台前情备忘压缩的结果。
type V2CompactResult struct {
	Compacted       bool
	Summary         string
	SummarizedUntil int
	CollapsedCount  int
}

// CompactV2Session 在后台把较早对话折叠为滚动前情备忘，不改写原始消息。
func (t *Tutor) CompactV2Session(ctx context.Context, sessionID string) (V2CompactResult, error) {
	if t == nil || t.cfg.Provider == nil || t.cfg.Store == nil {
		return V2CompactResult{}, errors.New("教学编排器未就绪")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return V2CompactResult{}, errors.New("缺少会话 ID")
	}

	t.compactMu.Lock()
	defer t.compactMu.Unlock()

	session, err := t.cfg.Store.GetStudySession(sessionID)
	if err != nil {
		return V2CompactResult{}, err
	}
	allMsgs, err := t.cfg.Store.ListSessionMessages(session.ID)
	if err != nil {
		return V2CompactResult{}, err
	}
	uncompacted := make([]memory.SessionMessage, 0, len(allMsgs))
	for _, msg := range allMsgs {
		if msg.Seq > session.SummarizedUntilSeq {
			uncompacted = append(uncompacted, msg)
		}
	}
	if len(uncompacted) < v2KeepRecentMessages+v2CompactMinBatch {
		return V2CompactResult{Compacted: false}, nil
	}
	batch := uncompacted[:len(uncompacted)-v2KeepRecentMessages]
	untilSeq := batch[len(batch)-1].Seq

	prompt := v2BuildCompactMessages(session.RollingSummary, batch)
	temperature := 0.1
	resp, err := t.cfg.Provider.Chat(ctx, llm.Request{
		Messages:    prompt,
		Temperature: &temperature,
		MaxTokens:   900,
	})
	if err != nil {
		return V2CompactResult{}, err
	}
	summary := strings.TrimSpace(v2SanitizeCopy(resp.Content))
	summary = strings.TrimSpace(v2TruncateRunes(summary, 900))
	if summary == "" {
		return V2CompactResult{Compacted: false}, nil
	}
	if err := t.cfg.Store.UpdateStudySessionSummary(session.ID, summary, untilSeq); err != nil {
		return V2CompactResult{}, err
	}
	return V2CompactResult{
		Compacted:       true,
		Summary:         summary,
		SummarizedUntil: untilSeq,
		CollapsedCount:  len(batch),
	}, nil
}

func v2BuildCompactMessages(existingSummary string, batch []memory.SessionMessage) []llm.Message {
	system := "你是 Aporis 学习会话的前情备忘整理助手。请把已有前情备忘与新增较早对话片段合并成一份 300–600 字的大白话中文学习备忘。\n" +
		"只输出纯简洁分点文本，不要输出 JSON，不要编造对话中没说过的话。\n" +
		"必须重点保住：\n" +
		"1. 学生的背景、基础与当前目标；\n" +
		"2. 已经讲懂的要点，以及学生自己说过的原话比喻；\n" +
		"3. 还没消化的卡点、易混点或约定稍后展开的话题；\n" +
		"4. 已确定的术语/符号约定。"

	var b strings.Builder
	b.WriteString("已有前情备忘（可为空）：\n<<<\n")
	if s := strings.TrimSpace(existingSummary); s != "" {
		b.WriteString(s)
	}
	b.WriteString("\n>>>\n\n新增较早对话片段：\n<<<\n")
	b.WriteString(v2RenderCompactBatch(batch))
	b.WriteString("\n>>>\n\n请合并输出一份 300–600 字的大白话中文学习备忘。")
	return []llm.Message{
		llm.SystemMessage(system),
		llm.UserMessage(strings.TrimSpace(b.String())),
	}
}

func v2RenderCompactBatch(batch []memory.SessionMessage) string {
	var b strings.Builder
	for _, msg := range batch {
		role := "系统"
		switch msg.Role {
		case "user":
			role = "学生"
		case "assistant":
			role = "老师"
		case "quiz":
			role = "检验"
		}
		content := strings.TrimSpace(msg.Content)
		if content != "" {
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			fmt.Fprintf(&b, "%s：%s", role, content)
		}
		if msg.Role != "user" {
			continue
		}
		for _, att := range msg.Attachments {
			switch strings.ToLower(strings.TrimSpace(att.Kind)) {
			case "quote":
				text := strings.TrimSpace(att.Text)
				if text == "" {
					continue
				}
				if b.Len() > 0 {
					b.WriteString("\n")
				}
				if att.Page > 0 {
					fmt.Fprintf(&b, "[引用第 %d 页] %s", att.Page, v2TruncateRunes(text, 150))
				} else {
					fmt.Fprintf(&b, "[引用] %s", v2TruncateRunes(text, 150))
				}
			case "image_crop":
				label := strings.TrimSpace(att.Label)
				if label == "" {
					label = "框选截图"
				}
				if b.Len() > 0 {
					b.WriteString("\n")
				}
				fmt.Fprintf(&b, "[曾附框选截图：%s]", label)
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// v2RenderHandoutBrief 渲染当前动态讲义标题、路线进度与状态，控制在 600 字内。
func v2RenderHandoutBrief(handoutJSON string) string {
	raw := strings.TrimSpace(handoutJSON)
	if raw == "" || raw == "{}" || raw == "null" {
		return ""
	}
	var handout memory.DynamicHandout
	if err := json.Unmarshal([]byte(raw), &handout); err != nil {
		return ""
	}
	title := strings.TrimSpace(handout.Title)
	steps := handout.Steps
	if title == "" && len(steps) == 0 {
		return ""
	}
	var b strings.Builder
	if title != "" {
		fmt.Fprintf(&b, "动态讲义：%s", title)
	}
	if len(steps) > 5 {
		steps = steps[:5]
	}
	if len(steps) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("路线进度：")
		for i, step := range steps {
			stepTitle := strings.TrimSpace(step.Title)
			if stepTitle == "" {
				stepTitle = fmt.Sprintf("第 %d 步", i+1)
			}
			fmt.Fprintf(&b, "\n%d. %s（%s）", i+1, stepTitle, v2HandoutStatusLabel(step.Status))
			if summary := strings.TrimSpace(step.Summary); summary != "" {
				b.WriteString(" - " + v2TruncateRunes(summary, 60))
			}
		}
	}
	return strings.TrimSpace(v2TruncateRunes(b.String(), 600))
}

func v2HandoutStatusLabel(raw string) string {
	status := strings.ToLower(strings.TrimSpace(raw))
	switch status {
	case "done", "completed", "complete", "finished", "已完成":
		return "已完成"
	case "current", "active", "doing", "in_progress", "inprogress", "in-progress", "in progress", "进行中":
		return "进行中"
	case "pending", "todo", "waiting", "待学", "":
		return "待学"
	}
	if strings.Contains(status, "完成") {
		return "已完成"
	}
	if strings.Contains(status, "进行") || strings.Contains(status, "当前") {
		return "进行中"
	}
	return "待学"
}

// v2MergeLearnerProfileText 去重合并新增个人事实，总长度控制在 450 字内。
func v2MergeLearnerProfileText(existing, note string) string {
	existing = strings.TrimSpace(existing)
	note = strings.TrimSpace(note)
	if note == "" {
		return existing
	}
	entries := v2SplitProfileEntries(existing)
	candidates := v2SplitProfileEntries(note)
	var added []string
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if v2ProfileEntryDuplicate(entries, candidate) || v2ProfileEntryDuplicate(added, candidate) {
			continue
		}
		added = append(added, candidate)
	}
	if len(added) == 0 {
		return existing
	}
	all := append(append([]string{}, entries...), added...)
	joined := strings.Join(all, "\n")
	for utf8.RuneCountInString(joined) > 450 && len(all) > 1 {
		all = all[1:]
		joined = strings.Join(all, "\n")
	}
	if utf8.RuneCountInString(joined) > 450 {
		joined = v2TruncateRunes(joined, 450)
	}
	return strings.TrimSpace(joined)
}

func v2SplitProfileEntries(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	raw := strings.FieldsFunc(text, func(r rune) bool {
		return r == '\n' || r == '；' || r == ';'
	})
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func v2ProfileEntryDuplicate(existing []string, candidate string) bool {
	cand := strings.ToLower(strings.TrimSpace(candidate))
	if cand == "" {
		return true
	}
	candLen := utf8.RuneCountInString(cand)
	for _, entry := range existing {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if entry == "" {
			continue
		}
		if entry == cand {
			return true
		}
		entryLen := utf8.RuneCountInString(entry)
		if entryLen >= 2 && strings.Contains(entry, cand) {
			return true
		}
		if candLen >= 2 && strings.Contains(cand, entry) {
			return true
		}
	}
	return false
}

// v2ShouldSkipDistill 纯字符判断极短确认/语气词轮次，零正则。
func v2ShouldSkipDistill(userText, replyText string) bool {
	normalized := v2StripConfirmText(userText)
	if normalized == "" {
		return false
	}
	replyRunes := utf8.RuneCountInString(strings.TrimSpace(replyText))
	userRunes := utf8.RuneCountInString(normalized)
	if v2IsConfirmWord(normalized) && replyRunes <= 120 {
		return true
	}
	if userRunes <= 2 && v2IsPureAckWord(normalized) {
		return true
	}
	return false
}

func v2StripConfirmText(text string) string {
	var b strings.Builder
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

func v2IsConfirmWord(word string) bool {
	switch word {
	case "懂了", "明白了", "好的", "好的谢谢", "继续", "嗯", "嗯嗯", "谢谢", "收到",
		"下一题", "可以", "行", "ok", "gotit", "thanks", "continue",
		"明白", "知道了", "好", "好滴", "好的继续", "好的收到", "懂了谢谢", "明白了谢谢",
		"谢谢老师", "谢谢您", "好的老师", "好谢谢", "嗯谢谢":
		return true
	}
	return false
}

func v2IsPureAckWord(word string) bool {
	switch word {
	case "嗯", "哦", "好", "喔", "噢", "额", "呃", "行", "对", "是", "嗯嗯", "哦哦", "收到", "明白":
		return true
	}
	return false
}
