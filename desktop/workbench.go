package main

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

// wbChatScroll 是对话流的滚动位置：用户没有上翻时始终跟随最新消息。
// 它是视图自有的 UI 状态，不进入 AppState（controller.go 不允许改动）。
var wbChatScroll ui.ScrollState

// wbDarkTheme 与 wbLightTheme 缓存工作台使用的两套主题，
// 避免每帧重建主题对象。
var (
	wbDarkTheme  *ui.Theme
	wbLightTheme *ui.Theme
)

func wbTheme(dark bool) *ui.Theme {
	if dark {
		if wbDarkTheme == nil {
			wbDarkTheme = aporisTheme(true)
		}
		return wbDarkTheme
	}
	if wbLightTheme == nil {
		wbLightTheme = aporisTheme(false)
	}
	return wbLightTheme
}

// viewWorkbench 渲染「学习工作台」三栏页面：
// 左栏资料与考点清单，中栏原文与素材区 + 自由追问，右栏受控问答 + Harness 透视。
func (s *AppState) viewWorkbench(c *ui.Context) {
	// 兜底：即使外壳没有设置主题，工作台也使用 Aporis 主题（修复深色主按钮对比度）。
	c.SetTheme(wbTheme(s.Cfg.DarkMode))
	t := c.Theme()

	root := ui.Row(c).Fill().Gap(12).Padding(12).AlignItems(ui.Stretch)
	if files := root.DroppedFiles(); len(files) > 0 && !s.Busy {
		s.ImportFileAsync(files[0])
	}
	dragOver := root.FileDragOver()
	root.Children(func() {
		s.wbSourcesColumn(c, t)
		s.wbMaterialColumn(c, t, dragOver)
		s.wbDialogColumn(c, t)
	})
}

// ---------- 极简视觉辅助（仅本文件使用） ----------

// wbMuted 是一行弱化的次要文字。
func wbMuted(c *ui.Context, t *ui.Theme, text string) ui.Element {
	return ui.Text(c, text).FontSize(12).TextColor(t.TextMuted)
}

// wbDot 是一个纯色圆点，用于状态指示。
func wbDot(c *ui.Context, color ui.Color, size float32) ui.Element {
	return ui.Box(c).Size(size, size).Radius(size / 2).Background(color).Shrink(0)
}

// wbPill 是带语义色底的胶囊标签。
func wbPill(c *ui.Context, text string, color ui.Color) ui.Element {
	return ui.Badge(c, text).Background(color.Alpha(0.14)).TextColor(color)
}

// wbTimeLabel 从 "2006-01-02 15:04:05" 中取出时分秒。
func wbTimeLabel(ts string) string {
	if len(ts) >= 8 {
		return ts[len(ts)-8:]
	}
	return ts
}

// wbBubble 是一张对话气泡卡片：左侧 3px 角色色条、角色标题、徽章与正文。
func wbBubble(c *ui.Context, t *ui.Theme, key, role, title, badge, timestamp string, body func()) {
	accent := aporisRoleColor(t, role)
	card := ui.Row(c).Key(key).FillWidth().Radius(t.Radius).Clip().
		Border(1, t.Border).Background(aporisRoleBackground(t, role))
	card.Children(func() {
		ui.Box(c).Width(3).FillHeight().Background(accent).Shrink(0)
		ui.Column(c).Grow(1).Padding(10, 12).Gap(6).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, aporisRoleLabel(role)).FontSize(12).Bold().TextColor(accent)
				ui.Text(c, title).FontSize(13).Bold().Grow(1).SingleLine()
				if badge != "" {
					wbPill(c, badge, accent)
				}
			})
			body()
			if timestamp != "" {
				ui.Text(c, timestamp).FontSize(11).TextColor(t.TextMuted)
			}
		})
	})
}

// ---------- 左栏：资料与考点清单 ----------

