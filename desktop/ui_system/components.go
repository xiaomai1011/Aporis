package uisystem

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

// DotKind classifies the 6px status dots (status colors live ONLY here).
type DotKind int

const (
	DotMuted DotKind = iota
	DotOk
	DotWarn
	DotTech
)

// StatusDot renders a crisp 6px semantic dot.
func StatusDot(c *ui.Context, p Palette, kind DotKind, size float32) ui.Element {
	if size <= 0 {
		size = 6
	}
	col := p.NeutralDot
	switch kind {
	case DotOk:
		col = p.Ok
	case DotWarn:
		col = p.Warn
	case DotTech:
		col = p.Tech
	}
	return ui.Box(c).Size(size, size).Radius(size / 2).Background(col).Shrink(0)
}

// RippleDot implements the "Silent Ink-Drop" micro-interaction:
// when triggerAt is within 380ms of now, a single cobalt ring expands once
// and fades out smoothly, then comes to complete rest (no looping pulse, no toast).
func RippleDot(c *ui.Context, p Palette, kind DotKind, triggerAt time.Time) ui.Element {
	col := p.Tech
	switch kind {
	case DotOk:
		col = p.Ok
	case DotWarn:
		col = p.Warn
	case DotMuted:
		col = p.NeutralDot
	}
	const boxSize float32 = 20
	return ui.Box(c).Size(boxSize, boxSize).Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
		cx := r.X + r.W/2
		cy := r.Y + r.H/2
		dotR := float32(3.2)
		pt.Fill(ui.Rect{X: cx - dotR, Y: cy - dotR, W: dotR * 2, H: dotR * 2}, col, dotR)
		if triggerAt.IsZero() {
			return
		}
		dur := time.Duration(Motion().RippleMs) * time.Millisecond
		if dur <= 0 {
			dur = 360 * time.Millisecond
		}
		elapsed := time.Since(triggerAt)
		if elapsed < 0 || elapsed >= dur {
			return
		}
		t := float32(elapsed) / float32(dur)
		// Cubic ease-out
		eased := 1 - float32(math.Pow(float64(1-t), 3))
		ringR := dotR + eased*6.8
		alpha := (1 - t) * 0.85
		ring := ui.Rect{X: cx - ringR, Y: cy - ringR, W: ringR * 2, H: ringR * 2}
		pt.Stroke(ring, col.Alpha(alpha), ringR, 1.4)
		pt.AnimationFrame()
	})
}

// ShimmerWhisper renders the "Subtle Shimmer Whisper" single-line status text
// while the assistant is reading slides, recalling notes, or verifying facts.
func ShimmerWhisper(c *ui.Context, p Palette, text string, active bool) ui.Element {
	if !active {
		return ui.Text(c, text).FontSize(12).TextColor(p.Faint).SingleLine()
	}
	el := ui.Row(c).Gap(7).AlignItems(ui.Center)
	pulse := el.Loop("shimmer-whisper", 1500*time.Millisecond, ui.Bounce(ui.EaseInOut))
	el.Children(func() {
		ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Tech.Alpha(0.35 + 0.65*pulse)).Shrink(0)
		ui.Text(c, text).FontSize(12.5).FontWeight(500).TextColor(p.Fg2.Alpha(0.48 + 0.52*pulse)).SingleLine()
	})
	return el
}

// BrandMark renders the precision Aporis monochrome square emblem (20x20, R=6)
// with subtle Sunbeam specular top rim for machined hardware craft.
func BrandMark(c *ui.Context, p Palette, size float32) ui.Element {
	if size <= 0 {
		size = 20
	}
	r := size * 0.30
	box := ui.Box(c).Size(size, size).Radius(r).
		LinearGradient(ui.LinearGradient{From: p.PrimFrom, To: p.PrimTo, Angle: 180}).
		Border(1, p.PrimEdge).
		InsetShadow(0, 1, 0, 0, p.PrimHi).
		Shrink(0).
		AlignItems(ui.Center).Justify(ui.Center)
	if p.Dark {
		box.Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.35))
	} else {
		box.Shadow(0, 1, 3, 0, ui.RGBA(15, 17, 21, 0.14))
	}
	return box.Children(func() {
		ui.Icon(c, IconBrandGlyph).Size(size*0.56, size*0.56).TextColor(p.PrimFg)
	})
}

