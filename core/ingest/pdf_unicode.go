package ingest

import (
	"encoding/binary"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
)

// If the main decoder cannot read a ToUnicode stream, recover only
// single-code and consecutive BMP mappings for two-byte Identity-H fonts.
// Unmapped glyphs leave the original text and warning in place.
var codeMapping = regexp.MustCompile(`^<([0-9A-Fa-f]{4})>\s+(?:<([0-9A-Fa-f]{4})>\s+)?<([0-9A-Fa-f]{4})>$`)

func simpleUnicodeMap(r io.Reader) map[uint16]rune {
	const limit = 1 << 20
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(b) > limit {
		return nil
	}
	out := make(map[uint16]rune)
	mode := ""
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasSuffix(line, " beginbfchar"):
			mode = "char"
			continue
		case strings.HasSuffix(line, " beginbfrange"):
			mode = "range"
			continue
		case line == "endbfchar" || line == "endbfrange":
			mode = ""
			continue
		case mode == "":
			continue
		}
		m := codeMapping.FindStringSubmatch(line)
		if m == nil || (m[2] == "") != (mode == "char") {
			continue
		}
		hex := func(v string) int { n, _ := strconv.ParseUint(v, 16, 16); return int(n) }
		lo, hi, base := hex(m[1]), hex(m[1]), hex(m[3])
		if mode == "range" {
			hi = hex(m[2])
		}
		if hi < lo || base+hi-lo > 65535 || len(out)+hi-lo+1 > 65536 {
			return nil
		}
		for code := lo; code <= hi; code++ {
			key := uint16(code)
			if _, ok := out[key]; ok {
				return nil
			}
			out[key] = rune(base + code - lo)
		}
	}
	if mode != "" {
		return nil
	}
	return out
}

func recoverMappedText(page pdf.Page) (string, bool) {
	defer func() { _ = recover() }()
	maps := map[string]map[uint16]rune{}
	for _, name := range page.Fonts() {
		f := page.Font(name)
		// UniGB-UTF16-H uses UTF-16 code points. Only accept the
		// explicit space often found in an otherwise empty text block.
		if f.V.Key("Encoding").Name() == "UniGB-UTF16-H" {
			maps[name] = map[uint16]rune{0x20: ' '}
			continue
		}
		v := f.V.Key("ToUnicode")
		if f.V.Key("Encoding").Name() != "Identity-H" || v.Kind() != pdf.Stream {
			continue
		}
		r := v.Reader()
		m := simpleUnicodeMap(r)
		r.Close()
		if len(m) > 0 {
			maps[name] = m
		}
	}
	if len(maps) == 0 {
		return "", false
	}
	var b strings.Builder
	var font string
	var y float64
	newLine, valid, used := false, true, false
	show := func(raw string) {
		if !valid {
			return
		}
		m := maps[font]
		if m == nil {
			if strings.TrimSpace(raw) != "" {
				valid = false
			}
			return
		}
		if len(raw)%2 != 0 {
			valid = false
			return
		}
		if newLine {
			b.WriteByte('\n')
			newLine = false
		}
		for i := 0; i < len(raw); i += 2 {
			ch, ok := m[binary.BigEndian.Uint16([]byte(raw[i:i+2]))]
			if !ok || !utf8.ValidRune(ch) || isPDFControlRune(ch) || ch == utf8.RuneError {
				valid = false
				return
			}
			b.WriteRune(ch)
			if ch != ' ' {
				used = true
			}
		}
	}
	var fontStack []string
	pdf.Interpret(page.V.Key("Contents"), func(stk *pdf.Stack, op string) {
		defer func() {
			for stk.Len() > 0 {
				stk.Pop()
			}
		}()
		if !valid {
			return
		}
		switch op {
		case "q":
			fontStack = append(fontStack, font)
		case "Q":
			if len(fontStack) == 0 {
				valid = false
				return
			}
			font = fontStack[len(fontStack)-1]
			fontStack = fontStack[:len(fontStack)-1]
		case "Tf":
			stk.Pop()
			font = stk.Pop().Name()
		case "Tm":
			next := stk.Pop().Float64()
			if next != y {
				newLine = true
			}
			y = next
		case "Td", "TD", "T*":
			newLine = true
		case "Tj":
			show(stk.Pop().RawString())
		case "TJ":
			v := stk.Pop()
			for i := 0; i < v.Len(); i++ {
				if v.Index(i).Kind() == pdf.String {
					show(v.Index(i).RawString())
				}
			}
		case "'", "\"":
			valid = false
		}
	})
	text := cleanPDFText(b.String())
	return text, valid && used && text != ""
}
