package main

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

func (s *AppState) wbStudyBar(c *ui.Context, t *ui.Theme) {
	if s.practiceOpen {
		s.wbBarFrame(c, t, t.Accent, func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				target, _ := s.wbSelectedTarget()
				ui.Text(c, target.Title).Grow(1).SingleLine().FontSize(12)
				if ui.PrimaryButton(c, "开始单题").Disabled(s.Busy).Clicked() {
					s.beginPractice("", false)
				}
				if ui.Button(c, "组卷").Disabled(s.Busy).Clicked() {
					s.practiceOpen = false
					qrShowExamPlanner = true
					s.switchTab(TabQuickRef)
				}
				if s.textButton(c, t, "取消", "继续当前对话", false).Clicked() {
					s.practiceOpen = false
				}
			})
		})
		return
	}
	if m := s.pendingStudy(); m != nil {
		s.wbBarFrame(c, t, t.Accent, func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "上次留下的问题").FontSize(11).TextColor(t.Accent).SingleLine()
				ui.Text(c, s.studyReminder(m)).FontSize(12).Grow(1).MaxLines(2)
				if ui.Button(c, "接着学").Disabled(s.Busy || s.FreeAskQuestion != "").Clicked() {
					s.resumeReminder(m)
				}
				if s.textButton(c, t, "跳过", "先收起提醒，可在笔记里恢复", false).Disabled(s.Busy).Clicked() {
					s.toggleStudyReview(m.StudyID)
				}
			})
		})
	}
}

// Leave the request editable and never send a learner's draft on their behalf.
func (s *AppState) continueQuestion(question, extra string) {
	question = strings.TrimRight(strings.TrimSpace(question), "。！")
	if q, found := strings.CutSuffix(question, "留到下次"); found && strings.TrimRight(q, "，, ") != "" {
		question = strings.TrimRight(q, "，, ")
	}
	draft := "上次留下的问题是「" + question + "」。"
	if extra = strings.TrimSpace(extra); extra == "" {
		draft += "这次请接着讲，先用一个简单的例子。"
	} else {
		draft += extra
		if !strings.HasSuffix(draft, "。") && !strings.HasSuffix(draft, "！") && !strings.HasSuffix(draft, "？") &&
			!strings.HasSuffix(draft, ".") && !strings.HasSuffix(draft, "!") && !strings.HasSuffix(draft, "?") {
			draft += "。"
		}
	}
	s.FreeAskQuestion = draft
	s.FreeAskExcerpt = ""
	s.focusChatDraft = true
	wbComposerMode = "freeask"
}

func (s *AppState) wbStudyNotes(c *ui.Context, t *ui.Theme) {
	target, _ := s.wbSelectedTarget()
	ui.Scroll(c).Key("notes:"+target.ID).Fill().Padding(18, 18).Children(func() {
		ui.Column(c).FillWidth().Gap(14).Children(func() {
			ui.Text(c, "本次对话  /  学习笔记").FontSize(11).TextColor(t.TextMuted)
			ui.Text(c, target.Title).FontSize(17).Bold()
			ui.Text(c, target.SourceLocator).FontSize(11).TextColor(t.TextMuted)
			shown := 0
			for i := len(s.Messages) - 1; i >= 0; i-- {
				m := &s.Messages[i]
				if m.Study == nil || m.Role != "tutor" || !s.studyVisible(m) || m.SkipHistory || s.desk.excluded[m.StudyID] {
					continue
				}
				shown++
				s.wbStudyEntry(c, t, m)
			}
			if shown == 0 {
				ui.Text(c, "从一个问题开始。你的说法、老师的讲解和留到下次的问题会分开保存在这里。").FontSize(13).TextColor(t.TextMuted)
			}
		})
	})
}

func (s *AppState) wbStudyEntry(c *ui.Context, t *ui.Theme, m *ChatMessage) {
	note := m.Study.Note
	ui.Column(c).Key("entry:" + m.StudyID).FillWidth().Gap(8).Children(func() {
		ui.Box(c).FillWidth().Height(1).Background(t.Border)
		later := s.studyReminder(m)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			if target, ok := s.studyTarget(m); ok {
				if s.textButton(c, t, firstNonEmptyString(target.SourceLocator, "查看原文"), target.Title, false).Disabled(s.Busy).Clicked() {
					s.SelectTarget(target.ID)
					s.wbShowSource()
				}
			}
			ui.Text(c, m.Timestamp).Grow(1).FontSize(11).TextColor(t.TextMuted).SingleLine()
			if later == "" && m.Study.Question != "" && s.textButton(c, t, "留到下次", "把我的提问放到下次学习提醒", false).Disabled(m.StudyID == "").Clicked() {
				s.toggleStudyReview(m.StudyID)
			}
		})
		if later != "" {
			done := s.studyResolved[m.StudyID]
			ui.Column(c).FillWidth().Padding(12).Gap(6).Radius(8).Background(t.Accent.Alpha(0.09)).Children(func() {
				label := "留到下次"
				if done {
					label = "已收起"
				}
				ui.Text(c, label).FontSize(12).Bold().TextColor(t.Accent)
				ui.Text(c, later).FontSize(14)
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					if !done && s.textButton(c, t, "继续这个问题", "放入输入框，发送前可以修改", false).Disabled(s.Busy || s.FreeAskQuestion != "").Clicked() {
						s.resumeReminder(m)
					}
					action := "不再提醒"
					if done {
						action = "恢复提醒"
					}
					if s.textButton(c, t, action, "只切换提醒，不改变掌握情况", false).Disabled(m.StudyID == "").Clicked() {
						s.toggleStudyReview(m.StudyID)
					}
				})
			})
		}
		if correction := s.desk.corrections[m.StudyID]; correction != "" {
			ui.Text(c, "我的更正").FontSize(12).Bold().TextColor(t.Accent)
			ui.Text(c, correction).FontSize(14)
		}
		if note.Attempt != "" {
			ui.Text(c, "我的思路 · 原话").FontSize(12).Bold().TextColor(t.Accent)
			ui.Text(c, note.Attempt).FontSize(14)
		} else if m.Study.Question != "" {
			ui.Text(c, "我的提问").FontSize(12).Bold().TextColor(t.TextMuted)
			ui.Text(c, m.Study.Question).FontSize(13)
		}
		ui.Text(c, "老师讲过").FontSize(12).Bold().TextColor(t.TextMuted)
		body := note.Explanation
		if body == "" {
			body = m.Body
		}
		body = strings.ReplaceAll(body, "**", "")
		ui.Text(c, body).FontSize(13).MaxLines(6)
	})
}
