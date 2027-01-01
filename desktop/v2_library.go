package main

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/Aporis/core/memory"
	uisystem "github.com/xiaomai1011/Aporis/desktop/ui_system"
)

// viewLibrary renders View 3 ("细知识库 · 原子卡") from aporis-v2-apple-minimal-mockup.html:
// 268px searchable card column with ONLY 6px semantic status dots + 40ic strict 4-layer reader,
// honest discrete evidence (zero fake percentages), inline editing, [[wikilink]] navigation,
// Obsidian Markdown opening, and 1-click "考考我".
func (s *AppState) viewLibrary(c *ui.Context, p uisystem.Palette) {
	ui.Row(c).Fill().Gap(8).Children(func() {
		ui.Box(c).Width(272).Shrink(0).FillHeight().Children(func() {
			floatingSheet(c, p, true).Children(func() {
				s.viewLibraryList(c, p)
			})
		})
		ui.Box(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
			floatingSheet(c, p, false).Children(func() {
				s.viewLibraryReader(c, p)
			})
		})
	})
}

func (s *AppState) viewLibraryList(c *ui.Context, p uisystem.Palette) {
	ui.Column(c).Fill().Padding(14, 12, 12, 12).Gap(10).Children(func() {
		// Search pill
		ui.Row(c).FillWidth().Height(34).Padding(0, 11).Radius(uisystem.Radii().Pill).
			Background(p.Flat).Gap(7).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, uisystem.IconSearch).Size(13.5, 13.5).TextColor(p.Faint)
			prev := s.ConceptQuery
			ui.TextInput(c, &s.ConceptQuery).Grow(1).Background(ui.Transparent).
				Placeholder("搜索概念、比喻或易错点…")
			if s.ConceptQuery != prev {
				s.RefreshConceptCards()
			}
		})

		// Flat segmented filter: 全部 / 待巩固 / 已过关
		uisystem.FlatSegmented(c, p, []uisystem.SegmentOption{
			{ID: "all", Label: "全部"},
			{ID: "needs_review", Label: "待巩固"},
			{ID: "verified", Label: "已过关"},
		}, s.ConceptFilter, func(id string) {
			s.ConceptFilter = id
			s.RefreshConceptCards()
		}, "kb-filter")

		// Concept card list
		ui.Scroll(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				if len(s.ConceptCards) == 0 {
					ui.Column(c).FillWidth().Padding(18, 10).Gap(6).Children(func() {
						ui.Text(c, "知识库还是空的").FontSize(13.5).FontWeight(600).TextColor(p.Fg)
						ui.Text(c, "在书桌里自由聊几轮，系统会在后台静默提炼原子概念卡并同步到本地 Markdown，全程零弹窗打扰。").
							FontSize(12).TextColor(p.Faint)
					})
					return
				}
				for _, card := range s.ConceptCards {
					s.viewLibraryItem(c, p, card)
				}
			})
		})
	})
}

func (s *AppState) viewLibraryItem(c *ui.Context, p uisystem.Palette, card memory.ConceptCard) {
	active := card.ID == s.SelectedCardID
	row := ui.Column(c).Key("kb-"+card.ID).FillWidth().Padding(11, 12).Radius(uisystem.Radii().Card).
		Gap(4).Cursor(ui.CursorPointer)
	if active {
		row.Background(p.FlatHover)
	} else if row.Hovered() {
		row.Background(p.Flat)
	}
	id := card.ID
	row.OnClick(func() { s.SelectConceptCard(id) })
	row.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
			ui.Text(c, card.CanonicalName).FontSize(13.5).FontWeight(600).TextColor(p.Fg).SingleLine()
			uisystem.StatusDot(c, p, conceptDotKind(card), 6)
		})
		ui.Text(c, conceptCardSubtitle(card)).FontSize(11.5).TextColor(p.Faint).SingleLine()
	})
}

