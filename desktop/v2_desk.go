package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/xiaomai1011/Aporis/core/memory"
	uisystem "github.com/xiaomai1011/Aporis/desktop/ui_system"
)

// Smooth mouse-wheel scroll state preserving RC5's fix:
// NEVER overwrite deskChatScroll.Y on idle frames; only pin on explicit jump or
// content growth while already following the bottom.
type deskChatScrollSig struct {
	sessionID  string
	msgCount   int
	lastMsgID  string
	streamLen  int
	quizActive bool
	busy       bool
}

var (
	deskChatScroll     ui.ScrollState
	deskChatFollowEnd  bool = true
	deskChatJumpBottom bool = true
	deskChatLastMaxY   float32
	deskChatLastSig    deskChatScrollSig
	deskChatSigReady   bool
)

func deskResetChatScrollState() {
	deskChatScroll = ui.ScrollState{}
	deskChatFollowEnd = true
	deskChatJumpBottom = true
	deskChatLastMaxY = 0
	deskChatLastSig = deskChatScrollSig{}
	deskChatSigReady = false
}

func deskJumpChatToBottom() {
	deskChatFollowEnd = true
	deskChatJumpBottom = true
}

func (s *AppState) deskCurrentScrollSig() deskChatScrollSig {
	sig := deskChatScrollSig{
		sessionID:  s.activeSessionID(),
		msgCount:   len(s.Messages),
		streamLen:  len(s.StreamingText),
		quizActive: s.ActiveQuiz != nil,
		busy:       s.Busy,
	}
	if n := len(s.Messages); n > 0 {
		sig.lastMsgID = s.Messages[n-1].ID
	}
	return sig
}

func (s *AppState) deskSyncChatScroll() {
	const bottomTol float32 = 24
	sig := s.deskCurrentScrollSig()
	contentChanged := !deskChatSigReady || sig != deskChatLastSig
	maxYGrew := deskChatScroll.MaxY > deskChatLastMaxY+1

	if deskChatJumpBottom {
		deskChatScroll.Y = deskChatScroll.MaxY
		deskChatFollowEnd = true
		if deskChatScroll.MaxY > 0 || !contentChanged {
			deskChatJumpBottom = false
		}
	} else if (contentChanged || maxYGrew) && deskChatFollowEnd {
		deskChatScroll.Y = deskChatScroll.MaxY
	} else {
		deskChatFollowEnd = deskChatScroll.MaxY <= bottomTol || deskChatScroll.Y >= deskChatScroll.MaxY-bottomTol
	}

	deskChatLastSig = sig
	deskChatSigReady = true
	deskChatLastMaxY = deskChatScroll.MaxY
}

// viewDesk renders the primary "书桌" workspace as elevated 14px floating rounded sheets
// (Desk + collapsible single-WebView Studio) separated by an airy 8px frosted Mica channel.
func (s *AppState) viewDesk(c *ui.Context, p uisystem.Palette) {
	if s.RightOpen {
		ui.SplitPercent(c, &s.SplitPct,
			func() { s.viewDeskCenter(c, p) },
			func() { s.viewDeskStudio(c, p) },
		).SplitGap(8).SplitLimits(ui.SplitLimits{FirstMin: 400, SecondMin: 320}).Fill()
		return
	}
	// When right panel is closed (or in Zen Focus), keep one generous floating rounded sheet
	// with dialogue stream and composer centered cleanly at golden measure inside.
	floatingSheet(c, p, false).Children(func() {
		s.viewDeskTopbar(c, p)
		ui.Column(c).Grow(1).FillWidth().MinHeight(0).AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(760).Grow(1).MinHeight(0).Children(func() {
				s.viewDeskStream(c, p)
				s.viewDeskComposer(c, p)
			})
		})
	})
}

func (s *AppState) viewDeskCenter(c *ui.Context, p uisystem.Palette) {
	floatingSheet(c, p, false).Children(func() {
		s.viewDeskTopbar(c, p)
		s.viewDeskStream(c, p)
		s.viewDeskComposer(c, p)
	})
}

