package main

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/xiaomai1011/Aporis/core/memory"
)

const (
	tabLibrary = "library"
	tabReview  = "review"
)

type learningDesk struct {
	deferred                                      bool
	jumpID                                        string
	evidence                                      map[string]memory.TargetEvidence
	excluded                                      map[string]bool
	corrections                                   map[string]string
	entries                                       []memory.NotebookEntry
	query, expanded, editing, correction, confirm string
	prefs, course                                 string
	settings, done                                bool
	limit                                         int
}

func (s *AppState) courseTree(c *ui.Context, t *ui.Theme) {
	seen := map[string]bool{}
	for _, src := range s.Sources {
		name := s.courseName(src)
		if name == "" {
			s.sidebarSourceRow(c, t, src)
			continue
		}
		key := courseNormalize(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		group := s.courseSourcesFor(name)
		ui.Row(c).FillWidth().Padding(6, 7).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, name).FontSize(12).Bold().TextColor(learningAccent(t, s.Cfg.DarkMode)).SingleLine().Grow(1)
			ui.Text(c, fmt.Sprintf("%d 份", len(group))).FontSize(11).TextColor(t.TextMuted)
		})
		for _, member := range group {
			s.sidebarSourceRow(c, t, member)
		}
	}
}

func (s *AppState) openSidebarSource(id string) {
	if id == s.SelectedSourceID || s.Busy {
		return
	}
	if courseActivityBlocked(s) {
		s.StatusBanner = "请先结束当前活动，再切换资料。"
		return
	}
	if s.canReturnCourse() && id == s.courseBack.SourceID {
		s.returnCourseSource()
		return
	}
	if s.openCourseSource(id) {
		return
	}
	if strings.TrimSpace(s.FreeAskQuestion) != "" {
		s.StatusBanner = "输入框里还有草稿，请先发送或清空，再切换课程。"
		return
	}
	s.SelectSource(id)
	if s.SelectedSourceID == id {
		s.courseBack = courseLocation{}
	}
}

func (s *AppState) deskBlocked() bool {
	return s.ActiveActivity != nil || s.PendingExamPlan != nil || s.ActiveLegacyKPID != "" || len(s.ActiveCheckItems) > 0 || s.PendingRetry
}

func (s *AppState) loadDesk() {
	d := &s.desk
	d.query, d.expanded, d.editing, d.confirm, d.correction = "", "", "", "", ""
	d.prefs, d.course = s.Cfg.StudyPreferences, ""
	d.settings, d.done, d.limit, d.deferred = false, false, 24, false
	if src, ok := findSource(s.Sources, s.SelectedSourceID); ok {
		d.course = s.courseName(src)
	}
	s.refreshDesk()
}
func (s *AppState) refreshDesk() {
	s.desk.entries = nil
	if s.deskBlocked() || s.harness == nil {
		return
	}
	entries, err := s.harness.Store().Notebook(nil)
	if err != nil {
		s.ErrorBanner = "读取笔记失败：" + err.Error()
		return
	}
	s.desk.entries = entries
	s.desk.evidence = make(map[string]memory.TargetEvidence)
	records, err := s.harness.Store().ListTargetEvidence(memory.EvidenceFilter{OnlyCurrent: true})
	if err != nil {
		s.ErrorBanner = "读取练习记录失败：" + err.Error()
		return
	}
	for _, r := range records {
		if old, ok := s.desk.evidence[r.TargetID]; !ok || r.ObservedAt.After(old.ObservedAt) {
			s.desk.evidence[r.TargetID] = r
		}
	}
}

func (s *AppState) editDeskEntry(id, action, text string) bool {
	if s.Busy || s.deskBlocked() || s.harness == nil {
		return false
	}
	if err := s.harness.Store().EditNotebook(id, action, text); err != nil {
		s.ErrorBanner = err.Error()
		return false
	}
	s.updateMemory(id, action, text)
	if action == "correct" || action == "disable" || action == "forget" {
		for _, e := range s.desk.entries {
			if e.ID == id {
				_ = s.harness.Store().InvalidateStudyArchive(e.SessionID)
				break
			}
		}
	}
	if action == "forget" || action == "resolve" || action == "reopen" {
		s.clearDeferral(id)
	}
	s.rebuildCourseMemory()
	s.desk.editing, s.desk.correction, s.desk.confirm = "", "", ""
	s.ErrorBanner = ""
	s.refreshDesk()
	return true
}

