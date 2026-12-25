package main

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/Aporis/core/memory"
)

// weaknessGroup 是按会话（SessionID）聚合的一组盲区，保持后端返回的先后顺序。
type weaknessGroup struct {
	SessionID string
	Items     []memory.Weakness
	Active    int
	Resolved  int
}

// weaknessGroupBySession 按 SessionID 首次出现的顺序分组，便于看出薄弱点来自哪次学习会话。
func weaknessGroupBySession(items []memory.Weakness) []weaknessGroup {
	groups := make([]weaknessGroup, 0, len(items))
	index := map[string]int{}
	for _, w := range items {
		i, ok := index[w.SessionID]
		if !ok {
			i = len(groups)
			index[w.SessionID] = i
			groups = append(groups, weaknessGroup{SessionID: w.SessionID})
		}
		g := &groups[i]
		g.Items = append(g.Items, w)
		switch w.Status {
		case memory.WeaknessActive:
			g.Active++
		case memory.WeaknessResolved:
			g.Resolved++
		}
	}
	return groups
}

// weaknessReasonLabel 把状态机写入的盲区原因翻译成中文标签。
func weaknessReasonLabel(reason string) string {
	switch {
	case reason == "":
		return "未记录原因"
	case reason == "gave_up":
		return "主动放弃"
	case reason == "rubric_miss":
		return "评分未达标"
	case reason == "free_ask":
		return "自由追问"
	case strings.HasPrefix(reason, "used_hint_L") && strings.HasSuffix(reason, "_and_miss"):
		return "用提示且未达标"
	case strings.HasPrefix(reason, "used_hint_L"):
		return "依赖提示"
	case reason == "guess_unverified":
		return "待独立验证"
	case reason == "passed_on_retry":
		return "补答通过（待独立复测）"
	default:
		return reason
	}
}

// weaknessShortID 截短长 ID，用于卡片上的会话与资料标识。
func weaknessShortID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return "—"
	}
	if r := []rune(id); len(r) > 8 {
		return string(r[:8])
	}
	return id
}

// weaknessTimeText 把时间格式化为本地时区的分钟级文本。
func weaknessTimeText(tm time.Time) string {
	if tm.IsZero() {
		return "时间未记录"
	}
	return tm.Local().Format("2006-01-02 15:04")
}

// weaknessChip 绘制一枚可着色的胶囊标签。
func weaknessChip(c *ui.Context, text string, fg, bg ui.Color) {
	t := c.Theme()
	ui.Box(c).Padding(2, 8).Radius(999).Background(bg).Shrink(0).Children(func() {
		ui.Text(c, text).FontSize(t.FontSize - 2).TextColor(fg).SingleLine()
	})
}

// viewWeakness 渲染「盲区中心」：学科筛选、归档开关、按会话分组的盲区卡片与专项复测入口。
func (s *AppState) viewWeakness(c *ui.Context) {
	t := c.Theme()

	activeCount, resolvedCount := 0, 0
	for _, w := range s.Weaknesses {
		switch w.Status {
		case memory.WeaknessActive:
			activeCount++
		case memory.WeaknessResolved:
			resolvedCount++
		}
	}

	ui.Column(c).Fill().Padding(20, 24).Gap(14).Children(func() {
		// 顶部标题与说明
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, "盲区中心").FontSize(22).Bold()
			ui.Text(c, "按学科与会话沉淀薄弱点，单点复测独立掌握后自动从活跃清单与盲区文档移除（库内保留归档）。").
				FontSize(13).TextColor(t.TextMuted)
		})

		// 筛选区：学科胶囊 + 归档开关 + 刷新
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Gap(8).Grow(1).AlignItems(ui.Center).Wrap().Children(func() {
				s.weaknessSubjectPill(c, "全部学科", "")
				for _, subject := range s.WeaknessSubjects {
					s.weaknessSubjectPill(c, subject, subject)
				}
			})
			if ui.Checkbox(c, &s.ShowResolvedWeaknesses, "查看已攻克历史归档").Changed() {
				s.RefreshWeaknesses()
			}
			if ui.Button(c, "刷新").Clicked() {
				s.RefreshWeaknesses()
			}
		})

		// 清单概览与后台任务提示
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Textf(c, "待复测 %d 条", activeCount).FontSize(12).TextColor(t.TextMuted)
			if s.ShowResolvedWeaknesses {
				ui.Textf(c, "· 已攻克 %d 条", resolvedCount).FontSize(12).TextColor(t.TextMuted)
			} else {
				ui.Text(c, "· 已隐藏攻克归档").FontSize(12).TextColor(t.TextMuted)
			}
			ui.Spacer(c)
			if s.Busy {
				ui.Spinner(c)
				ui.Text(c, s.BusyLabel).FontSize(12).TextColor(t.TextMuted)
			}
		})

		// 主列表
		ui.Scroll(c).Grow(1).Children(func() {
			if len(s.Weaknesses) == 0 {
				s.weaknessEmptyState(c)
				return
			}
			groups := weaknessGroupBySession(s.Weaknesses)
			ui.Column(c).Gap(16).PaddingBottom(8).Children(func() {
				for _, g := range groups {
					s.weaknessGroupView(c, g)
				}
			})
		})
	})
}