func (s *AppState) viewDeskTopbar(c *ui.Context, p uisystem.Palette) {
	phase := "学习对话"
	if s.ActiveQuiz != nil {
		phase = "按需检验中"
	} else if f := s.ActivePrimaryFile(); f != nil {
		phase = fmt.Sprintf("课件精读 · 第 %d 页", max(s.CurrentPage, 1))
	}
	ui.Row(c).FillWidth().Height(v2SheetBarHeight).Padding(0, 14, 0, 18).Gap(8).Shrink(0).
		BorderWidth(0, 0, 1, 0).BorderColor(sheetHeaderDivider(p)).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		// Left calm phase title (full session title lives once in the airy crown breadcrumb!)
		ui.Row(c).Gap(8).Grow(1).MinWidth(0).FillHeight().AlignItems(ui.Center).Children(func() {
			ui.Text(c, phase).FontSize(13).FontWeight(600).TextColor(p.Fg).SingleLine()
		})

		// Sleek 28px right workspace actions
		ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
			if s.ActivePrimaryFile() == nil {
				if uisystem.HeaderButton(c, p, "补挂课件", nil, false, "top-attach").Clicked() {
					s.OpenImportFileDialog(true)
				}
			}
			quizActive := s.ActiveQuiz != nil
			quizLabel := "考考我"
			if quizActive {
				quizLabel = "退出检验"
			}
			if uisystem.HeaderButton(c, p, quizLabel, nil, quizActive, "top-quiz").Clicked() {
				if quizActive {
					s.ExitQuiz()
				} else {
					s.StartQuizAsync("", s.QuizModeInput)
				}
			}
			if uisystem.HeaderIconButton(c, p, uisystem.IconFocus, "沉浸书房 (Ctrl+\\)", s.ZenFocus, "top-zen").Clicked() {
				s.ToggleZenFocus()
			}
			if uisystem.HeaderIconButton(c, p, uisystem.IconPanelRight, "原课件与动态讲义面板", s.RightOpen, "top-studio").Clicked() {
				s.RightOpen = !s.RightOpen
				if s.RightOpen {
					s.syncStudioState()
				}
			}
		})
	})
}

func (s *AppState) deskMarkdownOptions() *markdown.Options {
	if opts, ok := s.mdOpts.(*markdown.Options); ok && opts != nil && s.mdOptsDark == s.Cfg.DarkMode {
		return opts
	}
	opts := uisystem.NewMarkdownOptions(s.Cfg.DarkMode, uisystem.MarkdownCallbacks{
		OnLink: func(dest string) {
			if strings.HasPrefix(dest, "aporis://page/") {
				if page, err := strconv.Atoi(strings.TrimPrefix(dest, "aporis://page/")); err == nil && page > 0 {
					s.JumpToCitationPage(page, "")
				}
				return
			}
			if strings.HasPrefix(dest, "aporis://concept/") {
				cardID := strings.TrimPrefix(dest, "aporis://concept/")
				s.ActiveSpace = SpaceLibrary
				s.SelectConceptCard(cardID)
			}
		},
		OnHoverCite: func(dest string, hovering bool) {
			if strings.HasPrefix(dest, "aporis://page/") {
				if page, err := strconv.Atoi(strings.TrimPrefix(dest, "aporis://page/")); err == nil && page > 0 {
					s.HoverCitation(page, hovering)
				}
			}
		},
		PreviewExcerpt: func(dest string) (string, string, bool) {
			if strings.HasPrefix(dest, "aporis://page/") {
				if page, err := strconv.Atoi(strings.TrimPrefix(dest, "aporis://page/")); err == nil && page > 0 {
					return s.PageExcerpt(page)
				}
			}
			return "", "", false
		},
	})
	s.mdOpts = opts
	s.mdOptsDark = s.Cfg.DarkMode
	return opts
}

func (s *AppState) viewDeskStream(c *ui.Context, p uisystem.Palette) {
	s.deskSyncChatScroll()
	mdOpts := s.deskMarkdownOptions()

	ui.Scroll(c).Key("workbench-chat-stream").TrackScroll(&deskChatScroll).
		Grow(1).FillWidth().MinHeight(0).Padding(14, 28, 18, 28).
		Children(func() {
			ui.Column(c).FillWidth().Selectable().Gap(22).Children(func() {
				if len(s.Messages) == 0 && s.StreamingText == "" && s.ActiveQuiz == nil {
					s.viewDeskWelcomePrompt(c, p)
				}
				for _, msg := range s.Messages {
					if msg.Role == "user" {
						s.viewUserTurn(c, p, msg)
					} else {
						s.viewAssistantTurn(c, p, msg, mdOpts)
					}
				}
				if s.Busy || s.StreamingText != "" {
					s.viewStreamingTurn(c, p, mdOpts)
				}
				if s.ActiveQuiz != nil {
					s.viewInlineQuizCard(c, p)
				}
				if s.ErrorNotice != "" {
					ui.Text(c, s.ErrorNotice).FontSize(12.5).TextColor(p.Warn)
				}
			})
		})
}

