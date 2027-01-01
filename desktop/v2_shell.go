package main

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/memory"
	uisystem "github.com/xiaomai1011/Aporis/desktop/ui_system"
)

const (
	v2SidebarWidth     = 212
	v2CrownHeight      = 34
	v2SheetBarHeight   = 42
	v2SheetRadius      = 14
	v2SheetInnerRadius = 13
)

// view is the root MyGo native view for Aporis v2 (Scheme B — Arc × Linear Floating Sheet Shell):
// Translucent Windows 11 Tabbed-Mica outer shell housing a seamless frosted sidebar,
// an ultra-slim 34px airy crown with breadcrumb & sculpted window controls (Win11 Snap Layouts),
// and elevated 14px chamfered floating workspace sheets below.
func (s *AppState) view(c *ui.Context) {
	s.SetInvalidate(c.Invalidate)
	s.DrainPending()

	c.SetTheme(uisystem.Theme(s.Cfg.DarkMode))
	p := uisystem.Colors(s.Cfg.DarkMode)

	// Signature #7: Ctrl+\ toggles Zen Focus mode (collapses sidebar & expands floating sheet).
	if c.Shortcut(ui.Ctrl, ui.KeyBackslash) {
		s.ToggleZenFocus()
	}

	if c.Vibrancy() {
		c.Root().Background(ui.Transparent)
	}

	padLeft := float32(10)
	if s.ZenFocus {
		padLeft = 8
	}
	root := ui.Row(c).Fill().
		Background(shellBackdrop(c, p)).
		Padding(7, 8, 8, padLeft).
		Gap(10)

	if files := root.DroppedFiles(); len(files) > 0 && !s.Busy {
		file := files[0]
		if s.ActiveSpace == SpaceDesk && !s.ShowEmptyFocus && s.ActiveSession != nil && s.ActivePrimaryFile() == nil {
			// Mid-session drag onto zero-material session attaches seamlessly without breaking context!
			s.AttachFileAsync(file)
		} else {
			s.ImportFileAsync(file)
		}
	}

	root.Children(func() {
		if !s.ZenFocus {
			s.viewSidebar(c, p)
		}
		// Right column: ultra-slim airy crown (34px) + elevated floating rounded sheets
		ui.Column(c).Grow(1).MinWidth(0).FillHeight().Gap(7).Children(func() {
			s.viewAiryCrown(c, p)
			ui.Box(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
				switch s.ActiveSpace {
				case SpaceLibrary:
					s.viewLibrary(c, p)
				case SpaceSettings:
					s.viewSettings(c, p)
				default:
					if s.ShowEmptyFocus || s.ActiveSession == nil {
						s.viewEmptyFocus(c, p)
					} else {
						s.viewDesk(c, p)
					}
				}
			})
		})
	})
}

// shellBackdrop returns the translucent Windows 11 Tabbed-Mica veil (or stepped
// anodized shell fallback when vibrancy is inactive) behind the floating sheets.
func shellBackdrop(c *ui.Context, p uisystem.Palette) ui.Color {
	if c.Vibrancy() {
		if p.Dark {
			return ui.RGBA(9, 11, 16, 0.46)
		}
		return ui.RGBA(232, 237, 246, 0.50)
	}
	if p.Dark {
		return ui.Hex("#07080C")
	}
	return ui.Hex("#E7ECF3")
}

// floatingSheet styles an Arc × Linear elevated rounded workspace sheet
// with 14px corners, 1px chamfered glass top specular highlight, subtle edge border,
// and soft ambient drop shadow floating cleanly over the frosted Mica shell.
func floatingSheet(c *ui.Context, p uisystem.Palette, isCanvas bool) ui.Element {
	el := ui.Column(c).Fill().Radius(v2SheetRadius).Clip()
	if p.Dark {
		from := ui.Hex("#13161E")
		to := ui.Hex("#0E1016")
		if isCanvas {
			from = ui.Hex("#151923")
			to = ui.Hex("#0F1116")
		}
		el.LinearGradient(ui.LinearGradient{From: from, To: to, Angle: 180}).
			Border(1, ui.RGBA(255, 255, 255, 0.085)).
			InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.11)).
			Shadow(0, 10, 26, -10, ui.RGBA(0, 0, 0, 0.62)).
			Shadow(0, 2, 6, -2, ui.RGBA(0, 0, 0, 0.36))
	} else {
		bg := ui.Hex("#FFFFFF")
		if isCanvas {
			bg = p.Canvas // #F0F2F6 matches embedded Studio WebView seamlessly
		}
		el.Background(bg).
			Border(1, ui.RGBA(15, 17, 21, 0.08)).
			InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.96)).
			Shadow(0, 6, 20, -8, ui.RGBA(15, 23, 42, 0.11)).
			Shadow(0, 1, 3, 0, ui.RGBA(15, 23, 42, 0.05))
	}
	return el
}

