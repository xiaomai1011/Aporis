package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/Aporis/core/memory"
	"github.com/xiaomai1011/Aporis/core/pedagogy"
)

// qrShowExamPlanner 控制「从知识点库出卷」紧凑面板的展开状态。
// 它是视图自有的 UI 开关，不进入 AppState。
var qrShowExamPlanner bool

// quickRefExamPill 绘制出卷面板里的一枚可选项胶囊；选中时以强调色填充。
func (s *AppState) quickRefExamPill(c *ui.Context, group, label string, selected bool, onSelect func()) {
	t := c.Theme()
	fg := t.Text
	if selected {
		fg = t.AccentText
	}
	pill := ui.ButtonBase(c.Key("quickref-exam:"+group+":"+label)).
		Label(group+"："+label).
		Padding(4, 10).Radius(999).
		Children(func() {
			ui.Text(c, label).FontSize(12).TextColor(fg).SingleLine()
		})
	if selected {
		pill.Background(t.Accent).Border(1, t.Accent)
	} else {
		pill.Background(t.Surface).Border(1, t.Border)
		if pill.Hovered() {
			pill.Background(t.SurfaceHover)
		}
	}
	if pill.Clicked() && !selected {
		onSelect()
	}
}

// quickRefCardExamSelected 判断某张速查卡对应的学习目标是否已被勾进组卷范围。
func (s *AppState) quickRefCardExamSelected(card memory.QuickRefCard) bool {
	kpID := strings.TrimSpace(card.KPID)
	if kpID == "" || len(s.ExamSelectedTargetIDs) == 0 {
		return false
	}
	for _, target := range s.Targets {
		if !s.ExamSelectedTargetIDs[target.ID] || target.KPID != kpID {
			continue
		}
		if sourceID := strings.TrimSpace(card.SourceID); sourceID != "" && target.SourceID != sourceID {
			continue
		}
		return true
	}
	return false
}

// quickRefSubjectOptions 从当前速查卡集合中提取学科选项（去重排序），并保证当前筛选值可见。
func quickRefSubjectOptions(cards []memory.QuickRefCard, current string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 8)
	add := func(subject string) {
		subject = strings.TrimSpace(subject)
		if subject == "" || seen[subject] {
			return
		}
		seen[subject] = true
		out = append(out, subject)
	}
	for _, card := range cards {
		add(card.Subject)
	}
	add(current)
	sort.Strings(out)
	return out
}

// quickRefPreview 把多行正文压成单行预览。
func quickRefPreview(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// quickRefShortID 截短长 ID，用于出处行的资料标识。
func quickRefShortID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return "—"
	}
	if r := []rune(id); len(r) > 8 {
		return string(r[:8])
	}
	return id
}

// viewQuickRef 渲染「知识点速查」：实时检索栏 + 左卡片列表 + 右卡片精读与导出。
func (s *AppState) viewQuickRef(c *ui.Context) {
	t := c.Theme()

	ui.Column(c).Fill().Padding(20, 24).Gap(14).Children(func() {
		// 顶部搜索与筛选栏
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "知识点速查").FontSize(22).Bold()
			query := ui.TextInput(c, &s.QuickRefQuery).
				Placeholder("输入中英文关键词即时检索（如 握手、栈、TCP）…").
				Grow(1)
			subject := ui.TextInput(c, &s.QuickRefSubject).
				Placeholder("学科（可选）").
				Width(150)
			searched := ui.Button(c, "检索").Clicked()
			if searched || query.Changed() || query.Submitted() || subject.Changed() || subject.Submitted() {
				s.SearchQuickRef()
			}
			plannerLabel := "知识点库出卷"
			if n := len(s.ExamSelectedTargetIDs); n > 0 {
				plannerLabel = fmt.Sprintf("知识点库出卷 (%d)", n)
			}
			if ui.Button(c, plannerLabel).
				Tooltip("从知识点库直接组卷：勾选速查卡或用一句话描述范围。").Clicked() {
				qrShowExamPlanner = !qrShowExamPlanner
			}
		})

		if qrShowExamPlanner || s.PendingExamPlan != nil {
			s.quickRefExamPlanner(c)
		}

		// 学科快速切换胶囊 + 结果统计
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Gap(8).Grow(1).AlignItems(ui.Center).Wrap().Children(func() {
				s.quickRefSubjectPill(c, "全部学科", "")
				for _, subject := range quickRefSubjectOptions(s.QuickRefCards, s.QuickRefSubject) {
					s.quickRefSubjectPill(c, subject, subject)
				}
			})
			if strings.TrimSpace(s.QuickRefQuery) != "" {
				ui.Text(c, "关键词："+strings.TrimSpace(s.QuickRefQuery)).FontSize(12).TextColor(t.TextMuted)
			}
			ui.Textf(c, "共 %d 张速查卡", len(s.QuickRefCards)).FontSize(12).TextColor(t.TextMuted)
		})

		if len(s.QuickRefCards) == 0 {
			s.quickRefEmptyState(c)
			return
		}

		// 主内容区：左卡片列表 + 右精读详情
		ui.Row(c).Grow(1).Gap(14).AlignItems(ui.Stretch).Children(func() {
			s.quickRefList(c)
			s.quickRefDetail(c)
		})
	})
}