func (s *AppState) viewDeskWelcomePrompt(c *ui.Context, p uisystem.Palette) {
	if s.ActivePrimaryFile() != nil {
		f := s.ActivePrimaryFile()
		ui.Column(c).MaxWidth(620).Gap(8).Padding(12, 0).Children(func() {
			ui.Text(c, "原件已安全托管到本地，随时可以开始精读。").FontSize(14).FontWeight(500).TextColor(p.Fg)
			ui.Text(c, fmt.Sprintf("直接问「%s」第 %d 页的任何细节，或在右侧划词、框选公式截图提问。", f.OrigName, s.CurrentPage)).
				FontSize(13.5).TextColor(p.Fg2)
		})
		return
	}
	ui.Column(c).MaxWidth(620).Gap(8).Padding(12, 0).Children(func() {
		ui.Text(c, "零资料主题已就绪。").FontSize(14).FontWeight(500).TextColor(p.Fg)
		ui.Text(c, "直接说说你想搞懂什么，右侧会自动生成学习路线与动态讲义；学到一半也可以随时拖入 PDF。").
			FontSize(13.5).TextColor(p.Fg2)
	})
}

func (s *AppState) viewUserTurn(c *ui.Context, p uisystem.Palette, msg memory.SessionMessage) {
	ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
		ui.Column(c).MaxWidth(560).Background(p.Flat).Radius(18).Padding(11, 16).Gap(6).Children(func() {
			for _, att := range msg.Attachments {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ico := uisystem.IconDoc
					if att.Kind == "image_crop" {
						ico = uisystem.IconCrop
					}
					ui.Icon(c, ico).Size(12, 12).TextColor(p.Faint)
					lbl := att.Label
					if lbl == "" && att.Page > 0 {
						lbl = fmt.Sprintf("第 %d 页引用", att.Page)
					}
					ui.Text(c, lbl).FontSize(11.5).TextColor(p.Faint).SingleLine()
				})
			}
			ui.Text(c, msg.Content).FontSize(13.5).TextColor(p.Fg)
		})
	})
}

func (s *AppState) viewAssistantTurn(c *ui.Context, p uisystem.Palette, msg memory.SessionMessage, mdOpts *markdown.Options) {
	// Editorial flat typography directly on canvas (40ic ~ 640px golden measure, zero avatar/timestamp noise).
	ui.Column(c).FillWidth().MaxWidth(640).Gap(10).Children(func() {
		if strings.TrimSpace(msg.WhisperNote) != "" {
			ui.Text(c, msg.WhisperNote).FontSize(11.5).TextColor(p.Faint).SingleLine()
		}
		rendered := uisystem.RewritePageCitations(msg.Content)
		markdown.View(c, rendered, mdOpts).FillWidth()

		// Quiet clickable citation chips & subtle footnote actions
		ui.Row(c).FillWidth().Gap(12).Wrap().AlignItems(ui.Center).Children(func() {
			seenPage := map[int]bool{}
			for _, cit := range msg.Citations {
				if cit.Page > 0 && !seenPage[cit.Page] {
					seenPage[cit.Page] = true
					pg := cit.Page
					snip := cit.Snippet
					pill := uisystem.CitationPill(c, p, fmt.Sprintf("P%d", pg), fmt.Sprintf("cit-%s-%d", msg.ID, pg))
					if pill.Hovered() {
						s.HoverCitation(pg, true)
					}
					if pill.Clicked() {
						s.JumpToCitationPage(pg, snip)
					}
				} else if cit.URL != "" {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						dotKind := uisystem.DotMuted
						if cit.Verified {
							dotKind = uisystem.DotOk
						}
						uisystem.StatusDot(c, p, dotKind, 6)
						ui.Text(c, cit.Label).FontSize(11.5).TextColor(p.Faint).SingleLine()
					})
				}
			}

			copyAct := ui.Text(c, "复制").FontSize(11.5).TextColor(p.Faint).Cursor(ui.CursorPointer)
			if copyAct.Clicked() {
				mygo.Clipboard.WriteText(msg.Content)
				s.ToastNotice = "已复制回答"
			}
			analogyAct := ui.Text(c, "换个例子").FontSize(11.5).TextColor(p.Faint).Cursor(ui.CursorPointer)
			if analogyAct.Clicked() && !s.Busy {
				s.DraftInput = "/analogy"
				s.SendChatAsync()
			}
			if s.LastKBMergedName != "" && msg.ID == s.Messages[len(s.Messages)-1].ID {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					uisystem.StatusDot(c, p, uisystem.DotOk, 6)
					ui.Text(c, fmt.Sprintf("已归并至「%s」", s.LastKBMergedName)).FontSize(11.5).TextColor(p.Faint).SingleLine()
				})
			}
		})
	})
}