// sheetHeaderDivider returns the delicate hairline under a floating sheet's 42px internal header.
func sheetHeaderDivider(p uisystem.Palette) ui.Color {
	if p.Dark {
		return ui.RGBA(255, 255, 255, 0.06)
	}
	return ui.RGBA(15, 17, 21, 0.06)
}

// viewAiryCrown renders the ultra-slim 34px borderless frosted crown floating directly
// on the Windows 11 Tabbed-Mica shell: breadcrumb on the left (full drag handle)
// and sculpted Apple/Linear window controls on the far right (with Win11 Snap Layouts).
func (s *AppState) viewAiryCrown(c *ui.Context, p uisystem.Palette) {
	active := c.WindowActive()
	titleCol := p.Fg
	if !active {
		titleCol = p.Fg2
	}

	ui.Row(c).FillWidth().Height(v2CrownHeight).Shrink(0).AlignItems(ui.Center).Gap(6).Children(func() {
		if s.ZenFocus {
			if uisystem.HeaderIconButton(c, p, uisystem.IconSidebar, "退出沉浸书房 (Ctrl+\\)", false, "zen-exit").Clicked() {
				s.ToggleZenFocus()
			}
		}

		// Draggable breadcrumb / window move bar (double-click to maximize/restore)
		ui.Row(c).Grow(1).MinWidth(0).FillHeight().Padding(0, 8, 0, 6).Gap(6).
			AlignItems(ui.Center).DragWindow().Children(func() {
			switch s.ActiveSpace {
			case SpaceLibrary:
				ui.Text(c, "知识库").FontSize(12.5).FontWeight(500).TextColor(titleCol).SingleLine()
				if n := len(s.ConceptCards); n > 0 {
					ui.Text(c, fmt.Sprintf("· %d 张原子卡", n)).FontSize(12).TextColor(p.Faint).SingleLine()
				}
			case SpaceSettings:
				ui.Text(c, "设置").FontSize(12.5).FontWeight(500).TextColor(titleCol).SingleLine()
			default:
				if !s.ShowEmptyFocus && s.ActiveSession != nil && s.ActiveSession.Title != "" {
					ui.Text(c, "书桌").FontSize(12).FontWeight(500).TextColor(p.Faint).SingleLine()
					ui.Text(c, "/").FontSize(12).TextColor(p.Faint.Alpha(0.55)).SingleLine()
					ui.Text(c, s.ActiveSession.Title).FontSize(12.5).FontWeight(500).TextColor(titleCol).SingleLine()
				} else if s.ZenFocus {
					uisystem.BrandMark(c, p, 18)
					ui.Text(c, engine.BrandName).FontSize(12.5).FontWeight(600).TextColor(titleCol).SingleLine()
				}
			}
		})

		s.viewWindowControls(c, p)
	})
}

