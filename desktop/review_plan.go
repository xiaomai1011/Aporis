package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/xiaomai1011/Aporis/core/memory"
	"sort"
	"time"
)

func (s *AppState) reviewDeferred(id string) bool {
	return s.Cfg.ReviewAfter[id] > time.Now().Format(time.DateOnly)
}

func (s *AppState) clearDeferral(id string) {
	if _, ok := s.Cfg.ReviewAfter[id]; !ok {
		return
	}
	s.saveDeferral(id, "")
}

func (s *AppState) saveDeferral(id, date string) bool {
	old := s.Cfg.ReviewAfter
	dates := map[string]string{}
	today := time.Now().Format(time.DateOnly)
	for k, v := range old {
		if k != id && v > today {
			dates[k] = v
		}
	}
	if date != "" {
		dates[id] = date
	}
	s.Cfg.ReviewAfter = dates
	if !s.saveConfig() {
		s.Cfg.ReviewAfter = old
		return false
	}
	return true
}

func (s *AppState) deferReview(id string) {
	if s.Busy || s.deskBlocked() || id == "" {
		return
	}
	if s.saveDeferral(id, time.Now().AddDate(0, 0, 1).Format(time.DateOnly)) {
		s.StatusBanner = "明天再提醒，今天也可以从「已延后」找回。"
		s.desk.expanded = ""
	}
}

func (s *AppState) reviewPriority(e memory.NotebookEntry) int {
	if ev, ok := s.desk.evidence[e.TargetID]; ok && ev.TargetSemanticVersion == e.Version {
		if !ev.Passed {
			return 0
		}
		if ev.Independence == memory.IndepIndependent {
			return 3
		}
	}
	if e.Correction != "" {
		return 1
	}
	return 2
}
func (s *AppState) reviewReason(e memory.NotebookEntry) string {
	switch s.reviewPriority(e) {
	case 0:
		return "最近一次练习未通过"
	case 1:
		return "回顾更正后的理解"
	case 3:
		return "独立通过后再回顾"
	}
	if e.CreatedAt.Local().Format(time.DateOnly) < time.Now().Format(time.DateOnly) {
		return "上次留下的问题"
	}
	return "今天留到下次的问题"
}
func (s *AppState) orderReview(items []memory.NotebookEntry) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := s.reviewPriority(items[i]), s.reviewPriority(items[j])
		if a != b {
			return a < b
		}
		return items[i].CreatedAt.Before(items[j].CreatedAt)
	})
}

func (s *AppState) reviewPlanBar(c *ui.Context, t *ui.Theme, items []memory.NotebookEntry) {
	if len(items) == 0 {
		return
	}
	e := items[0]
	accent := learningAccent(t, s.Cfg.DarkMode)
	title := firstNonEmptyString(e.Later, e.TargetTitle)
	reason := s.reviewReason(e)
	source := ""
	for _, part := range []string{e.SourceTitle, e.Locator, e.TargetTitle} {
		if part == "" {
			continue
		}
		if source != "" {
			source += "  ·  "
		}
		source += part
	}
	ui.Column(c).Key("review-plan:"+e.ID).FillWidth().Padding(13, 18).Gap(7).Radius(12).Background(t.Accent.Alpha(0.09)).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "建议先看").FontSize(12).Bold().TextColor(accent)
			if source != "" {
				ui.Text(c, source).FontSize(12).Grow(1).SingleLine().TextColor(t.TextMuted)
			}
			if reason != "" {
				r := ui.Text(c, reason).FontSize(12).SingleLine().TextColor(t.TextMuted)
				if source == "" {
					r.Grow(1)
				}
			}
		})
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(16).Bold().Grow(1).MaxLines(2)
			if s.textButton(c, t, "展开", "查看原话、出处与更多选项", false).Clicked() {
				s.desk.expanded = e.ID
			}
			if ui.PrimaryButton(c, "接着学").Disabled(s.Busy).Clicked() {
				s.deskOpen(e, true, false)
			}
			if s.textButton(c, t, "明天再看", "顺延到明天再提醒", false).Disabled(s.Busy).Clicked() {
				s.deferReview(e.ID)
			}
		})
	})
}