// HeaderButton renders a sleek 28px Flat pill control proportioned for the unified 46px header.
func HeaderButton(c *ui.Context, p Palette, label string, icon *ui.SVG, active bool, key string) ui.Element {
	btn := ui.Row(c)
	if key != "" {
		btn = btn.Key(key)
	}
	padL := float32(11)
	if icon != nil {
		padL = 8
	}
	btn = btn.Height(28).Padding(0, 11, 0, padL).Gap(5).Radius(Radii().Pill).
		AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Cursor(ui.CursorPointer)
	bg := p.Flat
	fg := p.Fg
	if active {
		bg = p.Fg
		fg = p.Bg
	} else if btn.Pressed() {
		bg = p.FlatPressed
	} else if btn.Hovered() {
		bg = p.FlatHover
	}
	btn.Background(bg)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(14, 14).TextColor(fg)
		}
		if label != "" {
			ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
		}
	})
	return btn
}

// HeaderIconButton renders a refined 28x28 squircle icon button for the unified 46px header.
// When subtleActive is true, it shows a calm anodized frost tint rather than an inverted high-contrast blob.
func HeaderIconButton(c *ui.Context, p Palette, icon *ui.SVG, tooltip string, subtleActive bool, key string) ui.Element {
	btn := ui.Box(c)
	if key != "" {
		btn = btn.Key(key)
	}
	btn = btn.Size(28, 28).Radius(8).AlignItems(ui.Center).Justify(ui.Center).
		Shrink(0).Cursor(ui.CursorPointer)
	if tooltip != "" {
		btn.Tooltip(tooltip).Label(tooltip)
	}
	fg := p.Fg2
	bg := ui.Transparent
	if subtleActive {
		fg = p.Fg
		bg = p.FlatHover
		if btn.Pressed() {
			bg = p.FlatPressed
		}
		btn.Border(1, p.Border)
	} else if btn.Pressed() {
		fg = p.Fg
		bg = p.FlatPressed
	} else if btn.Hovered() {
		fg = p.Fg
		bg = p.Flat
	}
	if bg != ui.Transparent {
		btn.Background(bg)
	}
	btn.Children(func() {
		ui.Icon(c, icon).Size(14.5, 14.5).TextColor(fg)
	})
	return btn
}

// HeaderSegmented renders a sleek 28px anodized segmented switcher for the unified 46px Studio header.
func HeaderSegmented(c *ui.Context, p Palette, opts []SegmentOption, selected string, onChange func(id string), keyPrefix string) ui.Element {
	return ui.Row(c).Background(p.Flat).Padding(3).Radius(Radii().Pill).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
		for _, opt := range opts {
			active := opt.ID == selected
			item := ui.Box(c).Key(keyPrefix+":"+opt.ID).Height(22).Padding(0, 10).Radius(Radii().Pill).
				AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			fg := p.Fg2
			if active {
				item.Background(p.FlatThumb).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.12))
				fg = p.Fg
			} else if item.Hovered() {
				fg = p.Fg
			}
			id := opt.ID
			item.OnClick(func() {
				if onChange != nil {
					onChange(id)
				}
			})
			item.Children(func() {
				ui.Text(c, opt.Label).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
			})
		}
	})
}

// FlatButton renders a Sunbeam Flat pill button (zero border, zero shadow).
func FlatButton(c *ui.Context, p Palette, label string, icon *ui.SVG, active bool, key string) ui.Element {
	btn := ui.Row(c)
	if key != "" {
		btn = btn.Key(key)
	}
	padL := float32(12)
	if icon != nil {
		padL = 9
	}
	btn = btn.Height(32).Padding(0, 12, 0, padL).Gap(6).Radius(Radii().Pill).
		AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Cursor(ui.CursorPointer)
	bg := p.Flat
	fg := p.Fg
	if active {
		bg = p.Fg
		fg = p.Bg
	} else if btn.Pressed() {
		bg = p.FlatPressed
	} else if btn.Hovered() {
		bg = p.FlatHover
	}
	btn.Background(bg)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(15, 15).TextColor(fg)
		}
		if label != "" {
			ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(fg).SingleLine()
		}
	})
	return btn
}

