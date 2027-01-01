package uisystem

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestTokensJSONAndPaletteStrictMonochrome(t *testing.T) {
	raw := TokensJSON()
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("TokensJSON invalid JSON: %v", err)
	}
	s := string(raw)
	// Enforce visual discipline: zero Sunbeam yellow, warm paper brown, or AI purple.
	for _, banned := range []string{"#FAF8F4", "#4E46D8", "#6661EB", "#F5C518", "#FFD60A"} {
		if strings.Contains(strings.ToUpper(s), banned) {
			t.Fatalf("tokens.json must not contain legacy/banned color %s", banned)
		}
	}
	light := Colors(false)
	dark := Colors(true)
	if light.Bg != ui.Hex("#F7F8FA") {
		t.Fatalf("light bg mismatch")
	}
	if dark.Bg != ui.Hex("#0B0C0F") {
		t.Fatalf("dark bg mismatch")
	}
	if light.PrimBg != ui.Hex("#111318") {
		t.Fatalf("light primary must be monochrome obsidian #111318")
	}
	if dark.PrimBg != ui.Hex("#F3F5F8") {
		t.Fatalf("dark primary must be platinum #F3F5F8")
	}
	if ConcentricRadius(28, 10) != 18 {
		t.Fatalf("ConcentricRadius(28,10) = %v, want 18", ConcentricRadius(28, 10))
	}
	if ConcentricRadius(24, 8) != 16 {
		t.Fatalf("ConcentricRadius(24,8) = %v, want 16", ConcentricRadius(24, 8))
	}
	if ConcentricRadius(4, 10) != 0 {
		t.Fatalf("ConcentricRadius floor failed")
	}
}

func TestFormatTeXAndMathCache(t *testing.T) {
	ClearMathCache()
	got := FormatTeX(`L(w, \lambda) = w^T \Sigma w - \lambda(w^T w - 1) \Rightarrow \Sigma w = \lambda w`)
	if !strings.Contains(got, "Σ") || !strings.Contains(got, "λ") || !strings.Contains(got, "⇒") {
		t.Fatalf("FormatTeX failed to transform symbols: %q", got)
	}
	opts := NewMarkdownOptions(false, MarkdownCallbacks{})
	obj1, ok := opts.InlineMath(`\frac{x - \mu}{\sigma}`, 14)
	if !ok || obj1.Width <= 0 || obj1.Height <= 0 {
		t.Fatalf("InlineMath failed: ok=%v w=%v h=%v", ok, obj1.Width, obj1.Height)
	}
	if MathCacheLen() != 1 {
		t.Fatalf("expected 1 cached math entry, got %d", MathCacheLen())
	}
	// Repeat call hits cache with same key.
	_, ok2 := opts.InlineMath(`\frac{x - \mu}{\sigma}`, 14)
	if !ok2 || MathCacheLen() != 1 {
		t.Fatalf("expected cache hit without growing cache, len=%d", MathCacheLen())
	}
}

func TestRewritePageCitations(t *testing.T) {
	in := "主方向使方差最大 [P14]，与 [P9–11] 对比。\n```python\nx = a[P14]\n```\n已有 [P2](aporis://page/2) 保持原样。"
	out := RewritePageCitations(in)
	if !strings.Contains(out, "[P14](aporis://page/14)") {
		t.Fatalf("expected [P14] link, got %q", out)
	}
	if !strings.Contains(out, "[P9–11](aporis://page/9)") {
		t.Fatalf("expected [P9–11] link, got %q", out)
	}
	if strings.Contains(out, "a[P14](aporis://page/14)") {
		t.Fatalf("must not rewrite code fences: %q", out)
	}
	if strings.Count(out, "aporis://page/2") != 1 {
		t.Fatalf("must not double-wrap existing link: %q", out)
	}
}

func TestHeadlessUISystemPrimitivesRender(t *testing.T) {
	for _, dark := range []bool{false, true} {
		selected := "pdf"
		tt := ui.NewTesterWith(func(c *ui.Context) {
			c.SetTheme(Theme(dark))
			p := Colors(dark)
			ui.Column(c).Fill().Background(p.Bg).Padding(16).Gap(12).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					BrandMark(c, p, 22)
					FlatButton(c, p, "考考我", IconQuiz, false, "quiz")
					FlatIconButton(c, p, IconPanelRight, "面板", true, false, "panel")
					FlatSegmented(c, p, []SegmentOption{{ID: "pdf", Label: "原课件"}, {ID: "handout", Label: "动态讲义"}}, selected, func(id string) { selected = id }, "seg")
					RippleDot(c, p, DotTech, time.Now())
					ShimmerWhisper(c, p, "翻阅第 14 页…", true)
				})
				RaisedPanel(c, p, Radii().ComposerPanel, 8).FillWidth().Children(func() {
					RecessedWell(c, p, ConcentricRadius(Radii().ComposerPanel, 8)).Padding(10, 14).Children(func() {
						ui.Text(c, "输入问题").FontSize(13.5).TextColor(p.Fg2)
					})
					ui.Row(c).FillWidth().Justify(ui.SpaceBetween).Padding(8, 2, 0, 2).Children(func() {
						RaisedIconButton(c, p, IconPlus, "添加", "add")
						PrimaryRaisedButton(c, p, "发送", IconArrowRight, "send")
					})
				})
			})
		}, 960, 480, ui.TesterOptions{Dark: dark})
		tt.Frame()
		if !tt.HasText("考考我") || !tt.HasText("发送") || !tt.HasText("动态讲义") {
			t.Fatalf("dark=%v expected primitives to render text, got %v", dark, tt.Texts())
		}
	}
}