func (s *AppState) wbSourcesColumn(c *ui.Context, t *ui.Theme) {
	mastered, weakness, untested, total := s.KPProgress()

	ui.Column(c).Width(280).Shrink(0).Padding(12).Gap(12).
		Radius(t.Radius).Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "资料与考点").Bold().FontSize(15).Grow(1)
			ui.Textf(c, "%d 份资料", len(s.Sources)).FontSize(12).TextColor(t.TextMuted)
		})

		// 顶部动作区
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			if ui.PrimaryButton(c, "导入文件").FillWidth().Disabled(s.Busy).Clicked() {
				s.OpenImportFileDialog()
			}
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				if ui.Button(c, "粘贴截图").Grow(1).Disabled(s.Busy).Clicked() {
					s.PasteClipboardImageAsync()
				}
				if ui.Button(c, "载入示例").Grow(1).Disabled(s.Busy).Clicked() {
					s.LoadSampleMaterialAsync()
				}
			})
		})

		// 资料切换区
		if len(s.Sources) > 0 {
			ui.Scroll(c).FillWidth().MaxHeight(132).Gap(2).Children(func() {
				for _, src := range s.Sources {
					selected := src.ID == s.SelectedSourceID
					row := ui.Row(c).Key("src:"+src.ID).FillWidth().Padding(7, 9).Gap(8).
						Radius(6).Cursor(ui.CursorPointer).
						OnClick(func() { s.SelectSource(src.ID) })
					switch {
					case selected:
						row.Background(t.SurfacePressed)
					case row.Hovered():
						row.Background(t.SurfaceHover)
					}
					row.Children(func() {
						ui.Text(c, src.Title).FontSize(13).Grow(1).SingleLine()
						ui.Badge(c, aporisSourceTypeLabel(src.SourceType))
					})
				}
			})
		}

		// 掌握进度
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				wbMuted(c, t, "掌握进度").Grow(1)
				pct := 0
				if total > 0 {
					pct = mastered * 100 / total
				}
				ui.Textf(c, "%d%%", pct).FontSize(12).TextColor(t.TextMuted)
			})
			ratio := 0.0
			if total > 0 {
				ratio = float64(mastered) / float64(total)
			}
			ui.Progress(c, ratio).FillWidth().TextColor(t.Success)
			ui.Textf(c, "已掌握 %d · 盲区 %d · 未测 %d", mastered, weakness, untested).
				FontSize(12).TextColor(t.TextMuted)
		})

		// 考点列表
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			wbMuted(c, t, "考点清单").Grow(1)
			ui.Textf(c, "%d 个", total).FontSize(12).TextColor(t.TextMuted)
		})
		ui.Scroll(c).Grow(1).FillWidth().Gap(8).Children(func() {
			for _, kp := range s.KnowledgePoints {
				s.wbKPCard(c, t, kp)
			}
			if len(s.KnowledgePoints) == 0 {
				wbMuted(c, t, "当前资料暂无考点，可手动新增。")
			}
		})

		// 手动新增考点
		addLabel := "+ 手动新增考点"
		if s.ShowAddKP {
			addLabel = "收起新增考点"
		}
		if ui.Button(c, addLabel).FillWidth().Disabled(s.SelectedSourceID == "").Clicked() {
			s.ShowAddKP = !s.ShowAddKP
		}
		if s.ShowAddKP {
			ui.Column(c).FillWidth().Padding(10).Gap(8).Radius(t.Radius).
				Background(t.Background).Border(1, t.Border).Children(func() {
				ui.TextInput(c, &s.NewKPTitle).Placeholder("考点标题（必填）").FillWidth()
				ui.TextInput(c, &s.NewKPSummary).Placeholder("一句话摘要（可选）").FillWidth()
				ui.TextInput(c, &s.NewKPLocator).Placeholder("出处定位（如 第 3 节 / 第 12 行）").FillWidth()
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					canAdd := !s.Busy && strings.TrimSpace(s.NewKPTitle) != ""
					if ui.PrimaryButton(c, "确认新增").Grow(1).Disabled(!canAdd).Clicked() {
						s.AddManualKP(s.NewKPTitle, s.NewKPSummary, s.NewKPLocator)
					}
					if ui.Button(c, "取消").Grow(1).Clicked() {
						s.ShowAddKP = false
					}
				})
			})
		}
	})
}