func (s *AppState) viewStreamingTurn(c *ui.Context, p uisystem.Palette, mdOpts *markdown.Options) {
	ui.Column(c).FillWidth().MaxWidth(640).Gap(8).Children(func() {
		if s.WhisperStatus != "" {
			uisystem.ShimmerWhisper(c, p, s.WhisperStatus, s.StreamingText == "")
		}
		if strings.TrimSpace(s.StreamingText) != "" {
			rendered := uisystem.RewritePageCitations(s.StreamingText)
			markdown.View(c, rendered, mdOpts).FillWidth()
		}
	})
}

// viewInlineQuizCard renders the calm on-demand "考考我" activity without stacked bars or L1/L2/L3 jargon.
func (s *AppState) viewInlineQuizCard(c *ui.Context, p uisystem.Palette) {
	q := s.ActiveQuiz
	if q == nil {
		return
	}
	ui.Column(c).FillWidth().MaxWidth(640).Radius(uisystem.Radii().Sheet).
		Background(p.Card).Border(1, p.Border).Padding(18, 20).Gap(14).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				dotKind := uisystem.DotTech
				if q.Submitted {
					dotKind = uisystem.DotOk
				}
				uisystem.StatusDot(c, p, dotKind, 6)
				title := "随堂快测"
				if q.Mode == "comprehensive" {
					title = "综合小测"
				}
				ui.Text(c, fmt.Sprintf("%s · %s", title, q.Scope)).FontSize(14).FontWeight(600).TextColor(p.Fg)
			})
			if !q.Submitted {
				uisystem.FlatSegmented(c, p, []uisystem.SegmentOption{
					{ID: "quick", Label: "随堂快测"},
					{ID: "comprehensive", Label: "综合小测"},
				}, q.Mode, func(mode string) {
					if mode != q.Mode {
						s.StartQuizAsync(q.Scope, mode)
					}
				}, "quiz-mode")
			}
		})

		for i := range q.Items {
			item := q.Items[i]
			for len(s.QuizAnswers) <= i {
				s.QuizAnswers = append(s.QuizAnswers, "")
			}
			ui.Column(c).FillWidth().Radius(14).Background(p.Flat).Padding(14, 16).Gap(10).Children(func() {
				ui.Text(c, fmt.Sprintf("第 %d 题 · %s", item.Index, item.ConceptName)).FontSize(11.5).FontWeight(600).TextColor(p.Faint)
				ui.Text(c, item.Question).FontSize(13.5).TextColor(p.Fg)

				for _, hint := range item.HintsShown {
					ui.Box(c).FillWidth().Radius(10).Background(p.Card).Border(1, p.Border).Padding(8, 12).Children(func() {
						ui.Text(c, "思路提示："+hint).FontSize(12.5).TextColor(p.Fg2)
					})
				}

				if !q.Submitted {
					ui.TextArea(c, &s.QuizAnswers[i]).FillWidth().Height(76).
						Radius(12).Background(p.Card).Border(1, p.Border).
						Placeholder("用自己的话写下推导或判断…")
					ui.Row(c).FillWidth().Justify(ui.Start).Children(func() {
						idx := i
						if uisystem.FlatGhostButton(c, p, "给点提示", nil, fmt.Sprintf("quiz-hint-%d", idx)).Clicked() {
							s.RequestQuizHintAsync(idx)
						}
					})
				} else {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						if item.Passed && item.Independent {
							uisystem.StatusDot(c, p, uisystem.DotOk, 6)
							ui.Text(c, "独立过关 · 已记入知识库").FontSize(12).FontWeight(600).TextColor(p.Fg)
						} else if item.Passed {
							uisystem.StatusDot(c, p, uisystem.DotTech, 6)
							ui.Text(c, "借助提示答对 · 下次可尝试独立复测").FontSize(12).FontWeight(600).TextColor(p.Fg2)
						} else {
							uisystem.StatusDot(c, p, uisystem.DotWarn, 6)
							ui.Text(c, "还有混淆点 · 已记入易错点").FontSize(12).FontWeight(600).TextColor(p.Fg)
						}
					})
					if item.Feedback != "" {
						ui.Text(c, item.Feedback).FontSize(13).TextColor(p.Fg2)
					}
					if item.SourcePage > 0 {
						pg := item.SourcePage
						snip := item.SourceSnippet
						if uisystem.CitationPill(c, p, fmt.Sprintf("查看第 %d 页出处", pg), fmt.Sprintf("quiz-src-%d", i)).Clicked() {
							s.JumpToCitationPage(pg, snip)
						}
					}
				}
			})
		}

		ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			if q.Submitted {
				ui.Text(c, q.Summary).FontSize(12.5).TextColor(p.Fg2).Grow(1)
				if uisystem.FlatButton(c, p, "继续自由学习", nil, false, "quiz-done").Clicked() {
					s.ExitQuiz()
				}
			} else {
				ui.Text(c, "检验期间右侧课件暂用磨砂帘幕遮挡，交卷后自动揭幕。").FontSize(12).TextColor(p.Faint)
				if uisystem.PrimaryFlatButton(c, p, "交卷查看结果", uisystem.IconCheck, "quiz-submit").Clicked() {
					s.SubmitQuizAsync()
				}
			}
		})
	})
}