func (s *AppState) saveDeskPreferences() {
	d := &s.desk
	if len([]rune(d.prefs)) > 320 || len([]rune(d.course)) > 64 {
		s.ErrorBanner = "偏好最多 320 字，课程名称最多 64 字。"
		return
	}
	old := s.Cfg
	s.Cfg.StudyPreferences = strings.TrimSpace(d.prefs)
	if id := s.SelectedSourceID; id != "" {
		s.Cfg.CourseNames = map[string]string{}
		for k, v := range old.CourseNames {
			s.Cfg.CourseNames[k] = v
		}
		s.Cfg.CourseNames[id] = strings.TrimSpace(d.course)
		s.courseBack = courseLocation{}
	}
	if !s.saveConfig() {
		s.Cfg = old
		return
	}
	d.settings = false
	s.ErrorBanner = ""
	s.rebuildCourseMemory()
	s.StatusBanner = "学习偏好已保存"
}

func (s *AppState) deskPreferences(c *ui.Context, t *ui.Theme) {
	d := &s.desk
	ui.Column(c).FillWidth().Padding(14, 18).Radius(12).Gap(8).Background(t.Surface).Children(func() {
		if src, ok := findSource(s.Sources, s.SelectedSourceID); ok {
			ui.Text(c, "当前资料  ·  "+src.Title).FontSize(12).TextColor(t.TextMuted).SingleLine()
			ui.TextInput(c, &d.course).FillWidth().Placeholder("课程名相同的资料会放在一起，留空则单独学习")
		}
		ui.Text(c, "教学偏好  ·  适用于所有课程，会随学习问题发给当前模型").FontSize(12).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, &d.prefs).Grow(1).Placeholder("例如，先举一个日常例子，再解释公式")
			if ui.PrimaryButton(c, "保存偏好").Clicked() {
				s.saveDeskPreferences()
			}
		})
	})
}

func (s *AppState) deskOpen(e memory.NotebookEntry, ask, source bool) {
	if s.Busy || s.deskBlocked() {
		return
	}
	if strings.TrimSpace(s.FreeAskQuestion) != "" {
		s.StatusBanner = "继续学习里还有草稿，请先发送或清空。"
		return
	}
	s.SelectSession(e.SessionID)
	if s.ActiveSession == nil || s.ActiveSession.ID != e.SessionID || s.deskBlocked() {
		return
	}
	s.SelectTarget(e.TargetID)
	if s.SelectedTargetID != e.TargetID {
		return
	}
	s.ActiveTab = TabWorkbench
	s.StatusBanner = ""
	s.courseBack = courseLocation{}
	s.desk.jumpID = ""
	if !ask && !source {
		s.desk.jumpID = e.ID
	}
	if source {
		s.wbShowSource()
	}
	if ask {
		s.continueQuestion(firstNonEmptyString(e.Later, e.Question, e.TargetTitle), "")
	}
}

func (s *AppState) deskMatches(e memory.NotebookEntry, review bool, query string) bool {
	if review && (e.Disabled || e.Later == "" || e.Resolved != s.desk.done || !e.Resolved && s.reviewDeferred(e.ID) != s.desk.deferred) {
		return false
	}
	if query == "" {
		return true
	}
	items := []string{e.TargetTitle, e.SourceTitle, e.Question, e.Explanation, e.Attempt, e.Later, e.Correction, e.Locator, e.Reply}
	if src, ok := findSource(s.Sources, e.SourceID); ok {
		items = append(items, s.courseName(src))
	}
	for _, v := range items {
		if strings.Contains(strings.ToLower(v), query) {
			return true
		}
	}
	return false
}

