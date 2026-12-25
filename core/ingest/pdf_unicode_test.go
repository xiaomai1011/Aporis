package ingest

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ledongthuc/pdf"
)

func TestMappedPDFText(t *testing.T) {
	// With two pages, object 7 is a stream. Reuse that slot for a
	// ToUnicode fixture and read only page one.
	font := "<< /Type /Font /Subtype /Type0 /Encoding /Identity-H /ToUnicode 7 0 R >>"
	cmap := "2 beginbfchar\n<0101> <5b66>\n<0102> <4e60>\nendbfchar\n1 beginbfrange\n<0200> <0202> <0041>\nendbfrange"
	for _, tc := range []struct{ raw, want string }{
		{"<01010102> Tj [<0200> -20 <02010202>] TJ", "学习ABC"},
		{"<01010109> Tj", ""},
		{"<010101> Tj", ""},
	} {
		data := buildPDFWithFont(font, []string{"BT /F1 12 Tf 1 0 0 1 40 90 Tm " + tc.raw + " ET", cmap})
		r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		text, ok := recoverMappedText(r.Page(1))
		if ok != (tc.want != "") || ok && text != tc.want {
			t.Fatalf("input %q -> %q, ok %t", tc.raw, text, ok)
		}
	}
}

func TestSimpleUnicodeMapRejectsAmbiguity(t *testing.T) {
	for _, data := range []string{
		"2 beginbfchar\n<0101> <5b66>\n<0101> <4e60>\nendbfchar",
		"1 beginbfrange\n<0200> <0202> <ffff>\nendbfrange",
		"1 beginbfrange\n<0202> <0200> <0041>\nendbfrange",
	} {
		if got := simpleUnicodeMap(strings.NewReader(data)); len(got) != 0 {
			t.Fatalf("unexpected mappings %v", got)
		}
	}
}