// quickRefSubjectPill 绘制学科快速切换胶囊；选中时以强调色填充。
func (s *AppState) quickRefSubjectPill(c *ui.Context, label, subject string) {
	t := c.Theme()
	selected := strings.TrimSpace(s.QuickRefSubject) == subject
	fg := t.Text
	if selected {
		fg = t.AccentText
	}
	pill := ui.ButtonBase(c.Key("quickref-subject:"+subject)).
		Label("筛选学科："+label).
		Padding(5, 12).Radius(999).
		Children(func() {
			ui.Text(c, label).FontSize(13).TextColor(fg).SingleLine()
		})
	if selected {
		pill.Background(t.Accent).Border(1, t.Accent)
	} else {
		pill.Background(t.Surface).Border(1, t.Border)
		if pill.Hovered() {
			pill.Background(t.SurfaceHover)
		}
	}
	if pill.Clicked() && !selected {
		s.QuickRefSubject = subject
		s.SearchQuickRef()
	}
}

// quickRefList 渲染左栏速查卡片列表（固定宽约 320 DIP）。
func (s *AppState) quickRefList(c *ui.Context) {
	ui.Scroll(c).Fill().Width(320).Shrink(0).Children(func() {
		ui.Column(c).Gap(8).Padding(2, 4).Children(func() {
			for _, card := range s.QuickRefCards {
				s.quickRefListItem(c, card)
			}
		})
	})
}

// quickRefExamPlanner 渲染顶栏下方的「从知识点库出卷」紧凑面板：
// 一句话需求 + 卷型/时长/求助规则胶囊 + 预览入口；有待确认计划时追加不泄题的预览卡。
func (s *AppState) quickRefExamPlanner(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Gap(8).Padding(12, 14).
		Background(t.Surface).Border(1, t.Border).Radius(t.Radius).
		Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "从知识点库出卷").FontSize(14).Bold().Grow(1)
				ui.Textf(c, "已勾选 %d 个目标", len(s.ExamSelectedTargetIDs)).
					FontSize(12).TextColor(t.TextMuted)
			})

			ui.TextInput(c, &s.ExamNaturalInput).
				Placeholder("例如：第三到五章，半小时，多考我以前弄混的地方，先别告诉我答案").
				FillWidth()

			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, "卷型").FontSize(12).TextColor(t.TextMuted).Shrink(0)
				s.quickRefExamPill(c, "卷型", "综合卷",
					s.ExamKindInput == memory.ActivityComprehensiveExam,
					func() { s.ExamKindInput = memory.ActivityComprehensiveExam })
				s.quickRefExamPill(c, "卷型", "专项卷",
					s.ExamKindInput == memory.ActivityFocusedExam,
					func() { s.ExamKindInput = memory.ActivityFocusedExam })
				s.quickRefExamPill(c, "卷型", "模拟卷",
					s.ExamKindInput == memory.ActivityMockExam,
					func() { s.ExamKindInput = memory.ActivityMockExam })
			})

			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, "时长").FontSize(12).TextColor(t.TextMuted).Shrink(0)
				for _, minutes := range []int{5, 15, 20, 30} {
					label := strconv.Itoa(minutes) + " 分钟"
					m := minutes
					s.quickRefExamPill(c, "时长", label, s.ExamTimeMinutes == m,
						func() { s.ExamTimeMinutes = m })
				}
			})

			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, "求助").FontSize(12).TextColor(t.TextMuted).Shrink(0)
				s.quickRefExamPill(c, "求助", "先说明影响",
					s.ExamHelpPolicyInput == memory.HelpWarnBefore,
					func() { s.ExamHelpPolicyInput = memory.HelpWarnBefore })
				s.quickRefExamPill(c, "求助", "模拟不求助",
					s.ExamHelpPolicyInput == memory.HelpNoHelpDuringExam,
					func() { s.ExamHelpPolicyInput = memory.HelpNoHelpDuringExam })
				s.quickRefExamPill(c, "求助", "允许求助",
					s.ExamHelpPolicyInput == memory.HelpAllow,
					func() { s.ExamHelpPolicyInput = memory.HelpAllow })
			})

			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "只显示题量与覆盖范围，开考前不泄露任何题目与答案。").
					FontSize(12).TextColor(t.TextMuted).Grow(1)
				preview := ui.PrimaryButton(c, "预览出卷计划").
					Tooltip("按当前范围生成计划预览，确认后才会真正出题。").
					Disabled(s.Busy)
				if preview.Clicked() {
					s.PlanExamFromQuickRefAsync()
				}
			})

			if s.PendingExamPlan != nil {
				s.quickRefExamPlanPreview(c, s.PendingExamPlan)
			}
		})
}