// weaknessSubjectPill 绘制学科筛选胶囊；选中时以强调色填充。
func (s *AppState) weaknessSubjectPill(c *ui.Context, label, subject string) {
	t := c.Theme()
	selected := strings.TrimSpace(s.SelectedWeakSubject) == subject
	fg := t.Text
	if selected {
		fg = t.AccentText
	}
	pill := ui.ButtonBase(c.Key("weakness-subject:"+subject)).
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
		s.SelectedWeakSubject = subject
		s.RefreshWeaknesses()
	}
}

// weaknessGroupView 渲染一个会话分组：分组标题 + 该会话下的盲区卡片。
func (s *AppState) weaknessGroupView(c *ui.Context, g weaknessGroup) {
	t := c.Theme()
	ui.Column(c).Gap(8).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Badge(c, "会话 "+weaknessShortID(g.SessionID))
			ui.Textf(c, "%d 条盲区 · 待复测 %d", len(g.Items), g.Active).FontSize(12).TextColor(t.TextMuted)
			ui.Spacer(c)
			if !g.Items[0].CreatedAt.IsZero() {
				ui.Text(c, weaknessTimeText(g.Items[0].CreatedAt)).FontSize(12).TextColor(t.TextMuted)
			}
		})
		ui.Divider(c)
		for _, w := range g.Items {
			s.weaknessCard(c, w)
		}
	})
}

