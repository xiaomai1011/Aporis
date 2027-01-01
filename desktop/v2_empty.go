package main

import (
	"strings"

	"github.com/egoist/mygo/ui"

	uisystem "github.com/xiaomai1011/Aporis/desktop/ui_system"
)

// viewEmptyFocus renders View 4 from aporis-v2-apple-minimal-mockup.html:
// Apple Precision frosted silver/obsidian atmosphere + ONE solid Raised Focus Panel
// obeying strict concentric corners (outer R=28, padding=10 -> inner r=18).
func (s *AppState) viewEmptyFocus(c *ui.Context, p uisystem.Palette) {
	gradFrom := ui.Hex("#F3F6FB")
	gradTo := ui.Hex("#E7ECF5")
	if p.Dark {
		gradFrom = ui.Hex("#141822")
		gradTo = ui.Hex("#0D1017")
	}

	sheet := ui.Column(c).Fill().Radius(v2SheetRadius).Clip().
		LinearGradient(ui.LinearGradient{From: gradFrom, To: gradTo, Angle: 135}).
		Padding(28).AlignItems(ui.Center).Justify(ui.Center)
	if p.Dark {
		sheet.Border(1, ui.RGBA(255, 255, 255, 0.085)).
			InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.11)).
			Shadow(0, 10, 26, -10, ui.RGBA(0, 0, 0, 0.60))
	} else {
		sheet.Border(1, ui.RGBA(15, 17, 21, 0.08)).
			InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.96)).
			Shadow(0, 6, 20, -8, ui.RGBA(15, 23, 42, 0.10))
	}

	sheet.Children(func() {
		outerR := uisystem.Radii().FocusPanel // 28
		const pad float32 = 10
		innerR := uisystem.ConcentricRadius(outerR, pad) // 18

		uisystem.RaisedPanel(c, p, outerR, pad).FillWidth().MaxWidth(520).Children(func() {
			ui.Column(c).FillWidth().Radius(innerR).Background(p.Card).Padding(22, 22, 18, 22).Gap(14).Children(func() {
				ui.Text(c, "今天从哪里开始").FontSize(21).FontWeight(600).TextColor(p.Fg)

				inp := ui.TextInput(c, &s.EmptyTopicInput).FillWidth().Height(42).
					Radius(12).Background(p.Bg).Border(1, p.Border).
					Placeholder("直接输入一个想从零学的主题，或把 PDF 拖到这个窗口里…")
				if inp.Submitted() && strings.TrimSpace(s.EmptyTopicInput) != "" {
					s.StartBlankTopic(s.EmptyTopicInput)
				}

				if s.ErrorNotice != "" {
					ui.Text(c, s.ErrorNotice).FontSize(12).TextColor(p.Warn)
				}

				ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Padding(2, 0, 0, 0).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						if uisystem.FlatButton(c, p, "选择课件", uisystem.IconUpload, false, "empty-upload").Clicked() {
							s.OpenImportFileDialog(false)
						}
						if uisystem.FlatButton(c, p, "打开知识库", nil, false, "empty-kb").Clicked() {
							s.ActiveSpace = SpaceLibrary
							s.RefreshConceptCards()
						}
					})
					if uisystem.PrimaryFlatButton(c, p, "开始", uisystem.IconArrowRight, "empty-start").Clicked() {
						topic := strings.TrimSpace(s.EmptyTopicInput)
						if topic == "" {
							topic = "动态规划入门"
						}
						s.StartBlankTopic(topic)
					}
				})
			})
		})
	})
}