// viewWindowControls renders sculpted Apple/Linear-grade window controls tucked cleanly
// into the airy 34px frosted crown while preserving Windows 11 Snap Layouts via MaximizeButton().
func (s *AppState) viewWindowControls(c *ui.Context, p uisystem.Palette) {
	if s.window == nil {
		return
	}
	active := c.WindowActive()
	baseIconColor := p.Fg2
	if !active {
		baseIconColor = p.Faint
	}

	ui.Row(c).Gap(2).Padding(0, 2).AlignItems(ui.Center).Shrink(0).Children(func() {
		// Minimize
		minBtn := ui.Box(c).Key("win-min").Size(28, 26).Radius(7).
			AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).
			Tooltip("最小化").Label("最小化")
		minFg := baseIconColor
		if minBtn.Pressed() {
			minBtn.Background(p.FlatPressed)
			minFg = p.Fg
		} else if minBtn.Hovered() {
			minBtn.Background(p.FlatHover)
			minFg = p.Fg
		}
		if minBtn.Clicked() {
			s.window.Minimize()
		}
		minBtn.Children(func() {
			ui.Icon(c, uisystem.IconWinMin).Size(12.5, 12.5).TextColor(minFg)
		})

		// Maximize / Restore (wired to Windows 11 Snap Layouts via MaximizeButton!)
		maximized := s.window.IsMaximized()
		maxIcon := uisystem.IconWinMax
		maxTip := "最大化"
		if maximized {
			maxIcon = uisystem.IconWinRestore
			maxTip = "还原窗口"
		}
		maxBtn := ui.Box(c).Key("win-max").Size(28, 26).Radius(7).
			AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).
			MaximizeButton().Tooltip(maxTip).Label(maxTip)
		maxFg := baseIconColor
		if maxBtn.Pressed() {
			maxBtn.Background(p.FlatPressed)
			maxFg = p.Fg
		} else if maxBtn.Hovered() {
			maxBtn.Background(p.FlatHover)
			maxFg = p.Fg
		}
		if maxBtn.Clicked() {
			if maximized {
				s.window.Unmaximize()
			} else {
				s.window.Maximize()
			}
		}
		maxBtn.Children(func() {
			ui.Icon(c, maxIcon).Size(12.5, 12.5).TextColor(maxFg)
		})

		// Close (refined crimson rounded pill hover)
		closeBtn := ui.Box(c).Key("win-close").Size(28, 26).Radius(7).
			AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).
			Tooltip("关闭").Label("关闭")
		closeFg := baseIconColor
		if closeBtn.Pressed() {
			closeBtn.Background(ui.Hex("#C93B40"))
			closeFg = ui.Hex("#FFFFFF")
		} else if closeBtn.Hovered() {
			closeBtn.Background(ui.Hex("#E5484D"))
			closeFg = ui.Hex("#FFFFFF")
		}
		if closeBtn.Clicked() {
			s.window.Close()
		}
		closeBtn.Children(func() {
			ui.Icon(c, uisystem.IconWinClose).Size(12.5, 12.5).TextColor(closeFg)
		})
	})
}

func (s *AppState) viewSidebar(c *ui.Context, p uisystem.Palette) {
	active := c.WindowActive()
	ui.Column(c).Width(v2SidebarWidth).Shrink(0).FillHeight().Gap(7).Children(func() {
		// Top 34px brand row aligned pixel-for-pixel with the airy frosted crown
		ui.Row(c).FillWidth().Height(v2CrownHeight).Padding(0, 2, 0, 6).Shrink(0).
			AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Row(c).Gap(8).Grow(1).FillHeight().AlignItems(ui.Center).DragWindow().Children(func() {
				uisystem.BrandMark(c, p, 20)
				brandCol := p.Fg
				if !active {
					brandCol = p.Fg2
				}
				ui.Text(c, engine.BrandName).FontSize(13.5).FontWeight(600).TextColor(brandCol).SingleLine()
			})
			if uisystem.HeaderIconButton(c, p, uisystem.IconPlus, "新建学习", false, "tb-new").Clicked() {
				s.OpenEmptyFocus()
			}
		})

		// Sidebar body seamlessly floating over the frosted Mica shell
		ui.Column(c).FillWidth().Grow(1).MinHeight(0).Padding(0, 2, 2, 2).Gap(14).Children(func() {
			// Strictly 2 primary spaces: 书桌 & 知识库
			ui.Column(c).FillWidth().Gap(3).Shrink(0).Children(func() {
				s.sidebarNavRow(c, p, SpaceDesk, "书桌", uisystem.IconDesk, false)
				s.sidebarNavRow(c, p, SpaceLibrary, "知识库", uisystem.IconLibrary, true)
			})

			// Recent coarse sessions list
			ui.Column(c).FillWidth().Grow(1).MinHeight(0).Gap(4).Children(func() {
				ui.Text(c, "最近").FontSize(11).FontWeight(500).TextColor(p.Faint).Padding(0, 10, 2, 10).SingleLine()
				ui.Scroll(c).Fill().Children(func() {
					ui.Column(c).FillWidth().Gap(3).Children(func() {
						if len(s.Sessions) == 0 {
							ui.Text(c, "拖入 PDF 或新建主题开始").FontSize(12).TextColor(p.Faint).Padding(8, 10)
							return
						}
						for _, sess := range s.Sessions {
							s.sidebarSessionRow(c, p, sess)
						}
					})
				})
			})

			// Quiet footer: sync status + theme toggle + settings sliders
			ui.Row(c).FillWidth().Padding(2, 2, 0, 6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Shrink(0).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					uisystem.StatusDot(c, p, uisystem.DotOk, 6)
					ui.Text(c, "已同步").FontSize(11.5).TextColor(p.Faint).SingleLine()
				})
				ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
					themeIcon := uisystem.IconMoon
					themeTip := "切到曜石暗色"
					if s.Cfg.DarkMode {
						themeIcon = uisystem.IconSun
						themeTip = "切到银霜浅色"
					}
					if uisystem.HeaderIconButton(c, p, themeIcon, themeTip, false, "sb-theme").Clicked() {
						s.ToggleDarkMode()
					}
					if uisystem.HeaderIconButton(c, p, uisystem.IconSliders, "设置", s.ActiveSpace == SpaceSettings, "sb-settings").Clicked() {
						s.ActiveSpace = SpaceSettings
						s.ErrorNotice = ""
					}
				})
			})
		})
	})
}