// viewDeskComposer renders the Sunbeam Raised Floating Composer Panel (R=24, inset=8 -> Well r=16)
// and Signature #6 "/" floating command popover.
func (s *AppState) viewDeskComposer(c *ui.Context, p uisystem.Palette) {
	ui.Column(c).FillWidth().Padding(0, 20, 16, 20).Shrink(0).Gap(8).Children(func() {
		// Signature #6: Minimalist "/" floating command popover above composer
		if s.ShowSlashMenu || strings.HasPrefix(strings.TrimSpace(s.DraftInput), "/") {
			s.viewSlashCommandPopover(c, p)
		}

		outerR := uisystem.Radii().ComposerPanel // 24
		const pad float32 = 8
		wellR := uisystem.ConcentricRadius(outerR, pad) // 16

		uisystem.RaisedPanel(c, p, outerR, pad).FillWidth().Children(func() {
			uisystem.RecessedWell(c, p, wellR).FillWidth().Padding(8, 12).Gap(6).Children(func() {
				// Attachment pills (quoted text / cropped formula PNG)
				if len(s.PendingAttach) > 0 {
					ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
						for i, att := range s.PendingAttach {
							idx := i
							ui.Row(c).Radius(uisystem.Radii().Pill).Background(p.FlatHover).
								Padding(4, 10).Gap(6).AlignItems(ui.Center).Children(func() {
								ico := uisystem.IconQuote
								if att.Kind == "image_crop" {
									ico = uisystem.IconCrop
								}
								ui.Icon(c, ico).Size(12, 12).TextColor(p.Tech)
								ui.Text(c, att.Label).FontSize(12).TextColor(p.Fg).SingleLine()
								rm := ui.Box(c).Key(fmt.Sprintf("rm-att-%d", idx)).Size(16, 16).Radius(8).
									AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
								rm.OnClick(func() {
									s.PendingAttach = append(s.PendingAttach[:idx], s.PendingAttach[idx+1:]...)
								})
								rm.Children(func() {
									ui.Icon(c, uisystem.IconClose).Size(10, 10).TextColor(p.Faint)
								})
							})
						}
					})
				}

				placeholder := "继续追问，输入 / 呼出指令，或把 PDF 拖进窗口…"
				if s.ActiveQuiz != nil && !s.ActiveQuiz.Submitted {
					placeholder = "检验中 · 可直接上方作答，或在这里自由追问…"
				} else if s.ActivePrimaryFile() != nil {
					placeholder = fmt.Sprintf("问第 %d 页的任何地方，或用自己的话复述一遍…", s.CurrentPage)
				}
				inp := ui.TextInput(c, &s.DraftInput).FillWidth().Height(36).
					Background(ui.Transparent).Placeholder(placeholder)
				if inp.Submitted() && !s.Busy {
					s.SendChatAsync()
				}
			})

			// Bottom composer action bar
			ui.Row(c).FillWidth().Padding(8, 2, 0, 2).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if uisystem.RaisedIconButton(c, p, uisystem.IconPlus, "添加或补挂资料", "comp-attach").Clicked() {
						s.OpenImportFileDialog(true)
					}
					if s.ActivePrimaryFile() != nil {
						if uisystem.RaisedIconButton(c, p, uisystem.IconCrop, "框选右侧公式截图提问", "comp-crop").Clicked() {
							s.ToggleStudioCrop()
						}
					}
					// Live Odometer context telemetry pill
					ui.Row(c).Gap(6).Padding(0, 8).AlignItems(ui.Center).Children(func() {
						switch {
						case s.QuizCurtainOn:
							uisystem.StatusDot(c, p, uisystem.DotWarn, 6)
							ui.Text(c, "检验中 · 原课件已暂隐藏").FontSize(12).TextColor(p.Faint).SingleLine()
						case s.ActivePrimaryFile() != nil:
							uisystem.StatusDot(c, p, uisystem.DotTech, 6)
							ui.Text(c, fmt.Sprintf("正看 第 %d 页", s.CurrentPage)).FontSize(12).TextColor(p.Faint).SingleLine()
						case s.ActiveHandout != nil && len(s.ActiveHandout.Steps) > 0:
							curStep := 1
							for idx, st := range s.ActiveHandout.Steps {
								if st.Status == "current" {
									curStep = idx + 1
									break
								}
							}
							uisystem.StatusDot(c, p, uisystem.DotTech, 6)
							ui.Text(c, fmt.Sprintf("路线 · 第 %d / %d 步", curStep, len(s.ActiveHandout.Steps))).FontSize(12).TextColor(p.Faint).SingleLine()
						default:
							uisystem.StatusDot(c, p, uisystem.DotMuted, 6)
							ui.Text(c, "敲 / 呼出指令").FontSize(12).TextColor(p.Faint).SingleLine()
						}
					})
				})

				if s.Busy {
					if uisystem.FlatButton(c, p, "停止", uisystem.IconClose, false, "comp-stop").Clicked() {
						s.CancelChat()
					}
				} else {
					if uisystem.PrimaryRaisedButton(c, p, "发送", uisystem.IconArrowRight, "comp-send").Clicked() {
						s.SendChatAsync()
					}
				}
			})
		})
	})
}