// quickRefExamPlanPreview 渲染不泄题的出卷计划预览卡：只有题量、覆盖与理由，没有题干。
func (s *AppState) quickRefExamPlanPreview(c *ui.Context, plan *pedagogy.ExamPlan) {
	t := c.Theme()
	title := strings.TrimSpace(plan.Title)
	if title == "" {
		title = "出卷计划预览"
	}

	ui.Column(c).Gap(6).Padding(10, 12).
		Background(t.Accent.Alpha(0.08)).Border(1, t.Accent).Radius(t.Radius).
		Children(func() {
			ui.Text(c, title).FontSize(13).Bold()
			ui.Row(c).Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Textf(c, "题数 %d", plan.QuestionCount).FontSize(12).TextColor(t.TextMuted)
				ui.Textf(c, "总分 %.0f", plan.TotalScore).FontSize(12).TextColor(t.TextMuted)
				ui.Textf(c, "预计 %d 分钟", plan.EstimatedMinutes).FontSize(12).TextColor(t.TextMuted)
				ui.Textf(c, "覆盖目标 %d", len(plan.CoveredTargetIDs)).FontSize(12).TextColor(t.TextMuted)
				ui.Textf(c, "未测遗漏 %d", len(plan.UncoveredTargetIDs)).FontSize(12).TextColor(t.TextMuted)
			})

			if len(plan.UnreliableSegments) > 0 {
				ui.Text(c, "有 "+strconv.Itoa(len(plan.UnreliableSegments))+" 处资料缺口，题目可能不够可靠。").
					FontSize(12).TextColor(t.Warning)
			}
			if fallback := strings.TrimSpace(plan.EmptyHistoryFallback); fallback != "" {
				ui.Text(c, fallback).FontSize(12).TextColor(t.TextMuted)
			}
			for _, tip := range plan.ShrinkSuggestions {
				if tip = strings.TrimSpace(tip); tip != "" {
					ui.Text(c, tip).FontSize(12).TextColor(t.Warning)
				}
			}
			if plan.InsufficientMaterial {
				ui.Text(c, "当前范围可测内容不足，建议补充资料或放宽范围。").
					FontSize(12).TextColor(t.Warning)
			}

			reasons := make([]string, 0, len(plan.SelectionReasons))
			for _, reason := range plan.SelectionReasons {
				if trimmed := strings.TrimSpace(reason); trimmed != "" {
					reasons = append(reasons, trimmed)
				}
			}
			sort.Strings(reasons)
			for i, reason := range reasons {
				if i >= 3 {
					break
				}
				ui.Text(c, "选题理由："+reason).FontSize(12).TextColor(t.TextMuted).MaxLines(2)
			}

			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spacer(c)
				cancel := ui.Button(c, "取消预览")
				if cancel.Clicked() {
					s.PendingExamPlan = nil
					s.PendingExamActivityID = ""
				}
				confirm := ui.PrimaryButton(c, "确认开考").Disabled(s.Busy)
				if confirm.Clicked() {
					qrShowExamPlanner = false
					s.ConfirmAndFreezeExamAsync(0)
				}
			})
		})
}