func (s *AppState) sidebarNavRow(c *ui.Context, p uisystem.Palette, space, label string, icon *ui.SVG, showKBRipple bool) {
	active := s.ActiveSpace == space
	row := ui.Row(c).Key("nav-"+space).FillWidth().Height(34).Padding(0, 10).Radius(uisystem.Radii().Pill).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).Cursor(ui.CursorPointer)
	fg := p.Fg2
	if active {
		row.Background(p.Fg)
		if p.Dark {
			row.Shadow(0, 2, 8, -2, ui.RGBA(0, 0, 0, 0.40))
		} else {
			row.Shadow(0, 2, 8, -2, ui.RGBA(15, 17, 21, 0.18))
		}
		fg = p.Bg
	} else if row.Hovered() {
		row.Background(p.Flat)
		fg = p.Fg
	}
	row.OnClick(func() {
		s.ActiveSpace = space
		s.ErrorNotice = ""
		if space == SpaceLibrary {
			s.RefreshConceptCards()
		}
	})
	row.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon).Size(15, 15).TextColor(fg)
			ui.Text(c, label).FontSize(13).FontWeight(500).TextColor(fg).SingleLine()
		})
		// Signature #5: Silent Ink-Drop single ripple dot on Library when distilled silently (zero toasts!)
		if showKBRipple && !s.LastKBUpdateAt.IsZero() {
			uisystem.RippleDot(c, p, uisystem.DotTech, s.LastKBUpdateAt)
		}
	})
}

func (s *AppState) sidebarSessionRow(c *ui.Context, p uisystem.Palette, sess memory.StudySession) {
	active := s.ActiveSpace == SpaceDesk && !s.ShowEmptyFocus && s.ActiveSession != nil && s.ActiveSession.ID == sess.ID
	row := ui.Row(c).Key("sess-"+sess.ID).FillWidth().Padding(8, 10).Radius(uisystem.Radii().Row).
		AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer)
	hovered := row.Hovered()
	if active {
		row.Background(p.FlatHover)
	} else if hovered {
		row.Background(p.Flat)
	}
	id := sess.ID
	row.OnClick(func() { s.SelectSession(id) })
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, sess.Title).FontSize(13).FontWeight(500).TextColor(p.Fg).SingleLine()
			meta := "零资料 · 动态讲义"
			if strings.TrimSpace(sess.ActiveFileID) != "" {
				page := sess.LastPage
				if page <= 0 {
					page = 1
				}
				meta = fmt.Sprintf("第 %d 页", page)
			}
			if strings.TrimSpace(sess.Folder) != "" {
				meta = sess.Folder + " · " + meta
			}
			ui.Text(c, meta).FontSize(11.5).TextColor(p.Faint).SingleLine()
		})
		if hovered {
			del := ui.Box(c).Key("del-"+sess.ID).Size(22, 22).Radius(11).
				AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Tooltip("删除会话")
			if del.Hovered() {
				del.Background(p.FlatPressed)
			}
			del.OnClick(func() { s.DeleteSession(id) })
			del.Children(func() {
				ui.Icon(c, uisystem.IconClose).Size(12, 12).TextColor(p.Faint)
			})
		}
	})
}