func (s *AppState) viewLearningDesk(c *ui.Context, t *ui.Theme) {
	d := &s.desk
	review := s.ActiveTab == tabReview
	title, link, next := "知识库", "知识点速查", TabQuickRef
	if review {
		title, link, next = "复习", "盲区中心", TabWeakness
	}
	ui.Column(c).Fill().Padding(24, 28).Gap(16).Children(func() {
		if s.deskBlocked() {
			ui.Text(c, title).FontSize(23).Bold()
			ui.Text(c, "当前练习或考试结束后，就能查看学习记录。").FontSize(14)
			if ui.Button(c, "返回当前活动").Clicked() {
				s.switchTab(TabWorkbench)
			}
			return
		}
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(23).Bold().Grow(1)
			if review {
				later := "已延后"
				if d.deferred {
					later = "待复习"
				}
				if ui.Button(c, later).Clicked() {
					d.deferred = !d.deferred
					d.done = false
					d.expanded = ""
					d.limit = 24
				}
				label := "查看已收起"
				if d.done {
					label = "查看待复习"
				}
				if ui.Button(c, label).Clicked() {
					d.deferred = false
					d.done = !d.done
					d.limit = 24
					d.expanded = ""
				}
			} else if ui.Button(c, "课程与偏好").Clicked() {
				d.settings = !d.settings
			}
			if ui.Button(c, link).Clicked() {
				s.switchTab(next)
			}
		})
		if d.settings && !review {
			s.deskPreferences(c, t)
		}
		if ui.TextInput(c, &d.query).FillWidth().Placeholder("搜索课程、知识点、我的提问或老师的讲解").Changed() {
			d.limit = 24
		}
		q := strings.ToLower(strings.TrimSpace(d.query))
		list := make([]memory.NotebookEntry, 0)
		for _, e := range d.entries {
			if s.deskMatches(e, review, q) {
				list = append(list, e)
			}
		}
		label := "学习记录"
		if review {
			label = "待复习"
			if d.deferred {
				label = "已延后"
			} else if !d.done {
				s.orderReview(list)
			}
			if d.done {
				label = "已收起"
			}
		}
		ui.Text(c, fmt.Sprintf("%s   %d", label, len(list))).Bold().TextColor(t.TextMuted).FontSize(12)
		if len(list) == 0 {
			hint := "和老师聊过的内容会保存在这里。你可以按课程查找、补充或更正。"
			if review {
				hint = "暂时没有待复习的问题。可以在对话的笔记里点「留到下次」。"
				if d.done {
					hint = "还没有收起的提醒。"
				}
			}
			if q != "" {
				hint = "没有找到相关记录，换个关键词试试。"
			}
			if review && d.deferred && q == "" {
				hint = "还没有延后的问题。"
			}
			ui.Text(c, hint).FontSize(14).TextColor(t.TextMuted)
			if ui.Button(c, "继续学习").Clicked() {
				s.switchTab(TabWorkbench)
			}
			return
		}
		ui.Scroll(c).Key(fmt.Sprintf("journal-%t-%t-%t", review, d.done, d.deferred)).Grow(1).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(10).Children(func() {
				for i, e := range list {
					if i == 0 && review && !d.done && !d.deferred && d.expanded != e.ID {
						s.reviewPlanBar(c, t, list)
						continue
					}
					if i >= d.limit {
						if ui.Button(c, "显示更多").Clicked() {
							d.limit += 24
						}
						break
					}
					s.viewDeskEntry(c, t, e, review)
				}
			})
		})
	})
}

