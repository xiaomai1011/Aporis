// Package uisystem implements the Aporis v2 design system:
// Sunbeam dual-material craft (Flat / Raised / Well / concentric radii)
// paired strictly with the Silver Frost (light) and Space Black (dark)
// monochrome obsidian palette defined in tokens.json.
package uisystem

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

//go:embed tokens.json
var rawTokensJSON []byte

// TokensJSON returns a copy of the canonical shared design tokens JSON,
// served directly to the embedded Studio WebView so native UI and WebView
// share one exact source of truth.
func TokensJSON() []byte {
	out := make([]byte, len(rawTokensJSON))
	copy(out, rawTokensJSON)
	return out
}

// MotionTokens defines the physical animation rhythm (120 / 160 / 240ms, press 0.97).
type MotionTokens struct {
	FastMs     int     `json:"fastMs"`
	MediumMs   int     `json:"mediumMs"`
	SlowMs     int     `json:"slowMs"`
	RippleMs   int     `json:"rippleMs"`
	PressScale float32 `json:"pressScale"`
}

// RadiusTokens defines the concentric corner radii (outer - inset = inner).
type RadiusTokens struct {
	Window        float32 `json:"window"`
	FocusPanel    float32 `json:"focusPanel"`
	FocusInner    float32 `json:"focusInner"`
	ComposerPanel float32 `json:"composerPanel"`
	ComposerWell  float32 `json:"composerWell"`
	Sheet         float32 `json:"sheet"`
	Popover       float32 `json:"popover"`
	Card          float32 `json:"card"`
	Row           float32 `json:"row"`
	Pill          float32 `json:"pill"`
}

type rawPalette struct {
	Bg          string `json:"bg"`
	Fg          string `json:"fg"`
	Fg2         string `json:"fg2"`
	Faint       string `json:"faint"`
	Card        string `json:"card"`
	Canvas      string `json:"canvas"`
	Border      string `json:"border"`
	PrimBg      string `json:"primBg"`
	PrimFrom    string `json:"primFrom"`
	PrimTo      string `json:"primTo"`
	PrimFg      string `json:"primFg"`
	PrimEdge    string `json:"primEdge"`
	PrimHi      string `json:"primHi"`
	Tech        string `json:"tech"`
	TechSoft    string `json:"techSoft"`
	TechFlash   string `json:"techFlash"`
	Ok          string `json:"ok"`
	Warn        string `json:"warn"`
	NeutralDot  string `json:"neutralDot"`
	Flat        string `json:"flat"`
	FlatHover   string `json:"flatHover"`
	FlatPressed string `json:"flatPressed"`
	FlatThumb   string `json:"flatThumb"`
	RFrom       string `json:"rFrom"`
	RTo         string `json:"rTo"`
	RPressed    string `json:"rPressed"`
	REdge       string `json:"rEdge"`
	RHi         string `json:"rHi"`
	PFrom       string `json:"pFrom"`
	PTo         string `json:"pTo"`
	PSheen      string `json:"pSheen"`
	PEdge       string `json:"pEdge"`
	PHi         string `json:"pHi"`
	Well        string `json:"well"`
	WellShadow  string `json:"wellShadow"`
	GrooveHi    string `json:"grooveHi"`
	FrostBg     string `json:"frostBg"`
}

type tokenSpec struct {
	Name    string       `json:"name"`
	Version string       `json:"version"`
	Motion  MotionTokens `json:"motion"`
	Radii   RadiusTokens `json:"radii"`
	Light   rawPalette   `json:"light"`
	Dark    rawPalette   `json:"dark"`
}

// Palette holds all parsed ui.Color values for either Silver Frost (light)
// or Space Black (dark).
type Palette struct {
	Dark        bool
	Bg          ui.Color
	Fg          ui.Color
	Fg2         ui.Color
	Faint       ui.Color
	Card        ui.Color
	Canvas      ui.Color
	Border      ui.Color
	PrimBg      ui.Color
	PrimFrom    ui.Color
	PrimTo      ui.Color
	PrimFg      ui.Color
	PrimEdge    ui.Color
	PrimHi      ui.Color
	Tech        ui.Color
	TechSoft    ui.Color
	TechFlash   ui.Color
	Ok          ui.Color
	Warn        ui.Color
	NeutralDot  ui.Color
	Flat        ui.Color
	FlatHover   ui.Color
	FlatPressed ui.Color
	FlatThumb   ui.Color
	RFrom       ui.Color
	RTo         ui.Color
	RPressed    ui.Color
	REdge       ui.Color
	RHi         ui.Color
	PFrom       ui.Color
	PTo         ui.Color
	PSheen      ui.Color
	PEdge       ui.Color
	PHi         ui.Color
	Well        ui.Color
	WellShadow  ui.Color
	GrooveHi    ui.Color
	FrostBg     ui.Color
}

var (
	tokensOnce   sync.Once
	parsedSpec   tokenSpec
	lightPalette Palette
	darkPalette  Palette
	lightTheme   *ui.Theme
	darkTheme    *ui.Theme
)

func initTokens() {
	tokensOnce.Do(func() {
		if err := json.Unmarshal(rawTokensJSON, &parsedSpec); err != nil {
			panic(fmt.Sprintf("uisystem: invalid embedded tokens.json: %v", err))
		}
		lightPalette = compilePalette(parsedSpec.Light, false)
		darkPalette = compilePalette(parsedSpec.Dark, true)
		lightTheme = buildUITheme(lightPalette)
		darkTheme = buildUITheme(darkPalette)
	})
}