// weaknessCard 渲染单条盲区：左侧强调边条 + 信息区 + 右侧复测或归档状态。
func (s *AppState) weaknessCard(c *ui.Context, w memory.Weakness) {
	t := c.Theme()

	edge := t.Warning
	switch w.Status {
	case memory.WeaknessResolved:
		edge = t.Success
	case memory.WeaknessArchived:
		edge = t.Border
	}

	ui.Row(c).Gap(10).AlignItems(ui.Stretch).Children(func() {
		// 状态强调边条
		ui.Box(c).Width(3).Shrink(0).Radius(2).Background(edge)

		ui.Row(c).Grow(1).MinWidth(0).Gap(12).AlignItems(ui.Center).
			Padding(12, 14).Background(t.Surface).Border(1, t.Border).Radius(t.Radius).
			Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
					// 徽章行：学科 / 触发原因 / 提示等级 / 状态
					ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
						subject := strings.TrimSpace(w.Subject)
						if subject == "" {
							subject = "未分类"
						}
						ui.Badge(c, subject)
						ui.Badge(c, weaknessReasonLabel(w.Reason))
						if w.HintLevelUsed > 0 {
							ui.Badge(c, "提示 L"+strconv.Itoa(w.HintLevelUsed))
						}
						if w.GaveUp {
							ui.Badge(c, "已放弃")
						}
						switch w.Status {
						case memory.WeaknessActive:
							weaknessChip(c, "待复测", t.Warning, t.Warning.Alpha(0.14))
						case memory.WeaknessArchived:
							weaknessChip(c, "已归档", t.TextMuted, t.TextMuted.Alpha(0.14))
						}
					})

					title := strings.TrimSpace(w.Title)
					if title == "" {
						title = "未命名盲区"
					}
					ui.Text(c, title).FontSize(15).Bold().MaxLines(2)

					if notes := strings.TrimSpace(w.Notes); notes != "" {
						ui.Text(c, "备注："+notes).FontSize(13).TextColor(t.TextMuted).MaxLines(3)
					}

					if goal := strings.TrimSpace(w.NextVerifyGoal); goal != "" {
						ui.Text(c, "下次验证："+goal).FontSize(12).TextColor(t.TextMuted).MaxLines(2)
					}

					if w.PersonalArchived {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							weaknessChip(c, "已个人归档", t.TextMuted, t.TextMuted.Alpha(0.14))
						})
					}

					meta := "创建于 " + weaknessTimeText(w.CreatedAt) +
						" · 会话 " + weaknessShortID(w.SessionID) +
						" · 资料 " + weaknessShortID(w.SourceID)
					ui.Text(c, meta).FontSize(12).TextColor(t.TextMuted)
				})

				// 右侧：活跃盲区给主操作，已攻克归档给绿色徽章与解决时间
				switch w.Status {
				case memory.WeaknessActive:
					retest := ui.PrimaryButton(c, "专项复测").
						Tooltip("单开复测会话并自动出题，独立掌握后自动从清单归档。").
						Disabled(s.Busy)
					if retest.Clicked() {
						s.StartTargetRetestUnifiedAsync(w.ID)
					}
					archiveLabel := "个人归档"
					if w.PersonalArchived {
						archiveLabel = "取消个人归档"
					}
					archive := ui.Button(c, archiveLabel).
						Tooltip("仅个人整理，不改变客观成绩与复测要求").
						Disabled(s.Busy)
					if archive.Clicked() {
						s.SetWeaknessPersonalArchivedAsync(w.ID, !w.PersonalArchived)
					}
				case memory.WeaknessResolved:
					ui.Column(c).Gap(4).AlignItems(ui.End).Shrink(0).Children(func() {
						weaknessChip(c, "已独立掌握", t.Success, t.Success.Alpha(0.14))
						resolvedAt := "解决时间未记录"
						if w.ResolvedAt != nil {
							resolvedAt = "解决于 " + weaknessTimeText(*w.ResolvedAt)
						}
						ui.Text(c, resolvedAt).FontSize(12).TextColor(t.TextMuted)
						if strings.TrimSpace(w.ResolvedSessionID) != "" {
							ui.Text(c, "复测会话 "+weaknessShortID(w.ResolvedSessionID)).
								FontSize(12).TextColor(t.TextMuted)
						}
					})
				default:
					ui.Column(c).Gap(4).AlignItems(ui.End).Shrink(0).Children(func() {
						weaknessChip(c, "已归档", t.TextMuted, t.TextMuted.Alpha(0.14))
						ui.Text(c, "更新于 "+weaknessTimeText(w.UpdatedAt)).FontSize(12).TextColor(t.TextMuted)
					})
				}
			})
	})
}

// weaknessEmptyState 渲染空态：没有待复测盲区时的鼓励提示与回到工作台的入口。
func (s *AppState) weaknessEmptyState(c *ui.Context) {
	t := c.Theme()

	headline := "当前没有待复测的盲区"
	detail := "保持这个节奏：回到学习工作台继续考察新考点，遇到卡壳的知识点会自动沉淀到这里。"
	if strings.TrimSpace(s.SelectedWeakSubject) != "" {
		headline = "该学科下没有待复测的盲区"
		detail = "可以切换到其他学科，或回到学习工作台继续练习。"
	}
	if s.ShowResolvedWeaknesses {
		headline = "还没有任何盲区记录"
		detail = "在「学习工作台」作答时，用过提示、评分未达标或主动放弃的考点会自动记入盲区。"
	}

	ui.Column(c).Fill().Center().Gap(10).Padding(32).Children(func() {
		ui.Text(c, headline).FontSize(18).Bold()
		ui.Text(c, detail).FontSize(13).TextColor(t.TextMuted).TextAlign(ui.Center)
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			if ui.PrimaryButton(c, "回到学习工作台").Clicked() {
				s.ActiveTab = TabWorkbench
			}
			if strings.TrimSpace(s.SelectedWeakSubject) != "" {
				if ui.Button(c, "查看全部学科").Clicked() {
					s.SelectedWeakSubject = ""
					s.RefreshWeaknesses()
				}
			} else if !s.ShowResolvedWeaknesses {
				if ui.Button(c, "查看已攻克历史归档").Clicked() {
					s.ShowResolvedWeaknesses = true
					s.RefreshWeaknesses()
				}
			}
		})
	})
}