func (s *AppState) viewSlashCommandPopover(c *ui.Context, p uisystem.Palette) {
	cmds := []struct {
		cmd   string
		label string
	}{
		{"/quiz", "考考我刚才这段"},
		{"/analogy", "换一个生活比喻"},
		{"/handout", "同步到右侧讲义"},
		{"/attach", "补挂一份课件"},
	}
	uisystem.RaisedPanel(c, p, uisystem.Radii().Popover, 6).Width(240).Children(func() {
		for _, item := range cmds {
			cmd := item.cmd
			row := ui.Row(c).Key("slash-"+cmd).FillWidth().Padding(7, 10).Radius(12).
				AlignItems(ui.Center).Justify(ui.SpaceBetween).Cursor(ui.CursorPointer)
			if row.Hovered() {
				row.Background(p.FlatHover)
			}
			row.OnClick(func() {
				s.DraftInput = cmd
				s.ShowSlashMenu = false
				s.SendChatAsync()
			})
			row.Children(func() {
				ui.Text(c, item.label).FontSize(12.5).TextColor(p.Fg).SingleLine()
				ui.Text(c, cmd).FontSize(11).TextColor(p.Faint).SingleLine()
			})
		}
	})
}

// viewDeskStudio renders the elevated 14px floating rounded Studio sheet:
// native 42px mode header aligned with Desk's header + bottom-rounded single persistent WebView
// (or native headless fallback).
func (s *AppState) viewDeskStudio(c *ui.Context, p uisystem.Palette) {
	floatingSheet(c, p, true).Children(func() {
		s.viewDeskStudioTopbar(c, p)
		if wv := s.ensureStudioWebView(); wv != nil {
			ui.WebView(c, wv).Grow(1).FillWidth().Radius(0, 0, v2SheetInnerRadius, v2SheetInnerRadius)
			return
		}
		// Headless / fallback native Studio surface sharing identical tokens & curtain semantics.
		s.viewDeskStudioNativeFallback(c, p)
	})
}