// wbKPCard 渲染一张考点卡片：状态色点、标题、出处定位、状态徽章与启用勾选框。
func (s *AppState) wbKPCard(c *ui.Context, t *ui.Theme, kp memory.KnowledgePoint) {
	selected := kp.ID == s.SelectedKPID
	statusColor := statusBadgeColor(t, kp.Status)

	card := ui.Column(c).Key("kp:" + kp.ID).FillWidth().Padding(10).Gap(6).Radius(t.Radius).
		Cursor(ui.CursorPointer).OnClick(func() { s.SelectKP(kp.ID) })
	border, bg := t.Border, t.Surface
	switch {
	case selected:
		border, bg = t.Accent, t.SurfaceHover
	case card.Hovered():
		bg = t.SurfaceHover
	}
	card.Border(1, border).Background(bg)
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Box(c).Height(20).Shrink(0).Justify(ui.Center).Children(func() {
				wbDot(c, statusColor, 8)
			})
			title := ui.Text(c, kp.Title).Bold().FontSize(13).Grow(1).MaxLines(2)
			if !kp.Enabled {
				title.TextColor(t.TextMuted)
			}
		})
		if strings.TrimSpace(kp.SourceLocator) != "" {
			ui.Text(c, kp.SourceLocator).FontSize(12).TextColor(t.TextMuted).SingleLine()
		}
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			wbPill(c, s.StatusLabel(kp.Status), statusColor)
			ui.Spacer(c)
			enabled := kp.Enabled
			if cb := ui.Checkbox(c, &enabled, "启用"); cb.Changed() {
				s.ToggleKPEnabled(kp.ID, enabled)
			}
		})
	})
}

// ---------- 中栏：原文与素材区 + 自由追问 ----------

