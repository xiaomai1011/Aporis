package studio

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStudioServerAssetsTokensAndPDFSecurity(t *testing.T) {
	srv, err := NewServer()
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	if !strings.HasPrefix(srv.Origin(), "http://127.0.0.1:") {
		t.Fatalf("expected 127.0.0.1 loopback origin, got %q", srv.Origin())
	}

	// 1. Valid token serves index.html, PDF.js, KaTeX, and shared tokens.json.
	for _, rel := range []string{
		"index.html",
		"studio.css",
		"studio.js",
		"tokens.json",
		"vendor/pdf.min.js",
		"vendor/pdf.worker.min.js",
		"vendor/katex.min.js",
		"vendor/katex.min.css",
	} {
		url := srv.Origin() + "/s/" + srv.token + "/" + rel
		resp, err := http.Get(url)
		if err != nil {
			t.Fatalf("GET %s failed: %v", rel, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || len(body) == 0 {
			t.Fatalf("GET %s: status=%d len=%d", rel, resp.StatusCode, len(body))
		}
		if rel == "tokens.json" {
			var parsed map[string]any
			if err := json.Unmarshal(body, &parsed); err != nil {
				t.Fatalf("tokens.json invalid JSON: %v", err)
			}
		}
	}

	if u := srv.StudioURLWithChrome(true, true); !strings.Contains(u, "theme=dark") || !strings.Contains(u, "chrome=native") {
		t.Fatalf("unexpected StudioURLWithChrome: %q", u)
	}
	if u := srv.StudioURL(false); !strings.Contains(u, "theme=light") || strings.Contains(u, "chrome=native") {
		t.Fatalf("unexpected StudioURL: %q", u)
	}

	// 2. Wrong token must be rejected with 404.
	resp, err := http.Get(srv.Origin() + "/s/badtoken/index.html")
	if err != nil {
		t.Fatalf("GET bad token failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for bad token, got %d", resp.StatusCode)
	}

	// 3. Register a real .pdf temp file and verify serving; reject non-pdf files.
	tmp := t.TempDir()
	pdfPath := filepath.Join(tmp, "slides.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\n%test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	txtPath := filepath.Join(tmp, "secret.txt")
	if err := os.WriteFile(txtPath, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if u := srv.RegisterPDF("bad", txtPath); u != "" {
		t.Fatalf("non-PDF must not register, got %q", u)
	}
	pdfURL := srv.RegisterPDF("file-1", pdfPath)
	if pdfURL == "" {
		t.Fatal("expected registered PDF URL")
	}
	resp, err = http.Get(pdfURL)
	if err != nil {
		t.Fatalf("GET pdf failed: %v", err)
	}
	gotPDF, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(string(gotPDF), "%PDF-1.4") {
		t.Fatalf("unexpected PDF response: status=%d body=%q", resp.StatusCode, string(gotPDF))
	}
}

func TestStudioBridgeCallbacksAndNilEmitSafety(t *testing.T) {
	b := GlobalBridge()
	t.Cleanup(ClearBridgeHandlers)
	var gotPage, gotTotal, gotCropPage, gotSpine int
	var gotSelText, gotSelAction, gotCropPNG, gotMode string
	var gotZoom float64

	SetBridgeHandlers(Handlers{
		OnPageChanged: func(_ string, page, total int) {
			gotPage, gotTotal = page, total
		},
		OnTextSelected: func(_ string, _ int, text, action string) {
			gotSelText, gotSelAction = text, action
		},
		OnRegionCropped: func(_ string, page int, pngBase64 string) {
			gotCropPage, gotCropPNG = page, pngBase64
		},
		OnSpineJump: func(_ string, page int) {
			gotSpine = page
		},
		OnModeChanged: func(_ string, mode string) {
			gotMode = mode
		},
		OnZoomChanged: func(_ string, zoom float64) {
			gotZoom = zoom
		},
	})

	b.OnPageChanged("sess-1", 14, 36)
	b.OnTextSelected("sess-1", 14, "最大方差视角", "ask")
	b.OnRegionCropped("sess-1", 14, "iVBORw0KGgo=")
	b.OnSpineJump("sess-1", 9)
	b.OnModeChanged("sess-1", "handout")
	b.OnZoomChanged("sess-1", 1.15)

	if gotPage != 14 || gotTotal != 36 {
		t.Fatalf("OnPageChanged mismatch: %d/%d", gotPage, gotTotal)
	}
	if gotSelText != "最大方差视角" || gotSelAction != "ask" {
		t.Fatalf("OnTextSelected mismatch: %q %q", gotSelText, gotSelAction)
	}
	if gotCropPage != 14 || gotCropPNG != "iVBORw0KGgo=" {
		t.Fatalf("OnRegionCropped mismatch: %d %q", gotCropPage, gotCropPNG)
	}
	if gotSpine != 9 || gotMode != "handout" || gotZoom != 1.15 {
		t.Fatalf("OnSpineJump/Mode/Zoom mismatch: %d %q %v", gotSpine, gotMode, gotZoom)
	}

	// Nil WebView emit helpers must be safe no-ops in headless tests.
	if err := EmitLoadPDF(nil, LoadPDFPayload{Page: 1}); err != nil {
		t.Fatalf("EmitLoadPDF(nil): %v", err)
	}
	if err := EmitHighlightCitation(nil, HighlightCitationPayload{Page: 14}); err != nil {
		t.Fatalf("EmitHighlightCitation(nil): %v", err)
	}
	if err := EmitHoverSightline(nil, HoverSightlinePayload{Page: 14, Active: true}); err != nil {
		t.Fatalf("EmitHoverSightline(nil): %v", err)
	}
	if err := EmitSetCurtain(nil, SetCurtainPayload{Active: true}); err != nil {
		t.Fatalf("EmitSetCurtain(nil): %v", err)
	}
	if err := EmitRenderHandout(nil, RenderHandoutPayload{Title: "DP"}); err != nil {
		t.Fatalf("EmitRenderHandout(nil): %v", err)
	}
	if err := EmitSyncTheme(nil, true); err != nil {
		t.Fatalf("EmitSyncTheme(nil): %v", err)
	}
	if err := EmitSetZoom(nil, "in"); err != nil {
		t.Fatalf("EmitSetZoom(nil): %v", err)
	}
}