func (s *AppState) viewDeskStudioTopbar(c *ui.Context, p uisystem.Palette) {
	hasPDF := s.ActivePrimaryFile() != nil
	segSelected := s.StudioMode
	if segSelected == "text" {
		segSelected = "pdf"
	}

	ui.Row(c).FillWidth().Height(v2SheetBarHeight).Padding(0, 12, 0, 14).Gap(6).Shrink(0).
		BorderWidth(0, 0, 1, 0).BorderColor(sheetHeaderDivider(p)).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		// Mode segmented capsule
		uisystem.HeaderSegmented(c, p, []uisystem.SegmentOption{
			{ID: "pdf", Label: "原课件"},
			{ID: "handout", Label: "动态讲义"},
		}, segSelected, func(id string) {
			s.SetStudioMode(id)
		}, "studio-mode-seg")

		// Telemetry + PDF tools + overflow menu
		ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			tele := "随对话更新"
			switch s.StudioMode {
			case "pdf":
				if hasPDF {
					total := s.TotalPages
					if total <= 0 {
						total = 1
					}
					zoomPct := int(s.StudioZoom*100 + 0.5)
					if zoomPct <= 0 {
						zoomPct = 100
					}
					tele = fmt.Sprintf("%d / %d · %d%%", s.CurrentPage, total, zoomPct)
				} else {
					tele = "未挂接课件"
				}
			case "text":
				tele = "提取文本"
			}
			ui.Text(c, tele).FontSize(11.5).TextColor(p.Faint).Padding(0, 4).SingleLine()

			if s.StudioMode == "pdf" && hasPDF {
				if uisystem.HeaderIconButton(c, p, uisystem.IconMinus, "缩小", false, "studio-zoom-out").Clicked() {
					s.ZoomStudio("out")
				}
				if uisystem.HeaderIconButton(c, p, uisystem.IconPlus, "放大", false, "studio-zoom-in").Clicked() {
					s.ZoomStudio("in")
				}
				if uisystem.HeaderIconButton(c, p, uisystem.IconCrop, "框选公式或图表截图提问", s.CropModeActive, "studio-crop-btn").Clicked() {
					s.ToggleStudioCrop()
				}
			}

			moreBtn := uisystem.HeaderIconButton(c, p, uisystem.IconMore, "更多", s.ShowStudioMenu, "studio-more-btn")
			if moreBtn.Clicked() {
				s.ShowStudioMenu = !s.ShowStudioMenu
			}
			ui.Popover(c, moreBtn, &s.ShowStudioMenu, func() {
				uisystem.RaisedPanel(c, p, 14, 5).Width(182).Children(func() {
					if s.StudioMode == "text" {
						row := ui.Row(c).Key("sm-back-pdf").FillWidth().Padding(7, 10).Radius(9).Cursor(ui.CursorPointer)
						if row.Hovered() {
							row.Background(p.FlatHover)
						}
						if row.Clicked() {
							s.SetStudioMode("pdf")
						}
						row.Children(func() {
							ui.Text(c, "返回原课件").FontSize(12).TextColor(p.Fg).SingleLine()
						})
					} else {
						row := ui.Row(c).Key("sm-extract-text").FillWidth().Padding(7, 10).Radius(9).Cursor(ui.CursorPointer)
						if row.Hovered() {
							row.Background(p.FlatHover)
						}
						if row.Clicked() {
							s.SetStudioMode("text")
						}
						row.Children(func() {
							ui.Text(c, "提取文本（解析排查）").FontSize(12).TextColor(p.Fg).SingleLine()
						})
					}
					resetRow := ui.Row(c).Key("sm-zoom-reset").FillWidth().Padding(7, 10).Radius(9).Cursor(ui.CursorPointer)
					if resetRow.Hovered() {
						resetRow.Background(p.FlatHover)
					}
					if resetRow.Clicked() {
						s.ZoomStudio("reset")
					}
					resetRow.Children(func() {
						ui.Text(c, "重置缩放 100%").FontSize(12).TextColor(p.Fg).SingleLine()
					})
				})
			})
		})
	})
}