func (s *AppState) viewLibraryReader(c *ui.Context, p uisystem.Palette) {
	if s.SelectedCard == nil {
		ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Padding(32).Gap(10).Children(func() {
			ui.Text(c, "前台轻松聊，后台精雕细琢").FontSize(17).FontWeight(600).TextColor(p.Fg)
			ui.Text(c, "这里会按「核心与边界 / 我自己的理解 / 易错点 / 关联概念」四层结构自动归并你的长期知识资产。").
				FontSize(13).TextColor(p.Fg2)
		})
		return
	}

	card := *s.SelectedCard
	ui.Scroll(c).Fill().Padding(26, 36).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(640).Gap(22).Children(func() {
			// Header + ONE Primary CTA ("考考我")
			ui.Row(c).FillWidth().AlignItems(ui.Start).Justify(ui.SpaceBetween).Gap(14).Children(func() {
				ui.Column(c).Grow(1).Gap(5).Children(func() {
					ui.Text(c, card.CanonicalName).FontSize(20).FontWeight(600).TextColor(p.Fg)
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						uisystem.StatusDot(c, p, conceptDotKind(card), 6)
						ui.Text(c, conceptHonestStatus(card)).FontSize(12).TextColor(p.Faint)
					})
				})
				if !s.CardEditing {
					if uisystem.PrimaryFlatButton(c, p, "考考我", nil, "kb-quiz-btn").Clicked() {
						s.StartQuizForConcept(card.ID, card.CanonicalName, "quick")
					}
				}
			})

			if s.CardEditing {
				s.viewLibraryCardEditor(c, p)
				return
			}

			// Layer 1: 核心与边界（含精准出处）
			ui.Column(c).FillWidth().Gap(7).Children(func() {
				srcLabel := "核心与边界"
				if summary := conceptSourcesSummary(card); summary != "" {
					srcLabel += " · " + summary
				}
				ui.Text(c, srcLabel).FontSize(11.5).FontWeight(600).TextColor(p.Faint)
				if card.CoreSummary != "" {
					ui.Text(c, card.CoreSummary).FontSize(13.5).TextColor(p.Fg)
				}
				for _, b := range card.Boundaries {
					ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
						ui.Text(c, "·").FontSize(13.5).TextColor(p.Faint)
						ui.Text(c, b).FontSize(13).TextColor(p.Fg2)
					})
				}
			})

			// Layer 2: 我自己的理解（独立手记质感，忠实留存学生原话）
			ui.Column(c).FillWidth().Gap(7).Children(func() {
				ui.Text(c, "我自己的理解").FontSize(11.5).FontWeight(600).TextColor(p.Faint)
				if len(card.UserInsights) == 0 {
					ui.Box(c).FillWidth().Radius(14).Background(p.Flat).Padding(12, 15).Children(func() {
						ui.Text(c, "还没有记录你的原话比喻——在书桌用大白话复述一遍，会自动留存在这里。").
							FontSize(13).TextColor(p.Faint)
					})
				} else {
					for _, ins := range card.UserInsights {
						ui.Row(c).FillWidth().Radius(14).Background(p.Flat).Padding(12, 15).Gap(10).Children(func() {
							ui.Box(c).Width(2).FillHeight().Radius(1).Background(p.Tech.Alpha(0.55)).Shrink(0)
							ui.Text(c, "“"+strings.Trim(ins.Text, "“”\" ")+"”").FontSize(13.5).TextColor(p.Fg)
						})
					}
				}
			})

			// Layer 3: 踩过的具体坑与易混点
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				ui.Text(c, "踩过的具体坑与易混点").FontSize(11.5).FontWeight(600).TextColor(p.Faint)
				if len(card.Pitfalls) == 0 {
					ui.Text(c, "暂无易错点记录。").FontSize(13).TextColor(p.Faint)
				} else {
					for _, pit := range card.Pitfalls {
						ui.Row(c).FillWidth().Gap(9).AlignItems(ui.Start).Children(func() {
							dk := uisystem.DotWarn
							suffix := ""
							if pit.Resolved {
								dk = uisystem.DotOk
								if pit.ResolvedAt != "" {
									suffix = fmt.Sprintf("（%s 已攻克）", pit.ResolvedAt)
								} else {
									suffix = "（已攻克）"
								}
							}
							ui.Box(c).Padding(6, 0, 0, 0).Children(func() {
								uisystem.StatusDot(c, p, dk, 6)
							})
							ui.Text(c, pit.Description+suffix).FontSize(13.5).TextColor(p.Fg)
						})
					}
				}
			})

			// Layer 4: 关联概念（[[双链]] 可互跳）
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				ui.Text(c, "关联概念").FontSize(11.5).FontWeight(600).TextColor(p.Faint)
				if len(s.SelectedLinks) == 0 {
					ui.Text(c, "讨论更多相关主题后，系统会自动串联前置与易混双链。").FontSize(12.5).TextColor(p.Faint)
				} else {
					ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
						seen := map[string]bool{}
						for _, lk := range s.SelectedLinks {
							targetID := lk.ToCardID
							if targetID == card.ID {
								targetID = lk.FromCardID
							}
							if targetID == "" || seen[targetID] {
								continue
							}
							seen[targetID] = true
							name := s.resolveConceptName(targetID)
							tid := targetID
							if uisystem.FlatButton(c, p, "[["+name+"]]", nil, false, "link-"+tid).Clicked() {
								s.SelectConceptCard(tid)
							}
						}
					})
				}
			})

			// User Sovereignty Actions (edits/removals NEVER mutate session transcripts)
			ui.Row(c).FillWidth().Gap(8).Padding(6, 0, 0, 0).AlignItems(ui.Center).Children(func() {
				if uisystem.FlatButton(c, p, "编辑卡片", uisystem.IconEdit, false, "kb-edit").Clicked() {
					s.BeginEditSelectedCard()
				}
				if card.MarkdownPath != "" {
					if uisystem.FlatGhostButton(c, p, "打开本地 Markdown", uisystem.IconExternal, "kb-open-md").Clicked() {
						s.OpenSelectedCardMarkdown()
					}
				}
				ui.Spacer(c)
				if uisystem.FlatGhostButton(c, p, "移出知识库", uisystem.IconTrash, "kb-remove").Clicked() {
					s.DeleteSelectedCard()
				}
			})

			if s.ToastNotice != "" {
				ui.Text(c, s.ToastNotice).FontSize(12).TextColor(p.Faint)
			}
		})
	})
}