func (s *AppState) wbMaterialColumn(c *ui.Context, t *ui.Theme, dragOver bool) {
	src, hasSrc := s.SelectedSource()
	kp, hasKP := s.SelectedKP()
	hasText := s.SourceEditor != nil && s.SourceEditor.Buffer != nil && s.SourceEditor.Buffer.Len() > 0

	ui.Column(c).Grow(1.1).Padding(12).Gap(10).
		Radius(t.Radius).Background(t.Surface).Border(1, t.Border).Children(func() {
		// 顶部标题栏
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
			ui.Column(c).Grow(1).Gap(5).Children(func() {
				title := "尚未导入资料"
				if hasSrc {
					title = src.Title
				}
				ui.Text(c, title).Bold().FontSize(16).SingleLine()
				if hasSrc {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Badge(c, aporisSourceTypeLabel(src.SourceType))
						if strings.TrimSpace(src.Subject) != "" {
							ui.Badge(c, src.Subject)
						}
						if hasKP && strings.TrimSpace(kp.SourceLocator) != "" {
							ui.Text(c, kp.SourceLocator).FontSize(12).TextColor(t.TextMuted).Grow(1).SingleLine()
						}
					})
				}
			})
			if hasKP {
				manualLabel := "人工改判"
				if s.ShowManualModal {
					manualLabel = "收起改判"
				}
				if ui.Button(c, manualLabel).Clicked() {
					s.ShowManualModal = !s.ShowManualModal
				}
			}
		})

		// PDF 切换与翻页独立工具条：放在标题行下方，避免挤压资料标题宽度。
		if s.PDFFileAvailable {
			pdfMode := s.PDFViewMode != "text"
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				// 「原课件 PDF」：当前就是 PDF 视图时高亮。
				if pdfMode {
					if ui.PrimaryButton(c, "原课件 PDF").Clicked() {
						s.SetPDFViewMode("pdf")
					}
				} else if ui.Button(c, "原课件 PDF").Clicked() {
					s.SetPDFViewMode("pdf")
				}
				// 「提取文本」：当前就是文本视图时高亮。
				if pdfMode {
					if ui.Button(c, "提取文本").Clicked() {
						s.SetPDFViewMode("text")
					}
				} else if ui.PrimaryButton(c, "提取文本").Clicked() {
					s.SetPDFViewMode("text")
				}
				ui.Spacer(c)
				// 紧凑翻页控件：只在 PDF 视图下出现。
				if pdfMode {
					if ui.Button(c, "‹").Disabled(s.PDFPage <= 1).Clicked() {
						s.JumpPDFPage(s.PDFPage - 1)
					}
					ui.Textf(c, "第 %d 页", s.PDFPage).FontSize(12).TextColor(t.TextMuted)
					if ui.Button(c, "›").Clicked() {
						s.JumpPDFPage(s.PDFPage + 1)
					}
				}
			})
		}

		// 内联人工改判条
		if hasKP && s.ShowManualModal {
			ui.Column(c).FillWidth().Padding(10).Gap(8).Radius(t.Radius).
				Background(t.Background).Border(1, t.Border).Children(func() {
				wbMuted(c, t, "人工改判会覆盖自动判定并留痕；请填写理由。")
				ui.TextInput(c, &s.ManualReason).Placeholder("改判理由（如：已在线下推导验证）").FillWidth()
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					if ui.Button(c, "标为手动掌握").Grow(1).Disabled(s.Busy).Clicked() {
						s.ManualOverrideKP(kp.ID, memory.StatusManualMastered, s.ManualReason)
					}
					if ui.Button(c, "标为手动盲区").Grow(1).Disabled(s.Busy).Clicked() {
						s.ManualOverrideKP(kp.ID, memory.StatusManualWeakness, s.ManualReason)
					}
					if ui.Button(c, "取消").Clicked() {
						s.ShowManualModal = false
					}
				})
			})
		}

		// 主预览区
		previewBorder := t.Border
		if dragOver {
			previewBorder = t.Accent
		}
		ui.Box(c).Grow(1).FillWidth().Radius(t.Radius).Clip().
			Border(1, previewBorder).Background(t.Background).Children(func() {
			switch {
			case s.PDFFileAvailable && s.PDFViewMode != "text" && s.PDFWebView != nil:
				// 原生内嵌 PDF：不构建该元素时 MyGo 会自动隐藏 WebView
				// （切到别的板块或切到「提取文本」）。
				ui.WebView(c, s.PDFWebView).Fill()
			case s.SourceImage != nil:
				ui.Image(c, s.SourceImage).Fit(ui.Contain).Fill()
			case hasText:
				editor.View(c, s.SourceEditor).Fill()
			default:
				s.wbEmptyMaterial(c, t, dragOver)
			}
		})
		if s.SourceImage != nil && strings.TrimSpace(s.SourceImageInfo) != "" {
			ui.Text(c, s.SourceImageInfo).FontSize(12).TextColor(t.TextMuted).SingleLine()
		}

		// 选中片段自由追问
		s.wbFreeAskCard(c, t)
	})
}

// wbEmptyMaterial 是没有任何资料时的空态引导卡片。
func (s *AppState) wbEmptyMaterial(c *ui.Context, t *ui.Theme, dragOver bool) {
	ui.Column(c).Fill().Padding(24).Gap(12).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(56, 56).Radius(16).Background(t.Accent.Alpha(0.14)).
			Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "＋").FontSize(26).Bold().TextColor(t.Accent)
		})
		headline := "把学习资料拖进来，开始闯关"
		headlineColor := t.Text
		if dragOver {
			headline, headlineColor = "松开鼠标即可导入", t.Accent
		} else if len(s.Sources) > 0 {
			headline = "当前资料没有可预览的原文"
		}
		ui.Text(c, headline).Bold().FontSize(16).TextColor(headlineColor)
		ui.Text(c, "支持 Markdown / TXT / PDF / 代码与截图；导入后自动抽取考点、评分细则与速查卡。").
			FontSize(13).TextColor(t.TextMuted)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if ui.PrimaryButton(c, "导入本地文件").Disabled(s.Busy).Clicked() {
				s.OpenImportFileDialog()
			}
			if ui.Button(c, "一键载入示例资料").Disabled(s.Busy).Clicked() {
				s.LoadSampleMaterialAsync()
			}
		})
	})
}