// FlatGhostButton renders a borderless text/icon action button on the Flat layer.
func FlatGhostButton(c *ui.Context, p Palette, label string, icon *ui.SVG, key string) ui.Element {
	btn := ui.Row(c)
	if key != "" {
		btn = btn.Key(key)
	}
	btn = btn.Height(30).Padding(0, 10).Gap(5).Radius(Radii().Pill).
		AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Cursor(ui.CursorPointer)
	fg := p.Fg2
	if btn.Pressed() {
		btn.Background(p.FlatPressed)
		fg = p.Fg
	} else if btn.Hovered() {
		btn.Background(p.Flat)
		fg = p.Fg
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(14, 14).TextColor(fg)
		}
		if label != "" {
			ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
		}
	})
	return btn
}

// FlatIconButton renders a 32x32 square circular Flat icon button (no single-char placeholders!).
func FlatIconButton(c *ui.Context, p Palette, icon *ui.SVG, tooltip string, active bool, ghost bool, key string) ui.Element {
	btn := ui.Box(c)
	if key != "" {
		btn = btn.Key(key)
	}
	btn = btn.Size(32, 32).Radius(Radii().Pill).AlignItems(ui.Center).Justify(ui.Center).
		Shrink(0).Cursor(ui.CursorPointer)
	if tooltip != "" {
		btn.Tooltip(tooltip).Label(tooltip)
	}
	bg := p.Flat
	fg := p.Fg
	if active {
		bg = p.Fg
		fg = p.Bg
	} else if ghost {
		bg = ui.Transparent
		fg = p.Fg2
		if btn.Pressed() {
			bg = p.FlatPressed
			fg = p.Fg
		} else if btn.Hovered() {
			bg = p.Flat
			fg = p.Fg
		}
	} else {
		if btn.Pressed() {
			bg = p.FlatPressed
		} else if btn.Hovered() {
			bg = p.FlatHover
		}
	}
	if bg != ui.Transparent {
		btn.Background(bg)
	}
	btn.Children(func() {
		ui.Icon(c, icon).Size(15, 15).TextColor(fg)
	})
	return btn
}

// SegmentOption describes one tab in a FlatSegmented control.
type SegmentOption struct {
	ID    string
	Label string
}

// FlatSegmented renders a Sunbeam Flat capsule segmented switcher.
func FlatSegmented(c *ui.Context, p Palette, opts []SegmentOption, selected string, onChange func(id string), keyPrefix string) ui.Element {
	return ui.Row(c).Background(p.Flat).Padding(3).Radius(Radii().Pill).Gap(2).AlignItems(ui.Center).Children(func() {
		for _, opt := range opts {
			active := opt.ID == selected
			item := ui.Box(c).Key(keyPrefix+":"+opt.ID).Height(26).Padding(0, 11).Radius(Radii().Pill).
				AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Grow(1)
			fg := p.Fg2
			if active {
				item.Background(p.FlatThumb).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.08))
				fg = p.Fg
			} else if item.Hovered() {
				fg = p.Fg
			}
			id := opt.ID
			item.OnClick(func() {
				if onChange != nil {
					onChange(id)
				}
			})
			item.Children(func() {
				ui.Text(c, opt.Label).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
			})
		}
	})
}

// RaisedPanel renders a Sunbeam floating raised surface with vertical gradient,
// 1px specular top edge highlight, hairline border, and soft multi-layer shadow.
// Use ConcentricRadius(outerRadius, insetPadding) for inner elements.
func RaisedPanel(c *ui.Context, p Palette, outerRadius, padding float32) ui.Element {
	el := ui.Column(c).Radius(outerRadius).Padding(padding).
		Border(1, p.PEdge).
		LinearGradient(ui.LinearGradient{From: p.PFrom, To: p.PTo, Angle: 180}).
		InsetShadow(0, 1, 0, 0, p.PHi)
	if p.Dark {
		el.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.36)).
			Shadow(0, 14, 34, -8, ui.RGBA(0, 0, 0, 0.56))
	} else {
		el.Shadow(0, 1, 2, 0, ui.RGBA(15, 17, 21, 0.05)).
			Shadow(0, 12, 30, -8, ui.RGBA(15, 17, 21, 0.12))
	}
	return el
}