func (s *AppState) viewDeskStudioNativeFallback(c *ui.Context, p uisystem.Palette) {

	if s.QuizCurtainOn {
		ui.Column(c).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Padding(24).Children(func() {
			ui.Row(c).Radius(uisystem.Radii().Pill).Background(p.Card).Border(1, p.Border).Padding(8, 16).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uisystem.IconLock).Size(14, 14).TextColor(p.Fg)
				ui.Text(c, "检验中 · 交卷后自动揭幕并定位出处").FontSize(12.5).FontWeight(500).TextColor(p.Fg)
			})
		})
		return
	}

	ui.Scroll(c).Grow(1).FillWidth().Padding(4, 16, 16, 16).Children(func() {
		ui.Column(c).FillWidth().Gap(14).Children(func() {
			if s.StudioMode == "pdf" {
				if f := s.ActivePrimaryFile(); f != nil {
					ui.Column(c).FillWidth().Radius(uisystem.Radii().Sheet).Background(p.Card).Border(1, p.Border).Padding(20).Gap(10).Children(func() {
						ui.Row(c).FillWidth().Justify(ui.SpaceBetween).Children(func() {
							ui.Text(c, f.OrigName).FontSize(12).TextColor(p.Faint)
							ui.Text(c, fmt.Sprintf("P%d", s.CurrentPage)).FontSize(12).TextColor(p.Faint)
						})
						_, excerpt, _ := s.PageExcerpt(s.CurrentPage)
						ui.Text(c, excerpt).FontSize(13).TextColor(p.Fg2)
					})
					return
				}
				ui.Column(c).FillWidth().Radius(uisystem.Radii().Sheet).Background(p.Card).Border(1, p.Border).Padding(20).Gap(8).Children(func() {
					ui.Text(c, "当前主题尚未挂接原课件").FontSize(14).FontWeight(600).TextColor(p.Fg)
					ui.Text(c, "把 PDF 拖入窗口即可对照精读，或切换到「动态讲义」。").FontSize(13).TextColor(p.Fg2)
				})
				return
			}

			// Dynamic Handout fallback view
			if s.ActiveHandout == nil {
				ui.Column(c).FillWidth().Radius(uisystem.Radii().Sheet).Background(p.Card).Border(1, p.Border).Padding(20).Gap(8).Children(func() {
					ui.Text(c, "动态讲义").FontSize(15).FontWeight(600).TextColor(p.Fg)
					ui.Text(c, "开始对话后，这里会自动整理学习路线、核心公式与交互推演。").FontSize(13).TextColor(p.Fg2)
				})
				return
			}
			if len(s.ActiveHandout.Steps) > 0 {
				ui.Column(c).FillWidth().Radius(uisystem.Radii().Sheet).Background(p.Card).Border(1, p.Border).Padding(18).Gap(8).Children(func() {
					ui.Row(c).FillWidth().Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, "路线").FontSize(11.5).TextColor(p.Faint)
						ui.Text(c, fmt.Sprintf("%d 步", len(s.ActiveHandout.Steps))).FontSize(11.5).TextColor(p.Faint)
					})
					for i, st := range s.ActiveHandout.Steps {
						dk := uisystem.DotMuted
						if st.Status == "done" {
							dk = uisystem.DotOk
						} else if st.Status == "current" {
							dk = uisystem.DotTech
						}
						ui.Row(c).FillWidth().Padding(6, 10).Radius(10).Gap(8).AlignItems(ui.Center).Children(func() {
							uisystem.StatusDot(c, p, dk, 6)
							ui.Text(c, fmt.Sprintf("%d. %s", i+1, st.Title)).FontSize(12.5).TextColor(p.Fg)
						})
					}
				})
			}
			for _, sec := range s.ActiveHandout.Sections {
				ui.Column(c).FillWidth().Radius(uisystem.Radii().Sheet).Background(p.Card).Border(1, p.Border).Padding(18).Gap(8).Children(func() {
					ui.Text(c, sec.Heading).FontSize(15).FontWeight(600).TextColor(p.Fg)
					ui.Text(c, sec.Body).FontSize(13).TextColor(p.Fg2)
					if sec.Formula != "" {
						ui.Box(c).FillWidth().Radius(12).Background(p.Flat).Padding(10, 14).Children(func() {
							ui.Text(c, uisystem.FormatTeX(sec.Formula)).FontSize(14).TextColor(p.Fg)
						})
					}
				})
			}
		})
	})
}