func (s *AppState) viewDeskEntry(c *ui.Context, t *ui.Theme, e memory.NotebookEntry, review bool) {
	d := &s.desk
	expanded := d.expanded == e.ID
	label, action := "已讲解", "展开"
	if e.Attempt != "" {
		label = "有我的思路"
	}
	if e.Correction != "" {
		label = "已更正"
	}
	if e.Disabled {
		label = "已停用"
	}
	if review {
		label = "留到下次"
		if d.deferred {
			label = "明天再看"
		}
		if e.Resolved {
			label = "已收起"
		}
	}
	if expanded {
		action = "收起"
	}
	topic := firstNonEmptyString(e.Question, e.TargetTitle)
	if review {
		topic = e.Later
	}
	ui.Column(c).Key("memory:"+e.ID).FillWidth().Padding(15, 18).Gap(9).Radius(12).Background(t.Surface).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).FontSize(12).Bold().TextColor(learningAccent(t, s.Cfg.DarkMode))
			ui.Text(c, e.SourceTitle+"   ·   "+e.Locator+"   ·   "+e.TargetTitle).FontSize(12).Grow(1).SingleLine().TextColor(t.TextMuted)
			ui.Text(c, e.CreatedAt.Local().Format("01-02 15:04")).FontSize(11).TextColor(t.TextMuted)
		})
		toggle := func() {
			d.expanded = e.ID
			if expanded {
				d.expanded = ""
			}
			d.editing, d.confirm = "", ""
		}
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			heading := ui.Text(c, topic).FontSize(16).Bold().Grow(1).Cursor(ui.CursorPointer).OnClick(toggle)
			if !expanded {
				heading.MaxLines(2)
			}
			if s.textButton(c, t, action, "查看记录详情与操作", false).Clicked() {
				toggle()
			}
		})
		if expanded {
			state := "尚无独立练习记录"
			if ev, ok := d.evidence[e.TargetID]; ok && ev.TargetSemanticVersion == e.Version {
				state = "最近练习  ·  " + ev.ObservedAt.Local().Format("01-02") + "  ·  "
				if !ev.Passed {
					state += "未通过"
				} else {
					state += wbIndependenceLabel(ev)
				}
			}
			ui.Text(c, state).FontSize(12).TextColor(t.TextMuted)
			for _, x := range [][2]string{{"我的更正", e.Correction}, {"我的思路", e.Attempt}, {"老师讲过", firstNonEmptyString(e.Explanation, e.Reply)}} {
				if x[1] != "" {
					ui.Text(c, x[0]).FontSize(12).Bold().TextColor(learningAccent(t, s.Cfg.DarkMode))
					ui.Text(c, x[1]).FontSize(14)
				}
			}
		} else if summary := firstNonEmptyString(e.Correction, e.Explanation, e.Reply); summary != "" {
			ui.Text(c, quickRefPreview(summary)).FontSize(13).MaxLines(2).TextColor(t.TextMuted)
		}
		if !review && !expanded {
			return
		}
		ui.Row(c).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
			if !e.Disabled && !e.Resolved && ui.PrimaryButton(c, "接着学").Disabled(s.Busy).Clicked() {
				s.deskOpen(e, true, false)
			}
			if expanded && ui.Button(c, "原对话").Disabled(s.Busy).Clicked() {
				s.deskOpen(e, false, false)
			}
			if expanded && ui.Button(c, "查看原文").Disabled(s.Busy).Clicked() {
				s.deskOpen(e, false, true)
			}
			if review && d.deferred {
				if ui.Button(c, "恢复到今天").Disabled(s.Busy).Clicked() {
					s.clearDeferral(e.ID)
					s.StatusBanner = ""
				}
			} else if !e.Disabled {
				caption, op := "留到下次", "reopen"
				if e.Resolved {
					caption = "恢复提醒"
				} else if e.Later != "" {
					caption, op = "不再提醒", "resolve"
				}
				if s.textButton(c, t, caption, "仅调整提醒，不改变成绩", false).Disabled(s.Busy).Clicked() {
					s.editDeskEntry(e.ID, op, "")
				}
			}
		})
		if !review && expanded {
			s.deskEditControls(c, t, e)
		}
	})
}

func (s *AppState) deskEditControls(c *ui.Context, t *ui.Theme, e memory.NotebookEntry) {
	d := &s.desk
	ui.Box(c).FillWidth().Height(1).Background(t.Border)
	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		switch {
		case d.editing == e.ID:
			ui.TextInput(c, &d.correction).Grow(1).Placeholder("补充你现在的理解，保留原对话")
			if ui.PrimaryButton(c, "保存更正").Disabled(s.Busy).Clicked() {
				s.editDeskEntry(e.ID, "correct", d.correction)
			}
			if ui.Button(c, "取消").Clicked() {
				d.editing = ""
			}
		case d.confirm == e.ID:
			ui.Text(c, "忘记后无法恢复，原对话仍保留。").FontSize(13).Grow(1).TextColor(t.Danger)
			if ui.Button(c, "确认忘记").Disabled(s.Busy).Clicked() {
				s.editDeskEntry(e.ID, "forget", "")
			}
			if ui.Button(c, "取消").Clicked() {
				d.confirm = ""
			}
		default:
			if ui.Button(c, "更正记忆").Clicked() {
				d.editing, d.correction = e.ID, e.Correction
			}
			caption, op := "停用", "disable"
			if e.Disabled {
				caption, op = "恢复使用", "enable"
			}
			if ui.Button(c, caption).Disabled(s.Busy).Clicked() {
				s.editDeskEntry(e.ID, op, "")
			}
			if s.textButton(c, t, "忘记", "保留原对话，移除这条学习记忆", false).Clicked() {
				d.confirm = e.ID
			}
		}
	})
}