// wbFreeAskCard 是「选中片段自由追问」紧凑卡片。
func (s *AppState) wbFreeAskCard(c *ui.Context, t *ui.Theme) {
	selection := strings.TrimSpace(s.SelectedEditorText())

	ui.Column(c).FillWidth().Padding(10).Gap(8).Radius(t.Radius).
		Background(t.Background).Border(1, t.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "选中片段自由追问").Bold().FontSize(13).Grow(1)
			if selection != "" {
				ui.Textf(c, "已选中原文片段 %d 字", utf8.RuneCountInString(selection)).
					FontSize(12).TextColor(t.Success)
			} else {
				wbMuted(c, t, "未选中片段 · 可手动填写")
			}
		})
		ui.TextInput(c, &s.FreeAskExcerpt).Placeholder("追问片段（留空则使用原文选中内容）").FillWidth()
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			question := ui.TextInput(c, &s.FreeAskQuestion).Placeholder("针对该片段提问…").Grow(1)
			ask := ui.Button(c, "自由追问").Disabled(s.Busy)
			if ask.Clicked() || question.Submitted() {
				s.FreeAskAsync()
			}
			if ui.Button(c, "收进盲区").Disabled(s.Busy).Clicked() {
				s.SaveFreeAskWeaknessAsync()
			}
		})
	})
}

// ---------- 右栏：受控问答区 + 折叠「Harness 透视」 ----------