// RecessedWell renders an inset Sunbeam Well inside a RaisedPanel, automatically
// obeying concentric radius math (r = R - inset).
func RecessedWell(c *ui.Context, p Palette, radius float32) ui.Element {
	return ui.Column(c).Radius(radius).Background(p.Well).
		InsetShadow(0, 1, 2, 0, p.WellShadow).
		InsetShadow(0, -1, 0, 0, p.GrooveHi)
}

// RaisedIconButton renders a circular anodized Raised icon button inside floating panels.
func RaisedIconButton(c *ui.Context, p Palette, icon *ui.SVG, tooltip string, key string) ui.Element {
	btn := ui.Box(c)
	if key != "" {
		btn = btn.Key(key)
	}
	btn = btn.Size(32, 32).Radius(Radii().Pill).Border(1, p.REdge).
		AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Cursor(ui.CursorPointer)
	if tooltip != "" {
		btn.Tooltip(tooltip).Label(tooltip)
	}
	if btn.Pressed() {
		btn.Background(p.RPressed)
	} else {
		btn.LinearGradient(ui.LinearGradient{From: p.RFrom, To: p.RTo, Angle: 180}).
			InsetShadow(0, 1, 0, 0, p.RHi)
		if p.Dark {
			btn.Shadow(0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.36))
		} else {
			btn.Shadow(0, 1, 4, 0, ui.RGBA(15, 17, 21, 0.07))
		}
	}
	btn.Children(func() {
		ui.Icon(c, icon).Size(15, 15).TextColor(p.Fg)
	})
	return btn
}

// PrimaryFlatButton renders the single Monochrome Obsidian / Platinum CTA on Flat surfaces.
// Strictly at most ONE primary button per screen.
func PrimaryFlatButton(c *ui.Context, p Palette, label string, trailingIcon *ui.SVG, key string) ui.Element {
	btn := ui.Row(c)
	if key != "" {
		btn = btn.Key(key)
	}
	btn = btn.Height(32).Padding(0, 15).Gap(5).Radius(Radii().Pill).
		Background(p.PrimBg).AlignItems(ui.Center).Justify(ui.Center).
		Shrink(0).Cursor(ui.CursorPointer)
	if btn.Hovered() {
		btn.Opacity(0.92)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(12.5).FontWeight(600).TextColor(p.PrimFg).SingleLine()
		if trailingIcon != nil {
			ui.Icon(c, trailingIcon).Size(14, 14).TextColor(p.PrimFg)
		}
	})
	return btn
}

// PrimaryRaisedButton renders the single Monochrome Obsidian / Platinum CTA on Raised panels.
func PrimaryRaisedButton(c *ui.Context, p Palette, label string, trailingIcon *ui.SVG, key string) ui.Element {
	btn := ui.Row(c)
	if key != "" {
		btn = btn.Key(key)
	}
	btn = btn.Height(32).Padding(0, 15).Gap(5).Radius(Radii().Pill).
		Border(1, p.PrimEdge).
		LinearGradient(ui.LinearGradient{From: p.PrimFrom, To: p.PrimTo, Angle: 180}).
		InsetShadow(0, 1, 0, 0, p.PrimHi).
		AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Cursor(ui.CursorPointer)
	if p.Dark {
		btn.Shadow(0, 2, 6, -1, ui.RGBA(0, 0, 0, 0.45))
	} else {
		btn.Shadow(0, 2, 6, -1, ui.RGBA(15, 17, 21, 0.14))
	}
	if btn.Hovered() {
		btn.Opacity(0.92)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(12.5).FontWeight(600).TextColor(p.PrimFg).SingleLine()
		if trailingIcon != nil {
			ui.Icon(c, trailingIcon).Size(14, 14).TextColor(p.PrimFg)
		}
	})
	return btn
}

// CitationPill renders the whisper-quiet Apple Cobalt citation chip (e.g. [P14]).
func CitationPill(c *ui.Context, p Palette, label string, key string) ui.Element {
	pill := ui.Row(c)
	if key != "" {
		pill = pill.Key(key)
	}
	pill = pill.Height(20).Padding(0, 7).Radius(Radii().Pill).
		AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Cursor(ui.CursorPointer)
	bg := p.TechSoft
	fg := p.Tech
	if pill.Hovered() {
		bg = p.Tech
		fg = ui.Hex("#FFFFFF")
	}
	pill.Background(bg)
	pill.Children(func() {
		ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(fg).SingleLine()
	})
	return pill
}