// quickRefListItem 渲染列表中的一张速查卡：标题、学科徽章、出处数量与两行摘要预览。
func (s *AppState) quickRefListItem(c *ui.Context, card memory.QuickRefCard) {
	t := c.Theme()
	selected := card.ID == s.SelectedCardID

	title := strings.TrimSpace(card.Title)
	if title == "" {
		title = "未命名速查卡"
	}
	subject := strings.TrimSpace(card.Subject)
	if subject == "" {
		subject = "未分类"
	}
	preview := quickRefPreview(card.Summary)
	if preview == "" {
		preview = "（暂无摘要）"
	}

	item := ui.ButtonBase(c.Key("quickref-card:"+card.ID)).
		Label("速查卡："+title).
		Padding(10, 12).Radius(t.Radius).
		Justify(ui.Start).AlignItems(ui.Stretch).
		Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
					ui.Text(c, title).FontSize(14).Bold().MaxLines(2)
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Badge(c, subject)
						ui.Textf(c, "%d 条出处", len(card.Citations)).FontSize(12).TextColor(t.TextMuted)
					})
					ui.Text(c, preview).FontSize(12).TextColor(t.TextMuted).MaxLines(2)
				})

				// 组卷勾选标记：点它把这张卡的目标纳入出卷范围，不影响卡片主体选中精读。
				examSelected := s.quickRefCardExamSelected(card)
				pickLabel, pickTip, pickFG := "+ 纳入出卷", "把这张卡对应的学习目标勾进组卷范围", t.TextMuted
				if examSelected {
					pickLabel, pickTip, pickFG = "已选出卷", "这张卡对应的学习目标已在组卷范围内", t.AccentText
				}
				pick := ui.ButtonBase(c.Key("quickref-exam-pick:"+card.ID)).
					Label(pickLabel).Tooltip(pickTip).
					Padding(2, 8).Radius(999).Shrink(0).
					Children(func() {
						ui.Text(c, pickLabel).FontSize(11).TextColor(pickFG).SingleLine()
					})
				if examSelected {
					pick.Background(t.Accent).Border(1, t.Accent)
				} else {
					pick.Background(t.Surface).Border(1, t.Border)
					if pick.Hovered() {
						pick.Background(t.SurfaceHover)
					}
				}
				if pick.Clicked() {
					s.SelectExamTargetsForCard(card)
				}
			})
		})
	if selected {
		item.Background(t.Accent.Alpha(0.10)).Border(1.5, t.Accent)
	} else {
		item.Background(t.Surface).Border(1, t.Border)
		if item.Hovered() {
			item.Background(t.SurfaceHover)
		}
	}
	if item.Clicked() {
		s.SelectedCardID = card.ID
	}
}

// quickRefDetail 渲染右栏：卡片标题、导出入口与分块正文。
func (s *AppState) quickRefDetail(c *ui.Context) {
	t := c.Theme()
	card, ok := s.SelectedCard()

	ui.Column(c).Grow(1).MinWidth(0).Gap(12).Padding(16).
		Background(t.Surface).Border(1, t.Border).Radius(t.Radius).
		Children(func() {
			if !ok {
				ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
					ui.Text(c, "请在左侧选择一张速查卡").FontSize(15).Bold()
					ui.Text(c, "选中后这里会显示核心定义、常见坑点、易混对比与原文出处。").
						FontSize(13).TextColor(t.TextMuted).TextAlign(ui.Center)
				})
				return
			}

			title := strings.TrimSpace(card.Title)
			if title == "" {
				title = "未命名速查卡"
			}
			subject := strings.TrimSpace(card.Subject)
			if subject == "" {
				subject = "未分类"
			}

			// 卡片头部：标题 + 学科徽章 + 修订版本 + 导出
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
					ui.Text(c, title).FontSize(19).Bold()
					ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Badge(c, subject)
						ui.Badge(c, fmt.Sprintf("v%d", card.Revision))
						ui.Text(c, "更新于 "+weaknessTimeText(card.UpdatedAt)).
							FontSize(12).TextColor(t.TextMuted)
					})
				})
				export := ui.Button(c, "导出 Markdown").
					Tooltip("导出到「设置」中配置的本地笔记目录。")
				if export.Clicked() {
					s.ExportSelectedQuickRef()
				}
			})
			ui.Divider(c)

			// 卡片正文分块
			ui.Scroll(c).Grow(1).Children(func() {
				ui.Column(c).Gap(16).PaddingBottom(8).Children(func() {
					quickRefSection(c, "核心定义", card.Summary, t.Border)
					quickRefSection(c, "常见坑点", card.Pitfalls, t.Warning)
					quickRefSection(c, "易混对比", card.Comparisons, t.Accent)
					quickRefCitations(c, card)
				})
			})
		})
}