func (s *AppState) wbDialogColumn(c *ui.Context, t *ui.Theme) {
	kp, hasKP := s.SelectedKP()
	locked := s.Busy || s.SelectedKPID == ""

	ui.Column(c).Grow(1.15).Padding(12).Gap(10).
		Radius(t.Radius).Background(t.Surface).Border(1, t.Border).Children(func() {
		// 顶部栏
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Column(c).Grow(1).Gap(5).Children(func() {
				title := "未选择考点"
				if hasKP {
					title = kp.Title
				}
				ui.Text(c, title).Bold().FontSize(15).MaxLines(2)
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					switch {
					case s.Busy:
						dot := ui.Box(c).Size(8, 8).Radius(4).Background(t.Accent).Shrink(0)
						dot.Opacity(0.4 + 0.6*dot.Loop("pulse", 900*time.Millisecond, ui.Bounce(ui.EaseInOut)))
						ui.Text(c, s.BusyLabel).FontSize(12).TextColor(t.Accent)
					case !hasKP:
						wbMuted(c, t, "先在左侧选择一个考点")
					case s.CurrentHintLevel > 0:
						wbPill(c, fmt.Sprintf("已用 L%d 提示 · 本次将入盲区", s.CurrentHintLevel), t.Warning)
					default:
						wbPill(c, "独立作答", t.Success)
					}
				})
			})
			if ui.Button(c, "出题/换题").Disabled(locked).Clicked() {
				s.AskQuestionAsync()
			}
			traceLabel := "Harness 透视"
			if s.ShowTrace {
				traceLabel = "收起透视"
			}
			if ui.Button(c, traceLabel).Clicked() {
				s.ShowTrace = !s.ShowTrace
			}
		})

		// 折叠透视面板
		if s.ShowTrace {
			bg, fg := wbTraceColors(t)
			ui.Scroll(c).FillWidth().MaxHeight(180).Padding(10).Radius(t.Radius).
				Border(1, t.Border).Background(bg).Children(func() {
				trace := s.LatestTraceText()
				if strings.TrimSpace(trace) == "" {
					ui.Text(c, "暂无透视记录：出题、提示或作答后，这里会显示上下文分区 Token、Rubric 命中与护栏重写轨迹。").
						FontSize(12).TextColor(fg)
				} else {
					ui.Text(c, trace).Font("monospace").FontSize(12).TextColor(fg)
				}
			})
		}

		// 对话流：没有消息时给出居中引导，否则渲染气泡流并在用户没有上翻时跟随最新消息。
		if len(s.Messages) == 0 && s.StreamingText == "" {
			ui.Column(c).Grow(1).FillWidth().Padding(20).Gap(8).
				Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "点击左侧考点，再点「出题/换题」开始闯关").Bold().FontSize(14)
				ui.Text(c, "先独立作答，再按需使用 L1/L2/L3 渐进提示；系统按隐藏 Rubric 客观判定掌握度。").
					FontSize(12).TextColor(t.TextMuted)
			})
		} else {
			if wbChatScroll.Y >= wbChatScroll.MaxY {
				wbChatScroll.Y = math.MaxFloat32
			}
			ui.Scroll(c).Grow(1).FillWidth().Gap(10).TrackScroll(&wbChatScroll).Children(func() {
				for i := range s.Messages {
					msg := &s.Messages[i]
					wbBubble(c, t, fmt.Sprintf("msg:%d:%s:%s", i, msg.Timestamp, msg.Role),
						msg.Role, msg.Title, msg.Badge, wbTimeLabel(msg.Timestamp), func() {
							markdown.View(c, msg.Body, &msg.MD)
						})
				}
				if s.StreamingText != "" {
					wbBubble(c, t, "msg:streaming", "tutor", "正在生成…", "流式", "", func() {
						markdown.Stream(c, s.StreamingText, &s.StreamingMD)
					})
				}
			})
		}

		// 渐进提示与逃生工具条
		ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
			hints := []struct {
				level int
				label string
			}{
				{1, "L1 定位提示"},
				{2, "L2 思路提示"},
				{3, "L3 关键一步"},
			}
			for _, h := range hints {
				btn := ui.Button(c, h.label).Disabled(locked)
				if s.CurrentHintLevel >= h.level {
					btn.TextColor(t.Warning)
				}
				if btn.Clicked() {
					s.RequestHintAsync(h.level)
				}
			}
			giveUp := ui.Button(c, "放弃看答案").Disabled(locked).
				Background(t.Danger.Alpha(0.12)).TextColor(t.Danger).Border(1, t.Danger.Alpha(0.4))
			if !locked && giveUp.Hovered() {
				giveUp.Background(t.Danger.Alpha(0.22))
			}
			if giveUp.Clicked() {
				s.GiveUpAsync()
			}
		})

		// 底部作答输入区
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.End).Children(func() {
			answer := ui.TextArea(c, &s.AnswerInput).
				Placeholder("输入你的理解与推导过程，系统将按隐藏 Rubric 客观判定…").
				Height(76).Grow(1)
			canSubmit := !locked && strings.TrimSpace(s.AnswerInput) != ""
			answer.OnShortcut(ui.Ctrl, ui.KeyEnter, func() {
				if !s.Busy && s.SelectedKPID != "" && strings.TrimSpace(s.AnswerInput) != "" {
					s.SubmitAnswerAsync()
				}
			})
			if ui.PrimaryButton(c, "提交作答").Disabled(!canSubmit).Clicked() {
				s.SubmitAnswerAsync()
			}
		})
	})
}

// wbTraceColors 返回「Harness 透视」面板的底色与文字色：始终是深色等宽风格。
func wbTraceColors(t *ui.Theme) (bg, fg ui.Color) {
	if t.Dark {
		return ui.Hex("#090C12"), ui.Hex("#C7D1E4")
	}
	return ui.Hex("#151923"), ui.Hex("#D5DCEA")
}