func compilePalette(r rawPalette, dark bool) Palette {
	return Palette{
		Dark:        dark,
		Bg:          parseCSSColor(r.Bg),
		Fg:          parseCSSColor(r.Fg),
		Fg2:         parseCSSColor(r.Fg2),
		Faint:       parseCSSColor(r.Faint),
		Card:        parseCSSColor(r.Card),
		Canvas:      parseCSSColor(r.Canvas),
		Border:      parseCSSColor(r.Border),
		PrimBg:      parseCSSColor(r.PrimBg),
		PrimFrom:    parseCSSColor(r.PrimFrom),
		PrimTo:      parseCSSColor(r.PrimTo),
		PrimFg:      parseCSSColor(r.PrimFg),
		PrimEdge:    parseCSSColor(r.PrimEdge),
		PrimHi:      parseCSSColor(r.PrimHi),
		Tech:        parseCSSColor(r.Tech),
		TechSoft:    parseCSSColor(r.TechSoft),
		TechFlash:   parseCSSColor(r.TechFlash),
		Ok:          parseCSSColor(r.Ok),
		Warn:        parseCSSColor(r.Warn),
		NeutralDot:  parseCSSColor(r.NeutralDot),
		Flat:        parseCSSColor(r.Flat),
		FlatHover:   parseCSSColor(r.FlatHover),
		FlatPressed: parseCSSColor(r.FlatPressed),
		FlatThumb:   parseCSSColor(r.FlatThumb),
		RFrom:       parseCSSColor(r.RFrom),
		RTo:         parseCSSColor(r.RTo),
		RPressed:    parseCSSColor(r.RPressed),
		REdge:       parseCSSColor(r.REdge),
		RHi:         parseCSSColor(r.RHi),
		PFrom:       parseCSSColor(r.PFrom),
		PTo:         parseCSSColor(r.PTo),
		PSheen:      parseCSSColor(r.PSheen),
		PEdge:       parseCSSColor(r.PEdge),
		PHi:         parseCSSColor(r.PHi),
		Well:        parseCSSColor(r.Well),
		WellShadow:  parseCSSColor(r.WellShadow),
		GrooveHi:    parseCSSColor(r.GrooveHi),
		FrostBg:     parseCSSColor(r.FrostBg),
	}
}

func parseCSSColor(s string) ui.Color {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "#") {
		return ui.Hex(s)
	}
	if strings.HasPrefix(strings.ToLower(s), "rgba(") && strings.HasSuffix(s, ")") {
		inner := strings.TrimSpace(s[5 : len(s)-1])
		parts := strings.Split(inner, ",")
		if len(parts) == 4 {
			r, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
			g, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
			b, err3 := strconv.Atoi(strings.TrimSpace(parts[2]))
			a, err4 := strconv.ParseFloat(strings.TrimSpace(parts[3]), 32)
			if err1 == nil && err2 == nil && err3 == nil && err4 == nil {
				return ui.RGBA(uint8(r), uint8(g), uint8(b), float32(a))
			}
		}
	}
	panic(fmt.Sprintf("uisystem: unsupported color token %q", s))
}

func buildUITheme(p Palette) *ui.Theme {
	var t *ui.Theme
	if p.Dark {
		t = ui.DarkTheme()
		t.Scrollbar = ui.RGBA(243, 245, 248, 0.20)
		t.Selection = ui.RGBA(41, 151, 255, 0.26)
		t.Focus = ui.RGBA(41, 151, 255, 0.50)
	} else {
		t = ui.LightTheme()
		t.Scrollbar = ui.RGBA(15, 17, 21, 0.20)
		t.Selection = ui.RGBA(0, 113, 227, 0.16)
		t.Focus = ui.RGBA(0, 113, 227, 0.44)
	}
	t.Background = p.Bg
	t.Surface = p.Card
	t.SurfaceHover = p.FlatHover
	t.SurfacePressed = p.FlatPressed
	t.Border = p.Border
	t.Text = p.Fg
	t.TextMuted = p.Fg2
	// Primary action is strictly Monochrome Obsidian / Platinum.
	t.Accent = p.PrimBg
	t.AccentHover = p.PrimFrom
	t.AccentPressed = p.PrimTo
	t.AccentText = p.PrimFg
	t.InactiveAccent = p.Faint
	t.Success = p.Ok
	t.Warning = p.Warn
	t.Danger = p.Warn
	t.Radius = 12
	t.FontSize = 14
	return t
}

// Colors returns the Silver Frost (dark=false) or Space Black (dark=true) palette.
func Colors(dark bool) Palette {
	initTokens()
	if dark {
		return darkPalette
	}
	return lightPalette
}

// Theme returns the cached *ui.Theme built from tokens.json.
func Theme(dark bool) *ui.Theme {
	initTokens()
	if dark {
		return darkTheme
	}
	return lightTheme
}

// Motion returns the physical motion constants.
func Motion() MotionTokens {
	initTokens()
	return parsedSpec.Motion
}

// Radii returns the concentric corner radius tokens.
func Radii() RadiusTokens {
	initTokens()
	return parsedSpec.Radii
}

// ConcentricRadius enforces Sunbeam concentric corner math: r = max(0, R - inset).
func ConcentricRadius(outer, inset float32) float32 {
	r := float32(math.Max(0, float64(outer-inset)))
	return r
}