// quickRefSection 渲染一个正文分块：小标题 + 带强调边条的正文。
func quickRefSection(c *ui.Context, title, body string, edge ui.Color) {
	t := c.Theme()
	ui.Column(c).Gap(6).Children(func() {
		ui.Text(c, title).FontSize(13).Bold().TextColor(t.TextMuted)
		body = strings.TrimSpace(body)
		if body == "" {
			ui.Text(c, "（暂无内容）").FontSize(13).TextColor(t.TextMuted)
			return
		}
		ui.Row(c).Gap(10).AlignItems(ui.Stretch).Children(func() {
			ui.Box(c).Width(3).Shrink(0).Radius(2).Background(edge)
			ui.Text(c, body).Grow(1).MinWidth(0).FontSize(14)
		})
	})
}

// quickRefCitations 渲染「原文出处与参考来源」：逐条展示标签、定位、链接与资料 ID。
func quickRefCitations(c *ui.Context, card memory.QuickRefCard) {
	t := c.Theme()
	ui.Column(c).Gap(8).Children(func() {
		ui.Text(c, "原文出处与参考来源").FontSize(13).Bold().TextColor(t.TextMuted)
		if len(card.Citations) == 0 {
			ui.Text(c, "（暂无出处）").FontSize(13).TextColor(t.TextMuted)
			return
		}
		for i, citation := range card.Citations {
			label := strings.TrimSpace(citation.Label)
			if label == "" {
				label = "未命名出处"
			}
			ui.Row(c.Key(fmt.Sprintf("quickref-citation:%s:%d", card.ID, i))).
				Gap(10).AlignItems(ui.Stretch).Children(func() {
				ui.Box(c).Width(3).Shrink(0).Radius(2).Background(t.Border)
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Textf(c, "%d. %s", i+1, label).FontSize(14).Bold()
					if locator := strings.TrimSpace(citation.Locator); locator != "" {
						ui.Text(c, "定位："+locator).FontSize(13).TextColor(t.TextMuted)
					}
					if url := strings.TrimSpace(citation.URL); url != "" {
						if ui.SafeToOpen(url) {
							ui.Link(c, url, url).FontSize(13)
						} else {
							ui.Text(c, url).FontSize(13).TextColor(t.TextMuted)
						}
					}
					ui.Text(c, "资料 ID："+quickRefShortID(citation.SourceID)).
						FontSize(12).TextColor(t.TextMuted)
				})
			})
		}
	})
}

// quickRefEmptyState 渲染空态：尚未生成速查卡时的引导，或检索无结果时的清除筛选入口。
func (s *AppState) quickRefEmptyState(c *ui.Context) {
	t := c.Theme()
	filtered := strings.TrimSpace(s.QuickRefQuery) != "" || strings.TrimSpace(s.QuickRefSubject) != ""

	headline := "尚未生成速查卡"
	detail := "速查卡会在导入资料、抽取考点时自动生成。前往「学习工作台」导入资料，或一键载入示例资料体验。"
	if filtered {
		headline = "没有匹配的速查卡"
		detail = "换个关键词试试，或清除当前筛选条件查看全部速查卡。"
	} else if len(s.Sources) > 0 {
		headline = "当前资料还没有速查卡"
		detail = "回到「学习工作台」重新导入资料，即可为考点自动生成速查卡。"
	}

	ui.Column(c).Grow(1).Center().Gap(10).Padding(32).
		Background(t.Surface).Border(1, t.Border).Radius(t.Radius).
		Children(func() {
			ui.Text(c, headline).FontSize(18).Bold()
			ui.Text(c, detail).FontSize(13).TextColor(t.TextMuted).TextAlign(ui.Center)
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				if filtered {
					if ui.Button(c, "清除筛选").Clicked() {
						s.QuickRefQuery = ""
						s.QuickRefSubject = ""
						s.SearchQuickRef()
					}
					return
				}
				if ui.PrimaryButton(c, "前往学习工作台").Clicked() {
					s.ActiveTab = TabWorkbench
				}
				if len(s.Sources) == 0 {
					sample := ui.Button(c, "载入示例资料并自动生成").Disabled(s.Busy)
					if sample.Clicked() {
						s.LoadSampleMaterialAsync()
					}
				}
			})
		})
}