func (s *AppState) viewLibraryCardEditor(c *ui.Context, p uisystem.Palette) {
	ui.Column(c).FillWidth().Gap(14).Children(func() {
		ui.Text(c, "直接修正卡片内容会立即同步到本地 Obsidian Markdown，且永不篡改原始对话记录。").
			FontSize(12).TextColor(p.Faint)

		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, "课程分类").FontSize(11.5).FontWeight(600).TextColor(p.Faint)
			ui.TextInput(c, &s.EditCourse).FillWidth().Height(36).Radius(10).Background(p.Card).Border(1, p.Border)
		})
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, "核心与边界（摘要）").FontSize(11.5).FontWeight(600).TextColor(p.Faint)
			ui.TextArea(c, &s.EditCore).FillWidth().Height(84).Radius(12).Background(p.Card).Border(1, p.Border)
		})
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, "适用前提与约束（每行一条）").FontSize(11.5).FontWeight(600).TextColor(p.Faint)
			ui.TextArea(c, &s.EditBoundaries).FillWidth().Height(68).Radius(12).Background(p.Card).Border(1, p.Border)
		})
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, "我自己的理解（每行一条）").FontSize(11.5).FontWeight(600).TextColor(p.Faint)
			ui.TextArea(c, &s.EditInsights).FillWidth().Height(72).Radius(12).Background(p.Card).Border(1, p.Border)
		})
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, "踩过的具体坑与易混点（每行一条）").FontSize(11.5).FontWeight(600).TextColor(p.Faint)
			ui.TextArea(c, &s.EditPitfalls).FillWidth().Height(72).Radius(12).Background(p.Card).Border(1, p.Border)
		})

		ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
			if uisystem.FlatButton(c, p, "取消", nil, false, "kb-cancel-edit").Clicked() {
				s.CardEditing = false
			}
			if uisystem.PrimaryFlatButton(c, p, "保存修改", uisystem.IconCheck, "kb-save-edit").Clicked() {
				s.SaveEditedCard()
			}
		})
	})
}

func (s *AppState) resolveConceptName(cardID string) string {
	for _, c := range s.ConceptCards {
		if c.ID == cardID {
			return c.CanonicalName
		}
	}
	if s.harness != nil {
		if c, _, err := s.harness.GetConceptCardWithLinks(cardID); err == nil && c.CanonicalName != "" {
			return c.CanonicalName
		}
	}
	return cardID
}

func conceptDotKind(c memory.ConceptCard) uisystem.DotKind {
	if c.HasActivePitfall() {
		return uisystem.DotWarn
	}
	if c.EvidenceLevel == memory.EvidenceVerifiedIndependent {
		return uisystem.DotOk
	}
	return uisystem.DotMuted
}

func conceptCardSubtitle(c memory.ConceptCard) string {
	course := strings.TrimSpace(c.Course)
	if course == "" {
		course = "通用"
	}
	if c.EvidenceLevel == memory.EvidenceVerifiedIndependent && c.LastVerifiedAt != "" {
		return fmt.Sprintf("%s · %s 独立过关", course, c.LastVerifiedAt)
	}
	if n := c.MergedSessionCount(); n > 1 {
		return fmt.Sprintf("%s · 归并自 %d 次会话", course, n)
	}
	if c.EvidenceLevel == memory.EvidenceParaphrased {
		return course + " · 自己复述过"
	}
	return course + " · 已接触"
}

func conceptHonestStatus(c memory.ConceptCard) string {
	var parts []string
	switch c.EvidenceLevel {
	case memory.EvidenceVerifiedIndependent:
		if c.LastVerifiedAt != "" {
			parts = append(parts, fmt.Sprintf("独立过关（%s）", c.LastVerifiedAt))
		} else {
			parts = append(parts, "独立过关")
		}
	case memory.EvidenceParaphrased:
		parts = append(parts, "自己复述过 · 尚未独立做题")
	default:
		parts = append(parts, "已接触")
	}
	if c.HasActivePitfall() {
		parts = append(parts, "有待巩固易错点")
	}
	return strings.Join(parts, " · ")
}

func conceptSourcesSummary(c memory.ConceptCard) string {
	var out []string
	for _, src := range c.Sources {
		if src.FileName != "" {
			if src.PageRange != "" {
				out = append(out, src.FileName+" "+src.PageRange)
			} else {
				out = append(out, src.FileName)
			}
		} else if src.URL != "" {
			out = append(out, src.URL)
		} else if src.Note != "" {
			out = append(out, src.Note)
		}
		if len(out) >= 2 {
			break
		}
	}
	return strings.Join(out, " · ")
}
