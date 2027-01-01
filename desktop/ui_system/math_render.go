package uisystem

import (
	"fmt"
	"math"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// mathCacheKey indexes cached math formatting & measurements by (tex, size, dark).
type mathCacheKey struct {
	tex  string
	size int
	dark bool
}

type cachedMath struct {
	display string
	width   float32
	height  float32
	depth   float32
	isFrac  bool
	num     string
	den     string
}

var (
	mathCacheMu sync.RWMutex
	mathCache   = map[mathCacheKey]cachedMath{}
)

// ClearMathCache resets the rendered formula cache (used in tests or memory cleanup).
func ClearMathCache() {
	mathCacheMu.Lock()
	mathCache = map[mathCacheKey]cachedMath{}
	mathCacheMu.Unlock()
}

// MathCacheLen returns the number of cached math entries.
func MathCacheLen() int {
	mathCacheMu.RLock()
	defer mathCacheMu.RUnlock()
	return len(mathCache)
}

var texSymbols = []struct{ from, to string }{
	{`\mathbb{R}`, "ℝ"}, {`\mathbb{N}`, "ℕ"}, {`\mathbb{Z}`, "ℤ"}, {`\mathbb{E}`, "𝔼"}, {`\mathbb{P}`, "ℙ"},
	{`\Rightarrow`, "⇒"}, {`\Leftarrow`, "⇐"}, {`\Leftrightarrow`, "⇔"}, {`\rightarrow`, "→"}, {`\leftarrow`, "←"}, {`\to`, "→"},
	{`\Sigma`, "Σ"}, {`\Lambda`, "Λ"}, {`\Delta`, "Δ"}, {`\Theta`, "Θ"}, {`\Omega`, "Ω"}, {`\Pi`, "Π"}, {`\Phi`, "Φ"}, {`\Psi`, "Ψ"}, {`\Gamma`, "Γ"},
	{`\alpha`, "α"}, {`\beta`, "β"}, {`\gamma`, "γ"}, {`\delta`, "δ"}, {`\epsilon`, "ε"}, {`\varepsilon`, "ε"},
	{`\zeta`, "ζ"}, {`\eta`, "η"}, {`\theta`, "θ"}, {`\lambda`, "λ"}, {`\mu`, "μ"}, {`\nu`, "ν"},
	{`\xi`, "ξ"}, {`\pi`, "π"}, {`\rho`, "ρ"}, {`\sigma`, "σ"}, {`\tau`, "τ"}, {`\phi`, "φ"}, {`\varphi`, "φ"},
	{`\chi`, "χ"}, {`\psi`, "ψ"}, {`\omega`, "ω"},
	{`\infty`, "∞"}, {`\partial`, "∂"}, {`\nabla`, "∇"}, {`\sum`, "∑"}, {`\prod`, "∏"}, {`\int`, "∫"},
	{`\leq`, "≤"}, {`\le`, "≤"}, {`\geq`, "≥"}, {`\ge`, "≥"}, {`\neq`, "≠"}, {`\ne`, "≠"}, {`\approx`, "≈"}, {`\equiv`, "≡"},
	{`\times`, "×"}, {`\cdot`, "·"}, {`\pm`, "±"}, {`\mp`, "∓"}, {`\in`, "∈"}, {`\notin`, "∉"}, {`\subset`, "⊂"}, {`\subseteq`, "⊆"},
	{`\cup`, "∪"}, {`\cap`, "∩"}, {`\forall`, "∀"}, {`\exists`, "∃"}, {`\dots`, "…"}, {`\ldots`, "…"}, {`\cdots`, "⋯"},
	{`\|`, "‖"}, {`\left`, ""}, {`\right`, ""}, {`\arg\max`, "arg max"}, {`\arg\min`, "arg min"},
	{`\max`, "max"}, {`\min`, "min"}, {`\log`, "log"}, {`\ln`, "ln"}, {`\exp`, "exp"}, {`\sin`, "sin"}, {`\cos`, "cos"}, {`\tan`, "tan"},
	{`\text`, ""}, {`\mathrm`, ""}, {`\mathbf`, ""}, {`\mathcal`, ""}, {`\,`, " "}, {`\;`, " "}, {`\quad`, "  "},
}

var superMap = map[rune]rune{
	'0': '⁰', '1': '¹', '2': '²', '3': '³', '4': '⁴', '5': '⁵', '6': '⁶', '7': '⁷', '8': '⁸', '9': '⁹',
	'+': '⁺', '-': '⁻', '=': '⁼', '(': '⁽', ')': '⁾', 'n': 'ⁿ', 'i': 'ⁱ', 'T': 'ᵀ', 't': 'ᵗ', 'k': 'ᵏ',
}

var subMap = map[rune]rune{
	'0': '₀', '1': '₁', '2': '₂', '3': '₃', '4': '₄', '5': '₅', '6': '₆', '7': '₇', '8': '₈', '9': '₉',
	'+': '₊', '-': '₋', '=': '₌', '(': '₍', ')': '₎', 'a': 'ₐ', 'e': 'ₑ', 'i': 'ᵢ', 'j': 'ⱼ', 'k': 'ₖ',
	'm': 'ₘ', 'n': 'ₙ', 'o': 'ₒ', 'p': 'ₚ', 'r': 'ᵣ', 's': 'ₛ', 't': 'ₜ', 'u': 'ᵤ', 'v': 'ᵥ', 'x': 'ₓ',
}

// FormatTeX transforms LaTeX math expressions into clean mathematical Unicode typography
// for crisp GPU rendering in MyGo without raw backslash noise.
func FormatTeX(tex string) string {
	s := strings.TrimSpace(tex)
	if s == "" {
		return ""
	}
	// Expand \frac{a}{b} -> (a)/(b) for inline fallback
	for {
		idx := strings.Index(s, `\frac{`)
		if idx < 0 {
			break
		}
		num, rest, ok := extractBraceGroup(s[idx+len(`\frac`):])
		if !ok {
			break
		}
		den, tail, ok := extractBraceGroup(rest)
		if !ok {
			break
		}
		s = s[:idx] + "(" + FormatTeX(num) + ")/(" + FormatTeX(den) + ")" + tail
	}
	// Expand \sqrt{x} -> √(x)
	for {
		idx := strings.Index(s, `\sqrt{`)
		if idx < 0 {
			break
		}
		inner, tail, ok := extractBraceGroup(s[idx+len(`\sqrt`):])
		if !ok {
			break
		}
		s = s[:idx] + "√(" + FormatTeX(inner) + ")" + tail
	}
	for _, sym := range texSymbols {
		s = strings.ReplaceAll(s, sym.from, sym.to)
	}
	s = applyScripts(s, '^', superMap)
	s = applyScripts(s, '_', subMap)
	s = strings.ReplaceAll(s, "{", "")
	s = strings.ReplaceAll(s, "}", "")
	s = strings.ReplaceAll(s, "  ", " ")
	return strings.TrimSpace(s)
}

func extractBraceGroup(s string) (content, rest string, ok bool) {
	s = strings.TrimLeft(s, " ")
	if !strings.HasPrefix(s, "{") {
		return "", s, false
	}
	depth := 0
	for i, r := range s {
		if r == '{' {
			depth++
			continue
		}
		if r == '}' {
			depth--
			if depth == 0 {
				return s[1:i], s[i+1:], true
			}
		}
	}
	return "", s, false
}

func applyScripts(s string, trigger byte, mapping map[rune]rune) string {
	var out strings.Builder
	for i := 0; i < len(s); {
		if s[i] == trigger && i+1 < len(s) {
			if s[i+1] == '{' {
				inner, tail, ok := extractBraceGroup(s[i+1:])
				if ok {
					mapped, all := mapRunes(inner, mapping)
					if all {
						out.WriteString(mapped)
					} else {
						out.WriteByte(trigger)
						out.WriteString("(" + inner + ")")
					}
					s = tail
					i = 0
					continue
				}
			} else {
				r := rune(s[i+1])
				if m, ok := mapping[r]; ok {
					out.WriteRune(m)
					i += 2
					continue
				}
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}

func mapRunes(s string, m map[rune]rune) (string, bool) {
	var b strings.Builder
	for _, r := range s {
		if r == ' ' {
			continue
		}
		mr, ok := m[r]
		if !ok {
			return "", false
		}
		b.WriteRune(mr)
	}
	return b.String(), b.Len() > 0
}

func parseSimpleFraction(tex string) (num, den string, ok bool) {
	s := strings.TrimSpace(tex)
	if !strings.HasPrefix(s, `\frac{`) {
		return "", "", false
	}
	n, rest, ok1 := extractBraceGroup(s[len(`\frac`):])
	if !ok1 {
		return "", "", false
	}
	d, tail, ok2 := extractBraceGroup(rest)
	if !ok2 || strings.TrimSpace(tail) != "" {
		return "", "", false
	}
	return FormatTeX(n), FormatTeX(d), true
}

func lookupCachedMath(tex string, size float32, dark bool) cachedMath {
	sz := int(math.Round(float64(size)))
	if sz <= 0 {
		sz = 14
	}
	key := mathCacheKey{tex: tex, size: sz, dark: dark}
	mathCacheMu.RLock()
	entry, ok := mathCache[key]
	mathCacheMu.RUnlock()
	if ok {
		return entry
	}
	display := FormatTeX(tex)
	num, den, isFrac := parseSimpleFraction(tex)
	runeCount := len([]rune(display))
	estW := float32(runeCount)*float32(sz)*0.56 + 10
	if isFrac {
		maxLen := len([]rune(num))
		if len([]rune(den)) > maxLen {
			maxLen = len([]rune(den))
		}
		estW = float32(maxLen)*float32(sz)*0.54 + 14
	}
	if estW < float32(sz)*1.2 {
		estW = float32(sz) * 1.2
	}
	entry = cachedMath{
		display: display,
		width:   estW,
		height:  float32(sz) * 1.15,
		depth:   float32(sz) * 0.28,
		isFrac:  isFrac,
		num:     num,
		den:     den,
	}
	if isFrac {
		entry.height = float32(sz) * 1.45
		entry.depth = float32(sz) * 0.55
	}
	mathCacheMu.Lock()
	if len(mathCache) > 512 {
		mathCache = map[mathCacheKey]cachedMath{}
	}
	mathCache[key] = entry
	mathCacheMu.Unlock()
	return entry
}

// MarkdownCallbacks wires citation clicks, hover previews, and math rendering into
// MyGo's native markdown.Options.
type MarkdownCallbacks struct {
	OnLink         func(dest string)
	OnHoverCite    func(dest string, hovering bool)
	PreviewExcerpt func(dest string) (title, body string, ok bool)
}

// NewMarkdownOptions builds editorial-grade markdown.Options matching the
// Aporis v2 Silver Frost / Space Black tokens, with ShareSelection enabled,
// clickable/hoverable [P14] citation links, and cached native LaTeX rendering.
func NewMarkdownOptions(dark bool, cb MarkdownCallbacks) *markdown.Options {
	p := Colors(dark)
	return &markdown.Options{
		Theme: &markdown.Theme{
			FontSize:            14,
			LineHeight:          1.72,
			CodeLineHeight:      1.5,
			Text:                p.Fg,
			Muted:               p.Fg2,
			Link:                p.Tech,
			Strong:              p.Fg,
			StrongWeight:        600,
			LinkWeight:          600,
			Code:                p.Fg,
			CodeBackground:      p.Flat,
			CodeSize:            0.88,
			InlineCodeSize:      0.88,
			BlockSpacing:        0.78,
			ItemSpacing:         0.28,
			QuoteBar:            p.Tech,
			QuoteBarWidth:       2,
			QuoteText:           p.Fg2,
			Rule:                p.Border,
			CodeBlockBackground: p.Flat,
			CodeBlockBorder:     p.Border,
			CodeBlockRadius:     12,
			CodeBlockPadding:    0.85,
			TableBorder:         p.Border,
			TableHeader:         p.Flat,
			Mark:                p.TechSoft,
			Checkbox:            p.Ok,
		},
		ShareSelection: true,
		WrapCode:       true,
		OnLink: func(dest string) {
			if cb.OnLink != nil {
				cb.OnLink(dest)
			}
		},
		LinkColor: func(dest string) (ui.Color, bool) {
			if strings.HasPrefix(dest, "aporis://page/") || strings.HasPrefix(dest, "aporis://concept/") {
				return p.Tech, true
			}
			return p.Tech, true
		},
		Preview: func(c *ui.Context, dest string) func(tip ui.Element) {
			if cb.PreviewExcerpt == nil {
				return nil
			}
			title, body, ok := cb.PreviewExcerpt(dest)
			if !ok {
				return nil
			}
			return func(tip ui.Element) {
				if cb.OnHoverCite != nil {
					cb.OnHoverCite(dest, true)
				}
				tip.MaxWidth(320).Padding(10, 12).Radius(12).Background(p.Card).Border(1, p.Border).Children(func() {
					ui.Column(c).Gap(4).Children(func() {
						if title != "" {
							ui.Text(c, title).FontSize(11.5).FontWeight(600).TextColor(p.Tech).SingleLine()
						}
						if body != "" {
							ui.Text(c, body).FontSize(12.5).TextColor(p.Fg2)
						}
					})
				})
			}
		},
		Math: func(c *ui.Context, tex string) {
			cm := lookupCachedMath(tex, 15.5, dark)
			ui.Row(c).FillWidth().Radius(14).Background(p.Flat).Padding(12, 16).
				AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				if cm.isFrac {
					ui.Column(c).Gap(2).AlignItems(ui.Center).Children(func() {
						ui.Text(c, cm.num).FontSize(14).FontWeight(500).TextColor(p.Fg)
						ui.Box(c).Height(1).MinWidth(32).FillWidth().Background(p.Fg2)
						ui.Text(c, cm.den).FontSize(14).FontWeight(500).TextColor(p.Fg)
					})
				} else {
					ui.Text(c, cm.display).FontSize(15).FontWeight(500).TextColor(p.Fg)
				}
				ui.Text(c, "公式").FontSize(11).TextColor(p.Faint).Shrink(0)
			})
		},
		InlineMath: func(tex string, size float32) (markdown.InlineObject, bool) {
			if strings.TrimSpace(tex) == "" {
				return markdown.InlineObject{}, false
			}
			cm := lookupCachedMath(tex, size, dark)
			return markdown.InlineObject{
				Width:  cm.width,
				Height: cm.height,
				Depth:  cm.depth,
				Draw: func(pt *ui.Painter, r ui.Rect) {
					bgRect := ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}
					pt.Fill(bgRect, p.Flat, 6)
					if cm.isFrac {
						midY := r.Y + r.H/2
						pt.Text(r.X+5, r.Y+2, cm.num, size*0.82, p.Fg)
						pt.Line(r.X+4, midY, r.X+r.W-4, midY, 1, p.Fg2)
						pt.Text(r.X+5, midY+2, cm.den, size*0.82, p.Fg)
					} else {
						pt.Text(r.X+5, r.Y+2, cm.display, size*0.95, p.Fg)
					}
				},
			}, true
		},
	}
}

// RewritePageCitations turns plain [P14] or [P14–16] markers in assistant prose
// into clickable markdown links `[P14](aporis://page/14)` while leaving fenced
// code blocks untouched.
func RewritePageCitations(md string) string {
	if !strings.Contains(md, "[P") && !strings.Contains(md, "[p") {
		return md
	}
	lines := strings.Split(md, "\n")
	inFence := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		lines[i] = rewriteLineCitations(line)
	}
	return strings.Join(lines, "\n")
}

func rewriteLineCitations(line string) string {
	var out strings.Builder
	for i := 0; i < len(line); {
		if line[i] == '[' && i+2 < len(line) && (line[i+1] == 'P' || line[i+1] == 'p') && line[i+2] >= '0' && line[i+2] <= '9' {
			closeIdx := strings.IndexByte(line[i:], ']')
			if closeIdx > 2 && closeIdx <= 12 {
				end := i + closeIdx
				// Skip if already a markdown link: [P14](...)
				if end+1 < len(line) && line[end+1] == '(' {
					out.WriteString(line[i : end+1])
					i = end + 1
					continue
				}
				label := line[i+1 : end]
				// Extract leading page digits
				numEnd := 1
				for numEnd < len(label) && label[numEnd] >= '0' && label[numEnd] <= '9' {
					numEnd++
				}
				pageDigits := label[1:numEnd]
				if pageDigits != "" {
					out.WriteString(fmt.Sprintf("[%s](aporis://page/%s)", strings.ToUpper(label), pageDigits))
					i = end + 1
					continue
				}
			}
		}
		out.WriteByte(line[i])
		i++
	}
	return out.String()
}
